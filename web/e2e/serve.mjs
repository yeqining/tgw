// 端到端测试用的网关进程：用一个空的数据目录启动构建好的 tgw.exe（看板已嵌入）。
// 由 playwright.config.ts 的 webServer 启动，不需要手工运行。
//
// 可执行文件默认是仓库根目录的 tgw.exe（scripts/build.ps1 的产物），可以用环境变量 TGW_BIN 指定别的位置。
// 监听端口由环境变量 TGW_E2E_PORT 指定（默认 18787），通过 TGW_LISTEN 交给网关，
// 不会占用使用者正在运行的实例的 8787。
import { spawn } from 'node:child_process';
import { existsSync, mkdirSync, rmSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const binary = process.env.TGW_BIN ?? resolve(here, '../../tgw.exe');
const dataDir = resolve(here, '../.e2e-data');
const port = process.env.TGW_E2E_PORT ?? '18787';

if (!existsSync(binary)) {
  console.error(
    `找不到网关可执行文件：${binary}\n先运行 scripts/build.ps1 完成一次完整构建，或用环境变量 TGW_BIN 指定位置。`,
  );
  process.exit(1);
}

// 每次都从空目录开始：测试会从零配置，结束后也不留下任何数据。
rmSync(dataDir, { recursive: true, force: true });
mkdirSync(dataDir, { recursive: true });

const child = spawn(binary, ['--data-dir', dataDir], {
  stdio: 'inherit',
  env: { ...process.env, TGW_LISTEN: `127.0.0.1:${port}` },
});

const finish = () => {
  rmSync(dataDir, { recursive: true, force: true });
  process.exit(0);
};

// Playwright 结束测试时会结束整个进程树；这里尽量在被结束时清理数据目录。
process.on('SIGINT', () => {
  child.kill();
  finish();
});
process.on('SIGTERM', () => {
  child.kill();
  finish();
});

child.on('exit', (code) => {
  rmSync(dataDir, { recursive: true, force: true });
  process.exit(code ?? 0);
});
