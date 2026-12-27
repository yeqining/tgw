package store

// 任务级决定版本、决定记录、策略收紧与重新规划的剩余目标（006 契约第 12 节；T507）。
// 与 worker_tools.go 的约定相同：全部是 *Tx 方法，tx 为 nil 时自己开事务，否则沿用调用方的事务。

import (
	"context"
	"database/sql"
	"errors"

	"tgw/internal/model"
)

// BumpWorkerVersionTx 把任务级决定版本加 1 并返回新版本（契约 12.1）。调用方的事务里与业务变更同一次提交。
func (s *Store) BumpWorkerVersionTx(ctx context.Context, tx *sql.Tx, taskID int64) (int, error) {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return 0, err
	}
	now := s.Now()
	wt, err := ensureWorkerTaskTx(ctx, own, taskID, now)
	if err != nil {
		return 0, finish(err)
	}
	if _, err := own.ExecContext(ctx, `UPDATE worker_tasks SET version = version + 1, updated_at = ? WHERE task_id = ?`, now, taskID); err != nil {
		return 0, finish(err)
	}
	return wt.Version + 1, finish(nil)
}

// GetWorkerDecisionTx 读一条决定记录（没有返回 nil, nil）。
func (s *Store) GetWorkerDecisionTx(ctx context.Context, tx *sql.Tx, taskID int64, requestID string) (*model.WorkerDecision, error) {
	d := &model.WorkerDecision{}
	err := s.queryer(tx).QueryRowContext(ctx,
		`SELECT task_id, request_id, action, request_hash, execution_round, version, status, result, created_at
		   FROM worker_decisions WHERE task_id = ? AND request_id = ?`, taskID, requestID).
		Scan(&d.TaskID, &d.RequestID, &d.Action, &d.RequestHash, &d.ExecutionRound, &d.Version, &d.Status, &d.Result, &d.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return d, err
}

// RecordWorkerDecisionTx 写一条已生效的决定记录（首次成功与业务变更同事务，契约 12.2）。同一个请求号已有
// 记录返回 ErrConflict——判重由调用方先做，这里只是兜底。
func (s *Store) RecordWorkerDecisionTx(ctx context.Context, tx *sql.Tx, d *model.WorkerDecision) error {
	if d.RequestID == "" || d.RequestHash == "" || d.Action == "" {
		return errors.New("决定记录缺少请求号、摘要或动作")
	}
	if d.Status == "" {
		d.Status = "applied"
	}
	if d.Result == "" {
		d.Result = "{}"
	}
	d.CreatedAt = s.Now()
	_, err := s.queryer(tx).ExecContext(ctx,
		`INSERT INTO worker_decisions (task_id, request_id, action, request_hash, execution_round, version, status, result, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.TaskID, d.RequestID, d.Action, d.RequestHash, d.ExecutionRound, d.Version, d.Status, d.Result, d.CreatedAt)
	return mapErr(err)
}

// RestrictWorkerPolicyTx 收紧策略（契约 12.6）：要求绑定的策略版本仍是 expectVersion（期间没有别的收紧），
// 写回新策略、摘要并把版本加 1。版本不符返回 ErrWorkerConflict，什么都不改。
func (s *Store) RestrictWorkerPolicyTx(ctx context.Context, tx *sql.Tx, taskID int64, round, expectVersion int, policyJSON, digest string) error {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	res, err := own.ExecContext(ctx,
		`UPDATE worker_bindings SET policy = ?, policy_digest = ?, policy_version = policy_version + 1, updated_at = ?
		  WHERE task_id = ? AND execution_round = ? AND policy_version = ?`,
		policyJSON, digest, s.Now(), taskID, round, expectVersion)
	if err != nil {
		return finish(err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return finish(ErrWorkerConflict)
	}
	return finish(nil)
}

// SetWorkerReplanGoalTx 写或清空重新规划的剩余目标（契约 12.7）：下一次启动取走后清空。
func (s *Store) SetWorkerReplanGoalTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, goal string) error {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	res, err := own.ExecContext(ctx,
		`UPDATE worker_bindings SET replan_goal = ?, updated_at = ? WHERE task_id = ? AND execution_round = ?`,
		goal, s.Now(), taskID, round)
	if err != nil {
		return finish(err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return finish(ErrWorkerConflict)
	}
	return finish(nil)
}
