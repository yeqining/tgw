package store

import (
	"context"
	"database/sql"

	"tgw/internal/model"
)

// 列清单里不含 last_probe_*：迁移 003 之后它们不再读写，旧列留在表里只为回溯。
const runtimeColumns = `upstream_id, pinned_off, auto_state, eject_reason, ejected_at, recover_at,
	consecutive_failures, consecutive_ejections, in_recovery, recovery_successes,
	backoff_until, backoff_streak, needs_manual, last_request_at, last_request_ok, last_request_outcome, last_error_hint`

func scanRuntime(sc rowScanner, r *model.UpstreamRuntime) error {
	var pinned, inRec, manual int64
	var ejected, recover, backoff, requestAt, requestOK sql.NullInt64
	var reason, requestOutcome, hint sql.NullString
	if err := sc.Scan(&r.UpstreamID, &pinned, &r.AutoState, &reason, &ejected, &recover,
		&r.ConsecutiveFailures, &r.ConsecutiveEjections, &inRec, &r.RecoverySuccesses,
		&backoff, &r.BackoffStreak, &manual, &requestAt, &requestOK, &requestOutcome, &hint); err != nil {
		return mapErr(err)
	}
	r.PinnedOff = pinned != 0
	r.InRecovery = inRec != 0
	r.NeedsManual = manual != 0
	r.EjectReason = model.EjectReason(reason.String)
	r.EjectedAt = ptrI64(ejected)
	r.RecoverAt = ptrI64(recover)
	r.BackoffUntil = ptrI64(backoff)
	r.LastRequestAt = ptrI64(requestAt)
	r.LastRequestOK = ptrBool(requestOK)
	r.LastRequestOutcome = model.AttemptOutcome(requestOutcome.String)
	r.LastErrorHint = hint.String
	return nil
}

// SaveRuntime 写入上游运行状态的快照。健康状态主要在内存里维护，每次状态迁移后调用本方法落盘。
func (s *Store) SaveRuntime(ctx context.Context, r *model.UpstreamRuntime) error {
	var ejected, recover, backoff, requestAt, requestOK any
	if r.EjectedAt != nil {
		ejected = *r.EjectedAt
	}
	if r.RecoverAt != nil {
		recover = *r.RecoverAt
	}
	if r.BackoffUntil != nil {
		backoff = *r.BackoffUntil
	}
	if r.LastRequestAt != nil {
		requestAt = *r.LastRequestAt
	}
	if r.LastRequestOK != nil {
		requestOK = *r.LastRequestOK
	}
	var reason, outcome any
	if r.EjectReason != "" {
		reason = string(r.EjectReason)
	}
	if r.LastRequestOutcome != "" {
		outcome = string(r.LastRequestOutcome)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO upstream_runtime
		(`+runtimeColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(upstream_id) DO UPDATE SET pinned_off = excluded.pinned_off, auto_state = excluded.auto_state,
		eject_reason = excluded.eject_reason, ejected_at = excluded.ejected_at, recover_at = excluded.recover_at,
		consecutive_failures = excluded.consecutive_failures, consecutive_ejections = excluded.consecutive_ejections,
		in_recovery = excluded.in_recovery, recovery_successes = excluded.recovery_successes,
		backoff_until = excluded.backoff_until, backoff_streak = excluded.backoff_streak,
		needs_manual = excluded.needs_manual, last_request_at = excluded.last_request_at,
		last_request_ok = excluded.last_request_ok, last_request_outcome = excluded.last_request_outcome,
		last_error_hint = excluded.last_error_hint`,
		r.UpstreamID, r.PinnedOff, r.AutoState, reason, ejected, recover,
		r.ConsecutiveFailures, r.ConsecutiveEjections, r.InRecovery, r.RecoverySuccesses,
		backoff, r.BackoffStreak, r.NeedsManual, requestAt, requestOK, outcome, r.LastErrorHint)
	return err
}

// LoadRuntimes 返回全部上游的运行状态快照，供启动时恢复。
func (s *Store) LoadRuntimes(ctx context.Context) (map[int64]*model.UpstreamRuntime, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+runtimeColumns+" FROM upstream_runtime")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]*model.UpstreamRuntime{}
	for rows.Next() {
		r := &model.UpstreamRuntime{}
		if err := scanRuntime(rows, r); err != nil {
			return nil, err
		}
		out[r.UpstreamID] = r
	}
	return out, rows.Err()
}
