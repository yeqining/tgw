-- 016_worker_decisions.sql：v0.4 人工决定与核对（specs/006-openworker-execution/data-model.md 的 016 一节；
-- 实施细则在 contracts/execution.md 第 12 节）。T507 交付，只加列、不加表：
--   worker_tasks.version              任务级决定版本（只在策略、待办或可用动作变化时加 1）
--   worker_interactions.question      提问的脱敏问题
--   worker_interactions.options        提问的选项（JSON 数组）
--   worker_interactions.answer_enc     答复正文（加密；确认投递或作废后清除）
--   worker_actions.reconciled          核对结论（'' / keep / replan）
--   worker_bindings.replan_goal        重新规划时使用者写的剩余目标（下一次启动取走后清空）
ALTER TABLE worker_tasks ADD COLUMN version INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1);
ALTER TABLE worker_interactions ADD COLUMN question TEXT NOT NULL DEFAULT '';
ALTER TABLE worker_interactions ADD COLUMN options TEXT NOT NULL DEFAULT '[]';
ALTER TABLE worker_interactions ADD COLUMN answer_enc TEXT NOT NULL DEFAULT '';
ALTER TABLE worker_actions ADD COLUMN reconciled TEXT NOT NULL DEFAULT '' CHECK (reconciled IN ('', 'keep', 'replan'));
ALTER TABLE worker_bindings ADD COLUMN replan_goal TEXT NOT NULL DEFAULT '';
