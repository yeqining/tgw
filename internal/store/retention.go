package store

import (
	"context"

	"tgw/internal/model"
)

// PurgeBefore 删除超过保留期的调用记录、事件与扣减记录（规格 FR-060、data-model.md 第 6 节）。
// 返回删除的调用记录数。仍在进行中（结果待定）的调用不会被删除。
func (s *Store) PurgeBefore(ctx context.Context, now, retentionMS int64) (int64, error) {
	cutoff := now - retentionMS
	res, err := s.db.ExecContext(ctx, "DELETE FROM calls WHERE started_at < ? AND outcome != ?", cutoff, OutcomePending)
	if err != nil {
		return 0, err
	}
	calls, err := res.RowsAffected()
	if err != nil {
		calls = 0
	}
	if _, err := s.DeleteEventsBefore(ctx, cutoff); err != nil {
		return calls, err
	}
	if _, err := s.PurgeWorkerEvents(ctx, now, retentionMS); err != nil {
		return calls, err
	}
	_, err = s.DeleteChargesBefore(ctx, now, retentionMS)
	return calls, err
}

// RetentionMS 返回当前设置的保留期（毫秒）。
func (s *Store) RetentionMS(ctx context.Context) (int64, error) {
	st, err := s.GetSettings(ctx)
	if err != nil {
		return 30 * model.DayMS, err
	}
	return int64(st.LogRetentionDays) * model.DayMS, nil
}
