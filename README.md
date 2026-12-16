# TGW：Token & Task Gateway

**既是词元网关，更是任务网关。**

本机运行、带看板的大模型 Token 与长任务网关。把多家厂商的 token API（含订阅制 Token / Coding Plan 的 Key）登记为上游，
打包成 token group 对外提供一个 Key 和一个模型名；上游不可用时自动下架并切换、调用方无感知，恢复后自动上架；
支持挂在上游和对外 Key 上的窗口阈值；全部配置与调用情况都在本机浏览器的看板里查看和操作。

v0.2 在网关之上加了**长任务调度**：把本机已装的 coding agent（Claude Code、Codex）登记进 TGW，用命令行提交任务，
TGW 负责启动 agent、额度不足时等待并续接会话、失败时自动重试，全部过程在看板的「任务」页查看。见下文「长任务调度」。

v0.3 引入**项目工作区、Spec Kit 三步闭环与系统目录配置**：把本地工程目录登记为「项目」（带默认配置、同项目默认串行防并发改文件冲突、
先生成并确认规范再拆草稿队列调度）；新增「系统设置」页（目录、缓存与全局知识库管理）与默认隐藏目录 `.tgw`（`db` / `memory` / `rag` / `logs` / `agents`）
与 `.tmp`（按项目 UUID 存放大文件附件与运行缓存，支持一键清理）；自动脱敏归档项目会话记忆并在后续任务中精简注入，内置文件型本地知识库（SQLite FTS5 检索）。见下文「项目工作区与系统配置（v0.3）」。

## 许可证与责任限制

Copyright 2026 yeqining

TGW 采用 [Apache License 2.0](LICENSE)，允许在遵守许可条款的前提下商用、修改和再分发。第三方组件及资料按各自的许可条款使用。

> **软件按现状提供，不提供担保。除适用法律要求或另有书面约定外，作者及其他贡献者不对使用或无法使用本软件造成的直接、间接或其他损失承担赔偿责任。**
>
> 再分发者如自行提供担保或承担额外责任，只能代表自己，并须就由此引起的责任或索赔为各贡献者提供抗辩、赔偿并使其免受损害。

以上为中文摘要，完整条款见 [LICENSE 第 7 至 9 条](LICENSE#L143-L175)。

## 使用前请注意

> **无人值守的 agent 会跳过权限确认，能直接执行命令、修改或删除文件。** 请先备份重要数据，在隔离环境中以最小权限运行，只处理可信任务。
>
> **自动重试和上游切换可能产生额外费用，任务内容也可能发往不同服务商。** 请在服务商侧设置预算和用量限制，核对各上游的数据处理规则，避免提交无权外发的代码、凭据或个人信息。

## 当前阶段

当前有五个功能目录。最近一次迭代增加了任务验收、按依赖放行和全看板布局优化。
v0.1 的任务清单里有两条没有勾选：T079（下一段的那一项），以及 T082（把 S1 到 S12 完整走一遍并记录结果——它卡在 T079 上，
另外 S11 里「从设置页把冷却改掉后重复 S2」当时是用接口改的设置，没有从页面操作）。

| 版本 | 功能目录 | 验证情况 |
| --- | --- | --- |
| v0.1 网关 | [`specs/001-token-gateway/`](specs/001-token-gateway/) | 12 个演练场景里 10 个通过；S9（真实 Claude Code 接入）在 2026-12-11 人工走过一遍并通过，记录在 [gateway.md](specs/001-token-gateway/checklists/gateway.md) 的「S9 实测记录」；S11 部分通过（WSL 与容器里的可达性没有验证，任务 T079）。测量结果记在 [spec.md](specs/001-token-gateway/spec.md) 的 Success Criteria 下方（「实测记录」），完整输出在 [`research/drill-2026-12-05.txt`](specs/001-token-gateway/research/drill-2026-12-05.txt)，逐个场景的结果在[需求质量清单](specs/001-token-gateway/checklists/requirements.md)的「验证结果」 |
| v0.2 长任务调度 | [`specs/002-task-scheduler/`](specs/002-task-scheduler/) | 真实 Codex 打假上游、真实 Claude Code 与真实 Codex 打真实上游都已通过，并写成可重复运行的演练（打真实上游的那一组会消耗额度，需要手动触发），记录在 [quickstart.md](specs/002-task-scheduler/quickstart.md) 第 5、6 节；逐条的证据在[规格质量清单](specs/002-task-scheduler/checklists/requirements.md) |
| v0.3 项目工作区与系统配置 | [`specs/003-project-workspace/`](specs/003-project-workspace/) | 单元、集成（SC-201 至 SC-208）、看板组件测试与浏览器端到端测试覆盖完整闭环；逐条证据见[规格质量清单](specs/003-project-workspace/checklists/requirements.md) |
| 任务验收 | [004](specs/004-task-acceptance/spec.md) | 自动、人工和双重验收，受阻任务、重新交付与返工见[专项记录](specs/004-task-acceptance/checklists/requirements.md) |
| 看板易用性 | [005](specs/005-dashboard-usability/spec.md) | 全局导航、筛选和响应式布局，Edge 覆盖桌面和窄屏入口 |

网关的 WSL 与容器可达性仍待验证（T079）。任务验收的验证范围与限制见[专项记录](specs/004-task-acceptance/checklists/requirements.md)。

| 已确认事项 | 说明 |
| --- | --- |
| 产品形态 | 本机运行，通过 localhost 在浏览器中打开看板查看和操作；所有功能在看板可见 |
| 代理对象 | 大模型推理 API；上游是各厂商的 API Key，含订阅制 Token / Coding Plan |
| 核心能力 | token group、健康判定与自动上下架、无感切换、窗口阈值 |
| 阈值 | 同时作用于上游与对外 Key；每条阈值可选窗口语义（首次调用起算 / 滑动 / 日历对齐） |
| 协议 | 入站是 OpenAI Chat Completions、Anthropic Messages、OpenAI Responses（v0.2 新增，Codex 用）；上游是前两种。入站与上游不同时自动转换，Codex 可以直接接入 |
| 后端 | Go 1.26.11 或更高；SQLite 单文件存储 |
| 看板 | React + TypeScript + Vite，静态文件嵌入可执行文件 |
| 协议转换 | 复用 CLIProxyAPI 的公开入口 `sdk/translator`（MIT，钉死 v8.1.15） |
| 访问范围 | 默认只监听本机回环地址；可在设置页或用环境变量改为 WSL 或容器可达的地址 |

## 构建与运行

需要 Go 1.26.11 或更高、Node.js 20 或更高。

```powershell
# 完整构建：先构建看板的静态文件，再编译出单个可执行文件 tgw.exe
.\scripts\build.ps1

# 默认运行：在 tgw.exe 同级自动创建隐藏目录 .tgw 与 .tmp（若存在旧 .\data\tgw.db 会自动复制迁移并保留原目录）
.\tgw.exe

# 不自动打开浏览器（自动化、无头运行，或用 TGW_NO_BROWSER=1 代替这个参数）
.\tgw.exe --no-browser

# 兼容模式：显式指定单一数据目录（适合隔离测试或沿用 v0.1/v0.2 布局）
.\tgw.exe --data-dir .\data
```

启动后就绪时会自动用系统默认浏览器打开看板，默认 `http://127.0.0.1:8787`（终端同时打印这个地址；打开失败只记一条警告，不影响服务）。首次打开是引导页，照着做四步就能用：

1. **上游**：登记厂商的接口地址、Key、协议与它能提供的模型。
2. **模型**（token group）：把属性相近的上游放进一组，调用方只用一个模型名。
3. **对外 Key**：网关签发给 agent 的凭据。完整明文只在创建时显示一次，页面同时给出接入示例。
4. **阈值**（可选）：例如「每 5 小时最多 300 次」，可以挂在上游上，也可以挂在对外的 Key 上。

上游的**接口地址**填厂商的 API 根地址，TGW 在后面接上协议端点：以版本号结尾的地址照原样填
（例如 `https://open.bigmodel.cn/api/paas/v4`、`https://api.openai.com/v1`），不带版本号的会自动补上 `/v1`
（例如 `https://api.anthropic.com`）。

**监听地址**：默认只监听 `127.0.0.1:8787`，可以在设置页修改，重启后生效。也可以在启动时用环境变量
`TGW_LISTEN` 指定（例如 `127.0.0.1:9000` 或 `0.0.0.0:9000`），它优先于设置页里的地址，适合固定端口部署、
同时运行多个实例，或者给测试工具用；设置页会说明情况。

**开发时**不用每次构建：运行 `.\scripts\dev.ps1`，或者一个终端 `go run ./cmd/tgw`、另一个终端 `npm --prefix web run dev`，
Vite 会把 `/api` 与 `/v1` 代理到网关，改了看板代码浏览器自动刷新。

### 构建 Env 说明（2026-12-14）

Go 没有装在 PATH 上时，用环境变量告诉脚本它在哪里：

```sh
export TGW_GOROOT=/path/to/go     # 便携包的目录，下面有 bin/go
export TGW_GOPATH=/path/to/gopath # 模块与缓存的目录
```

两个变量都可选：Go 已在 PATH 上时不需要设置，脚本会从 `go env` 读取；只想换缓存位置时只设 `TGW_GOPATH` 即可。
`scripts/build.ps1` 与 `scripts/check.ps1` 自己会加载这个环境；运行 PowerShell 脚本用
`powershell -NoProfile -File scripts\<名字>.ps1`。
- Playwright 自带的浏览器没有下载时，看板的冒烟测试可以用系统里已安装的 Edge 或 Chrome：`web` 下
  `$env:TGW_E2E_CHANNEL = 'msedge'; npm run test:e2e`。要改用自带浏览器，先 `npx playwright install chromium`。
- 看板的 e2e 对着**构建好的 `tgw.exe`** 跑，改了看板或 Go 代码后要先 `scripts/build.ps1`，否则测的是旧程序。
- 机器上没有 WSL，也没有容器运行时。
- 真实上游在内网。v0.2 的真实环境演练（会消耗额度）用 `scripts/t163-real.ps1` 从本机 Claude Code 的配置里读取接入信息，不进仓库；详见
  [验证指南](specs/002-task-scheduler/quickstart.md) 第 6 节。

## 接入 agent

在「对外 Key」页点「接入方式」，页面上有现成的配置，把 Key 换成自己的即可。

Claude Code（Anthropic Messages 协议）：

```sh
export ANTHROPIC_BASE_URL=http://127.0.0.1:8787
export ANTHROPIC_AUTH_TOKEN=<对外 Key>
export ANTHROPIC_MODEL=<模型名>
```

OpenAI 兼容的客户端（Cline、OpenCode、aider 等）：接口地址填 `http://127.0.0.1:8787/v1`，API Key 填对外 Key，模型名填看板上的模型名。

Codex（OpenAI Responses 协议，v0.2 起可直接接入）：走网关的 `POST /v1/responses`。**通常不需要手动配置**——把 Codex 登记进 TGW 再提交任务，TGW 启动它时会替你填好全部配置（见下文「长任务调度」）。
要在 TGW 的调度之外手动用 Codex 连网关时，`~/.codex/config.toml` 的最小写法是：

```toml
model_provider = "tgw"
model = "<模型名>"

[model_providers.tgw]
name = "TGW"
base_url = "http://127.0.0.1:8787/v1"     # Codex 自己在后面接 /responses
env_key = "TGW_AGENT_KEY"                 # 对外 Key 所在的环境变量名
wire_api = "responses"
requires_openai_auth = false
```

关于这个端点的三点：

- **谁会用它**：只讲 OpenAI Responses API 的客户端，目前就是 Codex。另外两种协议的客户端不受影响。
- **一定经过协议转换**：TGW 的上游只有 OpenAI Chat Completions 与 Anthropic Messages 两种，没有 Responses 协议的上游，
  所以这个端点的每一次调用都由 TGW 把请求转成上游协议、再把响应转回来（v0.1 的转换规则同样适用）。
- **调用日志里显示为「OpenAI Responses」**，并标明经过了协议转换，与「OpenAI Chat Completions」区分开。

完整约定见 [gateway-responses.md](specs/002-task-scheduler/contracts/gateway-responses.md)。

### 让 WSL 或容器里的 agent 访问

回环地址只有本机能访问。WSL 或容器里的 agent 要经过宿主机的地址访问网关，需要三步：

1. 在设置页把监听地址改成 `0.0.0.0`（或用 `TGW_LISTEN=0.0.0.0:8787` 启动），重启 TGW。页面会提示风险。
2. agent 里的接口地址填宿主机的地址（WSL 或容器里通常是宿主机在虚拟网卡上的 IP），不能填 `0.0.0.0`。
3. 在系统防火墙里只放行需要的来源。监听在 `0.0.0.0` 时，能访问到这台机器的设备都能打开看板，
   而打开看板就等于拿到了所有上游的额度。

这一点只在实现所用的机器上验证了一半：监听在 `127.0.0.1` 时经由本机的其他地址（如 `192.168.x.x`）连接被拒绝，
改成 `0.0.0.0` 后可以访问（端到端演练里的 `TestListenAddressScope`）。真实的 WSL 与容器环境没有测过，
把结果补到任务 T079 即可。改回 `127.0.0.1` 并重启后，其他地址就又连不上了。

## 长任务调度（v0.2）

把一个需要跑很久的任务交给 coding agent，中途没人盯着也能跑完：额度不足时等一等再续接着跑，出了错自动重试一次。
网关本身不需要这一节也能用。

### 三步开始

1. **扫描与启用 agent**：打开看板的「agent」页，点「扫描」。TGW 到 PATH 与各 agent 的默认安装位置里找可执行文件，
   并对每个候选运行一次 `--version` 确认它能运行，所以只有配置目录、没有可执行文件的不会出现在结果里。
   选一个点「启用」：确认无人值守的风险提示，给它选主配置用的 token group（会派生子 agent 的还要选子 agent 用的组）。
   启用后 TGW 为它创建一个专属的对外 Key。目前支持 Claude Code 与 Codex。
2. **准备规格文档**：在工作目录里放好 `specs/<编号-名称>/spec.md`。也可以打开看板「提交任务」，填写工作目录和任务描述，在规格文档路径下点「辅助编写 SPEC」。选择可用的 Token 组，补充范围、约束和验收标准后生成草稿。生成和修订会向所选组发送编辑器里的需求、约束、验收标准、草稿和修订意见，消耗上游额度。未配置可用组时可以手写。审阅后点「保存并使用规范」新建文件并回填路径，核对任务的验收设置后再提交。
3. **提交任务**：在该目录下运行

   ```powershell
   .\tgw.exe task submit "实现规格里的功能" --priority high --acceptance manual --criteria "逐项核对规格中的验收场景" --follow
   ```

   `--follow` 跟踪到执行结束。执行成功后仍需按提交时的方式验收。要在命令行等到验收有结论，运行 `tgw task show <id> --wait-acceptance`。仅验收通过时返回 0，待人工确认时可通过终端中的看板链接打开任务。按 Ctrl+C 只结束等待。

   未选择验收方式时使用项目默认值。若无默认值，需要显式指定 `--acceptance manual` 和 `--criteria`（可重复），或用 `--acceptance auto --checks <预设ID>` 选择项目检查。多个 ID 用逗号分隔。两者都要时用 `--acceptance both` 同时提供检查与人工标准。
   其他子命令：`task list`、`task show <id>`、`task cancel|retry|pause|resume <id>`。TGW 必须正在运行，否则命令报「无法连接」并以退出码 3 结束，
   不会悄悄排队。全部选项与退出码见 [cli.md](specs/002-task-scheduler/contracts/cli.md)。

没有装任何 agent 时仍可编写规范和使用网关，执行任务需要启用 agent。

在任务详情中，「最近一次执行的输出」默认突出结果或错误。展开「执行过程」查看工具、消息和普通日志，切到「原始输出」核对已掩码的事件。输出中的单次调用错误和任务的最终状态分别展示。

### 无人值守的含义与风险

启用后 TGW 让 agent 以**跳过权限确认**的方式运行：它在工作目录里改文件、执行命令都不会停下来问人。这是「无人值守」的前提，也是它最主要的风险。

- 规格文档是 agent 唯一的行为依据。没有规格文档时提交会被拦下并给出 spec kit 的生成指引；确定不要就加 `--no-spec`，任务会被标记，看板上有醒目提示。
- 只在工作目录可信、且其中的改动可以回退（例如有版本管理）时启用 agent。
- 实际发给 agent 的提示词由 TGW 组装：开头是一段固定说明（不会再有人回复你、由你自主决策、不要提问、严格按规格文档执行），
  后面拼上完整的规格文档。任务详情里可以逐字查看。

### 让路与重试的规则

默认值都可以在设置页修改。

- **优先级与并发**：同时运行的 agent 进程数默认最多 3（可在设置页修改，单个 agent 还能另设更低的上限）。先调度高优先级，其次中，最后低；
  同一优先级内先来先跑。低优先级任务从排队起等待超过 1 小时（让路中的时间不算）后，被当作中优先级参与排序，免得被一直插队。
- **额度不足**：agent 的调用被网关以额度不足拒绝时，任务进入「等待额度」——不占执行位，也不算失败。到了重试时刻
  （进入等待后 30 分钟）它重新参与调度，并**续接同一个会话**。这个判定只看网关的调用记录，不解析 agent 的输出。
- **等待上限**：累计等待超过 12 小时仍因额度不足，任务转为「失败」，原因里写明等了多久。
- **让路**：一个任务因额度不足等待时，优先级比它低的、排队中或等待额度中的任务转为「让路中」，不再被调度，免得有限的额度被低优先级任务用掉。
  这一步**不终止正在执行的任务**；只有触发让路的任务重试时仍然因额度不足被打断，才会终止低优先级的执行中的任务（保留会话）。
  触发让路的任务结束后，让路中的任务自动恢复。
- **其他失败自动重试一次**：agent 无法启动、进程异常退出、以非 0 退出码结束、超过最长运行时长——都自动重试一次（续接会话，不必等重试间隔），
  第二次仍失败则转为「失败」。退出码是 0 但没有报告完成（Claude Code 没有 `result` 事件、Codex 没有 `turn.completed`）同样算失败，不会被误记成「已完成」。
- **进程重启**：重启时执行中的任务回到「排队中」，轮到它时续接原会话，不消耗自动重试机会。

完整的条目见 [spec.md](specs/002-task-scheduler/spec.md) 的 FR-113 到 FR-145，逐条的白话说明见
[验证指南](specs/002-task-scheduler/quickstart.md) 第 4 节。

### 从 v0.1 升级

用新版的 `tgw.exe` 指向原来的数据目录启动即可，不需要导出导入。

- **数据库自动迁移**：TGW 启动时自动执行尚未应用的数据库迁移（`internal/store/migrations/`，按文件名顺序，执行过的登记在库里）。
  v0.2 新增五张表（agent、agent 的分档配置、任务、执行、任务事件），并给调用记录加一列 `task_run_id`，把调用关联到任务的某一次执行。
- **旧数据全部保留**：上游、token group、对外 Key、阈值、调用记录、设置都在原处。旧调用记录的 `task_run_id` 为空（它们早于 v0.2，没有对应的执行）。
  这条升级路径有专门的测试（`internal/store/migrate004_test.go`）。
- **升级前先备份数据目录**：迁移只在启动时向前执行，没有回退到旧结构的手段。没有验证过用 v0.1 的程序打开升级后的库会怎样，
  所以要退回 v0.1 请换回升级前的备份。
- **对外接口不变**：v0.1 的 `/v1/chat/completions`、`/v1/messages` 行为照旧，只是多了 `/v1/responses`。

## 如何验收交付

1. 打开「项目 → 项目设置」配置默认验收方式。文档或设计任务可以选择人工确认，每行填写一条可核对的标准。代码任务可以登记可信的本地检查程序，逐项填写参数，再选择自动检查或双重验收。保存后提交的新任务可单独覆盖项目默认值。
2. 在项目草稿中勾选前置任务。批量调度时预览方案，必要时点击「补选前置」。仅当前置全部验收通过，依赖它的任务才进入可执行队列。独立任务仍按原调度规则执行。
3. 从「总览 → 任务待办」进入待确认、未通过与异常、等待前置或执行失败列表。看板默认隐藏空列，打开「显示全部八列」可切回完整布局。打开任务详情可查看验收轮次、交付版本和检查结果。
4. 人工确认需要逐条勾选后点击「确认通过」。退回时填写原因。环境修好后可「仅重跑检查」，文件已修改时先「重新交付」，需要 agent 修改时再选「让 agent 返工」。仅返工会重新启动 agent 并可能消耗额度。

自动检查从项目根目录创建临时源码副本，使用 TGW 当前用户权限。**只为可信项目登记可信程序**，不要在预设中填写凭据。副本排除依赖、缓存、构建目录和常见凭据文件。指定报告时，程序必须新生成非空报告，并用退出码表达断言结果。见[文件范围与限制](specs/004-task-acceptance/evidence.md)。

升级会自动执行 SQLite 迁移 008。切换版本前停止旧实例并备份原数据，保持原来的可执行文件所在目录和数据目录参数。避免同时启动两个实例使用同一数据库。历史任务继续保留执行结果，不会被追记成已验收。

## 项目工作区与系统配置（v0.3）

在 v0.2 长任务调度之上，v0.3 围绕「项目」与「目录分治」补齐日常多工程管理能力：

### 1. 默认 `.tgw` / `.tmp` 隐藏目录与系统配置

不传 `--data-dir` / `TGW_DATA_DIR` 直接运行 `tgw.exe` 时，自动在程序同级创建两个隐藏目录（Windows 下自动设置 `FILE_ATTRIBUTE_HIDDEN`）：

- **`.tgw/`**（持久化数据与文本资产）：
  - `db/`：SQLite 数据库 `tgw.db` 与主密钥 `master.key`；
  - `memory/<项目UUID>/`：项目会话记忆（`MEMORY.md` 索引与每次任务的 `tasks/task-<id>.md` 脱敏归档）；
  - `rag/<项目UUID>/` 与 `rag/global/`：本地知识库文本/Markdown 文档（同步写入 SQLite FTS5 `trigram` 全文索引）；
  - `logs/`：运行日志；
  - `agents/`：agent 持久化会话配置目录。
- **`.tmp/`**（可随时清理的缓存与大文件）：
  - `<项目UUID>/attachments/`：任务与草稿上传的图片、PDF、日志等大文件附件（单文件上限 50MB）；
  - `<项目UUID>/runs/<runId>/`：每次 agent 执行的临时目录（注入为 `TEMP`/`TMP`）；
  - `_unassigned/`：未关联项目任务的附件与临时目录。

**从 v0.2 升级**：首次以默认方式启动时，若 `.tgw/db/tgw.db` 不存在且旧 `./data/tgw.db` 存在，TGW 会自动复制迁移数据库（含 `-wal`/`-shm`）与 `master.key`，**原 `./data` 保持不动**，并在看板「系统设置」页提示迁移来源。数据库自动向前应用 `005_workspace.sql`，旧任务与配置全部保留。

在看板左侧「**系统设置**」菜单（`/settings`）的页面下半部分可以查看全部子目录路径、隐藏属性与磁盘占用，自定义 `.tmp`（保存后立即对新任务生效）与 `.tgw`（写入 `.tgw-bootstrap.json`，重启后生效）路径，管理全局知识库，以及按项目或一键清理 `.tmp` 缓存（自动跳过正在执行中的任务目录）。这些内容原先在独立的「系统配置」页，现已并入「系统设置」；旧地址 `/system` 自动跳转到 `/settings`。

### 2. 项目工作台与 Spec Kit 三步闭环

在看板左侧「**项目**」菜单（`/projects`）登记本地工程目录后，系统自动生成永久 UUID 并探测 `AGENTS.md`/`agent.md`、`.specify/` 与已有 `specs/` 规范；可配置默认 agent、默认优先级、**同项目并发上限（默认 1，防同目录并发改文件冲突）**与默认补充提示词。

进入项目详情页（`/projects/:id`）可按三步推进开发：

1. **生成或导入规范**：输入需求描述由 agent 按 Spec Kit 方法论（先读 `AGENTS.md`，有 `.specify/` 则遵循其模板，此阶段禁止修改业务代码）生成 `specs/<NNN-slug>/spec.md`、`plan.md`、`tasks.md`，或直接导入目录里已有的 `spec.md`。
2. **审阅与确认**：在线预览规范原文，可提交修订意见让 agent 续接原会话修改；确认无误后点「确认规范」锁版（未确认前禁止生成待调度队列）。
3. **草稿队列与调度**：按 `tasks.md` 的 Phase / 功能块自动拆出草稿列表，支持增删、编辑、调序与上传大文件附件到 `.tmp`，最后点「开始调度」批量转为正式任务，按项目并发上限自动执行。

已有项目默认验收方案时，可运行 `tgw task submit "需求描述" --project <名称|UUID>`；省略 `--project` 时会自动按当前工作目录匹配已登记项目（支持子目录匹配）。

### 3. 会话记忆沉淀与本地知识库（RAG）

- **自动归档与脱敏**：普通任务结束时，TGW 自动将任务摘要与输出尾段经脱敏（掩码 `sk-tgw-...`）后归档到 `.tgw/memory/<项目UUID>/tasks/task-<id>.md` 并更新 `MEMORY.md`；同项目后续任务自动注入精简摘要（上限 2000 字符）与 `TGW_PROJECT_ID` / `TGW_PROJECT_MEMORY_DIR` / `TGW_PROJECT_RAG_DIR` / `TGW_PROJECT_TMP_DIR` 环境变量。
- **本地知识库**：项目详情「知识库」页签与「系统设置」页的全局知识库支持新建/上传 UTF-8 文本与 Markdown 文档（上限 5MB），提供中英文全文检索（≥3 字符走 SQLite FTS5 `trigram`，1–2 字符降级 `LIKE`）与高亮片段预览。

## 验证

| 命令 | 做什么 | 耗时 |
| --- | --- | --- |
| `.\scripts\check.ps1` | 格式、vet、Go 的单元与集成测试（含调度器）、看板的 lint 与组件测试 | 约 4 到 6 分半 |
| `.\scripts\check.ps1 -WithDrill` | 再加上端到端演练：构建并启动真实的 TGW 进程，断言两个规格里的成功标准（网关的故障切换与阈值，调度的让路、重启与崩溃恢复、真实 Codex 打假上游） | 约 14 分 45 秒 |
| `web` 下 `npm run test:e2e` | 真实浏览器里的冒烟测试：从零配置、实时刷新、总览统计、跨站写请求被拒绝；任务页的配置流程、创建任务、查看详情、整页重新打开命令行打印的任务链接直达详情 | 约 50 秒，先运行 `scripts/build.ps1` |

演练都不消耗真实额度（用假上游与假 agent，或真实 Codex 打假上游）。唯一会消耗额度的是 v0.2 的真实环境演练
`.\scripts\t163-real.ps1`，它需要你明确同意后再手动运行，见 [验证指南](specs/002-task-scheduler/quickstart.md) 第 6 节。

场景、步骤与预期结果：网关见 [v0.1 的验证指南](specs/001-token-gateway/quickstart.md)，调度见
[v0.2 的验证指南](specs/002-task-scheduler/quickstart.md)。给代理看的工作说明（先读什么、怎么验证、本机环境的坑）在 [AGENTS.md](AGENTS.md)。

### 耗时的构成

上面的数字是 2026-12-13 在这台机器上各跑一次得到的，供安排时间参考，不是验收目标；`check.ps1` 与 `npm run test:e2e` 两行于 2026-12-14 复测。

- `check.ps1`：实测 256 秒，当时 Go 测试多数命中缓存；Go 测试全部重跑时再加约 2 分钟。看板组件测试（18 个文件 115 个用例）约 1 分钟。
- `check.ps1 -WithDrill`：实测 886 秒。端到端演练约 10 分钟（让路、重启恢复、真实 Codex 打假上游等都在里面），Go 集成测试约 97 秒。

## 已知限制

**网关**

- **协议范围**：入站支持 OpenAI Chat Completions、Anthropic Messages、OpenAI Responses（仅 Codex 这类只讲 Responses 的客户端用）；
  上游只支持前两种，所以 Responses 入站的调用一定经过协议转换。Gemini 协议（入站与上游）都不支持。
- **跨协议转换有损失**：组内有同协议成员时优先选它，只有在没有时才转换。转换由第三方库完成：
  思考签名与提示缓存不保证保留，OpenAI 请求里的 `temperature` 在转成 Anthropic 请求时没有映射。
  OpenAI 请求不带 `max_tokens` 时，转出的 Anthropic 请求会用转换库的默认值 32000；上游模型的输出上限比它小时会返回 400，
  这时请让客户端自己带上 `max_tokens`。
- **阈值按调用次数计量**：一次请求计 1 次，不按 token 或金额。
- **单用户、单进程**：没有登录体系，打开看板即视为可信使用者；看板的接口只拒绝来自其他网页的跨站请求与域名形式的 Host。
  多实例部署需要先修订规格。
- **配额耗尽的识别**依赖厂商公开的错误码与文案。已内置 MiniMax、智谱、阿里云百炼、OpenAI 的规则；
  其他厂商可以在上游的编辑页配置自定义规则，识别不到的限流按瞬时限流处理。
- **订阅制 Key 的条款**由使用者自行确认，TGW 只做标识。
- **日历对齐**的窗口长度不超过一天，且必须能整除 24 小时；更长的窗口用另外两种语义。
- **超时与窗口有下限**：各类超时不小于 1 秒，窗口长度是整分钟数。
- **测量数据的来源**：首字节时延、恢复间隔这些数字是在本机回环网络上测的，真实上游的网络时延比它大得多。

**长任务调度**

- **只适配 Claude Code 与 Codex**。其他 agent（Gemini CLI、OpenCode 等）留待后续。
- **Codex 的子 agent 配置不支持**：只验证了 Codex 的主流程，没验证它能否让子 agent 用另一个模型名。agent 页会标注，提示词里也不出现子 agent 指示。
- **「父 agent 复查子 agent」只靠提示词约束**。TGW 无法判断子 agent 的工作有没有被检查过，不强制加一轮复查。
- **阈值按 Key 生效，不分档**。每个 agent 只有一个对外 Key，主配置与子 agent 配置共用，所以一档的用量触到阈值时另一档也会被拒。
  按档限制用量需要阈值支持按 token group 生效，现在不做。
- **额度不足时整个任务暂停**，不让 agent 自己降级（例如换更便宜的模型）。
- **agent 以跳过权限确认的方式运行**，见上文「无人值守的含义与风险」。这是功能的前提，不是可选项。
- **真实环境只在本机的一种上游上验证过**（内网的 `glm-5.4`，两种协议）。别的厂商的 Anthropic 实现是否在 `message_delta` 里给出输入用量、
  Codex 在别的版本上的行为，都没有测过。

## 文档入口

五个功能目录分别记录对应规格、设计和验证情况。

**v0.1 网关**：`specs/001-token-gateway/`

- [项目宪章](.specify/memory/constitution.md)：五条原则与项目约束。
- [功能规格](specs/001-token-gateway/spec.md)：用户场景、功能需求、验收目标与实测记录（2026-12-05 审阅通过）。
- [调研记录](specs/001-token-gateway/research.md)：开源实现的事实、设计依据与技术决策；原始证据在 `specs/001-token-gateway/research/`。
- [技术计划](specs/001-token-gateway/plan.md)：技术栈、宪章检查、项目结构与实施后的修订。
- [数据模型](specs/001-token-gateway/data-model.md)：表、约束、上游状态迁移与统计口径。
- 接口契约：[对外网关接口](specs/001-token-gateway/contracts/gateway-api.md)、[看板后端接口](specs/001-token-gateway/contracts/dashboard-api.md)。
- [验证指南](specs/001-token-gateway/quickstart.md)：12 个演练场景与自动化测试命令。
- [任务清单](specs/001-token-gateway/tasks.md)：95 条任务，按用户故事分组，末尾有实施落地说明。
- [需求质量清单](specs/001-token-gateway/checklists/requirements.md)、[领域检查清单](specs/001-token-gateway/checklists/gateway.md)。

**v0.2 长任务调度**：`specs/002-task-scheduler/`

- [功能规格](specs/002-task-scheduler/spec.md)：用户场景、FR-101 到 FR-148、成功标准 SC-101 到 SC-117、已确认的设计取舍。
- [调研记录](specs/002-task-scheduler/research/2026-12-11-probe.md)：Claude Code 与 Codex 无人值守行为的实测（命令行能力、会话续接、遇到限流时的表现、执行标识如何进入网关、Codex 的事件流），每项结论都标了日期与版本。
- [技术计划](specs/002-task-scheduler/plan.md)：调度器结构、agent 适配器、提示词组装、看板改动。
- [数据模型](specs/002-task-scheduler/data-model.md)：任务、执行、事件、agent 的表与状态迁移。
- 接口契约：[命令行](specs/002-task-scheduler/contracts/cli.md)、[看板后端接口](specs/002-task-scheduler/contracts/dashboard-api.md)、[网关的 Responses 入站端点](specs/002-task-scheduler/contracts/gateway-responses.md)。
- [验证指南](specs/002-task-scheduler/quickstart.md)：首次使用、让路与重试规则、真实 Codex 与真实环境的验证记录、成功标准怎么测。
- [任务清单](specs/002-task-scheduler/tasks.md)：76 条任务，按用户故事分组，每条已完成任务下写有完成说明与实测结果。
- 实现后的质量清单：[规格质量清单](specs/002-task-scheduler/checklists/requirements.md)（FR 与 SC 逐条的证据在哪里、哪些没有覆盖）、
  [架构质量清单](specs/002-task-scheduler/checklists/architecture.md)（对照宪章五原则与技术计划里的结构决定）。

**v0.3 项目工作区与系统配置**：`specs/003-project-workspace/`

- [功能规格](specs/003-project-workspace/spec.md)：用户故事 US6–US9、功能需求 FR-201 到 FR-236、成功标准 SC-201 到 SC-210。
- [技术计划](specs/003-project-workspace/plan.md)：`.tgw`/`.tmp` 目录布局、隐藏属性与迁移、FTS5 检索、记忆注入与 Spec Kit 三步闭环设计。
- [数据模型](specs/003-project-workspace/data-model.md)：迁移 `005_workspace.sql`、5 张新表与 `rag_fts` 虚拟表结构及状态迁移。
- [看板后端接口契约](specs/003-project-workspace/contracts/dashboard-api.md)：项目、规范、草稿、附件、记忆、RAG、系统配置与 SSE 事件契约。
- [任务清单](specs/003-project-workspace/tasks.md)：T201–T224 分阶段任务与完成记录。
- [规格质量清单](specs/003-project-workspace/checklists/requirements.md)：FR-201 至 FR-236 与 SC-201 至 SC-210 逐条验证证据。

**任务验收与看板迭代**

- [任务验收规格](specs/004-task-acceptance/spec.md)、[接口契约](specs/004-task-acceptance/contracts/dashboard-api.md)、[验收证据](specs/004-task-acceptance/evidence.md)与[验证清单](specs/004-task-acceptance/checklists/requirements.md)。
- [看板易用性与视觉统一](specs/005-dashboard-usability/spec.md)与[实施清单](specs/005-dashboard-usability/tasks.md)。

## 继续使用 Spec Kit

项目使用 Spec Kit 1.4.0 的 Claude Code 集成：技能在 `.claude/skills/speckit-*/SKILL.md`，
脚本在 `.specify/scripts/powershell/`。各功能目录见上方文档入口。
`.specify/feature.json` 记录的是 Spec Kit 的「当前功能」，目前仍指向 001。
改需求时从 `/speckit-specify` 或 `/speckit-clarify` 开始，规格更新后再 `/speckit-plan`、`/speckit-tasks`、`/speckit-implement`。

需要从终端运行 Specify CLI 时，可以用本机已有的 `uv` 隔离执行，无需全局安装：

```powershell
$env:UV_TOOL_DIR = Join-Path $env:TEMP 'tgw-speckit-uv-tools'
$env:UV_CACHE_DIR = Join-Path $env:TEMP 'tgw-speckit-uv-cache'
uvx --from 'specify-cli==1.4.0' specify --version
```

## 约定

- 文档默认中文，保留英文术语和配置项原名。
- 上游凭据与对外 Key 的明文不进仓库；默认运行时目录 `.tgw/`、`.tmp/` 与兼容目录 `data/` 均在 `.gitignore` 里。
- `.research-scratch/` 是调研用的只读源码副本（已忽略、约 700M），可随时删除；对应的 commit 记录在 `specs/001-token-gateway/research/_meta/clone-manifest-2026-11-28.txt`。

## 后续方向

Gemini 协议、按 token 或金额的阈值（也是按档限制 agent 用量的前提）、适配更多 agent、多实例部署。
OpenAI Responses 入站原在这里，v0.2 已经做了。这些都需要先修订或另立规格。
