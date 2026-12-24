-- 014_worker_tools.sql：v0.4 应用工具要的策略、基线、待办与动作（specs/006-openworker-execution/data-model.md
-- 第 1 节；实施细则在 contracts/execution.md 第 10 节）。T506 交付：
--   worker_bindings      加列：冻结的策略与摘要、策略版本、工作根与身份、必交物基线与冻结时刻
--   worker_interactions  每条中断（待办）一行：TGW 的待办号、SDK 交互号、规范化参数与目标、决定、一次授权
--   worker_actions       每个工具调用键一行：意图（写前身份与预期摘要）与回执（状态、结果码、实际摘要、脱敏差异）
--
-- 约定与 011 相同：时间一律 Unix 毫秒；布尔存 0/1；可空列存 NULL；JSON 文本列以 '' 表示空。
-- 列改动一律走新迁移，不回头改 011（plan.md 第 5 节）。worker_effects 留给后续任务。

-- 策略在提交事务里冻结（plan.md 第 3 节「提交」）；T506 之前提交的绑定 policy 为空串，按默认策略执行。
ALTER TABLE worker_bindings ADD COLUMN policy TEXT NOT NULL DEFAULT '';
ALTER TABLE worker_bindings ADD COLUMN policy_digest TEXT NOT NULL DEFAULT '';
ALTER TABLE worker_bindings ADD COLUMN policy_version INTEGER NOT NULL DEFAULT 1 CHECK (policy_version >= 1);
-- 冻结时的工作根绝对路径；首次启动时读到的工作根身份（卷序列号:文件索引）
ALTER TABLE worker_bindings ADD COLUMN work_root TEXT NOT NULL DEFAULT '';
ALTER TABLE worker_bindings ADD COLUMN root_identity TEXT NOT NULL DEFAULT '';
-- 必交物基线（JSON 文本；'' 表示尚未冻结）与冻结时刻（0 未冻结）。取得执行位、任何工具运行之前冻结一次。
ALTER TABLE worker_bindings ADD COLUMN baseline TEXT NOT NULL DEFAULT '';
ALTER TABLE worker_bindings ADD COLUMN baseline_at INTEGER NOT NULL DEFAULT 0;

-- 每条中断一行（data-model 第 1 节 worker_interactions）。
CREATE TABLE worker_interactions (
  task_id            INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  execution_round    INTEGER NOT NULL CHECK (execution_round >= 1),
  -- TGW 对外的待办号（in-<任务号>-<序号>）；SDK 原交互号另存
  interaction_id     TEXT NOT NULL,
  sdk_interaction_id TEXT NOT NULL DEFAULT '',
  session_id         TEXT NOT NULL DEFAULT '',
  turn_id            TEXT NOT NULL DEFAULT '',
  -- 提出这条待办的那一代进程（旧代的授权不能在新代使用，契约 10.5）
  run_id             TEXT NOT NULL DEFAULT '',
  kind               TEXT NOT NULL CHECK (kind IN ('approval', 'question', 'safety')),
  -- 模型侧工具名；非应用工具是引擎给的名字或空
  tool               TEXT NOT NULL DEFAULT '',
  args_digest        TEXT NOT NULL DEFAULT '',
  policy_version     INTEGER NOT NULL DEFAULT 1,
  root_identity      TEXT NOT NULL DEFAULT '',
  -- 规范化目标路径（非应用工具为空）
  target             TEXT NOT NULL DEFAULT '',
  -- 写前版本（新建记 absent）与拟写后摘要；preview 是脱敏预览（不含原文）
  before_digest      TEXT NOT NULL DEFAULT '',
  after_digest       TEXT NOT NULL DEFAULT '',
  preview            TEXT NOT NULL DEFAULT '',
  -- '' 待决 / approve_once / deny / suspend / answer
  decision           TEXT NOT NULL DEFAULT '' CHECK (decision IN ('', 'approve_once', 'deny', 'suspend', 'answer')),
  authorization_id   TEXT NOT NULL DEFAULT '',
  decision_at        INTEGER NOT NULL DEFAULT 0,
  delivered          INTEGER NOT NULL DEFAULT 0 CHECK (delivered IN (0, 1)),
  consumed           INTEGER NOT NULL DEFAULT 0 CHECK (consumed IN (0, 1)),
  expire_reason      TEXT NOT NULL DEFAULT '',
  created_at         INTEGER NOT NULL,
  updated_at         INTEGER NOT NULL,
  PRIMARY KEY (task_id, execution_round, interaction_id)
);
-- 引擎来源的待办按 SDK 交互号去重（同轮唯一）。预算、核对这类没有 SDK 号的待办存空串，不参与。
CREATE UNIQUE INDEX idx_worker_interactions_sdk
  ON worker_interactions (task_id, execution_round, sdk_interaction_id) WHERE sdk_interaction_id <> '';
CREATE INDEX idx_worker_interactions_decision ON worker_interactions (task_id, decision);

-- 每个工具调用键一行（data-model 第 1 节 worker_actions）。
CREATE TABLE worker_actions (
  task_id           INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  execution_round   INTEGER NOT NULL CHECK (execution_round >= 1),
  scope_id          TEXT NOT NULL DEFAULT '',
  session_id        TEXT NOT NULL DEFAULT '',
  turn_id           TEXT NOT NULL DEFAULT '',
  call_id           TEXT NOT NULL,
  -- 对应的待办（worker_interactions.interaction_id）与执行它的那一代
  interaction_id    TEXT NOT NULL DEFAULT '',
  authorization_id  TEXT NOT NULL DEFAULT '',
  run_id            TEXT NOT NULL DEFAULT '',
  generation        INTEGER NOT NULL DEFAULT 1 CHECK (generation >= 1),
  tool              TEXT NOT NULL,
  args_digest       TEXT NOT NULL DEFAULT '',
  policy_version    INTEGER NOT NULL DEFAULT 1,
  target            TEXT NOT NULL DEFAULT '',
  -- '' 读类 / create / modify
  change            TEXT NOT NULL DEFAULT '' CHECK (change IN ('', 'create', 'modify')),
  -- denied（未执行）/ running（意图已登记）/ confirmed / failed / unknown（写后无回执）
  status            TEXT NOT NULL CHECK (status IN ('denied', 'running', 'confirmed', 'failed', 'unknown')),
  -- 写前文件身份与摘要（新建记 absent）、预期写后摘要、实际写后摘要（没读到为空串）
  before_identity   TEXT NOT NULL DEFAULT '',
  before_digest     TEXT NOT NULL DEFAULT '',
  expected_digest   TEXT NOT NULL DEFAULT '',
  after_digest      TEXT NOT NULL DEFAULT '',
  result_code       TEXT NOT NULL DEFAULT '',
  result_summary    TEXT NOT NULL DEFAULT '',
  -- 脱敏差异摘要（不含原文）
  diff              TEXT NOT NULL DEFAULT '',
  created_at        INTEGER NOT NULL,
  updated_at        INTEGER NOT NULL,
  PRIMARY KEY (task_id, execution_round, scope_id, session_id, turn_id, call_id)
);
-- 一份授权至多一条意图（契约 10.7）。硬拒绝与预算拒绝的动作没有授权号，不参与。
CREATE UNIQUE INDEX idx_worker_actions_authorization
  ON worker_actions (task_id, authorization_id) WHERE authorization_id <> '';
CREATE INDEX idx_worker_actions_status ON worker_actions (task_id, status);
