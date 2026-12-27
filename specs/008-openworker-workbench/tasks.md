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

- [x] T701 导入上游快照 `388767af406ce95e714aff6b99e2c2ff0a481066` 的最小集（`coworker/`、`surfaces/gui/`、`tests/`、`packaging/openworker-server.spec`、`packaging/server_entry.py`、`LICENSE`、`pyproject.toml`）到 `third_party/openworker/app/upstream/`；写 `third_party/openworker/app/manifest.json`（提交、归档 SHA-256 `891102b8113d73be35720ed520073a9ff5180cf5b01775fda9a801afe0dc2c4f`、补丁清单占位、许可文件）。无前置。完成判据：逐文件与上游目录树 blob SHA 一致且文件为 LF；不含 `harness/`、`workerbots/`、`stt/`、`deploy/`、`docs/`。　**完成（2026-12-26）**：`python -I scripts/workbench-manifest.py import` 从归档导入 1348 个文件并逐个对照目录树 blob SHA；`verify` 输出 `checked: 1348, tracked: 1348, ok: true`（无缺失、多余、摘要不符、CR、未引入目录与被 git 忽略的文件），归档摘要与清单一致。
- [x] T702 [P] 写 `scripts/workbench-build.ps1`：`-CheckManifest`（重放补丁并核对 SHA-256）、界面构建（Node，Vite 输出嵌入目录）、侧车冻结（Python 3.12 + PyInstaller onedir，按 `packaging/openworker-server.spec`）、产物版本与摘要写入 manifest；在 `scripts/check.ps1` 接入入口。依赖 T701。完成判据：本机产出 `tgw.exe` 同目录 `workbench/` 与 manifest；重复构建摘要一致；构建期之外不联网。　**完成（2026-12-26）**：`scripts/workbench-build.ps1` 在未改动的上游上完整走通（`npm ci` + Vite；venv + 锁定依赖 + PyInstaller onedir）：产物是 `tgw.exe` 同目录的 `workbench/`（`openworker-server.exe` 与 `_internal/` 共 1157 个文件、约 100 MB；界面 15 个文件、约 4.4 MB，写进 `internal/workbench/ui/dist/` 供 go:embed）与 `manifest.json`。连续两次构建，界面与侧车的目录树摘要完全一致（1157/1157 个文件相同；做法是固定 `SOURCE_DATE_EPOCH`、`PYTHONHASHSEED` 并归一 pip 的 RECORD）。依赖锁在 `requirements-lock.txt`。冻结的侧车 `--check` 返回 ok，约 10 秒就绪，只监听 127.0.0.1，启动期间 `netstat` 只见回环端点（运行期不联网的完整验收在 SC-716）。`scripts/check.ps1` 增加「工作台清单与补丁重放」一步。
- [x] T703 [P] 在 `cmd/tgw/` 和 `internal/store/` 验证网关原位沿用，从首个可用版本起禁止启动旧调度器、恢复与清扫。按 [数据边界](data-model.md) 隔离新工作台状态根，不在网关库新增任务表。不迁移、删除或展示旧任务。依赖 T701。完成判据：空工作区与带存量 Key、未到期窗口、历史调用和残留任务的合成工作区分别启动，前者不扫描其他目录，后者原网关可用，旧任务零启动、零写入。　**完成（2026-12-26）**：`cmd/tgw` 不再构造与启动旧调度器（无 Recover、Start、SweepWorkerSessions、Close），`api.LegacyTasksRetired` 使旧任务、验收与 agent 接口整体返回 503 `scheduler_unavailable`，项目页不再统计旧任务。进程内用例 `TestLegacyTaskRoutesRetiredWithoutScheduler`（`internal/admin`）；真实进程演练 `TestV5DrillUpgradeKeepsGatewayDataOnly`（`tests/drill`：带存量 Key、未到期窗口、历史调用与排队、运行中、等额度三种残留任务的工作区重启后，旧任务相关的表逐表一致；原 Key 第 3 次调用通过、第 4 次仍被窗口 429 拦下；已停用 Key 仍被拒；升级前的调用记录仍在；启用前不建 `workbench` 目录；诱饵目录未被读写）。43 个依赖旧调度器的演练用例改以 `skipLegacyScheduler` 显式跳过（不计入证据），随 T739 删除。`go test ./internal/admin ./internal/cli ./tests/integration` 通过。
- [x] T704 新建 `internal/workbench/`：侧车生命周期（选回环端口、直接创建子进程、环境变量按 [sidecar.md](contracts/sidecar.md) §1 注入、存活探测与鉴权就绪握手分开，超时 20 秒、`COWORKER_STATE_LOCK=strict`、进程树回收、遗留侧车清理）与组件核对（manifest 版本与 SHA-256）。依赖 T701。完成判据：用最小假服务核对握手，T716 再验真实侧车。单实例、缺件/版本不符拒绝启用、退出无遗留进程（`internal/workbench/lifecycle_test.go`）。　**完成（2026-12-26）**：`internal/workbench`（`lifecycle.go`、`run.go`、`manifest.go`、`env.go`、`reap_*.go`）。用例把测试程序自己复制成 `openworker-server.exe` 当假侧车：`TestLifecycleReadyHandshake`（两步握手、只注入白名单变量与本次变量、日志脱敏、重复启动幂等、停止后无进程）、`TestLifecycleComponentChecks`（目录缺失、版本不符、文件被替换、多出未登记文件时拒绝启动且不拉起进程）、`TestLifecycleHandshakeFailures`（不认令牌、超时）、`TestLifecycleSingleInstance`、`TestLifecycleReapsLeftover`（只回收随包侧车且启动它的进程已不在的；别的程序不碰）、`TestLifecycleUnexpectedExit`。`go test ./internal/workbench -count=3` 通过。
- [x] T705 [P] 同源代理与静态托管：`/workbench/` 静态（界面构建产物）、`/workbench/api/*` → 侧车 `/v1/*`、`/workbench/ws/*` → 侧车 `/ws/*`；套用看板守卫（会话 + Host/Origin），代理层覆盖 `X-OpenWorker-Token`、替换 WS 子协议、剥离 `Set-Cookie`；停用时 503 `workbench_disabled`；代理拒绝清单（校验 WS 单次票据和帧权限，按上游路由表逐条核对）：上游自动化/计划写入、模型与提供方凭据写入、云/连接器/远程/语音/更新路径返回 403 `bypass_forbidden`，计划与任务创建只走 `/api/workbench/*`，上游提供方只指向网关且不可从界面修改。依赖 T704。完成判据：代理与守卫用例（`internal/workbench/proxy_test.go`）；浏览器侧拿不到侧车令牌；拒绝清单各路径 403 用例通过。　**完成（2026-12-26）**：`internal/workbench/proxy.go`、`ws.go`、`policy.go`、`ui/`，接口层 `internal/admin/workbench.go`（`/workbench/` 挂在看板守卫下，`POST /api/workbench/ws-ticket`），主程序 `cmd/tgw/main.go` 装配。用例（`internal/workbench/proxy_test.go`）：`TestProxyRouteTableCoversUpstream`（从上游快照读出 295 条 HTTP 路由，`/v1/` 下放行 59 条、与 `internal/workbench/testdata/allowed_routes.txt` 一致，其余 232 条拒绝）、`TestProxyGateDeniesClosedPaths`（约 130 条路径都是 403 `bypass_forbidden`，假侧车零收到）、`TestProxyForwardsWithSidecarToken`（侧车令牌由代理覆盖；浏览器带来的 `X-OpenWorker-*`、会话凭证、Cookie、来源与转发头不转过去，返回的 Cookie 与 CORS 头剥掉，令牌不出现在给浏览器的字节里）、`TestProxyInboxResolution`（只放行拒绝与回答）、`TestProxyUnavailable`（未启用 `workbench_disabled`、启动中 `not_ready`、组件缺失 `component_missing`）、`TestProxyStaticHostsUI`（不缓存、回退入口页面；本机构建过界面，实际运行通过——界面没有构建时该用例跳过，不计入证据）、`TestWebSocketTicket`、`TestWebSocketRelay`（握手、分片、帧权限、1002 与 1009、事件流只读）。守卫：`internal/admin` 的 `TestWorkbenchEntryBehindGuard`；真实进程：`tests/drill` 的 `TestV5DrillWorkbenchEntryDisabled`。另用未改动的上游冻结侧车冒烟一次（不入库）：约 12 秒就绪，`capabilities`、`sessions`、`settings` 经代理 200，WebSocket 握手的 Accept 与子协议正确。受管会话的只订阅判定留在 T721。
- [x] T706 [P] `internal/workbench/` 接入内部 evaluate 与 evidence 服务（仅回环 + `X-TGW-Workbench-Token`），复用现有排序、让路、项目资料与检查证据逻辑。依赖 T704。完成判据：按 [API 第 3 节](contracts/workbench-api.md) 拒绝未授权请求，无网关侧任务存储或状态变更回调。　**完成（2026-12-26）**：`internal/workbench/service.go`（入口与四道关：回环地址、非浏览器请求、POST、本次启动的内部令牌；工作台没有运行时没有有效令牌）、`evaluate.go`（002 的挑选与让路规则的无状态版本：`Evaluate` 按脱敏快照给出启动顺序、等待原因与让路建议，版本号原样带回）、`evidence.go`（`calls` 按执行标识读网关调用记录并给出额度证据，判定口径沿用 002；`project`、`check` 在接通之前回答 501 `not_wired`）；主程序把 `/internal/workbench/` 单独挂载，不套看板守卫。协议与字段写进[接口契约](contracts/workbench-api.md)第 3 节。用例（`internal/workbench/service_test.go`）：`TestInternalServiceAccess`（没有令牌、令牌不对、不是回环地址、带 Origin 或 Sec-Fetch-*、不是 POST、不是 JSON、有未知字段、正文过大、快照不合法都被拒绝，且被拒绝的请求不读任何东西；工作台停止后原令牌失效；经 `/workbench/` 入口访问不到内部服务）、`TestInternalServiceResults`、`TestCallsEvidenceQuota`、`TestEvaluateAdmission`、`TestEvaluateYield`、`TestEvaluateRequestValidation`。真实进程：`tests/drill` 的 `TestV5DrillWorkbenchEntryDisabled`（工作台没有运行时内部服务一律 401）。两个服务不写库、不排队、不回调；日志只记操作名、类型、动作号与条数。受理门的完整规则与额度的两阶段让路在 T726、T727 接到侧车上验证。
- [x] T707 [P] 看板导航加「任务工作台」入口与未启用/启动中页面（`web/src/App.tsx`、导航组件、新页面文件）；路由 `/workbench` 从 TGW 入口进入。依赖 T704。完成判据：未启用时进入显示启用页并跳回入口；导航在 390/1440 宽度正常（组件测试）。　**完成（2026-12-26）**：看板导航（`web/src/App.tsx`）在「工作空间」里加「任务工作台」；路由 `/workbench` 是看板里的入口页 `web/src/pages/Workbench.tsx`——侧车就绪时整页进入 `/workbench/`（用 replace，在工作台里按后退不会被困住），未启用时显示说明与「返回看板」，启动中每 1.5 秒重读状态，不可用时按原因码说明，读不到状态时可重试。状态来自新增的 `GET /api/workbench`（运行状态、原因与组件核对；核对结果缓存 15 秒，就绪时不再核对；缺的文件全部列出，`VerifyPackage` 与 `Inspect` 改用同一套判断）。组件测试（vitest）：`web/src/pages/__tests__/workbench.test.tsx`（未启用、组件缺失、启动中自动重读并进入、就绪、三类不可用原因、读不到状态、说明文字）与 `web/src/__tests__/navigation.test.tsx`（1440 侧栏、390 抽屉、就绪后整页进入）。Go：`internal/workbench` 的 `TestComponentsCheck`、`internal/admin` 的 `TestWorkbenchEntryBehindGuard`、真实进程 `tests/drill` 的 `TestV5DrillWorkbenchEntryDisabled`。启用开关、专属 Key 的字段与启用页在 T712、T713 补上。
- [x] T708 [P] 补丁工作流：在 `third_party/openworker/app/patches/` 建立补丁生成/应用/核对脚本（`git apply --check`、空行上下文、清单摘要），与 [patches.md](contracts/patches.md) 对应。依赖 T701。完成判据：`-CheckManifest` 能列出未应用/摘要不符的补丁并失败退出。　**完成（2026-12-26）**：`scripts/workbench-manifest.py` 的 `patch-begin`、`patch-save`、`synthesize [--full] [--record]`：补丁在临时 git 工作副本里改，存成 `a/`、`b/` 路径的补丁并登记摘要与用途，再从原文重放全部补丁、记录补丁后各文件的摘要。用一条临时补丁自检：`patch-save` 后 `synthesize` 通过；改动 `build/src` 里的补丁文件，`synthesize` 以非零退出并指出该文件；改动补丁本身，`scripts/workbench-build.ps1 -CheckManifest` 退出码 1（与清单里的摘要不一致）。

## Phase 2 · 阶段一 完整引入（US1；FR-701 至 FR-705、FR-720、FR-722、FR-723；SC-701、SC-702 对话部分、SC-703、SC-717）

目标：跑通上游原生前后端与 Windows x64 运行环境，中文化与品牌适配，模型统一经 TGW。独立验收：空目录、回环假上游、浏览器完成启用、提问、停止、追问、回看、返回网关。

- [x] T709 [US1] 补丁 `0005-tgw-model`：默认提供方指向 TGW 的 OpenAI 兼容端点（base URL 与专属 Key 只从环境读取，不落 `secrets.json`）；请求附加 `X-TGW-Workbench-Session` / `X-TGW-Workbench-Task` / `X-TGW-Workbench-Round`；关闭 SDK 自动重试，修参重发只对被 4xx 拒绝的参数做一次并记住（规则与理由见 [patches.md](contracts/patches.md)）；发往网关的客户端直连、不读系统代理；服务端拒绝写入提供方 Key、端点与自定义提供方（界面上的入口由 T710 在 `0007` 里隐藏）；子 agent 子引擎（explore、spawn_agent）的请求同样经此端点并带父任务执行标识。依赖 T708。完成判据：补丁可重放；上游测试子集与新增用例通过（请求头、无重试、无密钥落盘、子 agent 请求归属）。　**完成（2026-12-26）**：补丁 `third_party/openworker/app/patches/0005-tgw-model.patch`（SHA-256 `02aed0d9…ebd8c`，8 个文件：新增 `coworker/tgw.py` 与 `tests/test_tgw_model.py`，改 `providers/openai_provider.py`、`providers/registry.py`、`providers/router.py`、`observability/provider_view.py`、`observability/engine_hooks.py`、`server/manager.py`）。`patch-save` 从原文重放并记录补丁后摘要，`synthesize` 与 `workbench-build.ps1 -CheckManifest` 复查通过，`git apply --check` 对未打补丁的全量解包副本通过。规则见 [patches.md](contracts/patches.md) 的 `0005` 行（实施时把「关闭修参重发」细化为只对被 4xx 拒绝的参数改一次并按模型记住，已回写 plan、research、sidecar）。新增用例 `tests/test_tgw_model.py` 37 项在合成副本上通过：`test_default_client_points_at_the_gateway_with_the_env_key`、`test_without_tgw_the_default_client_is_upstreams`、`test_every_model_routes_to_the_one_gateway_client`、`test_headers_carry_only_what_is_known_and_only_safe_characters`、`test_a_tagged_view_sends_the_session_header`、`test_a_run_session_sends_its_task_and_round`、`test_explore_helper_requests_carry_the_parents_execution`、`test_spawn_agent_child_requests_carry_the_parents_execution`、`test_anything_but_a_4xx_refusal_is_raised_after_one_request`、`test_an_unrelated_400_is_not_fixed`、`test_a_fix_that_does_not_help_is_not_repeated`、`test_an_over_limit_max_tokens_is_dropped_once_and_remembered`、`test_a_renamed_max_tokens_is_remembered_by_the_refused_value`、`test_stream_rejections_are_fixed_once_and_remembered`、`test_on_the_wire_requests_carry_the_key_and_the_execution_headers`、`test_on_the_wire_the_sdk_sends_once`、`test_on_the_wire_a_refused_port_is_not_retried`、`test_the_sdk_default_client_would_go_through_a_proxy`、`test_settings_come_from_tgw_and_no_key_lands_on_disk`、`test_a_scheduled_run_sends_its_task_header` 等；相关的 17 个上游测试文件 445 项通过、1 项跳过（`test_compute_next_run_once_local_is_dst_aware`，上游在 Windows 上跳过），连同新增用例共 482 项通过。线路上用回环假网关核对：专属 Key 只在 `Authorization`、执行标识头齐全、`x-stainless-retry-count: 0`，400 时改一次参数再发、429/500/503 与连接被拒不重发；环境变量把请求指向冒充代理的服务时，SDK 默认客户端把请求交给了代理，TGW 模式的客户端直连。泄漏检查：用 TGW 模式跑完设置与各拒绝接口后，数据目录与状态目录里没有专属 Key，也没有用户尝试填入的 Key。另修复 `scripts/workbench-manifest.py`：合成副本 `build/src` 在 `.gitignore` 的 `build/` 之下，原来的 `git apply` 逐条「Skipped patch」却退出 0，补丁实际没打上（T708 自检因此没有发现）；现在重放时把仓库查找截在 `build/` 这一层，并在每个补丁后反向核对确实打上了。
- [x] T710 [US1] 补丁 `0007-gui-tgw-shell`：API 基址与令牌改同源（`/workbench/api`、`/workbench/ws`，令牌由代理注入）；产品名、窗口标题、关于信息显示 TGW；默认中文；隐藏云/远程/连接器/语音/更新入口；加返回网关入口；术语统一（执行者 = OpenWorker、角色/助手 = coworker、模型组 = Token 组）；模型选择器由 TGW 组生成（组名 + 对外模型名，组变更即时反映）。依赖 T708、T705。完成判据：上游 GUI 的 Vitest/Playwright 子集与新增用例通过；SC-717 的键集与品牌扫描有记录。　**完成（2026-12-26）**：补丁 `third_party/openworker/app/patches/0007-gui-tgw-shell.patch`（SHA-256 `06cf8cacea2418548658efad6bccff30fa5d6cdfa8f29e8f08892567afa4c367`，15 个文件：新增 `surfaces/gui/src/tgw.ts`、`src/components/TgwAbout.tsx`、`src/tgwShell.test.tsx`、`e2e/tgw-shell.spec.ts`；改 `index.html`、`src/api.ts`、`src/i18n.ts`、`src/App.tsx`、`src/components/Sidebar.tsx`、`src/components/SettingsView.tsx`、`src/locales/en.json`、`zh.json`；上游 e2e 断言旧品牌文案的 3 处行改为新文案：`e2e/boot.spec.ts`、`e2e/toolreq.spec.ts`、`e2e/skills-settings.spec.ts`）。规则见 [patches.md](contracts/patches.md) 的 `0007` 行；接口契约新增 `GET /api/workbench/models`（T712 实现）并明确连接地址上限 4096 字节。`patch-save` 从原文重放并记录补丁后摘要，`workbench-build.ps1 -CheckManifest` 退出 0，`build/src` 与 `build/work` 的 15 个文件逐字节一致，`git apply --check` 对未打补丁的 388767a 快照通过；`/workbench/` 之外仍走上游原地址与同步连接，上游用例不改。合成副本里 GUI 的 `tsc --noEmit` 通过；Vitest 新增 `src/tgwShell.test.tsx` 13 项与上游 19 个测试文件共 20 个文件 107 项通过（`api.auth.test.ts`、`Sidebar.test.tsx`、`SettingsView.worktrees.test.tsx`、`SettingsView.sandbox.test.tsx`、`Composer.model.test.tsx`、`Composer.draft.test.tsx`、`i18n.test.ts`、`locales.test.ts` 等；新用例覆盖同源基址、`X-TGW-Session` 与 401 重取、票据目标与子协议、取票期间消息入队、模型组标签、侧栏与关于、设置页可见集）。真实浏览器：`e2e/tgw-shell.spec.ts` 4 项通过（把生产构建按 TGW 的方式托管在 `/workbench/`，只模拟看板会话与侧车接口：标题「TGW 任务工作台」与 `lang=zh-CN`，页面正文不含上游产品名，模型选择器列出「对外模型名 · 组名」的 `gw-a`/`gw-b`（主组）与 `gw-c`（备用组）；侧栏菜单只有「返回网关管理」「项目」「关于 TGW」，无登录、连接器、自动化，关于对话框显示版本；除资源外所有请求同源，先 `GET /api/session`（无会话头）再 `/workbench/api/*` 全带 `X-TGW-Session`，无 `X-OpenWorker-Token`，`POST /api/workbench/ws-ticket` 的 `target` 是 `/workbench/ws/events`；`#/settings/models` 回落到 `#/settings/general`，设置只列「通用、上下文优化、技能、记忆、coworker」）；上游 Playwright 子集 8 个文件 25 项通过（`boot`、`chat`、`composer`、`smoke`、`skills-settings`、`toolreq`、`settings-routes`、`nav-collapse`，用系统 Edge 的 `channel: msedge`，临时配置不入库）。SC-717 键集与品牌扫描：`src` 下 145 个源文件的字面量 `t("…")` 共 2571 个有效键（排除动态前缀/后缀与 gallery、测试辅助），在 `en.json`（3949 键）与 `zh.json`（3869 键）中 0 缺失（新用例断言，含复数 `_other`）；窗口标题、侧栏、启动与空状态、设置、工作区信任、工具安装征询、技能入口、会话步骤说明（`steps.*`）与关于全部显示 TGW，`en`/`zh` 各余 54 处上游产品名只在工作台已隐藏的页面或上游模式生效的文案里（云、连接器、自动化、机器、沙箱、可观测性、自定义、更新、语音、引导、模型下载等，真实浏览器用例已断言页面正文与关于对话框不含）。Go：连接地址上限 512→4096 字节（中文工作目录编码后会超过 512），`wsTicket` 正文上限 8192；`TestWebSocketTicket`（超 4096 拒绝、中文长工作目录签发）与 `TestWebSocketRelay`、`TestWorkbenchEntryBehindGuard` 通过。
- [x] T711 [US1] 补丁 `0008-outbound-off`：自动更新、遥测、云账户与 OAuth broker、托管连接器、远程机器、云端机器、模型与工具下载、联网搜索、语音默认关闭；工作台设置逐项显式开关并说明外发范围（FR-723）；自动更新由 TGW 升级流程负责。补充受保护版本握手、子进程环境过滤和默认禁用项目写入，按侧车契约验证。依赖 T708。完成判据：默认配置下无外部出站（抓包或日志审计）；逐项开关用例通过。　**完成（2026-12-26）**：补丁 `third_party/openworker/app/patches/0008-outbound-off.patch`（SHA-256 `de2b153e484d3e113be3ae8263c7bd7d6cbb30ac6e738556756108a88bfe7fbb`，25 个文件：新增 `coworker/tgw_outbound.py`、`coworker/server/tgw_routes.py`、`tests/test_tgw_outbound.py`，改 22 个文件；规则见 [patches.md](contracts/patches.md) 的 `0008` 行）。`patch-save` 从原文重放（`synthesize --full --record`，3 条补丁、47 个补丁后文件）并记录补丁后摘要；`synthesize`、`workbench-build.ps1 -CheckManifest`（上游 1348 文件核对通过）与 `git apply --check` 对未打补丁的 388767a 快照复查通过，`build/src` 上 `tests/test_tgw_outbound.py`、`tests/test_tgw_model.py`、`tests/test_shell_env_isolation.py` 63 项通过、`go test ./internal/workbench ./internal/admin` 通过。侧车（TGW 模式下九项外联默认关闭，开关存 `<状态目录>/tgw_outbound.json`，缺失或损坏按全关；`/internal/ready` 返回构建版本、协议版本 1 与进程号；`/internal/tgw/settings` 按版本修改、开启须确认、自动更新由 TGW 管理；三个固定动作只接受白名单字段；直接调用被拦下的入口得到 403 `outbound_disabled`；普通对话文件工具只读；子进程环境去掉侧车令牌、内部令牌与专属 Key 及全部 `TGW_*`）：`tests/test_tgw_outbound.py` 19 项通过——`test_without_tgw_everything_is_allowed`、`test_with_tgw_every_outbound_feature_starts_off`、`test_a_missing_or_corrupt_file_fails_closed`、`test_enabling_needs_version_confirmation_and_touches_only_that_feature`、`test_only_the_enabled_feature_is_allowed`、`test_web_search_tool_is_refused_until_web_search_is_enabled`、`test_web_fetch_tool_is_refused_until_web_search_is_enabled`、`test_telemetry_needs_its_switch_and_sends_only_then`、`test_cloud_account_functions_refuse_when_off_and_pass_when_on`、`test_downloads_are_refused_until_enabled`、`test_connector_tools_are_not_offered_until_connectors_are_enabled`、`test_connector_outbound_entry_points_refuse_until_enabled`、`test_relay_hub_does_not_connect_until_connectors_are_enabled`、`test_remote_machines_are_refused_until_enabled`、`test_cloud_machines_proxy_refuses_until_enabled`、`test_child_process_environment_drops_sidecar_and_tgw_secrets`、`test_project_writes_are_off_by_default_in_tgw_mode`、`test_internal_ready_needs_the_launch_token_and_reports_version_protocol_pid`、`test_internal_settings_and_fixed_actions`；连同 `tests/test_shell_env_isolation.py` 7 项共 26 项通过（shell 与 runner-local 子进程都不带凭据，raw `LocalExecutor` 保持上游继承行为）。相关上游文件两批：9 个文件 182 项通过、5 项失败（`tests/test_toolchain.py` 4 项在未打补丁的上游同样失败，是 Windows 预先存在）与 12 个文件 262 项通过、6 项失败（`tests/test_remote_home.py` 2 项断言 POSIX `st_mode == 0o600`、`tests/test_llamacpp_setup.py` 4 项走 `signal.SIGKILL`，均为 Windows 预先存在，与本次改动无关）。TGW 侧：清单加 `sidecarVersion`（`scripts/workbench-build.ps1` 从合成副本 `coworker/__init__.py` 写入；缺字段按组件缺失），`internal/workbench/run.go` 的 `waitReady` 在 `/v1/capabilities` 之后带令牌核对 `/internal/ready` 的协议版本 1、构建版本与进程号（404、401 或不符以 `not_ready` 结束进程）；`internal/workbench/features.go` 实现设置转发与固定动作表（白名单正文、开关检查 `feature_disabled`），`internal/admin` 挂 `GET/PATCH /api/workbench/settings` 与 `POST /api/workbench/features/{feature}/{action}`（写操作套看板守卫，正文上限 64 KiB）。Go 用例：`go test ./internal/workbench ./internal/admin` 通过，新增 `TestOutboundSettingsReadAndUpdate`、`TestFeatureActionFixedRange`、`TestOutboundSettingsNotReady`、`TestLifecycleProtectedReadyHandshake`（`badversion`/`badprotocol`/`badpid`/`noready`/`ready-unauth`）、`TestWorkbenchSettingsAndFeaturesBehindGuard`，`TestComponentsCheck` 补缺 `sidecarVersion` 的用例。默认配置出站 0 次的整机抓包/日志审计在阶段四 T746 做（此处以逐入口拒绝用例与默认全关用例为证）。另修 `scripts/workbench-build.ps1` 中 `normalize-record.py` 在提交时丢失的 `\n` 转义（Python 语法错误，冻结侧车时会触发）。
- [ ] T712 [US1] 启用/停用接口与专属 Key：`internal/admin/workbench.go` 实现 `GET /api/workbench`、`POST /api/workbench/enable`（校验确认、主组与专属对外 Key 创建绑定、按授权组算出 `TGW_WORKBENCH_MODELS` 与 `TGW_WORKBENCH_MODEL` 注入侧车并拉起）、`disable`（停止新受理、在途安全暂停、回收侧车）、`retry`；错误码按 [workbench-api.md](contracts/workbench-api.md) §2。依赖 T703、T704、T705。完成判据：接口用例通过（含未确认、缺组件、组为空、重复启用幂等）。
- [ ] T713 [US1] 启用页与状态展示（`web/src/pages/Workbench.tsx` 等）：首次启用说明费用、数据发送、授权与后台运行；缺件、未授权、版本不符、不可用分别给出原因与修复入口；停用时说明网关、配置与网关调用历史仍可用。依赖 T712。完成判据：组件测试覆盖各状态与确认流程；不产生任何推理。
- [ ] T714 [US1] 网关按执行标识归属：`internal/gateway` 读取 `X-TGW-Workbench-Session`、`X-TGW-Workbench-Task` / `X-TGW-Workbench-Round` 并写入调用记录（沿用既有执行标识机制：普通对话记 `s-<会话号>`，计划运行记 `ow-<任务号>/<轮次>`）；模型选择只用 TGW 授权组与执行配置；看板 `web/src/pages/Calls.tsx` 加按工作台任务/轮次筛选（URL 参数、可清除），扩展面板给对应深链。依赖 T709、T712。完成判据：调用记录可按任务/轮次归属与筛选（筛选在 URL 中可复现）；禁用或撤权后工作台请求被拒且不直连厂商。
- [ ] T715 [US1] 中文键集、品牌扫描、许可、三协议独立调用与工作台对话故障演练。把上游 pytest、GUI Vitest/Playwright 子集纳入 `scripts/check.ps1`。依赖 T710、T711、T713、T714。完成判据：记录 SC-701、SC-703、SC-717 及 SC-702 对话部分。计划和子 agent 的归属待 T737 实测。
- [ ] T716 [US1] 随包与桌面：便携版 `resources/gateway/workbench/` 与独立目录 `workbench/` 布局（`desktop-starters/`、`cmd/tgw/`）；启动就绪 20 秒超时与重试；退出、停用、异常时回收侧车进程树；组件缺失/损坏时停用并保留数据。依赖 T702、T704、T711。完成判据：打包版首启、重复启动聚焦、端口冲突、退出重开、停用恢复各验一次。
- [ ] T717 [US1] 阶段一验证 Windows 离线启动、中文空格路径与回环假上游首次对话，执行 SC-701、SC-703、SC-717 和 SC-702 对话部分。依赖 T703、T709–T716。完成判据：完成 T715、T716 的适用证据，未接通能力明确关闭，不开放任务写入、未受控工具及旧调度。

## Phase 3 · 阶段二 替换任务工作台（US2；FR-706、FR-707、FR-708；SC-704 即时、CLI 和立即运行部分、SC-705）

目标：新任务只由工作台受理；对话、查询、停止与计划运行不依赖页面在线。独立验收：可控时钟、两个独立目录与脚本化假上游，核对到期、重启、暂停、取消前后的实际启动次数。

- [ ] T718 [US2] 补丁 `0001-durable-claim` 在侧车 `automation.db` 扩展 [数据模型](data-model.md) 的本地事务、幂等请求和版本。领取、计划占位、建任务与推进同事务，删除计划保留运行历史，任务号独立采用 `ow-` 前缀。依赖 T703、T708。完成判据：侧车 pytest 覆盖提交前后中断、重启、丢响应重发及旧号拒绝。无第二份任务记录。
- [ ] T719 [US2] 补丁 `0002-manual-run`：手动「立即运行」走同一受理并由服务端执行（浏览器只订阅会话）；`finalize_manual_run` 不再无条件成功。依赖 T718。完成判据：关页后立即运行继续、重复点击不产生两份、失败不记 ok。
- [ ] T720 [US2] 补丁 `0003-result-truth`：provider 异常（ERROR 事件）或取消后的运行不得记 `ok`；运行结果以 TGW 交付核对为准。依赖 T718。完成判据：假上游注入 429、鉴权失败、输出后断流，运行不显示成功且不重放。
- [ ] T721 [US2] 计划接口 `internal/admin/workbench.go` 校验并转发创建、编辑、暂停、恢复、立即运行与删除。按 FR-707 预览，拒绝无效时区、时间及表达式。计划写入打开的同时，在连接代理补上按会话的判定：受管运行的会话只订阅，不通过帧批准、重试、改模式或切模型（[接口契约](contracts/workbench-api.md) 第 1 节）。依赖 T712、T718、T705。完成判据：侧车唯一持久化，重复请求返回原结果，删除计划后历史可查。
- [ ] T722 [US2] 在侧车 `0001` 中区分执行位与计划占位，同计划至多一项未收尾任务，手动重叠返回现有任务，到期重叠记录跳过。依赖 T718。完成判据：全程不依赖 TGW 持久化占位，等待人工释放执行位但不重开计划。
- [ ] T723 [US2] 由侧车核对 v0.5 未完成动作，先核对再领取。已确认回执复用，未知结果待核对。TGW 仅重启已启用服务。依赖 T719、T722。完成判据：单独或同时重启两进程均无重复领取，不从网关历史补任务，工作台损坏不静默清空。
- [ ] T724 [US2] 看板导航与 `internal/cli/` 统一调用工作台接口，支持即时提交、计划、跟随与控制。关闭未接线的旧页面写入口，草稿与规范在 T733、T734 接入前明确不可用。依赖 T721、T722。完成判据：入口各自重发只产生同一份任务，CLI 不代批准，旧编号拒绝。
- [ ] T725 [US2] 阶段二验证 SC-704 的工作台、CLI、立即运行三入口及性能，SC-705 全部场景和代理拒绝。依赖 T718–T724。完成判据：各入口同请求 10 次只生成一项，P95 与状态延迟达标，阶段三再验批次与规范。审批、预算接通前仅在隔离环境用无写权限任务验证。

## Phase 4 · 阶段三 迁移差异化能力（US2、US3、US4；FR-709 至 FR-717；SC-706 至 SC-711）

目标：把 002 的调度规则、006 的权限/审批/预算/恢复、003/004 的项目/规范/草稿/验收/记忆/资料以扩展接入工作台。独立验收：临时项目、合成附件、可信检查预设与假上游。

- [ ] T726 [US2] 受理门完整规则（侧车补丁 `0001` 负责状态，`internal/workbench/` 提供纯计算）：高/中/低优先级、同级先到先执行、低档连续排队超 1 小时提中档、默认全局并发 3、项目与执行器上限、目录互斥、全局暂停；待前置与待人工不占执行位；普通高优先级不抢占；可查看原因、调优先级、暂停、继续、取消、安全重试。依赖 T722。完成判据：SC-706 矩阵（高中低各 10 项、两执行位、重复 5 轮；默认 3、改为 2；违规启动 0 次）。
- [ ] T727 [US2] 额度判定与两阶段让路（侧车补丁 `0001` 保留状态，TGW 仅读网关调用记录提供证据）：首次耗尽阻止低档排队与等待，重试仍耗尽才安全暂停低档运行；重排与重启保持阻塞关系；解除后恢复会话与等待时刻；默认间隔 30 分钟、累计上限 12 小时，让路不计入；普通可安全恢复失败最多自动重试一次，已输出中断、取消、拒绝、结果不明不走自动重试。依赖 T726。完成判据：SC-707 五轮让路与恢复（含重启、再次耗尽、13 小时让路、无压力对照）。
- [ ] T728 [US3] 补丁 `0004-approval-policy`：定时运行不再自动放行 `WRITE_TOOLS` 与名字白名单；关闭 auto-approve reviewer、attendance `auto` 与 `auto-answer`；审批/提问/目录申请由 TGW 接口核权并登记在侧车收件箱（带任务、轮次、写前版本、差异摘要）；子 agent 不绕行（explore 只读 plan 模式免审批；spawn_agent read_only 不写不执行 shell，inherit 继承父权限与审批流、进 TGW 收件箱，传超时则到期拒绝、绝不自动批准；异步子 agent 未收尾不算执行结束）。依赖 T708。完成判据：上游测试由失败转通过的新用例与补丁证据；默认逐步审批下写既有文件停顿等人工；子 agent 用例（explore 免审批、inherit 写文件进 TGW 收件箱、拒绝后文件不变）。
- [ ] T729 [US3] `internal/admin/workbench.go` 校验并转发 decisions，侧车事务校验轮次、主体、版本、摘要、过期和撤权，单次生效。`needsAction=1` 从侧车汇总待办，独立核对两个并行子 agent 的请求。依赖 T728、T718。完成判据：SC-708 含双窗口冲突、超时拒绝、重启、撤权与父任务取消，待办口径一致。
- [ ] T730 [US3] 补丁 `0006-budget-hooks` 在侧车内给模型、工具、检查分配动作号并预扣。父子共享预算，工作台请求预扣仅一次，网关仅执行原阈值。依赖 T709、T718。完成判据：扣减响应丢失重发、两个子 agent 争最后一份、旧尝试迟到、双扣不足均有用例。子任务未收尾不得交付。
- [ ] T731 [US3] 侧车 `0006` 持久化预算、按尝试累计活动时间和追加判重，执行 006 FR-518、FR-519。依赖 T730、T714。完成判据：SC-709 与 SC-711 预算分项，恰好用完可交付、超限停下、重复追加不重复记账，重启不清零。
- [ ] T732 [US3] 恢复与回执（侧车补丁 `0001`、`0006` 的动作记录）：关闭页面不取消；退出停止派发并回收；优先恢复同一会话，有可靠回执则复用，证明未执行才可再次执行；不确定时展示最后可信步骤、文件与原因，核对前禁止新副作用；不能安全续接时只允许取消或另建任务。依赖 T719、T720、T731。完成判据：在扣减、写入、回执前后与取消时分别中止的演练通过（SC-709）。
- [ ] T733 [US4] `internal/admin/`、`internal/workspace/` 对接独立的新项目空间，规范生成及修订由侧车受理。限定目录与必交物，确认前复核版本。依赖 T724、T726。完成判据：SC-710 规范生成、修订、确认、拆分，旧项目与历史任务零导入。
- [ ] T734 [US4] `POST /api/workbench/drafts/dispatch` 向侧车提交冻结草稿引用，批次、前置、任务与资料引用同事务保存。禁止写旧草稿、附件的任务外键。依赖 T733。完成判据：SC-710 含非法整批回滚、四项依赖、授权附件及旧表零改写。前置释放与验收联测在 T735 后完成。
- [ ] T735 [US4] 交付核对与验收（侧车补丁 `0003` 记录每轮验收版本，TGW 提供证据）：区分执行结束、交付核实与验收通过；模型报错、错误、未决动作、缺必交物或交付漂移不报成功；按 004 冻结自动/人工/双重验收与检查预设（先迁出 `internal/workertools/check.go` 的锁定和漂移复核，复用 `internal/acceptance` 的副本规则）；检查异常与失败分列、仅重检不重启模型；确认返工沿原编号开新轮、保留证据；归档记忆与规范回填先于终态；`POST /api/workbench/tasks/{taskId}/acceptance`（`rerun`/`confirm`/`reject`，版本与证据漂移 409，仅重检不启动模型）供工作台扩展面板与看板项目汇总共用。依赖 T720、T726、T733。完成判据：SC-711（三种验收、缺交付、引擎/模型报错、检查异常、版本漂移、退回、返工轮次）。
- [ ] T735a [US4] 补丁 `0009-gui-extensions`：任务详情 TGW 扩展面板（任务号、优先级、依赖、预算/限额、验收，链接回 TGW 项目页），面板内直接完成仅重检、确认、退回、返工、追加预算、改优先级（调用 `/api/workbench/tasks/{taskId}/acceptance`、`rework`、`budget/append`、`priority`）；计划表单 TGW 字段（优先级、预算、验收、项目）；收件箱加 TGW 待办分区（读 `needsAction=1`）且决定走 TGW 校验；设置区加「调度与预算设置」入口（读 TGW 设置接口/跳转，取值不重复写一份）；`/workbench/#/task/<taskId>` 深链路由；看板卡片与 `tgw task show` 打印 `/workbench/#/s/<sessionId>` 或 `#/task/<taskId>`。依赖 T710、T729、T735。完成判据：扩展面板读取 `GET /api/workbench/tasks/{taskId}` 并按状态显示，六类验收动作均不切页完成且与看板项目页结果一致；收件箱 TGW 待办分区与看板待办条目一致；深链在刷新、复制链接与重开后定位原对象；跨文档互跳（整页切换）在浏览器与 Electron 下通过。
- [ ] T736 [US4] 记忆与资料扩展：TGW 项目记忆（脱敏归档、摘要注入）与知识库（FTS5、混合检索、可选重排）接入工作台（FR-715）；上游偏好型记忆与技能保留为个人偏好，不承载项目结论；「项目资料」（TGW 知识库与只读附件）与「对话附件」（上游上传）名称与入口分开。依赖 T735。完成判据：合成标记核对记忆与检索无凭据原文；未验收成果不作为已验证结论注入。
- [ ] T737 [US2][US3][US4] 用真实进程、假上游与临时项目定向验证 SC-706 至 SC-711，补齐 SC-702 的任务、计划、子 agent 和 SC-704 的批次、规范入口。依赖 T726–T736、T735a。完成判据：各入口与父子请求归属、并发预算、批准与取消、交付均有证据。整轮检查留给 T747。

## Phase 5 · 阶段四 退役旧任务系统（US5、US6；FR-718 至 FR-721；SC-712 至 SC-716、SC-713）

目标：删除重复的前后端、旧调度逻辑与不再需要的 Rust 桥接；只沿用网关数据，旧任务不接入。升级与许可可核对。独立验收：仓库检索、删除后回归、网关保留与新工作台隔离、补丁重放。

- [ ] T738 [US6] 删除旧任务页与任务执行组件（`web/src/pages/Tasks.tsx`、`Agents.tsx`、`web/src/components/ExecutionDetail.tsx`、`ExecutionPending.tsx`、`ExecutionFiles.tsx`、`ExecutionPreviewSummary.tsx`、`ExecutionPolicyFields.tsx`、`TaskRunsTable.tsx`、`TaskDetail.tsx`、`TaskSubmitDrawer.tsx`、`ExecutionContext.tsx` 等及其测试与 e2e 用例）；看板路由清理。依赖 T737。完成判据：前端构建与 lint 通过；工作台入口替代导航。
- [ ] T739 [US6] 删除旧调度状态机与执行适配：`internal/scheduler/` 任务状态机、`internal/agent/`、`internal/workerproto/`、`internal/workertools/`、`internal/taskexec/` 中非验收部分（`internal/acceptance` 仍需要的进程执行保留并收窄）；对应测试删除或改写。依赖 T737。完成判据：`go build ./...` 与 Go 包测试通过；任务状态唯一主体为工作台（代码检索证实）。
- [ ] T740 [US6] 删除受管 Rust 引擎：`tools/openworker-bridge/`、`third_party/openworker/` 下 harness 快照与补丁 0001–0003、`dist/` 与相关构建脚本（`scripts/openworker-build.ps1` 等）、`specs/006-*` 对应的运行入口引用更新。依赖 T739。完成判据：仓库与新包中受管引擎文件计数为 0；相关脚本与测试清理。
- [ ] T741 [US6] `internal/store/` 与 `tests/integration/` 验证原位沿用 Token 网关数据。依赖 T703、T739。完成判据：按 SC-712 比对模型组、Key 权限、阈值窗口、历史调用和用量。旧任务零展示、零运行、零交接，停用工作台不影响网关，不生成任务副本。
- [ ] T742 [US6] `tgw task` 客户端清理与契约：保留提交、列表、详情、跟随、控制、验收及退出码；命令行不得代用户批准；无交互终端不自动批准。依赖 T724、T739。完成判据：CLI 契约测试通过；SC-712 的新任务入口唯一与退出码部分。
- [ ] T743 [US5] `web/src/App.tsx` 与 CLI 区分旧数字编号和新工作台深链。依赖 T741、T742。完成判据：旧地址仅提示退役，旧号查询退出 4，不能误操作新任务。v0.5 任务跨刷新、停用再启用、重启仍可查，SC-712、SC-714 有证据。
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
| 一 完整引入 | T709–T717 | SC-701、SC-702 对话部分、SC-703、SC-717 | 是（US1 最小可用切片） |
| 二 替换任务工作台 | T718–T725 | SC-704 即时、CLI 和立即运行部分、SC-705 | 是 |
| 三 迁移差异化能力 | T726–T737 | SC-706 至 SC-711，补齐 SC-702 与 SC-704 | 是 |
| 四 退役旧任务系统 | T738–T747 | SC-712 至 SC-716 | 是 |
| 收尾 | T748–T750 | — | 否 |

- 阶段二起依赖阶段一的启用、代理与模型接线；阶段三依赖阶段二的受理与领取；阶段四依赖阶段三全部接线完成。
- 可并行：T701 完成后 T702、T703、T704、T708 互不阻塞；T705、T706、T707 在 T704 之后可并行；阶段三的 T728（补丁）、T730（预算补丁）与 T733（项目接线）可分头推进。

## 实施策略

1. **MVP 先行**：先做基础与阶段一（T701–T717），得到「启用工作台 → 中文对话 → 模型经 TGW → 停用」的可用切片，验证上游冻结包与同源代理可行后再动调度补丁。
2. **补丁递增**：每条补丁（0001–0009）单独提交并附上游测试证据，保持可重放；阶段四前不再新增补丁面。
3. **每阶段收尾跑门槛**：只做与改动相关的定向测试；阶段末集中跑该阶段 SC 演练，阶段四完成后做一次整轮集中验证。
4. **开发交接**　规格评审不启动实现。开始 T701 前提醒使用者切换模型。若使用者已切换并明确要求编程智能体开始开发，直接从 T701 执行。

## FR 覆盖核对（T750）

逐条核对 FR-701 至 FR-723 与任务/验收的对应关系；证据位置见[验收矩阵](checklists/requirements.md)。

| FR | 承接任务 | 验收项 |
| --- | --- | --- |
| FR-701 | T707、T710、T713、T716、T717、T735a | SC-701、SC-703、SC-717 |
| FR-702 | T712、T713、T716 | SC-701、SC-713 |
| FR-703 | T705、T709、T713、T714、T728 | SC-701、SC-702 |
| FR-704 | T709、T712、T714、T715 | SC-701、SC-702、SC-703 |
| FR-705 | T715、T717 | SC-702、SC-703 |
| FR-706 | T718、T719、T721、T724、T725 | SC-704、SC-705 |
| FR-707 | T718、T721、T724 | SC-705 |
| FR-708 | T718、T722、T723、T725 | SC-705 |
| FR-709 | T726、T737 | SC-706 |
| FR-710 | T727、T737 | SC-707 |
| FR-711 | T728、T729、T737 | SC-708 |
| FR-712 | T729、T735a、T737 | SC-708 |
| FR-713 | T730、T731、T735a、T737 | SC-709、SC-711 |
| FR-714 | T732、T737 | SC-709 |
| FR-715 | T733、T736、T735a | SC-710、SC-711 |
| FR-716 | T734、T735、T737 | SC-710 |
| FR-717 | T720、T735、T735a | SC-711 |
| FR-718 | T724、T739、T742、T743 | SC-712、SC-714 |
| FR-719 | T703、T741、T743 | SC-712、SC-714 |
| FR-720 | T716、T744 | SC-713 |
| FR-721 | T738、T739、T740、T747 | SC-714 |
| FR-722 | T702、T708、T745 | SC-715 |
| FR-723 | T711、T746 | SC-716 |

结论：23 条 FR 均有任务承接与对应验收项，无遗漏。
