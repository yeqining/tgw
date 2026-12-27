# v0.4 实施清单 · OpenWorker 执行引擎

[开发与验证步骤](quickstart.md) · [规格](spec.md) · [方案](plan.md) · [数据模型](data-model.md) · [契约](contracts/execution.md) · [验收矩阵](checklists/requirements.md)

> v0.5 阶段四（008 T740）退役说明：受管 OpenWorker Rust 引擎（`tools/openworker-bridge/`、`third_party/openworker/` 下的 harness 快照与补丁 0001–0003、`scripts/openworker-build.ps1`、`scripts/openworker-licenses.ps1` 与 `scripts/package.ps1` 的旧引擎步骤）已删除。下文涉及这些路径的运行入口与证据仅作 v0.4 历史记录，现行构建与发行入口见 `specs/008-openworker-workbench/` 与 `scripts/workbench-build.ps1`。

## 如何接手

1. 执行 [quickstart.md](quickstart.md) 的环境检查，再从下方按依赖选择第一项尚未完成的工作。默认完成整个 006 含 P2，用户仅要求首个可用版本时可略过 T511。单条草稿只做指定编号。T504a 可独立做。先看工作区已有改动，沿用已完成部分。
2. 每个未勾选行都能被 TGW 单独提取。正文里的「依赖」是实施顺序，现有拆分器不自动写入依赖。通过草稿批量调度时将下列直接前置映射到同批 `dependsOn`，已完成且有证据的前置不用再派。未建立依赖时按顺序分批，不能靠排序保证先后。
3. 每项先写或确认能暴露问题的失败场景，再完成实现与验证。满足该行和本阶段的相关断言、保存证据再勾选。锁版规范只读时在任务交付记录中报告编号和证据，由有写权限的维护流程回填。缺条件只阻塞相关项，记录原因并继续无依赖工作。禁止以未运行、跳过、模拟成功或历史报告替代实测。

## Phase 1 · 可复现的引擎验证

2026-12-18 的[原始记录](research/2026-12-18-engine-probe.md)保留。T501 当时只有工作日志，T503 只做到事后关联与自行退出，按本次加强的条件重新打开。T502 的 TGW 请求前预扣移入 T505b，Phase 1 仅验证 SDK 原生上限及辅助请求，避免依赖后续实现。使用[探针复现说明](research/probe/README.md)和独立构建区，不能直接运行调研目录内的程序。

- [x] T501 无前置。按方案第 2 节固定源码、锁和双 release 构建，跑无工具回环，留存 ping-42、正常关闭、退出码和摘要。
- [x] T502 依赖 T501。经真实 TGW 和假上游验证读两份、生成及回读，核对五次调用、补丁前后故障重发和 SDK 原生预算。
- [x] T503 依赖 T502。按契约第 4 节验证事件与回调乱序关联、待批重启换 runId、拒绝、取消、选项回答和脱敏，缺映射执行 0 次。

通过条件是从干净构建区留存至少一次真实引擎经 TGW 完成文件交付、一次覆盖中断后续接和一次关联异常拒绝的证据。旧记录的 5 次请求、500/100 用量及续接 3+2 次为对照值，不能硬编码进桥接。若 SDK 无法在执行前关联，先做最小补丁重验。未通过禁止接入真实写工具。

## Phase 2 · US1 / US2，接入正式任务链路

- [x] T504a 无前置。按 002 FR-142 修复 scheduler 与 store 启动即清阻塞的偏差，验证运行中持续让路、多级释放与重启，复跑 SC-111。
- [x] T504 依赖 T503。按数据模型迁移 009（`agent_profiles.kind` 与草稿的执行策略列；`worker_*` 表留给 T505 起的迁移），接入受管 kind、单主组、扫描与风险确认，验证旧库升级、中断回退、重复启动及自检失败禁用。
- [x] T505a 依赖 T504。按方案第 2 节导入固定快照、清单、补丁和自有桥接工程，双 release 加 strip，锁定构建、自检、许可与哈希可复核。
- [x] T505 依赖 T505a、T504a。按契约第 1 至 3 节实现双向管道与进程树，覆盖串号、丢帧、截断、重复终帧、长 stderr 和阻塞取消。
- [x] T505b 依赖 T505。按数据模型第 3 节实现请求前预扣、断点计时与用量对账。含辅助请求、并发抢最后一份、断线重放及 SC-511。
- [x] T506 依赖 T505b。冻结策略和基线，接入列表、搜索、读、写与回执。验证根替换、链接、磁盘满、中文路径、并发冲突和代次失效。
- [x] T506a 依赖 T506。按 004 检查边界实现预授权调试和失败消解，覆盖程序替换、撤销、变更范围、检查双扣、修复后复测及独立取证。
- [x] T507 依赖 T506a。落地审批、拒绝、回答、预算追加、收紧权限与核对。并发决定只生效一次，过期待办与普通继续无法绕过，等待不占位。

T504a 先修改 [TestBlockingSetMembership](../../internal/scheduler/yield_test.go) 的旧断言，使带标记的 running 纳入阻塞集合，再验证不带标记的普通 running、让路中的任务、手动暂停和已停用 agent 不阻塞。新增故障演练在高优先级重试后刻意延迟完成，此间触发至少一次重新调度，低优先级启动增量必须为 0。

T504 在组件尚未交付时允许用测试清单验证缺件和迁移，真实启用须在 T505a 自检通过后复验。T505 至 T507 逐步接通能力，未完成的授权或检查路径一律关闭。先跑协议、策略和存储用例，再用正式进程重放 Phase 1，覆盖 SC-502、SC-503、SC-508 的受管路径和 SC-511。脱敏、审批关联及预算不能留到发布阶段才验证。

## Phase 3 · US3 / US4，恢复与验收

- [x] T508 依赖 T507。按契约第 4 节强杀五处并重启，复核每次写入、计费和收尾。覆盖端口变化、混合队列、让路、停用、超时与孤儿进程。
- [x] T509 依赖 T508。接通规范三文件、修订、锁版、草稿和 004 验收，验证首次新建后返工、重交、仅重跑、记忆、依赖及兼容提交。
- [x] T510 依赖 T509。按 [T510 实施契约](contracts/t510.md)接通受管启用与策略预览、跨页待办、跨轮事件、交付与验收、会话清除及 CLI。按第 7 节验证两种屏宽、键盘、深链、双窗口、断线与清理、旧 agent 回归，回填实测证据。

T510 完成记录已在 `0f9148e` 回填。后续沿用 [T510 接口](contracts/t510.md)和[验证步骤](quickstart.md)，执行待办和验收决定分别使用各自的版本。开发验证通过不自动勾选发布矩阵。

在 T508 加入五处可控断点并验证收尾计数，T509 接上真实验收后重跑全部断点。通过条件是 SC-504 至 SC-509 及 SC-511 的开发环境断言完整通过，缺少发布环境证据仍不勾选发布矩阵。

## Phase 4 · US5 与发行验证

- [x] T511 依赖 T510。按 [T511 资料契约](contracts/t511.md)接入项目任务与草稿的逐项只读附件、项目和全局检索。实现预览冻结、授权收紧、工具注册、预扣、跨轮来源、降级和清理保护。按第 5 节定向验证同名隔离、外发范围、失效、重启和 P1 兼容，回填开发证据。
- [ ] T512 依赖 T510，完整范围另依赖 T511。按 [T512 发行契约](contracts/t512.md)核对版本、执行环境、物料与许可，构建本地 Windows amd64 发行包。集中完成全套回归、干净机交付、迁移、停用与旧版恢复，按[取证表](checklists/release.md)逐项记录 SC-501 至 SC-511 的结果和适用范围。

**交接顺序**　默认按完整范围先做 T511，再验 T512。批量派发时明确设置 T512 依赖 T511。可先独立准备旧版样本、干净机和打包工装，不提前签核候选。

| 步骤 | 开工依据和交付边界 |
| --- | --- |
| T511 受理与存储 | 先按[方案第 8 节](plan.md)交接四种工具组合与旧客户端样例。按[数据模型第 5 节](data-model.md)补迁移、摘要、归属互斥、跨轮和撤权测试 |
| T511 工具与看板 | 复用 003 检索和 T510 交互。完成真实宿主的授权回传、来源展示、缓存保护。各模块先定向自检，新演练首次运行不能留到 T512 |
| T512 构建和回归 | 核对[复用与缺口](../001-token-gateway/research/2026-12-25-openworker-context-release.md)。按[验证顺序](quickstart.md)收尾集中运行，保留实际执行、跳过与失败复跑明细 |
| T512 发行判定 | 对照[产品判据](spec.md)填[发布矩阵](checklists/requirements.md)。完整范围全部通过才可勾选。若有阻塞，记录缺口、最后可信检查点与恢复命令 |

首版必须通过 SC-501 至 SC-509，含 SC-505 的独立分项 SC-511。只交 P1 时明确关闭 P2 入口并保留 SC-510 未通过。之后增加 P2 需要重跑 T512。打包验证不包含对外发布。

## 完成记录

### T512 · v0.4 本地发行候选（2026-12-25，本地项完成；干净机阻塞，未完成）

按 [T512 发行契约](contracts/t512.md)对完整 v0.4（P1 + P2）准备并验证本地 Windows amd64 候选包。按使用者 2026-12-25 的决定：本机没有干净 Windows amd64 设备，只做本地项；干净机 US1 与 SC-501 至 SC-511 的发布签核阻塞，**T512 保持未勾选，不签核、不签名、不打标签、不推送、不对外发布**。逐项记录与阻塞见[发行候选取证表](checklists/release.md)。

**提交（从旧到新）**：`9acc11b` 版本 0.4.0、受管子进程环境白名单与正式特性许可脚本；`7a5e9ef` 包内使用说明与入口文档；`8705d05` 可重复打包脚本 `scripts/package.ps1`；`06db453` 假宿主配置改读同目录文件（适配白名单后的测试接线）；`57292c3` 受管任务启动前重新核对发行包，拦截登记后被替换或改坏的文件；`95e2c95` CLI 演练版本断言改为 0.4.0；`5f55507` quickstart 补实际打包与集中回归命令；`4cb3c63` 修正软件物料清单中包外校验文件名；本记录随文档回填提交。`57292c3..4cb3c63` 只改 `scripts/package.ps1`、`quickstart.md` 和 `tests/drill/v2_cli_test.go`，Go、看板与 Rust 产品源码未变。

**候选身份**：归档 `tgw-0.4.0-windows-amd64.zip`，42,135,571 字节，SHA-256 `0a2f875107d3ac6296dd49816b87c9adcca5571f646877f86df1cc81c0b94efc`；来源提交 `4cb3c63f8b1bfebb453968adc04026fb06fcb87e2a870bea333bf8e9511e703d`，打包时工作树干净；只读原件 `.local/candidate/`。`tgw.exe` 31,408,640 字节 `352bc744aedf6595242824418eae47d94087f3f7b384d771f80e9652cb88da9f`；`tgw-openworker.exe` 33,411,584 字节 `455efee46c17810b9b3c9bde0bd2d2a911b9545c920024b553dbd9653c5f2af8`；`openworker-harness.exe` 37,392,896 字节 `5a104f3854026049f2147bc32be900407e05e2d05f5724622996251b0fd36bb5`；`openworker-manifest.json` 455 字节 `ccf8f1c9fd7757aa34c78be7eea72edb75143ad53b1e68cdf40aec4dfada324c`（protocol 1、引擎 `0.1.0-beta.7`、桥接 `0.4.0`、上游 `5cc16c23c8dd9f196f26d341b825fac956fc9e7a`、能力 `application_callbacks,application_tools,context_tools`）；`使用说明.md` 10,156 字节 `fa65cd5d6c5a5df3c8aa1eb6602570a1161f6491c49b9c65d0f3290848aa9ba5`；`软件物料清单.md` 7,655 字节 `7b29094c2a863b2a179384dff9f02e46bf78dfadc5e7e17550211a754b686225`；`licenses/` 608 文件树摘要 `86b71635fc790edf3e8c70406b0e1a4e1022158719189c22ad8e50df8e45f76e`。ZIP 616 个条目，无重复/穿越，解压复核与 615 处相对链接通过。前候选 `9b1e47…`（42,135,572 字节，来源 `5f55507`）因软件物料清单首段把包外校验文件名写成 `<名称>.sha256` 撤回；`4cb3c63` 修复后重打为新候选，引擎两个文件、清单、许可与说明摘要不变，`tgw.exe` 摘要因 Go 嵌入 VCS 修订变为 `352bc744…`，新候选上重跑了打包/可重复性、失败/替换、测量、升级/停用/回退、全量 e2e 与最终集中检查，不跨候选拼接。

**环境**：2026-12-25 本机 Windows Server 2022 Standard build 20348 amd64，8 逻辑 CPU，32 GiB 内存（34,359,181,312 字节）；Go 1.26.11 windows/amd64；Node v24.18.0 / npm 11.16.0；Rust `1.96.0-x86_64-pc-windows-gnu`；PowerShell 7.6.3；Python 3.12.10 / SQLite 3.49.1；Playwright 1.65.2 加系统 Edge（`TGW_E2E_CHANNEL=msedge`）。这是带开发工具的开发机，不是干净机。锁文件摘要与逐项证据见 `release.md`。

**正式构建、许可与宿主测试**：正式构建 `scripts/openworker-build.ps1` 核对上游快照 1123 个文件（不符 0、多余 0）与三个补丁后，复用相同输入缓存构建两个 release/strip 文件；门禁确认 `openworker-runtime` 已启用 `tgw-single-attempt`、`tgw-request-gate`（目标 `x86_64-pc-windows-gnu`，拒绝 `TGW_OPENWORKER_LOWMEM=1`），日志 `.local/ow-formal-build.log`。许可脚本按两个正式特性核对 runner 315 / 宿主 305 / 去重 423 个 Rust 包，423 份许可全文、缺失 0；Go 65、npm 116 及上游声明入包（`.local/package-5.log`）。宿主正式特性测试在从发行 target 复制出的独立测试 target 上运行（未改动发行 target）：`cargo test --manifest-path tools/openworker-bridge/Cargo.toml --locked --release --offline --features 'tgw-single-attempt,tgw-request-gate' -j 1 --target-dir <独立测试 target>`，80 passed / 0 failed / 0 ignored（0.64 秒，日志 `.local/host-formal-test.log`）。打包脚本解压复核 `tgw.exe --version`（0.4.0）、宿主 `--version`/`--self-test` 通过；`-SkipBuild -TgwExe <解压>/tgw.exe -OutDir <临时目录>` 复跑 ZIP 与当前候选逐字节相同（`.local/package-repro.log`）。

**集中回归**：`scripts/check.ps1 -WithDrill` 在来源提交 `4cb3c63` 运行，退出 0，总耗时 929.2 秒（`.local/check-t512-final.log`）。gofmt（0.8 秒）、go vet（4.6 秒）、Go 各包测试（187.3 秒；`internal/admin` 7.942 秒、`internal/agent` 10.893 秒、`internal/workertools` 3.429 秒、`internal/scheduler` 141.573 秒、`tests/integration` 155.071 秒，其中 `internal/probe`、`tools/fakemanagedhost`、`web` 无测试文件）、看板 lint（9.1 秒）、Prettier 与组件测试（31 files / 203 tests passed，97.8 秒）全部通过。演练 62 项实际运行：8 项计时敏感独占串行 275 秒退出 0（`TestSC009Latency`、`TestS2QuotaResetsWithoutTraffic`、`TestS3Recovery`、`TestS5RateLimitAndQuota`、`TestS7AllDown`、`TestSC005WindowReset`、`TestV2DrillCLISubmitLatency`、`TestV2DrillCodex`），其余 54 项 4 路并行退出 0（319/319/311/328 秒），共 59 PASS、3 SKIP、0 FAIL（演练 622.4 秒，逐进程日志 `.local/t512-evidence/logs/`）。3 项跳过是 `TestV2DrillRealScan`、`TestV2DrillRealClaudeCode`、`TestV2DrillRealCodex`，都因未设 `TGW_T163_*` 真实环境变量按设计跳过；真实宿主 T511 三个演练、T510 演练、`TestV4DrillManagedRealPackage` 均实际通过。首轮在 `57292c3` 因 `TestV2DrillCLI` 断言 `tgw 0.3.0` 失败（`.local/check-t512-candidate2.log`，975.9 秒，其余通过），`95e2c95` 改为 0.4.0 后定向复跑通过（`.local/drill-v2-cli-retest.log`，3.10 秒），最终提交整轮重跑通过。

**浏览器与 CLI**：从当前候选 ZIP 解压到新目录（`tgw.exe` 摘要 `352bc744…`），`TGW_E2E_CHANNEL=msedge TGW_BIN=<解压目录>/tgw.exe npm --prefix web run test:e2e` 退出 0，9 passed（2.7 分钟，日志 `.local/e2e-candidate-final.log`），包含 `managed.spec.ts`（T510，48.2 秒）、`t511-context.spec.ts`（T511，16.8 秒）、`projects.spec.ts`、`tasks.spec.ts`、`views.spec.ts` 与 `dashboard.spec.ts` 4 项；390/1440 像素下待办在线可见 882/252 ms、步骤 251/564 ms、断线恢复 219/228 ms，均 <5 秒；双窗口决定 `[202,409]` 只生效一次（本次 `approve_once`，文件存在）；CLI 提交、深链、非交互跟随通过；合成标记在 HTTP/SSE/页面/CLI/日志/截图/证据命中 0（扫描 5 个证据文件）；T510/T511 截图与证据保存在 `web/test-results/` 对应目录。

**缺件、替换与恢复**：`python -B .local/t512_failure.py` 退出 0，14 项通过（报告 `.local/t512-evidence/failure-report.json`，日志 `.local/t512-failure.log`）：缺宿主/缺 runner/缺清单分别使扫描 `managed=null` 或登记 422 `managed_self_test_failed` 并给出缺件与修复说明；清单损坏、替换宿主/runner、版本不符、能力不符、协议不符均自检失败并给出原因；PATH/子目录放替代品不回退；恢复原件后自检 `ok`；登记后启动前替换 runner 或宿主被启动前校验拦截，任务 failed 且 `worker_runs` 有 PID 0 条、aborted 2 条，恢复后新任务 done。以上是本地开发机验证；干净机 US1、干净机全流向合成标记与故障矩阵未运行。

**升级、停用与回退**：`python -B .local/t512_upgrade.py` 退出 0，17/17 项通过（报告 `.local/t512-evidence/upgrade-report.json`，日志 `.local/t512-upgrade.log`）。旧版基线用仓库根 v0.3 `tgw.exe`（`0.3.0`，SHA-256 `e3da43a4a2071fdec91c033b1325cd76437f445da788e3f80b88a9f90ad4c931`），分别覆盖默认 `.tgw`/`.tmp` 布局与 `--data-dir` 兼容入口；停机备份 12 文件，数据库 `integrity_check=ok`、外键检查 0，表/序列/列摘要记录。升级新增 `010_openworker_kind` 至 `019_worker_context` 迁移，旧列/数据逐项比对无差异，重启两次无重复迁移与额外授权，旧 Claude Code/Codex 绑定任务完成、网关 200。T510 018 样本升级只新增 `019_worker_context`，待办/绑定（上下文策略与预算）/会话一致；用阻塞表制造 019 失败时退出 1、未留下 019 结构，移除阻塞后恢复。回退在空目录恢复旧程序与升级前备份，引导/临时路径重写正确，旧程序只打开恢复副本并重新通过基线/旧绑定；恢复点后新增记录只留在升级副本，工作文件保持原样。停用 OpenWorker 后新受管任务 422、旧待办等待保持，网关 200，旧 Claude Code/Codex 提交/输出/跟随/验收通过；重新启用后批准原待办完成，新建待办可经人工入口取消。备份与运行库不在证据或仓库内。

**测量**（本机回环假上游、独立数据根、新解压目录；报告 `.local/t512-evidence/measure-report.json`，日志 `.local/t512-measure.log`）：首次启动到 `GET /api/session` 首次 200 `[657,547,547]` ms，中位数 547 ms，就绪后 RSS 28,090,368 / 28,221,440 / 29,011,968 字节（约 26.8–27.7 MiB）；同一任务批准续接到 done `[1515,1532,1500]` ms，中位数 1515 ms；两任务并发在途时进程树 RSS 102,363,136 字节（约 97.6 MiB），提交到两者在途 2078 ms，释放到两者完成 250 ms，总 2375 ms，终态均 done。

**规格与静态核对**：`python -B specs/006-openworker-execution/checklists/verify.py` 退出 0（任务未完成仅 T512）；探针自测 `python -B -m unittest discover -s specs/006-openworker-execution/research/probe -p 'test_*.py'` 7 项通过；`git diff --check` 通过；日志 `.local/verify-t512.log`、`.local/probe-t512.log`。

**阻塞与后续**：没有干净 Windows amd64 机器或全新虚拟机快照，因此原包在目标机的首次启用与 US1、SC-501 的独立解析、按原始 SC 全文的发布签核、干净机故障/合成标记矩阵均未运行；真实付费上游 `v2_real_test.go` 按设计未启用（跳过 3 项）。T512 未勾选，未签名、未打标签、未推送、未发布。最后可信检查点为提交 `4cb3c63f8b1bfebb453968adc04026fb06fcb87e2a870bea333bf8e9511e703d` 与候选归档 `0a2f8751…`；在有干净 Windows amd64 设备后按 [quickstart](quickstart.md) 第 4、5 节与 [T512 契约](contracts/t512.md)补跑并逐行更新 `release.md`、`spec.md`、`checklists/requirements.md`，全部适用项通过后再勾选 T512；对外发布另行授权。

### T511 · 受管任务的文本附件与知识库（2026-12-25，完成）

对应 FR-503、FR-513 至 FR-516、FR-518、FR-519 及 SC-510 的开发验证；完整候选包的 SC-510 与发布矩阵留到 T512 独立核对（发布勾选不变）。本轮提交（从旧到新）：`bd89846` 迁移 019 与资料模型、`05e9536` 资料工具参数与附件安全读取、`eb81a60` 存储细节与用例、`13b6505` 调度器资料工具接入、`3583929` 看板后端与检索实现、`1e45ad7` 宿主四种固定组合与 context_tools 能力、`2421e23` 看板前端与组件用例、`043d1f1` 修复宿主协议循环 start.tools 校验并重建宿主 + 三个真实宿主演练、`b96ffcb` 浏览器 e2e、`4f52acf` 旧 agent 与受管混批草稿用例；本记录随文档回填提交。

环境：2026-12-25，Windows Server 2022 Standard build 20348 amd64，Go 1.26.11 windows/amd64，Node v24.18.0、npm 11.16.0，Playwright 1.65.2 加系统 Edge（`TGW_E2E_CHANNEL=msedge`）。宿主按 `scripts/openworker-build.ps1 -Background -SkipCheck` 重建（1345 秒）：上游提交 `5cc16c23c8dd9f196f26d341b825fac956fc9e7a`，补丁 `0001-tgw-single-attempt`、`0002-tgw-request-gate`、`0003-tgw-tool-start-id`，正式特性两项；`tgw-openworker.exe` 33,411,584 字节 SHA-256 `455efee46c17810b9b3c9bde0bd2d2a911b9545c920024b553dbd9653c5f2af8`；runner 未变，`openworker-harness.exe` `5a104f3854026049f2147bc32be900407e05e2d05f5724622996251b0fd36bb5`；`openworker-manifest.json` capabilities 为 `application_callbacks`、`application_tools`、`context_tools`，`--version` 与 `--self-test` 输出一致且自检 `ok`。独立候选 `D:\tmp\tgw-t511-e2e\tgw.exe`（31,403,008 字节，未改版本号，仍是 0.3.0，T512 统一切到 0.4.0）与上述三个发行文件同目录，未覆盖根目录 `tgw.exe`、未动 8787。

- 集中检查首轮 `scripts/check.ps1 -WithDrill`（日志 `.local/check-t511-final.log`，604.2 秒）：gofmt、go vet 通过；Go 各包通过，例外是 `internal/ragvec` 的 `TestVectorFileConcurrentSearchDuringWrite` 在临时目录清理时因 Windows 文件占用失败一次（与本次改动无关）；`go test ./internal/ragvec -run '^TestVectorFileConcurrentSearchDuringWrite$' -count=5 -v` 串行 5/5 通过（1.423 秒），`go test ./internal/ragvec -count=1` 通过（1.47 秒）；看板 lint 与 Prettier 通过，30 个文件 203 项通过（116.4 秒）；因前面有失败，该轮跳过了演练。
- 重跑 `scripts/check.ps1 -DrillOnly`（日志 `.local/check-t511-drill-only.log`，627.1 秒）：62 项演练全部通过，计时敏感 8 项独占串行 274 秒，4 路并行退出码 0（324、304、302、324 秒），无失败；其中新增三个 T511 演练单独运行为 `TestV4DrillManagedT511ContextDelivery` 8.30 秒、`TestV4DrillManagedT511SemanticSearch` 10.51 秒、`TestV4DrillManagedT511RestrictDuringRun` 10.25 秒。
- 看板组件：`web/src/components/__tests__/context.test.tsx` 5 项通过（普通任务选择/预览/提交与上传与授权分开、P1 隐藏、旧草稿待核对与显式保存、详情回执/复核/收紧请求、草稿调度预览）；相关既有 `taskSubmitManaged`、`taskSubmitDrawer`、`execution`、`systemConfig`、`projectManagedDispatch` 共 33 项通过。
- 全量浏览器 e2e：`cd web && TGW_E2E_CHANNEL=msedge TGW_BIN='D:/tmp/tgw-t511-e2e/tgw.exe' npx playwright test` 9 passed（2.8 分钟，日志 `/d/tmp/gw-go-temp/e2e-t511-full.log`），新增 `t511-context.spec.ts` 18.8 秒：真实主机 + 脚本假上游 + 完整发行包，看板选择附件与知识库、预览摘要、提交、按轮回执、390/1440 键盘 Tab/方向键切换资料页签、无横向溢出、点击来源按当前权限复核、刷新后回执仍在，页面/截图/上游请求里未选附件与乙项目标记 0 次、合成凭据 0 次。
- 静态核对：`python -B specs/006-openworker-execution/checklists/verify.py` 退出 0；探针自测 7 项通过；`git diff --check` 退出 0。

**服务端、迁移与摘要**　迁移 `019_worker_context.sql` 建 `task_drafts.attachment_ids`、`worker_bindings.context_policy/context_digest`、`worker_context_attachments` 与 `worker_actions.context_receipt`。`TestMigration019WorkerContext` 核对 003/018/空库升级两次、旧策略摘要不变、重开不重跑；`TestWorkerContextPolicyRestrictAndRevoke`、`TestWorkerContextClaimConflictAndRollback`、`TestWorkerContextProtectionDeleteAndNoReuse`、`TestWorkerReworkInheritsOnlyValidContext` 覆盖摘要/收紧闭环、同 ID 争用与回滚、保护与删除后不复用、返工只继承仍有效授权。`TestTaskPreviewContextServicesAndDigestFlow` 覆盖预览只给脱敏 `{origin,model}` 与提示、缺摘要 422 `policy_digest_required`、预览后服务配置变化 409 `policy_digest_mismatch`、失败提交不落任务、回送摘要后任务/附件归属/绑定/逐项授权一起落库；`TestDraftAttachmentSelectionAndLegacyDraft` 覆盖显式选择、省略保留、`[]` 清空、`null` 回到未选择、非法与跨项目 422、旧草稿有绑定附件却未显式选择拒绝、同一附件分给两任务整批 409 且任务 0 授权 0；`TestMixedOldAndManagedDraftAttachments` 覆盖旧 agent 与受管草稿混批（旧 agent 仍按原绑定与路径注入，受管只授权显式选择、提示词不含路径、旧任务无受管绑定）；`TestAttachmentAvailabilityProtectionAndCacheClean` 覆盖附件列表可用性与原因、被占用附件 `DELETE` 409 `attachment_in_use`、缓存清理保留受保护文件并报告 `skippedAttachments`。

**工具与调度**　`internal/workertools/context_test.go`：`TestParseContextArgsStrict`、`TestReadContextAttachmentSlicesAndErrors`、`TestReadContextAttachmentVersionIdentityAndSensitive`、`TestReadContextAttachmentShrinksEscapedContent`、`TestPackContextSearchCapsAndKeepsSources`、`TestReadContextAttachmentRejectsReplacementTraversalAndLinks` 覆盖封闭参数、重复键、分段边界与转义、跨段敏感检查、版本/身份/替换/穿越/链接拒绝。`internal/scheduler/context_test.go`：`TestManagedContextToolSetsFollowAuthorization`（四种固定工具组合随授权变化）、`TestManagedContextAttachmentReadAndDeny`、`TestManagedContextSearchRecordsSourcesAndSemanticFailure`、`TestManagedContextSearchFailureResolvedByLaterSuccess`、`TestManagedContextReplayDoesNotRefetchOrRecharge`、`TestManagedContextReplaySourceChangedStopsForReconcile`、`TestManagedContextRestrictDuringSearchRevokesResult`、`TestManagedContextLaunchWithoutCapabilityStops`、`TestManagedContextSubmitRequiresDigestAndRejectsForeign`、`TestManagedContextToolBudgetDeniedSendsNothing` 覆盖预扣 `(0,1,0)`、重放不重扣、来源变化停核对、收紧撤销在途结果、缺 `context_tools` 停止、提交摘要与跨项目/未知编号 422、预算拒绝不外发。`internal/admin/context_search_test.go`：`TestContextSearchUnconfiguredAndShortQuery`、`TestContextSearchHybridRerankAndDegrade`、`TestContextSearchNoHitsKeepsEmpty`、`TestContextSearchFailuresAndSensitive` 覆盖无向量、关键词+混合+重排、重排失败降级、服务切换、无命中保模式、失败与敏感查询，核对假嵌入/重排服务实际收到的查询与候选只含授权范围。

**真实宿主**　三个演练使用真实宿主与回环假上游（标记式步骤门控）。`TestV4DrillManagedT511ContextDelivery`：系统指令与用户输入不含资料正文，模型先收到所选附件片段与甲、全局各 1 份检索结果才写出报告；独立读报告引用三处来源，未选附件与乙项目标记 0 次；详情快照 `context`（附件 1 项、知识库开启）与 2 条 `contextReceipts`（附件 confirmed `available`、检索 `keyword` + `degraded:true` + `reason:unconfigured`）逐项相符，所选附件归到任务、未选保持未分配。`TestV4DrillManagedT511SemanticSearch`：假嵌入/重排服务实际收到的输入只含授权查询与甲/全局候选，乙与未选附件标记 0 次；三种情形分别为 `hybrid+rerank`、重排失败降级 `hybrid` + `rerank_failed`、运行中服务配置变化降级 `keyword` + `config_changed`，6 次请求无门控违规、系统指令无标记。`TestV4DrillManagedT511RestrictDuringRun`：在途清理缓存跳过 1 个受保护附件；收紧到无附件并显式 `allowKnowledge:false` 后旧进程停止进入待核对，来源全部 `revoked`，清理不再跳过（0）；重启 TGW 后版本/事件/回执不变，`keep` 返回 422，`replan` 202 后新一代工具集只剩六个 project 别名且无旧资料标记。

**看板与兼容**　组件与 e2e 核对 390/1440 下键盘操作、刷新不丢回执、来源点击按当前权限复核并解释失效原因（不回显正文）、硬拒绝与未消解失败分开显示、收紧弹窗提醒无法撤回先前外发并回送 `attachmentIds` 与显式 `allowKnowledge:false`、缓存清理提示保留的受保护附件；上传与授权分开、P1 不提供资料选择、旧草稿有绑定附件时显示待核对并保存显式选择。`TestP1ManagedAttachmentsAndKnowledgeRejected` 与全量 e2e（含 `managed.spec.ts` 与旧 agent 的 `tasks.spec.ts`/`projects.spec.ts`）确认 P1 拒绝与旧 agent 附件流程不变。

剩余限制：真实付费模型/上游用例（`v2_real_test.go`）按设计跳过，不作通过依据；本记录只覆盖 T511 开发断言，SC-510 的完整候选包、干净机与发布矩阵证据留到 T512 独立核对。

### v0.4 可选桌面入口（2026-12-25，开发验证）

按[桌面契约](contracts/desktop.md)接入 [Electron 和 Tauri](../../desktop-starters/README.md)。两者均使用随包网关和现有看板，独立于引擎任务的勾选与发行验收。Windows x64 的 Electron 包自 2026-12-26 起随包 OpenWorker 引擎，见本节末尾。

- `cmd/tgw/desktop_test.go` 中的 `TestDesktopSettings`、`TestDesktopParentDisconnect` 覆盖工作区、端口与管道关闭。`go test ./cmd/tgw ./web -count=1` 通过。Go 网关另经 Linux、macOS 的 amd64 交叉编译。
- `web/src/components/__tests__/desktop.test.tsx` 和 `web/src/pages/__tests__/settings.test.tsx` 共 15 项通过。普通浏览器定向复跑 `web/e2e/views.spec.ts` 中的“看板各入口在桌面与窄屏均可访问，窄屏可从顶栏切换页面”通过。
- `desktop-starters/tests/gateway.test.mjs` 两项通过。Windows x64 上 `desktop-starters/tests/smoke.mjs` 实测 Electron 的端口冲突、真实看板与 SSE、快捷键和历史、导航隔离、最小化与再次聚焦、退出和两次重开。分数缩放下修复了系统调整边框导致的宽度累加。
- `desktop-starters/src-tauri/src/main.rs` 的 `tests::accepts_only_gateway_origin` 通过。Windows x64 调试构建启动后用系统自动化接口确认看板快捷入口、会话响应 200、第二实例正常退出和原生退出后释放端口。macOS、Linux 的原生窗口和安装包仍需在对应系统上实测。未做签名、发布或全量发行验收。

**Windows 单文件便携版随包引擎（2026-12-26）**：提交 `05d1213`，按桌面契约「Windows 便携版」把受管宿主、runner 和发行清单打进 Electron 包的 `resources/gateway/`。`prepare.mjs` 只从 `third_party/openworker/dist/` 复制并逐个核对引擎文件的 SHA-256 与发行清单，`electron-builder.json` 的随包过滤加入这三个文件，`smoke.mjs` 对 Windows x64 打包版断言随包引擎自检。产物 `desktop-starters/dist/electron/TGW Desktop.exe`（未签名，131,222,591 字节，SHA-256 `a897e4bd9dfdf80cc289f7548f6e71fe5d1d9d573504629bf43843c4a451c06b`）由 `npm --prefix desktop-starters run prepare:desktop` 加 `electron-builder --win portable` 生成（`electronDist` 指向本机已解压的 Electron 45.8.2，`signExecutable=false`），没有覆盖根目录的旧程序。随包网关 `tgw 0.4.0`，`vcs.revision=05d1213…`、`vcs.modified=false`；解压后 `resources/gateway/` 的四个文件与准备目录摘要一致，宿主 `455efee4…`、runner `5a104f38…`、清单 `ccf8f1c9…` 与 T512 候选包相同。

验证均在本机开发环境，用回环假上游、临时工作区和空闲端口：`npm --prefix desktop-starters test` 2 项、脚本语法、`verify.py`（433 处链接）与 `git diff --check` 通过。解包目录的真实窗口冒烟 `desktop-starters/tests/smoke.mjs` 通过端口冲突、随包引擎自检、看板与实时连接、快捷跳转、导航隔离、最小化、再次启动聚焦、正常退出释放端口与两次重开。单文件便携版复制到含空格和中文的空目录后，启动到 `GET /api/session` 返回 0.4.0 用时 20.5 到 22.4 秒（三次）；网关与宿主进程都运行在临时解压目录，自检 `ok`；受管任务在批准后 `done`，交付文件内容正确，模型请求 2 次；关闭窗口并选择「退出网关」后启动器退出码 0、端口释放、解压目录被清理、工作区保留。

限制：Playwright 的 `_electron.launch` 无法经 NSIS 启动器接管便携版（45 秒超时），真实窗口冒烟因此跑在解包目录上，便携版另用系统自动化接口走正常退出。macOS、Linux 与 Tauri 入口未随包引擎；包未签名、未推送、未对外发布，也不改变 T512 的勾选和各条成功标准的结论。日志与报告在本机 `.local/desktop-v04-*.log`、`.local/desktop-evidence/`。

### T510 · OpenWorker 看板、命令行与会话管理（2026-12-25，完成）

对应 FR-501 至 FR-514、FR-516、FR-517 及 SC-503、SC-507 至 SC-509 的开发验证（看板、命令行与会话管理部分），不代签发布矩阵。基于 `cb34ef0`，本轮提交：`1745403` 服务端待办筛选、跨轮事件、会话留存与清除及 store/scheduler/admin 用例；`7dba33a` 命令行受管预览、`--require-file` 与待办提示；`3b890e6` P1 受管附件与知识库 422；`b8f24e0` 看板前端与组件用例；`16b50d1` 受控 safety 夹具、清除失败与混批摘要漂移用例；`a9f72b1` 真实宿主跨轮事件、清除与 CLI 演练；`a13344f` 修复新建审批空写前摘要被前端误判损坏；`5b11870` 任务详情关闭后恢复焦点；`d189121` 受管浏览器用例与脚本化假上游；`2077bcf` 待办分页与 1/1→1/2→2/3 跨轮断言；`16485b5` 受管浏览器用例结束后停用受管引擎；`5299055` P1 422 与旧 agent 附件回归用例；`2e1466f` 返工演练 1/2 期间重启 TGW 的断言。并行的 `b1d7539` 只改验证脚本与两处测试、未改生产代码，整轮检查在其之上运行。整轮检查时工作树为 `2077bcf` 加 `16485b5` 的 e2e 文件，此后只改测试与文档。

环境：2026-12-25，Windows Server 2022 Standard build 20348 amd64，Go 1.26.11 windows/amd64，Node v24.18.0、npm 11.16.0，Playwright 1.65.2 加系统 Edge（`TGW_E2E_CHANNEL=msedge`）。发行包沿用 T506a 起未变的产物，本轮未改上游、补丁或宿主/runner：上游提交 `5cc16c23c8dd9f196f26d341b825fac956fc9e7a`；`openworker-manifest.json` SHA-256 `0f9b184f552b90ba1e2f356510e3dbeaed1468fe911b339482c8f30d3beef8fe`（protocol 1、engineVersion 0.1.0-beta.7、bridgeVersion 0.4.0、能力 `application_callbacks`、`application_tools`）；宿主 `tgw-openworker.exe` `8f39c80963dc430bd1536ad0c3971dbdb2dab9ab733242b637263cb8be86d2f9`；runner `openworker-harness.exe` `5a104f3854026049f2147bc32be900407e05e2d05f5724622996251b0fd36bb5`。独立构建的 `tgw.exe` 31,155,200 字节，放在 `D:\tmp\tgw-t510-e2e\` 与上述三文件同目录，未覆盖仓库根目录的 v0.3 `tgw.exe`，未占用 8787。

- `scripts/check.ps1 -WithDrill` 退出 0，总耗时 1832.2 秒（日志 `.local/check-t510-final.log`，在 `2077bcf` 上运行）：gofmt、go vet 通过；Go 各包全部通过，其中 `internal/scheduler` 158.442 秒、`internal/store` 41.832 秒、`internal/admin` 10.649 秒、`tests/integration` 160.296 秒；看板 lint 与 Prettier 通过，29 个文件 194 项通过（121.60 秒）；端到端演练 `tests/drill` 全部通过（1382.828 秒），其中真实付费环境用例 `v2_real_test.go` 未设 `TGW_T163_*` 按设计跳过，不计入通过依据，无失败。之后只改测试的两个检查点：`5299055` 后 `go test ./internal/admin -count=1` 3.657 秒通过（新用例 `TestP1ManagedAttachmentsAndKnowledgeRejected` 0.39 秒）；`2e1466f` 后 `go test ./tests/drill -run '^TestV4DrillManagedRework$' -count=1 -v` 通过（8.46 秒，日志 `/d/tmp/gw-go-temp/drill-t510-rework.log`）。两者未改生产代码，未重跑整轮。
- `scripts/build.ps1 -Output 'D:\tmp\tgw-t510-e2e\tgw.exe'` 退出 0；把 `third_party/openworker/dist/` 三个文件复制到同目录后，`cd web && TGW_BIN='D:/tmp/tgw-t510-e2e/tgw.exe' npm run test:e2e` 退出 0，8 passed（2.5 分钟，无跳过；日志 `.local/e2e-t510-final.log`）：`dashboard.spec.ts` 4 项（16.1、2.7、11.9 秒、76 毫秒）、`managed.spec.ts` 1 项 46.9 秒、`projects.spec.ts` 20.6 秒、`tasks.spec.ts` 24.7 秒、`views.spec.ts` 15.9 秒。
- `python -B specs/006-openworker-execution/checklists/verify.py` 退出 0：006 静态核对通过，19 条 FR、11 条 SC、16 项任务（未完成 2）、306 处本地文件链接、7 个回归锚点、6 份归档；`python -B -m unittest discover -s specs/006-openworker-execution/research/probe -p 'test_*.py'` 7 项通过；`git diff --check` 退出 0。

**启用与授权**　`agentsManaged.test.tsx` 覆盖缺件、自检失败、缺风险确认均不能启用并给原因与修复入口，启用须同时确认无人值守与受管风险并回送 `ackManagedRisk:true`；`taskSubmitManaged.test.tsx` 覆盖受管提交先预览、展示最终范围/预算/验收/风险并回送 `policyDigest`，P1 隐藏受管附件入口，切换旧 agent 提示未保存授权且不转发执行字段；`TestTaskPreviewSubmitAndExecutionView` 覆盖缺摘要 422 `policy_digest_required` 与摘要不符 409 `policy_digest_mismatch`；`TestUnattendedCreateNeverOverwrites` 覆盖免批新建遇已存在文件即 conflict；`TestSubmitDebugChecksAreValidatedAndFrozen` 与 CLI 预览 stderr「调试检查：未授权（默认未选）」覆盖默认不选检查；`TestDraftDispatchDigestDriftPersistsNothing` 覆盖替换同 ID 预设或改前置后旧摘要 409 且混合批次落库 0 项、重新预览后 202 落库 2 项；`projectManagedDispatch.test.tsx` 覆盖整批预览、十进制草稿 ID 为键、漂移拒绝、验收覆盖一致与范围覆盖清除；`TestP1ManagedAttachmentsAndKnowledgeRejected` 覆盖显式附件与 `allowKnowledge:true` 返回 422 及旧 agent 附件流程不变。

**待办与并发**　`TestTaskListNeedsActionOnSecondPage` 构造 55 条较早任务加第 56 条待批准：未筛选第 1 页 50 条不含、第 2 页含该任务，`needsAction=true` 与 `waitReason=approval` 过滤后总数 1、首屏即该待办。`TestTaskFilterNeedsAction` 覆盖五种细因（approval/question/reconcile/safety/budget）、普通暂停与 queued budget 排除（needsAction=false 8 条、WorkerActionStates 5 条）；`TestTaskListNeedsActionFilter` 与 `tasksWait.test.tsx`（2 项）覆盖并集、地址栏与普通继续禁用。e2e `managed.spec.ts` 双窗口同时批准/拒绝返回 `[202,409]`，仅 `approve_once` 生效且文件存在；`TestExecutionSessionClearEndpoint` 与 `execution.test.tsx`（409 撤销旧入口不自动重放、响应丢失同请求号重试）覆盖旧版本与判重；`TestManagedDecisionOppositeRequests`、`TestManagedDecisionRejectEquivalent`、`TestManagedDecisionTargetChangedCommits`、`TestManagedRestrictStopsRunningGenerationAsPause`、`TestV4DrillManagedExtendBudget`、`TestWorkerBudgetExtend` 回归覆盖重复追加只加一份，拒绝、旧版本、目标变化或撤权后越权写入 0 次。`safety` 待办按第 12.10 节由 `TestManagedSafetyPendingControlled` 的受控夹具验证（当前宿主不能产生 safety 中断，证据范围是 TGW 侧判定、拒绝多余字段与恢复后完成）。

**历史与保留**　`TestV4DrillManagedRework` 实测 1/1 → 1/2 → 2/3：1/1 与 1/2 待验收及返工审批期间会话 `protected`；外部重交（1/2）交付来源 `external`；2/3 快照 `Artifacts[0]` engine/engine、`Artifacts[1]` carried/external（fromAcceptanceRound 2、fromSource external），跨轮回执覆盖 round 1 与 2 共 3 条，跨轮事件 40 条序号 1..40 连续且含 round 2 baseline（runId null）并与 `lastSeq` 对齐；1/2 待验收期间重启 TGW 后轮次、交付来源、受保护会话与事件响应逐项不变，之后新事件继续在原序号上递增；最终 passed 后会话 `retained`、`canClear:true` 且有 `expiresAt`。`TestV4DrillManagedT510EventsAndSession` 覆盖首轮 14 条（1..14）→ 返工新增 13 条（15..27）、六字段、空页、满页、分页中追加、越界 409、写回执 2 条与验收历史 7 条。`TestWorkerEventsPurgeBoundary41` 验证清到 41 后 `after=40` 返回 409 `cursor_expired`、`after=41` 从 42 开始，清空后再追加由 44 到 45；`TestWorkerEventsPageCursor`、`TestPurgeWorkerEventsPrefixAndLowerBound` 覆盖分页、下界与下界转存；`executionEvents.test.tsx`（4 项）覆盖从 `minAfter` 补齐与去重、通知补拉、过期重取快照、失败保留与切换丢弃。断网重连在 390/1440 浏览器用例中验证；时长下界回送见于 `execution.test.tsx`（待核对接受并原值回送 `acceptedActiveMs`）与 `TestManagedDecisionReconcileModes`。

**清除**　`TestManagedClearProtectedSessionRejected` 覆盖活跃与受保护任务拒绝；`TestSpecSharedSessionProtection` 与 `TestV4DrillManagedSpecLifecycle`（规范修订共享会话 `protected`、DELETE 返回 409 `session_protected`）覆盖同规范共享；`TestV4DrillManagedRework` 覆盖待验收、可返工保护与通过后 `retained`；`TestManagedSweepRetainsThenAutoClears`、`TestWorkerSessionProtectionAndRetention` 覆盖留存到期自动清理；`TestExecutionSessionClearEndpoint` 覆盖缺确认 422、版本冲突/仍受保护/并发 409、同号同请求 202 与判重；`TestManagedClearFailureRetryAndSentinels` 覆盖删除失败置 `failed`、修复后新请求号重试 `cleared` 且哨兵摘要不变；`TestManagedSweepRecoversStaleClearing` 覆盖删除中重启的两种恢复（目录还在/已删）；`TestManagedRejectsClearedSessionOnRetry` 覆盖已清除会话续接 0 次；`TestV4DrillManagedT510EventsAndSession` 覆盖真实宿主临时目录清理与会话清除相互独立、202/目录删除/哨兵不变/重放/冲突/事件仍可读；e2e 页面清除后状态 `cleared`、目录删除、哨兵不变。作用域外文件变化 0 个。

**真实浏览器与 CLI**　e2e `OpenWorker 看板与命令行：深链、键盘、双窗口、断线恢复、清除与脱敏（T510）`（46.9 秒）：CLI 子进程 `task submit ... --require-file reports/a.md` 退出 0、耗时 826 毫秒，stdout 两行含 `查看详情：http://127.0.0.1:18787/tasks/1`（无 `#`、凭证或查询正文），stderr 打印最终范围、预算、验收、等待风险与预览摘要 `sha256:4c98fa9917e09cec13560e0a8f182ead117313c5aac929e5effe183e03af7f79`（`cli-submit.json`）；从该链接分别在 390 与 1440 像素打开并刷新，无横向溢出，390 下三个长表局部滚动（文件表 scrollWidth 840 / clientWidth 360，其余 820/360、590/360，overflowX auto；截图 `managed-390.png`、`managed-1440.png`、`managed-390-files.png`，证据 `t510-evidence.json`，目录 `web/test-results/managed-OpenWorker-看板与命令行：深链、键盘、双窗口、断线恢复、清除与脱敏（T510）/`）。仅用键盘 Tab/Enter/Esc 审阅两次差异摘要（`sha256:dfb01…` → `sha256:09b35…`）、批准并关闭，关闭后焦点回到 `#7 键盘任务` 卡片。延迟：P 任务 390 待办在线 1489 毫秒、断线恢复 220 毫秒（离线期间批准后状态 done）；S 任务 390 步骤在线 1068 毫秒（最后事件 #7 `run_end`）；P 任务 1440 待办在线 424 毫秒、断线恢复 267 毫秒；S 任务 1440 步骤在线 1238 毫秒，均 ≤5 秒。演练 `TestV4DrillManagedT510CLI`（19.14 秒）覆盖真实 CLI 子进程：`--require-file` 非法参数退出 2、受管预览 stderr、stdout 两行与链接、`show`/`show --json`/`show --follow`/`submit --json --follow`（stdout 只输出单个结果对象、提示只写 stderr）、待办细因提示进入/改变各一次、挂起不退出、强制断开后任务仍 `paused` 且待办保留（强制终止退出码 1；Ctrl+C 的 130 由 `TestExitCodesAllContracts` 覆盖），实测 submit 退出 0 耗时 1.146 秒。CLI 单元 `t510_test.go` 覆盖 `TestRequireFileValidation`、`TestSubmitManagedPreviewsAndSendsDigest`、`TestSubmitNonManagedSkipsDigest`、`TestSubmitRequireFileRejectedByServerExit5`、`TestFollowPendingHintsOncePerEntry`、`TestShowPendingHintAndJsonStderr`、`TestWaitAcceptanceDoesNotExitOnPending`。

**兼容与脱敏**　全量 e2e 8 项通过：`managed.spec.ts` 在 `afterEach` 停用受管引擎，其余旧 agent 冒烟（`tasks.spec.ts` 扫描启用 + 提交 → 5 秒内执行中 → 暂停 → 继续 → 完成、`projects.spec.ts` 三步闭环/记忆/知识库/清理、`dashboard.spec.ts` 4 项、`views.spec.ts`）在受管引擎停用后全部通过；组件 `acceptance.test.tsx`「兼容提交执行成功后列表和详情仍标为未验收，内部规范任务不显示该标签」通过；`TestV4DrillManagedPendingRestart`、`TestV4DrillManagedCrashWindows`、`TestV4DrillManagedRunCompleted` 等兼容与恢复用例在整轮通过。合成标记 `T510_SYNTHETIC_FILE_CONTENT_DO_NOT_LEAK_4b7e` 与合成密钥标记在 HTTP、SSE、页面 HTML/正文、CLI stdout/stderr、网关日志、截图和留存证据中均出现 0 次（e2e 重扫 5 个证据文件 0 命中，`t510-evidence.json` 的 `markerHits:0`）；清除失败用例哨兵摘要不变。

剩余限制：`safety` 待办以受控夹具为证据；真实付费环境用例（`v2_real_test.go`）默认跳过，真实模型互操作与发布矩阵留待 T512；P2 附件与知识库能力未开放（显式请求 422）。最后可信检查点 `2e1466f`（工作树干净，未推送；生产代码与整轮检查时的 `2077bcf` 相同，其后仅新增测试用例）。可恢复命令：`python -B specs/006-openworker-execution/checklists/verify.py`、`scripts/check.ps1 -WithDrill`、按 quickstart 第 2 节独立构建后 `cd web && TGW_BIN=<独立 tgw.exe> npm run test:e2e`、`go test ./tests/drill -run '^TestV4DrillManaged(Rework|T510EventsAndSession|T510CLI)$' -count=1 -v`。

### T509 · 兼容提交、中断恢复与同批验收（2026-12-25，完成）

对应 FR-502、FR-507、FR-514、FR-518 及 SC-504、SC-506、SC-507 的开发验证。基于 `69b775c`，本轮只扩展演练、组件测试和验证步骤。环境沿用 T507 的 Windows Server 2022 amd64、Go 1.26.11、上游及补丁，两个发行文件的 SHA-256 与 T507 相同。复用 T508 的临时 Go overlay、正式宿主、回环假上游和 004 的独立检查副本，不接付费上游。

- [TestV4DrillManagedSpecRecoveryAndAcceptance](../../tests/drill/v4_spec_test.go) 在成功事务提交后、通知前中断。先读取落库的审阅状态、会话、路径和更新时间，再用普通构建连启两次，逐项比对未变。每次都只有 1 条成功记录、0 条普通验收、5 次模型请求、3 次写入，项目记忆没有规范任务。初次断言误将越界拒绝也算作写入，现分别核对 1 条拒绝和 3 条确认回执。
- 接着续用原会话修订，确认三文件并拆出同批 A、B。A 新建 `inputs/value.txt`，从 `value=bad` 改为 `value=ok`，调试复测通过。独立验收因外部依赖未就绪退出 5。补齐依赖后仅重跑，交付摘要、执行编号、验收轮次不变，新增宿主和模型请求均为 0。人工退回后修改原文件并独立验收，首轮证据仍可查询。A 第 2 轮通过前 B 启动 0 次，通过后 1 次，累计模型请求 17 次。两项各归档一次。
- [TestV4DrillManagedRunCompleted](../../tests/drill/v4_managed_run_test.go) 省略策略、摘要和验收方案后正常完成，详情无验收对象及历史。[兼容提交执行成功后列表和详情仍标为未验收，内部规范任务不显示该标签](../../web/src/components/__tests__/acceptance.test.tsx) 覆盖列表、详情及内部任务的区别。
- [TestV4DrillManagedCrashWindows](../../tests/drill/v4_crash_test.go) 重跑写入前、写入后、收到终帧和回收进程四处断点。[TestV4DrillManagedPendingRestart](../../tests/drill/v4_pending_restart_test.go) 重跑待批准及决定落库后重启，均只写入 1 次。外部重交后返工及权限收紧沿用下方证据，同轮复跑通过。
- `go test ./tests/drill -run '^TestV4DrillManaged(SpecLifecycle|SpecRecoveryAndAcceptance|RunCompleted|DebugCheckRepairAndRetest|CrashWindows|PendingRestart|Rework|ReworkRestrict|ReworkGuard|RequiredDelivery)$' -count=1 -timeout 12m -v` 退出 0，10 项全部通过，耗时 166.027 秒，无跳过。 `GOFLAGS="-p=1"` 下运行 `scripts/check.ps1` 退出 0，调度器 120.299 秒、存储 23.753 秒、集成 150.960 秒，看板 22 个文件 159 项通过。本轮未修改运行时代码。跨轮事件补读、会话清理按 [T510 契约](contracts/t510.md)继续，发布验收矩阵留至 T512。

### T509 · 规范三文件与草稿分派（2026-12-25，阶段记录）

对应 FR-502、FR-503、FR-507、FR-514、FR-518 和 SC-507 的规范与依赖部分。基于 `5fb897e` 的代码，期间合入 T510 文档 `0ad818e`。Windows Server 2022 amd64、Go 1.26.11，上游、补丁及两份发行文件的 SHA-256 已核对与 T507 相同。按[复用范围](../001-token-gateway/research/2026-12-24-reuse.md)沿用 003 的 goldmark 拆解、010 的草稿策略列、004 的依赖图和验收事务，017 只增加草稿对应的规范版本。

- [TestV4DrillManagedSpecLifecycle](../../tests/drill/v4_spec_test.go) 使用真实宿主和回环假上游。首次失败时写根为工作目录且没有必交文件，补上范围后又发现锁版草稿仍要求勾改清单。修复后规范生成越界写入 0 个文件，逐次批准三份文件，确认前拆队列返回 409。修订续用会话，仅修改规格，另两份沿用，独立预算消耗 2 次模型和 1 次工具。计划或任务清单漂移均返回 409，普通任务有目录修改预授权也无法写锁版规范。
- 同一演练从核实过的文本拆出 A、B。缺预览返回 422，修改 A 后只更新 A 的摘要时 B 的摘要过期，整批返回 409。A 首交 `first`，退回后修改为 `second`，交付清单保留初始 `create` 要求并衔接两次内容摘要。退回前后及返工待审期间 B 启动 0 次，A 通过后 B 进入验收。两项通过后项目记忆各一条，规范生成与修订均未归档。
- [TestSpecVersionGuardsDraftBatch](../../internal/store/worker_spec_test.go) 核对修改时间相同的两次规范版本，过期确认、重新拆队列和转正全部拒绝，批内已插入的独立任务回滚。显式禁写与清除策略分别保留空数组和空策略。[TestMigration010WidensAgentKind](../../internal/store/migrate010_test.go) 使用旧列集建升级前数据。
- `GOFLAGS="-p=1 -count=1"`，两次 `scripts/check.ps1 -WithDrill` 均退出 1，演练包均通过（1376.736 秒、1384.419 秒）。第一次集成通过，看板记忆测试在文本填入前断言，已在 `04724d2` 修正等待。第二次看板 158 项通过，[TestUS1SameUpstreamMultipleMembers](../../tests/integration/us1_test.go) 未抽中所需选路顺序。未改 Go，`go test ./tests/integration -count=1 -p=1 -timeout 9m` 退出 0（164.529 秒），随后 `scripts/check.ps1` 退出 0，集成 211.248 秒、看板 22 个文件 158 项。未使用付费上游，未作发布验收。
- 续作先用 `go test ./tests/drill -run '^TestV4DrillManagedSpecLifecycle$' -count=1 -timeout 4m -v` 核对本轮。兼容提交的未验收标识、规范回调中断恢复和 quickstart 第 5 步联合证据已在上方收尾记录补齐。跨轮补读与清理归 T510。

### T509 · 返工与跨轮权限（2026-12-25，阶段记录）

对应 FR-507、FR-514、FR-518，覆盖 SC-506、SC-507、SC-508、SC-511 的部分场景。基于 `2b6929a`，沿用 T507 的 Windows amd64 环境、Go 1.26.11、上游与补丁，已核对两个发行文件摘要一致。按[复用范围](../001-token-gateway/research/2026-12-24-reuse.md)沿用 004 的验收版本与排队事务、003 的记忆归档和受管宿主的会话续作。

- [TestV4DrillManagedRework](../../tests/drill/v4_delivery_test.go) 修复前文件漂移仍返回 200，修复后返回 409。首交 A、K，外部改成 B、K，返工批准后改成 C、K。只授权新建时，修改必须等审批，批准前内容保持 B。执行轮次与验收轮次按 1/1、1/2、2/3 变化。K 沿用外部第 2 次交付，前两份验收摘要仍可查。返工请求重放没有多开轮次，三代为新建、续作和审批恢复，首轮模型与工具用量 3/2、第二轮 2/1。通过前没有任务记忆，重复确认后索引仅一条，归档用量与任务累计一致。
- 同文件的 `TestV4DrillManagedReworkGuard` 验证返工没有实质变更时只自动重试一次，缺少新证据不启动验收。排队期间被替换的文件在启动前进入待核对，新轮宿主启动 0 次。`TestV4DrillManagedReworkRestrict` 暴露旧会话在第二轮收紧读取范围时漏查首轮读取记录。修复后只能重新规划，强行保留旧会话返回 422。
- [TestWorkerReworkAtomicRound](../../internal/store/worker_rework_test.go) 注入后续保存失败，核对轮次、任务版本、绑定和事件序号一并回滚。成功后旧轮的尝试 3 和活动时间 4200 毫秒保留，新轮从尝试 1 和 0 毫秒开始，沿用会话和游标，旧提交号不再使用。
- [TestV4DrillManagedDebugCheckRepairAndRetest](../../tests/drill/v4_managed_run_test.go) 调试修复复测通过，独立正式检查因模拟依赖未就绪以 5 退出。补齐工作目录外的依赖后仅重跑成功，人工退回再重跑仍只有一代宿主、5 次模型调用。[TestV4DrillManagedCrashWindows](../../tests/drill/v4_crash_test.go) 和 [TestV4DrillManagedPendingRestart](../../tests/drill/v4_pending_restart_test.go) 同步验证验收通过前没有归档。
- 设置 `GOFLAGS="-p=1 -count=1"` 运行 `scripts/check.ps1 -WithDrill` 退出 0。调度器 134.098 秒、存储 29.194 秒、集成 187.791 秒、演练 1463.919 秒，看板 22 个文件 158 项。使用真实宿主和回环假上游，未启用付费上游，未作发布验收。
- 续作先核对 003 的规范生成、修订、锁版与草稿分派，补三文件授权、依赖放行和规范回调证据。可用 `go test ./tests/drill -run '^TestV4DrillManagedRework$' -count=1 -v` 回归本轮。事件跨轮补读和清理仍待 T510 核实。

### T509 · 首次交付、外部重交与仅重跑（2026-12-25，阶段记录）

对应 FR-507、FR-514、FR-518，覆盖 SC-506、SC-507 的部分场景。基于 `3d9f390`，环境、上游、补丁和两个发行文件摘要同 T507，未改 Rust。按[复用评估](../001-token-gateway/research/2026-12-24-reuse.md)沿用受管工具的工作根与文本检查、004 的收尾事务、验收快照和检查副本，在已有指纹计算的同一份字节流上核实必交文件。

- [TestManagedRequiredDelivery](../../internal/scheduler/managed_delivery_test.go) 修复前 11 个场景有 8 个错误进入 done。修复后，缺交、空交、改后还原或变更类型错误，自动重试一次后失败。外部写入或回执后替换第一次就待核对。新建后修改及两种 `either` 正常完成。同文件的 `TestManagedBrokenReceiptChain` 拦截末次摘要正确但中间版本断链。[TestFingerprintRequiredFiles](../../internal/acceptance/required_test.go) 核实内容替换和缺失均不能生成验收摘要。
- [TestV4DrillManagedRequiredDelivery](../../tests/drill/v4_delivery_test.go) 用真实宿主与回环假上游验证，连续两次只报告完成时验收仍为 pending、版本 1。首交 `reports/a.txt` 内容 A，外部清空后重交原来返回 200，修复后为 409。改为 B 后旧版确认返回 409，登记新版本和重复确认后验收通过。执行轮次 1、验收轮次 2、写回执 1、模型请求 2，外部版本不带 runId。
- [TestV4DrillManagedDebugCheckRepairAndRetest](../../tests/drill/v4_managed_run_test.go) 调试失败、修复和复测之后独立执行双重验收。人工退回后替换内容，仅重跑返回 409。恢复原内容后同号重跑两次，验收版本只增加 2（检查中、待确认），宿主仍只启动 1 次，模型请求仍为 5 次。首次演练把预设定义版本与交付摘要混比，核对 004 后分别验证两者稳定，复跑通过。
- 带人工验收方案重放 [TestV4DrillManagedCrashWindows](../../tests/drill/v4_crash_test.go) 的写前、写后、终帧和回收断点，每处重启两次，验收历史均只有提交时的 1 条。[TestV4DrillManagedPendingRestart](../../tests/drill/v4_pending_restart_test.go) 的审批待决和已决定未投递两处均只登记一次验收，历史 3 条，写入 1 次。
- `scripts/check.ps1 -WithDrill` 首次并发执行退出 1，`TestSC009Latency`、`TestS2SwitchAndFailover`、`TestUS1SameUpstreamMultipleMembers` 失败。未修改代码或断言，三项串行定向复跑通过。设置 `GOFLAGS="-p=1 -count=1"` 重跑完整命令退出 0，调度器 170.720 秒，集成 174.991 秒，演练 1334.320 秒，看板 22 个文件 158 项。未启用付费上游。开发环境记录不替代发布验收。
- 后续返工、记忆和独立正式检查失败的验证见上方「返工与跨轮权限」。

### 2026-12-24 · T506、T507 差异统计复核

[开源方案与验证](../001-token-gateway/research/2026-12-24-reuse.md)。`TestManagedToolPatchPreAuthorizedModifiesAndReceipts` 旧断言把三行文件中一处替换记为 +3 / −3，更正为 +1 / −1。`TestDiffSummaryChangedLines` 覆盖多处变更、重复行、空文件、末行和换行差异。修复前两项都失败，改用行级差异块后通过。真实宿主与回环假上游的 `TestV4DrillManagedToolRoundtrip`、`TestV4DrillManagedDecisions`、`TestV4DrillManagedRestrictPending`、`TestV4DrillManagedDebugCheckRepairAndRetest` 均通过。

后续 T509、T510、T511 按[复用范围](../001-token-gateway/research/2026-12-24-reuse.md)先验证既有规范、验收、看板和检索入口，再补缺失的跨轮状态与授权。

每项按[验证记录格式](quickstart.md)追加实际证据、失败及跳过项。2026-12-18 原探针还有三项限定。T501 无原运行输出，T502 的 429、503、断流各一次注入在单次尝试补丁后额外重发 0 次，T503 的待批进程以 `exit(23)` 自行退出。它们分别由上述三个任务补充验证。T501 至 T508 的完成记录如下（最新的在前，T505a 的记录在 T504 之后）。

### T508 · 强杀重启与混合队列（2026-12-24，完成）

对应 FR-502、FR-510 至 FR-512、FR-514、FR-519，覆盖 SC-504、SC-505 和 SC-511 的恢复与调度部分。基于 `b223af1` 加本项恢复、收尾判重和演练改动。环境、上游、补丁及两个发行文件的 SHA-256 同 T507。使用真实 TGW、正式宿主、回环假上游和独立数据目录，旧适配器使用假 agent。写入与终帧断点仅由演练构建注入，重启使用正常构建。

| 同一目录和端口重启 | 实测结果 |
| --- | --- |
| 待批准、决定已保存未投递 | 各执行两代，原会话续接一次，写入回执 1 条，模型预扣 2 次、工具预扣 1 次。前一代暂停、后一代成功，同号请求重放没有新增代次。 |
| 意图已存、尚未写入 | 文件不存在，动作 unknown。模型 1 次、预扣共 2 条，未核实 1 代。 |
| 文件已写、回执未存 | 文件内容为 `A`，动作 unknown，未冒认成功。模型 1 次、预扣共 2 条，未核实 1 代。 |
| 完成终帧已收到、尚未回收 | 写入已确认。模型 2 次、预扣共 3 条，活动时长保留下界，未核实 1 代。 |
| 完成终帧与回收已登记、尚未裁决 | 写入已确认。模型 2 次、预扣共 3 条，已核实输入 200、输出 40，未核实 0 代。 |

- [TestV4DrillManagedPendingRestart](../../tests/drill/v4_pending_restart_test.go)与[TestV4DrillManagedCrashWindows](../../tests/drill/v4_crash_test.go)复跑命令为 `go test ./tests/drill -run '^TestV4DrillManaged(PendingRestart|CrashWindows)$' -count=1 -v -timeout 5m`，退出 0。后四行均连续重启两次，只有一代、一条暂停收尾，待核对版本只增加一次，普通继续返回 409，旧宿主已退出。所有样例均未配置正式验收，验收历史为 0。端口变化另由 `TestV4DrillManagedEndpointChanged` 验证。
- [混合队列与停止](../../tests/drill/v4_mixed_test.go)的 `TestV4DrillManagedMixedYield` 与 `TestV4DrillManagedStopInFlight` 复跑命令为 `go test ./tests/drill -run '^TestV4DrillManaged(MixedYield|StopInFlight)$' -count=1 -v -timeout 6m`，退出 0。高优先级 429 后进入额度重试，保留空闲执行位并两次修改旧任务优先级，旧任务启动 0 次。转等人回答后旧任务完成，受管任务累计模型预扣 2 次。暂停、停用、取消各执行一代、无重试，超时执行两代、自动重试 1 次。每次均确认宿主退出、迟到写入 0 次、旧任务能取得唯一执行位。进程树另由 `TestStartPipeTerminatesWholeTree` 和 `TestTerminateKillsTree` 验证。
- 首轮断点演练发现新核对未递增决定版本，且已回收的完成帧会被重派。修复后用 `TestManagedRecoverCompletedBeforeSettlement` 补测对账异常仅计一次。`TestManagedLateFinishCannotSettleNextGeneration` 修复前复现旧消息将新一代误判为完成、额外累计 50 / 10 并通知一次，修复后状态、用量与通知次数均不变。临时 overlay 分别取消完成帧保护、重复记未核实代数、忽略对账缺陷、忽略结束记录冲突，对应用例均能检出，原实现复测通过。
- 设置 `GOFLAGS=-count=1` 后执行 `scripts/check.ps1 -WithDrill`，退出 0。调度器 147.497 秒，集成 162.385 秒，演练 1281.974 秒，看板 lint、格式与 22 个文件 158 项测试通过。因演练总时长已超过 20 分钟，整包超时调为 30 分钟，各场景时限不变。未启用付费上游演练。
- 以上为开发环境证据。T509 接上正式验收后需以带验收方案的任务重跑五个断点，核实实际验收、规范回调与记忆不重复，再按 T510 验证看板和命令行。发布矩阵保留至 T512。

### T507 · 人工决定、核对与追加预算（2026-12-24，完成）

对应 FR-509 至 FR-512、FR-518 和契约第 12 节。基于 `8c9d61e`，提交 `0974d4d`、`b5b999b`、`8799aa5`。本轮使用 Windows Server 2022 amd64、Go 1.26.11、OpenWorker 0.1.0-beta.7 和桥接 0.4.0。沿用[上游清单](../../third_party/openworker/manifest.json)的 `5cc16c23c8dd9f196f26d341b825fac956fc9e7a` 与补丁 0001 至 0003，未改 Rust。核对发行文件 SHA-256，宿主 `8f39c80963dc430bd1536ad0c3971dbdb2dab9ab733242b637263cb8be86d2f9`，runner `5a104f3854026049f2147bc32be900407e05e2d05f5724622996251b0fd36bb5`。

- [调度器决定](../../internal/scheduler/managed_decide_test.go)的 `TestManagedDecisionTargetChangedCommits` 验证批准和拒绝时目标变更均先提交作废与重排，再报告冲突。`TestManagedRestrictStopsRunningGenerationAsPause` 验证收紧权限按暂停终止在途执行。
- [待办与回执](../../internal/scheduler/managed_pending_test.go)的 `TestManagedDecisionOppositeRequests`、`TestManagedDecisionAnswerExpires`、`TestManagedDecisionRejectEquivalent` 覆盖并发相反决定、过期回答与等价拒绝。`TestManagedDecisionReplayKeptWrite`、`TestManagedDecisionReconcileModes` 验证按现场摘要复用回执、接管原意图或报告冲突，核对后可保留进度或重新规划。[工具层](../../internal/workertools/tools_test.go)的 `TestPrepareWithApprovalBindsReviewedWrite` 复核一次性批准的目标、内容与消费状态。临时 Go overlay 逐项改坏 10 处判断，对应用例均能检出，原实现复测通过。
- [真实宿主演练](../../tests/drill/v4_decision_test.go)的 `TestV4DrillManagedDecisions` 通过看板接口批准一次、拒绝和回答。`TestV4DrillManagedRestrictPending` 在唯一执行位上验证等人时另一任务可完成。`TestV4DrillManagedPlainResumeRejected` 验证普通继续被拒。`TestV4DrillManagedExtendBudget` 实测追加前只有 32 次模型请求，同一追加请求提交两次后上限为 64 / 128 / 6，第 33 次请求在第二代执行并完成。修复了工具回包误启动退出倒计时的问题。
- 首轮全量检查在 `TestV4DrillManagedProviderFailure` 的 503、断流场景发现失败续接缺少原状态。恢复状态说明后，两项与 429 一同通过。再次执行 `scripts/check.ps1 -WithDrill` 退出 0，调度器 128.546 秒，集成 156.528 秒，演练 1123.037 秒，看板 22 个文件 158 项通过。另跑 `go test ./internal/scheduler -run '^TestManagedDecisionAnswerExpires$' -count=1` 通过。006 静态核对和 7 项探针回归通过。使用真实 TGW、正式宿主和回环假上游，未启用付费上游演练。SC-503、SC-508、SC-511 的开发证据不代替发布验收。下一步按 T508 的五个窗口重启。

### T506a · 预授权调试检查与失败消解（2026-12-24，完成）

**对应**：契约第 11 节（11.1 到 11.6）与 8.4、10 节的 T506a 注记；数据模型 015（`worker_bindings.debug_checks`、`worker_actions.resolved_by`、`task_acceptance.locks`）；[004 检查边界](../004-task-acceptance/evidence.md)的「OpenWorker 调试检查的信任边界」；FR-508、FR-514、FR-515、FR-518。

**与成功标准的关系**：SC-506 的「调试失败后修复并复测通过可进入一次独立验收」里，修复、复测、消解与正式验收的独立锁定已在真实进程和调度器上走通；执行成功后自动接入正式验收在 T509。SC-508 的「撤权」补上了调试检查这一项。审批、核对与预算追加的接口在 T507。

**完成条件与证据**：「按 004 检查边界实现预授权调试和失败消解，覆盖程序替换、撤销、变更范围、检查双扣、修复后复测及独立取证。」

- **预授权与冻结**：策略的 `debugCheckIds` 逐项校验（存在、未停用、调试资格、固定文件与可变路径在可读范围内），受理事务冻结调试清单（程序与摘要、固定文件、可变路径、全量快照）；绕过提交校验的受理被拒。预览逐项回显并提示以 TGW 当前用户权限运行（`TestSubmitDebugChecksAreValidatedAndFrozen`、`TestBuildDebugManifestFreezesProgramProtectedAndSnapshot`、`TestTaskPreviewShowsDebugChecks`）。
- **程序替换**：启动前核对程序仍是普通文件、非链接且摘要与冻结一致；不一致则不启动、不扣预算，任务不记成功（`TestCheckPrepareVerifiesProgramProtectedAndScope`、`TestManagedCheckProtectionFailuresBlockSuccess`）。
- **撤销**：没勾选的预设硬拒绝、不因此暂停（`TestManagedCheckWithoutPreAuthIsHardDenied`）；提交之后预设被停用、修改或删除，同样在决定前硬拒绝（`TestManagedCheckPresetDriftIsHardDenied`）。
- **变更范围**：可变路径之外的变化、无法归属到本轮写回执的变化、输入被删除都拒绝启动；能归属的变化通过（`TestCheckPrepareVerifiesProgramProtectedAndScope`、`TestManagedCheckProtectionFailuresBlockSuccess`）。
- **检查双扣**：预扣向量 (0,1,1)、记录种类 `debug`；任一不足两项都不扣、授权作废而不消费、之后的模型请求以用完的那一项拒绝（`TestManagedCheckRunsOnIsolatedCopyAndChargesBothBudgets`、`TestManagedCheckBudgetIsChargedAtomically`）。
- **修复后复测**：未通过是 `check_failed`（动作行仍是 confirmed）；同一预设在最终版本上复测通过才消解，之后又有写入则不消解；保护机制失效永不消解；读、写与同参数重试按各自规则消解；结果不明的检查（收尾与重启恢复）不记成功（`TestManagedCheckFailureIsResolvedByPassingRetestOnFinalVersion`、`TestManagedCheckRetestNotOnFinalVersionStaysUnresolved`、`TestManagedCheckProtectionFailureIsNeverResolved`、`TestManagedToolFailedWriteBlocksSuccessUntilResolved`、`TestManagedToolUnknownCheckLeadsToReconcile`、`TestManagedRecoverWithUnknownCheckParksAtReconcile`）。
- **独立取证**：正式验收不读调试回执；受管任务的正式验收在提交时锁定每一项自动检查的程序与固定文件，验收前核对，程序被替换、固定文件变化、预设停用都记检查异常且不运行；预览对验收计划里带可变路径的预设给出同样的提示（`TestLockCheckAndVerify`、`TestManagedFormalAcceptanceVerifiesLocksBeforeRunning`、`TestMigration015WorkerDebugChecks`）。
- **宿主**：注册第六个应用工具 `project.check`、agent 标识改为 `worker-check`（`849b245`），单元测试 79 项通过；发行包重建后宿主 33,320,960 字节。
- **真实进程**：`TestV4DrillManagedDebugCheckRepairAndRetest`（新建 `value=bad` → 检查未通过 → 修改 → 复测通过 → 完成）：5 次模型请求、预扣 9 条（model 5、tool 2、debug 2）、已用 5 / 4 / 2、对账 ok，实测表在契约 11.3。检查程序是 `cmd.exe` 与批处理脚本，所以这个演练只在 Windows 上运行，别的系统上跳过。
- **反向验证**：`t506a-negative.py`（不入库）逐条改坏 23 处实现（没勾选的检查两层都放行、决定前不核对预设是否被撤、不核对程序身份、不核对固定文件、范围之外与无法归属的变化也启动、冻结与锁定时不记程序或固定文件摘要、不扣调试预算、预算不足不置停表、未通过不记成声明的失败、复测不在最终版本上也消解、保护失效可被复测消解、结果不明的检查与未消解的失败不拦成功、工具事件不带预设编号、提交不校验调试编号、调试清单没冻结也受理、提交时不锁定正式验收、验收前不核对锁定与预设停用），对应测试全部失败；按原字节恢复后 14 组测试全部通过、工作树干净。
- **整轮检查**：`scripts/check.ps1 -WithDrill` 退出码 0，记录见本条末尾的「检查记录」。

**检查记录**（2026-12-24，Windows Server 2022，8 个逻辑处理器）：两轮 `scripts/check.ps1 -WithDrill` 都是退出码 0。第一轮 13:08 到 13:28（提交 `72d4344` 之前的树，之后只多了三个调度器用例与恢复说明里的一句话）：`tests/drill` 1107.751 秒、`tests/integration` 143.688 秒、调度器 130.285 秒、存储 26.315 秒、工具引擎 14.882 秒、接口 7.813 秒、看板 22 个文件 157 项。第二轮在提交 `7d99346` 上（13:50 结束）：调度器整包重跑 127.699 秒（含 T506a 新增的 12 个用例）、集成 146.266 秒、看板 22 个文件 157 项；`tests/drill` 的输入与第一轮相同，取的是 Go 的缓存结果。反向验证在两轮之间进行。宿主单元测试 79 项通过。

### T506 · 冻结策略和基线，接入列表、搜索、读、写与回执（2026-12-24，完成）

**对应**：契约第 10 节（10.1 到 10.13）与 8.4 的 T506 注记；数据模型 014（`worker_interactions`、`worker_actions`、绑定的策略与基线列）；FR-503、FR-505、FR-506、FR-509、FR-515。

**与成功标准的关系**：SC-502 的「同一任务至少两次推理、中间一次工具回传」在真实进程上走通；SC-508 的越界拒绝（穿越、链接、敏感文件、范围外写入）有完整用例。预算的越界（第 65 次工具）留给 T512，调试检查与失败消解留给 T506a。

| SC | T506 已验证的部分 | 还差的部分（属于谁） |
| --- | --- | --- |
| SC-502 | 真实进程里两次以上推理、中间有工具往返：读两份输入 → 新建必交报告 → 回读 → 完成，5 次模型请求、4 次工具调用，预扣 9 条与网关调用 5 条对账 ok（`TestV4DrillManagedToolRoundtrip`）；重放、关联失败六种、跨代授权、工作根替换不执行（调度器用例） | 工具上限第 65 次、压缩与收尾摘要为第 33 次——T512 |
| SC-508 | 越权读写 0 次：范围外写入硬拒绝（`TestManagedToolHardDenyOutsideWritableRoots`、`TestV4DrillManagedToolHardDenied`）；穿越与排除项（`TestValidateRelPathAndExclusion`、`TestListSearchPagingLimitsAndExclusions`）；符号链接、目录联接与硬链接（`TestLinksAndHardlinksAreRejected`）；工作根替换（`TestRootReplacementIsDetected`、`TestManagedToolRootReplacedStopsRun`） | 合成标记扫描、伪造帧、撤权——T506a、T507、T512 |

**完成条件与证据**：「冻结策略和基线，接入列表、搜索、读、写与回执。验证根替换、链接、磁盘满、中文路径、并发冲突和代次失效。」

- **冻结策略**：`CreateTask`（以及草稿转正的 `DispatchBatch`）在受理事务里把规范化策略、摘要、策略版本与工作根写进第 1 轮绑定；带预授权目录的提交必须回送预览摘要（`TestSubmitExecutionPolicyIsValidatedAndFrozen`、`TestTaskPreviewSubmitAndExecutionView`、`TestWorkerPolicyFreezeAndBaseline`、`TestDispatchBatchFreezesPolicyInOneTransaction`）。非受管 agent 带 `execution` 是 422 `execution_not_supported`。
- **冻结基线**：首次取得执行位、启动任何进程之前冻结必交文件的存在性与摘要、工作根身份（`TestManagedToolReadIsAuthorizedAndExecuted` 断言第一条事件是 `baseline`；`TestV4DrillManagedToolRoundtrip` 断言必交文件当时不存在）。
- **列表、搜索、读、写与回执**：工具引擎 `internal/workertools`（`TestReadSegmentsVersionAndConflicts`、`TestCreateAndPatchWithReceipts`、`TestListSearchPagingLimitsAndExclusions`、`TestParseArgsClosedSchemas`）；调度器的决定、二次核对、预算、意图与回执（`TestManagedToolReadIsAuthorizedAndExecuted`、`TestManagedToolListIsAuthorizedAndPaged`、`TestManagedToolCreatePreAuthorizedWritesAndReceipts`、`TestManagedToolPatchPreAuthorizedModifiesAndReceipts`、`TestManagedToolReplayReturnsStoredReceipt`、`TestManagedToolBudgetExhaustedStopsRun`）；真实进程（`TestV4DrillManagedToolRoundtrip`、`TestV4DrillManagedWriteSuspendsWithoutPreAuth`、`TestV4DrillManagedToolHardDenied`）。
- **根替换**：`TestRootReplacementIsDetected`（工具引擎）、`TestManagedToolRootReplacedStopsRun`（调度器：终止进程、转待核对）。
- **链接**：`TestLinksAndHardlinksAreRejected`（目录链接、符号链接、硬链接；经链接的读、写、列、搜一律拒绝）。
- **磁盘满**：`TestDiskFullLeavesTargetUntouched`（修改与新建各一次，写到一半失败时目标原样、无临时文件与半截文件残留）。
- **中文路径**：`TestChinesePathsEndToEnd`、`TestManagedToolCreatePreAuthorizedWritesAndReceipts`、`TestV4DrillManagedToolRoundtrip`。
- **并发冲突**：`TestConcurrentModificationIsAConflictNotAnOverwrite`（动手前、改名前各一次）、`TestCreateRacedByExternalWriteIsAConflict`（排他创建）。
- **代次失效**：`TestManagedToolAuthorizationFromPreviousGenerationIsRejected`（上一代的授权在这一代无效）、`TestManagedToolConsumedAuthorizationCannotBeReused`、`TestManagedToolCorrelationFailuresStopRun`（六种关联不符）。
- **收尾裁决**：写入结果不明不记成功（`TestManagedToolUnknownWriteLeadsToReconcile`、`TestManagedRecoverWithUnknownWriteParksAtReconcile`）；未消解的写失败不记成功，同目标后续成功则消解（`TestManagedToolFailedWriteBlocksSuccessUntilResolved`）。
- **宿主**：`tools/openworker-bridge` 注册五个工具、关联门与 `tool.request / tool.result` 通路（补丁 0003），单元测试 79 项通过。
- **反向验证**：`t506-negative.py`（不入库）逐条改坏 17 处实现（关联不比对参数摘要、不看代次、已消费的授权可复用、预算不足也执行、不核对工作根身份、收尾不改 unknown、未消解失败与结果不明不拦成功、提交不校验策略、不要摘要、摘要不符也受理、身份变化照常通过、不拒绝链接、不拒绝硬链接、改名前不再核对、新建不排他、写坏不清理），对应测试全部失败；按原字节恢复后全部通过、工作树干净。

**没有做或被替代的**：

- `suspend` 的解除（人工批准、拒绝、回答）与预算追加、核对接口属于 T507：T506 里未预授权的写入挂起后任务停在 `paused`，普通「继续」仍被拒。
- 调试检查（`project.check`）、完整失败消解规则属于 T506a；T506 的消解规则只有「同一目标、同一类变更之后有成功回执」一条。
- 看板页面与命令行的交互属于 T510；T506 只有接口与演练。
- 契约 10.9 写明 T506 不引入新的并发控制：同一任务里工具天然串行，两个任务共用工作根时各用各的授权键。

**没有做或被替代的**：

- `suspend` 的解除（人工批准、拒绝、回答）与预算追加、核对接口属于 T507：T506 里未预授权的写入挂起后任务停在 `paused`，普通「继续」仍被拒。
- 调试检查（`project.check`）与完整失败消解规则属于 T506a（规格已写入契约第 11 节）；T506 的消解规则只有「同一目标、同一类变更之后有成功回执」一条。
- 看板页面与命令行的交互属于 T510；T506 只有接口与演练。
- 契约 10.9 写明 T506 不引入新的并发控制：同一任务里工具天然串行，两个任务共用工作根时各用各的授权键。
- 工具预扣只跑了 4 次，没有跑到第 65 次；工具上限的越界实测留给 T512。

**构建与验证事实**（2026-12-24，Windows Server 2022 amd64，Go 1.26.11，Rust 1.96.0-x86_64-pc-windows-gnu；上游提交 `5cc16c23c8dd9f196f26d341b825fac956fc9e7a`，补丁 0001、0002、0003；先 `source .local/env.sh`，`TEMP`、`TMP` 指到 `D:\tmp\gw-go-temp`——这台机器 C 盘已满）。

| 文件 | 字节 | SHA-256 |
| --- | --- | --- |
| `tgw-openworker.exe` | 33,326,080 | `9ff0aa04c98961e600536030ad5e41dd3f867d200f37858e5d534e3f6e5d2636` |
| `openworker-harness.exe` | 37,392,896 | `5a104f3854026049f2147bc32be900407e05e2d05f5724622996251b0fd36bb5` |

- 发行清单的 `capabilities` 是 `application_callbacks` 与 `application_tools`。第一次重建（带补丁 0003，宿主 `510d2629…`）在真实演练里发现第二次工具调用沿用请求号 `ix-1` 被 TGW 判成协议错误，修正宿主后重建了第二次（`dca86fc`），上表是第二次的产物。
- **宿主单元测试**：`cargo test --release --locked --features tgw-single-attempt,tgw-request-gate` 79 项通过、0 失败。
- **仓库检查**：`scripts/check.ps1 -WithDrill` 退出码 0，输出「全部检查通过」：gofmt、vet、`go test`（`tgw/internal/scheduler` 124.088s、`tgw/internal/store` 51.343s、`tgw/internal/admin` 5.862s、`tgw/internal/workertools` 12.887s、`tgw/tests/drill` 1105.500s、`tgw/tests/integration` 156.596s 等全部 `ok`）、看板 lint、Prettier、组件测试（22 个文件 157 项）。
- **受管演练**：`TestV4DrillManaged*` 10 个用例全部通过，其中工具往返的输入 `inputs/a.txt`（`A\nB\n`，SHA-256 `daee1cd25194ae952d046ad9b9c81d3c07dc5332440b58d6d7461b248be56712`）与 `inputs/b.txt`（`A\n`，`06f961b802bc46ee168555f066d28f4f0e9afdf3f88174c1ee6f9de004fc30a0`）前后不变，交付 `reports/summary.md`（`A=2\nB=1\n`，`5c96bf61a4e28e2fde6f17be3e7c56266ed259655d9f16813b455429e4cbed92`）与模型给的内容逐字节相同。
- **反向验证**：`python -B D:\tmp\tgw-ow-build\out\t506-negative.py` 退出码 0：基线 13 组测试通过；逐条改坏 17 处实现，对应测试全部失败；按原字节恢复后全部通过、工作树干净。第一轮发现「新建不是排他创建」没有用例护住（改成 `O_TRUNC` 时测试照常通过），补了 `TestCreateRacedByExternalWriteIsAConflict`（`ebc9cbe`）。
- **清单核对**：`python -B specs/006-openworker-execution/checklists/verify.py` 的输出是「006 静态核对通过：19 条 FR，11 条 SC，16 项任务（未完成 8），214 处本地文件链接，7 个回归锚点，6 份归档。未执行产品验收。」。
- **跳过与失败项**：没有跳过项。`tests/drill/v2_real_test.go` 仍按既有规则跳过（要设置 `TGW_T163_*`）。`scripts/check.ps1`（不带演练）第一次整轮里 `TestUS1SameUpstreamMultipleMembers` 失败过一次（随机选路 200 次里没出现「先选 bad 再切到同上游 good」），单跑通过，随后带演练的整轮通过——与 `.local/NOTES.md` 里已记的偶发失败相同，与本次改动无关。

**证据位置**（不入库）：`D:\tmp\tgw-ow-build\out\check-t506-drill.log`、`drill-v4-t506.log`、`ow-host-test-t506b.log`、`t506-negative.log`、`ow-build-t506.log`。

**下一条可恢复命令**：`scripts/check.ps1 -WithDrill`（仓库根，先 `source .local/env.sh`，`TEMP`、`TMP` 指到 `D:\tmp\gw-go-temp`；受管演练要求 `dist/` 与调度器同版本）。下一项：T506a。

### T505b · 请求前预扣、断点计时与用量对账（2026-12-23，完成）

**对应**：数据模型第 2、3 节（第 3 条预扣、第 5 条计时、第 6 条收尾）；契约第 9 节；FR-504、FR-518、FR-519。

**与成功标准的关系**：本任务不闭合任何一条 SC，只提供它们在预算、计时与用量上的前置。SC-511 的开发环境断言在这一项里落地一部分；其余按契约 9.5 的范围留给 T506a、T507、T508。

| SC | T505b 已验证的部分 | 还差的部分（属于谁） |
| --- | --- | --- |
| SC-502 | 真实进程里每次模型请求 = 一条预扣记录 = 一条网关调用记录，用量三方一致：轮次用量 = 任务用量 = 网关调用记录之和（`TestV4DrillManagedRunCompleted`）；网关有记录没有预扣会进核对（`TestManagedUsageLeakGoesToReconcile`） | 两次推理带工具回传——T506 |
| SC-505 | 活动时长跨代累计、暂停继续沿用剩余时限、等待不计时、重启恢复（假时钟）：`managed_timing_test.go` 的 7 个用例 | 混合新旧 agent 的完整时间线——T507、T508 |
| SC-511 | 恰好用完：第 33 次模型请求被拒、不扣（`TestManagedBudgetGateExhaustsAndParksOnBudget`）；调试第 4 次被拒、工具与调试各用自己的余额（存储层 `TestWorkerBudgetAllocateAndReserve`；工具预扣只用了 2 次，没有跑到第 65 次）；并发抢最后一份只许可一次（`TestWorkerBudgetReserveRace`）；断线重放不重新扣减（`TestManagedReserveReplayReadsBackTheOriginalPermit`、`TestWorkerBudgetReserveReplay`）；跨暂停、重启、额度等待、失败重试预算不重置（失败重试只归零时限：`TestManagedTimeoutUsesMonoDeadlineAndNewAttemptResetsActive`）；重复追加只生效一次、已用量不变（`TestWorkerBudgetExtend`）；计时断言按原句数字（`TestManagedTimingMatchesSC511Timeline`） | 真实进程上的越界与追加、经看板与命令行的端到端——T506a、T507、T508 |

**完成条件与证据**：「按数据模型第 3 节实现请求前预扣、断点计时与用量对账。含辅助请求、并发抢最后一份、断线重放及 SC-511。」

- **辅助请求**：补丁 0002 的测试实测收尾摘要同样走到闸门；TGW 一侧 `purpose` 放宽为非空 `[a-z0-9_-]`，没见过的用途（`auto_approver`、`guardrail` 等）照常预扣（`TestBodyValidators`）。压缩至今没有触发过。
- **并发抢最后一份**：`TestWorkerBudgetReserveRace`（两个事务抢一份，只有一个许可）。
- **断线重放**：重放读回原来的许可、不重扣、不新建记录；同操作号异参或换运行是冲突。
- **SC-511**：见上表；没做的部分是真实进程的端到端。

**提交**（从旧到新）：`816543d` 规格 → `9a5dbdc` 补丁 0002 登记 → `76e19bb` 宿主接线 → `9c5e81c` 迁移 012 与存储层 → `a282bd8` TGW 侧预扣与裁决 → `d72bef0`、`14c2dff` 两个测试补强 → `389f9c2` 计时规格 → `614b6b1` 计时实现 → `825b522` 对账规格 → `8277e9a` 对账实现 → `5cca498` 数据模型结果表 → `dfe5964` 真实演练断言 → `cfc5317` 契约与 T505 记录的测试名回填 → `6170889` SC-511 计时用例。

**实现**。

- **预扣**：引擎的 `Model::request` 开头过闸门（补丁 0002，特性 `tgw-request-gate`）；宿主把它接到协议循环的 `model.reserve` / `model.permit`；TGW 在一个事务里查重、核对余额、写预扣记录与已用量后才回许可。预算耗尽 → 宿主终帧 `limited` + `tgw_budget` → 任务 `paused`、细因 `budget`；许可不确定 → `paused`、细因 `reconcile`。
- **计时**：受管执行看单调截止（启动读数 + 剩余，剩余 = 上限 − 当前尝试累计）；运行中每秒固化、回收补尾段；失败重试（上一代 `timeout` / `agent_failed`）才是新尝试，`attempt` 加一、活动毫秒归零，预算继承；重启恢复按 `reaped_at` 分两种。
- **对账**：每代收尾核对预扣记录与网关调用记录（迁移 013）；缺陷（网关有记录没有预扣，或关联不明的调用）没有停止原因时进核对；未核实的一代不写进轮次用量。

**用正式进程重放**。[tests/drill/v4_managed_run_test.go](../../tests/drill/v4_managed_run_test.go)：重建发行包（两个特性）后 `TestV4DrillManaged*` 共 7 个用例全部通过。实测数字见契约 9.2 的「发行包重建后的真实进程实测」表：1 次请求、1 条预扣记录、1 条网关调用，用途 `inference`，对账 `ok`。

**单元测试**（本次新增）：调度器 19 项（`managed_budget_test.go` 7、`managed_timing_test.go` 7、`managed_usage_test.go` 5），存储层 9 项（`worker_budget_test.go` 6、`worker_usage_test.go` 3），`TestBodyValidators` 扩充；Rust 补丁测试 2 项，宿主不带特性 52 项、带特性 60 项。

**反向验证**（2026-12-23，每组都是基线通过 → 逐条破坏 → 对应用例失败 → 按原字节恢复 → 全部通过）：补丁 0002 的测试 4 条；宿主 60 项 13 条；TGW 侧预算闸门 12 条、计时与对账 12 条。其中两条暴露了用例缺口并已补：停止之后不再回应预扣（假宿主脚本在读线程里同步执行，等待要放单独的 goroutine）、预扣重放读回的余额。

**过程中发现并修掉的问题**。

1. 闸门的注册表原是两个函数内的 `static`，互不相干，闸门永远读到空（由补丁的反向验证找出）。
2. `TestManagedHandshakeTimeout` 偶发失败：它用 `waitTask` 等宿主侧的「收到 start」，而那不是任务状态通知；改用轮询的 `waitHost`。
3. 假宿主脚本不区分启动模式：续作模式发 `session` 会被正确地判成协议错误（是测试的问题，脚本改为按 `start.mode` 握手）。
4. 未核实的一代曾把用量写进轮次累计（由新增的存储层测试找出）。
5. 旧发行包的宿主不发 `model.reserve`，新调度器会把每次调用判成「没有预扣」：发行包必须与调度器同版本重建。

**发行包**（`third_party/openworker/dist/`，不入库；2026-12-23 重建，宿主带 `tgw-single-attempt,tgw-request-gate`，发布门禁确认两个特性已启用）：

| 文件 | 字节 | SHA-256 |
| --- | --- | --- |
| `tgw-openworker.exe` | 33,117,696 | `b7ae85b1e94555038b3752a3f782f415fa52a7c377692ccd03998b26461e1f23` |
| `openworker-harness.exe` | 37,405,696 | `abf18432dcb9bc7ea1b7f052050bc6f0da1e6f79a719e2b61a384e67e7d69a76` |

**仓库检查**（2026-12-23，Windows Server 2022 amd64；先 `. .\.local\env.ps1`，`TEMP`、`TMP` 设成完整路径）。`scripts/check.ps1 -WithDrill` 退出码 0：gofmt、vet、`go test`（`tgw/internal/scheduler` 128.659s、`tgw/internal/store` 44.880s、`tgw/tests/drill` 1076.240s、`tgw/tests/integration` 142.841s 等全部 `ok`）、看板 lint、Prettier、组件测试（21 个文件 150 项）。

**清单核对**：`python -B specs/006-openworker-execution/checklists/verify.py` 的输出是「006 静态核对通过：19 条 FR，11 条 SC，16 项任务（未完成 8），205 处本地文件链接，7 个回归锚点，6 份归档。未执行产品验收。」。

**跳过与失败项**：没有跳过项。`tests/drill/v2_real_test.go` 仍按既有规则跳过（要设置 `TGW_T163_*`）。

**遗留与边界**。

- 真实引擎上只验证了 `inference` 一种用途；两次以上推理带工具回传、收尾摘要、压缩要等 T506 及以后回填契约 9.2。
- 追加预算只到存储层与调度器测试；HTTP 端点与解除 `budget` 等待属于 T507。
- 重启恢复时停在待核对的一代，使用者确认采用下界或取消的动作属于 T507。
- 计时只改受管路径；非受管 agent 的超时是 002 的既有行为。

**下一条可恢复命令**：`scripts/check.ps1 -WithDrill`（仓库根，先 `. .\.local\env.ps1`，`TEMP`、`TMP` 设成完整路径；受管演练要求 `dist/` 与调度器同版本）。

### T505 · 双向管道与进程树（2026-12-22，完成）

**对应**：契约第 1 至 3 节与第 8 节；FR-504、FR-510、FR-512、FR-519 里与进程、会话和收尾有关的部分。

**与成功标准的关系**：本任务不闭合任何一条 SC，只提供它们的前置。Phase 2 注记要求「用正式进程重放 Phase 1，覆盖 SC-502、SC-503、SC-508 的受管路径」，T505 交付的是其中的进程与协议一段：

| SC | T505 已验证的部分 | 还差的部分（属于谁） |
| --- | --- | --- |
| SC-502 | 每次模型调用都能按执行编号找到（`calls.task_run_id`）；重试用新的执行编号，两代的调用各归自己（`TestV4DrillManagedProviderFailure`）；503、断流、429 下引擎对同一次请求额外重发 0 次 | 「同一任务两次推理、中间一次工具回传」要等应用工具（T506）；「用量等于网关记录之和」是 T505b |
| SC-503 | 覆盖前等待时，另一任务可以占用唯一执行位（`TestManagedSuspendOnInteraction`） | 并发决定只生效一次、回答后原会话继续、回调先于事件的关联——T506、T507 |
| SC-508 | 未接通的授权路径一律关闭：`tool.request` 得到 `unsupported`，`model.reserve` 得不到许可；Key 明文不进帧、事件、运行记录与任务表 | 穿越、链接、跨项目与合成标记的完整用例——T506、T506a |

这些 SC 的原始断言行与实测值在各自的闭合任务里回写，这里不代填。

**完成条件与证据**：「按契约第 1 至 3 节实现双向管道与进程树，覆盖串号、丢帧、截断、重复终帧、长 stderr 和阻塞取消」。六类异常各有用例，并逐个改坏实现确认对应用例失败（见下方「反向验证」）。

**提交**（从旧到新，工作树无差异）：

| 提交 | 内容 |
| --- | --- |
| `d1053c0` | 契约第 8 节实施细则；`internal/workerproto`（协议编解码）；`taskexec` 的双向管道进程 |
| `6b7275c` | 迁移 011 的五张 `worker_*` 表与存储操作 |
| `406d9a6` | 调度器的受管执行路径：协议端点、裁决、收尾事务 |
| `a85e14b` | Rust 宿主 `--run` |
| `8aff2cc` | 等待连接不能被普通的「继续」跳过（409）；续接前核对网关地址 |
| `1bd7ea0` | 六条真实演练；契约 8.4 的实测回填与新增 8.5 |
| `e1dee5c` | 守约的宿主按 cancel 收尾时记 `concluded`，不记 `aborted` |
| `e3dbc35` | 诊断溢出的判据收成一条；进程回收时的脱敏用例 |
| `34f27df` | 关闭的路径（预算闸门、工具执行）的调度器用例 |
| `2cb0124` | 订正契约 8.4；回填 quickstart 的验证命令 |
| `13d1cd5` | 演练断言重试用新的执行编号、调用按执行编号归属（SC-502 的前置） |
| `68d04a4` | 本记录与勾选 |
| （本记录之后的下一个提交） | 契约 8.4 里 7 个指向代码的相对链接少了目录层级；改用 `checklists/verify.py` 核对后修正 |

**实现**。

- **协议**（[internal/workerproto](../../internal/workerproto/)，4 个文件 1328 行）：封套的严格解码——拒绝重复的 JSON 键与未知顶层字段，核对版本、`runId`、`generation`；`Tracker` 核对对端序号（跳号、回退、同序号不同内容都是协议错误；同序号同字节的重复帧丢弃）；`LineReader` 逐行限长 1 MiB，区分「对端关闭」与「截断」。协议的 14 种帧都有 body 校验。
- **进程**（[internal/taskexec/pipe.go](../../internal/taskexec/pipe.go)）：标准输入与标准输出是协议管道，标准错误只写诊断（每行限 4096 字节、累计 256 KiB、溢出留标记）；始终有人读标准错误，子进程狂写也不会卡住；终止整棵进程树。
- **调度器**（`internal/scheduler/managed*.go`，1668 行）：`serve` 在独立 goroutine 里跑完一代（握手 30 秒计时，宿主发 `progress{wait}` 时暂停），只把「可以裁决」作为事件递交给循环。裁决是纯函数 `judgeManaged`，顺序按契约第 3 节：停止原因 → 不确定（进核对）→ 待办 → 完成 → 额度 → 其余安全失败。收尾在同一个事务里完成任务迁移、执行记录、用量累计与 `worker_*` 的收尾记录。
- **宿主**（[tools/openworker-bridge/src](../../tools/openworker-bridge/src/)，6 个文件 2558 行）：`proto.rs` 同一套封套规则；`handshake.rs` 读 `start` 发 `ready`；`drive.rs` 主循环把引擎的事件与 TGW 的帧放在同一个 `select` 里，等模型的任何时候都能收到 `cancel`；`engine.rs` 接入 SDK。退出码：`completed / cancelled / interrupted` 为 0，`failed` 为 3，协议错误为 4 且不发终帧。

**用正式进程重放 Phase 1**。[tests/drill/v4_managed_run_test.go](../../tests/drill/v4_managed_run_test.go)：真实 TGW 进程启动发行包里的宿主，宿主内嵌的引擎经 TGW 的网关打到[脚本化假上游](../../tests/drill/owfake_test.go)。每条用独立的数据目录与端口，发行包不在时跳过。

| 用例 | 实测 |
| --- | --- |
| `TestV4DrillManagedRunCompleted` | 提交到 `done` 用时 4.4 秒；调用记录带执行编号；假上游没看到运行编号头、没收到应用工具；`worker_events` 恰好 5 条；模型的输出在进度里恰好出现 1 次 |
| `TestV4DrillManagedSuspendOnQuestion` | 模型调用 `ask_user` 后，宿主发 `end{interrupted}`、退出码 0；任务 `paused`、细因 `question`；等待连接指向第 1 代 |
| `TestV4DrillManagedUnknownToolName` | 模型输出不在工具列表里的调用名（`app__write`）：引擎把它当普通工具调用带回结果，不产生 `tool.request`，任务 `done` |
| `TestV4DrillManagedPlainResumeRejected` | 有待办时「继续」返回 409 `pending_decision_required`；任务仍 `paused`，没有第 2 代 |
| `TestV4DrillManagedEndpointChanged` | 换端口重启后「继续」：任务停在待核对，原因里有新旧两个地址；没有新宿主、没有新的模型请求 |
| `TestV4DrillManagedProviderFailure` | 503、断流：每次执行恰好打上游 1 次，失败后按 002 自动重试一次（第 2 代 `continue` 模式，发续作提示），任务 `done`；429：网关下架该上游，任务 `waiting_quota`，上游 1 次，不起第 2 代 |

**单元测试**（数量用 `go test -list` 在提交 `2cb0124` 的工作树上数出；Rust 的 41 项见下）。

| 范围 | 数量 | 命令 |
| --- | --- | --- |
| 调度器的受管路径 | 21 项 | `go test ./internal/scheduler/ -run TestManaged` |
| 协议编解码 | 11 项 | `go test ./internal/workerproto/` |
| 管道进程 | 8 项 | `go test ./internal/taskexec/` |
| 存储层（迁移 011、等待连接） | 2 项 | `go test ./internal/store/ -run 'TestMigration011\|TestWorkerWait'` |
| Rust 宿主 | 41 项 | `cargo test --locked --release --features tgw-single-attempt --offline --target-dir <宿主 target>`；封套 13、握手 4、主循环 10、引擎投影 3，加原有的 11 |

Rust 的 41 项在 2026-12-22 连跑 12 次全过，宿主工程自己的文件里没有编译警告（上游快照 `openworker-runtime` 有 4 条，不改动快照）。主循环里决定类的用例用应答式对端：看到宿主的 `interaction` 之后用它的实际序号回 `decision`。预先把帧写进管道的旧写法有竞态（`interaction` 之前有几条 `progress` 取决于引擎事件何时到达），8 次里 7 次失败。

**反向验证**（2026-12-22，提交 `2cb0124` 的工作树；之后的 `13d1cd5` 只给演练加了断言，被改坏的生产代码没有变）。逐个改坏 TGW 一侧的实现，确认对应用例失败，再还原（脚本只还原自己改的文件，并断言还原后与开始前一致）。17 条全部失败（符合预期），还原后工作树与开始前一致。

| 完成条件里的异常 | 改坏的地方 | 失败的用例 |
| --- | --- | --- |
| 串号 | `Decode` 不核对 `runId`；不核对 `generation` | `TestManagedWrongRunID`；`TestManagedWrongGeneration` |
| 丢帧 | `Tracker.Accept` 放过跳号；放过同序号不同内容 | `TestManagedSeqGap`；`TestManagedConflictingFrame` |
| 截断 | `LineReader` 把截断当成正常关闭 | `TestManagedTruncatedFrame` |
| 重复终帧 | 终帧之后的帧不核对；收尾宽限期里不读宿主写的帧 | `TestManagedDuplicateEndFrame`；`TestManagedCancelSlowWrapUp` |
| 长 stderr | 超限不留溢出标记；两处写入点各去掉脱敏 | `TestStartPipeLongStderrDoesNotBlock`；`TestManagedStderrRecorded`、`TestManagedStderrMaskedBeforeSettle` |
| 阻塞取消 | 不发 `cancel` 就终止；宽限期满也不终止进程树；慢收尾记成 `aborted` | `TestManagedBlockingCancel`；`TestManagedCancelSlowWrapUp` |
| 关闭的路径（8.4） | 预算闸门回 `allowed:true`；工具请求回 `ok:true`；请求号不查重 | `TestManagedClosedPathsStayClosed`（T505b 接通预扣后改名并收窄为 `TestManagedToolRequestStaysClosed`，只剩 `tool.request`）；`TestManagedRepeatedRequestIsProtocolError` |
| 终帧的可信度 | 终帧带别的会话也采纳 | `TestManagedEndWithForeignSession` |

前两轮反向验证里有六条「改坏之后仍然通过」，逐条查过，分三类。**用例缺口**（三条，已补）：同序号不同内容、慢收尾、进程回收时的脱敏——分别是上面的 `TestManagedConflictingFrame`、`TestManagedCancelSlowWrapUp`、`TestManagedStderrMaskedBeforeSettle`。**改坏点选得不对**（两条）：把取消宽限期改成 0，和把「同序号不同内容」的那一支当成跳号；结论由表中正确的改坏点给出。**被改的那行本来不影响结果**（一条）：`drainStderr` 里的 `overflow` 与「累计写入量超过上限」是同一个谓词，已把冗余去掉（提交 `e3dbc35`）。另有一条（收尾事务不写诊断）查清是有意的重复写入：进程回收时写一次，收尾时与任务迁移同一个事务再写一次作为兜底，注释已写明。

**过程中发现并修掉的问题**（都由反向验证或真实演练找出）。

1. **文本进度重复**。引擎的 `Message` 事件是合并后的助手消息，与逐段的 `TextDelta` 内容相同；两种都映射会让同一段文本在事件里出现两次。只映射 `TextDelta`（真实演练发现）。
2. **普通的「继续」能跳过待办**。有待办的受管任务被「继续」后回到排队，而调度器每轮都因为等待连接不启动它，任务无声地停在排队中。现在返回 409（真实演练发现）。
3. **待核对被漏掉**。「有没有等待连接」原来只看代次是否为空；待核对不带代次，于是可以被「继续」，放回排队后又被地址核对拦下。判据改成 `wait_reason` 非空（写端口变化的用例时发现）。
4. **守约的宿主被记成「被终止」**。裁决的「停止原因优先」一支不看有没有收到终帧，一律记 `aborted`、细因写「调度器终止」；宿主在收尾宽限期之内自己发终帧并退出的情形也被这样记，与 `settle_state` 的定义不符（反向验证发现）。
5. **测试夹具的占位会话**。守约的假宿主回取消终帧时带的是占位会话，被 TGW 正确地拒绝；所有「守约宿主被取消或暂停」的用例实际测到的都是「终帧被拒、进程被终止」，没有一条覆盖「守约收尾被采纳」（同上）。
6. **进程回收那次脱敏没有用例守**。诊断在进程回收时写一次、收尾时再写一次；把前一处改成不脱敏，所有用例仍然通过（后一处把值盖了回去）。TGW 恰好在两步之间被杀，库里会留下 Key 明文。实现本来就脱敏，补了不依赖时序的用例（同上）。
7. **契约写了不存在的测试**。8.4 写「两端都有测试」：宿主侧没有实现，TGW 侧只有协议库的 body 校验，调度器的应答路径没有用例发过这两种帧。已补用例并订正契约（核对文档引用时发现）。

**发行包**（`third_party/openworker/dist/`，不入库；2026-12-22 从提交 `a85e14b` 的宿主源码重建，之后的提交没有再改 Rust 源码）。

| 产物 | 字节 | SHA-256 |
| --- | --- | --- |
| `tgw-openworker.exe`（宿主） | 33,027,584 | `e100534cb331cc1e707a4eb2e43543c4a0d1c2234d4d2c6113d3620d6a20abc0` |
| `openworker-harness.exe`（runner） | 37,405,696 | `dcceb53c52b992c2c19258d65f2a53f8fcf6939097d17e017dd0aadb15421911` |

与 `dist/openworker-manifest.json` 一致；`--version` 与 `--self-test` 的退出码都是 0，`--self-test` 报的 runner 摘要就是上表。runner 与 T505a 的相同（缓存命中，3 秒）；宿主重链接 860 秒。宿主比 T505a 时大 724,480 字节（多了协议循环与两个依赖）。发布门禁输出「openworker-runtime 已启用 tgw-single-attempt」。

**仓库检查**（2026-12-22，Windows Server 2022 amd64，Go 1.26.11；先 `. .\.local\env.ps1`，`TEMP`、`TMP` 设成完整路径）。命令与退出码：

| 命令 | 结果 |
| --- | --- |
| `scripts/check.ps1 -WithDrill`（提交 `2cb0124`） | **`exit=0`，全部通过**：gofmt 无输出、`go vet`、全部 Go 包、看板 lint、Prettier（「All matched files use Prettier code style」）、看板 21 个文件 150 项。日志里没有 `FAIL` 或 `panic` |
| `go test -count=1 -timeout 25m ./tests/drill/ ./tests/integration/`（同一个提交，不用缓存） | `tests/drill` **1051.772 秒**、`tests/integration` **128.487 秒**，`exit=0`。演练包共 39 条、集成 118 条，含受管的 7 条 |
| `go test ./tests/drill/ -run TestV4DrillManagedProviderFailure -count=1`（提交 `13d1cd5` 的工作树） | 通过，14.26 秒（新增的执行编号断言） |

说明三点。其一，同一天更早的一轮 `check.ps1 -WithDrill` 是 `exit=1`，只有 gofmt 一项不过：它列出 `tests\drill\v4_managed_run_test.go`。原因是工作副本里这个文件被编辑器存成了 CRLF——内容与提交逐字节相同（去掉 CR 后 23807 字节，与 HEAD 的 blob 相同），只是行尾；转回 LF 后重跑即上表的结果。**那一轮的日志没有保留**（两次运行写到了同一个路径，被后一轮覆盖），`exit=1` 这一点只有当时的会话输出为证，上表的日志是重跑之后的。其二，上表第一行里 `tests/drill` 显示的是 `(cached)`，所以另跑了第二行：演练是这个任务最核心的证据，要在最终的提交上真实跑一次，不靠推理认定缓存有效。其三，第二行跑在 `13d1cd5` 之前，所以该提交新增的断言另跑了一次（第三行）；这次只跑了那一个用例，没有重跑整包。

**清单核对**：`python -B specs/006-openworker-execution/checklists/verify.py` 的输出是「006 静态核对通过：19 条 FR，11 条 SC，16 项任务（未完成 9），195 处本地文件链接，7 个回归锚点，6 份归档。未执行产品验收。」，退出码 0。第一次跑是退出码 1：契约 8.4 里有 7 个指向代码的相对链接失效——文件在 `contracts/` 子目录里，到仓库根要三层，我写成了两层。之前的核对脚本是从上一级目录解析的，把坏链接报成了有效；`tasks.md` 里的同类链接层级是对的。以后核对链接以这个脚本为准。

**跳过与失败项**：没有跳过项——发行包在，受管的 7 条演练都实际运行；`tests/drill/v2_real_test.go` 仍按既有规则跳过（要 `TGW_T163_*`，动它之前要先问使用者，本任务没有动）。失败项是「过程中发现并修掉的问题」里的七条，都已修并有回归用例。

**遗留与边界**。

- 关闭的路径：TGW 对 `model.reserve` 回 `allowed:false`、对 `tool.request` 回 `unsupported`；宿主不注册应用工具，也不发送这两种帧。接通在 T505b（预算）与 T506（工具）。
- `decision` 只接通了 `suspend`：TGW 对每一条 `interaction` 都挂起；`approve_once / deny / answer / cancel` 宿主侧已实现并有单元测试，TGW 侧的命令在 T507。
- 等待中的任务释放执行位（FR-510）在单元用例里验证（`TestManagedSuspendOnInteraction`：挂起期间另一个任务被启动）；混合新旧 agent 的完整场景（SC-505）属于 T508。
- 五个强杀窗口（契约第 4 节）属于 T508。本任务只验证了「终帧之前 TGW 终止进程树」与「收尾宽限期」两处。
- `worker_interactions / worker_actions / worker_reservations / worker_decisions / worker_effects` 五张表还没有建，在各自任务里另加迁移。

**环境**：Windows Server 2022 Standard 10.0.20348 amd64；Rust `1.96.0 (ac68faa20 2026-05-25)`、cargo `1.96.0`、MinGW-w64 GCC 8.1.0；Go 1.26.11；上游提交 `5cc16c23c8dd9f196f26d341b825fac956fc9e7a`，补丁 `0001-tgw-single-attempt.patch`（`83357623a382…`）。证据位置（不入库）：`D:\tmp\tgw-ow-build\out\` 下的 `t505-host-test.log`（Rust 41 项）、`t505-negative.log`（反向验证 17 条）、`check-t505.log`（仓库检查）、`drill-t505-final.log`（演练与集成的强制重跑），反向验证脚本 `t505-negative.py`。

**下一条可恢复命令**：`scripts/check.ps1 -WithDrill`（仓库根，先 `. .\.local\env.ps1`，`TEMP`、`TMP` 设成完整路径）。

### T504a · FR-142 重试运行期间持续让路（2026-12-20，完成）

**完成条件与证据**：运行中持续让路（`TestV2DrillFR142YieldPersistsDuringRetry`）、多级释放（同演练的「H 暂停后 B 解除让路」一段）、重启（`TestV2DrillFR142YieldPersistsAcrossRestart`）、SC-111 复跑（121.95 秒）都有实测证据，两条新演练在修复前的 `78ef15b` 上都失败、修复后都通过。

**对应**：002 FR-142、FR-141、SC-111；006 SC-505 的前置。

**规格与代码的偏差**。规格（002 `data-model.md` 3.1、3.3、第 5 节）早已写明阻塞集合含 `running`、`quota_blocked` 跨重试运行保留，代码有四处不符：

1. `applyTransition` 在 `queued → running` 时清零 `quota_blocked`。
2. `blockingSet` 不收 `running`。
3. `yield_pause_done` 从不清零（3.3 节要求随本次额度阻塞解除清零）。
4. 让路判断没有排除已停用 agent 的任务。

后果：阻塞任务一启动，低优先级任务就被解除让路并启动；阻塞任务再次受阻时它又回到让路中，最终状态看起来正常，所以只断言最终状态的测试发现不了。

**修复**：`internal/store/tasks.go`（启动时保留标记、终态清零两个标记、`writeTransition` 写回 `yield_pause_done`）、`internal/scheduler/yield.go`（`blockingSet` 收 `running` 与 `TaskView.AgentDisabled`、`applyYield` 喂入停用状态）。

**先失败、后通过的断言**（修复前先改旧断言确认它失败）：

| 测试 | 修复前 | 修复后 |
| --- | --- | --- |
| `scheduler.TestBlockingSetMembership`（改写：带标记的 `running` 纳入，`[1 2 3]`） | 失败，得到 `[1 2 9]` | 通过 |
| `scheduler.TestYieldPersistsWhileBlockerRuns`（新增） | 失败，3 个任务应让路而未被改动 | 通过 |
| `scheduler.TestYieldRunningWithoutFlagNeverBlocks`（新增） | 失败 | 通过 |
| `store.TestQuotaBlockedKeptWhileRetrying`（新增） | —（该测试在修复后才写入） | 通过 |
| `store.TestTransitionQuotaAndRetry`（补充升级标记终态清零） | 失败，`YieldPauseDone:true` | 通过 |

**演练**：`tests/drill/v2_fr142_test.go` 的 `TestV2DrillFR142YieldPersistsDuringRetry`。真实 `tgw.exe` 进程 + `fakeagent`，真实时钟，演练重试间隔 60 秒。命令（仓库根，`GOFLAGS=-p=1`，因内存受限用单编译协程，见下）：`go test -p 1 -count=1 -v -timeout 20m -run TestV2DrillFR142YieldPersistsDuringRetry ./tests/drill/`

| 代码 | 结果 | 耗时 |
| --- | --- | --- |
| 修复前（`78ef15b`，独立工作树，只拷入演练文件） | **失败**：`v2_fr142_test.go:128: H 重试并再次受阻后，B 不应被启动：state=yielding runs=1` | 60.83 秒 |
| 修复后（工作区） | **通过**：`H 运行期间触发 10 次重新调度，B 启动增量 0；H 暂停后 B 解除让路并启动` | 152.74 秒 |

演练覆盖的四段：H 重试并再次受阻后 B 启动 0 次；H 真正运行期间 10 次重新调度后 B 仍为 `yielding`、启动增量 0；H 手动暂停后 B 解除让路并恰好启动 1 次；H 继续后完成，A 解除让路后续接原会话、恰好两次执行（`yielded` + 续接 `success`）。

**重启演练**：`TestV2DrillFR142YieldPersistsAcrossRestart`（同一文件）。布局与上面相同：A 占住唯一额度、H 受阻、B 让路、A 被让路暂停、额度清掉、H 真正运行——此时强杀 `tgw.exe` 并在同一数据目录、同一端口重启。断言：重启后直到 H 完成，B 始终让路、启动 0 次；H 被强杀的那条执行记录补写 `restart`，之后恰好一次续接执行并成功，不消耗自动或手动重试；H 完成后 B 才启动，A 解除让路后续接完成。

| 代码 | 结果 | 耗时 |
| --- | --- | --- |
| 修复前（`78ef15b`，独立工作树，只拷入演练文件） | **失败**：`H 重试并再次受阻后，B 不应被启动：state=yielding runs=1` | 60.78 秒 |
| 修复后 | **通过**：`H 带阻塞标记运行中重启 TGW，恢复后观察到 148 次 H 排队或运行，B 启动增量 0；H 完成后 B 才启动` | 181.15 秒 |

**其余已跑**：`go test -p 1 -count=1 ./internal/store/ ./internal/scheduler/`（通过）、`./tests/integration/`（通过，108.65 秒）。

**SC-111 复跑**（T504a 修复后，2026-12-20）。命令同上，`-run 'TestV2DrillSC111HighPriorityYieldsLowFiveRounds|TestV2DrillSC112NoYieldWithoutPressure|TestV2DrillSC113YieldTimeNotCountedAsQuotaWait|TestV2DrillSC110WaitAndFinishUnattended'`，四个演练全部通过，共 334.256 秒。

| 演练 | 结果 | 耗时 | 修复前的历史记录 |
| --- | --- | --- | --- |
| `TestV2DrillSC111HighPriorityYieldsLowFiveRounds` | `SC-111 实测通过：5 对高/低优先级任务共耗时 2m2s；全部自动完成「高优先级受阻 → 暂停运行中的低优先级 → 高优先级完成 → 低优先级自动恢复并续接原会话」` | 121.95 秒 | 121.96 秒 |
| `TestV2DrillSC110WaitAndFinishUnattended` | `进入等待额度后 60 秒自动恢复并完成（共 2 次执行），全程无人工介入` | 60.42 秒 | 60.46 秒 |
| `TestV2DrillSC113YieldTimeNotCountedAsQuotaWait` | `让路 13.02 小时后解除并经历等待额度检查，waitQuotaMs=60001ms（上限 12h），未被判失败并最终完成` | 120.63 秒 | — |
| `TestV2DrillSC112NoYieldWithoutPressure` | `高、中、低各 10 个共 30 个任务全部完成，没有一个进入让路中` | 2.94 秒 | 零让路 |

**完整验证**（2026-12-21，工作区含 T504a 修复与迁移 009）。`scripts/check.ps1 -WithDrill` 六步全部通过、退出码 0。因上一次 `tests/drill` 命中缓存，另跑一次不带缓存的全量演练：`GOFLAGS=-p=1 go test -p 1 -count=1 -v -timeout 20m ./tests/drill/`，`ok tgw/tests/drill 927.886s`，退出码 0；顶层测试 35 个，27 通过、0 失败、3 个按预期跳过（`TestV2DrillRealScan`、`TestV2DrillRealClaudeCode`、`TestV2DrillRealCodex`，需 `TGW_T163_*` 才运行，消耗真实额度，不作通过依据）。其中两条新演练 152.88 秒、181.16 秒，`TestV2DrillSC111HighPriorityYieldsLowFiveRounds` 122.11 秒。原始输出留在本机 `D:\tmp\tgw-ow-build\out\drill-all.log`（不入库）。

SC-111 的耗时与修复前的历史记录只差 0.01 秒：修复没有改变这条演练的行为，只补上了它原先漏掉的窗口。

**仓库检查**：`scripts/check.ps1 -WithDrill`（仓库对调度器改动的规定验证；`GOFLAGS=-p=1`）**全部通过**——gofmt、vet、26 个 Go 包的测试（含 `tests/drill` 全部演练）、看板 lint、Prettier、看板测试（21 个文件、144 个用例）。

第一次运行报「检查未通过」，原因不在代码：启动时刚用追加方式写入的重启演练还没有 `gofmt`，`gofmt -l` 列出了它。那次我还把输出截成最后 60 行，失败那一步的输出没有留下。格式化后重跑通过，输出逐行完整落盘。

**002 两份清单已同步**：`checklists/requirements.md` 的 FR-142（`[x]`）与 SC-111（`[x] 通过（2026-12-20 复验）`）、`checklists/architecture.md` 的「v0.4 复核补充」。清单里引用的测试名已逐个 `grep` 核对存在，无一含 `t.Skip`。

**仍然缺的**：

- `check.ps1 -WithDrill` 通过的那次，`tests/drill` 的结果是缓存命中（上一轮已通过），演练的原始 `SC-` 行没有随这次输出留存。下面「证据位置」里的演练输出来自单独运行的点名演练；全部演练不带缓存的完整输出另跑一次留档（见记录末尾）。

**环境**：Windows Server 2022 Standard 10.0.20348 amd64，Go 1.26.11。物理内存 32 GB，可用提交内存 1.3–3.8 GB。**构建偏离**：内存不足使默认并行编译失败（`VirtualAlloc … errno=1455`），Go 一律加 `-p 1`；演练的 `TestMain` 自行调用 `go build`，靠环境变量 `GOFLAGS=-p=1` 约束，仓库脚本未改。

**证据位置**（不入库）：`D:\tmp\tgw-ow-build\out\` 下的 `drill-fr142.log`（修复后）、`drill-fr142-prefix.log`（修复前）、`drill-fr142-restart.log`（修复后）、`drill-fr142-restart-prefix.log`（修复前）、`drill-sc-yield.log`（SC-110 到 SC-113 复跑）。

### T504 · 迁移 010（2026-12-21，迁移部分；原编号 009，合并 v0.3 后顺延）

T504 依赖 T503。这份迁移的内容只取决于已定稿的数据模型，先行交付并单独提交；受管 kind 的接口与规则在 T503 通过后完成，见下一节。

**改动**：`internal/store/migrations/010_openworker_kind.sql`、`internal/model/task.go`（`KindOpenWorker`，`Valid()` 接受它；`SupportsSubagent()` 仍只有 Claude Code）。

**做法与规格的修订**（[plan.md 第 5 节](plan.md)、[data-model.md 第 4 节](data-model.md)）：不重建 `agent_profiles`，改为换列。实测在外键开启的事务里 `DROP` 被引用的父表不报错，却会触发全部级联动作（`agent_tiers` 清空、`projects` 与 `task_drafts` 的引用置空）。也不在事务外关外键：迁移经连接池执行，`PRAGMA foreign_keys` 只作用于拿到的那条连接。

**证据**：`store.TestMigration010WidensAgentKind`（`internal/store/migrate010_test.go`）。测试把库退回到只差这一份迁移的结构，登记两种 agent（各带主配置，其中一个另有子组档）、一个项目和两个引用它们的草稿，记下所有表的全部行与自增序列，关闭后重新打开触发迁移，再逐项断言 data-model.md 第 4 节的五条：

| 断言 | 实测 |
| --- | --- |
| `agent_profiles` 的行与各列值（含密文）、自增序列 | 与升级前逐行相同；新建行的编号是原最大值加 1（4）；`AgentKeySecret` 仍能解密 |
| `agent_tiers`、`projects.default_agent_id`、`task_drafts.agent_id` | 行数与引用相同 |
| `openworker` 被接受；5 种非法输入仍被拒绝 | 通过（未知 kind、超限的 `max_run_ms` 与 `max_concurrent`、重名） |
| 外键动作 | 删除 Key 时 `key_id` 置空；直接 `DELETE FROM agent_profiles` 时 `agent_tiers` 级联删除、两个引用置空 |
| `PRAGMA foreign_keys` 为 1，`foreign_key_check` 零违规 | 通过 |

旧草稿的 `execution` 读出为 `null`。命令：`GOFLAGS=-p=1 go test -p 1 -count=1 ./internal/store/ ./internal/scheduler/ ./internal/model/`，全部通过；`scripts/check.ps1 -WithDrill` 六步全过（见 T504a 的完整验证）。

**编号顺延（2026-12-21）**：这份迁移最初编号 009 并已提交（`ac23bcf`）。随后 v0.3 分支把健康判定的改动（含 `009_member_runtime.sql`）合并进 v0.4（`f9eaaba`），目录里出现两份 009。迁移按文件名排序与登记，两份都会执行、互不覆盖，数据库不受影响；但同一个编号用两次破坏了「编号单调递增」的约定。v0.3 的先入主线，这一份改名 `010_openworker_kind.sql`，两份迁移互不相干（一份建 `member_runtime` 表，一份换 `agent_profiles.kind` 的列）。

**已知副作用**：换列后 `kind` 排到 `agent_profiles` 的最后一列。仓库对这张表的查询都用显式列名，不依赖列的顺序。这张表目前没有索引和触发器；将来加的话，再次换列前要先 `DROP INDEX`。

### T504 · 受管 kind、单主组、扫描与风险确认（2026-12-21，完成；真实启用在 T505a 交付发行包后复验）

**勾选时间线**。接口、规则与缺件路径先于组件交付（提交 `0f2ca86`），当时不勾选：任务的补充说明写明「T504 在组件尚未交付时允许用测试清单验证缺件和迁移，**真实启用须在 T505a 自检通过后复验」，而受管宿主 `tgw-openworker.exe` 由 T505a 交付。2026-12-21 T505a 交付发行包后做了复验（见下方「真实启用复验」），本项随之勾选。前面的实现、设计要点与证据记录的是复验之前的部分。

**对应**：FR-501、FR-502；契约第 5 节「受管种类的登记与启用」、第 7 节「宿主的自检入口」。

**规格的补全**（规格先于实现）。原来的规格没有给出发行清单的格式和自检入口的输出格式，实现无依据：

- [plan.md 第 2 节](plan.md)增加「发行清单的格式」：`tgw.exe` 同目录的 `openworker-manifest.json`，含 `protocol`、`engineVersion`、`bridgeVersion`、`upstreamCommit`、`files`（两个可执行文件的 SHA-256）、`capabilities`。
- [契约第 7 节](contracts/execution.md)新增自检入口 `--version` 与 `--self-test` 的输出格式、60 秒限时，以及 `ok / missing / incompatible / failed` 的判定顺序。
- 契约第 5 节补「受管种类的登记与启用」：`managed` 字段、`ackManagedRisk: true`、各条 422/409 的码、受管种类不必带 `exePath`。

**实现**。

| 文件 | 内容 |
| --- | --- |
| `internal/agent/managed.go`（新，363 行） | 清单解析、摘要核对、`--version` / `--self-test`、判定顺序。`Discover(ctx, baseDir)` |
| `internal/agent/managed_test.go`（新，315 行） | 8 组单元测试 |
| `internal/admin/agents.go` | scan 忽略 `paths` 并返回 `managed`；视图加 `managed`；登记取包内路径；启用要风险确认与自检；受管种类拒绝命令模板与子组 |
| `internal/store/agents.go` | `CreateAgent` 保证「一个库一份受管引擎」与「受管种类不带命令模板」；`UpdateAgent` 同理；两个新的哨兵错误 |
| `internal/admin/api.go` | `ManagedDir`（测试里替换；默认 `tgw.exe` 所在目录） |
| `tools/fakemanagedhost/main.go`（新） | 受管宿主的测试替身，按契约第 7 节实现两个入口 |
| `tests/integration/v4_managed_*_test.go`（新） | 6 个集成用例，走真实 HTTP 往返 |

**设计要点**：

- 受管种类**不进** `agent.Kinds()` 登记表，所以 `Scan` 不会按名字在 PATH 或扫描目录里找到同名程序（`TestManagedNotInScanRegistry` 断言）。
- 自检结果**不落库**：每次读取现算，包换了结果就跟着变（`TestManagedNotCached`、集成用例里改 runner 后 GET 立即变 `missing`）。
- 传给自检子进程的环境去掉 `OPENWORKER_*`——宿主只从同目录找 runner（`TestManagedEnvDropsOpenWorkerVars`）。
- 子组由现有的 `SupportsSubagent()` 拒绝，对 `openworker` 返回 false，不用新增代码。

**证据**。

| 验证 | 结果 |
| --- | --- |
| 单元 `agent` 包 | 8 组全过：`ok`；`missing` 8 种（缺三个文件各一、清单缺摘要、摘要格式错、缺字段、宿主被换、runner 被换）；`incompatible` 3 种（协议版本、版本不一致、能力不一致）；`failed` 6 种（进程起不来、非零退出、输出非 JSON、self-test 失败、runner 摘要不符、超时）；不缓存；环境变量 |
| 反向验证 | 破坏实现里的三处检查（摘要核对、协议比较、runner 摘要比较），恰好对应的 4 个子用例失败，恢复后全过 |
| 集成 | `TestV4ManagedScan`、`SelfTestStates`、`Register`、`Patch`、`Enable`、`DisableReuse` 6 个全过：scan 不受 `paths` 与诱饵目录影响；登记取包内路径、重复登记 409、命令模板 422；启用缺 `ackUnattended` / 自检失败 / 缺 `ackManagedRisk` 分别 422 且不留痕迹；成功后 Key 只绑主组（`assertInvariant`）；停用后重新启用仍要风险确认 |
| 仓库检查 | `scripts/check.ps1`（`GOFLAGS=-p=1`）全部通过：gofmt、vet、25 个 Go 包（集成 154.4 秒、`agent` 15.1 秒、`store` 13.6 秒、`scheduler` 17.4 秒）、看板 21 个文件 150 项 |

**旧库升级**：迁移 010 已单独提交并验证（见上面的「迁移 010」记录，`store.TestMigration010WidensAgentKind`）。

**流程中发现的两个问题**（都改在规格与实现里）：

1. `scanAgents` 最初用 `Reason` 是否为空来判断「包里有没有引擎」，而缺件时 `Reason` 恰好非空，`managed` 永远不会为 `null`。加了 `Present` 字段区分「没有引擎」与「引擎坏了」。
2. 契约写「`exePath` 由 TGW 从包里取，请求体里的值被忽略」，没有说清不带行不行；实现要求必带，测试按「不必给」写。改为受管种类不必带，契约同步。

**真实启用复验**（2026-12-21，T505a 交付发行包后）。新增端到端演练 [tests/drill/v4_managed_test.go](../../tests/drill/v4_managed_test.go) 的 `TestV4DrillManagedRealPackage`：把构建出的 `tgw.exe` 与 `third_party/openworker/dist/` 的三个文件复制进独立目录，从那里另起一个真实 TGW 进程（自己的数据目录与端口），宿主是真的 `tgw-openworker.exe`，`--self-test` 真的启动 runner 做握手。发行包不在时跳过，在的时候缺件或自检不为 `ok` 即失败。

| 步骤 | 实测 |
| --- | --- |
| 发现 | 扫描返回 `managed`：`selfTest=ok`、版本 `0.1.0-beta.7`、协议 1、能力 `application_callbacks`，与发行清单逐项一致；`found` 里没有 `openworker` |
| 登记 | 不带 `exePath`，201；重复登记 409 `managed_already_registered` |
| 启用 | 缺 `ackManagedRisk` → 422 `managed_risk_ack_required`，不留痕迹（未启用、无 Key）；齐备 → 200，Key 只绑主组（无子组） |
| 重启 | 同目录、同数据目录重启后仍启用，自检仍 `ok` |
| 包坏了 | runner 被换成 8 个字节 → 自检 `missing`；停用后启用 → 422 `managed_self_test_failed`；换回原文件 → 启用 200 |

用时 11.29 秒，通过。反向验证：把发行清单里 runner 的摘要改成全 0，演练在第一步失败（「真实发行包的自检应 ok，实测 missing：openworker-harness.exe 的 SHA-256 与发行清单不符：清单 0000000000000000…，实际 dcceb53c52b992c2c…」）；恢复后通过。TGW 侧的代码在复验中没有改动。

**遗留**：

- 看板页面：`Agents.tsx` 展示 `managed` 与风险确认在 T510 的范围里，本任务没有动前端。

**环境**：Windows Server 2022 amd64，Go 1.26.11。日志在 `D:\tmp\tgw-ow-build\out\check-v04-t504.log`（不入库）。

### T505a · 固定快照、清单、补丁与自有桥接工程（2026-12-21，完成）

**对应**：方案第 2 节；SC-501、SC-502、SC-509 的前置。

**完成条件与证据**：「按方案第 2 节导入固定快照、清单、补丁和自有桥接工程，双 release 加 strip，锁定构建、自检、许可与哈希可复核」。最终命令见 [quickstart.md 第 2 节的回填](quickstart.md)。

**源码**（提交 `9f2ef62`）。`third_party/openworker/`：

| 路径 | 内容 |
| --- | --- |
| `upstream/harness/` | 上游提交 `5cc16c23c8dd9f196f26d341b825fac956fc9e7a` 的整个 `harness/`，1123 个文件、50.6 MB，未裁剪 |
| `LICENSE` | 上游根许可（MIT），1066 字节 |
| `manifest.json` | URL、提交、许可、每个文件的 SHA-256、补丁及其摘要、打补丁后三个文件的摘要。`treeDigest` = `779256068c0817084665596403d113077d9ef427c1cd308aafcbb5280a722b7a`（每行 `<摘要> *<相对路径>`，按路径排序） |
| `patches/0001-tgw-single-attempt.patch` | 2607 字节，SHA-256 `83357623…654ab`，与 Phase 1 用的同一份 |
| `licenses-supplement/` | 11 个没附许可文件的依赖的许可全文，来源在 [SOURCES.md](../../third_party/openworker/licenses-supplement/SOURCES.md) |

**原文与上游逐字节相同的三重核对**：暂存区的 1123 个 blob 与上游提交 `git ls-tree` 的 blob 按内容（SHA-256）逐个比较，0 个不符；`manifest.json` 的 1123 个摘要与磁盘一致；`scripts/openworker-build.ps1 -VerifyOnly` 报「文件 1123 个，不符 0 个，多余 0 个；git 跟踪 1123 个文件」。

**行尾的更正（本任务中犯过并改正的错）**。首次导入是在 `core.autocrlf=true` 的检出上 `git archive` 的，1116 个文本文件成了 CRLF。仓库的 `.gitattributes` 规定 `* text=auto eol=lf`，入库再检出会变回 LF——那样清单摘要对不上，`include_str!` 嵌进二进制的资源（`store-postgres/src/schema.sql`、`runtime/src/contracts/compaction.json` 等）也与构建时不同，产物哈希无法从仓库复核。改正：用 `git -c core.autocrlf=false archive` 重新导出，逐文件与 `git ls-tree` 的 blob 比对（1123 个全同），重写 `manifest.json`。从 CRLF 副本建出的 runner（37,405,696 字节，`bbbd90a3…`）作废，记录在此备查。**导出上游原文必须带 `-c core.autocrlf=false`**（已写进 [third_party/openworker/README.md](../../third_party/openworker/README.md) 与本机说明）。

**桥接工程**（提交 `bd9c569`，`build.rs` 与版本解析在随后的提交里）：`tools/openworker-bridge/`，包名 `tgw-openworker`、版本 0.4.0。以相对路径引用 `third_party/openworker/build/harness/` 里的 `openworker-sdk` 与 `openworker-runtime`（合成副本，不入库）；自己的 `Cargo.lock` 已提交（364 个包）。本任务只实现[契约第 7 节](contracts/execution.md)的两个自检入口，受管进程协议由 T505 实现：

| 入口 | 实测（发行包里的 `tgw-openworker.exe`） |
| --- | --- |
| `--version` | `{"protocol":1,"engineVersion":"0.1.0-beta.7","bridgeVersion":"0.4.0","capabilities":["application_callbacks"]}`，退出码 0 |
| `--self-test` | `{"ok":true,"runner":"dcceb53c…1911"}`，退出码 0，用时 0.45 秒（真的启动 runner 做了一次握手后关闭） |
| `--self-test`，同目录没有 runner | `{"ok":false,"runner":"","message":"找不到同目录的 runner …openworker-harness.exe：系统找不到指定的文件。 (os error 2)"}`，退出码 1 |
| 不带参数、未知参数 | stderr 打印用法，退出码 2 |

`engineVersion` 由 `build.rs` 在构建期从上游 workspace 清单的 `[workspace.package]` 读出、经 `rustc-env` 写进二进制——不手写常量，运行时也不依赖环境变量（第一版在运行时读 `TGW_SDK_VERSION`，TGW 启动自检时不设它，报成了 `unknown`；已改）。

**构建**。命令是规格规定的 `cargo build --locked --release -j 1`，宿主追加 `--features tgw-single-attempt`，两个 target 目录分开（宿主与 runner 是两个 workspace，依赖闭包不同：锁文件里 361 个同名包中 100 个版本不同）。Rust `1.96.0-x86_64-pc-windows-gnu`，MinGW-w64 GCC 8.1.0，**未用低内存参数**（`codegen-units` 是默认值）。

| 产物 | 大小 | SHA-256 | strip |
| --- | --- | --- | --- |
| `openworker-harness.exe`（runner） | 37,405,696 | `dcceb53c52b992c2c19258d65f2a53f8fcf6939097d17e017dd0aadb15421911` | 是（上游 `[profile.release]`） |
| `tgw-openworker.exe`（宿主） | 32,303,104 | `cf5f7df6a23b57e606acb3c3df55a633c37912d0c272a1a6d23b94eb1416736d` | 是（工程自己的 `[profile.release]`） |

合计 66.5 MB，与方案第 1 节「合计约 70 MB」的估算相符；runner 与 2026-12-18 实测记录的 37.4 MB 相同（当时的 29.2 MB 是低内存构建）。`dist/openworker-manifest.json`（UTF-8、无 BOM、LF、409 字节）记这两个摘要，已复核与文件一致。

**哈希每次构建不同，不是字节级可复现**。同一份源码、同一条命令，runner 两次构建的摘要不同（`1c4479bf…` 对 `dcceb53c…`，大小相同）。原因是 GNU ld 默认在 PE 头写入真实链接时间戳（两次分别是 12:24 与 12:09 UTC）。用最小 C 程序复证：默认两次链接摘要不同，加 `-Wl,--no-insert-timestamp` 后相同。规格命令不含这个选项，本任务不改命令；**发行哈希以 `dist/openworker-manifest.json` 与上表为准**，复核办法是核对包内文件与清单的摘要（TGW 的自检正是这么做的），不是重新构建后比对。要做字节级可复现构建时，在 `openworker-build.ps1` 里给两个构建追加该链接选项并重验。

**发布门禁**。`scripts/openworker-build.ps1` 在出 `dist/` 之前，用 `cargo metadata --locked --filter-platform x86_64-pc-windows-gnu --features tgw-single-attempt` 解析宿主的依赖图，要求 `openworker-runtime` 的特性集里有 `tgw-single-attempt`，否则拒绝生成发行清单（quickstart：「禁止把正式开关关闭的构建装入发布包」）。实测输出 `发布门禁：openworker-runtime 已启用 tgw-single-attempt`。特性只需在宿主打开：模型循环在宿主进程内运行（`Harness::builder().start()` → `Backend::embedded` → `Runtime::open_with_registry`），runner 只以 `direct-supervisor` 身份监管工具进程（`runtime/src/direct.rs`）。

**测试**。

| 验证 | 结果 |
| --- | --- |
| `cargo test --locked --release --features tgw-single-attempt`（宿主工程） | **11 项全过**：`clip_*` 3 项（500 字符截断按字符不按字节）、`protocol_and_capabilities_match_the_contract`、`runner_path_is_next_to_the_host`、`engine_version_is_compiled_in_from_the_sdk_manifest`、`version_from_normalizes_whitespace_and_missing`、`sdk_version::tests::*` 4 项 |
| `TestV4DrillManagedRealPackage`（新增演练，真实 TGW 进程 + 真实发行包） | **通过**，11.29 秒：发现（自检 `ok`，版本、协议、能力与清单一致）、受管种类不在扫描结果里、登记不必带 `exePath`、重复登记 409、缺风险确认 422 且不留痕迹、启用成功且 Key 只绑主组、重启后仍启用、runner 被换后自检 `missing`、自检失败时启用 422 `managed_self_test_failed`、包修好后恢复 |
| 反向验证 | 把清单里 runner 的摘要改成全 0 后，演练在第一步失败：「真实发行包的自检应 ok，实测 missing：openworker-harness.exe 的 SHA-256 与发行清单不符」；恢复后通过，两个摘要与文件一致 |
| 发行包不在时 | 演练跳过（`没有发行包（缺 tgw-openworker.exe）；先运行 scripts/openworker-build.ps1。跳过`），其余演练照常 |

`cargo test` 加 `--release` 并复用宿主的 target 目录：dev profile 要把整棵依赖树再编一遍（约 40 分钟、2 GB 磁盘），本机磁盘与内存都紧。`--locked` 与 `--features` 与规格一致。

**许可**（`scripts/openworker-licenses.ps1`）。范围是真正链接进两个可执行文件的 crate：`cargo tree --locked --target x86_64-pc-windows-gnu`，runner 315 个包、宿主 305 个，去重后 423 个（含上游 workspace 的 9 个成员）。锁文件里其余包属于上游 workspace 的其他成员（桌面端、参考服务、示例），不进发行包。生成 `licenses/openworker/` 415 个许可文件（4.5 MB；上游 9 个成员共用一份 MIT 全文）并并入 [THIRD_PARTY_NOTICES.md](../../THIRD_PARTY_NOTICES.md)。许可分布（按 `Cargo.toml` 的 `license` 字段）：`MIT OR Apache-2.0` 198、`MIT` 75（含上游 9 个成员）、`Apache-2.0 OR MIT` 41、`Unicode-3.0` 29、`Apache-2.0` 14，其余 20 种共 66 个。

11 个 crate 发布时没附许可文件：`agent-client-protocol`、`agent-client-protocol-derive`、`agent-client-protocol-schema`、`opentelemetry`、`opentelemetry-http`、`opentelemetry-otlp`、`opentelemetry-proto`、`opentelemetry_sdk`、`uuid-simd`、`vsimd`、`winapi-x86_64-pc-windows-gnu`。按各自 `Cargo.toml` 声明的许可，从对应上游仓库的提交取回全文（提交号取自 crate 的 `.cargo_vcs_info.json`；`winapi-x86_64-pc-windows-gnu` 没有这个文件，取仓库默认分支 HEAD 的许可文件）。

**过程中的四次失败**（三次是构建环境的偶发问题，一次是设计缺陷，都已处理）：

1. 两次 `os error 32`（`failed to remove …rcgu.o`、`dlltool: cannot delete ws2_32.dlls00041.o: Permission denied`）：防护服务短暂锁住新生成的目标文件。原样重试。
2. 脚本里的变量名 `$host` 是 PowerShell 的只读自动变量，赋值报 `Cannot overwrite variable Host`。改名 `$hostBin`。
3. 第一版 `--version` 在运行时读环境变量 `TGW_SDK_VERSION`，而 TGW 启动自检时不设它，报成 `engineVersion: "unknown"`。改为由 `build.rs` 在构建期从上游 workspace 清单读出版本写进二进制。
4. 第一版脚本每次都整目录重写 `build/harness/`，cargo 据 mtime 把 `openworker-*` 全部重编并重新 LTO 链接，一次白费约 25 分钟。改为先在 `build/staging/` 合成、核对摘要，再逐文件同步，只写内容变了的文件（实测「写入 0 个，删除 0 个」）。

**遗留**：

- 受管进程协议（双向管道、进程树）与「单次生成、辅助请求许可、乱序」的桥接测试属于 T505、T505b。
- 干净机器启动、冷启动耗时、并发内存属于 T512。
- 仓库检查（本记录提交时的工作树，含发行包）：`scripts/check.ps1 -WithDrill` 全部通过——gofmt、vet、25 个 Go 包（含 `tests/drill` 1028.4 秒与 `tests/integration` 133.2 秒）、看板 lint/Prettier/21 个文件 150 项（98.1 秒）。

**环境**：Windows Server 2022 Standard 10.0.20348 amd64，Rust `1.96.0 (ac68faa20 2026-05-25)`，cargo `1.96.0`，Go 1.26.11。证据位置（不入库）：`D:\tmp\tgw-ow-build\out\ow-release-build3.log`、`ow-runner-build.log`、`ow-host-build.log`、`ow-bridge-test.log`、`ow-licenses.log`、`drill-v4-managed.log`、`drill-v4-managed-neg.log`、`check-t505a.log`。

### T503 · SDK 事件与应用回调的关联门（2026-12-21，完成）

**对应**：契约第 4 节「应用回调放行条件」；FR-511、SC-508 的前置。

**完成条件与证据**：「按契约第 4 节验证事件与回调乱序关联、待批重启换 runId、拒绝、取消、选项回答和脱敏，缺映射执行 0 次」。八项都有实测，逐项见下表。

**验证程序**。历史桥接程序忽略 `ToolContext`，按到达顺序批准，证明不了执行前关联。新增 `ow-corr.exe`：在归档 bridge 包里加的第二个 bin，由[关联门补丁](research/probe/patches/0003-corr-gate.patch)引入（清单加一个 `rusqlite` 直接依赖、锁文件里 `ow-bridge` 条目加一行、新增 `src/bin/corr.rs`；补丁 42,807 字节、1001 行，其中 `corr.rs` 976 行。补丁在归档原件上 `git apply --check`、`apply`、`--reverse --check` 三步通过；去掉本机 `git apply` 在仓库外裸文件上写出的 CR 后与应用结果逐字节相同）。`rusqlite` 本来就是 `harness-sdk` 的依赖，`--locked` 仍成立。构建命令与 T501 相同的低内存参数，用时 10 分 24 秒；产物 25,846,784 字节（SHA-256 `ED38685E9AB4DACEA10E618C11CB8A165F413F97E390A266C78D65C6684E6C9A`）。设计见[复现说明的 T503 一节](research/probe/README.md)，要点：

- 决定**之前**记下「已决定的调用」：SDK 交互号 →（当时的 turn、规范化参数）。记录在前、投递在后。
- 独立的事件消费者只读打开会话库，从 `tool_started` 建立 `(session, turn, call_id) → 交互号`。这是唯一带交互号的可信来源：SDK 的 `RunEvent::ToolStarted` 不带它（`session.rs:242-254`），而 `tool_started` 在回调派发之前就已落库（`runtime.rs:5237` 先 `save` 再执行）。
- 回调用 `ToolContext` 的联合键查表：映射恰好一条、交互号是已决定的那个、决定时的 turn 就是现在的 turn、工具名相符（`app__read` 对 `app.read`）、事件里的参数 / 决定时的参数 / 回调带来的参数三份规范化后相同、这个调用键没放行过，才执行。回调先到时暂存并限时补读（5 秒），不阻塞消费者。

**运行方式**：`ow-corr.exe` 直连回环假上游（关联门与网关无关），`pwsh -NoProfile -File run-corr.ps1 -Scenarios base,delayed,nomapping,tamper,replay,cross-turn,reused-id,multi,crash,resume,cancel,deny,question -Port 19770`（脚本不入库）。每场景独立的进程、状态目录、工作目录与假上游；`crash` 与 `resume` 共用状态、工作目录和同一个不重启的假上游。

| 场景 | 注入 | 终态 | 映射 / 决定 / 放行 / 执行 | 证明的事 |
| --- | --- | --- | --- | --- |
| `base` | 无 | `Completed` | 4 / 4 / 4 / 4 | 正常路径：每次执行前都对上了 `tool_started` 与决定 |
| `delayed` | 消费者推迟 60 秒 | `Completed` | 4 / 4 / 4 / 4 | 回调先到：四次都是第一次判定 `Retry`、自己补读后放行（各 `attempts=2`、`waited_ms=2`） |
| `nomapping` | 不建映射 | `Failed` | 0 / 1 / 0 / **0** | 等满时限（215 次尝试、5017 毫秒）后执行 0 次，本轮结束 |
| `tamper` | 回调参数被换 | `Failed` | 1 / 1 / 0 / **0** | 参数冲突：执行 0 次，本轮结束 |
| `replay` | 同一调用键再过一次门 | `Completed` | 4 / 4 / 4 / **4** | 4 次重复回调全被拒（`duplicate_callback`），执行体没有多跑 |
| `cross-turn` | 第二回合读同一个文件 | `Completed` | 2 / 2 / 2 / 2 | 不同 turn、不同 callId、相同工具与参数：各对各的映射（事件 17 与 43），第二次没有命中第一次的许可 |
| `reused-id` | 第二回合复用 callId | `Failed` | 1 / 1 / 1 / 1 | 引擎在授权前拒绝（见下） |
| `multi` | 一个回合两次调用 | `Completed` | 2 / 2 / 2 / 2 | 各自独立关联（事件 17 与 22） |
| `crash` → `resume` | 等覆盖的批准时 `exit 23` | `Interrupted` | 3 / 1 / 1 / **1** | 见下 |
| `cancel` | 待办不答直接取消 | — | 0 / 0 / 0 / **0** | 引擎 `tool_started=0`、`tool_finished=0`、`turn_cancelling=1` |
| `deny` | 拒绝 | `Completed` | 0 / 0 / 0 / **0** | 引擎 `tool_finished{executed:false, result.denied:true}`；`tool_started=0` |
| `question` | 模型先提问 | `Completed` | 4 / 4 / 4 / 4 | 按给定选项回答（两个选项里的第一个）后继续，四次工具各放行一次 |

**正常路径的逐次记录**（`base` 的 `gateLog`）：每次都是 `decision` → `mapped` → `joined` → `released`。批准时的参数摘要与 `tool_started` 事件里的参数摘要逐次相同（`b16333f7…`、`07c11fce…`、`cc14c70d…`、`c4cd57b9…`），事件编号 17、29、41、53 与会话库的 `tool_started` 行一致，工具名由 `app__read` 对到 `app.read`。`delayed` 场景用时 60.94 秒——末尾是在等睡着的消费者醒来，回调本身 2 毫秒就放行了。

**待批重启换 runId**。`crash` 段读到覆盖 `summary.md` 的审批时不答复，保存待办的引用后 `exit 23`，不走正常关闭；此时假上游 3 次、两次读已执行、覆盖未执行。`resume` 段是**新进程**，用同一个状态目录、同一个假上游续接：

| 项 | 实测 |
| --- | --- |
| 运行号 | 前段 `corr-crash`，后段 `corr-resume`，不同 |
| turn | `…e81ea615`，前后相同 |
| 保存的待办 | `i_…c0264628`（`app__overwrite`）；续接后 `resume()` 直接返回 `Interrupted`，待办里是同一个交互号 |
| 恢复 | `turn_recovered{automatic_replay:false, outcome_unknown_count:0}`；假上游没有重发初始任务（后段只多了 1 次请求） |
| 决定与执行 | 只决定保存的那一个，`interaction_resolved` 里覆盖那一步只有 1 条；`tool_started`、`tool_finished` 各 1 条 |
| 文件 | `summary.md` 由 12 字节的旧版本变为 45 字节，回执带 `previous_bytes:12`；续接进程重新读入了会话库的历史映射（映射 3），放行的只有覆盖 |
| 终态 | `Interrupted`——后续回读的审批按设计留着不答 |

**引擎拒绝重复的 callId**（`reused-id`）。第二回合的模型输出复用第一回合的 `callId` 时，引擎记 `provider_error{category:invalid_response, retryable:false}`、第二回合 `turn_completed{status:failed}`，没有中断，到不了执行路径。来源是 `model.rs:1430` 的 `validate_new_call_ids`：模型输出的调用号与保留上下文里任何一条调用相同即拒绝，注释写明「不把重复的号解释为重试许可」。复现说明原先要求「复用不同 turn 的 callId」，在固定源码上无法构造，改为用 `cross-turn` 验证「不按名称或相同参数挑许可」；[契约第 1 节](contracts/execution.md)与第 4 节已按实测修订。

**两条写回契约的引擎约束**：

1. 关联门拒绝不能用 `ToolFailure`。那是「工具跑了但没做成」的声明，引擎会把原因回给模型并继续本轮，终态仍是 `Completed`。首次实现用 `ToolFailure` 时实测：参数冲突注入 4 次，引擎记 4 条 `tool_finished{executed:true, isError:true}` 后报 `Completed`。改为未声明的失败后，引擎直接结束本轮、不再发模型请求（`tamper`：假上游 1 次、`tool_finished=0`）。
2. `tool_finished.executed` 只表示「调用获得过批准」（`response != "deny"`，`runtime.rs:4971`），不表示宿主真的执行了。工具是否执行只认宿主自己的回执。

**脱敏**。关联程序 stdout 共 73 帧（十三个场景）加 60 秒延迟那次的 7 帧，用 [check-secrets.py](research/probe/check-secrets.py) 扫描未命中（检查器本次增加了对 `corr-` 前缀的支持与自测）。另对六组运行目录（`run-corr7`、`run-corr8`、`run-direct`、`run-bridge-inj`、`run-bridge-v2`、`run`）下的 527 个文件、14.8 MB 做字节扫描，范围包括桥接输出、stderr、摘要、引擎会话库与 TGW 数据目录，形态为 `bearer`、`authorization`、`sk-…`、`api_key`、占位 Key 的字面值。唯一命中是 `state-deny/runtime.sqlite3` 里两处英文单词 `authorization`——引擎拒绝时回给模型的固定提示语（"…not new instructions or authorization. Do not retry this action…"），不是凭据或请求头。`gateLog` 只含调用键、尝试次数、等待毫秒与参数摘要，不含参数正文。

**过程中的三次假结果**（都由运行脚本的缺陷造成，与关联门无关，已修并写进复现说明）：

- `Stop-Proc` 取错了属性名，假上游没被停掉。Windows 上第二个进程绑同一端口不报错，之后每个请求被哪个进程接并不确定；十一个场景全打到了第一个假上游的脚本上（脚本早已走完），结果是清一色的 `Failed`。给假上游加了 `GET /__info`，运行脚本在启动前查端口上有没有监听者、启动后核对应答的是新进程。
- 重放注入最初写成了「执行体多跑几遍」，测不到关联门。改为同一个调用键再过一次门。
- 事件消费者被推迟后，主循环仍在决定之后补读日志，回调并没有先到。改为延迟模式下主循环不补读。

**遗留**：强杀（不是 `exit 23` 自行退出）后的行为属于 T508；五个崩溃窗口只验证了「等批准」一处。关联门是验证用的，正式桥接（T505）按同一规则实现并复用这些场景。

**环境**：与 T501 相同；`ow-corr.exe` 与 `openworker-harness.exe`（`2934F265…E62E2`）配合运行。两项构建偏离（`codegen-units=1`、宿主与 runner 依赖版本不同）同 T501。

**证据位置**（不入库）：`D:\tmp\tgw-ow-build\run-corr7\out\` 下的 `summary-<场景>.json`、`corr-<场景>.stdout.ndjson`、`corr-<场景>.stderr.log`，各场景的 `state-<场景>\runtime.sqlite3`，`state-crash\pending-interruption.json`；60 秒延迟那次在 `run-corr8\out\`；`out\run-corr7.log`、`out\check-secrets-corr7.log`、`out\check-secrets-corr8.log`、`out\corr-build.log`。

### T501 · 固定源码、双 release 构建与无工具回环（2026-12-20 首次构建，2026-12-21 补齐 strip，完成）

**对应**：SC-501、SC-502 的前置。

**源码**。按[复现说明](research/probe/README.md)从批准的上游固定提交 `5cc16c23c8dd9f196f26d341b825fac956fc9e7a` 导出**完整** `harness/`（使用者 2026-12-20 决定入库范围是完整原文）：1123 个文件，逐文件 SHA-256 清单的摘要 `d78b24d90652f98017b179fd060f38b8e916c202878096c85913e55eb89eab34`。六个归档文件还原后的摘要与复现说明的表逐项相同，全部 LF、无 BOM。[单次尝试补丁](research/probe/patches/0001-tgw-single-attempt.patch)在副本根 `git apply --check -p1` 通过后应用，`--reverse --check` 也通过（应用的内容与补丁完全一致）。构建区 `D:\tmp\tgw-ow-build\`，不在 `.research-scratch` 里，未执行调研目录内的程序。

**依赖闭包与历史记录不同**。完整 `harness/Cargo.lock` 有 438 个包，归档的宿主锁文件（`loop`、`bridge`）各 391 个，两者只有 259 个 `(name, version, source)` 三元组相同，**129 个包版本不同**（如 `tokio 1.54.2` 对 `1.54.1`、`hyper 1.13.1` 对 `1.11.1`）。原因：宿主工程是独立 workspace，归档的锁文件是历史探针里脱离上游 lock 重新解析的，比上游新。实测记录第 2 节写的「419 个包与上游共同的逐项相同」针对的是裁剪到 10 个成员的旧快照，对完整 `harness/` 不成立。**宿主与 runner 因此不共用同一个依赖闭包**；使用者 2026-12-20 决定宿主按归档锁文件原样构建，正式桥接工程（T505a）须自己生成并提交锁文件、与 runner 共用一套。

**构建**。Rust `1.96.0-x86_64-pc-windows-gnu`，MinGW-w64 GCC 8.1.0，`-j 1`。

| 产物 | 大小 | SHA-256 | 用时 | strip |
| --- | --- | --- | --- | --- |
strip 的判定依据是 PE 头：调试目录为空、COFF 符号表的指针与计数都是 0。

| 产物 | 大小 | SHA-256 | 用时 | strip |
| --- | --- | --- | --- | --- |
| `openworker-harness.exe`（runner） | 29,223,936 | `2934F265C021630E42C34A495A612EF9E01655935A19EAA302F48031191E62E2` | 41 分 57 秒 | 是 |
| `ow-loop.exe`（宿主，无工具），首次构建 | 48,861,696 | `7A71F73E530299C170E2DE605B4B1226842027B9EB040CB8220472C1DB87A551` | 41 分 47 秒 | **否**，见下方第 2 项 |
| `ow-loop.exe`（宿主，无工具），应用补丁 0002 后重建 | 25,622,528 | `8AE7D696BB5B198D6CD0BA4C5FAE1C5A832E704713288066E4081936756ECF9D` | 10 分 13 秒 | 是 |
| `ow-bridge.exe`（宿主，对照组） | 25,779,200 | `30B6A26793ABCD884F2C639C47B9F66E4D9BF977E32BBF2EF7DA82BB1F874580` | 40 分 34 秒 | 是 |
| `ow-bridge.exe`（实验组，打开 `tgw-single-attempt`） | 25,779,200 | `8153FED435180E151F6D1C8A584D47DA479FDC868B7D1BA6EAAD2D59276892AC` | — | 是 |

**两项偏离，上述哈希不能作为发行哈希**（第 2 项已由补丁 0002 消除）：

1. **构建命令不是规格规定的**。plan 第 2 节要求 `cargo build --locked --release`；本机内存被防护服务占用，默认并行编译以 `memory allocation of 81920 bytes failed` 失败，改用 `-j 1 --config 'profile.release.codegen-units=1'`。`--locked` 仍固定依赖版本与校验和，但代码生成单元数改变了产物：runner 因此是 29.2 MB，历史记录（按规格命令）是 37.4 MB。T505a 的正式产物须等内存充足时按原命令重建。
2. **`ow-loop.exe` 没有 strip**。归档的 [loop 清单](research/probe/reference/loop/Cargo.toml.txt)缺少 `[profile.release]`（`lto = "thin"`、`strip = true`），而 [bridge 清单](research/probe/reference/bridge/Cargo.toml.txt)有。`loop` 是独立 workspace，不继承上游 profile，所以首次构建是无 LTO、无 strip 的默认 release，比带工具的桥接还大 23 MB，不满足方案第 2 节「都必须 release 加 strip」。已由下文的补丁消除。

**无工具回环**（命令：`pwsh -NoProfile -File run-loop.ps1`，脚本在 `D:\tmp\tgw-ow-build\`，不入库；`ow-loop.exe` 直连回环假上游，脚本是仓库里的 [script-loop.json](research/probe/fake/script-loop.json)）：

```text
退出码=0  用时=0.67s
STATUS=Completed
FINAL=Some("ping-42")
DELTA_COUNT=1
SHUTDOWN_OK
假上游请求数 = 1
```

五项判定（退出码 0、Completed、最终文本 `ping-42`、关闭标志、恰好 1 次调用）全部成立。这是 T501 第一次有原运行输出留档（此前只有工作日志）。stderr 为空；stdout 与调用摘要里没有凭据形态；引擎状态目录（`model-connections.sqlite` 等）里没有一次性测试 Key 的明文（`Credentials::memory_only()` 不落盘）。一次性测试 Key 由脚本在内存里生成，未写入任何文件。

**补救**（已完成）：新增 [loop 的 release profile 补丁](research/probe/patches/0002-loop-release-profile.patch)，给 `loop/Cargo.toml` 补 `[profile.release]`（`lto = "thin"`、`strip = true`）。归档原件不动、摘要表不变。补丁 355 字节、LF、无 BOM，在「归档原件还原出的 `loop/Cargo.toml`」上 `git apply --check -p1` 与 `--reverse --check` 都通过。[复现说明](research/probe/README.md)第 1 节已补上这一步，并记下 `git apply` 在 `core.autocrlf=true` 的机器上会对仓库外的裸文件写出 CRLF 的坑。

**重建**（2026-12-21）。把 `loop/Cargo.toml` 恢复成归档原件（摘要与上表相同）后，在副本根依次执行 `git apply --check -p1`、`git apply -p1`、`git apply --reverse --check -p1`，三步都通过。应用后的清单 457 字节、SHA-256 `3ADA7E197F0950F996E737B7E03CD695843D81F62D7CDCDF91A8DA484AAF59BE`。首次应用时本机 `core.autocrlf=true` 让 `git apply` 写出了 CRLF（475 字节），当时用 `grep -c $'\r'` 检查得 0 个 CR，这个读数是假的（Git Bash 里它对纯 LF 文件也报行数）；2026-12-21 按字节核对后转回 LF，用 LF 的清单重新执行构建：`Finished release in 1.92s`，cargo 按指纹判定清单内容未变、不重编，产物仍是 25,622,528 字节、`8AE7D696…ECF9D`——行尾不影响产物，此前用 CRLF 清单构建出的那个可执行文件与它逐字节相同。构建命令同上（低内存参数），依赖已在 `hosts-target` 里，只重编 `ow-loop` 本体与 LTO 链接，用时 10 分 13 秒。产物 25,622,528 字节，比首次构建小 23.2 MB，调试目录为空、COFF 符号表指针与计数都是 0。

**用新产物重跑回环**（命令同上，`-Port 19411 -Tag loop2`）：

```text
退出码=0  用时=0.54s
STATUS=Completed
FINAL=Some("ping-42")
SHUTDOWN_OK
假上游请求数 = 1
```

五项判定全部成立。stderr 为空。原始输出在 `D:\tmp\tgw-ow-build\out\run-loop2.log` 与 `run\out\loop2.*`。

**环境**：Windows Server 2022 Standard 10.0.20348 amd64，Rust `1.96.0 (ac68faa20 2026-05-25)`，cargo `1.96.0 (30a34c682 2026-05-25)`，Python 3.12。物理内存 32 GB，可用提交内存 1.2–3.8 GB。

**证据位置**（不入库）：`D:\tmp\tgw-ow-build\out\runner-lowmem.log`、`out\loop.log`、`out\bridge.log`、`out\build-loop2.log`、`out\run-loop.log`、`out\run-loop2.log`；`D:\tmp\tgw-ow-build\run\out\loop.stdout.log`、`loop.calls.json`、`loop2.stdout.log`、`loop2.calls.json`。

### T502 · 经真实 TGW 的工具往返、用量对账与原生预算（2026-12-20 主链路与预算，2026-12-21 故障注入对比，完成）

**完成条件与证据**：「经真实 TGW 和假上游验证读两份、生成及回读，核对五次调用、补丁前后故障重发和 SDK 原生预算」。主链路与原生预算经真实 TGW（下文前两节）；补丁前后的故障重发用**直连假上游**隔离 SDK 的重发数（「故障注入对比」一节），另把同一组注入经 TGW 跑了一遍，观察网关内的行为。

**对应**：SC-502；SC-501 的前置。

**运行方式**。`pwsh -NoProfile -File run-bridge.ps1 -Scenarios run,budget -Keep -Root D:\tmp\tgw-ow-build\run-bridge-v2`（脚本不入库）。链路：`ow-bridge.exe`（内嵌引擎，归档的验证程序）→ `http://127.0.0.1:19500/v1`（真实的 TGW 测试实例）→ 回环假上游。TGW 用当前代码构建（工作区含迁移 009 与 T504a 的修复，`-ldflags '-s -w'`，29,214,208 字节，SHA-256 `816D49870376D960E8031A1EDA7FF8CE5A50DA43A70EB224E7CF8662AFE90F20`），独立数据目录、非 8787 的端口、`TGW_NO_BROWSER=1`，没有碰使用者正在运行的实例。经看板接口登记 OpenAI 协议的假上游、`fake-model` 组和只绑定该组的临时对外 Key；Key 明文只在脚本进程与子进程环境里，运行后从环境清除，未写入任何文件。

**正常链路 `run`**（[script-run.json](research/probe/fake/script-run.json)：读 `a.txt`、读 `b.txt`、新建 `summary.md`、回读、总结）。

| 核对项 | 实测 |
| --- | --- |
| 退出码 / 用时 / 终态 | 0 / 2.41 秒 / `Completed` |
| 假上游请求数 | 5，消息数依次 2、4、6、8、10，工具结果数依次 0、1、2、3、4 |
| 同体重复请求 | 0 |
| 网关调用（按 `taskRunId`） | 5 条，全部 `success`、HTTP 200、`attemptCount=1`、未切换，属于同一个执行编号 |
| 用量对账 | 网关记录合计输入 500、输出 100；引擎 `model_usage` 事件 5 次，合计输入 500、输出 100 |
| 引擎事件 | `model_request=5`、`model_retrying=0`、`provider_error=0`、`interaction_required=4`、`interaction_resolved=4`、`tool_started=4`、`tool_finished=4` |
| 工具调用 | `read a.txt`、`read b.txt`、`create summary.md`、`read summary.md` |
| 交付 | `summary.md` 45 字节（新建）；`a.txt` 6 字节、`b.txt` 5 字节，前后摘要不变 |

分步计时（桥接 stderr）：harness 就绪 0.21 秒，创建 agent 完成 0.63 秒，四次续跑各约 0.30 秒，引擎关闭 0.01 秒——与实测记录第 3 节「两个都是 release」的量级一致。

**SDK 原生预算 `budget`**（`BRIDGE_MAX_CALLS=1`，[script-budget.json](research/probe/fake/script-budget.json)）。假上游 2 次 = 1 次工作请求 + 1 次收尾摘要请求；引擎 `model_request=2`、`turn_budget_exceeded=1`（`reason=model_call_limit`、`modelCalls=1`、`summaryTokens=512`）、`tool_started=0`、`tool_finished=1`（未执行的那一次）；网关 2 条，用量 200 / 40，与引擎一致；`summary.md` 未创建。这复核了实测记录第 8 节的两条：引擎自带的步数上限在模型请求前生效，超限的工具不执行；预算耗尽时引擎另发一次不带工具的收尾摘要请求，这一次也经网关、也计入用量。

**假上游收到的运行头**：`has_run_header` 全部为假。网关不把 `X-TGW-Task-Run` 透传给上游，与实测记录第 10 节一致，符合既有设计；执行归属以网关调用记录的 `task_run_id` 为准。

**脱敏**：输出文件（摘要 JSON、桥接 stdout、各日志）按 `bearer`、`authorization`、`sk-…`、`api_key` 四种形态扫描，未命中。假上游的调用记录在脚本里只保留消息数、角色序列与工具结果数，不保留报文正文与请求头。

**故障注入对比**（2026-12-21）。按复现说明第 2 节「三种故障用独立假上游直连探针以隔离 SDK 重发数」：`ow-bridge.exe` 直接指向回环假上游的 `/v1`，不经 TGW。对照组是补丁已应用到源码、但特性关闭的构建；实验组显式打开 `tgw-single-attempt`。两种构建的哈希见 T501 的表。每个场景一个新进程、新状态目录、新工作目录，假上游重启（调用编号从 1 开始，与脚本对齐）。命令：`pwsh -NoProfile -File run-direct.ps1 -Port 19600`（脚本不入库）。

| 注入 | 构建 | 假上游请求数 | `model_request` | `model_retrying` | `attempts` | 终态 | 同体重发 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 429 | 对照组 | 6 | 6 | 1 | 6 | `Completed` | **1 次**（第 2 个请求与第 1 个的消息数相同，都带工具定义、没有工具结果） |
| 503 | 对照组 | 6 | 6 | 1 | 6 | `Completed` | **1 次** |
| 断流 | 对照组 | 6 | 6 | 1 | 6 | `Completed` | **1 次** |
| 429 | 实验组 | **1** | 1 | **0** | 1 | `Failed("failed")` | **0 次** |
| 503 | 实验组 | **1** | 1 | **0** | 1 | `Failed("failed")` | **0 次** |
| 断流 | 实验组 | **1** | 1 | **0** | 1 | `Failed("failed")` | **0 次** |

对照组重发成功后走完五步流程，`summary.md` 生成；实验组停在第一次失败，`summary.md` 不存在，`a.txt`、`b.txt` 不变。两种构建都在会话库里记下同一条 `provider_error`，分类与复现说明的预期一致：

| 注入 | `category` | `http_status` | `code` | `retryable` |
| --- | --- | --- | --- | --- |
| 429 | `rate_limit` | 429 | `rate_limit_exceeded` | true |
| 503 | `transient` | 503 | `server_error` | true |
| 断流 | `transport` | 无 | 无 | true |

**结论**：上游默认行为下，可重试的错误会让引擎对同一次生成再试一次；打开补丁后每组实际请求 1 次、额外重发 0 次。三种注入一致，进程退出码都是 0，终态取自 `RunResult` 而不是退出码，与契约第 3 节「SDK 报错文案及 HTTP 429 本身均不足以定性」一致。

**同一组注入经 TGW**（观察，不是本项的判定依据）。命令：`run-bridge.ps1 -Scenarios inj-429-plain,… -Port 19520 -Root D:\tmp\tgw-ow-build\run-bridge-inj`。第一次我误把这一组当作对照来跑，结果与直连不对称，原因是网关自己会改写上游状态：

- **429**：假上游回 429 后该上游被网关下架，引擎收到的是 503 `no_upstream_available`。对照组重试 1 次仍未恢复（网关 2 条：503、502），实验组 1 次（502）。假上游两种构建都只收到 1 次。
- **503**：对照组 `Completed`、假上游 6 次、1 次重试；实验组 `Failed`、1 次。对照组第 1 个请求被网关记为 502，重试到了脚本第 2 步才成功，所以之后一路走完。
- **断流**：两种构建都是 1 次、`Failed`、0 次重试。网关回 200 并在中途结束，流已经交给调用方，网关不切换也不重发。

也就是说经网关时，「引擎重发几次」与「上游被打到几次」是两件事，中间隔着网关的切换与下架规则。T505b 做请求前预扣时按这一事实设计：预扣点必须在引擎的请求边界，额度判定只看网关调用记录。

**脱敏**（两组）：直连那组桥接 stdout 共 36 帧，用 [check-secrets.py](research/probe/check-secrets.py) 扫描未命中；桥接 stderr、摘要 JSON、日志按 `bearer`、`authorization`、`sk-…`、`api_key`、占位 Key 的字面值扫描未命中。

**不在本任务**：TGW 请求前预算预扣（T505b）。

**环境**：Windows Server 2022 Standard 10.0.20348 amd64，Rust `1.96.0-x86_64-pc-windows-gnu`，Go 1.26.11，Python 3.12。构建产物见 T501 的表；与 T501 相同的两项偏离（构建命令含 `codegen-units=1`、宿主与 runner 依赖版本不同）适用于本次运行。

**证据位置**（不入库）：`D:\tmp\tgw-ow-build\run-bridge-v2\out\` 下的 `summary-run.json`、`summary-budget.json`、`bridge-run.stdout.ndjson`、`bridge-run.stderr.log`；TGW 数据目录 `run-bridge-v2\tgw-data-run\tgw.db`（`calls` 表 5 行）。故障注入：`run-direct\out\summary-<注入>-<构建>.json`、`bridge-<注入>-<构建>.stdout.ndjson`，各场景的 `state-<名>\runtime.sqlite3`；经 TGW 的那组在 `run-bridge-inj\out\`。
