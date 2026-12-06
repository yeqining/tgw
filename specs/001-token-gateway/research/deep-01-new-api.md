# deep-01：QuantumNous/new-api 深读笔记（渠道健康 / 重试 / 选路 / 多 Key / Token / 看板 / 限流）

- 调研日期：2026-12-05
- 源码副本：`d:/code/TGW/.research-scratch/repos/new-api`，commit `04dfcbb7128982d78b63a2ecb15f6d20c7305f44`（见 `.research-scratch/repos/MANIFEST.txt`）。`VERSION` 文件为空，`common/constants.go:14` 写死 `var Version = "v0.0.0"`（构建时替换），`go.mod` 声明 `go 1.26.10`，`web/package.json` version `1.0.0`。
- 对照组：`songquanpeng/one-api` commit `8df4a2670b98266bd287c698243fff327d9748cf`，只在必要处对比。
- 取证规则：下文所有「源码确认」均来自本次用 Read/Grep 实际打开的文件；行号以该 commit 的副本为准。标 **unverified** 的是没有在源码里找到直接证据、或只从结构推断的点。
- 全文只用只读工具阅读，未执行仓库内任何脚本/构建。

---

## 一、项目概况

### 1.1 定位与结构

- 自述：`README.md` 标题 "New API — An AI gateway for models, applications, and agents"，one-api 的下游分支，`NOTICE` 文件保留上游声明。
- 后端 Go + Gin；目录职责（源码确认）：
  - `router/`：`relay-router.go`（对外 `/v1/**` 中继路由）、`api-router.go`（`/api/**` 管理 API）、`channel-router.go`（渠道管理，Casbin 权限路由）。
  - `middleware/`：`auth.go`（`TokenAuth` 对外 Key 鉴权 + 用户组解析）、`distributor.go`（选渠道）、`model-rate-limit.go`、`rate-limit.go`。
  - `controller/`：`relay.go`（重试主循环）、`channel-test.go`（渠道测试与健康检查）、`channel.go`、`token.go`、`log.go`、`usedata.go`（看板数据）、`system_task_handlers.go`（定时任务）。
  - `service/`：`channel.go`（`ShouldDisableChannel` / `DisableChannel` / `EnableChannel` / `ShouldEnableChannel`）、`relay_error.go`（`DecideRelayRetry`、`ProcessChannelError`）、`channel_select.go`（选渠道）、`request_policy.go`（决策留痕）。
  - `model/`：`channel.go`、`token.go`、`ability.go`、`channel_cache.go`、`log.go`、`usedata.go`、`usedata_flow.go`、`option.go`、`request_policy.go`。
  - `setting/operation_setting/`：`status_code_ranges.go`、`operation_setting.go`（禁用关键词）、`monitor_setting.go`、`channel_affinity_setting.go`、`log_setting.go`。
  - `relaykit/`：协议无关的错误类型 `types/error.go`、脱敏 `relayconvert/kitutil/mask.go`、渠道设置 DTO `dto/channel_settings.go`。
- 前端 `web/`：React 19 + TanStack Router（文件路由 `src/routes/`）+ TanStack Query + shadcn 风格组件，页面按 feature 放在 `web/src/features/<feature>/`（源码：`web/AGENTS.md` 技术栈表、`routes/` 目录清单）。

### 1.2 核心概念对照（源码确认）

| new-api 概念 | 对应 TGW 概念 | 关键事实 |
|---|---|---|
| Channel（渠道） | 上游 | 一条上游配置：`type`（厂商枚举）、`key`（上游 Key，多 Key 用换行分隔）、`base_url`、`models`（逗号分隔）、`group`（逗号分隔）、`priority`、`weight`、`status`、`auto_ban` |
| Token（令牌） | 对外 Key | 签发给调用方的 `sk-...` Key，带额度 / 模型白名单 / 分组 / 过期时间 / IP 白名单 |
| Ability | 路由索引 | `(group, model, channel_id)` 复合主键的扁平表，由 channel 的 models×group 笛卡尔积生成 |
| Group | token group 的近似物 | 既是渠道的标签也是令牌的选择器；令牌 `group="auto"` 时按 `AutoGroups` 顺序跨组重试 |
| User | — | 令牌与额度归属；限流主体是用户 |

### 1.3 一次中继请求的中间件链（源码确认）

`router/relay-router.go:71-93`：

```go
relayV1Router := router.Group("/v1")
relayV1Router.Use(middleware.RouteTag("relay"))
relayV1Router.Use(middleware.SystemPerformanceCheck())
relayV1Router.Use(middleware.TokenAuth())
...
relayV1Router.Use(middleware.ModelRequestRateLimit())
{
    httpRouter := relayV1Router.Group("")
    httpRouter.Use(middleware.Distribute())
```

即：`TokenAuth`（校验令牌、解析分组）→ `ModelRequestRateLimit` → `Distribute`（首次选渠道）→ `controller.Relay`（内部重试循环）。

---

## 二、逐问回答

### Q1. 渠道被自动禁用的精确条件

**结论（源码确认）**

1. 判定函数 `service.ShouldDisableChannel(err *types.NewAPIError)`，位于 `service/channel.go:65-92`；执行函数 `service.DisableChannel(channelError types.ChannelError, reason string)`，位于 `service/channel.go:30-53`；调用点 `service.ProcessChannelError`，`service/relay_error.go:63-77`。

2. 触发条件是四路的「或」，且必须同时满足三个前置开关：
   - 前置开关 A：全局 `common.AutomaticDisableChannelEnabled`（默认 **false**，`common/constants.go:134`）。
   - 前置开关 B：渠道级 `AutoBan`（`channels.auto_ban`，gorm `default:1`，`model/channel.go:51`；`GetAutoBan()` 在 `358-363`）。在 `ProcessChannelError` 里 `ShouldDisableChannel(err) && channelError.AutoBan` 两者同时成立才会调用 `DisableChannel`（`relay_error.go:69-74`），而 `DisableChannel` 内部还会再检查一次 `channelError.AutoBan`（`service/channel.go:34-37`）。
   - 前置开关 C：错误不是「本地错误」。
   - 四路触发（`service/channel.go:76-91`）：

```go
	switch RelayErrorSource(err) {
	case "channel":
		return true          // channel:* 错误码：Key/配置错误，任何请求都会失败
	case "local":
		return false         // new-api 自己抛出的错误，请求可能根本没到上游
	}
	if types.IsSkipRetryError(err) {
		return false
	}
	if operation_setting.ShouldDisableByStatusCode(err.StatusCode) {
		return true          // 状态码区间，默认只有 401
	}
	lowerMessage := strings.ToLower(err.Error())
	search, _ := AcSearch(lowerMessage, operation_setting.AutomaticDisableKeywords, true)
	return search             // 错误文案关键词（Aho-Corasick）
```

3. 各路细节：
   - **状态码**：`AutomaticDisableStatusCodeRanges = []StatusCodeRange{{Start: 401, End: 401}}`，`setting/operation_setting/status_code_ranges.go:17`；匹配函数 `shouldMatchStatusCodeRanges` 对 100–599 之外的状态码直接返回 false（`102-115`）。可在后台改，option key `AutomaticDisableStatusCodes`（`model/option.go:184`、`445-447` 附近的 case）。
   - **错误类型**：`channel:` 前缀错误码（`relaykit/types/error.go:374-379` `IsChannelError`），具体枚举 `relaykit/types/error.go:58-64`：`channel:no_available_key`、`channel:param_override_invalid`、`channel:header_override_invalid`、`channel:model_mapped_error`、`channel:aws_client_error`、`channel:invalid_key`、`channel:response_time_exceeded`。`RelayErrorSource`（`service/request_policy.go:105-124`）把它归类为 `"channel"`。
   - **关键词**：`AutomaticDisableKeywords` 默认 7 条（`setting/operation_setting/operation_setting.go:8-16`）："Your credit balance is too low"、"This organization has been disabled."、"You exceeded your current quota"、"Permission denied"、"The security token included in the request is invalid"、"Operation not allowed"、"Your account is not authorized"；加载时转小写（`22-32`）；匹配用 Aho-Corasick `service.AcSearch`（`service/str.go:132`）。option key `AutomaticDisableKeywords`（`model/option.go:183`）。
   - **响应时间阈值**：只在定时健康检查里生效，不在请求路径上。`controller/channel-test.go:983-994`：当 `AutomaticDisableChannelEnabled && !shouldBanChannel` 且耗时 `> ChannelDisableThreshold*1000ms` 时，构造 `channel:response_time_exceeded`（HTTP 408）并禁用。`ChannelDisableThreshold` 默认 **5.0** 秒（`common/constants.go:133`），为 0 时视为 10000000ms 不触发（`1116-1119`）。

4. **是否排除调用方自身导致的错误**：是。`RelayErrorSource` 为 `"local"` 的错误一律不禁用（`service/channel.go:79-80`）。`"local"` 的判定（`service/request_policy.go:105-124`）：错误类型为 `new_api_error` 且错误码不是 `do_request_failed`（→`"transport"`）、不在 `read_response_body_failed / bad_response_status_code / bad_response / bad_response_body / empty_response / aws_invoke_error`（→`"upstream"`）之列，且内层没有包裹其他 relay 错误。源码注释原文（`service/channel.go:72-75`）："Channel key and config errors fail for every request, so they disable. Errors new-api raised itself never do: the request may not have reached the upstream, and their message can carry client input that would otherwise match a disable keyword."。另外 `skipRetry` 标记的错误也不禁用（`82-84`）。
   - 注意边界：上游返回的 400（如请求体非法）状态码是 `"upstream"` 来源，但不在 401 区间、不在重试区间，也不含关键词 → 不禁用也不重试，直接返回调用方（见 Q3）。

5. **有没有次数/时间窗阈值**：请求路径上**没有**。一次命中即调用 `DisableChannel`，`ProcessChannelError` 用 `gopool.Go` 异步执行（`relay_error.go:71-73`）。唯一的「阈值」是健康检查的响应时间阈值 `ChannelDisableThreshold`。one-api 同样无次数阈值（`one-api/monitor/manage.go:11-44`：401 / 固定 error.type / code / 文案 contains 即禁用）。

6. **开关配置位置与默认值汇总**（源码确认）：

| 配置 | option key | 默认值 | 位置 |
|---|---|---|---|
| 全局自动禁用 | `AutomaticDisableChannelEnabled` | `false` | `common/constants.go:134`；`model/option.go:51`、`444-445` |
| 全局自动启用 | `AutomaticEnableChannelEnabled` | `false` | `common/constants.go:135`；`model/option.go:52`、`446-447` |
| 渠道级 | `channels.auto_ban` | `1`（开） | `model/channel.go:51`、`358-363` |
| 禁用状态码 | `AutomaticDisableStatusCodes` | `401` | `status_code_ranges.go:17` |
| 禁用关键词 | `AutomaticDisableKeywords` | 7 条 | `operation_setting.go:8-16` |
| 响应时间阈值 | `ChannelDisableThreshold` | `5.0`（秒） | `common/constants.go:133` |
| 重试次数 | `RetryTimes` | `0` | `common/constants.go:143` |

   这些 key 在 `model/request_policy.go:66` 被归为 "request policy option"，通过 `PATCH /api/option/request_policy`（`router/api-router.go:217`）整组校验后写入（`UpdateRequestPolicyOptions`，`request_policy.go:211-247`）；前端对应页面 `/system-settings/request-policies/$section`。

7. **禁用动作本身**：`model.UpdateChannelStatus(channelId, usingKey, status, reason)`，`model/channel.go:861-968`。
   - 状态常量（`common/constants.go:271-274`）：`ChannelStatusEnabled=1`、`ChannelStatusManuallyDisabled=2`、`ChannelStatusAutoDisabled=3`。
   - 保护：请求失败不能覆盖管理员的手动禁用——`if status == ChannelStatusAutoDisabled && channelCache.Status == ChannelStatusManuallyDisabled { return false }`（`893-895`，DB 侧 `928-930` 再查一次），否则自动恢复会在之后把它重新启用。
   - 副作用：更新内存缓存 `CacheUpdateChannelStatus` 并从 `group2model2channels` 各索引里删除该渠道（`model/channel_cache.go:257-280`）；同步 `abilities.enabled`（`917`）；关闭该渠道的活动 WebSocket；通过 `NotifyChannelWatchers` 发通知（`service/channel.go:41-51`）。
   - 多 Key 渠道走 `handlerMultiKeyUpdate` 只禁用单个 Key（见 Q5）。
   - 跨节点传播：手动改状态（`usingKey==""` 且非自动禁用）会 `BumpSyncTopic` 立即广播；自动禁用留给周期性 `SyncChannelCache`（注释 `862-867`）。

### Q2. 禁用后的恢复

**结论（源码确认）**

1. **是否定时测试**：是，但默认关闭。`MonitorSetting`（`setting/operation_setting/monitor_setting.go:11-16`）：
   - `AutoTestChannelEnabled` 默认 **false**；`AutoTestChannelMinutes` 默认 **10**（分钟）；`ChannelTestMode` 默认 `"scheduled_all"`（可选 `"auto_ban_only"`、`"passive_recovery"`）；`ChannelTestConcurrency` 默认 **1**（上限 32）。默认值见 `monitor_setting.go:29-34`。
   - 环境变量可覆盖：`CHANNEL_TEST_FREQUENCY`（正整数则强制开启并用该分钟数、模式设为 `scheduled_all`）、`CHANNEL_TEST_ENABLED`（bool）（`41-55`）。
   - 调度：`channelTestHandler`（`controller/system_task_handlers.go:53-93`），`Enabled()` 读 `AutoTestChannelEnabled`，`Interval()` 读分钟数（≤0 回退 10），交给系统任务框架按 DB lease 去重执行（多 master 只跑一份）。
   - 手动「测试所有渠道」：`GET /api/channel/test` 入队同一任务，`Mode=scheduled_all, Notify=true`（`channel-test.go:1184-1210`）。单渠道：`GET /api/channel/test/:id?model=&endpoint_type=&stream=`（`890-953`）。
   - 测试哪些渠道：跳过 `ChannelStatusManuallyDisabled`（`1164-1179`、`1059`）；`auto_ban_only` 只测 `auto_ban=1` 的；`passive_recovery` 只测 `status==AutoDisabled` 的且不禁用（`allowDisable := mode != passive_recovery`，`1153`）。

2. **测试通过后如何重新启用**：`service.ShouldEnableChannel(newAPIError, status)`（`service/channel.go:94-105`）：需要 `AutomaticEnableChannelEnabled`（默认 **false**）为真、无错误、且渠道当前 `status == ChannelStatusAutoDisabled`。调用点 `controller/channel-test.go:1007-1010`：

```go
	if result.localErr == nil && !isChannelEnabled && service.ShouldEnableChannel(newAPIError, channel.Status) {
		service.EnableChannel(channel.Id, common.GetContextKeyString(result.context, constant.ContextKeyChannelKey), channel.Name)
```

   `EnableChannel` → `model.UpdateChannelStatus(id, usingKey, ChannelStatusEnabled, "")` → 恢复缓存索引、`abilities.enabled=true`、发通知（`service/channel.go:55-63`）。手动启用的渠道（status=2）永不被自动恢复。

3. **测试用什么模型和内容**（`controller/channel-test.go`）：
   - 模型优先级（`131-144`）：请求指定 `model` → 渠道 `test_model` 字段 → 渠道模型列表第一个 → 兜底 `"gpt-4o-mini"`。
   - 端点自动探测（`148-181`）：默认 `/v1/chat/completions`；模型名含 `rerank`→`/v1/rerank`；含 `embedding`/前缀 `m3e`/含 `bge-`/含 `embed`→`/v1/embeddings`；含 `codex`→`/v1/responses`；Codex 类型渠道默认用 Responses 端点且自动测试走流式（`46-55`、`713-715`）。
   - 请求体 `buildTestRequest`（`746-888`）：chat 为 `Messages:[{role:"user", content:"hi"}]`，`MaxTokens:16`（reasoning o 系列 `MaxCompletionTokens:16`；`thinking` 模型 50 且非 claude；`gemini` 3000）；Claude `MaxTokens:16, content:"hi"`；Responses `Input:[{"role":"user","content":"hi"}]`；Embeddings `Input:["hello world"]`；Rerank 固定 query/documents；Image `Prompt:"a cute cat", N:1, Size:"1024x1024"`。
   - 成功判定：HTTP 200 且 `DoResponse` 无错且响应体校验通过（`validateTestResponseBody`，`703-711`：解析 `error.message`、流式必须含 `data:` 事件）。

4. **是否消耗上游额度**：会。测试是真实请求：走 `adaptor.DoRequest`（`481`），结束后 `settleTestQuota` 按价格计算 quota 并 `model.RecordConsumeLog(... TokenName:"Model test" ...)`（`545-562`）——即消耗上游额度并在本地记一条消费日志（记在 root 用户名下，`resolveChannelTestUserID`，`86-101`）。对订阅制 Key 意味着每次健康检查占用一次配额。

5. **one-api 对照**：one-api 用 `testAllChannels` 定时（`one-api/controller/channel-test.go:297 AutomaticallyTestChannels(frequency)`，`main.go:84`），默认模型 `"gpt-3.5-turbo"`（`channel-test.go:39`），无模式/并发/端点选择。new-api 把它搬进系统任务框架并加了三种模式。

### Q3. 请求失败后的重试

**结论（源码确认）**

1. **重试次数来源**：全局 `common.RetryTimes`，默认 **0**（即默认不重试；`common/constants.go:143`），option key `RetryTimes`（`model/option.go:171`、`666-667`）。主循环 `controller/relay.go:203`：

```go
	for ; retryParam.GetRetry() <= common.RetryTimes; retryParam.IncreaseRetry() {
```

   即总尝试次数 = `RetryTimes + 1`。没有渠道级/令牌级覆盖。

2. **哪些错误重试**：`service.DecideRelayRetry(c, err, retryTimes)`（`service/relay_error.go:18-57`），单一决策函数，按顺序：
   - 命中渠道亲和且规则要求 strict → `stop/strict_session`（`24-30`）。
   - 请求被 pin 到固定渠道（管理员用 `sk-xxx-<channelId>` 指定）→ `stop/pinned_channel`（`31-33`；`dto.ChannelConstraints.SuppressesRetry()`）。
   - `channel:*` 错误 → **retry**（`34-36`，先于 skipRetry 判断）。
   - `skipRetry` 标记 → `stop/non_retryable_error`（`37-39`）。本地错误（读请求体失败、请求非法、GenRelayInfo 失败、选不到渠道等）都带 `ErrOptionWithSkipRetry()`（`controller/relay.go:152-162`、`346-349`）。
   - 剩余次数 `<= 0` → `stop/attempt_budget_exhausted`。
   - 2xx → stop；状态码 `<100 || >599` → **retry**（`unrecognized_status`）。
   - 永不重试：状态码 `504`、`524`，错误码 `bad_response_body`（`status_code_ranges.go:31-38`）→ `stop/system_retry_exclusion`。
   - `ShouldRetryByStatusCode(code)` 命中 `AutomaticRetryStatusCodeRanges` → **retry**；否则 `stop/status_not_retryable`。
   - 默认重试区间（`status_code_ranges.go:21-29`）：`100-199, 300-399, 401-407, 409-499, 500-503, 505-523, 525-599`。即 **400、408 不重试**（调用方错误），**401/403/429 重试**，5xx 除 504/524 外重试。option key `AutomaticRetryStatusCodes`（`model/option.go:185`）。
   - 决策结果写入日志 `admin_info.request_policy`（`service.RecordPolicyFailure`，`request_policy.go:129-148`），每次尝试含 `attempt / channel_id / status / error_code / error_source / decision{action,reason,source} / health`。

3. **重试如何选下一个渠道**：`getChannel` → `service.CacheGetRandomSatisfiedChannel(retryParam)` → `model.GetRandomSatisfiedChannel(group, model, retry, filters)`。
   - **不维护「已失败渠道」集合**。重试序号 `retry` 被当作「优先级层序号」：`sortedUniquePriorities[retry]`（`model/channel_cache.go:171-174`），即第 1 次重试落到第二高优先级层，第 2 次重试落到第三层；`retry >= 层数` 时钳到最低层（同一层内重新加权随机，**可能再次抽到同一渠道**）。
   - 失败渠道若被自动禁用，`CacheUpdateChannelStatus` 会把它从 `group2model2channels` 删除（`channel_cache.go:266-279`），下次自然排除；但 `DisableChannel` 是 `gopool.Go` 异步执行（`relay_error.go:71-73`），与下一次 `getChannel` 之间存在竞态（源码可推断，未实测）。
   - 渠道亲和会「消耗一次尝试但不占优先级层」：`MarkChannelAffinityUsed` 设 `ginKeyChannelAffinityRetryOffset=1`（`service/channel_affinity.go:691-693`），`priorityRetry = max(retry - offset, 0)`（`channel_select.go:152`、`208`）。亲和规则默认 `SkipRetryOnFailure:true`（`channel_affinity_setting.go:134`、`149`），命中后失败直接 `stop/strict_session`。
   - `group="auto"` 且令牌 `cross_group_retry=true`：当前组用满 `RetryTimes` 后切下一个 `AutoGroups` 组并把 retry 归零（`channel_select.go:183-194`，示例流程注释 `105-118`）。
   - 每次尝试的渠道 id 追加到 `use_channel`，日志打印 `retry: a->b->c`（`controller/relay.go:214`、`265-269`；`AppendUsedChannel`，`channel_select.go:423-425`），并写入消费日志 `admin_info.use_channel`（前端类型 `usage-logs/types.ts:208`）。
   - 每次重试都会 `SetupContextForSelectedChannel` 重新取 Key（多 Key 渠道可能换 Key，`middleware/distributor.go:717`）并重新 `GetBodyStorage` 重放请求体（`relay.go:220-230`）。

4. **哪些错误直接返回调用方**：所有 `decision.Action != "retry"` 的（见上）。返回前在 `defer` 里统一处理（`controller/relay.go:103-131`）：`ToOpenAIError/ToClaudeError`（脱敏上游地址）、附 request id、按中继格式输出 JSON。

5. **流式已开始输出后失败**：
   - 一旦进入 `StreamScannerHandler`（`relay/helper/stream_scanner.go:120`），它**没有返回值**，中途错误只记录到 `StreamStatus`（`MarkFailed`，`relay/common/stream_status.go:142-158`；软错误 `RecordError` 保留最多 20 条 `87-100`），不返回 `NewAPIError`，因此**不触发重试、不触发渠道禁用**；`MarkRequestPolicySuccess` 会把 `stream.IsNormalEnd() && !HasErrors() && outcome in {"", "completed"}` 为假的请求记为 `stop/stream_not_successful`（`request_policy.go:150-166`），结果写入日志 `other.stream_status`（前端 `usage-logs/types.ts:338-344`：`status/end_reason/error_count/end_error/errors`）。
   - 上游在首字节前返回非 200（如 429/5xx）→ 正常走 `RelayErrorHandler` 生成 `NewAPIError` → 可重试。
   - 例外：Claude 渠道开启 `PingIntervalEnabled` 心跳后响应头已提交，此时若失败，`defer` 里检测 `c.Writer.Written() && Content-Type 为 text/event-stream` 就用 `writeRelayStreamError` 把错误事件写进同一个流（`controller/relay.go:109-113`、`272-287`），不再输出 JSON。心跳默认关闭（`general_setting.go:28-29`：`PingIntervalEnabled=false, PingIntervalSeconds=60`）。

### Q4. 同一模型多渠道的选路算法

**结论（源码确认）**

1. **数据表 `abilities`**（`model/ability.go:18-26`）：

```go
type Ability struct {
	Group     string  `json:"group" gorm:"type:varchar(64);primaryKey;autoIncrement:false"`
	Model     string  `json:"model" gorm:"type:varchar(255);primaryKey;autoIncrement:false"`
	ChannelId int     `json:"channel_id" gorm:"primaryKey;autoIncrement:false;index"`
	Enabled   bool    `json:"enabled"`
	Priority  *int64  `json:"priority" gorm:"bigint;default:0;index"`
	Weight    uint    `json:"weight" gorm:"default:0;index"`
	Tag       *string `json:"tag" gorm:"index"`
}
```

   由 `channel.AddAbilities/UpdateAbilities` 按 `models × groups` 生成，`Enabled = channel.Status==Enabled`，`Priority/Weight` 冗余自渠道（`237-276`、`284-352`）；渠道改状态时 `UpdateAbilityStatus(channelId, status==Enabled)` 同步 `enabled` 列（`354-356`）；`FixAbility()` 可全量重建（`378-433`）。可见：**优先级/权重是渠道级属性，不能按 (group, model) 单独设置**（`abilities` 虽有列但只从渠道拷贝）。

2. **内存缓存**：`group2model2channels map[group]map[model][]channelId`（只含启用渠道，按优先级降序）与 `channelsIDM map[id]*Channel`（`model/channel_cache.go:20-21`），`InitChannelCache` 全量重建（`31-113`），`SyncChannelCache(frequency)` 周期同步（`115-121`）；`MemoryCacheEnabled=false` 时退化为每次查 DB（`123-132`）。

3. **算法 `model.GetRandomSatisfiedChannel(group, model, retry, filters)`**（`model/channel_cache.go:123-223`）：
   1. 取 `group2model2channels[group][model]`；为空时用路由规范化名（去 `@` 修饰等，`ratio_setting.RoutingMatchModelName`）再查一次（`137-144`）。
   2. 过 `filters`（请求路径、任务插件身份等，`filterCandidateIDs`）。
   3. 收集去重优先级并降序排序；`retry` 钳到 `[0, 层数-1]`；`targetPriority = sortedUniquePriorities[retry]`（`157-174`）。→ **首次请求只看最高优先级层；重试逐层降级**。
   4. 在该层内按权重加权随机，带平滑：`sumWeight==0` 时每个渠道有效权重 100；`sumWeight/len < 10` 时 `smoothingFactor=100`（`194-220`）。
   - DB 回退路径 `model.GetChannel`（`ability.go:120-185`）用 `ORDER BY priority DESC, weight DESC`，权重按 `Weight+10` 抽样。
   - 没有「最少连接 / 最快响应 / 熔断计数」之类策略；`response_time`、`balance` 只用于列表展示与排序（`channel.go:88-95`）。

4. **分组如何参与**（`middleware/auth.go:633-650`）：令牌 `group` 非空则必须是用户可用组且在 `GroupRatio` 中（或为 `"auto"`），然后 `ContextKeyUsingGroup = token.Group`；为空则用用户组。`group="auto"` 时按 `setting.AutoGroups`（默认 `["default"]`，`setting/auto_group.go:14-16`；令牌可自选子集 `token.AutoGroups`，上限 `MaxTokenAutoGroups=5`）逐组尝试（`service/channel_select.go:123-203`）。

5. **首跳选择入口** `service.SelectChannelForRequest`（`channel_select.go:304-410`）顺序：pin（管理员指定渠道）→ 第 0 次尝试的渠道亲和（`GetPreferredChannelByAffinity`，`333-368`）→ `CacheGetRandomSatisfiedChannel` → 再过一次 `ChannelSatisfiesFilters`。无可用渠道时区分 `404 model_not_found`（模型未配置）与 `503 no_available_channel`（配置了但全不可用，`391-400`）。

6. **渠道亲和（会话粘滞）**：`ChannelAffinitySetting`（`setting/operation_setting/channel_affinity_setting.go:33-42`）默认开启，`DefaultTTLSeconds=3600`、`MaxEntries=100000`，内置两条规则：`codex cli trace`（`/v1/responses` + `^gpt-.*$`，key 取 body `prompt_cache_key`）与 `claude cli trace`（`/v1/messages` + `^claude-.*$`，key 取 `metadata.user_id`），均 `SkipRetryOnFailure:true` 并透传 CLI 头（`117-155`）。会话模式 `off/prefer/strict`（`169-184`）。亲和命中要求渠道仍启用且在组内（`channel_select.go:334-359`）。

7. **one-api 对照**：`one-api/model/ability.go:22-43` 只有「最高优先级层随机 / 重试时忽略最高层」两态，`ORDER BY RANDOM()`，无权重；重试判定 `one-api/controller/relay.go:105-122`（429、5xx 重试，400、2xx 不重试，其余重试）。

### Q5. 多 Key 渠道（multiKey）

**结论（源码确认）**

1. **数据结构**（`model/channel.go:72-80`）：

```go
type ChannelInfo struct {
	IsMultiKey             bool                  `json:"is_multi_key"`
	MultiKeySize           int                   `json:"multi_key_size"`
	MultiKeyStatusList     map[int]int           `json:"multi_key_status_list"`               // key index -> status
	MultiKeyDisabledReason map[int]string        `json:"multi_key_disabled_reason,omitempty"` // key index -> reason
	MultiKeyDisabledTime   map[int]int64         `json:"multi_key_disabled_time,omitempty"`   // key index -> time
	MultiKeyPollingIndex   int                   `json:"multi_key_polling_index"`
	MultiKeyMode           constant.MultiKeyMode `json:"multi_key_mode"`
}
```

   存在 `channels.channel_info` JSON 列（`gorm:"type:json"`，`59`）。Key 本体仍是 `channels.key` 一列，换行分隔（或 JSON 数组，Vertex 场景），`GetKeys()` 解析（`195-217`）。模式枚举 `constant/multi_key_mode.go:6-7`：`"random"`、`"polling"`。单 Key 状态值复用渠道状态：1 启用、2 手动禁用、3 自动禁用（`controller/channel.go:1985-1992`、`2092`）。

2. **选 Key**：`GetNextEnabledKey()`（`model/channel.go:219-303`），在 `SetupContextForSelectedChannel` 中调用（`middleware/distributor.go:717-729`），把选中 Key 和索引写入 context（`ContextKeyChannelKey`、`ContextKeyChannelMultiKeyIndex`、`ContextKeyChannelIsMultiKey`）。
   - `random`：在启用 Key 中 `rand.Intn`（`263-266`）。
   - `polling`：按 `MultiKeyPollingIndex` 轮询，跳过禁用项，用每渠道一把 `GetChannelPollingLock` 互斥（`267-298`）；轮询索引跨缓存重建保留（`channel_cache.go:91-101`）。
   - 全部禁用 → 返回 `channel:no_available_key` 错误（`258-260`）→ 该错误码属 `channel:*`：**会重试且会触发禁用**（整渠道）。

3. **单 Key 失败隔离**：请求路径 `ProcessChannelError` 构造 `types.NewChannelError(channel.Id, type, name, channel.ChannelInfo.IsMultiKey, usingKey, autoBan)`（`controller/relay.go:258`），`DisableChannel` → `UpdateChannelStatus(channelId, usingKey, AutoDisabled, reason)` → 多 Key 分支调 `handlerMultiKeyUpdate(channel, usingKey, status, reason)`（`model/channel.go:796-846`）：
   - 按 `usingKey` 在列表里找索引；找不到且 `usingKey != ""` 则记日志返回不动（`808-812`）。
   - 写 `MultiKeyStatusList[idx]=3`、`MultiKeyDisabledReason[idx]=reason`、`MultiKeyDisabledTime[idx]=now`（`826-834`）。
   - 若已无启用 Key（`hasEnabledMultiKey`，`848-859`）→ 整渠道 `Status=AutoDisabled`，`other_info.status_reason="All keys are disabled"`（常量 `ChannelStatusReasonAllKeysDisabled`，`70`；`836-841`）；否则渠道保持启用，**只有该 Key 被隔离**。
   - 判定条件与单 Key 渠道完全相同（Q1），**没有针对 429 的特殊处理**：429 会重试（Q3），但不禁用 Key（不在 401 区间、无关键词）；只有 401 / 关键词 / `channel:*` 才隔离。

4. **恢复**：
   - 自动：**实际上不会**。原因（源码推断）：健康检查 `testChannel` 经 `SetupContextForSelectedChannel` → `GetNextEnabledKey()` 只会抽到**仍启用**的 Key，所以 (a) 渠道整体仍启用时，被隔离的 Key 永远不会被测试到；(b) 全部 Key 都禁用导致渠道 `status=3` 时，`GetNextEnabledKey` 直接返回 `channel:no_available_key` 使 `testResult.localErr != nil`（`channel-test.go:215-222`、`979`），`ShouldEnableChannel(newAPIError!=nil)` 返回 false（`service/channel.go:98-100`）。即 `EnableChannel(channelId, usingKey, ...)` 在健康检查路径里对多 Key 渠道不可达。仓库测试里也没有覆盖该路径的用例（grep `ShouldEnableChannel(` / `testChannelForHealthCheck(` 在 `*_test.go` 无命中）。
   - 手动：`POST /api/channel/multi_key/manage`（`router/channel-router.go:102`），`ManageMultiKeys`（`controller/channel.go:1914-2355`）支持 `get_key_status`（分页返回 `KeyStatus{Index,Status,DisabledTime,Reason,KeyPreview}`，`KeyPreview` 为前 10 字符 + `...`，`1973-2017`）、`disable_key`（写 2）、`enable_key`（删除状态记录，`2120-2126`）、`enable_all_keys`、`disable_all_keys`、`delete_key`、`delete_disabled_keys`（只删 status==3 的，`2302-2304`）。`enable_key/enable_all_keys` 后 `restoreMultiKeyChannelIfAvailable`：若渠道因 "All keys are disabled" 被禁则恢复为启用（`129-144`）。
   - 例外：provider plugin 渠道（如 Codex OAuth）有凭据刷新任务会改写 Key 与状态（`service/provider_plugin_login.go:699-726`、`service/provider_plugin_scheduled.go:241`），本次未深读。

5. 列表 API 对多 Key 渠道会清空 `MultiKeyDisabledReason/Time`（`clearChannelInfo`，`controller/channel.go:73-79`），详情需走 `get_key_status`。

### Q6. 对外令牌（Token）数据模型

**结论（源码确认）**，`model/token.go:14-37`：

```go
type Token struct {
	Id                 int            `json:"id"`
	UserId             int            `json:"user_id" gorm:"index"`
	Key                string         `json:"key" gorm:"type:varchar(128);uniqueIndex"`
	Status             int            `json:"status" gorm:"default:1"`
	Name               string         `json:"name" gorm:"index" `
	CreatedTime        int64          `json:"created_time" gorm:"bigint"`
	AccessedTime       int64          `json:"accessed_time" gorm:"bigint"`
	ExpiredTime        int64          `json:"expired_time" gorm:"bigint;default:-1"` // -1 means never expired
	RemainQuota        int            `json:"remain_quota" gorm:"default:0"`
	UnlimitedQuota     bool           `json:"unlimited_quota"`
	ModelLimitsEnabled bool           `json:"model_limits_enabled"`
	ModelLimits        string         `json:"model_limits" gorm:"type:text"`
	AllowIps           *string        `json:"allow_ips" gorm:"default:''"`
	UsedQuota          int            `json:"used_quota" gorm:"default:0"`
	Group              string         `json:"group" gorm:"default:''"`
	CrossGroupRetry    bool           `json:"cross_group_retry"` // 跨分组重试，仅auto分组有效
	AutoGroups         string         `json:"-" gorm:"type:text"`
	DeletedAt          gorm.DeletedAt `gorm:"index"`
	AllowUserQuotaQuery bool   `json:"allow_user_quota_query"`
	CacheExpiresAt      int64  `json:"-" gorm:"-"`
	CacheMAC            string `json:"-" gorm:"-"`
}
```

- **模型限制**：`ModelLimitsEnabled` + `ModelLimits`（逗号分隔模型名，`GetModelLimits`，`343-348`），在 `Distribute` 中校验，支持精确名 / 通配规范化名 / 路由名三种匹配（`middleware/distributor.go:57-74`、`589-597`）；启用但列表为空 = 拒绝所有模型（`59-63`）。只限制模型名，**没有按端点/路径的限制**。
- **分组**：`Group`（单值）+ `AutoGroups`（JSON 数组，仅 `group="auto"`）+ `CrossGroupRetry`。
- **额度**：`RemainQuota` / `UnlimitedQuota` / `UsedQuota`，单位是内部 quota（`QuotaPerUnit` 换算美元）；`ValidateUserToken`（`224-262`）：`RemainQuota<=0 && !UnlimitedQuota` → 状态改 `TokenStatusExhausted=4` 并拒绝；`ExpiredTime!=-1 && < now` → `TokenStatusExpired=3`。状态常量 `common/constants.go:258-261`：`Enabled=1, Disabled=2, Expired=3, Exhausted=4`。
- **有效期**：`ExpiredTime`（Unix 秒，`-1` 永不过期）。
- **IP 白名单**：`AllowIps`（换行/逗号分隔 CIDR，`GetIpLimits`，`88-108`），在 `TokenAuth` 中校验（`middleware/auth.go:597-611`）。
- **Key 格式**：`common.GenerateKey()` 生成（`controller/token.go:344`），请求时去掉 `sk-` 前缀并按 `-` 切分取第一段（`middleware/auth.go:574-577`）；管理员可在 Key 后追加 `-<channelId>` 固定渠道（`714-732`）。
- **按时间窗口的调用次数限制**：**没有**。Token 结构里没有任何限次字段；额度是按 token 用量计费的总额度，不是「每 N 小时 M 次」。现有的时间窗限流是**按用户**的 `ModelRequestRateLimit`（见 Q9），与令牌无关。订阅制套餐（`model/subscription.go`）另有一套按周期的额度，本次未深读。

### Q7. 渠道与令牌字段清单、Key 存储与脱敏

**渠道 `model/channel.go:28-68`**（源码确认）：

| 字段 | 列/类型 | 说明 |
|---|---|---|
| `Id` | int | |
| `Type` | int, default 0 | 厂商类型枚举（`constant.ChannelType*`） |
| `Key` | string, not null | 上游 Key 明文；多 Key 换行分隔 |
| `OpenAIOrganization` | *string | |
| `TestModel` | *string | 测试用模型 |
| `Status` | int, default 1 | 1 启用 / 2 手动禁用 / 3 自动禁用 |
| `Name` | string, index | |
| `Weight` | *uint, default 0 | 选路权重 |
| `CreatedTime` | int64 | |
| `TestTime` | int64 | 最近测试时间 |
| `ResponseTime` | int | 最近测试耗时 ms |
| `BaseURL` | *string, column base_url | 空则用类型默认 URL（`GetBaseURL`，`583-592`） |
| `Other` | string | Azure api_version / Vertex region 等按类型解释（`middleware/distributor.go:735-752`） |
| `Balance` | float64 | USD |
| `BalanceUpdatedTime` | int64 | |
| `Models` | string | 逗号分隔 |
| `Group` | varchar(64), default 'default' | 逗号分隔 |
| `UsedQuota` | int64 | 渠道累计消费 |
| `ModelMapping` | *string text | 请求模型名 → 上游模型名映射 JSON |
| `StatusCodeMapping` | *string varchar(1024) | 上游状态码重写 JSON（`service.ResetStatusCode`，`service/error.go:140-163`） |
| `Priority` | *int64, default 0 | 选路优先级，高者优先 |
| `AutoBan` | *int, default 1 | 是否允许自动禁用 |
| `OtherInfo` | string JSON | `status_reason`、`status_time` 等运行态信息 |
| `Tag` | *string, index | 批量管理标签 |
| `Setting` | *string text | `dto.ChannelSettings`（proxy、force_format、thinking_to_content、pass_through_body_enabled、system_prompt、http_protocol、tls_insecure_skip_verify 等，`relaykit/dto/channel_settings.go:15-42`） |
| `ParamOverride` / `HeaderOverride` | *string text | 请求参数 / 头覆盖 |
| `Remark` | *string | |
| `ChannelInfo` | json 列 | 多 Key 状态（Q5） |
| `OtherSettings`（json 名 `settings`） | string | `dto.ChannelOtherSettings`（Azure/Vertex/AWS 细节、upstream_model_update_*、advanced_custom 等，`channel_settings.go:116-154`） |
| `Keys` | gorm:"-" | 缓存用解析结果 |

**令牌字段**：见 Q6。

**上游 Key 存储**：**明文**，无加密。证据：`Key string json:"key" gorm:"not null"`（`model/channel.go:31`）；全仓库 grep `aes.NewCipher|cipher.NewGCM` 只命中 `common/password_crypto.go`（登录密码传输加密，RSA-OAEP + AES-GCM）与测试；`CRYPTO_SECRET` 只用于 HMAC（`common/crypto.go:12-22`）。日志 `RecordConsumeLog` 不写 Key；`RecordPolicyFailure` 的 `Health` 字段只记 `key_disable_requested`。渠道 Key 只在 `GetChannelKey` 接口返回（`controller/channel.go:526-555`），该路由要求 `RootAuth + CriticalRateLimit + SecureVerificationRequired` 并写审计 `channel.key_view`（`router/channel-router.go:44-50`），插件凭据行经 `jsplugin.RedactCredentialLines` 脱敏；列表/详情查询一律 `Omit("key")`（`controller/channel.go:282`、`508`；`model/channel.go:433`、`497`）。

**日志脱敏**：
- 上游地址脱敏 `kitutil.MaskSensitiveInfo(str, upstreamURLs...)`（`relaykit/relayconvert/kitutil/mask.go:102-217`）：`api_key:xxx` → `api_key:***`；上游 host 的 URL 主机折叠为 `***.<TLD>`、路径每段 `***`、query 值 `***`；所有 URL 的 userinfo 与 query 值脱敏；IPv4/IPv6 一律 `***.***.***.***`；无 scheme 的上游域名（如 `dial tcp: lookup api.x.com`）按子域深度替换为 `***.***.com`。错误对象封装为 `NewAPIError.MaskSensitiveErrorWithStatusCode`（`relaykit/types/error.go:153-179`），禁用原因、错误日志、返回给调用方的 message 都经过它（`service/relay_error.go:68-76`、`controller/relay.go:107-128`）。
- 本地系统日志截断 `LocalLogPreview`（2048 字符，`common/str.go:17-25`）。
- 令牌 Key 展示 `MaskTokenKey`：前 4 + `**********` + 后 4（`model/token.go:67-78`），列表/详情响应统一走 `buildMaskedTokenResponse`（`controller/token.go:57-80`），完整 Key 单独 `POST /api/token/:id/key`（CriticalRateLimit + 审计）。
- 渠道 `status_reason` 存的是脱敏后的错误文案（`model/channel.go:950-953`，来源 `relay_error.go:70`）。
- 日志 `Other` 字段按角色分级剥离：`FormatAdminLogs / FormatRootLogs / formatUserLogs`（`model/log.go:115-137`），普通用户看不到 `admin_info`、`root_info`、渠道名（`ChannelName=""`）。

### Q8. 看板（web/src）

**页面清单**（TanStack 文件路由，`web/src/routes/_authenticated/`，源码确认）：

| 路由 | feature 目录 | 内容 |
|---|---|---|
| `/dashboard/$section` | `features/dashboard` | 数据看板，section = `overview` / `models`（Model Call Analytics）/ `flow` / `users`（adminOnly）（`section-registry.tsx:26-48`） |
| `/usage-logs/$section` | `features/usage-logs` | 日志：`common` / `drawing` / `task`，另有 `/usage-logs/audit`（审计） |
| `/channels` | `features/channels` | 渠道管理（含测试对话框、多 Key 管理对话框、优先级拖拽、余额查询、上游模型更新检测） |
| `/keys` | `features/keys` | 令牌管理（含 cc-switch 对话框、auto group 顺序编辑） |
| `/models/$section`、`/pricing`、`/pricing/$modelId` | `features/models`、`features/pricing`、`features/model-pricing` | 模型元数据 / 模型价格 |
| `/system-settings/{site,auth,billing,content,models,operations,request-policies,security}` | `features/system-settings` | 系统设置；自动禁用/重试/监控在 `request-policies` |
| `/system-info`、`/request-processing`、`/task-plugins`、`/users`、`/wallet`、`/subscriptions`、`/redemption-codes`、`/playground`、`/profile`、`/security`、`/rankings`、`/about` | 同名 feature | 其余 |

侧栏模块可见性由 `use-sidebar-config.ts` 的 `DEFAULT_SIDEBAR_MODULES` / `URL_TO_CONFIG_MAP` 控制（`web/src/hooks/use-sidebar-config.ts:39-123`）。

**数据看板展示的指标与维度**（源码确认）：
- 数据源是 **`quota_data` 表**（小时粒度预聚合），不是直接扫 `logs`：`model/usedata.go:13-28` `QuotaData{UserID, Username, ModelName, CreatedAt(小时), UseGroup, TokenID, ChannelID, NodeName, TokenUsed, Count, Quota, CacheReadTokens, CacheCreationTokens}`；每条消费日志 `LogQuotaData` 累加进内存缓存（`84-106`），每 `DataExportInterval`（默认 5 分钟，`common/constants.go:29`）落库（`SaveQuotaDataCache`，`108-133`）；`DataExportEnabled` 默认 true（`constants.go:28`）。
- `/api/data/`（admin，`GetAllQuotaDates`）按 `(model_name, created_at)` 聚合，返回 `model_name, created_at, count, quota, token_used, cache_read_tokens, cache_creation_tokens`（`usedata.go:183-193`）；带 `username` 时按 `(user_id, username, model_name, created_at)`。`/api/data/self` 按当前用户。
- `/api/data/users`（`GetQuotaDataGroupByUser`）按 `(username, created_at)` 聚合（`173-181`）。
- `/api/data/flow`（`GetFlowQuotaData`，`model/usedata_flow.go:25-92`）是桑基图数据：root 按 `(user_id, username, node_name, token_id, use_group, model_name, channel_id)`，admin 按 `(user_id, username, use_group, model_name, channel_id)`，普通用户按 `(token_id, use_group, model_name)`，补全 `token_name` / `channel_name`，按 quota 降序。前端 `FlowNodeKind = user|node|token|group|model|channel`（`types.ts:59-65`）。
- 汇总卡片 `SummaryCards`：余额、已用额度、请求次数（来自 `/api/status` 用户对象 `quota/used_quota/request_count`），近 24h 用量与「runway 天数」由 `/api/data` 数据推算（`summary-cards.tsx:140-231`）。`calculateDashboardStats` 汇总 `totalQuota/totalCount/totalTokens/totalCacheReadTokens/totalCacheCreationTokens`（`lib/stats.ts:38-63`）。
- 时间粒度 hour/day/week，预设 1/7/14/29 天（`constants.ts:34-51`）。
- 性能面板：`/api/data/perf-metrics/summary?hours=`（admin）与 `/api/perf-metrics?model=&hours=`，返回 `avg_latency_ms, success_rate, avg_tps, avg_ttft_ms` 及按 model/group 的序列（`performance-metrics/api.ts:23-57`、`types.ts:19-75`）。
- 其它：`/api/uptime/status`（UptimeKuma 对接）。
- **按渠道维度的统计只在 flow 图和性能指标里有**；看板的柱状/饼图主要按模型与时间。

**日志页**（`features/usage-logs/api.ts:40-89`）：
- 列表 `GET /api/log?p=&page_size=&type=&username=&token_name=&model_name=&start_timestamp=&end_timestamp=&channel=&group=&request_id=&upstream_request_id=`（admin）或 `/api/log/self`（用户）；返回 `{success, data:{items, total, page, page_size}}`（`common/page_info.go:9-15`）。每条 `Log` 字段（`model/log.go:58-80`）：`id, user_id, created_at, type, content, username, token_name, model_name, quota, prompt_tokens, completion_tokens, use_time, is_stream, channel(id), channel_name, token_id, group, ip, request_id, upstream_request_id, other(JSON)`；`type`：1 充值 / 2 消费 / 3 管理 / 4 系统 / 5 错误 / 6 退款 / 7 登录（`83-92`）。`other` 里含 `frt`（首字时间）、`model_ratio/group_ratio/cache_tokens/stream_status/admin_info.request_policy[]/admin_info.use_channel[]/is_multi_key/multi_key_index` 等（前端 `usage-logs/types.ts:202-368`）。
- 统计 `GET /api/log/stat` → `{quota, rpm, tpm}`，`rpm/tpm` 只统计**最近 60 秒**的消费日志（`model/log.go:687-753`，`734`）。
- 导出 `GET /api/log/export`（NDJSON 流，每行一条日志，最后一行是结果对象；`controller/log.go:111-170`）。非管理员查询/导出受 `log_setting.max_range_days`（默认 365）限制（`setting/operation_setting/log_setting.go:22-25`）。
- 已废弃：`/api/log/search`、`/api/log/self/search`（`controller/log.go:172-180`）。

**渠道/令牌管理 API**（`router/channel-router.go:57-107`、`router/api-router.go:292-306`）：渠道 `GET /api/channel`（返回 `items/total/page/page_size/type_counts`，`controller/channel.go:309-315`）、`POST/PUT /api/channel`、`POST /api/channel/:id/status`、`GET /api/channel/test/:id`、`GET /api/channel/test`、`POST /api/channel/multi_key/manage`、`GET /api/channel/ops`（返回 `retry_times` 与 `request_policy.automatic_disable/source`，`190-211`）；令牌 `GET /api/token/`、`POST /api/token/`、`PUT /api/token/`、`POST /api/token/:id/key`、`GET /api/usage/token/`（用令牌自身查额度，`controller/token.go:231-297`）。

### Q9. 全局限流与配额

**结论（源码确认）**

1. **中继路径的限流中间件**：`middleware.ModelRequestRateLimit()`（`middleware/model-rate-limit.go:173-209`），挂在 `/v1` 与 `/v1beta` 路由组、位于 `TokenAuth` 之后 `Distribute` 之前（`router/relay-router.go:80`、`214`）。配置 `setting/rate_limit.go:21-25`：

```go
var ModelRequestRateLimitEnabled = false
var ModelRequestRateLimitDurationMinutes = 1
var ModelRequestRateLimitCount = 0            // 总请求数上限，0 = 不限
var ModelRequestRateLimitSuccessCount = 1000  // 成功请求数上限
var ModelRequestRateLimitGroup = map[string][2]int{}  // 分组 -> [total, success]
```

   option key：`ModelRequestRateLimitEnabled/DurationMinutes/Count/SuccessCount/Group`（`model/option.go:152-155`、`182`）。默认**关闭**。

2. **限流主体**：`subject := strconv.Itoa(c.GetInt("id"))`，即 **按用户**；若该分组在 `ModelRequestRateLimitGroup` 有独立配置，则 `subject += ":" + group` 按用户+分组计数（`187-200`）。**没有按令牌、按模型的限流**。

3. **实现方式**：
   - Redis：成功数用 List 时间窗（`rateLimit:MRRLS:<subject>`，`LPUSH` 时间戳 + `LTrim(0, max-1)` + `EXPIRE`，比较最旧时间戳是否在窗口内，`29-79`）；总数用令牌桶 `common/limiter`（容量 = count×duration 秒，速率 = count，`100-123`）；请求成功后才记成功数（`modelRequestSucceeded`：状态 <400 且流未失败，`167-170`）。
   - 内存：`common.InMemoryRateLimiter`，`Request()` 判总数、`Reserve()/Complete()` 预留成功名额（`136-165`）。
   - 超限返回 HTTP 429 + OpenAI 风格 message（`abortWithOpenAiMessage`，`96`、`120`、`145`、`153`）。

4. **管理 API 的通用限流**（`middleware/rate-limit.go`）：Redis 固定窗口 Lua 脚本（`23-37`，注释明确保留固定窗口行为，边界可突发 2 倍）；内存 `InMemoryRateLimiter`。按 IP：`GlobalAPIRateLimit`（`/api` 组，mark `GA`）、`GlobalWebRateLimit`/`GlobalStaticRateLimit`、`CriticalRateLimit`（默认 20 次/20 分钟，`common/constants.go:234-236`）、`Upload/DownloadRateLimit`；按用户 ID：`UserCriticalRateLimit(scope)`、`SearchRateLimit`（默认 10 次/60 秒，`245-247`）。超限 429 + `Retry-After`（`140-146`）。

5. **配额（quota）不是限流**：令牌/用户额度是按用量扣减的余额（Q6），请求前预扣（`relay.PrepareRequestBilling`，`controller/relay.go:186`）、失败退款（`RefundFailedRequestBilling`，`190`）。本次未读计费细节。

---

## 三、对 TGW 的可借鉴点

1. **错误来源四分法 + 单一决策函数**：`RelayErrorSource` 把错误分为 `channel / transport / local / upstream`，`ShouldDisableChannel` 对 `local` 直接豁免，避免「调用方自己发错请求把上游打下架」；`DecideRelayRetry` 是重试的唯一入口并输出结构化 `{action, reason, source}` 写进日志（`admin_info.request_policy`），看板可以直接回放「为什么重试/为什么没重试」。TGW 的「探测 → 下架 → 切换」应复用这种「决策留痕」设计。
2. **禁用条件全部可配置且默认保守**：全局开关默认关、状态码区间可配（默认仅 401）、关键词可配、渠道级 `auto_ban` 可单独关；手动禁用优先于自动禁用、自动恢复只针对 `AutoDisabled` 状态——这套「三态状态机 + 手动优先」正好对应 TGW 的「不可用自动下架、恢复自动上架、但人工下架不被自动覆盖」。
3. **健康检查的三个模式**（`scheduled_all / auto_ban_only / passive_recovery`）与「测试会真实消耗额度并记日志」的事实，提示 TGW 对订阅制 Key 要把探测成本显式化（例如探测间隔按 Key 配额预算、优先 passive_recovery 只探测已下架成员）。
4. **重试 = 优先级逐层降级 + 层内加权随机**，简单、无需记录失败集合；但同一层只有一个渠道时会重复抽到同一渠道，且异步禁用与下一次选路有竞态。TGW 若要「切到同组其他成员」，需要显式的「本次请求已尝试集合」排除，比 new-api 更严格。
5. **流式开始后不重试**，但把流结局结构化记录（`StreamStatus`：`end_reason / error_count / response_outcome`），并区分「首字节前失败（可重试）」与「首字节后失败（只记录）」。TGW 的调用日志应有同样的 `stream_status` 字段。
6. **多 Key 渠道的索引化状态表**（`MultiKeyStatusList/DisabledReason/DisabledTime` 以 index 为键）和「全部 Key 失效才下架渠道、`status_reason="All keys are disabled"`」的语义可直接借用；但其**自动恢复缺口**（隔离的 Key 不会被健康检查再测到、全禁用渠道测不出 Key）是 TGW 必须补上的：应遍历非启用 Key 逐个探测，而不是只测「下一个启用 Key」。
7. **令牌模型**：`model_limits`（白名单）+ `expired_time(-1 永久)` + `remain_quota/unlimited_quota` + `allow_ips` + `group` + `cross_group_retry/auto_groups` 都是成熟字段；**缺少按时间窗的调用次数限制**，TGW 的「每天 N 次 / 每 5 小时 M 次」需要自行设计（可参考 `ModelRequestRateLimit` 的「List 时间窗 + 令牌桶」实现思路，但主体要从用户改为令牌/上游 Key）。
8. **看板数据用小时级预聚合表 `quota_data`**（维度 user/model/hour/group/token/channel/node）而不是实时扫日志，加上 `logs` 表的 `rpm/tpm` 只看最近 60 秒；日志按角色分级剥离 `admin_info/root_info`。TGW 看板「总体与各模型调用情况」可沿用「预聚合表 + 原始日志表」双层结构。
9. **Key 明文存库 + 严格分层披露**：列表永远 `Omit("key")`，完整 Key 需 root + 二次安全验证 + 审计；令牌列表只给掩码；错误文案统一经 `MaskSensitiveInfo` 脱敏上游地址/IP/query。TGW 若要加密存储上游 Key，需要在 new-api 之上补一层（它本身没有）。
10. **渠道亲和规则**（按 `prompt_cache_key` / `metadata.user_id` 粘滞、`strict` 模式失败不换渠道）与 CLI 头透传名单，对 TGW 服务 coding agent 场景（保持 prompt cache 命中、保持会话连续性）有直接参考价值。

---

## 四、未核实项

- **commit 日期与版本号**：未查（不访问 GitHub API）；`VERSION` 文件为空，`common.Version` 为占位 `v0.0.0`。
- **多 Key 自动恢复不可达** 是基于调用链的源码推断（`GetNextEnabledKey` 只返回启用 Key + `ShouldEnableChannel` 要求无错误 + 测试文件无覆盖），未运行验证；是否存在 provider plugin 之外的恢复路径（如 `service/provider_plugin_scheduled.go` 的定时刷新）未深读。
- **异步禁用与重试选路的竞态**（`gopool.Go(DisableChannel)` 与下一次 `getChannel`）未实测。
- **`AcSearch` 的匹配语义**（`service/str.go:132`）：只看了签名，未读实现；推测为 Aho-Corasick 子串匹配（unverified）。
- **`common.InMemoryRateLimiter` 与 `common/limiter`**（令牌桶）的实现细节未读，只读了调用方式。
- **计费/配额扣减流程**（`relay.PrepareRequestBilling`、`quota_reserve.go`、订阅制 `subscription.go` 的周期额度）未深读；Q6 中「订阅套餐按周期额度」为 unverified。
- **`channel_satisfy.go` / `channel_constraint.go`** 的过滤器细节（任务插件身份、请求路径）只读了调用侧。
- **`ratio_setting.RoutingMatchModelName` / `FormatMatchingModelName`** 的规范化规则未读。
- **性能指标后端**（`controller/perf_metrics.go`、`pkg/perf_metrics`）的采样与存储未读，只确认了 API 路径与返回字段（前端类型）。
- **前端 `/pricing`、`/models`、`/system-settings/request-policies` 页面组件**只确认了路由与 feature 目录，未逐组件读。
- **one-api 对照**只读了 `monitor/manage.go`、`controller/relay.go` 片段、`model/ability.go` 片段与 `controller/channel-test.go` 的 grep 结果，未完整阅读。
