// OpenWorker 受管执行的浏览器端到端验收（006 contracts/t510.md 第 7 节「真实浏览器与 CLI」「兼容与脱敏」）。
//
// 运行条件：TGW_BIN 指向带同版本发行包（tgw-openworker.exe、openworker-harness.exe、openworker-manifest.json）
// 的独立目录里的 tgw.exe。没有随包引擎时整条用例跳过（旧 agent 的冒烟仍在 tasks.spec.ts）。
//
// 用例在一个真实浏览器会话里核对：
//   - 真实命令行输出的受管预览、stdout 两行与看板深链；390/1440 两种宽度直接打开深链并刷新；
//   - 只用键盘查阅脱敏差异、批准、关闭并恢复焦点到触发卡片；双窗口相反决定只有一个生效、旧页 409；
//   - 断线（离线）期间任务继续，恢复后待办/步骤在 5 秒内可见；两种宽度的在线可见延迟也 ≤5 秒；
//   - 完成验收后在页面上显式清除私有会话，目录删除、作用域外哨兵不变；
//   - 合成脱敏标记在 HTTP/SSE/页面/CLI/日志/截图/证据里出现 0 次。

import { expect, test, type Page, type TestInfo } from '@playwright/test';

const SCRIPTED = 'http://127.0.0.1:18903';
// antd 会在两个汉字的按钮文字中间插空格（「拒绝」显示成「拒 绝」）。
const named = (text: string) => new RegExp(`^\\s*(?:loading\\s+)?${[...text].join('\\s*')}\\s*$`);
const SECRET_KEY = 'sk-e2e-t510-SYNTHETIC-credential-6c1d';
const CONTENT_MARKER = 'T510_SYNTHETIC_FILE_CONTENT_DO_NOT_LEAK_4b7e';

interface ChildProcessResult {
  status: number | null;
  stdout: string;
  stderr: string;
}
interface ChildProcessModule {
  spawnSync(
    cmd: string,
    args: string[],
    opts?: { encoding?: 'utf8'; env?: Record<string, string | undefined> },
  ): ChildProcessResult;
}
interface PathModule {
  join(...parts: string[]): string;
  resolve(...parts: string[]): string;
  dirname(p: string): string;
}
interface FsModule {
  mkdirSync(p: string, o?: { recursive?: boolean }): void;
  writeFileSync(p: string, data: string): void;
  readFileSync(p: string): { toString(enc?: string): string };
  existsSync(p: string): boolean;
  readdirSync(p: string, o: { withFileTypes: true }): Array<{ name: string; isDirectory(): boolean }>;
}

interface AgentRow {
  id: number;
  kind: string;
  name: string;
  enabled: boolean;
}
interface ScanResult {
  managed?: { selfTest: string; version: string; reason: string } | null;
}
interface PendingRow {
  interactionId: string;
  kind: string;
  expectedDigest: string;
  path?: string;
}
interface SessionRow {
  state: string;
  canClear: boolean;
  expiresAt: number | null;
  reason: string;
}
interface SnapshotRow {
  round: number;
  version: number;
  waitReason?: string;
  pending: PendingRow[];
  lastSeq: number;
  minAfter: number;
  session?: SessionRow | null;
  receipts?: { round: number }[];
}
interface RunRow {
  runId: string;
  generation?: number;
  attempt?: number;
}
interface TaskRow {
  id: number;
  state: string;
  stateSince: number;
  acceptance?: { status: string; version: number; round: number } | null;
  execution?: SnapshotRow | null;
  runs?: RunRow[];
}
interface EventRow {
  seq: number;
  round: number;
  runId: string | null;
  at: number;
  kind: string;
  summary: string;
}
interface EventsPage {
  items: EventRow[];
  nextAfter: number;
  hasMore: boolean;
}

function processEnv(): Record<string, string | undefined> {
  return (globalThis as { process?: { env?: Record<string, string | undefined> } }).process?.env ?? {};
}
function processCwd(): string {
  return (globalThis as { process?: { cwd?: () => string } }).process?.cwd?.() ?? '.';
}

async function loadNode<T>(name: string): Promise<T> {
  const mod: unknown = await import(name);
  return mod as T;
}

async function waitFor<T>(
  check: () => Promise<T | undefined | null | false>,
  what: string,
  timeout = 30_000,
  interval = 100,
): Promise<T> {
  const deadline = Date.now() + timeout;
  let last: unknown;
  while (Date.now() < deadline) {
    try {
      const value = await check();
      if (value) return value;
    } catch (err) {
      last = err;
    }
    await new Promise((resolve) => setTimeout(resolve, interval));
  }
  throw new Error(`等待超时：${what}${last ? `（最后一次错误：${String(last)}）` : ''}`);
}

function markerCount(text: string): number {
  return text.split(CONTENT_MARKER).length - 1 + (text.split(SECRET_KEY).length - 1);
}

function scanDirForMarkers(fs: FsModule, pathMod: PathModule, dir: string): { files: number; hits: number } {
  let files = 0;
  let hits = 0;
  if (!fs.existsSync(dir)) return { files, hits };
  for (const ent of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = pathMod.join(dir, ent.name);
    if (ent.isDirectory()) {
      const sub = scanDirForMarkers(fs, pathMod, full);
      files += sub.files;
      hits += sub.hits;
      continue;
    }
    files += 1;
    const raw = fs.readFileSync(full).toString('latin1');
    hits += markerCount(raw);
  }
  return { files, hits };
}

async function installSseObserver(page: Page) {
  await page.evaluate(() => {
    const w = window as unknown as { __sseRaw?: string; __sseClose?: () => void };
    w.__sseClose?.();
    w.__sseRaw = '';
    const es = new EventSource('/api/stream');
    for (const name of [
      'tasks.changed',
      'projects.changed',
      'config.changed',
      'system.changed',
      'calls.changed',
      'runtime.changed',
    ]) {
      es.addEventListener(name, (ev) => {
        const data = ev instanceof MessageEvent ? String(ev.data) : '';
        w.__sseRaw = (w.__sseRaw ?? '') + name + ':' + data + '\n';
      });
    }
    w.__sseClose = () => es.close();
  });
}

async function readSse(page: Page): Promise<string> {
  return page.evaluate(() => {
    const w = window as unknown as { __sseRaw?: string };
    return w.__sseRaw ?? '';
  });
}

async function assertNoPageOverflow(page: Page, label: string) {
  const m = await page.evaluate(() => ({
    doc: document.documentElement.scrollWidth,
    inner: window.innerWidth,
    body: document.body.scrollWidth,
  }));
  expect(m.doc, `${label}：页面横向溢出 ${JSON.stringify(m)}`).toBeLessThanOrEqual(m.inner + 1);
  expect(m.body, `${label}：body 横向溢出 ${JSON.stringify(m)}`).toBeLessThanOrEqual(m.inner + 1);
}

async function focusByTab(page: Page, match: (info: { tag: string; text: string; inDrawer: boolean }) => boolean) {
  for (let i = 0; i < 200; i++) {
    const info = await page.evaluate(() => {
      const el = document.activeElement as HTMLElement | null;
      return {
        tag: el?.tagName ?? '',
        text: (el?.innerText ?? el?.textContent ?? '').replace(/\s+/g, ''),
        inDrawer: Boolean(el?.closest('.ant-drawer-content')),
      };
    });
    if (match(info)) return info;
    await page.keyboard.press('Tab');
    await page.waitForTimeout(25);
  }
  throw new Error('按 Tab 找不到目标元素');
}

function stepsFixture(): Record<string, unknown> {
  return {
    '1': {
      kind: 'tool',
      calls: [{ id: 'call-a', name: 'project__create', args: { path: 'reports/a.md', content: CONTENT_MARKER } }],
    },
    '2': { kind: 'text', text: '报告已生成。' },
    '3': {
      kind: 'tool',
      calls: [{ id: 'call-p1', name: 'project__create', args: { path: 'reports/p1.md', content: 'p390' } }],
    },
    '4': { kind: 'text', text: 'P390 完成。' },
    '5': { kind: 'text', text: 'S390 完成。' },
    '6': {
      kind: 'tool',
      calls: [{ id: 'call-p2', name: 'project__create', args: { path: 'reports/p2.md', content: 'p1440' } }],
    },
    '7': { kind: 'text', text: 'P1440 完成。' },
    '8': { kind: 'text', text: 'S1440 完成。' },
    '9': {
      kind: 'tool',
      calls: [{ id: 'call-b', name: 'project__create', args: { path: 'reports/b.md', content: 'dual-b' } }],
    },
    '10': { kind: 'text', text: 'B 完成。' },
    '11': {
      kind: 'tool',
      calls: [{ id: 'call-k1', name: 'project__create', args: { path: 'reports/k1.md', content: 'k1' } }],
    },
    '12': {
      kind: 'tool',
      calls: [{ id: 'call-k2', name: 'project__create', args: { path: 'reports/k2.md', content: 'k2' } }],
    },
    '13': { kind: 'text', text: 'K 完成。' },
  };
}

// 本文件启用过受管引擎后要停用，否则后续旧 agent 用例的「默认 agent」（第一个已启用的）会变成受管引擎，
// 草稿会按 P1 隐藏附件入口，影响原有冒烟。
test.afterEach(async ({ request }) => {
  const token = (await (await request.get('/api/session')).json()) as { token: string };
  const agents = (await (await request.get('/api/agents')).json()) as AgentRow[];
  for (const a of agents) {
    if (a.kind === 'openworker' && a.enabled) {
      await request.fetch(`/api/agents/${a.id}/disable`, {
        method: 'POST',
        headers: { 'X-TGW-Session': token.token, 'Content-Type': 'application/json' },
        data: '{}',
      });
    }
  }
});

test('OpenWorker 看板与命令行：深链、键盘、双窗口、断线恢复、清除与脱敏（T510）', async ({
  page,
  request,
}, testInfo: TestInfo) => {
  test.setTimeout(300_000);

  const cp = await loadNode<ChildProcessModule>('node:child_process');
  const pathMod = await loadNode<PathModule>('node:path');
  const fs = await loadNode<FsModule>('node:fs');
  const baseURL = String(testInfo.project.use.baseURL ?? 'http://127.0.0.1:18787');
  const port = new URL(baseURL).port || '18787';
  expect(port).not.toBe('8787');
  const webDir = testInfo.config.rootDir.replace(/[/\\]e2e[/\\]?$/, '');
  const e2eRoot = pathMod.join(webDir, '.e2e-data');
  const env = processEnv();
  const bin = env.TGW_BIN && env.TGW_BIN !== '' ? env.TGW_BIN : pathMod.resolve(processCwd(), '..', 'tgw.exe');

  const token = (await (await request.get('/api/session')).json()) as { token: string };
  const headers = { 'X-TGW-Session': token.token, 'Content-Type': 'application/json' };
  const apiRaw = async (method: string, path: string, data?: unknown) => {
    const r = await request.fetch('/api' + path, {
      method,
      headers,
      data: data === undefined ? undefined : JSON.stringify(data),
    });
    return { status: r.status(), text: await r.text() };
  };
  const apiGetRaw = async (path: string) => {
    const r = await request.get('/api' + path);
    return { status: r.status(), text: await r.text() };
  };
  const api = {
    async raw(method: string, path: string, data?: unknown) {
      const r = await apiRaw(method, path, data);
      if (r.status >= 300) throw new Error(`${method} ${path} → ${r.status}：${r.text}`);
      return JSON.parse(r.text) as unknown;
    },
    get<T>(path: string): Promise<T> {
      return api.raw('GET', path) as Promise<T>;
    },
    post<T>(path: string, data?: unknown): Promise<T> {
      return api.raw('POST', path, data) as Promise<T>;
    },
  };
  let agentId = 0;
  const getTask = (id: number) => api.get<TaskRow>(`/tasks/${id}`);
  const waitTask = (id: number, pred: (t: TaskRow) => boolean, what: string, timeout = 30_000) =>
    waitFor(
      async () => {
        const t = await getTask(id);
        return pred(t) ? t : undefined;
      },
      what,
      timeout,
    );
  const submitSimple = async (prompt: string, cwd: string) => {
    const r = await api.post<{ id: number }>('/tasks', { agentId, cwd, prompt, noSpec: true });
    return r.id;
  };
  const decideApprove = async (id: number, requestId: string) => {
    const t = await waitTask(
      id,
      (v) => v.state === 'paused' && v.execution?.waitReason === 'approval',
      `任务 #${id} 待批准`,
    );
    const p = t.execution!.pending[0];
    const r = await apiRaw('POST', `/tasks/${id}/execution/interactions/${p.interactionId}`, {
      round: t.execution!.round,
      version: t.execution!.version,
      requestId,
      action: 'approve_once',
      expectedDigest: p.expectedDigest,
    });
    expect(r.status, `批准任务 #${id}：${r.text}`).toBe(202);
  };

  // ---- 准备：真实受管引擎 + 脚本假上游 ----
  const scan = (await api.post<ScanResult>('/agents/scan', {})) as ScanResult;
  if (!scan.managed) {
    test.skip(true, '没有随包提供受管引擎：把构建的 tgw.exe 与发行包三文件放在同一独立目录并设 TGW_BIN');
    return;
  }
  expect(scan.managed.selfTest, `真实发行包自检应 ok：${scan.managed.reason}`).toBe('ok');
  const agents = await api.get<AgentRow[]>('/agents');
  let managed = agents.find((a) => a.kind === 'openworker');
  if (!managed) {
    managed = await api.post<AgentRow>('/agents', { kind: 'openworker', name: 'ow-e2e' });
  }
  agentId = managed.id;
  const upstream = await api.post<{ id: number }>('/upstreams', {
    name: 'ow-e2e-upstream',
    baseUrl: SCRIPTED,
    protocol: 'openai',
    credential: SECRET_KEY,
    models: ['ow-e2e-model'],
  });
  const group = await api.post<{ id: number }>('/groups', {
    modelName: 'ow-e2e-model',
    members: [{ upstreamId: upstream.id, upstreamModel: 'ow-e2e-model', weight: 1 }],
  });
  const enable = await apiRaw('POST', `/agents/${agentId}/enable`, {
    ackUnattended: true,
    ackManagedRisk: true,
    mainGroupId: group.id,
  });
  expect(enable.status, `启用受管 agent：${enable.text}`).toBe(200);
  const resetScript = await request.post(`${SCRIPTED}/__script`, { data: { steps: stepsFixture() } });
  expect(resetScript.status()).toBe(204);

  const mkWork = (name: string) => {
    const dir = pathMod.join(e2eRoot, name);
    fs.mkdirSync(dir, { recursive: true });
    return dir;
  };
  const serverSamples: string[] = [];
  const sseSamples: string[] = [];
  const takeRaw = async (path: string) => {
    const r = await apiGetRaw(path);
    expect(r.status, `读取原始响应 ${path}`).toBe(200);
    serverSamples.push(r.text);
    return r.text;
  };
  const hold = async (n: number) => {
    expect((await request.post(`${SCRIPTED}/__hold`, { data: { n } })).status()).toBe(204);
  };
  const release = async (n: number) => {
    expect((await request.post(`${SCRIPTED}/__release`, { data: { n } })).status()).toBe(204);
  };
  const calls = async () => (await (await request.get(`${SCRIPTED}/__calls`)).json()) as { n: number }[];

  // ---- 1. 真实命令行提交任务 A：预览、链接、退出码 ----
  const workA = mkWork('managed-a');
  const cliArgs = [
    'task',
    'submit',
    'E2E 受管批准',
    '--cwd',
    workA,
    '--agent',
    'ow-e2e',
    '--no-spec',
    '--acceptance',
    'manual',
    '--criteria',
    '核对报告',
    '--require-file',
    'reports/a.md',
    '--url',
    baseURL,
  ];
  const cliStart = Date.now();
  const cli = cp.spawnSync(bin, cliArgs, { encoding: 'utf8', env });
  const cliElapsed = Date.now() - cliStart;
  const submitEvidence = {
    command: `${bin} ${cliArgs.join(' ')}`,
    status: cli.status,
    stdout: cli.stdout,
    stderr: cli.stderr,
  };
  fs.writeFileSync(testInfo.outputPath('cli-submit.json'), JSON.stringify(submitEvidence, null, 2));
  expect(cli.status, `CLI 提交失败：${cli.stderr}`).toBe(0);
  const linkMatch = /http:\/\/127\.0\.0\.1:\d+\/tasks\/(\d+)/.exec(cli.stdout);
  expect(linkMatch, `stdout 应含看板链接：${cli.stdout}`).not.toBeNull();
  const taskA = Number(linkMatch![1]);
  const deepLink = `${baseURL}/tasks/${taskA}`;
  expect(cli.stdout).toContain(`查看详情：${deepLink}`);
  expect(cli.stdout).not.toContain('#/tasks/');
  expect(cli.stdout).not.toContain('受管执行预览');
  for (const want of [
    '受管执行预览（提交前核对）：',
    '最终 agent：',
    '读取范围：.；写入范围：.',
    '免批新建：无；免批修改：无',
    '必交文件：reports/a.md（either）',
    '调试检查：未授权（默认未选）',
    '预算：模型 32 / 工具 64 / 调试 3',
    '验收：方式 manual；人工标准 1 条',
    '等待风险：未预授权的写入会逐次暂停等待人工批准；已批准的调用才执行',
    '预览摘要：sha256:',
  ]) {
    expect(cli.stderr, `CLI 受管预览缺少 ${want}`).toContain(want);
  }
  expect(markerCount(cli.stdout + cli.stderr)).toBe(0);
  console.log(`CLI submit exit=${cli.status} elapsed=${cliElapsed}ms stdout=${JSON.stringify(cli.stdout)}`);
  await waitTask(taskA, (t) => t.state === 'paused' && t.execution?.waitReason === 'approval', '任务 A 等待批准');
  serverSamples.push(await takeRaw(`/tasks/${taskA}`));
  serverSamples.push(await takeRaw(`/tasks/${taskA}/execution/events?after=0&limit=500`));

  // ---- 2. 390 与 1440：从 CLI 输出的深链打开并刷新，页面无横向溢出 ----
  const drawerA = page.getByRole('dialog', { name: new RegExp(`任务 #${taskA}`) });
  const pendingA = drawerA.locator('[data-kind="approval"]');
  for (const width of [390, 1440]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await page.goto(deepLink);
    await expect(drawerA).toBeVisible({ timeout: 10_000 });
    await expect(pendingA).toBeVisible({ timeout: 10_000 });
    await expect(pendingA.getByText('差异摘要（脱敏，不含原文）')).toBeVisible();
    await expect(pendingA.getByText(/新增 \d+ 行 \/ 删除 \d+ 行/)).toBeVisible();
    await expect(pendingA.getByText('reports/a.md', { exact: false }).first()).toBeVisible();
    await page.reload();
    await expect(drawerA).toBeVisible({ timeout: 10_000 });
    await expect(pendingA).toBeVisible({ timeout: 10_000 });
    await assertNoPageOverflow(page, `任务 A 深链 ${width}px`);
    const html = await page.content();
    expect(markerCount(html), `页面 HTML 含合成标记（${width}px）`).toBe(0);
    expect(markerCount(await page.locator('body').innerText()), `页面正文含合成标记（${width}px）`).toBe(0);
    const shot = testInfo.outputPath(`managed-${width}.png`);
    await page.screenshot({ path: shot });
    console.log(`深链 ${width}px 截图：${shot}`);
  }

  // ---- 3. 任务 A：页面批准、验收通过、局部滚动与清除会话 ----
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(deepLink);
  await expect(drawerA).toBeVisible({ timeout: 10_000 });
  await installSseObserver(page);
  await drawerA.getByRole('button', { name: '批准一次' }).click();
  await expect(drawerA.getByText('执行成功').first()).toBeVisible({ timeout: 20_000 });
  await expect(pendingA).toBeHidden();
  await drawerA.getByRole('tab', { name: '验收', exact: true }).click();
  const panel = drawerA.locator('section[aria-label="任务验收"]');
  await expect(panel).toHaveAttribute('data-status', 'reviewing', { timeout: 10_000 });
  await panel.getByRole('checkbox', { name: '核对报告' }).click();
  await expect(panel.getByRole('button', { name: '确认通过' })).toBeEnabled({ timeout: 5000 });
  await panel.getByRole('button', { name: '确认通过' }).click();
  await expect(panel).toHaveAttribute('data-status', 'passed', { timeout: 10_000 });
  const sessionBox = drawerA.locator('[aria-label="私有会话"]');
  await expect(sessionBox.getByRole('button', { name: '清除私有会话' })).toBeVisible({ timeout: 10_000 });
  expect(markerCount(await page.content())).toBe(0);

  // 390 宽度下文件表允许局部横向滚动，页面本身不溢出。
  await page.setViewportSize({ width: 390, height: 844 });
  await drawerA.getByRole('tab', { name: /文件/ }).click();
  await expect(drawerA.getByText('reports/a.md').first()).toBeVisible({ timeout: 5000 });
  const scrollInfo = await page.evaluate(() => {
    const candidates = Array.from(document.querySelectorAll<HTMLElement>('.ant-drawer-content .ant-table-content'));
    return candidates.map((el) => ({
      scrollWidth: el.scrollWidth,
      clientWidth: el.clientWidth,
      overflowX: getComputedStyle(el).overflowX,
    }));
  });
  expect(
    scrollInfo.some((x) => x.scrollWidth > x.clientWidth && ['auto', 'scroll'].includes(x.overflowX)),
    `长内容应有局部横向滚动：${JSON.stringify(scrollInfo)}`,
  ).toBe(true);
  await assertNoPageOverflow(page, '任务 A 文件分区 390px');
  const shot390Files = testInfo.outputPath('managed-390-files.png');
  await page.screenshot({ path: shot390Files });
  console.log(`390px 文件分区局部滚动截图：${shot390Files}，表格滚动 ${JSON.stringify(scrollInfo)}`);

  // 清除私有会话（页面确认）：作用域外哨兵不变、目录删除、状态变为已清除。
  await page.setViewportSize({ width: 1440, height: 900 });
  const scopeDir = pathMod.join(e2eRoot, 'tgw', 'agents', 'openworker', String(agentId), `task-${taskA}`);
  const agentDir = pathMod.dirname(scopeDir);
  const sentinelAgent = pathMod.join(agentDir, 't510-sentinel.txt');
  const sentinelWork = pathMod.join(workA, 't510-sentinel.txt');
  fs.mkdirSync(agentDir, { recursive: true });
  fs.writeFileSync(sentinelAgent, 'keep-agent-sentinel');
  fs.writeFileSync(sentinelWork, 'keep-work-sentinel');
  expect(fs.existsSync(scopeDir), `清除前会话目录应存在：${scopeDir}`).toBe(true);
  await sessionBox.getByRole('button', { name: '清除私有会话' }).click();
  const clearModal = page.locator('.ant-modal').filter({ hasText: '清除后将永久失去续接能力' });
  await expect(clearModal).toBeVisible();
  await expect(clearModal.getByRole('button', { name: '确认清除' })).toBeDisabled();
  await clearModal.getByRole('checkbox', { name: /我确认清除私有会话/ }).click();
  await expect(clearModal.getByRole('button', { name: '确认清除' })).toBeEnabled({ timeout: 5000 });
  await clearModal.getByRole('button', { name: '确认清除' }).click();
  await expect(clearModal).toBeHidden({ timeout: 10_000 });
  await expect(sessionBox.getByText('已清除', { exact: true })).toBeVisible({ timeout: 10_000 });
  await expect(sessionBox.getByText('私有会话已清除，不能再用它续接。')).toBeVisible();
  expect(fs.existsSync(scopeDir), '清除后会话目录应被删除').toBe(false);
  expect(fs.readFileSync(sentinelAgent).toString('utf8')).toBe('keep-agent-sentinel');
  expect(fs.readFileSync(sentinelWork).toString('utf8')).toBe('keep-work-sentinel');
  const finalSnap = await getTask(taskA);
  expect(finalSnap.execution?.session?.state).toBe('cleared');
  expect(finalSnap.execution?.session?.canClear).toBe(false);
  serverSamples.push(await takeRaw(`/tasks/${taskA}`));
  serverSamples.push(await takeRaw(`/tasks/${taskA}/execution/events?after=0&limit=500`));
  await expect(drawerA.getByRole('button', { name: '关闭' })).toBeVisible();
  sseSamples.push(await readSse(page));

  // ---- 4. 在线步骤与待办可见延迟、断线恢复（390 与 1440 各一遍） ----
  const latencies: string[] = [];
  for (const [idx, width] of [390, 1440].entries()) {
    const widthTask = `P-${width}`;
    const workP = mkWork(`managed-p-${width}`);
    await hold(idx === 0 ? 3 : 6);
    const pId = await submitSimple(`待办恢复 ${widthTask}`, workP);
    await waitTask(pId, (t) => t.state === 'running', `任务 P ${width} 运行中`);
    await waitFor(
      async () => ((await calls()).length >= (idx === 0 ? 3 : 6) ? true : undefined),
      `上游收到 P ${width} 的模型调用`,
      20_000,
    );
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await page.goto(`${baseURL}/tasks/${pId}`);
    const drawerP = page.getByRole('dialog', { name: new RegExp(`任务 #${pId}`) });
    await expect(drawerP.getByText('受管执行')).toBeVisible({ timeout: 10_000 });
    await expect(drawerP.getByRole('tab', { name: '步骤', exact: true })).toBeVisible();
    await installSseObserver(page);
    // 放行模型调用：宿主提出写入审批，任务进入等待。
    await release(idx === 0 ? 3 : 6);
    await expect(drawerP.locator('[data-kind="approval"]')).toBeVisible({ timeout: 10_000 });
    const pendingShownAt = Date.now();
    const paused = await waitTask(
      pId,
      (t) => t.state === 'paused' && t.execution?.waitReason === 'approval',
      `任务 P ${width} 暂停`,
    );
    const pendingLatency = pendingShownAt - paused.stateSince;
    expect(pendingLatency, `待办在线可见延迟 ${width}px`).toBeLessThanOrEqual(5000);
    expect(pendingLatency).toBeGreaterThanOrEqual(-1000);

    // 断线：任务在离线期间被批准并完成，页面恢复在线后 5 秒内显示完成。
    await page.context().setOffline(true);
    await expect(drawerP.getByText('当前离线：恢复连接并刷新核对版本后才能提交决定').first()).toBeVisible({
      timeout: 5000,
    });
    await decideApprove(pId, `e2e-p-${width}`);
    const done = await waitTask(pId, (t) => t.state === 'done', `任务 P ${width} 完成（离线期间）`);
    const offlineLog = await takeRaw(`/tasks/${pId}`);
    await page.context().setOffline(false);
    const reconnectAt = Date.now();
    await expect(drawerP.getByText('执行成功').first()).toBeVisible({ timeout: 5000 });
    const recoveryLatency = Date.now() - reconnectAt;
    expect(recoveryLatency, `断线恢复可见延迟 ${width}px`).toBeLessThanOrEqual(5000);
    const afterReconnectHtml = await page.content();
    expect(markerCount(afterReconnectHtml)).toBe(0);
    const sse = await readSse(page);
    sseSamples.push(sse);
    expect(sse.length, 'SSE 应收到过任务通知').toBeGreaterThan(0);
    expect(markerCount(sse), `SSE 含合成标记（${width}px）`).toBe(0);
    latencies.push(
      `P${width}: 待办在线 ${Math.max(0, pendingLatency)}ms，断线恢复 ${recoveryLatency}ms，离线期间状态=${done.state}`,
    );
    console.log(
      `P ${width}px：待办在线可见 ${pendingLatency}ms；离线期间批准后状态=${done.state}；恢复可见 ${recoveryLatency}ms；离线 API 含标记=${markerCount(offlineLog)}`,
    );
    serverSamples.push(offlineLog);

    // 步骤在线可见延迟：S 任务卡在模型调用，放行后新事件行在 5 秒内出现。
    const workS = mkWork(`managed-s-${width}`);
    const sCall = idx === 0 ? 5 : 8;
    await hold(sCall);
    const sId = await submitSimple(`步骤延迟 ${width}`, workS);
    await waitTask(sId, (t) => t.state === 'running', `任务 S ${width} 运行中`);
    await waitFor(async () => ((await calls()).length >= sCall ? true : undefined), `上游收到 S ${width} 调用`, 20_000);
    await page.goto(`${baseURL}/tasks/${sId}`);
    const drawerS = page.getByRole('dialog', { name: new RegExp(`任务 #${sId}`) });
    await expect(drawerS.getByRole('tab', { name: '步骤', exact: true })).toBeVisible({ timeout: 10_000 });
    const beforeSeq = (await getTask(sId)).execution?.lastSeq ?? 0;
    await release(sCall);
    await waitTask(sId, (t) => t.state === 'done', `任务 S ${width} 完成`);
    const sDetail = await getTask(sId);
    const lastSeq = sDetail.execution!.lastSeq;
    expect(lastSeq).toBeGreaterThan(beforeSeq);
    const evPage = await api.get<EventsPage>(`/tasks/${sId}/execution/events?after=${beforeSeq}&limit=500`);
    const lastEvent = evPage.items[evPage.items.length - 1];
    await expect(drawerS.locator('.ant-table-tbody').getByText(`#${lastSeq}`, { exact: true }).first()).toBeVisible({
      timeout: 5000,
    });
    const stepLatency = Date.now() - lastEvent.at;
    expect(stepLatency, `步骤在线可见延迟 ${width}px`).toBeLessThanOrEqual(5000);
    await expect(drawerS.getByText('执行成功').first()).toBeVisible();
    latencies.push(`S${width}: 步骤在线 ${Math.max(0, stepLatency)}ms（事件 #${lastSeq}）`);
    console.log(`S ${width}px：步骤在线可见 ${stepLatency}ms（最后事件 #${lastSeq} ${lastEvent.kind}）`);
  }

  // ---- 5. 双窗口相反决定：仅一份生效，另一页 409 ----
  const workB = mkWork('managed-b');
  const bId = await submitSimple('双窗口决定', workB);
  await waitTask(bId, (t) => t.state === 'paused' && t.execution?.waitReason === 'approval', '任务 B 等待批准');
  const pageB1 = page;
  const pageB2 = await page.context().newPage();
  for (const p of [pageB1, pageB2]) {
    await p.setViewportSize({ width: 1440, height: 900 });
    await p.goto(`${baseURL}/tasks/${bId}`);
    await expect(
      p.getByRole('dialog', { name: new RegExp(`任务 #${bId}`) }).locator('[data-kind="approval"]'),
    ).toBeVisible({
      timeout: 10_000,
    });
  }
  const decisions: { page: number; status: number; body: string }[] = [];
  const watch = (p: Page, pageNo: number) => {
    p.on('response', (resp) => {
      if (resp.url().includes(`/tasks/${bId}/execution/interactions/`) && resp.request().method() === 'POST') {
        void resp.text().then((body) => decisions.push({ page: pageNo, status: resp.status(), body }));
      }
    });
  };
  watch(pageB1, 1);
  watch(pageB2, 2);
  const drawerB1 = pageB1.getByRole('dialog', { name: new RegExp(`任务 #${bId}`) });
  const drawerB2 = pageB2.getByRole('dialog', { name: new RegExp(`任务 #${bId}`) });
  await Promise.all([
    drawerB1.getByRole('button', { name: '批准一次' }).click(),
    drawerB2.getByRole('button', { name: named('拒绝') }).click(),
  ]);
  await waitFor(async () => (decisions.length >= 2 ? true : undefined), '两个窗口的决定响应', 15_000);
  const statuses = decisions.map((d) => d.status).sort((a, b) => a - b);
  expect(statuses, `应一份 202、一份 409：${JSON.stringify(decisions)}`).toEqual([202, 409]);
  const conflict = decisions.find((d) => d.status === 409)!;
  expect(conflict.body).toContain('version_conflict');
  await waitTask(bId, (t) => t.state === 'done', '任务 B 完成');
  const bEvents = await api.get<EventsPage>(`/tasks/${bId}/execution/events?after=0&limit=500`);
  const delivered = bEvents.items.filter((e) => e.summary.includes('已投递人工决定'));
  expect(delivered.length, `只应有一份决定生效：${JSON.stringify(bEvents.items)}`).toBe(1);
  const bFile = pathMod.join(workB, 'reports', 'b.md');
  const approvedWon = fs.existsSync(bFile);
  expect(delivered[0].summary).toContain(approvedWon ? 'approve_once' : 'deny');
  console.log(`双窗口：状态 ${JSON.stringify(statuses)}，生效=${delivered[0].summary}，文件存在=${approvedWon}`);
  await pageB2.close();

  // ---- 6. 只用键盘：从卡片打开、查阅差异、决定、关闭并恢复焦点 ----
  const workK = mkWork('managed-k');
  const kId = await submitSimple('K 键盘任务', workK);
  const firstPending = await waitTask(
    kId,
    (t) => t.state === 'paused' && t.execution?.waitReason === 'approval',
    '任务 K 第一次待批准',
  );
  const firstDigest = firstPending.execution!.pending[0].expectedDigest;
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`${baseURL}/tasks`);
  const cardK = page.locator(`.kanban-card[data-task-id="${kId}"]`);
  await expect(cardK).toBeVisible({ timeout: 10_000 });
  // 从页面开头按 Tab 到卡片标题按钮，回车打开抽屉。
  await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
  await focusByTab(page, (i) => i.tag === 'BUTTON' && i.text.includes(`#${kId}`));
  await page.keyboard.press('Enter');
  const drawerK = page.getByRole('dialog', { name: new RegExp(`任务 #${kId}`) });
  await expect(drawerK).toBeVisible({ timeout: 10_000 });
  const pendingK = drawerK.locator('[data-kind="approval"]');
  await expect(pendingK).toBeVisible({ timeout: 10_000 });
  await expect(pendingK.getByText('差异摘要（脱敏，不含原文）')).toBeVisible();
  await expect(drawerK.getByText('reports/k1.md', { exact: false }).first()).toBeVisible();
  await focusByTab(page, (i) => i.inDrawer && i.tag === 'BUTTON' && i.text === '批准一次');
  await page.keyboard.press('Enter');
  const secondPending = await waitFor(
    async () => {
      const t = await getTask(kId);
      const p = t.execution?.pending?.[0];
      return t.state === 'paused' && p && p.expectedDigest !== firstDigest ? t : undefined;
    },
    '任务 K 第二次待批准',
    20_000,
  );
  await expect(drawerK.getByText('reports/k2.md', { exact: false }).first()).toBeVisible({ timeout: 10_000 });
  // 焦点离开重渲染的旧按钮后，用 Tab 回到抽屉内的关闭按钮，再用 Esc 关闭。
  await focusByTab(page, (i) => i.inDrawer && i.tag === 'BUTTON');
  await page.keyboard.press('Escape');
  await expect(drawerK).toBeHidden({ timeout: 10_000 });
  const restored = await waitFor(
    async () => {
      const info = await page.evaluate(() => {
        const el = document.activeElement as HTMLElement | null;
        return { tag: el?.tagName ?? '', text: (el?.innerText ?? '').replace(/\s+/g, '') };
      });
      return info.tag === 'BUTTON' && info.text.includes(`#${kId}`) ? info : undefined;
    },
    '关闭后焦点回到卡片标题按钮',
    5_000,
  );
  expect(restored.tag).toBe('BUTTON');
  expect(restored.text).toContain(`#${kId}`);
  await expect(cardK).toBeVisible();
  console.log(
    `键盘流程：首次摘要 ${firstDigest.slice(0, 12)}… → 第二次 ${secondPending.execution!.pending[0].expectedDigest.slice(0, 12)}…，关闭后焦点=${restored.text}`,
  );
  await decideApprove(kId, 'e2e-k-second');
  await waitTask(kId, (t) => t.state === 'done', '任务 K 完成');

  // ---- 7. 合成标记与证据核对 ----
  const sseAll = sseSamples.join('\n');
  const cliText = cli.stdout + cli.stderr;
  for (const [name, text] of [
    ['服务器响应', serverSamples.join('\n')],
    ['SSE', sseAll],
    ['页面内容', await page.content()],
    ['页面正文', await page.locator('body').innerText()],
    ['CLI', cliText],
  ] as const) {
    expect(markerCount(text), `${name} 出现合成标记`).toBe(0);
  }
  const logPath = pathMod.join(e2eRoot, 'tgw.log');
  const logText = fs.existsSync(logPath) ? fs.readFileSync(logPath).toString('utf8') : '';
  expect(logText.length, '应能读到网关日志').toBeGreaterThan(0);
  expect(markerCount(logText), '网关日志出现合成标记').toBe(0);
  // 页面上肉眼可见的正文也不应出现访问凭据。
  expect(await page.locator('body').innerText()).not.toContain(SECRET_KEY);
  const evidenceScan = scanDirForMarkers(fs, pathMod, testInfo.outputDir);
  expect(evidenceScan.files, '应已保存截图与证据文件').toBeGreaterThan(0);
  expect(evidenceScan.hits, '截图或留存证据里出现合成标记').toBe(0);
  const evidence = {
    baseURL,
    taskA,
    cli: { status: cli.status, elapsedMs: cliElapsed, stdout: cli.stdout, stderr: cli.stderr, deepLink },
    latencies,
    decisions,
    evidenceScan,
    markerHits: 0,
    logBytes: logText.length,
  };
  fs.writeFileSync(testInfo.outputPath('t510-evidence.json'), JSON.stringify(evidence, null, 2));
  const rescan = scanDirForMarkers(fs, pathMod, testInfo.outputDir);
  expect(rescan.hits).toBe(0);
  console.log(`合成标记出现次数：HTTP/SSE/页面/CLI/日志/截图/证据 = 0（扫描证据文件 ${rescan.files} 个）`);
  console.log(`延迟汇总：${latencies.join('；')}`);
  console.log(`截图与证据目录：${testInfo.outputDir}`);
});
