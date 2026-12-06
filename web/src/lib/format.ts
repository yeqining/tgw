// 页面里用到的格式化函数。时间一律从 Unix 毫秒转成本地时间。

import dayjs from 'dayjs';

export const MINUTE_MS = 60_000;
export const HOUR_MS = 3_600_000;
export const DAY_MS = 86_400_000;

/** '2026-12-05 18:04:09'；没有值时显示「—」。 */
export function fmtTime(ms: number | null | undefined): string {
  return ms === null || ms === undefined ? '—' : dayjs(ms).format('YYYY-MM-DD HH:mm:ss');
}

/** '18:04'，用于卡片里的简短时间。 */
export function fmtClock(ms: number | null | undefined): string {
  return ms === null || ms === undefined ? '—' : dayjs(ms).format('HH:mm');
}

/** 整数加千分位。 */
export function fmtNumber(n: number | null | undefined): string {
  return n === null || n === undefined ? '—' : n.toLocaleString('zh-CN');
}

/** token 用量：1234 → '1.2K'，1234567 → '1.23M'。 */
export function fmtTokens(n: number | null | undefined): string {
  if (n === null || n === undefined) return '—';
  if (n < 1000) return String(n);
  if (n < 1_000_000) return `${(n / 1000).toFixed(n < 10_000 ? 1 : 0)}K`;
  return `${(n / 1_000_000).toFixed(2)}M`;
}

/** 百分比，保留一位小数；总数为 0 时显示「—」。 */
export function fmtPercent(part: number, total: number): string {
  return total > 0 ? `${((part / total) * 100).toFixed(1)}%` : '—';
}

/** 耗时：345 毫秒 → '345 毫秒'，2345 → '2.35 秒'。 */
export function fmtDuration(ms: number | null | undefined): string {
  if (ms === null || ms === undefined) return '—';
  if (ms < 1000) return `${ms} 毫秒`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(2)} 秒`;
  return `${Math.floor(ms / 60_000)} 分 ${Math.round((ms % 60_000) / 1000)} 秒`;
}

/** 窗口长度：5 小时 → '5 小时'，30 分钟 → '30 分钟'，86400000 → '1 天'。 */
export function fmtWindow(ms: number): string {
  if (ms % DAY_MS === 0) return `${ms / DAY_MS} 天`;
  if (ms % HOUR_MS === 0) return `${ms / HOUR_MS} 小时`;
  return `${ms / MINUTE_MS} 分钟`;
}

/** 剩余时间：「约 3 分 20 秒」。 */
export function fmtUntil(target: number | null | undefined, now: number = Date.now()): string {
  if (target === null || target === undefined) return '—';
  const ms = target - now;
  if (ms <= 0) return '即将';
  return `约 ${fmtDuration(ms)}`;
}

/** 对外 Key 的掩码已经带省略号，这里只在需要时截断较长的文本。 */
export function truncate(text: string, max = 60): string {
  return text.length > max ? `${text.slice(0, max - 1)}…` : text;
}
