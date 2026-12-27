# TGW：给代理的工作说明

TGW（Token & Task Gateway）是本机运行、带看板的大模型词元网关与任务网关（Go + React）——既是词元网关，更是任务网关。这个仓库按 Spec Kit 的流程演进：规格、计划、任务清单在 `specs/` 下按功能分目录，代码是它们的实现。
目前有八个功能目录：`specs/001-token-gateway/`（网关）、`specs/002-task-scheduler/`（v0.2 的长任务调度，已在 v0.5 阶段四退役，代码删除，规格留作历史）、`specs/003-project-workspace/`（v0.3 的项目工作区、Spec Kit 三步闭环、`.tgw`/`.tmp` 隐藏目录布局、项目记忆与本地 RAG 知识库）、`specs/004-task-acceptance/`（任务交付验收）、`specs/005-dashboard-usability/`（看板易用性与任务配置输出）、`specs/006-openworker-execution/`（v0.4 的 OpenWorker 执行引擎，已在 v0.5 阶段四退役）、`specs/007-desktop-continuity/`（v0.5 配套·首次使用引导）、`specs/008-openworker-workbench/`（v0.5 主规格·OpenWorker 任务工作台，已构建发行候选版、尚未正式验收）。

## 先查 GitHub，再决定是否自研

- 新增、扩展或替换功能时，先查仓库已有能力、标准库和锁定依赖，同时在 GitHub 查找成熟开源方案。已有可核验的调研可先复用，版本或需求变化时补查。确认适用方案后再拆开发任务、写实现。修复旧功能时也要检查出错的通用逻辑能否直接复用。
- 优先采用能满足需求的现成实现。核对官方仓库的源码、版本与维护记录、许可证及分发义务、平台兼容性、依赖成本、数据去向和测试覆盖。按项目约束验证关键行为，不能只看星数或 README。搜索只用公开的通用技术描述，禁止上传项目内容、用户数据或凭据。
- 在对应功能的 `plan.md` 或调研记录里留下候选仓库链接、评估版本、取舍与验证依据。`spec.md` 写用户可观察的行为和验收条件，`tasks.md` 优先安排接入、适配和回归验证。选用新依赖时固定版本、同步锁文件和必要的许可声明。
- 仅对现成方案无法覆盖的部分自行实现，写明缺口、复现用例和保留范围。上游行为不符时优先配置、适配或向上游反馈。禁止无依据地重写通用组件、复制上游整套实现或为引库削弱既有安全、离线、性能与兼容要求。无法联网核实时记录未核实项，不把“没查到”当作自研理由。

## 规格先于实现

改任何「程序做什么」之前，先找到规格里对应的条目并更新它，再改代码。规格与代码不一致时，以更新后的规格为准，并把不一致之处回写到 `spec.md`（任务 T083 就是这件事）。

网关（v0.1）：

| 要改的东西 | 先读 |
| --- | --- |
| 对外接口的行为（错误码、响应头、流式、切换时调用方看到什么） | `specs/001-token-gateway/contracts/gateway-api.md` |
| 看板接口的字段与状态码 | `specs/001-token-gateway/contracts/dashboard-api.md` |
| 表、约束、上游状态迁移、统计口径 | `specs/001-token-gateway/data-model.md` |
| 默认值、验收目标（SC-001 到 SC-012）、假设 | `specs/001-token-gateway/spec.md` |
| 为什么这样选型（存储、事务、协议转换库、看板访问保护） | `specs/001-token-gateway/research.md` 第 13 节；一手证据在 `research/` |
| 某个行为当初为什么这样实现、对应哪条规格 | `specs/001-token-gateway/tasks.md` 里按任务编号查 |

长任务调度（v0.2，旧任务调度与 agent 适配已在 v0.5 阶段四退役，提交 `2edf301`；下表只作规格与历史参考，新任务看 008）：

| 要改的东西 | 先读 |
| --- | --- |
| 任务的状态机、让路规则、重试间隔、默认值、验收目标（SC-101 到 SC-117） | `specs/002-task-scheduler/spec.md` |
| 状态迁移表、任务的表与约束、迁移 | `specs/002-task-scheduler/data-model.md` |
| 调度器为什么是单 goroutine 的事件循环、agent 适配器、提示词组装、包之间的依赖方向 | `specs/002-task-scheduler/plan.md` |
| 任务、agent、调度设置的看板接口 | `specs/002-task-scheduler/contracts/dashboard-api.md` |
| `tgw task ...` 子命令、退出码、输出格式 | `specs/002-task-scheduler/contracts/cli.md` |
| 网关的 `POST /v1/responses`（Codex 用） | `specs/002-task-scheduler/contracts/gateway-responses.md`；鉴权、请求标识、可重试提示沿用 001 的 `gateway-api.md` |
| agent 在无人值守下的真实行为（命令行参数、会话续接、遇到限流的表现、事件流） | `specs/002-task-scheduler/research/2026-12-11-probe.md`，每项结论标了日期与 agent 版本；换 agent 版本前先复核 |
| 某条需求有没有被验证、证据是哪个测试 | `specs/002-task-scheduler/checklists/requirements.md`、`architecture.md`；完成说明在 `tasks.md` 里按任务编号查 |

项目工作区与系统配置（v0.3）：

| 要改的东西 | 先读 |
| --- | --- |
| 项目工作区、Spec Kit 三步闭环、`.tgw`/`.tmp` 目录、记忆/附件/RAG 需求与验收目标（SC-201 到 SC-210） | `specs/003-project-workspace/spec.md` |
| `.tgw`/`.tmp` 目录布局、隐藏属性、旧 `./data` 迁移、FTS5 检索、记忆脱敏与注入设计 | `specs/003-project-workspace/plan.md` |
| 迁移 `005_workspace.sql`、5 张新表（项目/规范/草稿/附件/RAG）与 `rag_fts` 虚拟表 | `specs/003-project-workspace/data-model.md` |
| 项目、规范、草稿、附件、记忆、RAG、系统配置与 SSE 新事件的接口契约 | `specs/003-project-workspace/contracts/dashboard-api.md` |
| 某条 v0.3 需求有没有被验证、证据是哪个测试 | `specs/003-project-workspace/checklists/requirements.md`；完成说明在 `specs/003-project-workspace/tasks.md` |

任务验收（v0.3）：

| 要改的东西 | 先读 |
| --- | --- |
| 三种验收方式、自动与人工与双重验收、退回与返工、草稿多前置依赖、验收目标（SC-301 到 SC-307） | `specs/004-task-acceptance/spec.md` |
| 交付摘要怎么算、可信检查预设能做什么、检查副本的边界（没有操作系统级隔离） | `specs/004-task-acceptance/evidence.md`、`plan.md` |
| 验收相关的看板与命令行接口 | `specs/004-task-acceptance/contracts/dashboard-api.md`，命令行部分并入 `specs/002-task-scheduler/contracts/cli.md` |
| 某条验收需求有没有被验证 | `specs/004-task-acceptance/checklists/requirements.md`；完成说明在 `tasks.md` |

看板易用性（v0.3）：导航与布局、分阶段引导、查找入口、任务表单的辅助编写 SPEC、任务详情的结果展示，见 `specs/005-dashboard-usability/spec.md`。

OpenWorker 执行引擎（v0.4，已在 v0.5 阶段四退役：提交 `2edf301` 删除旧调度器、agent 适配器、workerproto、workertools、`tools/openworker-bridge/` 与第三方 harness 快照/Rust 发行物；下表与 006 的 Rust 构建说明只作历史参考）：

| 要改的东西 | 先读 |
| --- | --- |
| 领取无人值守开发任务、判断依赖、恢复工作、执行验证和回填证据 | 先读 `specs/006-openworker-execution/tasks.md` 与 `quickstart.md`，按任务编号定位完成条件 |
| 执行和验收轮次、预算预扣、计时、唯一键、事务、事件游标、清理 | `specs/006-openworker-execution/data-model.md` |
| 引擎的启用与授权、工具与文件写入、审批与恢复、交付与隔离（FR-501 到 FR-519，SC-501 到 SC-511）、已确认的评审决定 | `specs/006-openworker-execution/spec.md` |
| 为什么嵌入 Rust SDK、源码怎么引入与打补丁、构建事实（两个可执行文件、release 构建）、工具与路径规则、新增的表、对 002 到 005 的修订 | `specs/006-openworker-execution/plan.md` |
| TGW 与引擎之间的帧、四种编号、状态裁决顺序、崩溃窗口、看板与命令行增量、引擎侧的实测约束 | `specs/006-openworker-execution/contracts/execution.md` |
| 上游源码事实与每个结论的行号 | `specs/001-token-gateway/research/openworker-2026-12-18.md`；Phase 1 在真实引擎上的实测数字与证据位置在 `specs/006-openworker-execution/research/2026-12-18-engine-probe.md` |
| 单次尝试补丁、假上游与核对脚本 | `specs/006-openworker-execution/research/probe/` |

OpenWorker 任务工作台（v0.5，已构建发行候选版、尚未正式验收；008 为主规格、007 为配套，旧任务系统已在阶段四退役）：

阶段四退役（提交 `2edf301`）已删除旧任务页与任务执行组件、`internal/scheduler`、`internal/agent`、`internal/workerproto`、`internal/workertools`、受管 OpenWorker Rust 引擎及相关脚本/发行物。任务只由 OpenWorker 侧车保存与调度（`third_party/openworker/app/`），旧任务不迁移、不查询；工作台停用或未启用不影响 Token 网关。当前各任务做到哪、哪些未验收见 `specs/008-openworker-workbench/tasks.md` 与[验收矩阵](specs/008-openworker-workbench/checklists/requirements.md)。

| 要改的东西 | 先读 |
| --- | --- |
| 产品定位、用户决定、范围、四个阶段与完成门槛 | `specs/008-openworker-workbench/spec.md`「版本决定与用户场景」 |
| 用户故事、功能要求（FR-701 至 FR-723）、成功标准（SC-701 至 SC-717）、边角案例 | `specs/008-openworker-workbench/spec.md` |
| 上游 OpenWorker 现状、TGW 能力对照与证据行号、未核实项、方案取舍 | `specs/008-openworker-workbench/research.md`；前序调研 `specs/001-token-gateway/research/openworker-workbench-2026-12-26.md` |
| 某条 v0.5 需求要验证什么、必交什么证据 | `specs/008-openworker-workbench/checklists/requirements.md` |
| 某条 v0.5 任务做到哪、依赖与完成判据 | `specs/008-openworker-workbench/tasks.md`（T701 至 T750，按四阶段）；方案见 `plan.md`，数据与接口见 `data-model.md`、`contracts/` |
| 首次使用引导（网关侧客户端接入、P2 后台提醒） | `specs/007-desktop-continuity/spec.md` 与 `specs/007-desktop-continuity/checklists/requirements.md` |

项目原则与流程约束在 `.specify/memory/constitution.md`，修改流程前先读它。

## 代码结构

| 位置 | 职责 | 依赖哪些内部包 |
| --- | --- | --- |
| `cmd/tgw/` | 程序入口。无参数为启动服务（默认 `.tgw`/`.tmp` 布局，`--data-dir` 兼容旧布局，装配看板与工作台界面），`tgw task …` 为命令行 | 装配下面各个包 |
| `internal/workspace/` | v0.3 工作区文件系统层：`.tgw`/`.tmp` 目录布局、Windows 隐藏属性、`.tgw-bootstrap.json` 引导文件、旧 `./data` 无损复制迁移、路径防穿越 `SafeJoin`、`.tmp` 占用统计与安全清理、脱敏记忆归档与摘要抽取、附件 50MB 落盘、RAG 文件落盘、Spec Kit 目录探测与 `tasks.md` 拆解 | `model` |
| `internal/workbench/` | v0.5 工作台宿主层：侧车生命周期与组件核对、`/workbench/` 静态托管与同源代理/WS 票据（受管会话只订阅）、外联设置与固定动作、任务类接口校验转发、evaluate 准入与额度让路纯计算、网关调用证据、冻结检查证据与项目资料证据（脱敏记忆/RAG）；不保存任务状态或任务表 | `model`、`store`、`workspace`、`acceptance`、`taskexec`、`crypto` |
| `internal/taskexec/` | 启动与终止子进程（整棵进程树）、读它的输出、等它结束。验收检查副本与工作台侧车生命周期使用；不知道任务状态机 | 无 |
| `internal/acceptance/` | v0.3/v0.5 交付验收执行器：计算工作目录的交付摘要、列出快照范围内的文件与摘要、在独立副本上运行冻结的检查预设；v0.5 迁入检查锁定与漂移复核（原 `workertools/check.go`）、执行策略路径与附件核对。只返回证据，不写任务状态，也没有操作系统级的隔离 | `model`、`taskexec` |
| `internal/store/` | 存储层。v0.1/v0.2 的网关表，v0.3 的项目、规范会话、草稿队列、附件、RAG 文档与 FTS5 `trigram` 索引，以及 v0.5 迁移 020–023（工作台专属 Key 密文、调用记录工作台归属列、项目空间 `space` 隔离、规范生成请求去重）——**全部共用同一个 SQLite 文件与事务**；不建工作台任务表 | `crypto`、`model` |
| `internal/admin/` | 看板后端接口：上游、token group、Key、阈值、调用记录（含工作台任务/轮次/会话筛选），v0.3 的项目、Spec 三步闭环、草稿、附件、记忆、RAG、系统目录与清理，v0.5 的工作台启停/专属 Key/模型清单、任务类接口校验转发、工作台项目空间/规范生成修订/草稿批量派发 | 依赖 `workbench` 管理侧车与转发，依赖 `workspace` 做文件操作；不直接改任务状态 |
| `internal/gateway/` | 转发编排：鉴权、选路、切换、组帧。入站有三种协议——OpenAI Chat Completions、Anthropic Messages、**OpenAI Responses**（v0.2 新增，只用于入站，没有 Responses 协议的上游）。另从请求头读执行标识与 v0.5 `X-TGW-Workbench-Session/Task/Round` 写入调用记录；不依赖任务组件 | 不依赖 `workbench` |
| `internal/convert/` | 协议转换。v0.2 加了 Responses 与另外两种协议互转的格式映射、14 份 golden 样本（`testdata/`），以及用官方 SDK 消费转换结果的测试 | `model` |
| `internal/cli/` | `tgw task` 子命令；v0.5 起是工作台接口的普通客户端（提交、列表、详情、跟随、控制、验收，旧数字编号退出 4，不代用户批准）。先取会话凭证，不绕过访问保护，也不直接改数据库 | `config`、`model`、`store`、`workspace` |
| `third_party/openworker/app/` | v0.5 上游 OpenWorker 桌面应用固定快照（最小集，`upstream/` 原文不改）、补丁 `patches/`（16 条，0001–0016）、`manifest.json`、依赖许可 `licenses/`；合成副本 `build/` 被 git 忽略、不入库。构建与核对脚本：`scripts/workbench-manifest.py`、`workbench-build.ps1`、`workbench-tests.ps1`、`workbench-audit.ps1`、`workbench-licenses.py`、`workbench-release.py` | —（构建期依赖 Python 3.12/PyInstaller 与 Node/Vite） |
| `desktop-starters/` | Electron 桌面壳；`scripts/prepare.mjs` 与 `workbench-package.mjs` 把 `dist/workbench` 复制并核对到 `resources/gateway/workbench`，许可随包到 `licenses/workbench` | — |
| `tools/fakeupstream/` | 假上游；网关协议与演练里扮演上游 | — |
| `tests/integration/` | 进程内的集成测试（网关、鉴权、转换、workspace 等；旧任务与验收演练随阶段四删除或改写） | — |
| `tests/drill/` | 端到端演练（真实 TGW 进程 + 假上游，真实时钟）；`v5_workbench_test.go`、`v5_upgrade_test.go` 覆盖工作台入口停用、SC-712 升级对等、旧编号 CLI 与假侧车留存；旧调度/受管引擎演练已随 `2edf301` 删除 | — |
| `web/src/pages/` | 看板页面：v0.3 的 `Projects.tsx`、`ProjectDetail.tsx`、`SystemConfig.tsx`，v0.5 新增 `Workbench.tsx`（任务工作台入口/启用）与 `Retired.tsx`（旧任务地址退役提示），`Calls.tsx` 加工作台任务/轮次/会话筛选与深链；旧 `Tasks.tsx`、`Agents.tsx` 与任务执行组件在阶段四删除 | — |

改动时守住这几条边界：任务只由 OpenWorker 侧车保存与调度，`admin` 与 `cli` 不直接写任务状态（`admin` 只校验转发、计算规则或读证据）；`workbench` 不落任务表，只做生命周期/代理/纯计算/只读证据；`taskexec` 不 import 任务组件或存储；`acceptance` 只返回证据，不写任务状态；`workspace` 不 import `store`/`admin`；`gateway` 不依赖任务组件，也不判断上游健康、不读写阈值，只读调用记录的结果。侧车收尾时先完成归档与规范回填再宣布终态。

## 验证

改完代码后按下表验证，全部通过才算完成。每一行对应一类改动，数字类的验收目标以演练结果为准。

| 改动 | 命令 | 说明 |
| --- | --- | --- |
| 任何 Go 代码或看板代码 | `scripts/check.ps1` | 格式、vet、单元与集成测试、看板的 lint 与组件测试；约 4 到 6 分半 |
| 转发、选路、健康判定、阈值、协议转换、`/v1/responses` | 再加 `scripts/check.ps1 -WithDrill` | 端到端演练：构建并启动真实的 TGW 进程，覆盖网关与 v5 工作台演练（旧调度/受管引擎演练已删，时长以实际为准） |
| 工作台（`internal/workbench`、`third_party/openworker/app` 补丁、项目空间） | `scripts/workbench-build.ps1 -CheckManifest`；`scripts/workbench-tests.ps1`（侧车 pytest 13 文件、界面 Vitest、Playwright 子集）；`scripts/workbench-audit.ps1`（外联与凭据审计）；再加 `scripts/check.ps1 -WithDrill` | `check.ps1` 在 Go/看板检查后执行工作台清单与补丁重放及工作台测试子集（`-Changed` 时仅工作台相关改动触发，`-Short` 跳过 Playwright）；构建侧车与界面用 `scripts/workbench-build.ps1`（Python 3.12、PyInstaller、Node/Vite），产物在 `dist/workbench/` 与 `internal/workbench/ui/dist/` |
| 看板页面 | 再加 `web` 下的 `npm run test:e2e` | 真实浏览器里的冒烟测试；**不在 `check.ps1` 里**，要单独运行。先运行 `scripts/build.ps1` |
| 看板的路由或地址栏 | 必须跑 `npm run test:e2e` | 组件测试用的是内存路由，查不出「真实浏览器里这个地址打不开」的问题。命令行打印的看板链接曾因此带着打不开的 `#/tasks/<编号>` 上线 |
| 默认值或成功标准 | 重跑演练并把结果记到 `spec.md` 的 Success Criteria 下方 | 记录写明日期、机器与命令 |

演练输出里的数字是验收证据：在日志里用 `SC-` 找到它们，原样抄进记录，不要凭印象写。

写文档或清单时引用的测试名、用例标题、文件路径，提交前用 `grep` 对照仓库核对该名字真实存在——
通配写法（`TestXxx*`）与「某某方向的用例」这类模糊指代不算证据，尤其不要引用一个 `t.Skip` 的测试。

### 验证节奏：先定向自检，最后集中整轮

- 开发期每个模块收尾时**只做轻量自检，不跑整轮**：只跑与改动相关的定向单测/组件测试、新演练场景的单项 `-run`、必要的冒烟；通过就提交检查点、更新 `.local/NOTES.md`，保持工作树干净。
- 等**所有开发完成后**，再做一次集中验证：整轮 `scripts/check.ps1 -WithDrill`、全量 `npm --prefix web run test:e2e` 及其他昂贵门槛，只跑一次。
- 集中验证失败时，先单独、串行复跑失败的用例确认原因（区分真实缺陷与偶发失败），定向修复后只重跑受影响部分；不要每次修改都重跑整轮。
- 秒级单测、组件测试以及新演练场景的首次运行不能推到收尾；可以推迟的只有整轮检查、全量浏览器矩阵这类昂贵门槛。
- 原因：整轮门禁不适合当迭代工具（T509 实测 5 轮 drill 共 115.7 分钟，定向 + 收尾一轮约 35 分钟）；但把所有验证都推到末尾会让真实宿主与集成问题集中暴露，返工更贵。
- `scripts/check.ps1` 的快速入口：`-Changed` 只跑相对 HEAD 改动涉及的 Go 包（非测试文件会带上反向依赖）与看板；`-Short` 跳过依赖真实时钟等待与计时的慢用例以及工作台 Playwright；`-DrillOnly -Run '<正则>'` 只跑匹配的演练（例如 `-DrillOnly -Run '^TestV5Drill'`）；`-WithDrill` 在所有其他检查之后**单独**跑演练，不与重包抢 CPU（并发时 SC-009 等计时用例会误报），前面的检查未通过会跳过演练。
- 演练默认 `-DrillParallel 4` 并行：不改用例代码，按名单把 `tests/drill` 的用例分给多个 `go test -run` 进程；计时敏感的用例（`check.ps1` 里的 `$drillSolo`）先独占串行跑完，其余按上次耗时最长优先分配；并行失败的用例自动串行复跑一次，复跑通过按并发干扰的偶发记录。`-DrillParallel 1` 改回单进程串行，日志在 `%TEMP%\tgw-drill-parallel\run-<PID>\`。v0.4 时期 59 项演练整包实测串行 22–24 分钟、4 路并行 638 秒（历史数字；v0.5 演练集已变化）。
- 测试金字塔：新增演练用例尽量短（单条 ≤10 秒）；准入与让路纯计算、证据与检查锁定放 `internal/workbench`/`internal/acceptance` 的测试，调度/预算/决定持久化放侧车 pytest，真实进程只留给协议与宿主接线。依赖真实时钟等待或计时的演练用例登记在 `scripts/check.ps1` 的 `$shortSkip` 名单里（`-Short` 会跳过它们），完整证据仍用不带 `-Short` 的演练。
- 工作台构建与测试：补丁在 `third_party/openworker/app/patches/`，原文快照不改；改上游行为先配置或补丁，再用 `scripts/workbench-manifest.py` 登记并 `scripts/workbench-build.ps1 -CheckManifest` 复核。构建侧车/界面用 `scripts/workbench-build.ps1`（Python 3.12 + PyInstaller onedir、Node/Vite；产物 `dist/workbench/` 与 `internal/workbench/ui/dist/`，重编约数分钟到十余分钟）；`scripts/workbench-tests.ps1` 跑侧车 pytest 与界面子集，`scripts/workbench-audit.ps1` 做外联/凭据审计。旧的 Rust 宿主/runner 构建脚本随受管引擎删除（`third_party/openworker/{build,dist}` 只是本机忽略缓存，不入库、不随包）。

## 环境

### 与机器无关的做法

- Go 不在 PATH 上时，用环境变量 `TGW_GOROOT` / `TGW_GOPATH` 告诉脚本它在哪里（Go 在 PATH 上时不用设）。`scripts/go-env.sh`（Git Bash）与 `scripts/go-env.ps1`（PowerShell）会设置 GOPATH、缓存位置与代理；`scripts/build.ps1`、`scripts/check.ps1`、`scripts/dev.ps1` 自己会加载。
- v0.4 的 Rust 工具链（`TGW_RUST_*`、`.local/rust-env.*`）与 OpenWorker harness 构建已随受管引擎退役，只作历史参考。v0.5 工作台构建需要 Python 3.12（含 PyInstaller）与 Node/Vite；装依赖时可设 `TGW_BUILD_PROXY`（见 `scripts/workbench-build.ps1` 头部说明），默认缓存目录 `%TEMP%\tgw-workbench` 用 `-Work` 指定。
- `go test ./...` 会钻进 `web/node_modules`（里面有 Go 源码）而失败。始终用显式的包列表，`scripts/check.ps1` 里有一份（新加的包只要在 `cmd`、`internal`、`tools` 之下就会被通配符带到）。
- 端到端演练与看板的 e2e 用环境变量 `TGW_LISTEN` 让网关监听别的端口，不占用默认的 8787。给测试或工具启动网关时也这样做。
- 看板的 e2e 对着**构建好的 `tgw.exe`** 跑，改了看板或 Go 代码后要先 `scripts/build.ps1`，否则测的是旧程序。Playwright 自带的浏览器没有下载时改用系统里已装的浏览器：`web` 下设 `TGW_E2E_CHANNEL`（`msedge` 或 `chrome`）再 `npm run test:e2e`。只改 Go 时 `scripts/build.ps1 -SkipWeb -Output tgw-e2e.exe` 可以省看板构建且不覆盖根目录的 `tgw.exe`；e2e 失败先用 `scripts/e2e-report.ps1 -List` 看摘要。
- 在 Git Bash 里通过 heredoc 把内容传给 python 或 shell 时会少一层反斜杠。改动里含反斜杠（正则、换行转义、转义的反引号）时用编辑工具直接写文件，写完用 `gofmt -l` 或 `tsc` 确认。
- 在 Git Bash 里用 `grep -r` 或 `find` 从仓库根目录扫整个仓库会钻进 `node_modules` 与 `.research-scratch/`，慢到超时。带上 `--include`、限定目录，或者用 `git ls-files` 拿到跟踪的文件再处理。
- PowerShell 里跑 `go test` 输出中文之前先 `[Console]::OutputEncoding = [Text.Encoding]::UTF8`，否则乱码。
- 真实的 agent 与真实的上游会消耗额度。`tests/drill/v2_real_test.go` 默认跳过，要设置 `TGW_T163_*` 才运行；动它之前先问使用者。接入信息由 `scripts/t163-real.ps1` 从本机配置读取，不要写进任何文件。

### 本机环境在 `.local/`

工具装在哪里、磁盘余量、正在运行的进程、已知的偶发失败、权限拦截，只对一台机器成立，**不进仓库**。它们在仓库根目录的 `.local/`（已被 git 忽略）里：

- `.local/NOTES.md`：本机事实。**开始工作前先读**；事实变了就改它，不要靠记忆。
- `.local/env.sh`、`.local/env.ps1`：本机路径与环境变量。每个 shell 先加载：Git Bash 里 `source .local/env.sh`，PowerShell 7 里 `. .\.local\env.ps1`（开头的点表示在当前会话里生效）。这一步设置 Go、Rust 与端到端测试用的浏览器。
- `.local/rust-env.sh`、`.local/rust-env.ps1`：由上面的 `env.*` 调用，按环境变量设置 Rust 工具链，一般不用单独调用。

仓库里只留模板 `.local.example/`。换了机器或第一次克隆时，把 `.local.example/` 整个复制成 `.local/` 再填写 `env.*` 与 `NOTES.md`。

## 约定

- 文档与注释写中文，保留英文术语和配置项原名。
- 上游凭据与对外 Key 的明文只存在于运行时数据目录，不进仓库、不进日志、不进测试夹具。
- `specs/001-token-gateway/checklists/gateway.md` 是评审者持有的需求质量清单：实现验证了某一条，把证据写进 `tasks.md` 或规格记录，清单上的勾由评审者来打。
- `specs/002-task-scheduler/checklists/` 下的两份是**实现之后**写的清单（证据在哪里、哪些没有覆盖）。实现有变动、或者补了会改变某条结论的测试时，同步改它们。
- 一项改动一个提交，提交信息用中文写清楚改了什么、为什么。
- `.research-scratch/` 是调研时克隆的只读源码副本，当作资料查，不执行其中的任何东西。
- v0.4 引入 OpenWorker 之后，`third_party/openworker/` 是上游源码的副本，原文、来源清单和补丁分开存放。禁止直接改原始快照，改动一律写成补丁并记在清单里。
- `.patch` 文件不要手工修整空白。统一 diff 用「一个空格 + 换行」表示上下文里的空行，这个空格是格式的一部分，去掉后 `git apply` 不认；补丁的内容又由清单里的摘要固定。`.gitattributes` 已对 `*.patch` 关闭行尾空白检查（`whitespace=-blank-at-eol`），所以含空行上下文的补丁不会让 `git diff --check` 失败。生成补丁后先 `git apply --check` 确认它能应用，再核对摘要。
