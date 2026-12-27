// 看板接口的全部调用函数。页面只通过这里访问后端（契约 dashboard-api.md）。

import { apiDelete, apiGet, apiPatch, apiPost, apiPut } from './client';
import { agentCalls } from './agents';
import { projectCalls } from './projects';
import { systemCalls } from './system';
import { workbenchCalls } from './workbench';
import { taskCalls } from './tasks';
import type {
  Call,
  CacheRow,
  CallListQuery,
  CreatedKey,
  DeleteImpact,
  EventItem,
  EventListQuery,
  GroupInput,
  IssuedKey,
  KeyInput,
  Overview,
  Page,
  ProbeResult,
  SeriesPoint,
  SeriesQuery,
  Session,
  SettingsInput,
  SettingsView,
  Threshold,
  ThresholdInput,
  TimeRange,
  TokenGroup,
  Upstream,
  UpstreamInput,
  UpstreamModelsQuery,
  UpstreamModelsResult,
} from './types';

export { ApiError, apiPostForm, buildQuery, errorMessage, fetchSession, request, resetSession } from './client';
export { workbenchCallsLink } from './workbench';
export type { ApiError as ApiErrorType, RequestOptions } from './client';
export { isRegistered, sameExe } from './agents';
export { DEFAULT_PROMPT_TEMPLATE, DEFAULT_SCHEDULE_SETTINGS } from './tasks';
export type {
  AgentEnabled,
  AgentFound,
  AgentInput,
  AgentKeyRef,
  AgentProfile,
  AgentScanResult,
  AgentTier,
  CleanCacheInput,
  CleanCacheResult,
  CreateDraftInput,
  CreateRAGInput,
  CreateSpecInput,
  DraftStatus,
  ExecutionBudget,
  ExecutionDecision,
  ExecutionEventItem,
  ExecutionEventPage,
  ExecutionPending,
  ExecutionPolicy,
  ExecutionPolicyInput,
  ExecutionReceipt,
  ExecutionRestrictInput,
  ExecutionSession,
  ExecutionSessionClearInput,
  ExecutionSnapshot,
  GroupChoice,
  ManagedAgentInfo,
  PreviewDebugCheck,
  PreviewResult,
  RequiredFile,
  WaitReason,
  MemoryFileInfo,
  PatchDraftInput,
  Project,
  ProjectDetail,
  ProjectInput,
  ProjectInspectResult,
  ProjectInspectSummary,
  ProjectMemoryView,
  ProjectPatchInput,
  ProjectSpec,
  ProjectSpecDetail,
  ProjectTmpView,
  PutStorageInput,
  RAGDocument,
  RAGDocumentDetail,
  RAGIndexState,
  RAGModelConfigInput,
  RAGModelConfigView,
  RAGModelKind,
  RAGModelSaveResult,
  RAGModelTestResult,
  RAGReindexResult,
  RAGSearchHit,
  RAGSearchResponse,
  RAGSearchResult,
  ReviseSpecInput,
  ScheduleSettings,
  SpecFileContent,
  SpecFileFound,
  SpecStatus,
  StorageDirView,
  SystemStorageView,
  Task,
  TaskAgentRef,
  TaskAttachment,
  TaskDetail,
  TaskDraft,
  TaskErrorAgentRef,
  TaskEvent,
  TaskEventSource,
  TaskKind,
  TaskListQuery,
  TaskPriority,
  TaskPromptView,
  TaskQuotaKind,
  TaskRun,
  TaskRunEndReason,
  TaskRunRef,
  TaskState,
  TaskSubmitInput,
  UnassignedTmpView,
  UpstreamModelsQuery,
  UpstreamModelsResult,
  WorkbenchComponents,
  WorkbenchGroupRef,
  WorkbenchKeyRef,
  WorkbenchModelGroup,
  WorkbenchModels,
  WorkbenchState,
  WorkbenchStatus,
  WorkbenchTask,
  WorkbenchTaskList,
  WorkbenchTaskResult,
  WorkbenchToggleResult,
} from './types';
export type { WorkbenchTaskListQuery } from './workbench';

/** 时间常量（毫秒）。 */
export const HOUR_MS = 3_600_000;
export const DAY_MS = 86_400_000;

export type RangeKind = '1h' | '24h' | '7d';

/** 时间范围选项：最近 1 小时 / 24 小时 / 7 天，默认 24 小时。 */
export const RANGE_KINDS: RangeKind[] = ['1h', '24h', '7d'];

export const RANGE_LABELS: Record<RangeKind, string> = {
  '1h': '最近 1 小时',
  '24h': '最近 24 小时',
  '7d': '最近 7 天',
};

/** 把时间范围选项换算成 from / to（Unix 毫秒）；to 取当前时刻，窗口随刷新滑动。 */
export function rangeFromKind(kind: RangeKind, now: number = Date.now()): TimeRange {
  const span = kind === '1h' ? HOUR_MS : kind === '24h' ? DAY_MS : 7 * DAY_MS;
  return { from: now - span, to: now };
}

export const api = {
  // 会话与状态
  session: () => apiGet<Session>('/session'),
  health: () => apiGet<{ status: string }>('/health'),

  // 总览与统计
  overview: (range: TimeRange) => apiGet<Overview>('/overview', { from: range.from, to: range.to }),
  cacheStats: (range: TimeRange, groupId?: number) => apiGet<CacheRow[]>('/stats/cache', { ...range, groupId }),
  series: (query: SeriesQuery) => apiGet<SeriesPoint[]>('/stats/series', { ...query }),

  // 上游
  listUpstreams: () => apiGet<Upstream[]>('/upstreams'),
  getUpstream: (id: number) => apiGet<Upstream>(`/upstreams/${id}`),
  createUpstream: (input: UpstreamInput) => apiPost<Upstream>('/upstreams', input),
  patchUpstream: (id: number, input: UpstreamInput) => apiPatch<Upstream>(`/upstreams/${id}`, input),
  upstreamDeleteImpact: (id: number) => apiGet<DeleteImpact>(`/upstreams/${id}/delete-impact`),
  deleteUpstream: (id: number, confirm = true) => apiDelete<{ status: string }>(`/upstreams/${id}`, { confirm }),
  pinUpstream: (id: number) => apiPost<Upstream['runtime']>(`/upstreams/${id}/pin`),
  unpinUpstream: (id: number) => apiPost<Upstream['runtime']>(`/upstreams/${id}/unpin`),
  relistUpstream: (id: number) => apiPost<Upstream['runtime']>(`/upstreams/${id}/relist`),
  probeUpstream: (id: number) => apiPost<ProbeResult>(`/upstreams/${id}/probe`),
  fetchUpstreamModels: (query: UpstreamModelsQuery) => apiPost<UpstreamModelsResult>('/upstreams/models', query),

  // 模型（token group）
  listGroups: (query?: { selectable: boolean }) => apiGet<TokenGroup[]>('/groups', query),
  getGroup: (id: number) => apiGet<TokenGroup>(`/groups/${id}`),
  createGroup: (input: GroupInput) => apiPost<TokenGroup>('/groups', input),
  patchGroup: (id: number, input: GroupInput) => apiPatch<TokenGroup>(`/groups/${id}`, input),
  groupDeleteImpact: (id: number) => apiGet<DeleteImpact>(`/groups/${id}/delete-impact`),
  deleteGroup: (id: number, confirm = true) => apiDelete<{ status: string }>(`/groups/${id}`, { confirm }),

  // 对外 Key
  listKeys: () => apiGet<IssuedKey[]>('/keys'),
  getKey: (id: number) => apiGet<IssuedKey>(`/keys/${id}`),
  createKey: (input: KeyInput) => apiPost<CreatedKey>('/keys', input),
  patchKey: (id: number, input: KeyInput) => apiPatch<IssuedKey>(`/keys/${id}`, input),
  deleteKey: (id: number) => apiDelete<{ status: string }>(`/keys/${id}`),
  disableKey: (id: number) => apiPost<IssuedKey>(`/keys/${id}/disable`),
  enableKey: (id: number) => apiPost<IssuedKey>(`/keys/${id}/enable`),
  revokeKey: (id: number) => apiPost<IssuedKey>(`/keys/${id}/revoke`),

  // 阈值
  listThresholds: (query: { ownerType?: string; ownerId?: number } = {}) =>
    apiGet<Threshold[]>('/thresholds', { ...query }),
  createThreshold: (input: ThresholdInput) => apiPost<Threshold>('/thresholds', input),
  patchThreshold: (id: number, input: ThresholdInput) => apiPatch<Threshold>(`/thresholds/${id}`, input),
  deleteThreshold: (id: number) => apiDelete<{ status: string }>(`/thresholds/${id}`),

  // 调用记录与事件
  listCalls: (query: CallListQuery = {}) => apiGet<Page<Call>>('/calls', { ...query }),
  getCall: (requestId: string) => apiGet<Call>(`/calls/${encodeURIComponent(requestId)}`),
  listEvents: (query: EventListQuery = {}) => apiGet<Page<EventItem>>('/events', { ...query }),

  // 设置
  getSettings: () => apiGet<SettingsView>('/settings'),
  putSettings: (input: SettingsInput) => apiPut<SettingsView>('/settings', input),

  // agent（v0.2）
  ...agentCalls,

  // 任务（v0.2）
  ...taskCalls,

  // 项目工作区、Spec Kit、记忆与知识库（v0.3）
  ...projectCalls,

  // 系统目录配置与 .tmp 清理（v0.3）
  ...systemCalls,

  // 任务工作台（v0.5）
  ...workbenchCalls,
};
