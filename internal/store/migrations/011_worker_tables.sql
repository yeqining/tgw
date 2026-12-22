-- 011_worker_tables.sql：v0.4 OpenWorker 受管执行的持久状态（specs/006-openworker-execution/data-model.md
-- 第 1 节）。T505 交付数据模型里与受管进程、会话、事件、轮次有关的五张表：
--   worker_tasks          每任务一行：当前执行轮次、下个代次、事件序号高水位
--   worker_bindings       每次执行轮次一行：会话引用、当前提交、游标、等待连接（它要连哪一代进程）
--   worker_runs           每代进程一行（run_id 引用 task_runs）：代次、终帧、退出码、收尾状态
--   worker_submissions    一次会话里提交过的 submissionId 的状态（发送前 → 已提交 → 已结束）
--   worker_events         任务级单调序号的脱敏事件（进度投影、决定、状态）
-- worker_interactions / worker_actions / worker_reservations / worker_decisions / worker_effects
-- 的列取决于 T506 起的工具与授权细节，在各自任务里另加迁移。
--
-- 约定：时间一律 Unix 毫秒；布尔存 0/1；可空列存 NULL；JSON 文本列以 'null' 表示空（与 008 的 acceptance 相同）。
-- 只有调度器通过 store 事务写这些表（data-model.md 开头的约定）。

-- 每任务一行的运行态（data-model 第 1 节 worker_tasks）。
CREATE TABLE worker_tasks (
  task_id          INTEGER PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
  -- 当前执行轮次，首次提交为 1；用户确认返工时加 1
  execution_round  INTEGER NOT NULL DEFAULT 1 CHECK (execution_round >= 1),
  -- 下一次启动分配这个代次（跨轮递增）
  next_generation  INTEGER NOT NULL DEFAULT 1 CHECK (next_generation >= 1),
  -- 任务级事件序号：最近一次发出的序号（首条为 1）
  last_seq         INTEGER NOT NULL DEFAULT 0 CHECK (last_seq >= 0),
  -- 事件清理后指向第一个仍保留的序号；0 表示没有清理过
  min_after        INTEGER NOT NULL DEFAULT 0 CHECK (min_after >= 0),
  pending          INTEGER NOT NULL DEFAULT 0 CHECK (pending IN (0, 1)),
  created_at       INTEGER NOT NULL,
  updated_at       INTEGER NOT NULL
);
CREATE INDEX idx_worker_tasks_pending ON worker_tasks (pending, task_id);

-- 每次执行轮次一行（data-model 第 1 节 worker_bindings）。一个任务同时只能有一个当前轮次。
-- T505 阶段真正用到的列：会话引用、当前提交、游标、等待连接、状态、生成与更新时间；
-- 权限、必交物、预算等列在 T505b/T506 加（列改动一律走新迁移）。
CREATE TABLE worker_bindings (
  task_id            INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  execution_round    INTEGER NOT NULL CHECK (execution_round >= 1),
  agent_id           INTEGER REFERENCES agent_profiles(id) ON DELETE SET NULL,
  project_id         INTEGER REFERENCES projects(id) ON DELETE SET NULL,
  -- SDK 的状态目录（数据根下 agents/openworker/<agentId>/<scopeId>）
  scope_id           TEXT NOT NULL DEFAULT '',
  state_dir          TEXT NOT NULL DEFAULT '',
  -- 会话：session_id 为空表示还没有会话（新建待定）
  session_id         TEXT NOT NULL DEFAULT '',
  -- 当前轮的稳定提交号；新会话在 TGW 持久化会话引用之前就存在这里（data-model worker_submissions）
  submission_id      TEXT NOT NULL DEFAULT '',
  -- SDK 游标（会话日志位置）；检查点只在事件已处理后推进
  cursor             INTEGER NOT NULL DEFAULT 0 CHECK (cursor >= 0),
  -- 等一代进程的连接（waiting 状态用）：哪一代、在等什么
  waiting_generation INTEGER,
  wait_reason        TEXT,
  -- 这一轮是否已经与某代进程会话过（后续启动用 resume/continue 模式）
  has_session        INTEGER NOT NULL DEFAULT 0 CHECK (has_session IN (0, 1)),
  -- 最近一次使用的网关地址（续接必须同一地址，FR-512）
  base_url           TEXT NOT NULL DEFAULT '',
  created_at         INTEGER NOT NULL,
  updated_at         INTEGER NOT NULL,
  PRIMARY KEY (task_id, execution_round)
);
CREATE INDEX idx_worker_bindings_session ON worker_bindings (session_id);

-- 每代进程一行（data-model 第 1 节 worker_runs）。run_id 引用 task_runs：启动失败也留记录。
CREATE TABLE worker_runs (
  run_id            TEXT PRIMARY KEY REFERENCES task_runs(run_id) ON DELETE CASCADE,
  task_id           INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  execution_round   INTEGER NOT NULL CHECK (execution_round >= 1),
  generation        INTEGER NOT NULL CHECK (generation >= 1),
  attempt           INTEGER NOT NULL DEFAULT 1 CHECK (attempt >= 1),
  -- 启动前定下的模式：new / resume / continue
  mode              TEXT NOT NULL CHECK (mode IN ('new', 'resume', 'continue')),
  -- 进程启动与回收时刻（Unix 毫秒）；未回收为 NULL
  started_at        INTEGER NOT NULL,
  reaped_at         INTEGER,
  -- 持久化进程号（诊断与进程树收尾）
  pid               INTEGER NOT NULL DEFAULT 0,
  -- 协议版本与引擎摘要（ready 帧报告的值）
  protocol_version  INTEGER NOT NULL DEFAULT 0,
  engine_version    TEXT NOT NULL DEFAULT '',
  engine_digest     TEXT NOT NULL DEFAULT '',
  -- 已确认的对端（宿主）连续帧序号（ack.through 的最大值）
  last_peer_seq     INTEGER NOT NULL DEFAULT 0 CHECK (last_peer_seq >= 0),
  -- 已确认的本端（TGW）发出的帧序号（宿主 ack.through 的最大值）
  last_own_seq      INTEGER NOT NULL DEFAULT 0 CHECK (last_own_seq >= 0),
  -- 终帧：状态、摘要（脱敏一句话）、是否已经收到终帧
  end_status        TEXT CHECK (end_status IS NULL OR end_status IN ('completed', 'interrupted', 'failed', 'cancelled', 'limited')),
  end_summary       TEXT NOT NULL DEFAULT '',
  end_received      INTEGER NOT NULL DEFAULT 0 CHECK (end_received IN (0, 1)),
  -- 已确认的退出码（进程回收后写入）
  exit_code         INTEGER,
  -- 收尾状态：pending（运行中）→ concluded / reconcile / aborted
  settle_state      TEXT NOT NULL DEFAULT 'pending' CHECK (settle_state IN ('pending', 'concluded', 'reconcile', 'aborted')),
  -- 停止意图（调度器送出的 cancel.reason）；空串表示没有
  stop_intent       TEXT NOT NULL DEFAULT '',
  -- 未决说明（核对原因等）与脱敏的 stderr 末尾（失败诊断用）
  settle_detail     TEXT NOT NULL DEFAULT '',
  stderr_tail       TEXT NOT NULL DEFAULT '',
  created_at        INTEGER NOT NULL,
  updated_at        INTEGER NOT NULL,
  UNIQUE (task_id, generation)
);
CREATE INDEX idx_worker_runs_task ON worker_runs (task_id, execution_round, generation);
CREATE INDEX idx_worker_runs_open ON worker_runs (settle_state) WHERE settle_state = 'pending';

-- 一次会话里提交过的提交号（data-model 第 1 节 worker_submissions）。
CREATE TABLE worker_submissions (
  scope_id       TEXT NOT NULL,
  session_id     TEXT NOT NULL,
  submission_id  TEXT NOT NULL,
  task_id        INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  execution_round INTEGER NOT NULL CHECK (execution_round >= 1),
  -- 状态：before_send（已持久化、尚未发给 SDK）→ submitted（SDK 已收）→ ended（回合结束）
  --       / reconcile（结果不明，待核对）
  state          TEXT NOT NULL DEFAULT 'before_send' CHECK (state IN ('before_send', 'submitted', 'ended', 'reconcile')),
  turn_id        TEXT NOT NULL DEFAULT '',
  created_at     INTEGER NOT NULL,
  updated_at     INTEGER NOT NULL,
  PRIMARY KEY (scope_id, session_id, submission_id)
);
CREATE INDEX idx_worker_submissions_task ON worker_submissions (task_id, execution_round);

-- 任务级单调序号的脱敏事件（data-model 第 1 节 worker_events）。seq 同一任务内从 1 连续递增；
-- 变更与事件在同一事务里写，回滚不占号。SDK 事件按 (scope_id, session_id, source_cursor) 去重。
CREATE TABLE worker_events (
  task_id         INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  seq             INTEGER NOT NULL CHECK (seq >= 1),
  execution_round INTEGER NOT NULL DEFAULT 1 CHECK (execution_round >= 1),
  run_id          TEXT,
  at              INTEGER NOT NULL,
  -- 事件种类：progress / interaction / decision / run_start / run_end / submission / ...
  kind            TEXT NOT NULL,
  -- 脱敏摘要（一句可读的话；不含工具参数、正文原文、凭据）
  summary         TEXT NOT NULL DEFAULT '',
  -- 业务引用（JSON 对象；如 {"runId":..,"generation":..,"interactionId":..}）
  refs            TEXT NOT NULL DEFAULT '{}',
  -- SDK 来源游标（用于去重；无来源为空）
  source_cursor   INTEGER,
  PRIMARY KEY (task_id, seq)
);
CREATE INDEX idx_worker_events_kind ON worker_events (task_id, kind, seq);
CREATE INDEX idx_worker_events_source ON worker_events (task_id, source_cursor) WHERE source_cursor IS NOT NULL;
