import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '../../api';
import {
  agent,
  project,
  projectDetail,
  projectMemory,
  projectSpecDetail,
  ragDocument,
  ragDocumentDetail,
  taskAttachment,
  taskDraft,
  workbenchTask,
} from '../../test/fixtures';
import { renderWith } from '../../test/render';
import ProjectDetailPage from '../ProjectDetail';
import Projects from '../Projects';

const named = (text: string) => new RegExp(`^\\s*${[...text].join('\\s*')}\\s*$`);

describe('项目列表页（T220 / T222）', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.spyOn(api, 'list').mockResolvedValue([agent()]);
    vi.spyOn(api, 'listWorkbenchTasks').mockResolvedValue({ tasks: [], nextCursor: null, hasMore: false });
  });

  it('展示项目卡片的目录、探测徽标、并发上限与统计信息', async () => {
    vi.spyOn(api, 'listProjects').mockResolvedValue({
      items: [project({ id: 1, name: '订单中心', runningTasks: 1, totalTasks: 5, draftCount: 3, tmpBytes: 2048 })],
    });
    vi.spyOn(api, 'listWorkbenchTasks').mockResolvedValue({
      tasks: [
        workbenchTask({ taskId: 'ow-a', projectId: '1', state: 'running' }),
        workbenchTask({ taskId: 'ow-b', projectId: '1', state: 'waiting_review' }),
        workbenchTask({ taskId: 'ow-c', projectId: '1', state: 'done' }),
        workbenchTask({ taskId: 'ow-d', projectId: '2', state: 'running' }),
      ],
      nextCursor: null,
      hasMore: false,
    });

    renderWith('/projects', <Projects />);

    expect(await screen.findByText('订单中心')).toBeInTheDocument();
    expect(screen.getByText('D:\\code\\order-hub')).toBeInTheDocument();
    expect(screen.getByText('AGENTS.md')).toBeInTheDocument();
    expect(screen.getByText('Spec Kit')).toBeInTheDocument();
    expect(screen.getByText('并发上限 1')).toBeInTheDocument();
    expect(screen.getByText('2.0 KB')).toBeInTheDocument();
    // 任务统计来自工作台任务：进行中（未到终态）2 条、总数 3 条；别的项目不计入。
    await waitFor(() => expect(screen.getByText('任务（进行/总）').parentElement).toHaveTextContent('2 / 3'));
  });

  it('等待探测时更换目录，旧结果不会覆盖新路径或建议名称', async () => {
    vi.spyOn(api, 'listProjects').mockResolvedValue({ items: [] });
    let finish!: () => void;
    const pending = new Promise<void>((resolve) => {
      finish = resolve;
    });
    const inspect = vi.spyOn(api, 'inspectProjectDir').mockImplementation(async () => {
      await pending;
      return {
        exists: true,
        isDir: true,
        normalizedCwd: '/demo/first',
        hasAgentsMd: true,
        agentsMdPath: '/demo/first/AGENTS.md',
        hasSpecify: true,
        specs: [],
      };
    });
    renderWith('/projects', <Projects />);
    fireEvent.click(await screen.findByRole('button', { name: '新建项目' }));
    const modal = within(await screen.findByRole('dialog'));
    const cwd = modal.getByLabelText('本地工程目录');
    fireEvent.change(cwd, { target: { value: '/demo/first' } });
    fireEvent.click(modal.getByRole('button', { name: '探测目录' }));
    expect(inspect).toHaveBeenCalledWith('/demo/first');
    fireEvent.change(cwd, { target: { value: '/demo/second' } });
    await act(async () => {
      finish();
      await pending;
    });
    expect(cwd).toHaveValue('/demo/second');
    expect(modal.getByLabelText('项目名称')).toHaveValue('');
    expect(modal.queryByText(/目录可用/)).not.toBeInTheDocument();
  });

  it('新建项目时可先探测本地目录并自动填入建议名后提交', async () => {
    vi.spyOn(api, 'listProjects').mockResolvedValue({ items: [] });
    const inspectSpy = vi.spyOn(api, 'inspectProjectDir').mockResolvedValue({
      exists: true,
      isDir: true,
      normalizedCwd: 'D:\\code\\billing-api',
      hasAgentsMd: true,
      agentsMdPath: 'D:\\code\\billing-api\\AGENTS.md',
      hasSpecify: true,
      specs: [
        { dir: '001-init', specPath: 'D:\\code\\billing-api\\specs\\001-init\\spec.md', hasPlan: true, hasTasks: true },
      ],
    });
    const createSpy = vi
      .spyOn(api, 'createProject')
      .mockResolvedValue(project({ id: 2, name: 'billing-api', cwd: 'D:\\code\\billing-api' }));

    renderWith('/projects', <Projects />);

    fireEvent.click(await screen.findByRole('button', { name: '新建项目' }));
    const drawer = await screen.findByRole('dialog');

    fireEvent.change(within(drawer).getByLabelText('本地工程目录'), { target: { value: 'D:\\code\\billing-api' } });
    fireEvent.click(within(drawer).getByRole('button', { name: '探测目录' }));

    await waitFor(() => expect(inspectSpy).toHaveBeenCalledWith('D:\\code\\billing-api'));
    expect(await within(drawer).findByText(/已检测到 AGENTS\.md/)).toBeInTheDocument();
    expect(within(drawer).getByLabelText('项目名称')).toHaveValue('billing-api');

    fireEvent.click(within(drawer).getByRole('button', { name: '创建项目' }));
    await waitFor(() =>
      expect(createSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          name: 'billing-api',
          cwd: 'D:\\code\\billing-api',
          maxConcurrent: 1,
          defaultPriority: 'medium',
        }),
      ),
    );
  });

  it('删除项目支持勾选清理 .tmp 缓存；有活跃任务返回 409 时展示原因', async () => {
    vi.spyOn(api, 'listProjects').mockResolvedValue({ items: [project({ id: 7, name: '账单服务' })] });
    const deleteSpy = vi
      .spyOn(api, 'deleteProject')
      .mockRejectedValueOnce(
        new ApiError(409, 'project_has_active_tasks', '该项目还有未结束的任务，请先等待任务完成或取消后再删除项目'),
      )
      .mockResolvedValueOnce({ status: 'deleted' });

    renderWith('/projects', <Projects />);
    expect(await screen.findByText('账单服务')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: named('删除') }));
    const modal = await screen.findByRole('dialog');

    fireEvent.click(within(modal).getByRole('checkbox', { name: /同时清理该项目的 \.tmp 缓存目录/ }));
    fireEvent.click(within(modal).getByRole('button', { name: '确认删除' }));

    expect(await within(modal).findByText(/还有未结束的任务/)).toBeInTheDocument();
    expect(deleteSpy).toHaveBeenCalledWith(7, true);

    // 重试成功
    fireEvent.click(within(modal).getByRole('button', { name: '确认删除' }));
    await waitFor(() => expect(deleteSpy).toHaveBeenCalledTimes(2));
  });
});

describe('项目详情工作台（T220 / T222）', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.spyOn(api, 'list').mockResolvedValue([agent()]);
    vi.spyOn(api, 'getProject').mockResolvedValue(projectDetail());
    vi.spyOn(api, 'getProjectAcceptance').mockResolvedValue({ version: 0, presets: [], defaultPlan: null });
    vi.spyOn(api, 'getProjectSpec').mockResolvedValue(projectSpecDetail({ status: 'reviewing' }));
    vi.spyOn(api, 'listProjectDrafts').mockResolvedValue({
      items: [
        taskDraft({ id: 101, sortOrder: 1, title: 'Phase 1: 数据模型' }),
        taskDraft({ id: 102, sortOrder: 2, title: 'Phase 2: 退款接口' }),
      ],
    });
    vi.spyOn(api, 'listProjectAttachments').mockResolvedValue({ items: [taskAttachment({ draftId: 101 })] });
    vi.spyOn(api, 'getProjectMemory').mockResolvedValue(projectMemory());
    vi.spyOn(api, 'listRAGDocuments').mockResolvedValue({ items: [ragDocument()] });
    vi.spyOn(api, 'listWorkbenchTasks').mockResolvedValue({ tasks: [], nextCursor: null, hasMore: false });
  });

  it('Spec Kit 审阅与修订：未确认前禁用生成队列，提交修订意见调用 reviseProjectSpec', async () => {
    const reviseSpy = vi.spyOn(api, 'reviseProjectSpec').mockResolvedValue(projectSpecDetail({ status: 'revising' }));

    renderWith('/projects/1', <ProjectDetailPage />, '/projects/:id');

    expect(await screen.findByText(/FR-1 幂等退款/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '生成待调度队列' })).toBeDisabled();

    fireEvent.change(screen.getByPlaceholderText(/输入对规范的修订意见/), { target: { value: '增加幂等键字段' } });
    fireEvent.click(screen.getByRole('button', { name: '提交修订' }));
    await waitFor(() => expect(reviseSpy).toHaveBeenCalledWith(1, 10, { feedback: '增加幂等键字段' }));
  });

  it('Spec Kit 确认、生成队列与草稿调序闭环；开始调度经确认框派发到任务工作台', async () => {
    const confirmSpy = vi
      .spyOn(api, 'confirmProjectSpec')
      .mockResolvedValue(projectSpecDetail({ status: 'confirmed', confirmedAt: 1_760_000_000_000 }));
    const queueSpy = vi
      .spyOn(api, 'generateSpecQueue')
      .mockResolvedValue({ items: [taskDraft({ id: 101 }), taskDraft({ id: 102 })] });
    const reorderSpy = vi.spyOn(api, 'reorderProjectDrafts').mockResolvedValue({ items: [] });
    const dispatchSpy = vi.spyOn(api, 'dispatchProjectDrafts').mockResolvedValue({
      requestId: 'web-dispatch-test',
      projectId: 1,
      items: [
        { draftId: 101, status: 'dispatched', workbenchTaskRef: 'ow-101', version: 1 },
        { draftId: 102, status: 'dispatched', workbenchTaskRef: 'ow-102', version: 1 },
      ],
    });

    renderWith('/projects/1', <ProjectDetailPage />, '/projects/:id');

    expect(await screen.findByText(/FR-1 幂等退款/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: '确认规范' }));
    await waitFor(() => expect(confirmSpy).toHaveBeenCalledWith(1, 10));

    const genQueueBtn = screen.getByRole('button', { name: '生成待调度队列' });
    await waitFor(() => expect(genQueueBtn).toBeEnabled());
    fireEvent.click(genQueueBtn);
    await waitFor(() => expect(queueSpy).toHaveBeenCalledWith(1, 10));

    // 草稿展示附件，点击第 2 条草稿「上移」调用 reorder。
    expect(screen.getByText(/ui-mock\.png/)).toBeInTheDocument();
    const upBtns = screen.getAllByRole('button', { name: named('上移') });
    fireEvent.click(upBtns[1]);
    await waitFor(() => expect(reorderSpy).toHaveBeenCalledWith(1, [102, 101]));

    // 开始调度全部：确认框列出批次与生效的验收方式（未指定按人工确认），确认后带请求号派发。
    fireEvent.click(screen.getByRole('button', { name: '开始调度全部' }));
    const modal = await screen.findByRole('dialog');
    expect(within(modal).getByText(/确认调度 · 2 项任务/)).toBeInTheDocument();
    expect(within(modal).getByTestId('dispatch-target-101')).toHaveTextContent('人工确认（默认）');
    expect(within(modal).getByTestId('dispatch-target-102')).toHaveTextContent('人工确认（默认）');
    fireEvent.click(within(modal).getByRole('button', { name: '确认调度' }));
    await waitFor(() => expect(dispatchSpy).toHaveBeenCalledTimes(1));
    expect(dispatchSpy.mock.calls[0][0]).toBe(1);
    expect(dispatchSpy.mock.calls[0][1]).toEqual([101, 102]);
    expect(dispatchSpy.mock.calls[0][2]).toMatch(/^web-dispatch-/);
    await waitFor(() => expect(screen.queryByText(/确认调度 · 2 项任务/)).not.toBeInTheDocument());
  });

  it('勾选部分草稿时自动补入同项目待调度前置，项目默认验收方式显示在确认框里', async () => {
    vi.spyOn(api, 'getProjectAcceptance').mockResolvedValue({
      version: 1,
      presets: [],
      defaultPlan: { mode: 'manual', criteria: ['项目默认标准'] },
    });
    vi.spyOn(api, 'listProjectDrafts').mockResolvedValue({
      items: [
        taskDraft({ id: 101, sortOrder: 1, title: 'Phase 1: 数据模型' }),
        taskDraft({ id: 102, sortOrder: 2, title: 'Phase 2: 退款接口', dependsOn: [101] }),
      ],
    });
    const dispatchSpy = vi.spyOn(api, 'dispatchProjectDrafts').mockResolvedValue({
      requestId: 'web-dispatch-sel',
      projectId: 1,
      items: [
        { draftId: 101, status: 'dispatched', workbenchTaskRef: 'ow-101', version: 1 },
        { draftId: 102, status: 'dispatched', workbenchTaskRef: 'ow-102', version: 1 },
      ],
    });

    renderWith('/projects/1', <ProjectDetailPage />, '/projects/:id');
    expect(await screen.findByText(/Phase 2: 退款接口/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole('checkbox', { name: '选择草稿 Phase 2: 退款接口' }));
    const startBtn = await screen.findByRole('button', { name: '开始调度所选（1）' });
    fireEvent.click(startBtn);
    const modal = await screen.findByRole('dialog');
    expect(within(modal).getByTestId('dispatch-target-101')).toHaveTextContent('前置草稿');
    expect(within(modal).getByTestId('dispatch-target-101')).toHaveTextContent('项目默认 · 人工确认');
    expect(within(modal).getByTestId('dispatch-target-102')).toHaveTextContent('项目默认 · 人工确认');

    fireEvent.click(within(modal).getByRole('button', { name: '确认调度' }));
    await waitFor(() => expect(dispatchSpy).toHaveBeenCalledTimes(1));
    expect(dispatchSpy.mock.calls[0][1]).toEqual([101, 102]);
  });

  it('派发被整批拒绝时在确认框里显示原因并保留批次', async () => {
    const dispatchSpy = vi
      .spyOn(api, 'dispatchProjectDrafts')
      .mockRejectedValue(
        new ApiError(409, 'dependency_not_in_batch', '前置草稿 101 尚未派发，需与它同批次派发，整批未派发'),
      );

    renderWith('/projects/1', <ProjectDetailPage />, '/projects/:id');
    expect(await screen.findByText(/Phase 1: 数据模型/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: '开始调度全部' }));
    const modal = await screen.findByRole('dialog');
    fireEvent.click(within(modal).getByRole('button', { name: '确认调度' }));
    await waitFor(() => expect(dispatchSpy).toHaveBeenCalledTimes(1));
    expect(await within(modal).findByText(/前置草稿 101 尚未派发/)).toBeInTheDocument();
    expect(screen.getByText(/确认调度 · 2 项任务/)).toBeInTheDocument();
  });

  it('任务与验收页签只展示项目汇总与任务工作台入口，不读取旧任务列表', async () => {
    const listTasks = vi.spyOn(api, 'listTasks');
    renderWith('/projects/1?tab=tasks', <ProjectDetailPage />, '/projects/:id');
    expect(await screen.findByText('任务由 OpenWorker 任务工作台受理')).toBeInTheDocument();
    const links = screen.getAllByRole('link', { name: '前往任务工作台' });
    expect(links.length).toBeGreaterThan(0);
    for (const link of links) expect(link).toHaveAttribute('href', '/workbench');
    expect(listTasks).not.toHaveBeenCalled();
  });

  it('任务与验收页签读取工作台任务：进行中/总数与任务列表来自侧车任务，并可打开任务详情', async () => {
    vi.spyOn(api, 'getProject').mockResolvedValue(projectDetail({ runningTasks: 0, totalTasks: 0 }));
    const listWb = vi.spyOn(api, 'listWorkbenchTasks').mockResolvedValue({
      tasks: [
        workbenchTask({ taskId: 'ow-run1', title: '推送一次git', state: 'running', queuedAt: 1_760_000_000_000 }),
        workbenchTask({
          taskId: 'ow-review1',
          title: '整理发布说明',
          state: 'waiting_review',
          needsAction: true,
          attempt: 2,
          result: { status: 'ok', summary: '工作区里没有 git 仓库' },
        }),
        workbenchTask({ taskId: 'ow-done1', title: '旧任务', state: 'done' }),
      ],
      hasMore: false,
    });
    renderWith('/projects/1?tab=tasks', <ProjectDetailPage />, '/projects/:id');

    expect(await screen.findByText('推送一次git')).toBeInTheDocument();
    expect(listWb).toHaveBeenCalledWith({ projectId: 1, limit: 50 });
    expect(screen.getByText('任务与验收（3）')).toBeInTheDocument();
    expect(screen.getByText('进行中 / 总数').parentElement).toHaveTextContent('2 / 3');
    expect(screen.getByTestId('workbench-task-ow-review1')).toHaveTextContent('待验收');
    expect(screen.getByTestId('workbench-task-ow-review1')).toHaveTextContent('待处理');
    expect(screen.getByTestId('workbench-task-ow-review1')).toHaveTextContent('工作区里没有 git 仓库');
    expect(screen.getByTestId('workbench-task-ow-done1')).toHaveTextContent('已完成');
    expect(screen.getByRole('link', { name: '推送一次git' })).toHaveAttribute('href', '/workbench/#/task/ow-run1');
    expect(screen.getAllByRole('link', { name: '在任务工作台打开' })).toHaveLength(3);
  });

  it('工作台不可用时任务页签给出提示而不是假装没有任务', async () => {
    vi.spyOn(api, 'getProject').mockResolvedValue(projectDetail({ runningTasks: 0, totalTasks: 0 }));
    vi.spyOn(api, 'listWorkbenchTasks').mockRejectedValue(new ApiError(503, 'workbench_disabled', '工作台未启用'));
    renderWith('/projects/1?tab=tasks', <ProjectDetailPage />, '/projects/:id');

    expect(await screen.findByText('暂时无法读取工作台任务')).toBeInTheDocument();
    expect(screen.getByText(/工作台未启用/)).toBeInTheDocument();
    expect(screen.getByText('暂无任务可显示')).toBeInTheDocument();
  });

  it('记忆与知识库页签支持编辑保存 MEMORY.md、查看任务记忆与全文检索 RAG', async () => {
    const putMemSpy = vi.spyOn(api, 'putProjectMemory').mockResolvedValue({ content: '# 更新后的记忆' });
    const getMemFileSpy = vi.spyOn(api, 'getProjectMemoryFile').mockResolvedValue({
      name: 'task-1.md',
      content: '# 任务 #1 归档结论\n- 已完成',
    });
    const searchRagSpy = vi.spyOn(api, 'searchRAG').mockResolvedValue({
      query: 'BlueGreen',
      mode: 'keyword',
      reranked: false,
      rerankConfigured: false,
      results: [],
      items: [
        {
          doc: ragDocument(),
          snippet: '参考 [部署清单] 采用 [BlueGreen] 双活发布',
          rank: 1,
          projectName: '订单中心',
        },
      ],
    });
    vi.spyOn(api, 'getRAGDocument').mockResolvedValue(ragDocumentDetail());

    renderWith('/projects/1', <ProjectDetailPage />, '/projects/:id');
    expect(await screen.findByText('订单中心')).toBeInTheDocument();

    // 切换到记忆页签
    fireEvent.click(screen.getByText(/记忆（/));
    const textarea = await screen.findByLabelText('MEMORY.md 内容');
    // 文本框先挂载，随后 useEffect 才把异步读取的内容填入草稿。
    await waitFor(() => expect(textarea).toHaveValue('# 项目记忆\n- 数据库采用 SQLite WAL'));

    fireEvent.change(textarea, { target: { value: '# 更新后的记忆' } });
    fireEvent.click(screen.getByText('保存 MEMORY.md'));
    await waitFor(() => expect(putMemSpy).toHaveBeenCalledWith(1, '# 更新后的记忆'));

    fireEvent.click(await screen.findByText(named('查看')));
    await waitFor(() => expect(getMemFileSpy).toHaveBeenCalledWith(1, 'task-1.md'));
    expect(await screen.findByText(/任务 #1 归档结论/)).toBeInTheDocument();

    // 切换到知识库页签并搜索
    fireEvent.click(screen.getByText(/知识库（/));
    const searchInput = await screen.findByPlaceholderText(/输入关键词全文检索/);
    fireEvent.change(searchInput, { target: { value: 'BlueGreen' } });
    fireEvent.click(screen.getByText(named('搜索')));
    await waitFor(() =>
      expect(searchRagSpy).toHaveBeenCalledWith(
        expect.objectContaining({ q: 'BlueGreen', projectId: 1, includeGlobal: true }),
      ),
    );
    expect(await screen.findByText(/检索到 1 条命中结果/)).toBeInTheDocument();
    // 命中词以 <mark> 高亮且剥去标记方括号；原文方括号 [部署清单] 原样保留不被误高亮
    const marks = document.querySelectorAll('mark.rag-hit-mark');
    expect(marks).toHaveLength(1);
    expect(marks[0].textContent).toBe('BlueGreen');
    expect(screen.getByText(/参考 \[部署清单\] 采用/)).toBeInTheDocument();
  });
});
