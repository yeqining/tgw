# v0.5 验收矩阵

[主规格](../spec.md) · [调研](../research.md)　｜　状态：0.5.0 发行候选版（2026-12-27），**尚未验收**。下表定义应提交的证据；空白项均未执行。每份证据记录候选版本、系统与架构、运行入口、脱敏输入、复现命令、期望、实际结果和结论。配套 007 的验收见 [007 验收矩阵](../../007-desktop-continuity/checklists/requirements.md)。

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

## 候选包核对结果（2026-12-27）

以下记录适用于 Windows x64 0.5.0，基于 `388767a` 和 16 个补丁。核对入口、环境与包摘要见[实测记录](../spec.md#候选包实测2026-12-27)，命令见[复核发行候选版](../quickstart.md#复核发行候选版)。网关演练、计时、三种验收与便携冷启动在补丁 0015 上测量。补丁 0016 只为工作台任务接入人工提问，新增证据和对最终包的复核见实测记录。下表中的命令选项均属于 `node desktop-starters/tests/workbench.mjs`。带 `test_` 的用例来自重放后的侧车测试，带 `Test` 的用例来自 Go 测试。分层测试通过只说明该层的行为。

| 验收项 | 结论 | 已取得的证据 | 仍需验证 |
| --- | --- | --- | --- |
| SC-701 | 通过 | `--browser --switch` 和 `--desktop` 分别以空工作区启用，额外推理均为 0。提问、停止、追问、回看与返回通过，各观察到 4 条同源 WS。停用后三协议各调用成功 1 次 | 无 |
| SC-702 | 部分 | 真实会话按会话号核对切换。`--all` 按任务和轮次核对首轮与返工各 1 次、定时调用 1 次。`test_spawn_agent_child_requests_carry_the_parents_execution` 和 `test_explore_helper_requests_carry_the_parents_execution` 核对继承 | 真实摘要与并行子 agent 的全链路归属、出站和串账计数 |
| SC-703 | 通过 | `--browser --switch` 在输出前返回 503，1 条切换记录、2 个不同上游、最终 200。`test_stream_cut_after_output_not_ok_keeps_partial_only`、`test_provider_errors_not_ok_and_not_replayed` 验证侧车失败处理。`TestS2SwitchAndFailover`、`TestS6MidstreamFailure`、`TestS7AllDown`、`TestS4ManualPin`、`TestS5RateLimitAndQuota`、`TestSC005WindowReset`、`TestSC004ConcurrentLastQuota` 覆盖网关故障和额度，流中重放 0 次。`TestUS3CountedOncePerCall` 20 次调用计 20 次 | 无 |
| SC-704 | 通过 | `--all` 即时、CLI、计划立即运行、规范、批次各重发 10 次，每组唯一结果 1。`--measure` 的 100 次提交 P95 为 1001.9 ms，取消至 API 可见最多 335.7 ms | 无 |
| SC-705 | 通过 | `--all` 到期 26004 ms 入队，删除后原任务可查。周期计划重叠新增 0，暂停、修改与恢复后原历史可查。`test_due_claim_creates_task_and_advances_in_one_tx` 错过 3 次只补 1 次。`test_once_rejects_dst_gap_and_fold_on_create_and_edit`、`test_plan_validation_rejects_bad_tz_cron_and_past_once` 验证时区与非法计划。`--interrupt` 领取后中断，重启待核对，领取 1 次、推理重放 0 次 | 无 |
| SC-706 | 分层通过 | `TestEvaluateMatrixSC706`、`TestEvaluateOrderAndLimitsSC706`、`test_sc706_matrix_high_medium_low_two_slots_five_rounds`、`test_default_global_three_then_two_with_evaluate_version`、`test_project_and_executor_limits_workdir_exclusive_and_paused` 覆盖顺序、执行位和上限 | T737 的真实进程准入、提权和暂停记录 |
| SC-707 | 部分 | `TestEvaluateLowPromotionAndYieldSC706SC707`、`test_quota_retry_restart_resume_and_yield_time_excluded`、`test_thirteen_hours_yield_not_counted_toward_quota_wait_cap`、`test_no_pressure_and_same_priority_never_preempt`、`test_auto_retry_once_and_no_retry_for_uncertain_interrupted_rejected` | 真实进程连续 5 轮让路、重启、再次耗尽与误抢占计数 |
| SC-708 | 部分 | `test_opposite_windows_child_pending_and_parent_cancel` 两客户端并发决定返回 200、409，取消清空另一子请求，重开核对落库。`test_decisions_are_single_use_and_validate_version_digest_expiry_revoke`、`test_inherit_approval_timeout_is_refused_never_auto_approved`、`test_scheduled_run_write_parks_for_human_and_deny_changes_nothing` 覆盖拒绝与有效期。0016 的 `--questions` 实测即时回答和一次性计划拒绝，旧版本与反向决定均返回 409 | 即时和定时真实双窗口及越界，逐项核对写入和泄露 |
| SC-709 | 部分 | `test_two_subagents_compete_for_last_unit_exactly_one_wins`、`test_old_attempt_late_is_rejected_without_charge`、`test_active_time_accumulates_per_attempt_and_is_idempotent`、`test_recovery_abort_stages_receipts_and_no_duplicate_side_effects`。`--all` 首轮计费 1 次，`--browser` 追加预算成功 | 实际写入和回执前后的进程中断、文件与逐笔扣减对账 |
| SC-710 | 部分 | `--all` 提交规范、修订、确认、拆出 2 项，非法批次新增 0，四项任务按验收解锁，无提前启动。`TestWorkbenchDraftsDispatch`、`TestWorkbenchEvidenceProjectSpace`、`TestEvidenceProject` 验证冻结引用、空间隔离及资料来源 | 三份规范文件由夹具提供。仍需验证受控写入和真实会话检索溯源 |
| SC-711 | 通过 | `--all` 人工、自动、双重验收及项目预设实测。缺件或预设缺失不放行，内容变更与过期版本返回 409，仅重检新增推理 0，重复返工新增 1 轮。`test_project_presets_check_ownership_errors_and_drift`、`test_tgw_evidence_errors_do_not_claim_success`、`test_manual_run_failure_is_not_recorded_ok`、`test_provider_errors_not_ok_and_not_replayed` 验证异常 | 看板与工作台的待办一致性另见 T735a |
| SC-712 | 通过 | `TestV5DrillUpgradeSc712GatewayParity` 与 `TestV5DrillUpgradeKeepsGatewayDataOnly` 比对旧网关配置、权限、窗口、历史和沿用 Key，核对旧表逐行摘要。`TestV5DrillCLIOldNumericIDsRetired` 验证旧号。 `TestOldNumericIDsRetiredExit4ZeroRequests` 旧数字编号退出 4。实际浏览器和桌面版都从任务面板确认并经 CLI 核对，重新启用与退出重开后原任务可查，新增执行 0 | 无 |
| SC-713 | 部分 | 单文件从中文空格路径和最小 PATH 冷启动 58.0 秒，回环模型交付、人工确认、原生对话框退出通过，网关与侧车遗留 0。解包版验证端口冲突、再启动聚焦、重开、停用与恢复。`TestLifecycleComponentChecks`、`TestLifecycleUnexpectedExit` 验证故障处理 | 断网的干净 Windows x64 快照，损坏组件与中断情景须在该环境重做 |
| SC-714 | 通过 | 旧页面、组件、调度器、agent 适配器、Rust 引擎与包内旧发行物检索为 0。`--all` 停用后新建返回 503，三协议各成功 1 次，重新启用后旧有 v0.5 任务可查且未重跑。项目和验收实测见 SC-710、SC-711 | 无 |
| SC-715 | 通过 | `python -I scripts/workbench-release.py --check-source` 重放 16 条补丁，1375 个文件与预期一致，模拟冲突后更换基线 0 次。ZIP 与桌面目录核对 OpenWorker MIT、Python 82 项、npm 355 项。基线没有升级 | 下一次实际升级仍需重新核对和验收 |
| SC-716 | 部分 | `scripts/workbench-audit.ps1` 合成测试 63 项通过。冻结侧车无令牌访问 401，九项外联默认全关，搜索和云账户返回 403，状态、日志与应答文件三种合成标记 0 命中。`--interrupt` 扫描 18 个、`--all` 扫描 33 个工作台文件，浏览器及桌面各 19 个，`--measure` 扫描 117 个，上游及客户端凭据命中均为 0 | 完整流程的出站流量记录、逐项开启的请求范围、错误与导出扫描 |
| SC-717 | 通过 | ZIP 与桌面各比对 15 个内嵌资源，中英文各 3931 个有效键。`tgw-shell.spec.ts` 验证导航、关于和品牌。真实浏览器和 Electron 核对中文标题、`zh-CN`、会话正文不含上游名。许可文件位于 `licenses/workbench/OpenWorker-MIT.txt`，桌面版在 `resources/` 下 | 无 |

## 实施时核对

- [x] 已定义上游维护风险的重评触发条件，见[规格](../spec.md#实施与发布时核对)。未切换上游提交。
- [x] 核对跟踪文件、独立目录、ZIP 与桌面解包目录。旧组件及受管引擎发行物数均为 0。历史规格与用户数据保留。
- [x] 到期入队、提交 P95 和状态可见延迟均达到本机目标，详见 SC-704 和 SC-705。

## 验收结论

**0.5.0 已产出本地发行候选包，尚未正式验收。** 本机冒烟、分层测试和合成上游演练不能代替干净离线环境、整机出站记录或未覆盖的真实父子任务场景。正式验收前按“仍需验证”列和[未完成任务](../tasks.md)补齐证据。未签名、未上传或发布。
