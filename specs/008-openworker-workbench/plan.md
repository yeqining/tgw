# 实施计划：v0.5 · OpenWorker 任务工作台

**分支** `v0.5`　**日期** 2026-12-26　**规格** [spec.md](spec.md)　**调研** [research.md](research.md)

**输入** 功能规格 [spec.md](spec.md)（FR-701 至 FR-723、SC-701 至 SC-717、四阶段门槛）。上游基线 OpenWorker `388767a`（2026-12-22）。

## 摘要

OpenWorker 的 GUI 与 Python 服务接管任务全流程和新任务存储。TGW 负责原网关、同源入口及项目、检索、核权和检查扩展。升级只沿用网关数据。工作台通过网关使用模型，双方不交接旧任务，也不同步新任务表。四阶段的「迁移差异化能力」指复用功能和规则，不搬数据。

## 技术上下文

| 项 | 取值 |
| --- | --- |
| 语言/版本 | TGW：Go 1.26.11+（现有，见 `go.mod`）；工作台侧车：Python ≥3.10，随包固定 **3.12**（上游 `ci.yml` 与 `pyproject.toml`）；工作台界面：React 18.3、Vite 5.4、TypeScript 5.5、i18next 26（上游锁定版本，`surfaces/gui/package.json`）；桌面壳：Electron 45.8.2（沿用 `desktop-starters`） |
| 主要依赖 | 上游 OpenWorker 桌面应用（MIT，`388767a`）；PyInstaller（上游 `packaging/openworker-server.spec`）；TGW 现有依赖不变（SQLite `modernc.org/sqlite`、协议转换库、React 看板） |
| 存储 | 既有 `tgw.db` 继续服务 Token 网关。OpenWorker 独立目录保存会话、计划、运行以及任务扩展。详见[数据边界](data-model.md) |
| 测试 | Go 单元/集成/演练（`scripts/check.ps1`）；工作台侧车：上游 pytest 子集 + 补丁新增用例；工作台界面：上游 Vitest 与 Playwright（hermetic，模拟 `/v1` 与 WS）；TGW 看板组件测试与 e2e |
| 目标平台 | 首发 Windows x64（便携版 + 独立目录）；Electron 桌面与浏览器共用；macOS、Linux 随后 |
| 项目类型 | 本机 Web 服务 + 桌面应用 + 命令行客户端 |
| 性能目标 | SC-704：提交 P95 ≤ 2 秒、状态 5 秒内可见；SC-705：到期 35 秒内入队；SC-713：离线便携启动 |
| 约束 | 只监听回环；默认除经网关的模型请求外无外部出站；侧车令牌不落盘、浏览器不接触；随包离线运行；发行体积只记录 |
| 规模 | 单用户本机；23 条 FR、17 条 SC、6 个用户故事、4 个阶段 |

## 上游与开源复用决策

- **引入对象**：OpenWorker 桌面应用（不是 Rust harness SDK）。理由：规格用户决定；桌面应用提供定时、收件箱、记忆、技能、中文界面；harness SDK 无现成任务工作台，且 v0.4 的受管引擎路线按阶段四退役。证据与风险见 [research.md](research.md) 第 2、3、7 节。
- **导入范围**（最小集，不含 `harness/`、`workerbots/`、`stt/`、`deploy/`、`docs/`）：`coworker/`、`surfaces/gui/`（界面源码与构建配置、上游界面测试）、`tests/`（回归基线）、`packaging/openworker-server.spec` 与 `server_entry.py`、`LICENSE`、`pyproject.toml`。导入布局沿用 006 规则：`third_party/openworker/app/{upstream/, patches/, manifest.json, licenses/}`，原始快照不改，改动一律补丁，清单记提交、补丁摘要与许可。
- **许可与分发**：MIT（版权方 Andrew Ng）；随包附 MIT 原文与依赖许可清单（Python、二进制轮子、前端包）；沿用上游注释已做的取舍（BSD pdfium，不用 AGPL 的 PyMuPDF）。逐项核对在阶段一任务中完成。
- **构建工具**：PyInstaller onedir（上游 spec 的收集清单）；Vite 构建界面；Node 只在构建期使用；运行期不联网。
- **不引入**：上游 Tauri 壳、安装器与更新器（用现有 Electron 壳与 TGW 升级流程）、未经授权的上游云服务与连接器直通路径、Rust harness 相关代码。

## Constitution Check

*GATE：设计前核对，设计后复核。*

| 原则 | 符合方式 | 结论 |
| --- | --- | --- |
| I 密钥不出本机 | 既有网关凭据保护方式不变。工作台仅获专属 Key，侧车只在内存持有，禁止写入 secrets.json、日志和工具环境。浏览器不接触侧车令牌 | 设计要求，待验证 |
| II 故障切换对调用方透明 | 网关转发与切换逻辑不改；工作台请求是普通网关调用；关闭上游 SDK 自动重试；修参重发只对被 4xx 拒绝的参数做一次并按模型记住（被拒的请求没有输出，不会重放）；流式中断按入站协议结束 | 通过（需补丁） |
| III 上架与下架只依据证据 | 健康与阈值判定不改；工作台只经网关调用，不新增健康信号 | 通过 |
| IV 阈值计数精确且持久 | 原网关继续独立计量，升级不清空窗口。工作台在自己的事务内预扣轮次预算、登记动作，网关不写任务预算 | 设计要求，待验证 |
| V 看板是唯一的查看与操作入口 | 工作台只能从 TGW 导航进入，受看板访问保护（会话 + Host/Origin）与反向代理约束；网关页面保持不变；扩展状态在 TGW 页面与工作台同时可见 | 通过 |
| 项目约束 | 单用户本机、回环监听；规格已先行更新并记录用户决定；文档中文 | 通过 |

**设计后复核**：新增一个 Python 运行时与上游快照（复杂度追踪第 1、2 行）；没有削弱安全、离线、性能或兼容要求。

## 架构与数据流

```text
浏览器 / Electron 窗口（TGW 看板，/）
        │  「任务工作台」入口 → /workbench/
        ▼
TGW Go（tgw.exe）
  ├─ 看板静态资源 web/（go:embed）
  ├─ /workbench/     工作台界面静态（上游 GUI 构建产物，构建期嵌入）
  ├─ /workbench/api/*、/workbench/ws*  反向代理 → 侧车（注入 X-OpenWorker-Token；看板守卫）
  ├─ /api/workbench/*  启停与组件状态，校验并转发工作台命令、查询和决定
  ├─ internal/workbench  侧车生命周期、接口适配与无任务状态的策略服务
  ├─ internal/gateway  专属 Key、组、阈值、切换、用量与调用记录
  └─ TGW 项目扩展  新项目资料、规范编辑、检索、检查与归档服务
        │ 内部回环 HTTP（每次启动的内部令牌）
        ▼
工作台侧车 openworker-server.exe（Python 3.12，PyInstaller onedir）
  ├─ coworker  统一受理、调度、会话、工具、收件箱、恢复及收尾
  └─ automation.db  任务、预算、决定、依赖和验收；其余原生存储见数据模型
```

- **唯一任务主体**　侧车负责受理、准入、持久化、执行、恢复和收尾。复用 TGW 的排序、额度让路和核权规则。Go 可按输入快照提供纯计算或检查证据，工作台复核版本并在本地事务中唯一决定是否启动。无第二个队列、持久占位、跨库确认或任务回传。侧车不可用时任务操作明确失败，网关继续运行。
- **模型**　侧车向本机 TGW OpenAI 兼容端点发送已预扣任务预算的请求，使用工作台专属 Key。网关校验授权并独立执行原有阈值和调用统计。执行标识仅用于追踪，不能从请求头修改预算或任务。Anthropic 系模型经网关转换。
- **审批与决定**：关闭上游审查者与代答；定时运行的写工具不再自动放行；侧车登记待办，TGW 接口仅校验并转发决定（轮次、写前版本、差异、任务号）。上游内置子 agent（仅 Code 角色且有工作目录时注册）保留：只读 explore 免审批；spawn_agent 的 read_only 不写不执行 shell，inherit 继承父权限与 TGW 审批流（进入收件箱等人工），异步子 agent 未收尾不算执行结束，其请求与工具计入父任务轮次预算。
- **交付与验收**　TGW 提供必交物核对及检查证据。先保留并迁出 `internal/workertools/check.go` 的检查锁定与复核能力，复用 `internal/acceptance` 的副本检查。由侧车保存验收决定、控制返工，确认归档和规范回填后再宣布终态。项目页按工作台返回的结果汇总。
- **升级**　首次接入既有网关时即停止装配旧恢复、接单和清扫逻辑，不等待阶段四删除源码。沿用原库和配套密钥，不触碰旧任务目录。首次启用工作台创建新数据根，以后打开已有 v0.5 状态。历史网关调用保留，旧任务无读取与跳转路径。

### 页面集成（2026-12-26 确认）

- **两份文档、同源整页切换**：上游 GUI 以 Vite 构建成静态资源，TGW 在 `/workbench/` 托管；与 TGW 看板（`/`，BrowserRouter 路径路由）是不同 HTML 文档。两边共用同一条 TGW 顶栏：同样的品牌区与「网关管理」「任务工作台」模式切换器（2026-12-27 确认），切换仍是整页跳转；看板侧栏只列网关管理的页面，工作台侧栏只列工作台自己的页面。从看板进入工作台时把来源页面记在 `sessionStorage`（键 `tgw.workbench.return`），工作台顶栏的「网关管理」返回该页面，没有记录或记录无效时回 `/`；看板侧任务工作台就绪时直接打开 `/workbench/`，不经过 `/workbench` 中间页。不做 iframe、不移植进 TGW 的 React 树（否则要重写上游 8000+ 行并随升级重做）。
- **页面归属**：对话、活动、计划（Automations）、收件箱用上游页面；项目、规范、草稿、验收、记忆、知识库留在 TGW 看板现有页面；工作台任务详情加 TGW 扩展面板（补丁 `0009-gui-extensions`：任务号、优先级、依赖、预算、验收，并在面板内直接完成仅重检、确认、退回、返工、追加预算、改优先级）；新建任务只在工作台（看板不再保留提交表单）；取消旧任务查询页。看板项目页保留项目维度的验收汇总。
- **衔接补强（2026-12-26 评估后确认）**：
  - **统一待办**：`GET /api/workbench/tasks?needsAction=1` 为唯一来源（批准、回答、核对、待验收、预算不足、依赖阻塞）；工作台 Inbox 加 TGW 待办分区（补丁 0009），看板总览与待办卡片读同一接口。
  - **验收动作不切页**：仅重检、确认、退回、返工、追加预算、改优先级在扩展面板直接调用 `/api/workbench/tasks/{taskId}/…`（新增 `POST /api/workbench/tasks/{taskId}/acceptance`）；看板项目页只保留汇总。
  - **代理封死绕过**：`/workbench/api/*` 下上游自动化/计划写入、模型与凭据写入、云/连接器/远程/语音/更新路径返回 403 `bypass_forbidden`；计划与任务创建只走 `/api/workbench/*`；上游提供方固定指向网关且不可从界面修改。
  - **调用日志**：网关按 `X-TGW-Workbench-Session/Task/Round` 记调用；看板 `web/src/pages/Calls.tsx` 加按工作台任务/轮次筛选（URL 参数、可清除），工作台面板给对应深链。
  - **设置入口**：工作台设置区加「调度与预算设置」入口（经 TGW 访问侧车设置），调度取值不在两处各写一份。
  - **命名统一**：执行者 = OpenWorker；角色/助手 = 上游 coworker；模型组 = Token 组；工作台模型列表由 TGW 组生成（组名 + 对外模型名，组变更即时反映）；「项目资料」（TGW 知识库与只读附件）与「对话附件」（上游上传）名称与入口分开。
- **深链**　上游 `/workbench/#/s/<sessionId>` 与新 `/workbench/#/task/<taskId>` 通过侧车查询互跳。CLI 输出新链接。旧 `/tasks/<id>` 给出已退役提示，不读取旧内容或重定向到新任务。
- **登录与停用**：页面与代理接口都走看板会话凭证；未启用时 `/workbench/` 返回 TGW 的「工作台未启用」页并链接回看板；Electron 同一窗口切换，Ctrl+K 快速跳转加「任务工作台」。
- **补丁**：`0007-gui-tgw-shell`（传输、品牌、中文、术语、模型选择器、隐藏入口、外联开关）与 `0009-gui-extensions`（阶段三的扩展面板、验收动作、待办分区、计划字段与设置入口）；`0018-gui-tgw-topbar`（2026-12-27 新增：工作台一侧的统一顶栏、模式切换与返回来源页，账号菜单去掉「返回网关管理」）。`0019-workbench-task-dir`（2026-12-27 新增：任务绑定项目目录，计划与草稿派发的 `cwd` 写入任务 `workdir`，`tgw_plans` 加 `workdir` 列）；`0020-gui-sidebar-tasks`（2026-12-27 新增：工作台侧栏的 TGW 任务分区，列出最近任务并打开任务面板）。

## 阶段与交付顺序

| 阶段 | 内容 | 完成判据 |
| --- | --- | --- |
| 一 完整引入 | 导入与补丁清单、构建脚本与随包运行时、同源代理与侧车生命周期、启用/停用、GUI 中文化与品牌、模型经网关 | SC-701、SC-702 对话部分、SC-703、SC-717 |
| 二 替换任务工作台 | 持久化受理与领取、服务端立即运行、计划与重叠/补跑/时区规则、重启遗留处理、导航与深链 | SC-704 即时、CLI 与立即运行部分、SC-705 |
| 三 迁移差异化能力 | 侧车调度（优先级/并发/互斥/暂停）、额度让路、审批与决定、预算与时限、项目/规范/草稿、验收与返工、依赖、记忆与资料 | SC-706 至 SC-711，补齐 SC-702、SC-704 |
| 四 退役旧任务系统 | 执行删除清单、CLI 与旧入口检查、沿用网关数据、单一任务存储、补丁重放与许可 | SC-712 至 SC-716 |

## 源码结构

### 文档（本功能）

```text
specs/008-openworker-workbench/
├── spec.md              # 规格（评审草案）
├── research.md          # 上游能力核对 + 计划期取舍
├── plan.md              # 本文件
├── data-model.md        # 网关保留范围、工作台本地事务与数据约束
├── contracts/
│   ├── workbench-api.md # TGW 扩展接口、代理与守卫、内部回调
│   ├── sidecar.md       # 侧车启动、环境、令牌、状态目录、代理映射、退出
│   └── patches.md       # 上游补丁清单与挂点
├── quickstart.md        # 分阶段验证指引
└── checklists/requirements.md
```

### 仓库结构（新增与变动）

```text
third_party/openworker/app/    新增：上游快照（upstream/）、补丁（patches/）、清单与许可
third_party/openworker/        阶段四删除：harness 快照、补丁 0001–0003、dist/、build 缓存
internal/workbench/            新增：生命周期、代理、策略适配、组件核对，无任务持久化
internal/store/                沿用网关存储和历史迁移，不新建工作台任务表
internal/admin/                新扩展接口与 /workbench 路由；网关接口不变
internal/gateway/              按专属 Key 和执行标识记录模型调用，不管理任务
internal/cli/                  工作台客户端，拒绝旧任务编号，保留命令退出码
internal/scheduler/ 等         阶段四删除：任务状态机（internal/scheduler）、internal/taskexec 的 agent 进程管理、internal/agent、internal/workerproto、internal/workertools；internal/acceptance 仅保留检查执行所需部分
tools/openworker-bridge/       阶段四删除
web/                           导航加「任务工作台」；阶段四删除 Tasks、Agents 与任务执行组件
desktop-starters/              随包侧车目录与工作台静态资源；退出回收侧车
scripts/                       workbench-build.ps1（补丁重放、界面构建、侧车冻结、清单）；check.ps1 接入
tests/integration/、tests/drill/  新增工作台用例；旧任务路径用例随阶段四删除或改写
```

**结构决定**：任务扩展随侧车补丁引入，Go 接入代码进 `internal/workbench`（Go）并复用现有 `store`/`admin`/`acceptance`/`workspace`/`ragvec`；上游代码不直接改，全部走补丁；界面不重写，只做挂载与品牌适配。

## 风险与对策

| 风险 | 对策 |
| --- | --- |
| 上游 Python 桌面应用维护放缓、停更（调研第 3 节） | 基线固定 + 补丁清单可重放；重新评估触发条件见规格「实施与发布时核对」第 1 条；阶段一尽早验证冻结与启动 |
| 补丁面过大、升级困难 | 补丁按单一职责拆分（见 `contracts/patches.md`），尽量以配置/环境变量替代改源码；每个补丁附上游测试证据 |
| 侧车崩溃或令牌泄露 | 每次启动随机令牌只存内存；只监听回环；TGW 代理鉴权；退出与异常时回收进程树 |
| 模型经网关后行为漂移（重试、修参、压缩额外调用） | 关闭 SDK 自动重试；修参重发只对被 4xx 拒绝的参数做一次并按模型记住（被拒的请求没有产生输出）；压缩与摘要调用带同一执行标识并预扣 |
| 系统代理截走发往本机网关的请求（Windows 上 httpx 不认系统代理的回环例外，请求与专属 Key 会先经过代理进程） | 侧车里发往网关和 TGW 内部服务的 HTTP 客户端一律直连，不读环境变量与系统设置里的代理 |
| 便携包体积增大 | 只记录不设上限；PyInstaller onedir 仅收集必要模块与数据（上游清单已剔除 tkinter、matplotlib 等） |

## 复杂度追踪

| 偏离 | 为什么需要 | 更简单的替代为何被否 |
| --- | --- | --- |
| 仓库新增 Python 运行时（侧车） | 用户决定直接采用 OpenWorker 桌面应用；上游界面与调度以 Python 引擎为中心 | 以 Go/Rust 重写任务工作台或沿用 v0.4 自研路线，被用户明确否决（维护成本高、无法跟进上游） |
| 引入整份上游快照并打补丁 | 复用成熟实现、保持升级能力；仓库规则要求原文快照与补丁分离 | 直接改上游副本无法复核与升级；fork 后自维护偏离上游 |
