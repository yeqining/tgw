# Tasks: Token 网关 TGW——带看板的本机大模型 Token 网关

**Input**: Design documents from `/specs/001-token-gateway/`

**Prerequisites**: [plan.md](plan.md)（必需）、[spec.md](spec.md)（必需，用户故事）、[research.md](research.md)（第 13 节是技术决策）、[data-model.md](data-model.md)、[contracts/](contracts/)、[quickstart.md](quickstart.md)

**Tests**: 包含测试任务。规格与宪章都要求故障切换、上下架、阈值计数必须有可重复的演练证据，所以每个用户故事先写测试。

**Organization**: 任务按用户故事分组，每个故事可以独立实现和验证。

## Format: `[ID] [P?] [Story] Description`

- **[P]**: 可以并行执行（改动的文件互不重叠，且不依赖未完成的任务）
- **[Story]**: 任务所属的用户故事（US1 到 US9，对应 spec.md）
- 每条任务都写明文件路径

## Path Conventions

- 后端：`cmd/tgw/`、`internal/<包>/`，单元测试与被测代码同目录（`*_test.go`）
- 集成测试：`tests/integration/`；端到端演练：`tests/drill/`
- 看板：`web/src/`；组件测试 `web/src/**/*.test.tsx`；端到端 `web/e2e/`
- 假上游：`tools/fakeupstream/`

路径以 plan.md 的 Project Structure 为准。

## Phase 1: Setup（共享基础设施）

**Purpose**: 装好工具链，搭起仓库骨架

- [X] T001 安装并验证 Go 工具链：用 `winget install --id GoLang.Go` 或官网 MSI 安装，执行 `go version` 确认不低于 1.26.10（协议转换库的最低要求；`winget` 装出的版本可能偏旧，偏低时改用官网 MSI）；把实际版本写进 README.md 的「本机现状」
- [X] T002 创建 Go module 与目录骨架：仓库根目录 `go.mod`（module 名 `tgw`，`go 1.26.10`）、`cmd/tgw/main.go`（只打印版本号的最小程序）、plan.md Project Structure 列出的 `internal/` 各包目录（各放一个带包注释的 `.go` 文件）、`tools/fakeupstream/`、`tests/integration/`、`tests/drill/`
- [X] T003 [P] 初始化看板项目 `web/`：Vite + React + TypeScript，安装 React Router、Ant Design 5、Recharts；开发依赖 Vitest、React Testing Library、Playwright；`npm run build` 输出到 `web/dist`
- [X] T004 [P] 添加构建与开发脚本：`scripts/build.ps1`（先 `npm --prefix web ci` 与 `npm --prefix web run build`，再 `go build -o tgw.exe ./cmd/tgw`）与 `scripts/dev.ps1`（启动 `go run ./cmd/tgw` 与 `npm --prefix web run dev`，Vite 把 `/api`、`/v1` 代理到网关）
- [X] T005 [P] 配置检查脚本 `scripts/check.ps1`：依次执行 `gofmt -l .`、`go vet ./...`、`go test ./...`、`npm --prefix web run lint`；在 `web/` 配置 ESLint 与 Prettier；在 `.gitignore` 补充 `tgw.exe`、`web/dist/`、`web/node_modules/`、`web/test-results/`

**Checkpoint**: `scripts/build.ps1` 能跑通并产出 `tgw.exe`

---

## Phase 2: Foundational（阻塞性前置）

**Purpose**: 所有用户故事都要依赖的基础设施

**⚠ CRITICAL**: 这个阶段完成之前不能开始任何用户故事

- [X] T006 配置与数据目录：`internal/config/config.go`（数据目录取 `--data-dir`，其次环境变量 `TGW_DATA_DIR`，默认 `./data`；首次启动创建目录）与 `internal/config/config_test.go`
- [X] T007 主密钥、凭据加密与 Key 指纹：`internal/crypto/masterkey.go`（首次启动生成 32 字节随机主密钥写入 `<数据目录>/master.key`，已存在则加载）、`internal/crypto/aead.go`（AES-256-GCM，附加认证数据为 `upstream:<id>`）、`internal/crypto/apikey.go`（生成 `sk-tgw-` 加 40 位十六进制随机串；SHA-256 指纹；掩码保留末 4 位）与对应的 `_test.go`
- [X] T008 存储层与迁移：`internal/store/store.go`（用 `modernc.org/sqlite` 打开 `<数据目录>/tgw.db`；DSN 设置 `_pragma=journal_mode(WAL)`、`_pragma=foreign_keys(1)`、`_pragma=busy_timeout(5000)`、`_txlock=immediate`）、`internal/store/migrate.go`（`schema_migrations` 表加按文件名顺序执行的嵌入式 SQL）、`internal/store/migrations/001_init.sql`（data-model.md 第 2 节的 13 张表与索引）、`internal/store/store_test.go`
- [X] T009 领域模型：`internal/model/entity.go`（data-model.md 第 2 节每个实体一个结构体，含枚举常量）与 `internal/model/validate.go`（校验函数，规则逐条来自 data-model.md 第 5 节：「`token_groups.model_name` 全局唯一」「`group_members.upstream_model` 必须属于该上游的 `upstream_models`」「`thresholds.window_size_ms` 为 `calendar` 时必须不超过 24 小时且能整除 24 小时」「对外 Key 必须至少绑定一个 token group」）与 `internal/model/validate_test.go`
- [X] T010 可注入时钟：`internal/model/clock.go`（`Clock` 接口提供墙钟毫秒与单调时钟；生产实现；测试用的可推进实现）；回拨处理用「上次记录的时刻与当前时刻取较大者」（research.md D-12）
- [X] T011 实体的读写函数：`internal/store/config_entities.go`（upstreams、upstream_models、quota_rules、token_groups、group_members、issued_keys、key_groups、thresholds 的增删改查，写入上游时调用 `internal/crypto` 加密凭据）与 `internal/store/config_entities_test.go`
- [X] T012 设置服务：`internal/store/settings.go`（按组存 JSON）与 `internal/model/defaults.go`（默认值逐项来自 spec.md Assumptions 的默认值表；`listen` 默认 `127.0.0.1:8787`）；校验「保留期不得短于任何一条在用阈值的窗口长度」（FR-060）
- [X] T013 程序装配、日志与脱敏：`cmd/tgw/main.go`（读取监听地址；创建路由并挂载 `/api`、`/v1` 与看板静态文件；启动时打印看板地址；用数据目录下的锁文件保证只有一个实例；端口被占用时给出明确提示；收到退出信号时优雅关闭）、`web/embed.go`（`go:embed` 嵌入 `web/dist`）、`cmd/tgw/logging.go`（`log/slog` JSON 格式，输出到 stderr 与 `<数据目录>/tgw.log`）、`internal/crypto/redact.go`（凭据掩码函数、可安全记录的请求头白名单；默认不记录任何请求头与正文）
- [X] T014 看板访问保护：`internal/admin/guard.go`（规则见 contracts/dashboard-api.md 第 2 节：进程启动时生成会话令牌；写操作必须带 `X-TGW-Session`；带 `Origin` 时必须与 `Host` 同源；`Sec-Fetch-Site: cross-site` 直接拒绝；`Host` 必须是本机地址或当前监听地址；永不返回 CORS 响应头）与 `GET /api/session`、`GET /api/health`，在 `internal/admin/guard_test.go` 中逐条规则写用例
- [X] T015 SSE 推送中心：`internal/admin/stream.go`（订阅 `/api/stream`；事件 `runtime.changed`、`calls.changed`、`thresholds.changed`、`config.changed`；同类事件 1 秒内合并；每 15 秒发送 `ping`）
- [X] T016 配置快照与热更新：`internal/model/snapshot.go`（只读快照，带版本号，包含上游、token group、对外 Key、阈值与设置）、`internal/admin/snapshot.go`（写事务提交后整体替换快照并推送 `config.changed`；运行中的调用使用它开始时的快照）
- [X] T017 事件记录：`internal/store/events.go`（`RecordEvent`，类型枚举见 data-model.md 2.12）与 `GET /api/events`
- [X] T018 假上游 `tools/fakeupstream/main.go`：同时支持 OpenAI 与 Anthropic 两种响应格式（流式与非流式，流式带用量）；控制端点 `POST /__control`（`mode` 取 `ok`、`status500`、`auth401`、`rate_limit`、`quota_exhausted`、`slow`、`mid_fail`，`delayMs`、`retryAfter`、`resetIn` 为可选参数）与 `GET /__stats`（收到的请求总数）；行为见 quickstart.md 第 3 节
- [X] T019 验证协议转换依赖：在 `internal/convert/convert.go` 中引入 `github.com/router-for-me/CLIProxyAPI/v8` 并把版本钉死在 v8.1.15，写一个调用 `sdk/translator/builtin` 的 `Registry()` 与 `TranslateRequest` 的最小封装并通过编译；记录可执行文件体积。若依赖拉取失败、版本要求不满足或体积不可接受，停止并报告（触发 research.md D-4 的降级条件），不要自行改为移植代码

**Checkpoint**: `go test ./...` 与 `scripts/build.ps1` 通过；`tgw.exe` 启动后在终端打印看板地址，能打开一个只有 `GET /api/health` 可用的空壳

---

## Phase 3: User Story 1 - 用一个 Key 调用一组上游（P1）⭐ MVP

**Goal**: agent 用一个对外 Key 和一个模型名调用 token group，TGW 透传到组内一个在架上游并返回结果

**Independent Test**: 通过看板后端接口登记两个假上游、建一个 token group、签发一个对外 Key，用 curl 发起 OpenAI Chat Completions 的流式与非流式调用，都成功且能在 `GET /api/calls` 里查到记录

### Tests for US1 ⚠ 先写测试，确认失败后再实现

- [X] T020 [P] [US1] 集成测试骨架 `tests/integration/harness_test.go`：进程内启动 TGW 与假上游，提供创建上游、token group、对外 Key 和发起调用的辅助函数
- [X] T021 [P] [US1] 集成测试 `tests/integration/us1_basic_test.go`：非流式与流式调用成功、响应格式符合 OpenAI Chat Completions、响应中的模型名是 token group 的模型名、响应头带 `X-TGW-Request-Id`
- [X] T022 [P] [US1] 集成测试 `tests/integration/us1_auth_test.go`：Key 不存在 / 停用 / 吊销 / 过期时返回 401 且假上游收到 0 个请求；无权访问的模型返回 403；`GET /v1/models` 只返回该 Key 可用的模型；调用方断开时记为 `cancelled` 且不记上游失败

### Implementation for US1

- [X] T023 [US1] 对外 Key 的接口与鉴权：`internal/admin/keys.go`（创建时返回一次明文；列表只有掩码；停用、启用、吊销；字段与校验见 contracts/dashboard-api.md 第 7 节）与 `internal/gateway/auth.go`（按 SHA-256 指纹查找；`x-api-key` 优先于 `Authorization: Bearer`；依次检查状态、过期时间）
- [X] T024 [US1] 上游与 token group 的接口：`internal/admin/upstreams.go`、`internal/admin/groups.go`（含 `delete-impact` 与 `confirm`，见 contracts/dashboard-api.md 第 5、6 节）
- [X] T025 [US1] 选路 `internal/routing/router.go`：在「在架、未处于限流退避、阈值未达上限」的成员中按权重随机；本次调用已失败的成员不再选中（FR-003）
- [X] T026 [US1] 转发引擎 `internal/gateway/forward.go` 与 `internal/protocol/stream.go`：连接超时与响应超时（流式取首字节与空闲超时，非流式取总时长超时；上游可单独覆盖）；读到上游响应头后，200 时立即向调用方写出响应头并逐段转发；非流式缓冲整个响应体（research.md D-6）
- [X] T027 [US1] 入站端点 `internal/protocol/openai.go`、`internal/protocol/anthropic.go`、`internal/protocol/models.go`：`POST /v1/chat/completions`、`POST /v1/messages`（查询串原样透传）、`GET /v1/models`（带 `anthropic-version` 头时返回 Anthropic 格式）、`POST /v1/messages/count_tokens` 返回 404
- [X] T028 [US1] TGW 生成的错误 `internal/protocol/errors.go`：两种入站协议的错误体格式与错误一览逐行来自 contracts/gateway-api.md 第 4 节；不可重试的错误带 `x-should-retry: false`
- [X] T029 [US1] 调用记录：`internal/store/calls.go` 与 `internal/gateway/record.go`（每次调用写 `calls` 与 `call_attempts`，不记录正文；被拒绝的调用也记录）、`GET /api/calls` 与 `GET /api/calls/{requestId}`（contracts/dashboard-api.md 第 9 节）
- [X] T030 [US1] 请求编排 `internal/gateway/handler.go`：鉴权 → 模型范围 → 读取配置快照 → 选路 → 转发 → 记录

**Checkpoint**: T021、T022 通过；curl 的流式与非流式调用都成功

---

## Phase 4: User Story 2 - 上游失效时调用方无感知（P1）

**Goal**: 上游在返回任何内容之前出故障时，TGW 在同一次调用里改投同组成员并下架故障成员，恢复后自动上架

**Independent Test**: 让组内一个上游返回 500 或拒绝连接，持续调用成功率不下降；看板接口显示该成员下架及原因；上游恢复后重新承接调用

### Tests for US2 ⚠ 先写测试，确认失败后再实现

- [X] T031 [P] [US2] 状态机单元测试 `internal/health/state_test.go`：data-model.md 第 3.1 节的每一行迁移一个用例，另加人工下架（3.2 节）与「全组无在架成员时冷却固定 30 秒」
- [X] T032 [P] [US2] 信号分类测试 `internal/signals/classify_test.go`：research.md D-5 表格每一行一个用例；内置配额规则按厂商各一个用例；`retry-after` 为秒数与 HTTP 日期两种格式
- [X] T033 [P] [US2] 集成测试 `tests/integration/us2_failover_test.go`：spec.md User Story 2 的 15 个验收场景逐条对应

### Implementation for US2

- [X] T034 [US2] 信号分类 `internal/signals/classify.go` 与 `internal/signals/rules.go`：按 research.md D-5 实现，先判断配额耗尽规则再按状态码归类；重置时间的来源依次是上游给出的 `retry-after` 或厂商字段、看板配置的自定义规则时长、故障下架的冷却规则
- [X] T035 [US2] 健康状态机 `internal/health/state.go`：连续失败次数、冷却（30 秒起每次翻倍、上限 10 分钟、0 到 5 秒抖动）、恢复期（1 次试探、连续 5 次成功前份额 20%）、限流退避（默认 60 秒，连续 5 次转故障下架）、需人工处理、人工下架正交
- [X] T036 [US2] 运行状态持久化 `internal/store/runtime.go`：每次状态迁移写入 `upstream_runtime`，启动时恢复
- [X] T037 [US2] 切换编排 `internal/gateway/attempt.go`：一次调用最多尝试 3 个成员、累计超过 180 秒不再尝试（FR-023）；错误状态码缓冲后分类；上游 200 但第一个内容事件之前出现错误事件时切换；流已输出后失败以流内错误结束且不切换（contracts/gateway-api.md 第 7 节）；组内没有可承接的成员时返回 503 并带 `Retry-After`、`X-TGW-Reset-At`、`X-TGW-Reason`（FR-024）
- [X] T038 [US2] 上架与下架接口 `POST /api/upstreams/{id}/pin`、`/unpin`、`/relist`：在 `internal/admin/upstreams.go` 中实现；修改凭据或模型列表时清除需人工处理标记并重新上架；这些动作写入 events 并推送 `runtime.changed`
- [X] T039 [US2] 端到端演练 `tests/drill/us2_test.go`：对应 quickstart.md 的 S2 到 S7

**Checkpoint**: T033 的全部场景与 `tests/drill` 的 S2 到 S7 通过

---

## Phase 5: User Story 3 - 用窗口阈值保护上游额度、约束调用方（P1）

**Goal**: 阈值可以挂在上游和对外 Key 上，支持三种窗口语义；上游达到阈值下架、窗口重置后上架，对外 Key 达到阈值被拒绝并告知可重试时间

**Independent Test**: 给对外 Key 设「首次调用起算，每 5 小时最多 3 次」，连续 10 次调用恰好 3 次成功；重启后已用量不变；窗口结束后恢复

### Tests for US3 ⚠ 先写测试，确认失败后再实现

- [X] T040 [P] [US3] 阈值引擎测试 `internal/threshold/engine_test.go`：三种窗口语义的边界（spec.md User Story 3 场景 3、4、5）；100 个并发请求争抢最后 1 个额度恰好 1 个成功，重复 20 次（FR-030）；退还（FR-031）；仅观察模式（FR-037）；时钟回拨（FR-038）；关闭并重新打开数据库后已用量不变（FR-035）
- [X] T041 [P] [US3] 集成测试 `tests/integration/us3_threshold_test.go`：对外 Key 超限返回 429 且带可重试头、不产生上游请求；多条阈值时任一条达到上限即拒绝且可重试时间取最早；上游阈值达到上限后下架并在窗口重置后上架；一次调用内的切换不重复计数；修改阈值后立即生效

### Implementation for US3

- [X] T042 [US3] 阈值引擎 `internal/threshold/engine.go` 与 `internal/threshold/refund.go`：`Allow` 返回是否放行、剩余额度与可重试时间；检查与扣减在同一个以 `BEGIN IMMEDIATE` 开始的事务内（research.md D-8）；固定窗口与日历对齐用 `threshold_windows`，滑动窗口用 `call_threshold_charges` 中未退还的行数（data-model.md 第 4 节）
- [X] T043 [US3] 接入请求编排：对外 Key 的阈值在通过鉴权后预扣，调用因没有成员可用而失败时退还；上游的阈值在请求发往该上游前预扣且不退还；上游阈值达到上限时下架（原因记为阈值达到上限）并在窗口重置时自动上架；事件 `threshold_enforced`、`threshold_recovered`、`threshold_would_enforce`
- [X] T044 [US3] 阈值接口 `internal/admin/thresholds.go`（contracts/dashboard-api.md 第 8 节）；返回的用量字段由引擎提供；校验失败返回 422 并说明原因
- [X] T045 [US3] 端到端演练 `tests/drill/us3_test.go`：对应 quickstart.md 的 S8

**Checkpoint**: T041 与 S8 通过，包括并发与重启两项

---

## Phase 6: User Story 5 - Claude Code 直接接入（P1）

**Goal**: Claude Code 通过 TGW 调用 Anthropic 协议的上游时，行为与直连一致

**Independent Test**: 把 Claude Code 指向 TGW，对一个成员协议同为 Anthropic Messages 的 token group 发起带工具调用的对话，工具调用与结果回传完整；上游的 400 错误文案原样到达

### Tests for US5 ⚠ 先写测试，确认失败后再实现

- [X] T046 [P] [US5] 分帧器测试 `internal/protocol/sse_test.go`：事件在任意字节处被切断、CRLF 与 LF 混用、`event:` 与 `data:` 的配对、`ping` 交错、流中出现 `error`、缺少结束事件
- [X] T047 [P] [US5] 集成测试 `tests/integration/us5_passthrough_test.go`：`anthropic-version` 与 `anthropic-beta` 原样转发；查询串透传；`ping` 事件到达调用方；400 错误体原样返回；事件序列直到 `message_stop`；`stream_options.include_usage` 的注入与剔除；两种协议的用量提取

### Implementation for US5

- [X] T048 [US5] 请求头与凭据处理 `internal/protocol/forward_headers.go`：原样转发协议特有的请求头，不转发调用方的 `Authorization`、`x-api-key`、`Host`，改用上游凭据；透传上游的 `retry-after` 与 `x-should-retry`（contracts/gateway-api.md 第 5 节）
- [X] T049 [US5] SSE 分帧器 `internal/protocol/sse.go`：增量解析，保留事件边界与顺序，心跳事件即时转发不缓冲
- [X] T050 [US5] 用量提取 `internal/protocol/usage.go`：Anthropic 取 `message_start` 与 `message_delta`；OpenAI 流式补上 `stream_options.include_usage` 并去掉多出的只含用量的数据段；上游因该选项返回 400 时不再重试、用量记为空
- [X] T051 [US5] 流内错误结束：Anthropic 发送 `event: error`；OpenAI 发送一个错误数据段后关闭流、不发送 `data: [DONE]`（contracts/gateway-api.md 第 4.4 节）
- [X] T052 [US5] 用真实的 Claude Code 按 quickstart.md 的 S9 验证一次，把结果（成功或差异）记录到 `specs/001-token-gateway/checklists/gateway.md` 的 Notes

**Checkpoint**: T047 通过；Claude Code 经 TGW 能完成一段带工具调用的对话

---

## Phase 7: User Story 6 - 协议不一致的上游也能放进同一组（P2）

**Goal**: 组内没有同协议成员时，TGW 转换协议后仍然完成调用；同协议成员优先

**Independent Test**: 建一个只有 OpenAI 协议上游的 token group，用 Anthropic 协议的客户端调用成功，调用记录标记为经过转换

### Tests for US6 ⚠ 先写测试，确认失败后再实现

- [X] T053 [P] [US6] 转换固定样本 `internal/convert/testdata/openai_to_claude/` 与 `internal/convert/testdata/claude_to_openai/`（请求、非流式响应、流式事件序列；来源见 research/deep-08-protocol-conversion-go.md 第 4.3 节）与对照测试 `internal/convert/convert_test.go`；样本覆盖系统提示、多轮工具调用、图片输入、结束原因、用量
- [X] T054 [P] [US6] SDK 解析测试 `internal/convert/sdk_consume_test.go`（仅在测试中引入 `openai/openai-go` v1.12.0 与 `anthropics/anthropic-sdk-go` v1.84.0，用它们解析转换后的流）与集成测试 `tests/integration/us6_convert_test.go`。输入复用 T053 的固定样本；断言 SDK 能还原出文本、工具调用、结束原因、用量，以及事件顺序。2026-12-12 在分支 v0.2 上完成（v0.1 遗留）

### Implementation for US6

- [X] T055 [US6] 转换封装 `internal/convert/convert.go`：窄接口；`from` 取入站协议、`to` 取上游协议；每条流一个新的状态；TGW 调用记录中的模型名映射为上游真实模型名；非 2xx 响应体的格式转换；上游流中出现错误体时合成入站协议的错误事件；`max_tokens` 缺省时的默认值（research.md D-4 列出的自写部分）
- [X] T056 [US6] 同协议优先：在 `internal/routing/router.go` 中先在与入站协议相同的成员里选，没有才选需要转换的成员（FR-004）
- [X] T057 [US6] 转换接入转发编排：在 `internal/gateway/forward.go` 中按「同协议透传、异协议转换」分流，调用记录的 `converted` 置 1（FR-011）
- [X] T058 [US6] 端到端演练 `tests/drill/us6_test.go`：对应 quickstart.md 的 S10

**Checkpoint**: T054、T058 通过；升级转换库版本时 T053 必须重跑，T054 也一并重跑（它证明转换结果能被官方 SDK 解析，转换库或 SDK 升级后结论都可能变）

---

## Phase 8: User Story 4 - 在看板上完成全部配置并查看调用情况（P1）

**Goal**: 只通过看板就能完成全部配置、查看总体与各模型的调用情况、手动干预，状态自动刷新

**Independent Test**: 不编辑任何文件，只在看板上完成从零配置到一次成功调用；制造一次上游故障，看板上 5 秒内出现下架与切换

### Tests for US4 ⚠ 先写测试，确认失败后再实现

- [X] T059 [P] [US4] 统计接口测试 `internal/admin/stats_test.go`：口径逐条来自 data-model.md 第 7 节；被拒绝与调用方取消的调用计入请求总数但不计入成功率
- [X] T060 [P] [US4] 设置接口测试 `internal/admin/settings_test.go`：保存后立即生效并推送 `config.changed`；`listen` 变化时 `restartRequired` 为真；保留期短于在用阈值窗口时返回 422

### Implementation for US4

- [X] T061 [US4] 统计与设置接口：`internal/admin/stats.go`（`GET /api/overview`、`GET /api/stats/series`）、`internal/admin/settings.go`（`GET`、`PUT /api/settings`）
- [X] T062 [US4] 看板骨架 `web/src/App.tsx`、`web/src/api/client.ts`（自动携带会话令牌与统一错误处理）、`web/src/api/stream.ts`（订阅 `/api/stream`，收到事件后重新拉取）
- [X] T063 [US4] 引导页 `web/src/pages/Setup.tsx`：没有任何配置时列出接入 agent 之前的步骤（FR-051）
- [X] T064 [US4] 总览页 `web/src/pages/Overview.tsx`：时间范围筛选与总体指标；按模型的调用量、成功率、切换次数；需人工处理的上游有醒目提示
- [X] T065 [US4] 上游页 `web/src/pages/Upstreams.tsx`：列表（状态、原因、开始时间、预计恢复时间、连续失败次数、最近请求结果（原为最近探测结果，T094 起按 FR-062 改为由真实调用与探测共同更新））；新增、编辑（凭据只显示掩码，可重新填写）、删除确认；手动上架与下架；立即检测按钮（接口在 US8 实现，在此之前置灰）；配额耗尽自定义规则；订阅制标识与条款提示（FR-059）
- [X] T066 [US4] token group 页 `web/src/pages/Groups.tsx`：成员与各自状态；调用量、成功率、平均耗时与 P95 耗时、切换次数随时间的变化
- [X] T067 [US4] 对外 Key 页 `web/src/pages/Keys.tsx`：创建时显示一次完整明文并可复制；接入方式（两种协议的地址与常见 agent 的配置示例）；停用、启用、吊销；各阈值用量
- [X] T068 [US4] 阈值页 `web/src/pages/Thresholds.tsx`：列表、新增、修改、删除；显示已用量、下次重置时间、模式
- [X] T069 [US4] 设置页 `web/src/pages/Settings.tsx`：全局默认值、巡检、时区、保留期、监听地址与端口；地址不是回环地址时显示风险提示；`restartRequired` 时提示需要重启
- [X] T070 [US4] 看板测试：关键组件的 Vitest 用例（`web/src/pages/__tests__/`）与 Playwright 冒烟测试 `web/e2e/dashboard.spec.ts`（引导页、从零配置、实时刷新在 5 秒内、跨站写请求被拒绝）

**Checkpoint**: 只通过看板完成 quickstart.md 的 S1；S11 的各条通过

---

## Phase 9: User Story 7 - 在看板上排查一次调用（P2）

**Goal**: 在看板上筛选调用日志，点开看到完整过程；上下架、阈值触发、配置变更都有事件记录

**Independent Test**: 制造一次切换，在调用日志里找到这条记录，看到两次尝试各自的成员、错误与耗时

- [X] T071 [US7] 调用日志页 `web/src/pages/Calls.tsx`：按时间、Key、模型、上游、结果、是否切换筛选；分页；详情抽屉展示每次尝试与阈值扣减；探测记录单独标明；页面任何位置不出现凭据明文与正文
- [X] T072 [US7] 事件视图 `web/src/pages/Events.tsx`：按对象与时间筛选（contracts/dashboard-api.md 第 9 节）
- [X] T073 [US7] 保留期清理 `internal/store/retention.go`：定期删除超过保留期的 `calls`、`call_attempts`、`call_threshold_charges`、`events`；扣减记录还要满足「已早于所属阈值的窗口长度」才删除（data-model.md 第 6 节）；写单元测试

**Checkpoint**: 在看板上能还原一次发生过切换的调用

---

## Phase 10: User Story 8 - 主动探测上游的实时有效性（P2）

**Goal**: 可以对任意上游立即检测，也可以开启只针对恢复期成员的周期巡检；探测是真实的、输出长度最小的请求

**Independent Test**: 对一个下架的上游点击立即检测，看板显示结果、耗时与消耗；把凭据改错后检测显示凭据失效

- [X] T074 [P] [US8] 探测测试 `internal/probe/probe_test.go` 与集成测试 `tests/integration/us8_probe_test.go`：探测成功使恢复期成员上架；探测失败记一次失败信号；人工下架的上游探测后状态不变；探测计入被探测上游的阈值、不计入任何对外 Key
- [X] T075 [US8] 立即检测 `internal/probe/probe.go` 与 `POST /api/upstreams/{id}/probe`：使用该上游的协议发一个输出长度最小的请求；结果记入 `calls` 且标记为探测；更新最近请求时间与结果（T093 起与真实调用共用 `last_request_*`）；发现凭据失效时下架并标记需人工处理
- [X] T076 [US8] 周期巡检 `internal/probe/scheduler.go`：默认关闭，间隔默认 300 秒，只对处于恢复期的成员发起探测；设置变更后立即生效

**Checkpoint**: 巡检关闭且没有流量时，假上游收到的请求数为 0

---

## Phase 11: User Story 9 - 同一会话尽量落在同一上游（P3）

**Goal**: 同一段对话的连续调用尽量发给同一个成员，以命中厂商的提示缓存

**Independent Test**: 用带会话标识的客户端连续调用同一个 token group，调用记录里实际服务的成员保持不变

- [X] T077 [US9] 会话粘滞 `internal/routing/affinity.go`：会话标识依次取请求头 `x-session-id`、Anthropic 请求体 `metadata.user_id` 中 `_session_` 之后的部分、OpenAI 请求体的 `user` 字段；内存中保存会话哈希到成员的映射，空闲 1 小时过期；该成员仍在架时优先选它，已下架时照常切换（spec.md User Story 9）；写单元测试

---

## Phase 12: Polish（跨故事的收尾）

**Purpose**: 影响多个故事的改进与验证

- [X] T078 安全验证 `tests/integration/security_test.go`：缺少或错误的会话令牌、跨站的 `Origin`、`Sec-Fetch-Site: cross-site`、异常 `Host` 都被拒绝；任何响应都不含 `Access-Control-Allow-*`；数据库文件与日志中搜索不到上游凭据明文与对外 Key 完整明文（quickstart.md 的 S12）
- [ ] T079 监听地址验证：按 quickstart.md 的 S11 最后两条验证 WSL 或容器中的 agent 可达、风险提示存在；在 README.md 记录实测可达的地址与 Windows 防火墙提示
- [X] T080 性能与成功率演练 `tests/drill/latency_test.go`：测量首字节时间的 P95 增量（SC-009）与四类失败下的无感切换成功率（SC-001）；结果写进 spec.md 的 Success Criteria 下方作为实测记录
- [X] T081 [P] 文档：更新 README.md（构建、运行、WSL 与容器接入、已知限制、转换库的已知损失）；新增 `AGENTS.md` 说明仓库结构、常用命令与「规格先于实现」的约定
- [ ] T082 完整执行 quickstart.md 的 S1 到 S12 与全部自动化测试，把结果记录在 `specs/001-token-gateway/checklists/requirements.md` 的 Notes
- [X] T083 把实现过程中发现的与规格不一致之处回写到 spec.md 与 plan.md，并在 `checklists/gateway.md` 中勾选已被实现证实的条目（只勾选有证据的）

## 增量任务：阈值支持流量计量（FR-061，2026-12-11）

按「规格先于实现」追加：阈值新增计量单位 `tokens`（窗口内 token 总量），检查在调用前、记账在响应完成后（软上限）。规格修订见 spec.md FR-026、FR-061 与 data-model.md 2.7/2.8/2.9/第 4 节。

- [X] T084 迁移 `internal/store/migrations/002_threshold_tokens.sql`：`threshold_windows` 与 `call_threshold_charges` 增加 `tokens` 列
- [X] T085 模型与校验：`model.ThresholdUnit`（`requests`/`tokens`）、`ValidateThreshold` 放宽 unit、`ThresholdInput` 带 unit；存储层窗口行与扣减行支持 tokens 求和
- [X] T086 阈值引擎：`checkOne` 按 unit 分派；新增 `ChargeTokens`（响应后记账，维护窗口与达到上限事件）；`Usage` 按 unit 取次数或 token 量；`Refund` 跳过 tokens 阈值
- [X] T087 网关接线：每次尝试结束后把用量记入该上游的 tokens 阈值，调用收尾把全部尝试用量之和记入对外 Key 的 tokens 阈值；探测请求同样记账
- [X] T088 管理接口：`thresholdReq`/`thresholdInput` 支持 `unit`，修改时保留当前值
- [X] T089 看板：新增阈值表单支持计量单位选择，列表与进度条按单位显示（次/tokens）
- [X] T090 测试：引擎的 tokens 固定/滑动/日历/仅观察/混合退还用例；组件测试覆盖流量表单；`scripts/check.ps1`、`-WithDrill` 与看板 e2e 的验证记录

**Checkpoint**: `scripts/check.ps1 -WithDrill` 全部通过；看板 e2e 通过

## 增量任务：上游页展示「最近请求结果」（FR-062，2026-12-11）

按「规格先于实现」追加：使用者发现上游页的「最近探测」只反映手动检测，真实流量下架的上游仍显示几小时前的成功。把这一列改为「最近请求结果」，由真实调用与主动探测共同更新。规格修订见 spec.md FR-042、FR-062，data-model.md 2.10 与 3.2，contracts/dashboard-api.md 第 5 节。

- [X] T091 迁移 `internal/store/migrations/003_last_request.sql`：`upstream_runtime` 增加 `last_request_at`、`last_request_ok`、`last_request_outcome`，并用已有的 `last_probe_at` / `last_probe_ok` 回填（升级后看板不丢已有信息）
- [X] T092 模型与存储：`model.UpstreamRuntime` 改为 `LastRequestAt` / `LastRequestOK` / `LastRequestOutcome`；`internal/store/runtime.go` 的列清单、scan 与 upsert 同步
- [X] T093 健康状态机：`Observe` 与 `RecordProbe` 都写入最近请求结果；调用方请求错误与调用方断开不覆盖；人工下架期间只更新该字段
- [X] T094 看板：`runtimeView` 输出 `lastRequestAt` / `lastRequestOk` / `lastRequestOutcome`；上游页的列改为「最近请求」，按结果类别显示标签与时间
- [X] T095 测试：健康状态机的单元测试覆盖「真实流量更新最近请求结果」与「调用方错误不覆盖」；更新原有对探测字段的断言；`scripts/check.ps1` 全部通过

**Checkpoint**: 用真实调用把上游打下架后，上游页显示该次失败的结果类别与时间，而不是更早的手动检测结果

**验证记录（2026-12-11）**：`scripts/check.ps1` 的 Go 部分全部通过；看板 9 个测试文件 46 个用例通过。新构建的 `tgw.exe` 在临时端口与临时数据目录上对着 mock 上游做了端到端验证：真实调用后 `lastRequestOutcome=success`；手动检测后为 `success`；真实流量连续 3 次 502 后该上游为 `ejected/failure`，`lastRequestOutcome=failure`，页面显示的是这次失败而不是更早的检测成功。

## 增量任务：阈值上限带单位填写（FR-063，2026-12-14）

按「规格先于实现」追加：阈值表单里流量（token）的上限只有一个数字框，填 100 就是 100 个 token，使用者看不出数量级，与同表单里「窗口长度」的「数值 + 单位」写法不一致。规格修订见 spec.md FR-063 与 contracts/dashboard-api.md 第 8 节；接口与后端不变，`limitCount` 仍是 token 个数。

- [X] T096 看板：`lib/format.ts` 增加 token 数量与「数值 + 单位」的互转（按数值回填合适的单位，回填后换单位不改变原值）；`Thresholds.tsx` 的上限输入框在次数语义下固定显示「次」，流量语义下带 token/K/M/B 单位下拉并实时显示换算结果
- [X] T097 测试：`lib` 的换算单测覆盖整除、不整除与边界数量级；`thresholds.test.tsx` 覆盖「选 M token 提交 500000000」「编辑已有阈值回填单位且不改值」「次数语义显示次」；记录 `scripts/check.ps1` 的结果

**Checkpoint**: 流量阈值不用手数零就能填对数量级，保存后的数值与输入框旁显示的换算结果一致

**验证记录（2026-12-14）**：`web` 下 `eslint`、`prettier --check`、`tsc --noEmit` 全部通过；`vitest` 中阈值页 10 个用例、`lib/format` 6 个用例全部通过，原有用例未改动。全量 `vitest` 并发运行时 `projects.test.tsx` 与 `settings.test.tsx` 各有一个用例 60 秒超时，单独运行这两个文件 17/17 通过，属并发下的超时抖动，与本次改动无关。顺带修好了「上限」标签未关联到输入框的问题（提交 `f82bfb6`）。

## 增量任务：总览统计修正、按上游统计与启动自动打开看板（FR-039、FR-040，2026-12-14）

使用者反馈五个问题：总览「按 Token组 的调用情况」有名称空白的行；趋势图的请求数与成功、失败之和对不上；要一份「按上游的调用情况」；Token组表单成员一多，点保存没有反应；启动 `tgw.exe` 后不想再手动复制看板地址。

查清的原因与规格修订（`dba3138`）：

- **名称空白**：`GET /v1/models` 的调用记录 `model_name` 为空。此后写入 `(模型列表)`，历史数据在查询时归一化（data-model.md 第 6、7 节）。
- **对不上**：两个原因。一是 `stats.go` 三处 SQL 的括号写错，`COALESCE(SUM(...) AND outcome != 'success', 0)` 里的 `, 0` 落进了 `SUM` 的参数，失败数实际算出的是 `success` 的 0/1 值；二是失败口径漏了 `midstream_failure`。另外，被拒绝与调用方取消的请求计入请求数但不计入成功或失败，规格 FR-040 改为趋势图在有这类请求时画出「拒绝/取消」一条，使三条线相加等于请求数。
- **保存没有反应**：`Form.List` 的 `rules` 校验失败（例如同一上游选了两次）时，antd 不会自动渲染列表级的错误，`onFinish` 不触发，页面也没有任何提示。
- **按上游统计**：数据源是 `call_attempts` 而不是 `calls`（一次调用可能尝试多个上游），契约新增 `upstreamStats`（contracts/dashboard-api.md）。

- [X] T098 后端：修正三处 SQL 括号与失败口径（`failed`、`unavailable`、`midstream_failure`）；按模型统计归一化空模型名；overview 新增 `upstreamStats`（上游改名后按当前名称合并为一行，已删除的上游回退到尝试时的快照名）；`GET /v1/models` 的调用记录写 `(模型列表)`
- [X] T099 看板总览：新增「按上游的调用情况」（上游名链到 `/calls?upstreamId=N`）；按 Token组 表格补「失败数」列，空名显示 `(未指定模型)`；趋势图在有被拒绝或取消的请求时增加「拒绝/取消」虚线
- [X] T100 看板 Token组表单：渲染 `Form.ErrorList` 并在 `onFinishFailed` 时给出提示与自动滚动；已被其他成员选用的上游在下拉里禁用并标「（已加入）」；全部上游选满后禁用「添加成员」；抽屉加宽到 640
- [X] T101 启动：服务就绪后用系统默认浏览器打开看板（Windows `rundll32 url.dll,FileProtocolHandler`、macOS `open`、其余 `xdg-open`，只接受 http/https 地址）；`--no-browser` 或 `TGW_NO_BROWSER=1` 关闭；演练、看板 e2e 与 `scripts/dev.ps1` 一律关闭
- [X] T102 测试：集成测试 `TestOverviewAndSeries` 覆盖空模型名归一化、改名后的上游合并与逐上游的口径对平；看板新增 `groups.test.tsx` 三个用例，`overview.test.tsx` 覆盖按上游统计与跳转链接；`cmd/tgw/browser_test.go` 覆盖开关与三个平台的命令；看板 e2e 的「从零配置到无感切换」增加总览统计一步

**Checkpoint**: 总览的三张统计能互相对平，没有空白行；Token组表单无论能不能保存都有明确反馈；双击 `tgw.exe` 就能看到看板

**验证记录（2026-12-14）**：

- `scripts/check.ps1`：gofmt、go vet、go test（含 `tests/integration`）、看板 lint、Prettier 全部通过，`vitest` 18 个文件 115 个用例通过。
- `scripts/build.ps1` 重新构建后，`web` 下 `$env:TGW_E2E_CHANNEL = 'msedge'; npm run test:e2e` 4 个用例通过（50.4 秒），新增的一步确认 `(模型列表)` 出现在按 Token组 表格里、按上游表格列出两个上游并能跳到调用日志。
- `scripts/check.ps1 -WithDrill` 全部通过（`tests/drill` 615.3 秒、`tests/integration` 113.0 秒，当时 Go 多数包命中缓存）。随后把 `tests/drill` 零缓存单独重跑一遍取成功标准的数字，`ok tgw/tests/drill 638.897s`，24 个通过、3 个跳过（跳过的是需要真实额度与 `TGW_T163_*` 的三个真实 agent 用例），日志里的原文：
  - SC-001：四类失败合计 200 个样本，成功率 100.00%（目标不低于 99%）
  - SC-002：A 下架后 20 次调用全部成功，A 的请求数保持 3
  - SC-003：冷却结束到 A 第一次成功承接 39.0999ms（要求不超过 60 秒）；恢复期间共调用 22 次，失败 0 次
  - SC-004：20 轮，每轮 100 个并发请求争抢最后 1 个额度，恰好 1 个成功
  - SC-005：首次调用起算 1 分钟窗口结束后 51.619ms 第一次被放行；滑动窗口 65.7102ms；日历对齐 27.6815ms
  - SC-009（各 500 次）：直连首字节 P50 568.3µs、P95 1.1118ms；经 TGW P50 5.7606ms、P95 17.9266ms；P95 增加 16.8148ms（上限 100 毫秒）
  - SC-011：全部成员下架时 5.4 毫秒内收到 503，Retry-After=2
  - SC-105：空闲 30 次提交 P95=241.178ms；队列 100+ 且执行位占满时 10 次提交 P95=194.3751ms
  - SC-110：进入等待额度后 60 秒自动恢复并完成，全程无人工介入
  - SC-111：5 对高/低优先级任务共耗时 2m3s，全部自动完成让路与恢复
  - SC-112：高、中、低各 10 个共 30 个任务全部完成，没有一个进入让路中
  - SC-113：让路 13.02 小时后解除，waitQuotaMs=60001ms（上限 12h），未被判失败并最终完成
  - SC-116：单档 1 次走组 A；双档先走组 A 再走组 B

  机器：Windows，本机；命令：`go test -count=1 -timeout 20m -v ./tests/drill`。

---

## 增量任务：按模型判定健康状态、部分可用、配额试探与逐模型检测（FR-013 到 FR-020、FR-025、FR-033、FR-042、FR-049，2026-12-21）

按「规格先于实现」追加。起因是一次实测：一个聚合多家厂商的中转地址上，某个模型的真实调用收到 429「MiniMax 套餐资源限制或额度用完（2056 / 2067）」，
整个上游被下架到上游给的重置时间（其中一个长达两天多），同一地址上额度相互独立的其他模型一起停用，所在 token group 因此没有任何成员；
小请求的「立即检测」成功了，上游却不上架（当时规格只允许检测成功让「冷却结束的故障成员」上架）。
另外两点也在这次实测里暴露：上游给的重置时间不可靠（同一个上游曾「到点上架、下一个请求又 429」循环 80 多次，也有在重置时间之前就恢复的）；
到期的迁移只在选路、检测或改配置时才被触发，没有流量时看板一直停在旧状态（重置时间过了 94 秒，库里的状态仍是 `ejected`）。

使用者确认的四项决定（2026-12-21）：一次做完，不分两步；故障也只按模型计，整个上游下架只发生在它的模型全部下架时；
「立即检测」一次检测全部模型；不暂停等待切换模型。规格修订见 spec.md、data-model.md 2.5/2.10/3.1/3.2、contracts/dashboard-api.md 第 4/5/6/9/10/11 节、
contracts/gateway-api.md 4.3，来龙去脉在 plan.md「2026-12-21 的修订」。

- [X] T103 规格：上述各处回写，并新增「部分可用」状态与配额试探间隔（取 `health.cooldownMaxMs`，不新增设置项）
- [X] T104 迁移 `internal/store/migrations/009_member_runtime.sql`：新表 `member_runtime`（主键是上游与模型）；把升级前按上游记的下架、限流退避与恢复期分摊到该上游的每一个模型，上游级只留凭据失效与阈值下架。v0.4 分支已有同编号的 `009_openworker_kind.sql`，迁移按文件名登记，两者不冲突；本迁移的测试文件名带 `member`，避免与 v0.4 的 `migrate009_test.go` 同名
- [X] T105 模型与存储：`model.MemberRuntime`、`model.StatePartial`；`model.UpstreamRuntime` 只留上游级字段；`internal/store/runtime.go` 读写两级快照；模型从上游的模型列表里移除时删除它的运行状态
- [X] T106 健康状态机 `internal/health`：成员级状态机（故障、限流退避、配额耗尽、模型不存在、恢复期）与上游级状态机（人工下架、凭据失效、阈值）；配额耗尽下架后每满一个试探间隔放行一次试探，重复的配额耗尽信号不改写下架开始时间、不重复记事件；检测成功使已下架的模型立即上架；`Status`/`Statuses`/`MemberStatus` 汇总出在架、部分可用、下架；`RefreshAll` 与 `RunRefreshLoop` 主动推进到期的迁移
- [X] T107 网关：结果记在该次调用所用模型的成员上；选路按「上游 + 模型」判断；503 的可重试提示把各成员的下一次试探时刻计算在内
- [X] T108 探测：立即检测对模型列表里的每个模型各发一次请求，逐个模型给出结果；巡检只探测等待试探的成员；调用记录的模型名写成 `(探测) <上游>/<模型>`，事件写明模型
- [X] T109 看板接口：上游的 `runtime` 增加 `models` 与 `partial` 状态；`probe` 的响应增加 `results`；总览增加 `partial` 并修正 `upstreams.needsManual` 从不计数的问题；token group 成员的状态按成员给出；`cmd/tgw/main.go` 启动时加载成员运行状态，并启动每秒一次的到期推进
- [X] T110 看板：上游页的状态列与「原因与恢复」列逐个模型给出；检测弹窗逐个模型列出结果；总览增加「部分可用」；事件视图在对象后面写明模型；Token组表单的说明改为按模型判断
- [X] T111 测试：健康状态机的单元测试按模型重写并新增用例；迁移测试；集成测试覆盖部分可用、逐模型检测、配额试探、检测上架、到期推进；端到端演练验证真实进程里的定时推进与逐模型检测；`scripts/check.ps1 -WithDrill` 与看板 e2e 的验证记录

**Checkpoint**: 一个中转地址上的多个模型各自上下架：某个模型报配额耗尽时上游显示「部分可用」，调用继续由其他模型承接；对它点「立即检测」，恢复正常的模型立即上架；没有任何流量时，到期的状态也会自己变回「在架」

**验证记录（2026-12-21）**

环境：Windows Server 2022 虚拟机、Go 1.26.11。在 v0.3 的独立工作树里执行（主工作区当时停在 v0.4 分支，有未提交的改动）。

- `scripts/check.ps1`：gofmt、go vet、go test（含 `tests/integration`）、看板 lint、Prettier 全部通过；`vitest` 21 个文件 150 个用例通过。
- 端到端演练：`go test -count=1 -timeout 20m -v ./tests/drill`，`ok tgw/tests/drill 663.496s`，27 个通过、3 个跳过（需要真实额度与 `TGW_T163_*` 的三个）。
  - 新增 `TestS2QuotaResetsWithoutTraffic`：配额耗尽下架后 8 秒（演练把冷却上限定为 8 秒）放行一次试探，上游仍返回 429，保持下架、开始时间不变、下一次试探推后；
    上游给的重置时间过后 **511 毫秒**，期间没有任何请求，进程里每秒一次的定时推进让上游重新上架并记了「窗口已重置」的事件（规格 FR-049、SC-006）。
  - 新增 `TestS8ProbeCoversEveryModel`：对有两个模型的上游点一次立即检测，向上游发 2 次请求，结果与调用记录各 2 条。
  - 原有成功标准复测：SC-001 四类失败合计 200 个样本成功率 100.00%；SC-002 A 下架后 20 次调用全部成功、A 的请求数保持 6；
    SC-003 冷却结束到 A 第一次成功承接 51.0906ms、恢复期间 13 次调用失败 0 次；SC-009 首字节 P95 增加 13.8504ms（上限 100 毫秒）；
    SC-011 全部成员下架时 9.6 毫秒内收到 503。
  - 第一次整轮运行里 `TestV3DrillDefaultLayoutMigrationAndRestart`（SC-204）失败过一次：代理会话的 `TEMP` 是 8.3 短路径，
    这个用例拿它与网关报告的完整路径比较。与本次改动无关；把 `TEMP`、`TMP` 改成完整路径后通过。上面记录的是改过之后的那一轮。
- 看板 e2e：`scripts/build.ps1` 构建之后，`web` 下 `TGW_E2E_CHANNEL=msedge npm run test:e2e`，7 个用例通过（1.5 分钟）。
  `dashboard.spec.ts` 的「上游恢复后重新上架」一步改为同时核对弹窗里逐个模型的那一行（弹窗里现在有汇总与明细两处「成功」）。
- 单元与集成测试：
  - `internal/health` 共 14 个用例：原有 9 个按模型重写（`health_test.go`、`health_manual_test.go`），
    新增 `TestFailuresAndStatesArePerModel`、`TestQuotaTrialBeforeReset`、`TestProbeSuccessRelistsImmediately`、
    `TestRefreshAllAdvancesWithoutTraffic`、`TestStatusFollowsUpstreamLevel`（`health_member_test.go`）。测试抓到过一个缺陷：
    最初的 `Selectable` 没有判断故障成员的冷却是否已到，冷却期内也会被当成试探放行，已修正并由 `TestEjectAfterConsecutiveFailures` 守住。
  - `internal/store`：`TestMigration009SpreadsRuntimeToMembers`（从 008 的库升级后各模型的状态）、`TestRuntimeAndSnapshot`（两级快照的读写、移除模型时删除状态）。
  - `tests/integration`：新增 `per_model_test.go` 的 `TestPerModelProbeCoversEveryModel`、`TestPerModelProbeSuccessRelistsQuotaEjectedModel`、
    `TestPerModelQuotaTrialWithRealTraffic`、`TestTimeBasedTransitionsWithoutTraffic`；`TestUS1SameUpstreamMultipleMembers` 原先断言
    「一个模型连续失败后整个上游一起下架」，改为断言「只有出问题的模型下架、上游显示部分可用、调用仍由另一个模型承接」。
  - 看板：`upstreams.test.tsx` 新增 4 个用例，`events.test.tsx`、`StateTag.test.tsx` 各新增 1 个。
- 迁移预演：对使用者运行中的库用 SQLite 的备份接口取一份只读快照，在副本上执行 `009_member_runtime.sql`：每个上游的每个模型各得一行，
  因配额耗尽下架的上游，它的模型带着原来的开始时间与重置时间进入成员表，在架上游的模型保持恢复期，上游级的旧列清空；
  `PRAGMA integrity_check` 为 ok。副本随后删除，运行中的库没有被写入。

---

## Dependencies & Execution Order

### Phase Dependencies

- **Setup（Phase 1）**：无依赖。T001 必须最先完成，T002 到 T005 依赖 T001
- **Foundational（Phase 2）**：依赖 Phase 1，阻塞所有用户故事。其中 T019 要尽早做，它的结果决定 User Story 6 能否按计划进行
- **用户故事（Phase 3 起）**：都依赖 Phase 2。建议顺序 US1 → US2 → US3 → US5 → US4 → US6 → US7 → US8 → US9
- **Polish（Phase 12）**：依赖所有要做的故事完成

### User Story Dependencies

- **US1**：只依赖 Phase 2。它提供请求编排、转发引擎与配置接口，后面的故事都在它之上扩展
- **US2、US3、US5**：依赖 US1 的转发与编排（T026、T030）。三者改动的文件不同（`internal/health`、`internal/threshold`、`internal/protocol`），但都要改 `internal/gateway/attempt.go` 与 `handler.go`，所以按顺序做，不要并行
- **US4**：依赖 US1 的接口；阈值页依赖 US3，上游页的上下架与检测按钮依赖 US2 与 US8。建议放在 US2、US3 之后
- **US6**：依赖 US1 与 T019 的结论；转换只在 US1 的透传之外加一条分支
- **US7、US8、US9**：分别依赖调用记录（US1）、健康状态机（US2）、选路（US1）

### Within Each User Story

- 先写测试并确认失败，再写实现
- 一个故事做完并到达 Checkpoint 后再开始下一个
- 改 `internal/gateway/` 下同一批文件的任务不要并行

### Parallel Opportunities

- Phase 1：T003、T004、T005 可以并行
- Phase 2：T006、T007、T009、T010、T018 文件互不重叠，可以并行；T008 依赖 T007 的加密封装，T011 依赖 T008 与 T009
- 每个故事的测试任务（标了 `[P]` 的）可以并行
- 看板的各个页面（T063 到 T069）文件互不重叠，接口就绪后可以并行

---

## Parallel Example: Phase 2

```bash
# 互不重叠的基础任务一起做：
Task: "T006 配置与数据目录 in internal/config/"
Task: "T007 主密钥、凭据加密与 Key 指纹 in internal/crypto/"
Task: "T009 领域模型 in internal/model/"
Task: "T018 假上游 in tools/fakeupstream/"
```

---

## Implementation Strategy

### MVP First

1. 完成 Phase 1 与 Phase 2
2. 完成 US1：通过接口就能完成配置并发起调用
3. **停下来验证**：按 US1 的 Independent Test 检查
4. 接着做 US2、US3、US5（三个 P1 的核心行为），每做完一个验证一次
5. 再做 US4（看板页面）。到这里，spec.md 的五个 P1 故事全部可用，这是对使用者而言的最小可用版本

### Incremental Delivery

1. 基础设施 → US1 → US2 → US3 → US5 → US4：每个故事独立可测
2. 然后 US6（协议转换）、US7（调用日志页）、US8（探测）
3. 最后 US9（会话粘滞）与 Polish

### 单人顺序执行

这份清单按单人（或单个 agent）顺序执行来安排：故事之间有共同改动的文件，按建议顺序做最稳。标了 `[P]` 的任务只有在确实由多个执行者并行时才同时进行。

---

## Notes

- `[P]` 任务：改动的文件互不重叠，且不依赖未完成的任务
- `[Story]` 标签把任务对应到 spec.md 的用户故事
- 每个故事的 Checkpoint 就是它的 Independent Test
- T001 会改动本机环境（安装 Go）。T052 需要真实的 Claude Code 与真实的上游 Key。这两个任务执行前先向使用者确认
- 升级协议转换库的版本后必须重跑 T053 的样本测试
- 实现中发现规格有问题时，先改 spec.md 再改实现（宪章「开发与验证流程」）

---

## 实施落地说明（2026-12-06）

79 条已完成，4 条未勾选（见本节末尾）。这份清单是编码之前写的，预估的文件名与实际落地有出入；
功能都已实现并通过验证（`scripts/check.ps1 -WithDrill` 与看板的冒烟测试），下面只列需要知道的差异。

### 文件位置与清单不同的任务

| 任务 | 清单里写的 | 实际位置 |
| --- | --- | --- |
| T011、T012、T016、T017、T029、T036、T042、T073 | `internal/store/config_entities.go`、`threshold_windows` 等 | `internal/store/` 按实体拆分：`upstreams.go`、`groups.go`、`keys.go`、`thresholds.go`、`threshold_tx.go`、`settings.go`、`events.go`、`calls.go`、`runtime.go`、`retention.go`、`snapshot.go`；默认值在 `internal/model/settings.go` |
| T014、T023、T024、T038、T044、T059、T060、T061 | `internal/admin/keys.go`、`upstreams.go`、`groups.go`、`thresholds.go`、`settings.go`、`stats_test.go`、`settings_test.go`、`guard_test.go` | `internal/admin/`：`api.go`（路由、会话、变更通知）、`guard.go`、`resources.go`（上游与模型）、`resources2.go`（对外 Key 与阈值）、`records.go`（调用记录、事件、设置）、`stats.go`、`stream.go`。这个包没有独立的单元测试文件，行为由 `tests/integration` 覆盖 |
| T026、T030、T037 | `internal/gateway/handler.go`、`record.go`、`attempt.go`、`forward.go` | `internal/gateway/gateway.go`（入站端点、编排与记录）、`forward.go`（转发与尝试循环）、`client.go`、`url.go` |
| T027、T048、T049、T050、T051 | `internal/protocol/openai.go`、`anthropic.go`、`models.go`、`forward_headers.go` | 两种入站协议的差异集中在一个协议枚举上，端点在 `internal/gateway/gateway.go`；请求头在 `internal/protocol/headers.go`，分帧在 `sse.go`，其余在 `errors.go` 与 `usage.go` |
| T031、T034、T035 | `internal/health/state.go`、`state_test.go`、`internal/signals/rules.go` | `internal/health/health.go` 与 `health_test.go`；配额耗尽规则在 `internal/signals/classify.go` |
| T040、T042、T043 | `internal/threshold/engine.go`、`engine_test.go`、`refund.go` | `internal/threshold/threshold.go` 与 `threshold_test.go` |
| T021、T022、T033、T041、T047 | `us1_basic_test.go`、`us1_auth_test.go`、`us2_failover_test.go`、`us5_passthrough_test.go` | `tests/integration/us1_test.go`、`us2_test.go`、`us3_test.go`、`us5_test.go`；探测、巡检与粘滞的用例在 `probe_affinity_test.go`，访问保护与统计在 `security_admin_test.go` |
| T053 | 对照测试写在 `convert_test.go` | 样本在 `internal/convert/testdata/{openai_to_claude,claude_to_openai}/`（各 8 份），对照测试是 `golden_test.go` |
| T063 | 独立的 `web/src/pages/Setup.tsx` | 并入 `web/src/pages/Overview.tsx`：没有任何配置时显示 |
| T070 | 测试在 `web/src/pages/__tests__/` | 还分布在 `web/src/components/__tests__/` 与 `web/src/api/__tests__/` |
| T074、T076、T077 | `internal/probe/probe_test.go`、`scheduler.go`、`internal/routing/affinity.go` | 巡检在 `internal/probe/probe.go` 的 `Scheduler`；会话粘滞在 `internal/routing/routing.go`（选路）与 `internal/gateway/gateway.go`（会话标识与记忆）；用例在 `tests/integration/probe_affinity_test.go` |

### 与清单的描述不同的做法

- **命令**：清单多处写 `go test ./...`。它会钻进 `web/node_modules`（某个前端依赖自带 Go 源码）而失败，
  所以统一改用 `scripts/check.ps1`（显式的包列表），T005 与各处 Checkpoint 的命令以此为准。
- **演练**：`tests/drill` 启动的是真实的 TGW 进程（当场构建，用环境变量 `TGW_LISTEN` 监听临时端口），
  不只是进程内的接线。演练把冷却缩短到 2 秒，否则要按规格默认值等 30 秒到 10 分钟。
- **行为上的补充**（已回写到规格、契约与计划，见 plan.md「实施后的修订」）：上游地址的拼接规则、
  环境变量 `TGW_LISTEN`、每一条调用记录写入后都推送 `calls.changed`、调用列表带每次尝试、探测记录的模型名。
- **T083 与检查清单**：规格与计划已回写。`checklists/gateway.md` 是评审者持有的清单，实现得到的证据
  （演练记录、`TestNoCredentialLeak`、`TestStreamPushesChanges` 等）都在，清单上的勾留给评审者来打。

### 没有勾选的任务

| 任务 | 状态 |
| --- | --- |
| T079 | 风险提示与监听范围已验证（演练的 `TestListenAddressScope`：监听 `127.0.0.1` 时经本机的其他地址连不上，改成 `0.0.0.0` 后可以访问）。WSL 与容器里的实际可达性没有验证：实施所用的机器上没有这两种环境。README 里写了做法与防火墙提示。**2026-12-12 用户决定：先不继续**（保持未勾选，不结案） |
| T082 | S1 至 S8、S10、S12 已由自动化测试覆盖，结果记在 `checklists/requirements.md` 的 Notes。S9 与 S11 的 WSL / 容器部分依赖 T052、T079，所以整条任务还不算完成。**2026-12-12 用户决定：先不继续**（随 T079 挂起） |

### v0.3 缓存感知路由（FR-063 至 FR-066）

- 迁移 011 为旧组保留上游级粘滞，历史调用的缓存读写未知。验证见 `TestMigration011LegacyGroups`。
- 组级策略和会话识别见 `TestSessionSourcesAndIndexOrdering`、`TestCacheRoutingRebindAndStats`、`TestUS9SessionAffinity`。进程级演练 `TestSC013CacheRouting` 通过看板接口读取每次成功的成员。
- `TestCacheCounters` 验证流式累计量、零值、OpenAI、DeepSeek 和 Anthropic 口径。`TestStableToolPrefix` 核对工具定义顺序和数值精度。`TestCacheProjectPreference` 验证同项目偏好、项目隔离和任务执行与 Key 的归属关系。
- `web/src/pages/__tests__/overview.test.tsx` 中「缓存分析仅按报告量汇总并区分未报告的写入量」核对加权比率。`web/e2e/dashboard.spec.ts` 在浏览器里检查调度策略保存、调用明细和总览入口。

### 2026-12-26 看板用量显示（FR-066）

- [x] 复用 Token 格式化和提示组件，统一看板统计与明细，保留完整数值和阈值编辑精度。见 `web/src/lib/__tests__/format.test.ts` 的「千用 K，百万及以上用 M，保留零与未知的区别」及 `web/src/pages/__tests__/thresholds.test.tsx` 的「修改已有的流量阈值时，按数值回填数量级，不改上限也能原样保存」。
- [x] 接入已有缓存统计，区分读取、未命中、写入、零与未上报。见 `web/src/pages/__tests__/overview.test.tsx` 的「缓存统计保留已上报的零，未报告读取的请求不参与未命中量」「读取量大于输入时，不显示负的未命中量，也不用其他成员抵消异常」和 `web/src/pages/__tests__/calls.test.tsx` 的「调用与每次尝试分别计算缓存未命中量，写入零和未上报分开显示」。
- [x] `scripts/check.ps1` 通过，含 Go 检查和看板 31 个文件的 207 项测试。独立构建后 `npm --prefix web run test:e2e` 通过 9 项。`web/e2e/dashboard.spec.ts` 的「从零配置到无感切换：引导页 → 上游 → Token组 → 对外 Key → 调用 → 实时刷新」用流式与非流式混合样本核对 2.00M 读取、500K 未命中、写入未上报和悬停精确值。收窄表格并补充异常样本处理后重新构建，定向复验该文件 4 项全部通过。
