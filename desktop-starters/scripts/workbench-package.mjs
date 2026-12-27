// 随包工作台组件（tgw.exe 旁的 workbench/）：只接受 scripts/workbench-build.ps1 产出的完整目录。
// 打包前按 manifest.json 逐文件核对 SHA-256，缺失、多余或不符都中止，不从别处找替代品（008 T716、FR-720）。
import { createHash } from 'node:crypto';
import { copyFileSync, existsSync, mkdirSync, readdirSync, readFileSync, rmSync } from 'node:fs';
import { join, relative } from 'node:path';

function listFiles(root) {
  const out = [];
  const walk = (dir) => {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      const full = join(dir, entry.name);
      if (entry.isDirectory()) walk(full);
      else if (entry.isFile()) out.push(relative(root, full).replace(/\\/g, '/'));
    }
  };
  walk(root);
  return out.sort();
}

/** 核对工作台产物目录，返回解析后的 manifest；不合格时抛出带原因的错误。 */
export function verifyWorkbenchPackage(dir) {
  const manifestPath = join(dir, 'manifest.json');
  if (!existsSync(manifestPath)) throw new Error('工作台产物缺少 manifest.json：' + dir + '。请先运行 scripts/workbench-build.ps1。');
  let mf;
  try {
    mf = JSON.parse(readFileSync(manifestPath, 'utf8'));
  } catch {
    throw new Error('工作台产物的 manifest.json 无法解析：' + manifestPath);
  }
  if (!mf.sidecar || typeof mf.sidecar !== 'object' || !mf.sidecar.files || !Object.keys(mf.sidecar.files).length) {
    throw new Error('工作台产物清单没有侧车文件摘要（sidecar.files）：' + manifestPath);
  }
  if (!mf.sidecarVersion) throw new Error('工作台产物清单缺少 sidecarVersion：' + manifestPath);
  if (!mf.sidecar.files['openworker-server.exe']) throw new Error('工作台产物缺少 openworker-server.exe。');
  const expected = mf.sidecar.files;
  const actual = listFiles(dir).filter((rel) => rel !== 'manifest.json');
  const missing = Object.keys(expected).filter((rel) => !actual.includes(rel));
  const extra = actual.filter((rel) => !(rel in expected));
  const bad = Object.keys(expected).filter((rel) => {
    if (!actual.includes(rel)) return false;
    const got = createHash('sha256').update(readFileSync(join(dir, rel))).digest('hex');
    return got !== expected[rel];
  });
  if (missing.length || extra.length || bad.length) {
    const parts = [];
    if (missing.length) parts.push('缺少 ' + missing.slice(0, 5).join('、'));
    if (extra.length) parts.push('多出 ' + extra.slice(0, 5).join('、'));
    if (bad.length) parts.push('摘要不符 ' + bad.slice(0, 5).join('、'));
    throw new Error('工作台产物与清单不符：' + parts.join('；'));
  }
  return mf;
}

/** 把核对过的工作台产物复制到目标目录（先清空旧目录）。 */
export function copyWorkbenchPackage(src, dst) {
  const mf = verifyWorkbenchPackage(src);
  rmSync(dst, { recursive: true, force: true });
  mkdirSync(dst, { recursive: true });
  copyFileSync(join(src, 'manifest.json'), join(dst, 'manifest.json'));
  for (const rel of Object.keys(mf.sidecar.files)) {
    const to = join(dst, ...rel.split('/'));
    mkdirSync(join(to, '..'), { recursive: true });
    copyFileSync(join(src, ...rel.split('/')), to);
  }
  return mf;
}
