# v0.5 验收矩阵

[主规格](../spec.md) · [调研](../research.md)　｜　状态：实施中（2026-12-27），**尚未验收**。下表定义应提交的证据；空白项均未执行。每份证据记录候选版本、系统与架构、运行入口、脱敏输入、复现命令、期望、实际结果和结论。配套 007 的验收见 [007 验收矩阵](../../007-desktop-continuity/checklists/requirements.md)。

| 验收项 | 用户故事 | 功能要求 | 优先级 | 必交证据 |
| --- | --- | --- | --- | --- |
| SC-701 | US1 | FR-701、FR-702、FR-703、FR-704 | P1 | 空目录浏览器与桌面操作记录、启用前推理计数、停用后三协议调用日志 |
| SC-702 | US1、US2 | FR-704、FR-705、FR-723 | P1 | 阶段一验证对话，阶段三补齐任务、计划、摘要与子 agent。合成标记扫描、调用归属、外联与凭据明文计数 |
| SC-703 | US1 | FR-704、FR-705 | P1 | 切换、中断、耗尽演练记录，并发争最后额度、重放与多扣计数 |
| SC-704 | US2、US4 | FR-706、FR-707、FR-708 | P1 | 阶段二先验即时、CLI 和立即运行，阶段三补齐批次和规范。重复提交 10 次的结果数、P95 计时、状态可见延迟 |
| SC-705 | US2 | FR-707、FR-708 | P1 | 一次性、周期、错过、重叠、编辑、暂停、夏令时、无效时区与强停记录，入队延迟、补跑与重叠计数 |
| SC-706 | US2 | FR-709 | P1 | 优先级与排队顺序矩阵、并发与上限、互斥、提权与暂停记录 |
| SC-707 | US2 | FR-710、FR-713 | P1 | 让路与恢复、重启与再次耗尽、自动重试、不确定结果计数 |
| SC-708 | US3 | FR-711、FR-712 | P1 | 决定有效性用例、两窗口、旧版本、撤权、越界与回答，写入与泄露计数 |
| SC-709 | US3 | FR-713、FR-714 | P1 | 各断点中止后的预算、父子并发争用、迟到回调、计时与文件核对，副作用与误恢复计数 |
| SC-710 | US4 | FR-715、FR-716 | P1 | 规范生成、修订、确认、拆分、四任务依赖场景、非法批次与跨项目计数 |
| SC-711 | US4 | FR-715、FR-717 | P1 | 三种验收、缺交付、报错、异常、漂移与退回，仅重检推理增量、返工轮次 |
| SC-712 | US5 | FR-718、FR-719 | P1 | 升级前后网关配置、存量 Key 调用、未过期窗口和历史调用对照。首次工作台零旧任务、旧号不误操作、CLI 退出码与新任务重启留存 |
| SC-713 | US5 | FR-701、FR-720 | P1 | 干净 Windows x64 启动与交付记录、中文字符路径、组件损坏、端口冲突、重复启动、退出重开与停用恢复 |
| SC-714 | US6 | FR-718、FR-719、FR-721 | P1（阶段四） | 旧组件零残留、旧任务零交接、网关库无任务副本、工作台独立启停及三协议回归 |
| SC-715 | US6 | FR-722 | P1（阶段四） | 补丁清单应用与基线差异、升级重放与冲突停止记录、随包许可清单 |
| SC-716 | US6 | FR-723 | P1（阶段四） | 出站请求记录、凭据标记扫描、工作台数据目录归属 |
| SC-717 | US1 | FR-701 | P1 | 中英文键集比对、界面品牌扫描、许可声明位置 |

## 局部证据与缺口（2026-12-27）

以下只记录仓库提交、测试名与可核对日志里的已有结果；**不表示对应验收项通过**。完整复现与命令见 [quickstart.md](../quickstart.md) 与 [tasks.md](../tasks.md)。

| 验收项 | 当前状态 | 已有局部证据 | 仍缺 |
| --- | --- | --- | --- |
| SC-701 | 部分 | 启用/停用接口与启用页组件测试（`TestWorkbenchEnableDisableReenableAndModels`、`web/src/pages/__tests__/workbench.test.tsx`）；2026-12-27 真实冒烟（`.local/v05_workbench_smoke.py`，报告 `.local/v05-smoke/workbench-smoke-report.json`，日志 `/d/tmp/v05-smoke7.log`，EXIT 0、required 失败 0）：中文空格目录启用前推理 0 次、浏览器打开 `/workbench/`（标题 TGW 任务工作台、品牌、返回网关管理入口）、回环假上游对话成功、停用/再启用复用同一专属 Key、侧车进程回收。首次冷启动启用遇 20 秒超时返回 503 `not_ready`，重试后成功（17.52 秒） | 桌面端操作记录；提问、停止、追问、回看全流程；停用后三协议各一次独立调用 |
| SC-702 | 部分 | 三协议调用归属（`TestWorkbenchHeadersRecordedOnAllProtocols`）、调用筛选（`TestWorkbenchCallFilters`、`TestListCallsWorkbenchFilters`）；源码树合成凭据标记 0（`/d/tmp/wb-audit-t746.out`）；真实冒烟浏览器对话两次调用均归属同一会话 `s-<session>`，按会话/轮次筛选命中且错误轮次不命中（`/d/tmp/v05-smoke7.log`） | 真实对话/任务/计划/摘要/子 agent 的合成标记全链路；非预期外联与串账计数 |
| SC-703 | 未验证 | 仅模型补丁的单元测试（关闭 SDK 重试、4xx 修参一次、不重放） | 输出前切换、输出后中断、全不可用、人工下架、限流、窗口耗尽与恢复逐项演练 |
| SC-704 | 部分 | CLI 幂等请求号（`TestSubmitIdempotentRetryReusesRequestID`）与侧车幂等测试 | 工作台/批次/规范/CLI/立即运行各 10 次重复；提交 P95 2 秒与状态 5 秒可见计时 |
| SC-705 | 部分 | 侧车 `test_tgw_durable_claim.py`、`test_tgw_scheduler.py` 覆盖计划校验、重叠、暂停恢复、错过、强停遗留 | 到期 35 秒入队、补跑/重叠计数计时与独立场景记录；夏令时完整矩阵 |
| SC-706 | 部分 | `TestEvaluateMatrixSC706`、`TestEvaluateOrderAndLimitsSC706`、侧车 `test_sc706_matrix_high_medium_low_two_slots_five_rounds`（高中低各 10、两执行位、5 轮）等通过 | 真实进程演练记录（T737/T747） |
| SC-707 | 部分 | 侧车两阶段让路、重启、12/13 小时、自动重试、无压力对照测试通过；`TestEvaluateLowPromotionAndYieldSC706SC707` | 单列 5 轮循环、真实进程演练 |
| SC-708 | 部分 | 侧车审批/决定测试（单次生效、版本、摘要、过期、撤权、超时拒绝、重启保持、`needsAction=1` 汇总）与转发测试通过 | 双窗口相反决定冲突、父任务取消、两个并行子 agent 待办独立核对 |
| SC-709 | 部分 | 侧车恢复断点测试（扣减/写入/回执/取消中止不重复副作用）、预算预扣/追加判重/父子共享测试通过 | 真实进程断点演练与逐笔预算/计时/文件核对 |
| SC-710 | 部分 | `TestWorkbenchSpecGenerateReviseConfirm`、`TestWorkbenchDraftsDispatch`（假侧车）、`test_tgw_draft_dispatch.py` 四项依赖与整批回滚测试通过 | 真实侧车全链路与跨项目计数记录 |
| SC-711 | 部分 | `TestEvidenceCheck`、`TestLockCheckAndVerify`、侧车 `test_acceptance_rerun_confirm_drift_and_auto`、`test_reject_requires_reason_and_rework_keeps_evidence` 通过 | 三种验收完整走通、缺交付/引擎报错/模型报错/检查异常/版本漂移/退回/返工轮次真实链路与仅重检推理增量 |
| SC-712 | 部分 | `TestV5DrillUpgradeSc712GatewayParity`、`TestV5DrillUpgradeKeepsGatewayDataOnly`、`TestV5DrillCLIOldNumericIDsRetired`、`TestV5DrillWorkbenchEnabledWithFakeSidecarKeepsNewTasks` 通过（`/d/tmp/tgw-merge-drill-v5b.log`） | 真实侧车与浏览器 UI 各见一次新任务；干净机完整升级记录 |
| SC-713 | 部分 | 打包校验单测 2 项通过；真实冒烟覆盖独立目录（中文空格路径）首启、浏览器对话、停用回收、再启用、退出无残留（`.local/v05-smoke/workbench-smoke-report.json`） | 干净 Windows x64 离线便携启动、组件损坏、端口冲突、重复启动聚焦、中断、退出重开与桌面安装包（T744） |
| SC-714 | 部分 | `git ls-files` 旧组件/旧调度器/旧引擎计数 0；旧任务路径 503 `scheduler_unavailable`、旧号 404；假侧车停用再启用与重启留存通过 | 三协议与计量回归、项目/验收扩展回归、真实侧车留存与整轮集中验证（T747） |
| SC-715 | 部分 | 12 条补丁 `synthesize`/清单核对（`patches=12, afterPatch=76`）；许可 82 Python/355 NPM 与 MIT 原文核对；冲突停止记录（当时 6 条补丁，`/d/tmp/wb-conflict-check.out`） | 最终 12 条补丁上的冲突模拟与干净树复核 |
| SC-716 | 部分 | 源码树审计 63 pytest 通过、合成凭据标记 0；源码侧车九项外联默认全关、固定动作 403、状态目录/日志/应答标记 0（`/d/tmp/wb-audit-t746.out`）；2026-12-27 冻结侧车 `-SidecarExe dist/workbench/openworker-server.exe` 审计通过（`/d/tmp/wb-audit-t746-final.log`：63 passed、握手成功、无令牌 401、九项默认全关、web_search/search 与 cloud_account/sign_in 403 `outbound_disabled`、合成标记 0） | 默认配置全流程整机出站 0 次与逐项开启只发起该项 |
| SC-717 | 部分 | T710 记录的 2571 有效键 0 缺失、en/zh 各余 54 处上游名只在隐藏页面/上游模式文案；`web` 组件测试 21 文件 142 项与 lint 通过；真实浏览器冒烟核对标题与品牌、中文 `lang=zh-CN`、无上游产品名（`/d/tmp/v05-smoke7.log` 的 `browser-shell`）；工作台 Playwright `tgw-shell.spec.ts` 通过中文默认、TGW 名称、模型选择器与设置页（`/d/tmp/v05-check-final2.log`） | 最终包内复跑键集/品牌扫描与许可声明位置核对 |

## 实施时核对（无需产品决策）

已确认（2026-12-26）：只沿用 Token 网关数据，任务不交接。本机 agent 执行器不纳入 v0.5；保留 TGW 项目记忆与知识库扩展，上游记忆只作个人偏好；上游联网能力默认关闭，设置中逐项留开关。

- [ ] 上游维护重心与停更风险的重新评估触发条件。（2026-12-27 未重新评估，基线仍为 `388767a`）
- [ ] 按计划核对阶段四删除清单。只退役程序与发行物，不删除用户数据。（2026-12-27：git 跟踪的旧组件计数 0；`third_party/openworker/{build,dist}` 仍有本机忽略缓存，新包未验证）
- [ ] 取值待验证：到期入队 35 秒、提交 P95 2 秒、状态可见 5 秒。（2026-12-27 尚未测量）

## 验收结论

**未验收。** 截至 2026-12-27 已运行并通过 `scripts/check.ps1 -WithDrill`（24 项端到端演练与工作台/看板子集全部通过，`/d/tmp/v05-check-withdrill.log`）、全量看板 e2e 6 项（`/d/tmp/v05-web-e2e2.log`）、真实进程冒烟与冻结侧车审计；但 SC-701 至 SC-717 均未取得完整必交证据（各行的「仍缺」列），T744 干净 Windows x64 离线便携完整验证未做，v0.5 四阶段门槛未全部满足。按主规格「四个阶段与完成门槛」，四个阶段的适用项全部通过才算 v0.5 完成；本版本不得写成验收通过。
