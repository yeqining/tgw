-- 020_workbench.sql：v0.5 OpenWorker 任务工作台的启用状态与专属对外 Key（008 T712、
-- specs/008-openworker-workbench/contracts/workbench-api.md 第 2 节、data-model.md 第 1 节）。
-- 只有一行（id = 1）；不保存任务、会话、计划或收件箱，也不新增任务表。
--   enabled    是否启用（停用后保留 key_id、group_id、key_mask 与密文，重新启用同组时复用同一个 Key）
--   key_id     专属对外 Key 在 issued_keys 里的编号
--   group_id   专属 Key 绑定的 Token 组（主组）
--   key_mask   专属 Key 的掩码（与 issued_keys.key_hint 相同，方便状态接口直接读）
--   key_ct / key_nonce  专属 Key 明文的 AES-256-GCM 密文与随机数（附加认证数据绑定 key_id），
--               只在内存里解出给侧车进程环境，库里不保存明文
CREATE TABLE workbench_state (
  id         INTEGER PRIMARY KEY CHECK (id = 1),
  enabled    INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
  key_id     INTEGER NOT NULL DEFAULT 0 CHECK (key_id >= 0),
  group_id   INTEGER NOT NULL DEFAULT 0 CHECK (group_id >= 0),
  key_mask   TEXT NOT NULL DEFAULT '',
  key_ct     BLOB,
  key_nonce  BLOB,
  updated_at INTEGER NOT NULL
);
