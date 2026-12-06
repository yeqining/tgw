# deep-02：订阅账号 / 订阅 Key 聚合网关深读笔记（CLIProxyAPI / sub2api / claude-relay-service）

- 调研日期：2026-12-05
- 源码副本：`d:/code/TGW/.research-scratch/repos/`，commit 见 `.research-scratch/repos/MANIFEST.txt`：
  - `cliproxyapi` ← router-for-me/CLIProxyAPI `dbe641f286a489ecb39e3c041c554371e6add864`
  - `sub2api` ← Wei-Shaw/sub2api `cd3a998434e104d250c7339536f781c662137517`
  - `claude-relay-service` ← Wei-Shaw/claude-relay-service `71117dda85eb49c218bfc0809dc39451ebe64fac`（`VERSION` 文件 `1.1.316`）
- 取证规则：所有「源码确认」均来自本次用 Read/Grep 实际打开的文件，行号以该 commit 副本为准；标 **unverified** 的是没找到直接证据或只从结构推断的点。下文「路径:行号」均相对于各仓库根目录。
- 全程只读，未执行仓库内任何脚本 / 构建 / 安装。
- **任务前提修正**：claude-relay-service **不是 Go**，是 Node.js（`package.json` `"main": "src/app.js"`，Express + ioredis + Vue 3 SPA）。CLIProxyAPI 与 sub2api（后端）为 Go。
- 覆盖范围：CLIProxyAPI 与 claude-relay-service 回答全部 9 问；sub2api 按要求重点回答 Q1/Q2/Q3/Q5/Q8，另附 Q4/Q9 的少量已核实事实。

---

## 一、项目概况

### 1.1 CLIProxyAPI（Go）

- 自述（`AGENTS.md:3`）："Go 1.26+ proxy server providing OpenAI/Gemini/Claude/Codex compatible APIs with OAuth and round-robin load balancing."
- 上游凭据两类（源码确认，`config.example.yaml`）：
  - OAuth / 文件型凭据：`oauth.auth-dir: "~/.cli-proxy-api"` 下每个账号一个 JSON（`config.example.yaml:1085-1087`），覆盖 claude / codex / gemini(vertex/aistudio) / antigravity / copilot / kimi / xai / meta / devin 等。
  - API Key 型分组：`api-keys.<provider>[]`，每组一个 `base-url` + `keys[]`，支持 `priority`、`prefix`、`weight`、`request-retry`、`request-scoped-errors`、`disable-cooling`、`models/alias`（`config.example.yaml:650-1081`）。
- 对外 Key：`access.api-keys`（纯字符串列表，`config.example.yaml:139-144`），**不是**上游 Key。
- 核心包：`sdk/cliproxy/auth/`（Manager/"conductor"、selector、scheduler、cooldown，约 14 万行含测试）、`sdk/cliproxy/usage/`、`sdk/access/`、`internal/translator/`、`internal/api/handlers/management/`。
- 配置为 v8 布局（`config-version: 8`），旧 `/v0/management` 仍兼容（`config.example.yaml:1-9`）。
- 文档与源码不一致处：`AGENTS.md:31` 写 `internal/usage/`，实际目录不存在，用量逻辑在 `sdk/cliproxy/usage/`（`ls internal/usage/` → No such file）。

### 1.2 sub2api（Go 后端 + Vue 前端）

- 多平台「订阅账号 → 对外 Key」网关：`Account.Platform` 覆盖 anthropic / openai / gemini / antigravity / grok / kimi / zhipu / minimax / deepseek / opencodego / commandcode / cline / bedrock 等（`internal/service/account.go:95-124`、`account_scheduling_threshold_eval.go:54-65`）。
- 存储：PostgreSQL（ent schema）+ Redis（并发、限流缓存、RPM、粘性会话）。
- 分组即 token group：`api_keys.group_id` → `groups`，账号通过 `account_groups` 多对多入组（`ent/schema/api_key.go:128-131`）。
- 核心文件：`internal/service/gateway_scheduling.go`（2684 行）、`ratelimit_service.go`（3103 行）、`account.go`（3407 行）、`handler/failover_loop.go`、`server/routes/admin.go`、前端 `frontend/src/router/index.ts`。

### 1.3 claude-relay-service（Node.js）

- 自述（`CLAUDE.md`）："多平台 AI API 中转服务"，账号类型 claude-official(OAuth/setup-token) / claude-console / bedrock / ccr / gemini / openai / openai-responses / azure-openai / droid / grok。
- 存储：Redis（账号 Hash `claude:account:{id}`、粘性会话、temp_unavailable、overload、限流计数）。
- 核心文件：`src/services/scheduler/unifiedClaudeScheduler.js`（1924 行）、`src/services/relay/claudeRelayService.js`（3668 行）、`src/services/account/claudeAccountService.js`（3585 行）、`src/utils/upstreamErrorHelper.js`、`src/utils/rateLimitHeaderHelper.js`、`src/middleware/auth.js`。

### 1.4 核心概念对照

| 概念 | CLIProxyAPI | sub2api | claude-relay-service | TGW |
|---|---|---|---|---|
| 上游凭据 | `Auth`（`sdk/cliproxy/auth/types.go:55`） | `Account`（`service/account.go`） | Redis Hash `claude:account:{id}` | 上游 |
| 凭据池/分组 | 同 provider+model 的候选集 | `Group` + `account_groups` | `account-groups` | token group |
| 对外 Key | `access.api-keys[]` | `api_keys` 表 | `api_keys`（`cr_` 前缀） | API Key |
| 挂起态 | `NextRetryAfter` / `Quota.NextRecoverAt` / `ModelStates` | `RateLimitResetAt` / `OverloadUntil` / `TempUnschedulableUntil` / model rate limits | `rateLimitEndAt` / `temp_unavailable:{type}:{id}` / `account:overload:{id}` | 下架 |

---

## 二、CLIProxyAPI 逐问回答

### Q1. 上游凭据建模与池化

**结论（源码确认）**

1. 运行时模型 `Auth`（`sdk/cliproxy/auth/types.go:55-166`）：`ID`、`Provider`、`Prefix`、`Status`、`Disabled`、`Unavailable`、`Attributes map[string]string`（不可变配置，含 `priority`/`weight`）、`Metadata map[string]any`（可变状态）、`Quota QuotaState`、`LastError`、`NextRetryAfter`、`ModelStates map[string]*ModelState`（按模型独立的可用性层）。
   `QuotaState`（`types.go:353-375`）：`Exceeded`、`Reason`、`NextRecoverAt`、`BackoffLevel`，以及只做观测的 `ObservedAt` / `Signals`（上游限流头快照）。

2. 三种策略由 `routing.strategy` 选择（`config.example.yaml:182-183`；`internal/config/config_types.go:580-583`）：
   - `round-robin`（默认）：`RoundRobinSelector.Pick`（`selector.go:1073-1097`）。轮询键 `provider + ":" + canonicalModelLookupKey(model)`，**按上一次选中的 Auth.ID 的后继继续**而非计数器，候选按 ID 排序，避免候选集缩小（重试排除/冷却）时轮询错位：

     ```go
     // selector.go:29-34
     // Rotation continues from the identity of the previous pick rather than from a numeric
     // index. Candidate slices shrink whenever a retry excludes already tried credentials or a
     // credential enters cooldown, and indexing a monotonic counter into a shrinking slice
     // silently re-seats the rotation, which starves some credentials and hammers others.
     ```

     `lastPicked` map 上限 4096 键，满则整体重建（`selector.go:1088-1093, 1116-1120`）。
   - `fill-first`：`FillFirstSelector.Pick` 直接 `available[0]`（`selector.go:1233-1243`）。注释明确其目的：`"This "burns" one account before moving to the next, which can help stagger rolling-window subscription caps (e.g. chat message limits)."`（`selector.go:92-95`）。
   - `weighted-round-robin`：平滑加权（nginx 风格），`WeightedRoundRobinSelector`（`selector.go:41-52, 1132-1231`；`selector_weighted.go`）。权重 `Default=1`、`Max=1_000_000`，非正值即排除（`internal/credentialweight/weight.go:13-30`）。信用上限 ±32 倍池总权重（`selector_weighted.go:848 maxSmoothWeightedCreditRounds int64 = 32`）。候选集暂时缩小时**不**清信用（`selector.go:1148-1152` 注释）。
   - 优先级：`authPriority` 读 `Attributes["priority"]`（`selector.go:801-814`），**数值大者优先**；默认只取最高优先级层（`availableAuthsFromPriorityBuckets(..., allPriorities=false)`，`selector.go:1012-1040`），粘性绑定可跨层。
   - 内层调度器 `authScheduler`/`modelScheduler` 维护 ready/blocked 桶，`pickReadyLocked`（`scheduler.go:1464-1534`）按策略 switch 到 `pickFirst` / `pickRoundRobin` / `pickWeighted`。

3. 无 sticky 策略项；粘滞是独立开关 `routing.session-affinity`（见 Q6），作为 wrapper 套在上述任一 selector 外（`SessionAffinitySelector{fallback Selector}`，`selector.go:1408-1415`）。

### Q2. 上游错误分类与「响应匹配规则 → 动作」

**结论（源码确认）**

1. 状态码 → 动作的落点在 `applyAuthFailureState`（`sdk/cliproxy/auth/conductor_cooldown.go:4473-4715`）：

   | 条件 | 动作 | 位置 |
   |---|---|---|
   | TOS violation | `Disabled=true, Status=StatusDisabled`（永久，保留 OAuth 刷新） | 4508-4521 |
   | 429 且 `isTransientRateLimitResultError`（容量拒绝，非额度） | `transientRateLimitRetryAfter`：Retry-After 优先；显式 0 表示立即可重试（不冷却）；否则走瞬时冷却 | 4522-4537, 116-121 |
   | Cloudflare challenge | 指数退避，下限 10s | 4538-4548, 4115-4128 |
   | `invalid_grant` | 30 分钟 | 4549-4555 |
   | credit balance too low | 30 分钟 | 4556-4562 |
   | 401 | 30 分钟 | 4565-4571 |
   | 402 / 403 | 30 分钟 | 4572-4578 |
   | 404 | 12 小时，或 Retry-After | 4579-4587 |
   | 429（额度） | `Quota.Exceeded=true, Reason="quota"`；有 Retry-After → `max(retryAfter, 10s)`；无 → 指数退避 | 4588-4622 |
   | 408/500/502/503/504/520-526 | `transientErrorCooldown=60s`，或 Retry-After，或 `transient-error-cooldown-seconds` | 4623-4626, 104-138 |
   | 其他 | 瞬时冷却 60s | 4627-4633 |

   常量（`sdk/cliproxy/auth/conductor_refresh.go:40-43`）：

   ```go
   quotaBackoffBase          = time.Second
   quotaBackoffMax           = 30 * time.Minute
   minQuotaCooldownFloor     = 10 * time.Second
   transientErrorCooldown    = time.Minute
   ```

   退避 ladder：`nextQuotaCooldown` = `base × 2^level`，封顶 30 分钟后不再升级（`conductor_cooldown.go:4735-4750`）；**同一窗口内并发的多次 429 只升级一次**（`quotaCooldownAfterFailure`，4722-4732：`if quota.NextRecoverAt.After(now) { return quota.NextRecoverAt, quota.BackoffLevel }`）。后续失败只延长不缩短（4706-4710）。

2. 粒度：凭据级 vs 模型级。`upstream.{codex,claude}.model-level-cooling`（默认 false，`config.example.yaml:535-543`）开启后 429 只冷却该模型；否则凭据级冷却会**传播**到所有兄弟模型的 `ModelStates`（`propagateCredentialQuotaToModelStatesLocked`，`conductor_cooldown.go:3103-3164`），并保留被覆盖的独立层 `credentialQuotaShadow` 以便恢复。

3. 订阅窗口解析（源码确认）：
   - Anthropic：`internal/runtime/executor/helps/claude_ratelimit.go:227-363` `ParseClaudeRateLimitReset`。只在对应窗口 `status == "rejected"` 时采信 `anthropic-ratelimit-unified-{5h,7d,7d_oi}-reset`，加上 `Retry-After`；取**最晚**的 deadline；上限 `maxClaudeRateLimitWindow = 7*24h + 1h`（超出的视为账期边界而非限流）；最后叠加 **1–30 秒随机 fuzz**：

     ```go
     // claude_ratelimit.go:16-18
     defaultClaudeRateLimitFuzzMinSeconds = 1
     defaultClaudeRateLimitFuzzMaxSeconds = 30
     // 350-352
     baseDuration := latestDeadline.Sub(now)
     fuzz := randomClaudeFuzzDuration(minFuzzSec, maxFuzzSec)
     effectiveDuration := baseDuration + fuzz
     ```

     区分 overage-only / 7d_oi-only 拒绝（`isOverageOrFableOnlyRejection`，53-113），这类保持模型级。明确的 per-minute 限流文案不被 unified-reset 拉长（`ParseClaudeRateLimitResetForError`，145-166）。
   - Codex：`internal/runtime/executor/codex_executor_terminal.go:594-615` `parseCodexRetryAfter` 读 body `error.type == "usage_limit_reached"` 的 `resets_at` / `resets_in_seconds`，优先于通用 Retry-After 头（379-389）。`insufficient_quota` / `credit_balance_exhausted` 视为凭据级（`isCodexBillingQuotaError`，576-592）。

4. 可配置规则引擎（源码确认）：`request-scoped-errors`，可挂在 `api-keys.<provider>[]` 组 / 单 key / `oauth.request-scoped-errors.<provider>`：

   ```go
   // internal/config/config_types.go:17-27
   type RequestScopedErrorRule struct {
       Status int `yaml:"status,omitempty"`
       Match []string `yaml:"match,omitempty"`        // 子串包含
       MatchRegexr []string `yaml:"match-regexr,omitempty"`
       Action string `yaml:"action,omitempty"`
   }
   ```

   动作常量（`sdk/cliproxy/auth/conductor_request_scoped_errors.go:41-46`）：`stop`（返回错误，不冷却）、`stop-and-cooldown`、`continue`（换下一个凭据，不冷却）、`continue-and-cooldown`。匹配 `MatchRequestScopedErrorRules`（246-296）：status 必须相等，且 `Match` 子串或 `MatchRegexr` 命中响应体；命中的动作用于给 result 打 `ErrorCodeRequestScoped` 或 `ErrorCodeForceCooldown`（`applyRequestScopedActionToResult`，444-456）。优先级：auth 自带规则 > 组/提供方 > OAuth 提供方（`extractRequestScopedErrorRules`，299-405）。

5. 重试相关配置（`config.example.yaml:239-261`，源码确认）：`routing.retry.request-retry: 3`（首轮之后的额外轮数，仅对 403/408/429/500/502/503/504）、`max-retry-credentials: 0`（每轮最多换几个凭据，0 = 全部）、`max-retry-interval: 30`（轮间最长等待秒数）。`cooldown.disable-cooling`、`save-cooldown-status`（把冷却态持久化为 `.cds` 文件）、`transient-error-cooldown-seconds`（263-274）。解析默认值见 `internal/config/parse.go:71-74`。
6. `quota-exceeded.switch-project` / `switch-preview-model`：**legacy 兼容开关，无运行时效果**。全仓库只有管理 API 读写（`internal/api/handlers/management/quota.go:14-24`）和配置 diff 打印（`internal/watcher/diff/config_diff.go:111-115`）；`config.example.yaml:1487-1492` 自述 "Compatibility-only quota switches have no new v8 counterpart"。

### Q3. 挂起后的恢复

**结论（源码确认）**

1. 纯被动/到点恢复：调度器在每次选号时 `promoteExpiredLocked`（`scheduler.go:1429-1461`）重判 blocked 桶里 `nextRetryAt` 已过的条目，`isAuthBlockedForModel` → `availabilityBlock`（`selector.go:1381-1403`）在恢复时间已过时返回不阻塞。没有后台探测。
2. 成功即清：`clearAuthStateOnSuccess`（`conductor_cooldown.go:3166-3207`）把 `Unavailable/Status/Quota/LastError/NextRetryAfter/forceCooldown*` 全部清零；用 `cooldownRecordedSeq` 水位避免「冷却前发出的旧请求成功」误清冷却（`types.go:154-159` 注释）。
3. 人工：`POST /v0/management/reset-quota`（`internal/api/server_management.go:82`）、`POST /v8/management/routing/cooldown/reset`（`server_management_v8.go:33`）→ `Manager.ResetQuota`（`conductor_cooldown.go:1155`）。
4. **无渐进放量**：冷却到期后凭据立即完整参与轮询。唯一的错峰手段是 Anthropic 窗口 reset 上的 1–30s 随机 fuzz；指数退避 ladder 也只在同一窗口内不重复升级。

### Q4. 主动探测 / 健康检查

**结论（源码确认）**

1. **没有周期性主动探测**。唯一真实推理探测是操作员触发的 `VerifyInference`（`conductor_execution.go:4036`），调用点只有两处：`POST /v8/management/credentials/verify`（`internal/api/handlers/management/auth_files_v8.go:546-651`）和 OAuth 登录完成后（`auth_files_provider_oauth.go:614, 1434`）。
2. 探测请求（`conductor_execution.go:3884-3894`）：

   ```go
   doc := ojson.NewDocString(`{"model":"","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"ping"}]}],"store":false}`)
   if provider == "codex" { _ = doc.Set("max_output_tokens", 16) }  // Codex 拒绝 <16
   ```

   固定到目标账号、独立 session `verify-<id>-<ts>`、**绝不 fallback 到其他凭据**，需完整响应才标 `InferenceVerified`（4033-4035 注释）。
3. 被动观测：`QuotaState.ObserveResponseHeadersForProvider`（`quota_signals.go:38-55`）对 claude/codex/devin 的**每个**响应头做快照（`anthropic-ratelimit-unified-*`、`x-codex-*`、`retry-after`，`isQuotaSignalHeaderForProvider` 197-242），只写 `ObservedAt/Signals`，不触碰调度字段。
4. 另有 OAuth token 自动刷新循环 `auto_refresh_loop.go`（刷新凭据，不是上游可用性探测）。

### Q5. 调用方 API Key、限流、用量

**结论（源码确认）**

1. 对外 Key：`sdk/access/manager.go:45-88` 按序询问 providers；内建 `config-api-key` provider 持有 `access.api-keys` 列表（`sdk/access/types.go:27-46`）。**对调用方没有任何限流**（无令牌桶/滑窗，配置中也无对应段）。
2. 用量：`sdk/cliproxy/usage/manager.go` 是内存队列 → 插件 `HandleUsage`（638-816）。`Record`（26-83）含 `APIKey`、`AuthID`、`Model/Alias`、`Failed/Fail{StatusCode,Body,Code}`、`Detail{InputTokens,OutputTokens,ReasoningTokens,CachedTokens,CacheCreation5m/30m/1h/12hTokens...}`、`ResponseHeaders`。
3. 开关与保留：`observability.usage.usage-statistics-enabled: false`（默认关）、`redis-usage-queue-retention-seconds: 60`（最大 3600，`parse.go:140-145`）。`GET /v0/management/usage-queue` 是**弹出式**消费内存队列（`handlers/management/usage.go:24-43`，`redisqueue.PopOldest`）。名为 redis 实为本地内存，**不依赖 Redis**（`config.example.yaml:1396-1397` "The local Redis RESP usage output is disabled"；本地 KV 为 bbolt）。
4. `GET /v0/management/api-key-usage`（`handlers/management/api_key_usage.go:58-117`）按上游 api-key 聚合 `success/failed` 与 `RecentRequestsSnapshot`：20 桶 × 10 分钟的环形计数（`types.go:331-349`），约 3 小时 20 分钟窗口。
5. 订阅额度窗口跟踪：**不自算**，只把上游 429 的 reset 头折算成 `Quota.NextRecoverAt`；5h 窗口内已用百分比只在 `Signals` 快照里供管理面展示。

### Q6. 会话粘滞

**结论（源码确认）**

1. 目的：复用 Prompt/KV cache、降低 TTFT（`config.example.yaml:215-218`："maximizing Prompt/KV Cache reuse and minimizing TTFT"）。
2. 配置：`routing.session-affinity: false`（默认关）、`session-affinity-ttl: "1h"`、`session-affinity-subagents: true`、`session-affinity-rebind-on: any|quota|never`（`config.example.yaml:200-234`；`config_types.go:585-617`）。
3. 会话 ID 来源优先级（`selector.go:2495-2509`）：`X-Claude-Code-Session-Id` → Claude Code `metadata.user_id` session → `Session-Id` → `X-Session-ID` → `X-Session-Affinity`(OpenCode) → `X-Client-Request-Id`(pi) → `session_id` → `prompt_cache_key`/`conversation.id` → 显式执行会话 → Merkle LCP 前缀匹配（需 ≥2 个共享尾轮）→ 内容哈希兜底 `extractMessageHashIDs`（2575-2754）：取 system/首条 user/首条 assistant 各截 100 字符，`fnv.New64a()` → `msg:%016x`（2742-2754）。
4. 缓存：`SessionCache`（`session_cache.go:31-43`）键 `provider::sessionID::modelKey`（`selector.go:1706`），默认上限 65536 条，每 TTL/2 清理一次（477-492）；命中时 `GetAndRefresh` 续期（124-144）；别名组（alias group）把同一逻辑会话的多个标识绑在一起。已建立的绑定**优先于凭据优先级**（1618-1626 注释）。
5. 失效：`InvalidateAuth` 清掉某凭据的全部绑定（2137-2150）；出错时是否改绑由 `shouldRebindSessionAffinityOnError`（1459-1472）决定：401/402/403/404/429、model-support、Cloudflare、invalid_grant、credit-balance → 改绑；`rebind-on: quota` 下 408/5xx/空流只本次 failover 不改绑（返回 `session_auth_retry` 503）；`never` 返回 `session_auth_unavailable` 429（1556-1571）。

### Q7. 协议转换

**结论（源码确认）**

1. 注册表 `internal/translator/translator/translator.go:15` → `sdk/translator`；`internal/translator/init.go:3-35` 注册的协议族：`openai`(chat-completions / responses)、`claude`、`gemini`、`codex`、`antigravity`、`interactions`，两两方向按目录 `<from>/<to>/` 组织。
2. 代码/注释里体现的已知转换损失：
   - thinking 块签名不兼容即**整块丢弃**：`antigravity/claude/antigravity_claude_request.go:254` `"dropped thinking block with incompatible signature"`；`tool_use` 的 signature 字段被丢（287）。
   - `redacted_thinking` 在 Responses 协议无对应类型，借 `encrypted_content` 携带并用前缀标记还原（`claude/openai/responses/claude_openai-responses_response.go:120-127` `ClaudeResponsesRedactedThinkingPrefix = "claude-redacted-thinking:"`）；"The marker is not a valid signature for any provider, so a foreign upstream drops the block"。
   - `responses->claude` 丢弃无搜索结果的 web_search 引用（`claude_openai-responses_request.go:268`）、未映射类型的 input item（716）、不被支持的 assistant prefill（1059-1064）。
   - Codex 加密 reasoning 回放靠进程内缓存补回：`internal/cache/codex_reasoning_replay_cache.go:17-38`，TTL 1h、10240 条、单会话 256 轮/16MiB。
   - `requests.payload.{default,override,override-raw,filter,replace}` 规则在**所有**内置转换之后、发送之前最后执行一次（`AGENTS.md` "Payload configuration MUST be the final semantic barrier"；`config.example.yaml:310-418`）。

### Q8. 管理面

**结论（源码确认）**

1. 两套前缀：`/v0/management/*`（deprecated，`internal/api/server_management.go:28-201`）与 `/v8/management/*`（`server_management_v8.go:12-72`）。`secret-key` 为空则整组 404。
2. 鉴权（`internal/api/handlers/management/handler.go:348-504`）：接受 `Authorization: Bearer <key>` 或 `X-Management-Key`；`management.allow-remote: false` 时只允许 `127.0.0.1`/`::1`；**5 次失败封 IP 30 分钟**；`secret-key` 明文在启动时被 bcrypt 哈希（`config.example.yaml:119-120`，`parse.go:116-118`）；本地还可接受运行时生成的 `localPassword`（482-489）。
3. v8 配置 API 是**路径式读写 + ETag/If-Match CAS**：`GET/PUT/PATCH/DELETE /v8/management/config/*path`（`config_v8.go:29-277`），路径只索引 YAML 键不索引数组元素（147 注释），写入用 `WriteConfigFileCAS`，冲突返回 412/409。
4. 关键运维路由：`/v8/management/credentials`(+`/verify`、`/refresh`、`/status`、`/fields`)、`/routing/cooldown/reset`、`/observability/usage/api-keys`、`/observability/usage/queue`、`/observability/requests/in-flight`、`/observability/logs/*`、`/requests/api-call`。
5. 控制面板：单文件 `management.html` 从 GitHub release 拉取（`panel-github-repository`），`disable-control-panel` 可关（`config.example.yaml:124-136`）。

### Q9. 凭据存储加密、日志脱敏

**结论（源码确认）**

1. **静态不加密**：OAuth 凭据为明文 JSON，目录 `0o700`、文件 `0o600`（`sdk/auth/filestore.go:105, 144`）；`access.api-keys` 与上游 key 明文在 `config.yaml`。全仓库 grep `encrypt|aes|cipher` 只命中 TLS cipher suites。管理 Key 是唯一 bcrypt 哈希的。
2. 日志脱敏：`util.MaskSensitiveHeaderValue`（`internal/util/provider.go:227-241`）对头名含 `authorization|api-key|apikey|token|secret|cookie` 的值打码；`MaskSensitiveQuery`；`internal/logging/diagnostic.go:22-45` 三条正则把 `access_token=...`、`Bearer xxx`、URL userinfo 替换为 `[REDACTED]`；请求日志写头时一律过 mask（`request_logger_format.go:123, 728`）；配额信号值拒绝含 CR/LF 的头值防日志伪造（`quota_signals.go:161-174`）；`SanitizeRenewalMessage` / `SanitizeUpstreamErrorSummary`（`selector.go:224-383`）。

---

## 三、sub2api 逐问回答（重点 Q1/Q2/Q3/Q5/Q8，附 Q4/Q9）

### Q1. 账号建模与池化

**结论（源码确认）**

1. `Account` 核心字段（`ent/schema/account.go:64-102`）：`platform`、`type`（api_key/oauth/setup-token/cookie/bedrock…）、`credentials` JSONB（结构随 type，明文）、`extra` JSONB（配额快照等）、`concurrency`（默认 3）、`priority`（**默认 50，越小越优先**）、`load_factor`。运行态字段：`OverloadUntil`、`RateLimitResetAt`、`TempUnschedulableUntil`、`TempUnschedulableReason`、`SessionWindowStart/End`、模型级限流（`accountModelRateLimits`）。
   `IsSchedulable()`（`service/account.go:194-215`）：

   ```go
   if !a.IsActive() || !a.Schedulable { return false }
   if a.AutoPauseOnExpired && a.ExpiresAt != nil && !now.Before(*a.ExpiresAt) { return false }
   if a.OverloadUntil != nil && now.Before(*a.OverloadUntil) { return false }
   if a.RateLimitResetAt != nil && now.Before(*a.RateLimitResetAt) { return false }
   if a.TempUnschedulableUntil != nil && now.Before(*a.TempUnschedulableUntil) { return false }
   if a.SupportsAccountQuota() && a.IsQuotaExceeded() { return false }
   ```

2. 选择算法 `SelectAccountWithLoadAwareness`（`service/gateway_scheduling.go:100-794`）分四层，**没有 round-robin / 加权**：
   - Layer 1 模型路由（276）：分组可按模型配置显式账号列表 `group.GetRoutingAccountIDs(model)`，优先级高于粘性。
   - Layer 1.5 粘性会话（523-643）：无模型路由时命中粘性账号，需通过平台/模型/渠道/窗口费用/RPM/配额全部 gate，否则落到 Layer 2。
   - Layer 2 负载感知（645-777）：候选先过 `isAccountSchedulableForQuota` / `isAccountSchedulableForWindowCost` / `isAccountSchedulableForRPM`，然后**分层过滤**：

     ```go
     // gateway_scheduling.go:738-749
     // 分层过滤选择：优先级 →（可选）最早重置 → 负载率 → LRU
     candidates := filterByMinPriority(available)
     if cfg.PreferSoonestReset { candidates = filterBySoonestReset(candidates) }
     candidates = filterByMinLoadRate(candidates)
     selected := selectByLRU(candidates, preferOAuth)
     ```

     `selectByLRU`（1683-1739）取 `LastUsedAt` 最旧者，并列时随机。`PreferSoonestReset`（`config.go:1589-1592`）是"use-it-or-lose-it"：先用尽 5h 窗口最早重置的账号。
   - Layer 3 兜底排队（779-793）：都满则给 `AccountWaitPlan`（`fallback_wait_timeout` / `fallback_max_waiting`）。
   - 负载率 ≥100 的账号直接剔除（730）；并发槽位由 Redis `concurrencyService` 原子获取（`tryAcquireAccountSlot`，1193）。
3. OpenAI 另有「高级调度器」（`service/openai_account_scheduler.go`，3207 行，`IsOpenAIAdvancedSchedulerStickyWeightedEnabled`，`ratelimit_service.go:139-145`）—— **unverified**，未读。

### Q2. 上游错误分类与规则机制

**结论（源码确认）**

1. 入口 `RateLimitService.HandleUpstreamError`（`service/ratelimit_service.go:333-607`），顺序：
   - 池模式账号默认不改状态，除非命中显式 `temp_unschedulable_rules`（342-349）。
   - `custom_error_codes` 开启后，不在列表内的状态码一律跳过处理（353-356；`account.go:1390-1424`）。
   - 529 → `handle529`（2064-2101）：`overload_cooldown_minutes`（管理面可改，回退默认 10）→ `SetOverloaded`。
   - 模型不存在 → 模型级冷却 30 分钟（`upstreamModelNotFoundCooldown`，2625-2641）。
   - **Anthropic 官方 5h/7d 窗口耗尽优先于用户 429 规则**（371-390）：

     ```go
     // ratelimit_service.go:371-374
     // Anthropic official 5h / 7d window exhaustion is a hard account limit.
     // It must take precedence over user-configured 429 temp-unsched rules,
     // otherwise a broad "rate limit" keyword rule can shorten a multi-hour
     // cooldown to a local temporary pause.
     ```

   - 400 `organization has been disabled` / Anthropic `credit balance` / `identity verification` → 永久禁用（434-451）。
   - 401：OAuth 账号 → 失效缓存 + `oauth_401_cooldown_minutes`（默认 10）临时停调（484-538）；缺 `refresh_token` 或 OpenAI `token_invalidated|token_revoked` / `{"detail":"Unauthorized"}` → `SetError` 永久。
   - 402：国产供应商等 → 可恢复停调；`deactivated_workspace` / 其他 → 永久。
   - 403 → `handle403`；OpenAI 403 默认冷却 10 分钟、180 分钟窗口内 3 次即禁用（`openAI403CooldownMinutesDefault=10, openAI403DisableThreshold=3, openAI403CounterWindowMinutes=180`，93-97）。
   - 429 → `handle429`（1247-1397）：
     - OpenAI：`x-codex-*` 头中 `used_percent >= 100` 的窗口（7d 优先于 5h）按 `reset-after` 冷却（1444-1476）；未到 100% 的 429 回退兜底。
     - Anthropic：`calculateAnthropic429ResetTime` 选实际被拒窗口，`SetRateLimited(resetAt)`，并把 `SessionWindow` 反推为 `[resetAt-5h, resetAt)`（1300-1320）。
     - 无 reset 头：`rate_limit_429_cooldown` 管理设置，默认 **5 秒**（`defaultRateLimit429CooldownSeconds=5`，上限 7200，75-78、1399-1440），避免把非真实限流封 5h。
   - 其余 5xx：只记日志不改状态（599-603）。
2. 可配置「响应匹配 → 动作」：`temp_unschedulable_enabled` + `temp_unschedulable_rules`（存于 `credentials`，`account.go:135-149, 444-493`）：

   ```go
   type TempUnschedulableRule struct {
       ErrorCode       int      `json:"error_code"`
       Keywords        []string `json:"keywords"`
       DurationMinutes int      `json:"duration_minutes"`
       Description     string   `json:"description"`
       Scope           string   `json:"scope,omitempty"` // "account" | "model"
   }
   ```

   匹配 `matchTempUnschedulableRules`（2809-2834）：状态码相等 + 关键词子串（小写、body ≤64KB）；`triggerTempUnschedulable`（2908-2970）写 `TempUnschedState`（含 `TriggeredAt/StatusCode/MatchedKeyword/RuleIndex/ErrorMessage`）到 `SetTempUnschedulable` 或模型级 `SetModelRateLimit`。scope 为空时：模型已知且非 401 → 模型级；凭据级 401（OAuth / `token_invalidated`）始终账号级（2735-2777）。401 二次命中升级为 `SetError`（2848-2866）。
3. 重试与切换：`handler/failover_loop.go` 同账号重试默认 3 次（500ms 起指数退避，上限 8s；33-41）；单请求最多切换账号 10 次（Gemini 3；`handler/gateway_handler.go:84-85`）；池模式 `pool_mode_retry_count` 默认 3（上限 10）、`pool_mode_retry_status_codes` 默认 `[401,403,429]`（`account.go:1259-1306`）。

### Q3. 挂起后的恢复

**结论（源码确认）**

1. 到点自动恢复：`IsSchedulable` 对三个 `Until` 字段做时间比较；配额日/周窗口按 `fixed`（按时区自然日/周）或滚动周期自动过期（`account.go:3076-3139`）。**无渐进放量**，到期即满额可调度。
2. 阈值型停调自动恢复到窗口 reset：`ApplyAccountSchedulingThreshold`（`ratelimit_service.go:165-229`）把账号 `SetTempUnschedulable(until=窗口reset)`，同值不重复写（`accountHasSameSchedulingThresholdPause`）。
3. 人工/测试恢复：`POST /admin/accounts/:id/recover-state`、`/clear-rate-limit`、`/reset-quota`、`DELETE /temp-unschedulable`（`server/routes/admin.go:400-416`）→ `RecoverAccountState`（2296-2329）清 error / rate-limit / overload / temp-unsched / model-rate-limit；`RecoverAccountAfterSuccessfulTest` 在测试成功后调用。另有「定时测试计划」`/admin/scheduled-test-plans`（738-748）—— 实现 **unverified**，未读。

### Q4. 主动探测（补充）

**结论（源码确认）**

1. Channel Monitor 是**周期主动探测**：每个监控独立 goroutine + ticker（`service/channel_monitor_runner.go:35-47`），`interval_seconds` 15–3600、`jitter_seconds` 随机偏移（`channel_monitor_const.go:33-35`，`runner.nextDelay` 77-90），并发池 5。
2. 探测内容是**算术挑战并校验答案**：操作数 1–50、`max_tokens=50`（`const.go:44-46, 128-129`），状态 `operational / degraded(>6s) / failed(答案错) / error`（`channel_monitor_checker.go:59-110`，`const.go:16-17`）；路径按 provider（`/v1/chat/completions`、`/v1/messages`、`/v1beta/models/%s:generateContent`…，`const.go:48-59`）。模式 `probe | quota | quota_probe`（74-80），quota 模式零 LLM 成本、快照缓存 5 分钟。监控自身的 `api_key` 用 AES 加密（见 Q9）。
3. **监控不改账号调度状态**（grep 确认 service 层无 monitor → `SetTempUnschedulable/SetOverloaded/SetRateLimited` 调用），只产生状态/历史/告警。V2 模式改为被动聚合真实流量错误分类（`channel_monitor_v2.go:54-74` 的 17 类 taxonomy），"active probes are retired in v2 mode"（`const.go:212-215`）。

### Q5. 对外 API Key、限流、用量、订阅窗口

**结论（源码确认）**

1. `api_keys` 表（`ent/schema/api_key.go:36-117`）：`key`、`user_id`、`group_id`、`status`、`ip_whitelist/blacklist`、`quota/quota_used`（USD）、`expires_at`、**窗口限流** `rate_limit_5h / rate_limit_1d / rate_limit_7d`（USD，0 = 不限）与 `usage_5h/1d/7d`、`window_5h/1d/7d_start`。
2. 算法：**首次使用锚定的固定窗口**。SQL（`repository/api_key_repo.go:833-836`）：

   ```sql
   usage_5h = CASE WHEN window_5h_start IS NOT NULL AND window_5h_start + INTERVAL '5 hours' <= NOW() THEN $1 ELSE usage_5h + $1 END,
   window_5h_start = CASE WHEN window_5h_start IS NULL OR window_5h_start + INTERVAL '5 hours' <= NOW() THEN NOW() ELSE window_5h_start END,
   ```

   Redis 侧同语义的 Lua `updateRateLimitUsageScript`（`repository/billing_cache.go:106-136`）。判定 `evaluateRateLimits`（`service/billing_cache_service.go:641-697`）：过期窗口内存置 0 并异步重置 DB + 失效缓存；`limit > 0 && (usage >= limit || usage+pending > limit)` → `ErrAPIKeyRateLimit{5h,1d,7d}Exceeded`。窗口常量 `RateLimitWindow5h=5h / 1d=24h / 7d=7*24h`（`service/api_key.go:19-21`）。单位是**美元**，不是次数。
3. RPM：`checkRPM`（`billing_cache_service.go:934-1007`）两层——分组 override 或 `group.rpm_limit`，再 `user.rpm_limit` 全局上限；Redis 按分钟键 `{prefix}{userId}:{minute}` 原子自增（`repository/user_rpm_cache.go:67-74`），是**固定 1 分钟窗口**，Redis 故障 fail-open。
4. 依赖：PostgreSQL + Redis（ent、`concurrency_service.go`、缓存）。
5. 订阅额度窗口跟踪（上游侧）：
   - Anthropic 账号 `session_window_utilization`（5h）/ `passive_usage_7d_utilization`；OpenAI `codex_5h/7d_used_percent` + `reset_at`；国产 Coding Plan `<provider>_5h_used_percent/weekly_reset_at`（`account_scheduling_threshold_eval.go:180-311, 361-399`）。这些快照来自响应头采样（`samplePassiveUsageFromHeaders`，`ratelimit_service.go:2206`）。
   - **阈值挂在上游**：管理设置 `account_scheduling_thresholds`（按平台，默认 100 = 关闭；`setting_update.go:565-571`；平台白名单 `domain_constants.go:138-147`），单账号可用 `credentials["account_scheduling_threshold"]` 覆盖（1–100；`threshold_eval.go:29, 123-170`）。命中则停调至该窗口 reset（见 Q3）。
   - 账号级费用阈值：`window_cost_limit`（5h 窗口 USD）+ `window_cost_sticky_reserve`（粘性会话保留额度，`account.go:3143-3155`；`gateway_scheduling.go:1335-1391` `WindowCostStickyOnly`）；`base_rpm` + `rpm_sticky_buffer`（`account.go:3227-3298`）。
   - 账号配额：`quota_limit / quota_daily_limit / quota_weekly_limit`，重置模式 `fixed|rolling` + 时区（`account.go:2652-2800`）。

### Q6. 粘滞（补充）

- `stickySessionTTL = time.Hour`（`service/gateway_service.go:39`）。`GenerateSessionHash`（998-1049）：`metadata.user_id` 中的 session → 带 `cache_control: ephemeral` 的内容哈希 → `ClientIP + UA + APIKeyID + system + messages` 摘要。命中时 `RefreshSessionTTL`（`gateway_scheduling.go:585-587`）。`checkAndRegisterSession` 限制单账号会话数（1479）。

### Q8. 管理面

**结论（源码确认）**

1. 前端页面（`frontend/src/router/index.ts:425-729`）：`/admin/dashboard`、`/admin/ops`、`/admin/audit-logs`、`/admin/users`、`/admin/groups`、`/admin/channels`、`/admin/channels/pricing`、`/admin/channels/monitor`、`/admin/subscriptions`、`/admin/accounts`、`/admin/plugins`、`/admin/announcements`、`/admin/proxies`、`/admin/redeem`、`/admin/promo-codes`、`/admin/settings`、`/admin/risk-control`、`/admin/prompt-audit`、`/admin/usage`、`/admin/affiliates/*`、`/admin/orders/*`；用户侧另有 `/usage`、`/keys`、`/available-channels`、`/monitor`。
2. 管理 API 全部挂在 `/api/v1/admin/*`（`server/routes/admin.go:26`），中间件链：adminAuth(JWT) → `panelRateLimiter.Global()` → auditLog → `AdminComplianceGuard` → 敏感操作额外 `stepUpAuth`(2FA)（26-34）。按域分注册函数：
   - 仪表盘 `registerDashboardRoutes`（283-298）：`/dashboard/snapshot-v2`、`/stats`、`/realtime`、`/trend`、`/models`、`/groups`、`/api-keys-trend`、`/users-trend`、`/users-ranking`。
   - 账号 `registerAccountRoutes`（362-429）：CRUD、`/:id/test`、`/:id/recover-state`、`/:id/refresh`、`/:id/clear-error`、`/:id/clear-rate-limit`、`/:id/reset-quota`、`GET|DELETE /:id/temp-unschedulable`、`/:id/schedulable`、`/:id/stats|usage|today-stats`、`/batch*`、`/bulk-update`、配额查询（`/openai/accounts/:id/quota`、`/cn-providers/accounts/:id/quota|balance`、`/grok/accounts/:id/quota`）。
   - 分组 `registerGroupRoutes`（331-358）：CRUD、`/rate-multipliers`、`/rpm-overrides`、`/composite-routes`、`/model-allowlist-candidates`。
   - 系统设置 `registerSettingsRoutes`（573-620）：`GET|PUT /settings`、`/settings/overload-cooldown`、`/settings/rate-limit-429-cooldown`、`/settings/panel-rate-limit`、`/settings/stream-timeout`、`/settings/admin-api-key`（重生成需 step-up）。
   - 运维 `registerOpsRoutes`（193-279）：`/ops/concurrency`、`/ops/account-availability`、`/ops/realtime-traffic`、`/ops/alert-rules|alert-events|alert-silences`、`/ops/errors`、`/ops/upstream-errors`、`/ops/requests`、`/ops/dashboard/*`、`/ws/qps`。
   - 用量 `registerUsageRoutes`（713-724）：`/usage`、`/usage/stats`、`/usage/cleanup-tasks`。
   - 其他：`/channel-monitors`（802-828）、`/scheduled-test-plans`（738-748）、`/error-passthrough-rules`（750-759）、`/users/:id/platform-quotas`（321-323）、`/api-keys/:id`（186-190）。

### Q9. 加密与脱敏（补充）

- 账号 `credentials` **明文 JSONB**（`ent/schema/account.go:74-82` 注释直接写 `"access_token": "..."`）。AES-256-GCM（`repository/aes_encryptor.go:16-95`，密钥来自 `cfg.Totp.EncryptionKey` 64 hex）只用于：TOTP、channel monitor `api_key`、S3/备份密钥、插件配置、ollama cookie、安全审计端点 token（grep 调用点确认）。
- 前端脱敏：`SensitiveCredentialKeys`（`service/account_credentials_redact.go:5-15`）列出 `access_token/refresh_token/api_key/cookie/password/private_key...` 永不回传；PUT 时 `MergePreservingSensitiveCreds` 保留未提交的敏感键。对外 API Key 的存储方式（哈希/明文）**unverified**。

---

## 四、claude-relay-service 逐问回答

### Q1. 上游凭据建模与池化

**结论（源码确认）**

1. 账号按平台分 Redis Hash（`claude:account:{id}` 等），类型 `accountType` ∈ claude-official / claude-console / bedrock / ccr / gemini / openai / …；关键字段 `priority`（默认 50，越小越优先）、`schedulable`、`isActive`、`status`、`lastUsedAt`、`rateLimitStatus/rateLimitedAt/rateLimitEndAt`、按模型家族的 `{family}RateLimitedAt/{family}RateLimitEndAt`（`claudeAccountService.js:1506-1511`）。
2. 选择 `UnifiedClaudeScheduler.selectAccountForApiKey`（`scheduler/unifiedClaudeScheduler.js:180-512`）顺序：
   - 全局强制会话绑定（仅 claude-official 生效，不可用直接抛 `SESSION_BINDING_ACCOUNT_UNAVAILABLE`，188-228）。
   - `ccr,` 模型前缀 → 只走 CCR 池（241-244）。
   - API Key 绑定专属账号 `claudeAccountId`：**默认不回退共享池**（`config.claude.dedicatedAccountFallback` 默认 false，`config/config.example.js:47-50`），依次检查账号限流 → 模型家族限流 → `temp_unavailable` → `schedulable`（269-354）。
   - `claudeAccountId = "group:<id>"` → `selectAccountFromGroup`（246-259；实现 1529，**unverified** 未细读）。
   - Console / Bedrock 专属绑定（不可用回退池，358-426）。
   - 粘性映射命中且账号可用 → 复用（431-462）。
   - 否则 `_getAllAvailableAccounts` → `sortAccountsByPriority` → **取第一个**（482-487）。
3. 排序函数（`utils/commonHelper.js:217-232`）：`priority` 升序 → `lastUsedAt` 升序（从未使用优先）→ `createdAt` 升序。等价于「按优先级分层 + 层内 LRU」，**没有 round-robin / 加权**。

### Q2. 上游错误分类

**结论（源码确认）**

1. 非流式分支 `relay/claudeRelayService.js:786-995`（流式 2966-3020 同构）：

   | 状态 | 动作 | TTL 默认 |
   |---|---|---|
   | 401 | 计数 + `markTempUnavailable(401)`，清粘性 | 1800s |
   | 400/403 且 body 含 organization disabled | `markAccountBlocked`（持久） | — |
   | 403 | `markTempUnavailable(403)`；先同账号重试最多 2 次（间隔 2s，693-730） | 1800s |
   | 529 | `markAccountOverloaded`（仅当 `CLAUDE_OVERLOAD_HANDLING_MINUTES>0`，默认 **0 关闭**，上限 1440）+ temp unavailable | 600s |
   | 5xx | `_handleServerError` → temp unavailable；503 更短 | 503: 60s；其他 5xx/504: 300s |
   | 429 "Extra usage required" | 不标记（244-256） | — |
   | 429 且模型家族窗口被拒（如 7d_oi→opus） | `markAccountModelRateLimited(family, reset)` 只停该家族 | 到 reset |
   | 429 且账号窗口被拒 | `markAccountRateLimited(reset)` + temp unavailable(retryAfter)；**无权威 reset 头则不标记、直接透传**（942-981；`claudeAccountService.js:1438-1448`） | 到 reset |

2. TTL 来源 `utils/upstreamErrorHelper.js:10-23`：`server_error 300 / service_unavailable 60 / overload 600 / auth_error 1800 / timeout 300 / rate_limit 300`，可被 `config.upstreamError.*`（`config.example.js:247-256`）覆盖；上游 retry-after 派生的 TTL **钳制到 `maxCustomTtlSeconds` 1800**（19-23、329-343）。Claude 官方账号可账号级覆盖：`temp_unavailable_disabled`、`ttl503Seconds`、`ttl5xxSeconds`（83-150）。
3. 窗口选择 `utils/rateLimitHeaderHelper.js:129-201`：① 与请求模型家族匹配且 `status=rejected` 的模型级窗口（`7d_oi`→opus）→ scope `model`；② 被拒的账号级窗口（5h/7d）取**最晚** reset → scope `account`；③ 兜底 `anthropic-ratelimit-unified-reset` 并钳制到 `maxModelRateLimitFallbackSeconds`（默认 3600，`config.example.js:54-60`）。文件头注释（13-19）明确 `unified-reset` 会漂移，不能直接当作家族限流时长。
4. **没有通用「响应匹配 → 动作」规则引擎**，分类靠状态码 + 少量文案嗅探（`extra usage`、`exceed your account's rate limit`、`organization has been disabled`、`only authorized for use with claude code`）。

### Q3. 挂起后的恢复

**结论（源码确认）**

1. 惰性恢复：`isAccountRateLimited`（`claudeAccountService.js:1775-1820`）在 `now >= rateLimitEndAt` 时自动 `removeAccountRateLimit` 并把因限流自动停调的账号恢复 `schedulable='true'`（1735-1748）；`temp_unavailable` 与 `overload` 都是 Redis `SETEX`，到期自然消失（`upstreamErrorHelper.js:355-366`；无 TTL 的异常键自愈删除 397-404）。
2. 周期恢复：`rateLimitCleanupService` 每 5 分钟（`app.js:703-710`；`rateLimitCleanupService.js:14-44`）扫描 openai/claude/console 账号清过期限流、清 Console 配额超限、**主动刷新等待中的 Claude token**（防止 5h/7d 等待期 token 过期，92-93），并发 webhook 恢复通知（125-127）。
3. 请求成功即清 401/5xx 计数、限流、过载（`claudeRelayService.js:1018-1041`）。无渐进放量、无随机错峰。

### Q4. 主动探测

**结论（源码确认）**

1. **有周期探测**：`accountTestSchedulerService.js` 用 node-cron 为每个账号建独立任务，默认 cron `0 8 * * *`、模型 `claude-sonnet-4-5-20250929`（`routes/admin/claudeAccounts.js:1001-1025`），每 60s 刷新配置（`:15`）。
2. 探测请求 `utils/testPayloadHelper.js:38-63`：`messages=[{role:user, text:"hi" + cache_control ephemeral}]`、system 为 Claude Code 提示词、`maxTokens=1000`、流式；结果写 `saveAccountTestResult` + `setAccountLastTestTime`（`_runAccountTest`，192-263）。**只记录结果，不改调度状态**；Gemini/OpenAI 的测试是占位（282-311）。
3. 手动：`POST /admin/claude-accounts/:accountId/test`（SSE 流式，961-971）。Azure 的 `healthCheckAccount` 是桩实现（`azureOpenaiAccountService.js:468-499` "暂时返回成功状态"）。

### Q5. 对外 API Key、限流、用量

**结论（源码确认）**

1. Key 格式 `cr_` + 64 hex（`config.example.js:17`；`apiKeyService.js:2319-2321`），存储为 `sha256(key + ENCRYPTION_KEY)`（2324-2329）。
2. 每 Key 限流（`middleware/auth.js:1057-1185`）：`rateLimitWindow`（分钟）、`rateLimitRequests`、`tokenLimit` 或 `rateLimitCost`、`dailyCostLimit`。**首次请求锚定的固定窗口**：Redis `rate_limit:window_start:{keyId}` 带 `PX`，过期后重置三计数器；超限返回 429 附 `resetAt/remainingMinutes`。另有每 Key 并发上限（Redis Sorted Set，约 950-1055）。全局 IP 限流已禁用（2035-2037）。
3. 依赖 Redis。用量：`getUsageStats/getUsageRecords`（`apiKeyService.js:2332+`），`tokenUsageRetention` 30 天，成本由 `pricingService` 计算；对外 Key **不跟踪** 5h 窗口，上游账号的 5h 窗口以 `sessionWindowStart/End` 记录（`claudeAccountService.js:1463-1466`）和 `updateSessionWindowStatus`（`claudeRelayService.js:1011-1016`）。

### Q6. 会话粘滞

**结论（源码确认）**

1. 哈希来源 `utils/sessionHelper.js:12-140`：`metadata.user_id` 内的 session → 带 `cache_control: ephemeral` 的内容 `sha256[:32]` → system 文本 → 首条消息。
2. 存储 `unified_claude_session_mapping:{hash}`，TTL `STICKY_SESSION_TTL_HOURS` 默认 1h（`unifiedClaudeScheduler.js:1282-1290`）；仅当剩余 < `renewalThresholdMinutes`（默认 0 = 不续期）才续期（1321-1362）。
3. 失效：限流 / 临时不可用 / 未授权时删除（1374-1376、1409-1412、1470-1472）；映射账号不可用时删除并重选（454-459）；并发满额时可清（1298-1318）。

### Q7. 协议转换

**结论（源码确认）**

1. 入站（`app.js:332-369`）：`/api`、`/claude`（Anthropic Messages）、`/api`+`/openai` 统一路由（Chat Completions / Responses）、`/gemini`、`/azure`、`/droid`、`/grok`。
2. 转换器：`services/openaiToClaude.js`（OpenAI chat → Claude）、`services/codexToOpenAI.js`（Responses SSE → `chat.completion.chunk`，`reasoning_summary_text.delta` → `reasoning_content`，41-42）、`services/anthropicGeminiBridgeService.js`（Claude ↔ Gemini，含 thinking signature 清洗与缓存 349-360、`THOUGHT_SIGNATURE_FALLBACK` 61）、`claudeRelayService.js` 的工具名改写（`_toPascalCaseToolName` 284-293、随机后缀 304-307）。
3. 已知损失：**OpenAI system 消息被整体替换为 Claude Code 默认系统提示词**（仅 Xcode 提示词例外，`openaiToClaude.js:34-52`，日志写 "ignored custom prompt"）；`n, presence_penalty, frequency_penalty, logit_bias, user` 被忽略（69-70）；thinking signature 不合法则置空或用缓存补（`anthropicGeminiBridgeService.js:1069-1077`）。

### Q8. 管理面

**结论（源码确认）**

1. 挂载 `/admin`（`app.js:354`），鉴权 `authenticateAdmin`（`middleware/auth.js:1360-1472`）：Bearer / cookie `adminToken` / `x-admin-token` → Redis 会话，24h 不活跃过期。SPA 在 `/admin-next/`，页面：Dashboard、ApiKeys、Accounts、UserManagement、ApiStats、RequestDetails、Settings、QuotaCards、BalanceScripts、AccountUsageRecords、ApiKeyUsageRecords（`web/admin-spa/src/views/`）。
2. 路由聚合 `routes/admin/index.js:37-62`：api-keys、claude-accounts、claude-console-accounts、gemini/azure-openai/responses/droid/grok 账号、dashboard、usage-stats、account-balance、system、concurrency、claude-relay-config、sync、service-rates、quota-cards、error-history、request-details，以及 `/account-groups`、`/ccr-accounts`、`/bedrock-accounts`、`/gemini-accounts`、`/openai-accounts`。
3. 关键端点：`GET|POST /admin/api-keys`、`PUT /api-keys/:keyId`、`PATCH /api-keys/:keyId/expiration`、`/api-keys/batch*`、`/api-keys/tags*`、`/api-keys/deleted`、`/api-keys/:keyId/restore|permanent`（`routes/admin/apiKeys.js:177-2769`）；`/admin/claude-accounts` CRUD、`/:id/refresh|reset-status|toggle-schedulable|test|test-history|test-config|test-sync`、`/usage`、`/update-all-profiles`（`claudeAccounts.js:393-1154`）。

### Q9. 凭据加密、日志脱敏

**结论（源码确认）**

1. 敏感字段 AES-256-CBC，密钥由 `ENCRYPTION_KEY` 经 `scryptSync(salt)` 派生并缓存，随机 IV，格式 `iv:ciphertext`（`claudeAccountService.js:60, 1255-1356`）。API Key 见 Q5 为 SHA-256 加盐哈希。
2. 日志脱敏 `utils/tokenMask.js:12-47`：`maskToken` 默认 **可见 70%**（只遮中间 30%）——脱敏强度弱；`errorSanitizer.js`、`sanitizeErrorForClient` 剥离 `[codex/codex]` 路由标识（`upstreamErrorHelper.js:502-513`）。

---

## 五、对 TGW 的可借鉴点

1. **错误分类分三层，且上游窗口头优先于用户规则**：状态码 → 响应体关键词 → 厂商窗口头。sub2api 明文规定 Anthropic 5h/7d 窗口耗尽压过任何用户 429 规则（`ratelimit_service.go:371-374`），claude-relay-service 按「被拒窗口自身的 reset」而非 `unified-reset`（`rateLimitHeaderHelper.js:13-19`），CLIProxyAPI 对 5h/7d/7d_oi 分别只在 `rejected` 时采信并区分 overage-only。TGW 的「响应匹配规则 → 动作」应把厂商窗口解析做成不可被覆盖的内置前置层。
2. **规则引擎的两套范式**：CLIProxyAPI `request-scoped-errors{status, match, match-regexr, action ∈ stop|stop-and-cooldown|continue|continue-and-cooldown}`——动作同时回答「本次请求是否换号」与「是否冷却」；sub2api `temp_unschedulable_rules{error_code, keywords, duration_minutes, scope ∈ account|model}`——回答「冷却多久、冷却到哪一层」。TGW 可合并为 `{match, scope: upstream|model, action: switch|stop, cooldown: duration|until-reset}`。
3. **挂起粒度至少两级**：凭据级 vs 模型/模型家族级。三家都有：CLIProxyAPI `ModelStates` + `model-level-cooling` + 凭据冷却向兄弟模型传播（`propagateCredentialQuotaToModelStatesLocked`）；sub2api `scope` + `accountModelRateLimits`；claude-relay-service `{family}RateLimitEndAt`（7d_oi → opus）。TGW 的「上游下架」应区分整上游与单模型。
4. **到点恢复 + 随机错峰，但都不做渐进放量**：CLIProxyAPI 在窗口 reset 上加 1–30s fuzz、同窗口内退避不重复升级；其余两家纯到点即满额。TGW 需求里的「恢复后自动上架」可补一个**半开探测 / 慢启动**（如恢复后先放 1 并发或先发 1 次 ping）——这是三家共同空白，可作为差异化点。
5. **阈值挂上游（订阅窗口）**：sub2api `account_scheduling_thresholds`（按平台、单账号可覆盖）在 5h/7d `used_percent` 超阈值时提前下架直到窗口 reset，并用 `window_cost_sticky_reserve` / `rpm_sticky_buffer` 给粘性会话留余量；`PreferSoonestReset` 的 use-it-or-lose-it 选号也值得借鉴。
6. **阈值挂对外 Key**：sub2api `rate_limit_5h/1d/7d`（USD、首次使用锚定的固定窗口、Redis Lua + PG 双写、异步重置）与 claude-relay-service `rateLimitWindow/Requests/Cost + dailyCostLimit`，都返回带 `resetAt` 的 429。TGW「每天 N 次 / 每 5 小时 M 次」若要按**次数**计，两家都没有现成的次数版滑窗；若接受固定窗口，直接照搬锚定逻辑即可。
7. **会话粘滞的目的与实现**：均为 prompt cache 复用；哈希源优先 `metadata.user_id` session / 显式头，其次 `cache_control` 内容哈希，最后首消息哈希。可借鉴 CLIProxyAPI 的 `rebind-on: any|quota|never`（瞬时错误只本次 failover、不改绑）和「绑定优先于优先级」规则，以及 sub2api 为粘性会话保留额度的做法。
8. **主动探测的定位**：三家都把探测结果与调度解耦（sub2api monitor 只观测+告警；claude-relay 定时测试只记录；CLIProxyAPI verify 需人工触发）。探测内容上 sub2api 的「算术挑战 + 校验答案 + >6s 记 degraded + interval jitter」最完整；CLIProxyAPI 的「固定账号、独立 session、绝不 fallback、最小 token」最省额度。TGW 若要「探测确认可用后再上架」，需要在它们之上把探测结果写回上架状态（三家都没做）。
9. **管理面**：CLIProxyAPI 的路径式配置 API + ETag/If-Match CAS 适合单机 YAML；sub2api 的「按域分注册 + 审计中间件 + 敏感操作 step-up 2FA + 运维页（并发/账号可用性/实时流量/上游错误/告警）」最接近 TGW 看板需求（账号、用量、调度状态、限流设置齐全）。
10. **安全基线**：上游凭据静态加密只有 claude-relay-service（AES-256-CBC）和 sub2api 部分字段（AES-256-GCM）做了；CLIProxyAPI 明文 + 0600。日志脱敏 CLIProxyAPI 最完整（头名关键词 mask、正则 redact、CR/LF 过滤）；claude-relay-service 的 `maskToken` 只遮 30%，不应照搬。

---

## 六、未核实项

**CLIProxyAPI**
- `Home` 模式（`CLIProxyAPIHome` 控制面、`conductor_home.go` 2246 行）未读，Home 开启时冷却与并发由 Home 接管（`quotaCooldownDisabledForAuthWithConfig` 59-62）。
- 加权 WRR 的信用补偿、动态池（`selector_weighted.go` 大段）只读了注释与常量，未逐行验证。
- `openai-compatibility` 的「同 alias 内部模型池」轮转（`config.example.yaml:1070-1080`）实现未读。
- `markResult`（`conductor_execution.go`/`conductor_cooldown.go:1669-2499`）内部对 streaming 中途失败、`streamHeaderError`、continuity 的细分处理未逐条核对；Q2 表格以 `applyAuthFailureState` 的分支为准。
- `auth_cache.go`（bcrypt 校验缓存）细节未读。

**sub2api**
- `openai_account_scheduler.go`（3207 行）「高级调度器 sticky weighted」的算法与开关条件未读。
- `scheduled-test-plans` 的执行逻辑、是否在成功后调用 `RecoverAccountAfterSuccessfulTest` 未读。
- `error_passthrough_rule`（管理 CRUD 在 `admin.go:750-759`）的语义未读，不确定是否是另一套「响应匹配 → 透传」规则。
- 对外 API Key 的存储方式（哈希或明文）未核实；`ent/schema/api_key.go:37` 的 `key` 字段定义只看到 `field.String("key")`。
- 粘性会话 hash 混入 `APIKeyID`（`gateway_service.go:1040`）是否意味着不同 Key 不共享会话，未读 cache key 组成。
- Redis 是否为硬依赖：`checkRPM` 等处 fail-open，但并发槽位 `concurrencyService` 为 nil 时的退化路径（`tryAcquireByLegacyOrder`）只看了入口。

**claude-relay-service**
- `selectAccountFromGroup`（`unifiedClaudeScheduler.js:1529`）分组内选号逻辑未读。
- `cleanupErrorAccounts` / `cleanupTempErrorAccounts`（`app.js:685-686`）的恢复语义未读；`markAccountUnauthorized` / `markAccountBlocked` 内部未读（只见调度器包装层）。
- OpenAI / Gemini 账号的 429 与窗口处理（`unifiedOpenAIScheduler.js`、`openaiAccountService.js`）未读，Q2 表格只覆盖 Claude 路径。
- 是否存在非会话的静态管理 Key：`authenticateAdmin` 只认 Redis 会话 token；`claudeRelayConfig` 路由未读，不排除另有 API Key 方式。
- 对外 Key 并发限制的具体算法（Sorted Set score 构成）未读。
