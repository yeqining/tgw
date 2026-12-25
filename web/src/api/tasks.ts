// 任务相关的接口调用（specs/002-task-scheduler/contracts/dashboard-api.md 第 1、4 节）。
// 由 index.ts 并入 api 对象，页面只通过 api 访问后端。

import { apiDeleteBody, apiGet, apiPatch, apiPost, request } from './client';
import type {
  AcceptanceAction,
  AcceptanceDecision,
  ExecutionDecision,
  ExecutionEventPage,
  ExecutionRestrictInput,
  ExecutionSessionClearInput,
  ExecutionSnapshot,
  Page,
  PreviewDraftInput,
  PreviewResult,
  ScheduleSettings,
  Task,
  TaskDetail,
  TaskListQuery,
  TaskPriority,
  TaskPromptView,
  TaskSubmitInput,
} from './types';

/** 与后端 internal/model/schedule_defaults.go 的 DefaultPromptTemplate 保持一致，供设置页「恢复默认」使用。 */
export const DEFAULT_PROMPT_TEMPLATE = `【无人值守说明】
我现在已经休息了，不会再回复你的任何消息（1）。
从现在起，这个任务由你自主决策（2），不要向我提问，也不要等待我的确认（4）。
请严格按照规格文档来完成这个任务（3）。
你做的每一个操作都要仔细小心，先看清楚现状再动手（5）：
- 不使用会丢失已有工作的操作（例如强制重置、强制检出、清理未提交的改动）；
- 修改前先读懂已有的实现，改动要做到可以回归验证；
- 遇到不确定的地方，选择风险更小的做法，并把你的判断和理由写进工作记录。
{{subagent}}这个任务非常重要（6），请把它完整做完。
`;

/** 调度设置的出厂默认值（data-model.md 2.1 节）。scanPaths 随平台而定，由后端返回，此处给空数组兜底。 */
export const DEFAULT_SCHEDULE_SETTINGS: ScheduleSettings = {
  maxConcurrent: 3,
  retryIntervalMs: 1_800_000,
  quotaWaitMaxMs: 43_200_000,
  lowMaxWaitMs: 3_600_000,
  workdirExclusive: true,
  promptTemplate: DEFAULT_PROMPT_TEMPLATE,
  scanPaths: [],
  pauseAll: false,
};

export const taskCalls = {
  draftTaskSpec: (
    input: {
      groupId: number;
      requirement: string;
      constraints: string;
      acceptance: string;
      draft: string;
      feedback: string;
    },
    signal: AbortSignal,
  ) => request<{ content: string }>('POST', '/tasks/spec/draft', { body: input, signal }),
  saveTaskSpec: (input: { cwd: string; title: string; content: string }) =>
    apiPost<{ specPath: string }>('/tasks/spec/save', input),
  /** 任务列表：默认隐藏到达终态超过 24 小时的任务（includeFinished=true 才包含）。 */
  listTasks: (query: TaskListQuery = {}) => apiGet<Page<Task>>('/tasks', { ...query }),
  /** 任务详情：含执行记录、事件历史、完整提示词与最近一次执行的输出。 */
  getTask: (id: number, tailLines?: number) =>
    apiGet<TaskDetail>(`/tasks/${id}`, tailLines ? { tailLines } : undefined),
  /** 实际发给 agent 的完整提示词（Key 已掩码）。 */
  getTaskPrompt: (id: number) => apiGet<TaskPromptView>(`/tasks/${id}/prompt`),
  /** 最近使用过的工作目录（最多 20 个，按最近使用降序；不提供目录树浏览，FR-138）。 */
  listTaskCwds: () => apiGet<{ items: string[] }>('/tasks/cwds'),
  /** 提交任务（202 受理）。 */
  submitTask: (input: TaskSubmitInput) => apiPost<Task>('/tasks', { ...input, requireAcceptance: true }),
  decideAcceptance: (id: number, action: AcceptanceAction, decision: AcceptanceDecision) =>
    apiPost<Task>(`/tasks/${id}/acceptance/${action}`, decision),
  /** 取消任务（任意非终态；202）。 */
  cancelTask: (id: number) => apiPost<Task>(`/tasks/${id}/cancel`),
  /** 暂停任务（queued / running / waiting_quota / yielding；202）。 */
  pauseTask: (id: number) => apiPost<Task>(`/tasks/${id}/pause`),
  /** 继续任务（paused / yielding；202）。 */
  resumeTask: (id: number) => apiPost<Task>(`/tasks/${id}/resume`),
  /** 重试任务（failed 重试，waiting_quota 立即重试；202）。 */
  retryTask: (id: number) => apiPost<Task>(`/tasks/${id}/retry`),
  /** 修改优先级（任意非终态；202）。 */
  patchTaskPriority: (id: number, priority: TaskPriority) => apiPatch<Task>(`/tasks/${id}`, { priority }),
  /** 受管任务的提交预览（只读，不建任务、不产生许可；T510 契约第 2 节）。 */
  previewTask: (input: TaskSubmitInput | PreviewDraftInput) => apiPost<PreviewResult>('/tasks/preview', input),
  /** 跨轮事件分页（只读当前任务的脱敏事件；T510 契约第 4 节）。 */
  getExecutionEvents: (id: number, after = 0, limit = 100) =>
    apiGet<ExecutionEventPage>(`/tasks/${id}/execution/events`, { after, limit }),
  /** 对一条待办作出决定（202 返回最新执行快照）。 */
  decideExecution: (id: number, interactionId: string, decision: ExecutionDecision) =>
    apiPost<ExecutionSnapshot>(`/tasks/${id}/execution/interactions/${encodeURIComponent(interactionId)}`, decision),
  /** 收紧执行策略（202 返回最新执行快照）。 */
  restrictExecution: (id: number, input: ExecutionRestrictInput) =>
    apiPost<ExecutionSnapshot>(`/tasks/${id}/execution/restrict`, input),
  /** 显式清除私有会话（202 返回最新执行快照）。 */
  clearExecutionSession: (id: number, input: ExecutionSessionClearInput) =>
    apiDeleteBody<ExecutionSnapshot>(`/tasks/${id}/execution/session`, input),
};

export type { ScheduleSettings, Task, TaskDetail, TaskListQuery, TaskPriority, TaskPromptView, TaskSubmitInput };
