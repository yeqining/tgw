-- 018_worker_session_retention.sql：T510 的核对下界与会话留存（specs/006-openworker-execution/data-model.md
-- 第 3.1、3.2 节与迁移 018 一节）。
--   worker_bindings.active_lower_bound_ms  待核对时未核实的活动时长下界，不随事件清理丢失
--   worker_sessions                        按 (agent_id, scope_id) 归并的私有会话留存与清除状态
ALTER TABLE worker_bindings ADD COLUMN active_lower_bound_ms INTEGER CHECK (active_lower_bound_ms IS NULL OR active_lower_bound_ms >= 0);

CREATE TABLE worker_sessions (
  agent_id           INTEGER NOT NULL,
  scope_id           TEXT NOT NULL,
  -- active（受保护）/ retained（等保留期）/ clearing（已登记清除）/ failed（清除失败）/ cleared（墓碑）
  state              TEXT NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'retained', 'clearing', 'failed', 'cleared')),
  -- 最后一次保护解除的时刻（Unix 毫秒）；仍受保护时为 0
  released_at        INTEGER NOT NULL DEFAULT 0 CHECK (released_at >= 0),
  -- 清除失败的脱敏原因
  fail_reason        TEXT NOT NULL DEFAULT '',
  clear_requested_at INTEGER NOT NULL DEFAULT 0,
  cleared_at         INTEGER NOT NULL DEFAULT 0,
  request_id         TEXT NOT NULL DEFAULT '',
  updated_at         INTEGER NOT NULL,
  PRIMARY KEY (agent_id, scope_id)
);
CREATE INDEX idx_worker_sessions_retained ON worker_sessions (state, released_at);
