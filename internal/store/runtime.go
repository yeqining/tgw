package store

import (
	"context"
	"database/sql"

	"tgw/internal/model"
)

// runtimeColumns 里不含两类旧列，它们留在表里只为回溯：last_probe_*（迁移 003 之后不再读写），
// 以及 consecutive_failures、consecutive_ejections、in_recovery、recovery_successes、backoff_until、backoff_streak
// （迁移 009 之后按模型记在 member_runtime 里）。
const runtimeColumns = `upstream_id, pinned_off, auto_state, eject_reason, ejected_at, recover_at, needs_manual,
	last_request_at, last_request_ok, last_request_outcome, last_error_hint`

// memberColumns 是 member_runtime 的全部列；一行是一个「上游 + 模型」（data-model.md 2.10 节）。
const memberColumns = `upstream_id, model, auto_state, eject_reason, ejected_at, recover_at, consecutive_failures,
	consecutive_ejections, in_recovery, recovery_successes, backoff_until, backoff_streak, needs_manual, last_error_hint`

func scanRuntime(sc rowScanner, r *model.UpstreamRuntime) error {
	var pinned, manual int64
	var reason, requestOutcome, hint sql.NullString
	var ejected, recover, requestAt, requestOK sql.NullInt64
	if err := sc.Scan(&r.UpstreamID, &pinned, &r.AutoState, &reason, &ejected, &recover, &manual,
		&requestAt, &requestOK, &requestOutcome, &hint); err != nil {
		return mapErr(err)
	}
	r.PinnedOff = pinned != 0
	r.NeedsManual = manual != 0
	r.EjectReason = model.EjectReason(reason.String)
	r.EjectedAt = ptrI64(ejected)
	r.RecoverAt = ptrI64(recover)
	r.LastRequestAt = ptrI64(requestAt)
	r.LastRequestOK = ptrBool(requestOK)
	r.LastRequestOutcome = model.AttemptOutcome(requestOutcome.String)
	r.LastErrorHint = hint.String
	return nil
}

// SaveRuntime 写入上游级运行状态的快照。健康状态主要在内存里维护，每次状态迁移后调用本方法落盘。
func (s *Store) SaveRuntime(ctx context.Context, r *model.UpstreamRuntime) error {
	var ejected, recover, requestAt, requestOK any
	if r.EjectedAt != nil {
		ejected = *r.EjectedAt
	}
	if r.RecoverAt != nil {
		recover = *r.RecoverAt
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
		(`+runtimeColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(upstream_id) DO UPDATE SET pinned_off = excluded.pinned_off, auto_state = excluded.auto_state,
		eject_reason = excluded.eject_reason, ejected_at = excluded.ejected_at, recover_at = excluded.recover_at,
		needs_manual = excluded.needs_manual, last_request_at = excluded.last_request_at,
		last_request_ok = excluded.last_request_ok, last_request_outcome = excluded.last_request_outcome,
		last_error_hint = excluded.last_error_hint`,
		r.UpstreamID, r.PinnedOff, r.AutoState, reason, ejected, recover, r.NeedsManual,
		requestAt, requestOK, outcome, r.LastErrorHint)
	return err
}

// LoadRuntimes 返回全部上游级运行状态的快照，供启动时恢复。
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

func scanMember(sc rowScanner, r *model.MemberRuntime) error {
	var inRec, manual int64
	var reason, hint sql.NullString
	var ejected, recover, backoff sql.NullInt64
	if err := sc.Scan(&r.UpstreamID, &r.Model, &r.AutoState, &reason, &ejected, &recover,
		&r.ConsecutiveFailures, &r.ConsecutiveEjections, &inRec, &r.RecoverySuccesses,
		&backoff, &r.BackoffStreak, &manual, &hint); err != nil {
		return mapErr(err)
	}
	r.InRecovery = inRec != 0
	r.NeedsManual = manual != 0
	r.EjectReason = model.EjectReason(reason.String)
	r.EjectedAt = ptrI64(ejected)
	r.RecoverAt = ptrI64(recover)
	r.BackoffUntil = ptrI64(backoff)
	r.LastErrorHint = hint.String
	return nil
}

// SaveMemberRuntime 写入一个成员（上游 + 模型）运行状态的快照。
func (s *Store) SaveMemberRuntime(ctx context.Context, r *model.MemberRuntime) error {
	var ejected, recover, backoff any
	if r.EjectedAt != nil {
		ejected = *r.EjectedAt
	}
	if r.RecoverAt != nil {
		recover = *r.RecoverAt
	}
	if r.BackoffUntil != nil {
		backoff = *r.BackoffUntil
	}
	var reason any
	if r.EjectReason != "" {
		reason = string(r.EjectReason)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO member_runtime
		(`+memberColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(upstream_id, model) DO UPDATE SET auto_state = excluded.auto_state,
		eject_reason = excluded.eject_reason, ejected_at = excluded.ejected_at, recover_at = excluded.recover_at,
		consecutive_failures = excluded.consecutive_failures, consecutive_ejections = excluded.consecutive_ejections,
		in_recovery = excluded.in_recovery, recovery_successes = excluded.recovery_successes,
		backoff_until = excluded.backoff_until, backoff_streak = excluded.backoff_streak,
		needs_manual = excluded.needs_manual, last_error_hint = excluded.last_error_hint`,
		r.UpstreamID, r.Model, r.AutoState, reason, ejected, recover,
		r.ConsecutiveFailures, r.ConsecutiveEjections, r.InRecovery, r.RecoverySuccesses,
		backoff, r.BackoffStreak, r.NeedsManual, r.LastErrorHint)
	return err
}

// LoadMemberRuntimes 返回全部成员运行状态的快照，供启动时恢复。
func (s *Store) LoadMemberRuntimes(ctx context.Context) ([]*model.MemberRuntime, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+memberColumns+" FROM member_runtime ORDER BY upstream_id, model")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.MemberRuntime
	for rows.Next() {
		r := &model.MemberRuntime{}
		if err := scanMember(rows, r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
