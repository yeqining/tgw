# 接口契约：网关的 Responses 入站端点

**Date**: 2026-12-12 | **Spec**: [spec.md](../spec.md)（FR-147、FR-148） | **Plan**: [plan.md](../plan.md) 第 12 节

本文只写 `POST /v1/responses` 自己的约定。它让只讲 OpenAI Responses API 的调用方（v0.2 的目标是 Codex）能经 TGW 调用上游。
以下机制与 v0.1 的两个入站端点**完全相同**，见 `specs/001-token-gateway/contracts/gateway-api.md`，这里不重复：
根地址与请求标识（第 1 节）、凭据传递（第 1 节）、鉴权与访问控制的检查顺序（第 3 节）、TGW 生成的错误一览与可重试提示的响应头（第 4.2、4.3 节）、
透传与切换的边界（第 7 节）。Responses 协议本身的消息结构以 OpenAI 的官方文档为准。

## 1. 端点

| 方法与路径 | 说明 |
| --- | --- |
| `POST /v1/responses` | 流式（`stream: true`）与非流式 |

- 请求体的 `model` 填 token group 的模型名，与另外两个端点相同。
- 查询串不透传（入站与上游协议一定不同，上游地址由 TGW 按上游协议拼出）。
- 其他方法访问这个路径返回 `405`，错误体用 Responses 格式（见第 4 节）。
- `GET /v1/models` 不变。本机 Codex 0.166.0 的全部实测运行里**没有**请求过它（只发探活与 `POST /v1/responses`，research 第 8.5 节），
  所以这个端点对 Codex 不是必需的；别的 Responses 调用方如果请求它，得到的是 OpenAI 格式的模型列表，与 `/v1/chat/completions` 的调用方相同。

## 2. 一定会经过协议转换

v0.2 的上游协议只有 OpenAI Chat Completions 与 Anthropic Messages 两种，没有 Responses 协议的上游。所以这个端点的每一次调用
都由 TGW 做协议转换：请求从 Responses 转成上游协议，响应再转回 Responses。调用记录的 `converted` 恒为 `true`。

「同协议优先」的选路规则对这个端点没有同协议成员可选，所以按成员的权重选。会话粘滞仍然有效：同一个会话标识的后续请求
尽量交给上一次的成员（见第 5 节）。

转换的语义要求沿用 v0.1 的 FR-011：系统提示、多轮消息、工具定义、工具调用与结果、结束原因和用量保持原有语义；
无法保留的内容不会导致调用失败。

### 2.1 响应里的模型名

流式与非流式响应里的 `model` 都是 token group 的模型名，不是上游的真实模型名（与另外两个端点一致）。

### 2.2 转换库的两个行为

这两点是转换库的行为，TGW 不改，调用方应当能正常处理：

- 上游是 Anthropic 协议时，请求里的 `max_tokens` 由转换器补成 `32000`（Responses 请求没有这个字段）。上游模型的上限低于它时，
  由上游拒绝，TGW 按「调用方请求错误」处理（第 4.2 节）。
- 非流式响应会把请求里的 `tools` 定义原样回带；流式的 `response.completed` 事件里也回带。

### 2.3 上游拒绝 `stream_options`

为了从上游事件里提取用量，上游是 OpenAI 协议时 TGW 在转换后的请求里加上 `stream_options.include_usage`（与 v0.1 相同）。
这个字段是 TGW 自己加的，调用方并没有要它，所以上游因为不支持它而拒绝请求（返回 400 且文案含 `stream_options`）时，
TGW **去掉这个字段重发一次**，调用方不会感知。重发的请求体是上一次发出的请求体减去 `stream_options`，其余字段
（包括转换结果）原样保留，不用入站请求体重新构造。

重发后仍被拒绝、或第一次的 400 与 `stream_options` 无关时，不再重发，按 4.2 返回。重发算同一次尝试，不算切换成员；
重发成功的调用用量为空（上游没有报告用量），调用记录的 `outcome` 仍是 `success`。

这与 v0.1 同协议直通的行为**不同**：那边请求体是调用方自己的，上游拒绝时 400 原样返回、不再重试（`gateway-api.md` 第 5 节）。

## 3. 会话标识

会话标识用于会话粘滞（同一个会话尽量交给同一个上游成员）。这个端点的取法与另外两个不同，因为 Responses 请求体没有
`metadata.user_id`，而它的 `user` 字段是另一个含义、不能沿用：

1. 请求头 `session-id`（Codex 每个请求都带）；
2. 没有时取请求体的 `prompt_cache_key`（Codex 也带，与 `session-id` 的值相同）；
3. 都没有时用 X-TGW-Task-Run 兜底，仍没有则按组策略分配。

显式 X-TGW-Session-ID 优先于以上字段。会话标识仅以进程密钥摘要记入调用记录，选路策略和缓存统计见 001。

## 4. TGW 生成的错误

### 4.1 响应体格式

Responses 格式（与 OpenAI Chat Completions 的错误体形状相同）：

```json
{"error": {"message": "...", "type": "...", "param": null, "code": "..."}}
```

`message` 是给人读的中文说明。`type` 与 `code` 的取值、HTTP 状态码、是否可重试，与 v0.1 契约第 4.2 节的表格**逐行相同**
（`invalid_api_key`、`model_not_allowed`、`model_not_found`、`invalid_request`、`threshold_exceeded`、`no_upstream_available`、
`upstream_failed`、`internal_error`、`not_found`、`method_not_allowed`），这里不再复制一张表。

可重试提示的三个响应头（`Retry-After`、`X-TGW-Reset-At`、`X-TGW-Reason`）与不可重试时的 `x-should-retry: false` 也相同。

### 4.2 上游因调用方请求返回的错误

上游拒绝请求（400、413、422 等）时，TGW 保留上游的错误文案、改写成上面的 Responses 错误体，HTTP 状态码固定为 `400`、
`code = invalid_request`——因为上游的错误体是另一种协议的格式，不能原样返回。这与 v0.1 跨协议转换时的做法一致。

### 4.3 流式输出开始后的失败

流已经开始（HTTP 200 的响应头与至少一个事件已经发给调用方）之后上游中断、超时或报告错误，TGW 不重放、不切换，
发送一帧错误事件然后关闭流：

```text
event: error
data: {"type":"error","code":"server_error","message":"...","param":null}

```

**不发送 `response.completed`。** 调用方据「流里没有 `response.completed` 就结束了」判定这次响应不完整。
正常结束时最后一个事件是 `response.completed`，它的 `response.usage` 带用量。

### 4.4 不完整的流

上游的流缺少协议规定的结束事件（Anthropic 的 `message_stop`；OpenAI 的 `[DONE]`，或到最后也没有任何数据段带非空的
`finish_reason`）时，TGW 不会替转换器补一个 `response.completed`——那个事件需要完整的输出与用量，补出来的是假的。
TGW 按 4.3 的方式以错误事件结束，调用记录的结果是 `midstream_failure`。

## 5. 调用记录

| 字段 | 取值 |
| --- | --- |
| `inbound_protocol` | `responses` |
| `converted` | `true` |
| `task_run_id` | 请求头 `X-TGW-Task-Run` 的值；没有则为空 |
| 其余字段 | 与另外两个端点相同：`key_id`、`model_name`、`token_group_id`、`outcome`、`http_status`、`error_code`、`attempts`、用量等 |

调度器按 `task_run_id` 找到一次执行的全部调用记录，额度不足的判定（规格 FR-119）对 Responses 入站的调用同样成立：
`rejected_threshold`（Key 阈值）、`unavailable`（无可用上游）、`failed` 且全部 attempt 是 `rate_limited` 或 `quota_exhausted`
都算额度不足。看板的调用日志里，这类调用的入站协议一栏显示「OpenAI Responses」，并标明经过了协议转换。

## 6. 请求头

**TGW 读的请求头**：`Authorization: Bearer <对外 Key>`、`X-TGW-Task-Run`、`session-id`。

**转发给上游的请求头**：与另外两个端点相同，按**上游**协议决定凭据形式（Anthropic 上游用 `x-api-key`，OpenAI 上游用
`Authorization: Bearer`），转发协议特有的头。Codex 特有的请求头里，`x-codex-*`、`thread-id`、`session-id`、`originator`
都不转发（不在转发名单里）；`x-client-request-id` 按既有的 `x-client-` 前缀规则**会**转发，与另外两个端点的行为一致。
调用方的 `Authorization` 绝不转发。

## 7. 调用方的最简配置（以 Codex 0.166.0 为例，已实测）

```toml
model_provider = "tgw"
model = "<token group 的模型名>"

[model_providers.tgw]
name = "TGW"
base_url = "http://127.0.0.1:8787/v1"     # Codex 自己在后面接 /responses
env_key = "TGW_AGENT_KEY"                 # 对外 Key 所在的环境变量名
wire_api = "responses"
requires_openai_auth = false
```

TGW 启动 Codex 时会替使用者填好这些（plan.md 第 8 节的翻译表），使用者不需要手写。这段是给排查问题时对照用的。
