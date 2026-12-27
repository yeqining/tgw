// 页面里用到的格式化函数。时间一律从 Unix 毫秒转成本地时间。

import dayjs from 'dayjs';
import type { Task } from '../api/types';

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

/** '2026-12-23 15:30'，分钟级时间筛选的显示格式。 */
export function fmtMinute(ms: number | null | undefined): string {
  return ms === null || ms === undefined ? '—' : dayjs(ms).format('YYYY-MM-DD HH:mm');
}

/** 整数加千分位。 */
export function fmtNumber(n: number | null | undefined): string {
  return n === null || n === undefined ? '—' : n.toLocaleString('zh-CN');
}

const millions = new Intl.NumberFormat('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 2 });

/** Token 用量统一用十进制 K、M。临近百万时保留尾数，避免把 999,999 显示为 1000K。 */
export function fmtTokens(n: number | null | undefined): string {
  if (n === null || n === undefined) return '—';
  if (n < 1000) return String(n);
  if (n < 1_000_000) {
    const k = Math.round(n / 100) / 10;
    return `${k === 1000 ? n / 1000 : k}K`;
  }
  return `${millions.format(n / 1_000_000)}M`;
}

/** 阈值上限可选的 token 数量级（FR-063）：1 个、1 千、1 百万、10 亿个 token。 */
export type TokenScale = 'token' | 'K' | 'M' | 'B';

export const TOKEN_SCALES: { value: TokenScale; label: string; factor: number }[] = [
  { value: 'token', label: 'token', factor: 1 },
  { value: 'K', label: 'K token', factor: 1_000 },
  { value: 'M', label: 'M token', factor: 1_000_000 },
  { value: 'B', label: 'B token', factor: 1_000_000_000 },
];

const TOKEN_SCALE_FACTOR: Record<TokenScale, number> = { token: 1, K: 1_000, M: 1_000_000, B: 1_000_000_000 };

/** 「数值 + 数量级」换算成 token 个数；不是有限正数时返回 null。 */
export function tokensFromScale(amount: number | null | undefined, scale: TokenScale): number | null {
  if (amount === null || amount === undefined || !Number.isFinite(amount) || amount <= 0) return null;
  const total = amount * TOKEN_SCALE_FACTOR[scale];
  return Number.isSafeInteger(total) ? total : null;
}

/**
 * token 个数回填成「数值 + 数量级」（修改已有阈值时用）：
 * 取能整除的最大的数量级（500000000 → 500 M token）；
 * 1234567 这种不整除的回填成 1234567 token，保证换单位不会改变原值。
 */
export function splitTokens(total: number): { amount: number; scale: TokenScale } {
  if (!Number.isFinite(total) || total <= 0) return { amount: total, scale: 'token' };
  for (let i = TOKEN_SCALES.length - 1; i >= 0; i -= 1) {
    const { value, factor } = TOKEN_SCALES[i];
    if (factor > 1 && total % factor === 0) return { amount: total / factor, scale: value };
  }
  return { amount: total, scale: 'token' };
}

/** 字节数格式化：0 → '0 B'，1536 → '1.5 KB'，2621440 → '2.50 MB'。 */
export function fmtBytes(bytes: number | null | undefined): string {
  if (bytes === null || bytes === undefined || Number.isNaN(bytes)) return '—';
  if (bytes < 1024) return `${Math.max(0, Math.round(bytes))} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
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

/**
 * 较长的经过时长（面向任务运行、等待额度、让路，以秒起计）：
 * 45000 → '45 秒'，125000 → '2 分 5 秒'，3660000 → '1 小时 1 分'，90000000 → '1 天 1 小时'。
 */
export function fmtElapsed(ms: number | null | undefined): string {
  if (ms === null || ms === undefined) return '—';
  const clamped = Math.max(0, Math.floor(ms));
  if (clamped < MINUTE_MS) return `${Math.floor(clamped / 1000)} 秒`;
  if (clamped < HOUR_MS) {
    const mins = Math.floor(clamped / MINUTE_MS);
    const secs = Math.floor((clamped % MINUTE_MS) / 1000);
    return secs > 0 ? `${mins} 分 ${secs} 秒` : `${mins} 分钟`;
  }
  if (clamped < DAY_MS) {
    const hours = Math.floor(clamped / HOUR_MS);
    const mins = Math.floor((clamped % HOUR_MS) / MINUTE_MS);
    return mins > 0 ? `${hours} 小时 ${mins} 分` : `${hours} 小时`;
  }
  const days = Math.floor(clamped / DAY_MS);
  const hours = Math.floor((clamped % DAY_MS) / HOUR_MS);
  return hours > 0 ? `${days} 天 ${hours} 小时` : `${days} 天`;
}

export interface TaskDurationSummary {
  /** 如「已运行」「已等待」「已让路」「已排队」「已暂停」。 */
  label: string;
  /** 经过的毫秒数。 */
  ms: number;
  /** 拼好的短语，如「已运行 3 分 12 秒」。 */
  text: string;
}

/**
 * 计算任务在当前状态下需要展示的时长（规格 FR-131：已运行、已等待、已让路）。
 * waiting_quota 与 yielding 的时长包含历史累计（waitQuotaMs / yieldMs）加本轮经过的时间。
 */
export function taskDurationSummary(task: Task, now: number = Date.now()): TaskDurationSummary | null {
  const since = (t: number) => Math.max(0, now - t);
  switch (task.state) {
    case 'running': {
      const ms = since(task.currentRun?.startedAt ?? task.stateSince);
      return { label: '已运行', ms, text: `已运行 ${fmtElapsed(ms)}` };
    }
    case 'waiting_quota': {
      const ms = task.waitQuotaMs + since(task.stateSince);
      return { label: '已等待', ms, text: `已等待 ${fmtElapsed(ms)}` };
    }
    case 'yielding': {
      const ms = task.yieldMs + since(task.stateSince);
      return { label: '已让路', ms, text: `已让路 ${fmtElapsed(ms)}` };
    }
    case 'queued': {
      const ms = since(task.stateSince);
      return { label: '已排队', ms, text: `已排队 ${fmtElapsed(ms)}` };
    }
    case 'paused': {
      const ms = since(task.stateSince);
      return { label: '已暂停', ms, text: `已暂停 ${fmtElapsed(ms)}` };
    }
    default:
      return null;
  }
}
