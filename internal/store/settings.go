package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"tgw/internal/model"
)

// GetSettings 返回当前设置：先取默认值，再用数据库里保存的组覆盖。
func (s *Store) GetSettings(ctx context.Context) (model.Settings, error) {
	st := model.DefaultSettings()
	rows, err := s.db.QueryContext(ctx,
		"SELECT key, value FROM settings WHERE key IN ('listen','health','probe','timezone','log_retention_days','schedule')")
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return st, err
		}
		switch key {
		case "listen":
			json.Unmarshal([]byte(value), &st.Listen)
		case "health":
			json.Unmarshal([]byte(value), &st.Health)
		case "probe":
			json.Unmarshal([]byte(value), &st.Probe)
		case "timezone":
			json.Unmarshal([]byte(value), &st.Timezone)
		case "log_retention_days":
			json.Unmarshal([]byte(value), &st.LogRetentionDays)
		case "schedule":
			json.Unmarshal([]byte(value), &st.Schedule)
		}
	}
	return st, rows.Err()
}

// setSettingsTx 在事务里整组写入设置。
func setSettingsTx(ctx context.Context, tx *sql.Tx, st model.Settings) error {
	groups := map[string]any{
		"listen":             st.Listen,
		"health":             st.Health,
		"probe":              st.Probe,
		"timezone":           st.Timezone,
		"log_retention_days": st.LogRetentionDays,
		"schedule":           st.Schedule,
	}
	for key, value := range groups {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
			key, model.ToJSON(value)); err != nil {
			return err
		}
	}
	return nil
}

// SetSettings 整组保存设置。调用方负责先做校验（取值范围与保留期）。
func (s *Store) SetSettings(ctx context.Context, st model.Settings) error {
	tx, err := s.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := setSettingsTx(ctx, tx, st); err != nil {
		return err
	}
	return tx.Commit()
}
