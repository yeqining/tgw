# deep-03：应用层 LLM 网关深读笔记（llmgateway / bifrost / portkey-gateway / litellm）

- 调研日期：2026-12-05
- 源码副本：`d:/code/TGW/.research-scratch/repos/`，commit 见 `.research-scratch/repos/MANIFEST.txt`：
  - `llmgateway` ← theopenco/llmgateway `a3ba74ac42e06b188e963b3332207fd870cdbd3d`（TypeScript monorepo，pnpm + Drizzle/Postgres + Redis）
  - `bifrost` ← maximhq/bifrost `8907f9b61401a9be14608acd1d480430e22366be`（Go 多模块 workspace；`ui/` 为 React + Vite）
  - `portkey-gateway` ← Portkey-AI/gateway `669825cbe89ee51569918b8f78a9db486fd69dd4`
  - `litellm` ← BerriAI/litellm `cf56141ee211399802161dba6283d4e755fc645e`（稀疏克隆）
- 取证规则：所有「源码确认」均来自本次用 Read/Grep 实际打开的文件，行号以该 commit 副本为准；标 **unverified** 的是没找到直接证据或只从结构推断的点。「路径:行号」相对各仓库根目录。
- 全程只读，未执行仓库内任何脚本 / 构建 / 安装。
- **任务前提修正（两处）**：
  1. portkey-gateway **不是 Rust**，是 TypeScript（Hono；`find . -name "*.rs" -o -name Cargo.toml` 为空；`src/` 下 430 个 `.ts`；`package.json` version `1.15.2`）。
  2. litellm 在该 commit 下 `Router` 已是**薄包装，路由/重试/冷却逻辑在 Rust core**（`litellm/router.py:1-8`、`litellm/router_core.py:51-55`），稀疏副本没有 `litellm/router_rust/` 与 `litellm/litellm_core_utils/`，因此部分问题只能确认 Python 侧的参数默认值与回调，核心算法标 unverified。
- 另：`docs/my-website/docs/proxy` 目录在副本中不存在（`ls` 报 No such file），litellm 部分只做了源码确认。

---

## 一、项目概况

| 项目 | 语言 / 形态 | 上游凭据 | 对外 Key | 限流存储 | 预算存储 | 看板 |
|---|---|---|---|---|---|---|
| llmgateway | TS monorepo：`apps/gateway`（推理）、`apps/api`（管理 API，Hono + zod-openapi）、`apps/ui`（Next.js）、`apps/worker`（计费/聚合）；`packages/db`（Drizzle） | `provider_key` 表（加密 ciphertext）或环境变量逗号分隔多 Key | `api_key` 表（HMAC 哈希 + 掩码） | Redis 滑动窗口 | Postgres（worker 批量累加 `usage`） | 有，页面齐全 |
| bifrost | Go（core / framework / transports / plugins 多模块） | `governance_keys`（`TableKey`，AES-GCM 可选） | `governance_virtual_keys` | 进程内计数器 + 每 10s dump 到 Postgres；集群靠 baseline 合并 | 同上，`governance_budgets` | 有（`ui/app/workspace/*`） |
| portkey-gateway | TypeScript（Hono，可跑 Cloudflare Workers / Node） | 请求头 `x-portkey-config` / `x-portkey-provider` + `Authorization`（无服务端凭据表） | 无 OSS 实现：`x-portkey-virtual-key` 仅是头名；预算/限流是企业版注入的 context 钩子 | 无（有一个未被引用的 Redis 令牌桶工具） | 无 | 仅静态单页 Console + `/log/stream` SSE |
| litellm | Python + Rust core（Router 逻辑在 Rust） | `model_list[].litellm_params.api_key` / 环境变量 / secret manager | `LiteLLM_VerificationToken`（token 哈希存储） | Redis（跨 pod）或进程内 | Postgres（Prisma）+ Redis 计数器 | 有（`/ui`，本次未读） |

---

## 二、llmgateway（theopenco/llmgateway）

### 2.1 虚拟 Key 数据模型（问题 1）

**结论**：对外 Key 的预算只有「金额（USD）」一种维度，分 lifetime 与 period 两档；period 单位 hour/day/week/month；没有 Key 级 RPM/TPM/并发上限（这些挂在组织 / provider / provider key 上）；模型与提供商白名单通过独立 IAM 规则表；有过期时间与软吊销。

证据（`packages/db/src/schema.ts:1900-1972`，表 `api_key`）：

```ts
tokenHash: text().unique(),
tokenMasked: text().notNull(),
status: text({ enum: ["active", "inactive", "deleted"] }).default("active"),
keyType: text({ enum: ["user", "platform_secret", "platform_publishable", "end_user_customer"] })
kind: text({ enum: ["regular", "playground"] })
expiresAt: timestamp(),
usageLimit: decimal(),            // lifetime USD
usage: decimal().notNull().default("0"),
periodUsageLimit: decimal(),      // period USD
periodUsageDurationValue: integer(),
periodUsageDurationUnit: text({ enum: ["hour", "day", "week", "month"] }),
currentPeriodUsage: decimal().notNull().default("0"),
currentPeriodStartedAt: timestamp(),
```

- 周期上限：hour ≤ 24×365、day ≤ 365、week ≤ 52、month ≤ 12（`packages/db/src/api-key-period-limit.ts:1-19`）。重置语义是「从 `currentPeriodStartedAt` 起加一个周期」的固定窗口（tumbling），month 做了月末日期钳制（`:66-98`）；`now >= resetAt` 即视为新周期、usage 读作 0（`:124-138`）。
- 模型 / 提供商白名单：`api_key_iam_rule` 表（`schema.ts:1974-2022`），`ruleType` 枚举 `allow_models / deny_models / allow_pricing / deny_pricing / allow_providers / deny_providers / allow_ip_cidrs / deny_ip_cidrs`，`ruleValue` 为 JSON（`models[]`, `providers[]`, `pricingType`, `maxInputPrice`, `maxOutputPrice`, `ipCidrs[]`）。
- 命中行为（`apps/gateway/src/lib/api-key-usage-limits.ts:24-61`）：过期 → **401** "LLMGateway API key has expired"；`usage >= usageLimit` → **401** `code: "api_key_usage_limit_exceeded"`；周期同理。注意它用 401 而不是 429/402。
- 并发上限：`api_key` 表没有；组织级有 in-flight 并发槽（见 2.4）。
- 吊销 / 轮换：`status="inactive"` / `"deleted"`；`POST /keys/api/{id}/roll`、`DELETE /keys/api/{id}`、`PATCH /keys/api/limit/{id}`（`apps/api/src/routes/keys-api.ts:1925,2123,2348,2512`）。Key 形态 `llmgtwy_` + 40 位 nanoid（开发环境前缀 `llmgdev_`）（`keys-api.ts:1303-1305`）。

### 2.2 上游 Key 池化与隔离（问题 2）

**结论**：一个 provider 下多把 Key 以 `sortOrder` 决定主备（`selectionStrategy: "ordered"`）或 Redis 游标轮询（`"round_robin"`）；健康状态是**进程内内存**：连续 3 次错误拉黑 30 秒，401/403（或"无效凭据"文案）**永久拉黑**（直到进程重启）；402/404/429 计入 uptime 惩罚，其他 4xx 忽略。

证据：

- `provider_key` 表（`schema.ts:2252-2413`）：`tokenCiphertext`、`tokenMasked`、`tokenHash`、`status: active|inactive|pending_deletion|deleted`、`usageLimit`（USD，累计）、`usage`、`allowedModels[]`、`maxRpm/maxRpd/maxTpm/maxTpd`、`rateLimitMode: strict|soft|lax`、`modelRateLimits`、`sortOrder`、`selectionStrategy: ordered|round_robin`（default `ordered`）。注释明确："The gateway treats the first key as primary and only falls back when one is unhealthy"（`:2368-2370`）。
- 健康跟踪 `apps/gateway/src/lib/api-key-health.ts`：
  ```ts
  const ERROR_THRESHOLD = 3;                       // :59
  const BLACKLIST_DURATION_MS = 30 * 1000;        // :64
  const METRICS_WINDOW_MS = 5 * 60 * 1000;        // :69
  const PERMANENT_ERROR_CODES = [401, 403];       // :80
  const UPTIME_RELEVANT_4XX_CODES = new Set([401,403,402,404,429]); // :90-95
  ```
  - `isKeyHealthy`（`:197-228`）：永久拉黑 → false；`consecutiveErrors >= 3` 且距上次错误 < 30s → false；超过 30s 把 `consecutiveErrors` 清零后恢复。
  - `reportKeyError`（`:416-482`）：`hasFeatureAccessDeniedError` 直接忽略；非 401/402/403/404/429 的 4xx 且非"无效凭据/余额耗尽"文案 → 不计；401/403 或无效凭据文案 → `markUnscopedPermanentBlacklist`（跨 model scope 生效）。
  - `reportKeySuccess` 把 `consecutiveErrors` 归零（`:354-381`）。
- 选择顺序 `apps/gateway/src/lib/managed-key-selection.ts:100-143`：先剔除本请求已失败的 `excludedKeyIds`，再过滤 `isTrackedKeyHealthy`；ordered Key 各占一个 stage，round_robin 成员合成一个 pool stage；每个 stage 取第一个健康的；全部不健康时**退化为第一个未排除的 Key**（last resort）。轮询游标用 Redis Lua `INCR`+`EXPIRE`（TTL 24h，超时 100ms，失败退回 ordered）（`:16-17,52-97`）。
- 环境变量多 Key（逗号分隔）`apps/gateway/src/lib/round-robin-env.ts:94-177`：primary-first（index 0），仅当主 Key 的 uptime 惩罚比最佳健康 Key 差超过 `SCORE_EPSILON = 0.01` 才切换；惩罚公式 `uptime < 95 ? ((95-uptime)/95*5)^2 : 0`（`packages/shared/src/routing-defaults.ts:115-128,185-194`）。
- 单请求内不重复试同一把 Key：`apps/gateway/src/lib/failed-key-tracker.ts:30-62`（按 provider:region 记 env index / providerKeyId）。
- 凭据级上限：`apps/gateway/src/lib/provider-key-rate-limit.ts:207-262`，到 cap 的 Key 从候选里剔除，全到 cap → `ProviderKeyRateLimitError`（429，`retryAfter` = 各 Key 恢复秒数的最小值）。
- `usageLimit`：billing worker 发现 `usage >= usageLimit` 把 `status` 置 `inactive`（`apps/worker/src/worker.ts:2102-2109`），"Enforcement is lagged by one worker batch by design"（`schema.ts:2332`）。

### 2.3 重试与故障切换（问题 3）

**结论**：跨 provider 切换预算 `maxRetries` 默认 2（立即切换、无退避）；同 Key 重试默认 2 次、退避 1s·2^(n-1)；可重试错误类型按"错误归类"而非纯状态码；流式只在**首块之前**失败才切换，流开始后失败只向客户端写 SSE `error` + `[DONE]`。

证据（`apps/gateway/src/chat/tools/retry-with-fallback.ts`）：

- `MAX_RETRIES = DEFAULT_ROUTING_RETRY.maxRetries`，`DEFAULT_ROUTING_RETRY = { maxRetries: 2, lowUptimeFallbackThreshold: 90 }`（`:8`，`packages/shared/src/routing-defaults.ts:125-128`）。
- `DEFAULT_SAME_KEY_MAX_RETRIES = 2`，env `SAME_KEY_MAX_RETRIES`（`:14-22`）；`SAME_KEY_RETRY_DELAY_MS = 1000`，`sameKeyRetryDelay(attempt) = 1000 * 2^(attempt-1)`（`:107-115`）。
- 可重试类型 `isRetryableErrorType`：`network_error | provider_error | upstream_error | upstream_timeout | gateway_error`（`:64-72`）。
- `shouldRetrySameKey`（`:145-188`）：仅当模型只有单一 provider 且该 provider 只有一把 env Key；排除 `gateway_error` 与**所有 4xx**（含 429，注释："re-firing a 429 would amplify rate-limit pressure"）。
- `shouldRetryRequest`（跨 provider，`:195-227`）：显式指定 provider / `noFallback` / provider pin / 超预算 / 无剩余 provider 时不切。
- `shouldRetryAlternateKey`（同 provider 换 Key，`:82-94`）：可重试类型，或 `gateway_error` 且 401/403 或"无效凭据"文案（注释："Auth failures … should still rotate to another configured key for the current provider"）。
- `getErrorType`（`:285-296`）：0→`network_error`，429→`rate_limited`，401/403→`gateway_error`，其余→`upstream_error`。
- 流式：`chat.ts:11276-11294` 用 `inspectImmediateStreamingProviderError` 在流开始前探测即时错误，走同一套重试（`:11348-11385`），每次重试重新 `consumeProviderRateLimit`（`:11378-11381`）；流中途读错误 `chat.ts:13365-13449` → `normalizeStreamingError` → `stream.writeSSE({event:"error"...})` + `[DONE]`，不做切换。

### 2.4 限流与预算的计数实现（问题 4）

**结论**：请求窗口是 Redis **ZSET 滑动窗口**（一条已接纳请求一个成员）；Token 窗口是 Redis **HASH 固定桶**（每窗口 60 桶，事后记账）；Redis 故障一律 fail-open；预算（USD）由 worker 每秒批量扫 `log` 表、`FOR UPDATE SKIP LOCKED`、SQL 原子累加。

证据：

- 窗口定义 `apps/gateway/src/lib/rate-limit-windows.ts:13-42`：rpm/rpd/tpm/tpd，`seconds` 60 / 86400；`TOKEN_BUCKETS_PER_WINDOW = 60`（":54-56"，每分钟窗口 1s 分辨率，每天窗口 24min 分辨率）。
- 请求窗口读写（`:101-147,219-227`）：
  ```ts
  await redisClient.zremrangebyscore(key, "-inf", windowStart);
  const currentCount = await redisClient.zcard(key);
  if (currentCount >= limit) { /* retryAfter = oldest + window - now */ }
  // admit:
  await redisClient.zadd(key, now, member);          // member = `${now}:${uuid}`
  await redisClient.expire(key, window.seconds * 2);
  ```
  注意读与写不是同一原子操作（先 `ZREMRANGEBYSCORE`+`ZCARD` 判断，再 `ZADD`），高并发下可能略超。
- Token 窗口（`:153-217,229-239`）：`HGETALL` 求和、`HDEL` 过期桶、`HINCRBY key bucketStart tokens`；注释："Token caps are post-paid: the request that crosses a cap completes, and later ones are rejected"（`provider-rate-limit.ts:534-537`）。
- provider/model 级 cap（`provider-rate-limit.ts:441-531`）：接纳时计数；`catch` → `buildFallbackResult()`（allowed，fail-open，`:527-530`）。优先级 `org_provider_model > org_provider > org_model > global_provider_model > global_provider > global_model`，再 carrier caps（`packages/db/src/rate-limit-helpers.ts:90-144,309-350`）；`rate_limit` 表字段 `maxRpm/maxRpd/maxTpm/maxTpd`、`enforcement: per_org|global`、`mode: strict|soft|lax`（`schema.ts:5673-5727`）。
- 组织级每路径 RPM（`apps/gateway/src/lib/org-rate-limit.ts:210-289`）：窗口 `GATEWAY_RATE_LIMIT_WINDOW_SECONDS` 默认 60（`:64-67`），基数按 planClass、乘以 lifetime spend tier；并发槽 `acquireOrgInflightSlot`（`:320-408`）用 ZSET + 显式 pipeline，响应结束 `release`，陈旧槽按 `staleSeconds` 回收；超限 `Retry-After: 1`（`middleware/org-rate-limit.ts:183-208`）。内部转发（images/responses → chat）不重复计数（`middleware/org-rate-limit.ts:60-67`）。
- 超限响应：OpenAI 形态 `{error:{message,type:"rate_limit_error",code:"rate_limit_exceeded",param:null}}`；`/v1/messages` 用 Anthropic 形态 `{type:"error",error:{type:"rate_limit_error",message}}`（`lib/error-response.ts:111-141`）。响应头（`lib/rate-limit-headers.ts:14-23`）：
  ```
  RateLimit-Policy: "requests";q=N;w=60        (concurrency 时 ;qu="concurrent-requests")
  RateLimit:        "requests";r=remaining;t=reset
  RateLimit-Limit / RateLimit-Remaining / RateLimit-Reset
  X-RateLimit-Limit / X-RateLimit-Remaining / X-RateLimit-Reset(epoch s)
  Retry-After
  ```
  provider cap 文案："Rate limit exceeded: maximum {limit} {label} for this provider/model. Please try again later."（`chat.ts:3444`）。
- 预算累加（`apps/worker/src/worker.ts`）：`batchProcessLogs`（`:1153-1232`）先 Redis 锁 `credit_processing`，事务内
  ```ts
  .where(sql`${log.processedAt} IS NULL`).orderBy(created_at).limit(CREDIT_BATCH_SIZE /*100*/)
  .for("update", { of: [log], skipLocked: true })
  ```
  然后 `usage: sql\`${apiKey.usage} + ${costStr}\``（`:1972`）、`provider_key.usage + cost`（`:2046`）；周期用量在 JS 里按事件时间逐条推进（`buildApiKeyUsageUpdate` `:247-291`）。循环间隔 `CREDIT_BATCH_INTERVAL` 默认 1s（`:205-210`）。网关侧读取 fail-open（`api-key-usage-limits.ts:184-198`）。
- 多实例：限流靠 Redis；预算靠 Postgres 行更新 + Drizzle 缓存（`GATEWAY_RATE_LIMIT_SPEND_CACHE_SECONDS` 默认 900s，`org-rate-limit.ts:130-133`）。

### 2.5 失败请求是否计数（问题 5）

- 预算（USD）：worker 只对 `effectiveCost > 0 && !cached` 的日志计入（`worker.ts:1413-1428`）；失败尝试写日志时 `promptTokens/completionTokens/cost` 为 null（`chat.ts:11431-11471`），所以**失败请求不计预算**。
- RPM：在**接纳时**计数（`checkProviderRateLimit` 在发往上游前），失败与内部重试都**已各占一个名额**；同 Key 重试前也会再 `consumeProviderRateLimit`（`chat.ts:11380`）。
- 统计表把错误单列：`errorCount / clientErrorCount / gatewayErrorCount / upstreamErrorCount`（`schema.ts:7091-7094`）。

### 2.6 看板与管理（问题 6）

**页面**（`apps/ui/src/app/dashboard/[orgId]/[projectId]/`）：`analytics`、`usage`、`model-usage`、`activity`（日志）、`api-keys`、`agents`、`prompts`、`sessions`、`settings`、`me`；组织级 `[orgId]/org/`：`analytics`、`api-keys`、`provider-keys`、`limits`、`routing`、`models`、`custom-models`、`teams`、`team`、`billing`、`transactions`、`guardrails`、`audit-logs`、`notifications`、`policies`、`data-streams` 等（`find apps/ui/src/app/dashboard -maxdepth 3`）。

**后端 API**（Hono OpenAPI，`apps/api/src/index.ts:407` 挂载 `routes`，`routes/index.ts:106-167` 注册前缀）：

| 功能 | 路径 | 查询参数 | 返回字段 | 证据 |
|---|---|---|---|---|
| 项目用量（按模型聚合的主接口） | `GET /activity` | `days` \| `from`+`to` \| `timeRange=1h/4h/24h/7d/30d/365d`、`projectId`、`apiKeyId`、`groupBy=model/apiKey/user`、`timezone` | `{activity: [{date, requestCount, inputTokens, outputTokens, cachedTokens, cacheWriteTokens, totalTokens, cost, inputCost, outputCost, requestCost, dataStorageCost, image/audio/video costs, cachedInputCost, cacheWriteInputCost, errorCount, clientErrorCount, errorRate, cacheCount, cacheRate, discountSavings, creditsRequestCount, apiKeysRequestCount, creditsCost, apiKeysCost, modelBreakdown[{id, provider, requestCount, inputTokens, outputTokens, cachedTokens, cacheWriteTokens, totalTokens, cost,...}], apiKeyBreakdown[{id, description,...}], userBreakdown[{id, name,...}]}], granularity: hourly/daily}` | `routes/activity.ts:68-236`；hourly 粒度用于 1h/4h/24h（`:258-286`） |
| 来源 / 路由节省 / 缓存率 | `GET /activity/sources`、`/activity/routing-savings`、`/activity/prompt-cache` | 同上一组时间参数 | `sourceUsageSchema`、`routingSavingsSchema`… | `activity.ts:1162-1198,1392,1456` |
| 组织级分析 | `GET /analytics/activity`、`/analytics/activity/routing-savings`、`/analytics/members`、`/analytics/members/{userId}`、`/analytics/me` | `organizationId, from, to, timezone, groupBy=model/project/apiKey/user, bucket=hour/day` | `{activity:[{date, cost, requestCount, totalTokens, dataStorageCost, breakdown[{key,label,cost,requestCount,totalTokens}]}], groupBy, timeseries?}` | `routes/analytics.ts:56-61,950-1000,1373-1390` |
| 日志 | `GET /logs`、`GET /logs/{id}`、`GET /logs/unique-models` | `apiKeyId, providerKeyId, projectId, orgId, startDate, endDate, finishReason, unifiedFinishReason, provider, model, source, cursor, orderBy=createdAt_asc/desc, limit(≤100, 默认50), customHeaderKey/Value, requestId, sessionId, promptId, promptVersion, usedMode=all/credits/api-keys, errorType=any/client_error/gateway_error/upstream_error` | `{logs: logSchema[], pagination:{nextCursor, hasMore, limit}}`；`logSchema` 含 `requestId, traceId, apiKeyId, duration, requestedModel, usedModel, usedProvider, unifiedFinishReason, finishReason, maxTokens, hasError, streamed, cached, mode, usedMode, source, sessionId…`（`routingMetadata.routing[]` 记录每次尝试的 provider/model/status_code/error_type/succeeded/apiKeyHash） | `routes/logs.ts:172-247,357-482`；`schema.ts:2664-2721` |
| API Key | `GET/POST /keys/api`、`PATCH /keys/api/{id}`、`DELETE`、`POST /keys/api/{id}/roll`、`PATCH /keys/api/limit/{id}`、`GET/POST /keys/api/{id}/iam[/…]`、`POST /keys/api/bulk`、`GET /keys/api/compliance` | — | 创建时返回一次 `token` 明文，其余只给 `tokenMasked` | `routes/keys-api.ts:907-3151` |
| Provider Key | `GET/POST /keys/provider`、`PUT /keys/provider/{id}`、`DELETE`、`/keys/provider/order` | — | — | `routes/keys-provider.ts`；UI `components/provider-keys/*` |
| 限流规则 | `GET/POST /admin/rate-limits`、`PUT/DELETE /admin/rate-limits/{id}`、`/admin/organizations/{orgId}/rate-limits…`、`GET /admin/rate-limits/options` | — | — | `routes/admin.ts:6012-6210,7391` |
| 组织限额展示 | `GET /orgs/{id}/limits` | — | `{enterprise, planClass, rateLimitsApply, tierOverridden, capsApply, plan, lifetimeSpendUsd, tier{tier, rpmMultiplier, dailyCapUsd, monthlyCapUsd, topUpDailyCapUsd}, usage{dailySpentUsd, monthlySpentUsd}, topUp{capUsd, windowHours, usedUsd, remainingUsd}, nextTier{…}, endpoints[{key, path, rpm}]}` | `routes/organization.ts:2005-2069` |
| 路由配置 | `/routing-config` | — | — | `routes/index.ts:167` |

- 聚合来源：小时预聚合表 `project_hourly_stats`、`project_hourly_model_stats`、`api_key_hourly_stats`（`requestCount/errorCount/cacheCount/streamedCount/completedCount/lengthLimitCount/contentFilterCount/toolCallsCount/canceledCount/clientErrorCount/gatewayErrorCount/upstreamErrorCount/inputTokens/outputTokens/totalTokens/reasoningTokens/cachedTokens/cacheWriteTokens/totalDuration/durationCount/totalTimeToFirstToken/…/cost 分项`，`schema.ts:7066-7151`）、`api_key_hourly_model_stats`、`provider_key_hourly_stats`（`7171-7224`，按 providerKeyId+projectId+hour，`cost` 为上游成本）、`global_model_stats`、`model_history*`。
- UI 调用：`components/analytics/analytics-client.tsx:153-192` 用 openapi-fetch `api.useQuery("get","/activity",{from,to,timezone,groupBy,projectId})`，groupBy 下拉 model/apiKey/user，`staleTime` 5 分钟；`components/usage/*` 各图表都读 `/activity`（`usage-client.tsx:96-98`、`model-usage-table.tsx:55-57`、`prompt-cache-rate-panel.tsx:130-132`）；Activity 页服务端渲染 `fetchServerData("GET","/logs",{orderBy:"createdAt_desc", limit:"10", startDate/endDate/finishReason/unifiedFinishReason/provider/model/apiKeyId})`（`app/dashboard/[orgId]/[projectId]/activity/page.tsx:22-71`）。

### 2.7 凭据存储与脱敏（问题 7）

- 下游 Key：HMAC-SHA256 指纹（密钥 `GATEWAY_API_KEY_HASH_SECRET`，支持逗号分隔 keyring，首个为当前密钥；生产缺失直接抛错）+ `tokenMasked`（`packages/shared/src/api-key-hash.ts:31-103`）。掩码最多 5 个 `•`、至少隐藏 4 字符（`packages/shared/src/mask-token.ts:9,17-40`）。
- 上游 Key：AES-256-GCM，数据密钥由同一 keyring secret 经 HKDF 派生（info `provider-key-token:v1`），AAD 绑定 `provider_key|{rowId}|{organizationId}`，格式 `llmgw:v2:<kid>:<iv>:<ct>:<tag>`，嵌入 key id 便于轮换，v1 旧格式试解密（`packages/shared/src/provider-key-crypto.ts:14-25,48-89,157-210`）。注释："the admin dashboard shows this and the mask, and never decrypts"（`schema.ts:2263-2268`）。
- 日志：`routingMetadata.usedApiKeyHash`（HMAC）、`providerKeyId`（外键）、`routing[].apiKeyHash`，不存明文；stealth provider 的原始错误放 `internalErrorDetails`，"must never be exposed through public API routes or the UI"（`schema.ts:2584-2587`）。

---

## 三、bifrost（maximhq/bifrost）

### 3.1 虚拟 Key 数据模型（问题 1）

**结论**：Virtual Key 本身只是身份 + 归属 + 过期；预算与限流是独立的表（`governance_budgets` / `governance_rate_limits`），以多态外键挂到 VK / Team / Customer / ProviderConfig / ModelConfig；一个 VK 可同时挂多个不同窗口的 budget；限流表内 token 与 request 两个窗口各自独立；重置窗口是「锚定 CreatedAt 的滚动格点」或「日历对齐」二选一。

证据：

- `framework/configstore/tables/virtualkey.go:255-352`（`governance_virtual_keys`）：
  ```go
  Value schemas.SecretVar `gorm:"uniqueIndex:idx_virtual_key_value;type:text;not null"`
  IsActive *bool; ExpiresAt *time.Time; DeleteAfterExpire *bool
  ProviderConfigs []TableVirtualKeyProviderConfig  // 每 provider: Weight, AllowedModels, BlacklistedModels, AllowAllKeys/Keys, RateLimitID, Budgets[]
  TeamID / CustomerID / BusinessUnitID *string     // 三者互斥
  RateLimitID *string; CalendarAligned bool; Budgets []TableBudget
  PreviousValue / PreviousValueHash / PreviousValueExpiresAt / RotatedAt  // 轮换宽限期
  EncryptionStatus string; ValueHash string `gorm:"uniqueIndex"`
  ```
- `TableVirtualKeyProviderConfig`（`:27-46`）：`Weight *float64`、`AllowedModels WhiteList`（`["*"]` 全放行，空=全拒）、`BlacklistedModels`、`AllowAllKeys bool` + `Keys []TableKey`（deny-by-default）、`RateLimitID`、`Budgets`。
- `TableBudget`（`tables/budget.go:40-136`，`governance_budgets`）：
  ```go
  MaxLimit float64        // USD
  ResetDuration string    // "30s","5m","1h","1d","1w","1M","1Q","1Y"
  LastReset time.Time; CurrentUsage float64; UsageResetEpoch int64
  OverrideAmount / OverrideMode(cycles|forever) / OverrideCyclesRemaining / OverrideCyclesTotal / OverrideAnchorReset
  TeamID / VirtualKeyID / ProviderConfigID / ModelConfigID / CustomerID / BusinessUnitID  // 至多一个
  ```
  重置语义：`WindowStart`（`:226-245`）——`IsCalendarAligned && IsCalendarAlignableDuration` 时取日历周期起点，否则 `RollingWindowStart(anchor=CreatedAt, duration, now)`；`RollingWindowStart = anchor + (elapsed/duration)*duration`（`tables/utils.go:108-117`），注释说明这是为了让集群各节点算出同一边界。只有 `1d/1w/1M/1Q/1Y` 可日历对齐（UTC 零点 / 周一 / 1 号 / 季度首月 1 号 / 1 月 1 日，`utils.go:14-67`）；`7d`、`2w` 等保持滚动。`ParseDuration` 对 M/Q/Y 用近似值 30d/90d/365d（`utils.go:164-205`）。
- `TableRateLimit`（`tables/ratelimit.go:11-51`，`governance_rate_limits`）：
  ```go
  TokenMaxLimit *int64; TokenResetDuration *string; TokenCurrentUsage int64; TokenLastReset time.Time; TokenUsageResetEpoch
  RequestMaxLimit *int64; RequestResetDuration *string; RequestCurrentUsage int64; RequestLastReset; RequestUsageResetEpoch
  ```
  校验：设了 max 必须给 duration，且 > 0（`:53-93`）。
- 并发上限：VK 表无此字段；core 有 per-provider `ConcurrencyAndBufferSize`（默认 1000，`core/schemas/provider.go:21`），不是按 Key。
- 过期 / 吊销：`expires_at` + `delete_after_expire`；每日 sidekiq 任务 `vk_expiry_cleanup`（每小时 tick + 5 分钟抖动，`transports/bifrost-http/handlers/virtualkeyexpiry.go:21-26,58-77`）删除过期 Key 并发通知；`is_active=false` 即吊销；`POST /api/governance/virtual-keys/{id}/rotate`，宽限期 `client.vk_rotation_cooldown`（上限 30d，`framework/configstore/clientconfig.go:37-42,110`）。

### 3.2 上游 Key 池化与隔离（问题 2）

**结论**：同 provider 多 Key 按 `weight` 加权随机；失败后按 `FailureClass` 决定「同 Key 重试」还是「换 Key」；隔离**只在本请求内**（`usedKeyIDs` / `deadKeyIDs`），OSS core 没有**跨请求**的 Key 冷却；circuit breaker 只有配置 schema，实现不在 OSS 副本。

证据：

- 选择：`core/keyselectors/weightedrandom.go:10-56`，权重和为 0 时均匀随机；`TableKey.Weight *float64`（`tables/key.go:25`）。
- 失败分类 `core/failureclass.go`：`transientServerStatusCodes = {500,502,503,504,529}`（`:24`）同 Key 重试；`perKeyStatusCodes = {401,402,403,429}`（`:190`）；`callerFaultStatusCodes = {400,409,413,415,422}`（`:194`）不重试；`ClassifyFailure`（`:224-328`）依次判 quota（`insufficient_quota`、`credit balance`、`spend limit`…）→ rate_limit（429 或文案 "rate limit"/"too many requests"/"quota exceeded"…）→ transient → region_blocked → credential（401、`authentication_error`、`invalid_api_key`、`UNAUTHENTICATED`…）→ model_access / model_gone → 403→credential → caller_fault → unknown。
- 轮换逻辑 `core/bifrost.go:7417-7421`（仅 attempt 0 或上一失败是 per-key 时选 Key）、`:7984-8016`：permanent per-key（credential/model_access/quota/model_gone/region_blocked）→ `deadKeyIDs`，本请求内永久排除、**无退避**并额外授予一次 attempt；rate_limit → `usedKeyIDs`，全部用尽后 selector 可重置。全部 Key 死亡 → 502 `upstream_credentials_exhausted`，过滤后无 Key → 503 `no_eligible_keys`（`:7479-7531`）。
- 跨请求冷却：`grep -ri cooldown core plugins transports` 无 key 级冷却实现；circuit breaker 仅 `transports/config.schema.json:15494-15624`（`circuit_breaker_config.policies[]{name, enabled, primary_provider, primary_model, primary_key_ids[], fallback_provider, fallback_model, condition{signals[{source: response_header, header_name, header_value|header_contains}]}, default_cooldown 默认 30s, cooldown_header 如 retry-after-ms}`）与 CLI catalog（`cli/internal/operations/catalog.gen.go:133-852`）、UI 页（`ui/app/workspace/circuit-breaker`）。核心里只有 `RoutingEngineCircuitBreaker = "circuit-breaker"` 常量与 `sessionaffinity_test.go:239` 提到的 "key pool filter, such as the circuit breaker's"——**实现 unverified（疑为企业版）**。
- 会话粘滞 `core/sessionaffinity.go:14-51`：按调用方 grant 身份 + session id 绑定 route 与 key。
- governance 侧还有 `CheckProviderCandidateExclusion`（`plugins/governance/store.go:1892`）与 `BifrostContextKeyGovernanceIncludeOnlyKeys`（`resolver.go:189-193`）限定 VK 可用的 Key 集合。

### 3.3 重试与故障切换（问题 3）

**结论**：`max_retries` 默认 **0**；退避 `min(500ms·2^n, 5s)` × 抖动 0.8–1.2（HTTP 层再钳到 [100ms, 1000s]）；换到不同 Key 且上一失败是永久 per-key 错误时**跳过退避**，5xx 同 Key 重试与 429 换 Key 都保留退避；上游 `Retry-After` 被解析为每次 attempt 的 `retry_after_ms`（钳 1s–5m）记录在 attempt trail；fallback 是请求级 `[]Fallback{provider, model, key_id}`。

证据：

- 默认值 `core/schemas/provider.go:15-25`：`DefaultMaxRetries = 0`、`DefaultRetryBackoffInitial = 500ms`、`DefaultRetryBackoffMax = 5s`、`DefaultRequestTimeoutInSeconds = 300`、`DefaultStreamIdleTimeoutInSeconds = 120`；`CheckAndSetDefaults` 在值为 0 时填默认（`:736-758`）。HTTP 层校验 `MinRetryBackoff = 100ms / MaxRetryBackoff = 1000s`（`transports/bifrost-http/lib/config.go:120-121`，`handlers/providers.go:1940-1965`）。
- 退避 `core/utils.go:98-106`：
  ```go
  backoff := min(config.NetworkConfig.RetryBackoffInitial*time.Duration(1<<uint(attempt)), config.NetworkConfig.RetryBackoffMax)
  jitter := float64(backoff) * (0.8 + 0.4*rand.Float64())
  return min(time.Duration(jitter), config.NetworkConfig.RetryBackoffMax)
  ```
- 跳过退避条件 `core/bifrost.go:7571-7616`：`(lastWasPermanentKeyFailure && keyChanged) || 加密 reasoning 剥离重试 || structured-output 强制工具重试`；注释解释 429 换 Key 仍退避："account-level rate limits share quota across keys"。
- 循环上界 `attempts <= MaxRetries + extraAttempts`（`:7408`），extraAttempts 来自永久 per-key 失败（每把 Key 一次）、encrypted reasoning 剥离、structured-output 各一次。
- `RetryAfter`：`schemas/bifrost.go:761-786` "carried from the error's ExtraFields.RetryAfter… Retry-After or retry-after-ms header, or a google.rpc.RetryInfo error detail… clamped to 1s..5m"（`:2547`）。
- fallback 判定 `shouldTryFallbacks`（`core/bifrost.go:5871-5908`）：取消不切；`AllowFallbacks == false` 不切（`schemas/bifrost.go:2303-2313`：nil 视为 true）；无 fallbacks 不切；模型目录推断的 fallback 链在 caller fault（400/409/413/415/422）时不切。
- 流式：`CheckFirstStreamChunkForError` / `CheckStreamPreambleForError`（Azure）把**首块错误**变成普通错误再走重试/fallback（`core/bifrost.go:7763-7786`）。流开始后的中途失败：本次未找到处理代码（`grep firstChunk|streamStarted` 无结果）→ **unverified**。
- AGENTS.md "Gotcha 9"：fallback 重跑完整插件管线（governance / logging 每次尝试各跑一次）。

### 3.4 限流与预算的计数实现（问题 4）

**结论**：进程内 CAS 计数器（live store），每 10s 的 reset worker 把到期计数器归零并批量 dump 到 Postgres（带 `last_reset`/`usage_reset_epoch` 守卫的条件 UPDATE）；集群一致性靠「检查时叠加远端 baseline」+「窗口边界是持久化行的纯函数」；超限 429（限流）/ 402（预算），错误 `Type` 为决策名。

证据：

- 计数 `plugins/governance/store.go:613-661`（`BumpBudgetUsage`）与 `:691-744`（`BumpRateLimitUsage`）：读状态 → 若窗口已到期先 in-memory reset → `livestore.CompareAndSwap` 循环，"no increment is ever dropped under concurrent callers"。
- reset worker `plugins/governance/tracker.go:99-109,197-286`：`workerInterval = 10 * time.Second`；顺序 reset rate limits → reset budgets → dump rate limits → dump budgets → 清理 billing 幂等键；超时打 warn。
- DB 写入 `store.go:3267-3337`（`writeBudgetBatch`）：
  ```sql
  UPDATE governance_budgets AS t SET current_usage=v.cu, last_reset=v.lr, usage_reset_epoch=v.ure
  FROM (VALUES ...) AS v(id,cu,lr,ure)
  WHERE t.id=v.id AND t.last_reset < v.lr AND t.usage_reset_epoch <= v.ure
    AND (t.current_usage,t.last_reset,t.usage_reset_epoch) IS DISTINCT FROM (v.cu,v.lr,v.ure)
  ```
  非 Postgres 走逐行 `UPDATE … WHERE id=? AND last_reset < ? AND usage_reset_epoch <= ?`（`:3268-3295`）。这是**整值覆盖**而非 `+=`，靠 `last_reset`/epoch 守卫防止旧窗口覆盖新窗口。
- 检查 `store.go:2229-2289`（`checkRateLimit`）：`TokenCurrentUsage + tokensBaseline >= TokenMaxLimit` → violation 文案 `"token limit exceeded (%d/%d, resets every %s)"`；request 同理；已过期未清扫的计数器**跳过检查**（偏宽松最多一个 tick）。`checkBudget`（`:2293-2324`）：`CurrentUsage + baseline >= EffectiveMaxLimit()` → `" %s budget exceeded: %.4f >= %.4f dollars"`；已过期窗口跳过检查。
- 集群：注释反复提到 "remote baseline" / "gossip baselines"（`store.go:3169,3446`），`WindowStart` 设计目标 "every node derives the same instant from the same persisted row"（`budget.go:210-218`）。gossip 传输实现细节本次未读 → unverified。
- 错误映射 `plugins/governance/main.go:843-902`（`decide`）：`DecisionRateLimited / TokenLimited / RequestLimited` → 429 `ErrorTypePolicyRateLimited`；`DecisionBudgetExceeded` → 402；`DecisionModelBlocked/ProviderBlocked` → 403；`DecisionAccessNotFound` → 401。错误体 `utils.go:564-574`：`{Type: <decision>, StatusCode, Error:{Message: result.Reason}, ExtraFields{ErrorType}}`，message 形如 `"Rate limit exceeded: rate limit violated for virtual-key xxx: request limit exceeded (120/100, resets every 1h)"`（`resolver.go:237-249`）。未见 `Retry-After` 头 → unverified。
- 检查顺序 `resolver.go:234-249`：先 rate limits 再 budgets（"the cheaper refusal first"）；顺序 `identity → access → limits (deployment provider → VK → customer/team → user)`（`main.go:708-727`）。

### 3.5 失败请求是否计数（问题 5）

`plugins/governance/tracker.go:133-186`（`UpdateUsage`）：

```go
// Bill for tokens the provider actually processed, even when the
// request ultimately failed or was cancelled. A failed request is only
// skipped when it consumed nothing (e.g. 401/403/429 before the model ran).
hasUsage := update.TokensUsed > 0 || update.Cost > 0
if !update.Success && !hasUsage { return }
// Request COUNT only increments for successful requests
shouldUpdateRequests := update.Success && !update.SkipRequestCount && (!update.IsStreaming || (update.IsStreaming && update.IsFinalChunk))
```

- 幂等：`(BillingNonce, RequestID, FallbackIndex, AttemptNumber)` → 每次物理上游调用最多结算一次，进程内 map、TTL 5 分钟（`:99-109,304-316`）；跨进程/重启不保证（注释明说 best-effort）。
- 被治理拒绝的请求不记账：`governanceRejectedContextKey`（`main.go:845-850,1139-1141`）。
- 内部重试：每个 attempt 单独结算（fallback index + attempt number 不同），因此**重试会重复计 token/cost**（它们确实各自消耗了上游）。

### 3.6 看板与管理（问题 6）

**UI 页面**（`ui/app/workspace/`，TanStack Router + RTK Query）：`dashboard`（tabs：overview / providerUsage / modelRankings / dimensionRankings / mcp，`ui/app/workspace/dashboard/components/`）、`observability`（日志）、`logs`、`virtual-keys`（含 `profileBudgetSummary`、`virtualKeyDetailsSheet`）、`providers`（+ `model-limits`、`routing-rules`）、`model-limits`、`model-routers`、`complexity-router`、`routing-rules`、`circuit-breaker`、`alerting`（rules/channels/history）、`audit-logs`、`governance`（teams/customers/projects/rbac/access-profiles/business-units/org-chart）、`config/*`、`finops`、`custom-pricing`、`webhooks`、`plugins`、`mcp-*`、`cluster`、`agent-*`、`relay-logs`、`relays` 等。

**后端接口**（`transports/bifrost-http/handlers/*.go`，前缀 `/api`）：

| 功能 | 路径 | 筛选 / 返回 | 证据 |
|---|---|---|---|
| 日志列表 | `GET /api/logs` | 过滤：`providers, models, aliases, status, objects, selected_key_ids, virtual_key_ids, routing_rule_ids, team_ids, customer_ids, user_ids, business_unit_ids, project_ids, routing_engine_used, stop_reasons, user_agents, apps, session_id, start_time/end_time 或 period+timezone, min/max_latency, min/max_tokens, min/max_cost, missing_cost_only, cache_hit_types, content_search, request_id, roots_only, group_sessions, limit/offset/sort_by/order`；返回 `{logs, pagination, stats, has_logs}` | `handlers/logging.go:505,794-973`；`ui/lib/store/apis/logsApi.ts:60-196` |
| 统计 | `GET /api/logs/stats`（`compare_to_previous=true` 带上期） | `LogStatsResponse{SearchStats{total_requests, success_rate, user_facing_success_rate, user_facing_total_requests, average_latency, total_tokens, prompt_tokens, completion_tokens, total_cost, cache_hit_rate_total_requests, direct_cache_hits, semantic_cache_hits}, previous?, has_previous_period}` | `logging.go:1491-1528`；`framework/logstore/tables.go:313-326` |
| 看板聚合 | `GET /api/logs/dashboard` | `DashboardResult{meta{generated_at, bucket_size_seconds, start_time, end_time}, overview{stats, requests, tokens, cost(按 model 拆), models, latency(分位), throughput}, provider_usage{cost, tokens, latency, throughput}, model_rankings{rankings, histogram}, dimension_rankings{team, user, virtual_key, customer, business_unit}, mcp{volume, cost, top_tools}}` | `logging.go:2343-2422`；`tables.go:3239-3282` |
| 直方图 / 排名 | `/api/logs/histogram[/tokens|/cost|/models|/latency|/throughput][/by-provider|/by-dimension]`、`/api/logs/rankings[/by-dimension]`、`/api/logs/filterdata`、`/api/logs/dropped` | `bucket_size`、`dimension`、`all`/`limit` | `logging.go:516-532,1531,1957,2091` |
| Virtual Keys | `GET/POST /api/governance/virtual-keys`、`GET/PUT/DELETE /{vk_id}`、`POST /{vk_id}/rotate`、`POST /rotate`、`PUT/DELETE /{vk_id}/budgets/{budget_id}/override`、`GET /virtual-keys/quota` | — | `handlers/governance.go:1900-1948` |
| 预算 / 限流 / 模型配置 | `GET /api/governance/budgets`、`/rate-limits`、`/model-configs` CRUD、`/providers/{name}`、`/pricing-overrides`、`/teams`、`/customers` | — | `governance.go:1915-1980` |
| Circuit breaker | `GET/POST/PUT/DELETE /api/circuit-breaker/policies[/{name}]`、`GET /api/circuit-breaker/state` | — | `cli/internal/operations/catalog.gen.go:133-852` |

- 日志 UI 以 `/logs`、`/logs/stats`、`/logs/histogram` 等 RTK Query 端点取数，`providesTags: ["Logs"]`（`ui/lib/store/apis/logsApi.ts:164-260`）。

### 3.7 凭据存储与脱敏（问题 7）

- 上游 Key `TableKey.Value SecretVar`（`tables/key.go:22`）与 VK `Value`：设置 `BIFROST_ENCRYPTION_KEY`（或 config `encryption_key`）时 AES-256-GCM 加密（`framework/encrypt/encrypt.go:1-9,109`；`transports/bifrost-http/lib/config.go:7836-7846`），数据密钥 Argon2id（legacy）或 PBKDF2-HMAC-SHA256（FIPS 模式）派生；未设置时明文（`EncryptionStatusPlainText`，`tables/encryption.go:9-13`）。`BeforeSave` 里先算 `ValueHash = SHA256(plaintext)`（唯一索引，用于查找）再加密（`virtualkey.go:510-540`）；`AfterFind` 解密（`:554-572`）。上游 Key 加密点 `key.go:698-702`。
- API 响应：VK 以明文 `bfvk-xxx` 返回（`virtualkey.go:393-423`），但嵌套的 `Keys[].Value` 被清空、Azure/Vertex/Bedrock/SageMaker 凭据字段置 nil（`virtualkey.go:143-204`）。审计快照只放脱敏值（AGENTS.md "Snapshots never carry secrets"）。
- 内容日志可按 Key/Team 关闭：`DisableContentLogging` 三态（`virtualkey.go:283-289`）；attempt trail 只记 `KeyID/KeyName/FailReason/StatusCode/RetryAfter`，注释 "omits the upstream message so keys/PII don't leak"（`core/bifrost.go:7584-7588`）。

---

## 四、portkey-gateway（TypeScript，非 Rust）

### 4.1 虚拟 Key / 预算 / 限流（问题 1、4）

**结论**：OSS 网关**没有**服务端的 Key / 预算 / 限流数据模型与实现。鉴权与路由配置完全来自请求头；预算与 circuit breaker 是留给企业版注入的 context 钩子，OSS 里从未被 `c.set`。

证据：

- 请求头常量 `src/globals.ts:13-28`：`x-portkey-api-key / -provider / -config / -retry-count / -virtual-key / -custom-host / -request-timeout …`；响应头 `x-portkey-retry-attempt-count / -last-used-option-index / -last-used-option-params`（`:30-36`）。
- 配置 schema `src/middlewares/requestValidator/schema/config.ts`：`strategy{mode: single|loadbalance|fallback|conditional, on_status_codes, conditions[{query, then}], default}`、`provider`、`api_key`、`cache{mode: simple|semantic, max_age}`、`retry{attempts, on_status_codes, use_retry_after_header}`、`weight`、`targets[]`（递归）、`request_timeout`、`custom_host`、`forward_headers`、`before/after_request_hooks`、`input/output_guardrails`。缺 `x-portkey-config` 或 `x-portkey-provider` → 400（`requestValidator/index.ts:111-129`）。
- 预算钩子：`src/handlers/handlerUtils.ts:406-412` 注释 `// Prerequest validator (For virtual key budgets)`，`preRequestValidatorService.ts:12` 从 `honoContext.get('preRequestValidator')` 取；`grep "c.set(" src` 只有 `hooksManager / executeHooks / getFromCache / websocketError / addLogClient / removeLogClient` —— **无人设置 `preRequestValidator` 与 `handleCircuitBreakerResponse`**。
- `initializeSettings.ts:20-45,48-70`：`getSettings` 在 `FETCH_SETTINGS_FROM_FILE=true` 时把 `conf.json.integrations[].rate_limits[{type: requests|tokens, unit: "rph", value}]`（见 `conf.example.json`）映射成 `integration_details`，但全仓库无人 import `getSettings`。
- 未被引用的令牌桶：`src/shared/services/cache/utils/rateLimiter.ts:4-73` Redis Lua（`tokensKey`/`refillKey`，容量/窗口/补充/消费），`grep RedisRateLimiter` 只有定义处。

### 4.2 重试 / fallback / 流式（问题 3）

- 重试 `src/handlers/retryHandler.ts:65-220`：`async-retry`，`retries: retryCount, randomize: false`；默认 `attempts = 0`，`onStatusCodes = RETRY_STATUS_CODES = [429, 500, 502, 503, 504]`（`requestContext.ts:148-156`，`globals.ts:38`）；不在列表内的错误码直接 `bail`；总时长上限 `MAX_RETRY_LIMIT_MS = 60s`（`globals.ts:5`）。`use_retry_after_header`：429 时读 `retry-after-ms` / `x-ms-retry-after-ms` / `retry-after`，按其值等待并把后续 backoff 置 0，若 ≥60s 或超过剩余预算则放弃（`:108-152`）。async-retry 库默认退避不在仓库内 → **unverified**。
- fallback / loadbalance `handlerUtils.ts:660-831`：`fallback` 按顺序试 targets，`strategy.on_status_codes` 命中（未配置时看 `response.ok`）才下一个，遇 `x-portkey-gateway-exception: true` 立即停止；`loadbalance` 权重随机（weight 默认 1）；`conditional` 走 `ConditionalRouter`；`single`。circuit breaker 仅 `isOpen` 过滤（`:646-658`）与可选回调（`:792-800`）。
- 流式 `src/handlers/streamHandler.ts:300-390`：流处理中异常只 `console.error('Error during stream processing')` 然后 `writer.close()`，**流开始后不重试不切换**。
- 超时：`x-portkey-request-timeout` → AbortController，超时合成 408 `{error:{message, type:"timeout_error", param:null, code:null}}`（`retryHandler.ts:4-50`）。

### 4.3 看板（问题 6）

- 只有静态单页 Console：`src/public/index.html`（81KB，`<title>Portkey AI Gateway</title>`），`start-server.ts:38-67` 在非 headless 且非生产时挂 `/public/`、`/public/logs`，需 `conf.json.admin_token`（登录 `/public/auth`，12h cookie session，`middlewares/adminAuth/index.ts:5-6`）。
- 实时日志：`GET /log/stream` SSE（`start-server.ts:89-152`），每条日志来自 `middlewares/log/index.ts:110-146` `processLog`：`{time, method, endpoint, status, duration, requestOptions[]}`；流响应只记 "The response was a stream."。**没有**分析 / 预算 / Key 管理页面。

### 4.4 脱敏（问题 7）

- `middlewares/log/index.ts:17-40`：所有请求/响应头值替换为 `[REDACTED]`；`providerOptions` 只保留白名单键 `provider, overrideParams, retry, cache, requestURL, rubeusURL`，其余 `[REDACTED]`；响应体超 100000 字符截断（`:5,107-111`）。
- 上游 Key 只存在于请求头 / `x-portkey-config` JSON，网关不持久化；`plugins/*/manifest.json` 里凭据字段标 `encrypted: true`（如 `plugins/portkey/manifest.json:12`）仅为控制台语义。

---

## 五、litellm（源码确认；Router 核心在 Rust）

### 5.0 结构性事实

- `litellm/router.py:1-8`："``Router`` holds no routing logic. It builds its configuration (``litellm/router_config.py``), builds its ``RouterCore`` from it (the Rust core, ``litellm/router_core.py``) and delegates every member to it"；`router_core.py:51-55` `make_core` → `RustCore.build(config, host)`，import 自 `litellm.router_rust.core`——**该目录不在副本中**。
- `litellm/router_attempt.py:4-6`："The Rust router core picks a deployment and hands the attempt to its host… Nothing here selects, retries, falls back or records cooldowns: the core does all of that."
- Python 侧仍保留：冷却判定回调 `router_utils/cooldown_handlers.py`、退避计算 `litellm/utils.py::calculate_retry_after`、健康状态缓存 `router_utils/health_state_cache.py`、proxy 的预算 / 限流 / 花费写入。Rust core 通过 `PythonHost` 调 `litellm.calculate_retry_after`、`asyncio.sleep`（`router_python_host.py:106-124`）。

### 5.1 冷却默认值与公式（问题 1）

| 项 | 值 | 证据 |
|---|---|---|
| `allowed_fails` 默认 | `3`（`litellm.allowed_fails: int = 3`；env `DEFAULT_ALLOWED_FAILS`） | `litellm/__init__.py:562`；`constants.py:173` |
| `cooldown_time` 默认 | `DEFAULT_COOLDOWN_TIME_SECONDS = 5`（env 可改）；Python 侧兜底 `ctx.settings().cooldown_time or DEFAULT_COOLDOWN_TIME_SECONDS` | `constants.py:175`；`cooldown_handlers.py:867-871` |
| Router docstring 写 "Defaults to 1" | 与常量 5 不一致（docstring 过时） | `_single/litellm__router.py:158` |
| 失败率阈值 | `DEFAULT_FAILURE_THRESHOLD_PERCENT = 0.5`，`DEFAULT_FAILURE_THRESHOLD_MINIMUM_REQUESTS = 5`，`SINGLE_DEPLOYMENT_TRAFFIC_FAILURE_THRESHOLD = 1000` | `constants.py:166-168,231-236` |
| 默认 AllowedFailsPolicy | `AllowedFailsPolicy` 9 个字段全 `None`（`BadRequest/Authentication/Timeout/RateLimit/ContentPolicyViolation/InternalServerError/ServiceUnavailable/BadGateway/NotFound`），即**没有按错误类型的默认阈值**；`allowed_fails_for()` 返回 policy 命中值否则 None | `types/router.py:1030-1047`；`router_api.py:1546-1550` |
| 统计窗口 | 「当前分钟」：`get_deployment_failures_for_current_minute` / `..._successes_...` | `cooldown_handlers.py:616-619` |

默认（无 `allowed_fails`、无 policy）判定 `_should_cooldown_deployment`（`cooldown_handlers.py:614-649`）：

```python
if exception_status_int == 429 and not is_single_deployment_model_group: return True
elif percent_fails == 1.0 and total_requests_this_minute >= 1000: return True
elif percent_fails > 0.5 and total_requests_this_minute >= 5 and not is_single_deployment_model_group: return True
elif litellm.should_retry(status_code=exception_status_int) is False: return True   # 非 408/409/429/5xx，即 401/403/404 等
return False
```

- 前置门 `_is_cooldown_required`（`:355-401`）：`429 → True`；`401/402/408/404 → True`；其他 4xx → False；5xx/其他 → True；异常文案含 `APIConnectionError` → 不冷却。
- 显式 `allowed_fails` / policy 路径 `should_cooldown_based_on_allowed_fails_policy`（`:836-876`）：`increment_allowed_fails(deployment, cache_key_suffix, cooldown_time)` 后 `updated_fails > allowed_fails` 才冷却；计数器在 cooldown store（配 Redis 时跨 worker）。deployment 级 `model_info.allowed_fails_policy / allowed_fails / cooldown_time` 优先于 router 级（`:236-327`）。
- 单 deployment 模型组默认不冷却（402 单 deployment 无 policy → 不冷却 `:595-601`；lone deployment 无 policy → 不冷却 `:651-652`）。
- 冷却时长随 tpm 的公式：副本中**没有** `cooldown_times.py`，Python 侧 `grep tpm.*cooldown` 无结果 → **unverified**（若存在应在 Rust core）。
- 429 的 `Retry-After`：冷却逻辑**不读**它（cooldown_handlers / handle_error 中无 retry-after）。它只影响**重试间隔**：`calculate_retry_after`（`litellm/utils.py:9199-9222`）先读 `retry-after` 头，`0 < retry_after <= 60` 则用 `retry_after + jitter`；否则 `INITIAL_RETRY_DELAY(0.5s) * 2^n`，钳在 `[min_timeout, MAX_RETRY_DELAY(8s)]`，`JITTER = 0.75`（`constants.py:620-622`）。
- 全部 deployment 冷却中：抛 `RouterRateLimitError`（`status_code = 429`），message `"No deployments available for selected model, Try again in {cooldown_time} seconds. … Passed model=…, pre-call-checks=…, cooldown_list=[…]"`（`types/router.py:1273-1304`；`router_utils/handle_error.py:24-54`）。

### 5.2 budget_duration 与 Key 级限流 / 预算（问题 2）

- 单位（源码 docstring）：`"30s" / "30m" / "30h" / "30d" / "1mo"`（`proxy/_types.py:4917`、`management_endpoints/internal_user_endpoints.py:596`）；`/key/generate` 的 docstring 只列到 `"30d"`（`key_management_endpoints.py:2612`）。未设则永不重置。解析实现 `litellm/litellm_core_utils/duration_parser.py` **不在副本**，是否支持 `w`/`y` → unverified。
- 重置语义：**固定窗口（tumbling），非滑动**；且对齐到「标准化」时间格点（可配 `timezone` 与 `budget_reset_time`，默认 UTC 00:00）：
  - 创建 Key：`budget_reset_at = get_budget_reset_time(budget_duration)` → `get_next_standardized_reset_time(duration, current_time, timezone_str, reset_time_of_day)`（`key_management_endpoints.py:588-590`；`common_utils/timezone_utils.py:69-95`）。
  - 重置任务：`spend = 0`，`budget_reset_at = compute_budget_reset_at(now=current_time, previous_reset=item.budget_reset_at)`（`reset_budget_job.py:2254-2291`；`timezone_utils.py:71-82` 以 `previous_reset` 为 `elapsed_anchor`）。注释写 "sets budget_reset_at to current_time + budget_duration"，但实际调用的是标准化函数——格点具体规则 unverified。
  - 多窗口：`budget_limits: [{budget_limit, time_period, budget_duration?}]`，每窗口 Redis 计数器 `spend:key:{token}:window:{duration}` + DB 表 `LiteLLM_BudgetWindowSpend`（`auth_checks.py:7148-7190`；`schema.prisma:975-985`）；注释承认 "counters are not seeded from DB on Redis cold-start"。
- Key 级 rpm / tpm / 并发命中（`proxy/hooks/parallel_request_limiter.py`）：每 Key 缓存 `{current_requests, current_tpm, current_rpm}`、TTL 60s（`:159-176,199-204`）；超限抛 `ProxyRateLimitError`（`HTTPException` + `RateLimitError`，`status_code=429`，`proxy_rate_limit_error.py:312-408`），响应头 `retry-after: <到下一分钟的秒数>`（`:190-197,207-217`），message 形如 `"LiteLLM Rate Limit Handler for rate limit type = … current rpm: 12, rpm limit: 10, current tpm: …, max_parallel_requests: …"`；成功响应加 `x-ratelimit-remaining-requests / x-ratelimit-limit-requests / x-ratelimit-remaining-tokens / x-ratelimit-limit-tokens`（`:953-959`）。`rpm_limit_type / tpm_limit_type`：`best_effort_throughput`（默认）| `guaranteed_throughput` | `dynamic`（`key_management_endpoints.py:2629-2630`）。
- `max_budget` 超限：`BudgetExceededError`，`status_code = litellm.budget_exceeded_status_code`，默认 **422**（注释 "set to 429 to restore the pre-422 budget_exceeded response code"，`__init__.py:400`），message `"Budget has been exceeded! Current cost: X, Max budget: Y"`（`exceptions.py:1196-1221`）；可选 `throttle_on_budget_exceeded` 改为按 `budget_exceeded_throttle_percentage` 削减 tpm/rpm 而非硬拒（`auth_checks.py:7064-7142`）；`soft_budget` 只告警。
- `/key/generate` 完整字段（`key_management_endpoints.py:2595-2652`）：`duration, key_alias, key, team_id, user_id, agent_id, organization_id, project_id, budget_id, end_user_budget_id, models, aliases, config, spend, send_invite_email, max_budget, budget_duration, max_parallel_requests, metadata, guardrails, policies, disable_global_guardrails, throttle_on_budget_exceeded, enable_prompt_caching, permissions, model_max_budget, budget_fallbacks, model_rpm_limit, model_tpm_limit, default_estimated_output_tokens(+_per_model), mcp_rpm_limit, tag_rpm_limit, tpm_limit_type, rpm_limit_type, allowed_cache_controls, blocked, rpm_limit, tpm_limit, tpd_limit, soft_budget, tags, prompts, enforced_params, allowed_routes, allowed_passthrough_routes, denied_passthrough_routes, object_permission, key_type(llm_api|management|read_only|default), auto_rotate, rotation_interval, allowed_vector_store_indexes, router_settings, access_group_ids, budget_limits`。DB 列见 `LiteLLM_VerificationToken`（`schema.prisma:709-774`：`token`（哈希）、`spend`、`total_spend`、`expires`、`models[]`、`blocked`、`tpm_limit/rpm_limit/tpd_limit`、`max_budget`、`budget_duration`、`budget_reset_at`、`model_spend`、`model_max_budget`、`budget_id`、`budget_limits`、`allowed_routes[]`、`key_type`…）。

### 5.3 预算与用量的多实例存储（问题 3）

- 表：`LiteLLM_VerificationToken.spend/total_spend`、`LiteLLM_UserTable`、`LiteLLM_TeamTable`、`LiteLLM_OrganizationTable`、`LiteLLM_BudgetTable`（`schema.prisma:13-63`：`max_budget, soft_budget, max_parallel_requests, tpm_limit, rpm_limit, tpd_limit, model_max_budget, model_tpm_limit, model_rpm_limit, budget_duration, budget_limits, budget_reset_at, budget_reset_count, temp_budget_increase…`）、`LiteLLM_SpendLogs`（`:930-973`，`api_key` 存哈希）、`LiteLLM_BudgetWindowSpend`（`:975-985`，主键 `(entity_type, entity_id, window_duration)`）、`LiteLLM_Daily*Spend`。
- 请求时累加走 **Redis 跨 pod 计数器**；判定读取顺序 `get_current_spend`（`proxy/proxy_server.py:3622-3662`）：Redis（权威）→ 进程内 → 从 DB 重播种 → 调用方 fallback；注释强调 "DualCache.async_get_cache returns stale per-pod values"。
- DB 落盘（`proxy/db/db_spend_update_writer.py`）：事务 `prisma_client.db.tx(timeout=60s)` + `apply_rollup_lock_timeout`（`:628-640`），`update_many(where={token}, data={"spend": {"increment": cost}, "total_spend": {"increment": cost}, "last_active": now})`，按 token 排序 "consistent lock ordering across pods to prevent deadlocks"，重试 `n_retry_times=3`（`:2875-2899`；`proxy/utils.py:9441-9465`）。窗口花费用原生 SQL 原子 upsert（`proxy/db/budget_window_spend_writer.py:48-61`）：
  ```sql
  INSERT INTO "LiteLLM_BudgetWindowSpend" (...) VALUES (...)
  ON CONFLICT (entity_type, entity_id, window_duration) DO UPDATE SET
    spend = CASE WHEN "LiteLLM_BudgetWindowSpend".window_start >= EXCLUDED.window_start
                 THEN "LiteLLM_BudgetWindowSpend".spend + $6 ELSE EXCLUDED.spend END,
    window_start = GREATEST("LiteLLM_BudgetWindowSpend".window_start, EXCLUDED.window_start), ...
  ```
  文件头注释："A row therefore lags real spend by at most one flush interval of increments queued elsewhere"。
- rpm/tpm 跨 pod 需 Redis：`_types.py:2712-2722` "Connection params for the proxy's coordination Redis (cross-pod tpm/rpm rate …)；缺省时 per pod from memory (which admits up to N times …)"。

### 5.4 sibling retry / max_fallbacks / 退避 / 流式（问题 4）

- `max_fallbacks` 默认：`ROUTER_MAX_FALLBACKS = get_env_int("ROUTER_MAX_FALLBACKS", 5)`（`constants.py:68`；签名注释 "Defaults to 5" `_single/litellm__router.py:83`）。`num_retries` 默认 `None` → `DEFAULT_MAX_RETRIES = 2`（`constants.py:159`；docstring "Defaults to 2" `router.py:147`）。
- 退避：见 5.1 `calculate_retry_after`，由 Rust core 通过 `PythonHost.invoke("calculate_retry_after")` + `sleep` 执行（`router_python_host.py:106-124`）。
- 「选下一个 deployment」：Python 侧只剩请求键 `_retry_skipped_deployment_ids`（`router_attempt.py:27`）与 `stamp_attempt_error`（deployment `litellm_params.num_retries` 盖到异常、`failed_deployment_id`，`:202-216`）；选择算法在 Rust core → **unverified**。
- 流式首块后失败：Rust core；Python 侧只有 opt-in 开关 `enable_mid_stream_fallback_continuation`（默认 False；"a chat-completions stream that breaks after plain assistant text has been delivered continues on a fallback deployment via assistant prefill… Streams that emitted tool calls, thinking blocks, audio/images, or constrained output are never continued"，`_single/litellm__router.py:123,172`）→ 代码路径 **unverified**。

### 5.5 后台健康检查与 Health Check Driven Routing（问题 5）

- 开关与默认：`background_health_checks` 默认 False，`health_check_interval` 默认 `DEFAULT_HEALTH_CHECK_INTERVAL = 300`s，`health_check_details` 默认 True，`use_shared_health_check` 默认 False（`proxy/proxy_server.py:7402-7413`；`constants.py:2101`）。`enable_health_check_routing` 默认 **False**（opt-in，`proxy_server.py:7411`，`_single/litellm__router.py:118`）；`health_check_staleness_threshold` 默认 None；`health_check_ignore_transient_errors` 默认 False。
- 循环（`proxy_server.py:4819-5002`）：`while True:` 每 `health_check_interval` 秒跑一轮（有 shared lock 协调多 pod，TTL `DEFAULT_SHARED_HEALTH_CHECK_LOCK_TTL = 60`，结果 TTL `DEFAULT_SHARED_HEALTH_CHECK_TTL = 300`，`constants.py:2102-2107`）。
- 写入路由状态（`proxy_server.py:4707-4759`）：`build_deployment_health_states(healthy, unhealthy)` → `llm_router.health().health_checks.set_deployment_health_states(states)`；`health_check_ignore_transient_errors` 时 429/408 视为健康（`:4719-4725,4753-4757`）；再对不健康端点 `record_failure(model_id, exception, status)` 喂给冷却计数（`:4759`；`router_api.py:1648-1654`）。
- 移出路由与恢复（`router_utils/health_state_cache.py`）：状态 `{is_healthy, timestamp}` 存 `DeploymentHealthStore`（Redis 共享）；"entries older than staleness_threshold are treated as healthy (unknown)"（`:27-31`）；`_extract_unhealthy_ids` 只取 `now - timestamp < staleness_threshold` 的不健康项（`:62-67`）；合并时过期时间 `staleness_threshold * 1.5`（`:52-57`）。阈值 = interval × `DEFAULT_HEALTH_CHECK_STALENESS_MULTIPLIER = 2`（`constants.py:2108`；乘法发生在 Rust core 或 `router_host`，副本未见 → 推断 unverified）。即：**默认 300s×2 = 600s 没有新探测结果就自动恢复**；探测成功写 `is_healthy=true` 也恢复。路由时过滤只在 `enable_health_check_routing` 为真时生效（`proxy_server.py:4715-4717,4739-4740`）。

---

## 六、对 TGW 的可借鉴点

1. **Key 预算两种粒度并存**：llmgateway 的 `usageLimit`（lifetime USD）+ `periodUsageLimit/periodDurationValue/Unit`（固定窗口，单位 hour/day/week/month，从首次使用时刻起循环重置）；bifrost 的「一个主体挂多个不同窗口的 budget 行」；litellm 的 `budget_limits[]` 多窗口。TGW 的「每天 N 次、每 5 小时 M 次」最接近 bifrost/litellm 的多窗口模型：一张 `limit` 表（owner 多态外键 + 窗口长度 + 已用量 + 窗口起点），而不是把阈值塞进 Key 行。
2. **窗口类型二选一**：bifrost 明确区分 rolling（锚定 CreatedAt 的格点，`RollingWindowStart` 纯函数便于集群一致）与 calendar-aligned（仅 1d/1w/1M）；litellm 用「标准化重置时刻 + timezone + reset_time_of_day」。TGW 若需要「按自然日」可参考 calendar 选项，「每 5 小时」则是 rolling。
3. **计数维度分离**：llmgateway 把「请求数（接纳时预付，滑动窗口）」与「token（事后记账，固定桶）」分开，并明示 token 上限是 post-paid；TGW 的 N 次/M 次若按请求数应预付，若按 token 需接受"最后一笔可能超额"。
4. **失败是否计数**：bifrost 的规则最清晰——"上游实际处理了 token 就计费，请求成功才计请求数"；llmgateway 失败不计 USD 但计 RPM；TGW 需明确「被网关拒绝 / 上游 4xx 未消耗 / 中途失败」三类各自是否计入窗口，并对内部重试按 attempt 去重（bifrost 的 `(nonce, request_id, fallback_index, attempt)` 幂等键可直接借鉴）。
5. **Key 级隔离的恢复策略**：llmgateway 的 401/403 永久拉黑 + 连续 3 次错误 30 秒拉黑 + uptime 惩罚；bifrost 的 FailureClass（quota 与 rate_limit 分开、permanent 与 transient 分开、换 Key 不退避）；litellm 的 429 即冷却、单 deployment 组默认不冷却、`allowed_fails_policy` 按异常类型。TGW 的「不可用就下架、恢复后上架」可组合为：401/403/`insufficient_quota` → 下架直至人工或探测恢复；429/5xx → 短冷却（默认 5s–30s）+ 连续失败延长；并像 litellm 一样给「组内只剩一个成员时不冷却」的保护。
6. **流式失败的边界**：三家一致——首块前失败可切换，流开始后只能向客户端发错误（llmgateway 写 SSE `error` + `[DONE]`；portkey 直接 close；bifrost 用 `CheckFirstStreamChunkForError` 把首块错误转成普通错误）。litellm 另有 opt-in 的「纯文本中断后用 assistant prefill 续写」。TGW 应把"首块"作为切换与否的分界线，并记录 `attempted_fallbacks` 之类的元数据。
7. **错误体与响应头**：llmgateway 的 OpenAI/Anthropic 双形态错误体 + RFC 草案 `RateLimit-Policy`/`RateLimit` 头 + `Retry-After`；litellm 的 `retry-after: 到下一分钟` 与 `x-ratelimit-*`；bifrost 的 `Type` = 决策名（`rate_limited/token_limited/request_limited/budget_exceeded`）。注意 llmgateway 预算超限用 401、litellm 默认 422、bifrost 402——TGW 应统一：限流 429 + `Retry-After`，预算 402（或 429），并在 OpenAI 形态 `error.code` 里给稳定码。
8. **多实例一致性**：llmgateway 的「Redis ZSET 滑动窗口 + Postgres `FOR UPDATE SKIP LOCKED` 批量累加」、litellm 的「Redis 计数器权威 + DB `increment` 事务 + 窗口 upsert 带 `GREATEST(window_start)` 守卫」、bifrost 的「边界是持久化行的纯函数 + last_reset/epoch 守卫防旧覆盖新」。TGW 单机版可退化为内存 + SQLite 事务，但表结构应保留 `window_start`/`reset_epoch` 之类的守卫列。
9. **看板接口形态**：llmgateway `/activity?groupBy=model|apiKey|user&timeRange=…` 返回按桶的 `modelBreakdown[]`，bifrost `/api/logs/dashboard` 一次返回 overview/provider_usage/model_rankings/dimension_rankings，litellm 的 `/logs/stats` 区分 `success_rate`（按 attempt）与 `user_facing_success_rate`（按用户请求）。TGW 的「总体与各模型用量」可照 bifrost 的 dashboard 聚合端点设计，并借 litellm 的双成功率口径区分"重试后成功"。
10. **凭据存储**：llmgateway 的下游 Key HMAC 指纹 + 掩码、上游 Key AES-256-GCM + AAD 绑定行/组织 + keyring 轮换，是最完整的 OSS 参照；bifrost 的 SHA-256 `ValueHash` 唯一索引便于按值查找；日志一律只存 hash/引用。
11. **不要照搬的点**：portkey OSS 没有服务端 Key/预算模型（全靠请求头），其预算与 circuit breaker 只是钩子；bifrost 的 circuit breaker 实现不在 OSS；litellm 的核心路由在 Rust，Python 侧默认值仅供参数参考。

---

## 七、未核实项

**llmgateway**
- `inspectImmediateStreamingProviderError` 的具体判定（读多少字节、哪些状态码算即时错误）未读。
- `swrWrap`/Drizzle cache 的多实例失效传播细节（只确认注释 "cache TTL (default 60s)"，`rate-limit-helpers.ts:194-195`）。
- 组织级 RPM 的 `PATH_RATE_LIMITS` 基数与 spend tier 阶梯数值（在 `@llmgateway/shared`，未读）。
- Redis 限流读-判-写非原子（`ZREMRANGEBYSCORE`+`ZCARD` 再 `ZADD`），实际超卖程度未测。

**bifrost**
- circuit breaker 的运行时实现（仅 schema、CLI catalog、UI 页）。
- 集群 "gossip baselines" 的传输与合并细节（只确认检查时叠加 baseline）。
- 流开始后（首块之后）失败的处理路径。
- 429 响应是否带 `Retry-After` 头（未见）。
- VK 级并发上限是否存在（表里没有）。

**portkey-gateway**
- `async-retry` 库的默认退避参数（不在仓库内）。
- 企业版 `preRequestValidator` / `handleCircuitBreakerResponse` 的实际行为（OSS 无实现）。

**litellm**
- Rust core（`litellm/router_rust/`）不在副本：sibling retry 如何选下一个 deployment、`max_fallbacks` 与 `num_retries` 在 core 内的解析、流式首块后失败的代码路径、`cooldown_time`/`allowed_fails` 为 None 时的最终默认值、health staleness 阈值的乘法位置——均 unverified。
- `litellm/litellm_core_utils/duration_parser.py` 不在副本：`budget_duration` 是否支持 `w`/`y`、"标准化重置时刻"的格点规则 unverified（docstring 列 s/m/h/d/mo）。
- `cooldown_times.py`（历史 tpm 冷却公式）在副本中不存在，Python 侧无 tpm↔cooldown 公式；是否仍在 Rust 侧 unverified。
- `budget_exceeded_status_code` 的 429/422 两种取值在响应体上的差异（只确认默认 422）。
- `/ui` 看板未读；`docs/my-website/docs/proxy` 不在副本。
