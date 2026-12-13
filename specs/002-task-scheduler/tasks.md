# Tasks: 长任务调度平台——把 agent 当作可调度的执行单元

**Input**: Design documents from `/specs/002-task-scheduler/`

**Prerequisites**: [plan.md](plan.md)（必需）、[spec.md](spec.md)（必需，用户故事）、[data-model.md](data-model.md)（必需，状态机与让路规则）、[contracts/](contracts/)（必需）、[research/](research/)（agent 的实测依据）

**Tests**: 包含测试任务。让路规则、额度判定、重启恢复是整个功能里最容易出错的部分，所以这三块都先写测试、确认失败后再实现。

**Organization**: 任务按用户故事分组。Phase 1 是对真实 agent 的两项验证（已完成），结论改变了后面的做法，所以排在最前面；Phase 2b 是它带出来的一组网关任务（`/v1/responses`），不属于任何用户故事，单独成组。

## Format: `[ID] [P?] [Story] Description`

- **[P]**: 可以并行执行（改动的文件互不重叠，且不依赖未完成的任务）
- **[Story]**: 任务所属的用户故事（US1 到 US5，对应 spec.md）
- 每条任务都写明文件路径
- 编号从 T101 起，接续 v0.1 的 T001 到 T095

## Path Conventions

- 后端：`cmd/tgw/`、`internal/<包>/`，单元测试与被测代码同目录（`*_test.go`）
- 集成测试：`tests/integration/`；端到端演练：`tests/drill/`
- 看板：`web/src/`；组件测试 `web/src/**/*.test.tsx`；端到端 `web/e2e/`
- 假 agent：`tools/fakeagent/`（假上游沿用 v0.1 的 `tools/fakeupstream/`）

路径以 plan.md 的 Project Structure 为准。

---

## Phase 1: 对真实 agent 的验证（阻塞性前置）

**Purpose**: plan.md 里有两项设计依赖真实 agent 的行为。它们的结论决定后面怎么实现，所以排在一切之前。**两项都已于 2026-12-12 完成，结论都成立**（research 第 7.1、8 节）。

**⚠ CRITICAL**: 这两项没有结论之前不要开始 Phase 3 及之后的实现。结论写回 research/2026-12-11-probe.md。T102 带来一项范围变更（网关新增 `/v1/responses`），对应的任务在 Phase 2b。

- [x] T101 验证 Claude Code 的自定义请求头、事件结构与子 agent 模型：按 research/2026-12-11-probe.md 第 7 节记录的步骤，用隔离的 `CLAUDE_CONFIG_DIR` 加一个只记录请求头的本地假接收端（不触碰真实上游）运行 `claude -p … --output-format stream-json --verbose --dangerously-skip-permissions`，确认 (a) 设置 `ANTHROPIC_CUSTOM_HEADERS="X-TGW-Task-Run: <值>"` 后每个请求都带这个请求头；(b) 该变量多行写法（同时带多个请求头）是否被接受；(c) 首个 `system/init` 事件里会话标识的字段名；(d) 子 agent（`Agent` 工具）发起的请求是否也带这个请求头；(e) 设置 `CLAUDE_CODE_SUBAGENT_MODEL=<名 B>`、`ANTHROPIC_MODEL=<名 A>` 后，子 agent 的请求 `body.model` 是名 B、父 agent 的是名 A；(f) 父、子 agent 的请求带的是不是同一个 `Authorization`（同一个 Key）。把结果写进 research 第 7 节。(a) 不成立时在 plan.md 第 5 节把降级方案改为主方案，再继续；(e) 不成立时按 spec.md Assumptions 的降级方案修订 FR-146 与 SC-116（agent 页标注不支持子 agent 配置），再继续
  **已完成（2026-12-12，本机 Claude Code 2.1.325）**：六项全部成立，结论与证据见 research 第 7.1 节；请求头方案定案，不需要降级方案，FR-146 与 SC-116 不变。附带的三个事实：派生工具叫 `Agent`（不是 `Task`）；子 agent 的请求多一个请求头 `x-claude-code-agent-id`；子 agent 请求的 `metadata.user_id` 里是父会话的标识。另一个教训：上游发完流式事件后不终止响应体时，agent 不报错也不结束（等到 300 秒空闲超时），所以假 agent 与假上游模拟流时必须发结束块，最长运行时长（FR-122）必须真正起作用
- [x] T102 验证 Codex 的非交互模式：确认 `codex exec`（或等价子命令）的无人值守执行方式、如何指向自定义接口地址与 Key、如何续接会话、如何附加自定义请求头、结构化输出里会话标识的位置。能确认的写进 research 第 2、4 节；确认不了的，在 spec.md 的 Assumptions 把 v0.2 首批适配范围改为只有 Claude Code，并把 FR-103 的「至少认识两种」改为「认识 Claude Code，Codex 能扫到但标为暂不可启用」
  **已完成（2026-12-12，本机 codex-cli 0.166.0）**：验证项全部成立，结论与证据见 research 第 2.1、4、5.1、8 节——`codex exec --json`；自定义 provider（`model_provider`、`base_url`、`env_key`，全部经 `-c` 传入、不写配置文件）；续接用 `codex exec resume <thread_id>`；会话标识在 `--json` 第一行的 `thread.started.thread_id`；执行标识用 `env_http_headers = {"X-TGW-Task-Run" = "<环境变量名>"}`。**但发现一个验证范围之外的障碍**：Codex 只讲 Responses API（`wire_api` 只有 `responses` 一个取值），而网关没有 `/v1/responses` 端点。转换库 v8.1.15 已有 `openai-response → openai/claude` 两个方向的转换器（请求侧用 Codex 的真实请求体验证，响应侧用 v0.1 的固定流样本验证，research 第 8.4 节）。**用户已决定（2026-12-12）：v0.2 新增这个端点**，规格 FR-147、FR-148，设计 plan.md 第 12 节，任务见 Phase 2b
  **影响适配器的四个事实**（research 第 8.3 节）：`--json` 里会有 `type: "error"` 的条目而执行成功（模型不在 Codex 内嵌目录里），判成败要看最后一行是不是 `turn.failed`；配置错误时退出码是 0，没有 `turn.completed` 事件要按失败处理；没给提示词时它读标准输入，子进程的标准输入要接到空输入；上游不终止响应体时它以 `turn.failed` 失败（不像 Claude Code 那样挂住）

**Checkpoint**: research 第 7 节有 T101 的六个结论；plan.md 第 5、8 节与实现一致（要么请求头方案，要么降级方案）；子 agent 模型变量的结论已反映到 spec.md 的 FR-146（成立则不变，不成立则按降级方案修订）
**进展（2026-12-12）**：T101 已完成，六项全部成立；research 第 7.1 节有结论，plan.md 第 5、8 节与风险表已按请求头方案更新，spec.md 的 Status 与 Assumptions 已标注「已实测成立」，FR-146 不变。
**T102 已完成，验证项全部成立**（research 第 8 节）。它暴露的障碍——网关缺少 `/v1/responses`——**用户已决定在 v0.2 补上**：
规格 FR-147、FR-148，设计 plan.md 第 12 节，契约 contracts/gateway-responses.md，任务在 Phase 2b（T167 起）。
因此 Codex 在 v0.2 可以被启用（FR-103 不变），T115 的「只登记、不启用」作废。附带的两项设计修正已写进 plan.md 第 6 节与 data-model.md 第 4 节：
agent 退出码 0 还要看它是否报告完成；Codex 不支持子 agent 配置（`subagent_unsupported`）。

---

## Phase 2: Foundational（阻塞性前置）

**Purpose**: 调度器、执行器、agent 适配、命令行都要依赖的基础设施

**⚠ CRITICAL**: 这个阶段完成之前不能开始任何用户故事

- [x] T103 [P] 领域模型：`internal/model/task.go`（`TaskState`、`TaskPriority`、`RunEndReason`、`QuotaKind` 的枚举常量；`Task`、`TaskRun`、`TaskEvent`、`AgentProfile`、`AgentTier`（`tier = main | subagent`、`token_group_id`，data-model.md 2.2b）、`ScheduleSettings` 结构体，字段逐个来自 data-model.md 第 2 节）与 `internal/model/task_validate.go`（校验规则逐条来自 data-model.md 第 6 节，含「两档的 `token_group_id` 不能相同」与「Key 绑定的组恰好等于各档 `token_group_id` 的集合」）及 `task_test.go`、`task_validate_test.go`
- [x] T104 [P] 调度设置的默认值：`internal/model/schedule_defaults.go`（`maxConcurrent = 3`、`retryIntervalMs = 1 800 000`、`quotaWaitMaxMs = 43 200 000`、`lowMaxWaitMs = 3 600 000`、`workdirExclusive = true`、`pauseAll = false`、默认提示词模板全文来自 data-model.md 第 9 节、`scanPaths` 的内置常见安装位置）及测试（默认模板包含 spec FR-128 的六个要件）
- [x] T105 迁移 `internal/store/migrations/004_tasks.sql`：`agent_profiles`（含 `key_secret_ct`、`key_secret_nonce`）、`agent_tiers`（主键 `agent_id + tier`，`tier` 限 `main`/`subagent`，`token_group_id` 外键，data-model.md 2.2b）、`tasks`、`task_runs`、`task_events` 五张表与索引（data-model.md 第 2 节逐列）；`ALTER TABLE calls ADD COLUMN task_run_id TEXT` 与索引 `idx_calls_task_run`；扩展 `internal/store/migrate003_test.go` 的做法写 `migrate004_test.go`（从 003 升级后旧数据完整、`calls` 旧行的 `task_run_id` 为 NULL）
- [x] T106 实体的读写：`internal/store/agents.go`（agent 定义的增删改查；`key_secret` 用 `internal/crypto` 的 `Seal`/`Open`，AAD 为 `"agent-key:" + id`；**`agent_tiers` 的读写**：`TiersOf(agent)`、`SetTierTx`、`DeleteTierTx`，与 `key_groups` 的增删在同一个事务里）、`internal/store/tasks.go`（任务的增删改查；**`TransitionTx`：状态迁移、对应字段修改、`task_events` 插入在同一个事务里**；`task_runs` 的创建与结束）、`internal/store/tasks_list.go`（列表筛选与排序，终态超过 24 小时的默认排除）及各自的 `_test.go`（每个状态迁移行至少一个用例，时长累加的断言精确到毫秒）
- [x] T107 调度设置的存取：扩展 `internal/store/settings.go`（新增键 `schedule`，`GetSettings` 读出、`setSettingsTx` 写入）与 `internal/model/settings.go`（`Settings` 结构体加 `Schedule` 字段）；校验「`quotaWaitMaxMs ≥ retryIntervalMs × 2`」；及测试
- [x] T108 agent 的 Key 留存与换组：扩展 `internal/store/keys.go`（创建对外 Key 的函数增加一个「同时返回明文」的内部变体，仅供 agent 启用时调用；**`ReplaceKeyGroupsTx`：整体替换一个 Key 绑定的 token group 集合**）与 `internal/store/agents.go` 的 `SetKeySecret`/`ClearKeySecret`。测试：「停用后密文被清除」「密文不能被挪到另一个 agent 上解密」（AAD 绑定）；**换组不换 Key**：`SetTierTx` 之后 `issued_keys` 的行不变、`key_groups` 恰好等于各档 `token_group_id` 的集合（不多不少）——覆盖启用（只绑主配置）、设置子 agent 配置（加一个组）、换子 agent 配置的组（一减一加）、清除子 agent 配置（减一个组）、换主配置的组（旧组若仍是子 agent 配置的组则保留）五种情形
- [x] T109 [P] 假 agent `tools/fakeagent/main.go`：一个按脚本行动的命令行程序。参数 `--script <json>`；脚本的每一步是 `{"call": N, "exit": 0, "sleepMs": 0, "print": "…", "session": "…"}` 之一：`call` 表示用环境变量里的接入地址与 Key 调用网关 N 次（带 `X-TGW-Task-Run` 请求头，值取自 `ANTHROPIC_CUSTOM_HEADERS` 或参数；模型名取自 `ANTHROPIC_MODEL`，或用 `"model"` 字段指定，便于模拟子 agent 用另一个模型名——T137 的 SC-116 演练用）、`exit` 表示以该退出码结束、`sleepMs` 表示等待、`print` 表示向标准输出打印一行（可用来模拟 Claude Code 的 `system/init` 事件以输出会话标识）、`session` 表示把会话标识写进输出。**调用网关得到的流式响应必须读到响应体结束**（读到 EOF 才算这次调用完成），不要模仿 T101 探测时遇到的「上游不终止响应体、agent 挂到空闲超时」的情形。另支持 `--resume-check <file>`：文件存在就打印「resumed」。**完成标志**（plan.md 第 6 节）：脚本可指定 `"report": "done"` 或 `"report": "none"`——`done` 表示在输出流里模仿 agent 自己的完成标志（按 `--kind claude-code` 打印一行 `{"type":"result","subtype":"success","is_error":false,…}`，按 `--kind codex` 打印一行 `{"type":"turn.completed",…}`；`--kind` 默认 `claude-code`），`none` 表示什么都不打印；**默认是 `done`**，这样「退出码 0 且报告完成」是常态，`"report":"none"` 加 `exit 0` 用来模拟「退出码 0 却没做成」（Codex 配置错误的那种）。另支持 `"report":"failed"` 打印失败标志（`is_error: true` / `turn.failed`）。配套单元测试
- [x] T110 [P] 进程启动与终止的平台实现：`internal/taskexec/proc_windows.go`（`CreateProcess` 挂进 Job Object，终止时结束整个 Job）与 `internal/taskexec/proc_other.go`（进程组，终止时 `kill(-pgid)`）；统一接口 `Start(ctx, spec) (Process, error)`，`spec` 含可执行文件、参数、工作目录、环境变量；`Process` 提供 `Wait() (exitCode int, err error)`、`Terminate()`、标准输出管道。测试：假 agent 启动一个长 sleep 的子进程，终止后子进程不残留

**Checkpoint**: `go test ./...` 通过；`004_tasks.sql` 能从 v0.1 的数据库升级；假 agent 能按脚本调用网关并以指定退出码结束；换组五种情形后 Key 绑定的不变式都成立

---

## Phase 2b: 网关的 /v1/responses 入站端点（阻塞性前置，T102 带来的范围变更）

**Purpose**: Codex 只讲 OpenAI 的 Responses API。这一组任务给 v0.1 的网关加上 `POST /v1/responses`，让 Codex 能经 TGW 调用上游。
设计见 plan.md 第 12 节，接口约定见 contracts/gateway-responses.md，规格 FR-147、FR-148。

**与 Phase 2 的关系**：这一组只依赖 v0.1 已有的网关与转换层，**不依赖** Phase 2 的调度器、执行器与假 agent，两者可以并行；
但必须先于 Codex 适配器的端到端验证（T176、T163）。它改的是网关核心，所以单独成组、先写测试。

**⚠ CRITICAL**: 入站协议 `responses` 只进三个地方——`pick`（同协议优先）、`forward`（转换）、`WriteError`（错误体）。不要去改鉴权、阈值、选路、切换、健康判定与调用记录，它们不看入站协议。

### Tests for /v1/responses ⚠ 先写测试，确认失败后再实现

- [x] T167 [P] 转换层的 golden 样本 `internal/convert/testdata/responses_to_claude/` 与 `responses_to_openai/`：入站请求用 Codex 的真实请求体（research 第 8 节；从 `.research-scratch/probe-t102/m2.jsonl.body1.json` 整理成固定样本，去掉本机路径），上游的流与非流式响应复用 v0.1 留下的固定样本（`openai_to_claude/`、`claude_to_openai/` 里的 `stream-text`、`stream-tool-use`/`stream-tool-calls`、`response-text`、`response-tool-*`）。扩展 `internal/convert/golden_test.go` 跑这两个方向：请求（`model`、`stream`、工具定义不丢；`namespace` 工具被展平、`developer` 角色保留）、流式（每项是完整的 `event:`/`data:` 帧；最后一个事件是 `response.completed`；`response.usage` 与上游样本一致；工具调用产出 `function_call_arguments.delta`/`.done` 与 `output_item.done`）、非流式（模型名仍是上游的——由网关的 `renameModel` 换掉，样本如实记录）。样本里 `created_at` 一类现造的字段按既有做法归零
- [x] T168 [P] 用官方 SDK 消费转换结果 `internal/convert/sdk_consume_test.go` 扩展：用 `openai-go` 的 `ssestream.NewStream[responses.ResponseStreamEventUnion]`（仓库里已有 v1.12.0，只被测试引用）解析 T167 的流式输出，断言能走到 `response.completed`、文本拼接正确、`function_call` 的 `name`/`arguments`/`call_id` 还原正确、`usage` 非空——字段拼错、事件顺序颠倒这类问题自家的断言看不出来，SDK 的严格解析能看出来（与 T054 同一做法）
- [x] T169 [P] 错误体与结束标记的单元测试 `internal/protocol/sse_test.go` 扩展：`WriteError(w, ProtocolResponses, …)` 对 v0.1 契约 4.2 节的每个错误码各断言一次——状态码、响应头（429/503 的三个可重试头；其余的 `x-should-retry: false`）、响应体是 `{"error":{"message","type","code","param":null}}` 且 `type`/`code` 与 OpenAI 方向相同；`WriteStreamError` 发出 `event: error` 帧且**不含** `response.completed`；`Protocol.Valid()` 对 `responses` 返回假、对 `openai`/`anthropic` 返回真；`store.CreateUpstream` 传 `responses` 被拒绝
- [x] T170 [P] 集成测试 `tests/integration/v2_responses_test.go`（真实转发链路，假上游扮演上游；每条用例断言响应形状**和**调用记录）：(a) OpenAI 上游与 Anthropic 上游各测流式纯文本、流式工具调用、非流式——响应是 Responses 格式、以 `response.completed` 结束、`model` 是 token group 的模型名、调用记录 `inbound_protocol = responses`、`converted = true`、`input_tokens`/`output_tokens` 非空；(b) TGW 的四种错误：无效 Key（401）、模型不存在（404）、Key 阈值（429，带三个响应头）、组内无可用成员（503）——响应体是 Responses 错误体，调用记录的 `outcome`/`error_code` 正确；(c) 上游在首个内容事件之前失败 → 切换到另一个成员，调用方收到的响应完整（宪章 II）；(d) 上游在流中途断开 → 调用方收到 `event: error` 帧、没有 `response.completed`，调用记录 `midstream_failure`；(e) 上游在流里报错（Anthropic 的 `event: error` 与 OpenAI 的 `data: {"error":…}` 各一）→ 已提交时同 (d)，未提交时切换；(f) OpenAI 上游拒绝 `stream_options`（返回 400 且文案含该词）→ TGW 去掉它重发成功，**发往上游的第二个请求体是转换后的请求减去 `stream_options`，不是用原始入站请求体重新构造的**（守住 `forward.go` 那处隐患）；(g) 会话粘滞：带 `session-id` 请求头的两次请求落到同一个成员；不带请求头、只带 `prompt_cache_key` 的也一样；(h) `X-TGW-Task-Run` 请求头被读进调用记录的 `task_run_id`（与 T139 的衔接，T139 未做时先断言网关侧读到了，可后补）；(i) `GET /v1/responses` 返回 405、Responses 错误体

### Implementation for /v1/responses

- [x] T171 协议枚举与转换映射：`internal/model/entity.go` 加 `ProtocolResponses Protocol = "responses"`（注释写明「只用于入站，不能当上游协议」）；`Protocol.Valid()` 的语义收窄为「可作上游协议」（只认 `openai`、`anthropic`），`store/upstreams.go` 的错误文案不变；`internal/convert/convert.go` 的 `format()` 加 `responses → sdk.FormatOpenAIResponse`。及测试（T169 已覆盖 `Valid()`）
- [x] T172 网关路由与入站处理 `internal/gateway/`：(a) `gateway.go` `ServeHTTP` 加 `POST /v1/responses → serve(w, r, model.ProtocolResponses)`，非 POST 时 `WriteError` 用 Responses 格式；(b) `protocol/errors.go` `WriteError` 加第三种错误体（`type`/`code` 用 `e.OpenAI`），`WriteStreamError` 加 `event: error` 帧；(c) `forward.go` `relay.write` 的结束标记按入站协议取（`responses` 看 `response.completed`），`relay.ensureEnd` 对 `responses` 什么都不做；(d) `forward.go` `forward` 里上游拒绝 `stream_options` 后的重试改为对**已转换的请求**删键（新函数 `stripStreamOptions(sent)`），同协议直通也用它，行为与现在等价；(e) `parseMeta` 对 Responses 入站从 `session-id` 请求头或 `prompt_cache_key` 取会话标识，不再落到 `user` 字段。跑 T167 到 T170 全部通过
- [x] T173 [P] 看板的入站协议显示 `web/src/api/types.ts`（`Protocol` 拆成 `InboundProtocol = 'openai' | 'anthropic' | 'responses'` 与 `UpstreamProtocol = 'openai' | 'anthropic'`，`Call.inboundProtocol` 用前者，`Upstream.protocol` 与 `UpstreamInput.protocol` 用后者）、`web/src/lib/labels.ts`（`PROTOCOL_LABEL`/`PROTOCOL_SHORT` 的键改为 `UpstreamProtocol`——上游页的下拉框是用 `Object.keys(PROTOCOL_LABEL)` 生成的，不能出现 `responses`；另加 `INBOUND_PROTOCOL_LABEL`，`responses` 显示「OpenAI Responses」）、`web/src/pages/Calls.tsx` 两处改用 `INBOUND_PROTOCOL_LABEL`、`web/src/pages/Upstreams.tsx` 保持用上游协议的那两个表。扩展 `web/src/pages/__tests__/calls.test.tsx`（入站协议为 `responses` 的调用显示「OpenAI Responses」并带「经过协议转换」标签）与 `upstreams` 的测试（协议下拉框只有两个选项）；`tsc --noEmit` 通过

**Checkpoint**: T167 到 T173 全部通过；`go test ./...`、`npm --prefix web run lint`、`npm --prefix web run test` 通过；用 `curl` 直接向 TGW 的 `/v1/responses` 发一个最小请求（假上游），得到以 `response.completed` 结束的流，调用日志里这条记录显示「OpenAI Responses」。真实 Codex 的端到端验证在 T176（假上游）与 T163（真实上游）

---

## Phase 3: User Story 1 - 找到本机的 agent 并配置好 (P1)

**Goal**: 使用者在看板上点扫描，看到本机能运行的 agent 及其版本与路径；启用后 TGW 为它准备好接入地址与对外 Key，任务可以交给它

**Independent Test**: 在一台装有 Claude Code 与 Codex 的机器上点扫描，列表里出现两者及其版本；分别启用后，用命令行各下发一个最小任务，都被执行并得到结果（Codex 的那一条要等 Phase 2b 完成；在此之前只能验证 Claude Code）

### Tests for US1 ⚠ 先写测试，确认失败后再实现

- [x] T111 [P] [US1] agent 种类登记表的单元测试 `internal/agent/kinds_test.go`：Claude Code 与 Codex 各自的版本命令、候选位置正确；位置列表含 PATH 与至少一个该 agent 的常见安装目录（Windows 与 Unix 各一）
- [x] T112 [P] [US1] 扫描逻辑的单元测试 `internal/agent/scan_test.go`，用一个临时目录放假的可执行文件，覆盖 spec US1 的场景 1 到 4 与 FR-102：能运行的被列出并带版本；运行失败的（退出码非 0）不列出；超时的（5 秒）不列出；只有配置目录、没有可执行文件的不列出；同名的多个候选只列 PATH 顺序里第一个能运行的；Windows 上 npm 的 `.cmd`、无扩展名脚本、`.ps1` 三个文件算同一个安装（去重）
- [x] T113 [P] [US1] Claude Code 适配器的单元测试 `internal/agent/claudecode_test.go`：把一次执行翻译成参数与环境变量，逐项核对 plan.md 第 8 节的表格（`-p`、`--output-format stream-json --verbose`、有会话标识时才带 `--resume`、`--dangerously-skip-permissions`、`CLAUDE_CONFIG_DIR`、`ANTHROPIC_BASE_URL`、`ANTHROPIC_AUTH_TOKEN`、`ANTHROPIC_CUSTOM_HEADERS`）；**父、子两档的模型名**：有子 agent 配置时 `ANTHROPIC_MODEL` 等于主配置组的模型名、`CLAUDE_CODE_SUBAGENT_MODEL` 等于子 agent 配置组的模型名；没有子 agent 配置时**不设** `CLAUDE_CODE_SUBAGENT_MODEL`（否则 agent 会徒劳地尝试派生）；**Key 不出现在命令行参数里，只出现在环境变量里**；工作目录正确。从一段样例输出流里取会话标识（样例固定为 T101 实测到的形状：首个事件 `{"type":"system","subtype":"init",…,"session_id":"<UUID>"}`，取不到会话标识时不报错）。**完成标志**（plan.md 第 6 节）：样例输出以 `{"type":"result","subtype":"success","is_error":false,…}` 结束 → 报告完成；`is_error: true` → 报告失败；没有 `result` 事件 → 未识别（适配器如实报告「未能从输出确认完成」，不猜）
- [x] T174 [P] [US1] Codex 适配器的单元测试 `internal/agent/codexadapter_test.go`：把一次执行翻译成参数与环境变量，逐项核对 plan.md 第 8 节的 Codex 翻译表——`exec --json "<提示词>"`（**提示词作为显式参数**，首次执行没有 `resume`）；有会话标识时是 `exec resume <thread_id> "<提示词>"`；`-c approval_policy="never"`、`-c sandbox_mode="danger-full-access"`、`--skip-git-repo-check`、`-C <工作目录>`；`CODEX_HOME` 指向 `data/agents/<agent名>/config`；`-c model_provider="tgw"`、`-c model="<主配置组模型名>"`、`model_providers.tgw.*` 的 `name`/`base_url`（以 `/v1` 结尾）/`wire_api="responses"`/`requires_openai_auth=false`；`env_key` 指向环境变量名 `TGW_AGENT_KEY`、`env_http_headers` 指向 `X-TGW-Task-Run` 取环境变量 `TGW_AGENT_RUN_ID`；`stream_max_retries=0`、`request_max_retries=0`；**Key 只出现在环境变量 `TGW_AGENT_KEY` 里，不出现在任何 `-c` 参数里**（`-c` 的值会出现在进程命令行里，别的进程看得到）；**子进程的标准输入是一个立即读到 EOF 的空输入**（不继承父进程的标准输入——Codex 没拿到提示词参数时会在那里一直等）。从样例输出流（样例固定为 T102 实测到的形状，research 第 8.2 节）里：第一行 `{"type":"thread.started","thread_id":"<UUID>"}` 取会话标识；最后一行 `turn.completed` → 报告完成、`turn.failed` → 报告失败；**中间有 `type:"error"` 条目而最后一行是 `turn.completed` → 仍是完成**；没有 `turn.*` 结束行 → 未识别
- [x] T114 [P] [US1] 集成测试 `tests/integration/v2_agents_test.go`：`POST /api/agents/scan` 的响应结构；登记、`PATCH` 启动参数；`POST /api/agents/{id}/enable` 不带 `ackUnattended` 时 422 且 agent 不被启用（FR-107）；**不带 `mainGroupId` 或组不存在时 422 且 `code = group_invalid`**；带确认与组时启用成功，响应含一次 Key 明文与掩码，此后任何接口都读不到明文（FR-105）；停用后 Key 密文被清除；再次启用得到新的 Key，旧的已吊销。**两档配置**（FR-146，US1 场景 8 到 11）：`PUT /api/agents/{id}/subagent` 后 agent 对象含 `main` 与 `subagent` 两档、各自的 `groupId`/`modelName`，**`key.id` 不变**；对未启用的 agent 调用 → 409 `agent_disabled`；`groupId` 不存在 → 422 `group_invalid`；与主配置相同 → 409 `group_unchanged`；`PUT /api/agents/{id}/main-group` 后 `main.groupId` 改变、`subagent` 不变、`key.id` 不变、与当前相同或与子 agent 配置相同 → 409 `group_unchanged`；`DELETE /api/agents/{id}/subagent` 后 `subagent` 为 `null`、`key.id` 不变，没有子 agent 配置时 404。**Codex 不支持子 agent 配置**：对一个 `kind = codex` 的已启用 agent 调 `PUT …/subagent` → 422 且 `code = subagent_unsupported`、`key.id` 与绑定都不变；agent 对象的 `supportsSubagent` 为假。**每个操作后查数据库：Key 绑定的组恰好等于各档 `token_group_id` 的集合**

### Implementation for US1

- [x] T115 [P] [US1] agent 种类登记表 `internal/agent/kinds.go`：每种 agent 一行——种类标识、显示名、版本命令、候选安装位置（按平台）、适配器构造函数。首批登记 `claude-code` 与 `codex`，两者在 v0.2 都能被启用（Codex 依赖网关的 `/v1/responses`，Phase 2b；规格 FR-103、FR-147）。登记表里每种 agent 标明**是否支持子 agent 配置**（`claude-code` 支持、`codex` 不支持），供接口与看板判断
- [x] T116 [P] [US1] 扫描 `internal/agent/scan.go`：按 PATH 顺序与候选位置查找；对每个候选做最小调用取版本（超时 5 秒）；结果去重。扫描范围可被设置里的 `scanPaths` 扩展（FR-103）。使用 Go 标准库 `os/exec`，不依赖 shell
- [x] T117 [P] [US1] Claude Code 适配器 `internal/agent/claudecode.go`：实现 `Adapter` 接口。接口在本任务里定下来，三种适配器（Claude Code、Codex、假 agent）都实现它：
  `Kind() string`；`SupportsSubagent() bool`；`Build(run) (args []string, env []string, stdin string)`（`stdin` 是交给子进程的标准输入内容，两种真实 agent 都给空串）；
  `NewOutput() OutputParser`——**逐行**解析输出流（执行器每读到一行就喂给它，不等到结束，所以不受输出保留行数的限制）：
  `Feed(line string)`、`SessionID() string`（取到后不变）、`Outcome() Outcome`（`Completed` / `Failed` / `Unknown`，由最后一行决定）。
  Claude Code 的实现：从 `system/init` 事件取 `session_id`；`type: "result"` 且 `is_error` 为假 → `Completed`，`is_error` 为真 → `Failed`；没有 `result` 事件 → `Unknown`。
  解析失败不报错，只是取不到会话标识（FR-123：续接时从头开始并记录）或 `Unknown`（调度器退回只看退出码）。Key 只经环境变量传入（plan.md 第 8 节）
- [x] T175 [P] [US1] Codex 适配器 `internal/agent/codexadapter.go`：实现同一个 `Adapter` 接口，翻译规则逐项来自 plan.md 第 8 节的 Codex 表（全部配置经 `-c` 传入、不写配置文件；Key 与执行标识各放在一个环境变量里，`env_key` / `env_http_headers` 指向它们的**名字**；提示词必须作为显式参数；标准输入接空输入；`stream_max_retries` 与 `request_max_retries` 设 0，重试交给调度器）。从输出流取第一行的 `thread.started.thread_id` 作会话标识、最后一行的类型作完成标志（`turn.completed` → `Completed`，`turn.failed` → `Failed`，都没有 → `Unknown`）；`type: "error"` 的条目留在输出里供人查看，不当成失败信号。`SupportsSubagent()` 返回假
- [x] T118 [US1] agent 的接口 `internal/admin/agents.go`：`POST /api/agents/scan`、`GET /api/agents`、`POST /api/agents`、`GET /api/agents/{id}`、`PATCH /api/agents/{id}`、`POST /api/agents/{id}/enable`、`/disable`、`PUT`/`DELETE /api/agents/{id}/subagent`、`PUT /api/agents/{id}/main-group`、`DELETE /api/agents/{id}`，请求与响应逐项见 contracts/dashboard-api.md 第 2 节。启用时**必须带 `mainGroupId`**，创建名为 `agent:<name>` 的对外 Key（只绑这一个组）、加密留存明文、写 `agent_tiers` 的 `main` 行、置 `enabled`；没有任何 token group 时拒绝启用并提示先建 token group。**三个配置操作只改 Key 的绑定、不换 Key**，每个操作在同一个事务里改 `agent_tiers` 与 `key_groups`。对 `SupportsSubagent()` 为假的 agent（Codex）调 `PUT /api/agents/{id}/subagent` → `422`，`code = subagent_unsupported`（contracts/dashboard-api.md 2.4）。停用时先让调度器暂停该 agent 正在执行的任务（FR-104），再吊销 Key。推送 `config.changed`（`type = "agent"`）。错误码 `unattended_ack_required`、`agent_in_use`、`agent_enabled`、`group_invalid`、`agent_disabled`、`group_unchanged`、`subagent_unsupported`。agent 对象里带 `supportsSubagent`（由种类决定）
- [x] T119 [P] [US1] 看板的 agent 配置页 `web/src/pages/Agents.tsx`、`web/src/api/agents.ts`：扫描按钮与进度、扫描结果列表（名称、版本、路径、是否已登记）、登记、启用（**先选主配置的 token group**，再弹出无人值守风险的确认对话框，明确写「agent 将跳过它自身的权限确认，在你的工作目录里读写文件、执行命令」，确认后展示一次 Key 明文并提供复制）、停用、启动参数（最长运行时长、并发上限、命令行模板）、接入地址与 Key 掩码、当前占用的并发数。**两档配置**（FR-133、FR-146）：主配置一档固定显示（token group、模型名、累计用量），带「更换」按钮（下拉选组）；「子 agent 配置」一档可设置、更换、清除（选 token group；与主配置相同或组不存在时显示服务端的 `error.message`），未配置时显示「未配置，子 agent 与父 agent 用同一个组」；两档并排显示，上方写明「两档共用同一个 Key，靠模型名分流」。**`supportsSubagent` 为假的 agent（Codex）**：子 agent 一档灰掉并写明「这种 agent 不支持子 agent 配置」，不提供设置入口（服务端仍有 `subagent_unsupported` 兜底）。组件测试 `web/src/pages/__tests__/agents.test.tsx`（未勾选确认时启用按钮不可用；未选组时启用按钮不可用；Key 明文只在启用成功后的对话框里出现一次；设置子 agent 配置后 `key.hint` 不变；Codex 的子 agent 一档不可操作）

**Checkpoint**: T111 到 T114、T174 通过；在本机点扫描能找到 Claude Code 与 Codex；启用后 agent 页显示接入地址与 Key 掩码；设置子 agent 配置后 Key 不变、两档各自显示模型名与用量；Codex 的子 agent 一档是灰的，对它调 `PUT …/subagent` 得到 `subagent_unsupported`

---

## Phase 4: User Story 2 - 用命令行下发一个任务 (P1)

**Goal**: 使用者在项目目录下执行一条命令，2 秒内拿到任务编号；任务出现在看板上并被执行

**Independent Test**: 用命令行提交一个任务，命令立刻返回任务编号；看板的任务看板上出现它；几秒内状态变为「执行中」；agent 完成后变为「已完成」

### Tests for US2 ⚠ 先写测试，确认失败后再实现

- [x] T120 [P] [US2] 提交校验的单元测试 `internal/scheduler/submit_test.go`，覆盖 spec US2 的场景 1 到 7、9、10 与 FR-127：不指定优先级时为「中」；指定的 agent 不存在或未启用时拒绝；没有已启用的 agent 时拒绝；工作目录不存在时拒绝；提示词为空时拒绝；没有规格文档且未跳过时拒绝并附引导；多份规格文档未指定时拒绝；恰好一份时受理。另断言受理后 `full_prompt` 已固定且包含三段（模板、任务、规格文档路径）
  **完成（2026-12-12 核对）**：`internal/scheduler/submit_test.go`。场景 1、2、5、6、9、10 与 FR-127 各有用例，`TestSubmitFullPromptFixed` 断言受理后 `full_prompt` 已固定且含三段。**出入**：受理校验有三处输入（优先级、工作目录、任务描述）落在 `internal/model/task_validate.go` 的 `ValidateTaskSubmit`，规格文档的认定在同包的 `FindSpec`（在 `submit.go` 里，没有另起文件）；用例在 `submit_test.go` 里经 `Scheduler.Submit` 整体覆盖，没有拆到 `model` 包。
- [x] T121 [P] [US2] 命令行参数解析的单元测试 `internal/cli/args_test.go`：任务描述与 `--prompt-file` 互斥（都给或都不给 → 用法错误）；`--priority` 取值校验；`--cwd` 默认为当前目录；`--follow`、`--json` 开关；contracts/cli.md 第 5 节的每个退出码各一个用例
  **完成（2026-12-13）**：`internal/cli/args_test.go`（`TestParseSubmitArgs`、`TestDiffNewLines`、`TestExitCodesAllContracts` 覆盖全部 7 个退出码 0/1/2/3/4/5/130，含 Ctrl+C 断开跟随不向服务端发取消请求）。
- [x] T122 [P] [US2] 地址解析的单元测试 `internal/cli/endpoint_test.go`：`--url` > `TGW_URL` > `TGW_LISTEN` > 只读打开数据库里的 `listen` > 默认 `127.0.0.1:8787`；数据库不存在时不算错误；只读打开不会创建文件
  **完成（2026-12-13）**：`internal/cli/endpoint_test.go`（`TestResolveEndpointPriority`、`TestResolveEndpointMissingDBDoesNotCreateFile`；做过变异检查：对调 `TGW_URL`/`TGW_LISTEN` 后精确报错）。
- [x] T123 [US2] 命令行端到端测试 `tests/drill/v2_cli_test.go`：启动真实的 TGW（`TGW_LISTEN` 固定端口）与假 agent，在测试里以子进程方式运行 `tgw task submit/list/show/cancel`，逐条核对 contracts/cli.md：提交后退出码 0 且输出含任务编号；TGW 未运行时退出码 3 并提示先启动；提交一个必然失败的任务后 `--follow` 以 1 退出；取消后以 1 退出；`list` 的表格包含状态名。**测量提交延迟（对应 spec SC-105）**：连续提交 30 次，记录从进程启动到退出的耗时，P95 不超过 2 秒；另外在调度器正忙时（队列里先压 100 个任务）再测 10 次，延迟不显著上升——证明提交接口不等待调度器
  **完成（2026-12-13）**：`tests/drill/v2_cli_test.go`（`TestV2DrillCLI` 与 `TestV2DrillCLISubmitLatency`），连跑 2 遍全过。SC-105 实测（真实 `tgw.exe` 进程启动到退出）：空闲 30 次提交 P95=108.43ms（P50=94.85ms），队列压入 100+ 任务且 3 个执行位全部占满时 10 次提交 P95=115.57ms（P50=107.83ms），均远低于 2 秒且忙时无显著上升；Ctrl+C 断开跟随（130）不取消由 `internal/cli/args_test.go` 覆盖。顺带给 `v2_recover_test.go` 与 `v2_cli_test.go` 补了 `uniqueName`，`-count=N` 重复跑不撞名。

### Implementation for US2

- [x] T124 [P] [US2] 子命令分发 `cmd/tgw/main.go`：`os.Args[1] == "task"` 时进入 `internal/cli`，否则保持 v0.1 的启动流程不变；`tgw --version` 输出 `tgw 0.2.0`；`internal/cli/root.go`（解析子命令、统一错误输出到 stderr、退出码）
  **完成（2026-12-13）**：`cmd/tgw/main.go` 与 `internal/cli/root.go`（支持选项写在位置参数之后，如 `tgw task submit "描述" --priority high`）。
- [x] T125 [P] [US2] 命令行实现 `internal/cli/endpoint.go`（地址解析，见 contracts/cli.md 第 2 节；只读打开 SQLite 时用 `mode=ro` 的 DSN）、`internal/cli/client.go`（`GET /api/session` 取凭证后带 `X-TGW-Session` 做写操作；连接失败与超时统一映射为退出码 3）、`internal/cli/submit.go`、`list.go`（表格输出）、`show.go`（概况、输出末尾、`--follow`）、`actions.go`（取消、重试、暂停、继续）
  **完成（2026-12-13）**：`internal/cli/{endpoint,client,format,submit,list,show,actions}.go`。`--agent` 按名字、编号或唯一已启用种类解析为服务端 `agentId`；默认 `list` 只列非终态（`--all` 含终态）。
- [x] T126 [P] [US2] 提交接口 `POST /api/tasks`：`internal/admin/tasks_submit.go`，校验与请求体见 contracts/dashboard-api.md 第 1.1 节；规格文档的查找规则（`cwd/specs/**/spec.md`，恰好一份则用）写在 `internal/scheduler/submit.go` 的纯函数里便于测试；受理后递交调度器并返回 202
  **完成（2026-12-12 核对）**：提交接口在 `internal/admin/tasks_actions.go` 的 `createTask`，没有另起 `tasks_submit.go`；规格文档的认定是 `internal/scheduler/submit.go` 的 `FindSpec`（T120）。回归：`tests/integration/v2_task_views_test.go` 的 `TestV2TaskAPISubmitRejected`（六种拒绝原因各一例，核对 `error.code`、`guide`、`candidates`）、`TestV2TaskAPISubmitAccepted`。**出入**：原文说「受理后递交调度器并返回 202」——实际是等调度器给出回执后再返回：被拒（没有已启用的 agent、调度器已关闭）返回 503 `scheduler_unavailable`，成功才返回 202。不等回执的话，调度器拒绝时调用方仍会拿到 202、拿着一个不存在的任务编号。
- [x] T127 [P] [US2] 跟随模式 `internal/cli/follow.go`：订阅 `GET /api/stream`，收到 `tasks.changed` 且含本任务时重新拉取详情，打印新出现的输出行与状态变化行；到达终态后按结果码退出；Ctrl+C（`SIGINT`）只断开跟随、退出码 130，**不向服务端发取消**
  **完成（2026-12-13）**：`internal/cli/follow.go`，支持 SSE 推送 + 2 秒兜底拉取、环形缓冲滑出时的增量输出去重、Ctrl+C 断开不取消。

**Checkpoint**: T120 到 T123 通过；`tgw task submit` 在真实 TGW 上 2 秒内返回任务编号，看板上能看到这个任务

---

## Phase 5: User Story 3 与 3b - 额度不足时等待与让路、非额度失败自动重试一次 (P1) ⭐ 核心

**Goal**: 调度器按优先级与并发上限启动任务；额度不足时进入等待并按间隔续接会话重试；高优先级任务受阻时低优先级让路；其他失败自动重试一次；进程重启后一切恢复

**Independent Test**: 给任务用的对外 Key 挂一个很快打满的阈值，提交一个高优先级和一个低优先级任务。高优先级任务被额度不足打断后，低优先级任务让路；高优先级任务重试并完成；低优先级任务自动恢复并续接原来的会话。重启 TGW 后状态不变。

### Tests for US3/US3b ⚠ 先写测试，确认失败后再实现

**测试基础设施**

- [x] T128 [US3] 集成测试骨架扩展 `tests/integration/v2_harness_test.go`：在 v0.1 的 `Env` 上加调度器、假 agent 与「等待调度器空闲」（推进时钟后调用 `scheduler.Tick()` 并等待本轮处理完成，不用 sleep 轮询）。辅助函数：登记并启用一个使用假 agent 的 `Agent`（绕过扫描，直接写 `agent_profiles`）、`Submit(prompt, priority, agent)`、`Task(id)`、`Runs(id)`、`Drain()`
  **已完成（2026-12-12）**：`tests/integration/v2_harness_test.go`（`SchedEnv`）与两个冒烟用例 `v2_smoke_test.go`。假 agent 是**真实的子进程**（`tools/fakeagent`），经真实的 HTTP 往返调用进程内的网关、转到假上游；时钟仍是 `model.Fake`。辅助函数：`AddFakeAgent`、`Submit`、`Task`、`Runs`、`Events`、`CallsForRun`、`SetSchedule`、`Drain`、`AdvanceDrain`、`Settle`、`WaitState`、`WaitTask`、`WaitRuns`、`script`。
  **与任务原文的两处出入**：① 登记 agent 没有直接写 `agent_profiles`，而是走存储层的生产路径（`CreateAgent` → `EnableAgent` → 可选的 `SetTierTx`），只绕过扫描——Key 的签发与留存、两档的绑定用的都是真实代码；② 假 agent **不是第三种种类**（data-model 2.2 节的 `kind` 只有 `claude-code` 与 `codex`，迁移 004 有 CHECK 约束），它是「可执行文件换成 fakeagent 的 Claude Code」。为此给调度器加了可选的 `Options.AdapterFor`（命中用它，否则回落登记表；生产代码不设，行为不变），`agent.Fake` 这才有了调用方——它自 T117 起一直是死代码。
  **写骨架时查明的一处**：直接经存储层启用 agent 后必须 `Reload` 快照。签发的 Key 只写进库，网关鉴权查的是快照，不刷新就是 401；生产路径里这由接口层的 `mutateAs` 完成。去掉这一行后冒烟用例稳定变红，变异检查确认。
  **等待的两种方式**（与调度器单测不同，进程真的在跑）：推进假时钟后 `Drain()` 让调度器「认为时间到了」；假 agent 自己退出是真实时间里的异步事件，等它必须用 `WaitState` / `Settle`（按 `Options.Notify` 的状态推送同步）。
  **验证**：`TestV2HarnessSmoke`（提交 → 启动真实假 agent → 调用网关 2 次 → 完成，断言状态历史 `queued>running>done`、执行记录、会话标识、输出末尾、调用记录带 `task_run_id` 且记在 agent 的 Key 下）与 `TestV2HarnessQuotaRejected`（agent 的 Key 挂阈值上限 1 次 → 等待额度、`quota / key_threshold`、下次重试时刻 = 进入等待的时刻 + 间隔）。`GOMAXPROCS=1` 压 8 遍、默认并发 5 遍全过；`scripts/check.ps1 -GoOnly` 全部通过。

**调度：执行位、排序、并发**

- [x] T129 [P] [US3] 排序与挑选的单元测试 `internal/scheduler/pick_test.go`：高 > 中 > 低；同级按进入排队时间；低优先级等待超过 `lowMaxWaitMs` 后按中优先级参与排序（FR-116）；让路的时间不计入这段等待；`maxConcurrent = 3` 时第 4 个任务不启动（FR-113）；agent 级上限为 2 时该 agent 最多同时 2 个；工作目录互斥开着时同目录的第二个任务等待；「全部暂停」打开时不启动新的；并发数从 3 改为 2 后正在执行的 3 个继续跑完，直到降到 2 以下才启动新的（spec Edge Cases）。**否定行为也要断言（FR-115）**：执行位占满时来了高优先级任务，正在执行的低优先级任务**不会**被终止，新任务只是排在队首等最近的执行位
- [x] T130 [US3] 集成测试 `tests/integration/v2_concurrency_test.go`：对应 spec SC-101（30 个任务、执行位 2、高优先级全部开始之前没有中或低优先级任务开始）与 SC-115（默认 3；改为 2 后最多 2）
  **已完成（2026-12-12）**：`TestV2ConcurrencyPriorityFirst`（SC-101，重复 5 轮）与 `TestV2ConcurrencyDefaultIsThree`（SC-115）。观察手段：假 agent 用 `sleepMs` 占住执行位；`SchedEnv.Watch` 登记的观察者在每次状态推送时读库数「同时执行中的任务数」，取峰值。「先后」按 `task_events` 的 id（同一事务里插入、单调递增），不按 `at`——假时钟下 30 个任务可以在同一毫秒里全部开始。「同时提交」靠先打开「全部暂停」。**与任务原文的一处出入**：原文只要求「高优先级全部开始之前没有中或低优先级开始」，这里另断言峰值**恰好**等于执行位数——一次都没占满说明那轮没真正制造竞争，「先后」的结论没有分量。变异检查：反转 `Pick` 排序 → 第 0 轮就红；去掉 `pickAndStart` 的全局上限 → 观察到 6。

**额度不足：判定、等待、重试、续接**

- [x] T131 [P] [US3] 执行结果判定的单元测试 `internal/scheduler/classify_test.go`：data-model.md 第 4 节的表格每一行一个用例。构造带 `task_run_id` 的调用记录（路径三种都要出现：`/v1/messages`、`/v1/chat/completions`、`/v1/responses`——最后一条模型调用的认定对三种一视同仁），覆盖：最后一条调用是 `rejected_threshold` / `unavailable` / `failed`（全部 attempt 为 `rate_limited` 或 `quota_exhausted`）→ 额度不足及对应的 `quota_kind`；`failed` 含 `failure` → 其他失败；含 `credential_fail` → 其他失败；最后一条成功但退出码非 0 → 其他失败；没有任何调用记录且退出码非 0 → 其他失败（agent 启动失败）；退出码 0 且适配器报告 `Completed` → 成功；**退出码 0 但适配器报告 `Failed` 或 `Unknown` → 其他失败，`failure_reason` 含「agent 没有报告完成」（Codex 配置错误的情形，research 第 8.3 节）**；先有 `caller_error` 后有 `rejected_threshold` → 额度不足（以最后一条为准）
- [x] T132 [P] [US3] 等待与重试的单元测试 `internal/scheduler/retry_test.go`，覆盖 spec US3 的场景 1 到 5、7 到 11 与 FR-121 到 FR-126：进入等待时 `next_retry_at = 现在 + 间隔`；不占用执行位；间隔从 30 分钟改为 10 分钟后已在等待的任务按新间隔重算（以进入等待的时刻为起点）；重试时刻到了之后按优先级与其他任务一起排序、不插队；「立即重试」清空 `next_retry_at`；累计等待达到上限后转「失败」且原因含「额度不足，已等待」；等待期间使用者取消 → 「已取消」；修改间隔为 0 或负数被拒绝
- [x] T133 [US3] 续接会话的单元测试 `internal/scheduler/session_test.go`：第一次执行后任务记下会话标识；重试时执行记录 `resumed = 1` 且启动参数含 `--resume`；会话标识丢失时从头开始并写事件「会话已丢失，重新开始」（FR-123）
  **已完成（2026-12-12）**：五个用例——记下并续接、丢失后从头开始、新标识覆盖旧的、从未报过标识、被调度器终止时保留。写测试时定下两条规格没写到边的规则并实现：① 「丢失」的认定是**带着旧标识续接、进程自己退出、输出里却没有再报标识**；进程是被调度器终止的（暂停、让路、重启、超时）不算——输出流可能没来得及报，旧会话仍然有效，保留它以便之后续接。② 会话标识与迁移、执行记录的结束写在**同一个事务**里（原先先单独写标识，迁移失败时会留下一个与新状态不符的标识）。事件「会话已丢失，重新开始」不改状态，用新增的 `AddTaskEventTx` 写
- [x] T134 [US3] 集成测试 `tests/integration/v2_quota_test.go`：对应 spec SC-102（额度耗尽 → 等待额度 → 进入等待的时刻 + 间隔后的 5 秒内重新开始执行并续接同一个会话；用假 agent 的 `--resume-check` 证明续接）与 SC-104（额度不足、代码问题、进程崩溃各 10 次，分类全部正确）
  **已完成（2026-12-12）**：`TestV2QuotaResumesSameSession`（SC-102）与 `TestV2QuotaClassification`（SC-104，三类各 10 次）。**与任务原文的一处出入**：没有用 `--resume-check`，证明续接改用假 agent 的**会话记忆**——`session:"new"` 让它在首次执行时生成新标识、续接时报回传入的那个；`remember` 把暗号写进 `<工作目录>/sessions/<会话标识>`，`recall` 原样答出。第二次执行前测试把会话记录里的暗号换掉：续接上了才答得出新的那句，没续接上（拿到全新标识）就找不到那份记录。这比 `--resume-check` 强的地方是「续接与否」不取决于脚本怎么写，而取决于调度器有没有真的带 `--resume`（第一版把标识写死在脚本里，去掉 `--resume` 后测试仍然绿，变异检查才发现）。为此给假 agent 加了会话记忆（`remember`/`recall`，对应 research 第 4 节「会话记录以 session_id 命名保存在磁盘上」），适配器续接时带 `--resume` 并传会话目录；顺带补上 T117 遗漏的 `CLAUDE_CODE_SUBAGENT_MODEL`（T137 的 SC-116 需要）。变异检查：去掉 `--resume` → 四条断言全红；把「无调用记录的退出」判成额度不足 → 代码问题与进程崩溃两个子测试变红。

**让路规则**

- [x] T135 [P] [US3b] 让路判断的表驱动单元测试 `internal/scheduler/yield_test.go`：让路判断是纯函数（data-model.md 第 3.3 节），每个用例给出「一组任务的状态与优先级」并断言「输出」。逐条覆盖 spec US3b 的 16 个验收场景与 Edge Cases：没有阻塞任务时无人让路（场景 1）；阻塞任务出现时 `queued` 与 `waiting_quota` 的低优先级任务转 `yielding`，`running` 的不动（场景 2）；只有不比它低的任务可被调度（场景 3）；阻塞任务重试仍受阻时暂停 `running` 的低优先级任务（场景 4），且这一步至多做一次；无可暂停对象时什么都不做（场景 5）；阻塞任务到达终态或被取消后解除，续接原会话（场景 6）；多个阻塞任务并存时任一完成不解除（场景 7）；`yielding_to` 与让路开始时刻可查（场景 8）；让路时长不计入等待额度累计（场景 9）；可取消（场景 10）；手动继续后若仍被阻塞则再次转 `yielding` 并记原因（场景 11）；中优先级给高优先级让路、触发者是中优先级时只暂停低优先级（场景 13）；改阻塞任务的优先级后重判（场景 14、16）；一个任务既在等待额度又给更高优先级让路，解除后回到等待额度且 `next_retry_at` 不变（场景 15）；优先级相同互不让路；`paused` 的任务不被让路规则改动
- [x] T136 [US3b] 重启恢复的集成测试 `tests/integration/v2_restart_test.go`：对应 spec SC-103 与 US3b 场景 12、Edge Cases：任务等待额度时重启 → 状态、下次重试时刻、重试次数不变且仍能续接会话；`yielding` 的任务重启后仍有更高优先级阻塞任务则保持，否则回到排队；执行中时重启 → 任务回到排队、执行记录的结束原因为「进程重启」、不消耗自动重试机会；非正常退出（不走关闭流程）后启动同样恢复
  **已完成（2026-12-12）**：三个用例，每个都在**正常关闭**（`Restart`）与**非正常退出**（`Crash`）两条路径下各跑一遍，共 8 个子用例。`TestV2RestartWaitingQuota`（SC-103）、`TestV2RestartYieldingReassessed`（场景 12 的两条分支）、`TestV2RestartRunning`（Edge Case「重启时任务正在执行」，全程不递交事件、只等状态推送，证明第一轮调度由调度器自己发起）。
  **写测试抓到并修掉一个真实的规格缺口**：会话标识此前只在进程退出的收尾事务里落库。TGW 在进程退出之前被杀时没有收尾，库里的 `session_id` 仍是空的，恢复后的执行只能从头开始——与 data-model 第 5 节「会话标识也保持」相悖。规格新增「会话标识何时写入」（一取到就落库，不等执行结束）；调度器在读 goroutine 里取到标识即投递 `evSession`，由循环写库。此前 `Recover` 里「补写 finished_at、running 转回 queued」那个分支**从未被任何测试执行过**（单测的重启用例全走正常关闭），为此加了 `Scheduler.Abandon()`（停循环、终止进程、不走收尾）与五个单测（`abandon_test.go`）。
  **测试构造上的三处**：① 让路场景靠全局并发数 1 + Key 上限 1 次——高优先级任务第 2 次调用被挡而受阻，低优先级任务排在它后面即让路；「全部暂停」用来压住执行位，让「阻塞任务终结后任务停在排队里」这个状态可重启。② 续接的那次执行不该把「把自己挂住」重做一遍，假 agent 的步骤加了 `unlessResume`（续接时跳过）。③ 等待中的任务没有未结束的执行记录，`Recover` 不碰它——「下次重试时刻不变」靠的是没人动它，变异要落在会碰它的路径上（`applyIntervalChange` 把重启误当成「间隔变了」）。
  **变异检查**：重启后重算重试时刻 → 「下次重试时刻应不变」红；`Start` 不跑第一轮 → `TestV2RestartRunning` 红；`Recover` 不补写 `finished_at` → 非正常退出的用例红。读库断言必须在 `Drain()` 之后——`Start` 只是请求跑一轮，返回时第一轮可能还没跑。
- [x] T137 [US3b] 让路的端到端演练 `tests/drill/v2_yield_test.go`：对应 spec SC-111（高、低优先级任务共用一个额度很小的 Key；高优先级受阻后低优先级让路；高优先级完成后低优先级自动恢复并续接会话；重复 5 次无需人工介入）、SC-112（没有额度压力时没有任何任务进入让路中）、SC-110（中途制造一次额度耗尽，无人工介入到达已完成）、SC-113（让路 13 小时后恢复的任务不被判为额度不足失败——用假时钟或直接改数据库里的累计时长来构造）。**另加 SC-116（高低档真的分开走）**：建两个 token group（模型名各不同），给假 agent 配主配置用组 A、子 agent 配置用组 B；假 agent 的脚本按 `CLAUDE_CODE_SUBAGENT_MODEL` 是否设置来决定——设置了就先用 `ANTHROPIC_MODEL` 的模型名调用一次、再用 `CLAUDE_CODE_SUBAGENT_MODEL` 的模型名调用一次，否则只按 `ANTHROPIC_MODEL` 调用一次。断言：调用记录里前者的 `token_group_id` 为 A、后者为 B，全部记在同一个 `key_id` 下；agent 接口里 `main.usage.requests` 与 `subagent.usage.requests` 分别等于各自的调用数。这一项验证的是网关按模型名分流与按组归集用量；真实 Claude Code 的子 agent 是否换模型已由 T101 的 (e) 实测成立（research 第 7.1 节），这里用假 agent 模拟同样的行为
  **完成（2026-12-13）**：`tests/drill/v2_yield_test.go`（5 个用例全部在真实 `tgw.exe` 与真实 `fakeagent` 上走生产校验允许的 1 分钟演练值通过，总耗时 332s），并为 `tools/fakeagent` 补充了读取 `CLAUDE_CODE_SUBAGENT_MODEL` 与 `"model": "$subagent"` 条件调用（及单测 `TestSubagentModelPlaceholder`）。实测结果：SC-116（0.65s，单档 1 次走组 A；双档先走组 A 再走组 B，均记在同 Key 下且 `main.usage.requests`/`subagent.usage.requests` 均为 1）、SC-112（2.51s，高/中/低各 10 个共 30 个任务零让路）、SC-111（121.96s，5 对高/低优先级同时运行，零人工介入自动暂停运行中的低优先级并最终续接原会话完成）、SC-113（120.69s，回拨 `yield_since` 造 13.02 小时让路并解除后再经历 `waiting_quota` 上限检查，`waitQuotaMs=60001ms < 12h`，未失败并完成）、SC-110（60.46s，1 分钟滑动窗口 + 1 分钟重试间隔，零人工介入 2 次执行完成）。**演练抓出的真实生产缺陷（commit `f9bb387`）**：单任务等待额度到点时，`finish.go` 在事务提交后才读 `Mono()` 导致 `mono - entered` 比墙钟少几毫秒被 `promoteDue` 跳过，同时 `computeNextWake` 在 `promoteDue` 之前跑且忽略 `next_retry_at <= now`，使定时器漏设并睡死至 12 小时等待上限。已修复（事务前采样 `enterMono`、`computeNextWake` 移至本轮迁移后且按单调剩余时长设唤醒）并补单测 `TestRetryMonoSkewStillArmsTimer`。

**非额度失败自动重试一次**

- [x] T138 [P] [US3] 自动重试的单元测试 `internal/scheduler/autoretry_test.go`，覆盖 spec US3 场景 13、14 与 FR-144：其他失败后自动重试一次、不必等重试间隔、续接会话、执行记录标明 `is_auto_retry`；第二次仍失败转「失败」；已用过自动重试的任务再次失败直接转「失败」；自动重试的那一次赶上额度不足时不消耗机会（`auto_retry_count` 不变，任务进等待额度）；手动重试失败的任务后计数清零（US4 场景 6）；重启不消耗；超时（超过 `max_run_ms`）按其他失败处理，连续两次超时转「失败」
  **已完成（2026-12-12）**：十个用例，另加两条「不依赖外部事件」的回归用例（见下）。写测试抓到并修掉四处缺口，都是**真实运行里会出问题、而先前的测试靠自己的 `Drain()` 兜底才没暴露**的：
  ① **失败原因丢了输出末尾**（`finish.go`）：`conclude` 先把「输出末尾」拼进原因、随后各分支又用 `reason = v.Reason` 覆盖掉，事件与 `failure_reason` 里只剩「agent 以退出码 1 结束」。改为在 `switch` 之后拼接。
  ② **启动失败后没有再调度**（`pick.go`）：进程起不来时任务回到排队，但本轮挑选用的是启动前的排队列表、不会重来，也没有事件唤醒循环——队列里只有它时就一直躺在排队里。`launch` 失败后 `kickNow()`。
  ③ **进程重启后没有跑第一轮调度**（`scheduler.go`，属 T144 的范围，因根因与 ② 相同一并修）：`Start` 只起了循环，循环阻塞在 `select` 上等事件，而启动恢复把任务放回排队、等待额度的任务到了重试时刻，这些都不产生事件。重启后已排队或已到期的任务要等到下一次提交或使用者的操作才被启动。`Start` 起循环后 `kickNow()`。
  ④ **重启回排队被当成自动重试**（`store/tasks.go`、`model/task.go`）：`running → queued` 原先一律把 `auto_retry_count` 置 1，于是「重启不消耗自动重试机会」（FR-126）不成立。新增事件来源 `restart`，这种迁移不改计数、不受 `auto_retry_count` 约束。
  **回归用例**：`TestAutoRetryStartFailedWithoutExternalKick`、`TestRestartRunsFirstPass`、`TestRestartRunsDueRetry`——提交或重启之后**不递交任何事件**，只等调度器自己的推送。它们各自做过变异检查：去掉对应的 `kickNow()` 后 6 到 8 遍全部失败，报的正是「任务停在排队 / 等待额度不动」。
  **测试夹具的两条经验**（之后写调度器的测试照此）：(a) 退出报告是读 goroutine 读到 EOF 后异步入队的，`Drain()`/`Tick()` 返回时不保证已处理完——等它们要用按状态推送同步的 `waitState`/`waitRunCount`/`waitTask`，**不要用 `settle()`**：自动重试启动后本来就有进程在跑，「等到空闲」永远等不到（`TestAutoRetryTwiceTimeoutFails` 原先就这么写，多核下靠竞态通过，单核下偶发卡死）。(b) 同一个任务会被重试多次，`ts.proc(prompt)` 取到的是**最近一次**启动的进程；要检查上一次执行用 `ts.procN(prompt, n)`。启动失败用 `ts.failStarts(prompt, n)` 按任务定向模拟。
  **验证的局限**：本机没有 C 编译器，`go test -race` 用不了。改用 `GOMAXPROCS=1` 反复压测（单核更容易暴露时序假设）：调度器与存储两个包 30 轮、每轮 5 遍，全部通过；修 ② ③ 之前同样的压测在第 3 轮就复现了卡死

### Implementation for US3/US3b

- [x] T139 [US3] 网关记录执行标识：`internal/gateway/gateway.go` 的 `parseMeta` 读请求头 `X-TGW-Task-Run`，`model.Call` 加 `TaskRunID` 字段，`internal/store/calls.go` 的 `RecordCall`/`FinishCall` 写入 `task_run_id` 列（data-model.md 第 2.6 节）；`internal/store/calls.go` 加 `CallsForRun(ctx, runID) ([]*Call, error)`（取一次执行的全部调用记录，含 attempts）。`parseMeta` 对三个入站端点是同一份代码，所以 Responses 入站（Phase 2b）自动覆盖；本任务只加「读请求头」这一处。改动尽量小，不让网关依赖调度器。及测试（三个端点各带该请求头的调用被记录；不带的为 NULL）
- [x] T140 [US3] 执行器 `internal/taskexec/exec.go`：`Start`（按适配器给出的参数、环境变量、工作目录、标准输入内容启动进程；环境变量在父进程环境的基础上追加，不整体替换）；逐行读取标准输出与标准错误，**标准输出的每一行同时喂给适配器的 `OutputParser`**（T117 定的接口），写入内存环形缓冲（默认 2000 行）；向调度器报告输出行与结束事件，结束事件里带上退出码与 `OutputParser.Outcome()` 的结果（`Completed`/`Failed`/`Unknown`）及 `SessionID()`。输出落库前对 `sk-tgw-` 开头的串做掩码（FR-137）；**日志里不记录环境变量**。超时由调度器决定并调用 `Terminate`
  **完成（2026-12-12）**：与任务原文的出入——职责拆在两处，不在 `exec.go` 一个文件里。进程的启动、标准输入、进程树终止、按行读在 `internal/taskexec/taskexec.go`（Windows 用 Job Object，类 Unix 用进程组）；「每行喂解析器、环形缓冲、掩码」在 `internal/scheduler/exec.go` 的 `readOutput` 与 `ring.go`，因为解析器、缓冲与「会话标识一取到就落库」都是调度器的状态，执行器不必知道它们。「结束事件带退出码、Outcome 与 SessionID」由调度器在收到退出报告后直接从 `rt.parser` 与 `proc.Wait()` 取（`finish.go`），不走事件参数。**本次改动**：「追加父进程环境」原来由调用方 `launch` 做、`taskexec.Start` 是「`Env` 非空就整体替换」，按原文移进执行器（`Spec.Env` 改为「只给要追加的项」）。这是一个真实隐患：Windows 上 npm 包装出来的 `.cmd` agent 由子进程里的 `cmd.exe` 按**子进程自己的** `PATH` 找 `node`，只传适配器那几个变量会起不来。**验证**：`taskexec_test.go` 新增 `TestEnvAppended`（子进程看得到父进程的变量、追加的同名覆盖、`Env` 为空时继承），原有用例改为只传追加项；`ring_test.go` 新增（只保留最后 n 行、默认容量 2000、并发读写），此前环形缓冲没有任何测试。变异检查：把追加改成整体替换 → `TestEnvAppended` 两个子用例都红；**调度器与集成测试在这个变异下不红**——`exec.Command` 找可执行文件用的是 TGW 自己的 `PATH`，假 agent 是不依赖子进程环境的 Go 二进制，所以这条只能靠 `TestEnvAppended` 守。日志：全部 `slog` 调用只带任务编号、执行标识与错误；`启动执行失败` 的错误来自 `cmd.Start()`，只含可执行文件名；Key 只进环境变量（`Build` 的三个实现）
- [x] T141 [US3] 调度器主体 `internal/scheduler/scheduler.go`：单一 goroutine 的事件循环（plan.md 第 2 节）。对外方法 `Submit`、`Cancel`、`Pause`、`Resume`、`Retry`、`SetPriority`、`Reconfigure` 都只是把变更放进队列后立即返回；内部串行处理并落盘。`Tick()` 在时钟推进或定时器触发时跑「重试时刻已到的任务转排队 → 让路重算 → 挑选并启动」。定时器取所有 `next_retry_at` 与「全部暂停」之外最早需要醒来的时刻
  **完成（2026-12-12 核对）**：`internal/scheduler/{scheduler,loop,handle}.go`。与任务原文的出入——对外方法不是「放入队列后立即返回」，而是等循环处理完再返回（`call`）。原因：合同要求写操作「返回 202 且响应体是任务当前状态」（contracts/dashboard-api.md 第 1.5 节），不等迁移落库就给不出准确的状态，也没法把 `invalid_state` 报成 409。真正立即返回的只有 `Reconfigure`（只请求再跑一轮）。每轮的顺序是：排空事件 → 读设置 → 间隔变更的追溯 → 算下次醒来时刻 → 重试时刻已到的转排队 → 等待额度超时 → 让路重算 → 超时终止 → 挑选并启动 → 重设定时器。定时器取「最早的 `next_retry_at`、最早达到等待上限的时刻、最早的超时时刻」三者最小（`computeNextWake` + `armTimer`）；`Start` 自己发起第一轮。回归：`retry_test.go`（T132）、`abandon_test.go`
- [x] T142 [US3b] 让路规则 `internal/scheduler/yield.go`：纯函数 `EvaluateYield(tasks []TaskView, now) []YieldDecision`（输入输出见 data-model.md 第 3.3 节），以及事件驱动的「暂停」一步（阻塞任务重试仍受阻时触发，至多一次）。调度器在每次状态或优先级变化后调用它并应用结果
  **完成（2026-12-12 核对）**：`internal/scheduler/yield.go`。与任务原文的出入——`EvaluateYield(tasks []TaskView)` 没有 `now` 参数：优先级比较用任务的原始优先级（`Priority.HigherThan`），不需要当前时刻；`EffectivePriority`（低优先级等待超时按中优先级计）只在挑选时用。让路重算在**每轮调度**里跑（`pass` → `applyYield`），不靠「状态变化时记得调用」，所以不会漏。「暂停」一步是事件驱动的：阻塞任务被启动后再次受阻时 `pauseForBlocker`，每个阻塞任务至多一次（`yield_pause_done`）。回归：`yield_test.go`（T135）、`v2_restart_test.go` 的让路用例
- [x] T143 [US3] 执行结果的判定与后续 `internal/scheduler/classify.go`（data-model.md 第 4 节：先看是否被调度器终止与是否超时，再按退出码 + 适配器报告的完成标志 + 调用记录判定）与 `internal/scheduler/finish.go`（进程退出后：取调用记录 → 判定 → 按状态机迁移 → 累计时长 → 触发让路重算或自动重试 → 汇总本次执行的 token 用量写到任务上）。时钟回拨的保守处理：比较重试时刻时同时看墙钟与单调时钟经过的时长（spec Edge Cases 最后一条；复用 v0.1 的 `Clock.Mono`）
  **完成（2026-12-12 核对）**：`internal/scheduler/classify.go` 与 `finish.go`。顺序与 data-model 第 4 节一致：先看是否被调度器终止与是否超时，再按退出码、适配器报告的完成标志、调用记录判定。`finish` 在两路输出都读到 EOF 之后才处理退出报告（输出末尾与完成标志已收齐）。一次事务里完成：结束执行记录、迁移任务、累计 token 用量、写会话标识；让路的第二步与自动重试随后触发。时钟回拨的保守处理在 `promoteDue`：墙钟到了 **且** 自进入等待起单调时钟经过的时长不短于重试间隔（`Clock.Mono`）。回归：`classify_test.go`（T131）、`autoretry_test.go`（T138）、`v2_quota_test.go`（T134）
- [x] T144 [US3b] 启动恢复 `internal/scheduler/recover.go`：按 data-model.md 第 5 节（补写被打断的执行、`running` 转回 `queued`、重建阻塞状态、让路重算）；正常关闭时终止全部 agent 进程并把 `running` 转为 `queued`。接入 `cmd/tgw/main.go` 的启动与关闭流程
  **完成（2026-12-13）**：主体在 `internal/scheduler/exec.go` 的 `Recover`/`beginShutdown`（不另起 `recover.go`），已接入 `cmd/tgw/main.go`（启动顺序：`Recover` → 启动 HTTP 服务 → `Start()`；关闭顺序：先 `taskSched.Close()` 终止全部 agent 并落 `restart`，再停 HTTP 服务）。`yielding` 重启后保持或解除由 T136 `TestV2RestartYieldingReassessed` 覆盖；**真实进程非正常退出**由 `tests/drill/v2_recover_test.go`（`TestV2DrillCrashRecover`）验证：强杀真实 `tgw.exe` 留下 `running` 任务与未结束执行记录，同数据目录重启后自动恢复、续接原会话（暗号验证）并完成，不消耗自动重试。为让未经修改的真实 `tgw.exe` 经真实 `ClaudeCode` 适配器驱动 `fakeagent`，`tools/fakeagent` 兼容忽略 Claude Code 四个标准标志并在 `CLAUDE_CONFIG_DIR` 下保存会话文件。
- [x] T145 [US3] 任务状态变化的推送：调度器每次迁移后调用通知回调，`internal/admin` 推送 `tasks.changed`（带任务编号，每秒合并，contracts/dashboard-api.md 第 6 节）
  **完成（2026-12-13 核对）**：`internal/admin/stream.go` 的 `publishTaskChanged`（编号累积成并集、去重升序、一次最多 200 个）与 `internal/scheduler` 各迁移点之后的 `s.notify`。核对时补了一处：**执行中记下会话标识**（`recordSession`）原先不推送——会话标识是任务对象的一部分，从报出到进程退出可能相隔很久，不推送的话看板这段时间一直显示「没有会话标识」。启动恢复（`Recover`）不做推送：它在 `Start` 之前调用，恢复后的状态由看板打开时拉取，随后的第一轮调度启动任务时会推送。回归：`tests/integration/v2_stream_test.go`（编号是变化的那个任务；同一秒内多次变化合并成一条；提交、执行结束、暂停、继续之后各有一条）与 `internal/scheduler/session_test.go` 的 `TestSessionRecordedNotifiesDashboard`（按次数断言，变异检查：去掉通知后报「等第 3 次状态推送超时（已推 2 次）」）。
  **写测试时查出的规格不一致（未在本任务里改，见 Notes）**：合同 1.5 节写 `pause` 对 `queued`、`waiting_quota`、`yielding` 也允许，调度器 `userAction` 照此实现；但 data-model 3.1 节的迁移表里 `paused` 只有 `running` 一条入边，存储层按迁移表拒绝——运行时对这三种状态点「暂停」得到 409 `invalid_state`。

**Checkpoint**: T128 到 T138 全部通过；`tests/drill/v2_yield_test.go` 的 SC-110 到 SC-113 通过；在真实 TGW 上用假 agent 演示一次完整的「额度耗尽 → 等待 → 让路 → 恢复 → 完成」

---

## Phase 6: User Story 4 - 在看板上掌握所有任务的情况 (P1)

**Goal**: 看板的任务看板按状态分列展示全部任务，5 秒内自动更新；使用者可以暂停、继续、重试、取消任务，调整优先级

**Independent Test**: 提交几个不同优先级的任务，任务看板按状态分列显示，5 秒内自动更新；点击暂停后任务不再被执行

### Tests for US4 ⚠ 先写测试，确认失败后再实现

- [x] T146 [P] [US4] 操作接口的集成测试 `tests/integration/v2_task_actions_test.go`，覆盖 spec US4 场景 3 到 8 与 FR-117、FR-125、FR-143、FR-144：排队中的任务改优先级立即生效且让路规则重判；执行中的任务暂停 → 进程被终止、状态「已暂停」、执行位释放、会话标识保留；「已暂停」点继续 → 回到排队并在轮到时续接会话；「失败」点重试 → 回到排队、自动重试计数清零、手动重试次数加 1；「已完成」「已取消」点重试 → 409；任何非终态可取消；对不允许的状态做暂停/继续 → 409 且 `error.code = invalid_state`；写操作返回 202 且响应体是任务当前状态
  **完成（2026-12-13）**：`tests/integration/v2_task_actions_test.go`，6 个端到端 HTTP 用例（`PatchPriority`、`PauseRunning`、`PauseNotRunning`、`YieldPauseResume`、`Retry`、`CancelAndInvalidState`）。执行前先按使用者决定将「暂停」的适用状态按合同 1.5 对齐：data-model 3.1 迁移表补 `queued`/`waiting_quota`/`yielding → paused` 三行入边、spec FR-117 同步改写、存储层 `allowedTransitions` 放行并在 `applyTransition` 进入 `paused` 时清空 `next_retry_at`（单测 `TestTransitionPauseFromNonRunning` + 集成 `TestV2TaskAPIPauseNotRunning` 做过变异检查：去掉清空后均精确报错）。`YieldPauseResume` 同时覆盖让路时长不含暂停段，以及 `PATCH /api/tasks/{id}` 升优先级触发让路解除。
- [x] T147 [P] [US4] 列表与详情接口的集成测试 `tests/integration/v2_task_views_test.go`：筛选（状态、优先级、agent、工作目录、关键字）可重复取值；默认不返回到达终态超过 24 小时的任务，`includeFinished = true` 时返回（US4 场景 11）；排序规则（contracts/dashboard-api.md 第 1.3 节）；详情含执行列表、事件历史、输出末尾；`outputTail` 行数受 `tailLines` 限制且上限 2000；`fullPrompt` 与 `GET /api/tasks/{id}/prompt` 里的 Key 已掩码；全部任务相关的响应里不出现 `sk-tgw-` 开头的完整 Key（对应 spec SC-109）；`GET /api/tasks/cwds` 只返回最近 20 个且不提供目录浏览
  **完成（2026-12-12 核对）**：`tests/integration/v2_task_views_test.go`。筛选与排序 `TestV2TaskAPIList`，详情 `TestV2TaskAPIDetail`，最近目录 `TestV2TaskAPICwds`，Key 掩码 `TestV2TaskAPINoKeyLeak`（用 agent 的真实 Key，扫 13 个接口的原始响应体与库里的三列，对应 SC-109）。**出入**：(1) 按状态筛选时不隐藏 24 小时前的终态任务——合同 1.3 只对「默认列表」（不带 state）写了这条隐藏规则，带了 `state` 就按筛选结果返回，否则「查某个已完成的任务」会查不到。这条例外还没回写进合同 1.3。(2) FR-137 的「上游凭据明文」无法靠格式识别（上游 Key 没有固定形态，`MaskKeyInText` 只认 `sk-tgw-` 加 40 位十六进制），测试只覆盖对外 Key。(3) 测试过程中查出并修掉三处缺陷：`CreateTask` 的任务描述与标题原样落库（只有 `full_prompt` 掩了），接口读出时又掩一遍把库里的明文盖住了——现在落库前三列都掩，标题先掩后截；列表排序里 `queued_at` 排在 `state_since` 前面，终态任务实际按提交时间升序；`TasksInCwd` 没有先规范化路径。

### Implementation for US4

- [x] T148 [P] [US4] 任务的查看接口 `internal/admin/tasks_views.go`：`GET /api/tasks`、`GET /api/tasks/{id}`、`GET /api/tasks/{id}/prompt`、`GET /api/tasks/cwds`（contracts/dashboard-api.md 第 1.2 到 1.4 节与第 4 节）；`effectivePriority` 由服务端现算
  **完成（2026-12-12 核对）**：`internal/admin/tasks_views.go`。`effectivePriority` 由 `taskView` 现算，它读的是看板的快照（`a.Snap`）里的调度设置，所以改了调度设置要刷新快照（`putSettings` 经 `mutateAs` 会刷新）。回归见 T147。
- [x] T149 [P] [US4] 任务的操作接口 `internal/admin/tasks_actions.go`：`POST /api/tasks/{id}/cancel|pause|resume|retry` 与 `PATCH /api/tasks/{id}`（第 1.5 节）；全部递交调度器后返回 202；状态不允许时 409
  **完成（2026-12-12 核对）**：`internal/admin/tasks_actions.go`。接口层不导入 `scheduler` 包，经 `admin.Scheduler` 接口递交（`PrepareSubmit`、`Submit`、`Cancel`、`Pause`、`Resume`、`Retry`、`SetPriority`）。回归见 T146。
- [x] T150 [P] [US4] 调度设置并入设置接口：`internal/admin/settings.go` 的 `GET`/`PUT /api/settings` 增加 `schedule`（第 3 节）；校验失败 422 且 `error.code = schedule_invalid`；修改后调用 `scheduler.Reconfigure`；推送 `config.changed`（`type = "settings"`）
  **完成（2026-12-12 核对）**：在 `internal/admin/records.go` 的 `putSettings` 里，没有另起 `settings.go`。校验失败 422 `schedule_invalid`（消息带 `schedule.` 前缀）；保存后调用 `Reconfigure`；`config.changed` 的 `type` 是 `settings`。回归：`TestV2ScheduleSettings`。**出入**：合同第 3 节写的是「给了 `schedule` 就整体替换」，第一版实现是拿旧值垫底再解码——请求体里没带的字段会悄悄留在旧值上。已改成从零值解码：只发一个字段时其余字段是零值，模板为空过不了校验，返回 422。v0.1 的五个组（`listen`、`health` 等）仍然是旧值上合并，这次没动它们——那是已发布的行为，合同也没写过组内只发一部分字段会怎样。另：字段类型不对（例如 `maxConcurrent` 给字符串）返回的是 400 `bad_settings`（v0.1 对坏请求体的统一码），不是 `schedule_invalid`。
- [x] T151 [P] [US4] 前端接口层 `web/src/api/tasks.ts`、`web/src/api/agents.ts`、`web/src/api/index.ts` 订阅 `tasks.changed`；`web/src/lib/labels.ts` 增加任务状态与优先级的中文名；`web/src/lib/format.ts` 增加时长格式（已运行、已等待、已让路）
  **完成（2026-12-13）**：新增 `web/src/api/tasks.ts` 并入 `api`；`types.ts` 与 `stream.ts` 加入 `tasks.changed`、`ScheduleSettings` 与任务类型；`client.ts` 的 `buildQuery` 支持同名重复参数、`ApiError` 解析 `guide`/`candidates`/`agents`；`labels.ts` 补任务状态/优先级/执行结束原因与 `SOURCE_LABEL.restart`；`format.ts` 补 `fmtElapsed` 与 `taskDurationSummary`。回归：`stream.test.tsx`、`lib/__tests__/tasks.test.ts`、`settings.test.tsx` 与 `tsc -b`/`lint` 通过。
- [x] T152 [P] [US4] 任务看板页 `web/src/pages/Tasks.tsx`：八列（排队中、执行中、等待额度、让路中、已暂停、已完成、失败、已取消），每张卡片显示标题、优先级、agent、已运行或已等待的时长、token 用量、自动与手动重试次数；卡片上的操作按钮（暂停、继续、重试、取消）与优先级下拉；筛选栏与「显示已完成」开关；「全部暂停」开关放在页面顶部。组件测试 `web/src/pages/__tests__/tasks.test.tsx`（按状态分到正确的列；`effectivePriority` 的显示；让路中的卡片显示「在给任务 #N 让路」；「全部暂停」的开关调用接口）
  **完成（2026-12-13）**：`web/src/pages/Tasks.tsx` 并接入 `App.tsx` 菜单与 `/tasks` 路由；八列横向看板、页顶「全部暂停」开关与「提交任务」入口、筛选栏与「显示已完成」开关、每张卡片完整指标与操作、实时订阅 `tasks.changed`。回归：`web/src/pages/__tests__/tasks.test.tsx`（5/5 通过）。
- [x] T153 [P] [US4] 任务详情抽屉 `web/src/components/TaskDetail.tsx`：任务描述、优先级、agent、规格文档路径（及执行期间是否被修改）、状态变化历史（时间、从什么变成什么、原因、自动或人工）、每次执行的起止时间与结果（标明是否自动重试）、累计 token 用量、发给 agent 的完整提示词（掩码后）、最近一次执行的输出（可刷新）。**事件来源有三类**：自动、人工、重启（`source = restart`，data-model 2.5 节）——重启导致的回排队不要显示成「自动重试」；`fromState` 与 `toState` 相同的事件（如「会话已丢失，重新开始」）照常列出。组件测试 `web/src/components/__tests__/taskDetail.test.tsx`（含：来源为 `restart` 的事件显示「重启」）
  **完成（2026-12-13）**：`web/src/components/TaskDetail.tsx`；含 `source = restart` 显示「重启」、`fromState === toState` 照常列出、让路横幅、规格修改标记、无规格警告、完整提示词与可刷新输出、抽屉内操作按钮。回归：`web/src/components/__tests__/taskDetail.test.tsx`（4/4 通过）。
- [x] T154 [P] [US4] 看板里创建任务的入口 `web/src/components/TaskSubmitDrawer.tsx`：工作目录只能从 `GET /api/tasks/cwds` 返回的列表里选或手填路径，**不提供目录树浏览**（FR-138）；优先级、agent、规格文档路径、「跳过规格文档」复选框（勾选后出现醒目提示）；提交后打开该任务的详情。组件测试
  **完成（2026-12-13）**：`web/src/components/TaskSubmitDrawer.tsx`；拉取 `listTaskCwds` 提供点选或手填（不提供目录树），勾选「跳过规格文档」显示醒目警告并禁用规格路径输入，422 `spec_missing` 展示 spec kit 指引、422 `spec_ambiguous` 列出候选路径一键回填；提交成功后回调 `onCreated` 由看板打开详情抽屉。回归：`web/src/components/__tests__/taskSubmitDrawer.test.tsx`（4/4 通过）。
- [x] T155 [P] [US4] 设置页加「调度」分组 `web/src/pages/Settings.tsx`：全局并发数（默认 3，最小 1）、重试间隔（分钟）、等待额度上限（小时）、低优先级最长等待（分钟，0 表示关闭）、同一工作目录互斥、默认提示词模板（多行文本，带「恢复默认」）、扫描范围。校验失败的提示来自服务端的 `error.message`。不另开页面（FR-136）。扩展现有的 `web/src/pages/__tests__/settings.test.tsx`
  **完成（2026-12-13）**：`web/src/pages/Settings.tsx` 新增「调度」卡片分组（单位按分钟/小时展示、保存换算毫秒、扫描范围按行拆数组、默认提示词带「恢复默认模板」、保留 `pauseAll` 原值、服务端 422 错误原样展示在表单内）。回归：`web/src/pages/__tests__/settings.test.tsx`（10/10 通过）。
- [x] T156 [P] [US4] 看板端到端冒烟 `web/e2e/tasks.spec.ts`：提交任务 → 看板上出现 → 状态在 5 秒内变为执行中（对应 spec SC-106）→ 点暂停 → 状态变为已暂停 → 点继续 → 最终完成；agent 页点扫描并启用
  **完成（2026-12-13）**：`web/e2e/tasks.spec.ts` 对真实 `tgw.exe` 走完：建专用上游与 Token组 → agent 页「扫描本机」找到假 Claude Code → 登记 → 启用（选主配置组、勾选风险、明文仅显示一次、离开后页面上无明文）→ 任务看板提交 → 「执行中」列 5 秒内可见（SC-106）→ 暂停 → 「已暂停」→ 继续 → 「已完成」→ 详情里「被暂停」「续接会话」、无人值守提示词与续接输出齐全且无 Key 明文。**不消耗真实额度**：`web/e2e/fake-claude.mjs` 扮演 Claude Code，`serve.mjs` 把它包装成 `claude.cmd`（非 Windows 是 `claude` sh 脚本）并前置到网关子进程的 PATH，扫描按 PATH 顺序只列第一个能运行的，不会扫到本机真实的 Claude Code。`playwright.config.ts` 加 `workers: 1`（两个 spec 文件共用一个网关进程）。Playwright 自带的 Chromium 没下载，用 `TGW_E2E_CHANNEL=msedge` 走本机 Edge：3 个用例全部通过（dashboard 2 个 + tasks 1 个，共 33.1s）。

**Checkpoint**: T146、T147、T152 到 T155 的组件测试与 `web/e2e/tasks.spec.ts` 通过；在看板上完成一次「提交 → 暂停 → 继续 → 完成」

---

## Phase 7: User Story 5 - 先有规格文档，再让 agent 无人值守地干 (P1)

**Goal**: 提交任务时默认要求规格文档存在，否则给出 spec kit 的引导；发给 agent 的提示词包含用户指定的无人值守说明并引用规格文档；提示词可在设置页修改，任务详情能核对实际发送的内容

**Independent Test**: 提交一个没有规格文档的任务，命令给出引导；补上规格文档后再提交，任务被受理；查看任务实际发给 agent 的完整提示词，其中包含用户指定的无人值守说明

### Tests for US5 ⚠ 先写测试，确认失败后再实现

- [x] T157 [P] [US5] 提示词生成的单元测试 `internal/scheduler/prompt_test.go`，覆盖 spec US5 的场景 4 到 7 与 FR-128 到 FR-130：最终提示词由三部分按序组成（模板、任务、规格文档路径）；默认模板包含六个要件（使用者已休息不会再回复、自主决策、严格按规格文档、不提问不等待确认、操作仔细小心、任务非常重要）；**agent 没有子 agent 配置时提示词里不出现任何关于子 agent 的指示、`{{subagent}}` 占位符展开为空**（场景 5）；**有子 agent 配置时展开为子 agent 指示：简单机械的工作交给子 agent、子 agent 做完后父 agent 必须自己检查结果再继续**（场景 6）；模板里没有 `{{subagent}}` 占位符时原样使用、不强行插入（场景 7）；`--no-spec` 时没有第三段；修改模板后新受理的任务用新模板、**已受理的任务保持受理时的提示词不变**；提示词里 `sk-tgw-` 开头的串被掩码。对应 spec SC-108
  **完成（2026-12-13）**：`internal/scheduler/prompt_test.go`（`TestBuildPromptOrderAndDefaultPoints`、`TestBuildPromptSubagentExpansion`、`TestBuildPromptNoSpecAndKeyMask`、`TestPrepareSubmitSubagentAndTemplateIsolation`）。
- [x] T158 [US5] 规格引导文案的单元测试 `internal/cli/guide_test.go`：没有规格文档时输出包含 spec kit 的生成命令与 `--no-spec` 的说明（contracts/cli.md 第 4.1.1 节）；有多份时列出候选
  **完成（2026-12-13）**：`internal/cli/guide_test.go`。

### Implementation for US5

- [x] T159 [P] [US5] 提示词组装 `internal/scheduler/prompt.go`：`BuildPrompt(template, userPrompt, specPath string, noSpec, hasSubagent bool) string`——`template` 里的 `{{subagent}}` 按 `hasSubagent` 展开为子 agent 指示或空串（data-model.md 第 9 节）；任务受理时调用一次并把结果存进 `full_prompt`
  **完成（2026-12-13）**：`internal/scheduler/prompt.go` 导出 `BuildPrompt`（复用 `model.ExpandSubagentPlaceholder`、`model.MaskKeyInText`、`model.BuildFullPrompt`），`PrepareSubmit` 统一调用它。
- [x] T160 [P] [US5] 规格文档的认定与引导 `internal/scheduler/spec.go`：`FindSpec(cwd string) (path string, err error)`，返回「没有」「恰好一份」「多份」三种结果；`internal/cli/guide.go` 按当前 agent 的种类给出对应的生成指引
  **完成（2026-12-13）**：`FindSpec` 在 `internal/scheduler/submit.go`（`TestFindSpec`）；`internal/cli/guide.go` 提供 `FormatSpecMissing` 与 `FormatSpecAmbiguous`（指引不按 agent 区分，统一使用 `scheduler.SpecGuide` 的斜杠命令，见 T120 出入；回归 `internal/cli/guide_test.go`）。
- [x] T161 [P] [US5] 规格文档被修改的记录：执行期间每次开始新的执行时比较规格文档的修改时间，变了就把时刻写进任务的 `spec_modified_at` 并写一条事件（US5 场景 9）
  **完成（2026-12-13）**：受理时记下规格文档 `ModTime` 基准（`recordSpecBaseline`）；每次开始新执行（`launch`）及单次执行收尾前（`conclude`）比较修改时间，变化时同事务写 `spec_modified_at` 与「规格文档在执行期间被修改」事件并通知看板，任务继续执行不被打断；回归：`TestSpecModifiedDetectedAcrossRuns`（做过变异检查：去掉两处检测后两个子用例均精确报错）。
- [x] T162 [P] [US5] 看板上「无规格文档」的醒目标识：任务卡片与详情对 `noSpec = true` 的任务显示警告标签（US5 场景 8）。并入 T152、T153
  **完成（2026-12-13）**：已并入 `web/src/pages/Tasks.tsx`（任务卡片 `<Tag color="warning">无规格文档</Tag>`）与 `web/src/components/TaskDetail.tsx`（标签 + 醒目警告横幅）；回归见 `tasks.test.tsx` 与 `taskDetail.test.tsx`。

**Checkpoint**: T157、T158 通过；`tgw task submit` 在没有规格文档的目录下给出引导；任务详情里能核对实际发送的提示词

---

## Phase 8: Polish（跨故事的收尾）

**Purpose**: 用真实的 agent 验证、补文档、更新版本

- [x] T176 真实 Codex 经 TGW 打假上游的端到端演练 `tests/drill/v2_codex_test.go`（**不消耗真实额度**；需要本机装有 Codex，没有时如实跳过并记录原因）：启动真实的 TGW 与 v0.1 的假上游，启用真实的 Codex（`-c` 配置全部由适配器生成，`CODEX_HOME` 指向临时目录），提交一个最小任务，让它经 TGW 的 `/v1/responses` 完成一次纯文本回复与一次工具调用往返。断言：执行以 `turn.completed` 结束、任务到达「已完成」；调用记录的 `inbound_protocol = responses`、`converted = true`、`task_run_id` 等于这次执行的标识；假上游收到的请求是上游协议的形状（OpenAI 或 Anthropic 各跑一遍）；会话标识被记在任务上，再提交一个续接的任务时假上游收到的 `input` 比上一次多。**另验证额度不足的链路**：给该 agent 的 Key 挂一个 1 次的阈值，提交任务 → Codex 以 `turn.failed` 结束、退出码 1 → 调度器按调用记录（`rejected_threshold`）判为额度不足 → 任务进入「等待额度」；以及**假成功被拦住**：把适配器生成的某个 `-c` 值故意改坏（仅在测试里）→ Codex 退出码 0 且没有 `turn.completed` → 任务被判为其他失败，而不是「已完成」。把结果写进 quickstart.md
  **完成（2026-12-13）**：`tests/drill/v2_codex_test.go`，5 个子测试全部通过（codex-cli 0.166.0，42.64 秒，不消耗真实额度）。记录在 [quickstart.md](quickstart.md) 第 5 节。演练暴露并修复了三个真实缺陷：① Codex 适配器把 `-c` 放在 `exec` 子命令之前，Codex 打印用法后以退出码 2 退出；② Codex 要求 `CODEX_HOME` 指向的目录预先存在，`buildRun` 现在启动子进程前先创建它；③ 多行提示词作为命令行参数经 `cmd.exe` 传递时在首个换行符处被截断——**两个适配器都受影响**，现改为提示词经标准输入传入（T113、T174 的行为修正）。**与调研记录不符**：research 第 8.3 节写配置错误时退出码为 0，本机 0.166.0 实测为 1；适配器不依赖退出码判成败，坏配置与「`--help` 导致退出码 0 且无 `turn.completed`」两种情况都被拦住。回归：`internal/agent`、`internal/scheduler`、`tests/integration`（92.8 秒）、drill 的 CLI 与崩溃恢复演练。
- [x] T163 真实环境验证（对应 spec SC-107 与 SC-108 的真实部分；需要真实上游可用，且使用者已同意消耗少量额度）：(a) **扫描准确**：在本机点扫描，找到的每个 agent 的版本号与直接运行 `<可执行文件> --version` 的输出一致；本机只有配置目录、没有可执行文件的 agent（`.gemini`、`.kiro`、`.config/opencode` 等）不出现在结果里。(b) **真实 Claude Code 冒烟**：启用真实的 Claude Code，提交一个最小任务（例如「在工作目录下创建 hello.txt，内容为 done」），确认它被执行并完成、任务详情里实际发送的提示词包含无人值守说明；再提交一个会失败的任务，确认自动重试一次后转「失败」。(c) **真实 Codex 冒烟（spec SC-117）**：主配置分别用「成员是 OpenAI Chat Completions 协议」和「成员是 Anthropic Messages 协议」的 token group 各测一次，用 Codex 经 TGW 完成一次纯文本回复与一次工具调用往返，都以 `turn.completed` 正常结束；调用记录的 `inbound_protocol` 全为 `responses`、都标明经过了协议转换、`token_group_id` 与用量正确；两种上游各重复 3 次结果一致。这是 T176 没法覆盖的那一段——真实的上游、真实的转换保真度（多轮工具往返、`reasoning` 字段）。把结果写进 quickstart.md 的验证记录。无法进行时如实记录原因，不伪造
  **完成（2026-12-13，使用者已同意消耗额度）**：`tests/drill/v2_real_test.go` 三个测试全部通过，记录在 [quickstart.md](quickstart.md) 第 6 节。真实上游为内网的 `glm-5.4`（两种协议都有）；接入信息经环境变量 `TGW_T163_*` 传入，不进仓库，未设置时如实跳过（`scripts/t163-real.ps1` 负责读取与脱敏）。(a) 两个 agent 的扫描版本与直接运行 `--version` 一致，只有配置目录的路径扫描为空。(b) 真实 Claude Code 47.8 秒完成最小任务，提示词含 FR-128 全部要点并引用规格文档；必然失败的任务用「最长运行时长 45 秒」制造，自动重试 1 次（续接会话）后转「失败」。(c) 真实 Codex 对 OpenAI、Anthropic 两种真实上游各 3 次，全部 `turn.completed`，调用记录 `responses` / 已转换 / `token_group_id` 正确，用量等于各条调用记录之和。**真实环境暴露并修复两个 v0.1 起就有的缺陷**：① Anthropic 协议调用的输入 token 一直记成 0（该上游在 `message_delta` 才给出输入用量，观察器此前只在那里取输出；`internal/protocol/usage.go`）；② 调用方读完结束事件就断开连接时，调用被误判为 `cancelled`、用量丢失、token 阈值不扣减（Codex 稳定如此；`internal/gateway/forward.go` 的 `broken`）。两者都先写单测确认失败再修复，并在真实上游上复验。
- [x] T164 版本号与文档：`cmd/tgw/main.go` 的 `Version` 改为 `0.2.0`；`README.md` 增加「长任务调度」一节（扫描与启用 agent、命令行提交任务、无人值守的含义与风险、让路与重试的规则）与「从 v0.1 升级」（数据库自动迁移、旧数据保留），并在网关接口的部分加上 `POST /v1/responses`（谁会用它、一定经过协议转换、调用日志里显示为「OpenAI Responses」）；更新 AGENTS.md 的包结构说明（新增 `scheduler`、`agent`、`taskexec`、`cli`、`tools/fakeagent`；任务读写在 `store` 里，不另拆包；`gateway` 多一种入站协议 `responses`，它只用于入站）
  **完成（2026-12-13）**：`cmd/tgw/main.go` 的 `Version = "0.2.0"`（实测 `.\tgw.exe --version` 输出 `tgw 0.2.0`）；`README.md` 补全「长任务调度（v0.2）」「从 v0.1 升级」「接入 agent」里的 `POST /v1/responses` 及验证、限制、文档入口（`f39a520`）；`AGENTS.md` 补全 002 先读表、新增「代码结构」一节并写明模块依赖与边界、更新验证表与本机环境的坑（`f39a520`、`0e93565`）；顺带更正 `specs/001-token-gateway/spec.md` 与 `checklists/requirements.md` 里过时的 S9 状态（`f39a520`）以及 `quickstart.md` 的章节号与 SC 分布描述（`b465612`）。
- [x] T165 质量清单：按 spec.md 的 FR 与成功标准写 `specs/002-task-scheduler/checklists/requirements.md`，按宪章写 `checklists/architecture.md`；逐项标注通过或说明
  **完成（2026-12-13）**：完成 [checklists/requirements.md](checklists/requirements.md)（FR-101 到 FR-148、SC-101 到 SC-117 逐条列出经核对的测试名、覆盖状态与缺口）与 [checklists/architecture.md](checklists/architecture.md)（对照宪章五原则与 plan.md 结构决定，提交 `da258d1`）。复核期间补齐缺口并回写规格：补 `TestV2AgentsDisablePausesRunning`（FR-104，`5d65150`）、`TestV2ResponsesNoCredentialLeak` 与原 `t.Skip` 占位的 `TestV2ResponsesTaskRunHeader`（`c54f216`）、修复命令行打印的任务详情链接并补 `web/e2e/tasks.spec.ts` 整页直达步骤（`cca0a76`、`90bfb03`），以及回写 `plan.md` 第 122 行「四张新表」为「五张新表」（`3e64f5d`）。
- [x] T166 全量检查与打包：`scripts/check.ps1` 的显式包列表加上新包（`internal/scheduler`、`internal/agent`、`internal/taskexec`、`internal/cli`、`tools/fakeagent`）；`scripts/build.ps1` 产出 `tgw.exe`；记录可执行文件体积并与 v0.1 比较；`go test ./...`、`npm --prefix web run lint`、`npm --prefix web run test`、端到端全部通过
  **完成（2026-12-13）**：
  - **与原文的出入**：① `scripts/check.ps1` 原先的包列表已用 `./cmd/...`、`./internal/...`、`./tools/...`、`./tests/integration`、`./web`（`-WithDrill` 时 `./tests/...`），通配符已自动覆盖全部新包，包列表无需改动；但因 `tests/drill` 实测已达 608–617 秒，在 `-WithDrill` 时补加了 `-timeout 20m`（`dc19747`）并更正了注释耗时（`f8a0244`）。② 因 `web/node_modules` 含 Go 源码，`go test ./...` 不可用，改由 `scripts/check.ps1 -WithDrill` 的显式包列表等价覆盖全部 21 个测试包。
  - **打包与体积对比**（同机、Go 1.26.11、`-ldflags '-s -w'`）：`scripts/build.ps1` 产出 `tgw.exe`（`tgw 0.2.0`，SHA256 `1C323C49B627DE941421BD56A837AF4F2575BCCE51C811444D7EF9C3EB2C0E48`），大小 **28,060,160 字节（26.8 MB）**；同工具链检出 v0.1 末次提交 `42b70ab` 构建为 **27,415,040 字节（26.1 MB）**，增加 **645,120 字节（约 630 KB，+2.4%）**。
  - **全量验证**：清测试缓存后 `scripts/check.ps1 -WithDrill` 全部通过（858.8 秒：`gofmt`、`go vet`、21 个 Go 包零缓存全绿，其中 `tests/integration` 98.468s、`tests/drill` 617.064s，`v2_real_test.go` 未设环境变量按设计跳过；`eslint`、`prettier --check`、`vitest` 14 文件 87 用例 196.00s 通过）；对最终 `tgw.exe` 单独运行 `TGW_E2E_CHANNEL=msedge npm --prefix web run test:e2e`，3 个用例全部通过（31.7 秒）。

**Checkpoint**: `scripts/check.ps1` 通过；`tgw --version` 输出 `tgw 0.2.0`；quickstart.md 的每一步都在真实 TGW 上走过一遍

---

## Dependencies & Execution Order

### Phase Dependencies

```text
Phase 1（验证 T101、T102）—— 已完成
   │
   ├──▶ Phase 2b（网关 /v1/responses：T167 到 T173）─── 只依赖 v0.1 的网关与转换层，与 Phase 2 互不依赖
   │
   ▼
Phase 2（基础设施 T103 到 T110）
   │
   ├──▶ Phase 3（US1 agent：T111 到 T119、T174、T175）─── 不依赖 Phase 2b（适配器的测试不起网关）
   │        │
   │        ▼
   ├──▶ Phase 5（US3/US3b 调度：T128 到 T145）─── 依赖执行器与假 agent，不依赖看板
   │        │
   │        ▼
   └──▶ Phase 4（US2 命令行：T120 到 T127）─── 依赖调度器能受理任务
            │
            ▼
       Phase 6（US4 看板：T146 到 T156）
            │
            ▼
       Phase 7（US5 规格引导与提示词：T157 到 T162）─── 提示词组装是纯函数，可提前；看板标识依赖 Phase 6
            │
            ▼
       Phase 8（收尾：先 T176，再 T163、T164 到 T166）
            ▲
            └── T176（真实 Codex 打假上游）与 T163 (c) 同时依赖 Phase 2b 与 Phase 3 的 T175
```

### User Story Dependencies

- **US1（agent）**：只依赖 Phase 2。它是最小可演示闭环的前置——没有启用的 agent，任务提交不了。Claude Code 与 Codex 两个适配器的实现与单元测试都不依赖 Phase 2b；**真实 Codex 的端到端验证（T176、T163 (c)）必须等 Phase 2b 完成**——没有 `/v1/responses`，Codex 连不上 TGW。
- **US2（命令行）**：依赖 US1（要有可用的 agent）与 US3 的受理与调度（提交后要能被执行）。
- **US3/US3b（调度）**：依赖 Phase 2 的执行器、假 agent、迁移。它的测试全部用假 agent，不需要 US1 的扫描与看板。
- **US4（看板）**：依赖 US3 的任务接口与 US3b 的状态。
- **US5（规格引导与提示词）**：`prompt.go` 与 `spec.go` 是纯函数，只依赖 Phase 2，可以早做；US2 的命令行在提交时用到它们。

### Within Each User Story

先写测试任务（T111 到 T114 这样的「Tests for」），运行确认失败，再写实现任务，最后运行确认通过。

### 并行机会

标了 **[P]** 的任务改动的文件互不重叠，可以并行。单人顺序执行时按编号做即可；下面几组是天然独立的：

- T103 与 T104（都是 `internal/model` 下的纯定义，文件不同）
- T109（假 agent）与 T110（进程启动的平台实现）
- T115、T116、T117、T175（agent 的四个文件互不依赖；T175 依赖 T117 定的 `Adapter` 接口，但接口先定下来就能并行写）
- T120 到 T123（命令行与提交校验的测试，互不依赖）
- T167、T168、T169（都是测试，各自独立；T170 依赖假上游与转发链路，但与前三者文件不重叠，也可并行）
- T173（前端）与 T172（网关核心）文件不重叠
- T129、T131 到 T133、T135、T138、T146、T147、T157、T158（全是测试，测的是不同的纯函数或接口）

## Implementation Strategy

### MVP First

最小的可演示闭环是：**Phase 2 → T115/T117（适配器与 `Adapter` 接口）→ T126（提交接口）→ T139 到 T143（调度器、执行器、判定）→ `tgw task submit`**。
走通「提交 → 启动假 agent → 完成」之后，再按 US1 → US3/US3b 的让路与重试 → US4 → US5 的顺序补齐。
Phase 2b（网关的 `/v1/responses`）不在 MVP 里，它是一块独立可交付的改动——做完就能用 `curl` 验证，不依赖调度器；
但它必须在做 T176、T163 (c) 之前完成。

### Incremental Delivery

每个 Phase 结束都有一个 Checkpoint，是可以独立验证的状态。Phase 5 结束时系统已经能无人值守地跑完带额度中断的任务（用假 agent）；
Phase 6 结束时使用者可以在看板上掌握全部情况；Phase 7 结束时规格引导与默认提示词到位。

### 单人顺序执行

按编号做，Phase 2b（T167 到 T173）插在 Phase 2 之后、Phase 3 之前；Phase 8 里 T176 先于 T163（先用假上游验证，再花真实额度）。
Phase 1 的两个验证已完成（都成立）。T102 的结论改变了做法的两处：Codex 适配器（T174、T175）要等 Phase 2b 才能端到端验证；
agent 的成败不能只看退出码（T117 的 `Adapter` 接口、T131、T140、T143）。

## Notes

- **Phase 1 的两项验证都已完成**（2026-12-12，T101 与 T102 的结论都成立，research 第 7.1、8 节）。T102 的结论超出验证范围：网关需要新增 `/v1/responses`，用户已决定在 v0.2 做（Phase 2b）。原先「验证做不了就退回只支持 Claude Code」的退路不再需要。
- **Codex 的两个硬事实**（research 第 8.3 节，适配器必须照做）：配置错误时退出码是 0、没有 `turn.completed`——所以成败要看输出流的结束事件（T117 的 `Adapter` 接口、T131、T143）；`--json` 里会有 `type: "error"` 条目而执行成功——不能按「有没有 error 条目」判成败。
- **入站协议 `responses` 只用于入站**。`Protocol.Valid()` 现在只被用来校验上游协议，T171 把它的语义收窄；前端的上游协议下拉框是用 `Object.keys(PROTOCOL_LABEL)` 生成的，T173 把类型拆成两层，别直接往 `PROTOCOL_LABEL` 加取值。
- **T163 需要消耗真实额度**，做之前先征得使用者同意；不同意就跳过并记录。T176 不消耗真实额度（假上游），应当先做。
- **v0.1 遗留的 T054 已在 v0.2 上完成**（2026-12-12）：官方 SDK 解析转换后的流，`internal/convert/sdk_consume_test.go` 与 `tests/integration/us6_convert_test.go`。两个 SDK 只被 `_test.go` 引用，`go list -deps ./cmd/tgw` 的依赖图里没有它们，不进运行时二进制。T168 沿用同一做法。
- 让路规则是整个功能里最复杂的一块。实现时先把 T135 的表驱动测试写全，再写 `yield.go`；不要先写实现再补测试。
- **「暂停」的适用状态已按合同对齐（2026-12-13 已决定）**：contracts/dashboard-api.md 1.5 节允许对 `queued`、`running`、`waiting_quota`、`yielding` 暂停，经使用者确认按合同执行。data-model 3.1 迁移表补齐三条入边，spec FR-117 同步明确；进入 `paused` 时清空 `next_retry_at`、保持 `quota_blocked`、累加原状态时长；`yielding → paused` 是使用者压过让路规则，点「继续」回排队后让路规则照常重判（FR-143）。回归：`TestTransitionPauseFromNonRunning` 与 `tests/integration/v2_task_actions_test.go`（T146）。
