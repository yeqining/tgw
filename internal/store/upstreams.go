package store

import (
	"context"
	"database/sql"
	"errors"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

// UpstreamInput 是创建或修改上游时的输入。Credential 是明文，只在这次调用里存在。
type UpstreamInput struct {
	Name              string
	BaseURL           string
	Protocol          model.Protocol
	Credential        string
	HasCredential     bool
	IsSubscription    bool
	Models            []string
	ConnectTimeoutMS  *int64
	ResponseTimeoutMS *int64
	Note              string
	QuotaRules        []model.QuotaRule
}

// normalize 校验并规范化输入，返回规范化后的接口地址。
func (in *UpstreamInput) normalize() (string, error) {
	if err := model.ValidateName("上游名称", in.Name); err != nil {
		return "", err
	}
	if !in.Protocol.Valid() {
		return "", model.Invalid("上游协议必须是 openai 或 anthropic")
	}
	base, err := model.NormalizeBaseURL(in.BaseURL)
	if err != nil {
		return "", err
	}
	if in.ConnectTimeoutMS != nil && *in.ConnectTimeoutMS < 1_000 {
		return "", model.Invalid("连接超时不能小于 1 秒")
	}
	if in.ResponseTimeoutMS != nil && *in.ResponseTimeoutMS < 1_000 {
		return "", model.Invalid("响应超时不能小于 1 秒")
	}
	for i := range in.QuotaRules {
		if err := model.ValidateQuotaRule(&in.QuotaRules[i]); err != nil {
			return "", err
		}
	}
	return base, nil
}

func nullInt64(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func ptrI64(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

func ptrBool(n sql.NullInt64) *bool {
	if !n.Valid {
		return nil
	}
	v := n.Int64 != 0
	return &v
}

type rowScanner interface{ Scan(dest ...any) error }

const upstreamColumns = `id, name, base_url, protocol, credential_ct, credential_nonce, credential_hint,
	is_subscription, connect_timeout_ms, response_timeout_ms, note, created_at, updated_at`

func scanUpstream(sc rowScanner, u *model.Upstream) error {
	var ct, nonce []byte
	var sub int64
	var conn, resp sql.NullInt64
	if err := sc.Scan(&u.ID, &u.Name, &u.BaseURL, &u.Protocol, &ct, &nonce, &u.CredentialHint,
		&sub, &conn, &resp, &u.Note, &u.CreatedAt, &u.UpdatedAt); err != nil {
		return mapErr(err)
	}
	u.IsSubscription = sub != 0
	u.ConnectTimeoutMS = ptrI64(conn)
	u.ResponseTimeoutMS = ptrI64(resp)
	u.Models = []string{}
	u.QuotaRules = []model.QuotaRule{}
	return nil
}

// CreateUpstream 新增上游。凭据在同一个事务里用记录 id 绑定后加密。
func (s *Store) CreateUpstream(ctx context.Context, in UpstreamInput) (*model.Upstream, error) {
	base, err := in.normalize()
	if err != nil {
		return nil, err
	}
	if !in.HasCredential || in.Credential == "" {
		return nil, model.Invalid("上游凭据不能为空")
	}
	now := s.Now()
	tx, err := s.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO upstreams
		(name, base_url, protocol, credential_ct, credential_nonce, credential_hint,
		 is_subscription, connect_timeout_ms, response_timeout_ms, note, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.Name, base, in.Protocol, []byte{}, []byte{}, crypto.MaskCredential(in.Credential),
		in.IsSubscription, nullInt64(in.ConnectTimeoutMS), nullInt64(in.ResponseTimeoutMS), in.Note, now, now)
	if err != nil {
		return nil, mapErr(err)
	}
	id, _ := res.LastInsertId()
	ct, nonce, err := crypto.Seal(s.key, crypto.UpstreamAAD(id), []byte(in.Credential))
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE upstreams SET credential_ct = ?, credential_nonce = ? WHERE id = ?", ct, nonce, id); err != nil {
		return nil, err
	}
	if err := s.replaceModels(ctx, tx, id, in.Models); err != nil {
		return nil, err
	}
	if err := s.replaceQuotaRules(ctx, tx, id, in.QuotaRules); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetUpstream(ctx, id)
}

// UpdateUpstream 修改上游；只有 HasCredential 为真时才替换凭据。
func (s *Store) UpdateUpstream(ctx context.Context, id int64, in UpstreamInput) (*model.Upstream, error) {
	base, err := in.normalize()
	if err != nil {
		return nil, err
	}
	tx, err := s.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM upstreams WHERE id = ?", id).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `UPDATE upstreams SET name = ?, base_url = ?, protocol = ?, is_subscription = ?,
		connect_timeout_ms = ?, response_timeout_ms = ?, note = ?, updated_at = ? WHERE id = ?`,
		in.Name, base, in.Protocol, in.IsSubscription,
		nullInt64(in.ConnectTimeoutMS), nullInt64(in.ResponseTimeoutMS), in.Note, s.Now(), id); err != nil {
		return nil, mapErr(err)
	}
	if in.HasCredential && in.Credential != "" {
		ct, nonce, err := crypto.Seal(s.key, crypto.UpstreamAAD(id), []byte(in.Credential))
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx,
			"UPDATE upstreams SET credential_ct = ?, credential_nonce = ?, credential_hint = ? WHERE id = ?",
			ct, nonce, crypto.MaskCredential(in.Credential), id); err != nil {
			return nil, err
		}
	}
	if err := s.checkModelRemoval(ctx, tx, id, in.Models); err != nil {
		return nil, err
	}
	if err := s.replaceModels(ctx, tx, id, in.Models); err != nil {
		return nil, err
	}
	if err := s.replaceQuotaRules(ctx, tx, id, in.QuotaRules); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetUpstream(ctx, id)
}

// checkModelRemoval 拒绝移除仍被某个 token group 使用的模型。
func (s *Store) checkModelRemoval(ctx context.Context, tx *sql.Tx, upstreamID int64, models []string) error {
	rows, err := tx.QueryContext(ctx, `SELECT gm.upstream_model, g.model_name FROM group_members gm
		JOIN token_groups g ON g.id = gm.token_group_id WHERE gm.upstream_id = ?`, upstreamID)
	if err != nil {
		return err
	}
	defer rows.Close()
	keep := map[string]bool{}
	for _, m := range models {
		keep[m] = true
	}
	for rows.Next() {
		var used, group string
		if err := rows.Scan(&used, &group); err != nil {
			return err
		}
		if !keep[used] {
			return model.Invalid("模型「%s」仍被 token group「%s」使用，不能从上游的模型列表里移除", used, group)
		}
	}
	return rows.Err()
}

func (s *Store) replaceModels(ctx context.Context, tx *sql.Tx, upstreamID int64, models []string) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM upstream_models WHERE upstream_id = ?", upstreamID); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, m := range models {
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		if _, err := tx.ExecContext(ctx,
			"INSERT OR IGNORE INTO upstream_models (upstream_id, model) VALUES (?, ?)", upstreamID, m); err != nil {
			return err
		}
	}
	// 模型从列表里移除后，它按模型记的运行状态也不再需要（data-model.md 2.10 节）。
	if _, err := tx.ExecContext(ctx, `DELETE FROM member_runtime WHERE upstream_id = ? AND model NOT IN
		(SELECT model FROM upstream_models WHERE upstream_id = ?)`, upstreamID, upstreamID); err != nil {
		return err
	}
	return nil
}

func (s *Store) replaceQuotaRules(ctx context.Context, tx *sql.Tx, upstreamID int64, rules []model.QuotaRule) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM quota_rules WHERE upstream_id = ?", upstreamID); err != nil {
		return err
	}
	for _, r := range rules {
		var status any
		if r.MatchStatus != nil {
			status = *r.MatchStatus
		}
		enabled := r.Enabled
		if _, err := tx.ExecContext(ctx, `INSERT INTO quota_rules
			(upstream_id, name, match_status, match_body_keyword, cooldown_ms, enabled) VALUES (?, ?, ?, ?, ?, ?)`,
			upstreamID, r.Name, status, r.MatchBodyKeyword, nullInt64(r.CooldownMS), enabled); err != nil {
			return err
		}
	}
	return nil
}

// GetUpstream 返回上游及其模型与规则。
func (s *Store) GetUpstream(ctx context.Context, id int64) (*model.Upstream, error) {
	u := &model.Upstream{}
	if err := scanUpstream(s.db.QueryRowContext(ctx,
		"SELECT "+upstreamColumns+" FROM upstreams WHERE id = ?", id), u); err != nil {
		return nil, err
	}
	models, err := s.modelsByUpstream(ctx, id)
	if err != nil {
		return nil, err
	}
	u.Models = models
	rules, err := s.rulesByUpstream(ctx, id)
	if err != nil {
		return nil, err
	}
	u.QuotaRules = rules
	return u, nil
}

func (s *Store) modelsByUpstream(ctx context.Context, upstreamID int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT model FROM upstream_models WHERE upstream_id = ? ORDER BY model", upstreamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) rulesByUpstream(ctx context.Context, upstreamID int64) ([]model.QuotaRule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, match_status, match_body_keyword, cooldown_ms, enabled
		FROM quota_rules WHERE upstream_id = ? ORDER BY id`, upstreamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.QuotaRule{}
	for rows.Next() {
		var r model.QuotaRule
		var status sql.NullInt64
		var cooldown sql.NullInt64
		var enabled int64
		if err := rows.Scan(&r.ID, &r.Name, &status, &r.MatchBodyKeyword, &cooldown, &enabled); err != nil {
			return nil, err
		}
		r.CooldownMS = ptrI64(cooldown)
		r.Enabled = enabled != 0
		if status.Valid {
			v := int(status.Int64)
			r.MatchStatus = &v
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListUpstreams 返回全部上游。
func (s *Store) ListUpstreams(ctx context.Context) ([]*model.Upstream, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+upstreamColumns+" FROM upstreams ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Upstream
	for rows.Next() {
		u := &model.Upstream{}
		if err := scanUpstream(rows, u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, u := range out {
		if u.Models, err = s.modelsByUpstream(ctx, u.ID); err != nil {
			return nil, err
		}
		if u.QuotaRules, err = s.rulesByUpstream(ctx, u.ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// UpstreamCredential 解密并返回上游凭据的明文，只供发往上游的请求使用。
func (s *Store) UpstreamCredential(ctx context.Context, id int64) (string, error) {
	var ct, nonce []byte
	if err := s.db.QueryRowContext(ctx,
		"SELECT credential_ct, credential_nonce FROM upstreams WHERE id = ?", id).Scan(&ct, &nonce); err != nil {
		return "", mapErr(err)
	}
	plain, err := crypto.Open(s.key, crypto.UpstreamAAD(id), ct, nonce)
	if err != nil {
		return "", errors.New("解密上游凭据失败：主密钥与凭据不匹配")
	}
	return string(plain), nil
}

// DeleteUpstream 删除上游。成员关系、规则、阈值与运行状态随之外键级联删除。
func (s *Store) DeleteUpstream(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM upstreams WHERE id = ?", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
