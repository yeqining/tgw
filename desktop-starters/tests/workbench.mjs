// v0.5 发布核对。真实网关 + 冻结侧车，空数据根、临时端口、合成上游，全程不取用户配置。
// TGW_BIN 指向旁边带 workbench/ 的网关。--browser 用系统浏览器，--desktop 用 TGW_SMOKE_APP。
import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { randomUUID } from 'node:crypto';
import { once } from 'node:events';
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { setTimeout as wait } from 'node:timers/promises';
import { startGateway } from '../electron/gateway.mjs';

const root = resolve(import.meta.dirname, '../..');
const desktop = process.argv.includes('--desktop');
const browser = process.argv.includes('--browser');
const exe = resolve(process.env.TGW_BIN || join(root, 'dist/v0.5/tgw.exe'));
const home = mkdtempSync(join(tmpdir(), '任务工作台 复核-'));
const model = 'local-test';
const marker = randomUUID();
const exerciseFailover = process.argv.includes('--switch');
const attempts = [];
const receivedAnswers = [];
let questionOffered;
const upstream = createServer(async (req, res) => {
  let raw = '';
  for await (const chunk of req) raw += chunk;
  if (req.method !== 'POST' || !req.url.endsWith('/chat/completions')) {
    res.writeHead(404).end();
    return;
  }
  const body = JSON.parse(raw);
  const last = JSON.stringify(body.messages.filter((m) => m.role === 'user').at(-1));
  if (exerciseFailover && last.includes('LOCAL_CHAT')) {
    attempts.push(req.url);
    if (attempts.length === 1) {
      count++;
      res.writeHead(503, { 'Content-Type': 'application/json' }).end(JSON.stringify({
        error: { type: 'server_error', message: 'fixture unavailable' },
      }));
      return;
    }
  }
  const slow = last.includes('WAIT_OUTPUT');
  const content = slow ? 'STARTED_STREAM' : last.includes('FOLLOWUP') ? 'ANSWER_TWO' : 'ANSWER_ONE';
  count++;
  const isQuestion = last.includes('ASK_HUMAN_');
  const replies = body.messages.filter((m) => m.role === 'tool');
  const ask = isQuestion && !replies.length;
  if (ask) questionOffered = Boolean(body.tools?.some((t) => t.function?.name === 'ask_user'));
  if (isQuestion && replies.length) receivedAnswers.push(JSON.stringify(replies).includes('LOCAL_REPLY'));
  const call = { id: 'call_local_question', type: 'function',
    function: { name: 'ask_user', arguments: JSON.stringify({ question: '使用哪个名称？' }) } };
  const reply = ask ? { role: 'assistant', content: null, tool_calls: [call] } : { role: 'assistant', content };
  const finish = ask ? 'tool_calls' : 'stop';
  if (slow) slowStarted = true;
  const base = { id: 'chatcmpl-loop', model: body.model, created: Math.floor(Date.now() / 1000) };
  const usage = { prompt_tokens: 8, completion_tokens: 4, total_tokens: 12 };
  if (!body.stream) {
    if (slow) await Promise.race([once(res, 'close'), wait(15000, null, { ref: false })]);
    if (res.destroyed) return;
    res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({
      ...base, object: 'chat.completion', usage,
      choices: [{ index: 0, message: reply, finish_reason: finish }],
    }));
    return;
  }
  res.writeHead(200, { 'Content-Type': 'text/event-stream' });
  const send = (delta, finish_reason = null) => {
    const data = { ...base, object: 'chat.completion.chunk', choices: [{ index: 0, delta, finish_reason }] };
    res.write('data: ' + JSON.stringify(data) + '\n\n');
  };
  send(ask ? { role: 'assistant', tool_calls: [{ ...call, index: 0 }] } : reply);
  if (slow) {
    await Promise.race([once(res, 'close'), wait(15000, null, { ref: false })]);
    if (res.destroyed) return;
    send({ content: 'MISSED_STOP' });
  }
  send({}, finish);
  res.end('data: ' + JSON.stringify({ ...base, object: 'chat.completion.chunk', usage, choices: [] }) + '\n\ndata: [DONE]\n\n');
});
let count = 0, slowStarted = false;
let host, app, client, page, origin, token, group;
const listen = async (server) => {
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  return server.address().port;
};
async function api(path, data, status, method = data === undefined ? 'GET' : 'POST') {
  const response = await fetch(origin + '/api' + path, {
    method, headers: { 'X-TGW-Session': token || '', 'Content-Type': 'application/json' },
    body: data === undefined ? undefined : JSON.stringify(data), signal: AbortSignal.timeout(60000),
  });
  const text = await response.text();
  const out = text ? JSON.parse(text) : {};
  if (status ? response.status !== status : !response.ok) {
    throw new Error(method + ' ' + path + ' HTTP ' + response.status + ' ' + (out.error?.code || '') + ' ' + (out.error?.message || ''));
  }
  return out;
}
const wb = (path, ...args) => api('/workbench' + path, ...args);
const task = (id) => wb('/tasks/' + id);
const post = (id, op, args, code) => wb('/tasks/' + id + '/' + op, args, code);
const instant = (requestId, extra = {}) => ({
  requestId, kind: 'instant', instruction: 'Reply once ' + requestId, confirm: true, ...extra,
});
async function poll(get, accept, ms = 45000) {
  const until = Date.now() + ms;
  let v;
  do {
    v = await get();
    if (accept(v)) return v;
    await wait(160);
  } while (Date.now() < until);
  throw new Error('等待超时 ' + [v?.taskId, v?.state, v?.blockedReason, v?.status, v?.code].join(' '));
}
const review = (id) => poll(() => task(id), (v) => {
  if (v.state === 'failed') throw new Error(id + ' 执行失败 ' + v.error?.slice(0, 150));
  return v.state === 'waiting_review' &&
    (v.acceptanceMode === 'manual' || v.acceptance?.state !== 'pending');
});
// CLI 重发期间同一事件循环还要响应假上游，不能同步阻塞。
const runProcess = promisify(execFile);
const cli = async (...args) => {
  const { stdout } = await runProcess(exe, ['task', ...args, '--json', '--url', origin],
    { encoding: 'utf8', cwd: home, timeout: 30000, windowsHide: true });
  return JSON.parse(stdout);
};
async function start() {
  const probe = createServer();
  const port = await listen(probe);
  await new Promise((done) => probe.close(done));
  process.env.TGW_DESKTOP_HOME = home;
  process.env.TGW_DESKTOP_PORT = String(port);
  if (desktop || browser) {
    const pw = createRequire(join(root, 'web/package.json'))('playwright/test');
    if (desktop) {
      assert.ok(process.env.TGW_SMOKE_APP, '需要 TGW_SMOKE_APP 指向解包版桌面应用');
      app = await pw._electron.launch({ executablePath: resolve(process.env.TGW_SMOKE_APP),
        args: ['--user-data-dir=' + join(home, 'profile')], env: { ...process.env }, timeout: 60000 });
      page = await app.firstWindow();
      await page.getByRole('navigation', { name: '桌面快捷操作' }).waitFor();
      origin = new URL(page.url()).origin;
    } else {
      client = await pw.chromium.launch({ channel: process.env.TGW_E2E_CHANNEL || undefined });
      page = await client.newPage();
    }
  }
  if (!desktop) {
    host = startGateway(exe, () => console.error('网关意外退出'));
    origin = await host.origin;
  }
  assert.equal(origin, 'http://127.0.0.1:' + port);
  token = (await api('/session')).token;
  assert.ok((await wb('')).components.ok);
}
async function stop() {
  if (client) await client.close();
  if (app) {
    const closed = app.waitForEvent('close', { timeout: 35000 });
    await app.evaluate(({ dialog, BrowserWindow }) => {
      dialog.showMessageBox = async () => ({ response: 1 });
      BrowserWindow.getAllWindows()[0].close();
    });
    await closed;
  }
  if (host) await host.stop();
  host = app = client = page = undefined;
}
async function enable() {
  let status = await wb('');
  if (status.state === 'starting') {
    status = await poll(() => wb(''), (v) => v.state !== 'starting');
  }
  for (let attempt = 0; status.state !== 'ready' && attempt < 3; attempt++) {
    try {
      await wb('/enable', { confirm: true, groupId: group.id });
      status = await wb('');
    } catch (e) {
      if (!e.message.includes('not_ready')) throw e;
      console.log('冷启动未就绪，按契约重试');
      status = await wb('');
    }
  }
  assert.equal(status.state, 'ready');
  return status;
}
async function repeat(label, submit) {
  const ids = new Set();
  for (let i = 0; i < 10; i++) ids.add(await submit());
  assert.equal(ids.size, 1, label);
  const [id] = ids;
  assert.ok(id);
  console.log('SC-704', label, '10 次重发，唯一结果', ids.size);
  return id;
}
async function protocols(key) {
  const n = count;
  for (const protocol of ['chat/completions', 'messages', 'responses']) {
    const body = protocol === 'responses' ? { model, input: 'probe' } :
      { model, max_tokens: 32, messages: [{ role: 'user', content: 'probe' }] };
    const response = await fetch(origin + '/v1/' + protocol, {
      method: 'POST', headers: { Authorization: 'Bearer ' + key, 'Content-Type': 'application/json',
        'anthropic-version': '2023-06-01', 'x-api-key': key }, body: JSON.stringify(body),
    });
    assert.equal(response.status, 200, protocol);
    assert.ok((await response.text()).includes('ANSWER_ONE'), protocol);
  }
  assert.equal(count - n, 3);
  console.log('SC-701/714 停用后 Chat、Messages、Responses 各 1 次成功');
}
async function exerciseTasks() {
  const id = await repeat('即时任务', async () => (await wb('/plans', instant('manual'))).taskId);
  const seen = await review(id);
  assert.equal(seen.budget.used.requests, 1);
  assert.equal((await api('/calls?workbenchTask=' + id + '&workbenchRound=1')).total, 1);
  const n = count;
  const check = await post(id, 'acceptance', { action: 'rerun', round: 1 });
  assert.equal(check.acceptance.state, 'passed', JSON.stringify(check.checks));
  assert.equal(count, n);
  await post(id, 'acceptance', { action: 'confirm', version: 1 }, 409);
  await post(id, 'acceptance', { action: 'reject', version: check.acceptance.version, reason: '重做' });
  const args = { requestId: 'again', round: 1, reason: '补充结果' };
  assert.equal((await post(id, 'rework', args)).round, 2);
  assert.equal((await post(id, 'rework', args)).round, 2);
  const reworked = await review(id);
  assert.equal(reworked.round, 2);
  assert.equal((await api('/calls?workbenchTask=' + id + '&workbenchRound=2')).total, 1);
  await confirm(reworked);
  console.log('SC-702/711 手动验收，重检新增推理 0，版本过期 409，退回后重复返工新增 1 轮，归属各 1 次');
  const cid = await repeat('CLI', async () => (await cli('submit', 'CLI', '--no-spec', '--request-id', 'cli-test',
    '--budget-model', '2', '--budget-tool', '4')).taskId);
  const fromCli = await review(cid);
  assert.deepEqual(fromCli.budget.limit, { requests: 2, tools: 4, checks: 3 });
  assert.equal(JSON.stringify(await cli('show', cid)).includes(cid), true);
  await confirm(fromCli);
  const due = Date.now() + 4000;
  const plan = await wb('/plans', instant('timer', { kind: 'once', onceAt: new Date(due).toISOString(), tz: 'UTC' }));
  const findPlan = async () => (await wb('/plans')).items.find((v) => v.planId === plan.planId);
  const fired = await poll(findPlan, (v) => v?.lastTaskId, 41000);
  const delay = (await task(fired.lastTaskId)).createdAt - due;
  assert.ok(delay >= 0 && delay <= 35000, String(delay));
  const scheduled = await review(fired.lastTaskId);
  assert.equal((await api('/calls?workbenchTask=' + scheduled.taskId)).total, 1);
  await confirm(scheduled);
  await wb('/plans/' + plan.planId, undefined, 204, 'DELETE');
  assert.equal((await task(scheduled.taskId)).state, 'done');
  console.log('SC-705 到期入队', delay, 'ms，删除后原任务可查');
  const cron = await wb('/plans', instant('cron', { kind: 'cron', cron: '0 0 1 1 *', tz: 'UTC' }));
  const run = () => wb('/plans/' + cron.planId + '/run', { requestId: 'run', version: 1 });
  const rid = await repeat('立即运行', async () => (await run()).taskId);
  const existing = await wb('/plans/' + cron.planId + '/run', { requestId: 'another' });
  assert.equal(existing.taskId, rid);
  assert.equal(existing.existing, true);
  await confirm(await review(rid));
  const editPlan = (fields) => wb('/plans/' + cron.planId, fields, 200, 'PATCH');
  const current = (await wb('/plans')).items.find((v) => v.planId === cron.planId);
  const paused = await editPlan({ version: current.version, enabled: false });
  assert.equal(paused.enabled, false);
  assert.equal(paused.nextRunAt, null);
  const resumed = await editPlan({ version: paused.version, enabled: true, instruction: '更新计划' });
  assert.equal(resumed.enabled, true);
  assert.ok(resumed.nextRunAt > Date.now());
  assert.equal((await task(rid)).state, 'done');
  console.log('SC-705 周期计划重叠新增 0，暂停、修改与恢复后保留原历史');
  for (const mode of ['auto', 'both']) {
    const test = await wb('/plans', instant(mode, { acceptance: { mode, requiredFiles: ['out.txt'] } }));
    const view = await review(test.taskId);
    const before = count;
    const rerun = () => post(view.taskId, 'acceptance', { action: 'rerun', round: 1 });
    assert.equal((await rerun()).acceptance.state, 'failed');
    // 临时交付物由测试夹具写入，不在工作区之外创建文件。
    assert.ok(resolve(view.workdir).startsWith(home + '\\') || resolve(view.workdir).startsWith(home + '/'));
    const file = join(view.workdir, 'out.txt');
    writeFileSync(file, 'first');
    const ok = await rerun();
    assert.equal(ok.acceptance.state, 'passed');
    assert.equal(ok.task.state, mode === 'auto' ? 'done' : 'waiting_review');
    if (mode === 'both') {
      writeFileSync(file, 'second');
      await post(view.taskId, 'acceptance', { action: 'confirm', version: ok.acceptance.version }, 409);
      await confirm((await rerun()).task);
    }
    assert.equal(count, before);
    console.log('SC-711', mode, '缺件失败、补齐后通过，仅重检新增推理 0');
  }
  return id;
}
async function confirm(v) {
  const result = await post(v.taskId, 'acceptance', { action: 'confirm', round: v.round, version: v.acceptance.version });
  assert.equal(result.task.state, 'done');
}

try {
  const port = await listen(upstream);
  await start();
  const up = await api('/upstreams', {
    name: 'loopback', baseUrl: 'http://127.0.0.1:' + port, protocol: 'openai', credential: marker, models: ['probe'],
  });
  const members = [{ upstreamId: up.id, upstreamModel: 'probe', weight: 1 }];
  if (exerciseFailover) {
    const other = await api('/upstreams', {
      name: 'backup', baseUrl: 'http://127.0.0.1:' + port + '/backup',
      protocol: 'openai', credential: marker, models: ['probe'],
    });
    members.push({ upstreamId: other.id, upstreamModel: 'probe', weight: 1 });
  }
  group = await api('/groups', { modelName: model, note: '仅本机', members });
  const { key } = await api('/keys', { name: 'local', groupIds: [group.id] });
  assert.ok(key);
  assert.equal(count, 0);
  const status = await enable();
  assert.equal(count, 0);
  console.log('SC-701 全新工作区启用，额外推理 0');
  let id;
  if (page) id = await uiRoundTrip();
  else if (process.argv.includes('--projects')) id = await projects();
  else if (process.argv.includes('--questions')) id = await exerciseQuestions();
  else if (process.argv.includes('--measure')) id = await measure();
  else if (process.argv.includes('--interrupt')) id = await interruptClaimed();
  else if (process.argv.includes('--presets')) id = await testPresets();
  else {
    id = await exerciseTasks();
    if (process.argv.includes('--all')) {
      await projects();
      await testPresets();
    }
  }
  await wb('/disable', {}, 202);
  await wb('/plans', instant('refused'), 503);
  await protocols(key);
  const n = count;
  const state = join(home, '.tgw', 'workbench');
  const files = readdirSync(state, { recursive: true, withFileTypes: true }).filter((file) => file.isFile());
  assert.ok(files.length > 0);
  for (const file of files) {
    const data = readFileSync(join(file.parentPath, file.name));
    assert.ok(!data.includes(marker) && !data.includes(key), '侧车目录包含合成凭据');
  }
  console.log('SC-716 工作台状态目录', files.length, '个文件，合成上游与客户端凭据命中 0');
  assert.equal((await enable()).key.id, status.key.id);
  assert.equal((await task(id)).state, 'done');
  assert.equal(count, n);
  await stop();
  await start();
  await enable();
  assert.equal((await task(id)).state, 'done');
  assert.ok(JSON.stringify(await cli('show', id)).includes(id));
  assert.equal(count, n);
  if (page) await openTask(id);
  console.log('SC-712/714 重新启用与退出重开后原任务可查，新增执行 0');
} finally {
  try { await stop(); } finally {
    upstream.closeAllConnections();
    upstream.close();
    rmSync(home, { recursive: true, force: true, maxRetries: 5, retryDelay: 300 });
  }
}

async function uiRoundTrip() {
  const bad = new Set();
  const sockets = [];
  page.on('request', (req) => {
    const u = new URL(req.url());
    if (['http:', 'https:'].includes(u.protocol) && u.origin !== origin) bad.add('非同源');
    if (req.headers()['x-openworker-token']) bad.add('侧车令牌');
  });
  page.on('websocket', (ws) => {
    const u = new URL(ws.url());
    if (u.protocol !== 'ws:' || u.host !== new URL(origin).host || !u.pathname.startsWith('/workbench/ws/')) bad.add('WS');
    sockets.push(u.pathname);
  });
  await page.goto(origin + '/workbench/');
  await page.getByTestId('tgw-brand').first().waitFor();
  assert.equal(await page.title(), 'TGW 任务工作台');
  assert.equal(await page.locator('html').getAttribute('lang'), 'zh-CN');
  const send = async (q, a) => {
    await page.locator('textarea').first().fill(q);
    await page.locator('button[aria-label="发送"]').first().click();
    if (!a) return;
    await page.getByText(a, { exact: false }).first().waitFor({ timeout: 45000 });
  };
  await send('LOCAL_CHAT', 'ANSWER_ONE');
  const session = new URL(page.url()).hash;
  assert.match(session, /^#\/s\//);
  if (exerciseFailover) {
    const filter = '?workbenchSession=' + encodeURIComponent(decodeURIComponent(session.slice(4)));
    const records = await poll(
      () => api('/calls' + filter),
      (v) => v.items.some((call) => call.switched && call.httpStatus === 200),
      8000,
    );
    assert.equal(new Set(attempts).size, 2);
    // 同一会话可能另有标题生成等独立调用。按请求号核对切换记录和两次实际尝试。
    const switched = records.items.filter((c) => c.switched);
    assert.equal(switched.length, 1);
    const record = await api('/calls/' + switched[0].requestId);
    assert.equal(record.workbenchSession, decodeURIComponent(session.slice(4)));
    assert.equal(record.httpStatus, 200);
    assert.equal(record.attemptCount, 2);
    assert.equal(new Set(record.attempts.map((a) => a.upstreamId)).size, 2);
    console.log('SC-702/703 对话输出前切换，1 条切换记录、2 个不同上游，最终 200');
  }
  await send('WAIT_OUTPUT');
  await poll(() => slowStarted, Boolean, 12000);
  await page.getByRole('button', { name: /停止/ }).first().click();
  await send('FOLLOWUP', 'ANSWER_TWO');
  assert.equal(new URL(page.url()).hash, session);
  await page.reload();
  await page.getByText('ANSWER_TWO', { exact: false }).first().waitFor();
  const text = await page.locator('body').innerText();
  assert.ok(text.includes('ANSWER_ONE'));
  assert.ok(!/MISSED_STOP|OpenWorker/i.test(text) && !text.includes(marker));
  await page.getByTestId('account-row').first().click();
  await page.getByText('返回网关管理').first().click();
  await page.waitForURL((u) => u.origin === origin && !u.pathname.startsWith('/workbench/'));
  assert.ok(sockets.length > 0);
  assert.deepEqual([...bad], []);
  console.log('SC-701/717', desktop ? '桌面' : '浏览器', '提问、停止、追问、回看、返回，同源 WS', sockets.length);
  const { taskId } = await wb('/plans', instant('ui-task'));
  const initial = await review(taskId);
  await openTask(taskId);
  if (browser) {
    const panel = page.url();
    async function act(name, check) {
      await page.getByTestId('tgw-action-' + name).click();
      await poll(() => task(taskId), check, 12000);
      assert.equal(page.url(), panel);
    }
    await page.getByTestId('tgw-priority-select').selectOption('high');
    await act('priority', (v) => v.priority === 'high');
    await act('budget-append', (v) => v.budget.limit.requests > initial.budget.limit.requests);
    await act('rerun', (v) => v.acceptance.state === 'passed');
    await page.getByTestId('tgw-reject-reason').fill('核对交付');
    await act('reject', (v) => v.acceptance.state === 'rejected');
    await page.getByTestId('tgw-rework-reason').fill('补充结果');
    await act('rework', (v) => v.round === 2);
    await review(taskId);
    await page.reload();
    await page.getByTestId('tgw-task-id').waitFor();
    assert.equal(page.url(), panel);
    console.log('SC-711 任务面板优先级、追加预算、重检、退回、返工与刷新定位通过');
  }
  await page.getByTestId('tgw-action-confirm').click();
  await poll(() => task(taskId), (v) => v.state === 'done');
  assert.ok(JSON.stringify(await cli('show', taskId)).includes(taskId));
  assert.deepEqual([...bad], []);
  console.log('SC-712 工作台打开任务并确认，与 CLI 一致');
  return taskId;
}
async function openTask(id) {
  await page.goto(origin + '/workbench/#/task/' + id);
  const title = page.getByTestId('tgw-task-id');
  await title.waitFor();
  assert.ok((await title.innerText()).includes(id));
  assert.equal(await title.count(), 1);
}

// 真正中断已领取的一次性任务。只允许操作本次脚本下、路径完全相符的唯一侧车。
async function interruptClaimed() {
  assert.equal(process.platform, 'win32', '--interrupt 需要 Windows 和 PowerShell 7');
  const due = new Date(Date.now() + 4000).toISOString();
  const plan = await wb('/plans', instant('WAIT_OUTPUT', { kind: 'once', onceAt: due, tz: 'UTC' }));
  await poll(() => slowStarted, Boolean, 55000);
  const current = (await wb('/plans')).items.find((item) => item.planId === plan.planId);
  const id = current.lastTaskId;
  const active = await task(id);
  assert.equal(active.state, 'running');
  const requests = count;
  assert.equal(requests, 1);
  await runProcess('pwsh', ['-NoProfile', '-NonInteractive', '-Command', `
    $ErrorActionPreference = 'Stop'
    $rootId = [int]$env:TGW_TEST_PARENT
    $hosts = @(Get-CimInstance Win32_Process -Filter "ParentProcessId=$rootId" |
        Where-Object { $_.ExecutablePath -eq $env:TGW_TEST_SERVER })
    if ($hosts.Count -ne 1) { throw '无法确认本次测试独占的网关' }
    $children = @(Get-CimInstance Win32_Process -Filter "ParentProcessId=$($hosts[0].ProcessId)" |
        Where-Object { $_.ExecutablePath -eq $env:TGW_TEST_SIDECAR })
    if ($children.Count -ne 1) { throw '无法确认本次测试独占的侧车' }
    $target = Get-Process -Id $children[0].ProcessId
    if ($target.Path -ne $env:TGW_TEST_SIDECAR -or $target.Parent.Id -ne $hosts[0].ProcessId) {
        throw '进程身份已变化'
    }
    $target.Kill()
    if (-not $target.WaitForExit(5000)) { throw '侧车未退出' }
  `], {
    windowsHide: true, timeout: 12000,
    env: { ...process.env, TGW_TEST_PARENT: String(process.pid), TGW_TEST_SERVER: exe,
      TGW_TEST_SIDECAR: resolve(exe, '../workbench/openworker-server.exe') },
  });
  await poll(() => wb(''), (status) => status.state === 'error', 10000);
  await enable();
  const recovered = await task(id);
  assert.equal(recovered.state, 'waiting_pending');
  assert.equal(recovered.blockedReason, 'recovery_unconfirmed');
  assert.equal(recovered.needsAction, true);
  assert.equal(recovered.round, active.round);
  const after = (await wb('/plans')).items.find((item) => item.planId === plan.planId);
  assert.equal(after.lastTaskId, id);
  assert.equal(after.runCount, 1);
  assert.equal(count, requests);
  assert.equal((await api('/calls?workbenchTask=' + id)).total, 1);
  await post(id, 'cancel', { requestId: 'cancel-recovered' });
  console.log('SC-705/709 到期领取后中断，重启进入待核对，原计划领取 1 次、推理重放 0 次');
  const done = await wb('/plans', instant('after-recovery'));
  await confirm(await review(done.taskId));
  return done.taskId;
}

async function exerciseQuestions() {
  let lastId;
  for (const kind of ['instant', 'once']) {
    const plan = await wb('/plans', instant('ASK_HUMAN_' + kind, kind === 'once'
      ? { kind, onceAt: new Date(Date.now() + 4000).toISOString(), tz: 'UTC' } : {}));
    const id = plan.taskId || (await poll(async () =>
      (await wb('/plans')).items.find((row) => row.planId === plan.planId), (v) => v?.lastTaskId, 42000)).lastTaskId;
    const pending = async () => (await wb('/tasks?needsAction=1')).pendingDecisions.find((v) => v.taskId === id);
    const item = await poll(pending, (v) => {
      assert.notEqual(questionOffered, false, '本轮任务未提供提问工具');
      return Boolean(v);
    });
    assert.equal(questionOffered, true);
    questionOffered = undefined;
    assert.equal(item.action, 'question');
    assert.equal(item.round, 1);
    const decision = { inboxItemId: item.inboxItemId, version: item.version, decision: 'answer', answer: 'LOCAL_REPLY' };
    await post(id, 'decisions', { ...decision, version: item.version + 1 }, 409);
    assert.equal((await pending()).inboxItemId, item.inboxItemId);
    assert.equal(receivedAnswers.length, 0);
    const deny = { inboxItemId: item.inboxItemId, version: item.version, decision: 'deny' };
    await post(id, 'decisions', kind === 'instant' ? decision : deny, 200);
    await post(id, 'decisions', kind === 'instant' ? deny : decision, 409);
    await confirm(await review(id));
    assert.deepEqual(receivedAnswers.splice(0), [kind === 'instant']);
    assert.equal(await pending(), undefined);
    console.log('SC-708', kind, '提问待办 1 条，旧版本和重复决定均为 409，生效 1 次');
    lastId = id;
  }
  return lastId;
}

async function measure() {
  const times = [];
  const ids = new Set();
  let maxVisible = 0;
  for (let i = 0; i < 100; i++) {
    const before = performance.now();
    const { taskId } = await wb('/plans', instant('measure-' + i));
    times.push(performance.now() - before);
    assert.ok(taskId);
    ids.add(taskId);
    const change = performance.now();
    await post(taskId, 'cancel', { requestId: 'cancel-' + i });
    await poll(() => task(taskId), (t) => t.state === 'cancelled', 5000);
    maxVisible = Math.max(maxVisible, performance.now() - change);
    if ((i + 1) % 20 === 0) console.log('已核对', i + 1, '次提交与取消');
  }
  assert.equal(ids.size, 100);
  const p95 = times.sort((a, b) => a - b)[94];
  console.log('SC-704 提交 100 次 P95', p95.toFixed(1), 'ms，取消至 API 可见最多', maxVisible.toFixed(1), 'ms');
  assert.ok(p95 <= 2000 && maxVisible <= 5000);
  const { taskId } = await wb('/plans', instant('complete'));
  await confirm(await review(taskId));
  return taskId;
}

async function projects() {
  const cwd = join(home, '临时项目');
  mkdirSync(cwd);
  const project = await api('/projects', { name: '四项依赖', cwd }, 201);
  const base = '/projects/' + project.id;
  const specRequest = { mode: 'generate', title: '登录', requirement: '支持登录', requestId: 'spec-once' };
  let spec;
  const specId = await repeat('规范', async () => {
    spec = await api(base + '/specs', specRequest, 202);
    return spec.id;
  });
  const path = base + '/specs/' + specId;
  const first = await review(spec.workbenchTaskRef);
  const dir = resolve(cwd, spec.specDir);
  assert.ok(dir.startsWith(cwd + '\\') || dir.startsWith(cwd + '/'));
  mkdirSync(dir, { recursive: true });
  // 假模型只回文本，夹具单独准备交付物，验证真实的状态回填、修订、拆分与依赖。
  writeFileSync(join(dir, 'spec.md'), '# 登录\n');
  writeFileSync(join(dir, 'plan.md'), '# 计划\n');
  writeFileSync(join(dir, 'tasks.md'), '# 任务\n\n## Phase 1: 基础\n- [ ] T001 实现登录接口\n- [ ] T002 补充登录测试\n');
  await confirm(first);
  assert.equal((await api(path)).status, 'reviewing');
  const revision = await api(path + '/revise', { feedback: '补充退出登录' }, 202);
  assert.equal(revision.version, 2);
  const second = await review(revision.workbenchTaskRef);
  writeFileSync(join(dir, 'spec.md'), '# 登录和退出\n');
  await confirm(second);
  assert.equal((await api(path)).status, 'reviewing');
  await api(path + '/confirm', {});
  const drafts = await api(path + '/generate-queue', {}, 201);
  assert.equal(drafts.items.length, 2);
  console.log('SC-710 真实规范任务与修订、确认、拆出 2 项，三份交付文件由夹具提供');
  const draft = async (title, dependsOn = []) => (await api(base + '/drafts', {
    title, prompt: '完成 ' + title, dependsOn, noSpec: true, priority: 'medium',
    acceptance: { mode: 'manual', criteria: ['结论正确'] },
  }, 201)).id;
  const a = await draft('A');
  const b = await draft('B', [a]);
  const c = await draft('C');
  const d = await draft('D', [b, c]);
  const dispatch = (requestId, draftIds, code) => wb('/drafts/dispatch', { requestId, draftIds, confirm: true }, code);
  const size = async () => (await wb('/tasks')).tasks.length;
  const len = await size();
  await dispatch('bad-batch', [d], 409);
  assert.equal(await size(), len);
  let results;
  await repeat('批次', async () => {
    const { items } = await dispatch('four', [a, b, c, d]);
    results = Object.fromEntries(items.map((it) => [it.draftId, it.workbenchTaskRef]));
    return JSON.stringify(results);
  });
  assert.equal(await size(), len + 4);
  const [A, B, C, D] = [a, b, c, d].map((key) => results[key]);
  assert.equal(new Set([A, B, C, D]).size, 4);
  const blocked = async (id) => assert.equal((await task(id)).state, 'waiting_dep');
  await blocked(B);
  await blocked(D);
  await confirm(await review(C));
  await blocked(B);
  await blocked(D);
  const toReject = await review(A);
  await post(A, 'acceptance', { action: 'reject', version: toReject.acceptance.version, reason: '补充' });
  await blocked(B);
  await post(A, 'rework', { requestId: 'redo-A', round: 1, reason: '修订' });
  await blocked(B);
  await confirm(await review(A));
  await blocked(D);
  await confirm(await review(B));
  await confirm(await review(D));
  console.log('SC-710 非法批次新增 0，四项按前置验收解锁，无提前启动');
  return D;
}

async function testPresets() {
  const cwd = join(home, '验收副本');
  mkdirSync(cwd);
  writeFileSync(join(cwd, 'report.txt'), 'ok');
  const project = await api('/projects', { name: '核对项目预设', cwd }, 201);
  const path = '/projects/' + project.id + '/acceptance';
  const config = await api(path);
  // 已构建的本地网关只读取版本即退出，无外部依赖。
  await api(path, {
    ...config, presets: [{ id: 'version', name: '显示版本', program: exe, args: ['--version'], timeoutSec: 20 }],
  }, 200, 'PUT');
  const make = async (mode, check) => {
    const { taskId } = await wb('/plans', instant(mode + '-' + check, {
      projectId: project.id, acceptance: { mode, checkIds: [check] },
    }));
    return poll(() => task(taskId), (v) => v.acceptance && v.acceptance.state !== 'pending', 70000);
  };
  const missing = await make('auto', 'missing');
  assert.equal(missing.acceptance.state, 'error');
  assert.equal(missing.state, 'waiting_review');
  const ok = await make('auto', 'version');
  assert.equal(ok.acceptance.state, 'passed', JSON.stringify(ok.acceptance.checks));
  assert.equal(ok.state, 'done');
  const both = await make('both', 'version');
  assert.equal(both.acceptance.state, 'passed');
  assert.equal(both.state, 'waiting_review');
  const before = count;
  writeFileSync(join(cwd, 'report.txt'), 'updated');
  await post(both.taskId, 'acceptance', { action: 'confirm', version: both.acceptance.version }, 409);
  const checked = await post(both.taskId, 'acceptance', { action: 'rerun', round: 1 });
  await confirm(checked.task);
  assert.equal(count, before);
  console.log('SC-711 项目预设缺失阻断、自动通过、双重等待、项目内容变化 409、复核新增推理 0');
  return ok.taskId;
}
