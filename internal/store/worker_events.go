package store

// 跨轮事件的游标分页与前缀清理（specs/006-openworker-execution/data-model.md 第 3.1 节、T510 契约第 4 节）。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"tgw/internal/model"
)

// ErrCursorExpired 表示事件游标早于已清理前缀或超过任务的已提交高水位（409 cursor_expired）。
var ErrCursorExpired = errors.New("事件游标已过期")

// WorkerEventsPage 在一个读事务里取任务事件的一页：检查 min_after ≤ after ≤ last_seq，
// 升序返回 after 之后至多 limit 条、本页最后序号与是否还有下一条。
func (s *Store) WorkerEventsPage(ctx context.Context, taskID, after int64, limit int) ([]*model.WorkerEvent, int64, bool, error) {
	var items []*model.WorkerEvent
	nextAfter := after
	hasMore := false
	err := s.InTx(ctx, func(tx *sql.Tx) error {
		wt, err := s.GetWorkerTaskTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if wt == nil {
			return ErrNotFound
		}
		if after < wt.MinAfter || after > wt.LastSeq {
			return ErrCursorExpired
		}
		rows, err := tx.QueryContext(ctx,
			`SELECT task_id, seq, execution_round, COALESCE(run_id, ''), at, kind, summary, refs, source_cursor
			   FROM worker_events WHERE task_id = ? AND seq > ? AND seq <= ? ORDER BY seq LIMIT ?`, taskID, after, wt.LastSeq, limit+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			e := &model.WorkerEvent{}
			if err := rows.Scan(&e.TaskID, &e.Seq, &e.ExecutionRound, &e.RunID, &e.At, &e.Kind, &e.Summary, &e.Refs, &e.SourceCursor); err != nil {
				return err
			}
			items = append(items, e)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(items) > limit {
			items = items[:limit]
			hasMore = true
		}
		if len(items) > 0 {
			nextAfter = items[len(items)-1].Seq
		}
		return nil
	})
	if err != nil {
		return nil, after, false, err
	}
	return items, nextAfter, hasMore, nil
}

// PurgeWorkerEvents 按保留期清理各任务事件的连续前缀（只删超过保留期的前缀，遇到未过期事件即止）。
// 开始删除前把待核对的旧下界从 stop 事件转存到绑定的 active_lower_bound_ms（迁移 018）。
func (s *Store) PurgeWorkerEvents(ctx context.Context, now, retentionMS int64) (int64, error) {
	cutoff := now - retentionMS
	var deleted int64
	err := s.InTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT task_id, min_after, last_seq FROM worker_tasks WHERE last_seq > min_after ORDER BY task_id`)
		if err != nil {
			return err
		}
		type taskSeq struct{ id, minAfter, lastSeq int64 }
		var tasks []taskSeq
		for rows.Next() {
			var t taskSeq
			if err := rows.Scan(&t.id, &t.minAfter, &t.lastSeq); err != nil {
				rows.Close()
				return err
			}
			tasks = append(tasks, t)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, t := range tasks {
			var firstUnexpired sql.NullInt64
			if err := tx.QueryRowContext(ctx,
				`SELECT MIN(seq) FROM worker_events WHERE task_id = ? AND seq > ? AND seq <= ? AND at >= ?`,
				t.id, t.minAfter, t.lastSeq, cutoff).Scan(&firstUnexpired); err != nil {
				return err
			}
			prefixEnd := t.lastSeq
			if firstUnexpired.Valid {
				prefixEnd = firstUnexpired.Int64 - 1
			}
			if prefixEnd <= t.minAfter {
				continue
			}
			if err := s.transferActiveLowerBoundTx(ctx, tx, t.id, t.minAfter, prefixEnd); err != nil {
				return err
			}
			res, err := tx.ExecContext(ctx, `DELETE FROM worker_events WHERE task_id = ? AND seq > ? AND seq <= ?`, t.id, t.minAfter, prefixEnd)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			deleted += n
			if _, err := tx.ExecContext(ctx, `UPDATE worker_tasks SET min_after = ?, updated_at = ? WHERE task_id = ?`, prefixEnd, now, t.id); err != nil {
				return err
			}
		}
		return nil
	})
	return deleted, err
}

// transferActiveLowerBoundTx 在清理前缀之前，把旧库只记在 stop 事件里的活动时长下界转存到当前绑定。
// 新库由 parkRecoveredRunTx 直接写绑定列；这里只处理 active_lower_bound_ms 为空的待核对绑定。
func (s *Store) transferActiveLowerBoundTx(ctx context.Context, tx *sql.Tx, taskID, minAfter, prefixEnd int64) error {
	var round int
	err := tx.QueryRowContext(ctx,
		`SELECT wt.execution_round FROM worker_tasks wt JOIN worker_bindings wb
		    ON wb.task_id = wt.task_id AND wb.execution_round = wt.execution_round
		  WHERE wt.task_id = ? AND wb.wait_reason = ? AND wb.active_lower_bound_ms IS NULL`,
		taskID, model.WaitReconcile).Scan(&round)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT seq, refs FROM worker_events WHERE task_id = ? AND kind = ? AND seq <= ? ORDER BY seq DESC`,
		taskID, model.WorkerEventStop, prefixEnd)
	if err != nil {
		return err
	}
	type stopRow struct {
		seq  int64
		refs string
	}
	var stops []stopRow
	for rows.Next() {
		var st stopRow
		if err := rows.Scan(&st.seq, &st.refs); err != nil {
			rows.Close()
			return err
		}
		stops = append(stops, st)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, st := range stops {
		if st.seq <= minAfter {
			continue
		}
		var refs map[string]any
		if json.Unmarshal([]byte(st.refs), &refs) != nil || refs["waitReason"] != model.WaitReconcile {
			continue
		}
		if v, ok := refs["activeLowerBoundMs"].(float64); ok {
			ms := int64(v)
			if ms < 0 {
				ms = 0
			}
			_, err := tx.ExecContext(ctx, `UPDATE worker_bindings SET active_lower_bound_ms = ?, updated_at = ?
			 WHERE task_id = ? AND execution_round = ? AND active_lower_bound_ms IS NULL`, ms, s.Now(), taskID, round)
			return err
		}
		// 最近一条待核对的 stop 事件没有下界：结果与清理前一致。
		return nil
	}
	return nil
}
