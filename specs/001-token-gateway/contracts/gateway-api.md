# 接口契约：TGW 对外网关接口

**Date**: 2026-12-05 | **Spec**: [spec.md](../spec.md) | **Plan**: [plan.md](../plan.md)

TGW 对调用方（coding agent）暴露两组协议端点：OpenAI Chat Completions 与 Anthropic Messages。本文定义 TGW 自己约定的部分——鉴权、请求标识、TGW 生成的错误、可重试提示；协议本身的消息结构以官方文档为准，不在此重复。

## 1. 基本约定

- **根地址**：`http://<监听地址>:<端口>`，默认 `http://127.0.0.1:8787`。端口与地址可在看板的设置页修改。
- **协议判定**：按请求路径判定入站协议。`/v1/chat/completions` 是 OpenAI Chat Completions；`/v1/messages` 是 Anthropic Messages。`/v1/models` 两种协议共用，按请求头判定：带 `anthropic-version` 头时返回 Anthropic 格式，否则返回 OpenAI 格式。
- **凭据传递**：
  - OpenAI Chat Completions：`Authorization: Bearer <对外 Key>`。
  - Anthropic Messages：`x-api-key: <对外 Key>`，或 `Authorization: Bearer <对外 Key>`（Claude Code 用 `ANTHROPIC_AUTH_TOKEN` 时发的是后者）。
  - 两者都带时以 `x-api-key` 为准。
- **请求标识**：TGW 为每个请求生成 `request_id`，在响应头 `X-TGW-Request-Id` 中返回；调用方可用它在看板的调用日志里检索。上游响应体里自带的 `request-id`（Anthropic）保持不变。

## 2. 端点

| 方法与路径 | 入站协议 | 说明 |
| --- | --- | --- |
| `POST /v1/chat/completions` | OpenAI | 流式（`stream: true`）与非流式 |
| `POST /v1/messages` | Anthropic | 流式与非流式；查询串原样透传（Claude Code 实际使用 `?beta=true`） |
| `GET /v1/models` | 两者 | 只返回该 Key 可用的 token group 模型名 |
| `POST /v1/messages/count_tokens` | Anthropic | 首版不提供，返回 404（Claude Code 把它当作可选能力） |

`model` 字段填 token group 的模型名。

## 3. 鉴权与访问控制

每个请求依次检查：Key 是否存在（按 SHA-256 指纹查找）→ 状态是否为 `active` → 是否过期 → `model` 是否在该 Key 绑定的 token group 内 → 对外 Key 的阈值是否还有额度。任何一步不通过都不产生上游请求，并记一条调用记录。对应 Spec FR-007、FR-032。

## 4. TGW 生成的错误

由上游可用性引起、以及 TGW 自身校验产生的错误，由 TGW 按入站协议生成，不带上游标识（Spec FR-012）。

### 4.1 响应体格式

OpenAI Chat Completions：

```json
{"error": {"message": "...", "type": "...", "param": null, "code": "..."}}
```

Anthropic Messages：

```json
{"type": "error", "error": {"type": "...", "message": "..."}, "request_id": "..."}
```

### 4.2 错误一览

| 场景 | HTTP | OpenAI `type` / `code` | Anthropic `error.type` | 调用方是否应重试 |
| --- | --- | --- | --- | --- |
| Key 不存在、已停用、已吊销或已过期 | 401 | `invalid_request_error` / `invalid_api_key` | `authentication_error` | 否 |
| 无权访问该模型 | 403 | `invalid_request_error` / `model_not_allowed` | `permission_error` | 否 |
| 模型名不存在 | 404 | `invalid_request_error` / `model_not_found` | `not_found_error` | 否 |
| 请求体无法处理（不是合法 JSON、缺少 `model`） | 400 | `invalid_request_error` / `invalid_request` | `invalid_request_error` | 否 |
| 对外 Key 的阈值达到上限 | 429 | `rate_limit_error` / `threshold_exceeded` | `rate_limit_error` | 是，等到重置时间 |
| 组内没有可承接调用的成员 | 503 | `server_error` / `no_upstream_available` | `overloaded_error` | 是，等到预计恢复时间 |
| 尝试过的成员全部失败 | 502 | `server_error` / `upstream_failed` | `api_error` | 是 |
| 流式输出开始后上游中断 | 已是 200 | 流内错误数据段，见 4.4 | `event: error`，`api_error` | 由调用方决定 |

错误码 `code` 在同一入站协议下保持稳定，`message` 是给人读的中文说明。

### 4.3 可重试提示

所有 429 与 503 响应都带三个响应头，含义一致：

| 响应头 | 取值 | 说明 |
| --- | --- | --- |
| `Retry-After` | 整数秒 | 到可重试时刻的秒数，向上取整，最小 1 |
| `X-TGW-Reset-At` | ISO 8601 的 UTC 时刻 | 可重试时刻 |
| `X-TGW-Reason` | `threshold` 或 `no_upstream` | 达到阈值还是无可用成员 |

组内没有可承接调用的成员时，可重试时刻取各成员里最早的「可能恢复」时刻：限流退避结束、故障冷却结束（之后放行试探）、阈值窗口重置，以及因配额耗尽下架的模型的下一次试探时刻（规格 FR-024）。

阈值拒绝时 `message` 里写明是哪条阈值、上限多少、何时重置，例如「阈值『每天 100 次』已达到上限，将于 12:00 重置」。计量单位为 `tokens` 的阈值（FR-061）同样返回 429 与这三个响应头；它的检查依据是当前窗口已记账的 token 量，已用量达到上限才拒绝，因此最后一次放行的调用可能使已用量略超上限。不可重试的错误（401、403、404、400）带 `x-should-retry: false`，抑制 agent 的自动重试。

### 4.4 流式输出开始后的失败

流已经开始（HTTP 200 的响应头与至少一个事件已经发给调用方）之后上游中断或超时，TGW 不重放、不切换（Spec FR-009），按入站协议结束：

- Anthropic Messages：发送官方的 `event: error`，数据为 `{"type":"error","error":{"type":"api_error","message":"..."}}`，然后关闭流。
- OpenAI Chat Completions：协议没有官方的流内错误规范。TGW 发送一个数据段 `data: {"error":{"message":"...","type":"server_error","code":"upstream_disconnected"}}`，然后关闭流，不发送 `data: [DONE]`。这样遵循 OpenAI 格式的客户端会把它当作错误而不是正常结束。

## 5. 透传规则（入站与上游协议相同）

依据 Claude Code 的网关协议文档（research/deep-07-agent-protocols.md §1.2）：

- 请求头 `anthropic-version`、`anthropic-beta` 原样转发，不对 `anthropic-beta` 的取值做白名单。
- `system` 数组、`cache_control`、工具定义、思考配置等请求体字段原样转发，TGW 不做规范化。
- 上游的流式事件（含 `ping` 心跳）按原顺序逐段转发，直到协议规定的结束事件。
- 上游返回的 `retry-after`、`x-should-retry` 响应头透传给调用方。
- 上游因调用方请求返回的错误（400、413、422、内容拦截等）：状态码与响应体原样返回，只剔除其中可能含凭据或账户信息的响应头；TGW 不改写文案，Claude Code 依赖匹配上游的错误文案做能力降级。
- TGW 不转发调用方的 `Authorization`、`x-api-key`、`Host`，改用上游自己的凭据。
- 思考模式兼容（2026-12-23）：OpenAI Chat Completions 上游要求回传 `reasoning_content` 时，TGW 给发往上游的请求里带 `tool_calls` 而缺少非空 `reasoning_content` 的 assistant 消息补一个空白占位（`" "`，与转换库的兼容行为一致）；调用方已带的 `reasoning_content` 原样保留，不带 `tool_calls` 的消息不动。上游因缺少 `reasoning_content` 返回 400 时，TGW 补占位重试一次同一成员，并把「该上游 + 上游模型需要回传」记在内存里，之后发往它的请求主动补。这不改变其它 400 的透传行为。

为了统计用量，当入站与上游都是 OpenAI 协议且调用方没有要求用量时，TGW 在发往上游的请求里加上 `stream_options.include_usage`，并把因此多出的那个只含用量的数据段从发给调用方的流里去掉，调用方看到的事件序列与不加时相同。上游不支持该选项（返回 400）时，TGW 不再重试，用量记为空。

## 6. 协议转换（入站与上游协议不同）

只在没有同协议成员时发生（Spec FR-004、FR-011）。转换由第三方库完成，选型见 plan.md。需要保证的语义见 Spec FR-011；转换后的响应仍符合入站协议的格式，模型名为 token group 的模型名。调用记录里 `converted` 置 1。转换实现自带的错误（如遇到无法转换的内容）按 5 中「调用方请求错误」的原样返回处理不了时，归为 502 `upstream_failed`。

## 7. 透传与切换的边界

| 失败发生的时机 | TGW 的行为 |
| --- | --- |
| 上游响应头返回之前（连接失败、响应超时） | 记一次失败信号，改投下一个成员，调用方无感知 |
| 上游返回错误状态码（4xx、5xx），尚未向调用方发送任何内容 | 分类后决定：可用性类错误切换成员；调用方请求类错误原样返回 |
| 上游返回 200，但第一个内容事件之前就发来错误事件 | 记失败信号并切换成员（调用方尚未收到任何内容） |
| 第一个内容事件已经发给调用方之后 | 不切换，按 4.4 结束 |

## 会话与选路（v0.3）

三个推理端点均接受本地提示 X-TGW-Session-ID。随后依次取协议原生 session-id / x-session-id、Anthropic metadata.user_id 中的会话部分（含 JSON session_id）、prompt_cache_key、X-TGW-Task-Run。非 Responses 的 user 仅为弱标识，旧策略保留原兼容行为。自定义会话头不外发。未识别时按组策略分配。协议转换不改变同协议直通契约，不透传未经确认支持的厂商扩展。
