// 地址栏里的自选时间范围（from / to，Unix 毫秒，精确到分钟）。

import type { TimeRange } from '../api/types';
import { MINUTE_MS } from './format';

/** 从查询参数读出合法的自选范围；缺一个、不是整数或起止颠倒时返回 null（回退到快捷范围）。 */
export function parseCustomRange(params: URLSearchParams): TimeRange | null {
  const rawFrom = params.get('from');
  const rawTo = params.get('to');
  if (!rawFrom || !rawTo) return null;
  if (!/^\d+$/.test(rawFrom) || !/^\d+$/.test(rawTo)) return null;
  const from = Number(rawFrom);
  const to = Number(rawTo);
  if (!Number.isSafeInteger(from) || !Number.isSafeInteger(to)) return null;
  if (from <= 0 || to < from) return null;
  return { from, to };
}

/** 取所在分钟的第 0 秒。 */
export function minuteStart(ms: number): number {
  return Math.floor(ms / MINUTE_MS) * MINUTE_MS;
}
