// 端到端测试用的网关进程：用一个空的数据目录启动构建好的 tgw.exe（看板已嵌入）。
// 由 playwright.config.ts 的 webServer 启动，不需要手工运行。
//
// 可执行文件默认是仓库根目录的 tgw.exe（scripts/build.ps1 的产物），可以用环境变量 TGW_BIN 指定别的位置。
// 监听端口由环境变量 TGW_E2E_PORT 指定（默认 18787），通过 TGW_LISTEN 交给网关，
// 不会占用使用者正在运行的实例的 8787。
import { spawn } from 'node:child_process';
import { appendFileSync, chmodSync, existsSync, mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { delimiter, dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const binary = process.env.TGW_BIN ?? resolve(here, '../../tgw.exe');
const e2eRoot = resolve(here, '../.e2e-data');
const dataDir = resolve(e2eRoot, 'tgw');
const fakeBinDir = resolve(e2eRoot, 'bin');
const workdir = resolve(e2eRoot, 'workdir');
const projectDemo = resolve(e2eRoot, 'project-demo');
const fakeClaudeScript = resolve(here, 'fake-claude.mjs');
const port = process.env.TGW_E2E_PORT ?? '18787';

if (!existsSync(binary)) {
  console.error(
    `找不到网关可执行文件：${binary}\n先运行 scripts/build.ps1 完成一次完整构建，或用环境变量 TGW_BIN 指定位置。`,
  );
  process.exit(1);
}

// 每次都从空目录开始：测试会从零配置，结束后也不留下任何数据。
rmSync(e2eRoot, { recursive: true, force: true });
mkdirSync(dataDir, { recursive: true });
mkdirSync(resolve(e2eRoot, 'spec-assist'), { recursive: true });
mkdirSync(resolve(workdir, 'specs', '001-e2e'), { recursive: true });
writeFileSync(resolve(workdir, 'specs', '001-e2e', 'spec.md'), '# E2E Task Spec\n', 'utf8');

// 准备 v0.3 项目工作台 e2e 示例工程目录（含 AGENTS.md、.specify 与 specs/001-e2e-proj）。
mkdirSync(resolve(projectDemo, '.specify'), { recursive: true });
mkdirSync(resolve(projectDemo, 'specs', '001-e2e-proj'), { recursive: true });
writeFileSync(resolve(projectDemo, 'AGENTS.md'), '# Project Demo Agents\n', 'utf8');
writeFileSync(
  resolve(projectDemo, 'specs', '001-e2e-proj', 'spec.md'),
  '# E2E 项目规范\n\n## 功能需求\n- FR-1 支持双活灰度\n',
  'utf8',
);
writeFileSync(resolve(projectDemo, 'specs', '001-e2e-proj', 'plan.md'), '# 技术方案\n\n基于网关路由切流。\n', 'utf8');
writeFileSync(
  resolve(projectDemo, 'specs', '001-e2e-proj', 'tasks.md'),
  [
    '# 任务清单',
    '',
    '## Phase 1: 数据模型',
    '- [ ] T001 定义数据结构',
    '',
    '## Phase 2: 业务接口',
    '- [ ] T002 实现灰度接口',
    '',
  ].join('\n'),
  'utf8',
);
writeFileSync(resolve(e2eRoot, 'wireframe.png'), Buffer.alloc(2048, 0x42));

// 准备假 agent 包装脚本并前置到子进程 PATH，确保 agent 扫描找到它而不是宿主机真实 CLI（不消耗真实额度）。
mkdirSync(fakeBinDir, { recursive: true });
if (process.platform === 'win32') {
  writeFileSync(
    resolve(fakeBinDir, 'claude.cmd'),
    `@echo off\r\n"${process.execPath}" "${fakeClaudeScript}" %*\r\n`,
    'utf8',
  );
} else {
  const shPath = resolve(fakeBinDir, 'claude');
  writeFileSync(shPath, `#!/bin/sh\nexec "${process.execPath}" "${fakeClaudeScript}" "$@"\n`, 'utf8');
  chmodSync(shPath, 0o755);
}

// Windows 上 process.env 里可能是 Path 或 PATH；统一替换避免产生重复键。
const childEnv = {};
let existingPath = '';
for (const [k, v] of Object.entries(process.env)) {
  if (k.toLowerCase() === 'path') {
    existingPath = v ?? '';
    continue;
  }
  childEnv[k] = v;
}
childEnv.PATH = existingPath ? `${fakeBinDir}${delimiter}${existingPath}` : fakeBinDir;
childEnv.TGW_LISTEN = `127.0.0.1:${port}`;
childEnv.TGW_NO_BROWSER = '1';

const child = spawn(binary, ['--data-dir', dataDir], {
  stdio: ['ignore', 'pipe', 'pipe'],
  env: childEnv,
});

// 把网关的输出同时写到控制台与 .e2e-data/tgw.log，供受管 e2e 核对日志里没有合成脱敏标记。
const logPath = resolve(e2eRoot, 'tgw.log');
child.stdout.on('data', (chunk) => {
  process.stdout.write(chunk);
  appendFileSync(logPath, chunk);
});
child.stderr.on('data', (chunk) => {
  process.stderr.write(chunk);
  appendFileSync(logPath, chunk);
});

const cleanup = () => {
  rmSync(e2eRoot, { recursive: true, force: true });
};

const finish = () => {
  cleanup();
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
  cleanup();
  process.exit(code ?? 0);
});
