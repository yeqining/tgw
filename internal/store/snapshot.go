package store

import (
	"context"

	"tgw/internal/model"
)

// LoadSnapshot 从数据库读出全部配置并构造一个只读快照。
// version 由调用方给定：每次写事务提交后递增，运行中的调用据此使用它开始时的那一份（research.md D-9）。
func (s *Store) LoadSnapshot(ctx context.Context, version uint64) (*model.Snapshot, error) {
	settings, err := s.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	ups, err := s.ListUpstreams(ctx)
	if err != nil {
		return nil, err
	}
	groups, err := s.ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	keys, err := s.ListKeys(ctx)
	if err != nil {
		return nil, err
	}
	ths, err := s.ListThresholds(ctx)
	if err != nil {
		return nil, err
	}
	return model.NewSnapshot(version, ups, groups, keys, ths, settings), nil
}

// RetentionWindows 返回每条阈值的 id 与窗口长度，供保留期清理判断扣减记录能否删除。
func (s *Store) RetentionWindows(ctx context.Context) (map[int64]int64, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, window_size_ms FROM thresholds")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int64{}
	for rows.Next() {
		var id, size int64
		if err := rows.Scan(&id, &size); err != nil {
			return nil, err
		}
		out[id] = size
	}
	return out, rows.Err()
}

// DeleteChargesBefore 删除超过保留期的扣减记录，但有一条附加限制：
// 记录还必须已早于所属阈值的窗口长度（或该阈值已不存在），否则滑动窗口的已用量会被少算（data-model.md 第 6 节）。
// 返回删除的行数。
func (s *Store) DeleteChargesBefore(ctx context.Context, now, retentionMS int64) (int64, error) {
	cutoff := now - retentionMS
	res, err := s.db.ExecContext(ctx, `DELETE FROM call_threshold_charges
		WHERE charged_at < ?
		  AND (threshold_id NOT IN (SELECT id FROM thresholds)
		       OR charged_at < ? - (SELECT window_size_ms FROM thresholds t
		                             WHERE t.id = call_threshold_charges.threshold_id))`, cutoff, now)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
