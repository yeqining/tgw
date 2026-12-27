-- 012_worker_budget.sql：v0.4 请求前预扣与断点计时要的持久状态（specs/006-openworker-execution/data-model.md
-- 第 2、3 节；实施细则在 contracts/execution.md 第 9 节）。T505b 交付：
--   worker_reservations  每一次成功预扣一行：业务键、扣减向量、预算版本
--   worker_decisions     判重域 (task_id, request_id)：本迁移只用 extend_budget
--   worker_bindings      加列：预算总额、已用量、预算版本、活动毫秒、尝试编号
--   worker_runs          加列：这一代进程的活动时长
--
-- 三种计数分开存放（data-model 第 2 节）：预算（这里是预扣记录与已用量）、用量（网关调用记录，按 task_run_id
-- 归属）、时限（活动毫秒）。预扣数不能代替 token 用量（FR-504）。
--
-- 约定与 011 相同：时间一律 Unix 毫秒；布尔存 0/1；JSON 文本列以 '{}' 表示空。
-- 列改动一律走新迁移，不回头改 011（plan.md 第 5 节）。

-- 每一次成功预扣一行（data-model 第 3 节第 3 条）。只有允许的预扣写行：被拒的预扣不扣、不占这个键
-- （「预算不足的拒绝仅记录待办与事件，不占成功预扣唯一键」），拒绝的结果进事件。
-- 主键就是查重的业务键：同一个 (轮次, 种类, 操作号) 的第二条插入被拒绝——并发抢最后一份时只有一个成功
-- （SC-511），重放同一条请求读到的是原来那一行、不重新发放许可（契约 9.5）。
CREATE TABLE worker_reservations (
  task_id          INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  execution_round  INTEGER NOT NULL CHECK (execution_round >= 1),
  -- model / tool / debug。T505b 只写入 model；另两种的列在这里先建好（T506 起才有发起点）
  kind             TEXT NOT NULL CHECK (kind IN ('model', 'tool', 'debug')),
  -- 业务键：模型请求是引擎一次发送的稳定 ID（CallContext.action），工具与调试是动作键
  operation_id     TEXT NOT NULL,
  -- 发起它的那一代进程（重放时用它核对是不是同一次执行）
  run_id           TEXT NOT NULL REFERENCES task_runs(run_id) ON DELETE CASCADE,
  -- 参数指纹：同一个操作号带着不同参数再来时是冲突，不是重放
  fingerprint      TEXT NOT NULL,
  -- 扣减向量：模型请求 (1,0,0)，实际执行的工具 (0,1,0)，调试 (0,1,1)
  cost_model       INTEGER NOT NULL DEFAULT 0 CHECK (cost_model >= 0),
  cost_tool        INTEGER NOT NULL DEFAULT 0 CHECK (cost_tool >= 0),
  cost_debug       INTEGER NOT NULL DEFAULT 0 CHECK (cost_debug >= 0),
  -- 预扣时的预算版本（每次追加加 1）
  budget_version   INTEGER NOT NULL CHECK (budget_version >= 0),
  -- 0/1。这个迁移之后写进来的行都是 1；留着这一列是因为数据模型把它列为本表的事实之一
  allowed          INTEGER NOT NULL DEFAULT 1 CHECK (allowed IN (0, 1)),
  reason           TEXT NOT NULL DEFAULT '',
  created_at       INTEGER NOT NULL,
  PRIMARY KEY (task_id, execution_round, kind, operation_id)
);
CREATE INDEX idx_worker_reservations_run ON worker_reservations (run_id);

-- 判重域 (task_id, request_id)，跨轮次唯一（data-model 第 1 节）。交互、追加、撤权和清除请求共用：
-- 同一个请求号重放得到原结果，不重复生效。T505b 只写入 extend_budget，其余动作随 T506、T507 加入。
CREATE TABLE worker_decisions (
  task_id          INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  request_id       TEXT NOT NULL,
  -- 动作：extend_budget（T505b）；交互、撤权、清除随后续任务加入
  action           TEXT NOT NULL,
  -- 规范化请求的摘要：同请求号、不同摘要是冲突（409），不是重放
  request_hash     TEXT NOT NULL,
  execution_round  INTEGER NOT NULL CHECK (execution_round >= 1),
  -- 动作涉及的版本：extend_budget 是这次追加之后的预算版本
  version          INTEGER NOT NULL DEFAULT 0 CHECK (version >= 0),
  -- 响应状态（HTTP 语义的短词）：applied（首次成功）/ rejected（业务上拒绝，如过期）/ conflict
  status           TEXT NOT NULL CHECK (status IN ('applied', 'rejected', 'conflict')),
  -- 脱敏结果（JSON 对象；如追加后的余额）。不含凭据、正文原文或工具参数
  result           TEXT NOT NULL DEFAULT '{}',
  created_at       INTEGER NOT NULL,
  PRIMARY KEY (task_id, request_id)
);

-- 绑定（每个执行轮次一行）上的预算与时限。旧行取默认值：预算 0、已用量 0、版本 0、活动毫秒 0。
--   预算的默认值 32 / 64 / 3 在轮次开始时由调度器写入（T505 已把它写进 start.budget），不在迁移里写死：
--    迁移只保证「没有负数」和「旧行是零」。
--   已用量按轮次累计：审批、回答、进程重启、续作、额度恢复、重试都沿用同一份；确认返工开新轮才新分配一份。
--   active_ms 是这一轮的活动毫秒（跨进程累计）；尝试编号见 data-model 第 2 节（失败重试开始新的尝试）。
ALTER TABLE worker_bindings ADD COLUMN budget_model   INTEGER NOT NULL DEFAULT 0 CHECK (budget_model >= 0);
ALTER TABLE worker_bindings ADD COLUMN budget_tool    INTEGER NOT NULL DEFAULT 0 CHECK (budget_tool >= 0);
ALTER TABLE worker_bindings ADD COLUMN budget_debug   INTEGER NOT NULL DEFAULT 0 CHECK (budget_debug >= 0);
ALTER TABLE worker_bindings ADD COLUMN used_model     INTEGER NOT NULL DEFAULT 0 CHECK (used_model >= 0);
ALTER TABLE worker_bindings ADD COLUMN used_tool      INTEGER NOT NULL DEFAULT 0 CHECK (used_tool >= 0);
ALTER TABLE worker_bindings ADD COLUMN used_debug     INTEGER NOT NULL DEFAULT 0 CHECK (used_debug >= 0);
ALTER TABLE worker_bindings ADD COLUMN budget_version INTEGER NOT NULL DEFAULT 0 CHECK (budget_version >= 0);
ALTER TABLE worker_bindings ADD COLUMN active_ms      INTEGER NOT NULL DEFAULT 0 CHECK (active_ms >= 0);
ALTER TABLE worker_bindings ADD COLUMN attempt        INTEGER NOT NULL DEFAULT 1 CHECK (attempt >= 1);

-- 每代进程一行上的活动时长：运行中每秒固化一次，回收时补齐尾段（data-model 第 3 节第 5 条）。
ALTER TABLE worker_runs ADD COLUMN active_ms INTEGER NOT NULL DEFAULT 0 CHECK (active_ms >= 0);
