// 界面上各种枚举值的中文名称。术语与规格一致：
// token group 叫「Token组」，上游叫「上游」，签发给 agent 的凭据叫「对外 Key」。

import type {
  CallOutcome,
  DraftStatus,
  EffectiveState,
  EventType,
  InboundProtocol,
  SpecStatus,
  TaskKind,
  TaskPriority,
  TaskQuotaKind,
  TaskRunEndReason,
  TaskState,
  UpstreamProtocol,
  WindowKind,
} from '../api/types';

/** 上游协议的全称。上游页的协议下拉框用它的键生成选项，所以这里不能有 responses（没有这种协议的上游）。 */
export const PROTOCOL_LABEL: Record<UpstreamProtocol, string> = {
  openai: 'OpenAI Chat Completions',
  anthropic: 'Anthropic Messages',
};

export const PROTOCOL_SHORT: Record<UpstreamProtocol, string> = { openai: 'OpenAI', anthropic: 'Anthropic' };

/**
 * 入站协议的全称，用在调用日志里。
 * responses 与 openai 都是 OpenAI 的协议，所以全称里带上「Responses」，与「OpenAI Chat Completions」区分。
 */
export const INBOUND_PROTOCOL_LABEL: Record<InboundProtocol, string> = {
  openai: PROTOCOL_LABEL.openai,
  anthropic: PROTOCOL_LABEL.anthropic,
  responses: 'OpenAI Responses',
};

/** 入站协议的简称（列表里用）。Responses 单独一个名字，不能只写「OpenAI」——那样与 Chat Completions 分不清。 */
export const INBOUND_PROTOCOL_SHORT: Record<InboundProtocol, string> = {
  openai: PROTOCOL_SHORT.openai,
  anthropic: PROTOCOL_SHORT.anthropic,
  responses: 'OpenAI Responses',
};

/** 上游的服务状态。partial 是「部分可用」：只有部分模型在架（规格 FR-013）。 */
export const STATE_LABEL: Record<EffectiveState, string> = {
  serving: '在架',
  partial: '部分可用',
  ejected: '下架',
  pinned_off: '人工下架',
};

export const REASON_LABEL: Record<string, string> = {
  failure: '上游故障',
  quota_exhausted: '配额耗尽',
  threshold: '阈值达到上限',
  credential_invalid: '凭据失效',
  model_not_found: '模型不存在',
};

export const KEY_STATUS_LABEL: Record<string, string> = { active: '启用', disabled: '停用', revoked: '已吊销' };

export const OUTCOME_LABEL: Record<CallOutcome, string> = {
  success: '成功',
  failed: '失败',
  unavailable: '无可用上游',
  rejected_auth: '鉴权失败',
  rejected_model: '无权访问或模型不存在',
  rejected_threshold: '阈值拒绝',
  rejected_bad_request: '请求不合法',
  caller_error: '被上游拒绝',
  cancelled: '调用方取消',
  midstream_failure: '流中途失败',
};

/** 调用结果对应的颜色（给 Tag 用）。 */
export const OUTCOME_COLOR: Record<string, string> = {
  success: 'green',
  failed: 'red',
  unavailable: 'red',
  rejected_auth: 'orange',
  rejected_model: 'orange',
  rejected_threshold: 'gold',
  rejected_bad_request: 'orange',
  caller_error: 'orange',
  cancelled: 'default',
  midstream_failure: 'red',
};

/** 一次尝试的结果。 */
export const ATTEMPT_LABEL: Record<string, string> = {
  success: '成功',
  failure: '失败',
  caller_error: '调用方请求错误',
  rate_limited: '瞬时限流',
  quota_exhausted: '配额耗尽',
  credential_invalid: '凭据失效',
  model_not_found: '模型不存在',
  cancelled: '调用方取消',
  midstream_failure: '流中途失败',
};

/** 尝试结果对应的颜色（给 Tag 用）。 */
export const ATTEMPT_COLOR: Record<string, string> = {
  success: 'green',
  failure: 'red',
  caller_error: 'orange',
  rate_limited: 'gold',
  quota_exhausted: 'gold',
  credential_invalid: 'red',
  model_not_found: 'red',
  cancelled: 'default',
  midstream_failure: 'red',
};

export const WINDOW_KIND_LABEL: Record<WindowKind, string> = {
  fixed: '首次调用起算',
  sliding: '滑动窗口',
  calendar: '日历对齐',
};

export const WINDOW_KIND_HINT: Record<WindowKind, string> = {
  fixed: '窗口从窗口内的第一次调用开始计时，到期后已用量清零，下一次调用开启新窗口。',
  sliding: '任意时刻，往前推一个窗口长度之内的调用次数不能超过上限；更早的调用不再占用额度。',
  calendar: '窗口按自然时间边界对齐（例如每天 0 点、每个整点）。窗口长度必须能整除 24 小时。',
};

export const OWNER_LABEL: Record<string, string> = { upstream: '上游', issued_key: '对外 Key' };

export const EVENT_TYPE_LABEL: Record<EventType, string> = {
  upstream_ejected: '上游下架',
  upstream_relisted: '上游上架',
  upstream_pinned_off: '人工下架',
  upstream_pinned_on: '人工上架',
  threshold_enforced: '阈值达到上限',
  threshold_recovered: '阈值恢复',
  threshold_would_enforce: '阈值本应拒绝',
  config_changed: '配置变更',
  probe_finished: '探测完成',
};

/** 事件类型的颜色。 */
export const EVENT_TYPE_COLOR: Record<string, string> = {
  upstream_ejected: 'red',
  upstream_relisted: 'green',
  upstream_pinned_off: 'default',
  upstream_pinned_on: 'green',
  threshold_enforced: 'gold',
  threshold_recovered: 'green',
  threshold_would_enforce: 'blue',
  config_changed: 'blue',
  probe_finished: 'default',
};

/** 事件涉及的对象类型（与后端写入 events.object_type 的取值一致）。 */
export const OBJECT_TYPE_LABEL: Record<string, string> = {
  upstream: '上游',
  group: 'Token组',
  key: '对外 Key',
  issued_key: '对外 Key',
  threshold: '阈值',
  settings: '设置',
  project: '项目',
  system_storage: '系统目录',
};

/** 配置变更事件的原因字段是动作名。 */
export const ACTION_LABEL: Record<string, string> = {
  created: '创建',
  updated: '修改',
  deleted: '删除',
  enabled: '启用',
  disabled: '停用',
  revoked: '吊销',
};

export const SOURCE_LABEL: Record<string, string> = { auto: '自动', user: '人工', restart: '重启' };

// ---------------------------------------------------------------------------
// 任务（v0.2 长任务调度）
// ---------------------------------------------------------------------------

/** 看板八列的固定顺序（contracts/dashboard-api.md 1.2 节、spec US4 场景 1）。 */
export const TASK_STATE_ORDER: TaskState[] = [
  'queued',
  'running',
  'waiting_quota',
  'yielding',
  'paused',
  'done',
  'failed',
  'cancelled',
];

export const TASK_STATE_LABEL: Record<TaskState, string> = {
  queued: '排队中',
  running: '执行中',
  waiting_quota: '等待额度',
  yielding: '让路中',
  paused: '已暂停',
  done: '已完成',
  failed: '失败',
  cancelled: '已取消',
};

export const TASK_STATE_COLOR: Record<TaskState, string> = {
  queued: 'default',
  running: 'processing',
  waiting_quota: 'gold',
  yielding: 'purple',
  paused: 'orange',
  done: 'green',
  failed: 'red',
  cancelled: 'default',
};

export const TASK_PRIORITY_LABEL: Record<TaskPriority, string> = {
  high: '高',
  medium: '中',
  low: '低',
};

export const TASK_PRIORITY_COLOR: Record<TaskPriority, string> = {
  high: 'red',
  medium: 'blue',
  low: 'default',
};

export const TASK_STATE_OPTIONS = TASK_STATE_ORDER.map((value) => ({ value, label: TASK_STATE_LABEL[value] }));

export const TASK_PRIORITY_OPTIONS: { value: TaskPriority; label: string }[] = [
  { value: 'high', label: '高' },
  { value: 'medium', label: '中' },
  { value: 'low', label: '低' },
];

export const TASK_RUN_END_LABEL: Record<TaskRunEndReason, string> = {
  success: '成功',
  quota: '额度不足',
  agent_failed: 'agent 失败',
  timeout: '超时',
  paused: '被暂停',
  yielded: '让路暂停',
  cancelled: '被取消',
  restart: '进程重启',
};

export const TASK_RUN_END_COLOR: Record<TaskRunEndReason, string> = {
  success: 'green',
  quota: 'gold',
  agent_failed: 'red',
  timeout: 'red',
  paused: 'orange',
  yielded: 'purple',
  cancelled: 'default',
  restart: 'blue',
};

export const TASK_QUOTA_KIND_LABEL: Record<TaskQuotaKind, string> = {
  key_threshold: 'Key 阈值上限',
  upstream_quota: '上游配额耗尽',
  no_upstream: '暂无可用上游',
};

// ---------------------------------------------------------------------------
// 项目工作区与 Spec Kit（v0.3）
// ---------------------------------------------------------------------------

export const SPEC_STATUS_LABEL: Record<SpecStatus, string> = {
  generating: '生成中',
  reviewing: '待审阅',
  revising: '修订中',
  confirmed: '已确认',
  failed: '失败',
};

export const SPEC_STATUS_COLOR: Record<SpecStatus, string> = {
  generating: 'processing',
  reviewing: 'gold',
  revising: 'processing',
  confirmed: 'green',
  failed: 'red',
};

export const DRAFT_STATUS_LABEL: Record<DraftStatus, string> = {
  draft: '待调度',
  dispatched: '已入队',
};

export const DRAFT_STATUS_COLOR: Record<DraftStatus, string> = {
  draft: 'blue',
  dispatched: 'green',
};

export const TASK_KIND_LABEL: Record<TaskKind, string> = {
  normal: '普通任务',
  spec_gen: '生成规范',
  spec_revise: '修订规范',
};

/** 全部调用结果，供筛选下拉用。 */
export const OUTCOME_OPTIONS = Object.entries(OUTCOME_LABEL).map(([value, label]) => ({ value, label }));

export const EVENT_TYPE_OPTIONS = Object.entries(EVENT_TYPE_LABEL).map(([value, label]) => ({ value, label }));

/** 把事件的原因字段翻译成中文：动作名、下架原因、探测结果的归类，或原样返回。 */
export function reasonLabel(reason: string): string {
  return ACTION_LABEL[reason] ?? REASON_LABEL[reason] ?? ATTEMPT_LABEL[reason] ?? reason;
}
