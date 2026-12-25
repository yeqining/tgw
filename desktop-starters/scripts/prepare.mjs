// 两个入口都嵌入同一份网关与看板。使用目标系统的本机工具链，避免混入其它平台的程序。
import { execFileSync } from 'node:child_process';
import { copyFileSync, existsSync, mkdirSync } from 'node:fs';
import { join, resolve } from 'node:path';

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
if (withTauri) {
  mkdirSync(join(tauri, 'binaries'), { recursive: true });
  copyFileSync(bin, join(tauri, 'binaries', 'tgw-desktop-gateway-' + host + ext));
}
