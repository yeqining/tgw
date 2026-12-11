package store

import (
	"context"
	"database/sql"

	"tgw/internal/model"
)

// ThresholdInput 是创建或修改阈值时的输入。
type ThresholdInput struct {
	OwnerType    model.OwnerType
	OwnerID      int64
	Name         string
	Unit         model.ThresholdUnit
	WindowKind   model.WindowKind
	WindowSizeMS int64
	Timezone     string
	LimitCount   int64
	Mode         model.ThresholdMode
}

const thresholdColumns = "id, owner_type, owner_id, name, unit, window_kind, window_size_ms, timezone, limit_count, mode, created_at, updated_at"

func scanThreshold(sc rowScanner, t *model.Threshold) error {
	return mapErr(sc.Scan(&t.ID, &t.OwnerType, &t.OwnerID, &t.Name, &t.Unit, &t.WindowKind,
		&t.WindowSizeMS, &t.Timezone, &t.LimitCount, &t.Mode, &t.CreatedAt, &t.UpdatedAt))
}

// ownerExists 检查阈值挂靠的对象存在。
func ownerExistsTx(ctx context.Context, tx *sql.Tx, ownerType model.OwnerType, ownerID int64) (bool, error) {
	table := map[model.OwnerType]string{model.OwnerUpstream: "upstreams", model.OwnerIssuedKey: "issued_keys"}[ownerType]
	if table == "" {
		return false, model.Invalid("阈值的挂靠对象类型无效")
	}
	var n int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table+" WHERE id = ?", ownerID).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// CreateThreshold 新增阈值。Unit 为空时取 requests（次数）。
func (s *Store) CreateThreshold(ctx context.Context, in ThresholdInput) (*model.Threshold, error) {
	unit := in.Unit
	if unit == "" {
		unit = model.UnitRequests
	}
	t := &model.Threshold{
		OwnerType: in.OwnerType, OwnerID: in.OwnerID, Name: in.Name, Unit: unit,
		WindowKind: in.WindowKind, WindowSizeMS: in.WindowSizeMS, Timezone: in.Timezone,
		LimitCount: in.LimitCount, Mode: in.Mode,
	}
	if err := model.ValidateThreshold(t); err != nil {
		return nil, err
	}
	tx, err := s.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	ok, err := ownerExistsTx(ctx, tx, in.OwnerType, in.OwnerID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, model.Invalid("阈值挂靠的对象不存在")
	}
	now := s.Now()
	res, err := tx.ExecContext(ctx, `INSERT INTO thresholds
		(owner_type, owner_id, name, unit, window_kind, window_size_ms, timezone, limit_count, mode, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.OwnerType, t.OwnerID, t.Name, t.Unit, t.WindowKind, t.WindowSizeMS, t.Timezone, t.LimitCount, t.Mode, now, now)
	if err != nil {
		return nil, mapErr(err)
	}
	t.ID, _ = res.LastInsertId()
	t.CreatedAt, t.UpdatedAt = now, now
	return t, tx.Commit()
}

// UpdateThreshold 修改阈值。已用量保留：降低上限到已用量之下是允许的，保存后立即视为达到上限（规格 FR-036）。
// Unit 为空时取 requests；管理接口修改时必须带上当前值，改计量单位会让窗口内的已用量失去意义。
func (s *Store) UpdateThreshold(ctx context.Context, id int64, in ThresholdInput) (*model.Threshold, error) {
	unit := in.Unit
	if unit == "" {
		unit = model.UnitRequests
	}
	t := &model.Threshold{
		ID: id, OwnerType: in.OwnerType, OwnerID: in.OwnerID, Name: in.Name, Unit: unit,
		WindowKind: in.WindowKind, WindowSizeMS: in.WindowSizeMS, Timezone: in.Timezone,
		LimitCount: in.LimitCount, Mode: in.Mode,
	}
	if err := model.ValidateThreshold(t); err != nil {
		return nil, err
	}
	tx, err := s.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	ok, err := ownerExistsTx(ctx, tx, in.OwnerType, in.OwnerID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, model.Invalid("阈值挂靠的对象不存在")
	}
	res, err := tx.ExecContext(ctx, `UPDATE thresholds SET owner_type = ?, owner_id = ?, name = ?, window_kind = ?,
		window_size_ms = ?, timezone = ?, limit_count = ?, mode = ?, updated_at = ? WHERE id = ?`,
		t.OwnerType, t.OwnerID, t.Name, t.WindowKind, t.WindowSizeMS, t.Timezone, t.LimitCount, t.Mode, s.Now(), id)
	if err != nil {
		return nil, mapErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return t, tx.Commit()
}

// DeleteThreshold 删除阈值；窗口与扣减记录随外键级联删除。
func (s *Store) DeleteThreshold(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM thresholds WHERE id = ?", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// GetThreshold 按 id 返回阈值。
func (s *Store) GetThreshold(ctx context.Context, id int64) (*model.Threshold, error) {
	t := &model.Threshold{}
	if err := scanThreshold(s.db.QueryRowContext(ctx,
		"SELECT "+thresholdColumns+" FROM thresholds WHERE id = ?", id), t); err != nil {
		return nil, err
	}
	return t, nil
}

// ListThresholds 返回全部阈值。
func (s *Store) ListThresholds(ctx context.Context) ([]*model.Threshold, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+thresholdColumns+" FROM thresholds ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Threshold
	for rows.Next() {
		t := &model.Threshold{}
		if err := scanThreshold(rows, t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// windowRow 是 threshold_windows 表里的一行。
// Count 是窗口内的调用次数（requests 阈值使用）；Tokens 是窗口内记账的 token 总量（tokens 阈值使用，FR-061）。
type windowRow struct {
	Start, End      int64
	Count           int64
	Tokens          int64
	EnforcedSince   *int64
	LastTriggeredAt *int64
}

// loadWindowTx 读取阈值的当前窗口；没有时返回 nil。
func loadWindowTx(ctx context.Context, tx *sql.Tx, thresholdID int64) (*windowRow, error) {
	var w windowRow
	var enforced, triggered sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT window_start, window_end, count, tokens, enforced_since, last_triggered_at
		FROM threshold_windows WHERE threshold_id = ?`, thresholdID).Scan(&w.Start, &w.End, &w.Count, &w.Tokens, &enforced, &triggered)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	w.EnforcedSince = ptrI64(enforced)
	w.LastTriggeredAt = ptrI64(triggered)
	return &w, nil
}

// saveWindowTx 写入或更新阈值的当前窗口。
func saveWindowTx(ctx context.Context, tx *sql.Tx, thresholdID int64, w *windowRow) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO threshold_windows
		(threshold_id, window_start, window_end, count, tokens, enforced_since, last_triggered_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(threshold_id) DO UPDATE SET window_start = excluded.window_start, window_end = excluded.window_end,
		count = excluded.count, tokens = excluded.tokens, enforced_since = excluded.enforced_since,
		last_triggered_at = excluded.last_triggered_at`,
		thresholdID, w.Start, w.End, w.Count, w.Tokens, nullInt64(w.EnforcedSince), nullInt64(w.LastTriggeredAt))
	return err
}

// countChargesSinceTx 统计某时刻之后未退还的扣减条数（requests 滑动窗口的已用量）。
func countChargesSinceTx(ctx context.Context, tx *sql.Tx, thresholdID, since int64) (int64, error) {
	var n int64
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM call_threshold_charges
		WHERE threshold_id = ? AND charged_at > ? AND refunded_at IS NULL`, thresholdID, since).Scan(&n)
	return n, err
}

// sumTokensSinceTx 汇总某时刻之后未退还扣减计入的 token 量（tokens 滑动窗口的已用量，FR-061）。
func sumTokensSinceTx(ctx context.Context, tx *sql.Tx, thresholdID, since int64) (int64, error) {
	var n int64
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(tokens), 0) FROM call_threshold_charges
		WHERE threshold_id = ? AND charged_at > ? AND refunded_at IS NULL`, thresholdID, since).Scan(&n)
	return n, err
}

// earliestChargeSinceTx 返回窗口内最早一条未退还扣减的时刻（滑动窗口的可重试时间依据）。
func earliestChargeSinceTx(ctx context.Context, tx *sql.Tx, thresholdID, since int64) (int64, bool, error) {
	var at sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT MIN(charged_at) FROM call_threshold_charges
		WHERE threshold_id = ? AND charged_at > ? AND refunded_at IS NULL`, thresholdID, since).Scan(&at)
	if err != nil {
		return 0, false, err
	}
	if !at.Valid {
		return 0, false, nil
	}
	return at.Int64, true, nil
}

// insertChargeTx 记录一次调用对一条阈值的扣减。tokens 是本次记账计入的 token 量（requests 记账传 0，FR-061）。
func insertChargeTx(ctx context.Context, tx *sql.Tx, requestID string, thresholdID, chargedAt, tokens int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO call_threshold_charges (request_id, threshold_id, charged_at, tokens)
		VALUES (?, ?, ?, ?)`, requestID, thresholdID, chargedAt, tokens)
	return err
}

// refundChargeTx 退还一次调用对某条阈值的扣减；返回是否真的退了。
func refundChargeTx(ctx context.Context, tx *sql.Tx, requestID string, thresholdID, now int64) (bool, error) {
	res, err := tx.ExecContext(ctx, `UPDATE call_threshold_charges SET refunded_at = ?
		WHERE request_id = ? AND threshold_id = ? AND refunded_at IS NULL`, now, requestID, thresholdID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// chargedThresholdsTx 返回一次调用已扣减且未退还的阈值 id。
func chargedThresholdsTx(ctx context.Context, tx *sql.Tx, requestID string) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT threshold_id FROM call_threshold_charges
		WHERE request_id = ? AND refunded_at IS NULL`, requestID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ChargesForCall 返回一次调用的全部扣减记录（含已退还的）。
func (s *Store) ChargesForCall(ctx context.Context, requestID string) ([]model.Charge, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.threshold_id, t.name, c.charged_at, c.refunded_at
		FROM call_threshold_charges c LEFT JOIN thresholds t ON t.id = c.threshold_id
		WHERE c.request_id = ? ORDER BY c.threshold_id`, requestID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Charge
	for rows.Next() {
		var ch model.Charge
		var name sql.NullString
		var refunded sql.NullInt64
		if err := rows.Scan(&ch.ThresholdID, &name, &ch.ChargedAt, &refunded); err != nil {
			return nil, err
		}
		ch.ThresholdName = name.String
		ch.RefundedAt = ptrI64(refunded)
		out = append(out, ch)
	}
	return out, rows.Err()
}
