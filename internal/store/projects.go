package store

import (
	"context"
	"database/sql"
	"strings"

	"tgw/internal/model"
)

// 本文件是 v0.3 项目工作区的存储层：项目、规范会话、草稿队列、附件、本地知识库
// （specs/003-project-workspace/data-model.md 第 2 节）。

// ProjectInput 是登记一个项目的输入。
type ProjectInput struct {
	Name           string
	Cwd            string
	Description    string
	DefaultAgentID *int64
	Priority       model.TaskPriority
	MaxConcurrent  int
	DefaultPrompt  string
	// Space 是项目空间：空或 legacy 为旧项目，workbench 为 v0.5 工作台项目（008 T733）。
	Space string
}

// ProjectPatch 是修改项目的输入：指针为 nil 表示这一项不改。
type ProjectPatch struct {
	Name              *string
	Description       *string
	DefaultAgentID    *int64
	ClearDefaultAgent bool
	Priority          model.TaskPriority
	MaxConcurrent     *int
	DefaultPrompt     *string
	Cwd               *string
}

const projectColumns = `id, uuid, name, cwd, description, default_agent_id, default_priority, max_concurrent,
	default_prompt, created_at, updated_at`

func scanProject(sc rowScanner, p *model.Project) error {
	var agent sql.NullInt64
	if err := sc.Scan(&p.ID, &p.UUID, &p.Name, &p.Cwd, &p.Description, &agent, &p.DefaultPriority, &p.MaxConcurrent,
		&p.DefaultPrompt, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return mapErr(err)
	}
	p.DefaultAgentID = ptrI64(agent)
	return nil
}

// CreateProject 登记一个项目。cwd 规范化为绝对路径后保存；名称与目录的唯一性由数据库约束保证。
func (s *Store) CreateProject(ctx context.Context, in ProjectInput) (*model.Project, error) {
	priority := in.Priority
	if priority == "" {
		priority = model.DefaultTaskPriority
	}
	maxc := in.MaxConcurrent
	if maxc == 0 {
		maxc = 1
	}
	if err := model.ValidateProject(in.Name, in.Cwd, in.Description, maxc, priority); err != nil {
		return nil, err
	}
	cwd, err := model.NormalizeCwd(in.Cwd)
	if err != nil {
		return nil, err
	}
	now := s.Now()
	p := &model.Project{
		UUID:            model.NewProjectUUID(),
		Name:            strings.TrimSpace(in.Name),
		Cwd:             cwd,
		Description:     strings.TrimSpace(in.Description),
		DefaultAgentID:  in.DefaultAgentID,
		DefaultPriority: priority,
		MaxConcurrent:   maxc,
		DefaultPrompt:   in.DefaultPrompt,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	space := strings.TrimSpace(in.Space)
	if space == "" {
		space = "legacy"
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO projects (uuid, name, cwd, description, default_agent_id,
		default_priority, max_concurrent, default_prompt, created_at, updated_at, space)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.UUID, p.Name, p.Cwd, p.Description, nullInt64(p.DefaultAgentID), p.DefaultPriority, p.MaxConcurrent,
		p.DefaultPrompt, p.CreatedAt, p.UpdatedAt, space)
	if err != nil {
		return nil, mapErr(err)
	}
	p.ID, _ = res.LastInsertId()
	return p, nil
}

func (s *Store) getProject(ctx context.Context, q queryRower, where string, args ...any) (*model.Project, error) {
	p := &model.Project{}
	if err := scanProject(q.QueryRowContext(ctx, "SELECT "+projectColumns+" FROM projects WHERE "+where, args...), p); err != nil {
		return nil, err
	}
	return p, nil
}

// GetProject 按主键读取项目。
func (s *Store) GetProject(ctx context.Context, id int64) (*model.Project, error) {
	return s.getProject(ctx, s.db, "id = ?", id)
}

// ProjectByUUID 按目录标识读取项目。
func (s *Store) ProjectByUUID(ctx context.Context, uuid string) (*model.Project, error) {
	return s.getProject(ctx, s.db, "uuid = ?", uuid)
}

// ProjectByCwd 按工作目录读取项目；cwd 先规范化再比较。没有登记过的目录返回 ErrNotFound。
func (s *Store) ProjectByCwd(ctx context.Context, cwd string) (*model.Project, error) {
	abs, err := model.NormalizeCwd(cwd)
	if err != nil {
		return nil, err
	}
	return s.getProject(ctx, s.db, "cwd = ?", abs)
}

// ListProjects 返回全部项目，按创建顺序。
func (s *Store) ListProjects(ctx context.Context) ([]*model.Project, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+projectColumns+" FROM projects ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Project
	for rows.Next() {
		p := &model.Project{}
		if err := scanProject(rows, p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// UpdateProject 修改项目。指针为 nil 的字段保持不变；改名称或目录时违反唯一性返回 ErrConflict。
func (s *Store) UpdateProject(ctx context.Context, id int64, patch ProjectPatch) (*model.Project, error) {
	cur, err := s.GetProject(ctx, id)
	if err != nil {
		return nil, err
	}
	next := *cur
	if patch.Name != nil {
		next.Name = strings.TrimSpace(*patch.Name)
	}
	if patch.Cwd != nil {
		cwd, err := model.NormalizeCwd(*patch.Cwd)
		if err != nil {
			return nil, err
		}
		next.Cwd = cwd
	}
	if patch.Description != nil {
		next.Description = strings.TrimSpace(*patch.Description)
	}
	if patch.ClearDefaultAgent {
		next.DefaultAgentID = nil
	} else if patch.DefaultAgentID != nil {
		next.DefaultAgentID = patch.DefaultAgentID
	}
	if patch.Priority != "" {
		next.DefaultPriority = patch.Priority
	}
	if patch.MaxConcurrent != nil {
		next.MaxConcurrent = *patch.MaxConcurrent
	}
	if patch.DefaultPrompt != nil {
		next.DefaultPrompt = *patch.DefaultPrompt
	}
	if err := model.ValidateProject(next.Name, next.Cwd, next.Description, next.MaxConcurrent, next.DefaultPriority); err != nil {
		return nil, err
	}
	next.UpdatedAt = s.Now()
	if _, err := s.db.ExecContext(ctx, `UPDATE projects SET name = ?, cwd = ?, description = ?, default_agent_id = ?,
		default_priority = ?, max_concurrent = ?, default_prompt = ?, updated_at = ? WHERE id = ?`,
		next.Name, next.Cwd, next.Description, nullInt64(next.DefaultAgentID), next.DefaultPriority, next.MaxConcurrent,
		next.DefaultPrompt, next.UpdatedAt, id); err != nil {
		return nil, mapErr(err)
	}
	return &next, nil
}

// DeleteProject 删除项目。规范会话、草稿、附件记录、知识库文档随之级联删除；
// 挂在它下面的任务不删，project_id 变为 NULL（任务仍在队列里正常执行）。
func (s *Store) DeleteProject(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM projects WHERE id = ?", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
