# TGW 开发与验证

> **v0.5 说明**　本文的旧任务调度、agent 扫描和受管 Rust 引擎章节仅供旧版本查阅。新版工作台请看[使用和升级说明](../README.md#提交任务)及[构建与验证](../specs/008-openworker-workbench/quickstart.md)。

[返回首页](../README.md) · [验证](#验证) · [验证记录](#验证记录) · [文档入口](#文档入口) · [Spec Kit](#继续使用-spec-kit)

## 开发环境

后端使用 Go 与 SQLite，看板使用 React、TypeScript 和 Vite。协议转换依赖 CLIProxyAPI 的 `sdk/translator`，版本见 [go.mod](../go.mod)。构建要求见[快速开始](../README.md#快速开始)。

**开发时**不用每次构建：运行 `.\scripts\dev.ps1`，或者一个终端 `go run ./cmd/tgw`、另一个终端 `npm --prefix web run dev`，
Vite 会把 `/api` 与 `/v1` 代理到网关，改了看板代码浏览器自动刷新。

### Go 路径与测试环境

Go 没有装在 PATH 上时，用环境变量告诉脚本它在哪里：

```powershell
$env:TGW_GOROOT = 'C:\Go'        # 该目录下应有 bin\go.exe
$env:TGW_GOPATH = 'C:\gopath'    # 模块与缓存的目录
```

两个变量都可选：Go 已在 PATH 上时不需要设置，脚本会从 `go env` 读取；只想换缓存位置时只设 `TGW_GOPATH` 即可。
`scripts/build.ps1` 与 `scripts/check.ps1` 自己会加载这个环境；运行 PowerShell 脚本用
`powershell -NoProfile -File scripts\<名字>.ps1`。

本机的路径与环境变量不要写在文档里，放在仓库根目录的 `.local/`（已被 git 忽略）。把 [.local.example](../.local.example/) 整个复制成 `.local/`，填写 `env.*` 与 `NOTES.md`，
之后每个 shell 先加载一次：Git Bash 里 `source .local/env.sh`，PowerShell 7 里 `. .\.local\env.ps1`（开头的点表示在当前会话里生效）。
这一步同时设置 Go、Rust 与端到端测试用的浏览器；没装的工具会被跳过。

- Playwright 自带的浏览器没有下载时，看板的冒烟测试可以用系统里已安装的 Edge 或 Chrome：`web` 下
  `$env:TGW_E2E_CHANNEL = 'msedge'; npm run test:e2e`（也可以写进 `.local/env.ps1`）。要改用自带浏览器，先 `npx playwright install chromium`。
- 看板的 e2e 对着**构建好的 `tgw.exe`** 跑，改了看板或 Go 代码后要先 `scripts/build.ps1`，否则测的是旧程序。

- 真实上游演练需要单独配置。v0.2 的真实环境演练（会消耗额度）用 `scripts/t163-real.ps1` 从本机 Claude Code 的配置里读取接入信息，不进仓库；详见
  [验证指南](../specs/002-task-scheduler/quickstart.md) 第 6 节。

## 验证

| 命令 | 做什么 | 耗时 |
| --- | --- | --- |
| `.\scripts\check.ps1` | 格式、vet、Go 的单元与集成测试（含调度器）、看板的 lint 与组件测试 | 约 4 到 6 分半 |
| `.\scripts\check.ps1 -WithDrill` | 再加上端到端演练：构建并启动真实的 TGW 进程，断言两个规格里的成功标准（网关的故障切换与阈值，调度的让路、重启与崩溃恢复、真实 Codex 打假上游）。演练在其余检查之后单独跑 | 约 14 分 45 秒 |
| `.\scripts\check.ps1 -Changed` / `-Short` / `-DrillOnly -Run '<正则>'` | 快速入口：只跑改动涉及的范围 / 跳过依赖真实时钟等待与计时的慢用例 / 只跑匹配的演练用例 | 视改动而定 |
| `.\scripts\check.ps1 -WithDrill -DrillParallel N` | 演练按用例分给 N 个 `go test -run` 进程（默认 4；计时敏感用例独占串行，并行失败的串行复跑一次）；`-DrillParallel 1` 为单进程 | 视 N 与用例耗时 |
| `web` 下 `npm run test:e2e` | 真实浏览器里的冒烟测试：从零配置、实时刷新、总览统计、跨站写请求被拒绝；任务页的配置流程、创建任务、查看详情、整页重新打开命令行打印的任务链接直达详情 | 约 50 秒，先运行 `scripts/build.ps1` |

演练都不消耗真实额度（用假上游与假 agent，或真实 Codex 打假上游）。唯一会消耗额度的是 v0.2 的真实环境演练
`.\scripts\t163-real.ps1`，它需要你明确同意后再手动运行，见 [验证指南](../specs/002-task-scheduler/quickstart.md) 第 6 节。

场景、步骤与预期结果：网关见 [v0.1 的验证指南](../specs/001-token-gateway/quickstart.md)，调度见
[v0.2 的验证指南](../specs/002-task-scheduler/quickstart.md)。给代理看的工作说明（先读什么、怎么验证）在 [AGENTS.md](../AGENTS.md)。

### 耗时的构成

上面的数字是 2026-12-13 在开发所用的机器上各跑一次得到的，供安排时间参考，不是验收目标；`check.ps1` 与 `npm run test:e2e` 两行于 2026-12-14 复测。
换一台机器会明显不同，实测时以本机的结果为准。

- `check.ps1`：实测 256 秒，当时 Go 测试多数命中缓存；Go 测试全部重跑时再加约 2 分钟。看板组件测试（18 个文件 115 个用例）约 1 分钟。
- `check.ps1 -WithDrill`：实测 886 秒。端到端演练约 10 分钟（让路、重启恢复、真实 Codex 打假上游等都在里面），Go 集成测试约 97 秒。

## 验证记录

v0.1 仍待验证 WSL 和容器的可达性（T079），因此整套演练记录（T082）尚未完成。S11 的冷却时间通过接口修改，未验证从设置页修改的步骤。

| 版本 | 功能目录 | 验证情况 |
| --- | --- | --- |
| v0.1 网关 | [`specs/001-token-gateway/`](../specs/001-token-gateway/) | 12 个演练场景里 10 个通过；S9（真实 Claude Code 接入）在 2026-12-11 人工走过一遍并通过，记录在 [gateway.md](../specs/001-token-gateway/checklists/gateway.md) 的「S9 实测记录」；S11 部分通过（WSL 与容器里的可达性没有验证，任务 T079）。测量结果记在 [spec.md](../specs/001-token-gateway/spec.md) 的 Success Criteria 下方（「实测记录」），完整输出在 [`research/drill-2026-12-05.txt`](../specs/001-token-gateway/research/drill-2026-12-05.txt)，逐个场景的结果在[需求质量清单](../specs/001-token-gateway/checklists/requirements.md)的「验证结果」 |
| v0.2 长任务调度 | [`specs/002-task-scheduler/`](../specs/002-task-scheduler/) | 真实 Codex 打假上游、真实 Claude Code 与真实 Codex 打真实上游都已通过，并写成可重复运行的演练（打真实上游的那一组会消耗额度，需要手动触发），记录在 [quickstart.md](../specs/002-task-scheduler/quickstart.md) 第 5、6 节；逐条的证据在[规格质量清单](../specs/002-task-scheduler/checklists/requirements.md) |
| v0.3 项目工作区与系统配置 | [`specs/003-project-workspace/`](../specs/003-project-workspace/) | 单元、集成（SC-201 至 SC-208）、看板组件测试与浏览器端到端测试覆盖完整闭环；逐条证据见[规格质量清单](../specs/003-project-workspace/checklists/requirements.md) |
| 任务验收 | [004](../specs/004-task-acceptance/spec.md) | 自动、人工和双重验收，受阻任务、重新交付与返工见[专项记录](../specs/004-task-acceptance/checklists/requirements.md) |
| 看板易用性 | [005](../specs/005-dashboard-usability/spec.md) | 全局导航、筛选和响应式布局，Edge 覆盖桌面和窄屏入口 |

## 文档入口

五个功能目录分别记录对应规格、设计和验证情况。

**v0.1 网关**：`specs/001-token-gateway/`

- [项目宪章](../.specify/memory/constitution.md)：五条原则与项目约束。
- [功能规格](../specs/001-token-gateway/spec.md)：用户场景、功能需求、验收目标与实测记录（2026-12-05 审阅通过）。
- [调研记录](../specs/001-token-gateway/research.md)：开源实现的事实、设计依据与技术决策；原始证据在 `specs/001-token-gateway/research/`。
- [技术计划](../specs/001-token-gateway/plan.md)：技术栈、宪章检查、项目结构与实施后的修订。
- [数据模型](../specs/001-token-gateway/data-model.md)：表、约束、上游状态迁移与统计口径。
- 接口契约：[对外网关接口](../specs/001-token-gateway/contracts/gateway-api.md)、[看板后端接口](../specs/001-token-gateway/contracts/dashboard-api.md)。
- [验证指南](../specs/001-token-gateway/quickstart.md)：12 个演练场景与自动化测试命令。
- [任务清单](../specs/001-token-gateway/tasks.md)：95 条任务，按用户故事分组，末尾有实施落地说明。
- [需求质量清单](../specs/001-token-gateway/checklists/requirements.md)、[领域检查清单](../specs/001-token-gateway/checklists/gateway.md)。

**v0.2 长任务调度**：`specs/002-task-scheduler/`

- [功能规格](../specs/002-task-scheduler/spec.md)：用户场景、FR-101 到 FR-148、成功标准 SC-101 到 SC-117、已确认的设计取舍。
- [调研记录](../specs/002-task-scheduler/research/2026-12-11-probe.md)：Claude Code 与 Codex 无人值守行为的实测（命令行能力、会话续接、遇到限流时的表现、执行标识如何进入网关、Codex 的事件流），每项结论都标了日期与版本。
- [技术计划](../specs/002-task-scheduler/plan.md)：调度器结构、agent 适配器、提示词组装、看板改动。
- [数据模型](../specs/002-task-scheduler/data-model.md)：任务、执行、事件、agent 的表与状态迁移。
- 接口契约：[命令行](../specs/002-task-scheduler/contracts/cli.md)、[看板后端接口](../specs/002-task-scheduler/contracts/dashboard-api.md)、[网关的 Responses 入站端点](../specs/002-task-scheduler/contracts/gateway-responses.md)。
- [验证指南](../specs/002-task-scheduler/quickstart.md)：首次使用、让路与重试规则、真实 Codex 与真实环境的验证记录、成功标准怎么测。
- [任务清单](../specs/002-task-scheduler/tasks.md)：76 条任务，按用户故事分组，每条已完成任务下写有完成说明与实测结果。
- 实现后的质量清单：[规格质量清单](../specs/002-task-scheduler/checklists/requirements.md)（FR 与 SC 逐条的证据在哪里、哪些没有覆盖）、
  [架构质量清单](../specs/002-task-scheduler/checklists/architecture.md)（对照宪章五原则与技术计划里的结构决定）。

**v0.3 项目工作区与系统配置**：`specs/003-project-workspace/`

- [功能规格](../specs/003-project-workspace/spec.md)：用户故事 US6–US9、功能需求 FR-201 到 FR-236、成功标准 SC-201 到 SC-210。
- [技术计划](../specs/003-project-workspace/plan.md)：`.tgw`/`.tmp` 目录布局、隐藏属性与迁移、FTS5 检索、记忆注入与 Spec Kit 三步闭环设计。
- [数据模型](../specs/003-project-workspace/data-model.md)：迁移 `005_workspace.sql`、5 张新表与 `rag_fts` 虚拟表结构及状态迁移。
- [看板后端接口契约](../specs/003-project-workspace/contracts/dashboard-api.md)：项目、规范、草稿、附件、记忆、RAG、系统配置与 SSE 事件契约。
- [任务清单](../specs/003-project-workspace/tasks.md)：T201–T224 分阶段任务与完成记录。
- [规格质量清单](../specs/003-project-workspace/checklists/requirements.md)：FR-201 至 FR-236 与 SC-201 至 SC-210 逐条验证证据。

**任务验收与看板迭代**

- [任务验收规格](../specs/004-task-acceptance/spec.md)、[接口契约](../specs/004-task-acceptance/contracts/dashboard-api.md)、[验收证据](../specs/004-task-acceptance/evidence.md)与[验证清单](../specs/004-task-acceptance/checklists/requirements.md)。
- [看板易用性与视觉统一](../specs/005-dashboard-usability/spec.md)与[实施清单](../specs/005-dashboard-usability/tasks.md)。

## 继续使用 Spec Kit

项目使用 Spec Kit 1.4.0 的 Claude Code 集成：技能在 `.claude/skills/speckit-*/SKILL.md`，
脚本在 `.specify/scripts/powershell/`。各功能目录见上方的文档入口。
`.specify/feature.json` 记录的是 Spec Kit 的「当前功能」，目前仍指向 001。
改需求时从 `/speckit-specify` 或 `/speckit-clarify` 开始，规格更新后再 `/speckit-plan`、`/speckit-tasks`、`/speckit-implement`。

需要从终端运行 Specify CLI 时，可以用 `uv` 隔离执行，无需全局安装：

```powershell
$env:UV_TOOL_DIR = Join-Path $env:TEMP 'tgw-speckit-uv-tools'
$env:UV_CACHE_DIR = Join-Path $env:TEMP 'tgw-speckit-uv-cache'
uvx --from 'specify-cli==1.4.0' specify --version
```

## 约定

- 文档默认中文，保留英文术语和配置项原名。
- 上游凭据与对外 Key 的明文不进仓库；默认运行时目录 `.tgw/`、`.tmp/` 与兼容目录 `data/` 均在 `.gitignore` 里。
- 本机的环境信息（工具装在哪里、磁盘余量、正在运行的进程）不进仓库，放在 `.local/`，见上面的「Go 路径与测试环境」。
- `.research-scratch/` 是调研用的只读源码副本（已忽略，体积大），可随时删除；对应的 commit 记录在 `specs/001-token-gateway/research/_meta/clone-manifest-2026-11-28.txt`。

## 后续方向

Gemini 协议、按 token 或金额的阈值（也是按档限制 agent 用量的前提）、适配更多 agent、多实例部署。
OpenAI Responses 入站原在这里，v0.2 已经做了。这些都需要先修订或另立规格。
