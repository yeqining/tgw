import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError, api } from '../../api';
import type { ExecutionPending, ExecutionSnapshot, TaskDetail } from '../../api/types';
import { T0, executionPolicy, executionSnapshot, taskDetail, taskRun } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import { TaskDetailDrawer } from '../TaskDetail';

const named = (text: string) => new RegExp(`^\\s*${[...text].join('\\s*')}\\s*$`);

const GOOD_DIFF = JSON.stringify({
  kind: 'modify',
  added: 12,
  removed: 3,
  beforeBytes: 1200,
  afterBytes: 1500,
  beforeDigest: 'a'.repeat(64),
  afterDigest: 'b'.repeat(64),
});

function approvalPending(over: Partial<ExecutionPending> = {}): ExecutionPending {
  return {
    interactionId: 'ix-approval',
    kind: 'approval',
    actions: ['approve_once', 'deny'],
    expectedDigest: 'digest-approval',
    summary: '请求修改 src/app.ts',
    tool: 'patch',
    path: 'src/app.ts',
    before: 'before-digest',
    after: 'after-digest',
    diff: GOOD_DIFF,
    source: { runId: 'run-a', turnId: 'turn-1' },
    ...over,
  };
}

function managedDetail(over: Partial<TaskDetail> = {}, snap: Partial<ExecutionSnapshot> = {}): TaskDetail {
  return taskDetail({
    id: 9,
    state: 'paused',
    needsAction: true,
    waitReason: 'approval',
    execution: executionSnapshot({ waitReason: 'approval', pending: [approvalPending()], ...snap }),
    ...over,
  });
}

async function openDrawer(detail: TaskDetail) {
  let server = detail;
  vi.spyOn(api, 'getTask').mockImplementation(async () => server);
  vi.spyOn(api, 'getExecutionEvents').mockImplementation(async (_id, after = 0) => ({
    items: [],
    nextAfter: after,
    hasMore: false,
  }));
  const rendered = renderWith('/tasks/9', <TaskDetailDrawer taskId={9} onClose={vi.fn()} />);
  const dialog = await screen.findByRole('dialog');
  await within(dialog).findByText(/受管执行/);
  return {
    dialog,
    unmount: rendered.unmount,
    setServer: (next: TaskDetail) => {
      server = next;
    },
  };
}

function modalByTitle(title: string): HTMLElement {
  const el = screen.getByText(title, { selector: '.ant-modal-title' });
  const dialog = el.closest<HTMLElement>('[role="dialog"]');
  if (!dialog) throw new Error(`找不到标题为「${title}」的对话框`);
  return dialog;
}

describe('受管执行详情与待办（T510 契约第 3 至 5 节）', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it('待批准展示脱敏差异摘要；批准回送 expectedDigest 与版本', async () => {
    const decide = vi
      .spyOn(api, 'decideExecution')
      .mockResolvedValue(executionSnapshot({ waitReason: '', pending: [] }));
    const { dialog } = await openDrawer(managedDetail());
    // 默认进入待办分区
    expect(within(dialog).getByText('差异摘要（脱敏，不含原文）')).toBeInTheDocument();
    expect(within(dialog).getByText('新增 12 行 / 删除 3 行')).toBeInTheDocument();
    expect(within(dialog).getByText('写前 1200 → 写后 1500')).toBeInTheDocument();
    expect(within(dialog).getByText('运行 run-a · 轮次 turn-1')).toBeInTheDocument();
    expect(within(dialog).getByText('a'.repeat(64))).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole('button', { name: '批准一次' }));
    await waitFor(() =>
      expect(decide).toHaveBeenCalledWith(
        9,
        'ix-approval',
        expect.objectContaining({
          round: 1,
          version: 2,
          action: 'approve_once',
          expectedDigest: 'digest-approval',
          requestId: expect.any(String),
        }),
      ),
    );
  });

  it('差异摘要缺失或损坏时禁止批准，仍可拒绝', async () => {
    const decide = vi
      .spyOn(api, 'decideExecution')
      .mockResolvedValue(executionSnapshot({ waitReason: '', pending: [] }));
    await openDrawer(managedDetail({}, { pending: [approvalPending({ diff: '{broken-json' })] }));
    expect(await screen.findByText(/无法安全审阅/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '批准一次' })).toBeDisabled();
    const deny = screen.getByRole('button', { name: named('拒绝') });
    expect(deny).toBeEnabled();
    fireEvent.click(deny);
    await waitFor(() =>
      expect(decide).toHaveBeenCalledWith(
        9,
        'ix-approval',
        expect.objectContaining({ action: 'deny', expectedDigest: 'digest-approval' }),
      ),
    );
  });

  it('409 冲突撤销旧操作入口并重取详情，不自动重放', async () => {
    const decide = vi
      .spyOn(api, 'decideExecution')
      .mockRejectedValue(new ApiError(409, 'version_conflict', '快照已过期，请刷新后重试'));
    const { dialog } = await openDrawer(managedDetail());
    const getTask = vi.spyOn(api, 'getTask');
    const before = getTask.mock.calls.length;
    fireEvent.click(within(dialog).getByRole('button', { name: '批准一次' }));
    expect(await screen.findByText(/冲突（409）/)).toBeInTheDocument();
    await waitFor(() => expect(getTask.mock.calls.length).toBeGreaterThan(before));
    expect(within(dialog).getByRole('button', { name: '批准一次' })).toBeDisabled();
    expect(decide).toHaveBeenCalledTimes(1);
  });

  it('响应丢失只能以同一请求号重试相同内容', async () => {
    const decide = vi
      .spyOn(api, 'decideExecution')
      .mockRejectedValueOnce(new ApiError(0, 'network', '无法连接网关，请确认 TGW 正在运行'))
      .mockResolvedValueOnce(executionSnapshot({ waitReason: '', pending: [] }));
    const { dialog } = await openDrawer(managedDetail());
    fireEvent.click(within(dialog).getByRole('button', { name: '批准一次' }));
    expect(await screen.findByText(/响应丢失/)).toBeInTheDocument();
    const first = decide.mock.calls[0][2];
    expect(within(dialog).getByRole('button', { name: '批准一次' })).toBeDisabled();
    fireEvent.click(within(dialog).getByRole('button', { name: '同号重试' }));
    await waitFor(() => expect(decide).toHaveBeenCalledTimes(2));
    expect(decide.mock.calls[1][2]).toEqual(first);
  });

  it('待回答只提交用户选中的原选项，不默认代选', async () => {
    const decide = vi
      .spyOn(api, 'decideExecution')
      .mockResolvedValue(executionSnapshot({ waitReason: '', pending: [] }));
    const pending: ExecutionPending = {
      interactionId: 'ix-q',
      kind: 'question',
      actions: ['answer'],
      question: '选择哪个分支？',
      options: ['甲方案', '乙方案'],
      summary: '引擎提问',
    };
    await openDrawer(managedDetail({ waitReason: 'question' }, { waitReason: 'question', pending: [pending] }));
    const submit = await screen.findByRole('button', { name: '提交回答' });
    expect(submit).toBeDisabled();
    fireEvent.click(screen.getByRole('radio', { name: '乙方案' }));
    expect(submit).toBeEnabled();
    fireEvent.click(submit);
    await waitFor(() =>
      expect(decide).toHaveBeenCalledWith(9, 'ix-q', expect.objectContaining({ action: 'answer', answer: '乙方案' })),
    );
  });

  it('待追加预算展示追加前后余额，追加动作只发 extend_budget', async () => {
    const decide = vi
      .spyOn(api, 'decideExecution')
      .mockResolvedValue(executionSnapshot({ waitReason: '', pending: [] }));
    const snap = executionSnapshot({ waitReason: 'budget' });
    const pending: ExecutionPending = {
      interactionId: 'budget',
      kind: 'budget',
      actions: ['extend_budget'],
      budget: snap.budget,
      summary: '预算已用完',
    };
    await openDrawer(managedDetail({ waitReason: 'budget' }, { waitReason: 'budget', pending: [pending] }));
    expect(await screen.findByText('模型 64 / 工具 128 / 调试 6')).toBeInTheDocument();
    expect(screen.getByText('模型 59 / 工具 119 / 调试 6')).toBeInTheDocument();
    expect(screen.getByText(/已用量和计时不变/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '追加预算并继续' }));
    await waitFor(() =>
      expect(decide).toHaveBeenCalledWith(9, 'budget', expect.objectContaining({ action: 'extend_budget' })),
    );
  });

  it('待核对：确认现场需要接受时长下界并原值回送 acceptedActiveMs', async () => {
    const decide = vi
      .spyOn(api, 'decideExecution')
      .mockResolvedValue(executionSnapshot({ waitReason: '', pending: [] }));
    const pending: ExecutionPending = {
      interactionId: 'reconcile',
      kind: 'reconcile',
      actions: ['reconcile'],
      expectedDigest: 'digest-reconcile',
      resolutions: ['keep', 'replan'],
      activeLowerBoundMs: 5000,
      summary: '有 1 项动作需要核对',
      items: [
        {
          callId: 'call-1',
          tool: 'patch',
          target: 'src/a.ts',
          status: 'unknown',
          before: 'b1',
          expected: 'e1',
          current: 'c1',
          resultCode: 'interrupted',
        },
      ],
    };
    await openDrawer(managedDetail({ waitReason: 'reconcile' }, { waitReason: 'reconcile', pending: [pending] }));
    expect(await screen.findByText('src/a.ts')).toBeInTheDocument();
    expect(screen.getByText(/活动时长有未核实的下界：5000 毫秒/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('radio', { name: '确认现场（保留现有进度）' }));
    const submit = screen.getByRole('button', { name: '提交核对' });
    expect(submit).toBeDisabled();
    fireEvent.click(screen.getByRole('checkbox', { name: /我确认活动时长有未核实的下界/ }));
    expect(submit).toBeEnabled();
    fireEvent.click(submit);
    await waitFor(() =>
      expect(decide).toHaveBeenCalledWith(
        9,
        'reconcile',
        expect.objectContaining({
          action: 'reconcile',
          expectedDigest: 'digest-reconcile',
          resolution: 'keep',
          acceptedActiveMs: 5000,
        }),
      ),
    );
  });

  it('待核对：重新规划必须填写剩余目标并沿用本轮余额', async () => {
    const decide = vi
      .spyOn(api, 'decideExecution')
      .mockResolvedValue(executionSnapshot({ waitReason: '', pending: [] }));
    const pending: ExecutionPending = {
      interactionId: 'reconcile',
      kind: 'reconcile',
      actions: ['reconcile'],
      expectedDigest: 'digest-reconcile',
      resolutions: ['replan'],
      summary: '有 1 项动作需要核对',
      items: [],
    };
    await openDrawer(managedDetail({ waitReason: 'reconcile' }, { waitReason: 'reconcile', pending: [pending] }));
    fireEvent.click(await screen.findByRole('radio', { name: '重新规划（填写剩余目标）' }));
    const submit = screen.getByRole('button', { name: '提交核对' });
    expect(submit).toBeDisabled();
    fireEvent.change(screen.getByLabelText('剩余目标'), { target: { value: '完成剩余页面' } });
    expect(submit).toBeEnabled();
    fireEvent.click(submit);
    await waitFor(() =>
      expect(decide).toHaveBeenCalledWith(
        9,
        'reconcile',
        expect.objectContaining({
          action: 'reconcile',
          resolution: 'replan',
          remainingGoal: '完成剩余页面',
        }),
      ),
    );
    const payload = decide.mock.calls[0][2];
    expect(payload).not.toHaveProperty('acceptedActiveMs');
  });

  it('安全待办只回送 expectedDigest 请求复核，不传 resolution', async () => {
    const decide = vi
      .spyOn(api, 'decideExecution')
      .mockResolvedValue(executionSnapshot({ waitReason: '', pending: [] }));
    const pending: ExecutionPending = {
      interactionId: 'safety',
      kind: 'safety',
      actions: ['reconcile'],
      expectedDigest: 'digest-safety',
      code: 'root_identity_changed',
      summary: '引擎的安全检查不可用（root_identity_changed）',
    };
    await openDrawer(managedDetail({ waitReason: 'safety' }, { waitReason: 'safety', pending: [pending] }));
    expect(await screen.findByText(/保护失败原因：root_identity_changed/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '恢复后请求复核' }));
    await waitFor(() => expect(decide).toHaveBeenCalled());
    const payload = decide.mock.calls[0][2];
    expect(payload).toMatchObject({ action: 'reconcile', expectedDigest: 'digest-safety' });
    expect(payload).not.toHaveProperty('resolution');
  });

  it('私有会话仅在明确确认后发送 confirm:true，清除后显示已清除', async () => {
    const retained = executionSnapshot({
      waitReason: '',
      session: { state: 'retained', canClear: true, expiresAt: T0 + 86_400_000, reason: '' },
    });
    const cleared = executionSnapshot({
      waitReason: '',
      session: { state: 'cleared', canClear: false, expiresAt: null, reason: '' },
    });
    const detail = managedDetail({ state: 'done', needsAction: false, waitReason: null }, retained);
    const { setServer } = await openDrawer(detail);
    const clear = vi.spyOn(api, 'clearExecutionSession').mockImplementation(async () => {
      setServer({ ...detail, execution: cleared });
      return cleared;
    });
    expect(await screen.findByText(/预计保留至/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '清除私有会话' }));
    const modal = modalByTitle('清除私有会话');
    const confirm = within(modal).getByRole('button', { name: '确认清除' });
    expect(confirm).toBeDisabled();
    fireEvent.click(within(modal).getByRole('checkbox'));
    expect(confirm).toBeEnabled();
    fireEvent.click(confirm);
    await waitFor(() =>
      expect(clear).toHaveBeenCalledWith(9, {
        round: 1,
        version: 2,
        requestId: expect.any(String),
        confirm: true,
      }),
    );
    expect(await screen.findByText('已清除')).toBeInTheDocument();
  });

  it('收紧权限只允许缩小范围且不能修改必交物，确认后回送策略', async () => {
    const policy = executionPolicy({
      readRoots: ['src'],
      writeRoots: ['src'],
      requiredFiles: [{ path: 'docs/a.md', change: 'either' }],
      debugCheckIds: ['unit'],
    });
    const snap = executionSnapshot({ waitReason: '', pending: [], policy });
    const restrict = vi
      .spyOn(api, 'restrictExecution')
      .mockResolvedValue(executionSnapshot({ waitReason: '', pending: [], policy }));
    await openDrawer(managedDetail({ state: 'running', needsAction: false, waitReason: null }, snap));
    fireEvent.click(await screen.findByRole('button', { name: '收紧权限' }));
    const modal = modalByTitle('收紧执行权限');
    expect(within(modal).getByText('收紧后的影响')).toBeInTheDocument();
    expect(within(modal).queryByRole('button', { name: '添加必交文件' })).not.toBeInTheDocument();
    const read = within(modal).getByLabelText('可读目录（每行一个路径）');
    fireEvent.change(read, { target: { value: 'src\nlib' } });
    expect(await within(modal).findByText(/只能收紧：可读目录里的「lib」不在当前策略里/)).toBeInTheDocument();
    expect(within(modal).getByRole('button', { name: '确认收紧' })).toBeDisabled();
    fireEvent.change(read, { target: { value: '' } });
    const confirm = within(modal).getByRole('button', { name: '确认收紧' });
    expect(confirm).toBeEnabled();
    fireEvent.click(confirm);
    await waitFor(() =>
      expect(restrict).toHaveBeenCalledWith(
        9,
        expect.objectContaining({
          round: 1,
          version: 2,
          requestId: expect.any(String),
          execution: expect.objectContaining({
            readRoots: [],
            writeRoots: ['src'],
            requiredFiles: [{ path: 'docs/a.md', change: 'either' }],
            debugCheckIds: ['unit'],
          }),
        }),
      ),
    );
  });

  it('步骤分区展示预算、轮次与事件；文件分区区分交付来源与回执状态', async () => {
    const snap = executionSnapshot({
      round: 2,
      waitReason: '',
      pending: [],
      policy: executionPolicy({ requiredFiles: [{ path: 'docs/a.md', change: 'either' }] }),
      artifacts: [
        {
          path: 'docs/a.md',
          change: 'either',
          before: 'absent',
          after: 'hash-a',
          source: 'carried',
          status: 'unfulfilled',
          deliverySource: 'external',
          fromAcceptanceRound: 1,
          fromSource: 'engine',
        },
      ],
      receipts: [
        {
          round: 2,
          runId: 'run-b',
          tool: 'patch',
          target: 'src/b.ts',
          status: 'denied',
          resultCode: 'denied',
          summary: '没有写权限',
          change: 'modify',
        },
        {
          round: 2,
          runId: 'run-b',
          tool: 'check',
          target: 'unit',
          status: 'confirmed',
          resultCode: 'ok',
          summary: '检查通过',
        },
        {
          round: 2,
          runId: 'run-b',
          tool: 'patch',
          target: 'src/c.ts',
          status: 'unknown',
          resultCode: 'interrupted',
          summary: '结果不明',
        },
      ],
    });
    const detail = managedDetail(
      {
        state: 'running',
        needsAction: false,
        waitReason: null,
        runs: [taskRun({ runId: 'run-b', seq: 2, executionRound: 2, generation: 1, attempt: 1 })],
      },
      snap,
    );
    const { dialog } = await openDrawer(detail);
    // 默认在步骤分区
    expect(await within(dialog).findByText('模型 32 / 工具 64 / 调试 3')).toBeInTheDocument();
    expect(within(dialog).getByText(/时限为空：不限时/)).toBeInTheDocument();
    expect(within(dialog).getByText('第 2 轮 · 代 1 · 尝试 1')).toBeInTheDocument();
    expect(within(dialog).getByText('活动时长 / 运行时限')).toBeInTheDocument();
    // 文件分区
    fireEvent.click(within(dialog).getByRole('tab', { name: /文件/ }));
    expect(await within(dialog).findByText('外部交付')).toBeInTheDocument();
    expect(within(dialog).getAllByText(/第 1 轮 · 引擎写入/).length).toBeGreaterThanOrEqual(1);
    expect(within(dialog).getAllByText('已拒绝').length).toBeGreaterThanOrEqual(1);
    expect(within(dialog).getAllByText('结果不明').length).toBeGreaterThanOrEqual(1);
    expect(within(dialog).getByText('已确认')).toBeInTheDocument();
    // 验收分区并列执行轮次与验收轮次，无方案时保留历史标识
    fireEvent.click(within(dialog).getByRole('tab', { name: '验收' }));
    expect(await within(dialog).findByText('执行轮次与验收轮次')).toBeInTheDocument();
    expect(within(dialog).getByText(/当前第 2 轮/)).toBeInTheDocument();
    expect(within(dialog).getAllByText('无验收方案').length).toBeGreaterThanOrEqual(1);
  });
});

describe('新建审批的脱敏差异摘要（真实宿主格式）', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it('create 允许空的写前摘要并可以批准；modify 缺写前摘要仍禁止盲批', async () => {
    const createDiff = JSON.stringify({
      kind: 'create',
      added: 1,
      removed: 0,
      beforeBytes: 0,
      afterBytes: 37,
      beforeDigest: '',
      afterDigest: 'c'.repeat(64),
    });
    const { dialog, unmount } = await openDrawer(
      managedDetail(
        {},
        { pending: [approvalPending({ tool: 'project__create', path: 'reports/a.md', diff: createDiff })] },
      ),
    );
    expect(within(dialog).getByText('差异摘要（脱敏，不含原文）')).toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: '批准一次' })).toBeEnabled();
    expect(within(dialog).getByText('写前摘要').closest('tr')).toHaveTextContent('—');
    unmount();

    const badModify = JSON.stringify({ ...JSON.parse(GOOD_DIFF), beforeDigest: '' });
    const second = await openDrawer(managedDetail({}, { pending: [approvalPending({ diff: badModify })] }));
    expect(within(second.dialog).getByText('无法安全审阅：差异摘要字段不全或已损坏，无法安全审阅')).toBeInTheDocument();
    expect(within(second.dialog).getByRole('button', { name: '批准一次' })).toBeDisabled();
  });
});
