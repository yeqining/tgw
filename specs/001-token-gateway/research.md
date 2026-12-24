# 调研记录：开源实现与设计依据

**调研日期**：2026-11-28 首轮扫描，2026-12-05 源码深读。
**用途**：为[功能规格](spec.md)的需求与默认值提供一手依据，供技术计划阶段选型使用。
本文只汇总已核实的事实。每条事实的原始证据（「路径:行号」、URL、原文引用）都在 `research/` 目录的证据笔记里，本文只给出出处，不重复粘贴。

## 1. 范围与方法

- **一手来源优先**：官方文档、仓库源码。源码来自只读浅克隆，对应 commit 见 [_meta/clone-manifest-2026-11-28.txt](research/_meta/clone-manifest-2026-11-28.txt)；仓库元数据（star、许可证、最近推送）见 [_meta/github-meta-2026-11-28.json](research/_meta/github-meta-2026-11-28.json)，是 2026-11-28 的快照。
- **置信度**：笔记中区分「源码确认」「文档声称」「未核实」。未经核实的结论不作为任何一条需求的唯一依据。
- **局限**：首轮 9 个角度的联网扫描只有 2 个完成，其余 7 个因推理网关不可用中断；随后改为直接阅读本地源码副本补齐。联网工具在调研期间间歇不可用，个别官方页面未能打开，已列入第 9 节。

### 证据笔记

| 笔记 | 内容 | 证据类型 |
| --- | --- | --- |
| [sweep-04-litellm.md](research/sweep-04-litellm.md) | LiteLLM Router / Proxy：模型组、冷却、重试、虚拟 Key、预算 | 官方文档 |
| [sweep-09-vendor-quota.md](research/sweep-09-vendor-quota.md) | 厂商订阅额度窗口语义与限流信号（MiniMax、OpenAI、Anthropic、智谱、阿里云、Kimi、Gemini、DeepSeek） | 官方文档 |
| [deep-01-new-api.md](research/deep-01-new-api.md) | new-api：渠道自动禁用与恢复、重试、选路、多 Key、令牌、看板 | 源码 |
| [deep-02-subscription-aggregators.md](research/deep-02-subscription-aggregators.md) | CLIProxyAPI、sub2api、claude-relay-service：账号池、错误规则、冷却、阈值 | 源码 |
| [deep-03-app-gateways.md](research/deep-03-app-gateways.md) | llmgateway、bifrost、portkey-gateway、LiteLLM 源码确认：Key、预算、限流、看板、凭据 | 源码 |
| [deep-04-infra-gateways.md](research/deep-04-infra-gateways.md) | Higress、APISIX、Envoy AI Gateway、Kong：故障转移、健康检查、限流插件 | 源码与文档 |
| [deep-05-rate-limit-algorithms.md](research/deep-05-rate-limit-algorithms.md) | 限流算法、三种窗口语义、预扣与后计、429 惯例、时钟与重启 | 源码与官方文档 |
| [deep-06-health-ejection.md](research/deep-06-health-ejection.md) | nginx、HAProxy、Envoy、pingora、failsafe-go、Resilience4j：摘除、恢复、重试 | 源码与官方文档 |
| [deep-07-agent-protocols.md](research/deep-07-agent-protocols.md) | coding agent 的入站协议、厂商兼容入口、协议互转损失、流式错误 | 官方文档与源码 |
| [deep-08-protocol-conversion-go.md](research/deep-08-protocol-conversion-go.md) | Go 语言可复用的协议转换库：CLIProxyAPI、RelayKit、Bifrost、Higress、Eino 等的对照与选型 | 源码与官方仓库 |

## 2. 候选实现总览

| 项目 | 语言 | 许可证 | star（2026-11-28） | 对 TGW 的参考价值 |
| --- | --- | --- | --- | --- |
| BerriAI/litellm | Python（Router 核心已迁 Rust） | MIT；`enterprise/` 目录为商业许可 | 64,050 | 模型组、冷却、虚拟 Key、预算；参考最广 |
| router-for-me/CLIProxyAPI | Go | MIT | 59,629 | 订阅账号池、错误规则引擎、冷却时长表 |
| QuantumNous/new-api | Go + React | AGPL-3.0，另有附加条款 | 52,667 | 渠道自动禁用、三态状态、看板；直接同类 |
| Wei-Shaw/sub2api | Go + Vue | LGPL-3.0 | 46,726 | 上游 5h/7d 阈值、对外 Key 限流、规则 |
| songquanpeng/one-api | Go | MIT | 37,487 | new-api 的前身，2026 年 1 月后无推送 |
| Wei-Shaw/claude-relay-service | Node.js | MIT | 12,844 | 优先级调度、凭据加密 |
| Portkey-AI/gateway | TypeScript | MIT | 13,459 | 重试与退避配置；开源版无 Key 与预算 |
| maximhq/bifrost | Go | Apache-2.0 | 10,079 | 多窗口预算、看板聚合接口 |
| theopenco/llmgateway | TypeScript | 根许可类型未核实；`ee/` 为商业许可 | 未入快照 | 上游 Key 加密、按模型聚合的统计接口 |
| alibaba/higress | Go（Wasm 插件） | Apache-2.0 | 9,870 | 按 Key 摘除的默认值、token 限流 |
| apache/apisix | Lua | Apache-2.0 | 17,385 | 健康检查、慢失败保护 |
| envoyproxy/ai-gateway | Go | Apache-2.0 | 未入快照 | 优先级与重试、配额的观察模式 |
| Kong/kong | Lua | Apache-2.0；`ai-proxy-advanced` 等属企业版 | 44,429 | 主动与被动健康检查的分工 |
| cloudflare/pingora | Rust | Apache-2.0 | 28,115 | 手动开关与健康位正交 |

TGW 与这些项目定位不同：它们面向服务器或多租户部署，TGW 是本机运行、以看板为唯一入口的单用户程序。下文只取与 TGW 四项核心能力相关的事实。

## 3. token group 与选路

- 「一个模型名对应多个可替换的上游」是所有实现的共同抽象。LiteLLM 默认 `simple-shuffle`（按 rpm、tpm 或 `weight` 加权随机），可用 `order` 分优先级层，每层有自己的重试次数；`enable_weighted_failover` 会排除本次已失败的成员再重挑。（sweep-04 §2.1）
- new-api 用 `abilities(group, model, channel_id)` 表加内存缓存选路；优先级和权重是渠道级属性；重试序号就是「优先级层序号」，逐层降级、层内加权随机，但不维护失败集合。（deep-01）
- CLIProxyAPI 提供 round-robin、fill-first、平滑加权三种，priority 大者优先；sub2api 与 claude-relay-service 都是「priority 升序 → 最久未用 → 取第一个」。（deep-02 §一 1.4）
- APISIX 按 priority、weight 选实例，跳过不健康与限流超限的实例。（deep-04 §2.2）
- 会话粘滞在 LiteLLM 中是一个可选的前置检查：同一会话固定到同一成员，冷却期间保留、恢复后回到原成员，默认空闲有效期 3600 秒。（sweep-04 §2.1）

## 4. 健康判定、下架与恢复

**触发条件**

- new-api 的 `ShouldDisableChannel`（`service/channel.go:65-92`）有四路触发：错误码、状态码区间（默认只有 401）、错误文案关键词（默认 7 条）、健康检查响应超时（5 秒）。本机来源的错误一律豁免；一次命中即禁用；手动禁用优先于自动。（deep-01）
- LiteLLM 源码默认：`allowed_fails` 3 次、`cooldown_time` 5 秒、失败率阈值 50% 且至少 5 次请求，统计窗口是当前分钟；只有一个成员的组默认不冷却。429 立即冷却，401、404、408 也冷却。（deep-03 §5.1、sweep-04 §2.2）
- llmgateway：连续 3 次错误拉黑 30 秒，401、403 永久拉黑。（deep-03 §2.2）
- Higress 按 apiToken 摘除，默认连续失败 3 次、成功 1 次、检查间隔 5 秒、切换信号为 4xx 与 5xx。（deep-04 §2.1）
- APISIX 被动判定的默认不健康状态码是 429、500、503；主动探测必须显式配置。（deep-04 §2.2）
- Envoy 是按连续摘除次数延长冷却的典型：`base_ejection_time` 30 秒 × 次数，`max_ejection_time` 300 秒。（deep-06 §Q7）

**错误分类**

- 连接失败、超时、5xx 在所有来源里都算失败；调用方导致的 4xx、内容拦截、客户端取消都不算；429 各家不一致，需要 TGW 自己定义分类表。熔断库的默认行为是「任何错误都算失败」，不能直接套用。（deep-06 §Q4、§Q8）
- 订阅聚合类实现把上游错误分三层识别：状态码 → 响应体关键词 → 厂商窗口响应头。sub2api 明文规定厂商窗口头优先于用户自定义规则（`ratelimit_service.go:371-374`）。（deep-02 §二 Q2、§三 Q2）
- 401、403 作为硬失败是 TGW 需要自定的项；旁证是 APISIX 的 fallback 状态码可包含 401、402。（deep-04 §2.2、deep-06 §Q8）

**冷却与恢复**

- CLIProxyAPI 的冷却表：401、402、403 下架 30 分钟，404 下架 12 小时，5xx 冷却 60 秒，429 指数退避从 1 秒起、封顶 30 分钟；窗口重置时刻附加 1–30 秒随机抖动。（deep-02 §二 Q2、Q3）
- nginx 是 `max_fails` 1 次、`fail_timeout` 10 秒，到期直接满量恢复；HAProxy 是 `fall` 3 次、`rise` 2 次加 `slowstart` 线性放量。（deep-06 §Q1、§Q7）
- 熔断库默认相差两个数量级：failsafe-go 1 次失败即打开、60 秒后半开放行 1 个；Resilience4j 100 次窗口、失败率 50%、60 秒后半开放行 10 个。（deep-06 §Q2）
- Kong 文档的原则：「被动负责下架，主动只在不健康时探测以便自动上架」。（deep-06 §Q3）
- LiteLLM 的 Health Check Driven Routing 默认关闭，间隔 300 秒，结果过期阈值为间隔的 2 倍，可忽略 429 与 408。（deep-03 §5.5）
- pingora 把手动开关与健康位分开：可用 = 手动启用 且 健康。（deep-06 §Q8）

**各家的空白**

- 三个订阅聚合网关在挂起到期后都是直接恢复，没有渐进放量；它们的探测结果都不改变调度状态。（deep-02 §五）
- new-api 的多 Key 渠道按序号隔离，但被隔离的 Key 不会再被健康检查测到，自动恢复实际走不通（源码推断，未运行验证）。（deep-01）
- Kong 开源版的被动摘除不会自动恢复，需要管理接口置回健康。（deep-04 §2.4）

## 5. 切换与重试

- 重试与切换是两件事，而且各家都很克制：bifrost 与 portkey 默认重试 0 次，LiteLLM 默认 2 次，new-api 默认 0 次。（deep-01、deep-03）
- LiteLLM 把「组内换成员」「下一优先级层」「跨组 fallback」拆成三个独立阶段，`max_fallbacks` 默认 5；把厂商 SDK 自身的重试固定为 0，避免 (1+N)² 次上游调用；fallback 目标要重新过调用 Key 的权限与预算。（sweep-04 §2.3、deep-03 §5.4）
- 切换信号：new-api 默认对 401–407、409–499 与除 504、524 外的 5xx 重试，400 与 408 不重试；portkey 为 429、500、502、503、504，总时长上限 60 秒并读取 retry-after。（deep-01、deep-03 §4.2）
- APISIX 有慢失败保护 `retry_on_failure_within_ms`：失败发生得足够早才继续换实例，并限制最大重试次数。（deep-04 §2.2）
- 「已向客户端发送任何内容就不能转移」是 nginx 文档的原话；new-api、portkey、LiteLLM 的流式路径都遵守这一点。（deep-06 §Q5、deep-01、deep-03）
- 通用做法：重试只在一层做，每个请求不超过 3 次尝试，全局重试预算 10%–20%，指数退避加抖动，失败后转移到不同成员而不是原地重试。（deep-06 §Q5）
- 全部成员失效时各家不同：Higress 选择放行，Envoy AI Gateway 的配额策略默认放行，Kong 返回 503 并继续探测。（deep-04、deep-06 §Q8）

## 6. 窗口阈值

**算法与窗口语义**

- 固定窗口在边界处可以放行到上限的两倍；精确的滑动窗口依赖时间戳日志，存储随请求数增长；近似的滑动计数 Cloudflare 实测误判率 0.003%；令牌桶、漏桶、GCRA 是「速率加突发」模型，不是配额语义。（deep-05 §一、§Q1）
- 首次调用起算的固定窗口：键不存在时先建键并设过期时间，再累加，过期时间就是重置时刻（APISIX、Higress、lyft/ratelimit 的写法）。精确滑动用有序集合日志；日历对齐必须显式指定时区，夏令时会让一天变成 23 或 25 小时。（deep-05 §Q2）
- 检查与自增必须是同一次原子操作，否则并发下必然超放。（deep-05 §Q2）
- 滑动窗口下被拒绝的请求不计入，否则调用方会「永远差一点」。（deep-05 §三）

**各家的阈值能力**

- new-api 的令牌没有任何按时间窗的调用次数限制。（deep-01）
- LiteLLM：Key 级 `budget_duration` 单位 s、m、h、d、mo，固定窗口加标准化格点重置，`budget_limits` 可挂多个窗口；RPM、TPM 超限返回 429 加 retry-after；上游级只有按 UTC 日的 rpd、tpd。没有任意时长的滑动窗口。（deep-03 §5.2、sweep-04 §2.6）
- llmgateway：Key 预算只按美元；限流对请求用 Redis 有序集合滑动窗口并预扣，对 token 用固定桶后付；Redis 故障时放行；超限返回 401 而不是 429。（deep-03 §2.1、§2.4）
- bifrost：预算与限流是独立表，可挂多个窗口；窗口二选一——锚定创建时刻的滚动格点，或日历对齐（只有天、周、月、季、年）；限流 429、预算 402。（deep-03 §3.1、§3.4）
- sub2api：上游可按 5 小时、7 天窗口的已用百分比提前下架到窗口重置；对外 Key 可设 5 小时、1 天、7 天限额（按美元计，首次使用锚定的固定窗口）。三家订阅聚合网关都没有按调用次数的滑动窗口。（deep-02 §三 Q5）
- 按 token 计量的限流都是事后结算：请求前只比对，流结束后按实际用量累计，所以流式过程中可能超额（Higress、APISIX、Envoy AI Gateway）。（deep-04）

**计数规则**

- bifrost 的规则最清晰：上游已消耗 token 的失败请求仍计费，请求数只记成功的，尝试级有幂等键。llmgateway：失败请求不计美元但计入 RPM。（deep-03 §2.5、§3.5）
- 按调用次数计量可以在放行时原子预扣；按 token 需要两阶段。（deep-05 §Q3）

**超限响应**

- RFC 6585 规定 429 应带说明、可带 Retry-After；RFC 9110 规定 Retry-After 可为秒数或 HTTP 日期。nginx 与 APISIX 默认返回 503，Higress 返回 429。（deep-05 §Q4）
- 有现成的「先观察再拦截」模式：Envoy AI Gateway 配额策略的 `shadowMode`、APISIX 限流的 dry-run。（deep-04）

**持久化与时钟**

- 内存计数在进程重启后清零；窗口边界用 UTC 墙钟，等待时长用单调时钟；时钟回拨用「上次时刻与当前时刻取较大者」修正。（deep-05 §Q5）

## 7. 厂商额度窗口与限流信号

详见 sweep-09，以下是与 TGW 直接相关的结论。

| 信号类别 | 实例 | 对 TGW 的含义 |
| --- | --- | --- |
| 配额窗口耗尽 | MiniMax 2056 / 2067；智谱 1316 / 1317 / 1310（响应体带 `next_flush_time`）；阿里云 `hour / week allocated quota exceeded` | 下架到上游给出的重置时刻 |
| 瞬时限流 | HTTP 429 带 `retry-after`；MiniMax 2062；Anthropic `rate_limit_error` | 短暂退避，不计入故障 |
| 服务过载 | Anthropic 529 `overloaded_error`；OpenAI 503；智谱 1305 | 按失败信号处理 |
| 凭据失效 | 401 / 403 | 立即下架，需要人工处理 |

- 「每 5 小时」至少有四种实现：MiniMax 是首次使用起算、到期恢复满额；阿里云 Coding Plan 是真滑动窗口，每分钟释放 5 小时前的用量；Anthropic、Kimi、OpenAI 称 rolling 但起点未说明；智谱的表述有歧义但错误码带重置时间。（sweep-09 §3.1）
- 窗口语义、计量单位各厂商都不统一，网关无法在本地精确复算上游剩余额度。应以**上游返回的重置时间**为主、本地计数为辅。（sweep-09 §3.5）
- 订阅 Key 与按量 Key 严格分离，订阅额度耗尽不会自动扣余额，应立即切换到其他上游。（sweep-09 §3.3）
- 阿里云与智谱的条款明确禁止共享或中转订阅 Key，并写明可暂停订阅或封号。（sweep-09 §2.4、§2.5）
- 流式响应可能在 200 之后才出错：Anthropic 用 `event: error`，智谱通过 `finish_reason` 返回。（sweep-09 §2.3、§2.4）

## 8. 对外 Key、协议、看板与凭据

**对外 Key**

- new-api 令牌字段：`model_limits`、`expired_time`、`remain_quota`、`allow_ips`、`group`。（deep-01）
- LiteLLM `/key/generate`：`models`、`duration`、`max_budget`、`budget_duration`、`budget_limits`、`rpm_limit`、`tpm_limit`、`max_parallel_requests`、`key_alias`；可封禁与解封；Key 轮换是企业功能。（sweep-04 §2.5）
- llmgateway 对下游 Key 只存 HMAC 指纹与掩码。（deep-03 §2.7）

**入站协议（官方文档已核实）**

| Agent | 入站协议 | 指向网关的方式 |
| --- | --- | --- |
| Claude Code | 仅 Anthropic Messages | `ANTHROPIC_BASE_URL` |
| OpenAI Codex CLI | 仅 OpenAI Responses | `config.toml` 的 `model_providers`，`wire_api` 只有 responses 一个取值 |
| OpenCode | Chat Completions、Responses、Anthropic、Gemini 均可选 | `opencode.jsonc` 的 `providers` |
| Qwen Code | Chat Completions（默认）、Responses、Anthropic | `OPENAI_BASE_URL` 或 `ANTHROPIC_BASE_URL` |
| Cline、Roo Code、aider、Goose | Chat Completions | 各自的 Base URL 设置 |

出处：deep-07 §1。

**Claude Code 对网关的硬性要求**（https://code.claude.com/docs/en/llm-gateway-protocol.md）：

- `anthropic-beta` 与 `anthropic-version` 请求头必须原样转发；推理请求发往 `/v1/messages?beta=true`。
- 每个响应必须给出完整的事件序列，直到最后的 `message_delta` 与 `message_stop`；缺少则 Claude Code 视为连接中断。
- 长思考期间上游的 `ping` 事件可能是流上仅有的字节，网关剥离或缓冲它们会触发 Claude Code 的空闲超时。
- 上游 400 的错误体必须原样转发，Claude Code 靠匹配错误文案做能力降级重试；网关用自己的信封包装会破坏这条恢复路径。
- `system` 数组须原样透传；`cache_control` 丢失的后果是每一轮都按未缓存输入计费。

**协议互转的已知损失**：`system` 数组与 `cache_control` 合并即丢；并行的工具调用被截成首个；thinking 的 `signature` 与 `encrypted_content` 跨协议无法保留；`cache_creation_input_tokens` 无处安放；图片只有 data URL 可转。Chat Completions 与 Gemini 没有官方的流内错误规范。（deep-07 §3、§4）

**看板与统计**

- new-api 的看板基于小时级预聚合表 `quota_data`，接口 `/dashboard/{overview,models,flow,users}`；日志 `/api/log`，统计 `/api/log/stat`。（deep-01）
- llmgateway：`GET /activity?groupBy=model|apiKey|user&timeRange=…`，每个时间桶带 `modelBreakdown[]`。bifrost：`GET /api/logs/dashboard` 一次返回 overview、provider_usage、model_rankings。portkey：静态控制台加 `/log/stream` 事件流。（deep-03 §2.6、§3.6、§4.3）
- 管理面的两种做法：sub2api 的运维页加二次验证；CLIProxyAPI 的路径式配置接口加 ETag 条件更新。（deep-02）

**凭据保护**

- 做得最完整的是 llmgateway：上游 Key 用 AES-256-GCM，附加认证数据绑定行与组织，支持密钥轮换。bifrost 可选 AES-GCM 并存 SHA-256 摘要索引。（deep-03 §2.7、§3.7）
- new-api、CLIProxyAPI、sub2api 的上游凭据都是明文存储；new-api 的列表接口省略 Key、查看完整 Key 需要管理员加二次验证并留审计。（deep-01、deep-02）
- portkey 的日志把请求头统一记为 `[REDACTED]`；new-api 用 `MaskSensitiveInfo` 统一脱敏。（deep-03 §4.4、deep-01）

## 9. 共识、分歧与空白

**共识**

1. 错误分类先于一切：可用性类错误才触发切换，调用方错误原样返回。
2. 流式响应一旦开始输出就不能重试或切换。
3. 重试是转移而不是原地重试，且有次数与时间上限。
4. 冷却时长应随连续失败增长并设上限。
5. 手动下架与自动健康判定必须正交。
6. 检查与扣减必须原子，否则并发下超发。
7. 上游给出的重置时间优先于本地估算。

**分歧**

- 下架阈值从 1 次到 100 次调用不等；冷却从 5 秒到 12 小时不等。TGW 需要按自己的流量特征（单机、低并发、流式长请求）取值。
- 429 是否算不健康：Kong、APISIX 算，nginx 需显式配置。
- 全部成员失效时放行还是拒绝。
- 超限用 429、503、401 还是 402。

**各家共同的空白**（TGW 可以做得更好的地方）

- 恢复后的渐进放量：只有 HAProxy 的 `slowstart` 与 Envoy 的摘除比例保护，应用层网关普遍是到期直接满量恢复。
- 探测结果影响调度：三家订阅聚合网关的探测都不改变调度状态。
- 按调用次数的滑动窗口阈值：没有一家提供。
- 所有功能在一个本机看板里可见可操作：参考实现要么偏配置文件，要么面向多租户运营。

## 10. 许可证注意事项

- **new-api** 是 AGPL-3.0 并有附加条款（修改版须保留署名与原项目链接）。TGW 可以借鉴设计，但不适合直接复制其代码，除非 TGW 也采用兼容许可。
- **sub2api** 是 LGPL-3.0，**claude-relay-service**、**CLIProxyAPI**、**LiteLLM**（根目录）、**one-api**、**Portkey gateway** 是 MIT 或 Apache-2.0，**bifrost**、**Higress**、**APISIX**、**Envoy AI Gateway**、**Kong** 是 Apache-2.0。
- **LiteLLM** 的 `enterprise/` 目录与 **llmgateway** 的 `ee/` 目录是独立的商业许可；Kong 的 `ai-proxy-advanced` 等插件不在开源仓库。
- 是否复用代码由技术计划阶段决定；本文的结论都可以只借鉴设计而不复制实现。

## 11. 对 TGW 的设计结论

**采纳**

| 结论 | 依据 |
| --- | --- |
| 先定义错误分类表：可用性类才切换，调用方类原样返回 | deep-06 §Q4、§Q8；new-api 的本机错误豁免 |
| 被动为主、主动为辅：有真实流量时靠流量判定，下架后才探测 | Kong 文档（deep-06 §Q3）；三家探测不改调度的反面案例 |
| 下架需要连续失败，凭据失效类立即下架；冷却翻倍并设上限，附加随机抖动 | Envoy、CLIProxyAPI、deep-06 §Q6 |
| 恢复先试探后放量 | HAProxy slowstart；宪章原则 III |
| 已开始输出的流不重试 | nginx 原文；new-api、portkey、LiteLLM |
| 一次调用最多尝试 3 个不同成员，并有总时间预算 | Google SRE；APISIX 慢失败保护 |
| 厂商返回的重置时间优先于自定义规则 | sub2api `ratelimit_service.go:371-374` |
| 阈值是统一对象，可挂在上游或对外 Key 上，一个对象可挂多条 | bifrost、LiteLLM `budget_limits`、sub2api |
| 三种窗口语义各用一种计数方式，对外接口一致 | deep-05 §三 |
| 按调用次数在放行时预扣 | deep-05 §Q3 |
| 超限返回 429 并说明哪个阈值、何时重置 | RFC 6585、RFC 9110、LiteLLM |
| 阈值提供「仅观察」模式 | Envoy AI Gateway `shadowMode`、APISIX dry-run |
| 同协议成员优先，Claude Code 依赖的协议行为原样透传 | deep-07 §1.2 |
| 手动下架与健康判定正交 | pingora、new-api |
| 上游凭据加密存储，对外 Key 只存指纹与掩码 | llmgateway |
| 统计接口支持按模型聚合与时间范围 | llmgateway `activity`、bifrost dashboard |

**不采纳或后置**

| 做法 | 原因 |
| --- | --- |
| 按金额或 token 的预算、限流 | 用户需求是调用量；各家按 token 计量都是后付，流式中会超额 |
| 全部成员失效时放行 | 会突破阈值；失败的放行还会让冷却继续翻倍 |
| 一次失败即下架 | 对流式长请求过于敏感 |
| 跨组 fallback | 首版的 Key 与 token group 绑定关系简单 |
| 入站兼容 OpenAI Responses | Codex 专用，国内上游均不提供，列为后续 |
| 会话粘滞 | 有价值（缓存命中），但不是首版必需 |

## 12. 未核实事项

- LiteLLM 的 Router 核心在该 commit 已迁到 Rust，`litellm/router_rust/` 不在副本中；同组重试的选择细节与流式首块后的处理未读到源码。
- sub2api 的高级调度器（`openai_account_scheduler.go`）、对外 Key 的存储方式；CLIProxyAPI 的加权信用补偿细节。
- Higress 多 provider fallback 的配置方式（从头处理代码推断）；Envoy AI Gateway 的健康检查参数与流式 token 提取；APISIX 健康检查对未列状态码（如 401）的处理。
- HAProxy `retries` 的数值默认、Envoy RetryPolicy 字段默认。
- Anthropic 订阅 5 小时窗口的官方帮助文章（支持站点不可达）；`anthropic-ratelimit-unified-*` 头的完整字段集；MiniMax `GET /v1/token_plan/remains` 的响应结构。
- llmgateway 的根许可证类型。
- Cursor、Windsurf、Gemini CLI 的自定义 Base URL 能力。
- 各默认值是否适合 TGW 的真实流量，需要在实现后的故障演练中校准。

## 13. 技术计划阶段的设计决策（2026-12-05）

技术栈由用户在规格确认后选定：后端 Go，看板 React + Vite，协议转换复用第三方库。下面每条按「决定 / 理由 / 考虑过的其他方案」记录，供 plan.md 与 tasks.md 引用。选型依据主要来自 [deep-08-protocol-conversion-go.md](research/deep-08-protocol-conversion-go.md)。

### D-1 后端语言与 HTTP 层

- **决定**：Go，HTTP 层只用标准库 `net/http`，不引入 Web 框架。
- **理由**：用户选型；编译成单文件可执行程序，便于分发；并发处理流式长连接是语言的强项；标准库 1.22 之后的模式路由足够表达 TGW 的端点。
- **其他方案**：Node.js + TypeScript、Python + FastAPI（规格阶段列出，用户未选）；gin、chi 等框架（TGW 端点很少，不需要）。

### D-2 看板前端

- **决定**：React + TypeScript + Vite，组件库用 Ant Design，图表用 Recharts。构建产物（`web/dist`）用 `go:embed` 嵌进可执行文件，运行时只有一个进程。
- **理由**：用户选型；组件化与图表生态成熟；模型对这套组合非常熟悉，适合交给成本较低的模型实现。
- **其他方案**：Vue + Vite（用户未选）；服务端渲染加原生 JS（实时刷新与图表要手写，交互变复杂后难维护）。

### D-3 存储

- **决定**：SQLite 单文件（`data/tgw.db`，WAL 模式），驱动用 `modernc.org/sqlite`。
- **理由**：事务可以保证阈值「检查与扣减」的原子性（宪章原则 IV）；不需要外部服务，符合本机程序的定位；`modernc.org/sqlite` 是纯 Go 实现，Windows 上不需要 C 编译器。
- **其他方案**：`mattn/go-sqlite3`（需要 cgo 与本机 C 工具链，Windows 上容易出问题）；JSON 文件（并发写与统计查询都要自己实现）。

### D-4 协议转换

- **决定**：直接依赖 CLIProxyAPI 为 SDK 使用者提供的公开入口 `github.com/router-for-me/CLIProxyAPI/v8/sdk/translator/builtin`，版本钉死在 v8.1.15（2026-12-04 发布），在 TGW 内用一层窄接口（`internal/convert`）包起来。MIT 许可。
- **用法**：`from` 取入站协议、`to` 取上游协议；每条流新建一个 `param` 状态，流结束即丢弃；`TranslateStream` 查不到对应的转换器时原样回退，所以同协议透传不需要单独的分支。
- **理由**：调研中它是唯一同时满足「MIT、双向、支持流式、可以直接 import」的模块；以原始 JSON 进出，与 TGW「同协议透传、异协议转换」的设计契合；维护活跃，兼容细节经过大量客户端长期打磨；直接依赖可以随时升级，而移植 5 到 6 千行代码的维护成本接近自研。
- **带来的约束**（均已核实）：Go 工具链必须是 **1.26.10 或更高**；模块会带入 gin、logrus、MoeForge/moego 等传递依赖（gin、logrus、moego 都是 MIT），TGW 自己不使用它们；`sdk/translator` 没有找到公开的 API 稳定性承诺，升级版本时必须重跑转换测试。
- **需要 TGW 自己补写的部分**：SSE 的分帧（跨 TCP 包的半包、CRLF 与 LF 混用、`event:` 与 `data:` 的配对、Anthropic 的 `ping` 透传）；流中错误的传播（该库在 OpenAI 到 Claude 的方向会忽略流中的错误体，TGW 要自己检测并合成 `event: error`）；非 2xx 响应体的格式转换；thinking 签名的保留策略（该库在两个方向都会丢弃签名）；`max_tokens` 的默认值（该库默认 32000）；用量字段的口径。
- **已知的转换损失**：两个方向的工具参数都不是增量下发；没有 `signature_delta`；Claude 到 OpenAI 方向丢失 `cache_control` 与 `redacted_thinking`；OpenAI 到 Claude 方向丢失 `temperature` 与 `is_error`。这些与规格「跨协议转换存在固有损失」的假设一致。
- **降级条件**：传递依赖或 Go 版本要求在实施时不可接受，或者需要修改转换器内部行为时，改为按调研笔记 §3.1 的清单移植约 5 到 6 千行代码，并保留 MIT 版权声明。
- **其他方案**：RelayKit（new-api 的转换库，API 设计更好，但它是 AGPL-3.0 并有附加条款，除非用户接受 AGPL，否则不采用）；Bifrost、Higress ai-proxy、Eino、langchaingo 及若干小型库（各有不能采用的原因，见调研笔记 §4.4）。
- **未核实**：加入该依赖后的二进制体积与编译耗时。

  **实施核实（2026-12-05，T019）**：依赖拉取与编译通过，带转换依赖的最小可执行文件约 25.7 MB。有两处与调研笔记的描述不同，以源码为准：
  (1) 响应转换的参数顺序与请求转换**相反**——请求是 `(from=入站, to=上游)`，响应是 `(from=上游, to=入站)`，因为注册表按 `responses[客户端格式][上游格式]` 查找响应转换器，执行器里的调用是 `TranslateStream(ctx, 上游格式, 客户端格式, …)`；传反了不会报错，只会静默输出空。
  (2) 流式转换的输入必须是带 `data: ` 前缀的原始 SSE 数据行（`openai_claude_response.go:139` 直接检查该前缀），不是裸 JSON；输出可直接写给调用方。
  另外单条输入事件可能产出零条输出（转换器会累积状态），所以流式转换的测试必须按整段流断言。

### D-5 上游信号分类表

这是宪章原则 III「三类上游信号分开处理」在实现层面的定义，也是熔断与切换的统一依据。顺序是：先看是否命中配额耗尽规则，再按状态码归类。

| 上游表现 | 记录的尝试结果 | 对上游状态的动作 | 本次调用 |
| --- | --- | --- | --- |
| 连接失败、DNS 失败、TLS 失败、连接超时 | `failure` | 连续失败加 1 | 切换 |
| 响应超时，且尚未向调用方输出任何内容 | `failure` | 连续失败加 1 | 切换 |
| 5xx（含 Anthropic 的 529 过载） | `failure` | 连续失败加 1 | 切换 |
| 返回 200，但在第一个内容事件之前出现错误事件 | 按事件内容归入下面各类 | 同对应类别 | 切换（调用方尚未收到内容） |
| 流已经输出后中断，或流式空闲超时 | `midstream_failure` | 连续失败加 1 | 不切换，以流内错误结束 |
| 429 且命中配额耗尽规则或厂商的配额错误码 | `quota_exhausted` | 下架到上游给出的重置时间 | 切换 |
| 其他 429（瞬时限流） | `rate_limited` | 进入限流退避，不计失败 | 切换 |
| 401、403 | `credential_invalid` | 立即下架，标记需人工处理 | 切换 |
| 404（模型不存在） | `model_not_found` | 立即下架，标记需人工处理 | 切换 |
| 其余 4xx（400、413、422、内容拦截） | `caller_error` | 不变 | 原样返回，不切换 |
| 调用方主动断开 | `cancelled` | 不变 | — |

内置的配额耗尽识别规则，来自第 7 节已核实的厂商事实：

- **MiniMax**：响应体里的业务状态码为 2056（超出套餐资源限制）或 2067（套餐额度已用完）时视为配额耗尽；2062（超出套餐速率限制）视为瞬时限流。业务码可能只出现在文案末尾的括号里：2026-12-23 实测 `api.minimax.cn/v1` 的 429 响应体文案是「已达到 Token Plan 用量上限：请升级 Token Plan 套餐或购买积分补充用量。 (2056)」，没有 `status_code` 字段，识别规则同时匹配 `(2056)`、`(2067)` 文案。
- **智谱**：429 响应体里的错误码为 1316（5 小时上限）、1317（7 天上限）、1310（每周或每月上限）时视为配额耗尽，重置时间取文案里的 `next_flush_time`；该时间的具体格式未核实，解析不出来时按「没有重置时间」处理。
- **阿里云百炼**：响应体包含 `hour allocated quota exceeded`、`week allocated quota exceeded`、`month allocated quota exceeded` 时视为配额耗尽。
- **Anthropic**：429 `rate_limit_error` 是令牌桶的瞬时限流，不是配额窗口，按瞬时限流处理并遵循 `retry-after`；529 `overloaded_error` 按服务端错误处理。
- **OpenAI**：`x-ratelimit-*` 响应头描述的是瞬时限流，退避时间取 `x-ratelimit-reset-requests` 与 `x-ratelimit-reset-tokens` 中较长的一个。

重置时间的来源依次是：上游在配额耗尽响应里给出的 `retry-after`（秒数或 HTTP 日期）或厂商字段，其次是在看板上为该上游配置的自定义规则时长，都没有时按故障下架的冷却规则处理。

### D-6 转发引擎

2026-12-24 复核。原记录称 `ReverseProxy` 无法在提交响应头前检查上游响应，并称流式 200 立即写出响应头。这两处表述不准确，以下按标准库和当前代码修正。

- **复用范围**。HTTP 请求、连接池和超时使用标准库 `net/http`，协议转换使用 D-4 的公开 SDK。
- **候选与限制**。Go 1.26.11 的 [ReverseProxy](https://github.com/golang/go/blob/master/src/net/http/httputil/reverseproxy.go) 在写出状态码之前调用 `ModifyResponse`，可以检查响应或包装正文。但跨成员改投、逐次证据和每条流的协议转换仍要由 TGW 协调。增加一层反向代理不能消除这些逻辑。
- **保留的行为**。[转发代码](../../internal/gateway/forward.go)对流式成功响应暂存前奏，在首个内容事件或缓存达到提交条件时写出。此前的错误按策略判断能否切换，提交后不重放。见[复用复核](research/2026-12-24-reuse.md)。

### D-7 用量提取

- **决定**：非流式响应读取 JSON 里的 `usage`；Anthropic 流式从 `message_start` 取输入用量、从 `message_delta` 取输出用量；OpenAI 流式在发往上游的请求里补上 `stream_options.include_usage`，并把因此多出的那个只含用量的数据段从发给调用方的流里去掉。
- **理由**：用量来自上游的权威数据；补上 `include_usage` 后调用方看到的事件序列不变（contracts/gateway-api.md 第 5 节）。
- **其他方案**：让调用方自己要求用量（很多客户端不要求，用量会是空）。

### D-8 阈值引擎

- **决定**：一次「检查加扣减」放在 SQLite 的同一个写事务里完成，事务以 `BEGIN IMMEDIATE` 开始；调用记录与扣减记录在同一个事务里写入。固定窗口与日历对齐用 `threshold_windows` 表的计数，滑动窗口用 `call_threshold_charges` 表里未退还的行数。
- **理由**：单进程内 SQLite 的写事务是串行的，`BEGIN IMMEDIATE` 避免读后升级写锁时的冲突；把调用记录与扣减放在一起，保证「记录里有这次调用」与「阈值计了这次」一致（宪章原则 IV）。
- **其他方案**：进程内互斥锁加内存计数（重启丢失，违反持久化要求）；Redis（本机程序不应该要求外部服务）。

### D-9 配置热更新与实时推送

- **决定**：配置在内存里保存为一份带版本号的只读快照，写事务提交后整体替换快照；运行中的调用读取的是它开始时的快照。状态变化通过一条 SSE 连接（`/api/stream`）推给看板，看板收到事件后重新拉取数据。
- **理由**：满足「配置变更不重启即生效、进行中的调用不受影响」（规格 FR-048）与「5 秒内可见」（FR-049）；推送只负责通知，数据仍然走普通的查询接口，实现简单。
- **其他方案**：看板定时轮询（延迟与请求量都不好控制）；把变更内容直接推进事件流（要维护两套数据路径）。

### D-10 凭据保护

- **决定**：上游凭据用 AES-256-GCM 加密，附加认证数据绑定记录 id；主密钥是首次启动时生成的 32 字节随机数，保存在数据目录的 `master.key`。对外 Key 的格式是 `sk-tgw-` 加 40 位十六进制随机串，数据库只保存 SHA-256 指纹与掩码。
- **理由**：借鉴调研中做得最完整的 llmgateway（第 8 节）；标准库自带全部原语，不需要新依赖。
- **已知的局限**：主密钥与数据库在同一个目录，能读到数据目录的人就能解密；主密钥丢失后需要重新录入全部上游凭据。本机程序把数据目录视为信任边界，这一点是可接受的。
- **其他方案**：操作系统凭据库（跨平台差异大，实现复杂）；明文存储（违反宪章原则 I）。

### D-11 看板的访问保护

- **决定**：会话令牌（进程启动时生成，经 `GET /api/session` 取得，写操作必须带在 `X-TGW-Session` 头里）+ `Origin` 与 `Sec-Fetch-Site` 校验 + `Host` 校验 + 永不返回 CORS 响应头。细则见 contracts/dashboard-api.md 第 2 节。
- **理由**：本机的其他网页可以通过浏览器向 `localhost` 发请求；令牌依赖同源策略保护；`Host` 校验用于防御 DNS 重绑定；不发 CORS 头使其他网页无法读取响应。这对应领域检查清单的 CHK022 与 CHK023。
- **其他方案**：登录密码（单用户本机程序，增加负担）；只校验 Origin（老浏览器与缺少该头的请求会绕过）。

### D-12 时间

- **决定**：窗口边界、重置时刻、记录时间统一用 UTC 墙钟的毫秒数；所有「等待多久」的计时用单调时钟；时间源做成可注入的接口，测试里可以推进时钟。检测到墙钟回拨时，用「上次记录的时刻与当前时刻取较大者」处理，不提前重置窗口。
- **理由**：调研第 6 节（deep-05 §Q5）；规格 FR-038。

### D-13 监听地址

- **决定**：默认 `127.0.0.1:8787`；设置页可以改成其他地址，保存后提示需要重启；地址不是回环地址时，看板持续显示风险提示。Windows 首次监听非回环地址时系统会弹出防火墙确认，这是系统行为，TGW 在设置页提前说明。
- **理由**：用户确认需要让 WSL 或容器里的 agent 访问（规格 FR-057）。绑定到 WSL 虚拟网卡或容器网卡的地址比绑定 `0.0.0.0` 暴露面小，设置页的提示里写明这一点。
- **未核实**：具体哪个地址在用户的 WSL 或容器环境里可达，需要在实现后实测。

### D-14 测试策略

- **决定**：三层。单元测试与进程内的集成测试用标准库的 `httptest` 起假上游，覆盖切换、冷却、阈值并发；端到端演练在 `tests/drill` 里启动完整的 TGW 与 `tools/fakeupstream`，按 quickstart.md 的场景驱动；转换部分用固定的请求与响应样本做双向对照，并用官方 SDK 解析转换后的流。看板用 Vitest 测关键组件，Playwright 做冒烟。
- **理由**：宪章要求故障切换、上下架、阈值计数必须有可重复的演练证据；转换库升级时需要回归基线。
- **其他方案**：只写单元测试（无法验证真实的流式时序）。
