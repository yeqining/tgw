package store

import (
	"context"
	"database/sql"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

// KeyInput 是创建或修改对外 Key 时的输入。
type KeyInput struct {
	Name      string
	ExpiresAt *int64
	GroupIDs  []int64
}

func (in *KeyInput) validate() error {
	if err := model.ValidateName("Key 名称", in.Name); err != nil {
		return err
	}
	if len(in.GroupIDs) == 0 {
		return model.Invalid("对外 Key 必须至少绑定一个 token group")
	}
	seen := map[int64]bool{}
	for _, id := range in.GroupIDs {
		if seen[id] {
			return model.Invalid("同一个 token group 不能重复绑定")
		}
		seen[id] = true
	}
	return nil
}

const keyColumns = "id, name, key_hash, key_hint, status, expires_at, created_at, revoked_at, last_used_at"

func scanKey(sc rowScanner, k *model.IssuedKey) error {
	var expires, revoked, used sql.NullInt64
	if err := sc.Scan(&k.ID, &k.Name, &k.KeyHash, &k.KeyHint, &k.Status,
		&expires, &k.CreatedAt, &revoked, &used); err != nil {
		return mapErr(err)
	}
	k.ExpiresAt = ptrI64(expires)
	k.RevokedAt = ptrI64(revoked)
	k.LastUsedAt = ptrI64(used)
	k.GroupIDs = []int64{}
	return nil
}

func (s *Store) replaceKeyGroups(ctx context.Context, tx *sql.Tx, keyID int64, groupIDs []int64) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM key_groups WHERE key_id = ?", keyID); err != nil {
		return err
	}
	for _, gid := range groupIDs {
		var n int
		if err := tx.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM token_groups WHERE id = ?", gid).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return model.Invalid("绑定的 token group 不存在（id=%d）", gid)
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO key_groups (key_id, token_group_id) VALUES (?, ?)", keyID, gid); err != nil {
			return err
		}
	}
	return nil
}

// CreateKey 新增对外 Key。数据库只保存指纹与掩码；明文由调用方返回给使用者一次。
func (s *Store) CreateKey(ctx context.Context, in KeyInput, plaintext string) (*model.IssuedKey, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	tx, err := s.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO issued_keys (name, key_hash, key_hint, status, expires_at, created_at)
		VALUES (?, ?, ?, 'active', ?, ?)`,
		in.Name, crypto.HashKey(plaintext), crypto.Hint(plaintext), nullInt64(in.ExpiresAt), s.Now())
	if err != nil {
		return nil, mapErr(err)
	}
	id, _ := res.LastInsertId()
	if err := s.replaceKeyGroups(ctx, tx, id, in.GroupIDs); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetKey(ctx, id)
}

// UpdateKey 修改名称、过期时间与绑定。
func (s *Store) UpdateKey(ctx context.Context, id int64, in KeyInput) (*model.IssuedKey, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	tx, err := s.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var status string
	if err := tx.QueryRowContext(ctx, "SELECT status FROM issued_keys WHERE id = ?", id).Scan(&status); err != nil {
		return nil, mapErr(err)
	}
	if status == string(model.KeyRevoked) {
		return nil, model.Invalid("已吊销的 Key 不能再修改")
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE issued_keys SET name = ?, expires_at = ? WHERE id = ?",
		in.Name, nullInt64(in.ExpiresAt), id); err != nil {
		return nil, mapErr(err)
	}
	if err := s.replaceKeyGroups(ctx, tx, id, in.GroupIDs); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetKey(ctx, id)
}

// SetKeyStatus 停用、启用或吊销 Key。吊销不可逆。
func (s *Store) SetKeyStatus(ctx context.Context, id int64, status model.KeyStatus) (*model.IssuedKey, error) {
	tx, err := s.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var cur string
	if err := tx.QueryRowContext(ctx, "SELECT status FROM issued_keys WHERE id = ?", id).Scan(&cur); err != nil {
		return nil, mapErr(err)
	}
	if cur == string(model.KeyRevoked) {
		return nil, model.Invalid("已吊销的 Key 不能再改变状态")
	}
	var revokedAt any
	if status == model.KeyRevoked {
		revokedAt = s.Now()
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE issued_keys SET status = ?, revoked_at = COALESCE(?, revoked_at) WHERE id = ?",
		status, revokedAt, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetKey(ctx, id)
}

// DeleteKey 删除对外 Key 及其绑定与阈值。
func (s *Store) DeleteKey(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM issued_keys WHERE id = ?", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) groupIDsOfKey(ctx context.Context, keyID int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT token_group_id FROM key_groups WHERE key_id = ? ORDER BY token_group_id", keyID)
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

// GetKey 返回对外 Key（不含明文）。
func (s *Store) GetKey(ctx context.Context, id int64) (*model.IssuedKey, error) {
	k := &model.IssuedKey{}
	if err := scanKey(s.db.QueryRowContext(ctx,
		"SELECT "+keyColumns+" FROM issued_keys WHERE id = ?", id), k); err != nil {
		return nil, err
	}
	groups, err := s.groupIDsOfKey(ctx, id)
	if err != nil {
		return nil, err
	}
	k.GroupIDs = groups
	return k, nil
}

// ListKeys 返回全部对外 Key。
func (s *Store) ListKeys(ctx context.Context) ([]*model.IssuedKey, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+keyColumns+" FROM issued_keys ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.IssuedKey
	for rows.Next() {
		k := &model.IssuedKey{}
		if err := scanKey(rows, k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, k := range out {
		if k.GroupIDs, err = s.groupIDsOfKey(ctx, k.ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// TouchKey 更新 Key 的最近使用时间；一分钟内已更新过则跳过，避免每次调用都写库。
func (s *Store) TouchKey(ctx context.Context, id, now int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE issued_keys SET last_used_at = ?
		WHERE id = ? AND (last_used_at IS NULL OR last_used_at < ? - 60000)`, now, id, now)
	return err
}

// KeysUsingGroup 返回绑定了某个 token group 的对外 Key（删除前的引用检查）。
func (s *Store) KeysUsingGroup(ctx context.Context, groupID int64) ([]*model.IssuedKey, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+keyColumns+" FROM issued_keys WHERE id IN (SELECT key_id FROM key_groups WHERE token_group_id = ?) ORDER BY id", groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.IssuedKey
	for rows.Next() {
		k := &model.IssuedKey{}
		if err := scanKey(rows, k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// KeysUsingUpstream 返回通过 token group 间接使用了某个上游的对外 Key（删除前的引用检查）。
func (s *Store) KeysUsingUpstream(ctx context.Context, upstreamID int64) ([]*model.IssuedKey, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+keyColumns+` FROM issued_keys WHERE id IN (
		SELECT kg.key_id FROM key_groups kg
		JOIN group_members gm ON gm.token_group_id = kg.token_group_id
		WHERE gm.upstream_id = ?) ORDER BY id`, upstreamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.IssuedKey
	for rows.Next() {
		k := &model.IssuedKey{}
		if err := scanKey(rows, k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}
