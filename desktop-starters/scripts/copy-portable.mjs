import { copyFileSync } from 'node:fs';
import { resolve } from 'node:path';

const file = 'TGW Desktop.exe';
const target = resolve(import.meta.dirname, '../..', file);
copyFileSync(resolve(import.meta.dirname, '../dist/electron', file), target);
console.log('已生成 Windows 便携版', target);
