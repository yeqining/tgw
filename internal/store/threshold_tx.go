package store

import (
	"context"
	"database/sql"

	"tgw/internal/model"
)

// 本文件是阈值引擎需要的事务内读写函数的导出包装。它们都必须在调用方开启的写事务里调用，
// 这样「检查与扣减」才是原子的（research.md D-8）。

// WindowRow 是 threshold_windows 表里的一行。
type WindowRow = windowRow

// LoadWindowTx 读取阈值的当前窗口；没有时返回 nil。
func LoadWindowTx(ctx context.Context, tx *sql.Tx, thresholdID int64) (*WindowRow, error) {
	return loadWindowTx(ctx, tx, thresholdID)
}

// SaveWindowTx 写入或更新阈值的当前窗口。
func SaveWindowTx(ctx context.Context, tx *sql.Tx, thresholdID int64, w *WindowRow) error {
	return saveWindowTx(ctx, tx, thresholdID, w)
}

// CountChargesSinceTx 统计某时刻之后未退还的扣减条数（requests 滑动窗口的已用量）。
func CountChargesSinceTx(ctx context.Context, tx *sql.Tx, thresholdID, since int64) (int64, error) {
	return countChargesSinceTx(ctx, tx, thresholdID, since)
}

// SumTokensSinceTx 汇总某时刻之后未退还扣减计入的 token 量（tokens 滑动窗口的已用量，FR-061）。
func SumTokensSinceTx(ctx context.Context, tx *sql.Tx, thresholdID, since int64) (int64, error) {
	return sumTokensSinceTx(ctx, tx, thresholdID, since)
}

// EarliestChargeSinceTx 返回窗口内最早一条未退还扣减的时刻（滑动窗口的可重试时间依据）。
func EarliestChargeSinceTx(ctx context.Context, tx *sql.Tx, thresholdID, since int64) (int64, bool, error) {
	return earliestChargeSinceTx(ctx, tx, thresholdID, since)
}

// InsertChargeTx 记录一次调用对一条阈值的扣减。tokens 是本次记账计入的 token 量（requests 记账传 0）。
func InsertChargeTx(ctx context.Context, tx *sql.Tx, requestID string, thresholdID, chargedAt, tokens int64) error {
	return insertChargeTx(ctx, tx, requestID, thresholdID, chargedAt, tokens)
}

// RefundChargeTx 退还一次调用对某条阈值的扣减；返回是否真的退了。
func RefundChargeTx(ctx context.Context, tx *sql.Tx, requestID string, thresholdID, now int64) (bool, error) {
	return refundChargeTx(ctx, tx, requestID, thresholdID, now)
}

// ChargedThresholdsTx 返回一次调用已扣减且未退还的阈值 id。
func ChargedThresholdsTx(ctx context.Context, tx *sql.Tx, requestID string) ([]int64, error) {
	return chargedThresholdsTx(ctx, tx, requestID)
}

// ThresholdTx 在事务里按 id 读取阈值。
func ThresholdTx(ctx context.Context, tx *sql.Tx, id int64) (*model.Threshold, error) {
	t := &model.Threshold{}
	if err := scanThreshold(tx.QueryRowContext(ctx,
		"SELECT "+thresholdColumns+" FROM thresholds WHERE id = ?", id), t); err != nil {
		return nil, err
	}
	return t, nil
}
