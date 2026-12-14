import { describe, expect, it } from 'vitest';
import { splitTokens, tokensFromScale } from '../format';

describe('阈值上限的「数值 + 数量级」互转（FR-063）', () => {
  it('按数量级换算成 token 个数', () => {
    expect(tokensFromScale(500, 'M')).toBe(500_000_000);
    expect(tokensFromScale(2, 'K')).toBe(2000);
    expect(tokensFromScale(100, 'token')).toBe(100);
    expect(tokensFromScale(1, 'B')).toBe(1_000_000_000);
  });

  it('空值、非正数与超出安全整数范围的数值换算成 null', () => {
    expect(tokensFromScale(null, 'M')).toBeNull();
    expect(tokensFromScale(undefined, 'M')).toBeNull();
    expect(tokensFromScale(0, 'M')).toBeNull();
    expect(tokensFromScale(-5, 'K')).toBeNull();
    expect(tokensFromScale(Number.NaN, 'K')).toBeNull();
    expect(tokensFromScale(Number.POSITIVE_INFINITY, 'token')).toBeNull();
    // 1e6 个 B 超过 Number.MAX_SAFE_INTEGER（约 9.007e15）。
    expect(tokensFromScale(10_000_000, 'B')).toBeNull();
  });

  it('回填时取能整除的最大的数量级', () => {
    expect(splitTokens(500_000_000)).toEqual({ amount: 500, scale: 'M' });
    expect(splitTokens(2_000)).toEqual({ amount: 2, scale: 'K' });
    expect(splitTokens(1_000_000_000)).toEqual({ amount: 1, scale: 'B' });
  });

  it('不整除的数值回填成 token 单位，保证换单位后不改变原值', () => {
    expect(splitTokens(1_234_567)).toEqual({ amount: 1_234_567, scale: 'token' });
    expect(splitTokens(1500)).toEqual({ amount: 1500, scale: 'token' });
    expect(splitTokens(100)).toEqual({ amount: 100, scale: 'token' });
  });

  it('回填与换算互为逆运算：回填后再换算，得到原来的 token 个数', () => {
    for (const total of [1, 100, 1500, 2_000, 1_234_567, 500_000_000, 1_000_000_000, 7_000_000_000]) {
      const { amount, scale } = splitTokens(total);
      expect(tokensFromScale(amount, scale)).toBe(total);
    }
  });

  it('非有限或非正的数值回填时不抛错', () => {
    expect(splitTokens(0)).toEqual({ amount: 0, scale: 'token' });
    expect(splitTokens(-1)).toEqual({ amount: -1, scale: 'token' });
    expect(splitTokens(Number.NaN)).toEqual({ amount: Number.NaN, scale: 'token' });
  });
});
