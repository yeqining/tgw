-- 004_tasks.sql：长任务调度平台的表结构。实体与约束见 specs/002-task-scheduler/data-model.md 第 2 节。
-- 对 v0.1 的唯一改动是 calls 加一列 task_run_id（2.6 节）；旧数据不回填。

-- agent 定义（2.2 节）。一个 agent 只有一个对外 Key（key_id），它同时绑定两档的 token group。
CREATE TABLE agent_profiles (
  id                INTEGER PRIMARY KEY AUTOINCREMENT,
  kind              TEXT NOT NULL CHECK (kind IN ('claude-code', 'codex')),
  name              TEXT NOT NULL UNIQUE,
  exe_path          TEXT NOT NULL DEFAULT '',
  version           TEXT NOT NULL DEFAULT '',
  enabled           INTEGER NOT NULL DEFAULT 0,
  unattended_ack    INTEGER NOT NULL DEFAULT 0,
  cmd_template      TEXT NOT NULL DEFAULT '',
  max_run_ms        INTEGER,
  max_concurrent    INTEGER,
  key_id            INTEGER REFERENCES issued_keys(id) ON DELETE SET NULL,
  key_secret_ct     BLOB,
  key_secret_nonce  BLOB,
  base_url          TEXT NOT NULL DEFAULT '',
  created_at        INTEGER NOT NULL,
  updated_at        INTEGER NOT NULL,
  CHECK (max_run_ms IS NULL OR max_run_ms >= 1000),
  CHECK (max_concurrent IS NULL OR max_concurrent >= 1)
);

-- agent 的两档配置：各绑定哪个 token group（2.2b 节）。main 必有，subagent 可以没有。
CREATE TABLE agent_tiers (
  agent_id        INTEGER NOT NULL REFERENCES agent_profiles(id) ON DELETE CASCADE,
  tier            TEXT NOT NULL CHECK (tier IN ('main', 'subagent')),
  token_group_id  INTEGER NOT NULL REFERENCES token_groups(id) ON DELETE CASCADE,
  created_at      INTEGER NOT NULL,
  updated_at      INTEGER NOT NULL,
  PRIMARY KEY (agent_id, tier)
);

-- 任务（2.3 节）。时间一律是 Unix 毫秒；布尔存 0/1；可空的整数列存 NULL。
CREATE TABLE tasks (
  id                     INTEGER PRIMARY KEY AUTOINCREMENT,
  title                  TEXT NOT NULL DEFAULT '',
  cwd                    TEXT NOT NULL,
  priority               TEXT NOT NULL CHECK (priority IN ('high', 'medium', 'low')),
  agent_id               INTEGER,
  user_prompt            TEXT NOT NULL,
  full_prompt            TEXT NOT NULL,
  spec_path              TEXT,
  spec_no_spec           INTEGER NOT NULL DEFAULT 0,
  spec_modified_at       INTEGER,
  state                  TEXT NOT NULL CHECK (state IN ('queued', 'running', 'waiting_quota', 'yielding', 'paused', 'done', 'failed', 'cancelled')),
  session_id             TEXT,
  queued_at              INTEGER,
  state_since            INTEGER NOT NULL,
  next_retry_at          INTEGER,
  wait_quota_ms          INTEGER NOT NULL DEFAULT 0,
  yield_ms               INTEGER NOT NULL DEFAULT 0,
  yielding_to            INTEGER,
  yield_since            INTEGER,
  yield_pause_done       INTEGER NOT NULL DEFAULT 0,
  quota_blocked          INTEGER NOT NULL DEFAULT 0,
  resume_state           TEXT,
  yield_ms_since_queue   INTEGER NOT NULL DEFAULT 0,
  auto_retry_count       INTEGER NOT NULL DEFAULT 0 CHECK (auto_retry_count IN (0, 1)),
  manual_retry_count     INTEGER NOT NULL DEFAULT 0,
  failure_reason         TEXT,
  input_tokens           INTEGER NOT NULL DEFAULT 0,
  output_tokens          INTEGER NOT NULL DEFAULT 0,
  created_at             INTEGER NOT NULL
);
CREATE INDEX idx_tasks_state ON tasks (state, priority, queued_at);
CREATE INDEX idx_tasks_created ON tasks (created_at);
CREATE INDEX idx_tasks_cwd ON tasks (cwd);

-- 执行（2.4 节）。run_id 随该进程的每个模型请求进入网关；finished_at 为空表示尚未结束。
CREATE TABLE task_runs (
  run_id         TEXT PRIMARY KEY,
  task_id        INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  seq            INTEGER NOT NULL,
  is_auto_retry  INTEGER NOT NULL DEFAULT 0,
  resumed        INTEGER NOT NULL DEFAULT 0,
  started_at     INTEGER NOT NULL,
  finished_at    INTEGER,
  end_reason     TEXT CHECK (end_reason IS NULL OR end_reason IN
                   ('success', 'quota', 'agent_failed', 'timeout', 'paused', 'yielded', 'cancelled', 'restart')),
  exit_code      INTEGER,
  quota_kind     TEXT CHECK (quota_kind IS NULL OR quota_kind IN ('key_threshold', 'no_upstream', 'upstream_quota')),
  input_tokens   INTEGER,
  output_tokens  INTEGER,
  output_tail    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_task_runs_task ON task_runs (task_id, seq);
CREATE INDEX idx_task_runs_open ON task_runs (finished_at) WHERE finished_at IS NULL;

-- 任务事件（2.5 节）：与 v0.1 的 events 表同构，但独立成表。
CREATE TABLE task_events (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  task_id     INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  at          INTEGER NOT NULL,
  from_state  TEXT NOT NULL DEFAULT '',
  to_state    TEXT NOT NULL,
  reason      TEXT NOT NULL DEFAULT '',
  source      TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_task_events_task ON task_events (task_id, at);

-- calls 表的改动（2.6 节）：把调用记录关联到任务执行。不是由调度器发起的调用这一列为 NULL。
ALTER TABLE calls ADD COLUMN task_run_id TEXT;
CREATE INDEX idx_calls_task_run ON calls (task_run_id);
