package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

// agent 相关的读写（data-model.md 2.2、2.2b 与第 7 节）。两档配置与 Key 绑定的修改
// 永远在同一个事务里完成，保证不变式「Key 绑定的组恰好等于各档 token_group_id 的集合」。

var (
	// ErrUnchanged 表示指定的组与这一档当前使用的组相同，没有变化（contracts 2.4 节，group_unchanged）。
	ErrUnchanged = errors.New("这一档已经使用这个 token group")
	// ErrTierConflict 表示两档指定了同一个组（contracts 2.4 节，group_unchanged 的另一种情形，消息不同）。
	ErrTierConflict = errors.New("两档不能相同，请先清除或修改子 agent 配置")
	// ErrSubagentUnsupported 表示这种 agent 不支持子 agent 配置（contracts 2.4 节）。
	ErrSubagentUnsupported = errors.New("这种 agent 不支持子 agent 配置")
	// ErrAgentDisabled 表示对未启用的 agent 做只有启用后才能做的操作（contracts 2.4 节）。
	ErrAgentDisabled = errors.New("agent 未启用")
	// ErrAgentEnabled 表示已启用的 agent 不能删除（contracts 2.4 节）。
	ErrAgentEnabled = errors.New("agent 已启用，请先停用")
	// ErrAgentInUse 表示仍有非终态任务指定这个 agent（contracts 2.4 节）。
	ErrAgentInUse = errors.New("仍有任务指定这个 agent")
	// ErrManagedAlreadyRegistered 表示库里已经登记了一个受管引擎，不能重复登记——一个 TGW 只带一份
	//（006 contracts/execution.md 第 5 节）。
	ErrManagedAlreadyRegistered = errors.New("已登记过受管引擎")
	// ErrManagedFieldNotAllowed 表示受管种类不接受命令模板这类字段（006 contracts/execution.md 第 5 节）。
	ErrManagedFieldNotAllowed = errors.New("受管引擎不接受命令模板")
)

// AgentInput 是登记或修改 agent 时的输入。
type AgentInput struct {
	Kind          model.AgentKind
	Name          string
	ExePath       string
	Version       string
	CmdTemplate   string
	MaxRunMS      *int64
	MaxConcurrent *int
}

// EnableAgentInput 是启用 agent 时的输入（contracts/dashboard-api.md 2.3 节）。
type EnableAgentInput struct {
	AckUnattended bool
	MainGroupID   int64
	// BaseURL 是交给 agent 的接入地址；为空时沿用 agent 现有的值。
	BaseURL string
}

const agentColumns = `id, kind, name, exe_path, version, enabled, unattended_ack, cmd_template,
	max_run_ms, max_concurrent, key_id, key_secret_ct, key_secret_nonce, base_url, created_at, updated_at`

func scanAgent(sc rowScanner, a *model.AgentProfile) error {
	var enabled, ack int
	var maxRun sql.NullInt64
	var maxConc sql.NullInt64
	var keyID sql.NullInt64
	if err := sc.Scan(&a.ID, &a.Kind, &a.Name, &a.ExePath, &a.Version, &enabled, &ack, &a.CmdTemplate,
		&maxRun, &maxConc, &keyID, &a.KeySecretCT, &a.KeySecretNonce, &a.BaseURL, &a.CreatedAt, &a.UpdatedAt); err != nil {
		return mapErr(err)
	}
	a.Enabled = enabled != 0
	a.UnattendedAck = ack != 0
	a.MaxRunMS = ptrI64(maxRun)
	if maxConc.Valid {
		v := int(maxConc.Int64)
		a.MaxConcurrent = &v
	} else {
		a.MaxConcurrent = nil
	}
	a.KeyID = ptrI64(keyID)
	return nil
}

// agentAAD 返回加密 agent 的 Key 明文时使用的附加认证数据（data-model.md 第 7 节）。
// 带上 agent 的 id，使这份密文不能被挪到别的 agent 上解密。
func agentAAD(id int64) []byte { return []byte("agent-key:" + strconv.FormatInt(id, 10)) }

// CreateAgent 登记一个 agent（不启用）。名称唯一。
//
// 受管种类（openworker）的两条不变量由存储层保证（006 contracts/execution.md 第 5 节）：
// 一个库只能登记一份受管引擎；受管种类不带命令模板——它由 TGW 按固定的命令行启动，
// 使用者给出的模板会让引擎以未经核对的方式运行。
func (s *Store) CreateAgent(ctx context.Context, in AgentInput) (*model.AgentProfile, error) {
	if !in.Kind.Valid() {
		return nil, model.Invalid("agent 种类「%s」无效：只支持 claude-code、codex 与 openworker", in.Kind)
	}
	if err := model.ValidateName("agent 名称", in.Name); err != nil {
		return nil, err
	}
	if in.Kind == model.KindOpenWorker {
		if strings.TrimSpace(in.CmdTemplate) != "" {
			return nil, ErrManagedFieldNotAllowed
		}
		n, err := s.managedAgentCount(ctx)
		if err != nil {
			return nil, err
		}
		if n > 0 {
			return nil, ErrManagedAlreadyRegistered
		}
	}
	var maxConc any
	if in.MaxConcurrent != nil {
		maxConc = *in.MaxConcurrent
	}
	now := s.Now()
	res, err := s.db.ExecContext(ctx, `INSERT INTO agent_profiles
		(kind, name, exe_path, version, enabled, unattended_ack, cmd_template, max_run_ms, max_concurrent, base_url, created_at, updated_at)
		VALUES (?, ?, ?, ?, 0, 0, ?, ?, ?, '', ?, ?)`,
		in.Kind, in.Name, in.ExePath, in.Version, in.CmdTemplate, nullInt64(in.MaxRunMS), maxConc, now, now)
	if err != nil {
		return nil, mapErr(err)
	}
	id, _ := res.LastInsertId()
	return s.GetAgent(ctx, id)
}

// managedAgentCount 返回库里受管种类的 agent 个数。
func (s *Store) managedAgentCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM agent_profiles WHERE kind = ?", model.KindOpenWorker).Scan(&n)
	return n, err
}

func getAgentTx(ctx context.Context, q queryRower, id int64) (*model.AgentProfile, error) {
	a := &model.AgentProfile{}
	err := scanAgent(q.QueryRowContext(ctx, "SELECT "+agentColumns+" FROM agent_profiles WHERE id = ?", id), a)
	return a, err
}

// GetAgent 返回 agent 定义（含两档配置）。
func (s *Store) GetAgent(ctx context.Context, id int64) (*model.AgentProfile, error) {
	return getAgentTx(ctx, s.db, id)
}

// GetAgentTx 在调用方的事务里读 agent 定义。
func (s *Store) GetAgentTx(ctx context.Context, tx *sql.Tx, id int64) (*model.AgentProfile, error) {
	return getAgentTx(ctx, s.queryer(tx), id)
}

// ListAgents 返回全部已登记的 agent。
func (s *Store) ListAgents(ctx context.Context) ([]*model.AgentProfile, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+agentColumns+" FROM agent_profiles ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.AgentProfile
	for rows.Next() {
		a := &model.AgentProfile{}
		if err := scanAgent(rows, a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// TiersOf 返回一个 agent 的两档配置（main 在前）。
func (s *Store) TiersOf(ctx context.Context, agentID int64) ([]model.AgentTier, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT agent_id, tier, token_group_id, created_at, updated_at
		FROM agent_tiers WHERE agent_id = ? ORDER BY tier`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.AgentTier{}
	for rows.Next() {
		var t model.AgentTier
		if err := rows.Scan(&t.AgentID, &t.Tier, &t.TokenGroupID, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SetKeySecret 用主密钥加密并留存 agent 的对外 Key 明文。AAD 带上 agent 的 id。
func (s *Store) SetKeySecret(ctx context.Context, agentID int64, plaintext string) error {
	ct, nonce, err := crypto.Seal(s.key, agentAAD(agentID), []byte(plaintext))
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		"UPDATE agent_profiles SET key_secret_ct = ?, key_secret_nonce = ? WHERE id = ?", ct, nonce, agentID)
	return err
}

// ClearKeySecret 清除留存的密文（停用时调用）。
func (s *Store) ClearKeySecret(ctx context.Context, agentID int64) error {
	_, err := s.db.ExecContext(ctx,
		"UPDATE agent_profiles SET key_secret_ct = NULL, key_secret_nonce = NULL WHERE id = ?", agentID)
	return err
}

// AgentKeySecret 解密并返回 agent 的对外 Key 明文，只供启动 agent 进程时写入环境变量。
// 没有留存（未启用或已停用）时返回 ErrNotFound；密文被挪到别的 agent 上时解不开。
func (s *Store) AgentKeySecret(ctx context.Context, agentID int64) (string, error) {
	var ct, nonce []byte
	err := s.db.QueryRowContext(ctx,
		"SELECT key_secret_ct, key_secret_nonce FROM agent_profiles WHERE id = ? AND key_secret_ct IS NOT NULL", agentID).Scan(&ct, &nonce)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", err
	}
	plain, err := crypto.Open(s.key, agentAAD(agentID), ct, nonce)
	if err != nil {
		return "", errors.New("解密 agent 的 Key 失败：密文不属于这个 agent，或主密钥不匹配")
	}
	return string(plain), nil
}

// queryRower 让同一个函数既能用 *sql.DB 又能用 *sql.Tx 取一行。
type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// checkGroupTx 报告 token group 是否存在，不存在时返回校验错误（group_invalid）。
func checkGroupTx(ctx context.Context, tx *sql.Tx, groupID int64) error {
	var n int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM token_groups WHERE id = ?", groupID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return model.Invalid("指定的 token group 不存在（id=%d）", groupID)
	}
	return nil
}

// syncKeyGroupsTx 让 Key 绑定的组恰好等于该 agent 各档 token_group_id 的集合（整体替换）。
// 不变式的唯一维护点：两档改动后都调它，不增量修改。
func syncKeyGroupsTx(ctx context.Context, tx *sql.Tx, agentID int64) error {
	a, err := getAgentTx(ctx, tx, agentID)
	if err != nil {
		return err
	}
	if a.KeyID == nil {
		return nil
	}
	var groups []int64
	rows, err := tx.QueryContext(ctx,
		"SELECT token_group_id FROM agent_tiers WHERE agent_id = ? ORDER BY token_group_id", agentID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var g int64
		if err := rows.Scan(&g); err != nil {
			rows.Close()
			return err
		}
		groups = append(groups, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	return s_replaceKeyGroupsTx(ctx, tx, *a.KeyID, groups)
}

// ReplaceKeyGroupsTx 整体替换一个 Key 绑定的 token group 集合（T108）。
func (s *Store) ReplaceKeyGroupsTx(ctx context.Context, tx *sql.Tx, keyID int64, groupIDs []int64) error {
	return s_replaceKeyGroupsTx(ctx, tx, keyID, groupIDs)
}

func s_replaceKeyGroupsTx(ctx context.Context, tx *sql.Tx, keyID int64, groupIDs []int64) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM key_groups WHERE key_id = ?", keyID); err != nil {
		return err
	}
	for _, gid := range groupIDs {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO key_groups (key_id, token_group_id) VALUES (?, ?)", keyID, gid); err != nil {
			return err
		}
	}
	return nil
}

// EnableAgent 启用 agent（contracts/dashboard-api.md 2.3 节）：签发名为 agent:<name> 的对外 Key
// （只绑主配置的组），加密留存明文，写 agent_tiers 的 main 行，置 enabled 与 unattended_ack。
// 返回更新后的 agent 与 Key 明文（明文只在这次返回里出现）。
func (s *Store) EnableAgent(ctx context.Context, id int64, in EnableAgentInput) (*model.AgentProfile, string, error) {
	if !in.AckUnattended {
		return nil, "", model.Invalid("启用 agent 前必须确认无人值守的风险（agent 将跳过它自身的权限确认运行）")
	}
	tx, err := s.Begin(ctx)
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback()
	a, plain, err := enableAgentTx(ctx, tx, s, id, in, s.Now())
	if err != nil {
		return nil, "", err
	}
	if err := tx.Commit(); err != nil {
		return nil, "", err
	}
	return a, plain, nil
}

func enableAgentTx(ctx context.Context, tx *sql.Tx, s *Store, id int64, in EnableAgentInput, now int64) (*model.AgentProfile, string, error) {
	a, err := getAgentTx(ctx, tx, id)
	if err != nil {
		return nil, "", err
	}
	// 组必须存在；一个 token group 都没有时也走这条错误，接口层据此提示先建 token group（contracts 2.3 节）
	if err := checkGroupTx(ctx, tx, in.MainGroupID); err != nil {
		return nil, "", err
	}
	plain := crypto.NewPlaintext()
	// 上一次启用留下的同名 Key 已吊销；名称唯一，给它让位（名字后缀上 id，只用于事后核对）
	if _, err := tx.ExecContext(ctx,
		"UPDATE issued_keys SET name = name || '#' || id WHERE name = ? AND status = 'revoked'", "agent:"+a.Name); err != nil {
		return nil, "", err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO issued_keys (name, key_hash, key_hint, status, created_at)
		VALUES (?, ?, ?, 'active', ?)`, "agent:"+a.Name, crypto.HashKey(plain), crypto.Hint(plain), now)
	if err != nil {
		return nil, "", mapErr(err)
	}
	keyID, _ := res.LastInsertId()
	ct, nonce, err := crypto.Seal(s.key, agentAAD(id), []byte(plain))
	if err != nil {
		return nil, "", err
	}
	baseURL := in.BaseURL
	if baseURL == "" {
		baseURL = a.BaseURL
	}
	if _, err := tx.ExecContext(ctx, `UPDATE agent_profiles SET enabled = 1, unattended_ack = 1, key_id = ?,
		key_secret_ct = ?, key_secret_nonce = ?, base_url = ?, updated_at = ? WHERE id = ?`,
		keyID, ct, nonce, baseURL, now, id); err != nil {
		return nil, "", err
	}
	// 写 main 行（已有则更新组），并让 Key 绑定恰好等于各档的集合（再次启用时 subagent 行可能还在）
	if _, err := tx.ExecContext(ctx, `INSERT INTO agent_tiers (agent_id, tier, token_group_id, created_at, updated_at)
		VALUES (?, 'main', ?, ?, ?) ON CONFLICT(agent_id, tier) DO UPDATE SET token_group_id = excluded.token_group_id, updated_at = excluded.updated_at`,
		id, in.MainGroupID, now, now); err != nil {
		return nil, "", err
	}
	if err := syncKeyGroupsTx(ctx, tx, id); err != nil {
		return nil, "", err
	}
	a, err = getAgentTx(ctx, tx, id)
	if err != nil {
		return nil, "", err
	}
	return a, plain, nil
}

// DisableAgent 停用 agent：吊销 Key、清除密文，两档的行保留以便重新启用时沿用（data-model 2.2b）。
func (s *Store) DisableAgent(ctx context.Context, id int64) error {
	return s.DisableAgentTx(ctx, nil, id)
}

// DisableAgentTx 停用 agent。tx 为 nil 时自己开事务。
func (s *Store) DisableAgentTx(ctx context.Context, tx *sql.Tx, id int64) error {
	tx, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	return finish(disableAgentTx(ctx, tx, id, s.Now()))
}

func disableAgentTx(ctx context.Context, tx *sql.Tx, id, now int64) error {
	a, err := getAgentTx(ctx, tx, id)
	if err != nil {
		return err
	}
	if !a.Enabled {
		return nil
	}
	if a.KeyID != nil {
		if _, err := tx.ExecContext(ctx,
			"UPDATE issued_keys SET status = 'revoked', revoked_at = COALESCE(revoked_at, ?) WHERE id = ?", now, *a.KeyID); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE agent_profiles SET enabled = 0, key_id = NULL,
		key_secret_ct = NULL, key_secret_nonce = NULL, updated_at = ? WHERE id = ?`, now, id)
	return err
}

// DeleteAgent 删除登记：吊销 Key、删除两档与 agent。已启用的先停用（接口层负责拒绝，这里兜底吊销）。
func (s *Store) DeleteAgent(ctx context.Context, id int64) error {
	tx, err := s.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	a, err := getAgentTx(ctx, tx, id)
	if err != nil {
		return err
	}
	if a.Enabled {
		return ErrAgentEnabled
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM agent_tiers WHERE agent_id = ?", id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM agent_profiles WHERE id = ?", id); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateAgent 修改名称、启动参数、并发上限与最长运行时长（FR-106）。
func (s *Store) UpdateAgent(ctx context.Context, id int64, in AgentInput) (*model.AgentProfile, error) {
	cur, err := s.GetAgent(ctx, id)
	if err != nil {
		return nil, err
	}
	// 受管种类由 TGW 按固定的命令行启动，不给命令模板留改动的余地。
	if cur.Kind == model.KindOpenWorker && strings.TrimSpace(in.CmdTemplate) != "" {
		return nil, ErrManagedFieldNotAllowed
	}
	if err := model.ValidateName("agent 名称", in.Name); err != nil {
		return nil, err
	}
	if in.MaxRunMS != nil && *in.MaxRunMS < 1_000 {
		return nil, model.Invalid("最长运行时长必须 ≥ 1000 毫秒（留空表示不限）")
	}
	if in.MaxConcurrent != nil && *in.MaxConcurrent < 1 {
		return nil, model.Invalid("并发上限必须 ≥ 1（留空表示不限）")
	}
	var maxConc any
	if in.MaxConcurrent != nil {
		maxConc = *in.MaxConcurrent
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE agent_profiles SET name = ?, cmd_template = ?, max_run_ms = ?, max_concurrent = ?,
		updated_at = ? WHERE id = ?`, in.Name, in.CmdTemplate, nullInt64(in.MaxRunMS), maxConc, s.Now(), id); err != nil {
		return nil, mapErr(err)
	}
	return s.GetAgent(ctx, id)
}

// beginOrReuse 在 tx 为 nil 时自己开一个事务（并负责提交），否则沿用调用方的事务（不提交）。
// 返回 finish：调用方在结尾调用它，提交自己开的事务；沿用的事务里它是空操作。
func (s *Store) beginOrReuse(ctx context.Context, tx *sql.Tx) (*sql.Tx, func(error) error, error) {
	if tx != nil {
		return tx, func(err error) error { return err }, nil
	}
	own, err := s.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	return own, func(err error) error {
		if err != nil {
			own.Rollback()
			return err
		}
		return own.Commit()
	}, nil
}

// SetTierTx 设置某一档使用的 token group（contracts 2.4 节的 PUT subagent 与 PUT main-group）。
// 只改 Key 的绑定，不换 Key：改 agent_tiers 的一行，再让 Key 绑定恰好等于各档的集合。
// 两个操作在同一个事务里；tx 为 nil 时自己开事务。
func (s *Store) SetTierTx(ctx context.Context, tx *sql.Tx, agentID int64, tier model.AgentTierName, groupID int64) (*model.AgentProfile, error) {
	tx, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return nil, err
	}
	a, err := setTierTx(ctx, tx, s, agentID, tier, groupID, s.Now())
	return a, finish(err)
}

func setTierTx(ctx context.Context, tx *sql.Tx, s *Store, agentID int64, tier model.AgentTierName, groupID int64, now int64) (*model.AgentProfile, error) {
	if !tier.Valid() {
		return nil, model.Invalid("档位只能是 main 或 subagent")
	}
	a, err := getAgentTx(ctx, tx, agentID)
	if err != nil {
		return nil, err
	}
	if tier == model.TierSubagent {
		if !a.SupportsSubagent() {
			return nil, ErrSubagentUnsupported
		}
		if !a.Enabled {
			return nil, ErrAgentDisabled
		}
	}
	if err := checkGroupTx(ctx, tx, groupID); err != nil {
		return nil, err
	}
	// 两档不能相同：另一档若已指向这个组则拒绝
	other := model.TierMain
	if tier == model.TierMain {
		other = model.TierSubagent
	}
	var otherGroup sql.NullInt64
	if err := tx.QueryRowContext(ctx,
		"SELECT token_group_id FROM agent_tiers WHERE agent_id = ? AND tier = ?", agentID, other).Scan(&otherGroup); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if otherGroup.Valid && otherGroup.Int64 == groupID {
		return nil, ErrTierConflict
	}
	// 与当前相同 → 没有变化
	var cur sql.NullInt64
	if err := tx.QueryRowContext(ctx,
		"SELECT token_group_id FROM agent_tiers WHERE agent_id = ? AND tier = ?", agentID, tier).Scan(&cur); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if cur.Valid && cur.Int64 == groupID {
		return nil, ErrUnchanged
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO agent_tiers (agent_id, tier, token_group_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT(agent_id, tier) DO UPDATE SET token_group_id = excluded.token_group_id, updated_at = excluded.updated_at`,
		agentID, tier, groupID, now, now); err != nil {
		return nil, err
	}
	if err := syncKeyGroupsTx(ctx, tx, agentID); err != nil {
		return nil, err
	}
	a, err = getAgentTx(ctx, tx, agentID)
	if err != nil {
		return nil, err
	}
	a.UpdatedAt = now
	return a, nil
}

// DeleteTierTx 清除子 agent 配置（contracts 2.4 节的 DELETE subagent）：删除这一行，
// 若它的组不是主配置的组，就从 Key 的绑定里移除。tx 为 nil 时自己开事务。
func (s *Store) DeleteTierTx(ctx context.Context, tx *sql.Tx, agentID int64, tier model.AgentTierName) error {
	tx, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	return finish(deleteTierTx(ctx, tx, agentID, tier))
}

func deleteTierTx(ctx context.Context, tx *sql.Tx, agentID int64, tier model.AgentTierName) error {
	if tier == model.TierMain {
		return model.Invalid("主配置不能清除，只能更换它的 token group")
	}
	res, err := tx.ExecContext(ctx, "DELETE FROM agent_tiers WHERE agent_id = ? AND tier = ?", agentID, tier)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return syncKeyGroupsTx(ctx, tx, agentID)
}

// TierUsage 是一档配置的累计用量：该 agent 的 Key 下、token_group_id 等于这一档 groupId 的调用记录之和
// （contracts/dashboard-api.md 2.2；父、子分开计，规格 SC-116）。
type TierUsage struct {
	Requests     int64 `json:"requests"`
	InputTokens  int64 `json:"inputTokens"`
	OutputTokens int64 `json:"outputTokens"`
}

// TierUsage 汇总某一档的用量。
func (s *Store) TierUsage(ctx context.Context, keyID, groupID int64) (TierUsage, error) {
	var u TierUsage
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(input_tokens), 0), COALESCE(SUM(output_tokens), 0)
		FROM calls WHERE key_id = ? AND token_group_id = ?`, keyID, groupID).Scan(&u.Requests, &u.InputTokens, &u.OutputTokens)
	return u, err
}

// RunningCount 返回某个 agent 当前执行中的任务数（规格 FR-133，agent 页显示并发占用）。
func (s *Store) RunningCount(ctx context.Context, agentID *int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM tasks WHERE state = 'running' AND agent_id IS ?", agentID).Scan(&n)
	return n, err
}

// ActiveTasksForAgent 返回指定某个 agent 的非终态任务数（删除登记前的检查：仍有非终态任务指定它时拒绝）。
func (s *Store) ActiveTasksForAgent(ctx context.Context, agentID int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE agent_id = ?
		AND state NOT IN ('done', 'failed', 'cancelled')`, agentID).Scan(&n)
	return n, err
}
