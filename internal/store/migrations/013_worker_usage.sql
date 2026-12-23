-- 013_worker_usage.sql：按轮次的用量与逐条对账要的列（specs/006-openworker-execution/data-model.md 第 4 节；
-- 实施细则在 contracts/execution.md 9.7）。T505b 交付：
--   worker_bindings  当前轮的用量（只累计已核实的代）与未核实的代数
--   worker_runs      这一代的对账事实（预扣数、网关调用数、对账结论）
--
-- 约定与 011、012 相同：布尔以 0/1 存；列改动一律走新迁移，不回头改旧的迁移。

-- 当前轮从已核实的代累计的用量（输入、输出 token）。每代收尾时由调度器在迁移任务、写收尾记录的同一个事务里累加；
-- 确认返工开新轮时新绑定行从 0 计，旧行封存。
ALTER TABLE worker_bindings ADD COLUMN input_tokens     INTEGER NOT NULL DEFAULT 0 CHECK (input_tokens >= 0);
ALTER TABLE worker_bindings ADD COLUMN output_tokens    INTEGER NOT NULL DEFAULT 0 CHECK (output_tokens >= 0);
-- 这一轮里有几代的用量未核实（网关有记录没有预扣，或有关联不明的调用）。大于 0 表示轮次用量不完整、要核对：
-- 未核实的代不写进上面的累计（不把未知记为零）。
ALTER TABLE worker_bindings ADD COLUMN usage_unverified INTEGER NOT NULL DEFAULT 0 CHECK (usage_unverified >= 0);

-- 这一代的对账事实：允许预扣数、网关调用数、对账结论（'' 未对账 / ok / defect）。
ALTER TABLE worker_runs ADD COLUMN reserved_count  INTEGER NOT NULL DEFAULT 0 CHECK (reserved_count >= 0);
ALTER TABLE worker_runs ADD COLUMN call_count      INTEGER NOT NULL DEFAULT 0 CHECK (call_count >= 0);
ALTER TABLE worker_runs ADD COLUMN usage_reconcile TEXT NOT NULL DEFAULT '' CHECK (usage_reconcile IN ('', 'ok', 'defect'));
