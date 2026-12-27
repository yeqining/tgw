// 两个入口都嵌入同一份网关与看板。使用目标系统的本机工具链，避免混入其它平台的程序。
import { createHash } from 'node:crypto';
import { execFileSync } from 'node:child_process';
import { copyFileSync, existsSync, mkdirSync, readFileSync, rmSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { copyWorkbenchPackage } from './workbench-package.mjs';

const desktop = resolve(import.meta.dirname, '..');
const root = resolve(desktop, '..');
const web = join(root, 'web');
const tauri = join(desktop, 'src-tauri');
const withTauri = process.argv.includes('--tauri');
const command = (file, args) => execFileSync(file, args, { cwd: root, stdio: 'inherit' });
const read = (file, args) => execFileSync(file, args, { cwd: root, encoding: 'utf8' }).trim();

const expectedOS = process.platform === 'win32' ? 'windows' : process.platform;
const arch = { x64: 'amd64', arm64: 'arm64' }[process.arch];
const [goOS, goArch] = read('go', ['env', 'GOOS', 'GOARCH']).split(/\s+/);
if (!arch || goOS !== expectedOS || goArch !== arch) {
  throw new Error('需要与本机 Node 架构相同的 Go 工具链，请检查 GOOS 和 GOARCH。');
}
let host;
if (withTauri) {
  host = read('rustc', ['-vV']).match(/^host: ([a-z0-9_-]+)/m)?.[1];
  const family = { darwin: 'apple-darwin', windows: 'pc-windows', linux: 'linux' }[goOS];
  if (!host?.startsWith(arch === 'amd64' ? 'x86_64-' : 'aarch64-') || !host.includes(family)) {
    throw new Error('请使用与 Go、Node 系统和架构相同的 Rust 工具链。');
  }
}

if (!process.argv.includes('--skip-web')) {
  const npm = (...args) => command(process.execPath, [process.env.npm_execpath, '--prefix', web, ...args]);
  if (!existsSync(join(web, 'node_modules', 'vite'))) npm('ci');
  npm('run', 'build');
}
if (!existsSync(join(web, 'dist', 'index.html'))) throw new Error('请先构建看板。');
command(process.execPath, [
  join(desktop, 'node_modules', '@tauri-apps', 'cli', 'tauri.js'),
  'icon',
  join(web, 'public', 'favicon.svg'),
  '-o',
  join(tauri, 'icons'),
]);
const ext = goOS === 'windows' ? '.exe' : '';
const runtime = join(desktop, 'runtime');
mkdirSync(runtime, { recursive: true });
const bin = join(runtime, 'tgw' + ext);
command('go', ['build', '-trimpath', '-ldflags', '-s -w', '-o', bin, './cmd/tgw']);
// Windows x64 的 Electron 包随包 OpenWorker 引擎。只从本仓库的发行目录复制，逐个核对发行清单；
// 缺失或不符就中止，不从 PATH 或其他目录找替代品。其他平台与 Tauri 入口不随包引擎。
const engineFiles = ['tgw-openworker.exe', 'openworker-harness.exe', 'openworker-manifest.json'];
if (goOS === 'windows' && arch === 'amd64') {
  const dist = join(root, 'third_party', 'openworker', 'dist');
  const missing = engineFiles.filter((name) => !existsSync(join(dist, name)));
  if (missing.length) {
    throw new Error('缺少 OpenWorker 发行文件：' + missing.join('、') + '。请先运行 scripts/openworker-build.ps1。');
  }
  const manifest = JSON.parse(readFileSync(join(dist, 'openworker-manifest.json'), 'utf8'));
  for (const name of engineFiles.filter((file) => file.endsWith('.exe'))) {
    const expected = manifest.files?.[name];
    const actual = createHash('sha256').update(readFileSync(join(dist, name))).digest('hex');
    if (!expected || actual !== expected) throw new Error('OpenWorker 发行文件与发行清单不符：' + name);
  }
  for (const name of engineFiles) copyFileSync(join(dist, name), join(runtime, name));
  console.log('已复制并核对随包的 OpenWorker 引擎：' + engineFiles.join('、'));
} else {
  for (const name of engineFiles) rmSync(join(runtime, name), { force: true });
}
// Windows x64 的 Electron 包随包 TGW 任务工作台（侧车 Python 运行时与 manifest）。
// 独立目录布局与这里一致：tgw.exe 旁放 workbench/；桌面便携版由 extraResources 复制到 resources/gateway/workbench/。
const workbenchRuntime = join(runtime, 'workbench');
if (goOS === 'windows' && arch === 'amd64') {
  const workbenchDist = process.env.TGW_WORKBENCH_DIST
    ? resolve(root, process.env.TGW_WORKBENCH_DIST)
    : join(root, 'dist', 'workbench');
  copyWorkbenchPackage(workbenchDist, workbenchRuntime);
  console.log('已复制并核对随包的任务工作台：' + workbenchDist + ' → ' + workbenchRuntime);
} else {
  rmSync(workbenchRuntime, { recursive: true, force: true });
}
if (withTauri) {
  mkdirSync(join(tauri, 'binaries'), { recursive: true });
  copyFileSync(bin, join(tauri, 'binaries', 'tgw-desktop-gateway-' + host + ext));
}
