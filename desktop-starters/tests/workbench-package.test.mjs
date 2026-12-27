import test from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { existsSync, mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { copyWorkbenchPackage, verifyWorkbenchPackage } from '../scripts/workbench-package.mjs';

function fixture(dir, files) {
  mkdirSync(join(dir, '_internal'), { recursive: true });
  const map = {};
  for (const [rel, text] of Object.entries(files)) {
    const full = join(dir, ...rel.split('/'));
    mkdirSync(join(full, '..'), { recursive: true });
    writeFileSync(full, text);
    map[rel] = createHash('sha256').update(text).digest('hex');
  }
  writeFileSync(
    join(dir, 'manifest.json'),
    JSON.stringify({ version: '0.5.0', sidecarVersion: '0.3.5', sidecar: { digest: 'x', files: map } }),
  );
}

test('工作台产物核对通过并复制完整目录', () => {
  const base = mkdtempSync(join(tmpdir(), 'tgw-wbpkg-'));
  try {
    const src = join(base, 'src');
    const dst = join(base, 'dst');
    mkdirSync(src);
    fixture(src, { 'openworker-server.exe': 'exe', '_internal/data.bin': 'data' });
    const mf = verifyWorkbenchPackage(src);
    assert.equal(mf.sidecarVersion, '0.3.5');
    copyWorkbenchPackage(src, dst);
    assert.equal(readFileSync(join(dst, 'openworker-server.exe'), 'utf8'), 'exe');
    assert.ok(existsSync(join(dst, '_internal', 'data.bin')));
    assert.ok(existsSync(join(dst, 'manifest.json')));
  } finally {
    rmSync(base, { recursive: true, force: true });
  }
});

test('缺件、多文件、摘要不符与缺清单都拒绝', () => {
  const base = mkdtempSync(join(tmpdir(), 'tgw-wbpkg-'));
  try {
    const src = join(base, 'src');
    mkdirSync(src);
    fixture(src, { 'openworker-server.exe': 'exe' });
    writeFileSync(join(src, 'stray.txt'), 'x');
    assert.throws(() => verifyWorkbenchPackage(src), /多出 stray\.txt/);
    rmSync(join(src, 'stray.txt'));
    writeFileSync(join(src, 'openworker-server.exe'), 'changed');
    assert.throws(() => verifyWorkbenchPackage(src), /摘要不符 openworker-server\.exe/);
    rmSync(join(src, 'openworker-server.exe'));
    assert.throws(() => verifyWorkbenchPackage(src), /缺少 openworker-server\.exe/);
    const empty = join(base, 'empty');
    mkdirSync(empty);
    assert.throws(() => verifyWorkbenchPackage(empty), /缺少 manifest\.json/);
  } finally {
    rmSync(base, { recursive: true, force: true });
  }
});
