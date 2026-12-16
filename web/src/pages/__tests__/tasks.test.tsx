import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import { agent, project, scheduleSettings, settings, T0, task, taskDetail } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import Tasks from '../Tasks';

const named = (text: string) => new RegExp(`^\\s*${[...text].join('\\s*')}\\s*$`);

describe('任务看板页（T152、T162）', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.spyOn(api, 'list').mockResolvedValue([agent()]);
    vi.spyOn(api, 'listProjects').mockResolvedValue({ items: [] });
    vi.spyOn(api, 'getSettings').mockResolvedValue(settings());
    vi.spyOn(api, 'listTaskCwds').mockResolvedValue({ items: ['D:\\code\\demo'] });
  });

  it('查看第 201 条任务并关闭详情后保留待办筛选与页码', async () => {
    const t = task({ id: 201, title: '复核任务', state: 'done' });
    vi.spyOn(api, 'getTask').mockResolvedValue(taskDetail(t));
    const list = vi.spyOn(api, 'listTasks').mockResolvedValue({ pageSize: 50, page: 5, total: 201, items: [t] });
    renderWith('/tasks?projectId=9&acceptance=reviewing&page=5', <Tasks />);
    fireEvent.click(await screen.findByRole('button', { name: /复核任务/ }));
    expect(list).toHaveBeenCalledWith(
      expect.objectContaining({ projectId: 9, acceptance: 'reviewing', page: 5, pageSize: 50 }),
    );
    expect(screen.getByTestId('location')).toHaveTextContent('/tasks/201?projectId=9&acceptance=reviewing&page=5');
    fireEvent.click(await screen.findByRole('button', { name: 'Close' }));
    expect(screen.getByTestId('location')).toHaveTextContent('/tasks?projectId=9&acceptance=reviewing&page=5');
    fireEvent.click(screen.getByRole('button', { name: '清除筛选' }));
    expect(screen.getByTestId('location').textContent).toBe('/tasks');
  });

  it('按八列分列展示任务卡片，包含优先级、agent、时长、token、重试次数与无规格标识', async () => {
    const now = T0 + 185_000;
    vi.spyOn(Date, 'now').mockReturnValue(now);
    vi.spyOn(api, 'listTasks').mockResolvedValue({
      items: [
        task({
          id: 1,
          title: '排队中的高优任务',
          state: 'queued',
          priority: 'high',
          effectivePriority: 'high',
          stateSince: T0,
        }),
        task({
          id: 2,
          title: '执行中的无规格任务',
          state: 'running',
          priority: 'medium',
          noSpec: true,
          specPath: null,
          inputTokens: 2500,
          outputTokens: 600,
          autoRetryCount: 1,
          manualRetryCount: 2,
          currentRun: { runId: 'r2', seq: 2, startedAt: T0 + 60_000, isAutoRetry: true },
        }),
        task({
          id: 3,
          title: '等待额度的任务',
          state: 'waiting_quota',
          waitQuotaMs: 300_000,
          stateSince: T0 + 125_000,
          nextRetryAt: now + 600_000,
        }),
        task({
          id: 4,
          title: '已失败的任务',
          state: 'failed',
          failureReason: '退出码 1',
        }),
      ],
      total: 4,
      page: 1,
      pageSize: 200,
    });

    renderWith('/tasks', <Tasks />);

    await screen.findByRole('region', { name: '失败' });
    expect(screen.queryByRole('region', { name: '已暂停' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('switch', { name: '显示全部八列' }));
    // 八列全部出现
    for (const colName of ['排队中', '执行中', '等待额度', '让路中', '已暂停', '执行结束', '失败', '已取消']) {
      expect(await screen.findByRole('region', { name: colName })).toBeInTheDocument();
    }

    const queuedCol = screen.getByRole('region', { name: '排队中' });
    expect(within(queuedCol).getByText(/排队中的高优任务/)).toBeInTheDocument();

    const runningCol = screen.getByRole('region', { name: '执行中' });
    expect(within(runningCol).getByText(/执行中的无规格任务/)).toBeInTheDocument();
    expect(within(runningCol).getByText('无规格文档')).toBeInTheDocument();
    expect(within(runningCol).getByText('claude-code')).toBeInTheDocument();
    expect(within(runningCol).getByText(/已运行 2 分 5 秒/)).toBeInTheDocument();
    expect(within(runningCol).getByText(/2\.5K \/ 600/)).toBeInTheDocument();
    expect(within(runningCol).getByText(/自动 1 · 手动 2/)).toBeInTheDocument();

    const waitingCol = screen.getByRole('region', { name: '等待额度' });
    expect(within(waitingCol).getByText(/等待额度的任务/)).toBeInTheDocument();
    expect(within(waitingCol).getByText(/已等待 6 分钟/)).toBeInTheDocument();

    const failedCol = screen.getByRole('region', { name: '失败' });
    expect(within(failedCol).getByText(/已失败的任务/)).toBeInTheDocument();
  });

  it('显示公平性提升后的 effectivePriority，以及让路中卡片的「在给任务 #N 让路」', async () => {
    vi.spyOn(api, 'listTasks').mockResolvedValue({
      items: [
        task({
          id: 10,
          title: '久等的低优先级任务',
          state: 'queued',
          priority: 'low',
          effectivePriority: 'medium',
        }),
        task({
          id: 11,
          title: '正在让路的任务',
          state: 'yielding',
          priority: 'low',
          effectivePriority: 'low',
          yieldingTo: 5,
        }),
      ],
      total: 2,
      page: 1,
      pageSize: 200,
    });

    renderWith('/tasks', <Tasks />);

    const queuedCol = await screen.findByRole('region', { name: '排队中' });
    expect(within(queuedCol).getByText(/有效：中/)).toBeInTheDocument();

    const yieldingCol = screen.getByRole('region', { name: '让路中' });
    expect(within(yieldingCol).getByText('在给任务 #5 让路')).toBeInTheDocument();
  });

  it('页面顶部的「全部暂停」开关调用 PUT /api/settings 更新 schedule.pauseAll', async () => {
    const initialSchedule = scheduleSettings({ pauseAll: false });
    vi.spyOn(api, 'getSettings').mockResolvedValue(settings({ schedule: initialSchedule }));
    const putSpy = vi
      .spyOn(api, 'putSettings')
      .mockResolvedValue(settings({ schedule: { ...initialSchedule, pauseAll: true } }));
    vi.spyOn(api, 'listTasks').mockResolvedValue({ items: [], total: 0, page: 1, pageSize: 200 });

    renderWith('/tasks', <Tasks />);

    const toggle = await screen.findByRole('switch', { name: '全部暂停' });
    expect(toggle).not.toBeChecked();

    fireEvent.click(toggle);

    await waitFor(() =>
      expect(putSpy).toHaveBeenCalledWith({
        schedule: { ...initialSchedule, pauseAll: true },
      }),
    );
    expect(await screen.findByText(/全局调度已暂停/)).toBeInTheDocument();
  });

  it('卡片操作：暂停、继续（让路中仍被阻塞时提示）、重试、取消与「显示已完成」开关', async () => {
    const listSpy = vi.spyOn(api, 'listTasks').mockResolvedValue({
      items: [
        task({ id: 21, title: '跑着的任务', state: 'running' }),
        task({ id: 22, title: '让路任务', state: 'yielding', yieldingTo: 9 }),
        task({ id: 23, title: '失败任务', state: 'failed' }),
      ],
      total: 3,
      page: 1,
      pageSize: 200,
    });
    const pauseSpy = vi.spyOn(api, 'pauseTask').mockResolvedValue(task({ id: 21, state: 'paused' }));
    const resumeSpy = vi.spyOn(api, 'resumeTask').mockResolvedValue(task({ id: 22, state: 'yielding', yieldingTo: 9 }));
    const retrySpy = vi.spyOn(api, 'retryTask').mockResolvedValue(task({ id: 23, state: 'queued' }));
    const cancelSpy = vi.spyOn(api, 'cancelTask').mockResolvedValue(task({ id: 21, state: 'cancelled' }));

    renderWith('/tasks', <Tasks />);

    const runningCol = await screen.findByRole('region', { name: '执行中' });
    fireEvent.click(within(runningCol).getByRole('button', { name: named('暂停') }));
    await waitFor(() => expect(pauseSpy).toHaveBeenCalledWith(21));

    const yieldingCol = screen.getByRole('region', { name: '让路中' });
    fireEvent.click(within(yieldingCol).getByRole('button', { name: named('继续') }));
    await waitFor(() => expect(resumeSpy).toHaveBeenCalledWith(22));
    expect(await screen.findByText('仍在给任务 #9 让路')).toBeInTheDocument();

    const failedCol = screen.getByRole('region', { name: '失败' });
    fireEvent.click(within(failedCol).getByRole('button', { name: named('重试') }));
    await waitFor(() => expect(retrySpy).toHaveBeenCalledWith(23));

    fireEvent.click(within(runningCol).getByRole('button', { name: named('取消') }));
    fireEvent.click(await screen.findByRole('button', { name: '确认取消' }));
    await waitFor(() => expect(cancelSpy).toHaveBeenCalledWith(21));

    // 打开「显示已完成」开关后重新拉取带 includeFinished: true
    fireEvent.click(screen.getByRole('switch', { name: '显示已完成' }));
    await waitFor(() => expect(listSpy).toHaveBeenLastCalledWith(expect.objectContaining({ includeFinished: true })));
  });

  it('在看板提交新任务成功后自动打开该任务的详情抽屉（T154 联动）', async () => {
    const created = task({ id: 99, title: '刚提交的新任务', state: 'queued' });
    vi.spyOn(api, 'listTasks').mockResolvedValue({ items: [], total: 0, page: 1, pageSize: 200 });
    vi.spyOn(api, 'submitTask').mockResolvedValue(created);
    vi.spyOn(api, 'getTask').mockResolvedValue(taskDetail({ id: 99, title: '刚提交的新任务' }));

    renderWith('/tasks', <Tasks />);

    fireEvent.click(await screen.findByRole('button', { name: '提交任务' }));
    const submitDrawer = await screen.findByRole('dialog');
    fireEvent.change(within(submitDrawer).getByLabelText('工作目录'), { target: { value: 'D:\\code\\demo' } });
    fireEvent.change(within(submitDrawer).getByLabelText('任务描述'), { target: { value: '刚提交的新任务' } });
    fireEvent.click(within(submitDrawer).getByRole('radio', { name: '人工确认' }));
    fireEvent.change(within(submitDrawer).getByLabelText('人工验收标准'), { target: { value: '验证运行结果' } });
    fireEvent.click(within(submitDrawer).getByRole('button', { name: '提交任务' }));

    // 详情抽屉自动打开并显示新任务
    expect(await screen.findByText('任务 #99')).toBeInTheDocument();
  });

  it('直接打开 /tasks/<id> 时自动弹出该任务的详情抽屉（命令行提交后打印的看板链接）', async () => {
    const getSpy = vi.spyOn(api, 'getTask').mockResolvedValue(taskDetail({ id: 7, title: '命令行提交的任务' }));
    vi.spyOn(api, 'listTasks').mockResolvedValue({
      items: [task({ id: 7, title: '命令行提交的任务', state: 'queued' })],
      total: 1,
      page: 1,
      pageSize: 200,
    });

    renderWith('/tasks/7', <Tasks />);

    // 不点任何卡片，详情抽屉自己打开，并且请求的是路径里的那一个任务
    expect(await screen.findByText('任务 #7')).toBeInTheDocument();
    expect(getSpy).toHaveBeenCalled();
    expect(getSpy.mock.calls.every((call) => call[0] === 7)).toBe(true);
    expect(screen.getByTestId('location')).toHaveTextContent(/^\/tasks\/7$/);
  });

  it('点卡片打开详情时任务编号写进地址栏，关闭抽屉后回到 /tasks', async () => {
    vi.spyOn(api, 'getTask').mockResolvedValue(taskDetail({ id: 3, title: '要打开的任务' }));
    vi.spyOn(api, 'listTasks').mockResolvedValue({
      items: [task({ id: 3, title: '要打开的任务', state: 'queued' })],
      total: 1,
      page: 1,
      pageSize: 200,
    });

    renderWith('/tasks', <Tasks />);

    const location = screen.getByTestId('location');
    expect(location).toHaveTextContent(/^\/tasks$/);

    const queuedCol = await screen.findByRole('region', { name: '排队中' });
    fireEvent.click(within(queuedCol).getByText(/要打开的任务/));
    expect(await screen.findByText('任务 #3')).toBeInTheDocument();
    expect(location).toHaveTextContent(/^\/tasks\/3$/);

    fireEvent.click(screen.getByRole('button', { name: 'Close' }));
    await waitFor(() => expect(screen.queryByText('任务 #3')).not.toBeInTheDocument());
    expect(location).toHaveTextContent(/^\/tasks$/);
  });

  it('地址栏里的任务编号不是正整数时忽略，不打开抽屉也不请求它', async () => {
    const getSpy = vi.spyOn(api, 'getTask');
    vi.spyOn(api, 'listTasks').mockResolvedValue({ items: [], total: 0, page: 1, pageSize: 200 });

    renderWith('/tasks/abc', <Tasks />);

    expect(await screen.findByText('暂无近期任务')).toBeInTheDocument();
    expect(screen.queryByText(/^任务 #/)).not.toBeInTheDocument();
    expect(getSpy).not.toHaveBeenCalled();
  });

  it('支持 URL 按 projectId 筛选任务并在卡片上展示所属项目标签（v0.3）', async () => {
    vi.spyOn(api, 'listProjects').mockResolvedValue({ items: [project({ id: 9, name: '支付网关' })] });
    const listSpy = vi.spyOn(api, 'listTasks').mockResolvedValue({
      items: [task({ id: 30, title: '支付对账任务', projectId: 9, projectName: '支付网关', state: 'queued' })],
      total: 1,
      page: 1,
      pageSize: 200,
    });

    renderWith('/tasks?projectId=9', <Tasks />);

    const queuedCol = await screen.findByRole('region', { name: '排队中' });
    expect(within(queuedCol).getByText('支付网关')).toBeInTheDocument();
    expect(listSpy).toHaveBeenCalledWith(expect.objectContaining({ projectId: 9 }));
  });
});
