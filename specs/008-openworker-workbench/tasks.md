# v0.5 实施清单 · OpenWorker 任务工作台

[规格](spec.md) · [计划](plan.md) · [调研](research.md) · [数据模型](data-model.md) · [接口契约](contracts/workbench-api.md) · [侧车](contracts/sidecar.md) · [补丁](contracts/patches.md) · [快速验证](quickstart.md) · [验收矩阵](checklists/requirements.md)

## 如何接手

1. 按 [quickstart.md](quickstart.md) 准备工具（Go 1.26.11+、Node 22.12+、Python 3.12 仅构建期；`TEMP`/`TMP` 指到独立目录），从第一项未勾选的任务开始。默认完成整个 008；用户只要首个可用切片时做到阶段一（T701–T717）。
2. 每项先写或确认能暴露问题的失败场景，再完成实现与验证；满足「完成判据」后勾选并在本行末尾记证据（命令、用例名、结果）。没有实测证据不得勾选；缺条件只阻塞相关项并记原因。
3. 先复用上游与既有 TGW 模块：要改上游行为先看能否配置或环境变量，不能才写补丁（[patches.md](contracts/patches.md)），补丁逐条附上游测试证据。只对确认的缺口写实现。
4. 四个阶段的门槛见规格「四个阶段与完成门槛」；阶段适用项全部通过才算 v0.5 完成。SC-701 至 SC-717 的实测记录写进 [checklists/requirements.md](checklists/requirements.md)。

格式：`- [ ] T### [P?] [US?] 描述（路径）。依赖 …。完成判据：…`。`[P]` 表示可并行（不同文件、无未完成前置）；`[US?]` 仅用户故事阶段标注。

## Phase 1 · 基础：上游引入、构建、存储与侧车托管

本阶段无用户故事标签；完成前不做任何阶段验收。

- [ ] T701 导入上游快照 `388767af406ce95e714aff6b99e2c2ff0a481066` 的最小集（`coworker/`、`surfaces/gui/`、`tests/`、`packaging/openworker-server.spec`、`packaging/server_entry.py`、`LICENSE`、`pyproject.toml`）到 `third_party/openworker/app/upstream/`；写 `third_party/openworker/app/manifest.json`（提交、归档 SHA-256 `891102b8113d73be35720ed520073a9ff5180cf5b01775fda9a801afe0dc2c4f`、补丁清单占位、许可文件）。无前置。完成判据：逐文件与上游目录树 blob SHA 一致且文件为 LF；不含 `harness/`、`workerbots/`、`stt/`、`deploy/`、`docs/`。
- [ ] T702 [P] 写 `scripts/workbench-build.ps1`：`-CheckManifest`（重放补丁并核对 SHA-256）、界面构建（Node，Vite 输出嵌入目录）、侧车冻结（Python 3.12 + PyInstaller onedir，按 `packaging/openworker-server.spec`）、产物版本与摘要写入 manifest；在 `scripts/check.ps1` 接入入口。依赖 T701。完成判据：本机产出 `tgw.exe` 同目录 `workbench/` 与 manifest；重复构建摘要一致；构建期之外不联网。
- [ ] T703 [P] 迁移 `internal/store/migrations/020_workbench.sql` 与 store 读写（[data-model.md](data-model.md) 第 1 节九张表，含 `used ≤ limit` 与 `wb_tasks.task_id` 起点 = 旧 `tasks` 最大号 + 1）；旧任务表只读封装。依赖 T701。完成判据：迁移在空库与含旧数据（到 019）的库上通过；CRUD 与约束用例通过（`internal/store/workbench_test.go`）。
- [ ] T704 新建 `internal/workbench/`：侧车生命周期（选回环端口、直接创建子进程、环境变量按 [sidecar.md](contracts/sidecar.md) §1 注入、`/v1/health` 就绪超时 20 秒、`COWORKER_STATE_LOCK=strict`、进程树回收、遗留侧车清理）与组件核对（manifest 版本与 SHA-256）。依赖 T701。完成判据：单实例、缺件/版本不符拒绝启用、退出无遗留进程（`internal/workbench/lifecycle_test.go`）。
- [ ] T705 [P] 同源代理与静态托管：`/workbench/` 静态（界面构建产物）、`/workbench/api/*` → 侧车 `/v1/*`、`/workbench/ws/*` → 侧车 `/ws/*`；套用看板守卫（会话 + Host/Origin），代理层覆盖 `X-OpenWorker-Token`、替换 WS 子协议、剥离 `Set-Cookie`；停用时 503 `workbench_disabled`；代理拒绝清单（按上游路由表逐条核对）：上游自动化/计划写入、模型与提供方凭据写入、云/连接器/远程/语音/更新路径返回 403 `bypass_forbidden`，计划与任务创建只走 `/api/workbench/*`，上游提供方只指向网关且不可从界面修改。依赖 T704。完成判据：代理与守卫用例（`internal/workbench/proxy_test.go`）；浏览器侧拿不到侧车令牌；拒绝清单各路径 403 用例通过。
- [ ] T706 [P] 内部回调通道 `/internal/workbench/*`（仅回环 + `X-TGW-Workbench-Token`）：`admit`、`release`、`budget/consume`、`interactions`、`events`、`deliver` 的路由与鉴权骨架。依赖 T704。完成判据：无令牌/外部来源拒绝；路由契约与 [workbench-api.md](contracts/workbench-api.md) §3 一致（`internal/workbench/internal_api_test.go`）。
- [ ] T707 [P] 看板导航加「任务工作台」入口与未启用/启动中页面（`web/src/App.tsx`、导航组件、新页面文件）；路由 `/workbench` 从 TGW 入口进入。依赖 T704。完成判据：未启用时进入显示启用页并跳回入口；导航在 390/1440 宽度正常（组件测试）。
- [ ] T708 [P] 补丁工作流：在 `third_party/openworker/app/patches/` 建立补丁生成/应用/核对脚本（`git apply --check`、空行上下文、清单摘要），与 [patches.md](contracts/patches.md) 对应。依赖 T701。完成判据：`-CheckManifest` 能列出未应用/摘要不符的补丁并失败退出。

## Phase 2 · 阶段一 完整引入（US1；FR-701 至 FR-705、FR-720、FR-722、FR-723；SC-701、SC-702、SC-703、SC-717）

目标：跑通上游原生前后端与 Windows x64 运行环境，中文化与品牌适配，模型统一经 TGW。独立验收：空目录、回环假上游、浏览器完成启用、提问、停止、追问、回看、返回网关。

- [ ] T709 [US1] 补丁 `0005-tgw-model`：默认提供方指向 TGW 的 OpenAI 兼容端点（base URL 与专属 Key 只从环境读取，不落 `secrets.json`）；请求附加 `X-TGW-Workbench-Task` / `X-TGW-Workbench-Round`；关闭 SDK 自动重试与修参重发；隐藏厂商 Key 与登录入口；子 agent 子引擎（explore、spawn_agent）的请求同样经此端点并带父任务执行标识。依赖 T708。完成判据：补丁可重放；上游测试子集与新增用例通过（请求头、无重试、无密钥落盘、子 agent 请求归属）。
- [ ] T710 [US1] 补丁 `0007-gui-tgw-shell`：API 基址与令牌改同源（`/workbench/api`、`/workbench/ws`，令牌由代理注入）；产品名、窗口标题、关于信息显示 TGW；默认中文；隐藏云/远程/连接器/语音/更新入口；加返回网关入口；术语统一（执行者 = OpenWorker、角色/助手 = coworker、模型组 = Token 组）；模型选择器由 TGW 组生成（组名 + 对外模型名，组变更即时反映）。依赖 T708、T705。完成判据：上游 GUI 的 Vitest/Playwright 子集与新增用例通过；SC-717 的键集与品牌扫描有记录。
- [ ] T711 [US1] 补丁 `0008-outbound-off`：自动更新、遥测、云账户与 OAuth broker、托管连接器、远程机器、云端机器、模型与工具下载、联网搜索、语音默认关闭；工作台设置逐项显式开关并说明外发范围（FR-723）；自动更新由 TGW 升级流程负责。依赖 T708。完成判据：默认配置下无外部出站（抓包或日志审计）；逐项开关用例通过。
- [ ] T712 [US1] 启用/停用接口与专属 Key：`internal/admin/workbench.go` 实现 `GET /api/workbench`、`POST /api/workbench/enable`（校验确认、主组与专属对外 Key 创建绑定、拉起侧车）、`disable`（停止新受理、在途安全暂停、回收侧车）、`retry`；错误码按 [workbench-api.md](contracts/workbench-api.md) §2。依赖 T703、T704、T705。完成判据：接口用例通过（含未确认、缺组件、组为空、重复启用幂等）。
- [ ] T713 [US1] 启用页与状态展示（`web/src/pages/Workbench.tsx` 等）：首次启用说明费用、数据发送、授权与后台运行；缺件、未授权、版本不符、不可用分别给出原因与修复入口；停用时说明网关、配置与旧历史查询仍可用。依赖 T712。完成判据：组件测试覆盖各状态与确认流程；不产生任何推理。
- [ ] T714 [US1] 网关按执行标识归属：`internal/gateway` 读取 `X-TGW-Workbench-Task` / `X-TGW-Workbench-Round` 并写入调用记录（沿用既有执行标识机制）；模型选择只用 TGW 授权组与执行配置；看板 `web/src/pages/Calls.tsx` 加按工作台任务/轮次筛选（URL 参数、可清除），扩展面板给对应深链。依赖 T709、T712。完成判据：调用记录可按任务/轮次归属与筛选（筛选在 URL 中可复现）；禁用或撤权后工作台请求被拒且不直连厂商。
- [ ] T715 [US1] 界面与品牌验收（[quickstart.md](quickstart.md) 阶段一第 3、5 步）：中文有效键集与英文一致、品牌扫描、许可声明位置、停用后三协议各完成一次独立调用；把上游 pytest 子集、GUI Vitest/Playwright 纳入 `scripts/check.ps1`。依赖 T710、T711、T713、T714。完成判据：SC-701、SC-702、SC-703、SC-717 证据写入验收矩阵。
- [ ] T716 [US1] 随包与桌面：便携版 `resources/gateway/workbench/` 与独立目录 `workbench/` 布局（`desktop-starters/`、`cmd/tgw/`）；启动就绪 20 秒超时与重试；退出、停用、异常时回收侧车进程树；组件缺失/损坏时停用并保留数据。依赖 T702、T704。完成判据：打包版首启、重复启动聚焦、端口冲突、退出重开、停用恢复各验一次。
- [ ] T717 [US1] 阶段一集中验证：Windows 相对路径与中文空格路径、离线启动、假上游首次对话；SC-701 至 SC-703、SC-717 全套；`scripts/check.ps1` 通过。依赖 T709–T716。完成判据：阶段一门槛四条 SC 全部有实测证据；阶段一可独立交付并标为完成。

## Phase 3 · 阶段二 替换任务工作台（US2；FR-706、FR-707、FR-708；SC-704、SC-705）

目标：新任务只由工作台受理；对话、查询、停止与计划运行不依赖页面在线。独立验收：可控时钟、两个独立目录与脚本化假上游，核对到期、重启、暂停、取消前后的实际启动次数。

- [ ] T718 [US2] 补丁 `0001-durable-claim`：到期领取、任务建立与下次时间推进在同一侧车存储事务；持久化防重替代进程内 `_running_ids`；启动时遗留 `running` → 待核对；结果交由 TGW 裁决。依赖 T708。完成判据：补丁可重放；强停窗口（领取后、回执后）重启不重复领取、不永久悬挂（侧车 pytest 新增用例）。
- [ ] T719 [US2] 补丁 `0002-manual-run`：手动「立即运行」走同一受理并由服务端执行（浏览器只订阅会话）；`finalize_manual_run` 不再无条件成功。依赖 T718。完成判据：关页后立即运行继续、重复点击不产生两份、失败不记 ok。
- [ ] T720 [US2] 补丁 `0003-result-truth`：provider 异常（ERROR 事件）或取消后的运行不得记 `ok`；运行结果以 TGW 交付核对为准。依赖 T718。完成判据：假上游注入 429、鉴权失败、输出后断流，运行不显示成功且不重放。
- [ ] T721 [US2] 计划接口 `POST /api/workbench/plans`（`internal/admin/workbench.go`）：确认前展示内容、目录、执行者、模型、时区、下次时间、权限、单次预算与验收方式；拒绝无效时区、表达式与已过期一次性时间（422，不静默回退本机时区）；编辑、暂停、恢复、立即运行、删除。依赖 T712、T718。完成判据：接口用例覆盖校验与状态变化；计划与运行记录写入侧车并镜像扩展字段（`wb_plans`）。
- [ ] T722 [US2] 受理门基础版（`internal/workbench/admission.go`，`admit`/`release`）：持久化占位；同一计划最多一项未收尾任务、到期重叠记跳过、手动重叠返回当前任务；先到先得。依赖 T706、T718。完成判据：并发与重叠用例通过；占用与释放序列可核对。
- [ ] T723 [US2] 重启与遗留处理：TGW 启动时若已启用则拉起侧车并把遗留 `running` 置待核对（`waiting_pending`，原因「服务重启」）；不得静默续跑或重放；侧车崩溃同样处理。依赖 T719、T722。完成判据：强停与崩溃窗口演练通过（SC-709 相关分段）。
- [ ] T724 [US2] 新任务入口收口：看板任务提交、草稿整批提交与 `tgw task` 改为工作台客户端（`internal/cli/` 转发到 TGW 工作台接口，子命令与退出码契约保持，不代用户批准）；旧调度器不再受理新任务。依赖 T721、T722。完成判据：三入口各提交一次只生成一份工作台任务；CLI 退出码契约用例通过；旧任务页不再新增旧任务。
- [ ] T725 [US2] 阶段二集中验证：SC-704（工作台、批次、规范、CLI、计划立即运行各重复提交 10 次仅一份；100 次本机单任务提交 P95 ≤ 2 秒；状态变化 5 秒内可见）、SC-705（一次性、周期、错过 3 次、重叠、编辑、暂停恢复、夏令时、无效时区、领取后强停）；[quickstart.md](quickstart.md) 阶段二第 1–3 步；代理拒绝清单 403 用例（上游直写自动化/模型被拒）。依赖 T718–T724。完成判据：两条 SC 实测证据写入验收矩阵。

## Phase 4 · 阶段三 迁移差异化能力（US2、US3、US4；FR-709 至 FR-717；SC-706 至 SC-711）

目标：把 002 的调度规则、006 的权限/审批/预算/恢复、003/004 的项目/规范/草稿/验收/记忆/资料以扩展接入工作台。独立验收：临时项目、合成附件、可信检查预设与假上游。

- [ ] T726 [US2] 受理门完整规则（`internal/workbench/admission.go`）：高/中/低优先级、同级先到先执行、低档连续排队超 1 小时提中档、默认全局并发 3、项目与执行器上限、目录互斥、全局暂停；待前置与待人工不占执行位；普通高优先级不抢占；可查看原因、调优先级、暂停、继续、取消、安全重试。依赖 T722。完成判据：SC-706 矩阵（高中低各 10 项、两执行位、重复 5 轮；默认 3、改为 2；违规启动 0 次）。
- [ ] T727 [US2] 额度判定与两阶段让路（`internal/workbench/quota.go`，只读网关调用记录）：首次耗尽阻止低档排队与等待，重试仍耗尽才安全暂停低档运行；重排与重启保持阻塞关系；解除后恢复会话与等待时刻；默认间隔 30 分钟、累计上限 12 小时，让路不计入；普通可安全恢复失败最多自动重试一次，已输出中断、取消、拒绝、结果不明不走自动重试。依赖 T726。完成判据：SC-707 五轮让路与恢复（含重启、再次耗尽、13 小时让路、无压力对照）。
- [ ] T728 [US3] 补丁 `0004-approval-policy`：定时运行不再自动放行 `WRITE_TOOLS` 与名字白名单；关闭 auto-approve reviewer、attendance `auto` 与 `auto-answer`；审批/提问/目录申请入收件箱并登记 TGW（带任务、轮次、写前版本、差异摘要）；子 agent 不绕行（explore 只读 plan 模式免审批；spawn_agent read_only 不写不执行 shell，inherit 继承父权限与审批流、进 TGW 收件箱，传超时则到期拒绝、绝不自动批准；异步子 agent 未收尾不算执行结束）。依赖 T708。完成判据：上游测试由失败转通过的新用例与补丁证据；默认逐步审批下写既有文件停顿等人工；子 agent 用例（explore 免审批、inherit 写文件进 TGW 收件箱、拒绝后文件不变）。
- [ ] T729 [US3] 决定接口与记录（`internal/admin/workbench.go` + `wb_decisions`）：`POST /api/workbench/tasks/{taskId}/decisions` 校验版本、摘要、撤权、过期与目标变化；同一待办只生效一次，双窗口相反决定一个 409；决定由 TGW 转发侧车收件箱 resolve；回答密文交付后清除；`GET /api/workbench/tasks?needsAction=1` 返回批准、回答、核对、待验收、预算不足、依赖阻塞（统一待办的唯一来源，看板总览与待办卡片读同一接口）。依赖 T728、T703。完成判据：SC-708（即时与定时分别覆盖拒绝、两窗口反向决定、旧版本、撤权、越界、回答和重启）；待办列表与收件箱待办一致。
- [ ] T730 [US3] 补丁 `0006-budget-hooks`：工具执行前调用 `/internal/workbench/budget/consume` 预扣（调试检查同时扣工具与检查）；活动时间开始/暂停/恢复/结束上报；请求预扣由网关按执行标识完成；子 agent 子引擎（explore、spawn_agent）的请求与工具调用计入父任务轮次。依赖 T706、T709。完成判据：补丁可重放；预扣不足时两项都不扣、停在待核对；子 agent 调用计入同一轮次余额，异步子 agent 未收尾时不判执行结束。
- [ ] T731 [US3] 预算与时限（`internal/workbench/budget.go`、`wb_round_budget`）：请求/工具/检查原子预扣（`UPDATE … WHERE used < limit`）、跨重启累计、追加整份只加一次、重检不扣请求；`active_ms` 按限计时（暂停、等人、排队、停机、独立验收不计入，超时按安全失败并沿用一次自动重试）；余量、耗时与停止原因可查。依赖 T730、T714。完成判据：SC-709 与 SC-711 的预算/计时分项（恰好用完可交付、越界停待核对、重复追加无效、假时钟场景）。
- [ ] T732 [US3] 恢复与回执（`internal/workbench/recovery.go`、`wb_actions`）：关闭页面不取消；退出停止派发并回收；优先恢复同一会话，有可靠回执则复用，证明未执行才可再次执行；不确定时展示最后可信步骤、文件与原因，核对前禁止新副作用；不能安全续接时只允许取消或另建任务。依赖 T719、T720、T731。完成判据：在扣减、写入、回执前后与取消时分别中止的演练通过（SC-709）。
- [ ] T733 [US4] 项目与规范接线：`spec_gen` / `spec_revise` 经工作台受理与回调；规范交付限定目录和必交文件，确认及拆分复核版本；未确认不能拆队列（沿用 `internal/store`、`internal/workspace`、`internal/admin` 既有行为，仅换接线）。依赖 T724、T726。完成判据：规范生成、修订、确认、拆分与非法批次整批拒绝用例通过（SC-710 前半）。
- [ ] T734 [US4] 草稿与前置依赖（`wb_task_deps`、`POST /api/workbench/drafts/dispatch`）：同项目同批次多前置；缺项、跨范围、自依赖、循环、部分选链整批拒绝并指出原因；全部直接前置验收通过才有资格；独立项正常运行，不级联取消。依赖 T733。完成判据：SC-710（四任务 A→B、B+C→D 场景；提前启动 0 次、跨项目读取 0 次）。
- [ ] T735 [US4] 交付核对与验收（`/internal/workbench/deliver`、`wb_acceptance`）：区分执行结束、交付核实与验收通过；模型报错、错误、未决动作、缺必交物或交付漂移不报成功；按 004 冻结自动/人工/双重验收与检查预设（复用 `internal/acceptance` 的冻结与副本规则）；检查异常与失败分列、仅重检不重启模型；确认返工沿原编号开新轮、保留证据；归档记忆与规范回填先于终态；`POST /api/workbench/tasks/{taskId}/acceptance`（`rerun`/`confirm`/`reject`，版本与证据漂移 409，仅重检不启动模型）供工作台扩展面板与看板项目汇总共用。依赖 T720、T726、T733。完成判据：SC-711（三种验收、缺交付、引擎/模型报错、检查异常、版本漂移、退回、返工轮次）。
- [ ] T735a [US4] 补丁 `0009-gui-extensions`：任务详情 TGW 扩展面板（任务号、优先级、依赖、预算/限额、验收，链接回 TGW 项目页），面板内直接完成仅重检、确认、退回、返工、追加预算、改优先级（调用 `/api/workbench/tasks/{taskId}/acceptance`、`rework`、`budget/append`、`priority`）；计划表单 TGW 字段（优先级、预算、验收、项目）；收件箱加 TGW 待办分区（读 `needsAction=1`）且决定走 TGW 校验；设置区加「调度与预算设置」入口（读 TGW 设置接口/跳转，取值不重复写一份）；`/workbench/#/task/<taskId>` 深链路由；看板卡片与 `tgw task show` 打印 `/workbench/#/s/<sessionId>` 或 `#/task/<taskId>`。依赖 T710、T729、T735。完成判据：扩展面板读取 `GET /api/workbench/tasks/{taskId}` 并按状态显示，六类验收动作均不切页完成且与看板项目页结果一致；收件箱 TGW 待办分区与看板待办条目一致；深链在刷新、复制链接与重开后定位原对象；跨文档互跳（整页切换）在浏览器与 Electron 下通过。
- [ ] T736 [US4] 记忆与资料扩展：TGW 项目记忆（脱敏归档、摘要注入）与知识库（FTS5、混合检索、可选重排）接入工作台（FR-715）；上游偏好型记忆与技能保留为个人偏好，不承载项目结论；「项目资料」（TGW 知识库与只读附件）与「对话附件」（上游上传）名称与入口分开。依赖 T735。完成判据：合成标记核对记忆与检索无凭据原文；未验收成果不作为已验证结论注入。
- [ ] T737 [US2][US3][US4] 阶段三集中验证：SC-706 至 SC-711 全套（含真实进程演练、假上游、临时项目）；[quickstart.md](quickstart.md) 阶段三 1–4 步；`scripts/check.ps1 -WithDrill` 通过。依赖 T726–T736、T735a。完成判据：阶段三门槛六条 SC 证据写入验收矩阵。

## Phase 5 · 阶段四 退役旧任务系统（US5、US6；FR-718 至 FR-721；SC-712 至 SC-716、SC-713）

目标：删除重复的前后端、旧调度逻辑与不再需要的 Rust 桥接；旧任务只读；升级与许可可核对。独立验收：仓库检索、删除后回归、旧样本只读、补丁重放。

- [ ] T738 [US6] 删除旧任务页与任务执行组件（`web/src/pages/Tasks.tsx`、`Agents.tsx`、`web/src/components/ExecutionDetail.tsx`、`ExecutionPending.tsx`、`ExecutionFiles.tsx`、`ExecutionPreviewSummary.tsx`、`ExecutionPolicyFields.tsx`、`TaskRunsTable.tsx`、`TaskDetail.tsx`、`TaskSubmitDrawer.tsx`、`ExecutionContext.tsx` 等及其测试与 e2e 用例）；看板路由清理。依赖 T737。完成判据：前端构建与 lint 通过；工作台入口替代导航。
- [ ] T739 [US6] 删除旧调度状态机与执行适配：`internal/scheduler/` 任务状态机、`internal/agent/`、`internal/workerproto/`、`internal/workertools/`、`internal/taskexec/` 中非验收部分（`internal/acceptance` 仍需要的进程执行保留并收窄）；对应测试删除或改写。依赖 T737。完成判据：`go build ./...` 与 Go 包测试通过；任务状态唯一主体为工作台（代码检索证实）。
- [ ] T740 [US6] 删除受管 Rust 引擎：`tools/openworker-bridge/`、`third_party/openworker/` 下 harness 快照与补丁 0001–0003、`dist/` 与相关构建脚本（`scripts/openworker-build.ps1` 等）、`specs/006-*` 对应的运行入口引用更新。依赖 T739。完成判据：仓库与新包中受管引擎文件计数为 0；相关脚本与测试清理。
- [ ] T741 [US6] 旧任务只读查询（`internal/admin` + `internal/store`）：同一工作区旧任务按原号只读（执行记录、用量、交付说明、验收证据、未验收标记），区分来源；旧写操作 409 明确拒绝；编号不复用；缺失信息按实际展示；不得迁移、续跑、重试、重新验收、自动补记或作为前置；空工作区不扫描其他目录。依赖 T739。完成判据：SC-712 的旧样本部分（已通过、未验收、失败、取消、残留非终态）。
- [ ] T742 [US6] `tgw task` 客户端清理与契约：保留提交、列表、详情、跟随、控制、验收及退出码；命令行不得代用户批准；无交互终端不自动批准。依赖 T724、T739。完成判据：CLI 契约测试通过；SC-712 的新任务入口唯一与退出码部分。
- [ ] T743 [US5] 旧链接与入口：旧 `/tasks/<编号>` 等地址转到只读视图；看板与工作台深链一致；空工作区不显示旧任务。依赖 T741。完成判据：旧链接、刷新、复制链接用例通过；SC-712。
- [ ] T744 [US5] 干净 Windows x64 离线便携验证：中文空格路径、组件损坏、端口冲突、重复启动、中断、退出重开、停用恢复（[quickstart.md](quickstart.md) 阶段四第 3 步）。依赖 T716、T738–T743。完成判据：SC-713 证据写入验收矩阵。
- [ ] T745 [US6] 补丁重放与许可：`scripts/workbench-build.ps1 -CheckManifest` 在干净树重放得到与 manifest 一致的差异；模拟上游新提交验证冲突时停止升级；随包 `LICENSE`、`licenses/` 与 `THIRD_PARTY_NOTICES` 核对。依赖 T702、T740。完成判据：SC-715。
- [ ] T746 [US6] 外联与凭据、语言与品牌验收：默认配置出站 0 次、逐项开关只发起该项、合成凭据标记 0 次（SC-716）；中文键集与品牌扫描复跑（SC-717）。依赖 T711、T710。完成判据：SC-716、SC-717 证据更新。
- [ ] T747 [US6] 阶段四集中验证：`scripts/check.ps1 -WithDrill`、看板与工作台 e2e、侧车 pytest、`git diff --check`；SC-712 至 SC-716 全套；仓库检索旧组件计数为 0。依赖 T738–T746。完成判据：阶段四门槛 SC-712 至 SC-716 证据写入验收矩阵；v0.5 四阶段全部通过。

## Phase 6 · 收尾与横切

- [ ] T748 文档回填：`specs/008-openworker-workbench/spec.md` 成功标准下记实测结果（日期、机器、命令）；`research.md` 未核实项更新；`AGENTS.md` 代码结构表移除退役目录、加入 `internal/workbench` 与 `third_party/openworker/app`。依赖 T747。完成判据：文档链接与命名核对通过；`git diff --check`。
- [ ] T749 [P] 验收矩阵与清单：`specs/008-openworker-workbench/checklists/requirements.md` 按证据勾选，记证据位置；`quickstart.md` 按实际命令与脚本更新。依赖 T747。完成判据：17 条 SC 都有实测记录或明确的未通过原因。
- [ ] T750 [P] 覆盖核对：逐条核对 FR-701 至 FR-723 与任务/验收的对应表（写进本文件末尾或验收矩阵），确认没有无任务承接的 FR；记 `.local/NOTES.md`。依赖 T747。完成判据：23 条 FR 全部有任务与证据。

## 依赖与阶段门槛

| 阶段 | 任务 | 门槛（SC） | 可独立交付 |
| --- | --- | --- | --- |
| 基础 | T701–T708 | — | 否 |
| 一 完整引入 | T709–T717 | SC-701、SC-702、SC-703、SC-717 | 是（US1 最小可用切片） |
| 二 替换任务工作台 | T718–T725 | SC-704、SC-705 | 是 |
| 三 迁移差异化能力 | T726–T737 | SC-706 至 SC-711 | 是 |
| 四 退役旧任务系统 | T738–T747 | SC-712 至 SC-716 | 是 |
| 收尾 | T748–T750 | — | 否 |

- 阶段二起依赖阶段一的启用、代理与模型接线；阶段三依赖阶段二的受理与领取；阶段四依赖阶段三全部接线完成。
- 可并行：T701 完成后 T702、T703、T704、T708 互不阻塞；T705、T706、T707 在 T704 之后可并行；阶段三的 T728（补丁）、T730（预算补丁）与 T733（项目接线）可分头推进。

## 实施策略

1. **MVP 先行**：先做基础与阶段一（T701–T717），得到「启用工作台 → 中文对话 → 模型经 TGW → 停用」的可用切片，验证上游冻结包与同源代理可行后再动调度补丁。
2. **补丁递增**：每条补丁（0001–0009）单独提交并附上游测试证据，保持可重放；阶段四前不再新增补丁面。
3. **每阶段收尾跑门槛**：只做与改动相关的定向测试；阶段末集中跑该阶段 SC 演练，阶段四完成后做一次整轮集中验证。
4. **写代码前先说一声**：进入应用的实现任务（T701 起）之前，停下提醒使用者切换模型。
