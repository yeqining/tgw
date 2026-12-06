# sweep-04：BerriAI/LitellM 的 Router 与 Proxy（Python）调研笔记

- 调研日期：2026-11-28
- 范围：只看 Proxy / Router（负载均衡、冷却、重试/fallback、健康检查、虚拟 Key、预算/限流、可观测、许可证），不展开 SDK 支持的模型数量。
- 取证规则：本文只记录**实际打开过**的页面。本次因工具中断，源码（raw.githubusercontent.com 上的 router.py / cooldown_handlers.py / _types.py 等）未能打开，所有"默认值"均来自文档页面而非源码，evidence_type 标为 docs；需要源码确认的点集中在第四节。
- 置信度：verified = 页面原文直接写明；likely = 页面间接提及或多处一致但未看到原句；unverified = 未打开来源。

## 一、项目总览表

| 名称 | 仓库 / 文档 | 语言 | 许可证 | star | 最近推送 | 相关度 | 覆盖的需求分组 |
|---|---|---|---|---|---|---|---|
| LiteLLM（BerriAI/litellm） | 仓库 https://github.com/BerriAI/litellm ；文档 https://docs.litellm.ai （README 注明文档源码已迁至独立仓库 BerriAI/litellm-docs） | Python（元数据 language=Python；README 标题自述 "Rust core with Python SDK"，文档导航有 "Rust migration" 条目） | 根目录 MIT（Copyright 2023 Berri AI）；`enterprise/` 目录若存在则按 `enterprise/LICENSE` 单独许可；README 称企业功能在 "LiteLLM Commercial License" 下。GitHub API 返回 NOASSERTION | 64,050（元数据文件 github-meta-2026-11-28.json） | pushed_at 2026-11-28T05:24:58Z；archived=false；open_issues=5,619；forks 13,638 | high | R1 R2 R3 R4 R6 R7 R8（R5 仅核实端点清单，未深挖转换细节） |

## 二、逐项事实

### 2.0 项目状态与许可证（问题 8）

| # | 结论 | 机制 / 细节 | 来源 | 置信度 |
|---|---|---|---|---|
| 2.0.1 | 根许可证是 MIT | 根 LICENSE 原文："Content outside of the above mentioned directories ... is available under the MIT license"，"Copyright (c) 2023 Berri AI" | https://raw.githubusercontent.com/BerriAI/litellm/main/LICENSE | verified（源码） |
| 2.0.2 | `enterprise/` 目录用独立许可证 | LICENSE 原文："All content that resides under the \"enterprise/\" directory of this repository, if that directory exists, is licensed under the license defined in \"enterprise/LICENSE\"." enterprise/LICENSE 的具体条款本次未抓到 | 同上 | verified（存在单独许可）；条款 unverified |
| 2.0.3 | 一部分网关能力只在企业版提供 | README "Enterprise" 段："Features under the LiteLLM Commercial License"；Virtual Keys 文档把 "Key Rotations"（`/key/{key}/regenerate`、grace_period）标为 "Enterprise feature. This feature requires a LiteLLM Enterprise license" | https://github.com/BerriAI/litellm ；https://docs.litellm.ai/docs/proxy/virtual_keys | verified（docs） |
| 2.0.4 | 项目活跃，未归档 | 元数据：pushed_at 2026-11-28T05:24:58Z，archived=false；文档页引用的版本号已到 v1.111、PR #48206 | 元数据文件；https://docs.litellm.ai/docs/proxy/virtual_keys | verified |
| 2.0.5 | 文档与代码分仓 | README："The LiteLLM docs have moved to a separate repository: BerriAI/litellm-docs" | https://github.com/BerriAI/litellm | verified（readme） |
| 2.0.6 | 入站端点清单（仅确认存在） | README "All Supported Endpoints"：`/chat/completions`、`/responses`、`/embeddings`、`/images`、`/audio`、`/batches`、`/rerank`、`/a2a`、`/messages` | https://github.com/BerriAI/litellm | verified（readme） |

### 2.1 模型组与负载均衡策略（问题 1）

| # | 结论 | 机制 / 细节 | 来源 | 置信度 |
|---|---|---|---|---|
| 2.1.1 | 一个 `model_name` 对应多个 deployment 即为模型组；默认策略 `simple-shuffle` | Proxy 文档："simple-shuffle routing strategy is used by default"；Router 文档："We recommend using simple-shuffle (default) for best performance in production"。`routing_strategy: Literal["simple-shuffle","least-busy","usage-based-routing","latency-based-routing"]` | https://docs.litellm.ai/docs/proxy/load_balancing ；https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.1.2 | simple-shuffle = 按 rpm/tpm 加权随机 | Router 文档："Picks a deployment based on the provided Requests per minute (rpm) or Tokens per minute (tpm). If rpm or tpm is not provided, it randomly picks a deployment"；可用 `weight` 指定被选中的相对倍数（"weight: 2 # PICK THIS DEPLOYMENT 2x MORE OFTEN"） | https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.1.3 | 其余策略及含义 | least-busy：active 请求最少的 deployment；usage-based-routing：按当前 RPM/TPM 使用率最低（Proxy 页标注 "bad for perf"，Router 页另有异步版 usage-based-routing-v2）；latency-based-routing：响应最快的 deployment（可配 `routing_strategy_args.ttl`，示例 3600 / 60）；cost-based-routing：成本最低（Async）。Router 页还列出 "Rate-Limit Aware"、"Custom Routing Strategy"（`router.set_custom_routing_strategy`）和异步策略 `lar1` | https://docs.litellm.ai/docs/proxy/load_balancing ；https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.1.4 | deployment 优先级用 `order` | `litellm_params.order`，数值越小优先级越高；同一 order 内由策略挑选；某 order 失败（连接错误、404、429 等）后自动试下一级 order，"Each order level gets its own set of retries before escalating to the next"；所有 order 用尽后才进入配置的 `fallbacks`。429 会立即把该 deployment 放入冷却；若所有 order=1 都在冷却，重试时直接选 order=2 | https://docs.litellm.ai/docs/proxy/load_balancing ；https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.1.5 | 路由组（routing_groups）：对不同模型组用不同策略，且组名可当模型名调用 | `router_settings.routing_groups: [{group_name, models, routing_strategy, routing_strategy_args}]`；每个 model_name 最多属于一个组（重叠抛 ValueError）；组名出现在 `/v1/models`；访问控制上组名是独立模型名（授权组不等于授权成员，反之亦然）；可通过 `Router.update_settings` 或 `/config/update` 运行时更新 | https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.1.6 | 会话粘滞（session_affinity）是 pre-call check | `router_settings.optional_pre_call_checks: ["session_affinity"]`；会话 id 来自 `x-litellm-session-id`（`x-litellm-trace-id` 等价）、任意 `x-<vendor>-session-id`（如 `x-claude-code-session-id`）或 body 的 `metadata.session_id`；首请求落到的 deployment 成为该 (model_group, session_id[, 调用方]) 的 pin；每次请求刷新 pin，`deployment_affinity_ttl_seconds` 默认 3600 是空闲 TTL；pin 存 router cache，配 Redis 则跨实例共享；pin 的 deployment 冷却时请求落到其他健康 deployment 但 pin 保留，恢复后自动回到原 deployment（v1.97.0+；之前会重新 pin）；`session_affinity_repin_on_failover` 默认 false。仅对 async Router 方法与 proxy 请求生效，legacy `usage-based-routing`(v1) 与 `priority` 组内不生效 | https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.1.7 | 加权故障切换 `enable_weighted_failover` | 仅 simple-shuffle 下生效；可重试失败后排除该 deployment id（`metadata._failover_excluded_ids` 累积），在同一模型组内按 weight/rpm/tpm 重新挑，组内全部试过才进入跨组 fallbacks；受 `max_fallbacks`（默认 5）封顶；对 ContextWindowExceededError / ContentPolicyViolationError 不触发；仅 async 路径；与 `order` 同用时先按 order 过滤再在当前 order 层内重挑；冷却仍然独立生效 | https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.1.8 | deployment 级并发上限 `max_parallel_requests` | 优先级：`max_parallel_requests` > `rpm` > `int(tpm/1000*6)`（每 1000 TPM 六个并发，最小 1）> `router_settings.default_max_parallel_requests`；按进程计数（每个 proxy worker 独立，不跨 pod 共享）；满槽时**立即 429，无排队**；该 429 在调用 provider 之前抛出，不计入冷却；router 的重试/fallback 把它当普通 429。文档注明早期版本是排队而非拒绝 | https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.1.9 | deployment id 是 `litellm_params` 的确定性哈希 | "LiteLLM generates a unique model_id for each deployment by creating a deterministic hash of all the litellm_params"；响应头 `x-litellm-model-id` 指出实际服务的 deployment | https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.1.10 | 模型别名 `model_group_alias` | `{alias: model_name}` 或 `{alias: {model, hidden}}`；hidden 时不出现在 `/v1/models`、`/v1/model/info`、`/v1/model_group/info` | https://docs.litellm.ai/docs/proxy/load_balancing | verified（docs） |
| 2.1.11 | 其他 pre-call checks | `enable_pre_call_checks`（上下文窗口、EU 区域过滤）；视觉能力过滤默认开启（`model_info.supports_vision: false` 的 deployment 对带图请求不参与）；`encrypted_content_affinity`（Responses API 加密 reasoning 只能由原 api_key 解密，需粘滞到原 deployment）；`prompt_caching`、`router_budget_limiting`（仅在运行时更新说明中被提及） | https://docs.litellm.ai/docs/routing ；https://docs.litellm.ai/docs/proxy/reliability | verified（docs） |

### 2.2 冷却机制（问题 2）

| # | 结论 | 机制 / 细节 | 来源 | 置信度 |
|---|---|---|---|---|
| 2.2.1 | 冷却作用于单个 deployment 而非模型组 | "Cooldowns apply to individual deployments, not entire model groups"；冷却期间该 deployment 临时移出可用池，其他健康 deployment 继续服务 | https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.2.2 | 未设置 `allowed_fails` / `allowed_fails_policy` 时的默认触发条件 | 表格：429 → 立即冷却，5 秒（默认）；当前分钟内失败率 >50% → 5 秒（默认）；不可重试错误 401(Auth)/404(Not Found)/408(Timeout) → 5 秒（默认） | https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.2.3 | 冷却结束自动回到可用池 | "Deployments automatically recover from cooldown after the cooldown period expires"：监控冷却计时器、到期自动重新启用、逐步重新引入、恢复后重置失败计数器。无人工"上架"动作 | https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.2.4 | 自定义阈值：`allowed_fails` + `cooldown_time` | Router 参数 `allowed_fails=1`（"cooldown model if it fails > 1 call in a minute"）、`cooldown_time=100`（秒）；Proxy 侧放在 `router_settings`；文档注释："cooldown a deployment once it fails more than 3 calls within cooldown_time"。`disable_cooldowns=True` 可整体关闭 | https://docs.litellm.ai/docs/routing ；https://docs.litellm.ai/docs/proxy/reliability | verified（docs） |
| 2.2.5 | 全部 deployment 都在冷却时的错误文案 | "No deployments available for selected model, Try again in 60 seconds. Passed model=... pre-call-checks=False, allowed_model_region=n/a." | https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.2.6 | AllowedFailsPolicy 按错误类型设阈值 | 已在文档出现的字段：`ContentPolicyViolationErrorAllowedFails`、`RateLimitErrorAllowedFails`、`ServiceUnavailableErrorAllowedFails`、`BadGatewayErrorAllowedFails`、`NotFoundErrorAllowedFails`、`InternalServerErrorAllowedFails`；语义为"允许 N 次该类错误后再冷却 deployment"（示例 `RateLimitErrorAllowedFails: 0` = 首个 RateLimitError 即冷却） | https://docs.litellm.ai/docs/routing | verified（docs）；字段完整列表需看源码 `litellm/types/router.py` |
| 2.2.7 | deployment 级 AllowedFailsPolicy | 放在 `model_info.allowed_fails_policy` 下，"takes full precedence over the router-level one for that deployment" | https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.2.8 | 冷却时长如何计算、`allowed_fails` 数值默认值、统计窗口 | **未核实**（文档只给出上表 5 秒与错误文案里的 60 秒；源码 `cooldown_handlers.py` / `cooldown_times.py` 未打开） | — | unverified |

### 2.3 重试与 fallback（问题 3）

| # | 结论 | 机制 / 细节 | 来源 | 置信度 |
|---|---|---|---|---|
| 2.3.1 | `num_retries` 有四个来源，优先级明确 | 1) 请求头 `x-litellm-num-retries`（仅 proxy）> 2) 请求 body `num_retries` > 3) deployment `litellm_params.num_retries` > 4) `litellm_settings.num_retries`；可设 0 关闭重试 | https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.3.2 | `num_retries` 与 provider SDK 的 `max_retries` 是两回事 | "For a call that goes through the router, LiteLLM owns retries and pins the provider client to max_retries: 0"，避免 `(1+N)**2` 次上游调用 | https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.3.3 | 退避方式 | "For RateLimitError we implement exponential backoffs; for generic errors, we retry immediately"；`retry_after` 参数设定重试前最少等待秒数 | https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.3.4 | `RetryPolicy` 按异常类型设重试次数 | 字段：`AuthenticationErrorRetries`、`TimeoutErrorRetries`、`RateLimitErrorRetries`、`ContentPolicyViolationErrorRetries`、`BadRequestErrorRetries`、`NotFoundErrorRetries`、`InternalServerErrorRetries`、`ServiceUnavailableErrorRetries`、`DefaultRetries`；最具体字段优先（NotFoundErrorRetries 管 404，BadRequestErrorRetries 管被报为无效请求的 4xx，DefaultRetries 兜底）；未设字段沿用下一级，"a policy that only sets DefaultRetries retries 404s too" | https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.3.5 | 默认重试次数 | Proxy 负载均衡页测试段落写 "default retries are 3"；未在源码核实 | https://docs.litellm.ai/docs/proxy/load_balancing | likely |
| 2.3.6 | 三类 fallback 的语义 | `content_policy_fallbacks`：对应 `litellm.ContentPolicyViolationError`；`context_window_fallbacks`：对应 `litellm.ContextWindowExceededError`；`fallbacks`：其余所有错误（如 RateLimitError）。按列表顺序尝试；`default_fallbacks` 兜底任何模型失败，模型专属 fallback 覆盖 default_fallbacks；可按 `model_info.id` 指定具体 deployment（跳过冷却检查）；支持通配 `*` 与 `anthropic/<model>` 形式的 key（优先级：精确 key → 兄弟 key → `*`，PR #43062） | https://docs.litellm.ai/docs/proxy/reliability | verified（docs） |
| 2.3.7 | 同一模型组内重试会换 deployment | "A sibling retry selects another eligible deployment in the current group and order level within the retry budget. Setting num_retries: 0 disables those retries without disabling order or cross-group failover." 即：sibling retry（组内换 deployment）、order failover（升到下一 order）、cross-group fallback 是三个独立阶段；`max_fallbacks` 限制链长 | https://docs.litellm.ai/docs/proxy/reliability | verified（docs） |
| 2.3.8 | 上下文错误 fallback 的优先级 | 重试处理后，ContextWindowExceededError 优先走匹配的 `context_window_fallbacks` 链，再是同组后续 order，再是通用 `fallbacks`；匹配链耗尽则直接报错而不继续走 order/通用链 | https://docs.litellm.ai/docs/proxy/reliability | verified（docs） |
| 2.3.9 | fallback 目标受 Key 权限与预算约束（默认开启） | `enforce_fallback_model_access`：每个 fallback 目标先按调用 Key/team/project 的模型权限过滤，无可用目标则返回主模型自身错误；`enforce_fallback_budget`：对每个 fallback 目标重新做 Key/用户预算检查，超预算目标跳过；两者均可用 `general_settings.*: false` 关闭；不带虚拟 Key 的请求（如健康检查）不受限 | https://docs.litellm.ai/docs/proxy/reliability | verified（docs） |
| 2.3.10 | 流式中途失败的处理 | 文档多处提到 "the fallback of a stream that broke mid-stream" 以及 "the retry of a Responses stream that broke mid-stream"：流式首块前失败会回退到其他 deployment；跨 provider / 跨 api_key 的 hop 会丢弃无法解密的 reasoning 项（保留摘要）以避免 `invalid_encrypted_content`。可用 `disable_fallbacks: true`（请求 body 或 Key 级）关闭；首块之前失败则返回该 deployment 自身错误 | https://docs.litellm.ai/docs/proxy/reliability ；https://docs.litellm.ai/docs/proxy/load_balancing | verified（docs，细节需源码确认） |
| 2.3.11 | fallback 记录在 spend logs | `LiteLLM_SpendLogs.metadata` 写入 `attempted_fallbacks`（int，0 表示未 fallback）与 `original_model_group`（str），由 proxy 写入并覆盖客户端同名值 | https://docs.litellm.ai/docs/proxy/reliability | verified（docs） |
| 2.3.12 | 测试开关 | 自 Proxy v1.85.0 起 `mock_testing_fallbacks` / `mock_testing_context_fallbacks` / `mock_testing_content_policy_fallbacks` 从入站请求中剥离，仅 SDK 直调 Router 有效 | https://docs.litellm.ai/docs/proxy/reliability | verified（docs） |

### 2.4 健康检查（问题 4）

| # | 结论 | 机制 / 细节 | 来源 | 置信度 |
|---|---|---|---|---|
| 2.4.1 | 进程探针端点（不打 LLM） | `GET /health/liveliness`（无鉴权，200 "I'm alive!"，优雅关闭时 503）；`GET /health/readiness`（无鉴权，DB 不可达时 503，`db` 字段 connected/disconnected/Not connected）；`/health/readiness/details` 需鉴权，返回 callbacks、cache、version | https://docs.litellm.ai/docs/proxy/health | verified（docs） |
| 2.4.2 | `GET /health` 对每个配置的模型发真实测试请求 | 接受任意有效 Key；返回 `healthy_endpoints` / `unhealthy_endpoints`（含 model、api_base）；`?model=<model_name>` 或 `?model_id=<id>` 检查单个模型；"it costs a few tokens per model" | https://docs.litellm.ai/docs/proxy/health | verified（docs） |
| 2.4.3 | 后台健康检查 | `general_settings.background_health_checks: true`；`health_check_interval` 默认 300 秒；`health_check_details` 默认 true（false 时剥掉端点 URL 与错误信息）；开启后 `/health` 返回缓存的最近结果 | https://docs.litellellm.ai/docs/proxy/health （实际 URL：https://docs.litellm.ai/docs/proxy/health） | verified（docs） |
| 2.4.4 | 探测用什么请求 | 按 `model_info.mode` 选择操作（默认 `chat` → `/chat/completions`；还有 embedding、anthropic_messages `/v1/messages`、rerank、batch 等）；默认 prompt `"test from litellm"`（`DEFAULT_HEALTH_CHECK_PROMPT` 可覆盖）；`health_check_timeout` 默认 60s；`health_check_max_tokens` 默认 16（通配路由不设）；`health_check_model` 用于 `*` 通配路由指定具体模型 | https://docs.litellm.ai/docs/proxy/health | verified（docs） |
| 2.4.5 | 排除/限定探测范围 | `model_info.disable_background_health_check: true` 仅跳过后台循环（按需 `/health` 仍会探测，除非 `general_settings.health_check_skip_disabled_background_models: true`）；`general_settings.background_health_check_model_groups` 限定只探测某些模型组；多 pod 可用 "Shared Health Check State" 协调（未打开） | https://docs.litellm.ai/docs/proxy/health | verified（docs） |
| 2.4.6 | 检查失败是否屏蔽 deployment | Health 页只写 "To route traffic away from deployments that fail health checks, see Health Check Driven Routing"，即存在独立的 Health Check Driven Routing 功能；**该页面两次打开均网络失败**，默认是否开启、屏蔽多久未核实 | https://docs.litellm.ai/docs/proxy/health | likely |
| 2.4.7 | 其他健康端点 | `/health/services?service=`（测告警/日志服务）、`/health/history`、`/health/latest`、`/health/backlog`（in-flight 数）、`/health/drain`（默认 404，需 `enable_drain_endpoint: true`） | https://docs.litellm.ai/docs/proxy/health | verified（docs） |

### 2.5 虚拟 Key（问题 5）

| # | 结论 | 机制 / 细节 | 来源 | 置信度 |
|---|---|---|---|---|
| 2.5.1 | 启用虚拟 Key 需要 Postgres + master key | `DATABASE_URL` + `general_settings.master_key`（必须以 `sk-` 开头）或 `LITELLM_MASTER_KEY`；Key 明文/记录存 `LiteLLM_VerificationTokenTable`，用户与团队的 spend 分别存 `LiteLLM_UserTable`、`LiteLLM_TeamTable`；费用由 `completion_cost()` 按 `/completions`、`/chat/completions`、`/embeddings` 调用累计（USD） | https://docs.litellm.ai/docs/proxy/virtual_keys | verified（docs） |
| 2.5.2 | `/key/generate` 已核实的字段 | `models`、`aliases`、`duration`、`metadata`、`user_id`、`team_id`、`max_budget`、`spend`、`max_parallel_requests`、`tpm_limit`、`rpm_limit`、`budget_duration`、`budget_limits`、`key_alias`、`allowed_routes`、`key_type`（default / llm_api / management / read_only）、`auto_rotate`、`rotation_interval`。`soft_budget` 字段本页未出现，**未核实** | https://docs.litellm.ai/docs/proxy/virtual_keys | verified（docs） |
| 2.5.3 | 时间单位（仅从示例看到） | `duration: "30min"`；`budget_duration: "24h" / "7d" / "10d" / "30d"`；`rotation_interval: "30s" / "30m" / "30h" / "30d" / "90d"`；`grace_period: "24h" / "2d" / "1w"`。完整支持列表（是否有 mo/y）未在源码核实 | 同上 | likely |
| 2.5.4 | Key 从 owner 继承什么 | 模型：有 team_id 的 Key 不继承 owner 的 models；无 team 的 Key 叠加 owner 的 models；管理路由：按 owner 角色决定（proxy_admin 的 Key 可管理 key/user/team，`allowed_routes` 对所有角色生效）；预算与限流：继承 owner 的 `tpm_limit`、`rpm_limit`，无 team 的 Key 还继承 `max_budget`；均可在 Key 上覆盖 | 同上 | verified（docs） |
| 2.5.5 | 启用/禁用 Key | `POST /key/block` → `blocked: true`；`POST /key/unblock` → `blocked: false`（需 master key） | 同上 | verified（docs） |
| 2.5.6 | 生成参数的上界与默认值 | `litellm_settings.upperbound_key_generate_params`（max_budget、budget_duration、duration、max_parallel_requests、tpm_limit、rpm_limit）：超过返回 HTTP 400 "max_budget is over max limit set in config - user_value=200; max_value=100"，不截断；省略或 null 时上界同时充当默认值，不可 opt-out。`default_key_generate_params` 填补缺失字段，但显式 `"budget_duration": null` 会生成永不重置预算的 Key | 同上 | verified（docs） |
| 2.5.7 | 自定义 Key 策略钩子 | `custom_key_generate`（仅 `/key/generate`）、`custom_key_update`（`/key/update`、`/key/bulk_update`、`/team/key/bulk_update`，拒绝返回 403）、`custom_key_policy`（覆盖 generate/update/regenerate，收到 `effective_key`，`duration` 已换算为 `expires`、`budget_duration` 换算为 `budget_reset_at`）；`key_alias_pattern` 正则（`re.fullmatch`，别名 ≤255 字符） | 同上 | verified（docs） |
| 2.5.8 | Key 轮换属企业功能 | `/key/{key}/regenerate` 带 `grace_period`；定时轮换需 `LITELLM_KEY_ROTATION_ENABLED=true`，`LITELLM_KEY_ROTATION_CHECK_INTERVAL_SECONDS` 默认 86400，`LITELLM_KEY_ROTATION_GRACE_PERIOD` 默认空（立即吊销）；文档标注 Enterprise feature | 同上 | verified（docs） |
| 2.5.9 | 多窗口预算 `budget_limits` | 示例：`"budget_limits": [{"budget_duration": "7d", "max_budget": 50}, {"budget_duration": "24h", "max_budget": 5}]`，即一个 Key 可挂多个 (窗口, 上限)；非管理员改预算需 `general_settings.self_serve_budget_policy`（disabled / lower_only / ceiling） | 同上 | verified（docs） |
| 2.5.10 | 下游 Key 的哈希与自定义头 | `litellm_settings.overwrite_user_with_key_hash: true`（v1.95.0）把发往 provider 的 `user` 字段强制设为 Key 的 sha256 token hash——"the same value stored as user_api_key_hash in spend logs"；master key 用固定别名 `litellm_proxy_master_key`。`general_settings.litellm_key_header_name` 可改用自定义头（如 `X-Litellm-Key`）传 Key | 同上 | verified（docs） |
| 2.5.11 | 角色模型 | `proxy_admin`、`proxy_admin_viewer`、`org_admin`、`internal_user`、`internal_user_viewer`、`team`（JWT）、`customer`；`key_generation_settings` 可限制哪些角色能生成 team/personal Key 及必填参数 | 同上 | verified（docs） |

### 2.6 预算、限流与多实例存储（问题 6）

| # | 结论 | 机制 / 细节 | 来源 | 置信度 |
|---|---|---|---|---|
| 2.6.1 | deployment 级硬限流 `enforce_model_rate_limits` | 默认 `rpm`/`tpm` 只用于路由决策；加入 `router_settings.optional_pre_call_checks: [enforce_model_rate_limits]` 后成为硬限制，在到达 provider 前返回 429。RPM/RPD 精确；TPM/TPD 尽力而为（请求前检查是否已超，请求后累加实际 token）。`rpd`/`tpd`/`daily_reset_time`（"HH:MM" UTC）放在 `litellm_params`；超日配额的 deployment 由 router 的重试/fallback 转给同组其他 deployment 直到下次重置 | https://docs.litellm.ai/docs/proxy/load_balancing | verified（docs） |
| 2.6.2 | 限流命中的错误格式与响应头 | `{"error":{"message":"Model rate limit exceeded. RPM limit=60, current usage=60","type":"rate_limit_error","code":429}}`，响应头 `retry-after: 60`；rpd/tpd 时 message 为 "RPD limit=1500, current usage=1501"，`retry-after` 为到下次重置的秒数 | 同上 | verified（docs） |
| 2.6.3 | 多实例共享状态用 Redis | "For multiple LiteLLM proxy instances, add Redis to share rate limit state"：`router_settings.redis_host/redis_port/redis_password`；Router 页："In production, litellm supports using Redis as a way to track cooldown server and usage (managing tpm/rpm limits)"；session pin 也在 Redis 共享。但 deployment 的 `max_parallel_requests` 是进程内计数，不跨 worker | https://docs.litellm.ai/docs/proxy/load_balancing ；https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.6.4 | 数据库表 | 文中出现的表名：`LiteLLM_VerificationTokenTable`（Key）、`LiteLLM_UserTable`、`LiteLLM_TeamTable`、`LiteLLM_SpendLogs`（含 `model_group`、`metadata` 列）。预算/预算窗口对应的表（如 BudgetTable）及其字段**未核实**（users / cost_tracking / team_budgets 页未打开） | https://docs.litellm.ai/docs/proxy/virtual_keys ；https://docs.litellm.ai/docs/proxy/reliability | verified（表名）；预算表 unverified |
| 2.6.5 | Key 级 rpm/tpm 限流命中时的行为与错误格式 | **未核实**（未打开 cost_tracking / users 页面） | — | unverified |

### 2.7 告警、日志回调、可观测性（问题 7）

| # | 结论 | 机制 / 细节 | 来源 | 置信度 |
|---|---|---|---|---|
| 2.7.1 | Router 内置告警 | `AlertingConfig(alerting_threshold=10, webhook_url=...)` 传给 `litellm.Router`，对 "LLM API Exceptions" 与 "Slow LLM Responses" 发 Slack/webhook 告警；Router 页注明 "periodic flush" | https://docs.litellm.ai/docs/routing | verified（docs） |
| 2.7.2 | 自定义回调拿到用量与成本 | `CustomLogger.log_success_event(kwargs, response_obj, start_time, end_time)`，`kwargs["response_cost"]`、`kwargs["litellm_params"]["api_key"/"api_base"/"custom_llm_provider"]`；`litellm.callbacks = [handler]` | 同上 | verified（docs） |
| 2.7.3 | SpendLogs 记录 fallback 信息 | 见 2.3.11 | https://docs.litellm.ai/docs/proxy/reliability | verified（docs） |
| 2.7.4 | 预算告警（邮件/webhook）、Prometheus 指标、日志回调列表 | 文档导航中存在 "Logging & Metrics"、"Alerting"、"Observability" 页面及 `/health/services?service=datadog/slack/langfuse`，但本次**未打开**这些页面 | https://docs.litellm.ai/docs/proxy/virtual_keys （导航）；https://docs.litellm.ai/docs/proxy/health | unverified |

### 2.8 上游限额信号（R6 相关）

| # | 结论 | 机制 / 细节 | 来源 | 置信度 |
|---|---|---|---|---|
| 2.8.1 | 429 的处理 | 收到 429 立即把该 deployment 冷却（默认 5 秒）；RateLimitError 重试用指数退避；429 时 router 会按 order 切到下一级或走 fallbacks；是否读取上游 `retry-after` / `x-ratelimit-*` 头**未核实** | https://docs.litellm.ai/docs/routing ；https://docs.litellm.ai/docs/proxy/load_balancing | verified（429 行为）；响应头解析 unverified |

## 三、跨项目的共识与分歧（仅本条线；其他项目见各自 sweep 笔记）

- 共识（LiteLLM 与多数网关一致的做法）：模型组 = 同名 deployment 列表；冷却只作用于单个 deployment；429 立即冷却、其他错误按阈值；冷却到期自动回池，无需人工；跨组 fallback 是组内重试/order 切换都失败后的最后一步；fallback 目标要重新过 Key 权限与预算检查。
- 值得注意的设计选择：LiteLLM 把 sibling retry（组内换 deployment）、order failover、cross-group fallback 明确拆成三个独立阶段，并分别可开关；`num_retries` 可被请求头/请求体覆盖（调用方可自定重试次数）；deployment 并发满槽直接 429 不排队（早期版本是排队）。
- 对 TGW 需求 3（组内成员下架/上架）最接近的 LiteLLM 机制是 deployment 冷却 + `allowed_fails_policy`（可按错误类型、可按 deployment）+ 会话 pin 保留后自动回原 deployment；对需求 4（按天/5 小时窗口阈值）最接近的是 `rpd/tpd + daily_reset_time`（deployment 级）与 Key 级 `budget_limits` 多窗口（`budget_duration` 如 24h/7d）；LiteLLM 没有看到"任意长度滑动窗口（如每 5 小时）"的 deployment 级计数器。

## 四、未解决 / 需要深读源码才能确认的问题

1. **冷却时长的计算公式与默认值**：`cooldown_time` 数值默认、`allowed_fails` 数值默认、默认 `AllowedFailsPolicy`（按分钟数？按错误类型？）、统计窗口是否为"当前分钟"、`cooldown_time` 与 429 `retry-after` 的关系——需读 `litellm/router_utils/cooldown_handlers.py`、`cooldown_times.py`、`litellm/types/router.py`、`litellm/constants.py`。
2. **Health Check Driven Routing**：页面 `https://docs.litellm.ai/docs/proxy/health_check_driven_routing` 两次打开均返回网络错误（webReader 500）。后台健康检查失败是否默认把 deployment 移出路由、屏蔽多久、恢复条件，均未核实。
3. **`/key/generate` 完整字段与 `budget_duration` 单位**：需读 `litellm/proxy/_types.py` 的 `KeyGenerateRequest`（或 `GenerateKeyRequest`）与 `_duration_*` 辅助函数；`soft_budget`、`rpm_limit`/`tpm_limit` 命中时的错误格式（需读 `litellm/proxy/utils.py` 的 pre-call 钩子）。
4. **预算在多实例下的存储与一致性**：预算表名（BudgetTable / LiteLLM_BudgetTable）、spend 累加是写行锁还是 Redis、是否使用 Prisma（README 提到 `prisma migrate deploy`）；`/user/info`、`/cost_tracking`、`team_budgets` 页面未打开。
5. **告警/日志回调/Prometheus**：`docs/proxy/alerting`、`docs/proxy/logging`、`docs/proxy/prometheus` 未打开；预算阈值告警（邮件/webhook/slack）的触发点未核实。
6. **enterprise/LICENSE 条款**：raw 文件抓取失败（Bash 分类器不可用），只从根 LICENSE 得知存在单独许可。
7. **上游限额信号**：是否解析 `retry-after`、`x-ratelimit-*` 头并据此设定冷却时长——未在任何已打开页面看到。
8. **Rust core**：README 标题与文档导航的 "Rust migration" 表明部分核心已迁到 Rust，但 Router/Proxy 逻辑当前在 Python 还是 Rust 未核实（元数据 language=Python）。
9. 本次为工具中断前的部分结果：源码零打开，所有默认值的 evidence_type 均为 docs，不是 source_code。
