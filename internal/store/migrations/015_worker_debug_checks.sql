-- 015_worker_debug_checks.sql：v0.4 预授权调试检查与失败消解（specs/006-openworker-execution/data-model.md 第 1 节；
-- 实施细则在 contracts/execution.md 第 11 节）。T506a 交付：
--   worker_bindings.debug_checks  受理时冻结的调试清单（规范 JSON 文本；'' 表示没有调试授权）
--   worker_actions.resolved_by    消解这条失败回执的后续成功动作（session/turn/call；'' 未消解）
--   task_acceptance.locks         受管任务的正式验收在提交时锁定的检查事实（JSON 数组；'' 表示没有锁定）
ALTER TABLE worker_bindings ADD COLUMN debug_checks TEXT NOT NULL DEFAULT '';
ALTER TABLE worker_actions ADD COLUMN resolved_by TEXT NOT NULL DEFAULT '';
ALTER TABLE task_acceptance ADD COLUMN locks TEXT NOT NULL DEFAULT '';
