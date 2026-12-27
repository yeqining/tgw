package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"tgw/internal/model"
)

// DraftInput 是生成一条草稿的输入。
type DraftInput struct {
	Execution     *model.ExecutionPolicy
	AttachmentIDs []int64
	SpecGenTaskID *int64
	Acceptance    *model.AcceptancePlan
	DependsOn     []int64
	Title         string
	UserPrompt    string
	Priority      model.TaskPriority
	AgentID       *int64
	SpecPath      *string
	NoSpec        bool
	// Phase 是这条草稿来自 tasks.md 的哪个阶段，只用于展示与分组。
	Phase string
}

const draftColumns = `id, project_id, spec_session_id, sort_order, title, user_prompt, priority, agent_id,
	spec_path, no_spec, status, task_id, created_at, updated_at, acceptance,depends_on,execution,spec_gen_task_id,attachment_ids`

func scanDraft(sc rowScanner, d *model.TaskDraft) error {
	var specSession, agent, task sql.NullInt64
	var specPath sql.NullString
	var noSpec int64
	var plan, deps, execution, attachments string
	if err := sc.Scan(&d.ID, &d.ProjectID, &specSession, &d.SortOrder, &d.Title, &d.UserPrompt, &d.Priority, &agent,
		&specPath, &noSpec, &d.Status, &task, &d.CreatedAt, &d.UpdatedAt, &plan, &deps, &execution, &d.SpecGenTaskID, &attachments); err != nil {
		return mapErr(err)
	}
	if err := json.Unmarshal([]byte(execution), &d.Execution); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(attachments), &d.AttachmentIDs); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(plan), &d.Acceptance); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(deps), &d.DependsOn); err != nil {
		return err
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
	return s.replaceDrafts(ctx, specSessionID, items, nil)
}

// ReplaceConfirmedDrafts 拆队列前在写事务内核对已确认的版本。
func (s *Store) ReplaceConfirmedDrafts(ctx context.Context, sp *model.ProjectSpec, items []DraftInput) ([]*model.TaskDraft, error) {
	return s.replaceDrafts(ctx, sp.ID, items, sp)
}

func (s *Store) replaceDrafts(ctx context.Context, specSessionID int64, items []DraftInput, expected *model.ProjectSpec) ([]*model.TaskDraft, error) {
	if len(items) == 0 {
		return nil, model.Invalid("草稿列表不能为空")
	}
	now := s.Now()
	out := make([]*model.TaskDraft, 0, len(items))
	err := s.InTx(ctx, func(tx *sql.Tx) error {
		var sp model.ProjectSpec
		if err := scanSpec(tx.QueryRowContext(ctx, "SELECT "+specColumns+" FROM project_specs WHERE id=?", specSessionID), &sp); err != nil {
			return err
		}
		if expected != nil && (sp.Status != model.SpecConfirmed || !reflect.DeepEqual(sp.GenTaskID, expected.GenTaskID) || sp.SpecPath != expected.SpecPath || !reflect.DeepEqual(sp.SpecMtimeNS, expected.SpecMtimeNS)) {
			return ErrConflict
		}
		projectID := sp.ProjectID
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
				ProjectID: projectID, Acceptance: in.Acceptance, DependsOn: in.DependsOn,
				SpecSessionID: &specSessionID, SpecGenTaskID: in.SpecGenTaskID, Execution: in.Execution,
				SortOrder:  i,
				Title:      title,
				UserPrompt: in.UserPrompt,
				Priority:   priority,
				AgentID:    in.AgentID,
				SpecPath:   in.SpecPath,
				NoSpec:     in.NoSpec,
				Status:     model.DraftStatusDraft,
				CreatedAt:  now,
				UpdatedAt:  now,
			}
			if err := insertDraft(ctx, tx, d); err != nil {
				return err
			}
			out = append(out, d)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// CreateDraft 在项目下新增单条草稿，sort_order 排到该项目当前最大值的后面（FR-215）。
func (s *Store) CreateDraft(ctx context.Context, projectID int64, specSessionID *int64, in DraftInput) (*model.TaskDraft, error) {
	if strings.TrimSpace(in.UserPrompt) == "" {
		return nil, model.Invalid("任务描述不能为空")
	}
	priority := in.Priority
	if priority == "" {
		priority = model.DefaultTaskPriority
	}
	if !priority.Valid() {
		return nil, model.Invalid("优先级只能是 high、medium 或 low")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = firstLine(in.UserPrompt)
	}
	var nextOrder int
	if err := s.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(sort_order) + 1, 0) FROM task_drafts WHERE project_id = ?", projectID).
		Scan(&nextOrder); err != nil {
		return nil, err
	}
	if in.AttachmentIDs != nil {
		for i, id := range in.AttachmentIDs {
			if id <= 0 || (i > 0 && id == in.AttachmentIDs[i-1]) {
				return nil, model.Invalid("attachmentIds 必须是无重复的正整数数组")
			}
		}
		if err := s.InTx(ctx, func(tx *sql.Tx) error {
			return s.checkDraftAttachmentIDsTx(ctx, tx, projectID, nil, in.AttachmentIDs)
		}); err != nil {
			return nil, err
		}
	}
	now := s.Now()
	d := &model.TaskDraft{
		ProjectID: projectID, Acceptance: in.Acceptance, DependsOn: in.DependsOn,
		SpecSessionID: specSessionID, SpecGenTaskID: in.SpecGenTaskID, Execution: in.Execution, AttachmentIDs: in.AttachmentIDs,
		SortOrder:  nextOrder,
		Title:      title,
		UserPrompt: in.UserPrompt,
		Priority:   priority,
		AgentID:    in.AgentID,
		SpecPath:   in.SpecPath,
		NoSpec:     in.NoSpec,
		Status:     model.DraftStatusDraft,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := insertDraft(ctx, s.db, d); err != nil {
		return nil, err
	}
	return d, nil
}

func insertDraft(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, d *model.TaskDraft) error {
	res, err := db.ExecContext(ctx, `INSERT INTO task_drafts (project_id, spec_session_id, sort_order, title,
		user_prompt, priority, agent_id, spec_path, no_spec, status, created_at, updated_at,acceptance,depends_on,execution,spec_gen_task_id,attachment_ids)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,?,?,?)`,
		d.ProjectID, nullInt64(d.SpecSessionID), d.SortOrder, d.Title, d.UserPrompt, d.Priority, nullInt64(d.AgentID),
		nullStr(d.SpecPath), d.NoSpec, d.Status, d.CreatedAt, d.UpdatedAt, acceptanceJSON(d.Acceptance), acceptanceJSON(d.DependsOn), acceptanceJSON(d.Execution), nullInt64(d.SpecGenTaskID), attachmentIDsJSON(d.AttachmentIDs))
	if err != nil {
		return mapErr(err)
	}
	d.ID, err = res.LastInsertId()
	return err
}

// DraftCountsByProject 返回各个项目尚未转正（status='draft'）的草稿数。
func (s *Store) DraftCountsByProject(ctx context.Context) (map[int64]int, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT project_id, COUNT(*) FROM task_drafts WHERE status = 'draft' GROUP BY project_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var pid int64
		var n int
		if err := rows.Scan(&pid, &n); err != nil {
			return nil, err
		}
		out[pid] = n
	}
	return out, rows.Err()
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
func (s *Store) UpdateDraft(ctx context.Context, id int64, title, userPrompt string, priority model.TaskPriority, agentID *int64, options ...*model.TaskDraft) (*model.TaskDraft, error) {
	return s.UpdateDraftWithAttachments(ctx, id, title, userPrompt, priority, agentID, nil, options...)
}

// UpdateDraftWithAttachments 更新一条未转正草稿，并可在同一个事务里更新资料附件选择（T511 第 2.2 节）：
// attachments 为 nil 表示这次请求没有给出 attachmentIds（保留原选择）；非 nil 时按 nil→null（尚未显式选择）、
// 空切片→[]（显式无附件）、其他→排序后的唯一正整数数组写入。两步同成同败。
func (s *Store) UpdateDraftWithAttachments(ctx context.Context, id int64, title, userPrompt string, priority model.TaskPriority, agentID *int64, attachments *[]int64, options ...*model.TaskDraft) (*model.TaskDraft, error) {
	if priority != "" && !priority.Valid() {
		return nil, model.Invalid("优先级只能是 high、medium、low")
	}
	if strings.TrimSpace(userPrompt) == "" {
		return nil, model.Invalid("任务描述不能为空")
	}
	var plan, deps, execution any
	if len(options) > 0 {
		execution = acceptanceJSON(options[0].Execution)
		plan = acceptanceJSON(options[0].Acceptance)
		deps = acceptanceJSON(options[0].DependsOn)
	}
	err := s.InTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE task_drafts SET execution=COALESCE(?,execution),acceptance=COALESCE(?,acceptance),depends_on=COALESCE(?,depends_on),title = ?, user_prompt = ?, priority = ?, agent_id = ?, version = version + 1, updated_at = ?
			WHERE id = ? AND status = 'draft'`,
			execution, plan, deps, strings.TrimSpace(title), userPrompt, priority, nullInt64(agentID), s.Now(), id)
		if err != nil {
			return mapErr(err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return s.draftGoneErr(ctx, tx, id)
		}
		if attachments != nil && len(*attachments) > 0 {
			var project sql.NullInt64
			if err := tx.QueryRowContext(ctx, "SELECT project_id FROM task_drafts WHERE id = ?", id).Scan(&project); err != nil {
				return mapErr(err)
			}
			if !project.Valid {
				return model.Invalid("草稿没有所属项目，不能选择附件")
			}
			if err := s.checkDraftAttachmentIDsTx(ctx, tx, project.Int64, &id, *attachments); err != nil {
				return err
			}
		}
		if attachments != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE task_drafts SET attachment_ids = ?, version = version + 1, updated_at = ? WHERE id = ? AND status = 'draft'`,
				attachmentIDsJSON(*attachments), s.Now(), id); err != nil {
				return mapErr(err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.GetDraft(ctx, id)
}

// draftGoneErr 是「更新没有命中草稿」时的原因：已转正或不存在。
func (s *Store) draftGoneErr(ctx context.Context, tx *sql.Tx, id int64) error {
	var status model.DraftStatus
	if err := tx.QueryRowContext(ctx, "SELECT status FROM task_drafts WHERE id = ?", id).Scan(&status); err != nil {
		return mapErr(err)
	}
	if status == model.DraftStatusDispatched {
		return ErrDraftDispatched
	}
	return ErrNotFound
}

// attachmentIDsJSON 把草稿的附件选择编成库里的 JSON：nil 是 null（未显式选择），空是 []。
func attachmentIDsJSON(ids []int64) string {
	if ids == nil {
		return "null"
	}
	b, err := json.Marshal(ids)
	if err != nil {
		return "null"
	}
	return string(b)
}

// checkDraftAttachmentIDsTx 核对草稿显式选择的附件都登记在本项目，且没有分配给任务或别的草稿
// （T511 第 2.1 节）。保存时就挡住明显的错误；可绑定状态的最终核对在受理事务里按原归属条件更新。
func (s *Store) checkDraftAttachmentIDsTx(ctx context.Context, tx *sql.Tx, projectID int64, draftID *int64, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	holders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids)+2)
	args = append(args, projectID)
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, task_id, draft_id FROM task_attachments WHERE project_id = ? AND id IN (`+holders+`)`, args...)
	if err != nil {
		return mapErr(err)
	}
	defer rows.Close()
	found := map[int64]bool{}
	for rows.Next() {
		var id int64
		var taskID, owner sql.NullInt64
		if err := rows.Scan(&id, &taskID, &owner); err != nil {
			return mapErr(err)
		}
		if taskID.Valid || (owner.Valid && (draftID == nil || owner.Int64 != *draftID)) {
			return model.Invalid("attachmentIds 里有已分配给任务或其他草稿的附件")
		}
		found[id] = true
	}
	if err := rows.Close(); err != nil {
		return mapErr(err)
	}
	for _, id := range ids {
		if !found[id] {
			return model.Invalid("attachmentIds 里有不属于本项目的附件")
		}
	}
	return nil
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
	return s.DispatchDraftPrepared(ctx, draftID, TaskInput{
		Cwd: cwd, Priority: d.Priority, AgentID: d.AgentID, UserPrompt: d.UserPrompt,
		FullPrompt: fullPrompt, SpecPath: d.SpecPath, NoSpec: d.NoSpec,
	})
}

// DispatchDraftPrepared 使用经过 PrepareSubmit 校验与补全的 TaskInput 将草稿原子转正为正式任务。
// 保留草稿的 title/projectId/specSessionId，并把挂在草稿上的附件改挂到新任务。
func (s *Store) DispatchDraftPrepared(ctx context.Context, draftID int64, prepared TaskInput) (*model.Task, error) {
	d, err := s.GetDraft(ctx, draftID)
	if err != nil {
		return nil, err
	}
	if d.Status == model.DraftStatusDispatched {
		return nil, ErrDraftDispatched
	}
	tasks, err := s.DispatchBatch(ctx, []*model.TaskDraft{d}, []TaskInput{prepared})
	if err != nil {
		return nil, err
	}
	return tasks[0], nil
}

// ResolveDraftBatch 校验完整依赖图，按前置顺序计算预览摘要。转正仍会在写锁内复核每一条草稿。
func ResolveDraftBatch(drafts []*model.TaskDraft, inputs []TaskInput) error {
	_, err := resolveDraftBatch(drafts, inputs, true)
	return err
}

func resolveDraftBatch(drafts []*model.TaskDraft, inputs []TaskInput, preview bool) (map[int64]int, error) {
	if len(drafts) == 0 || len(drafts) != len(inputs) {
		return nil, model.Invalid("草稿批次无效")
	}
	index := map[int64]int{}
	for i, d := range drafts {
		if d.ProjectID != drafts[0].ProjectID {
			return nil, model.Invalid("仅支持同一项目的依赖")
		}
		if _, exists := index[d.ID]; exists {
			return nil, model.Invalid("草稿重复")
		}
		index[d.ID] = i
	}
	visited := map[int64]bool{}
	var visit func(int64) error
	visit = func(id int64) error {
		i, ok := index[id]
		if !ok {
			return model.Invalid("需同时调度前置草稿 #%d", id)
		}
		if done, seen := visited[id]; seen {
			if !done {
				return model.Invalid("草稿 #%d 存在循环依赖", id)
			}
			return nil
		}
		visited[id] = false
		parents := make([]string, 0, len(drafts[i].DependsOn))
		for _, p := range drafts[i].DependsOn {
			if err := visit(p); err != nil {
				return err
			}
			parents = append(parents, inputs[index[p]].PolicyDigest)
			if inputs[index[p]].Acceptance == nil {
				return model.Invalid("前置草稿 #%d 缺少验收方案", p)
			}
		}
		if preview {
			// 摘要包含已解析的执行范围、检查定义、验收配置和全部前置版本。不得把上次摘要本身算入。
			// 草稿的资料附件选择只在显式设置过时进入摘要：没有资料选择的旧草稿摘要与 T510 相同。
			in := inputs[i]
			in.PolicyDigest = ""
			body, err := json.Marshal(struct {
				Draft   json.RawMessage
				Input   TaskInput
				Parents []string
			}{draftDigestJSON(drafts[i]), in, parents})
			if err != nil {
				return err
			}
			inputs[i].PolicyDigest = fmt.Sprintf("sha256:%x", sha256.Sum256(body))
		}
		visited[id] = true
		return nil
	}
	for _, d := range drafts {
		if err := visit(d.ID); err != nil {
			return nil, err
		}
	}
	return index, nil
}

// DispatchBatch 在写锁内复核草稿，全部任务和依赖一次提交，防止任务先于依赖生效。
func (s *Store) DispatchBatch(ctx context.Context, drafts []*model.TaskDraft, inputs []TaskInput) ([]*model.Task, error) {
	index, err := resolveDraftBatch(drafts, inputs, false)
	if err != nil {
		return nil, err
	}
	tasks := make([]*model.Task, len(drafts))
	err = s.InTx(ctx, func(tx *sql.Tx) error {
		for i, d := range drafts {
			current := &model.TaskDraft{}
			if err := scanDraft(tx.QueryRowContext(ctx, "SELECT "+draftColumns+" FROM task_drafts WHERE id=?", d.ID), current); err != nil {
				return err
			}
			if current.Status != model.DraftStatusDraft {
				return ErrDraftDispatched
			}
			if !reflect.DeepEqual(current, d) {
				return ErrAcceptanceConflict
			}
			if d.SpecGenTaskID != nil {
				var valid bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM project_specs WHERE id=? AND project_id=? AND status='confirmed' AND gen_task_id=?)`, nullInt64(d.SpecSessionID), d.ProjectID, *d.SpecGenTaskID).Scan(&valid); err != nil {
					return err
				}
				if !valid {
					return ErrConflict
				}
			}
			task, err := s.dispatchOne(ctx, tx, d, inputs[i])
			if err != nil {
				return err
			}
			tasks[i] = task
		}
		for i, d := range drafts {
			for _, pre := range d.DependsOn {
				if _, err := tx.ExecContext(ctx, "INSERT INTO task_dependencies(task_id,prerequisite) VALUES(?,?)", tasks[i].ID, tasks[index[pre]].ID); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return tasks, nil
}

func (s *Store) dispatchOne(ctx context.Context, tx *sql.Tx, d *model.TaskDraft, prepared TaskInput) (*model.Task, error) {
	draftID := d.ID
	priority := prepared.Priority
	if priority == "" {
		priority = d.Priority
	}
	agentID := prepared.AgentID
	if agentID == nil {
		agentID = d.AgentID
	}
	specPath := prepared.SpecPath
	if specPath == nil {
		specPath = d.SpecPath
	}
	userPrompt := prepared.UserPrompt
	if strings.TrimSpace(userPrompt) == "" {
		userPrompt = d.UserPrompt
	}
	res, err := tx.ExecContext(ctx, `UPDATE task_drafts SET status = 'dispatched', updated_at = ? WHERE id = ? AND status = 'draft'`,
		s.Now(), draftID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrDraftDispatched
	}
	now := s.Now()
	prompt := model.MaskKeyInText(userPrompt)
	title := firstLine(model.MaskKeyInText(d.Title + "\n" + prompt))
	if strings.TrimSpace(d.Title) != "" {
		title = firstLine(model.MaskKeyInText(d.Title))
	}
	insert, err := tx.ExecContext(ctx, `INSERT INTO tasks (title, cwd, priority, agent_id, user_prompt, full_prompt,
			spec_path, spec_no_spec, state, queued_at, state_since, created_at, project_id, spec_session_id, task_kind)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'queued', ?, ?, ?, ?, ?, 'normal')`,
		title, prepared.Cwd, priority, nullInt64(agentID), prompt, model.MaskKeyInText(prepared.FullPrompt),
		nullStr(specPath), d.NoSpec, now, now, now, d.ProjectID, nullInt64(d.SpecSessionID))
	if err != nil {
		return nil, mapErr(err)
	}
	taskID, _ := insert.LastInsertId()
	if _, err := tx.ExecContext(ctx, `INSERT INTO task_events (task_id, at, from_state, to_state, reason, source)
			VALUES (?, ?, '', 'queued', '从草稿转正', 'user')`, taskID, now); err != nil {
		return nil, err
	}
	// 旧 agent 沿用原草稿绑定逻辑：挂在这条草稿上的附件改挂到任务上。受管任务的资料授权只来自显式选择，
	// 不挪用草稿上未选择的附件（T511 第 2.1 节）。
	if prepared.Execution == nil {
		if _, err := tx.ExecContext(ctx, "UPDATE task_attachments SET task_id = ? WHERE draft_id = ? AND task_id IS NULL",
			taskID, draftID); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE task_drafts SET task_id = ? WHERE id = ?", taskID, draftID); err != nil {
		return nil, err
	}
	task := &model.Task{
		ID: taskID, Title: title, Cwd: prepared.Cwd, Priority: priority, AgentID: agentID,
		UserPrompt: prompt, FullPrompt: model.MaskKeyInText(prepared.FullPrompt), SpecPath: specPath, NoSpec: d.NoSpec,
		State: model.TaskQueued, QueuedAt: now, StateSince: now, ProjectID: &d.ProjectID, SpecSessionID: d.SpecSessionID,
		TaskKind: model.TaskKindNormal, CreatedAt: now,
	}
	// 受管任务的策略与摘要冻结在转正事务里（契约 10.7）：整批同一个事务，失败不留授权。
	if prepared.Execution != nil {
		cwd, err := model.NormalizeCwd(prepared.Cwd)
		if err != nil {
			return nil, err
		}
		text, digest := prepared.Execution.CanonicalJSON()
		if err := s.FreezeWorkerPolicyTx(ctx, tx, task.ID, text, digest, cwd); err != nil {
			return nil, err
		}
		if prepared.ContextPolicy != "" {
			if err := s.SetWorkerContextPolicyTx(ctx, tx, task.ID, 1, prepared.ContextPolicy, prepared.ContextDigest, false); err != nil {
				return nil, err
			}
			for _, b := range prepared.ContextBindings {
				if err := s.InsertWorkerContextAttachmentTx(ctx, tx, task.ID, 1, b, 0); err != nil {
					return nil, err
				}
				if err := s.ClaimAttachmentForTaskTx(ctx, tx, b.ID, task.ID, d.ProjectID, &draftID); err != nil {
					return nil, err
				}
			}
		}
		if prepared.DebugChecks != "" {
			if err := s.SetWorkerDebugChecksTx(ctx, tx, task.ID, prepared.DebugChecks); err != nil {
				return nil, err
			}
		}
	}
	if err := insertAcceptance(ctx, tx, task.ID, now, &prepared); err != nil {
		return nil, err
	}
	return task, nil
}

// draftDigestV1 是 T510 草稿摘要对 TaskDraft 的编码（字段顺序与 JSON 标签与 model.TaskDraft 相同，
// 不含 T511 新增的 attachmentIds）。没有资料选择的草稿沿用它，摘要保持不变。
type draftDigestV1 struct {
	Execution     *model.ExecutionPolicy `json:"execution,omitempty"`
	SpecGenTaskID *int64                 `json:"specGenTaskId,omitempty"`
	Acceptance    *model.AcceptancePlan  `json:"acceptance,omitempty"`
	DependsOn     []int64                `json:"dependsOn,omitempty"`
	ID            int64                  `json:"id"`
	ProjectID     int64                  `json:"projectId"`
	SpecSessionID *int64                 `json:"specSessionId"`
	SortOrder     int                    `json:"sortOrder"`
	Title         string                 `json:"title"`
	UserPrompt    string                 `json:"userPrompt"`
	Priority      model.TaskPriority     `json:"priority"`
	AgentID       *int64                 `json:"agentId"`
	SpecPath      *string                `json:"specPath"`
	NoSpec        bool                   `json:"noSpec"`
	Status        model.DraftStatus      `json:"status"`
	TaskID        *int64                 `json:"taskId"`
	CreatedAt     int64                  `json:"createdAt"`
	UpdatedAt     int64                  `json:"updatedAt"`
}

func draftDigestJSON(d *model.TaskDraft) json.RawMessage {
	v1 := draftDigestV1{
		Execution: d.Execution, SpecGenTaskID: d.SpecGenTaskID, Acceptance: d.Acceptance, DependsOn: d.DependsOn,
		ID: d.ID, ProjectID: d.ProjectID, SpecSessionID: d.SpecSessionID, SortOrder: d.SortOrder, Title: d.Title,
		UserPrompt: d.UserPrompt, Priority: d.Priority, AgentID: d.AgentID, SpecPath: d.SpecPath, NoSpec: d.NoSpec,
		Status: d.Status, TaskID: d.TaskID, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
	}
	if d.AttachmentIDs == nil {
		b, _ := json.Marshal(v1)
		return b
	}
	body, _ := json.Marshal(struct {
		draftDigestV1
		AttachmentIDs []int64 `json:"attachmentIds"`
	}{v1, d.AttachmentIDs})
	return body
}
