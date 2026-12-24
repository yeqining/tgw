package store

import (
	"context"
	"database/sql"
	"fmt"

	"tgw/internal/model"
)

// GroupInput 是创建或修改 token group 时的输入。
type GroupInput struct {
	RoutingStrategy string
	ModelName       string
	Note            string
	Members         []model.GroupMember
}

func (in *GroupInput) validateName() error {
	switch in.RoutingStrategy {
	case "", model.RouteLegacy, model.RouteRandom, model.RouteSession, model.RouteCache, model.RoutePrimary:
		return model.ValidateModelName(in.ModelName)
	default:
		return model.Invalid("未知的选路策略")
	}
}

// replaceMembers 用输入的成员整体替换 token group 的成员，并逐条校验
// 「成员的 upstream_model 必须属于该上游的模型列表」（data-model.md 第 5 节）。
// 同一个上游可以出现多次、各用一个模型（规格 FR-002）；上游与模型都相同的两条成员没有意义，拒绝保存。
func (s *Store) replaceMembers(ctx context.Context, tx *sql.Tx, groupID int64, members []model.GroupMember) error {
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM group_members WHERE token_group_id = ?", groupID); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx,
		"INSERT INTO group_members (token_group_id, upstream_id, upstream_model, weight) VALUES (?, ?, ?, ?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	seen := map[string]bool{}
	for _, m := range members {
		if m.Weight < 1 {
			return model.Invalid("成员权重必须 ≥ 1")
		}
		// 键只含上游与模型：同一个成员重复出现没有意义，权重不同也不行（那样选路的权重会有歧义）。
		key := fmt.Sprintf("%d\x00%s", m.UpstreamID, m.UpstreamModel)
		if seen[key] {
			return model.Invalid("同一个上游的同一个模型在一个 token group 里只能出现一次")
		}
		seen[key] = true
		var name string
		err := tx.QueryRowContext(ctx, "SELECT name FROM upstreams WHERE id = ?", m.UpstreamID).Scan(&name)
		if err != nil {
			if err == sql.ErrNoRows {
				return model.Invalid("成员指定的上游不存在")
			}
			return err
		}
		var n int
		if err := tx.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM upstream_models WHERE upstream_id = ? AND model = ?",
			m.UpstreamID, m.UpstreamModel).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return model.Invalid("模型「%s」不在上游「%s」的模型列表里", m.UpstreamModel, name)
		}
		if _, err := stmt.ExecContext(ctx, groupID, m.UpstreamID, m.UpstreamModel, m.Weight); err != nil {
			return err
		}
	}
	return nil
}

// CreateGroup 新增 token group。
func (s *Store) CreateGroup(ctx context.Context, in GroupInput) (*model.TokenGroup, error) {
	if err := in.validateName(); err != nil {
		return nil, err
	}
	if in.RoutingStrategy == "" {
		in.RoutingStrategy = model.RouteSession
	}
	now := s.Now()
	tx, err := s.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx,
		"INSERT INTO token_groups (model_name, note, created_at, updated_at, routing_strategy) VALUES (?, ?, ?, ?, ?)",
		in.ModelName, in.Note, now, now, in.RoutingStrategy)
	if err != nil {
		return nil, mapErr(err)
	}
	id, _ := res.LastInsertId()
	if err := s.replaceMembers(ctx, tx, id, in.Members); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetGroup(ctx, id)
}

// UpdateGroup 修改 token group 的模型名、备注与成员。
func (s *Store) UpdateGroup(ctx context.Context, id int64, in GroupInput) (*model.TokenGroup, error) {
	if err := in.validateName(); err != nil {
		return nil, err
	}
	tx, err := s.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx,
		"UPDATE token_groups SET model_name = ?, note = ?, updated_at = ?, routing_strategy = COALESCE(NULLIF(?, ''),routing_strategy) WHERE id = ?",
		in.ModelName, in.Note, s.Now(), in.RoutingStrategy, id)
	if err != nil {
		return nil, mapErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	if err := s.replaceMembers(ctx, tx, id, in.Members); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetGroup(ctx, id)
}

// GetGroup 返回 token group 及其成员。
func (s *Store) GetGroup(ctx context.Context, id int64) (*model.TokenGroup, error) {
	g := &model.TokenGroup{}
	err := s.db.QueryRowContext(ctx,
		"SELECT id, model_name, note, created_at, updated_at, routing_strategy FROM token_groups WHERE id = ?",
		id).Scan(&g.ID, &g.ModelName, &g.Note, &g.CreatedAt, &g.UpdatedAt, &g.RoutingStrategy)
	if err != nil {
		return nil, mapErr(err)
	}
	g.Members, err = s.membersOfGroup(ctx, id)
	return g, err
}

func (s *Store) membersOfGroup(ctx context.Context, groupID int64) ([]model.GroupMember, error) {
	// 同一个上游可以有多条成员，所以排序要带上模型，保证每次读出的顺序稳定。
	rows, err := s.db.QueryContext(ctx, `SELECT upstream_id, upstream_model, weight
		FROM group_members WHERE token_group_id = ? ORDER BY upstream_id, upstream_model`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.GroupMember{}
	for rows.Next() {
		var m model.GroupMember
		if err := rows.Scan(&m.UpstreamID, &m.UpstreamModel, &m.Weight); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListGroups 返回全部 token group。
func (s *Store) ListGroups(ctx context.Context) ([]*model.TokenGroup, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT id, model_name, note, created_at, updated_at, routing_strategy FROM token_groups ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.TokenGroup
	for rows.Next() {
		g := &model.TokenGroup{}
		if err := rows.Scan(&g.ID, &g.ModelName, &g.Note, &g.CreatedAt, &g.UpdatedAt, &g.RoutingStrategy); err != nil {
			return nil, err
		}
		g.Members = []model.GroupMember{}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, g := range out {
		if g.Members, err = s.membersOfGroup(ctx, g.ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// DeleteGroup 删除 token group；它与对外 Key 的绑定关系随外键级联删除。
func (s *Store) DeleteGroup(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM token_groups WHERE id = ?", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// GroupsUsingUpstream 返回包含某个上游的 token group（删除上游前的引用检查）。
// 同一个上游可以在一个组里有多条成员，所以按组去重。
func (s *Store) GroupsUsingUpstream(ctx context.Context, upstreamID int64) ([]*model.TokenGroup, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT g.id, g.model_name, g.note, g.created_at, g.updated_at, g.routing_strategy
		FROM token_groups g JOIN group_members gm ON gm.token_group_id = g.id
		WHERE gm.upstream_id = ? ORDER BY g.id`, upstreamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.TokenGroup
	for rows.Next() {
		g := &model.TokenGroup{}
		if err := rows.Scan(&g.ID, &g.ModelName, &g.Note, &g.CreatedAt, &g.UpdatedAt, &g.RoutingStrategy); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}
