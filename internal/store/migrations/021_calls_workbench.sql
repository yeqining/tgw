-- 021_calls_workbench.sql：T714 工作台调用归属（specs/008-openworker-workbench/spec.md FR-704、
-- contracts/workbench-api.md 第 3 节）。给 calls 增加请求头 X-TGW-Workbench-Session / -Task / -Round
-- 读出的三列；普通对话只有会话，计划运行带任务号（ow-…）与轮次。
-- 只加可空列与索引，不回填历史数据：旧调用行三列为 NULL，旧 task_run_id 保持原义。
ALTER TABLE calls ADD COLUMN workbench_session TEXT;
ALTER TABLE calls ADD COLUMN workbench_task TEXT;
ALTER TABLE calls ADD COLUMN workbench_round TEXT;
-- 按工作台任务与轮次筛选调用记录（看板调用日志与内部 calls 证据）。
CREATE INDEX idx_calls_workbench_task_round ON calls (workbench_task, workbench_round);
-- 按工作台会话筛选调用记录。
CREATE INDEX idx_calls_workbench_session ON calls (workbench_session);
