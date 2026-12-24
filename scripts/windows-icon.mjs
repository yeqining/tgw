// 从看板方形标志生成 Windows x64 图标资源。更换标志时运行 node scripts/windows-icon.mjs。
// 需要 web 的开发依赖、Playwright 浏览器或 TGW_E2E_CHANNEL 指定的浏览器，以及 MinGW windres。
// 生成物随源码提交，日常 go build 不依赖上述工具。
import { execFileSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = fileURLToPath(new URL('../', import.meta.url));
const { chromium } = createRequire(join(root, 'web/package.json'))('@playwright/test');
const sizes = [16, 20, 24, 32, 40, 48, 64, 96, 128, 256];
const svg = readFileSync(join(root, 'web/public/favicon.svg')).toString('base64');
const browser = await chromium.launch({ channel: process.env.TGW_E2E_CHANNEL });
const images = [];
try {
  const page = await browser.newPage();
  // 每种分辨率直接从矢量源绘制，保留透明背景。
  for (const size of sizes) {
    await page.setViewportSize({ width: size, height: size });
    await page.setContent(`<style>body{margin:0}img{display:block;width:100%}</style><img src="data:image/svg+xml;base64,${svg}">`);
    await page.locator('img').evaluate((img) => img.decode());
    images.push(await page.screenshot({ omitBackground: true }));
  }
} finally {
  await browser.close();
}

// ICO 目录使用 0 表示 256 像素，图像数据以 PNG 格式存储。
const header = Buffer.alloc(6 + sizes.length * 16);
header.writeUInt16LE(1, 2);
header.writeUInt16LE(sizes.length, 4);
let offset = header.length;
images.forEach((image, i) => {
  const pos = 6 + i * 16;
  header[pos] = header[pos + 1] = sizes[i] % 256;
  header.writeUInt16LE(1, pos + 4);
  header.writeUInt16LE(32, pos + 6);
  header.writeUInt32LE(image.length, pos + 8);
  header.writeUInt32LE(offset, pos + 12);
  offset += image.length;
});

const dir = mkdtempSync(join(tmpdir(), 'tgw-icon-'));
try {
  writeFileSync(join(dir, 'tgw.ico'), Buffer.concat([header, ...images]));
  writeFileSync(join(dir, 'tgw.rc'), '1 ICON "tgw.ico"\n');
  execFileSync('windres', ['-F', 'pe-x86-64', '-O', 'coff', 'tgw.rc', 'tgw.syso'], { cwd: dir });
  const resource = readFileSync(join(dir, 'tgw.syso'));
  resource.writeUInt32LE(0, 4); // 清除 COFF 时间戳。
  writeFileSync(join(root, 'cmd/tgw/icon_windows_amd64.syso'), resource);
} finally {
  rmSync(dir, { recursive: true, force: true });
}
