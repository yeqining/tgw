import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError, api } from '../../api';
import type { PreviewResult } from '../../api/types';
import { agent, executionPolicy, managedAgent, project, task } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import { TaskSubmitDrawer } from '../TaskSubmitDrawer';

function previewResult(over: Partial<PreviewResult> = {}): PreviewResult {
  return {
    agentId: 3,
    source: 'api',
    execution: executionPolicy({ createRoots: ['docs'] }),
    acceptance: { mode: 'manual', criteria: ['检查结果'] },
    budget: { model: 32, tool: 64, debug: 3 },
    policyDigest: 'sha256:preview-digest',
    warnings: ['未预授权修改：每次写入都要等人批准'],
    debugChecks: [],
    ...over,
  };
}

async function fillBasic(dialog: HTMLElement) {
  fireEvent.click(await within(dialog).findByRole('button', { name: 'D:\\code\\demo' }));
  fireEvent.click(within(dialog).getByRole('radio', { name: '人工确认' }));
  fireEvent.change(within(dialog).getByLabelText('人工验收标准'), { target: { value: '检查结果' } });
  fireEvent.change(within(dialog).getByLabelText('任务描述'), { target: { value: '受管任务' } });
}

describe('受管任务的执行范围、预览与提交（T510 契约第 2 节）', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.spyOn(api, 'getProjectAcceptance').mockResolvedValue({ presets: [], version: 0, defaultPlan: null });
    vi.spyOn(api, 'listTaskCwds').mockResolvedValue({ items: ['D:\\code\\demo'] });
  });

  it('受管提交先预览并展示最终范围、预算、验收和风险；确认后回送 policyDigest', async () => {
    const preview = vi.spyOn(api, 'previewTask').mockResolvedValue(previewResult());
    const submit = vi.spyOn(api, 'submitTask').mockResolvedValue(task({ id: 31 }));
    const onCreated = vi.fn();
    renderWith('/tasks', <TaskSubmitDrawer open agents={[managedAgent()]} onClose={vi.fn()} onCreated={onCreated} />);
    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByLabelText('可读目录（每行一个路径）')).toHaveValue('.');
    expect(within(dialog).getByLabelText('可写目录（每行一个路径）')).toHaveValue('.');
    expect(within(dialog).getByLabelText('免批新建目录（每行一个路径）')).toHaveValue('');
    expect(within(dialog).getByLabelText('免批修改目录（每行一个路径）')).toHaveValue('');
    fireEvent.change(within(dialog).getByLabelText('免批新建目录（每行一个路径）'), { target: { value: 'docs' } });
    await fillBasic(dialog);

    // 没有预览时按钮先触发预览，不直接提交
    fireEvent.click(within(dialog).getByRole('button', { name: '预览执行范围' }));
    await waitFor(() =>
      expect(preview).toHaveBeenCalledWith(
        expect.objectContaining({
          cwd: 'D:\\code\\demo',
          prompt: '受管任务',
          acceptance: { mode: 'manual', criteria: ['检查结果'] },
          requireAcceptance: true,
          execution: expect.objectContaining({ readRoots: ['.'], writeRoots: ['.'], createRoots: ['docs'] }),
        }),
      ),
    );
    const previewBody = preview.mock.calls[0][0] as unknown as Record<string, unknown>;
    expect(previewBody).not.toHaveProperty('policyDigest');
    expect(submit).not.toHaveBeenCalled();

    const summary = await within(dialog).findByRole('region', { name: '执行预览摘要' });
    expect(within(summary).getByText('OpenWorker（openworker）')).toBeInTheDocument();
    expect(within(summary).getByText('免批新建：docs')).toBeInTheDocument();
    expect(within(summary).getByText('模型 32 / 工具 64 / 调试 3')).toBeInTheDocument();
    expect(within(summary).getByText('人工确认')).toBeInTheDocument();
    expect(within(summary).getByText(/未预授权修改：每次写入都要等人批准/)).toBeInTheDocument();

    fireEvent.click(within(dialog).getByRole('button', { name: '确认并提交' }));
    await waitFor(() =>
      expect(submit).toHaveBeenCalledWith(
        expect.objectContaining({
          prompt: '受管任务',
          policyDigest: 'sha256:preview-digest',
          execution: expect.objectContaining({ createRoots: ['docs'] }),
        }),
      ),
    );
    expect(onCreated).toHaveBeenCalled();
  });

  it('修改表单或执行范围会作废旧预览；迟到的预览响应不覆盖当前输入', async () => {
    let resolvePreview: ((p: PreviewResult) => void) | null = null;
    const preview = vi.spyOn(api, 'previewTask').mockImplementation(
      () =>
        new Promise<PreviewResult>((resolve) => {
          resolvePreview = resolve;
        }),
    );
    renderWith('/tasks', <TaskSubmitDrawer open agents={[managedAgent()]} onClose={vi.fn()} onCreated={vi.fn()} />);
    const dialog = await screen.findByRole('dialog');
    await fillBasic(dialog);
    fireEvent.click(within(dialog).getByRole('button', { name: '预览执行范围' }));
    await waitFor(() => expect(resolvePreview).not.toBeNull());
    // 预览请求返回前修改表单：旧响应必须被丢弃
    fireEvent.change(within(dialog).getByLabelText('任务描述'), { target: { value: '改过的任务' } });
    await act(async () => {
      resolvePreview?.(previewResult());
    });
    expect(within(dialog).queryByRole('region', { name: '执行预览摘要' })).not.toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: '预览执行范围' })).toBeInTheDocument();
    expect(preview).toHaveBeenCalledTimes(1);

    // 再预览一次成功后，修改执行范围仍会作废预览
    preview.mockResolvedValueOnce(previewResult());
    fireEvent.click(within(dialog).getByRole('button', { name: '预览执行范围' }));
    expect(await within(dialog).findByRole('region', { name: '执行预览摘要' })).toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: '确认并提交' })).toBeInTheDocument();
    fireEvent.change(within(dialog).getByLabelText('免批修改目录（每行一个路径）'), { target: { value: 'src' } });
    expect(within(dialog).queryByRole('region', { name: '执行预览摘要' })).not.toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: '预览执行范围' })).toBeInTheDocument();
  });

  it('摘要过期（409）保留输入并要求重新预览，不自动换摘要重投', async () => {
    vi.spyOn(api, 'previewTask').mockResolvedValue(previewResult());
    const submit = vi
      .spyOn(api, 'submitTask')
      .mockRejectedValue(new ApiError(409, 'policy_digest_mismatch', '策略摘要与提交内容不符：请重新预览'));
    renderWith('/tasks', <TaskSubmitDrawer open agents={[managedAgent()]} onClose={vi.fn()} onCreated={vi.fn()} />);
    const dialog = await screen.findByRole('dialog');
    await fillBasic(dialog);
    fireEvent.click(within(dialog).getByRole('button', { name: '预览执行范围' }));
    await within(dialog).findByRole('region', { name: '执行预览摘要' });
    fireEvent.click(within(dialog).getByRole('button', { name: '确认并提交' }));
    expect(await within(dialog).findByText(/策略摘要与提交内容不符/)).toBeInTheDocument();
    expect(submit).toHaveBeenCalledTimes(1);
    expect(within(dialog).getByLabelText('任务描述')).toHaveValue('受管任务');
    expect(within(dialog).queryByRole('region', { name: '执行预览摘要' })).not.toBeInTheDocument();
    expect(within(dialog).getByRole('button', { name: '预览执行范围' })).toBeInTheDocument();
  });

  it('P1 隐藏受管附件入口；切换为非受管 agent 提示未保存授权且不转发执行字段', async () => {
    const proj = project({ id: 4, cwd: 'D:\\code\\pay', defaultAgentId: 3 });
    vi.spyOn(api, 'previewTask').mockResolvedValue(previewResult());
    const submit = vi.spyOn(api, 'submitTask').mockResolvedValue(task({ id: 32 }));
    renderWith(
      '/tasks',
      <TaskSubmitDrawer
        open
        agents={[managedAgent(), agent()]}
        projects={[proj]}
        defaultProjectId={4}
        onClose={vi.fn()}
        onCreated={vi.fn()}
      />,
    );
    const dialog = await screen.findByRole('dialog');
    expect(await within(dialog).findByText('受管引擎暂不支持附件与项目资料（P1）')).toBeInTheDocument();
    expect(within(dialog).queryByLabelText('上传任务附件')).not.toBeInTheDocument();
    // 编辑执行范围后切换为非受管 agent
    fireEvent.change(within(dialog).getByLabelText('免批新建目录（每行一个路径）'), { target: { value: 'docs' } });
    fireEvent.mouseDown(within(dialog).getByLabelText('指定 agent'));
    fireEvent.click(await screen.findByTitle('claude-code（claude-code）'));
    expect(await within(dialog).findByText(/之前编辑的执行范围授权不会生效/)).toBeInTheDocument();
    expect(within(dialog).queryByLabelText('可读目录（每行一个路径）')).not.toBeInTheDocument();
    // 旧 agent 恢复附件入口与普通提交
    expect(within(dialog).getByLabelText('上传任务附件')).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole('radio', { name: '人工确认' }));
    fireEvent.change(within(dialog).getByLabelText('人工验收标准'), { target: { value: '检查结果' } });
    fireEvent.change(within(dialog).getByLabelText('任务描述'), { target: { value: '普通任务' } });
    fireEvent.click(within(dialog).getByRole('button', { name: '提交任务' }));
    await waitFor(() => expect(submit).toHaveBeenCalled());
    const body = submit.mock.calls[0][0];
    expect(body).not.toHaveProperty('execution');
    expect(body).not.toHaveProperty('policyDigest');
  });
});
