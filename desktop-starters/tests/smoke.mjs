// Windows、macOS、Linux 原生桌面冒烟。只用本次创建的工作区、浏览器配置和回环端口。
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { existsSync, mkdirSync, mkdtempSync, rmSync } from 'node:fs';
import { createRequire } from 'node:module';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { startGateway } from '../electron/gateway.mjs';

const root = resolve(import.meta.dirname, '..');
const web = createRequire(join(root, '../web/package.json'));
const { _electron, expect } = web('playwright/test');
const packaged = process.env.TGW_SMOKE_APP;
const executablePath = packaged || createRequire(import.meta.url)('electron');
const gatewayPath = join(root, 'runtime', process.platform === 'win32' ? 'tgw.exe' : 'tgw');
const temp = mkdtempSync(join(tmpdir(), 'tgw-desktop-'));
const profile = join(temp, 'profile');
const args = [...(packaged ? [] : [root]), '--user-data-dir=' + profile];
const env = {
  ...process.env,
  TGW_DESKTOP_HOME: join(temp, 'workspace'),
  TGW_LISTEN: '0.0.0.0:1',
  TGW_DATA_DIR: join(temp, 'forbidden'),
};
const blocker = createServer();
let desktop;
let address;
async function launch() {
  desktop = await _electron.launch({ executablePath, args, env, timeout: 45000 });
  const page = await desktop.firstWindow({ timeout: 30000 });
  page.setDefaultTimeout(15000);
  await page.getByRole('navigation', { name: '桌面快捷操作' }).waitFor();
  await page.locator('.stream-open').waitFor();
  assert.equal(new URL(page.url()).origin, address);
  return page;
}

async function closeWith(response) {
  const closing = response === 1 ? desktop.waitForEvent('close', { timeout: 25000 }) : null;
  await desktop.evaluate(({ BrowserWindow, dialog }, answer) => {
    // 模拟原生对话框中的选择，不给打包代码增加测试命令或网页权限。
    dialog.showMessageBox = async () => ({ response: answer });
    BrowserWindow.getAllWindows()[0].close();
  }, response);
  if (closing) {
    await closing;
    desktop = null;
    await assert.rejects(fetch(address, { signal: AbortSignal.timeout(2000) }));
  }
}

try {
  blocker.listen(0, '127.0.0.1');
  await once(blocker, 'listening');
  env.TGW_DESKTOP_PORT = String(blocker.address().port);
  address = 'http://127.0.0.1:' + env.TGW_DESKTOP_PORT;
  process.env.TGW_DESKTOP_PORT = env.TGW_DESKTOP_PORT;
  process.env.TGW_DESKTOP_HOME = env.TGW_DESKTOP_HOME;
  const conflict = startGateway(gatewayPath, () => assert.fail('端口冲突时不能误报就绪'));
  try {
    await assert.rejects(conflict.origin, new RegExp('端口 ' + env.TGW_DESKTOP_PORT));
    assert.equal(blocker.listening, true);
    assert.equal(existsSync(env.TGW_DESKTOP_HOME), false);
  } finally {
    await conflict.stop();
  }
  await new Promise((resolve) => blocker.close(resolve));
  console.log('已验证端口冲突，不接管已有服务');
  const page = await launch();
  const response = await fetch(address + '/tasks');
  assert.match(response.headers.get('content-security-policy') ?? '', /default-src 'self'/);
  assert.match(await response.text(), /name="tgw-desktop"/);
  assert.deepEqual(await page.evaluate(() => [typeof window.require, typeof window.process]), [
    'undefined',
    'undefined',
  ]);
  assert.ok(existsSync(join(env.TGW_DESKTOP_HOME, '.tgw')));
  assert.equal(existsSync(env.TGW_DATA_DIR), false);
  // Windows x64 的打包版随包 OpenWorker 引擎：用看板自己的会话核对自检，桌面壳不另找引擎。
  if (packaged && process.platform === 'win32' && process.arch === 'x64') {
    const managed = await page.evaluate(async () => {
      const { token } = await (await fetch('/api/session')).json();
      const response = await fetch('/api/agents/scan', {
        method: 'POST',
        headers: { 'X-TGW-Session': token, 'Content-Type': 'application/json' },
        body: '{}',
      });
      return { status: response.status, managed: (await response.json()).managed };
    });
    assert.equal(managed.status, 200);
    assert.equal(managed.managed?.selfTest, 'ok');
    console.log('已验证随包 OpenWorker 引擎自检');
  }
  // 检查权限状态，不读取或覆盖用户的系统剪贴板。
  const permissions = await page.evaluate(async () => {
    const write = await navigator.permissions.query({ name: 'clipboard-write', allowWithoutGesture: false });
    const read = await navigator.permissions.query({ name: 'clipboard-read' });
    return [write.state, read.state];
  });
  assert.equal(permissions[0], 'granted');
  assert.notEqual(permissions[1], 'granted');
  const output = join(root, 'test-results');
  mkdirSync(output, { recursive: true });
  await page.screenshot({ path: join(output, 'desktop.png') });
  const modifier = process.platform === 'darwin' ? 'Meta' : 'Control';
  const search = page.getByRole('combobox', { name: '快速跳转' });
  await page.keyboard.press(modifier + '+k');
  await expect(search).toBeFocused();
  await search.fill('任务');
  await page.getByRole('option', { name: /任务/ }).waitFor();
  await search.press('Enter');
  await page.waitForURL(address + '/tasks');
  await page.getByRole('button', { name: '后退', exact: true }).click();
  await page.waitForURL(address + '/');
  await page.getByRole('button', { name: '前进', exact: true }).click();
  await page.waitForURL(address + '/tasks');
  await Promise.all([page.waitForEvent('load'), page.getByRole('button', { name: '刷新', exact: true }).click()]);
  await page.locator('.stream-open').waitFor();
  await page.evaluate(() => {
    window.open('/settings', '_blank');
  });
  await page.waitForURL(address + '/settings');
  await page.getByText(/TGW_DESKTOP_PORT/).waitFor();
  await page.evaluate(() => {
    window.open('https://example.invalid/', '_blank');
  });
  assert.equal(desktop.windows().length, 1);
  assert.equal(page.url(), address + '/settings');
  console.log('已验证真实看板、实时连接、快速跳转、历史、刷新与导航隔离');
  await desktop.evaluate(({ BrowserWindow }) => {
    const win = BrowserWindow.getAllWindows()[0];
    win.unmaximize();
    win.setSize(930, 680);
  });
  await page.screenshot({ path: join(output, 'desktop-compact.png') });
  await closeWith(2);
  await closeWith(0);
  const isMinimized = () => desktop.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0].isMinimized());
  await expect.poll(isMinimized).toBe(true);
  assert.equal((await fetch(address + '/api/session')).status, 200);
  const second = spawn(executablePath, args, { env, stdio: 'ignore', timeout: 15000 });
  const [exit] = await once(second, 'close');
  assert.equal(exit, 0);
  await expect.poll(isMinimized).toBe(false);
  const size = () => desktop.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0].getSize());
  const before = await size();
  console.log('系统应用的窗口尺寸', before);
  await closeWith(1);
  console.log('已验证取消、最小化、再次启动聚焦、正常退出和释放端口');
  for (let i = 0; i < 2; i++) {
    await launch();
    const after = await size();
    console.log('重开后的窗口尺寸', after);
    // Windows 使用分数缩放时，从物理像素换算回逻辑像素有 1 像素的取整差。
    assert.ok(
      after.every((n, axis) => Math.abs(n - before[axis]) <= 1),
      '窗口尺寸发生漂移',
    );
    await closeWith(1);
  }
  console.log('已验证重开与窗口尺寸恢复');
} finally {
  if (blocker.listening) blocker.close();
  if (desktop) {
    try {
      await closeWith(1);
    } catch {
      if (desktop?.process().exitCode === null) desktop.process().kill();
    }
  }
  rmSync(temp, { recursive: true, force: true, maxRetries: 5, retryDelay: 300 });
}
