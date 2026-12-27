import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import type { TaskAcceptance } from '../../api/types';
import { taskDetail, task, agent } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import { AcceptanceBadge, AcceptancePanel } from '../AcceptancePanel';
import { AcceptanceSettings } from '../AcceptanceSettings';
import { TaskSubmitDrawer } from '../TaskSubmitDrawer';

const sample: TaskAcceptance = {
  status: 'reviewing',
  version: 7,
  round: 2,
  digest: 'demo-digest',
  source: 'task',
  reason: '',
  plan: { mode: 'both', checkIds: ['web'], criteria: ['列表完整', '保留筛选'] },
  results: [{ id: 'web', name: '组件回归', status: 'passed', summary: '2 项均已通过', durationMs: 300, exitCode: 0 }],
};
function show(overrides: Partial<TaskAcceptance> = {}) {
  const decision = vi.spyOn(api, 'decideAcceptance').mockResolvedValue(task());
  const acceptance = { ...sample, ...overrides };
  const detail = taskDetail({ id: 9, state: 'done', acceptance });
  renderWith('/tasks/9', <AcceptancePanel detail={detail} onChanged={vi.fn()} />);
  return decision;
}

describe('任务验收与交付', () => {
  beforeEach(() => vi.restoreAllMocks());
  it('兼容提交执行成功后列表和详情仍标为未验收，内部规范任务不显示该标签', () => {
    const legacy = taskDetail({ state: 'done', taskKind: 'normal', acceptance: undefined });
    const spec = taskDetail({ state: 'done', taskKind: 'spec_gen', acceptance: undefined });
    renderWith(
      '/tasks',
      <>
        <AcceptanceBadge task={legacy} />
        <AcceptancePanel detail={legacy} onChanged={vi.fn()} />
        <AcceptanceBadge task={spec} />
        <AcceptancePanel detail={spec} onChanged={vi.fn()} />
      </>,
    );
    expect(screen.getByText('未验收')).toBeInTheDocument();
    expect(screen.getByText('执行成功 · 未验收')).toBeInTheDocument();
    expect(screen.queryByText('验收通过')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '确认通过' })).not.toBeInTheDocument();
  });
  it('未指定验收方式时不提交新任务', async () => {
    vi.spyOn(api, 'listTaskCwds').mockResolvedValue({ items: [] });
    const submit = vi.spyOn(api, 'submitTask');
    renderWith('/tasks', <TaskSubmitDrawer open agents={[agent()]} onCreated={vi.fn()} onClose={vi.fn()} />);
    const dialog = within(await screen.findByRole('dialog'));
    fireEvent.change(dialog.getByLabelText('工作目录'), { target: { value: 'D:\\demo' } });
    fireEvent.change(dialog.getByLabelText('任务描述'), { target: { value: '完成交付' } });
    fireEvent.click(dialog.getByRole('button', { name: '提交任务' }));
    expect(await dialog.findByText('请选择验收方式')).toBeInTheDocument();
    expect(submit).not.toHaveBeenCalled();
  });
  it('双重验收展示检查结果并要求逐项勾选后再确认', async () => {
    const decision = show();
    expect(screen.getByText('2 项均已通过')).toBeInTheDocument();
    const approve = screen.getByRole('button', { name: '确认通过' });
    fireEvent.click(screen.getByLabelText('列表完整'));
    expect(approve).toBeDisabled();
    fireEvent.click(screen.getByLabelText('保留筛选'));
    expect(decision).not.toHaveBeenCalled();
    fireEvent.click(approve);
    await waitFor(() =>
      expect(decision).toHaveBeenCalledWith(
        9,
        'approve',
        expect.objectContaining({ version: 7, requestId: expect.any(String), checked: [0, 1] }),
      ),
    );
  });
  it('人工退回必须填写原因且不会自动返工', async () => {
    const decision = show({ plan: { mode: 'manual', criteria: ['检查交付'] }, results: [] });
    fireEvent.click(screen.getByRole('button', { name: '退回并说明原因' }));
    const dialog = within(await screen.findByRole('dialog'));
    const reject = dialog.getByRole('button', { name: '确认退回' });
    expect(reject).toBeDisabled();
    fireEvent.change(dialog.getByLabelText('退回原因'), { target: { value: '缺少截图' } });
    fireEvent.click(reject);
    await waitFor(() =>
      expect(decision).toHaveBeenCalledWith(9, 'reject', expect.objectContaining({ reason: '缺少截图' })),
    );
    expect(decision).toHaveBeenCalledTimes(1);
  });
  it('检查失败后仅重跑检查不会发起返工', async () => {
    const decision = show({ status: 'failed', reason: '断言失败', results: [] });
    expect(screen.queryByRole('button', { name: '确认通过' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '仅重跑检查' }));
    await waitFor(() => expect(decision).toHaveBeenCalledWith(9, 'rerun', expect.objectContaining({ version: 7 })));
    expect(decision).toHaveBeenCalledTimes(1);
  });
  it('返工需二次确认并传递附加说明', async () => {
    const decision = show({ status: 'rejected', reason: '失败任务不可见' });
    fireEvent.click(screen.getByRole('button', { name: '让 agent 返工' }));
    const dialog = within(await screen.findByRole('dialog'));
    expect(dialog.getByText('失败任务不可见')).toBeInTheDocument();
    expect(decision).not.toHaveBeenCalled();
    fireEvent.change(dialog.getByLabelText('补充说明'), { target: { value: '先修复窄屏' } });
    fireEvent.click(dialog.getByRole('button', { name: '确认并启动返工' }));
    await waitFor(() =>
      expect(decision).toHaveBeenCalledWith(9, 'rework', expect.objectContaining({ reason: '先修复窄屏' })),
    );
  });
  it('项目默认方案可以同时要求预设检查和人工验收', async () => {
    const config = {
      defaultPlan: null,
      presets: [{ id: 'unit', name: '组件测试', program: 'node', args: ['verify.mjs'], timeoutSec: 120 }],
      version: 1,
    };
    vi.spyOn(api, 'getProjectAcceptance').mockResolvedValue(config);
    const save = vi.spyOn(api, 'putProjectAcceptance').mockResolvedValue(config);
    renderWith('/projects/2?tab=settings', <AcceptanceSettings projectId={2} />);
    fireEvent.click(await screen.findByRole('radio', { name: '自动检查＋人工确认' }));
    fireEvent.click(screen.getByRole('checkbox', { name: '组件测试' }));
    fireEvent.change(screen.getByLabelText('人工验收标准'), { target: { value: '甲\n乙' } });
    fireEvent.click(screen.getByRole('button', { name: '保存验收设置' }));
    await waitFor(() =>
      expect(save).toHaveBeenCalledWith(2, {
        ...config,
        defaultPlan: { mode: 'both', checkIds: ['unit'], criteria: ['甲', '乙'] },
      }),
    );
  });
});
