// 看板接口的类型定义，与 specs/001-token-gateway/contracts/dashboard-api.md 一一对应。
// 字段含义见 specs/001-token-gateway/data-model.md；时间一律是 Unix 毫秒。

/** 入站协议：调用方对网关讲的三种协议之一（看板接口类型 dashboard-api.md 的 call.inboundProtocol）。 */
export type InboundProtocol = 'openai' | 'anthropic' | 'responses';

/**
 * 上游协议：上游能讲的两协议。没有 Responses 协议的上游——responses 只用于入站，
 * 经 /v1/responses 进来的调用一定经过协议转换（specs/002-task-scheduler/contracts/gateway-responses.md 第 2 节）。
 */
export type UpstreamProtocol = 'openai' | 'anthropic';

/**
 * 上游对外可见的服务状态。partial 是「部分可用」：只有部分模型在架，可用的模型照常承接调用
 * （2026-12-21 起健康判定按「上游 + 模型」进行，规格 FR-013）。模型级与 token group 成员只用后三种。
 */
export type EffectiveState = 'serving' | 'partial' | 'ejected' | 'pinned_off';

/** 单个模型（成员）的服务状态：不会是「部分可用」。 */
export type MemberState = Exclude<EffectiveState, 'partial'>;

/** 上游被自动下架的原因。 */
export type EjectReason = 'failure' | 'quota_exhausted' | 'threshold' | 'credential_invalid' | 'model_not_found';

export type KeyStatus = 'active' | 'disabled' | 'revoked';
export type OwnerType = 'upstream' | 'issued_key';
export type WindowKind = 'fixed' | 'sliding' | 'calendar';
export type ThresholdMode = 'enforce' | 'observe';
/** 计量单位：requests 按调用次数，tokens 按窗口内 token 总量（FR-061）。 */
export type ThresholdUnit = 'requests' | 'tokens';

export type CallOutcome =
  | 'success'
  | 'failed'
  | 'unavailable'
  | 'rejected_auth'
  | 'rejected_model'
  | 'rejected_threshold'
  | 'rejected_bad_request'
  | 'caller_error'
  | 'cancelled'
  | 'midstream_failure';

export type EventType =
  | 'upstream_ejected'
  | 'upstream_relisted'
  | 'upstream_pinned_off'
  | 'upstream_pinned_on'
  | 'threshold_enforced'
  | 'threshold_recovered'
  | 'threshold_would_enforce'
  | 'config_changed'
  | 'probe_finished';

/** GET /api/stream 推送的事件名（契约第 11 节；v0.2 增加 tasks.changed；v0.3 增加 projects.changed 与 system.changed）。 */
export type StreamEventName =
  | 'runtime.changed'
  | 'calls.changed'
  | 'thresholds.changed'
  | 'config.changed'
  | 'tasks.changed'
  | 'projects.changed'
  | 'system.changed'
  | 'rag.changed'
  | 'ping';

// ---------------------------------------------------------------------------
// 会话与统计
// ---------------------------------------------------------------------------

export interface Session {
  token: string;
  version: string;
  listenAddress: string;
  listenPort: number;
  isLoopback: boolean;
  restartRequired: boolean;
  /** 需要重启生效的具体原因（监听地址/端口或 .tgw 数据目录路径修改）。 */
  restartReasons?: string[];
  /** 监听地址来自启动参数（环境变量 TGW_LISTEN），而不是设置页。 */
  listenOverridden?: boolean;
}

export interface TimeRange {
  from: number;
  to: number;
}

export interface OverviewTotals {
  requests: number;
  success: number;
  failed: number;
  unavailable: number;
  rejectedAuth: number;
  rejectedThreshold: number;
  cancelled: number;
  switched: number;
  inputTokens: number;
  outputTokens: number;
}

export interface StateCounts {
  serving: number;
  /** 部分可用的上游数：有模型下架、也有模型在架。 */
  partial: number;
  ejected: number;
  pinnedOff: number;
  /** 需要人工处理的上游数，与 Overview.needsManual 的长度相同。 */
  needsManual: number;
}

export interface ModelStats {
  groupId: number;
  modelName: string;
  requests: number;
  success: number;
  failed: number;
  switched: number;
  inputTokens: number;
  outputTokens: number;
}

export interface UpstreamStats {
  upstreamId: number;
  upstreamName: string;
  requests: number;
  success: number;
  failed: number;
  avgDurationMs: number | null;
  inputTokens: number;
  outputTokens: number;
}

export interface ObjectRef {
  id: number;
  name: string;
}

export interface Overview {
  range: TimeRange;
  totals: OverviewTotals;
  upstreams: StateCounts;
  models: ModelStats[];
  upstreamStats: UpstreamStats[];
  /** 需要人工处理（凭据无效、模型不存在）的上游。 */
  needsManual: ObjectRef[];
}

export interface SeriesPoint {
  bucketStart: number;
  requests: number;
  success: number;
  failed: number;
  switched: number;
}

export interface SeriesQuery extends TimeRange {
  bucket: 'hour' | 'day';
  groupId?: number;
}

// ---------------------------------------------------------------------------
// 上游
// ---------------------------------------------------------------------------

export interface QuotaRule {
  id: number;
  name: string;
  matchStatus: number | null;
  matchBodyKeyword: string;
  cooldownMs: number | null;
  enabled: boolean;
}

export interface UpstreamRuntime {
  effectiveState: EffectiveState;
  reason: string;
  since: number | null;
  recoverAt: number | null;
  backoffUntil: number | null;
  consecutiveFailures: number;
  consecutiveEjections: number;
  inRecovery: boolean;
  needsManual: boolean;
  /** 最近一次发往该上游并得到结果的请求（真实调用与主动探测都算）；调用方错误与断开不更新。 */
  lastRequestAt: number | null;
  lastRequestOk: boolean | null;
  /** 结果类别，取值同调用记录里每次尝试的 outcome。 */
  lastRequestOutcome: string | null;
  lastErrorHint: string;
  /** 逐个模型的状态，顺序与上游的模型列表一致。 */
  models: ModelRuntime[];
}

/** 上游的一个模型（成员）的运行状态。上游被人工下架或整个上游被下架时，effectiveState 与 reason 跟随上游。 */
export interface ModelRuntime {
  model: string;
  effectiveState: MemberState;
  /** 下架原因；在架时为空字符串。 */
  reason: string;
  since: number | null;
  recoverAt: number | null;
  /** 只在因配额耗尽下架时出现：下一次放行试探的时刻。 */
  nextTrialAt: number | null;
  backoffUntil: number | null;
  consecutiveFailures: number;
  consecutiveEjections: number;
  inRecovery: boolean;
  needsManual: boolean;
  lastErrorHint: string;
}

export interface GroupRef {
  id: number;
  modelName: string;
}

export interface ThresholdUsage {
  used: number;
  remaining: number;
  windowStart: number | null;
  windowEnd: number | null;
  resetAt: number | null;
  enforcedSince: number | null;
  lastTriggeredAt: number | null;
}

export interface Threshold {
  id: number;
  ownerType: OwnerType;
  ownerId: number;
  ownerName: string;
  name: string;
  unit: ThresholdUnit;
  windowKind: WindowKind;
  windowSizeMs: number;
  timezone: string | null;
  limitCount: number;
  mode: ThresholdMode;
  usage: ThresholdUsage;
  createdAt: number;
  updatedAt: number;
}

export interface Upstream {
  id: number;
  name: string;
  baseUrl: string;
  protocol: UpstreamProtocol;
  /** 掩码片段，只保留末 4 位。 */
  credentialHint: string;
  isSubscription: boolean;
  models: string[];
  connectTimeoutMs: number | null;
  responseTimeoutMs: number | null;
  note: string;
  quotaRules: QuotaRule[];
  runtime: UpstreamRuntime;
  groups: GroupRef[];
  thresholds: Threshold[];
  createdAt: number;
  updatedAt: number;
}

export interface QuotaRuleInput {
  name: string;
  matchStatus: number | null;
  matchBodyKeyword: string;
  cooldownMs: number | null;
  enabled: boolean;
}

/** 新增或修改上游的请求体。credential 为空时表示不修改凭据。 */
export interface UpstreamInput {
  name: string;
  baseUrl: string;
  protocol: UpstreamProtocol;
  credential?: string;
  isSubscription?: boolean;
  models: string[];
  connectTimeoutMs?: number | null;
  responseTimeoutMs?: number | null;
  note?: string;
  quotaRules?: QuotaRuleInput[];
}

export interface ImpactKey {
  id: number;
  name: string;
  keyHint: string;
}

/** 删除上游或模型前查询到的受影响对象。 */
export interface DeleteImpact {
  groups: GroupRef[];
  keys: ImpactKey[];
}

/** 对一个模型的一次探测结果。 */
export interface ModelProbeResult {
  model: string;
  ok: boolean;
  status: number;
  durationMs: number;
  inputTokens: number | null;
  outputTokens: number | null;
  errorHint: string;
}

/**
 * 一次立即检测的结果：对该上游的每个模型各探测一次，results 逐个模型给出（顺序同模型列表）。
 * 外层字段是汇总：ok 为真表示每个模型都成功；status 在全部成功时是 200，否则是第一个不成功的模型的状态码。
 */
export interface ProbeResult {
  ok: boolean;
  status: number;
  durationMs: number;
  inputTokens: number | null;
  outputTokens: number | null;
  errorHint: string;
  results: ModelProbeResult[];
}

/** 读取上游模型列表的请求体（contracts/dashboard-api.md 第 5 节）。字段都可选，按场景组合。 */
export interface UpstreamModelsQuery {
  /** 编辑已有上游时传入：地址、协议与凭据默认取已保存的值。 */
  upstreamId?: number;
  baseUrl?: string;
  protocol?: UpstreamProtocol;
  /** 表单里填了凭据时优先使用；编辑时留空则用已保存的凭据（前提是地址与协议没改）。 */
  credential?: string;
}

export interface UpstreamModelsResult {
  /** 已去重并按字母顺序排序。 */
  models: string[];
}

// ---------------------------------------------------------------------------
// 模型（token group）
// ---------------------------------------------------------------------------

export interface GroupMember {
  upstreamId: number;
  upstreamName: string;
  upstreamModel: string;
  weight: number;
  effectiveState: EffectiveState;
  reason: string;
}

export interface GroupStats {
  requests: number;
  success: number;
  failed: number;
  switched: number;
  avgDurationMs: number;
  p95DurationMs: number;
  inputTokens: number;
  outputTokens: number;
}

export type RoutingStrategy = 'session' | 'cache' | 'random' | 'primary' | 'legacy';
export interface TokenGroup {
  routingStrategy?: RoutingStrategy;
  id: number;
  modelName: string;
  note: string;
  members: GroupMember[];
  keyCount: number;
  createdAt: number;
  updatedAt: number;
  /** 只有详情接口带统计（最近 24 小时）。 */
  stats?: GroupStats;
}

export interface GroupMemberInput {
  upstreamId: number;
  upstreamModel: string;
  weight: number;
}

export interface GroupInput {
  routingStrategy?: RoutingStrategy;
  modelName: string;
  note?: string;
  members: GroupMemberInput[];
}

// ---------------------------------------------------------------------------
// 对外 Key
// ---------------------------------------------------------------------------

export interface KeyEndpoints {
  openai: { baseUrl: string };
  anthropic: { baseUrl: string };
}

export interface IssuedKey {
  id: number;
  name: string;
  keyHint: string;
  status: KeyStatus;
  expiresAt: number | null;
  groups: GroupRef[];
  thresholds: Threshold[];
  lastUsedAt: number | null;
  createdAt: number;
  endpoints: KeyEndpoints;
}

/** 创建响应额外带一次性的明文 key（规格 FR-055）。 */
export interface CreatedKey extends IssuedKey {
  key: string;
}

export interface KeyInput {
  name?: string;
  expiresAt?: number | null;
  groupIds?: number[];
}

// ---------------------------------------------------------------------------
// agent（规格 FR-101 到 FR-108、FR-133、FR-146；契约第 2 节）
// ---------------------------------------------------------------------------

/** agent 的种类。v0.2 支持 Claude Code 与 Codex；v0.4 增加随包交付的受管执行引擎 OpenWorker。 */
export type AgentKind = 'claude-code' | 'codex' | 'openworker';

/** 受管引擎（OpenWorker）的发现与自检结果（006 contracts/execution.md 第 5 节）。 */
export interface ManagedAgentInfo {
  version: string;
  protocol: number;
  selfTest: 'ok' | 'missing' | 'incompatible' | 'failed';
  reason: string;
  capabilities: string[];
}

/** 扫描本机找到的一个可运行的 agent（通过了最小调用验证）。 */
export interface AgentFound {
  kind: AgentKind;
  name: string;
  exePath: string;
  version: string;
}

/** 扫描响应：found 是可运行的候选，registered 是已登记的 agent 编号；managed 是随包引擎（包里没有时为 null）。 */
export interface AgentScanResult {
  found: AgentFound[];
  registered: number[];
  managed?: ManagedAgentInfo | null;
}

/** 一档配置（主配置或子 agent 配置）绑定的 token group 与累计用量。 */
export interface AgentTier {
  groupId: number;
  /** 看板显示用的标签：token group 没有独立的名称，取它的模型名。 */
  groupLabel: string;
  modelName: string;
  usage: { requests: number; inputTokens: number; outputTokens: number };
}

/** agent 的 Key 引用。明文只在启用的响应里出现一次，这里只有掩码。 */
export interface AgentKeyRef {
  id: number;
  name: string;
  hint: string;
  status: 'active' | 'disabled' | 'revoked';
}

/** 登记的 agent（契约 2.2）。未启用时 key 为 null、main 的 groupId 为 0。 */
export interface AgentProfile {
  id: number;
  kind: AgentKind;
  name: string;
  /** 由种类决定：v0.2 只有 Claude Code 支持子 agent 配置。 */
  supportsSubagent: boolean;
  exePath: string;
  version: string;
  enabled: boolean;
  unattendedAck: boolean;
  cmdTemplate: string;
  maxRunMs: number | null;
  maxConcurrent: number | null;
  /** 交给 agent 的接入地址（TGW 自己的监听地址）。 */
  baseUrl: string;
  key: AgentKeyRef | null;
  main: AgentTier | null;
  subagent: AgentTier | null;
  /** 当前执行中的任务数。 */
  runningCount: number;
  /** 受管引擎的发现与自检结果；只有 kind === 'openworker' 时出现。 */
  managed?: ManagedAgentInfo;
  createdAt: number;
  updatedAt: number;
}

/** 登记或修改 agent 的请求体（契约 2.2 的 POST / PATCH）。 */
export interface AgentInput {
  kind?: AgentKind;
  name?: string;
  exePath?: string;
  version?: string;
  cmdTemplate?: string;
  maxRunMs?: number | null;
  maxConcurrent?: number | null;
}

/** 启用 agent 的响应（契约 2.3）：keyPlaintext 只在这里出现一次。 */
export interface AgentEnabled {
  id: number;
  enabled: boolean;
  baseUrl: string;
  keyPlaintext: string;
  keyHint: string;
}

/** group_invalid 时 error 对象里附带的一个可用 token group。 */
export interface GroupChoice {
  id: number;
  label: string;
  modelName: string;
}

// ---------------------------------------------------------------------------
// 阈值
// ---------------------------------------------------------------------------

export interface ThresholdInput {
  ownerType?: OwnerType;
  ownerId?: number;
  name?: string;
  unit?: ThresholdUnit;
  windowKind?: WindowKind;
  windowSizeMs?: number;
  timezone?: string | null;
  limitCount?: number;
  mode?: ThresholdMode;
}

// ---------------------------------------------------------------------------
// 调用记录与事件
// ---------------------------------------------------------------------------

interface CacheUsage {
  cacheReadTokens?: number | null;
  cacheWriteTokens?: number | null;
  routingReason?: string;
}
export interface Attempt extends CacheUsage {
  seq: number;
  upstreamId: number;
  upstreamName: string;
  upstreamModel: string;
  startedAt: number;
  finishedAt: number;
  firstByteMs: number | null;
  outcome: string;
  httpStatus: number | null;
  inputTokens: number | null;
  outputTokens: number | null;
  errorHint: string;
}

export interface Charge {
  thresholdId: number;
  thresholdName: string;
  chargedAt: number;
  refundedAt: number | null;
}

export interface Call extends CacheUsage {
  routingStrategy?: RoutingStrategy;
  sessionSource?: string;
  sessionHash?: string;
  /** 工作台归属（008 T714）：普通对话为会话号（s-<会话号>），任务运行另有任务号与轮次（ow-<任务号>/<轮次>）；非工作台调用为 null。 */
  workbenchSession?: string | null;
  workbenchTask?: string | null;
  /** 轮次以字符串存储与返回（后端列是文本），筛选时也按原样传递。 */
  workbenchRound?: string | number | null;
  switchReason?: string;
  affinityHit?: boolean;
  affinityChanged?: boolean;
  requestId: string;
  startedAt: number;
  finishedAt: number;
  keyId: number | null;
  keyName: string;
  modelName: string;
  inboundProtocol: InboundProtocol;
  converted: boolean;
  switched: boolean;
  outcome: CallOutcome;
  httpStatus: number;
  errorCode: string;
  errorHint: string;
  attemptCount: number;
  inputTokens: number | null;
  outputTokens: number | null;
  isProbe: boolean;
  attempts?: Attempt[];
  charges?: Charge[];
}

export interface CallListQuery extends Partial<TimeRange> {
  taskRunId?: string;
  workbenchTask?: string;
  workbenchRound?: number;
  workbenchSession?: string;
  keyId?: number;
  groupId?: number;
  upstreamId?: number;
  outcome?: CallOutcome;
  switched?: boolean;
  probe?: boolean;
  page?: number;
  pageSize?: number;
}

export interface Page<T> {
  items: T[];
  total: number;
  page: number;
  pageSize: number;
}

export interface EventItem {
  id: number;
  at: number;
  type: EventType;
  objectType: string;
  objectId: number;
  objectName: string;
  reason: string;
  source: 'auto' | 'user';
  /** JSON 文本，已脱敏。 */
  detail: string;
}

export interface EventListQuery extends Partial<TimeRange> {
  type?: EventType;
  objectType?: string;
  objectId?: number;
  page?: number;
  pageSize?: number;
}

// ---------------------------------------------------------------------------
// 设置
// ---------------------------------------------------------------------------

export interface HealthSettings {
  failureThreshold: number;
  cooldownBaseMs: number;
  cooldownMaxMs: number;
  cooldownJitterMs: number;
  backoffDefaultMs: number;
  backoffStreakToEject: number;
  maxAttemptsPerCall: number;
  timeBudgetMs: number;
  connectTimeoutMs: number;
  streamFirstByteTimeoutMs: number;
  streamIdleTimeoutMs: number;
  nonStreamTotalTimeoutMs: number;
  recoverySuccessesRequired: number;
  recoverySharePercent: number;
}

/** 调度设置（specs/002-task-scheduler/data-model.md 2.1 节；contracts/dashboard-api.md 第 3 节）。 */
export interface ScheduleSettings {
  maxConcurrent: number;
  retryIntervalMs: number;
  quotaWaitMaxMs: number;
  lowMaxWaitMs: number;
  workdirExclusive: boolean;
  promptTemplate: string;
  scanPaths: string[];
  pauseAll: boolean;
}

export interface Settings {
  listen: { address: string; port: number };
  health: HealthSettings;
  probe: { enabled: boolean; intervalMs: number };
  timezone: string;
  logRetentionDays: number;
  schedule: ScheduleSettings;
}

/** GET /api/settings 的响应。 */
export interface SettingsView extends Settings {
  restartRequired: boolean;
  /** 当前进程实际生效的监听地址与端口。 */
  effective: { address: string; port: number };
  /** 为真表示监听地址来自启动参数（环境变量 TGW_LISTEN），设置页里的地址本次运行不生效。 */
  listenOverridden: boolean;
}

/** PUT /api/settings 的请求体：只提交要替换的设置组。 */
export type SettingsInput = Partial<Settings>;

// ---------------------------------------------------------------------------
// 任务（v0.2 长任务调度；specs/002-task-scheduler/contracts/dashboard-api.md 第 1、4 节）
// ---------------------------------------------------------------------------

export type TaskState =
  'queued' | 'running' | 'waiting_quota' | 'yielding' | 'paused' | 'done' | 'failed' | 'cancelled';

export type TaskPriority = 'high' | 'medium' | 'low';

export type TaskEventSource = 'auto' | 'user' | 'restart';

export type TaskRunEndReason =
  'success' | 'quota' | 'agent_failed' | 'timeout' | 'paused' | 'yielded' | 'cancelled' | 'restart';

export type TaskQuotaKind = 'key_threshold' | 'no_upstream' | 'upstream_quota';

/** 任务种类（v0.3）：普通开发任务、规范生成任务、规范修订任务。 */
export type TaskKind = 'normal' | 'spec_gen' | 'spec_revise';

export interface TaskAgentRef {
  id: number;
  name: string;
}

export interface TaskRunRef {
  runId: string;
  seq: number;
  startedAt: number;
  isAutoRetry: boolean;
}

/** 列表里的任务对象（contracts/dashboard-api.md 1.2 节；v0.3 增加项目与规范关联字段）。 */
export type AcceptanceMode = 'manual' | 'auto' | 'both';
export interface AcceptancePlan {
  mode: AcceptanceMode;
  checkIds?: string[];
  criteria?: string[];
}

export interface CheckPreset {
  id: string;
  name: string;
  program: string;
  args: string[];
  timeoutSec: number;
  report?: string;
  disabled?: boolean;
  /** 受管调试检查的固定文件与可变路径（006 契约第 11.1 节）。 */
  protectedPaths?: string[];
  mutablePaths?: string[];
}

export interface AcceptanceConfig {
  presets: CheckPreset[];
  defaultPlan: AcceptancePlan | null;
  version: number;
}

export interface CheckResult {
  id: string;
  name: string;
  status: 'passed' | 'failed' | 'error';
  summary: string;
  durationMs: number;
  exitCode?: number | null;
  startedAt?: number;
  version?: string;
}

export type AcceptanceStatus = 'pending' | 'checking' | 'reviewing' | 'passed' | 'failed' | 'error' | 'rejected';

export interface AcceptanceEvidence {
  runId?: string;
  round: number;
  version: number;
  status: AcceptanceStatus;
  reason: string;
  results?: CheckResult[];
  digest?: string;
}

export interface TaskAcceptance extends AcceptanceEvidence {
  plan: AcceptancePlan;
  source: string;
}

export type AcceptanceAction = 'approve' | 'reject' | 'rerun' | 'review' | 'redeliver' | 'rework';
export interface AcceptanceDecision {
  version: number;
  requestId: string;
  reason?: string;
  checked?: number[];
}
export type AcceptanceFilter = 'reviewing' | 'issues' | 'blocked' | 'passed' | 'checking';

// ---------------------------------------------------------------------------
// 受管执行（OpenWorker；006 契约 t510.md 第 2 至 5 节）
// ---------------------------------------------------------------------------

/** 等待人工处理的细因（006 契约第 3 节）。 */
export type WaitReason = 'approval' | 'question' | 'budget' | 'reconcile' | 'safety';

export type RequiredFileChange = 'create' | 'modify' | 'either';

export interface RequiredFile {
  path: string;
  change: RequiredFileChange;
}

/** 规范化的执行策略（服务端返回的形态）。 */
export interface ExecutionPolicy {
  readRoots: string[];
  writeRoots: string[];
  createRoots: string[];
  modifyRoots: string[];
  requiredFiles: RequiredFile[];
  debugCheckIds: string[];
  allowKnowledge?: boolean;
}

/** 提交或收紧时给出的执行策略（省略的字段保持缺省）。 */
export interface ExecutionPolicyInput {
  readRoots?: string[];
  writeRoots?: string[];
  createRoots?: string[];
  modifyRoots?: string[];
  requiredFiles?: RequiredFile[];
  debugCheckIds?: string[];
  allowKnowledge?: boolean;
}

export interface ExecutionBudgetVec {
  model: number;
  tool: number;
  debug: number;
}

export interface ExecutionBudget {
  limit: ExecutionBudgetVec;
  used: ExecutionBudgetVec;
  remaining: ExecutionBudgetVec;
  attempt: number;
  activeMs: number;
  maxRunMs: number | null;
}

export interface ExecutionSource {
  runId: string;
  turnId: string;
}

export interface ReconcileItem {
  callId: string;
  tool: string;
  target: string;
  status: string;
  before: string;
  expected: string;
  current: string;
  resultCode: string;
}

export interface ExecutionPending {
  interactionId: string;
  kind: string;
  actions: string[];
  expectedDigest?: string;
  summary: string;
  tool?: string;
  path?: string;
  diff?: string;
  before?: string;
  after?: string;
  source?: ExecutionSource;
  question?: string;
  options?: string[];
  budget?: ExecutionBudget;
  resolutions?: string[];
  items?: ReconcileItem[];
  activeLowerBoundMs?: number;
  code?: string;
}

export interface ExecutionArtifact {
  path: string;
  change: string;
  before: string;
  after: string;
  source: string;
  status: string;
  deliverySource?: string;
  fromAcceptanceRound?: number;
  fromSource?: string;
}

export interface ExecutionReceipt {
  round: number;
  runId: string;
  tool: string;
  target: string;
  status: string;
  resultCode: string;
  summary: string;
  change?: string;
  before?: string;
  after?: string;
  diff?: string;
}

export type SessionState = 'none' | 'protected' | 'retained' | 'clearing' | 'failed' | 'cleared';

export interface ExecutionSession {
  state: SessionState;
  canClear: boolean;
  expiresAt: number | null;
  reason: string;
}

export interface ExecutionSnapshot {
  round: number;
  version: number;
  policy?: ExecutionPolicy | null;
  policyDigest?: string;
  policyVersion: number;
  waitReason: WaitReason | '' | null;
  pending: ExecutionPending[];
  artifacts: ExecutionArtifact[];
  receipts: ExecutionReceipt[];
  session: ExecutionSession | null;
  budget: ExecutionBudget;
  lastSeq: number;
  minAfter: number;
  baseline?: unknown;
  /** 当前资料范围（T511）；旧任务可缺省。 */
  context?: ContextPreview | null;
  /** 跨轮的资料工具回执（T511）；旧任务可缺省。 */
  contextReceipts?: ContextReceipt[];
}

export interface ExecutionDecision {
  round: number;
  version: number;
  requestId: string;
  action: string;
  expectedDigest?: string;
  answer?: string;
  resolution?: string;
  remainingGoal?: string;
  acceptedActiveMs?: number;
}

export interface ExecutionRestrictInput {
  round: number;
  version: number;
  requestId: string;
  execution: ExecutionPolicyInput;
  /** 资料授权收紧到当前授权内的子集（省略保持原附件选择）；T511。 */
  attachmentIds?: number[];
}

export interface ExecutionSessionClearInput {
  round: number;
  version: number;
  requestId: string;
  confirm: boolean;
}

export interface ExecutionEventItem {
  seq: number;
  round: number;
  runId: string | null;
  at: number;
  kind: string;
  summary: string;
}

export interface ExecutionEventPage {
  items: ExecutionEventItem[];
  nextAfter: number;
  hasMore: boolean;
}

/** T511 资料授权预览：选中的附件与知识库范围（contracts/t511.md 第 2.4 节）。 */
export interface ContextPreviewAttachment {
  id: number;
  name: string;
  size: number;
  version: string;
}

/** 脱敏的嵌入或重排服务标识：只有 scheme://host[:port] 与模型名，不含凭据与路径。 */
export interface ContextService {
  origin: string;
  model: string;
}

export interface ContextPreviewKnowledge {
  enabled: boolean;
  scopes: string[];
  embedding: ContextService | null;
  rerank: ContextService | null;
}

export interface ContextPreview {
  attachments: ContextPreviewAttachment[];
  knowledge: ContextPreviewKnowledge;
}

/** 资料回执里一项来源的当前可用性（t511 第 4.1 节）。 */
export type ContextAvailability = 'available' | 'changed' | 'missing' | 'revoked' | 'unknown';

/** 资料回执的一项来源：附件来源用 id/name/offset/bytes，检索来源用 scope/docId/title/sources。 */
export interface ContextSource {
  id?: number;
  name?: string;
  offset?: number;
  bytes?: number;
  scope?: string;
  docId?: number;
  title?: string;
  sources?: string[];
  parentId?: number;
  chunkId?: number;
  version?: string;
  availability?: ContextAvailability | string;
}

/** 详情 execution.contextReceipts[] 的一条（跨轮按动作登记顺序）。 */
export interface ContextReceipt {
  round: number;
  runId: string;
  tool: string;
  status: string;
  resultCode: string;
  summary: string;
  sources: ContextSource[];
  mode?: string;
  reranked?: boolean;
  degraded?: boolean;
  reason?: string;
  truncated?: boolean;
}

export interface PreviewDebugCheck {
  id: string;
  name: string;
  program: string;
  programDigest?: string;
  args: string[];
  timeoutSec: number;
  report?: string;
  definitionDigest?: string;
  protected: string[];
  mutable: string[];
}

export interface PreviewResult {
  agentId: number;
  source: 'api' | 'draft';
  execution: ExecutionPolicy | null;
  acceptance?: AcceptancePlan | null;
  budget: ExecutionBudgetVec;
  policyDigest: string;
  warnings: string[];
  debugChecks: PreviewDebugCheck[];
  dependsOn?: number[];
  /** 资料授权范围（T511）：没有资料授权时是空范围；旧响应可缺省。 */
  context?: ContextPreview | null;
}

export interface PreviewDraftInput {
  projectId: number;
  draftId: number;
  requireAcceptance?: boolean;
  acceptance?: AcceptancePlan;
}

export interface Task {
  blockedBy?: number[];
  acceptance?: TaskAcceptance;

  id: number;
  title: string;
  cwd: string;
  priority: TaskPriority;
  /** 由服务端现算：低优先级排队超过 lowMaxWaitMs（不含让路时间）时提升为 medium。 */
  effectivePriority: TaskPriority;
  agentId: number | null;
  agent: TaskAgentRef | null;
  specPath: string | null;
  noSpec: boolean;
  /** 执行期间发现规格文档被修改的时刻。 */
  specModifiedAt: number | null;
  state: TaskState;
  sessionId: string | null;
  queuedAt: number;
  stateSince: number;
  nextRetryAt: number | null;
  waitQuotaMs: number;
  yieldMs: number;
  yieldingTo: number | null;
  autoRetryCount: number;
  manualRetryCount: number;
  failureReason: string | null;
  inputTokens: number;
  outputTokens: number;
  createdAt: number;
  /** 仅在 state === 'running' 时非空。 */
  currentRun: TaskRunRef | null;
  /** 所属项目编号（v0.3）。 */
  projectId?: number | null;
  /** 所属项目名称（v0.3，服务端 join 填充）。 */
  projectName?: string;
  /** 所属规范会话编号（v0.3）。 */
  specSessionId?: number | null;
  /** 任务种类（v0.3）。 */
  taskKind?: TaskKind;
  /** 是否等待人工处理（受管任务已暂停且有等待连接；T510 契约第 3 节）。 */
  needsAction?: boolean;
  /** 等待细因；没有等待时为空或省略。 */
  waitReason?: WaitReason | '' | null;
}

/** 单次执行记录（contracts/dashboard-api.md 1.4 节）。 */
export interface TaskRun {
  runId: string;
  seq: number;
  isAutoRetry: boolean;
  resumed: boolean;
  startedAt: number;
  finishedAt: number | null;
  endReason: TaskRunEndReason | '' | null;
  exitCode: number | null;
  quotaKind: TaskQuotaKind | '' | null;
  inputTokens: number | null;
  outputTokens: number | null;
  /** 受管运行的执行轮次、代次与尝试；旧 agent 的运行省略。 */
  executionRound?: number;
  generation?: number;
  attempt?: number;
}

/** 任务状态变更历史（contracts/dashboard-api.md 1.4 节）。 */
export interface TaskEvent {
  id: number;
  taskId: number;
  at: number;
  fromState: TaskState;
  toState: TaskState;
  reason: string;
  source: TaskEventSource | string;
}

/** 任务详情（GET /api/tasks/{id}）。 */
export interface TaskDetail extends Task {
  acceptanceHistory?: (AcceptanceEvidence & { at: number })[];
  userPrompt: string;
  fullPrompt: string;
  runs: TaskRun[];
  events: TaskEvent[];
  outputTail: string;
  /** 受管任务的执行快照；旧任务为 null 或省略（T510 契约第 3 节）。 */
  execution?: ExecutionSnapshot | null;
}

/** 提交任务（POST /api/tasks）。 */
export interface TaskSubmitInput {
  acceptance?: AcceptancePlan;
  cwd: string;
  prompt: string;
  priority?: TaskPriority;
  agentId?: number | null;
  specPath?: string;
  noSpec?: boolean;
  title?: string;
  projectId?: number | null;
  attachmentIds?: number[];
  /** 受管任务的执行策略与预览拿到的摘要（T510 契约第 2 节）。 */
  execution?: ExecutionPolicyInput;
  policyDigest?: string;
  requireAcceptance?: boolean;
}

/** 任务列表筛选（GET /api/tasks）。 */
export interface TaskListQuery {
  acceptance?: AcceptanceFilter;
  state?: TaskState | TaskState[];
  priority?: TaskPriority | TaskPriority[];
  agentId?: number | number[];
  projectId?: number;
  cwd?: string;
  q?: string;
  includeFinished?: boolean;
  /** 只看待我处理的任务；waitReason 可重复，多个原因取并集（T510 契约第 3 节）。 */
  needsAction?: boolean;
  waitReason?: WaitReason | WaitReason[];
  page?: number;
  pageSize?: number;
}

export interface TaskPromptView {
  id: number;
  fullPrompt: string;
}

/** agent_unavailable（422）时 error 里附带的可用 agent。 */
export interface TaskErrorAgentRef {
  id: number;
  name: string;
  kind: string;
}

// ---------------------------------------------------------------------------
// 项目工作区、Spec Kit 闭环、记忆、RAG 与系统配置（v0.3）
// ---------------------------------------------------------------------------

export type SpecStatus = 'generating' | 'reviewing' | 'revising' | 'confirmed' | 'failed';
export type DraftStatus = 'draft' | 'dispatched';

export interface SpecFileFound {
  dir: string;
  specPath: string;
  hasPlan: boolean;
  hasTasks: boolean;
}

export interface ProjectInspectResult {
  exists: boolean;
  isDir: boolean;
  normalizedCwd: string;
  hasAgentsMd: boolean;
  agentsMdPath: string;
  hasSpecify: boolean;
  specs: SpecFileFound[];
}

export interface ProjectInspectSummary {
  exists: boolean;
  hasAgentsMd: boolean;
  agentsMdPath: string;
  hasSpecify: boolean;
  specCount: number;
}

export interface Project {
  id: number;
  uuid: string;
  name: string;
  cwd: string;
  description: string;
  defaultAgentId: number | null;
  defaultPriority: TaskPriority;
  maxConcurrent: number;
  defaultPrompt: string;
  createdAt: number;
  updatedAt: number;
  runningTasks: number;
  activeTasks: number;
  totalTasks: number;
  draftCount: number;
  memoryCount: number;
  ragCount: number;
  tmpBytes: number;
  inspect: ProjectInspectSummary;
}

export interface ProjectSpec {
  id: number;
  projectId: number;
  title: string;
  requirement: string;
  specDir: string;
  specPath: string;
  status: SpecStatus;
  sessionId: string | null;
  genTaskId: number | null;
  confirmedAt: number | null;
  failureReason: string | null;
  createdAt: number;
  updatedAt: number;
}

export interface ProjectDetail extends Project {
  inspectFull: ProjectInspectResult;
  specs: ProjectSpec[];
}

export interface ProjectInput {
  name: string;
  cwd: string;
  description?: string;
  defaultAgentId?: number | null;
  defaultPriority?: TaskPriority;
  maxConcurrent?: number;
  defaultPrompt?: string;
}

export interface ProjectPatchInput {
  name?: string;
  cwd?: string;
  description?: string;
  defaultAgentId?: number | null;
  defaultPriority?: TaskPriority;
  maxConcurrent?: number;
  defaultPrompt?: string;
}

export interface SpecFileContent {
  name: string;
  path: string;
  exists: boolean;
  content: string;
}

export interface ProjectSpecDetail extends ProjectSpec {
  files: SpecFileContent[];
  genTask: Task | null;
}

export interface CreateSpecInput {
  mode: 'generate' | 'import';
  title?: string;
  requirement?: string;
  agentId?: number | null;
  specPath?: string;
}

export interface ReviseSpecInput {
  feedback: string;
  agentId?: number | null;
}

export interface TaskDraft {
  acceptance?: AcceptancePlan | null;
  dependsOn?: number[];
  id: number;
  projectId: number;
  specSessionId: number | null;
  sortOrder: number;
  title: string;
  userPrompt: string;
  priority: TaskPriority;
  agentId: number | null;
  specPath: string | null;
  noSpec: boolean;
  status: DraftStatus;
  taskId: number | null;
  /** 受管任务的执行策略覆盖；null 表示不覆盖（T510 契约第 2 节）。 */
  execution?: ExecutionPolicy | null;
  /** 草稿显式选择的资料附件编号（T511）；null 表示尚未显式选择（旧草稿）。 */
  attachmentIds?: number[] | null;
  /** 锁版规范的确认版本（生成或修订任务号）；普通草稿为空。 */
  specGenTaskId?: number | null;
  createdAt: number;
  updatedAt: number;
}

export interface CreateDraftInput {
  acceptance?: AcceptancePlan | null;
  dependsOn?: number[];
  title: string;
  prompt?: string;
  userPrompt?: string;
  priority?: TaskPriority;
  agentId?: number | null;
  specSessionId?: number | null;
  specPath?: string | null;
  noSpec?: boolean;
  execution?: ExecutionPolicyInput | null;
  /** 资料附件选择（T511）：正整数数组；缺省表示尚未显式选择。 */
  attachmentIds?: number[] | null;
}

export interface PatchDraftInput {
  acceptance?: AcceptancePlan | null;
  dependsOn?: number[];
  title?: string;
  prompt?: string;
  userPrompt?: string;
  priority?: TaskPriority;
  agentId?: number | null;
  execution?: ExecutionPolicyInput | null;
  /** 资料附件选择（T511）：省略保留原选择，[] 清空，null 回到未显式选择。 */
  attachmentIds?: number[] | null;
}

export interface TaskAttachment {
  id: number;
  projectId: number | null;
  draftId: number | null;
  taskId: number | null;
  fileName: string;
  mimeType: string;
  sizeBytes: number;
  createdAt: number;
  existsOnDisk: boolean;
  absPath: string;
  /** 作为受管资料附件可选的当前状态（T511）：文件存在、普通文本、不含禁止外发内容、不超过 4 MiB。 */
  available: boolean;
  /** 不可用原因（available 为 false 时有值）。 */
  unavailableReason?: string;
}

export interface MemoryFileInfo {
  name: string;
  sizeBytes: number;
  updatedAt: number;
}

export interface ProjectMemoryView {
  memoryDir: string;
  content: string;
  files: MemoryFileInfo[];
}

export interface RAGDocument {
  id: number;
  projectId: number | null;
  title: string;
  fileName: string;
  sizeBytes: number;
  createdAt: number;
  updatedAt: number;
  scope: 'global' | 'project';
  projectName: string;
  preview: string;
  /** 索引状态：pending（待索引）/ indexed（已索引）/ failed（失败）/ skipped（未配置嵌入模型）。 */
  indexStatus?: 'pending' | 'indexed' | 'failed' | 'skipped';
  /** 索引失败原因（indexStatus=failed 时有值）。 */
  indexError?: string;
  /** 文档被切分出的子块数量。 */
  chunkCount?: number;
}

export interface RAGDocumentDetail extends RAGDocument {
  content: string;
}

export interface CreateRAGInput {
  projectId?: number | null;
  title: string;
  fileName?: string;
  content: string;
}

export interface RAGSearchHit {
  doc: RAGDocument;
  snippet: string;
  rank: number;
  projectName: string;
}

/** 知识库检索命中的子块（真正参与向量比对与重排的小块）。 */
export interface RAGSearchChunk {
  content: string;
  startRune: number;
  endRune: number;
}

/** 子块所属的父块（约 2000 字的完整原文，返回给调用方保证上下文完整）。 */
export interface RAGSearchParent {
  content: string;
  seq: number;
  startRune: number;
  endRune: number;
}

export interface RAGSearchResult {
  docId: number;
  title: string;
  fileName: string;
  projectId: number | null;
  projectName: string;
  scope: 'global' | 'project';
  /** 融合后的分数，0 到 1。 */
  score: number;
  /** 命中来源：semantic（语义）/ keyword（关键词）。 */
  sources: ('semantic' | 'keyword')[];
  chunk?: RAGSearchChunk | null;
  parent?: RAGSearchParent | null;
  snippet?: string;
}

/** GET /api/rag/search 的响应：同时兼容 v0.3 的 items 与语义检索的 results。 */
export interface RAGSearchResponse {
  query: string;
  /** keyword（未配置嵌入或已降级）| hybrid | hybrid+rerank。 */
  mode: 'keyword' | 'hybrid' | 'hybrid+rerank';
  /** 为 false 且 rerankConfigured 为 true 时，表示本次重排失败、已回退。 */
  reranked: boolean;
  rerankConfigured: boolean;
  results: RAGSearchResult[];
  items: RAGSearchHit[];
}

/** 嵌入 / 重排模型类型。 */
export type RAGModelKind = 'embedding' | 'rerank';

/** 模型配置的只读视图（后端绝不返回明文 API Key）。 */
export interface RAGModelConfigView {
  baseUrl: string;
  model: string;
  keySet: boolean;
  /** 掩码后的 Key 提示，如「…abcd」。 */
  keyHint: string;
  configured: boolean;
}

/** PUT /api/rag/models/{kind} 的请求体。apiKey 省略或为空表示保持原值。 */
export interface RAGModelConfigInput {
  baseUrl?: string;
  model?: string;
  apiKey?: string;
  /** 为 true 时清除该类型模型的配置。 */
  clear?: boolean;
}

/** PUT /api/rag/models/{kind} 的响应。 */
export interface RAGModelSaveResult {
  baseUrl: string;
  model: string;
  keySet: boolean;
  keyHint: string;
  configured: boolean;
  /** 为 true 表示更换了嵌入模型，已有向量已全部作废，需要重新索引。 */
  vectorsInvalidated: boolean;
}

/** POST /api/rag/models/{kind}/test 的响应。 */
export interface RAGModelTestResult {
  ok: boolean;
  /** 嵌入模型返回的向量维度（ok=true 时有值）。 */
  dim?: number;
  latencyMs?: number;
  /** 失败原因分类：auth（鉴权）/ not_found（模型不存在）/ network（网络）/ bad_response。 */
  reason?: 'auth' | 'not_found' | 'network' | 'bad_response' | string;
  message?: string;
}

/** GET /api/rag/index-state 的响应。 */
export interface RAGIndexState {
  /** unconfigured（未配置）/ ready / stale（待重建）/ building（构建中）。 */
  state: 'unconfigured' | 'ready' | 'stale' | 'building';
  model: string;
  dim: number;
  documents: number;
  indexed: number;
  failed: number;
  pending: number;
  chunks: number;
  vectorFile: { bytes: number; ok: boolean };
}

/** POST /api/rag/reindex 的响应。 */
export interface RAGReindexResult {
  indexed: number;
  failed: number;
  errors: { docId: number; message: string }[];
}

export interface StorageDirView {
  key: string;
  label: string;
  path: string;
  hidden: boolean;
  sizeBytes: number;
  fileCount: number;
}

export interface ProjectTmpView {
  projectId: number | null;
  uuid: string;
  name: string;
  sizeBytes: number;
  fileCount: number;
  activeRuns: number;
}

export interface UnassignedTmpView {
  sizeBytes: number;
  fileCount: number;
  activeRuns: number;
}

export interface SystemStorageView {
  tgwDir: string;
  tmpDir: string;
  exeDir: string;
  tgwHidden: boolean;
  tmpHidden: boolean;
  dirs: StorageDirView[];
  projects: ProjectTmpView[];
  unassignedTmp: UnassignedTmpView;
  totalTgwBytes: number;
  totalTmpBytes: number;
  migratedFrom: string;
  dataDirOverridden: boolean;
  pendingTgwDir: string;
  restartRequired: boolean;
  restartReasons: string[];
}

export interface PutStorageInput {
  tgwDir?: string;
  tmpDir?: string;
}

export interface CleanCacheInput {
  projectId?: number;
  all?: boolean;
  unassigned?: boolean;
}

export interface CleanCacheResult {
  freedBytes: number;
  deletedFiles: number;
  skippedActive: number;
  /** 受保护的附件文件数（仍被资料授权或任务使用，T511）；不重复计入 skippedActive。 */
  skippedAttachments: number;
}

export interface CacheRow {
  upstreamId: number;
  upstreamName: string;
  upstreamModel: string;
  requests: number;
  covered: number;
  hits: number;
  coveredInput: number;
  read: number;
  written: number;
  writesReported: number;
  bound: number;
  reused: number;
  changed: number;
}

// 任务工作台（v0.5，008）：GET /api/workbench 的运行状态、启用开关与专属 Key（contracts/workbench-api.md 第 2 节）。
export type WorkbenchState = 'stopped' | 'starting' | 'ready' | 'error';

export interface WorkbenchComponents {
  ok: boolean;
  version?: string;
  missing: string[];
  code?: string;
  message?: string;
}

export interface WorkbenchKeyRef {
  id: number;
  /** 专属 Key 的掩码，明文只在运行时环境里。 */
  mask: string;
}

export interface WorkbenchGroupRef {
  id: number;
  name: string;
}

export interface WorkbenchStatus {
  state: WorkbenchState;
  /** 没有就绪时的原因码与说明，例如 workbench_disabled、not_ready、component_missing。 */
  code?: string;
  message?: string;
  components: WorkbenchComponents;
  /** 是否已启用（T712 补上）。 */
  enabled?: boolean;
  /** 工作台专属对外 Key（T712 补上，未启用或旧接口省略）。 */
  key?: WorkbenchKeyRef | null;
  /** 当前授权的主 Token 组（T712 补上）。 */
  group?: WorkbenchGroupRef | null;
}

/** GET /api/workbench/models 的响应（008 contracts/workbench-api.md 第 2 节）：工作台可用组及其对外模型名。 */
export interface WorkbenchModelGroup {
  id: number | string;
  name: string;
  models: string[];
}

export interface WorkbenchModels {
  groups: WorkbenchModelGroup[];
}

/** POST /api/workbench/enable、disable 的响应。 */
export interface WorkbenchToggleResult {
  enabled: boolean;
}

/** 工作台任务的交付结果（GET /api/workbench/tasks 的 result 字段，008 T756）。 */
export interface WorkbenchTaskResult {
  status?: string;
  summary?: string;
  error?: string;
  confirmed?: boolean;
}

/**
 * 工作台任务视图（GET /api/workbench/tasks 的单项；008 contracts/workbench-api.md 第 2 节）。
 * 任务由侧车保存，看板只读取用于项目页汇总与列表。
 */
export interface WorkbenchTask {
  taskId: string;
  planId?: string | null;
  kind?: string;
  trigger?: string;
  state: string;
  blockedReason?: string | null;
  priority?: string;
  projectId?: string | null;
  workdir?: string;
  instruction?: string;
  title?: string;
  queuedAt?: number;
  since?: number;
  startedAt?: number | null;
  finishedAt?: number | null;
  round?: number;
  attempt?: number;
  sessionId?: string;
  needsAction?: boolean;
  result?: WorkbenchTaskResult | null;
  error?: string | null;
  version?: number;
  createdAt?: number;
  updatedAt?: number;
}

/** GET /api/workbench/tasks 的响应（按项目/状态/待办筛选后的分页列表）。 */
export interface WorkbenchTaskList {
  tasks: WorkbenchTask[];
  nextCursor?: string | null;
  hasMore?: boolean;
}
