# deep-04：基础设施型网关深读笔记（Higress / APISIX / Envoy AI Gateway / Kong）

- 调研日期：2026-12-05
- 源码副本：`d:/code/TGW/.research-scratch/repos/`（稀疏克隆、已去掉 .git；commit 见 `.research-scratch/repos/MANIFEST.txt`）：
  - `higress`：alibaba/higress `e41d82d23e099b823cbdb4fc041cfc5fe26b5a3f`
  - `apisix`：apache/apisix `eb836dbf0efd55dd101a62ac634955c8c0cbae03`
  - `envoy-ai-gateway`：envoyproxy/ai-gateway `e9d8099a569fcd703d319d2ae9f3ffdadf919075`
  - `kong`：Kong/kong `e329db8a35cce33dd88c74ca08dcd9bc8b8ed137`
- 取证规则：下文「源码确认」= 本次用 Read/Grep 实际打开的文件（行号以该 commit 的副本为准）；「文档声称」= 仓库内 README/docs 或官方文档站（经 `mcp__web_reader__webReader` 抓取，2026-12-05）；拿不准的标 **unverified**。
- 只读约束：没有执行仓库内任何脚本/构建/安装，没有修改副本。目录清单用到了只读的 `ls/find/wc`（属灰色地带，特此说明）。
- TGW 背景（对照用）：本地程序 + localhost 看板；代理多厂商 LLM API（含订阅/Coding Plan 类 Key）；给 coding agent 签发自己的 API Key；token group 内动态探测、自动摘除/切换、恢复后自动回挂；上游与 Key 都有阈值（每日 N、每 5 小时 M）。

---

## 一、项目概况

| 项目 | 形态 | License（源码确认） | 版本线索 | 与本调研相关的目录 |
|---|---|---|---|---|
| Higress | Envoy + proxy-wasm 插件（Go 为主，少量 C++） | Apache-2.0（`LICENSE`） | `VERSION` v2.2.6；`DEP_VERSION` higress-console v2.1.9 | `plugins/wasm-go/extensions/{ai-proxy,ai-token-ratelimit,cluster-key-rate-limit,ai-statistics,ai-quota,model-router,model-mapper,ai-load-balancer,ai-endpoint-picker,ai-context-limit,...}` |
| APISIX | OpenResty/Lua 插件 + nginx upstream/healthcheck | Apache-2.0（`LICENSE`） | 未记录具体版本号 | `apisix/plugins/{ai-proxy.lua,ai-proxy-multi.lua,ai-rate-limiting.lua,limit-count/,limit-req.lua,key-auth.lua,ai-proxy/,ai-protocols/,ai-providers/}`、`apisix/healthcheck_manager.lua`、`apisix/schema_def.lua`、`apisix/balancer/priority.lua`、`docs/en/latest/plugins/*.md` |
| Envoy AI Gateway | K8s CRD + controller（生成 Envoy Gateway 配置）+ ext-proc；文档行文已改名 "Agent Router" | Apache-2.0（`LICENSE`） | 未记录 | `api/v1beta1/`、`internal/controller/`、`site/docs/capabilities/traffic/` |
| Kong | OpenResty；AI 能力在 `kong/llm` 共享库 + `ai-proxy` 插件 | Apache-2.0（`LICENSE`） | `CHANGELOG` 最新 3.9.5 | `kong/runloop/balancer/healthcheckers.lua`、`kong/runloop/upstream_retry.lua`、`kong/llm/`、`kong/plugins/ai-proxy/` |

补充事实：
- Higress 插件目录里**没有** `ai-proxy-multi`、`ai-token-rate-limit`、`ai-rate-limit(-ing)`、`key-auth`、`consumer` 这些目录（`ls plugins/wasm-go/extensions`）；`key-auth` 是 C++ 插件 `wasm-cpp/extensions/key_auth`（`plugins/README.md:10` 链接，本次未克隆）。
- APISIX 的 `ai-proxy-multi` 与 `ai-rate-limiting` 是单个 `.lua` 文件而非目录；任务里提到的 `apisix/healthcheck.lua` 实际是 `apisix/healthcheck_manager.lua`。
- Kong 稀疏克隆只有 `kong/runloop`、`kong/llm`、`kong/plugins/ai-proxy`；`kong/plugins/ai-proxy-advanced` **不存在**，但共享库里留有它的钩子（见 Q6）。

---

## 二、逐项目逐问回答

### 2.1 Higress（`plugins/wasm-go/extensions/`）

#### Q1. 多上游路由 / failover 的配置名、触发顺序与默认值

**结论（源码确认）**

Higress ai-proxy 有两层"切换"：

(A) **同一 provider 内多 apiToken 的 failover**（最接近 TGW 的"token group 内自动摘除/切换"）。配置在 `provider.failover`：

```go
// ai-proxy/provider/failover.go:84-112
f.failureThreshold = json.Get("failureThreshold").Int(); if f.failureThreshold == 0 { f.failureThreshold = 3 }
f.successThreshold = json.Get("successThreshold").Int(); if f.successThreshold == 0 { f.successThreshold = 1 }
f.healthCheckInterval = json.Get("healthCheckInterval").Int(); if == 0 { 5000 }
f.healthCheckTimeout = json.Get("healthCheckTimeout").Int(); if == 0 { 5000 }
f.healthCheckModel = json.Get("healthCheckModel").String()
f.cooldownDuration = json.Get("cooldownDuration").Int()
// If failoverOnStatus is empty, default to retry on 4xx and 5xx
if len(f.failoverOnStatus) == 0 { f.failoverOnStatus = []string{"4.*", "5.*"} }
```

校验（`failover.go:114-119`）：`healthCheckModel` 与 `cooldownDuration` 至少配一个，否则报错 `either healthCheckModel or cooldownDuration must be configured`。

触发链路：
1. `ai-proxy/main.go:426-495` `onHttpResponseHeaders`：`status != "200"` → `OnRequestFailed`；200 → `ResetApiTokenRequestFailureCount`。
2. `failover.go:698-713`：

```go
if c.isFailoverEnabled() && util.MatchStatus(status, c.failover.failoverOnStatus) {
    c.handleUnavailableApiToken(ctx, apiTokenInUse)
}
if c.IsRetryOnFailureEnabled() && util.MatchStatus(status, c.retryOnFailure.retryOnStatus) {
    err := c.retryFailedRequest(activeProvider, ctx, apiTokenInUse, apiTokens)
    ... return types.HeaderStopAllIterationAndWatermark
}
```

   即：先按 `failoverOnStatus` 记失败（可能摘除），再按 `retryOnStatus` 决定是否用另一个 token 重放。
3. `failover.go:370-403` `handleUnavailableApiToken`：失败次数 `>= failureThreshold`（默认 3）→ 从共享数据 `ctxApiTokens` 移除、加入 `ctxUnavailableApiTokens`、重置失败计数；若配了 `cooldownDuration` 则记录 `unavailableSince`；并把本次请求的 host/path 存入 `ctxHealthCheckEndpoint` 供探测复用。
4. 重试：`ai-proxy/provider/retry.go:32-49` 默认 `maxRetries` 1、`retryTimeout` 30000ms、`retryOnStatus` `["4.*","5.*"]`；`sendRetryRequest`（120-153）剔除刚失败的 token，`GetRandomToken` 选新 token 后重新 POST。README 明确「目前仅支持对非流式请求进行重试」（`ai-proxy/README.md:111`）。

`MatchStatus` 是不加锚点的 `regexp.MatchString(pattern, status)`（`ai-proxy/util/string.go:16-24`），所以 `failoverOnStatus` 可以写正则。

(B) **多 provider 之间的 fallback 在 Envoy 路由层**，不在插件里：`ai-proxy/main.go:166-198` `initContext` 与 `ai-proxy/util/http.go:22-41` 只处理 Envoy `custom_response` RedirectPolicy internal_redirect 带过来的 `x-higress-fallback-from` 头（以及给 key-auth 保留的 `X-HI-ORIGINAL-AUTH`）。**fallback 的具体配置方式（Ingress 注解等）不在本目录 → unverified**。另有 `ai-load-balancer`、`ai-endpoint-picker` 插件目录存在但本次未深读 → unverified。

默认值汇总：`failureThreshold` 3、`successThreshold` 1、`healthCheckInterval` 5000ms、`healthCheckTimeout` 5000ms、`failoverOnStatus` `["4.*","5.*"]`、`maxRetries` 1、`retryTimeout` 30000ms；插件 priority 100（README）。多 VM 协同：tick 用 60s 租约（`failover.go:292-323` `tryAcquireOrRenewLease`，`now-lease.Timestamp > 60` 可抢），共享数据 CAS 最多重试 10 次，配置更新时整体清空状态（`failover.go:685-696` `resetSharedData`）。

#### Q2. 主动/被动健康检查参数、默认值、不健康状态码、恢复

**结论（源码确认）**

- 没有 nginx/Kong 那种通用 upstream 健康检查；健康主体是**单个 apiToken**。被动判定 = 上面 Q1 的失败计数（`failoverOnStatus` 默认 4xx/5xx 全算，含 401/403/429）。
- 恢复有两条路，可并存（`failover.go:156-221` tick 函数，每 `healthCheckInterval` 由持租约的 VM 执行）：
  1. **冷却回挂**（`cooldownDuration > 0`，166-189）：`now - since >= cooldownDuration` 的 token 直接从不可用列表移回可用列表，并重置失败计数。
  2. **真实请求探测**（`healthCheckModel != ""`，191-218）：对剩余不可用 token 发一次真正的 chat completion：

```go
// failover.go:280-288
body := []byte(fmt.Sprintf(`{ "model": "%s", "messages": [ { "role": "user", "content": "who are you?" } ] }`, c.failover.healthCheckModel))
// failover.go:209-213
err = healthCheckClient.Post(generateUrl(modifiedHeaders), ..., func(statusCode int, ...) {
    if statusCode == 200 { c.handleAvailableApiToken(apiToken) }
}, uint32(c.failover.healthCheckTimeout))
```

     探测目标 host/path 取自首次摘除时记录的 `ctxHealthCheckEndpoint`（264-290），并经过与正常请求相同的 `transformRequestHeadersAndBody`（即会带上该 token 的鉴权头与协议改写）。只有 `statusCode == 200` 算成功；成功次数 `>= successThreshold`（默认 1）才回挂（349-366）。
- **全部不可用时 fail-open**：`failover.go:641-663` `GetGlobalRandomToken` 在可用列表为空时 `"all tokens are unavailable, will use random one of the unavailable tokens"`。

#### Q3. 限流：按请求还是按 token、窗口类型、Redis 同步、本地/集群模式、流式 token 统计算法与位置

**结论（源码确认，ai-token-ratelimit）**

- 按 **token** 计（input+output），窗口为**固定窗口**：`ai-token-ratelimit/config/config.go:42-59` `timeWindows` second=1、minute=60、hour=3600、day=86400；`DefaultRejectedCode` 429、`DefaultRejectedMsg` "Too many requests"；`MaxRuleItems` 10。
- 配置形态（README）：`rule_name`、`global_threshold{token_per_second|minute|hour|day}`、`rule_items[{limit_by_header|param|consumer|cookie|per_*, limit_keys[{key, token_per_*}]}]`，多规则全部命中即全部校验；`redis{service_name, service_port, username, password, timeout 1000, database}`；priority 600；token 数依赖 ai-statistics。
- **算法：请求阶段只读、响应阶段事后累加（后付费）**：

```lua
-- ai-token-ratelimit/main.go:64-85 MultiKeyRequestPhaseScript
local current = redis.call('get', KEYS[i]); local ttl = redis.call('ttl', KEYS[i])
-- 返回 {threshold, current, ttl}
-- main.go:90-107 MultiKeyResponsePhaseScript
if current <= threshold then
    current = redis.call('incrby', KEYS[i], added)
    if current == added then redis.call('expire', KEYS[i], window) ... end
end
```

  请求阶段（151-234）：`current > threshold` 即拒绝，头 `X-TokenRateLimit-Reset`；按 IP 的规则解析不出 key 时 fail closed。响应阶段（274-358）：用 `sseFramer.frameCallback` 把任意字节块重组为完整 SSE 事件，逐事件 `tokenusage.GetTokenUsage`；`endOfStream` 时 `added := inputToken + outputToken` 一次 `EVAL ... INCRBY`。`sse_framer.go` 对不完整事件有 1 MiB 上限并 RESYNC。
- Key 设计（`main.go:54-59`）：`higress-token-ratelimit:{%s}:global_threshold:%d` / `higress-token-ratelimit:{%s}:%s:%d:%s:%s`，注释写明「使用 {rule_name} hash tag 让多规则多键操作在 Redis Cluster 下落到同一 slot」。**没有本地（非 Redis）模式**。
- 流式 usage 的来源：ai-proxy 在 `stream` 请求里注入 `stream_options.include_usage=true`（`ai-proxy/main.go:796-809` `normalizeOpenAiRequestBody`）。
- 同族插件：`cluster-key-rate-limit`（按请求数，`main.go:48-81` `MultiKeyFixedWindowScript` INCR+首次 EXPIRE；`failure_mode` fail_open 默认/fail_closed；头 X-RateLimit-Limit/Remaining/Reset；priority 20）；`ai-quota`（按 consumer 的余额配额 `chat_quota:<consumer>`，流结束时 `DecrBy(totalToken)`，`main.go:269-325`，管理端点 `/quota/refresh`、`/quota`、`/quota/delta`，priority 750）；`ai-statistics` 指标 `route_upstream_model_consumer_metric_{input_token,output_token,llm_service_duration,...}{ai_route,ai_cluster,ai_model,ai_consumer}`（README:20-137）。

#### Q4. 凭据映射 consumer→上游、多 Key 轮询

**结论（源码确认）**

- ai-proxy **没有** consumer→上游凭据的映射；上游凭据是 provider 级 `apiTokens []string`（`ai-proxy/provider/provider.go:324-532`）。
- 多 Key 选择是**随机**而非轮询，带两种特例（`provider.go:822-919`）：

```go
func (c *ProviderConfig) GetRandomToken() string { ... default: return apiTokens[rand.Intn(count)] }
// selectApiToken: 有状态 API（Responses/Files/Batches/FineTuning 等，isStatefulAPI 878-896）
// 且请求带 x-mse-consumer 头 → GetTokenWithConsumerAffinity：FNV-1a(consumer) % count
```

- 透传优先级（`ai-proxy/provider/openai.go:145-201`）：`apiTokens` > `authHeaderKey` 指定的头 > `x-api-key`/`x-authorization` > `Authorization`。
- 与 TGW 订阅/Coding Plan Key 直接相关：`claudeCodeMode`（`provider/claude.go:26-28, 355-390`）把请求改成 `authorization: Bearer <oauth token>`、`user-agent: claude-cli/2.1.2 (external, cli)`、`x-app: cli`、`anthropic-beta: oauth-2025-04-20,interleaved-thinking-2025-05-14,claude-code-20250219`、路径加 `&beta=true`；否则用 `x-api-key`。另有 `zhipuCodePlanMode`（存在性源码确认，细节未深读）。
- key-auth 是 C++ 插件未克隆；`X-HI-ORIGINAL-AUTH` 只说明 ai-proxy 会保留原始鉴权头给 key-auth 用。

#### Q5. 协议转换与模型名映射的位置与限制

**结论（源码确认）**

- 模型名映射在 provider 级 `modelMapping map[string]string`，匹配顺序（`provider.go:1037-1100` `doGetMappedModel`）：精确 → 前缀（key 以 `*` 结尾）→ 正则（key 以 `~` 开头，`re.ReplaceAllString(model, v)`）→ 通配 `*`。改写点 `provider.go:1442-1465` `defaultTransformRequestBody` 用 `sjson.SetBytes(body, "model", mappedModel)`。
- `protocol` 字段 `openai|original`，默认 `openai`（源码确认存在）。
- 独立插件：`model-mapper`（`modelMapping` 前缀/通配）、`model-router`（`modelKey`、`addProviderHeader`、`modelToHeader` 写 `x-higress-llm-model`、`keepOriginalModelName`、`autoRouting{enable, defaultModel, rules[{pattern, model}]}` 用于模型名 `higress/auto`，priority 900）。

#### Q6. License 与商业边界

Apache-2.0（`LICENSE`）。未发现单独的商业版目录。

#### Q7. 对 TGW 最可借鉴的设计

1. **apiToken 级 failover 状态机**：`failureThreshold`/`successThreshold` + 不可用列表 + 「冷却回挂 or 真实请求探测」双恢复 + 全挂 fail-open + 重试时排除刚失败的 key。与 TGW 的 token group 摘除/切换/回挂几乎一一对应。
2. **`claudeCodeMode`**：用协议 emulation（OAuth Bearer + claude-cli UA + anthropic-beta + `beta=true`）把订阅类凭据当普通上游用。
3. **后付费 token 限流的两段 Lua 脚本 + `{rule_name}` hash tag + SSE framer 重组 usage**。

### 2.2 APISIX

#### Q1. 多上游路由 / failover

**结论（源码确认）**

- 插件 `ai-proxy-multi`（`apisix/plugins/ai-proxy-multi.lua`，priority 1041，第 77 行）。实例配置在 `apisix/plugins/ai-proxy/schema.lua:169-230`：`name`、`provider`、`priority`（默认 0）、`weight`（必填）、`auth{header,query,gcp,aws}`、`options{model,...}`、`override{endpoint,llm_options,request_body,request_body_force_override}`、`provider_conf`、`checks{active}`、`threshold`。路由级（402-559）：`balancer{algorithm roundrobin|chash|semantic, hash_on, key}`、`fallback_strategy`（字符串 `instance_health_and_rate_limiting|http_429|http_5xx` 或数组）、`fallback_http_statuses`（400-599，文档举例 `[401,402]` 表示 Key 过期/余额耗尽）、`max_retries`、`retry_on_failure_within_ms`、`timeout` 30000、`streaming_flush_interval_ms` 10、`ssl_verify` true 等。
- **选择顺序**（`pick_target` 555-647）：遍历 `conf.instances`，跳过健康检查判定不健康的（`healthcheck_manager.fetch_checker/fetch_node_status`）和被 ai-rate-limiting 标记超限的实例（`ai_rate_limiting.check_instance_status`），再按 `priority` 分组（`apisix/balancer/priority.lua:30-80`，高优先级耗尽才落到下一级）与 `weight` 选。
- **failover 触发**（`base.lua:200-514` `before_proxy` 的 while 循环；411-432 读错误体后进入 `retry_on_error`）：

```lua
-- ai-proxy-multi.lua:885-888
if (code == 429 and fallback_strategy_has(conf.fallback_strategy, "http_429")) or
   (code >= 500 and code < 600 and fallback_strategy_has(conf.fallback_strategy, "http_5xx")) or
   base.is_fallback_http_status(conf, code) then
-- 889-903 慢失败保护：失败尝试耗时 > retry_on_failure_within_ms 则直接把错误返回客户端，不再 fallback
-- 905-914 上限：ctx.ai_retries > max_retries 则不再重试
```

- 全部不健康时 fail-open：`create_health_status` 451-497 `"all upstream nodes is unhealthy, use default"` 返回 `{}`（全部可用）。
- 流式限制（文档声称，`docs/en/latest/plugins/ai-proxy-multi.md:187`）：首个 SSE 事件已发出后不再 fallback（200 已提交），流会被截断且无终止符。

#### Q2. 主动/被动健康检查

**结论（源码确认 schema 默认值；实现在 `apisix/healthcheck_manager.lua`，基于 resty.healthcheck）**

- ai-proxy-multi 的实例只允许配 `checks.active`（`ai-proxy/schema.lua:202-208` 要求 active 必填）；上游级 `checks` 的默认值在 `apisix/schema_def.lua:149-240`：`type` http、`timeout` 1、`concurrency` 10、`http_method` GET、`http_path` "/"、`healthy{interval 1, http_statuses [200,302], successes 2}`、`unhealthy{interval 1, http_statuses [429,404,500,501,502,503,504,505], http_failures 5, tcp_failures 2, timeouts 3}`。
- 被动默认（`schema_def.lua:244-312`）：`healthy{http_statuses [200..208,226,300..308], successes 5}`、`unhealthy{http_statuses [429,500,503], tcp_failures 2, timeouts 7, http_failures 5}`；`health_checker` 的 anyOf 约束要求必须有 `active`（315-326），即不能只配被动。
- 恢复：连续 `healthy.successes` 次成功（主动默认 2、被动默认 5）即恢复；`healthcheck_manager.lua:254-274` `fetch_node_status` 对 "target not found" 视为可用；定时器 1s。
- **探测带凭据**（`ai-proxy-multi.lua:957-1015` `construct_upstream`）：把实例的 `auth.header` 并入 `checks.active.req_headers`、`auth.query` 并入 `http_path`，因为 LLM 厂商没有免鉴权的健康端点（文档 `ai-proxy-multi.md:116`："OpenAI, DeepSeek, and AIMLAPI do not provide an official health check endpoint"）。文档示例（2426-2498）：`healthy{interval 2, successes 1}`、`unhealthy{interval 1, http_failures 3}`。
- 对既不在 healthy 也不在 unhealthy 列表的状态码（如 401）resty.healthcheck 如何处理，本次未读库源码 → unverified。

#### Q3. 限流

**结论（源码确认）**

- `ai-rate-limiting.lua`（schema 53-172）：按 token，`limit_strategy` `total_tokens|prompt_tokens|completion_tokens|expression`（默认 total_tokens）、`cost_expr`、`instances[{name,limit,time_window}]`、`rejected_code` 默认 **503**、`policy` `local|redis|redis-cluster|redis-sentinel`（默认 local）、`allow_degradation` false、`rules[{count,time_window,key,header_prefix}]`、`show_limit_quota_header` true；头 `X-AI-RateLimit-Limit-<instance>` 等（225-271）。
- **算法：access 阶段 dry-run 占 1，log 阶段按真实 token 结算（后付费）**：

```lua
-- ai-rate-limiting.lua:311
local code, msg = limit_count.rate_limit(limit_conf, ctx, plugin_name, 1, true)   -- cost=1, dry_run=true
-- ai-rate-limiting.lua:464
limit_count.rate_limit(limit_conf, ctx, plugin_name, used_tokens)                 -- 真实用量
```

  底层 `limit-count/init.lua:557-695` `run_rate_limit`：`commit_cost = dry_run and 0 or cost`；`if dry_run and remaining - cost < 0 then remaining = "rejected"`。
- `limit-count`（`limit-count/init.lua:123-230`）：`window_type` `fixed|sliding`（默认 fixed）、`key` 默认 `remote_addr`、`rejected_code` 503、`sync_interval` 默认 -1（NO_DELAYED_SYNC）；Redis 脚本（`limit-count/util.lua:147-204`）：PTTL，`ttl < 0` 则 `SET key cost EX window` 否则 `INCRBY`；key `plugin_name:v1:<key>`；`remaining = limit - res[1]`，`< 0` 拒绝；`redis_timeout` 默认 1000ms。延迟同步模式在 log 阶段走 `incoming_delayed`。
- 流式 token 统计位置：`ai-providers/base.lua:689-734` 每个 SSE 事件把 `parsed.usage` 合并进 `ctx.ai_token_usage`；`ai-protocols/openai-chat.lua:98-104` 注入 `body.stream_options = { include_usage = true }`；`ai-providers/base.lua:71-99` `merge_usage` 处理 Anthropic 把 usage 拆在 message_start/message_delta 的情况（取非零值并重算 total）。
- `limit-req.lua:42-88`：漏桶 `rate`/`burst`/`key`/`policy local|redis|redis-cluster`、`rejected_code` 503、`nodelay` false、`allow_degradation` false，priority 1001。

#### Q4. 凭据映射与多 Key

**结论（源码确认）**

- 凭据按**实例**配置（`auth.header`/`auth.query`/gcp/aws），`ai-providers/base.lua:178-303` `build_request`：`auth.header` 覆盖客户端同名头，`auth.query` 不可被客户端覆盖，AWS SigV4 最后算。
- 没有内置 consumer→上游凭据映射；`key-auth.lua:43-60, 71-107` 只做对外 Key → consumer 的识别（`consumer_schema {key}` 加密存储、先 header 后 query、`hide_credentials`、`anonymous_consumer`，priority 2500）。多 Key 轮询没有专门机制——同一厂商多 Key 需配成多个 `instances`，用 `priority`/`weight` 编排。

#### Q5. 协议转换与模型名映射

**结论（源码确认）**

- 模型名：`ai-proxy/base.lua:267-268` `local model = ai_instance.options and ai_instance.options.model or request_body.model`（实例级覆盖）；`ai-providers/base.lua:112-165` `build_body`：`model_options` 扁平覆盖、`request_body` 深合并、`remove_model`。
- 协议识别顺序（`ai-protocols/init.lua:31-65`）：bedrock-converse → anthropic-messages → openai-responses → openai-chat → openai-embeddings → passthrough。**转换器只有两个**（`converters/init.lua:65-69`）：`anthropic-messages-to-openai-chat`、`openai-embeddings-to-vertex-predict`，其余靠厂商侧 OpenAI 兼容。

#### Q6. License

Apache-2.0（`LICENSE`）。

#### Q7. 对 TGW 最可借鉴的设计

1. `fallback_http_statuses`（把 401/402 这类"Key 失效/欠费"当成可切换信号）+ `retry_on_failure_within_ms` 慢失败保护 + `max_retries` 上限。
2. 实例选择时把"健康状态"与"限流超限状态"一起作为过滤条件（`instance_health_and_rate_limiting`），即限流超限的 Key 临时退出候选池。
3. 主动探测复用实例凭据头；被动 unhealthy 列表只含 429/500/503。

### 2.3 Envoy AI Gateway（重点 Q1/Q2/Q3）

#### Q1. 多上游路由 / failover

**结论（CRD 源码确认；重试策略细节为文档声称）**

- `AIGatewayRoute.spec.rules[]`（`api/v1beta1/ai_gateway_route.go:216-319`）：`matches.headers`（按模型头 `x-ai-eg-model` 匹配，`shared_types.go:57-103` `AIModelHeaderKey`）、`backendRefs`、`timeouts` 默认 60s、`streamIdleTimeout` → `retry_policy.per_try_idle_timeout`。
- `AIGatewayRouteRuleBackendRef`（326-412）：`name`、`modelNameOverride`（"override the name provided in the request"）、`weight` 默认 1、`priority` 0-128 默认 0——"A non-zero value overrides the `fallback` property of the underlying Envoy Gateway Backend. With 0, the priority derived from the `fallback` property applies."
- controller（`internal/controller/ai_gateway_route.go:520-594, 612-623`）：backendRefs → Gateway API `HTTPBackendRef{Weight}`，非零 priority → `backendPriority` HTTPRouteFilter，并追加 catch-all 的 `route-not-found` 规则。
- 触发顺序（文档 `site/docs/capabilities/traffic/provider-fallback.md`）：主后端 `priority: 0`、备后端 `priority: 1`；重试由 BackendTrafficPolicy 定义：`retry{numAttemptsPerPriority: 1, numRetries: 5, perRetry{backOff{baseInterval 100ms, maxInterval 10s}, timeout 30s}, retryOn{httpStatusCodes [500], triggers [connect-failure, retriable-status-codes]}}`。即**先按优先级耗尽当前级，再降级到下一级**，默认只对 500/连接失败重试。

#### Q2. 健康检查

所读 CRD（AIGatewayRoute/AIServiceBackend/BackendSecurityPolicy/QuotaPolicy）里没有 LLM 专属的主动/被动健康检查字段；被动判定依赖上面的 retry 规则，主动检查交给 Envoy Gateway `Backend` 的 active health check。**具体参数与默认值不在本次阅读范围 → unverified**。

#### Q3. 限流

**结论（CRD 源码确认 + 文档声称）**

- `LLMRequestCosts`（`ai_gateway_route.go:100-208`）：`metadataKey`、`type` `OutputToken|InputToken|CachedInputToken|CacheCreationInputToken|TotalToken|ReasoningToken|CEL`，CEL 可用变量 model/backend/input_tokens/cached_input_tokens/cache_creation_input_tokens/output_tokens/total_tokens/reasoning_tokens；统计结果写入 Envoy dynamic metadata `io.envoy.ai_gateway`（`shared_types.go` `AIGatewayFilterMetadataNamespace`）。
- **后付费**：示例 BackendTrafficPolicy `rateLimit.global.rules[].cost.request.number: 0` + `cost.response.from: Metadata`——请求成本 0、响应成本 = token 数；文档 `usage-based-ratelimiting.md:1-200` 明确「token usage charged after response completes; streaming not interrupted」（限额 1000、实际流出 1200 的例子）。按 `x-tenant-id` Distinct + `x-ai-eg-model` Exact 分桶，`limit.fromMetadata` 动态限额。限流后端是 Redis-backed rate limit service。
- `QuotaPolicy`（挂在 AIServiceBackend，文档 `quota-policy.md`）：按模型配额、`costExpression`（CEL）、`bucketRules.clientSelectors`（头 `Exact|Distinct|RegularExpression`）、`mode: Shared` 仅此一种、`shadowMode`、`fromMetadata`（`requests_per_unit`/`unit`）、duration 只能是 `1s|1m|1h|1d|1w|1mo|1y` 之一、所有桶耗尽 → 429、`modelName` 必须等于 `modelNameOverride`、`serviceQuota` 不强制执行、`controller.quotaRateLimitFailureModeDeny` 默认 false（fail open）。
- 流式 token 的提取在 ext-proc filter 内，不在所读目录 → unverified。

#### Q4/Q5（附带）

- 凭据：`BackendSecurityPolicy` type `APIKey;AWSCredentials;AzureAPIKey;AzureCredentials;GCPCredentials;AnthropicAPIKey;OpenAICredentials`（`backendsecurity_policy.go:58-119, 131-137`）；APIKey → `Authorization`，AzureAPIKey → `api-key`，AnthropicAPIKey → `x-api-key`。每请求凭据覆盖 `CredentialOverride`（456-540）：`FromRequestHeaders`（默认头 `x-aigw-api-key` 等，`FallbackToConfigured` 默认 true，false 则 401）或 `FromDynamicMetadata`（如 ext_authz 写入的 namespace），注释明确「Metadata cannot be forged by the client and is the preferred source」。多 Key 轮询不在所读范围 → unverified。
- 协议/模型：`AIServiceBackend.schema VersionedAPISchema`（`OpenAI;Cohere;AWSBedrock;AzureOpenAI;GCPVertexAI;GCPAnthropic;Anthropic;AWSAnthropic;AWSOpenAI;TypeSafe`，`shared_types.go:19-52`）、`modelNameOverride`、`headerMutation`/`bodyMutation`、`headerValueFilters`（`ai_service_backend.go:50-103`）。模型虚拟化行为表在 `site/docs/capabilities/traffic/model-virtualization.md:1-90`。

#### Q6. License

Apache-2.0（`LICENSE`）。

#### Q7. 对 TGW 最可借鉴的设计

1. 请求成本 0 + 响应成本 = token 的「后付费」建模，以及文档明确的「流不中断、允许超额」语义。
2. `QuotaPolicy` 的 `shadowMode`（只观测不拦截）与 CEL 成本表达式（可区分 cached/reasoning token）。
3. `CredentialOverride` 的「可信来源优先（dynamic metadata）+ 缺省回退 + 可选严格 401」三态。

### 2.4 Kong（重点 Q2/Q6）

#### Q2. 主动/被动健康检查

**结论（源码确认实现 + 文档声称默认值）**

- 实现是 resty.healthcheck：`kong/runloop/balancer/healthcheckers.lua:273-281` `healthcheck.new({ name = ws_id..":"..name, shm_name = "kong_healthchecks", checks = checks, events_module = "resty.events" })`；被动上报 164-192（`report_http_status`/`report_tcp_failure`/`report_timeout`，带 "passive"）；`is_upstream_using_healthcheck`（226-236）以「active 的 healthy/unhealthy interval 或 passive 的 tcp_failures/timeouts/http_failures 任一非 0」判定启用，即 **0 = 关闭**；`create_healthchecker`（242-254）在 http 子系统强制把 `type = tcp` 的 active interval 置 0，stream 子系统反之。不启用时 `populate_balancer` 给空上报函数（197-211）。
- 重试钩子：`kong/llm/plugin/base.lua:219-221` `enable_balancer_retry` → `kong.service.set_target_retry_callback`；`kong/runloop/upstream_retry.lua` 只是 `set_next_upstream` 的封装。
- 默认值（官方文档 `https://docs.konghq.com/gateway/latest/how-kong-works/health-checks/`，**文档声称**，因 `kong/db/schema/entities/upstreams.lua` 不在克隆内）：**所有计数阈值与 interval 默认 0，即新建 upstream 健康检查全关**；开启后的典型值 active `http_path` "/"、`timeout` 1s、`concurrency` 10、healthy `http_statuses [200,302]`、unhealthy `http_statuses [429,404,500,501,502,503,504,505]`；passive healthy `[200..208,226,300..308]`、unhealthy `[429,500,503]`；`healthchecks.threshold` 是 upstream 级「最小可用权重百分比」，低于它整个 upstream 返回 503。恢复规则：成功计数达阈值即恢复（主动、被动同）；**被动摘除的目标不会自动恢复**，需 Admin API `PUT /upstreams/{u}/targets/{addr}/healthy` 广播；健康状态按 Kong 节点各自维护，不做集群同步；被动检查不支持 hybrid mode。
- ai-proxy OSS 本身没有 LLM 级（按 Key）的健康检查或 fallback 配置（`kong/plugins/ai-proxy/schema.lua` 无相关字段）。

#### Q6. License 与商业边界

**结论（源码确认 + 文档声称）**

- Kong 内核 Apache-2.0（`LICENSE`）。
- **`ai-proxy-advanced` 不在 OSS 仓库**：`kong/plugins/` 下只有 `ai-proxy`；官方文档 `https://developer.konghq.com/plugins/ai-proxy-advanced/` 写明 "AI Gateway Enterprise: This plugin is only available as part of our AI Gateway Enterprise offering."（页面元数据 `algolia:tier: ai_gateway_enterprise`）。
- OSS 里残留的企业版接缝：`kong/llm/plugin/ctx.lua:182`、`shared-filters/normalize-request.lua:229-230`、`normalize-sse-chunk.lua:219-220`、`normalize-json-response.lua:83-84`、`parse-request.lua:34-35`、`parse-sse-chunk.lua:61-62` 都读取 `ai_plugin_ctx.get_namespaced_ctx("ai-proxy-advanced-balance", "selected_target")`；`kong/plugins/ai-proxy/schema.lua:33-35` 注释要求新增字段时同步 `ai-proxy-advanced/filters/balance.lua` 与 `spec-ee/03-plugins/44-ai-proxy-advanced/02-proxy_spec.lua`。
- 企业版的多目标/failover 能力（文档声称）：`config.targets[].{model.provider, route_type, model.name, model.options}`、`config.balancer`（retries/timeouts，"ignores the timeouts and retries of the Gateway Service"）、`config.balancer.failover_criteria`（`http_429`、`http_502`、`non_idempotent` 等），"Client errors don't trigger failover"。
- 其他 AI 插件（ai-semantic-cache、ai-rag-injector、ai-prompt-guard 等）是否企业版：稀疏克隆无法证明，本次未逐一抓文档 → **unverified**。

#### 附带：OSS ai-proxy 的 Q4/Q5 事实（源码确认）

- 单套凭据 `auth{header_name, header_value(encrypted), param_name, param_value, param_location query|body, gcp_*, aws_*, allow_override 默认 false}`（`kong/llm/schemas/init.lua:55-120`）；`kong/llm/drivers/openai.lua:221-240` `if exist_value == nil or not conf.auth.allow_override then kong.service.request.set_header(auth_header_name, auth_header_value)`；bedrock/gemini 强制 `allow_override=false`（262-266）。没有 consumer→上游凭据映射或多 Key 轮询。
- `route_type` `llm/v1/chat|llm/v1/completions|preserve`（必填）、`model.provider` 九选一、`model.name`（248-260、204-219）；`llm_format` `openai|bedrock|gemini`、`response_streaming` allow|deny|always、`model_name_header` 写 `X-Kong-LLM-Model`（`ai-proxy/schema.lua:7-36`）；`model.name`/options 支持 `$(headers.x)`、`$(uri_captures.x)`、`$(query_params.x)` 模板（`kong/llm/drivers/shared.lua:683-726`）。插件 priority 770（`ai-proxy/handler.lua:4`）。

---

## 三、对 TGW 的可借鉴点（跨项目汇总）

1. **按 Key 的被动摘除 + 双路恢复（Higress）**：失败 N 次（默认 3）摘除 → 进不可用列表并记时间；恢复用「冷却到时直接回挂」或「用该 Key 发一条最小真实请求，200 即回挂」；全部不可用时随机挑一个不可用 Key fail-open；重试时排除刚失败的 Key。TGW 的 token group 探测/摘除/回挂可以直接照这个状态机设计，并且 `healthCheckModel` 式的探测请求要复用正常请求的协议改写与鉴权头（Higress 与 APISIX 都这么做）。
2. **切换信号的分类（APISIX）**：429 与 5xx 各自独立开关，再用 `fallback_http_statuses` 补 401/402 这类「Key 失效/欠费」码；加 `retry_on_failure_within_ms` 防止慢失败后重复等待、`max_retries` 防止一个请求耗尽整个池；限流超限的 Key 临时退出候选池。TGW 每 5 小时 M 的阈值可以借用「超限即退出候选池、窗口结束自动回归」。
3. **后付费 token 计量的统一模式**：请求前只做「读 + 比较」（或 dry-run 占 1），流结束后按真实 input+output 一次 INCRBY（Higress 两段 Lua；APISIX access/log 两阶段；Envoy request cost 0/response cost=tokens）。配套：注入 `stream_options.include_usage`、SSE 分帧重组 usage、Anthropic 多事件 usage 合并、Redis Cluster 用 hash tag。Envoy 文档明确这种模式「流不中断、允许超额」，TGW 需决定是否接受超额，或像 Higress 一样在流中按已用量截断。
4. **订阅类凭据的协议仿真（Higress `claudeCodeMode`/`zhipuCodePlanMode`）**：把 Coding Plan/订阅 Key 的特殊鉴权头、UA、beta 头、路径参数做成 provider 级开关。
5. **可观测先行的限流（Envoy `shadowMode`）与凭据来源三态（Envoy `CredentialOverride`）**：先观测不拦截再切强制；凭据优先取可信来源，缺省回退静态配置，可选严格 401。

---

## 四、未核实项

- Higress：任务列出的 `ai-proxy-multi`、`ai-token-rate-limit`、`ai-rate-limit(-ing)`、`key-auth`、`consumer` 目录在克隆内不存在；`key-auth` 为 C++ 插件未克隆。多 provider fallback 的配置方式（Ingress/Envoy 侧）只从 `x-higress-fallback-from` 处理代码推断；`ai-load-balancer`、`ai-endpoint-picker`、`ai-context-limit` 未深读；`zhipuCodePlanMode` 细节未读；`firstByteTimeout`/`disableStreamUsageStats` 只确认字段存在。
- APISIX：resty.healthcheck 对既不在 healthy 也不在 unhealthy 列表的状态码（如 401）的处理未读库源码；`ai-rate-limiting.get_token_usage` 的具体行未记录（只确认 log 阶段调用它取 `ctx.ai_token_usage`）；`semantic` balancer 未深读。
- Envoy AI Gateway：主动/被动健康检查参数与默认值（在 Envoy Gateway Backend CRD，不在所读文件）；流式 token 提取算法（ext-proc）；多 Key 轮询是否存在；重试策略细节只有文档示例，未在 controller 源码中逐项核对。
- Kong：健康检查默认值来自官方文档站而非源码（`kong/db/schema/entities/upstreams.lua` 不在稀疏克隆内）；除 `ai-proxy-advanced` 外其他 AI 插件的 OSS/企业归属未逐一核实；ai-proxy-advanced 的 `config.balancer` 默认值（retries/timeout）页面未展开。
- 联网：`docs.konghq.com/gateway/*/admin-api/upstream-object/` 抓取失败（网络错误），`ai-proxy-advanced` 的新路径 404，最终用 `/hub/kong-inc/ai-proxy-advanced/` 与 `developer.konghq.com` 成功；WebFetch 对 docs.konghq.com 被分类器拒绝。
- 流程：目录清单用了只读 `ls/find/wc/head/grep`（Bash），与「只用 Read/Grep/Glob」的要求有出入，但未执行任何仓库脚本或修改文件。
