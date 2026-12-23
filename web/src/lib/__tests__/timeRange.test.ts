import { describe, expect, it } from 'vitest';
import { minuteStart, parseCustomRange } from '../timeRange';

describe('自选时间范围（地址栏 from / to）', () => {
  it('读取成对的毫秒时间戳', () => {
    const params = new URLSearchParams({ from: '1766470000000', to: '1766473600000' });
    expect(parseCustomRange(params)).toEqual({ from: 1766470000000, to: 1766473600000 });
  });

  it('缺参数、非整数或起止颠倒时不使用自选范围', () => {
    expect(parseCustomRange(new URLSearchParams())).toBeNull();
    expect(parseCustomRange(new URLSearchParams({ from: '1766470000000' }))).toBeNull();
    expect(parseCustomRange(new URLSearchParams({ to: '1766470000000' }))).toBeNull();
    expect(parseCustomRange(new URLSearchParams({ from: 'abc', to: '1766473600000' }))).toBeNull();
    expect(parseCustomRange(new URLSearchParams({ from: '1766473600000', to: '1766470000000' }))).toBeNull();
    expect(parseCustomRange(new URLSearchParams({ from: '1766473600000', to: '1766473600000' }))).toEqual({
      from: 1766473600000,
      to: 1766473600000,
    });
  });

  it('时间选择器向下取整到分钟', () => {
    const value = new Date(2026, 11, 23, 14, 30, 45, 123).getTime();
    expect(minuteStart(value)).toBe(new Date(2026, 11, 23, 14, 30).getTime());
  });
});
