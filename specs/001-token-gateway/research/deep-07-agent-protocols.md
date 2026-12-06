# deep-07 Coding Agent 入站协议调研：TGW 应兼容哪些 API 协议及优先级

> 日期：2026-12-05 ｜ 只读调研 ｜ 服务于 spec 001-token-gateway
> 范围：(1) 主流 coding agent 使用哪种 API 协议、如何指向自定义网关；(2) OpenAI Chat Completions / OpenAI Responses / Anthropic Messages 三协议在网关侧互转的难点与已知损失；(3) 流式中途错误的表达方式与各 agent 的处理；(4) 首版协议优先级建议。
> 厂商订阅额度与限流信号见同目录 `sweep-09-vendor-quota.md`，本文不重复，只在第 2 节补 sweep-09 未覆盖的「协议层入口」事实。

## 0. 方法与可信度约定

- 来源优先级：官方文档 > 官方仓库 README / 配置样例 > 源码。每条给 URL 与原文引用；源码给「相对路径：行号」+ 关键片段。
- 标注：**verified**（已打开官方页面或读到源码）；**ref-impl**（仅参考实现源码佐证，未经官方文档核实）；**unverified**（打不开或未找到，不凭印象补全）。
- 本地参考实现（只用 Read / Grep 读取，未执行任何代码）：
  - `d:/code/TGW/.research-scratch/repos/claude-code-router`（musistudio/claude-code-router，v3.1.6，TypeScript monorepo；下文简称 **CCR**）
  - `d:/code/TGW/.research-scratch/repos/aiclient2api`（justlovemaki/AIClient-2-API，v3.7.5；**实为 Node.js ESM，不是 Go**，仅 `tls-sidecar/main.go` 是 Go；下文简称 **A2A**）
- 两个参考实现的架构事实：
  - CCR 的协议枚举：`packages/core/src/contracts/app.ts:146-151` `GatewayProviderProtocol = "openai_responses" | "openai_chat_completions" | "anthropic_messages" | "gemini_generate_content" | "gemini_interactions"`。入站路径→协议判定在 `packages/core/src/routing/protocol-endpoints.ts:3-21`（Gemini 用正则 `/\/v1(?:beta)?\/models\/[^/]+:(?:generatecontent|streamgeneratecontent)$/i`，Interactions 用 `/\/v1(?:beta)?\/interactions/`）。转换委托 `@the-next-ai/ai-gateway` ^1.0.21（`packages/core/package.json:19`）并在 `build/patches/*.patch` 打补丁。
  - A2A 同时暴露 `/v1/chat/completions`、`/v1/responses`、`/v1/models`、`/v1beta/models/{model}:generateContent`、`/v1/messages`（`src/services/api-server.js:338-341`），鉴权 `Authorization: Bearer` / `x-goog-api-key` / `?key=`（`:34-35`）；转换器为策略模式（`src/converters/register-converters.js:19-26`：OPENAI / OPENAI_RESPONSES / CLAUDE / GEMINI / CODEX / GROK）。README 自述「支持 OpenAI、Claude、Gemini 三大协议的智能互转，让 Cherry-Studio、NextChat、Cline 等工具能够…使用」（`README-ZH.md:218, 281`）。
- 工具故障备注：`raw.githubusercontent.com`、`github.com/*/blob/*`、`docs.windsurf.com` 经 webReader 与 WebFetch 均不可达（MCP -500「Network error」/「Unable to verify if domain … is safe」）；`developers.openai.com`、`opencode.ai` 的 `.md` URL 报 MCP -500，须用不带 `.md` 的 URL；`cursor.com/docs/llms.txt` 返回的是另一站点（docs.grok.com「Grok Build」）的内容，Cursor 相关结论可信度因此降级。Gemini CLI 源码级 base URL 变量因此未能核实。

---

## 1. Agent 与入站协议对照表

四种入站协议的端点形态：

| 协议 | 端点 | 说明 |
| --- | --- | --- |
| OpenAI Chat Completions | `POST /v1/chat/completions`、`GET /v1/models` | 事实标准；国内厂商「OpenAI 兼容」均指它 |
| OpenAI Responses | `POST /v1/responses` | OpenAI 新协议；OpenAI 官方页面自己写「Starting a new project? We recommend trying Responses」 |
| Anthropic Messages | `POST /v1/messages`（Claude Code 实际为 `/v1/messages?beta=true`）、可选 `POST /v1/messages/count_tokens` | Claude Code 唯一协议 |
| Gemini generateContent | `POST /v1beta/models/{model}:generateContent` / `:streamGenerateContent` | Gemini CLI / `@google/genai` SDK |

### 1.1 对照表

| Agent | 入站协议 | 指向网关的方式（配置项原名） | 可信度 | 来源 |
| --- | --- | --- | --- | --- |
| **Claude Code** | **仅 Anthropic Messages** | 环境变量 `ANTHROPIC_BASE_URL`；鉴权 `ANTHROPIC_AUTH_TOKEN`（发 `Authorization: Bearer`）或 `ANTHROPIC_API_KEY`（发 `x-api-key`）或 `apiKeyHelper`；可写在 `~/.claude/settings.json` 的 `env` 块；`/status` 显示 `Anthropic base URL`。模型环境变量 `ANTHROPIC_MODEL`、`ANTHROPIC_DEFAULT_{FABLE,OPUS,SONNET,HAIKU}_MODEL`、`ANTHROPIC_SMALL_FAST_MODEL`（CCR `packages/core/src/agents/claude-code/environment.ts:3-10`） | verified | 见 1.2 |
| **OpenAI Codex CLI** | **仅 OpenAI Responses** | `~/.codex/config.toml`：顶层 `model_provider = "<id>"`（默认 `openai`）+ `[model_providers.<id>]` 的 `name`、`base_url`、`env_key` / `experimental_bearer_token`、`http_headers`、`env_http_headers`、`query_params`、`wire_api`、`request_max_retries`、`stream_idle_timeout_ms`、`stream_max_retries`、`supports_websockets`、`auth.{command,…}`；另有 `openai_base_url` | verified | 见 1.2 |
| **OpenCode** | Chat Completions（`package: "@opencode/ai/providers/openai-compatible"`）/ Responses（`openai-compatible/responses`、`openai/responses`）/ Anthropic（`anthropic`、`anthropic-compatible`）/ Gemini（`google`）/ 其它（`google-vertex`、`azure/*`、`amazon-bedrock/*`、`openrouter`、`xai`） | `opencode.jsonc`（`$schema: "https://opencode.ai/config.json"`）：`providers.<id>.{name, env[], package, settings.baseURL, models.{}}`（V2 写法）。旧式写法 `provider.<id>.npm = "@ai-sdk/openai-compatible"` + `options.{apiKey, baseURL}` 仍被 CCR / A2A 使用 | verified（官方为 V2 写法）；旧式写法 ref-impl | 见 1.2 |
| **Cline** | OpenAI Chat Completions（「OpenAI Compatible」） | 设置：`API Provider: "OpenAI Compatible"`、`Base URL`、`API Key`、`Model`。另有「Anthropic / Claude Code」provider 页（未读）；是否支持 Responses：unverified | 部分 verified | https://docs.cline.bot/provider-config/openai-compatible |
| **Roo Code** | Chat Completions（「OpenAI Compatible」）/ Anthropic（「Anthropic」provider） | OpenAI Compatible：`Base URL` + `API Key`（字段原名在图片中，unverified）；Anthropic：`API Provider: "Anthropic"`、`Anthropic API Key`、勾选 `Use custom base URL`。仅支持 native tool calling（「This is the only supported tool protocol -- there is no XML-based fallback」）。Responses：unverified | 部分 verified | https://docs.roocode.com/providers/openai-compatible ； https://docs.roocode.com/providers/anthropic |
| **Cursor** | unverified | 官方「Bring your own API key」页：`Cursor Settings > Models`，提供方 OpenAI / Anthropic / Google / Azure OpenAI / AWS Bedrock；「Custom API keys only work with chat models.」；「Your API key … is sent to our backend with every request because all requests are routed through Cursor's servers for final prompt building.」**页面未记载 Base URL 覆盖项**（历史上的「Override OpenAI Base URL」未能在当前官方页核实）；且请求经 Cursor 服务器中转， localhost 网关是否可达存疑 | unverified（低可信） | https://cursor.com/docs/settings/api-keys |
| **Windsurf** | unverified | 官方文档站不可达（见第 0 节） | unverified | — |
| **Gemini CLI** | Gemini generateContent（`@google/genai`） | `~/.gemini/settings.json` / `.gemini/settings.json`：`security.auth.selectedType`（`oauth-personal` / `gemini-api-key` / `vertex-ai` 等）、`security.auth.useExternal`、`model.name`；环境变量 `GEMINI_API_KEY`、`GEMINI_MODEL`、`GOOGLE_API_KEY`、`GOOGLE_CLOUD_PROJECT`、`GOOGLE_CLOUD_LOCATION`、`GOOGLE_APPLICATION_CREDENTIALS`、`CODE_ASSIST_ENDPOINT`（「Specifies the endpoint for the code assist server. This is useful for development and testing.」）。**面向 Gemini API Key 的自定义 base URL 变量在两页官方文档中均无记载** | 配置 verified；自定义 base URL unverified | https://google-gemini.github.io/gemini-cli/docs/get-started/configuration.html ； …/authentication.html |
| **Qwen Code** | `openai`（默认 Chat Completions，可按模型设 `wireApi: "responses"`）/ `anthropic` / `gemini` / `vertex-ai` | `~/.qwen/settings.json`：`modelProviders.<providerId>[]`，每项 `id`、`wireApi`（`"chat-completions"` 或 `"responses"`，省略继承 provider 协议）、`envKey`、`baseUrl`、`generationConfig`；`security.auth.selectedType`；自定义 provider id 用顶层 `providerProtocol` 映射。环境变量 `OPENAI_API_KEY` / `OPENAI_BASE_URL` / `OPENAI_MODEL`（别名 `QWEN_MODEL`）、`ANTHROPIC_API_KEY` / `ANTHROPIC_BASE_URL` / `ANTHROPIC_MODEL`、`GEMINI_API_KEY` / `GEMINI_MODEL`；CLI `--auth-type`、`--model`、`--openai-api-key`、`--openai-base-url`（仅这两个凭证 flag，无 `--anthropic-*` / `--gemini-*`） | verified | 见 1.2 |
| **aider** | Chat Completions（经 litellm）/ Anthropic（原生模型名） | OpenAI 兼容：`export OPENAI_API_BASE=<endpoint>`、`export OPENAI_API_KEY=<key>`、`aider --model openai/<model-name>`（「Prefix the model name with openai/」）；Anthropic：`ANTHROPIC_API_KEY` 或 `--anthropic-api-key`，`aider --model <model-name>`；模型级设置 `.aider.model.settings.yml` 的 `extra_params`（thinking：`{type: enabled, budget_tokens: 32000}`；`cache_control: true`） | verified | https://aider.chat/docs/llms/openai-compat.html ； https://aider.chat/docs/llms/anthropic.html ； https://aider.chat/docs/config/adv-model-settings.html |
| **Goose** | Chat Completions（OpenAI provider）/ Anthropic / Ollama | OpenAI：`OPENAI_API_KEY`（必填）、`OPENAI_HOST`（「Custom endpoint URL (defaults to api.openai.com)」）、`OPENAI_CUSTOM_HEADERS`；Anthropic：`ANTHROPIC_API_KEY`、`ANTHROPIC_HOST`（可选）；Gemini：`GOOGLE_API_KEY`（无 host 覆盖项）；自定义 provider 类型 `OpenAI Compatible` / `Anthropic Compatible` / `Ollama Compatible`，字段 Display Name、API URL、API Key、Available Models、Streaming Support。「Custom providers must use OpenAI, Anthropic, or Ollama compatible API formats.」reasoning 从 `reasoning_content` 字段捕获 | verified | https://block.github.io/goose/docs/getting-started/providers/ |
| Kilo Code | Chat Completions | CCR 写 `opencode.jsonc` / `opencode.json`：`$schema: "https://app.kilo.ai/config.json"`、`provider.<id>.npm = "@ai-sdk/openai-compatible"`、`options.baseURL = <gateway>/v1`（`packages/core/src/agents/kilo/profile-config.ts:34-35, 99-115`） | ref-impl | CCR 源码 |
| Kimi CLI | Chat Completions | CCR 读 `~/.kimi-code/config.toml`（`packages/core/src/agents/local-providers/kimi.ts:644-665`）与环境变量 `KIMI_API_KEY`、`KIMI_BASE_URL`、`KIMI_CODE_BASE_URL`（`:281-290`）；默认 base URL `https://api.kimi.com/coding/v1`（`:29`）；协议 `openai_chat_completions`（`:303`） | ref-impl | CCR 源码 |
| Grok CLI | OpenAI Responses | CCR `packages/core/src/agents/local-providers/grok.ts:224, 241` `protocol: "openai_responses"`；配置文件 `<grok storage root>/config.toml`（`:776-779`，env `GROK_CONFIG_FILE`） | ref-impl | CCR 源码 |
| Pi | OpenAI Responses | CCR 写 `models.json`：`api: "openai-responses"`、`authHeader: true`、`baseUrl: <gateway>/v1`（`packages/core/src/agents/pi/profile-config.ts:96-110`） | ref-impl | CCR 源码 |
| ZCode | Anthropic Messages | CCR 写 `kind: "anthropic"`、`apiFormat: "anthropic-messages"`、`paths.anthropic: "/v1/messages"`（`packages/core/src/agents/zcode/profile-config.ts:119-133, 184-198`） | ref-impl | CCR 源码 |

CCR README 列出的可一键接入 agent：「Claude Code, Claude Design, Codex, Grok CLI, Kimi CLI, Kilo Code, OpenCode, Pi, ZCode, WorkBuddy, and compatible API clients」（`README.md:7, 30, 178`）；**不含 Gemini CLI**，`packages/core/src/agents` 下也没有 Gemini CLI 的 base URL 相关代码。

### 1.2 关键官方原文

**Claude Code**（三页）

- https://code.claude.com/docs/en/llm-gateway-protocol.md
  - API formats 表：「`Anthropic Messages | ANTHROPIC_BASE_URL | /v1/messages, /v1/messages/count_tokens (optional) | anthropic-beta 和 anthropic-version 请求头须原样转发`」；「Token-counting endpoints are the only optional ones」；「Inference requests post to `/v1/messages?beta=true`」。
  - 事件序列：「Claude Code expects each response's full event sequence, in order, through the final `message_delta` and `message_stop` events. If the body ends cleanly after a content block has started but before that final `message_delta`, Claude Code treats the response as a dropped connection.」
  - 心跳：「Claude Code aborts a streaming response once no bytes reach it for longer than its streaming idle timeout. During a long thinking pause, the upstream's SSE `ping` events can be the only bytes on the stream, so a gateway that strips or buffers them can trip that timeout」。
  - 能力集：「When the client speaks the Anthropic Messages format, Claude Code sends the full set」（adaptive thinking、`context_management`、`output_config`、`role:"system"` 消息、`cache_control`、beta 工具字段），依赖上游 400 错误原文做能力降级重试：「Also forward error response bodies unmodified, so Claude Code's capability-rejection recovery can match the upstream's error wording.」；「A gateway that wraps upstream errors in its own envelope breaks the recovery path…unless the envelope's message carries a stable `capability_rejected:` token」。
  - system 与缓存：system 数组须原样透传（「don't convert `system` to a single string」）；`cache_control` 丢失的后果是「No error: the conversation bills as uncached input on every turn」。
  - 请求头：`anthropic-version`、`anthropic-beta`（「Forward the header verbatim; don't allowlist individual values」）、`x-claude-code-*`、`ANTHROPIC_CUSTOM_HEADERS`；响应头：`retry-after`、`x-should-retry`、`anthropic-ratelimit-unified-*`。
  - 模型发现（可选）：`GET /v1/models?limit=1000`（`CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY=1`，仅保留 `id` 含 `claude` / `anthropic` 的条目）。
- https://code.claude.com/docs/en/llm-gateway-connect.md：`ANTHROPIC_AUTH_TOKEN` / `ANTHROPIC_API_KEY` / `apiKeyHelper`；「If you weren't told which kind, use `ANTHROPIC_AUTH_TOKEN`」。
- https://code.claude.com/docs/en/llm-gateway.md：「`ANTHROPIC_BASE_URL` is the variable that points Claude Code at the gateway.」；`allowedProviders: ["customEndpoint"]`。
- CCR 侧写法：`packages/core/src/profiles/service.ts:86-104` `claudeCodeGatewayEnvKeys = ["ANTHROPIC_BASE_URL","ANTHROPIC_API_BASE_URL","CLAUDE_AGENT_API_BASE_URL"]`，`claudeCodeRemovedAuthEnvKeys = ["ANTHROPIC_AUTH_TOKEN","ANTHROPIC_API_KEY"]`；`:508-510` 写入三个 base URL env；`:1363-1366` apiKeyHelper 模式写 `settings.json`。

**OpenAI Codex CLI**（https://developers.openai.com/codex/config-reference）

- `wire_api`：「Protocol used by the provider. `responses` is the only supported value, and it is the default when omitted.」→ **Codex 不能走 Chat Completions 入站**。
- `stream_max_retries`：「Retry count for SSE streaming interruptions (default: 5)」；`stream_idle_timeout_ms` 默认 `300000`；`request_max_retries` 默认 `4`。
- `model_reasoning_effort`（`minimal|low|medium|high|xhigh`，「Responses API only」）、`model_reasoning_summary`、`features.enable_request_compression`（zstd）。
- CCR 生成样例（`packages/core/src/profiles/service.ts:1225-1236`）：`model_provider` + `[model_providers.<id>]` 的 `name` / `base_url` / `experimental_bearer_token` / `wire_api = "responses"` / 可选 `http_headers`；Codex 订阅上游默认 `https://chatgpt.com/backend-api/codex`，请求体移除 `max_output_tokens`（`packages/core/src/agents/local-providers/codex.ts:24, 254, 603-610`）。

**OpenCode**（https://opencode.ai/docs/providers/）

- 自定义 provider 示例：`{"providers":{"acme":{"name":"Acme","env":["ACME_API_KEY"],"package":"@opencode/ai/providers/openai-compatible","settings":{"baseURL":"https://llm.acme.example/v1"},"models":{"qwen3-coder":{"name":"Qwen 3 Coder"}}}}}`
- 「Override `settings.baseURL` to send a catalog provider through a proxy or compatible endpoint」；「The `package` field selects the runtime that communicates with a provider. Use the compatible runtime for APIs that implement the OpenAI request format」。
- 超时：「HTTP requests wait up to five minutes for response headers … and up to fifteen minutes between streamed response chunks」（`settings.headerTimeout` / `settings.chunkTimeout`），「OpenCode retries a timed-out request up to three times before giving up」。
- 其它：`settings.encoding`（zstd / gzip / none）、`settings.transport: "websocket"|"http"`。

**Qwen Code**（https://qwenlm.github.io/qwen-code-docs/en/users/configuration/auth 、 …/model-providers 、 …/settings）

- Supported protocols 表：「OpenAI-compatible | `openai` | `OPENAI_API_KEY`, `OPENAI_BASE_URL`, `OPENAI_MODEL` (alias: `QWEN_MODEL`)」「Anthropic | `anthropic` | `ANTHROPIC_API_KEY`, `ANTHROPIC_BASE_URL`, `ANTHROPIC_MODEL`」「Google GenAI | `gemini` | `GEMINI_API_KEY`, `GEMINI_MODEL`」「Vertex AI | `vertex-ai`」。
- `wireApi`：「OpenAI-compatible request format: `chat-completions` or `responses`. Omit to inherit the provider protocol.」；「`openai` — OpenAI-compatible APIs. Defaults to Chat Completions; set a model's `wireApi` to `responses` for the Responses API.」
- Transports：`openai` = 官方 OpenAI Node.js SDK；`openai-responses` = 「Direct HTTP/SSE calls to `/v1/responses` (no SDK)」；`anthropic` = `@anthropic-ai/sdk`；`gemini` = `@google/genai`。
- base URL 约定：「When pointing an entry at a hosted OpenAI-compatible gateway, set `baseUrl` to the API's `/v1` root … rather than the full `/v1/chat/completions` path — the SDK appends the request path itself.」；Anthropic 示例 `baseUrl: "https://api.anthropic.com/v1"`；Gemini 示例 `baseUrl: "https://generativelanguage.googleapis.com"`。
- 无自动回退：「No endpoint detection or automatic fallback occurs when an API request fails.」
- `extra_body`：「supported for OpenAI-compatible providers (`openai`, `qwen-oauth`) and the OpenAI Responses API (`openai-responses`). It is ignored for Anthropic and Gemini providers」。
- `splitToolMedia`（默认 true）：「splits tool-returned media … into a follow-up user message … so strict OpenAI-compatible servers like doubao / new-api / LM Studio can see it」——说明"工具结果里带图片"在 OpenAI 兼容服务间并不一致。
- 会话头：「OpenCode Go, for example, rejects requests without `x-opencode-session`」（`customHeaders` 的 `${session_id}` 占位需 `outboundCorrelation.allowDynamicHeaderValues`）。

---

## 2. 厂商兼容入口表（只补 sweep-09 未覆盖的协议层事实）

sweep-09 已核实（不重复）：MiniMax「支持 OpenAI 兼容与 Anthropic 兼容协议；地区不一致返回 401」；阿里云 Coding Plan「Base URL 国内站 `https://coding.dashscope.aliyuncs.com/v1`（OpenAI）/ `https://coding.dashscope.aliyuncs.com/apps/anthropic`（Anthropic），国际站 `https://coding-intl.dashscope.aliyuncs.com/...`；仅支持 Chat Completions + Anthropic Messages；不支持 OpenAI Responses API」；DeepSeek「`https://api.deepseek.com`（OpenAI）、`https://api.deepseek.com/anthropic`（Anthropic）」；智谱「业务错误码放在 HTTP 429 body 中…SSE 中途错误通过 `finish_reason` 返回」；Claude Code「最多 10 次指数退避；`x-should-retry: false` 时不重试」。智谱 Coding Plan 的 base URL 在 sweep-09 中未记录，本次也未核实（unverified）。

本次新增（均为 Qwen Code 官方文档或参考实现，非厂商一手页，已标注）：

| 厂商 / 入口 | OpenAI Chat Completions | Anthropic Messages | OpenAI Responses | Gemini | 来源与可信度 |
| --- | --- | --- | --- | --- | --- |
| 阿里云 Coding Plan（同一把 Key 可调用的模型） | `https://coding.dashscope.aliyuncs.com/v1`（国内）、`https://coding-intl.dashscope.aliyuncs.com/v1`（国际）；模型含 `qwen3.5-plus`、`qwen3.6-plus`、`qwen3.7-plus`、`qwen3-coder-plus`、`qwen3-coder-next`、`qwen3-max-2026-01-23`、**`glm-5`、`glm-4.7`、`kimi-k2.5`、`MiniMax-M2.5`** | `/apps/anthropic`（sweep-09） | 不支持（sweep-09） | — | Qwen Code model-providers 页「Alibaba Cloud Coding Plan」；对国内用户意味着**一把 Coding Plan Key 经 Chat Completions 即可覆盖 Qwen / GLM / Kimi / MiniMax 四家模型** |
| DeepSeek Anthropic 入口 | `https://api.deepseek.com`（或 `/v1`） | `https://api.deepseek.com/anthropic`，接受 `output_config: { effort }` + `effort-2025-11-24` beta header（「Same `output_config: { effort }` + beta header」；`'medium'`/`'xhigh'` 被映射为 `'high'`） | — | — | Qwen Code model-providers 页「Per-provider behavior」表；说明 DeepSeek 的 Anthropic 兼容端点能接 Claude Code 发出的 `output_config` + beta 头形态 |
| DeepSeek OpenAI 入口 thinking | 「On a `api.deepseek.com` baseURL, the OpenAI pipeline emits the explicit `thinking: { type: 'disabled' }` field that DeepSeek V4+ requires — the server-side default is `'enabled'`」 | — | — | — | 同上；转换时 DeepSeek 默认开思考，响应会带 `reasoning_content` |
| Z.ai / bigmodel.cn（GLM） | 「GLM-5.2+ on a Z.ai host takes the full ladder [`reasoning_effort` 含 `max`]」；「A `glm-*` model reached on any other host, keep the generic `xhigh` ceiling」 | Coding Plan 见 sweep-09 | — | — | 同上（secondary） |
| QwenCloud MaaS 按量 | `https://dashscope.aliyuncs.com/compatible-mode/v1`、`https://dashscope-intl.aliyuncs.com/compatible-mode/v1`；Qwen Code 自己拥有头 `X-DashScope-Source-Config` | — | — | — | 同上 |
| Kimi Code | `https://api.kimi.com/coding/v1` | — | — | — | CCR `packages/core/src/agents/local-providers/kimi.ts:29`（ref-impl） |
| OpenRouter | `https://openrouter.ai/api/v1`；reasoning 用嵌套 `reasoning: { effort }` / `{ enabled: false }` | — | — | — | Qwen Code model-providers 页（secondary） |
| Requesty | `https://router.requesty.ai/v1` | — | — | — | 同上 |
| Google Interactions API | — | — | — | 新协议，SSE 错误事件 `{"event_type":"error","error":{"code","message"}}` | https://ai.google.dev/gemini-api/docs/api-errors ；CCR 枚举含 `gemini_interactions` |

**协议层结论**：国内订阅型上游目前是「Chat Completions + Anthropic Messages」双入口、无 Responses；OpenAI 官方新一代模型在 Chat Completions 上对 function tools 有限制（Qwen Code 文档：「GPT-5.6 and GPT-6 families with tools: use the Responses wire. On Chat Completions these models refuse function tools unless `reasoning_effort` is `none`」——未在 OpenAI 官方核实）。

---

## 3. 三协议互转的难点与已知损失

### 3.1 system 提示位置

| 协议 | 形态 | 备注 |
| --- | --- | --- |
| Anthropic Messages | 顶层 `system`（字符串或 content block 数组，block 可带 `cache_control`） | Claude Code 发数组形式；网关文档要求原样透传 |
| Chat Completions | `messages[].role = "system"` 或 `"developer"` | 官方示例用 `role: "developer"` |
| Responses | 顶层 `instructions`，或 `input[]` 中 `role: "developer"` 消息 | |

参考实现：A2A `src/converters/strategies/ClaudeConverter.js:140-142, 338-346` 把 Anthropic `system` 合并后 `messages.unshift({role:'system'})`；`OpenAIConverter.js:169, 322-324` 反向写入 `claudeRequest.system`；`OpenAIResponsesConverter.js:147-155` `instructions`→system、`:186` `developer`→system；`utils.js:194-220` `extractAndProcessSystemMessages` 把所有 `role === 'system' || 'developer'` 用 `\n` 合并成一段。
**损失**：Anthropic system 数组的多段结构与 `cache_control` 断点在合并为单个字符串时丢失（OpenAI 侧无对应概念，只有自动前缀缓存 + `prompt_cache_key` / `prompt_cache_retention: "24h"`，见 OpenAI Chat Completions 对象页）。

### 3.2 多轮 tool 调用消息结构

| 协议 | 调用 | 结果 |
| --- | --- | --- |
| Anthropic | assistant `content[]` 中 `{type:"tool_use", id, name, input}`（可并行多个） | 下一条 user 消息 `content[]` 中 `{type:"tool_result", tool_use_id, content, is_error}`，必须紧跟（官方：缺失即 400 `invalid_request_error`「`tool_use` ids were found without `tool_result` blocks immediately after」） |
| Chat Completions | assistant `tool_calls[]: {id, type:"function", function:{name, arguments}}` | 每个结果一条 `{role:"tool", tool_call_id, content}` |
| Responses | item `{type:"function_call", call_id, name, arguments}` | item `{type:"function_call_output", call_id, output}` |

参考实现：`OpenAIConverter.js:177-198`（`role: tool`→`tool_result`，`tool_calls`→`tool_use`）；`OpenAIResponsesConverter.js:192-212`（`function_call`↔`tool_calls`、`function_call_output`→`role: tool`）、`:231-233` 非 function 内置工具直接过滤。
**已知损失**：
- `ClaudeConverter.js:200` `const toolUsePart = msg.content.find(b => b.type === "tool_use")`——**每条 assistant 消息只取第一个 tool_use，并行工具调用被丢弃**。
- `ClaudeConverter.js:246-269` 删除没有结果的 tool_calls（避免上游 400），`is_error` 标志与 tool_result 内的多段内容无对应。
- `arguments` 是 JSON 字符串，截断时需容错解析（`utils.js:124-143` `safeParseJSON` 处理尾部 `\`、`\u` 截断）。
- `common.js:1358-1385` 有工具调用时把 `stop` 修正为 `tool_calls`（上游漏报时的兜底）。

### 3.3 reasoning / thinking 的保留与回传

| 协议 | 请求侧 | 响应侧 | 回传要求 |
| --- | --- | --- | --- |
| Anthropic | `thinking: {type:"enabled", budget_tokens}` 或 `{type:"adaptive", display:...}` | content block `{type:"thinking", thinking, signature}`；流式 `thinking_delta` + `signature_delta`（官方：「a special `signature_delta` event is sent just before the `content_block_stop` event. This signature is used to verify the integrity of the thinking block.」） | 下一轮须原样带回 thinking 块（含 signature）；`display: "omitted"` 时仅空 `thinking_delta` + 单个 `signature_delta` |
| Chat Completions | `reasoning_effort`（官方：`none, minimal, low, medium, high, xhigh`） | OpenAI 官方**不返回思考文本**，只有 `usage.completion_tokens_details.reasoning_tokens`；国内厂商（DeepSeek / Kimi / GLM 等）用非标准 `delta.reasoning_content`（Goose 文档亦从 `reasoning_content` 捕获） | 非标准字段，是否要求回传因厂商而异 |
| Responses | `reasoning: {effort, summary}` + `include: ["reasoning.encrypted_content"]` | item `{type:"reasoning", summary[], encrypted_content}`；流式 `response.reasoning_summary_text.delta` / `response.reasoning_text.delta` | Qwen Code 文档：「endpoints without `encrypted_content` cannot replay the opaque reasoning state」 |

参考实现中的处理与损失：
- A2A `ClaudeConverter.js:146-151` 注释：上游在 thinking 模式下「强制要求带 tool_calls 的 assistant 消息携带 reasoning_content，缺失即 400」——即 OpenAI 兼容上游也可能要求回传 reasoning；`:184-196` thinking→`reasoning_content`。
- `OpenAIConverter.js:426-466` 响应侧 `reasoning_content`→thinking 块但**无 signature**；请求侧未把 `reasoning_content` 还原为 thinking（`:348-377` 仅经 `extra_body.anthropic.thinking` 开启 thinking）。
- `OpenAIResponsesConverter.js:586-606` `reasoning.effort`→`budget_tokens` 固定表（minimal 1024 / low 2048 / medium 8192 / high 20000 / xhigh、max 32000）；`:679-693, 757-766` reasoning item 仅取 `summary[].text`，**`encrypted_content` 未处理、无 signature**。
- `utils.js:60-83` `MIN_VALID_THOUGHT_SIGNATURE_LENGTH = 50`（注释：Vertex Claude 对短签名判「Invalid signature」，缺字段报「thinking.signature: Field required」）；`utils.js:451-473` `determineReasoningEffortFromBudget`（low≤50、medium≤200、high>200，量级与上面的固定表互相矛盾，说明 budget↔effort 没有可靠映射）；`utils.js:480-524` 解析 `<thinking>…</thinking>` 文本。
- **对 TGW 的含义**：以非 Anthropic 协议接入、以 Anthropic 为上游时，网关必须自己缓存 thinking+signature 并在下一轮按 tool_use / 消息 id 回填，否则上游拒收或思考链断裂；A2A 未做此缓存。

### 3.4 流式事件映射

| 语义 | Anthropic Messages | OpenAI Chat Completions | OpenAI Responses | Gemini |
| --- | --- | --- | --- | --- |
| 开始 | `message_start`（含 `usage.input_tokens`） | 首个 chunk（`role: "assistant"`） | `response.created` → `response.in_progress` → `response.output_item.added` → `response.content_part.added` | 首 chunk（`modelVersion`、`usageMetadata`） |
| 文本增量 | `content_block_delta` / `text_delta` | `choices[0].delta.content` | `response.output_text.delta` | `candidates[0].content.parts[].text` |
| thinking | `thinking_delta` + `signature_delta` | `delta.reasoning_content`（非标准） | `response.reasoning_summary_text.delta` / `response.reasoning_text.delta` | `part.thought` / `thoughtSignature` |
| 工具调用 | `content_block_start`（`tool_use` 的 id/name）+ `input_json_delta.partial_json` | `delta.tool_calls[].{index,id,function.name,function.arguments}` | `response.output_item.added`（`function_call`）+ `response.function_call_arguments.delta` | `parts[].functionCall` |
| 拒答 | 无专用事件，`stop_reason: "refusal"` | `delta.refusal` | `response.refusal.delta` / `.done` | `finishReason: SAFETY` / `blockReason` |
| 终止 | `message_delta`（`stop_reason` + **累计** usage）→ `message_stop` | `finish_reason` chunk + `data: [DONE]` | `response.completed` / `response.incomplete` / `response.failed` | 末 chunk `finishReason` |
| 心跳 | `ping` | 无标准 | 无标准事件（有 `response.queued`） | 无 |
| 错误 | `event: error` | `data: {"error":…}`（非官方，见第 4 节） | `error` / `response.failed` | `data: {"error":…}`（ref-impl） |

来源：Anthropic https://platform.claude.com/docs/en/api/messages-streaming.md（「The token counts shown in the `usage` field of the `message_delta` event are *cumulative*.」「Event streams might also include any number of `ping` events.」「new event types may be added, and your code should handle unknown event types gracefully.」）；OpenAI https://platform.openai.com/docs/api-reference/responses-streaming（事件全集含 `response.custom_tool_call_input.delta/done`、`response.output_text.annotation.added`、MCP / code_interpreter / image_generation 事件）。参考实现映射：`OpenAIResponsesConverter.js:819-1043`（`response.created→message_start`、`response.reasoning_summary_text.delta→thinking_delta`、`response.function_call_arguments.delta→input_json_delta`、`response.completed→message_delta+message_stop`；**未处理** `response.incomplete/failed/error`、`response.refusal.delta`）；`ClaudeConverter.js:574-589` `thinking_delta→delta.reasoning_content`（未处理 `signature_delta`）；`common.js:1080-1275` `claudeStreamFix`（缺 stop_reason 时 `sawToolUse ? 'tool_use' : 'end_turn'`）；`common.js:1665-1692` 收尾（OpenAI `data: [DONE]`、Responses 不追加 `event: done`、Claude 补 `message_stop`、Gemini 补 `{"candidates":[{"finishReason":"STOP"}]}`）。
**关键约束**：Claude Code 要求完整事件序列直到 `message_delta` + `message_stop`，且需要 `ping` 保活（见 1.2）；A2A 注释「注释部分是为了兼容claude code，但是不兼容cherry studio」（`OpenAIConverter.js:476-625`，tool_calls 流式被注释掉）说明不同客户端对"同一协议"的期待并不一致。

### 3.5 stop reason 映射

| 协议 | 枚举 / 形态 |
| --- | --- |
| Anthropic | `end_turn`、`max_tokens`、`stop_sequence`、`tool_use`、`pause_turn`、`refusal`、`model_context_window_exceeded`（官方 https://platform.claude.com/docs/en/build-with-claude/handling-stop-reasons.md；「refusal … Safety classifiers return this stop reason as a normal HTTP 200 response, not an error.」；流式中「`null` in the initial `message_start` event; Provided in the `message_delta` event; Not provided in any other events」） |
| Chat Completions | `choices[].finish_reason`；官方对象页示例仅见 `"stop"`，完整枚举（`stop|length|tool_calls|content_filter|function_call`）本次未在官方页取得（unverified），以参考实现为准；拒答走 `message.refusal` 字段（官方示例 `"refusal": null`） |
| Responses | `status: completed | incomplete | failed` + `incomplete_details.reason`（官方示例 `"max_tokens"`）+ `error.{code,message}` |
| Gemini | `finishReason`（`STOP|MAX_TOKENS|SAFETY|RECITATION|…`，ref-impl） |

参考实现：`utils.js:414-444` `mapFinishReason`（openai→anthropic：`stop→end_turn, length→max_tokens, content_filter→stop_sequence, tool_calls→tool_use`；gemini→anthropic：`SAFETY/RECITATION→stop_sequence`；未命中一律 `end_turn`）；`ClaudeConverter.js:435-445, 634-637`（`end_turn→stop, max_tokens→length, tool_use→tool_calls`）；`OpenAIConverter.js:476-625` 仅 `stop→end_turn, length→max_tokens`，其它→`end_turn`；`OpenAIResponsesConverter.js:770-772` `status==='incomplete'`→`max_tokens`。
**损失**：`refusal` / `pause_turn` / `model_context_window_exceeded` 在 OpenAI 侧无对应，被折叠成 `stop` 或 `end_turn`；`content_filter→stop_sequence` 是近似。智谱把中途错误塞进 `finish_reason`（sweep-09），网关需把它识别为错误而不是正常结束。

### 3.6 usage 字段差异

| 协议 | 字段 |
| --- | --- |
| Anthropic | `input_tokens`、`output_tokens`、`cache_creation_input_tokens`、`cache_read_input_tokens`（+ `server_tool_use`）；流式在 `message_delta` 中累计给出 |
| Chat Completions | `prompt_tokens`、`completion_tokens`、`total_tokens` + `prompt_tokens_details.{cached_tokens, audio_tokens}` + `completion_tokens_details.{reasoning_tokens, audio_tokens, accepted_prediction_tokens, rejected_prediction_tokens}`（官方对象页示例） |
| Responses | `input_tokens`、`output_tokens`、`total_tokens` + `output_tokens_details.{reasoning_tokens}`（官方流式页示例）；`input_tokens_details.cached_tokens` 未在本次抓取中见到（unverified） |

参考实现：`ClaudeConverter.js:457-465, 652-659` `input_tokens→prompt_tokens, output_tokens→completion_tokens, cache_read_input_tokens→cached_tokens`，**`cache_creation_input_tokens` 未映射**；`OpenAIConverter.js:426-466` 回填 `cache_creation_input_tokens: 0`；`OpenAIResponsesConverter.js:300-309, 781-785, 804-810`。
**对 TGW 的含义**：额度与计费必须把四类 token 分开记账（智谱积分公式含 Cached Input 系数，sweep-09）；转成 OpenAI 形态后 cache_creation 无处可放，需自定义扩展字段或响应头。

### 3.7 图片与文件输入

- Anthropic：`{type:"image", source:{type:"base64", media_type, data}}` 或 `source.type:"url"`；`{type:"document", …}`。
- Chat Completions：`{type:"image_url", image_url:{url}}`（`data:` URL 或 http URL）、`file` part。
- Responses：`input_image`（`image_url` / `file_id`）、`input_file`（`file_id` / `file_data` / `filename`）。
- 参考实现：`OpenAIConverter.js:214-249` 仅接受 `data:` URL，其它替换为文本占位 `[Image: url]`；`OpenAIResponsesConverter.js:471-492` `refusal`→文本、`input_file`→`[File: name]` 占位。
- JSON Schema：Gemini 只支持子集（`utils.js:366-376` 列出 minimum/maximum/pattern/format/`$ref`/`additionalProperties` 等均不支持），`cleanJsonSchemaProperties` 用白名单 `["type","description","properties","required","enum","items","nullable"]`（`utils.js:223-231`）；OpenAI 侧只剔除 `$schema`（`utils.js:233`）。
- Qwen Code 的 `splitToolMedia`（见 1.2）从客户端侧印证：工具结果里的媒体在 OpenAI 兼容服务间不通用。

### 3.8 prompt caching 相关字段

- Anthropic：`cache_control: {type:"ephemeral"}` 可挂在 system block、tools、消息 content block 上；Claude Code 依赖它，网关丢失「No error: the conversation bills as uncached input on every turn」。
- OpenAI：自动前缀缓存；请求侧 `prompt_cache_key`（取代 `user`）、`prompt_cache_retention: "24h"`；响应侧 `prompt_tokens_details.cached_tokens`。
- 参考实现的丢失点：`ClaudeConverter.js:338-346` system 合并、`utils.js:194-220`、`OpenAIConverter.js:169` system→字符串形式 `claudeRequest.system`（block 形式的 `cache_control` 全丢）。
- **建议**：同协议透传路径对 `system`、`tools`、`cache_control`、`thinking`、`output_config`、`context_management` 等字段做"不重写"的 JSON 透传；仅在跨协议路径才做字段级转换。

---

## 4. 流式中途错误的表达与各 agent 的处理

### 4.1 各协议的错误形态

| 协议 | 流开始前出错 | 200 之后的带内错误 | 来源 |
| --- | --- | --- | --- |
| Anthropic Messages | 非 2xx + `{"type":"error","error":{"type","message"}}` | `event: error` + `data: {"type": "error", "error": {"type": "overloaded_error", "message": "Overloaded"}}`（「would normally correspond to an HTTP 529 in a non-streaming context」） | 官方 messages-streaming 页；handle-errors 页：「After a stream starts, the API has already returned a 200, so it sends an error as an error event. The SDK doesn't retry the request.」「Every error event reaches you as `APIStatusError` (typescript: `APIError`…). Its HTTP status is the stream's 200 or is missing.」；messages-streaming 页：「If you use the SDK, your code doesn't receive this event. The SDK ends the stream, and the code that reads the stream gets an error instead.」 |
| OpenAI Responses | 非 2xx + `{"error":{…}}` | 事件 `error`：`{"type": "error", "code": "ERR_SOMETHING", "message": "Something went wrong", "param": null, "sequence_number": 1}`（「Emitted when an error occurs.」）；终止事件 `response.failed`（`"status": "failed"`, `"error": {"code": "server_error","message": "The model failed to generate a response."}`）；`response.incomplete`（`"incomplete_details": {"reason": "max_tokens"}`） | 官方 responses-streaming 页（verified） |
| OpenAI Chat Completions | 非 2xx + `{"error":{…}}` | **官方无明确带内错误规范**（unverified）；参考实现两种做法一致为 `data: {"error":{"message","type","code"}}` 后接 `data: [DONE]` | CCR 补丁注释「OpenAI chat sends `{"error":{"message":"..."}}` with no `type` at all」；A2A `common.js:2853-2910` `createStreamErrorResponse` |
| Gemini generateContent | 非 2xx + `{"error":{"code","message","status"}}`（ref-impl `common.js:2741-2818`） | 官方 generateContent 页未取得（unverified）；ref-impl 为 `data: {"error":{…}}`。Google 新 Interactions API 官方定义了 SSE 错误事件 `{"event_type":"error","error":{"code","message"}}` | https://ai.google.dev/gemini-api/docs/api-errors（Interactions API）；troubleshooting 页：「Only retry on transient errors (like `429`, `408`, or `5xx`)」 |

两个参考实现"上游流中断后向客户端补发终止帧"的做法（CCR `packages/core/src/gateway/request/sse-terminal.ts:173-205`）：

```ts
const payload = { code: "upstream_stream_error", message, type: "api_error" };
const terminator = error?.pendingTerminator ? "" : `data: ${openAiStreamDonePayload}\n\n`;
switch (protocol) {
  case "anthropic_messages":
    frames = [`event: error\ndata: ${JSON.stringify({ error: { message, type: "api_error" }, type: "error" })}\n\n`]; break;
  case "openai_chat_completions":
    frames = [`data: ${JSON.stringify({ error: payload })}\n\n`, terminator]; break;
  case "openai_responses":
    frames = [`event: response.failed\ndata: ${JSON.stringify({ response: { error: payload, status: "failed" }, type: "response.failed" })}\n\n`, terminator]; break;
  default:
    return new Uint8Array(0);
}
```

文件头注释：「A truncated upstream stream cannot be retried (its bytes are gone) and cannot be repaired, but the client still has to tell a truncation from a completed response. One terminal frame makes the failure explicit and typed.」CCR 的终止事件名集合 `terminalSseEventNames`: `error, message_stop, response.completed, response.error, response.failed, response.incomplete`（`build/patches/ai-gateway-stream-terminal-error.patch`）。A2A 对 Responses 用的是 `event: error` + `{"type":"error","sequence_number",code,message,"param":null}`（`common.js:2853-2910`），与 CCR 的 `response.failed` **不一致**；两种都是官方事件，Codex 对二者的处理未核实（源码未读）。A2A 还规定：未提交 SSE 头时返回 HTTP 状态码 + JSON，已提交则写 SSE error 帧（`common.js:1634-1635`）；「如果已经发送了数据…不进行重试」→ `writeStreamTerminalError(error, 502)`（`common.js:1468-1475`）。

### 4.2 各 agent 对流式中途错误的处理

| Agent | 行为 | 来源 |
| --- | --- | --- |
| Claude Code | 缺 `message_delta`/`message_stop` 即视为断连并重试；最多 10 次指数退避，`x-should-retry: false` 不重试；需要 `ping` 防空闲超时；能力被拒时依赖错误体原文做降级重试 | llm-gateway-protocol 页；sweep-09 |
| Codex CLI | `stream_max_retries`（默认 5，「Retry count for SSE streaming interruptions」）；`stream_idle_timeout_ms` 默认 300000；`request_max_retries` 默认 4 | config-reference |
| OpenCode | 「OpenCode retries a timed-out request up to three times before giving up」；15 分钟 chunk 超时；带内错误事件的处理未记载（unverified） | providers 页 |
| Qwen Code | `streamIdleTimeoutMs` 默认 `240000`（「a stream that goes silent for this long is aborted as a retryable `ETIMEDOUT`」）；`QWEN_STREAM_MAX_LIFETIME_MS` 默认 `900000`；每模型 `maxRetries`；`QWEN_CODE_UNATTENDED_RETRY`；`modelFallbacks`（429/503/529）；「No endpoint detection or automatic fallback occurs when an API request fails.」 | settings 页；model-providers 页 |
| Anthropic SDK（Roo Code / OpenCode / Qwen Code / aider 的 Anthropic 路径均基于它） | 收到 `error` 事件即结束流并抛 `APIError`，「The SDK doesn't retry the request」 | handle-errors 页 |
| Gemini SDK | 对 429/408/5xx 指数退避重试（HTTP 层）；带内错误行为未记载 | troubleshooting 页 |
| Cline / Roo Code / aider / Goose | 未读到官方说明（unverified） | — |

### 4.3 对 TGW 的设计含义

1. **首字节前**（尚未提交响应头）失败：原样返回上游状态码 + 错误体（Claude Code 能力降级依赖原文；Anthropic SDK 按状态码分类）。这是唯一可做上游故障切换的窗口。
2. **已提交后**失败：按入站协议发一个带类型的终止帧（Anthropic `event: error`；Chat `data: {"error":…}` + `[DONE]`；Responses `response.failed`，可同时先发 `error`），不对同一请求重试，然后关闭连接。
3. **归一化上游"静默错误"**：智谱 `finish_reason` 带错误、Anthropic `event: error`、OpenAI `data: {"error":…}`、Gemini 错误 JSON，统一转为内部错误对象（类型 / 状态码 / 是否可重试 / reset 时间）再按入站协议渲染。
4. **保活**：透传上游 `ping`；对无心跳的上游可由网关发 SSE 注释行（各 agent 是否容忍注释行未核实）。
5. **错误体跨协议映射**：Anthropic `error.type`（`overloaded_error`/`rate_limit_error`/`api_error`/`invalid_request_error`…）↔ OpenAI `error.{type,code}`；Claude Code 依赖 429 的 `retry-after` 与 `anthropic-ratelimit-unified-*` 头，同协议透传时必须一并转发。

---

## 5. 结论与未核实项

### 5.1 首版只兼容部分入站协议时受影响的 agent

| 缺失的入站协议 | 直接不可用 | 可绕行 | 说明 |
| --- | --- | --- | --- |
| 缺 Anthropic Messages | **Claude Code**（硬需求） | OpenCode（`anthropic-compatible`）、Roo Code（Anthropic + custom base URL）、Qwen Code（`anthropic`）、aider、Goose 改走 Chat Completions | 且放弃"MiniMax / 阿里云 / DeepSeek 的 Anthropic 兼容上游零转换透传"这一最低损失路径 |
| 缺 OpenAI Chat Completions | Cline、Roo Code（OpenAI Compatible）、aider（`openai/` 前缀）、Goose（OpenAI provider）、Kilo Code、Kimi CLI、绝大多数通用 OpenAI 兼容客户端 | OpenCode、Qwen Code 可改 `anthropic` package | 覆盖面最大的协议，缺它等于放弃非 Claude Code 的全部 CLI/插件用户 |
| 缺 OpenAI Responses | **Codex CLI**（唯一协议）、Grok CLI（ref-impl）、Pi（ref-impl） | OpenCode（`openai-compatible/responses` 可改 chat）、Qwen Code（`wireApi` 省略即 chat） | 国内上游无一家提供 Responses；接入 Codex 必须 Responses→Chat/Anthropic 转换，`encrypted_content` 无法回放、内置工具需降级 |
| 缺 Gemini generateContent | **Gemini CLI**（且其自定义 base URL 未核实，可能根本指不向本机网关） | Qwen Code / OpenCode 改用其它协议 | 国内上游不提供 Gemini 兼容入口，必须 Gemini→其它协议转换，thought signature / `functionCall` 顺序 / Schema 子集损失多 |

### 5.2 推荐的首版协议优先级

| 优先级 | 协议 | 端点 | 理由 |
| --- | --- | --- | --- |
| **P1** | **Anthropic Messages** | `POST /v1/messages`（支持 `?beta=true`）、`POST /v1/messages/count_tokens`（可本地估算，A2A `src/handlers/request-handler.js:233-256` 用 `countTokensAnthropic` 本地计算，失败回退 `{input_tokens: 0}`）、可选 `GET /v1/models` | Claude Code 硬需求；Roo Code / OpenCode / Qwen Code / aider / Goose 均可选 Anthropic 协议；国内订阅厂商原生提供 Anthropic 兼容上游 → 同协议透传零损失。必须满足 1.2 的全部透传细则（事件序列、`ping`、`anthropic-beta`、错误体原文、system 数组、`cache_control`、限流响应头） |
| **P1** | **OpenAI Chat Completions** | `POST /v1/chat/completions`、`GET /v1/models` | 覆盖 Cline / Roo Code / OpenCode / aider / Goose / Kilo / Kimi CLI / Qwen Code 及所有通用客户端；国内上游普遍支持。需容忍非标准扩展（`reasoning_content`、`enable_thinking`、`thinking`、`max_tokens` vs `max_completion_tokens`——官方已将 `max_tokens` 标为 deprecated 且「not compatible with o-series models」） |
| **P2** | **OpenAI Responses** | `POST /v1/responses` | Codex 唯一协议；OpenAI 新一代模型在 Chat Completions 上限制 function tools（Qwen Code 文档，未在 OpenAI 官方核实）。因国内上游无 Responses，需同时实现 Responses→Chat Completions / Anthropic 的转换子集（`instructions`、`input` 文本/图片、`function_call`/`function_call_output`、`reasoning.effort`、流式 `response.created` / `output_text.delta` / `function_call_arguments.delta` / `response.completed` / `response.failed`），`previous_response_id`/`store` 由网关自持或忽略，`encrypted_content` 用 `reasoning.summary` 文本替代 |
| **后续** | **Gemini generateContent** | `/v1beta/models/{model}:generateContent` / `:streamGenerateContent` | 仅 Gemini CLI / Qwen Code `gemini` / OpenCode `google` 需要；Gemini CLI 能否指向本机网关未核实；国内无 Gemini 兼容上游，转换成本高。若上游含 Gemini（按量/订阅），先作为**上游**适配而非入站协议 |
| 观察 | Google Interactions API | `/v1beta/interactions` | 新协议，CCR 已有枚举；带内错误事件已官方化 |

### 5.3 未核实项

1. **Windsurf**：官方文档站不可达，协议与配置方式均 unverified。
2. **Cursor**：官方 BYOK 页无 Base URL 覆盖项；请求经 Cursor 服务器中转，能否指向 localhost 网关 unverified；`cursor.com/docs/llms.txt` 返回异站内容，可信度低。
3. **Gemini CLI 自定义 base URL**：配置页与认证页均无记载；源码（`packages/core/src/core/contentGenerator.ts`）因 GitHub 不可达未能核实。印象中的 `GOOGLE_GEMINI_BASE_URL` 不作为结论。
4. **Cline**：`/provider-config/anthropic`、`/provider-config/openai` 未读；是否支持 Responses unverified。
5. **Roo Code**：OpenAI Compatible 的字段原名在图片中；Responses 支持 unverified。
6. **OpenAI Chat Completions**：`finish_reason` 完整枚举与流式带内错误形态未在官方页取得；`stream_options.include_usage` 的 usage chunk 形态未核实。
7. **OpenAI Responses usage** 的 `input_tokens_details.cached_tokens` 未在本次抓取中见到。
8. **Codex 对 `error` 与 `response.failed` 两种终止事件的处理差异**：源码未读；CCR 与 A2A 做法不一致，需对 Codex 实测。
9. **Gemini generateContent** 的官方错误体与流式带内错误页未取得（`https://ai.google.dev/api/errors` 404；`/gemini-api/docs/api-errors` 为 Interactions API）。
10. **各 agent 对 SSE 注释行心跳的容忍度**；Cline / Roo Code / aider / Goose 对流式中途错误的处理。
11. **智谱 GLM Coding Plan 的 base URL**：sweep-09 未记录，本次未核实。
12. **OpenAI 新一代模型在 Chat Completions 上拒绝 function tools**：仅 Qwen Code 文档陈述，未在 OpenAI 官方核实。
13. 本表中的 Kilo Code / Kimi CLI / Grok CLI / Pi / ZCode 行仅为 CCR 源码佐证，未经各项目官方文档核实。
