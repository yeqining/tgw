package store

import (
	"context"
	"database/sql"
	"errors"
)

// 按轮次的用量与对账（契约 9.7；迁移 013）。
//
// 用量只按网关的调用记录累计，不能用预扣数代替（FR-504）。轮次用量只累计**已核实**的代：
// 对账发现网关有记录没有预扣、或有关联不明的调用时，那一代的用量不写进轮次累计（不把未知记为零），
// 只把未核实的代数加一。

// AddWorkerUsageTx 在一代进程收尾时把这一代的用量记到当前轮。
//
// verified 为真：in、out 累加到 worker_bindings.input_tokens / output_tokens。
// verified 为假：不累加，worker_bindings.usage_unverified 加一（这一轮的用量不完整，要核对）。
//
// 与任务迁移、收尾记录在同一个事务里。每一条返回路径都经 finish 结束事务。
func (s *Store) AddWorkerUsageTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, in, out int64, verified bool) error {
	if in < 0 || out < 0 {
		return errors.New("用量不能为负")
	}
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	now := s.Now()
	if _, err := ensureWorkerBindingTx(ctx, own, taskID, round, now); err != nil {
		return finish(err)
	}
	unverified := 0
	if !verified {
		// 未核实的代：不写进轮次累计（不把未知记为零），只把未核实的代数加一。
		unverified, in, out = 1, 0, 0
	}
	if _, err := own.ExecContext(ctx, `UPDATE worker_bindings SET input_tokens = input_tokens + ?, output_tokens = output_tokens + ?,
	        usage_unverified = usage_unverified + ?, updated_at = ? WHERE task_id = ? AND execution_round = ?`,
		in, out, unverified, now, taskID, round); err != nil {
		return finish(err)
	}
	return finish(nil)
}

// CountUnassociatedCalls 数「计费关联尚未核实」的调用（契约 9.7）：这个 Key 在 [from, to]（Unix 毫秒，
// 按调用记录的 started_at）里发出的、不属于任何执行的调用（task_run_id 为空），不含探活。
//
// 受管执行的每个请求都带执行标识；这段时间里用同一个 Key 发出、却没有归属的调用，要么没带标识，
// 要么不是这次执行发的——不能当成没有发生。
func (s *Store) CountUnassociatedCalls(ctx context.Context, keyID, from, to int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM calls
		WHERE key_id = ? AND is_probe = 0 AND started_at >= ? AND started_at <= ?
		  AND (task_run_id IS NULL OR task_run_id = '')`, keyID, from, to).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return n, err
}
