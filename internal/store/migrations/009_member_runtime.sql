-- 009_member_runtime.sql：健康判定改为按「上游 + 模型」进行（规格 FR-013 到 FR-020，data-model.md 2.10 节）。
-- 新表 member_runtime 为每个「上游 + 模型」保存一份自动健康状态；upstream_runtime 只留上游级的状态
-- （人工下架、凭据失效、阈值达到上限、最近请求结果）。
CREATE TABLE member_runtime (
  upstream_id           INTEGER NOT NULL REFERENCES upstreams(id) ON DELETE CASCADE,
  model                 TEXT NOT NULL,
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
  last_error_hint       TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (upstream_id, model)
);

-- 升级前按上游记的按模型状态分摊到该上游的每一个模型上，升级不会让原本下架的上游突然回到流量里。
-- 一、因故障、配额耗尽或模型不存在下架：每个模型都下架，带着同样的开始时刻与预计恢复时刻。
INSERT INTO member_runtime (upstream_id, model, auto_state, eject_reason, ejected_at, recover_at, consecutive_failures,
  consecutive_ejections, in_recovery, recovery_successes, backoff_until, backoff_streak, needs_manual, last_error_hint)
SELECT r.upstream_id, m.model, 'ejected', r.eject_reason, r.ejected_at, r.recover_at, r.consecutive_failures,
  r.consecutive_ejections, r.in_recovery, r.recovery_successes, r.backoff_until, r.backoff_streak, r.needs_manual, r.last_error_hint
FROM upstream_runtime r JOIN upstream_models m ON m.upstream_id = r.upstream_id
WHERE r.auto_state = 'ejected' AND r.eject_reason IN ('failure', 'quota_exhausted', 'model_not_found');

-- 二、在架但带着按模型的状态（限流退避、恢复期、连续失败计数）：复制到每个模型。
INSERT INTO member_runtime (upstream_id, model, auto_state, eject_reason, ejected_at, recover_at, consecutive_failures,
  consecutive_ejections, in_recovery, recovery_successes, backoff_until, backoff_streak, needs_manual, last_error_hint)
SELECT r.upstream_id, m.model, 'serving', NULL, NULL, NULL, r.consecutive_failures,
  r.consecutive_ejections, r.in_recovery, r.recovery_successes, r.backoff_until, r.backoff_streak, 0, r.last_error_hint
FROM upstream_runtime r JOIN upstream_models m ON m.upstream_id = r.upstream_id
WHERE r.auto_state = 'serving'
  AND (r.backoff_until IS NOT NULL OR r.in_recovery != 0 OR r.consecutive_failures != 0 OR r.backoff_streak != 0);

-- 三、上游级只留人工下架、凭据失效与阈值下架，其余列清空（旧列留在表里只为回溯）。
UPDATE upstream_runtime SET auto_state = 'serving', eject_reason = NULL, ejected_at = NULL, recover_at = NULL,
  consecutive_failures = 0, consecutive_ejections = 0, in_recovery = 0, recovery_successes = 0,
  backoff_until = NULL, backoff_streak = 0, needs_manual = 0
WHERE auto_state = 'serving' OR eject_reason IS NULL OR eject_reason IN ('failure', 'quota_exhausted', 'model_not_found');
