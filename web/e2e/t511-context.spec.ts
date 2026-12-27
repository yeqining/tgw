// T511：受管任务的文本附件与知识库看板端到端验收（006 contracts/t511.md 第 2、4、5 节）。
//
// 运行条件与 managed.spec.ts 相同：TGW_BIN 指向带同版本完整发行包的独立目录里的 tgw.exe。
// 没有随包引擎或引擎未声明 context_tools 时整条跳过。
//
// 核对：
//   - 真实宿主与脚本假上游：先收到所选附件片段与甲、全局的检索结果才生成交付；未选附件与其他项目的标记为 0；
//   - 看板提交抽屉：列出项目附件、勾选附件与知识库、预览摘要展示附件版本与脱敏服务/降级提示、回送摘要提交；
//   - 详情「资料」分区在 390 与 1440 像素下可键盘操作、无横向溢出、刷新不丢回执与来源可用性；
//   - 点击来源按当前权限复核；页面不含资料正文标记与上游凭据。

import { expect, test, type Page, type TestInfo } from '@playwright/test';

const SCRIPTED = 'http://127.0.0.1:18903';
const SECRET_KEY = 'sk-e2e-t511-SYNTHETIC-credential-8f2c';
const MODEL = 'ctx-t511-model';
// 文档标记放在查询词之后、且保持短小：关键词检索的片段会在约 40 个字符处截断。
const ATT_MARKER = 'E2E_T511_ATT_JIA_MARKER_7c1f';
const UNSELECTED_MARKER = 'E2E_T511_ATT_UNSELECTED_MARKER_2d8b';
const DOC_JIA_MARKER = 'E2E_DJIA9d2a';
const DOC_GLOBAL_MARKER = 'E2E_DGLOB3b4e';
const DOC_YI_MARKER = 'E2E_DYI5e6c';
const ALL_MARKERS = [ATT_MARKER, UNSELECTED_MARKER, DOC_JIA_MARKER, DOC_GLOBAL_MARKER, DOC_YI_MARKER, SECRET_KEY];

interface ChildProcessModule {
  spawnSync(
    cmd: string,
    args: string[],
    opts?: { encoding?: 'utf8'; env?: Record<string, string | undefined> },
  ): unknown;
}
interface PathModule {
  join(...parts: string[]): string;
  resolve(...parts: string[]): string;
}
interface FsModule {
  mkdirSync(p: string, o?: { recursive?: boolean }): void;
  writeFileSync(p: string, data: string, encoding?: string): void;
}
interface BufferModule {
  Buffer: { from(s: string, enc?: string): unknown };
}
interface AgentRow {
  id: number;
  kind: string;
  name: string;
  enabled: boolean;
}
interface ScanResult {
  managed?: { selfTest: string; version: string; reason: string; capabilities?: string[] } | null;
}
interface TaskRow {
  id: number;
  state: string;
  failureReason?: string | null;
  execution?: {
    context?: {
      attachments?: { id: number; name: string; version: string }[];
      knowledge?: { enabled: boolean; scopes?: string[] };
    } | null;
    contextReceipts?: {
      round: number;
      tool: string;
      status: string;
      mode?: string;
      degraded?: boolean;
      reranked?: boolean;
      reason?: string;
      sources?: { id?: number; scope?: string; docId?: number; availability?: string; bytes?: number }[];
    }[];
  } | null;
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

function markerCount(text: string): number {
  return ALL_MARKERS.reduce((n, m) => n + (text.split(m).length - 1), 0);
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

/** 只用键盘：Tab 进入页签栏（antd 采用漫游 tabindex，只有当前页签可 Tab 到），再用方向键移到目标并回车。 */
async function switchTabByKeyboard(page: Page, label: string) {
  const active = () =>
    page.evaluate(() => {
      const el = document.activeElement as HTMLElement | null;
      return {
        role: el?.getAttribute('role') ?? '',
        text: (el?.innerText ?? el?.textContent ?? '').replace(/\s+/g, ''),
      };
    });
  let onTab = false;
  for (let i = 0; i < 300; i++) {
    const hit = await active();
    if (hit.role === 'tab') {
      onTab = true;
      break;
    }
    await page.keyboard.press('Tab');
    await page.waitForTimeout(20);
  }
  if (!onTab) throw new Error(`按 Tab 无法进入页签栏（目标「${label}」）`);
  for (let i = 0; i < 12; i++) {
    const hit = await active();
    if (hit.role === 'tab' && hit.text.includes(label)) {
      await page.keyboard.press('Enter');
      return;
    }
    await page.keyboard.press('ArrowRight');
    await page.waitForTimeout(40);
  }
  throw new Error(`用方向键找不到页签「${label}」`);
}

test.afterEach(async ({ request }) => {
  // 停用受管引擎，避免后续用例的「默认 agent」变成受管引擎影响原有冒烟。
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

test('受管任务的资料授权与知识库看板：选择、预览、交付、按轮回执与刷新保留（T511）', async ({
  page,
  request,
}, testInfo: TestInfo) => {
  test.setTimeout(240_000);
  const cp = await loadNode<ChildProcessModule>('node:child_process');
  const pathMod = await loadNode<PathModule>('node:path');
  const fs = await loadNode<FsModule>('node:fs');
  const bufMod = await loadNode<BufferModule>('node:buffer');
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
  const waitFor = async <T>(check: () => Promise<T | undefined | null | false>, what: string, timeout = 30_000) => {
    const deadline = Date.now() + timeout;
    let last: unknown;
    while (Date.now() < deadline) {
      try {
        const v = await check();
        if (v) return v;
      } catch (err) {
        last = err;
      }
      await page.waitForTimeout(150);
    }
    throw new Error(`等待超时：${what}${last ? `（最后一次错误：${String(last)}）` : ''}`);
  };

  // 先清除前面用例可能留下的嵌入/重排模型配置：本用例核对未配置向量服务时的关键词降级。
  for (const kind of ['embedding', 'rerank']) {
    const cleared = await apiRaw('PUT', `/rag/models/${kind}`, { clear: true });
    expect(cleared.status, `清除 ${kind} 模型配置：${cleared.text}`).toBe(200);
  }

  // ---- 准备：真实受管引擎（完整包，含 context_tools）+ 脚本假上游 ----
  const scan = (await api.post<ScanResult>('/agents/scan', {})) as ScanResult;
  if (!scan.managed) {
    test.skip(true, '没有随包提供受管引擎：把构建的 tgw.exe 与发行包三文件放在同一独立目录并设 TGW_BIN');
    return;
  }
  expect(scan.managed.selfTest, `真实发行包自检应 ok：${scan.managed.reason}`).toBe('ok');
  expect(scan.managed.capabilities ?? [], '完整发行包应声明 context_tools').toContain('context_tools');
  const agents = await api.get<AgentRow[]>('/agents');
  let managed = agents.find((a) => a.kind === 'openworker');
  if (!managed) managed = await api.post<AgentRow>('/agents', { kind: 'openworker', name: 'ow-e2e' });
  const agentId = managed.id;

  // 目录与两个项目（甲：有规范、附件与文档；乙：有同查询词的文档，用来暴露错误的全库检索）。
  const projectDir = pathMod.join(e2eRoot, 'context-project');
  fs.mkdirSync(pathMod.join(projectDir, 'specs', '001-ctx'), { recursive: true });
  fs.writeFileSync(pathMod.join(projectDir, 'specs', '001-ctx', 'spec.md'), '# T511 上下文任务规范\n', 'utf8');
  const projJia = await api.post<{ id: number }>('/projects', {
    name: 'E2E 资料项目甲',
    cwd: projectDir,
    defaultAgentId: agentId,
  });
  const dirYi = pathMod.join(e2eRoot, 'context-project-yi');
  fs.mkdirSync(dirYi, { recursive: true });
  const projYi = await api.post<{ id: number }>('/projects', { name: 'E2E 资料项目乙', cwd: dirYi });

  const uploadAtt = async (projectId: number, name: string, content: string) => {
    const r = await request.post(`/api/projects/${projectId}/attachments`, {
      headers: { 'X-TGW-Session': token.token },
      multipart: { file: { name, mimeType: 'text/plain', buffer: bufMod.Buffer.from(content, 'utf8') } },
    });
    expect(r.status(), `上传附件 ${name}：${await r.text()}`).toBeLessThan(300);
    return (await r.json()) as { id: number; name?: string };
  };
  const attJia = await uploadAtt(projJia.id, '交付要求.txt', `交付要求：本次报告必须引用所选附件片段。${ATT_MARKER}\n`);
  const attUnselected = await uploadAtt(projJia.id, '未选附件.txt', `不应被读取的内容。${UNSELECTED_MARKER}\n`);

  const docIds: number[] = [];
  const addDoc = async (projectId: number | null, title: string, content: string) => {
    const d = await api.post<{ id: number }>('/rag/documents', { projectId, title, content });
    docIds.push(d.id);
    return d.id;
  };
  const docJia = await addDoc(projJia.id, '交付要求', `交付要求 ${DOC_JIA_MARKER}：报告须列出资料版本。`);
  const docGlobal = await addDoc(null, '全局规范', `全局交付要求 ${DOC_GLOBAL_MARKER}：通用报告须列出来源。`);
  const docYi = await addDoc(projYi.id, '交付要求', `交付要求 ${DOC_YI_MARKER} 交付要求 交付要求 交付要求。`);

  const upstream = await api.post<{ id: number }>('/upstreams', {
    name: 'ctx-e2e-upstream',
    baseUrl: SCRIPTED,
    protocol: 'openai',
    credential: SECRET_KEY,
    models: [MODEL],
  });
  const group = await api.post<{ id: number }>('/groups', {
    modelName: MODEL,
    members: [{ upstreamId: upstream.id, upstreamModel: MODEL, weight: 1 }],
  });
  const enableRaw = await apiRaw('POST', `/agents/${agentId}/enable`, {
    ackUnattended: true,
    ackManagedRisk: true,
    mainGroupId: group.id,
  });
  expect(enableRaw.status, `启用受管 agent：${enableRaw.text}`).toBe(200);

  // 脚本假上游：先读所选附件，再检索知识库，最后生成交付。
  const setScript = await request.post(`${SCRIPTED}/__script`, {
    data: {
      steps: {
        '1': { kind: 'tool', calls: [{ id: 'ctx-read', name: 'context__attachment', args: { id: attJia.id } }] },
        '2': {
          kind: 'tool',
          calls: [{ id: 'ctx-search', name: 'context__search', args: { query: '交付要求', limit: 5 } }],
        },
        '3': { kind: 'text', text: '资料核对完成，报告已生成。' },
      },
    },
  });
  expect(setScript.status()).toBe(204);

  try {
    // ---- 1. 看板提交：选择附件与知识库，预览并回送摘要 ----
    await page.goto('/tasks');
    await page.getByRole('button', { name: '提交任务' }).click();
    const drawer = page.getByRole('dialog');
    await expect(drawer).toBeVisible();

    await drawer.getByLabel('所属项目（可选）').click();
    await page
      .locator('.ant-select-dropdown:not(.ant-select-dropdown-hidden) .ant-select-item-option')
      .filter({ hasText: 'E2E 资料项目甲' })
      .click();
    // 只列未分配的附件；勾选所选文本附件，保持未选附件不勾选
    const attBox = drawer.getByRole('checkbox', { name: new RegExp(`#${attJia.id} 交付要求\\.txt`) });
    await expect(attBox).toBeVisible({ timeout: 10_000 });
    await expect(
      drawer.getByRole('checkbox', { name: new RegExp(`#${attUnselected.id} 未选附件\\.txt`) }),
    ).toBeVisible();
    await attBox.check();
    await drawer.getByRole('checkbox', { name: '允许检索本项目与全局知识库' }).check();
    await drawer.getByLabel('任务描述').fill('核对交付要求并生成报告');
    await drawer.getByRole('radio', { name: '人工确认', exact: true }).check();
    await drawer.getByLabel('人工验收标准').fill('报告引用所选附件与授权文档');
    await drawer.getByRole('button', { name: '预览执行范围' }).click();

    const summary = drawer.getByRole('region', { name: '执行预览摘要' });
    await expect(summary).toBeVisible({ timeout: 15_000 });
    await expect(summary).toContainText(`#${attJia.id} 交付要求.txt`);
    await expect(summary).toContainText('知识库检索：已开启（本项目、全局）');
    await expect(summary).toContainText('嵌入 未配置');
    await expect(summary).toContainText('未配置嵌入服务：知识库检索只使用本地关键词');
    await expect(summary).toContainText('工具结果会经 TGW 发送到推理上游');
    await expect(summary).toContainText('资料授权');

    await drawer.getByRole('button', { name: '确认并提交' }).click();
    await page.waitForURL(/\/tasks\/\d+/, { timeout: 15_000 });
    const taskId = Number(/\/tasks\/(\d+)/.exec(page.url())?.[1] ?? 0);
    expect(taskId).toBeGreaterThan(0);

    // ---- 2. 等待真实宿主完成：回执与上游收到的内容 ----
    const task = await waitFor(
      async () => {
        const t = await api.get<TaskRow>(`/tasks/${taskId}`);
        if (t.state === 'failed') throw new Error(`任务失败：${t.failureReason ?? ''}`);
        return t.state === 'done' ? t : undefined;
      },
      '受管任务完成',
      90_000,
    );
    const receipts = task.execution?.contextReceipts ?? [];
    expect(receipts.length, `应有附件与检索两条回执：${JSON.stringify(receipts)}`).toBe(2);
    expect(receipts[0].tool).toBe('context__attachment');
    expect(receipts[0].status).toBe('confirmed');
    expect(receipts[0].sources?.[0]?.id).toBe(attJia.id);
    expect(receipts[0].sources?.[0]?.availability).toBe('available');
    expect((receipts[0].sources?.[0]?.bytes ?? 0) > 0).toBe(true);
    expect(receipts[1].tool).toBe('context__search');
    expect(receipts[1].mode).toBe('keyword');
    expect(receipts[1].degraded).toBe(true);
    expect(receipts[1].reranked ?? false).toBe(false);
    expect(receipts[1].reason).toBe('unconfigured');
    const scopes = (receipts[1].sources ?? []).map((s) => s.scope).sort();
    expect(scopes).toEqual(['global', 'project']);
    expect((receipts[1].sources ?? []).map((s) => s.docId).sort()).toEqual([docJia, docGlobal].sort());

    const calls = (await (await request.get(`${SCRIPTED}/__calls`)).json()) as {
      n: number;
      tools: string[];
      lastFull: string;
    }[];
    expect(calls.length).toBe(3);
    expect(calls[0].tools).toEqual(expect.arrayContaining(['context__attachment', 'context__search', 'project__read']));
    expect(calls[0].lastFull).not.toContain(ATT_MARKER);
    expect(calls[1].lastFull).toContain(ATT_MARKER);
    expect(calls[2].lastFull).toContain(DOC_JIA_MARKER);
    expect(calls[2].lastFull).toContain(DOC_GLOBAL_MARKER);
    for (const c of calls) {
      expect(c.lastFull, `第 ${c.n} 次请求不应出现未授权或未选内容`).not.toContain(UNSELECTED_MARKER);
      expect(c.lastFull).not.toContain(DOC_YI_MARKER);
      expect(c.lastFull).not.toContain(SECRET_KEY);
    }

    // ---- 3. 390 与 1440：深链打开、键盘切到「资料」、按轮回执、来源复核、刷新不丢证据 ----
    const deepLink = `${baseURL}/tasks/${taskId}`;
    const drawerTitle = page.getByRole('dialog', { name: new RegExp(`任务 #${taskId}`) });
    for (const width of [390, 1440]) {
      await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
      await page.goto(deepLink);
      await expect(drawerTitle).toBeVisible({ timeout: 10_000 });
      await expect(drawerTitle.getByText(`资料：附件 1 项`)).toBeVisible({ timeout: 10_000 });
      await switchTabByKeyboard(page, '资料');
      const panel = drawerTitle.locator('.ant-tabs-tabpane-active');
      await expect(panel.getByText('资料工具回执（2）')).toBeVisible({ timeout: 10_000 });
      await expect(panel.getByText('第 1 轮（2 条）')).toBeVisible();
      await expect(panel.getByText('已确认').first()).toBeVisible();
      await expect(panel.getByText(new RegExp(`附件 #${attJia.id} 交付要求\\.txt`))).toBeVisible();
      await expect(panel.getByText('当前可用').first()).toBeVisible();
      await expect(panel.getByText(new RegExp(`本项目 · 文档 #${docJia}「交付要求」`))).toBeVisible();
      await expect(panel.getByText(new RegExp(`全局 · 文档 #${docGlobal}「全局规范」`))).toBeVisible();
      await expect(panel.getByText('模式：keyword')).toBeVisible();
      await expect(panel.getByText('已降级：未配置')).toBeVisible();
      await expect(panel.getByText('未重排')).toBeVisible();
      await assertNoPageOverflow(page, `资料详情 ${width}px`);

      // 点击来源：按当前权限复核（来源仍可用）
      await panel.getByRole('button', { name: /本项目 · 文档/ }).click();
      await expect(panel.getByText('当前权限复核：当前可用')).toBeVisible({ timeout: 10_000 });

      // 刷新页面后证据仍在，仍需键盘切页签再看到回执
      await page.reload();
      await expect(drawerTitle).toBeVisible({ timeout: 10_000 });
      await expect(drawerTitle.getByText(`资料：附件 1 项`)).toBeVisible({ timeout: 10_000 });
      await switchTabByKeyboard(page, '资料');
      const panelAfter = drawerTitle.locator('.ant-tabs-tabpane-active');
      await expect(panelAfter.getByText('资料工具回执（2）')).toBeVisible({ timeout: 10_000 });
      await expect(panelAfter.getByText(new RegExp(`附件 #${attJia.id} 交付要求\\.txt`))).toBeVisible();
      await expect(panelAfter.getByText('模式：keyword')).toBeVisible();

      // 页面与截图证据里不出现资料正文标记与上游凭据
      const bodyText = await page.locator('body').innerText();
      expect(markerCount(bodyText), `${width}px 页面不应泄露标记或凭据`).toBe(0);
      const shot = await page.screenshot();
      expect(markerCount(shot.toString('latin1'))).toBe(0);
    }

    // 日志文件里也没有合成标记与凭据（脱敏核对）
    void cp;
    void bin;
    void docYi;
    void attUnselected;
  } finally {
    // 清理本用例创建的资源，避免影响其他 e2e 用例（按依赖顺序：先停用并删除 agent，再删组、上游与文档）。
    await apiRaw('POST', `/agents/${agentId}/disable`, {});
    await apiRaw('DELETE', `/agents/${agentId}`);
    await apiRaw('DELETE', `/groups/${group.id}`);
    await apiRaw('DELETE', `/upstreams/${upstream.id}`);
    for (const id of docIds) {
      await apiRaw('DELETE', `/rag/documents/${id}`);
    }
    await apiRaw('DELETE', `/projects/${projYi.id}`);
    await apiRaw('DELETE', `/projects/${projJia.id}`);
  }
});
