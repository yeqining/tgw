package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

// WorkbenchState 是工作台的启用状态与专属对外 Key 的引用（迁移 020_workbench.sql）。
// 库里只有专属 Key 的指纹、掩码与 AES-256-GCM 密文；明文只在内存里解出给侧车进程环境。
type WorkbenchState struct {
	Enabled   bool
	KeyID     int64
	GroupID   int64
	KeyMask   string
	KeyCT     []byte
	KeyNonce  []byte
	UpdatedAt int64
}

// workbenchKeyAAD 把专属 Key 的密文绑定到具体的 Key 编号。
func workbenchKeyAAD(keyID int64) []byte {
	return []byte(fmt.Sprintf("workbench-key:%d", keyID))
}

// GetWorkbenchState 返回工作台的启用状态；从未启用时返回零值（Enabled=false）而不是错误。
func (s *Store) GetWorkbenchState(ctx context.Context) (*WorkbenchState, error) {
	st := &WorkbenchState{}
	var enabled int
	err := s.db.QueryRowContext(ctx, `SELECT enabled, key_id, group_id, key_mask, key_ct, key_nonce, updated_at
		FROM workbench_state WHERE id = 1`).Scan(&enabled, &st.KeyID, &st.GroupID, &st.KeyMask, &st.KeyCT, &st.KeyNonce, &st.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return nil, mapErr(err)
	}
	st.Enabled = enabled == 1
	return st, nil
}

// insertKeyTx 在一个写事务里插入对外 Key 并绑定 token group，返回新 Key 的编号。
// 明文不落库，只保存指纹与掩码（与 CreateKey 相同）。
func (s *Store) insertKeyTx(ctx context.Context, tx *sql.Tx, in KeyInput, plaintext string) (int64, error) {
	if err := in.validate(); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO issued_keys (name, key_hash, key_hint, status, expires_at, created_at)
		VALUES (?, ?, ?, 'active', ?, ?)`,
		in.Name, crypto.HashKey(plaintext), crypto.Hint(plaintext), nullInt64(in.ExpiresAt), s.Now())
	if err != nil {
		return 0, mapErr(err)
	}
	id, _ := res.LastInsertId()
	if err := s.replaceKeyGroups(ctx, tx, id, in.GroupIDs); err != nil {
		return 0, err
	}
	return id, nil
}

// EnableWorkbench 首次启用工作台：在同一个事务里创建专属对外 Key、绑定模型组，并把明文加密保存进
// workbench_state（enabled=1、key_id、group_id、掩码与密文）。in.GroupIDs 必须正好是一个模型组。
func (s *Store) EnableWorkbench(ctx context.Context, in KeyInput, plaintext string) (*model.IssuedKey, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	if len(in.GroupIDs) != 1 {
		return nil, model.Invalid("工作台专属 Key 只能绑定一个模型组")
	}
	tx, err := s.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	id, err := s.insertKeyTx(ctx, tx, in, plaintext)
	if err != nil {
		return nil, err
	}
	ct, nonce, err := crypto.Seal(s.key, workbenchKeyAAD(id), []byte(plaintext))
	if err != nil {
		return nil, fmt.Errorf("加密工作台专属 Key 失败：%w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO workbench_state
		(id, enabled, key_id, group_id, key_mask, key_ct, key_nonce, updated_at)
		VALUES (1, 1, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET enabled = 1, key_id = excluded.key_id, group_id = excluded.group_id,
			key_mask = excluded.key_mask, key_ct = excluded.key_ct, key_nonce = excluded.key_nonce,
			updated_at = excluded.updated_at`,
		id, in.GroupIDs[0], crypto.Hint(plaintext), ct, nonce, s.Now()); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetKey(ctx, id)
}

// SetWorkbenchEnabled 复用已保存的专属 Key，重新标记启用：不改 Key、绑定组与密文。
// 没有保存的 Key 时返回 ErrNotFound。停用后再次启用同组走这里，不重复创建 Key。
func (s *Store) SetWorkbenchEnabled(ctx context.Context) error {
	res, err := s.db.ExecContext(ctx,
		"UPDATE workbench_state SET enabled = 1, updated_at = ? WHERE id = 1 AND key_id <> 0", s.Now())
	if err != nil {
		return mapErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetWorkbenchDisabled 标记工作台停用。专属 Key、绑定的模型组与密文都保留，状态目录由侧车自己保留。
func (s *Store) SetWorkbenchDisabled(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, "UPDATE workbench_state SET enabled = 0, updated_at = ? WHERE id = 1", s.Now())
	return err
}

// WorkbenchKey 解出专属对外 Key 的明文，只给侧车进程环境用（每次启动读一次）。没有保存的 Key 或解密失败时报错。
func (s *Store) WorkbenchKey(ctx context.Context) (string, error) {
	st, err := s.GetWorkbenchState(ctx)
	if err != nil {
		return "", err
	}
	if st.KeyID == 0 || len(st.KeyCT) == 0 || len(st.KeyNonce) == 0 {
		return "", errors.New("工作台没有保存的专属 Key")
	}
	raw, err := crypto.Open(s.key, workbenchKeyAAD(st.KeyID), st.KeyCT, st.KeyNonce)
	if err != nil {
		return "", fmt.Errorf("解不开工作台专属 Key（主密钥不匹配或数据损坏）：%w", err)
	}
	return string(raw), nil
}

// WorkbenchGroups 返回工作台专属 Key 授权的模型组（按组编号；组已被删除时跳过）。未启用或没有 Key 时返回空。
// 读的是当前库里的绑定与组，所以组名或对外模型名变化后下次读取即反映。
func (s *Store) WorkbenchGroups(ctx context.Context) ([]*model.TokenGroup, error) {
	st, err := s.GetWorkbenchState(ctx)
	if err != nil {
		return nil, err
	}
	if !st.Enabled || st.KeyID == 0 {
		return nil, nil
	}
	ids, err := s.groupIDsOfKey(ctx, st.KeyID)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 && st.GroupID != 0 {
		ids = []int64{st.GroupID}
	}
	out := make([]*model.TokenGroup, 0, len(ids))
	for _, id := range ids {
		g, err := s.GetGroup(ctx, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, nil
}

// WorkbenchModelNames 返回工作台专属 Key 可用组的对外模型名（按组编号，去重）：注入侧车的
// TGW_WORKBENCH_MODELS 与 TGW_WORKBENCH_MODEL 取自这里。
func (s *Store) WorkbenchModelNames(ctx context.Context) ([]string, error) {
	groups, err := s.WorkbenchGroups(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := []string{}
	for _, g := range groups {
		name := strings.TrimSpace(g.ModelName)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out, nil
}
