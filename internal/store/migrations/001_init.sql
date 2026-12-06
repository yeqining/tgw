-- 001_init.sql：初始表结构。实体与约束见 specs/001-token-gateway/data-model.md 第 2 节。
CREATE TABLE settings (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

CREATE TABLE upstreams (
  id                 INTEGER PRIMARY KEY AUTOINCREMENT,
  name               TEXT NOT NULL UNIQUE,
  base_url           TEXT NOT NULL,
  protocol           TEXT NOT NULL CHECK (protocol IN ('openai', 'anthropic')),
  credential_ct      BLOB NOT NULL,
  credential_nonce   BLOB NOT NULL,
  credential_hint    TEXT NOT NULL DEFAULT '',
  is_subscription    INTEGER NOT NULL DEFAULT 0,
  connect_timeout_ms INTEGER,
  response_timeout_ms INTEGER,
  note               TEXT NOT NULL DEFAULT '',
  created_at         INTEGER NOT NULL,
  updated_at         INTEGER NOT NULL
);

CREATE TABLE upstream_models (
  upstream_id INTEGER NOT NULL REFERENCES upstreams(id) ON DELETE CASCADE,
  model       TEXT NOT NULL,
  PRIMARY KEY (upstream_id, model)
);

CREATE TABLE quota_rules (
  id                INTEGER PRIMARY KEY AUTOINCREMENT,
  upstream_id       INTEGER NOT NULL REFERENCES upstreams(id) ON DELETE CASCADE,
  name              TEXT NOT NULL DEFAULT '',
  match_status      INTEGER,
  match_body_keyword TEXT NOT NULL DEFAULT '',
  cooldown_ms       INTEGER,
  enabled           INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE token_groups (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  model_name TEXT NOT NULL UNIQUE,
  note       TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE TABLE group_members (
  token_group_id INTEGER NOT NULL REFERENCES token_groups(id) ON DELETE CASCADE,
  upstream_id    INTEGER NOT NULL REFERENCES upstreams(id) ON DELETE CASCADE,
  upstream_model TEXT NOT NULL,
  weight         INTEGER NOT NULL DEFAULT 1 CHECK (weight >= 1),
  PRIMARY KEY (token_group_id, upstream_id)
);

CREATE TABLE issued_keys (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  name        TEXT NOT NULL UNIQUE,
  key_hash    BLOB NOT NULL UNIQUE,
  key_hint    TEXT NOT NULL,
  status      TEXT NOT NULL CHECK (status IN ('active', 'disabled', 'revoked')),
  expires_at  INTEGER,
  created_at  INTEGER NOT NULL,
  revoked_at  INTEGER,
  last_used_at INTEGER
);

CREATE TABLE key_groups (
  key_id         INTEGER NOT NULL REFERENCES issued_keys(id) ON DELETE CASCADE,
  token_group_id INTEGER NOT NULL REFERENCES token_groups(id) ON DELETE CASCADE,
  PRIMARY KEY (key_id, token_group_id)
);

CREATE TABLE thresholds (
  id             INTEGER PRIMARY KEY AUTOINCREMENT,
  owner_type     TEXT NOT NULL CHECK (owner_type IN ('upstream', 'issued_key')),
  owner_id       INTEGER NOT NULL,
  name           TEXT NOT NULL,
  unit           TEXT NOT NULL DEFAULT 'requests',
  window_kind    TEXT NOT NULL CHECK (window_kind IN ('fixed', 'sliding', 'calendar')),
  window_size_ms INTEGER NOT NULL,
  timezone       TEXT NOT NULL DEFAULT '',
  limit_count    INTEGER NOT NULL,
  mode           TEXT NOT NULL DEFAULT 'enforce' CHECK (mode IN ('enforce', 'observe')),
  created_at     INTEGER NOT NULL,
  updated_at     INTEGER NOT NULL,
  UNIQUE (owner_type, owner_id, name)
);

-- 固定窗口与日历对齐窗口的当前窗口；滑动窗口不用这张表。
CREATE TABLE threshold_windows (
  threshold_id     INTEGER PRIMARY KEY REFERENCES thresholds(id) ON DELETE CASCADE,
  window_start     INTEGER NOT NULL,
  window_end       INTEGER NOT NULL,
  count            INTEGER NOT NULL DEFAULT 0,
  enforced_since   INTEGER,
  last_triggered_at INTEGER
);

-- 调用与阈值的扣减关系：保证一次调用对一条阈值只计一次；滑动窗口按它统计在窗用量。
CREATE TABLE call_threshold_charges (
  request_id   TEXT NOT NULL,
  threshold_id INTEGER NOT NULL REFERENCES thresholds(id) ON DELETE CASCADE,
  charged_at   INTEGER NOT NULL,
  refunded_at  INTEGER,
  PRIMARY KEY (request_id, threshold_id)
);
CREATE INDEX idx_charges_threshold_time ON call_threshold_charges (threshold_id, charged_at);

-- 上游运行状态快照：健康状态在内存里维护，每次迁移时写入，进程重启时据此恢复。
CREATE TABLE upstream_runtime (
  upstream_id           INTEGER PRIMARY KEY REFERENCES upstreams(id) ON DELETE CASCADE,
  pinned_off            INTEGER NOT NULL DEFAULT 0,
  auto_state            TEXT NOT NULL DEFAULT 'serving',
  eject_reason          TEXT,
  ejected_at            INTEGER,
  recover_at            INTEGER,
  consecutive_failures  INTEGER NOT NULL DEFAULT 0,
  consecutive_ejections INTEGER NOT NULL DEFAULT 0,
  in_recovery           INTEGER NOT NULL DEFAULT 0,
  recovery_successes    INTEGER NOT NULL DEFAULT 0,
  backoff_until         INTEGER,
  backoff_streak        INTEGER NOT NULL DEFAULT 0,
  needs_manual          INTEGER NOT NULL DEFAULT 0,
  last_probe_at         INTEGER,
  last_probe_ok         INTEGER,
  last_error_hint       TEXT NOT NULL DEFAULT ''
);

CREATE TABLE calls (
  request_id       TEXT PRIMARY KEY,
  started_at       INTEGER NOT NULL,
  finished_at      INTEGER NOT NULL,
  key_id           INTEGER,
  key_name         TEXT NOT NULL DEFAULT '',
  token_group_id   INTEGER,
  model_name       TEXT NOT NULL DEFAULT '',
  inbound_protocol TEXT NOT NULL,
  converted        INTEGER NOT NULL DEFAULT 0,
  switched         INTEGER NOT NULL DEFAULT 0,
  outcome          TEXT NOT NULL,
  http_status      INTEGER NOT NULL DEFAULT 0,
  error_code       TEXT NOT NULL DEFAULT '',
  error_hint       TEXT NOT NULL DEFAULT '',
  attempt_count    INTEGER NOT NULL DEFAULT 0,
  input_tokens     INTEGER,
  output_tokens    INTEGER,
  is_probe         INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_calls_started ON calls (started_at);

CREATE TABLE call_attempts (
  request_id    TEXT NOT NULL REFERENCES calls(request_id) ON DELETE CASCADE,
  seq           INTEGER NOT NULL,
  upstream_id   INTEGER,
  upstream_name TEXT NOT NULL DEFAULT '',
  started_at    INTEGER NOT NULL,
  finished_at   INTEGER NOT NULL,
  first_byte_ms INTEGER,
  outcome       TEXT NOT NULL,
  http_status   INTEGER,
  input_tokens  INTEGER,
  output_tokens INTEGER,
  PRIMARY KEY (request_id, seq)
);

CREATE TABLE events (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  at          INTEGER NOT NULL,
  type        TEXT NOT NULL,
  object_type TEXT NOT NULL DEFAULT '',
  object_id   INTEGER NOT NULL DEFAULT 0,
  object_name TEXT NOT NULL DEFAULT '',
  reason      TEXT NOT NULL DEFAULT '',
  source      TEXT NOT NULL DEFAULT '',
  detail      TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_events_at ON events (at);
