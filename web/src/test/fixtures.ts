// 测试用的样例数据：每个工厂函数返回一份完整的对象，测试只覆盖自己关心的字段。

import { DEFAULT_SCHEDULE_SETTINGS } from '../api/tasks';
import type {
  AgentFound,
  AgentProfile,
  AgentTier,
  Call,
  EventItem,
  ExecutionPolicy,
  ExecutionSnapshot,
  IssuedKey,
  ModelRuntime,
  Overview,
  Project,
  ProjectDetail,
  ProjectMemoryView,
  ProjectSpec,
  ProjectSpecDetail,
  RAGDocument,
  RAGDocumentDetail,
  RAGIndexState,
  RAGModelConfigView,
  ScheduleSettings,
  SettingsView,
  SystemStorageView,
  Task,
  TaskAttachment,
  TaskDetail,
  TaskDraft,
  TaskEvent,
  TaskRun,
  Threshold,
  TokenGroup,
  Upstream,
  WorkbenchTask,
} from '../api/types';

/** 2026-12-05 10:00:00 UTC。 */
export const T0 = Date.UTC(2026, 11, 5, 10, 0, 0);

const HOUR = 3_600_000;
const DAY = 86_400_000;

export function runtime(overrides: Partial<Upstream['runtime']> = {}): Upstream['runtime'] {
  return {
    effectiveState: 'serving',
    reason: '',
    since: null,
    recoverAt: null,
    backoffUntil: null,
    consecutiveFailures: 0,
    consecutiveEjections: 0,
    inRecovery: false,
    needsManual: false,
    lastRequestAt: null,
    lastRequestOk: null,
    lastRequestOutcome: null,
    lastErrorHint: '',
    models: [],
    ...overrides,
  };
}

export function modelRuntime(overrides: Partial<ModelRuntime> = {}): ModelRuntime {
  return {
    model: 'glm-4.6',
    effectiveState: 'serving',
    reason: '',
    since: null,
    recoverAt: null,
    nextTrialAt: null,
    backoffUntil: null,
    consecutiveFailures: 0,
    consecutiveEjections: 0,
    inRecovery: false,
    needsManual: false,
    lastErrorHint: '',
    ...overrides,
  };
}

export function upstream(overrides: Partial<Upstream> = {}): Upstream {
  return {
    id: 1,
    name: '智谱主号',
    baseUrl: 'https://open.bigmodel.cn/api/coding/paas/v4',
    protocol: 'openai',
    credentialHint: 'sk-…7f3a',
    isSubscription: false,
    models: ['glm-4.6'],
    connectTimeoutMs: null,
    responseTimeoutMs: null,
    note: '',
    quotaRules: [],
    runtime: runtime(),
    groups: [],
    thresholds: [],
    createdAt: T0,
    updatedAt: T0,
    ...overrides,
  };
}

export function threshold(overrides: Partial<Threshold> = {}): Threshold {
  return {
    id: 1,
    ownerType: 'upstream',
    ownerId: 1,
    ownerName: '智谱主号',
    name: '每 5 小时 100 次',
    unit: 'requests',
    windowKind: 'fixed',
    windowSizeMs: 5 * HOUR,
    timezone: null,
    limitCount: 100,
    mode: 'enforce',
    usage: {
      used: 40,
      remaining: 60,
      windowStart: T0,
      windowEnd: T0 + 5 * HOUR,
      resetAt: T0 + 5 * HOUR,
      enforcedSince: null,
      lastTriggeredAt: null,
    },
    createdAt: T0,
    updatedAt: T0,
    ...overrides,
  };
}

export function group(overrides: Partial<TokenGroup> = {}): TokenGroup {
  return {
    id: 7,
    modelName: 'coding-standard',
    note: '',
    members: [
      {
        upstreamId: 1,
        upstreamName: '智谱主号',
        upstreamModel: 'glm-4.6',
        weight: 1,
        effectiveState: 'serving',
        reason: '',
      },
    ],
    keyCount: 1,
    createdAt: T0,
    updatedAt: T0,
    ...overrides,
  };
}

export function issuedKey(overrides: Partial<IssuedKey> = {}): IssuedKey {
  return {
    id: 3,
    name: '我的 Claude Code',
    keyHint: 'sk-tgw-…c21e',
    status: 'active',
    expiresAt: null,
    groups: [{ id: 7, modelName: 'coding-standard' }],
    thresholds: [],
    lastUsedAt: null,
    createdAt: T0,
    endpoints: {
      openai: { baseUrl: 'http://127.0.0.1:8787/v1' },
      anthropic: { baseUrl: 'http://127.0.0.1:8787' },
    },
    ...overrides,
  };
}

export function call(overrides: Partial<Call> = {}): Call {
  return {
    requestId: 'req_01HZX8K3V7',
    startedAt: T0,
    finishedAt: T0 + 1_500,
    keyId: 3,
    keyName: '我的 Claude Code',
    modelName: 'coding-standard',
    inboundProtocol: 'openai',
    converted: true,
    switched: true,
    outcome: 'success',
    httpStatus: 200,
    errorCode: '',
    errorHint: '',
    attemptCount: 2,
    inputTokens: 10,
    outputTokens: 20,
    isProbe: false,
    attempts: [
      {
        seq: 1,
        upstreamId: 1,
        upstreamName: '智谱主号',
        upstreamModel: 'glm-5.4',
        startedAt: T0,
        finishedAt: T0 + 500,
        firstByteMs: null,
        outcome: 'failure',
        httpStatus: 500,
        inputTokens: null,
        outputTokens: null,
        errorHint: '上游返回 500',
      },
      {
        seq: 2,
        upstreamId: 2,
        upstreamName: 'MiniMax 备用',
        upstreamModel: 'MiniMax-M4',
        startedAt: T0 + 500,
        finishedAt: T0 + 1_500,
        firstByteMs: 100,
        outcome: 'success',
        httpStatus: 200,
        inputTokens: 10,
        outputTokens: 20,
        errorHint: '',
      },
    ],
    charges: [{ thresholdId: 1, thresholdName: '每 5 小时 100 次', chargedAt: T0, refundedAt: null }],
    ...overrides,
  };
}

export function event(overrides: Partial<EventItem> = {}): EventItem {
  return {
    id: 1,
    at: T0,
    type: 'upstream_ejected',
    objectType: 'upstream',
    objectId: 1,
    objectName: '智谱主号',
    reason: 'quota_exhausted',
    source: 'auto',
    detail: '',
    ...overrides,
  };
}

export function overview(overrides: Partial<Overview> = {}): Overview {
  return {
    range: { from: T0 - DAY, to: T0 },
    totals: {
      requests: 0,
      success: 0,
      failed: 0,
      unavailable: 0,
      rejectedAuth: 0,
      rejectedThreshold: 0,
      cancelled: 0,
      switched: 0,
      inputTokens: 0,
      outputTokens: 0,
    },
    upstreams: { serving: 0, partial: 0, ejected: 0, pinnedOff: 0, needsManual: 0 },
    models: [],
    upstreamStats: [],
    needsManual: [],
    ...overrides,
  };
}

export function scheduleSettings(overrides: Partial<ScheduleSettings> = {}): ScheduleSettings {
  return {
    ...DEFAULT_SCHEDULE_SETTINGS,
    scanPaths: ['C:\\Users\\me\\AppData\\Roaming\\npm'],
    ...overrides,
  };
}

export function settings(overrides: Partial<SettingsView> = {}): SettingsView {
  return {
    listen: { address: '127.0.0.1', port: 8787 },
    health: {
      failureThreshold: 3,
      cooldownBaseMs: 45_000,
      cooldownMaxMs: 600_000,
      cooldownJitterMs: 5_000,
      backoffDefaultMs: 60_000,
      backoffStreakToEject: 5,
      maxAttemptsPerCall: 3,
      timeBudgetMs: 180_000,
      connectTimeoutMs: 10_000,
      streamFirstByteTimeoutMs: 60_000,
      streamIdleTimeoutMs: 300_000,
      nonStreamTotalTimeoutMs: 300_000,
      recoverySuccessesRequired: 5,
      recoverySharePercent: 20,
    },
    probe: { enabled: false, intervalMs: 300_000 },
    timezone: 'Asia/Shanghai',
    logRetentionDays: 30,
    schedule: scheduleSettings(),
    restartRequired: false,
    effective: { address: '127.0.0.1', port: 8787 },
    listenOverridden: false,
    ...overrides,
  };
}

// ---------------------------------------------------------------------------
// agent（v0.2）
// ---------------------------------------------------------------------------

export function agentTier(overrides: Partial<AgentTier> = {}): AgentTier {
  return {
    groupId: 7,
    groupLabel: 'coding-standard',
    modelName: 'coding-standard',
    usage: { requests: 120, inputTokens: 4521, outputTokens: 987 },
    ...overrides,
  };
}

/** 一个已启用的 Claude Code（主配置用 coding-standard，没有子 agent 配置）。 */
export function agent(overrides: Partial<AgentProfile> = {}): AgentProfile {
  return {
    id: 1,
    kind: 'claude-code',
    name: 'claude-code',
    supportsSubagent: true,
    exePath: 'C:\\Users\\me\\AppData\\Roaming\\npm\\claude.cmd',
    version: '2.1.325',
    enabled: true,
    unattendedAck: true,
    cmdTemplate: '',
    maxRunMs: null,
    maxConcurrent: null,
    baseUrl: 'http://127.0.0.1:8787',
    key: { id: 3, name: 'agent:claude-code', hint: 'sk-tgw-…a1b2', status: 'active' },
    main: agentTier(),
    subagent: null,
    runningCount: 0,
    createdAt: T0,
    updatedAt: T0,
    ...overrides,
  };
}

/** 一个已登记但未启用的 Codex。 */
export function codexAgent(overrides: Partial<AgentProfile> = {}): AgentProfile {
  return agent({
    id: 2,
    kind: 'codex',
    name: 'codex',
    supportsSubagent: false,
    exePath: 'C:\\Users\\me\\AppData\\Roaming\\npm\\codex.cmd',
    version: '0.166.0',
    enabled: false,
    unattendedAck: false,
    key: null,
    main: null,
    ...overrides,
  });
}

export function agentFound(overrides: Partial<AgentFound> = {}): AgentFound {
  return {
    kind: 'claude-code',
    name: 'claude-code',
    exePath: 'C:\\Users\\me\\AppData\\Roaming\\npm\\claude.cmd',
    version: '2.1.325',
    ...overrides,
  };
}

/** 一个已启用（或按 overrides 调整）的受管引擎 OpenWorker。 */
export function managedAgent(overrides: Partial<AgentProfile> = {}): AgentProfile {
  return agent({
    id: 3,
    kind: 'openworker',
    name: 'OpenWorker',
    supportsSubagent: false,
    exePath: '',
    version: '0.4.0',
    cmdTemplate: '',
    managed: {
      version: '0.4.0',
      protocol: 1,
      selfTest: 'ok',
      reason: '',
      // P1 包（无 context_tools）：受管资料选择不可用；完整包用 contextManagedAgent。
      capabilities: ['tools', 'patch', 'debug'],
    },
    ...overrides,
  });
}

/** 完整发行包的受管引擎（声明资料能力 context_tools，T511）。 */
export function contextManagedAgent(overrides: Partial<AgentProfile> = {}): AgentProfile {
  const base = managedAgent(overrides);
  return {
    ...base,
    managed: {
      ...(base.managed ?? { version: '0.4.0', protocol: 1, selfTest: 'ok', reason: '', capabilities: [] }),
      capabilities: ['application_callbacks', 'application_tools', 'context_tools'],
    },
  };
}

// ---------------------------------------------------------------------------
// 任务（v0.2）
// ---------------------------------------------------------------------------

export function task(overrides: Partial<Task> = {}): Task {
  return {
    id: 1,
    title: '实现规格里的 FR-101',
    cwd: 'D:\\code\\demo',
    priority: 'medium',
    effectivePriority: overrides.effectivePriority ?? overrides.priority ?? 'medium',
    agentId: 1,
    agent: { id: 1, name: 'claude-code' },
    specPath: 'D:\\code\\demo\\specs\\001-demo\\spec.md',
    noSpec: false,
    specModifiedAt: null,
    state: 'queued',
    sessionId: null,
    queuedAt: T0,
    stateSince: T0,
    nextRetryAt: null,
    waitQuotaMs: 0,
    yieldMs: 0,
    yieldingTo: null,
    autoRetryCount: 0,
    manualRetryCount: 0,
    failureReason: null,
    inputTokens: 0,
    outputTokens: 0,
    createdAt: T0,
    currentRun: null,
    ...overrides,
  };
}

export function taskRun(overrides: Partial<TaskRun> = {}): TaskRun {
  return {
    runId: 'run_01HZX8K3V7',
    seq: 1,
    isAutoRetry: false,
    resumed: false,
    startedAt: T0,
    finishedAt: T0 + 120_000,
    endReason: 'success',
    exitCode: 0,
    quotaKind: '',
    inputTokens: 1200,
    outputTokens: 340,
    ...overrides,
  };
}

export function taskEvent(overrides: Partial<TaskEvent> = {}): TaskEvent {
  return {
    id: 1,
    taskId: 1,
    at: T0,
    fromState: 'queued',
    toState: 'running',
    reason: '调度器开始执行',
    source: 'auto',
    ...overrides,
  };
}

export function taskDetail(overrides: Partial<TaskDetail> = {}): TaskDetail {
  const base = task(overrides);
  return {
    ...base,
    userPrompt: '实现规格里的 FR-101 到 FR-103',
    fullPrompt: '【无人值守说明】\n...\n\n## 任务\n\n实现规格里的 FR-101 到 FR-103',
    runs: [taskRun()],
    events: [taskEvent()],
    outputTail: 'hello from agent\ndone',
    ...overrides,
  };
}

export function executionPolicy(overrides: Partial<ExecutionPolicy> = {}): ExecutionPolicy {
  return {
    readRoots: ['.'],
    writeRoots: ['.'],
    createRoots: [],
    modifyRoots: [],
    requiredFiles: [],
    debugCheckIds: [],
    ...overrides,
  };
}

export function executionSnapshot(overrides: Partial<ExecutionSnapshot> = {}): ExecutionSnapshot {
  return {
    round: 1,
    version: 2,
    policy: executionPolicy(),
    policyDigest: 'sha256:policy-demo',
    policyVersion: 1,
    waitReason: '',
    pending: [],
    artifacts: [],
    receipts: [],
    session: { state: 'none', canClear: false, expiresAt: null, reason: '' },
    budget: {
      limit: { model: 32, tool: 64, debug: 3 },
      used: { model: 5, tool: 9, debug: 0 },
      remaining: { model: 27, tool: 55, debug: 3 },
      attempt: 1,
      activeMs: 12_000,
      maxRunMs: null,
    },
    lastSeq: 42,
    minAfter: 40,
    ...overrides,
  };
}

// ---------------------------------------------------------------------------
// 项目工作区、Spec Kit 与系统配置（v0.3）
// ---------------------------------------------------------------------------

export function project(overrides: Partial<Project> = {}): Project {
  return {
    id: 1,
    uuid: '11111111-2222-4333-8444-555555555555',
    name: '订单中心',
    cwd: 'D:\\code\\order-hub',
    description: '核心订单服务',
    defaultAgentId: 1,
    defaultPriority: 'medium',
    maxConcurrent: 1,
    defaultPrompt: '提交前务必运行单测',
    createdAt: T0,
    updatedAt: T0,
    runningTasks: 0,
    activeTasks: 0,
    totalTasks: 2,
    draftCount: 1,
    memoryCount: 2,
    ragCount: 1,
    tmpBytes: 2048,
    inspect: {
      exists: true,
      hasAgentsMd: true,
      agentsMdPath: 'D:\\code\\order-hub\\AGENTS.md',
      hasSpecify: true,
      specCount: 1,
    },
    ...overrides,
  };
}

export function projectSpec(overrides: Partial<ProjectSpec> = {}): ProjectSpec {
  return {
    id: 10,
    projectId: 1,
    title: '退款状态机',
    requirement: '支持退款申请与异步对账',
    specDir: 'specs/001-refund',
    specPath: 'D:\\code\\order-hub\\specs\\001-refund\\spec.md',
    status: 'reviewing',
    sessionId: 'sess-spec-1',
    genTaskId: 5,
    confirmedAt: null,
    failureReason: null,
    createdAt: T0,
    updatedAt: T0,
    ...overrides,
  };
}

export function projectSpecDetail(overrides: Partial<ProjectSpecDetail> = {}): ProjectSpecDetail {
  return {
    ...projectSpec(overrides),
    files: [
      {
        name: 'spec.md',
        path: 'D:\\code\\order-hub\\specs\\001-refund\\spec.md',
        exists: true,
        content: '# 退款状态机规范\n\n- FR-1 幂等退款',
      },
      {
        name: 'plan.md',
        path: 'D:\\code\\order-hub\\specs\\001-refund\\plan.md',
        exists: true,
        content: '# 技术方案\n\n采用状态机表驱动。',
      },
      {
        name: 'tasks.md',
        path: 'D:\\code\\order-hub\\specs\\001-refund\\tasks.md',
        exists: true,
        content: '## Phase 1: 数据模型\n- [ ] T001 建表\n## Phase 2: 接口\n- [ ] T002 实现退款 API',
      },
    ],
    genTask: null,
    ...overrides,
  };
}

export function workbenchTask(overrides: Partial<WorkbenchTask> = {}): WorkbenchTask {
  return {
    taskId: 'ow-task-1',
    planId: null,
    kind: 'manual',
    trigger: 'manual',
    state: 'queued',
    blockedReason: null,
    priority: 'medium',
    projectId: '1',
    workdir: '',
    instruction: '执行任务',
    title: '任务',
    queuedAt: T0,
    since: T0,
    startedAt: null,
    finishedAt: null,
    round: 1,
    attempt: 1,
    sessionId: '__run__ow-task-1',
    needsAction: false,
    result: null,
    error: null,
    version: 1,
    ...overrides,
  };
}

export function projectDetail(overrides: Partial<ProjectDetail> = {}): ProjectDetail {
  const base = project(overrides);
  return {
    ...base,
    inspectFull: {
      exists: true,
      isDir: true,
      normalizedCwd: base.cwd,
      hasAgentsMd: true,
      agentsMdPath: `${base.cwd}\\AGENTS.md`,
      hasSpecify: true,
      specs: [
        {
          dir: '001-refund',
          specPath: `${base.cwd}\\specs\\001-refund\\spec.md`,
          hasPlan: true,
          hasTasks: true,
        },
      ],
    },
    specs: [projectSpec()],
    ...overrides,
  };
}

export function taskDraft(overrides: Partial<TaskDraft> = {}): TaskDraft {
  return {
    id: 101,
    projectId: 1,
    specSessionId: 10,
    sortOrder: 1,
    title: 'Phase 1: 数据模型',
    userPrompt: '完成 T001 建表与迁移',
    priority: 'medium',
    agentId: 1,
    specPath: 'D:\\code\\order-hub\\specs\\001-refund\\spec.md',
    noSpec: false,
    status: 'draft',
    taskId: null,
    createdAt: T0,
    updatedAt: T0,
    ...overrides,
  };
}

export function taskAttachment(overrides: Partial<TaskAttachment> = {}): TaskAttachment {
  return {
    id: 501,
    projectId: 1,
    draftId: 101,
    taskId: null,
    fileName: 'ui-mock.png',
    mimeType: 'image/png',
    sizeBytes: 4096,
    createdAt: T0,
    existsOnDisk: true,
    absPath: 'D:\\tgw\\.tmp\\11111111-2222-4333-8444-555555555555\\attachments\\abcd1234-ui-mock.png',
    available: true,
    ...overrides,
  };
}

export function projectMemory(overrides: Partial<ProjectMemoryView> = {}): ProjectMemoryView {
  return {
    memoryDir: 'D:\\tgw\\.tgw\\memory\\11111111-2222-4333-8444-555555555555',
    content: '# 项目记忆\n- 数据库采用 SQLite WAL',
    files: [{ name: 'task-1.md', sizeBytes: 512, updatedAt: T0 }],
    ...overrides,
  };
}

export function ragDocument(overrides: Partial<RAGDocument> = {}): RAGDocument {
  return {
    id: 301,
    projectId: 1,
    title: '灰度发布手册',
    fileName: 'gray-release.md',
    sizeBytes: 1024,
    createdAt: T0,
    updatedAt: T0,
    scope: 'project',
    projectName: '订单中心',
    preview: '采用 BlueGreen 双活发布，先切 10% 流量验证。',
    ...overrides,
  };
}

export function ragDocumentDetail(overrides: Partial<RAGDocumentDetail> = {}): RAGDocumentDetail {
  return {
    ...ragDocument(overrides),
    content: '# 灰度发布手册\n\n采用 BlueGreen 双活发布，先切 10% 流量验证。',
    ...overrides,
  };
}

export function ragModelConfig(overrides: Partial<RAGModelConfigView> = {}): RAGModelConfigView {
  return {
    baseUrl: '',
    model: '',
    keySet: false,
    keyHint: '',
    configured: false,
    ...overrides,
  };
}

export function ragIndexState(overrides: Partial<RAGIndexState> = {}): RAGIndexState {
  return {
    state: 'unconfigured',
    model: '',
    dim: 0,
    documents: 0,
    indexed: 0,
    failed: 0,
    pending: 0,
    chunks: 0,
    vectorFile: { bytes: 0, ok: true },
    ...overrides,
  };
}

export function systemStorage(overrides: Partial<SystemStorageView> = {}): SystemStorageView {
  return {
    tgwDir: 'D:\\tgw\\.tgw',
    tmpDir: 'D:\\tgw\\.tmp',
    exeDir: 'D:\\tgw',
    tgwHidden: true,
    tmpHidden: true,
    dirs: [
      {
        key: 'db',
        label: '本地数据库与密钥（db）',
        path: 'D:\\tgw\\.tgw\\db',
        hidden: true,
        sizeBytes: 4096,
        fileCount: 2,
      },
      {
        key: 'memory',
        label: '项目会话记忆（memory）',
        path: 'D:\\tgw\\.tgw\\memory',
        hidden: true,
        sizeBytes: 1024,
        fileCount: 3,
      },
      {
        key: 'rag',
        label: '本地知识库（rag）',
        path: 'D:\\tgw\\.tgw\\rag',
        hidden: true,
        sizeBytes: 2048,
        fileCount: 1,
      },
      {
        key: 'logs',
        label: '运行日志（logs）',
        path: 'D:\\tgw\\.tgw\\logs',
        hidden: true,
        sizeBytes: 512,
        fileCount: 1,
      },
      {
        key: 'agents',
        label: 'Agent 隔离配置（agents）',
        path: 'D:\\tgw\\.tgw\\agents',
        hidden: true,
        sizeBytes: 256,
        fileCount: 1,
      },
      {
        key: 'tmp',
        label: '项目临时缓存与附件（.tmp）',
        path: 'D:\\tgw\\.tmp',
        hidden: true,
        sizeBytes: 8192,
        fileCount: 4,
      },
    ],
    projects: [
      {
        projectId: 1,
        uuid: '11111111-2222-4333-8444-555555555555',
        name: '订单中心',
        sizeBytes: 6144,
        fileCount: 3,
        activeRuns: 1,
      },
    ],
    unassignedTmp: { sizeBytes: 2048, fileCount: 1, activeRuns: 0 },
    totalTgwBytes: 7936,
    totalTmpBytes: 8192,
    migratedFrom: '',
    dataDirOverridden: false,
    pendingTgwDir: '',
    restartRequired: false,
    restartReasons: [],
    ...overrides,
  };
}
