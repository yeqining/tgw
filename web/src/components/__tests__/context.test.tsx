import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import type { ContextPreview, ContextReceipt, PreviewResult, TaskDetail } from '../../api/types';
import {
  agent,
  contextManagedAgent,
  executionPolicy,
  executionSnapshot,
  managedAgent,
  project,
  projectDetail,
  projectSpecDetail,
  task,
  taskAttachment,
  taskDetail,
  taskDraft,
} from '../../test/fixtures';
import { renderWith } from '../../test/render';
import { ProjectSpecTab } from '../ProjectSpecTab';
import { TaskDetailDrawer } from '../TaskDetail';
import { TaskSubmitDrawer } from '../TaskSubmitDrawer';

const ctxPreview: ContextPreview = {
  attachments: [{ id: 41, name: '交付要求.txt', size: 2048, version: 'a'.repeat(64) }],
  knowledge: {
    enabled: true,
    scopes: ['project', 'global'],
    embedding: null,
    rerank: { origin: 'http://127.0.0.1:9000', model: 'bge-reranker' },
  },
};

function previewResult(over: Partial<PreviewResult> = {}): PreviewResult {
  return {
    agentId: 3,
    source: 'api',
    execution: executionPolicy(),
    acceptance: { mode: 'manual', criteria: ['检查结果'] },
    budget: { model: 32, tool: 64, debug: 3 },
    policyDigest: 'sha256:context-preview',
    warnings: ['未配置嵌入服务：知识库检索只使用本地关键词'],
    debugChecks: [],
    context: ctxPreview,
    ...over,
  };
}

describe('受管任务的资料授权与知识库（T511 契约第 2、4 节）', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it('普通任务只列可选附件：勾选附件与知识库后先预览再回送摘要；上传与授权分开', async () => {
    vi.spyOn(api, 'getProjectAcceptance').mockResolvedValue({ presets: [], version: 0, defaultPlan: null });
    vi.spyOn(api, 'listTaskCwds').mockResolvedValue({ items: ['D:\\code\\demo'] });
    vi.spyOn(api, 'listProjectAttachments').mockResolvedValue({
      items: [
        taskAttachment({
          id: 41,
          projectId: 4,
          draftId: null,
          taskId: null,
          fileName: '交付要求.txt',
          sizeBytes: 2048,
        }),
        taskAttachment({
          id: 42,
          projectId: 4,
          draftId: null,
          taskId: null,
          fileName: '图片.png',
          sizeBytes: 999,
          available: false,
          unavailableReason: '只支持 UTF-8 纯文本',
        }),
        taskAttachment({ id: 44, projectId: 4, draftId: null, taskId: 9, fileName: '已分配给任务.txt' }),
      ],
    });
    vi.spyOn(api, 'uploadProjectAttachment').mockResolvedValue(
      taskAttachment({ id: 43, projectId: 4, draftId: null, taskId: null, fileName: '新文档.md', sizeBytes: 300 }),
    );
    const preview = vi.spyOn(api, 'previewTask').mockResolvedValue(previewResult());
    const submit = vi.spyOn(api, 'submitTask').mockResolvedValue(task({ id: 77 }));
    const proj = project({ id: 4, name: '订单中心', cwd: 'D:\\code\\demo', defaultAgentId: 3 });
    renderWith(
      '/tasks',
      <TaskSubmitDrawer
        open
        agents={[contextManagedAgent()]}
        projects={[proj]}
        defaultProjectId={4}
        onClose={vi.fn()}
        onCreated={vi.fn()}
      />,
    );
    const dialog = await screen.findByRole('dialog');

    // 只列本项目未分配的附件；不可用的禁用并显示原因
    const att41 = await within(dialog).findByRole('checkbox', { name: /#41 交付要求\.txt/ });
    expect(within(dialog).queryByText(/已分配给任务\.txt/)).not.toBeInTheDocument();
    const att42 = within(dialog).getByRole('checkbox', { name: /#42 图片\.png/ });
    expect(att42).toBeDisabled();
    expect(within(dialog).getByText('不可用：只支持 UTF-8 纯文本')).toBeInTheDocument();

    fireEvent.click(att41);
    fireEvent.click(within(dialog).getByRole('checkbox', { name: '允许检索本项目与全局知识库' }));
    fireEvent.click(within(dialog).getByRole('radio', { name: '人工确认' }));
    fireEvent.change(within(dialog).getByLabelText('人工验收标准'), { target: { value: '检查结果' } });
    fireEvent.change(within(dialog).getByLabelText('任务描述'), { target: { value: '核对交付要求' } });

    fireEvent.click(within(dialog).getByRole('button', { name: '预览执行范围' }));
    await waitFor(() =>
      expect(preview).toHaveBeenCalledWith(
        expect.objectContaining({
          projectId: 4,
          attachmentIds: [41],
          execution: expect.objectContaining({ allowKnowledge: true }),
        }),
      ),
    );
    const body = preview.mock.calls[0][0] as unknown as Record<string, unknown>;
    expect(body).not.toHaveProperty('policyDigest');
    const summary = await within(dialog).findByRole('region', { name: '执行预览摘要' });
    expect(within(summary).getByText(/#41 交付要求\.txt/)).toBeInTheDocument();
    expect(within(summary).getByText(/版本 aaaaaaaaaaaa…/)).toBeInTheDocument();
    expect(within(summary).getByText(/嵌入 未配置/)).toBeInTheDocument();
    expect(within(summary).getByText(/重排 http:\/\/127\.0\.0\.1:9000（bge-reranker）/)).toBeInTheDocument();
    expect(within(summary).getByText(/未配置嵌入服务：知识库检索只使用本地关键词/)).toBeInTheDocument();

    // 上传成功不自动授权；勾选选择才会作废旧预览
    const file = new File(['# 新文档'], '新文档.md', { type: 'text/markdown' });
    fireEvent.change(within(dialog).getByLabelText('上传资料附件'), { target: { files: [file] } });
    const att43 = await within(dialog).findByRole('checkbox', { name: /#43 新文档\.md/ });
    expect(att43).not.toBeChecked();
    fireEvent.click(att43);
    expect(within(dialog).queryByRole('region', { name: '执行预览摘要' })).not.toBeInTheDocument();
    fireEvent.click(att43);
    fireEvent.click(within(dialog).getByRole('button', { name: '预览执行范围' }));
    await within(dialog).findByRole('region', { name: '执行预览摘要' });
    // 修改选择（取消知识库）会再次作废旧预览；恢复后重新预览并确认提交
    fireEvent.click(within(dialog).getByRole('checkbox', { name: '允许检索本项目与全局知识库' }));
    expect(within(dialog).queryByRole('region', { name: '执行预览摘要' })).not.toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole('checkbox', { name: '允许检索本项目与全局知识库' }));
    fireEvent.click(within(dialog).getByRole('button', { name: '预览执行范围' }));
    await within(dialog).findByRole('region', { name: '执行预览摘要' });
    fireEvent.click(within(dialog).getByRole('button', { name: '确认并提交' }));
    await waitFor(() =>
      expect(submit).toHaveBeenCalledWith(
        expect.objectContaining({
          prompt: '核对交付要求',
          attachmentIds: [41],
          policyDigest: 'sha256:context-preview',
          execution: expect.objectContaining({ allowKnowledge: true }),
        }),
      ),
    );
  });

  it('P1 受管引擎（无 context_tools）不提供资料选择', async () => {
    vi.spyOn(api, 'getProjectAcceptance').mockResolvedValue({ presets: [], version: 0, defaultPlan: null });
    vi.spyOn(api, 'listTaskCwds').mockResolvedValue({ items: [] });
    const list = vi.spyOn(api, 'listProjectAttachments').mockResolvedValue({ items: [] });
    const proj = project({ id: 4, cwd: 'D:\\code\\demo', defaultAgentId: 3 });
    renderWith(
      '/tasks',
      <TaskSubmitDrawer
        open
        agents={[managedAgent()]}
        projects={[proj]}
        defaultProjectId={4}
        onClose={vi.fn()}
        onCreated={vi.fn()}
      />,
    );
    const dialog = await screen.findByRole('dialog');
    expect(await within(dialog).findByText('受管引擎暂不支持附件与项目资料（P1）')).toBeInTheDocument();
    expect(within(dialog).queryByText('资料授权（受管引擎）')).not.toBeInTheDocument();
    expect(within(dialog).queryByRole('checkbox', { name: '允许检索本项目与全局知识库' })).not.toBeInTheDocument();
    expect(list).not.toHaveBeenCalled();
  });

  it('草稿明确保存资料选择：旧草稿先显示待核对项，保存后回送 attachmentIds 与 allowKnowledge', async () => {
    const agents = [contextManagedAgent(), agent()];
    vi.spyOn(api, 'getProjectAcceptance').mockResolvedValue({ presets: [], version: 0, defaultPlan: null });
    vi.spyOn(api, 'getProjectSpec').mockResolvedValue(projectSpecDetail());
    vi.spyOn(api, 'listProjectAttachments').mockResolvedValue({
      items: [
        taskAttachment({ id: 41, projectId: 1, draftId: 101, taskId: null, fileName: '交付要求.txt', sizeBytes: 2048 }),
        taskAttachment({ id: 42, projectId: 1, draftId: null, taskId: null, fileName: '补充说明.txt', sizeBytes: 512 }),
        taskAttachment({
          id: 43,
          projectId: 1,
          draftId: null,
          taskId: null,
          fileName: '图片.png',
          available: false,
          unavailableReason: '只支持 UTF-8 纯文本',
        }),
      ],
    });
    const legacy = taskDraft({
      id: 101,
      agentId: 3,
      attachmentIds: null,
      acceptance: { mode: 'manual', criteria: ['核对'] },
    });
    vi.spyOn(api, 'listProjectDrafts').mockResolvedValue({ items: [legacy] });
    const patch = vi.spyOn(api, 'patchProjectDraft').mockResolvedValue(legacy);
    const create = vi.spyOn(api, 'createProjectDraft').mockResolvedValue(taskDraft({ id: 102 }));
    const proj = projectDetail({ defaultAgentId: 3 });
    renderWith('/projects/1', <ProjectSpecTab project={proj} agents={agents} onProjectChanged={vi.fn()} />);
    await waitFor(() => expect(document.querySelector('[data-draft-id="101"]')).not.toBeNull());

    // 卡片显示旧草稿的待核对状态，并列出已关联但未授权的附件
    expect(await screen.findByText('附件选择待核对')).toBeInTheDocument();
    expect(screen.getByText(/旧草稿尚未显式选择/)).toBeInTheDocument();
    expect(screen.getByText(/未授权 #41 交付要求\.txt/)).toBeInTheDocument();

    const card = document.querySelector<HTMLElement>('[data-draft-id="101"]')!;
    fireEvent.click(within(card).getByRole('button', { name: /编\s*辑/ }));
    const modal = (await screen.findByText(/^编辑草稿：/)).closest<HTMLElement>('[role="dialog"]')!;
    expect(await within(modal).findByText('此草稿有已关联的附件但从未显式选择')).toBeInTheDocument();
    const check41 = within(modal).getByRole('checkbox', { name: /#41 交付要求\.txt.*本草稿上传/ });
    expect(check41).not.toBeChecked();
    expect(within(modal).getByRole('checkbox', { name: /#43 图片\.png/ })).toBeDisabled();
    fireEvent.click(check41);
    fireEvent.click(within(modal).getByRole('checkbox', { name: /#42 补充说明\.txt/ }));
    // 知识库授权在「执行范围」覆盖里显式开启
    fireEvent.click(within(modal).getByRole('checkbox', { name: '单独指定执行范围（覆盖项目默认与系统默认）' }));
    fireEvent.click(within(modal).getByRole('checkbox', { name: '允许检索本项目与全局知识库' }));
    fireEvent.click(within(modal).getByRole('button', { name: '保存草稿' }));
    await waitFor(() =>
      expect(patch).toHaveBeenCalledWith(
        1,
        101,
        expect.objectContaining({
          attachmentIds: [41, 42],
          execution: expect.objectContaining({ allowKnowledge: true }),
        }),
      ),
    );

    // 新草稿没有选择时明确保存空数组（不留下「未显式选择」状态）
    fireEvent.click(screen.getByRole('button', { name: '新增草稿' }));
    const createModal = (await screen.findByText('新增待调度草稿')).closest<HTMLElement>('[role="dialog"]')!;
    fireEvent.change(within(createModal).getByLabelText('草稿标题'), { target: { value: '草稿C' } });
    fireEvent.change(within(createModal).getByLabelText('任务提示词'), { target: { value: '做 C' } });
    fireEvent.click(within(createModal).getByRole('button', { name: '保存草稿' }));
    await waitFor(() =>
      expect(create).toHaveBeenCalledWith(1, expect.objectContaining({ title: '草稿C', attachmentIds: [] })),
    );
  });

  it('详情按轮展示资料回执、模式与来源可用性；点击来源按当前权限复核；收紧资料授权', async () => {
    const receipts: ContextReceipt[] = [
      {
        round: 1,
        runId: 'run-1',
        tool: 'context__attachment',
        status: 'confirmed',
        resultCode: 'ok',
        summary: '读取附件 #41 偏移 0（128 字节）',
        sources: [
          { id: 41, name: '交付要求.txt', offset: 0, bytes: 128, version: 'a'.repeat(64), availability: 'available' },
        ],
      },
      {
        round: 1,
        runId: 'run-1',
        tool: 'context__search',
        status: 'confirmed',
        resultCode: 'ok',
        summary: '命中 2 条',
        sources: [
          {
            scope: 'project',
            docId: 71,
            title: '交付要求',
            version: 'b'.repeat(64),
            sources: ['keyword'],
            availability: 'revoked',
          },
          {
            scope: 'global',
            docId: 72,
            title: '通用要求',
            version: 'c'.repeat(64),
            sources: ['keyword', 'semantic'],
            availability: 'available',
          },
        ],
        mode: 'keyword',
        reranked: false,
        degraded: true,
        reason: 'unconfigured',
        truncated: false,
      },
      {
        round: 2,
        runId: 'run-2',
        tool: 'context__attachment',
        status: 'denied',
        resultCode: 'denied',
        summary: '附件 #42 不在授权里',
        sources: [],
      },
      {
        round: 2,
        runId: 'run-2',
        tool: 'context__search',
        status: 'failed',
        resultCode: 'io',
        summary: '检索失败',
        sources: [],
      },
    ];
    const detail: TaskDetail = taskDetail({
      id: 9,
      state: 'running',
      needsAction: false,
      waitReason: '',
      execution: executionSnapshot({
        policy: executionPolicy(),
        round: 1,
        version: 5,
        waitReason: '',
        pending: [],
        context: {
          attachments: [{ id: 41, name: '交付要求.txt', size: 2048, version: 'a'.repeat(64) }],
          knowledge: {
            enabled: true,
            scopes: ['project', 'global'],
            embedding: { origin: 'http://127.0.0.1:9000', model: 'bge-m3' },
            rerank: null,
          },
        },
        contextReceipts: receipts,
      }),
    });
    const getTask = vi.spyOn(api, 'getTask').mockResolvedValue(detail);
    vi.spyOn(api, 'getExecutionEvents').mockImplementation(async (_id, after = 0) => ({
      items: [],
      nextAfter: after,
      hasMore: false,
    }));
    renderWith('/tasks/9', <TaskDetailDrawer taskId={9} onClose={vi.fn()} />);
    const dialog = await screen.findByRole('dialog');
    // 头部摘要与资料分区
    expect(await within(dialog).findByText(/资料：附件 1 项/)).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole('tab', { name: '资料（4）' }));
    const tab = await within(dialog).findByRole('tabpanel');
    expect(within(tab).getByText('资料工具回执（4）')).toBeInTheDocument();
    expect(within(tab).getByText('第 1 轮（2 条）')).toBeInTheDocument();
    expect(within(tab).getByText('第 2 轮（2 条）')).toBeInTheDocument();
    expect(within(tab).getAllByText('已确认').length).toBeGreaterThanOrEqual(2);
    expect(within(tab).getByText('硬拒绝（未执行）')).toBeInTheDocument();
    expect(within(tab).getByText('失败（未消解）')).toBeInTheDocument();
    expect(within(tab).getByText('模式：keyword')).toBeInTheDocument();
    expect(within(tab).getByText('已降级：未配置')).toBeInTheDocument();
    expect(within(tab).getByText('未重排')).toBeInTheDocument();
    expect(within(tab).getByText('嵌入服务：http://127.0.0.1:9000（bge-m3）')).toBeInTheDocument();
    expect(within(tab).getByText('重排服务：未配置（仅本地关键词可用）')).toBeInTheDocument();
    expect(within(tab).getByRole('button', { name: '本项目 · 文档 #71「交付要求」 · 关键词' })).toBeInTheDocument();
    expect(within(tab).getByRole('button', { name: '全局 · 文档 #72「通用要求」 · 关键词+语义' })).toBeInTheDocument();
    expect(within(tab).getByText('已撤销授权')).toBeInTheDocument();
    expect(within(tab).getAllByText('当前可用').length).toBeGreaterThanOrEqual(2);

    // 点击来源：按当前权限重新拉取详情并解释失效原因（不回显旧正文）
    const beforeCalls = getTask.mock.calls.length;
    fireEvent.click(within(tab).getByRole('button', { name: '本项目 · 文档 #71「交付要求」 · 关键词' }));
    await waitFor(() => expect(getTask.mock.calls.length).toBeGreaterThan(beforeCalls));
    expect(await within(tab).findByText('当前权限复核：已撤销授权')).toBeInTheDocument();
    expect(
      within(tab).getByText(/当前授权已不包含这项来源。只显示定位信息与当前状态，不回显旧正文/),
    ).toBeInTheDocument();

    // 收紧资料授权：取消全部附件与知识库，回送顶层 attachmentIds 与显式 allowKnowledge:false
    const restrict = vi
      .spyOn(api, 'restrictExecution')
      .mockResolvedValue(executionSnapshot({ policy: executionPolicy(), version: 6, waitReason: '', pending: [] }));
    fireEvent.click(await within(dialog).findByRole('button', { name: '收紧权限' }));
    const modal = screen
      .getByText('收紧执行权限', { selector: '.ant-modal-title' })
      .closest<HTMLElement>('[role="dialog"]')!;
    expect(within(modal).getByText(/无法撤回先前外发/)).toBeInTheDocument();
    const keepAtt = within(modal).getByRole('checkbox', { name: /#41 交付要求\.txt/ });
    const keepKnowledge = within(modal).getByRole('checkbox', { name: '保留知识库检索授权（本项目与全局）' });
    expect(keepAtt).toBeChecked();
    expect(keepKnowledge).toBeChecked();
    fireEvent.click(keepAtt);
    fireEvent.click(keepKnowledge);
    fireEvent.click(within(modal).getByRole('button', { name: '确认收紧' }));
    await waitFor(() =>
      expect(restrict).toHaveBeenCalledWith(
        9,
        expect.objectContaining({
          round: 1,
          version: 5,
          requestId: expect.any(String),
          attachmentIds: [],
          execution: expect.objectContaining({ allowKnowledge: false }),
        }),
      ),
    );
  });

  it('资料预览摘要展示在草稿调度弹窗（附件版本、脱敏服务与降级提示）', async () => {
    const agents = [contextManagedAgent(), agent()];
    vi.spyOn(api, 'getProjectAcceptance').mockResolvedValue({ presets: [], version: 0, defaultPlan: null });
    vi.spyOn(api, 'getProjectSpec').mockResolvedValue(projectSpecDetail());
    vi.spyOn(api, 'listProjectAttachments').mockResolvedValue({ items: [] });
    const draft = taskDraft({
      id: 101,
      agentId: 3,
      attachmentIds: [41],
      execution: executionPolicy({ allowKnowledge: true }),
      acceptance: { mode: 'manual', criteria: ['核对'] },
    });
    vi.spyOn(api, 'listProjectDrafts').mockResolvedValue({ items: [draft] });
    vi.spyOn(api, 'previewTask').mockResolvedValue(
      previewResult({ source: 'draft', policyDigest: 'sha256:draft-context', dependsOn: [] }),
    );
    renderWith(
      '/projects/1',
      <ProjectSpecTab project={projectDetail({ defaultAgentId: 3 })} agents={agents} onProjectChanged={vi.fn()} />,
    );
    await waitFor(() => expect(document.querySelector('[data-draft-id="101"]')).not.toBeNull());
    expect(screen.getByText('知识库检索：开启')).toBeInTheDocument();
    expect(screen.getByText('资料附件 1 项')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '开始调度全部' }));
    const modal = await screen.findByRole('dialog');
    const summary = await within(modal).findByRole('region', { name: '执行预览摘要' });
    expect(within(summary).getByText(/#41 交付要求\.txt/)).toBeInTheDocument();
    expect(within(summary).getByText(/知识库检索：已开启（本项目、全局）/)).toBeInTheDocument();
  });
});
