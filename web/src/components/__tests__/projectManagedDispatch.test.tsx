import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError, api } from '../../api';
import type { PreviewResult } from '../../api/types';
import {
  agent,
  executionPolicy,
  managedAgent,
  projectDetail,
  projectSpecDetail,
  task,
  taskDraft,
} from '../../test/fixtures';
import { renderWith } from '../../test/render';
import { ProjectSpecTab } from '../ProjectSpecTab';

function draftPreview(over: Partial<PreviewResult> = {}): PreviewResult {
  return {
    agentId: 3,
    source: 'draft',
    execution: executionPolicy({ createRoots: ['docs'] }),
    acceptance: { mode: 'manual', criteria: ['核对'] },
    budget: { model: 32, tool: 64, debug: 3 },
    policyDigest: 'sha256:draft-digest',
    warnings: [],
    debugChecks: [],
    dependsOn: [],
    ...over,
  };
}

function baseMocks() {
  vi.spyOn(api, 'getProjectAcceptance').mockResolvedValue({ presets: [], version: 0, defaultPlan: null });
  vi.spyOn(api, 'getProjectSpec').mockResolvedValue(projectSpecDetail());
  vi.spyOn(api, 'listProjectAttachments').mockResolvedValue({ items: [] });
}

const AGENTS = [managedAgent(), agent()];

describe('受管草稿的预览摘要与整批调度（T510 契约第 2 节）', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    baseMocks();
  });

  it('打开调度弹窗自动预览受管草稿，确认后以十进制草稿 ID 为键回送 policyDigests', async () => {
    const managedDraft = taskDraft({
      id: 101,
      agentId: 3,
      specGenTaskId: 5,
      acceptance: { mode: 'manual', criteria: ['核对'] },
    });
    const oldDraft = taskDraft({
      id: 102,
      title: '旧 agent 草稿',
      agentId: 1,
      acceptance: { mode: 'manual', criteria: ['核对'] },
    });
    vi.spyOn(api, 'listProjectDrafts').mockResolvedValue({ items: [managedDraft, oldDraft] });
    const preview = vi.spyOn(api, 'previewTask').mockResolvedValue(draftPreview({ policyDigest: 'sha256:draft-101' }));
    const dispatch = vi.spyOn(api, 'dispatchProjectDrafts').mockResolvedValue({ items: [task({ id: 90 })] });
    renderWith('/projects/1', <ProjectSpecTab project={projectDetail()} agents={AGENTS} onProjectChanged={vi.fn()} />);

    expect(await screen.findByText(/Phase 1: 数据模型/)).toBeInTheDocument();
    await waitFor(() => expect(document.querySelector('[data-draft-id="101"]')).not.toBeNull());
    // 受管草稿卡片隐藏上传附件入口；旧 agent 草稿保留
    const managedCard = document.querySelector<HTMLElement>('[data-draft-id="101"]')!;
    expect(within(managedCard).queryByRole('button', { name: '上传附件' })).not.toBeInTheDocument();
    expect(within(managedCard).getByText('受管引擎')).toBeInTheDocument();
    const oldCard = document.querySelector<HTMLElement>('[data-draft-id="102"]')!;
    expect(within(oldCard).getByRole('button', { name: '上传附件' })).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: '开始调度全部' }));
    const modal = await screen.findByRole('dialog');
    await waitFor(() => expect(preview).toHaveBeenCalledWith({ projectId: 1, draftId: 101, requireAcceptance: true }));
    expect(preview).toHaveBeenCalledTimes(1); // 旧 agent 草稿不预览
    const summary = await within(modal).findByRole('region', { name: '执行预览摘要' });
    expect(within(summary).getByText('OpenWorker（openworker）')).toBeInTheDocument();
    expect(within(modal).getByText('确认版本 #5')).toBeInTheDocument();
    expect(within(modal).getByText(/最终 agent：claude-code（claude-code）/)).toBeInTheDocument();

    fireEvent.click(within(modal).getByRole('button', { name: '确认调度' }));
    await waitFor(() => expect(dispatch).toHaveBeenCalledWith(1, [101, 102], undefined, { '101': 'sha256:draft-101' }));
  });

  it('摘要漂移时整批拒绝、保留输入并作废旧预览，再次确认先重新预览', async () => {
    vi.spyOn(api, 'listProjectDrafts').mockResolvedValue({
      items: [
        taskDraft({
          id: 101,
          agentId: 3,
          acceptance: { mode: 'manual', criteria: ['核对'] },
        }),
      ],
    });
    const preview = vi.spyOn(api, 'previewTask').mockResolvedValue(draftPreview());
    const dispatch = vi
      .spyOn(api, 'dispatchProjectDrafts')
      .mockRejectedValueOnce(new ApiError(409, 'policy_digest_mismatch', '草稿 #101 或前置任务已变化，请重新预览'))
      .mockResolvedValueOnce({ items: [task({ id: 91 })] });
    renderWith('/projects/1', <ProjectSpecTab project={projectDetail()} agents={AGENTS} onProjectChanged={vi.fn()} />);
    await screen.findByText(/Phase 1: 数据模型/);
    fireEvent.click(screen.getByRole('button', { name: '开始调度全部' }));
    const modal = await screen.findByRole('dialog');
    await within(modal).findByRole('region', { name: '执行预览摘要' });
    fireEvent.click(within(modal).getByRole('button', { name: '确认调度' }));
    expect(await within(modal).findByText(/或前置任务已变化/)).toBeInTheDocument();
    expect(dispatch).toHaveBeenCalledTimes(1);
    expect(within(modal).queryByRole('region', { name: '执行预览摘要' })).not.toBeInTheDocument();

    // 再次确认会先重新预览，而不是直接用旧摘要重投
    fireEvent.click(within(modal).getByRole('button', { name: '确认调度' }));
    await waitFor(() => expect(preview).toHaveBeenCalledTimes(2));
    expect(dispatch).toHaveBeenCalledTimes(1);
    await within(modal).findByRole('region', { name: '执行预览摘要' });
    fireEvent.click(within(modal).getByRole('button', { name: '确认调度' }));
    await waitFor(() => expect(dispatch).toHaveBeenCalledTimes(2));
    expect(dispatch).toHaveBeenLastCalledWith(1, [101], undefined, { '101': 'sha256:draft-digest' });
  });

  it('带本批验收覆盖时预览与调度使用同一份方案；修改方案会作废旧预览', async () => {
    vi.spyOn(api, 'listProjectDrafts').mockResolvedValue({
      items: [taskDraft({ id: 101, agentId: 3, acceptance: undefined })],
    });
    const preview = vi
      .spyOn(api, 'previewTask')
      .mockResolvedValue(draftPreview({ policyDigest: 'sha256:batch-digest' }));
    const dispatch = vi.spyOn(api, 'dispatchProjectDrafts').mockResolvedValue({ items: [task({ id: 92 })] });
    renderWith('/projects/1', <ProjectSpecTab project={projectDetail()} agents={AGENTS} onProjectChanged={vi.fn()} />);
    await screen.findByText(/Phase 1: 数据模型/);
    fireEvent.click(screen.getByRole('button', { name: '开始调度全部' }));
    const modal = await screen.findByRole('dialog');
    expect(preview).not.toHaveBeenCalled();

    fireEvent.click(within(modal).getByRole('radio', { name: '人工确认' }));
    fireEvent.change(within(modal).getByLabelText('人工验收标准'), { target: { value: '审阅交付' } });
    fireEvent.click(within(modal).getByRole('button', { name: '确认调度' }));
    await waitFor(() =>
      expect(preview).toHaveBeenCalledWith({
        projectId: 1,
        draftId: 101,
        requireAcceptance: true,
        acceptance: { mode: 'manual', criteria: ['审阅交付'] },
      }),
    );
    // 修改本批方案：旧预览失效
    fireEvent.change(within(modal).getByLabelText('人工验收标准'), { target: { value: '审阅交付和截图' } });
    expect(within(modal).queryByRole('region', { name: '执行预览摘要' })).not.toBeInTheDocument();
    fireEvent.click(within(modal).getByRole('button', { name: '确认调度' }));
    await waitFor(() => expect(preview).toHaveBeenCalledTimes(2));
    await within(modal).findByRole('region', { name: '执行预览摘要' });
    fireEvent.click(within(modal).getByRole('button', { name: '确认调度' }));
    await waitFor(() =>
      expect(dispatch).toHaveBeenCalledWith(
        1,
        [101],
        { mode: 'manual', criteria: ['审阅交付和截图'] },
        { '101': 'sha256:batch-digest' },
      ),
    );
  });

  it('受管草稿可保存执行范围覆盖；切换为非受管 agent 后保存会清除覆盖', async () => {
    const managedProject = projectDetail({ defaultAgentId: 3 });
    const draft = taskDraft({
      id: 105,
      agentId: null,
      execution: executionPolicy({ modifyRoots: ['src'] }),
      acceptance: { mode: 'manual', criteria: ['核对'] },
    });
    vi.spyOn(api, 'listProjectDrafts').mockResolvedValue({ items: [draft] });
    const patch = vi.spyOn(api, 'patchProjectDraft').mockResolvedValue(draft);
    const create = vi.spyOn(api, 'createProjectDraft').mockResolvedValue(taskDraft({ id: 106 }));
    renderWith('/projects/1', <ProjectSpecTab project={managedProject} agents={AGENTS} onProjectChanged={vi.fn()} />);
    await waitFor(() => expect(document.querySelector('[data-draft-id="105"]')).not.toBeNull());
    expect(screen.getByText('执行范围已覆盖')).toBeInTheDocument();
    const card = document.querySelector<HTMLElement>('[data-draft-id="105"]')!;
    fireEvent.click(within(card).getByRole('button', { name: /编\s*辑/ }));
    const modal = (await screen.findByText('编辑草稿：Phase 1: 数据模型')).closest<HTMLElement>('[role="dialog"]')!;
    expect(within(modal).getByLabelText('免批修改目录（每行一个路径）')).toHaveValue('src');
    fireEvent.mouseDown(within(modal).getByLabelText('指定 agent'));
    fireEvent.click(await screen.findByTitle('claude-code（claude-code）'));
    expect(await within(modal).findByText(/未保存的执行范围覆盖不会生效/)).toBeInTheDocument();
    fireEvent.click(within(modal).getByRole('button', { name: '保存草稿' }));
    await waitFor(() =>
      expect(patch).toHaveBeenCalledWith(1, 105, expect.objectContaining({ agentId: 1, execution: null })),
    );

    // 新增草稿：默认继承执行范围；勾选单独指定后编辑并保存覆盖
    fireEvent.click(screen.getByRole('button', { name: '新增草稿' }));
    const createModal = (await screen.findByText('新增待调度草稿')).closest<HTMLElement>('[role="dialog"]')!;
    fireEvent.change(within(createModal).getByLabelText('草稿标题'), { target: { value: '草稿B' } });
    fireEvent.change(within(createModal).getByLabelText('任务提示词'), { target: { value: '做 B' } });
    expect(within(createModal).queryByLabelText('可读目录（每行一个路径）')).not.toBeInTheDocument();
    fireEvent.click(within(createModal).getByRole('checkbox', { name: '单独指定执行范围（覆盖项目默认与系统默认）' }));
    fireEvent.change(within(createModal).getByLabelText('免批修改目录（每行一个路径）'), {
      target: { value: 'src' },
    });
    fireEvent.click(within(createModal).getByRole('button', { name: '保存草稿' }));
    await waitFor(() =>
      expect(create).toHaveBeenCalledWith(
        1,
        expect.objectContaining({
          title: '草稿B',
          prompt: '做 B',
          execution: expect.objectContaining({
            readRoots: ['.'],
            writeRoots: ['.'],
            modifyRoots: ['src'],
            requiredFiles: [],
            debugCheckIds: [],
          }),
        }),
      ),
    );
  });
});
