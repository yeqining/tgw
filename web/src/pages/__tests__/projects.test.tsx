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
  task,
  taskAttachment,
  taskDraft,
} from '../../test/fixtures';
import { renderWith } from '../../test/render';
import ProjectDetailPage from '../ProjectDetail';
import Projects from '../Projects';

const named = (text: string) => new RegExp(`^\\s*${[...text].join('\\s*')}\\s*$`);

describe('项目列表页（T220 / T222）', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.spyOn(api, 'list').mockResolvedValue([agent()]);
  });

  it('展示项目卡片的目录、探测徽标、并发上限与统计信息', async () => {
    vi.spyOn(api, 'listProjects').mockResolvedValue({
      items: [project({ id: 1, name: '订单中心', runningTasks: 1, totalTasks: 5, draftCount: 3, tmpBytes: 2048 })],
    });

    renderWith('/projects', <Projects />);

    expect(await screen.findByText('订单中心')).toBeInTheDocument();
    expect(screen.getByText('D:\\code\\order-hub')).toBeInTheDocument();
    expect(screen.getByText('AGENTS.md')).toBeInTheDocument();
    expect(screen.getByText('Spec Kit')).toBeInTheDocument();
    expect(screen.getByText('并发上限 1')).toBeInTheDocument();
    expect(screen.getByText('2.0 KB')).toBeInTheDocument();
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
    vi.spyOn(api, 'listTasks').mockResolvedValue({ items: [], total: 0, page: 1, pageSize: 100 });
    vi.spyOn(api, 'getProjectMemory').mockResolvedValue(projectMemory());
    vi.spyOn(api, 'listRAGDocuments').mockResolvedValue({ items: [ragDocument()] });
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

  it('Spec Kit 确认、生成队列、草稿调序与开始调度闭环', async () => {
    const confirmSpy = vi
      .spyOn(api, 'confirmProjectSpec')
      .mockResolvedValue(projectSpecDetail({ status: 'confirmed', confirmedAt: 1_760_000_000_000 }));
    const queueSpy = vi
      .spyOn(api, 'generateSpecQueue')
      .mockResolvedValue({ items: [taskDraft({ id: 101 }), taskDraft({ id: 102 })] });
    const reorderSpy = vi.spyOn(api, 'reorderProjectDrafts').mockResolvedValue({ items: [] });
    const dispatchSpy = vi.spyOn(api, 'dispatchProjectDrafts').mockResolvedValue({
      items: [task({ id: 90, title: 'Phase 1: 数据模型' })],
    });

    renderWith('/projects/1', <ProjectDetailPage />, '/projects/:id');

    expect(await screen.findByText(/FR-1 幂等退款/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: '确认规范' }));
    await waitFor(() => expect(confirmSpy).toHaveBeenCalledWith(1, 10));

    const genQueueBtn = screen.getByRole('button', { name: '生成待调度队列' });
    await waitFor(() => expect(genQueueBtn).toBeEnabled());
    fireEvent.click(genQueueBtn);
    await waitFor(() => expect(queueSpy).toHaveBeenCalledWith(1, 10));

    // 草稿展示附件，点击第 2 条草稿「上移」调用 reorder，点「开始调度全部」调用 dispatch
    expect(screen.getByText(/ui-mock\.png/)).toBeInTheDocument();
    const upBtns = screen.getAllByRole('button', { name: named('上移') });
    fireEvent.click(upBtns[1]);
    await waitFor(() => expect(reorderSpy).toHaveBeenCalledWith(1, [102, 101]));

    fireEvent.click(screen.getByRole('button', { name: '开始调度全部' }));
    const modal = await screen.findByRole('dialog');
    fireEvent.click(within(modal).getByRole('radio', { name: '人工确认' }));
    fireEvent.change(within(modal).getByLabelText('人工验收标准'), { target: { value: '审阅代码' } });
    fireEvent.click(within(modal).getByRole('button', { name: '确认调度' }));
    await waitFor(() =>
      expect(dispatchSpy).toHaveBeenCalledWith(1, [101, 102], { mode: 'manual', criteria: ['审阅代码'] }),
    );
  });

  it('从项目工作台第六页读取第 101 条任务，刷新后仍在任务页签', async () => {
    const list = vi
      .spyOn(api, 'listTasks')
      .mockResolvedValue({ items: [task({ id: 101, title: '第六页任务' })], total: 101, page: 6, pageSize: 20 });
    renderWith('/projects/1?tab=tasks&taskPage=6', <ProjectDetailPage />, '/projects/:id');
    expect(await screen.findByText(/第六页任务/)).toBeInTheDocument();
    expect(list).toHaveBeenCalledWith(expect.objectContaining({ page: 6, pageSize: 20, projectId: 1 }));
  });
  it('调度选择可补齐遗漏的前置项，已有项目默认时沿用该方案', async () => {
    vi.spyOn(api, 'getProjectAcceptance').mockResolvedValue({
      version: 1,
      presets: [],
      defaultPlan: { mode: 'manual', criteria: ['审阅交付'] },
    });
    vi.spyOn(api, 'listProjectDrafts').mockResolvedValue({
      items: [taskDraft({ id: 1, title: '准备数据' }), taskDraft({ id: 2, title: '生成报告', dependsOn: [1] })],
    });
    const dispatch = vi.spyOn(api, 'dispatchProjectDrafts').mockResolvedValue({ items: [] });
    renderWith('/projects/1', <ProjectDetailPage />, '/projects/:id');
    fireEvent.click(await screen.findByLabelText('选择草稿 生成报告'));
    fireEvent.click(screen.getByRole('button', { name: /开始调度所选/ }));
    const modal = within(await screen.findByRole('dialog'));
    expect(modal.getByRole('button', { name: '确认调度' })).toBeDisabled();
    fireEvent.click(modal.getByRole('button', { name: '补选前置' }));
    fireEvent.click(modal.getByRole('button', { name: '确认调度' }));
    await waitFor(() => expect(dispatch).toHaveBeenCalledWith(1, [1, 2], undefined));
  });

  it('待调度草稿支持拖拽排序并调用 reorderProjectDrafts（FR-215）', async () => {
    vi.spyOn(api, 'listProjectDrafts').mockResolvedValue({
      items: [
        taskDraft({ id: 101, sortOrder: 0, title: 'Phase 1: 数据模型' }),
        taskDraft({ id: 102, sortOrder: 1, title: 'Phase 2: 退款接口' }),
        taskDraft({ id: 103, sortOrder: 2, title: 'Phase 3: 回归验证' }),
      ],
    });
    const reorderSpy = vi.spyOn(api, 'reorderProjectDrafts').mockResolvedValue({ items: [] });

    renderWith('/projects/1', <ProjectDetailPage />, '/projects/:id');
    expect(await screen.findByText(/Phase 3: 回归验证/)).toBeInTheDocument();

    const firstCard = document.querySelector<HTMLElement>('[data-draft-id="101"]');
    const thirdCard = document.querySelector<HTMLElement>('[data-draft-id="103"]');
    expect(firstCard).not.toBeNull();
    expect(thirdCard).not.toBeNull();
    expect(thirdCard?.getAttribute('draggable')).toBe('true');

    fireEvent.dragStart(thirdCard!);
    fireEvent.dragOver(firstCard!);
    fireEvent.drop(firstCard!);
    fireEvent.dragEnd(thirdCard!);

    await waitFor(() => expect(reorderSpy).toHaveBeenCalledWith(1, [103, 101, 102]));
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
