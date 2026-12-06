package store

import (
	"context"
	"database/sql"
	"strings"

	"tgw/internal/model"
)

// RecordEventTx 在已有事务里写入一条事件。
func RecordEventTx(ctx context.Context, tx *sql.Tx, e *model.Event) error {
	res, err := tx.ExecContext(ctx, `INSERT INTO events (at, type, object_type, object_id, object_name, reason, source, detail)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		e.At, e.Type, e.ObjectType, e.ObjectID, e.ObjectName, e.Reason, e.Source, redactHint(e.Detail))
	if err == nil {
		e.ID, _ = res.LastInsertId()
	}
	return err
}

// RecordEvent 写入一条事件。
func (s *Store) RecordEvent(ctx context.Context, e *model.Event) error {
	if e.At == 0 {
		e.At = s.Now()
	}
	tx, err := s.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := RecordEventTx(ctx, tx, e); err != nil {
		return err
	}
	return tx.Commit()
}

// EventFilter 是事件视图的筛选条件。
type EventFilter struct {
	From, To         int64
	Type, ObjectType string
	ObjectID         *int64
	Page, PageSize   int
}

func (f *EventFilter) normalize() {
	if f.PageSize < 1 {
		f.PageSize = 50
	}
	if f.PageSize > 500 {
		f.PageSize = 500
	}
	if f.Page < 1 {
		f.Page = 1
	}
}

func (f *EventFilter) where() (string, []any) {
	var conds []string
	var args []any
	if f.From > 0 {
		conds = append(conds, "at >= ?")
		args = append(args, f.From)
	}
	if f.To > 0 {
		conds = append(conds, "at <= ?")
		args = append(args, f.To)
	}
	if f.Type != "" {
		conds = append(conds, "type = ?")
		args = append(args, f.Type)
	}
	if f.ObjectType != "" {
		conds = append(conds, "object_type = ?")
		args = append(args, f.ObjectType)
	}
	if f.ObjectID != nil {
		conds = append(conds, "object_id = ?")
		args = append(args, *f.ObjectID)
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

const eventColumns = "id, at, type, object_type, object_id, object_name, reason, source, detail"

func scanEvent(sc rowScanner, e *model.Event) error {
	return mapErr(sc.Scan(&e.ID, &e.At, &e.Type, &e.ObjectType, &e.ObjectID, &e.ObjectName,
		&e.Reason, &e.Source, &e.Detail))
}

// ListEvents 按时间倒序返回事件，同时返回总数。
func (s *Store) ListEvents(ctx context.Context, f EventFilter) ([]*model.Event, int, error) {
	f.normalize()
	where, args := f.where()
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM events"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+eventColumns+" FROM events"+where+
		" ORDER BY at DESC, id LIMIT ? OFFSET ?", append(args, f.PageSize, (f.Page-1)*f.PageSize)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*model.Event
	for rows.Next() {
		e := &model.Event{}
		if err := scanEvent(rows, e); err != nil {
			return nil, 0, err
		}
		out = append(out, e)
	}
	return out, total, rows.Err()
}

// DeleteEventsBefore 删除某时刻之前的事件。
func (s *Store) DeleteEventsBefore(ctx context.Context, before int64) (int64, error) {
	res, err := s.db.ExecContext(ctx, "DELETE FROM events WHERE at < ?", before)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
