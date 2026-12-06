package store

import (
	"context"
	"database/sql"

	"tgw/internal/model"
)

const runtimeColumns = `upstream_id, pinned_off, auto_state, eject_reason, ejected_at, recover_at,
	consecutive_failures, consecutive_ejections, in_recovery, recovery_successes,
	backoff_until, backoff_streak, needs_manual, last_probe_at, last_probe_ok, last_error_hint`

func scanRuntime(sc rowScanner, r *model.UpstreamRuntime) error {
	var pinned, inRec, manual int64
	var ejected, recover, backoff, probeAt, probeOK sql.NullInt64
	var reason sql.NullString
	var hint sql.NullString
	if err := sc.Scan(&r.UpstreamID, &pinned, &r.AutoState, &reason, &ejected, &recover,
		&r.ConsecutiveFailures, &r.ConsecutiveEjections, &inRec, &r.RecoverySuccesses,
		&backoff, &r.BackoffStreak, &manual, &probeAt, &probeOK, &hint); err != nil {
		return mapErr(err)
	}
	r.PinnedOff = pinned != 0
	r.InRecovery = inRec != 0
	r.NeedsManual = manual != 0
	r.EjectReason = model.EjectReason(reason.String)
	r.EjectedAt = ptrI64(ejected)
	r.RecoverAt = ptrI64(recover)
	r.BackoffUntil = ptrI64(backoff)
	r.LastProbeAt = ptrI64(probeAt)
	r.LastProbeOK = ptrBool(probeOK)
	r.LastErrorHint = hint.String
	return nil
}

// SaveRuntime 写入上游运行状态的快照。健康状态主要在内存里维护，每次状态迁移后调用本方法落盘。
func (s *Store) SaveRuntime(ctx context.Context, r *model.UpstreamRuntime) error {
	var ejected, recover, backoff, probeAt, probeOK any
	if r.EjectedAt != nil {
		ejected = *r.EjectedAt
	}
	if r.RecoverAt != nil {
		recover = *r.RecoverAt
	}
	if r.BackoffUntil != nil {
		backoff = *r.BackoffUntil
	}
	if r.LastProbeAt != nil {
		probeAt = *r.LastProbeAt
	}
	if r.LastProbeOK != nil {
		probeOK = *r.LastProbeOK
	}
	var reason any
	if r.EjectReason != "" {
		reason = string(r.EjectReason)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO upstream_runtime
		(`+runtimeColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(upstream_id) DO UPDATE SET pinned_off = excluded.pinned_off, auto_state = excluded.auto_state,
		eject_reason = excluded.eject_reason, ejected_at = excluded.ejected_at, recover_at = excluded.recover_at,
		consecutive_failures = excluded.consecutive_failures, consecutive_ejections = excluded.consecutive_ejections,
		in_recovery = excluded.in_recovery, recovery_successes = excluded.recovery_successes,
		backoff_until = excluded.backoff_until, backoff_streak = excluded.backoff_streak,
		needs_manual = excluded.needs_manual, last_probe_at = excluded.last_probe_at,
		last_probe_ok = excluded.last_probe_ok, last_error_hint = excluded.last_error_hint`,
		r.UpstreamID, r.PinnedOff, r.AutoState, reason, ejected, recover,
		r.ConsecutiveFailures, r.ConsecutiveEjections, r.InRecovery, r.RecoverySuccesses,
		backoff, r.BackoffStreak, r.NeedsManual, probeAt, probeOK, r.LastErrorHint)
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
