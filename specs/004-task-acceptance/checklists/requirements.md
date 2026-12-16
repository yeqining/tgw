# 任务验收验证清单

2026-12-16，集成用例均在 [v4_acceptance_test.go](../../../tests/integration/v4_acceptance_test.go)。数字见[实测记录](../spec.md)。

| 验收项 | 可复核证据 |
| --- | --- |
| SC-301 · 提交与验收条件 | `TestAcceptanceAutomaticAndCombined` 核对自动、双重及缺报告。`TestAcceptanceReviewReworkAndStaleEvidence` 覆盖人工标准、过期决定与 24 小时待办。检查器的 `TestCheckIncompleteEvidence`、`TestCheckRejectsInvalidPlan` 核对异常与无效方案。 |
| SC-302 · 仅重跑和返工 | `TestAcceptanceFailedCheckRetryThenRework` 验证非零退出、修复环境、仅重跑、人工退回、返工、旧证据与实际执行次数。 |
| SC-303 · 依赖 | `TestAcceptanceBatchDependencies` 覆盖遗漏前置、环、独立任务、返工、全局暂停、重启和多前置。`TestAcceptanceCancelledPrerequisite` 验证取消不级联。 |
| SC-304 · 一致性 | `TestAcceptanceRestartAndConcurrentDecision` 覆盖两次重启、检查中断、待确认保留和互斥决定。`TestAcceptanceReviewReworkAndStaleEvidence` 验证重复请求、文件变化和重新交付。 |
| SC-305 · 兼容 | [命令行单测](../../../internal/cli/acceptance_test.go)中的 `TestSubmitAcceptanceContract`、`TestWaitAcceptanceResult`、`TestWaitAcceptanceFollowsReview` 和演练 `TestV2DrillCLI`。存量无验收行的记录保留原执行状态。 |
| SC-306 · 分页及交互 | 组件用例「查看第 201 条任务并关闭详情后保留待办筛选与页码」「从项目工作台第六页读取第 101 条任务，刷新后仍在任务页签」「按八列分列展示任务卡片，包含优先级、agent、时长、token、重试次数与无规格标识」。 |
| SC-307 · 证据范围 | [执行器单测](../../../internal/acceptance/check_test.go)中的 `TestCheckIsolatedAndRedacted`、`TestFingerprintDeliveryScope` 和 `TestCheckRejectsChangedDelivery` 覆盖受限环境、合成标记与副本一致性。 |

尚未将以下场景作为一组完整演练验证。使用真实旧版二进制原地升级、跨进程注入旧轮次回调、同一敏感标记贯穿所有事件与记忆。分页边界采用组件测试数据，重启在同一测试库上重建调度器。检查副本无操作系统级权限隔离，范围见[证据说明](../evidence.md)。
