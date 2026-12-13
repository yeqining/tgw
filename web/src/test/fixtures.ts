// 测试用的样例数据：每个工厂函数返回一份完整的对象，测试只覆盖自己关心的字段。

import { DEFAULT_SCHEDULE_SETTINGS } from '../api/tasks';
import type {
  AgentFound,
  AgentProfile,
  AgentTier,
  Call,
  EventItem,
  IssuedKey,
  Overview,
  ScheduleSettings,
  SettingsView,
  Task,
  TaskDetail,
  TaskEvent,
  TaskRun,
  Threshold,
  TokenGroup,
  Upstream,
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
        startedAt: T0,
        finishedAt: T0 + 500,
        firstByteMs: null,
        outcome: 'failure',
        httpStatus: 500,
        inputTokens: null,
        outputTokens: null,
      },
      {
        seq: 2,
        upstreamId: 2,
        upstreamName: 'MiniMax 备用',
        startedAt: T0 + 500,
        finishedAt: T0 + 1_500,
        firstByteMs: 100,
        outcome: 'success',
        httpStatus: 200,
        inputTokens: 10,
        outputTokens: 20,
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
    upstreams: { serving: 0, ejected: 0, pinnedOff: 0, needsManual: 0 },
    models: [],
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
