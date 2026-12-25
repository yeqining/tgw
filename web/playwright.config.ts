import { defineConfig } from '@playwright/test';

// 端到端冒烟测试对着真实的网关进程跑：
//   - e2e/serve.mjs 用一个空的数据目录启动构建好的 tgw.exe（看板已嵌入可执行文件）；
//   - e2e/fake-upstream.mjs 提供两个行为可以切换的假上游。
// 运行之前先执行 scripts/build.ps1 完成一次完整构建，并用 npx playwright install chromium 装好浏览器。
//
// 网关通过环境变量 TGW_LISTEN 监听在 18787（而不是默认的 8787），不会影响正在运行的实例；
// 端口被占用时直接失败，不复用别的进程，否则测试会改动真实的数据。
const port = envNumber('TGW_E2E_PORT', 18787);
const baseURL = `http://127.0.0.1:${port}`;

// tsconfig.node.json 没有加载 Node 的类型声明，而这里只用到环境变量。
// 没有下载 Playwright 自带的浏览器时，可以设 TGW_E2E_CHANNEL=chrome 或 msedge，改用本机已安装的浏览器。
const channel = processEnv().TGW_E2E_CHANNEL;

function processEnv(): Record<string, string | undefined> {
  return (globalThis as { process?: { env?: Record<string, string | undefined> } }).process?.env ?? {};
}

// 把当前进程的环境变量完整传给 serve.mjs（含 TGW_BIN 等），保证受管 e2e 用同一个独立目录里的可执行文件。
function serveEnv(): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [key, value] of Object.entries(processEnv())) {
    if (value !== undefined) out[key] = value;
  }
  out.TGW_E2E_PORT = String(port);
  return out;
}

function envNumber(name: string, fallback: number): number {
  const raw = processEnv()[name];
  const value = raw === undefined || raw === '' ? NaN : Number(raw);
  return Number.isInteger(value) && value > 0 && value < 65536 ? value : fallback;
}

export default defineConfig({
  testDir: './e2e',
  workers: 1,
  timeout: 120_000,
  retries: 0,
  reporter: [['list']],
  use: { baseURL, trace: 'retain-on-failure', ...(channel ? { channel } : {}) },
  webServer: [
    {
      command: 'node e2e/fake-upstream.mjs 18901',
      url: 'http://127.0.0.1:18901/__stats',
      reuseExistingServer: false,
      timeout: 20_000,
    },
    {
      command: 'node e2e/fake-upstream.mjs 18902',
      url: 'http://127.0.0.1:18902/__stats',
      reuseExistingServer: false,
      timeout: 20_000,
    },
    {
      command: 'node e2e/scripted-upstream.mjs 18903',
      url: 'http://127.0.0.1:18903/__stats',
      reuseExistingServer: false,
      timeout: 20_000,
    },
    {
      command: 'node e2e/serve.mjs',
      url: `${baseURL}/api/health`,
      reuseExistingServer: false,
      timeout: 60_000,
      env: serveEnv(),
    },
  ],
});
