import { describe, expect, it } from 'vitest';
import { buildQuery } from '../../api/client';
import { fmtElapsed, taskDurationSummary } from '../format';
import { SOURCE_LABEL, TASK_PRIORITY_LABEL, TASK_STATE_LABEL, TASK_STATE_ORDER } from '../labels';
import { T0, task } from '../../test/fixtures';

describe('任务接口辅助与格式化（T151）', () => {
  it('buildQuery 把数组参数展开成同名重复键，省略空值', () => {
    expect(
      buildQuery({
        state: ['queued', 'running'],
        priority: ['high'],
        agentId: [1, 2],
        q: '',
        cwd: undefined,
        includeFinished: true,
      }),
    ).toBe('?state=queued&state=running&priority=high&agentId=1&agentId=2&includeFinished=true');
  });

  it('任务状态八列、优先级与事件来源中文名齐备', () => {
    expect(TASK_STATE_ORDER).toEqual([
      'queued',
      'running',
      'waiting_quota',
      'yielding',
      'paused',
      'done',
      'failed',
      'cancelled',
    ]);
    expect(TASK_STATE_ORDER.map((s) => TASK_STATE_LABEL[s])).toEqual([
      '排队中',
      '执行中',
      '等待额度',
      '让路中',
      '已暂停',
      '已完成',
      '失败',
      '已取消',
    ]);
    expect(TASK_PRIORITY_LABEL).toEqual({ high: '高', medium: '中', low: '低' });
    expect(SOURCE_LABEL).toMatchObject({ auto: '自动', user: '人工', restart: '重启' });
  });

  it('fmtElapsed 按量级格式化时长', () => {
    expect(fmtElapsed(null)).toBe('—');
    expect(fmtElapsed(-500)).toBe('0 秒');
    expect(fmtElapsed(45_000)).toBe('45 秒');
    expect(fmtElapsed(120_000)).toBe('2 分钟');
    expect(fmtElapsed(125_000)).toBe('2 分 5 秒');
    expect(fmtElapsed(3_600_000)).toBe('1 小时');
    expect(fmtElapsed(3_900_000)).toBe('1 小时 5 分');
    expect(fmtElapsed(90_000_000)).toBe('1 天 1 小时');
  });

  it('taskDurationSummary 计算已运行、已等待（含累计）、已让路（含累计）', () => {
    const running = task({
      state: 'running',
      stateSince: T0,
      currentRun: { runId: 'r1', seq: 1, startedAt: T0 + 10_000, isAutoRetry: false },
    });
    expect(taskDurationSummary(running, T0 + 75_000)?.text).toBe('已运行 1 分 5 秒');

    const waiting = task({
      state: 'waiting_quota',
      stateSince: T0,
      waitQuotaMs: 600_000, // 历史 10 分钟
    });
    expect(taskDurationSummary(waiting, T0 + 120_000)?.text).toBe('已等待 12 分钟');

    const yielding = task({
      state: 'yielding',
      stateSince: T0,
      yieldMs: 3_600_000, // 历史 1 小时
    });
    expect(taskDurationSummary(yielding, T0 + 300_000)?.text).toBe('已让路 1 小时 5 分');

    expect(taskDurationSummary(task({ state: 'done' }), T0 + 1000)).toBeNull();
  });
});
