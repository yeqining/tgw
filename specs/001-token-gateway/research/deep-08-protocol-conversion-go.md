# deep-08 Go 侧 OpenAI Chat Completions ↔ Anthropic Messages 双向转换：复用什么

> 日期：2026-12-05 ｜ 只读调研 ｜ 服务于 spec 001-token-gateway
> 范围：(1) 可直接 import 的 Go 模块能否完成双向转换并支持 SSE；(2) 本地源码候选（CLIProxyAPI、Higress ai-proxy、Bifrost、new-api relaykit）作为「复制/移植」来源的评估；(3) 联网核实的其他候选（Eino / eino-ext、langchaingo、glide、aiproxy、anthropify、anthropic-to-openai-go、llm-api-converter）；(4) 推荐、需自写部分、测试建议、否决理由、未核实项。
> 两协议互转的字段级难点与已知损失已在 `deep-07-agent-protocols.md` §3/§4 系统整理，本文只引用不重复；本文聚焦「Go 里复用哪份实现」。

## 0. 方法与可信度约定

- 来源优先级：官方仓库 / pkg.go.dev / Go module proxy > 源码。源码引用给「相对路径：行号」+ 关键片段。
- 标注：**verified**（读到本地源码或打开官方页面）；**ref-impl**（参考实现源码佐证）；**unverified**（未取到，不凭印象补全）。
- 本地源码副本（只读，仅用 Read / Grep / Glob；未执行任何脚本或构建）：
  - `d:/code/TGW/.research-scratch/repos/cliproxyapi`（router-for-me/CLIProxyAPI，MIT，下称 **CPA**）
  - `d:/code/TGW/.research-scratch/repos/higress/plugins/wasm-go/extensions/ai-proxy`（Alibaba Higress，Apache-2.0，下称 **Higress**）
  - `d:/code/TGW/.research-scratch/repos/bifrost`（maximhq/bifrost，Apache-2.0，下称 **Bifrost**）
  - `d:/code/TGW/.research-scratch/repos/new-api/relaykit`（QuantumNous/new-api，AGPL-3.0 + Section 7 附加条款，下称 **RelayKit**）
- 联网工具实录：`webReader` 后端间歇性返回 -500「Network error」（同一 URL 重试多次才成功）；`proxy.golang.org/<module>/@latest` 6 个模块只有 `cloudwego/eino` 成功；`pkg.go.dev` 的 `?tab=versions` 页与包页多数成功；GitHub REST API 恰好用满 5 次（`repos/EinStack/glide`、`repos/maximhq/bifrost/releases/latest`、`repos/labring/aiproxy`（失败）、`repos/router-for-me/CLIProxyAPI`、`repos/cloudwego/eino-ext/releases/latest`）；WebFetch 被域名校验拦截（`Unable to verify if domain … is safe`）；WebSearch 可用。
- **对任务前提的一处修正**：任务把 CLIProxyAPI 归入「不能直接 import」一类。核实后，它有公开入口 `github.com/router-for-me/CLIProxyAPI/v8/sdk/translator/builtin`，外部模块可以直接 import 并拿到全部内置转换器（含 OpenAI ↔ Claude 两个方向），无需复制代码。详见 §2.1。

---

## 1. 候选对照表

| # | 候选 | 形态 | 许可证 | 最新版本 / 日期 | 可直接 import | 双向 | 流式 | 依赖体积 | 维护活跃度 | 结论 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 1 | **CPA** `github.com/router-for-me/CLIProxyAPI/v8/sdk/translator/builtin` | 原始 JSON 进出的转换器注册表（`[]byte` → `[]byte` / `[][]byte`） | MIT | v8.1.15 / 2026-12-04（pkg.go.dev） | 是 | 是（`openai`↔`claude` 两方向均已注册） | 是（有状态 `param *any`，逐事件输入/输出） | 中：带入全部 24 个转换器包 + moego/logrus/uuid/gin | 极高：v8.0.0（2026-09-27）到 v8.1.15 约 100 个 tag，近乎逐日；55,850 stars、734 open issues（GitHub API） | **推荐（主方案）** |
| 2 | **RelayKit** `github.com/QuantumNous/new-api/relaykit` | 类型化 DTO 的转换库（请求/非流式/流式三套 API + 诊断） | AGPL-3.0 + §7 附加条款 | v0.3.9 / 2026-11-27（pkg.go.dev） | 是 | 是（支持矩阵两方向均 `fair`） | 是（`ResponseStreamState` + `FinalizeStreamResponse`） | 轻：uuid/lo/gjson/sjson（README），go.mod 另有 moego | 高：v0.1.0（2026-07-27）起 16 个版本；仍 v0.x | 备选（接受 AGPL 时） |
| 3 | **Bifrost** `github.com/maximhq/bifrost/core` | 完整网关引擎（hub-and-spoke 统一 schema + 40 个 provider） | Apache-2.0 | 本地 `core/version`=1.16.0；pkg.go.dev 最新条目 2026-12-02；Bifrost v2.1.47（2026-11-02，helm release） | 是，但不是转换库 | 仅「统一 schema ↔ 单 provider」 | 是 | 极重：AWS/Azure/GCP SDK、gRPC、fasthttp、mcp-go、sonic、starlark | 高 | 否决 |
| 4 | **Higress ai-proxy** | wasm-go 插件（proxy-wasm） | Apache-2.0 | 仓库 `VERSION` v2.2.6（未在线核实） | 否（go.mod 有本地 `replace`，依赖 wasm-go） | 是 | 是（跨回调重组 SSE） | 中（proxy-wasm-go-sdk、gjson/sjson） | 高（未在线核实） | 否决 |
| 5 | **Eino / eino-ext** `github.com/cloudwego/eino` | LLM 应用框架：`ChatModel` 接口，`[]*schema.Message` 进出 | Apache-2.0（任务给定；pkg.go.dev 对 eino-ext 子模块显示 `None detected`） | eino v0.9.13 / 2026-07-22；eino-ext 按组件打 tag，仓库最新 release 2026-08-03 | 是 | 否（无 OpenAI 线协议入站解析/出站编码） | 是（`schema.StreamReader`） | 重（eino-ext 各组件依赖各家 SDK） | 中 | 否决 |
| 6 | **langchaingo** `github.com/tmc/langchaingo` | LangChain 的 Go 移植，`llms.Model` 客户端抽象 | MIT | v0.1.14 / 2025-10-20 | 是 | 否（客户端抽象） | 是 | 中 | 低（最近 release 一年多前） | 否决 |
| 7 | EinStack/glide | 模型网关（Go） | Apache-2.0（GitHub API） | 最后 push 2024-08-12 | unverified | unverified | unverified | unverified | 停更 | 否决 |
| 8 | labring/aiproxy/core | one-api 系单体网关（`relay/adaptor/*`） | MIT | 无 tag（pkg.go.dev 索引日期 2025-07-03） | 根目录是 `main.go` 的 command 模块 | 各 adaptor 只做「OpenAI 统一形态 → 单上游」 | unverified | 重 | 低 | 否决 |
| 9 | pejash666/anthropify | Anthropic 形态为 canonical 的多上游客户端库 | MIT | v0.2.0 / 2026-07-09，自述 alpha | 是 | 单向（Anthropic 形态 ↔ OpenAI-compat/Responses/Gemini 上游） | 是 | 中（anthropic-sdk-go、openai-go） | 单人、0 importer | 否决（仅覆盖一个方向） |
| 10 | shaharia-lab/anthropic-to-openai-go | OpenAI 客户端 → Anthropic 上游的 http.Handler + 纯函数 | MIT | 无 tag（pseudo-version，2026-05-26） | 是 | 单向（OpenAI 入站 → Anthropic 上游） | 是 | 零第三方依赖 | 单人 | 否决（单向） |
| 11 | ginuerzh/llm-api-converter | GOST Rewriter 插件 | **无许可证**（pkg.go.dev `None detected`） | v0.7.4 / 2026-11-22 | GOST 插件（`cmd`/`rewriter`/`engine`/`convert`） | 是（OpenAI/Anthropic/Gemini，据搜索摘要） | unverified | 轻 | 单人、0 importer | 否决（无许可证、非库） |

结论先行：**同时满足「可直接 import + MIT + 双向 + SSE」的只有 CPA 的 `sdk/translator/builtin`**；RelayKit 在 API 设计上更接近「转换库」，但许可证是 AGPL-3.0。其余候选要么单向、要么是框架/引擎、要么不可 import 或无许可证。

---

## 2. 问题 1：可直接 import 的 Go 模块逐个回答

### 2.1 CLIProxyAPI `sdk/translator/builtin`（MIT）—— verified

**模块路径**：`github.com/router-for-me/CLIProxyAPI/v8`（`go.mod:1`），入口包 `.../sdk/translator/builtin`。

**许可证**：MIT。`LICENSE`：「Copyright (c) 2005-2025.9 Luis Pater / Copyright (c) 2025.9-present Router-For.ME」；GitHub API `license.spdx_id = "MIT"`。

**最新版本与日期**：v8.1.15，2026-12-04（pkg.go.dev `?tab=versions`）。节奏：v8.1.0 2026-11-21、v8.1.7 2026-11-26、v8.1.10 2026-12-01、v8.1.15 2026-12-04；v8 系列起点 v8.0.0 2026-09-27。另有 v6、v7 模块并存。

**可直接 import 的证据**：
- `sdk/translator/builtin/builtin.go:1-18`
  ```go
  // Package builtin exposes the built-in translator registrations for SDK users.
  package builtin
  import (
      sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
      _ "github.com/router-for-me/CLIProxyAPI/v8/internal/translator"
  )
  func Registry() *sdktranslator.Registry { return sdktranslator.Default() }
  func Pipeline() *sdktranslator.Pipeline { return sdktranslator.NewPipeline(sdktranslator.Default()) }
  ```
  Go 的 `internal` 规则只限制「导入路径含 internal 的包」的调用方必须位于同一模块树下；`builtin` 自身位于模块内，可以合法引用 `internal/translator`，而外部模块引用 `builtin` 不受限制。`internal/translator/init.go:4-34` 用 24 个空导入注册全部内置转换器，其中包含两个目标方向：
  - `internal/translator/claude/openai/chat-completions/init.go`：`translator.Register(OpenAI, Claude, ConvertOpenAIRequestToClaude, {Stream: ConvertClaudeResponseToOpenAI, NonStream: ConvertClaudeResponseToOpenAINonStream})`——目录命名是「上游/入站」，即**入站 OpenAI、上游 Claude**。
  - `internal/translator/openai/claude/init.go`：`RegisterRequestEnvelope(FormatClaude, FormatOpenAI, convertClaudeRequestToOpenAI(...))` + `translator.Register(Claude, OpenAI, nil, {Stream: ConvertOpenAIResponseToClaude, NonStream: ConvertOpenAIResponseToClaudeNonStream, TokenCount: ClaudeTokenCount})`——**入站 Claude、上游 OpenAI**。
- 公开 API（`sdk/translator`）：
  - `types.go:10-31`：`RequestTransform func(model string, rawJSON []byte, stream bool) ([]byte, error)`；`ResponseStreamTransform func(ctx, model string, originalRequestRawJSON, requestRawJSON, rawJSON []byte, param *any) [][]byte`；`ResponseNonStreamTransform`、`ResponseTokenCountTransform`；`ResponseTransform{Stream, NonStream, TokenCount}`。
  - `registry.go:123` `TranslateRequest(from, to Format, model string, rawJSON []byte, stream bool) []byte`；`:285` `TranslateStream(ctx, from, to, model, originalRequestRawJSON, requestRawJSON, rawJSON []byte, param *any) [][]byte`；`:325` `TranslateNonStream(...)`；`:364` `TranslateTokenCount`；`:220-272` `Has*Transformer`；`:395` `Default()`；包级函数 `:425-475`。`from` = 入站格式、`to` = 上游格式；查表键为 `responses[to][from]`，无转换器时原样回退（同协议透传天然成立）。
  - `helpers.go:6-41`：`TranslateRequestByFormatName(from, to Format, …)`、`TranslateStreamByFormatName`、`TranslateNonStreamByFormatName`。
  - `pipeline.go:10-91`：`RequestEnvelope`/`ResponseEnvelope` + `Pipeline`（`UseRequest`/`UseResponse` 中间件，`TranslateRequest`/`TranslateResponse`），适合放 TGW 自己的前后处理钩子。
- `go.mod` 无 `replace` 指令（`go.mod:1-124`），可从模块代理拉取；但 `go.mod:3` 要求 **`go 1.26.10`**。

**依赖体积**（Grep 核实的编译闭包）：`internal/translator/**`、`internal/translator/common`、`internal/thinking`、`internal/signature`、`internal/util`、`internal/registry`、`internal/cache`、`internal/misc`、`sdk/translator`、`sdk/proxyutil` 的第三方导入只有四类：`github.com/MoeForge/moego/{json,ojson,base64,regexp}`（`go.mod:6` `v0.1.0-alpha.5`）、`github.com/sirupsen/logrus`、`github.com/google/uuid`、`github.com/gin-gonic/gin`（唯一引入点是 `internal/util/header_helpers.go:8`，该文件与转换器共处 `internal/util` 包，因此 gin 会被链接进来）。pgx、pion、redis、bubbletea、tiktoken 等重依赖不在闭包内（只会出现在模块图/go.sum）。精确二进制体积未测（任务禁止构建）。

**覆盖范围**（两个方向；字段级细节见 §3.1）：

| 维度 | 入站 OpenAI → 上游 Claude（`claude/openai/chat-completions`） | 入站 Claude → 上游 OpenAI（`openai/claude`） |
| --- | --- | --- |
| 请求 | `reasoning_effort` → `thinking.type=adaptive` + `output_config.effort`（模型支持时）或 `budget_tokens`（`claude_openai_request.go:65-113`）；`max_tokens`/`max_completion_tokens`（`:121-125`）；`top_p`；**`temperature` 未映射**（grep 无匹配）；system/developer → system 块并保留非标准 `cache_control`（`:180-214`、`:192-210`）；`reasoning_content` → 空 signature 的 thinking 块（compat 模式，`:217-223`）；`file`/`input_audio` 丢弃（`:241`）；`tool_calls` → `tool_use`、tool 消息 → `tool_result` 并入前一条 user（`:253-288`、`:296-327`）；`response_format` → `output_config.format`（`:335`）；tools schema 归一（`:364-445`）；`parallel_tool_calls:false` → `disable_parallel_tool_use`（`:497-500`）；图片 data:/http → base64/url（`:547-573`） | `thinking`/`output_config.effort` → `reasoning_effort`（`openai_claude_request.go:75-115`）；有 temperature 则忽略 top_p（`:52-56`）；system → `role:system` 文本 parts，**`cache_control` 丢失**，Claude Code attribution 头文本被剥离（`:133`、`:614`）；`tool_use` → `tool_calls`、`tool_result` → `role:tool`（`:238-285`），tool_result 内图片改为后续 user 消息（`:314-331`、`:737-758`）；`tool_choice` 映射，未知值 fail-closed 为 none（`:437-467`）；thinking → `reasoning_content` 仅限 assistant 且签名与 GPT 兼容（`:214-217`、`:594`），`redacted_thinking` 忽略（`:228-229`）；图片 base64 → data URL、url 透传、document → file part |
| 非流式响应 | `:468-684`，复用流式逻辑（`ClaudeMessagesJSONToSSE`） | `:956` `ConvertOpenAIResponseToClaudeNonStream` |
| 流式响应 | `claude_openai_response.go:167-435`：`message_start` → role chunk（`:203`）；`text_delta` → `delta.content`（`:305`）；`thinking_delta` → `delta.reasoning_content`（`:311-314`）；tool_use 参数只累积（`:237`、`:317`），**到 `content_block_stop` 才一次性输出完整 `tool_calls`**（`:337-358`）；**`signature_delta` 无处理**（grep 无匹配）；`message_delta` → `finish_reason` + usage（`:361`、`:387-389`）；`message_stop` → usage-only chunk（`:394`）；`ping` 丢弃（`:420`）；`error` → `{"error":…}`（`:424`） | `openai_claude_response.go:111` `ConvertOpenAIResponseToClaude`：`[DONE]` → `convertOpenAIDoneToAnthropic`（`:415`）；`reasoning_content`/`reasoning`/`reasoning_details` → thinking 块（`:544`、`:587-589`，无 `signature_delta`）；tool_calls 在 id+name 齐备时发 `content_block_start`（`:791-795`），但 **`input_json_delta` 在收尾时一次性发完整 arguments**（`:836-842`），工具块打开期间交错的 text/thinking 被缓冲（`:851-892`）；**流中 `data: {"error":…}` 与 `ping` 均无处理**（grep 无匹配），随后 `[DONE]` 以正常 `end_turn` 收尾 |
| usage | `prompt_tokens = input + cache_creation + cache_read`，另输出非标准 `prompt_tokens_details.cached_creation_tokens` / `cache_write_tokens`（`:91-98`、`:387-389`） | `input = prompt − cached − cache_write`（`extractOpenAIUsage :1036-1073`） |
| 结束原因 | `:440-452`：end_turn/stop_sequence → stop、tool_use → tool_calls、max_tokens/model_context_window_exceeded → length、refusal/sensitive → content_filter | `:506-521`：stop → end_turn、length → max_tokens、tool_calls → tool_use、content_filter → end_turn |
| 工具调用 / 图片输入 / 思考内容 | 均覆盖（见上行） | 均覆盖（见上行） |

**维护活跃度**：极高（近逐日发版；GitHub API：55,850 stars、8,530 forks、734 open issues、默认分支 `main`）。代价是 API 随时变动，必须钉死版本；`sdk/translator` 没有 semver 承诺文档（unverified）。

### 2.2 RelayKit `github.com/QuantumNous/new-api/relaykit`（AGPL-3.0）—— verified（README + 源码 + pkg.go.dev）

- **许可证**：`new-api/LICENSE:1-2`「GNU AFFERO GENERAL PUBLIC LICENSE Version 3」；`new-api/NOTICE` 附加 Section 7 条款（修改版 UI 须保留 "Frontend design and development by New API contributors."、显著位置保留指向原仓库的可见链接、标注修改、不得误表来源）。README 明言「RelayKit 是 new-api 项目的一部分，遵循项目根目录中的 GNU Affero General Public License v3.0」。
- **最新版本与日期**：v0.3.9，2026-11-27；v0.3.0 2026-10-09、v0.2.0 2026-09-03、v0.1.0 2026-07-27；Go ≥ 1.25.1；tag 形式 `relaykit/vX.Y.Z`；自述「处于 v0.x，公开 API 和 DTO 可能在小版本里变化」。
- **依赖体积**：README 称运行时依赖 uuid、lo、gjson、sjson 四个包；`relaykit/go.mod` 直接依赖 `github.com/MoeForge/moego v0.1.0-alpha.5`、`google/uuid v1.6.0`、`samber/lo v1.53.0`、`stretchr/testify v1.11.1`。模块共 32,465 行 / 124 文件（含测试与 golden）。
- **覆盖范围**：四种协议两两互转（OpenAI Chat、OpenAI Responses、Claude Messages、Gemini）。支持矩阵中 OpenAI Chat → Claude、Claude → OpenAI Chat 均为 `fair`。公开 API：`relayconvert.ConvertRequest(ctx, meta, to, request)`、`ConvertResponse`、`NewResponseStreamState(from, to, opts)` + `ConvertStreamResponseChunk` + `FinalizeStreamResponse`（每条流必须调用）、`reasonmap` 双向结束原因映射、`Diagnostics` 与 `Options.ToolLossPolicy`（allow/safe/strict）、`dto.Usage` 统一 usage（含 Claude 缓存 5m/1h 拆分、`BillingUsage`）、`convmeta.Options.Claude.DefaultMaxTokens`、宿主钩子 `kitutil.SetCodec/SetLogging`、`SetMediaResolver`（未注册则转换报错）。
- **源码佐证的流式行为**：
  - Claude → OpenAI：`relayconvert/internal/claude_messages/to_oai_chat_resp.go:112` `StreamResponseClaude2OpenAI`，tool_use 起始/`input_json_delta` **增量**输出；`ClaudeToChatStreamState`（`:127-208`）把 Claude content block index 重映射为稠密 tool index 并跳过托管工具块；`signature_delta`（`:88`）被转成 `reasoning_content = "\n"`，`thinking_delta`（`:91`）→ `reasoning_content`，`citations_delta`（`:93`）→ annotations；usage `buildOpenAIStyleUsageFromClaudeUsage`（`:333-355`）`prompt = input + cached + cacheCreation`，输出 `cache_write_tokens`。
  - OpenAI → Claude：`relayconvert/internal/oai_chat/to_claude_messages_resp.go:112` `StreamResponseOpenAI2Claude`、`:421` `FinalizeStreamResponseOpenAI2Claude`、`:450` 非流式、`:502` `stopReasonOpenAI2Claude`、`:89` `buildClaudeUsageFromOpenAIUsage`、`:108` `NormalizeCacheCreationSplit`；tool_calls 参数增量 `input_json_delta`；reasoning → thinking 块（无 signature）。
  - 请求侧：`to_claude_messages_req.go`（OpenAI → Claude）处理 tools、`web_search_options` → `web_search_20250305`、`sharedclaude.MapOpenAIToolChoice`、`reasoning.FromOpenAIChat`、developer → system、同角色合并、tool → tool_result 并入前一条 user、媒体经宿主 `MediaResolver`，无 `max_tokens` 且无 `DefaultMaxTokens` 时返回 `ErrMissingMaxTokens`。`to_oai_chat_req.go`（Claude → OpenAI）**不映射 thinking / redacted_thinking 块**（grep `thinking` 只命中模型名尾缀逻辑 `:84-90`）；document 仅 text 与 base64 PDF 可转，其余给 `unsupported_media_source` 诊断（`:199`、`:222`）。
- **维护活跃度**：高（2026-07 以来 16 个版本，近两周一版）。

### 2.3 Bifrost `github.com/maximhq/bifrost/core`（Apache-2.0）—— verified（本地源码 + pkg.go.dev + GitHub API）

- 许可证：`LICENSE:1-3` Apache License 2.0。版本：本地 `core/version` 1.16.0、`transports/version` 2.6.0；pkg.go.dev `core` 模块最新条目 2026-12-02（版本号未被 webReader 渲染，unverified）；GitHub 最新 release 是 `helm-chart-v2.1.47`（2026-11-02，正文「Helm chart release for Bifrost v2.1.47」）。pkg.go.dev 对历史版本标注 GO-2026-6320（`FetchAndEncodeURL` 的 SSRF 黑名单不完整）。
- 形态：hub-and-spoke。`core/schemas/`（71,959 行）定义 `BifrostChatRequest`（`chatcompletions.go:19`）、`ChatParameters`（`:220`，含 `Reasoning *ChatReasoning`、`CacheControl`、`ExtraParams`）、`ChatReasoningDetails{…, Signature, Data}`（`:1972`）、`ChatContentBlock.CacheControl`（`:1413`、`:1422`）、tool 消息 `is_error`（`:1680`）；`UnmarshalJSON :1451-1530` 把 Anthropic `document` 块改写为 `file`。每个 provider 在 `core/providers/<p>` 内与统一结构互转（anthropic 目录非测试约 25k 行、openai 约 13k 行）。
- 为什么不算「转换库」：转换逻辑与 `schemas.BifrostContext`、fasthttp 传输、key pool、AWS/Azure SDK 耦合，只能通过 `transports/bifrost-http`（`lib/config.go` 11,407 行）整体使用；`core/go.mod` 要求 go 1.27.4，依赖含 cloud.google.com/go、AWS SDK v2、Azure SDK、a2a-go、sonic、starlark、mcp-go、tiktoken-go、fasthttp、grpc。引入 Bifrost 等于把 TGW 的路由/传输层交给它。
- 可借鉴之处：统一 schema 对 signature / encrypted reasoning data / cache_control / is_error 的建模范式（如果 TGW 将来要自写中间表示）。

### 2.4 Eino / eino-ext（CloudWeGo）—— verified（pkg.go.dev + proxy.golang.org + GitHub API）

- `github.com/cloudwego/eino/components/model`（pkg.go.dev 包文档）：「A ChatModel takes a slice of schema.Message as input and returns a response message — either in full (`BaseChatModel.Generate`) or incrementally as a stream (`BaseChatModel.Stream`)」「Concrete implementations (OpenAI, Ark, Ollama, …) live in eino-ext: `github.com/cloudwego/eino-ext/components/model/`」。`TokenUsage{PromptTokens, PromptTokenDetails{CachedTokens}, CompletionTokens, TotalTokens, CompletionTokensDetails{ReasoningTokens}}`。
- 版本：eino v0.9.13（2026-07-22，`proxy.golang.org/.../cloudwego/eino/@latest`）；eino-ext 按组件打 tag，仓库最新 release `components/model/ark/v0.1.69`（2026-08-03），同一 changelog 提到 `components/model/claude/v0.1.25`；pkg.go.dev 对 `components/model/openai` 显示 v0.1.13（2026-04-16）、对 `components/model/claude` 显示旧索引（2025-07-22）。pkg.go.dev 对 eino-ext 子模块显示 `License: None detected`（仓库根 LICENSE 未在子模块包中被识别），Apache-2.0 为任务给定、本文未独立核实。
- 判断：Eino 是「应用框架 + 客户端 SDK 抽象」，转换方向只有「统一 `schema.Message` → 单上游请求」和「单上游响应/SSE → 统一消息」。没有把 OpenAI Chat Completions 线协议请求解析为 `schema.Message` 的入站解析器，也没有把统一消息渲染为 OpenAI/Anthropic 线协议的纯函数（unverified：未逐页核对 eino-ext 全部组件目录）。对 TGW 的需求（原始线协议 ↔ 原始线协议）需自写两侧适配，等于自研。
- langchaingo `github.com/tmc/langchaingo/llms/anthropic`（pkg.go.dev）：`type LLM` 实现 `Call`、`GenerateContent(ctx, []llms.MessageContent, …)`、`SupportsReasoning`，是 `llms.Model` 的客户端实现；模块 v0.1.14（2025-10-20）后无新 release。与 Eino 同类，否决。

### 2.5 WebSearch 发现的小型候选 —— verified（pkg.go.dev）

- `shaharia-lab/anthropic-to-openai-go`：MIT，pseudo-version `v0.0.0-…-d41fb91`（2026-05-26，无 tag），仅标准库。导出纯函数 `TranslateRequest(src *openai.ChatCompletionRequest, defaultMaxTokens int) (*anthropic.MessagesRequest, error)`、`TranslateResponse`、`TranslateStream(dst io.Writer, src io.Reader, params StreamParams)`。**只覆盖一个方向**（OpenAI 客户端 → Anthropic 上游）；README 未提及 thinking/reasoning 映射与缓存 usage；temperature 被 clamp 到 [0,1]。可作参考实现，不是双向方案。
- `pejash666/anthropify`：MIT，v0.2.0（2026-07-09），自述 alpha，0 importer。以 Anthropic Messages 为 canonical 形态，`adapter/chat_completions`、`adapter/openai_responses`、`adapter/gemini_native` 把其他上游转成 Anthropic 事件流；公开类型全部 alias 到 `anthropics/anthropic-sdk-go`。**只覆盖「Anthropic 入站 → OpenAI-compat 上游」一个方向**，且它是发 HTTP 的客户端库而非纯转换函数。
- `ginuerzh/llm-api-converter`：v0.7.4（2026-11-22），pkg.go.dev 显示 `License: None detected`（文档因此不展示）。目录 `cmd`/`convert`/`engine`/`rewriter`，是 GOST 的 HTTP 重写插件。无许可证即默认保留所有权利，不能复制或依赖。
- `EinStack/glide`：GitHub API 显示 Apache-2.0、158 stars、`pushed_at 2024-08-12`、68 open issues——已两年多无提交。
- `labring/aiproxy/core`：MIT，无 tag（pkg.go.dev 索引 2025-07-03），根目录即 `main.go` 的 command 模块，`relay/adaptor/{anthropic,openai,aws/claude,…}` 是 one-api/new-api 系的「OpenAI 统一形态 → 单上游」adaptor，与 gin/DB 等宿主耦合。

---

## 3. 问题 2：本地源码候选作为「复制 / 移植」来源

### 3.1 CLIProxyAPI（MIT，允许复制进新项目，须保留版权声明与许可文本）

**转换覆盖范围**：见 §2.1 表格，两方向请求/非流式/流式/工具/图片/usage/结束原因/thinking 全部有实现。

**关键文件与行数**（非测试）：

| 方向 | 文件 | 行数 |
| --- | --- | --- |
| 入站 Claude → 上游 OpenAI | `internal/translator/openai/claude/openai_claude_request.go` | 907 |
| 同上 | `internal/translator/openai/claude/openai_claude_response.go` | 1073 |
| 入站 OpenAI → 上游 Claude | `internal/translator/claude/openai/chat-completions/claude_openai_request.go` | 644 |
| 同上 | `internal/translator/claude/openai/chat-completions/claude_openai_response.go` | 684 |

四个核心文件约 3.3k 行；两目录含测试分别 6,454 与 4,457 行（`claude_openai_stop_reasons_test.go`、`claude_openai_compat_test.go`、`claude_openai_file_test.go`、`claude_openai_native_response_test.go` 等可直接当样本源）。

**与宿主代码的耦合（复制时必须一起带走或替换的部分）**：
- `internal/translator/common`（25 文件 5,389 行，只需子集）：`bytes.go`（`ClaudeInputTokensJSON:21`、`AppendSSEEventBytes:136`）、`cache_control.go`（`AttachCacheControl:38`、`AttachMessageCacheControl:53`、`AttachToolMessageCacheControl:103`）、`claude_messages.go`（`NewClaudeMessageAccumulator:19`、`AlignClaudeToolResults:84`）、`claude_native_response.go`（`ClaudeMessagesJSONToSSE:14`）、`claude_system.go`、`claude_user_id.go`（`DeriveClaudeUserID:19`）、`openai_tools.go`（`AlignOpenAIToolCallMessages:14`）、`request.go`（`GenerateClaudeToolCallID:15`）。估算需带走 800–1,200 行。
- `internal/util`（7,411 行，只需子集）：`translator.go`（`FixJSON:127`、`ToolNameMapFromClaudeRequest:251`、`MapToolName:355`）、`claude_schema.go`（`NormalizeClaudeToolInputSchema:9`）、`claude_tool_id.go`（`SanitizeClaudeToolID:26`、`SanitizeClaudeFunctionName:37`）、`claude_attribution.go`（`IsClaudeCodeAttributionSystemText:14`）。估算 500–800 行。
- `internal/thinking`（4,847 行，只需 `convert.go`：`ConvertLevelToBudget:40`、`ConvertBudgetToLevel:78`、`MapToClaudeEffort:118`，及 `suffix.go` 子集）。
- `internal/signature`（3,992 行，需 `provider_compatibility.go` 598 行与 `gpt_validation.go` 126 行，用于 `shouldMapClaudeThinkingToGPTReasoning`）。
- `internal/registry.LookupModelInfo`（`model_registry.go:289-313`）：动态注册 → 按渠道静态表 → 共享静态表。**外部模块无法写入该注册表**（`internal`），TGW 自有模型名只能靠命中内置静态表；查不到时 `claude_openai_request.go:95-110` 退回 `budget_tokens` 路径。复制时应替换为 TGW 自己的模型能力表。
- 第三方：`github.com/MoeForge/moego/{ojson,json,base64,regexp}`（转换全部基于 ojson 的 `[]byte` 零拷贝操作）、`logrus`（`sdk/translator/registry.go:10`）。
- 需剥离的宿主扩展：`claude_openai_response.go` 中的 `translatorcommon.ClaudeFallbackChain`、`ClaudePreTokenFallbackModels`、`fallbacks.RecordIterations(usage.iterations)`（上游 fallback 链记账，TGW 不需要）。
- 隐藏耦合：`internal/util/header_helpers.go:8` 引入 gin——复制时不要带该文件；`internal/cache`、`internal/misc` 仅被 antigravity 路径使用，可不带。

**已知转换损失**（代码体现）：
1. 两方向 tool 参数均非增量：Claude → OpenAI 在 `content_block_stop` 一次输出完整 `tool_calls`（`claude_openai_response.go:337-358`）；OpenAI → Claude 在收尾时一次输出完整 `input_json_delta`（`openai_claude_response.go:836-842`）。大参数工具调用会让客户端长时间看不到进度。
2. 无 `signature_delta` 透传：Claude → OpenAI 忽略（grep 无匹配）；OpenAI → Claude 合成的 thinking 块没有签名（`:587-589`）。
3. OpenAI → Claude 方向流中 `error` 被静默忽略、不合成 `ping`（grep 无匹配）。
4. Claude → OpenAI 丢失 `cache_control`、`redacted_thinking`；非 GPT 兼容签名的 thinking 不映射为 `reasoning_content`（`:217`、`:594`，安全考虑：防止把用户提供的 thinking 注入到上游）。
5. OpenAI → Claude 丢失 `temperature`、`is_error`、user 消息里的 `file`/`input_audio`（`:241`）。
6. 剥离 Claude Code 的 `x-anthropic-billing-header:` attribution 文本（`claude_attribution.go:14`、`openai_claude_request.go:133`）——这是 CPA 的产品决策，TGW 未必想要。
7. `top_p` 在 Claude → OpenAI 方向：有 temperature 则忽略 top_p（`:52-56`）。

**许可证**：MIT，允许复制；须在源文件保留「Copyright (c) 2005-2025.9 Luis Pater / Copyright (c) 2025.9-present Router-For.ME」与许可全文。`github.com/MoeForge/moego` 的许可证本地未见（unverified），复制时若继续使用 ojson 需单独核对。

### 3.2 Higress ai-proxy（Apache-2.0，允许复制并保留 NOTICE）

- 位置与规模：`plugins/wasm-go/extensions/ai-proxy/`，仓库 `VERSION` v2.2.6。`provider/claude.go` 1,100 行、`provider/claude_to_openai.go` 1,267 行、`provider/provider.go` 1,535 行、`provider/model.go` 887 行、`provider/context.go` 179 行、`request_helper.go` 231 行、`sse_framing.go` 261 行；测试 `claude_test.go`、`claude_stream_test.go`、`claude_to_openai_test.go`、`streaming_matrix_test.go`。
- 覆盖范围：
  - OpenAI → Claude 请求 `buildClaudeTextGenRequest`（`provider/claude.go:465-766`）：`reasoning_effort` → `budget_tokens`（low 1024 / medium 8192 / high 16384，下限 1024，`budget >= max_tokens → max_tokens-1`）；tool → tool_result（数组内容只取文本，并入前一条 user）；assistant tool_calls → tool_use；image_url data: → base64，否则 url；**file → `{"type":"file","source":{"type":"url","file_id":…}}`（Anthropic 无此形态，应为 document）**；**system 只保留最后一条**；`developer` 角色未处理；`reasoning_content` 未映射为 thinking；thinking 激活时 tool_choice any/tool → auto（`:753-755`）；`is_error` 未映射。
  - Claude → OpenAI 请求 `ConvertClaudeRequestToOpenAI(WithOptions)`（`provider/claude_to_openai.go:166-358`）：tool_result → `role:"tool"`（仅文本）+ 伴随 user 文本；`reasoning_content` 仅在 `PreserveMessageReasoningContent` 时；thinking budget → `reasoning_effort`（`<4096 low, <16384 medium, else high`，`:333-340`）；流式时注入 `stream_options.include_usage:true`；system 经 `stripCchFromBillingHeader`。
  - 流式：`streamResponseClaude2OpenAI`（`claude.go:871-1046`）arguments 增量输出，但 **`tool_calls[].index` 直接用 Claude content block index**（`:911-933`、`:942-958`，前面有 thinking/text 块时索引不连续）；`thinking_delta` → `delta.reasoning`；**error 事件 → 「Unexpected response type」返回 nil（`:1042-1045`）**；`ConvertOpenAIStreamResponseToClaude`（`claude_to_openai.go:432-554` + `buildClaudeStreamResponse :570-1053`）reasoning → thinking 块实时 `thinking_delta`，活动工具参数增量 `input_json_delta`（`:915-926`），finish_reason 缓存到 usage 到达时合并发 `message_delta`；**unmarshal 失败即 `continue`（`:538-541`），流中 error 被丢弃**。
  - usage：非流式 `prompt_tokens = input_tokens`，**未加 cache tokens**（`claude.go:842-848`）；`computeClaudeInputTokens :367-378` 做了修正。
- 耦合程度：高。`frameSSEEvents(ctx wrapper.HttpContext, key string, chunk []byte, isLastChunk bool)`（`sse_framing.go:45`）把 SSE 分帧状态挂在 wasm-go 的 `HttpContext` 上；`go.mod:9-11` 有 `replace github.com/alibaba/higress/plugins/wasm-go/pkg/pathutil => ../../pkg/pathutil`、`…/jsonbody => ../../pkg/jsonbody`，**不能作为依赖 import**；依赖 `higress-group/proxy-wasm-go-sdk`、`wasm-go v1.2.1`、gjson/sjson。
- 许可证：Apache-2.0（`LICENSE:1-3`），允许复制，需保留许可证与 NOTICE（如有）。

### 3.3 Bifrost（Apache-2.0）

- 有什么：`core/schemas` 统一 schema（`BifrostRequest :860` 含约 50 种请求类型；`BifrostChatRequest`、`ChatParameters`、`ChatReasoning`、`ChatReasoningDetails{Signature, Data}`、`CacheControl{Type, TTL, Scope}`、`ExtraParams`）；`core/providers/anthropic`（anthropic.go 3,667、chat.go 2,400、requestbuilder.go 1,015、responses.go 11,990、types.go 2,548、utils.go 5,524…）与 `core/providers/openai`（openai.go 8,860、chat.go 840、types.go 1,920…）各自与统一结构互转；`utils.go:1081-1117` 按 provider 能力剥离 `context_management`，`:3116` 处理 `redacted_thinking`。
- 耦合程度：极高。provider 包直接依赖 `schemas.BifrostContext`、fasthttp 客户端、key pool、AWS/Azure SDK；`core/go.mod` go 1.27.4。抽不出「纯转换函数」。
- 许可证：Apache-2.0（`LICENSE:1-3`），法律上允许复制，但 12 万行的两 provider 目录没有可独立抽取的边界；结论是不可复制、不可作为库、只能整体采用（否决）。

### 3.4 RelayKit（new-api）：有什么与许可证后果

- 有什么：独立 Go 模块 `github.com/QuantumNous/new-api/relaykit`（v0.3.9，2026-11-27；Go ≥ 1.25.1）。目录：`dto/`（claude.go 743、openai_request.go 1,348、openai_response.go 675、usage_merge.go 355、error.go 93）、`relayconvert/`（request_registry.go 530、response_registry.go 1,322、text_converter_registry.go 378、request_compat.go 86、response_compat.go 210）、`convmeta/`（meta.go 336、options.go 132）、`internal/claude_messages/`（to_oai_chat_req.go 347、to_oai_chat_resp.go 583）、`internal/oai_chat/`（to_claude_messages_req.go 364、to_claude_messages_resp.go 504）、`internal/shared/claude/`（reasoning 199、usage 52、schema 198、media 63、tool_choice 46）、`internal/toolconv/`（decode 1,133、encode 1,710、response 515、response_artifacts 816）、`reasoning/`（claude 497、intent 688、suffix 293）、`kitutil/json.go 161`、`reasonmap/reasonmap.go 46`；golden 快照 `relayconvert/testdata/golden/{request,response,stream}/*.golden.json`（如 `openai_to_claude`、`claude_to_openai`、`stream/claude_to_openai` 181 行）。
- 公开 API 与宿主边界清晰：HTTP 收发、SSE 读写、鉴权、计费由宿主完成；`FinalizeStreamResponse` 保证终止事件；`Diagnostics` + `ToolLossPolicy` 把损耗显式化；`reasonmap`：`pause_turn → length`、`refusal → content_filter`、`content_filter → refusal`、其余原样（`reasonmap.go:1-46`）。
- 已知损失：Claude → OpenAI 请求侧不映射 thinking 块（`to_oai_chat_req.go` grep `thinking` 仅 `:84-90` 的尾缀逻辑）；`signature_delta` → `"\n"`（`to_oai_chat_resp.go:88`）；OpenAI → Claude 合成 thinking 无签名；多模态需宿主 `SetMediaResolver`。
- **许可证后果**：AGPL-3.0 是强 copyleft，Go 静态链接构成衍生作品——只要 TGW 依赖 RelayKit，整个 TGW 必须按 AGPL-3.0 授权并提供源码（通过网络提供服务也触发）；Section 7 附加条款主要约束修改版 UI 的署名与链接，对仅链接库的宿主影响有限，但「不得误表来源」等仍适用。因此：
  - 「复制 RelayKit 代码进 TGW」与「直接依赖」在法律上后果相同，都使 TGW 整体 AGPL 化；
  - 若 TGW 只在个人本机使用、不对外分发，义务实际不触发，但一旦开源/分发就被锁定；
  - 对比之下 CPA 的 MIT 没有这些约束。

---

## 4. 推荐、需自写部分、测试建议、否决理由

### 4.1 推荐

**主方案：直接依赖 `github.com/router-for-me/CLIProxyAPI/v8/sdk/translator/builtin`（钉死到具体 tag，如 v8.1.15），在 TGW 内用一层窄接口包起来。**

理由：
1. 它是唯一同时满足 MIT、双向、流式、可直接 import 的模块（§1 表）。任务原以为「转换器在 internal 里不能 import」，实际 `sdk/translator/builtin` 就是为 SDK 使用者提供的入口（`builtin.go:1`）。
2. 原始 JSON 进出（`[]byte` → `[][]byte`）与 TGW「同协议透传、异协议转换」的设计天然契合：`TranslateStream` 查不到转换器即原样回退，透传路径不需要单独分支。
3. 维护活跃度与真实使用量远超其他候选（近逐日发版、5.5 万 stars、Claude Code / Codex 等客户端长期打磨出的兼容细节，如 `:52-56`、`:355-360`、`:491-561`）。
4. 复制/移植（3.3k 核心行 + 约 2–3k 辅助行 + moego）维护成本接近自研，与「复用第三方库」的决策相悖；而直接 import 可以随时升级。

**接入方式（TGW 侧）**：
- 入口：`builtin.Registry()` 或包级 `sdktranslator.TranslateRequest / TranslateStream / TranslateNonStream`；格式常量 `sdktranslator.FormatOpenAI`、`FormatClaude`；`from` = 入站、`to` = 上游。
- 每条流新建 `param := any(nil)`，由转换器内部持有状态（已发 `content_block_start`、累积的 tool 参数等），流结束即丢弃；不要跨请求复用。
- 用 `Pipeline`（`pipeline.go:44-91`）挂 TGW 自己的中间件（鉴权后的模型名改写、usage 记账），避免把宿主逻辑混进转换器。
- Go 工具链 ≥ 1.26.10；`go.mod` 会多出 gin/logrus/moego/uuid，接受即可（gin 只因 `internal/util/header_helpers.go` 被链接，TGW 不必使用它）。

**备选：若 TGW 明确接受 AGPL-3.0（或仅个人本机使用且永不分发），RelayKit 是 API 设计更好的「转换库」**：类型化 DTO、`FinalizeStreamResponse`、`Diagnostics`/`ToolLossPolicy`、golden 测试、增量 tool 参数、轻依赖。代价是许可证锁定与 v0.x API 变动。决策点是许可证，不是技术。

**触发降级到「复制/移植 CPA 代码」的条件**：gin/Go 1.26.10 等传递依赖不可接受；或需要修改转换器内部行为（如增量 tool 参数、流中 error 处理）而不愿向上游提 PR。此时按 §3.1 清单带走约 5–6k 行，替换 `registry.LookupModelInfo`，剔除 `header_helpers.go` 与 fallback 扩展，保留 MIT 版权声明。

### 4.2 无论选哪条路都需要自己补写的部分

1. **SSE 读写与分帧**：CPA 的 `TranslateStream` 以「单条 `data:` 行（可带 `event:` 行）」为单位输入、输出 `[][]byte`（每项是一条完整 SSE 事件）；跨 TCP chunk 的半包、CRLF/LF、`event:` 与 `data:` 的配对、Anthropic 的 `ping` 保活透传由 TGW 自己处理。RelayKit 同样把 SSE 读写留给宿主。
2. **流中错误传播**：OpenAI → Claude 方向 CPA 忽略 `data: {"error":…}`（§3.1 第 3 条），TGW 需在上游流层检测错误体，自行合成 `event: error` 并终止，而不是等 `[DONE]`。
3. **HTTP 层错误映射**：两协议的非 2xx 错误体格式不同（`{"error":{…}}` 字段名不同），转换器只处理成功响应；需自写错误体转换与状态码透传策略。
4. **thinking signature 策略**：Claude → OpenAI 方向 `signature_delta` 被丢弃、OpenAI → Claude 方向合成块无签名。多轮对话回传给 Claude 上游时，缺失签名可能导致上游拒绝 thinking 块——需决定「丢弃历史 thinking」或「把签名存入非标准字段（如 `delta.reasoning_signature`，Higress 的做法）再回填」。
5. **模型能力表**：`reasoning_effort` 是否走 `adaptive`/`output_config.effort` 取决于 `registry.LookupModelInfo` 命中内置静态表（`claude_openai_request.go:68-70`），外部无法注册；TGW 自有模型别名需在进入转换器前映射为上游真实模型名，或接受退回 `budget_tokens` 路径。
6. **`max_tokens` 默认值**：CPA 默认 32,000（fable 64,000）；Claude Code 等客户端通常自带，但 OpenAI 客户端常缺省，需结合 TGW 的模型配置决定是否前置补齐。
7. **计费口径**：CPA 把 cache 写入/读取计入 `prompt_tokens` 并另给 `cache_write_tokens`、`cached_creation_tokens`；TGW 的用量统计要决定采用哪一组字段（deep-07 §3 已列两种口径）。
8. **attribution 剥离是否需要**：CPA 会删掉 `x-anthropic-billing-header:` 文本；若 TGW 的上游是官方 Anthropic 且希望保持 Claude Code 行为一致，需评估影响。
9. **测试样本与回归基线**（见 4.3）。

### 4.3 测试建议

1. **固定样本双向对照（golden）**：为每个方向各建三类样本——请求 JSON、非流式响应 JSON、流式 SSE 事件序列（逐事件一行一个文件或 JSON 数组）。样本来源：Anthropic / OpenAI 官方文档示例 + 真实抓包 + CPA 与 RelayKit 自带测试里的 edge case（`claude_openai_stop_reasons_test.go`、`claude_openai_file_test.go`、`claude_openai_compat_test.go`、Higress `streaming_matrix_test.go`、RelayKit `relayconvert/testdata/golden/`）。断言：请求转换输出逐字段相等；流式输出按 chunk 序列比较，usage 聚合与 finish_reason 单独断言。
2. **双向回环**：对 tool_calls 样本做「OpenAI → Claude → OpenAI」与「Claude → OpenAI → Claude」回环，断言拼接后的 arguments JSON 等价（`util.FixJSON` 类修补可能改写内容）。
3. **SDK 消费测试**：用 `openai/openai-go` 与 `anthropics/anthropic-sdk-go` 作为客户端解析转换后的 SSE，保证官方 SDK 不报错（比逐字节比对更贴近真实客户端）。
4. **分帧与异常**：SSE 事件在任意字节处切断、CRLF 混用、`ping` 交错、流中 `error`、上游中途断连、`[DONE]` 缺失——每种都断言下游收到合法终止事件。
5. **实现对照**：同一批样本同时喂 CPA 与 RelayKit（仅测试期引入，不进生产二进制），把差异记录成「已知损失清单」，作为 deep-07 §3 的 Go 实现版补充；升级 CPA 版本时重跑，捕捉行为漂移。
6. **端到端**：本地起两个 mock 上游（一个 OpenAI 形态、一个 Anthropic 形态），Claude Code 指向 OpenAI mock、OpenAI 客户端指向 Anthropic mock，跑一轮带工具调用的多轮对话。

### 4.4 否决清单

| 候选 | 否决理由 |
| --- | --- |
| RelayKit 作为主方案 | AGPL-3.0 传染（§3.4）；技术上是最佳「库」形态，故保留为备选 |
| Bifrost | 不是转换库而是完整引擎；两 provider 目录 12 万行与 fasthttp/AWS/Azure SDK 耦合，无独立边界；依赖极重 |
| Higress ai-proxy | wasm-go 宿主耦合（`HttpContext` 持有分帧状态）、go.mod 本地 `replace` 不可 import；损失更多（system 只留最后一条、tool_calls index 用 block index、usage 不含 cache、流中 error 丢弃、file 块形态非法） |
| Eino / eino-ext、langchaingo | 客户端框架/SDK 抽象，无 OpenAI 线协议入站解析与出站编码；langchaingo 一年多无 release |
| anthropify、anthropic-to-openai-go | 各只覆盖一个方向，且都是发 HTTP 的客户端库或 http.Handler，不是双向纯转换 |
| llm-api-converter | 无许可证（默认保留所有权利），且是 GOST 插件 |
| glide、aiproxy | 前者两年多无提交；后者是无 tag 的单体网关，adaptor 与宿主耦合 |

---

## 5. 未核实项

- `proxy.golang.org` 对 `maximhq/bifrost/core`、`cloudwego/eino-ext`、`tmc/langchaingo`、`QuantumNous/new-api/relaykit`、`router-for-me/CLIProxyAPI/v8` 的 `@latest` 因 webReader -500 未取到；bifrost core 的精确最新 tag、eino-ext 各组件最新版本只拿到间接证据（pkg.go.dev 日期、GitHub release changelog）。
- Higress 仓库的最新版本（本地 `VERSION` v2.2.6 未与线上核对）；pkg.go.dev 不收录该 ai-proxy 模块（本地 `replace`）。
- `github.com/MoeForge/moego` 的许可证（CPA 与 RelayKit 都依赖它；复制 CPA 代码若保留 ojson 需核对）。
  - 2026-12-05 复核：GitHub API 显示该仓库许可证为 MIT（`MoeForge/moego`，未归档）。同次复核确认 CLIProxyAPI 最新发布为 v8.1.15（2026-12-04），其 `go.mod` 声明 `go 1.26.10`，公开入口 `sdk/translator/builtin/builtin.go` 导出 `Registry()` 与 `Pipeline()`。
- `github.com/cloudwego/eino-ext` 各子模块的许可证文件（pkg.go.dev 显示 `None detected`；任务给定 Apache-2.0）。
- `ginuerzh/llm-api-converter` 的流式实现细节与仓库内是否另有 LICENSE 文件（pkg.go.dev 未检测到）；`EinStack/glide` 与 `labring/aiproxy` 的转换覆盖范围未读源码。
- CPA `sdk/translator` 是否有公开的 API 稳定性承诺（未找到文档）；Go 1.26.10 工具链对 TGW 构建环境的要求需在实施时确认。
- CPA 编译闭包的精确二进制体积与编译耗时（任务禁止构建，未测）。
- eino-ext 是否存在未在 `components/model` 目录下、可做 OpenAI Chat Completions 入站解析的组件（未逐页核对）。

## 6. 实施核实（2026-12-05）

任务 T019、T053 至 T057 实施时得到的事实，补上第 5 节里当时无法核实的两项。

**依赖与构建**（第 5 节「编译闭包的精确二进制体积与编译耗时」「Go 工具链要求」）：

- `go get github.com/router-for-me/CLIProxyAPI/v8@v8.1.15` 经 goproxy.cn 拉取成功；在 Go 1.26.11 下 `go build ./...` 通过。
- `go mod tidy` 后 `go.mod` 只直接声明这一个模块，其余是它的传递依赖。
- 可执行文件用 `-ldflags "-s -w"` 构建后约 27 MB（含内嵌的看板静态文件约 1.7 MB）。没有触发 D-4 的降级条件。

**API 的实际形态**（以 v8.1.15 的 `sdk/translator` 为准，TGW 只用这三个函数）：

| 用途 | 函数 | 参数方向 |
| --- | --- | --- |
| 请求转换 | `TranslateRequestByFormatName(from, to, model, body, stream)` | `from` 是入站协议，`to` 是上游协议 |
| 非流式响应转换 | `TranslateNonStreamByFormatName(ctx, from, to, model, origReq, translatedReq, body, &state)` | **相反**：`from` 是上游协议，`to` 是入站协议 |
| 流式响应转换 | `TranslateStreamByFormatName(ctx, from, to, model, origReq, translatedReq, rawLine, &state)` | **相反**：同上 |

- 响应方向之所以相反：该库的注册表按「客户端格式 → 上游格式」登记响应转换器，执行器内部以 `(上游格式, 客户端格式)` 调用它。
  可用性查询是 `HasRequestTransformerByFormatName(from, to)`。格式名用 `sdk.FormatOpenAI` 与 `sdk.FormatClaude`。
- 流转换的输入是**带 `data: ` 前缀的原始 SSE 行**，不是裸 JSON；单条输入可能产出零条、一条或多条输出，调用方要循环取尽。
- 每条流必须使用一个新的 `state`（初值 `nil`），转换器在它里面累积状态。
- `max_tokens` 的缺省值**由转换库自己补**：OpenAI 请求不带 `max_tokens` 时，转出的 Anthropic 请求里是 `max_tokens: 32000`；
  `max_completion_tokens` 会换算成 `max_tokens`。TGW 没有再前置补齐（第 4.2 节第 6 项），所以上游模型的输出上限小于 32000 时会返回 400，
  这一点写在 README 的「已知限制」里；`internal/convert/convert_test.go` 的 TestMaxTokensDefaults 固定了这个默认值。
- 请求字段的映射在 v8.1.15 里实测（`TestKnownConversionLosses`）：OpenAI → Anthropic 时 `temperature` 被丢弃（第 2.1 节的「未映射」属实），
  `top_p`、`stop`（变成 `stop_sequences`）、system、`max_tokens` 都有；Anthropic → OpenAI 时 `temperature` 保留。
  转换器还会在 Anthropic 请求里补一个 `metadata.user_id`（由原始请求算出的哈希）。
- 转换库**不采用传入的 model 名**写回响应：响应里的 `model` 需要网关自己改写成 token group 的模型名（规格 FR-006）。
- 跨协议的流式请求要给上游补 `stream_options.include_usage` 才能取到用量；转换后的数据段里只含用量的那一条要剔除，不发给调用方。

**由此自写的部分**（第 4.2 节列的清单，落在 `internal/gateway/forward.go` 与 `internal/convert/convert.go`）：
模型名改写、用量数据段的注入与剔除、非 2xx 响应体的格式转换、上游流里出现错误体时合成入站协议的错误事件，
以及「同协议成员优先」的选路规则。

## 来源

- 本地源码：`d:/code/TGW/.research-scratch/repos/{cliproxyapi,higress,bifrost,new-api}`（路径与行号见正文）。
- pkg.go.dev：[relaykit](https://pkg.go.dev/github.com/QuantumNous/new-api/relaykit)（及 `?tab=versions`）、[CLIProxyAPI/v8 versions](https://pkg.go.dev/github.com/router-for-me/CLIProxyAPI/v8?tab=versions)、[bifrost/core versions](https://pkg.go.dev/github.com/maximhq/bifrost/core?tab=versions)、[eino/components/model](https://pkg.go.dev/github.com/cloudwego/eino/components/model)、[eino-ext/components/model/openai](https://pkg.go.dev/github.com/cloudwego/eino-ext/components/model/openai)、[eino-ext/components/model/claude](https://pkg.go.dev/github.com/cloudwego/eino-ext/components/model/claude)、[langchaingo versions](https://pkg.go.dev/github.com/tmc/langchaingo?tab=versions)、[langchaingo/llms/anthropic](https://pkg.go.dev/github.com/tmc/langchaingo/llms/anthropic)、[anthropic-to-openai-go](https://pkg.go.dev/github.com/shaharia-lab/anthropic-to-openai-go)、[anthropify](https://pkg.go.dev/github.com/pejash666/anthropify)、[llm-api-converter](https://pkg.go.dev/github.com/ginuerzh/llm-api-converter)、[aiproxy/core](https://pkg.go.dev/github.com/labring/aiproxy/core)。
- Go module proxy：[cloudwego/eino @latest](https://proxy.golang.org/github.com/cloudwego/eino/@latest)。
- GitHub API（5 次）：`repos/router-for-me/CLIProxyAPI`、`repos/EinStack/glide`、`repos/maximhq/bifrost/releases/latest`、`repos/cloudwego/eino-ext/releases/latest`、`repos/labring/aiproxy`（失败）。
- WebSearch：「golang library convert OpenAI chat completions to Anthropic messages request response streaming bidirectional proxy」（结果摘要仅用于发现候选，事实以 pkg.go.dev 为准）。
