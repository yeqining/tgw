import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '../../api';
import { agent, codexAgent, group, project, task, taskAttachment } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import { TaskSubmitDrawer } from '../TaskSubmitDrawer';

describe('创建任务抽屉（T154）', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.spyOn(api, 'getProjectAcceptance').mockResolvedValue({ presets: [], version: 0, defaultPlan: null });
    vi.spyOn(api, 'listTaskCwds').mockResolvedValue({ items: ['D:\\code\\demo', 'D:\\code\\TGW'] });
  });

  it('起草使用所选组和验收条件，修订失败保留编辑，保存回填后单独提交', async () => {
    vi.spyOn(api, 'listGroups').mockResolvedValue([group()]);
    const draft = vi
      .spyOn(api, 'draftTaskSpec')
      .mockResolvedValueOnce({ content: '# 初稿' })
      .mockRejectedValueOnce(new Error('暂时不可用'));
    const specPath = 'specs/001-报表/spec.md';
    const save = vi.spyOn(api, 'saveTaskSpec').mockResolvedValue({ specPath });
    const submit = vi.spyOn(api, 'submitTask').mockResolvedValue(task());
    renderWith('/tasks', <TaskSubmitDrawer open agents={[agent()]} onClose={vi.fn()} onCreated={vi.fn()} />);
    const dialog = await screen.findByRole('dialog');
    fireEvent.click(await within(dialog).findByRole('button', { name: 'D:\\code\\demo' }));
    fireEvent.change(within(dialog).getByLabelText('任务描述'), { target: { value: '报表' } });
    fireEvent.click(within(dialog).getByRole('radio', { name: '人工确认' }));
    fireEvent.change(within(dialog).getByLabelText('人工验收标准'), { target: { value: '保留公式' } });
    fireEvent.click(within(dialog).getByLabelText(/跳过规格文档/));
    fireEvent.click(within(dialog).getByText('辅助编写 SPEC'));
    const editor = within((await screen.findByLabelText('需求描述')).closest<HTMLElement>('[role="dialog"]')!);
    expect(editor.getByLabelText('规格验收标准')).toHaveValue('保留公式');
    expect(draft).not.toHaveBeenCalled();
    fireEvent.mouseDown(editor.getByLabelText('Token 组'));
    fireEvent.click(await screen.findByTitle('coding-standard'));
    expect(api.listGroups).toHaveBeenCalledWith({ selectable: true });
    fireEvent.click(editor.getByText('生成草稿'));
    expect(await editor.findByDisplayValue('# 初稿')).toBeEnabled();
    expect(draft).toHaveBeenCalledWith(
      expect.objectContaining({ groupId: 7, requirement: '报表', acceptance: '保留公式' }),
      expect.any(AbortSignal),
    );
    expect(save).not.toHaveBeenCalled();
    fireEvent.change(editor.getByLabelText(/SPEC 正文/), { target: { value: '# 已审阅' } });
    fireEvent.change(editor.getByLabelText('修订意见'), { target: { value: '加上异常场景' } });
    fireEvent.click(editor.getByText('按意见修订'));
    expect(await editor.findByText('暂时不可用')).toBeInTheDocument();
    expect(draft).toHaveBeenLastCalledWith(
      expect.objectContaining({ draft: '# 已审阅', feedback: '加上异常场景' }),
      expect.any(AbortSignal),
    );
    draft.mockImplementationOnce(
      (_input, signal) =>
        new Promise((_resolve, reject) => {
          signal.addEventListener('abort', () => reject(new Error('aborted')));
        }),
    );
    fireEvent.click(editor.getByText('按意见修订'));
    fireEvent.click(await editor.findByText('停止生成'));
    await waitFor(() => expect(editor.getByLabelText(/SPEC 正文/)).toBeEnabled());
    expect(editor.getByLabelText('修订意见')).toHaveValue('加上异常场景');
    fireEvent.click(editor.getByText('保存并使用规范'));
    await waitFor(() => expect(within(dialog).getByLabelText('规格文档路径')).toHaveValue(specPath));
    expect(save).toHaveBeenCalledWith({ title: '报表', cwd: 'D:\\code\\demo', content: '# 已审阅' });
    expect(submit).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole('button', { name: '提交任务' }));
    await waitFor(() => expect(submit).toHaveBeenCalledWith(expect.objectContaining({ noSpec: false, specPath })));
  });

  it('无可用组时可手写规范，切换工作目录清除回填路径', async () => {
    vi.spyOn(api, 'listGroups').mockResolvedValue([]);
    vi.spyOn(api, 'saveTaskSpec').mockResolvedValue({ specPath: 'specs/001-demo/spec.md' });
    renderWith('/tasks', <TaskSubmitDrawer open agents={[]} onClose={vi.fn()} onCreated={vi.fn()} />);
    fireEvent.click(await screen.findByRole('button', { name: 'D:\\code\\demo' }));
    fireEvent.click(screen.getByText('辅助编写 SPEC'));
    expect(await screen.findByText(/暂无可用组/)).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText('规范目录标题'), { target: { value: 'demo' } });
    fireEvent.change(screen.getByLabelText(/SPEC 正文/), { target: { value: '# 手写' } });
    fireEvent.click(screen.getByText('保存并使用规范'));
    expect(await screen.findByDisplayValue('specs/001-demo/spec.md')).toBeEnabled();
    fireEvent.click(screen.getByRole('button', { name: 'D:\\code\\TGW' }));
    expect(screen.getByLabelText('规格文档路径')).toHaveValue('');
  });

  it('从最近使用目录点选填入工作目录，提交后触发 onCreated', async () => {
    const created = task({ id: 21, title: '补齐前端测试', cwd: 'D:\\code\\demo', priority: 'high' });
    const submitSpy = vi.spyOn(api, 'submitTask').mockResolvedValue(created);
    const onCreated = vi.fn();

    renderWith(
      '/tasks',
      <TaskSubmitDrawer open agents={[agent(), codexAgent()]} onClose={vi.fn()} onCreated={onCreated} />,
    );

    const dialog = await screen.findByRole('dialog');
    // 最近目录按钮出现，点击直接填入工作目录（不提供目录树浏览）。
    fireEvent.click(await within(dialog).findByRole('button', { name: 'D:\\code\\demo' }));
    expect(within(dialog).getByLabelText('工作目录')).toHaveValue('D:\\code\\demo');

    fireEvent.click(within(dialog).getByRole('radio', { name: '人工确认' }));
    fireEvent.change(within(dialog).getByLabelText('人工验收标准'), { target: { value: '检查提交结果' } });
    fireEvent.change(within(dialog).getByLabelText('任务描述'), { target: { value: '补齐前端测试' } });
    fireEvent.click(within(dialog).getByRole('button', { name: '提交任务' }));

    await waitFor(() =>
      expect(submitSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          cwd: 'D:\\code\\demo',
          prompt: '补齐前端测试',
          acceptance: { mode: 'manual', criteria: ['检查提交结果'] },
          priority: 'medium',
          noSpec: false,
        }),
      ),
    );
    expect(onCreated).toHaveBeenCalledWith(created);
  });

  it('勾选「跳过规格文档」后出现醒目提示并禁用规格路径输入', async () => {
    const created = task({ id: 22, noSpec: true, specPath: null });
    const submitSpy = vi.spyOn(api, 'submitTask').mockResolvedValue(created);
    const onCreated = vi.fn();

    renderWith('/tasks', <TaskSubmitDrawer open agents={[agent()]} onClose={vi.fn()} onCreated={onCreated} />);

    const dialog = await screen.findByRole('dialog');
    fireEvent.change(within(dialog).getByLabelText('工作目录'), { target: { value: 'D:\\code\\demo' } });
    fireEvent.click(within(dialog).getByRole('radio', { name: '人工确认' }));
    fireEvent.change(within(dialog).getByLabelText('人工验收标准'), { target: { value: '检查提交结果' } });
    fireEvent.change(within(dialog).getByLabelText('任务描述'), { target: { value: '临时脚本修复' } });

    const noSpecBox = within(dialog).getByLabelText(/跳过规格文档/);
    expect(within(dialog).queryByText(/缺少规格文档作为行为依据/)).not.toBeInTheDocument();

    fireEvent.click(noSpecBox);
    expect(await within(dialog).findByText(/缺少规格文档作为行为依据/)).toBeInTheDocument();
    expect(within(dialog).getByLabelText('规格文档路径')).toBeDisabled();

    fireEvent.click(within(dialog).getByRole('button', { name: '提交任务' }));
    await waitFor(() =>
      expect(submitSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          cwd: 'D:\\code\\demo',
          prompt: '临时脚本修复',
          noSpec: true,
        }),
      ),
    );
    expect(onCreated).toHaveBeenCalledWith(created);
  });

  it('服务端返回 spec_missing 时显示 spec kit 生成指引', async () => {
    vi.spyOn(api, 'submitTask').mockRejectedValue(
      new ApiError(422, 'spec_missing', '工作目录 D:\\code\\demo 下没有找到规格文档', undefined, undefined, {
        guide: '请先用 spec kit 生成：\n  /speckit.specify 你要做的功能\n  /speckit.plan\n  /speckit.tasks',
      }),
    );
    const onCreated = vi.fn();

    renderWith('/tasks', <TaskSubmitDrawer open agents={[agent()]} onClose={vi.fn()} onCreated={onCreated} />);

    const dialog = await screen.findByRole('dialog');
    fireEvent.change(within(dialog).getByLabelText('工作目录'), { target: { value: 'D:\\code\\demo' } });
    fireEvent.click(within(dialog).getByRole('radio', { name: '人工确认' }));
    fireEvent.change(within(dialog).getByLabelText('人工验收标准'), { target: { value: '检查提交结果' } });
    fireEvent.change(within(dialog).getByLabelText('任务描述'), { target: { value: '新功能' } });
    fireEvent.click(within(dialog).getByRole('button', { name: '提交任务' }));

    expect(await within(dialog).findByText(/没有找到规格文档/)).toBeInTheDocument();
    expect(within(dialog).getByText(/\/speckit\.specify/)).toBeInTheDocument();
    expect(onCreated).not.toHaveBeenCalled();
  });

  it('服务端返回 spec_ambiguous 时列出候选路径，点选后可重新提交', async () => {
    const c1 = 'D:\\code\\demo\\specs\\001\\spec.md';
    const c2 = 'D:\\code\\demo\\specs\\002\\spec.md';
    const created = task({ id: 23, specPath: c2 });
    const submitSpy = vi
      .spyOn(api, 'submitTask')
      .mockRejectedValueOnce(
        new ApiError(422, 'spec_ambiguous', '工作目录下有多份规格文档，请指定用哪一份', undefined, undefined, {
          candidates: [c1, c2],
        }),
      )
      .mockResolvedValueOnce(created);
    const onCreated = vi.fn();

    renderWith('/tasks', <TaskSubmitDrawer open agents={[agent()]} onClose={vi.fn()} onCreated={onCreated} />);

    const dialog = await screen.findByRole('dialog');
    fireEvent.change(within(dialog).getByLabelText('工作目录'), { target: { value: 'D:\\code\\demo' } });
    fireEvent.click(within(dialog).getByRole('radio', { name: '人工确认' }));
    fireEvent.change(within(dialog).getByLabelText('人工验收标准'), { target: { value: '检查提交结果' } });
    fireEvent.change(within(dialog).getByLabelText('任务描述'), { target: { value: '做 002 特性' } });
    fireEvent.click(within(dialog).getByRole('button', { name: '提交任务' }));

    const pick = await within(dialog).findByRole('button', { name: c2 });
    fireEvent.click(pick);
    expect(within(dialog).getByLabelText('规格文档路径')).toHaveValue(c2);

    fireEvent.click(within(dialog).getByRole('button', { name: '提交任务' }));
    await waitFor(() =>
      expect(submitSpy).toHaveBeenLastCalledWith(
        expect.objectContaining({
          cwd: 'D:\\code\\demo',
          specPath: c2,
          noSpec: false,
        }),
      ),
    );
    expect(onCreated).toHaveBeenCalledWith(created);
  });

  it('预选项目时自动填入目录并支持上传大文件附件后随任务一并提交（v0.3）', async () => {
    const proj = project({ id: 4, name: '支付网关', cwd: 'D:\\code\\pay', defaultPriority: 'high' });
    const att = taskAttachment({ id: 88, projectId: 4, draftId: null, fileName: 'error-shot.png', sizeBytes: 2048 });
    const uploadSpy = vi.spyOn(api, 'uploadProjectAttachment').mockResolvedValue(att);
    const created = task({ id: 24, projectId: 4, projectName: '支付网关', cwd: 'D:\\code\\pay' });
    const submitSpy = vi.spyOn(api, 'submitTask').mockResolvedValue(created);
    const onCreated = vi.fn();

    renderWith(
      '/tasks',
      <TaskSubmitDrawer
        open
        agents={[agent()]}
        projects={[proj]}
        defaultProjectId={4}
        onClose={vi.fn()}
        onCreated={onCreated}
      />,
    );

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByLabelText('工作目录')).toHaveValue('D:\\code\\pay');

    const fileInput = within(dialog).getByLabelText('上传任务附件');
    const fakeFile = new File(['png-bytes'], 'error-shot.png', { type: 'image/png' });
    fireEvent.change(fileInput, { target: { files: [fakeFile] } });

    await waitFor(() => expect(uploadSpy).toHaveBeenCalledWith(4, fakeFile));
    expect(await within(dialog).findByText(/error-shot\.png/)).toBeInTheDocument();

    fireEvent.click(within(dialog).getByRole('radio', { name: '人工确认' }));
    fireEvent.change(within(dialog).getByLabelText('人工验收标准'), { target: { value: '检查提交结果' } });
    fireEvent.change(within(dialog).getByLabelText('任务描述'), { target: { value: '修复截图中的报错' } });
    fireEvent.click(within(dialog).getByRole('button', { name: '提交任务' }));

    await waitFor(() =>
      expect(submitSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          cwd: 'D:\\code\\pay',
          projectId: 4,
          priority: 'high',
          attachmentIds: [88],
        }),
      ),
    );
    expect(onCreated).toHaveBeenCalledWith(created);
  });
});
