package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"tgw/internal/model"
)

// DraftInput 是生成一条草稿的输入。
type DraftInput struct {
	Title      string
	UserPrompt string
	Priority   model.TaskPriority
	AgentID    *int64
	SpecPath   *string
	NoSpec     bool
	// Phase 是这条草稿来自 tasks.md 的哪个阶段，只用于展示与分组。
	Phase string
}

const draftColumns = `id, project_id, spec_session_id, sort_order, title, user_prompt, priority, agent_id,
	spec_path, no_spec, status, task_id, created_at, updated_at`

func scanDraft(sc rowScanner, d *model.TaskDraft) error {
	var specSession, agent, task sql.NullInt64
	var specPath sql.NullString
	var noSpec int64
	if err := sc.Scan(&d.ID, &d.ProjectID, &specSession, &d.SortOrder, &d.Title, &d.UserPrompt, &d.Priority, &agent,
		&specPath, &noSpec, &d.Status, &task, &d.CreatedAt, &d.UpdatedAt); err != nil {
		return mapErr(err)
	}
	d.SpecSessionID = ptrI64(specSession)
	d.AgentID = ptrI64(agent)
	d.SpecPath = ptrStrNull(specPath)
	d.TaskID = ptrI64(task)
	d.NoSpec = noSpec != 0
	return nil
}

// ReplaceDrafts 用一批草稿替换某个规范会话下的全部草稿：旧的（未转正的）全部删除，新的按给定顺序从 0 编号。
// 一个事务里完成。
func (s *Store) ReplaceDrafts(ctx context.Context, specSessionID int64, items []DraftInput) ([]*model.TaskDraft, error) {
	if len(items) == 0 {
		return nil, model.Invalid("草稿列表不能为空")
	}
	var projectID int64
	if err := s.db.QueryRowContext(ctx, "SELECT project_id FROM project_specs WHERE id = ?", specSessionID).Scan(&projectID); err != nil {
		return nil, mapErr(err)
	}
	now := s.Now()
	out := make([]*model.TaskDraft, 0, len(items))
	err := s.InTx(ctx, func(tx *sql.Tx) error {
		// 已经转正的草稿保留（它们已经是对应任务的来源记录）；只替换还没转正的。
		if _, err := tx.ExecContext(ctx, "DELETE FROM task_drafts WHERE spec_session_id = ? AND status = 'draft'", specSessionID); err != nil {
			return err
		}
		for i, in := range items {
			priority := in.Priority
			if priority == "" {
				priority = model.DefaultTaskPriority
			}
			if !priority.Valid() {
				return model.Invalid("优先级只能是 high、medium 或 low")
			}
			title := strings.TrimSpace(in.Title)
			if title == "" {
				title = firstLine(in.UserPrompt)
			}
			d := &model.TaskDraft{
				ProjectID:     projectID,
				SpecSessionID: &specSessionID,
				SortOrder:     i,
				Title:         title,
				UserPrompt:    in.UserPrompt,
				Priority:      priority,
				AgentID:       in.AgentID,
				SpecPath:      in.SpecPath,
				NoSpec:        in.NoSpec,
				Status:        model.DraftStatusDraft,
				CreatedAt:     now,
				UpdatedAt:     now,
			}
			res, err := tx.ExecContext(ctx, `INSERT INTO task_drafts (project_id, spec_session_id, sort_order, title,
				user_prompt, priority, agent_id, spec_path, no_spec, status, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				d.ProjectID, specSessionID, d.SortOrder, d.Title, d.UserPrompt, d.Priority, nullInt64(d.AgentID),
				nullStr(d.SpecPath), d.NoSpec, d.Status, d.CreatedAt, d.UpdatedAt)
			if err != nil {
				return mapErr(err)
			}
			d.ID, _ = res.LastInsertId()
			out = append(out, d)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListDrafts 返回一个项目下全部草稿，按 sort_order 升序。
func (s *Store) ListDrafts(ctx context.Context, projectID int64) ([]*model.TaskDraft, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+draftColumns+
		" FROM task_drafts WHERE project_id = ? ORDER BY sort_order, id", projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.TaskDraft
	for rows.Next() {
		d := &model.TaskDraft{}
		if err := scanDraft(rows, d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// GetDraft 按主键读取草稿。
func (s *Store) GetDraft(ctx context.Context, id int64) (*model.TaskDraft, error) {
	d := &model.TaskDraft{}
	if err := scanDraft(s.db.QueryRowContext(ctx, "SELECT "+draftColumns+" FROM task_drafts WHERE id = ?", id), d); err != nil {
		return nil, err
	}
	return d, nil
}

// ErrDraftDispatched 表示这条草稿已经转正，不能再转一次或再改内容。
var ErrDraftDispatched = errors.New("这条草稿已经转正")

// ReorderDrafts 按给定的顺序重排一个项目下尚未转正的草稿。
func (s *Store) ReorderDrafts(ctx context.Context, projectID int64, orderedIDs []int64) error {
	return s.InTx(ctx, func(tx *sql.Tx) error {
		for i, id := range orderedIDs {
			res, err := tx.ExecContext(ctx, "UPDATE task_drafts SET sort_order = ?, updated_at = ? WHERE id = ? AND project_id = ? AND status = 'draft'",
				i, s.Now(), id, projectID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return model.Invalid("草稿 %d 不存在或已经转正", id)
			}
		}
		return nil
	})
}

// UpdateDraft 修改一条尚未转正的草稿。
func (s *Store) UpdateDraft(ctx context.Context, id int64, title, userPrompt string, priority model.TaskPriority, agentID *int64) (*model.TaskDraft, error) {
	if priority != "" && !priority.Valid() {
		return nil, model.Invalid("优先级只能是 high、medium 或 low")
	}
	if strings.TrimSpace(userPrompt) == "" {
		return nil, model.Invalid("任务描述不能为空")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE task_drafts SET title = ?, user_prompt = ?, priority = ?, agent_id = ?, updated_at = ?
		WHERE id = ? AND status = 'draft'`,
		strings.TrimSpace(title), userPrompt, priority, nullInt64(agentID), s.Now(), id)
	if err != nil {
		return nil, mapErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var status model.DraftStatus
		if err := s.db.QueryRowContext(ctx, "SELECT status FROM task_drafts WHERE id = ?", id).Scan(&status); err != nil {
			return nil, mapErr(err)
		}
		return nil, ErrDraftDispatched
	}
	return s.GetDraft(ctx, id)
}

// DeleteDraft 删除一条尚未转正的草稿。
func (s *Store) DeleteDraft(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM task_drafts WHERE id = ? AND status = 'draft'", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if d, err := s.GetDraft(ctx, id); err == nil && d.Status == model.DraftStatusDispatched {
			return ErrDraftDispatched
		}
		return ErrNotFound
	}
	return nil
}

// DispatchDraft 把一条草稿转正为正式任务：创建任务（带上项目与规范会话），草稿状态变为 dispatched。
// 两者在同一个事务里完成。fullPrompt 由调用方生成；cwd 是任务的工作目录（通常是项目目录）。
func (s *Store) DispatchDraft(ctx context.Context, draftID int64, cwd, fullPrompt string) (*model.Task, error) {
	d, err := s.GetDraft(ctx, draftID)
	if err != nil {
		return nil, err
	}
	if d.Status == model.DraftStatusDispatched {
		return nil, ErrDraftDispatched
	}
	var task *model.Task
	err = s.InTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE task_drafts SET status = 'dispatched', updated_at = ? WHERE id = ? AND status = 'draft'`,
			s.Now(), draftID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrDraftDispatched
		}
		now := s.Now()
		prompt := model.MaskKeyInText(d.UserPrompt)
		title := firstLine(model.MaskKeyInText(d.Title + "\n" + prompt))
		if strings.TrimSpace(d.Title) != "" {
			title = firstLine(model.MaskKeyInText(d.Title))
		}
		insert, err := tx.ExecContext(ctx, `INSERT INTO tasks (title, cwd, priority, agent_id, user_prompt, full_prompt,
			spec_path, spec_no_spec, state, queued_at, state_since, created_at, project_id, spec_session_id, task_kind)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'queued', ?, ?, ?, ?, ?, 'normal')`,
			title, cwd, d.Priority, nullInt64(d.AgentID), prompt, model.MaskKeyInText(fullPrompt),
			nullStr(d.SpecPath), d.NoSpec, now, now, now, d.ProjectID, nullInt64(d.SpecSessionID))
		if err != nil {
			return mapErr(err)
		}
		taskID, _ := insert.LastInsertId()
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_events (task_id, at, from_state, to_state, reason, source)
			VALUES (?, ?, '', 'queued', '从草稿转正', 'user')`, taskID, now); err != nil {
			return err
		}
		// 挂在这条草稿上的附件改挂到任务上
		if _, err := tx.ExecContext(ctx, "UPDATE task_attachments SET task_id = ? WHERE draft_id = ? AND task_id IS NULL",
			taskID, draftID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE task_drafts SET task_id = ? WHERE id = ?", taskID, draftID); err != nil {
			return err
		}
		task = &model.Task{
			ID: taskID, Title: title, Cwd: cwd, Priority: d.Priority, AgentID: d.AgentID,
			UserPrompt: prompt, FullPrompt: model.MaskKeyInText(fullPrompt), SpecPath: d.SpecPath, NoSpec: d.NoSpec,
			State: model.TaskQueued, QueuedAt: now, StateSince: now, ProjectID: &d.ProjectID, SpecSessionID: d.SpecSessionID,
			TaskKind: model.TaskKindNormal, CreatedAt: now,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return task, nil
}
