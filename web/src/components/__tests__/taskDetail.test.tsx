import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import { T0, taskDetail, taskEvent, taskRun } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import { TaskDetailDrawer } from '../TaskDetail';

describe('任务详情抽屉（T153、T162）', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it('优先呈现 Claude 的 502 错误，原始输出可切换', async () => {
    const outputTail = [
      JSON.stringify({ type: 'system', subtype: 'init', session_id: 'hidden-session' }),
      JSON.stringify({
        type: 'assistant',
        message: {
          content: [
            { type: 'text', text: '正在检查表格' },
            { type: 'tool_use', name: 'Read', input: { file_path: 'test.xlsx' } },
          ],
        },
      }),
      JSON.stringify({
        type: 'result',
        subtype: 'success',
        is_error: true,
        api_error_status: 502,
        duration_ms: 483944,
        num_turns: 21,
        result: 'API Error: 502 尝试过的上游都失败了，请稍后重试。',
        modelUsage: { inputTokens: 640050 },
      }),
    ].join('\n');
    vi.spyOn(api, 'getTask').mockResolvedValue(taskDetail({ outputTail, state: 'waiting_quota' }));
    renderWith('/tasks', <TaskDetailDrawer taskId={7} onClose={vi.fn()} />);
    const output = await screen.findByRole('region', { name: '最近一次执行的输出' });
    expect(output).toHaveTextContent('错误信息 · HTTP 502 · 8 分 3 秒 · 21 轮');
    expect(output).toHaveTextContent('尝试过的上游都失败了');
    expect(output).toHaveTextContent('正在检查表格');
    expect(output).toHaveTextContent('Read · test.xlsx');
    expect(output).not.toHaveTextContent('modelUsage');
    fireEvent.click(within(output).getByText('原始输出'));
    expect(output.querySelector('pre')?.textContent).toBe(outputTail);
    fireEvent.click(within(output).getByText('可读输出'));
    expect(output).not.toHaveTextContent('hidden-session');
  });

  it('展示基本信息、规格修改提示、完整提示词与可刷新的最近输出', async () => {
    const getSpy = vi.spyOn(api, 'getTask').mockResolvedValue(
      taskDetail({
        id: 7,
        title: '重构调度器',
        priority: 'low',
        effectivePriority: 'medium',
        specPath: 'D:\\code\\demo\\specs\\002\\spec.md',
        specModifiedAt: T0 + 60_000,
        inputTokens: 12_345,
        outputTokens: 6_789,
        autoRetryCount: 1,
        manualRetryCount: 2,
        userPrompt: '请按规格实现全部任务',
        fullPrompt: '【无人值守说明】\nKey: sk-tgw-…a1b2\n\n## 任务\n\n请按规格实现全部任务',
        outputTail: 'line 1\nline 2',
      }),
    );

    renderWith('/tasks', <TaskDetailDrawer taskId={7} onClose={vi.fn()} />);

    const dialog = await screen.findByRole('dialog');
    expect(await within(dialog).findByText(/重构调度器/)).toBeInTheDocument();
    expect(within(dialog).getByText('请按规格实现全部任务')).toBeInTheDocument();
    expect(within(dialog).getByText('D:\\code\\demo\\specs\\002\\spec.md')).toBeInTheDocument();
    expect(within(dialog).getByText(/执行期间被修改/)).toBeInTheDocument();
    expect(within(dialog).getByText(/公平性提升/)).toBeInTheDocument();
    expect(within(dialog).getByText(/sk-tgw-…a1b2/)).toBeInTheDocument();
    expect(within(dialog).getByText(/line 1/)).toBeInTheDocument();
    expect(within(dialog).getByText('6.8K')).toBeInTheDocument();
    fireEvent.focus(within(dialog).getByText('12.3K'));
    expect(await screen.findByRole('tooltip')).toHaveTextContent('12,345 Token');

    // 点击刷新输出会再次拉取详情。
    getSpy.mockResolvedValueOnce(taskDetail({ id: 7, outputTail: 'line 1\nline 2\nline 3' }));
    fireEvent.click(within(dialog).getByRole('button', { name: '刷新输出' }));
    expect(await within(dialog).findByText(/line 3/)).toBeInTheDocument();
    expect(getSpy).toHaveBeenCalledTimes(2);
  });

  it('事件来源为 restart 显示「重启」而非「自动重试」；fromState 与 toState 相同的事件照常列出', async () => {
    vi.spyOn(api, 'getTask').mockResolvedValue(
      taskDetail({
        id: 8,
        state: 'queued',
        events: [
          taskEvent({
            id: 1,
            taskId: 8,
            at: T0,
            fromState: 'queued',
            toState: 'running',
            reason: '开始执行',
            source: 'auto',
          }),
          taskEvent({
            id: 2,
            taskId: 8,
            at: T0 + 10_000,
            fromState: 'running',
            toState: 'running',
            reason: '会话已丢失，重新开始',
            source: 'auto',
          }),
          taskEvent({
            id: 3,
            taskId: 8,
            at: T0 + 20_000,
            fromState: 'running',
            toState: 'queued',
            reason: 'TGW 进程重启，回到排队',
            source: 'restart',
          }),
          taskEvent({
            id: 4,
            taskId: 8,
            at: T0 + 30_000,
            fromState: 'queued',
            toState: 'paused',
            reason: '使用者暂停',
            source: 'user',
          }),
        ],
        runs: [
          taskRun({
            runId: 'run_1',
            seq: 1,
            isAutoRetry: false,
            resumed: false,
            endReason: 'restart',
            exitCode: null,
          }),
          taskRun({
            runId: 'run_2',
            seq: 2,
            isAutoRetry: true,
            resumed: true,
            endReason: 'quota',
            quotaKind: 'key_threshold',
            exitCode: 1,
          }),
        ],
      }),
    );

    renderWith('/tasks', <TaskDetailDrawer taskId={8} onClose={vi.fn()} />);

    const dialog = await screen.findByRole('dialog');
    // 来源三类：自动、重启、人工
    expect(await within(dialog).findByText('TGW 进程重启，回到排队')).toBeInTheDocument();
    expect(within(dialog).getByText('重启')).toBeInTheDocument();
    expect(within(dialog).getByText('人工')).toBeInTheDocument();
    expect(within(dialog).getAllByText('自动').length).toBeGreaterThanOrEqual(1);

    // fromState == toState 的事件照常列出
    expect(within(dialog).getByText('会话已丢失，重新开始')).toBeInTheDocument();

    // 执行列表：区分进程重启、自动重试、续接会话与额度细分
    expect(within(dialog).getByText('进程重启')).toBeInTheDocument();
    expect(within(dialog).getByText('自动重试')).toBeInTheDocument();
    expect(within(dialog).getByText('续接会话')).toBeInTheDocument();
    expect(within(dialog).getByText(/Key 阈值上限/)).toBeInTheDocument();
  });

  it('让路中的任务显示正在给哪个任务让路；无规格文档任务显示醒目警告标签（T162）', async () => {
    vi.spyOn(api, 'getTask').mockResolvedValue(
      taskDetail({
        id: 12,
        state: 'yielding',
        yieldingTo: 9,
        noSpec: true,
        specPath: null,
        stateSince: T0,
      }),
    );

    renderWith('/tasks', <TaskDetailDrawer taskId={12} onClose={vi.fn()} />);

    const dialog = await screen.findByRole('dialog');
    expect(await within(dialog).findByText(/正在给任务 #9 让路/)).toBeInTheDocument();
    expect(within(dialog).getAllByText('无规格文档').length).toBeGreaterThanOrEqual(1);
  });

  it('抽屉里可以触发暂停操作并通知外层刷新', async () => {
    const onChanged = vi.fn();
    vi.spyOn(api, 'getTask').mockResolvedValue(taskDetail({ id: 15, state: 'running' }));
    const pauseSpy = vi.spyOn(api, 'pauseTask').mockResolvedValue(taskDetail({ id: 15, state: 'paused' }));

    renderWith('/tasks', <TaskDetailDrawer taskId={15} onClose={vi.fn()} onChanged={onChanged} />);

    const dialog = await screen.findByRole('dialog');
    fireEvent.click(await within(dialog).findByRole('button', { name: /^\s*暂\s*停\s*$/ }));

    await waitFor(() => expect(pauseSpy).toHaveBeenCalledWith(15));
    expect(onChanged).toHaveBeenCalled();
  });
});
