// 测试用的样例数据：每个工厂函数返回一份完整的对象，测试只覆盖自己关心的字段。

import type { Call, EventItem, IssuedKey, Overview, SettingsView, Threshold, TokenGroup, Upstream } from '../api/types';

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
    restartRequired: false,
    effective: { address: '127.0.0.1', port: 8787 },
    listenOverridden: false,
    ...overrides,
  };
}
