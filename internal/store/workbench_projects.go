package store

// v0.5（008 T733、T734）：工作台项目空间、规范与草稿的扩展存储。
// 旧项目、旧规范、旧草稿与旧附件保持 legacy 原样；新项目写 space = 'workbench'。
// 工作台的侧车任务号写在 workbench_task_ref，不写旧 task_id 列。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"tgw/internal/model"
)

// 项目空间取值（与迁移 022 的 CHECK 一致）。
const (
	ProjectSpaceLegacy    = "legacy"
	ProjectSpaceWorkbench = "workbench"
)

// ListProjectsBySpace 返回指定空间的项目，按创建顺序。
func (s *Store) ListProjectsBySpace(ctx context.Context, space string) ([]*model.Project, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+projectColumns+" FROM projects WHERE space = ? ORDER BY id", space)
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

// ProjectSpaceOf 返回项目的空间；项目不存在返回 ErrNotFound。
func (s *Store) ProjectSpaceOf(ctx context.Context, id int64) (string, error) {
	var space string
	if err := s.db.QueryRowContext(ctx, "SELECT space FROM projects WHERE id = ?", id).Scan(&space); err != nil {
		return "", mapErr(err)
	}
	return space, nil
}

// 工作台内部证据服务按编号、项目 UUID 或目录定位时都必须隔离旧项目。
func (s *Store) WorkbenchProject(ctx context.Context, id int64) (*model.Project, error) {
	return s.getProject(ctx, s.db, "id = ? AND space = ?", id, ProjectSpaceWorkbench)
}

func (s *Store) WorkbenchProjectByUUID(ctx context.Context, uuid string) (*model.Project, error) {
	return s.getProject(ctx, s.db, "uuid = ? AND space = ?", uuid, ProjectSpaceWorkbench)
}

func (s *Store) WorkbenchProjectByCwd(ctx context.Context, cwd string) (*model.Project, error) {
	abs, err := model.NormalizeCwd(cwd)
	if err != nil {
		return nil, err
	}
	return s.getProject(ctx, s.db, "cwd = ? AND space = ?", abs, ProjectSpaceWorkbench)
}

// ---- 规范会话的侧车任务引用与版本 ----

// CreateWorkbenchSpec 将请求号和目标目录与规范一次写入。重发时取回原记录，
// 即使最初的进程在侧车响应返回前退出，重发也沿用相同规范编号和派发请求号。
func (s *Store) CreateWorkbenchSpec(ctx context.Context, in SpecInput, dir, requestID string) (*model.ProjectSpec, error) {
	if err := model.ValidateSpecRequirement(in.Title, in.Requirement); err != nil {
		return nil, err
	}
	now := s.Now()
	title := strings.TrimSpace(in.Title)
	var id int64
	err := s.db.QueryRowContext(ctx, `INSERT INTO project_specs
      (project_id, title, requirement, status, spec_dir, generate_request_id, created_at, updated_at)
      VALUES (?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?)
      ON CONFLICT(project_id, generate_request_id) DO NOTHING RETURNING id`,
		in.ProjectID, title, in.Requirement, model.SpecGenerating, dir, requestID, now, now).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = s.db.QueryRowContext(ctx, `SELECT id FROM project_specs WHERE project_id=? AND generate_request_id=?`, in.ProjectID, requestID).Scan(&id)
	}
	if err != nil {
		return nil, mapErr(err)
	}
	sp, err := s.GetSpec(ctx, id)
	if err != nil {
		return nil, err
	}
	if sp.Title != title || sp.Requirement != in.Requirement {
		return nil, ErrConflict
	}
	return sp, nil
}

// WorkbenchSpecMeta 是规范会话在工作台里的扩展列。
type WorkbenchSpecMeta struct {
	WorkbenchTaskRef *string
	Version          int
}

// GetSpecWorkbenchMeta 读取规范会话的侧车任务引用与版本。
func (s *Store) GetSpecWorkbenchMeta(ctx context.Context, id int64) (*WorkbenchSpecMeta, error) {
	var ref sql.NullString
	var version int
	err := s.db.QueryRowContext(ctx, "SELECT workbench_task_ref, version FROM project_specs WHERE id = ?", id).
		Scan(&ref, &version)
	if err != nil {
		return nil, mapErr(err)
	}
	return &WorkbenchSpecMeta{WorkbenchTaskRef: ptrStrNull(ref), Version: version}, nil
}

// StartSpecWorkbench 记录一次工作台受理的规范生成（revise=false）或修订（revise=true）：
// 状态置为 generating/revising，写入新的侧车任务引用与递增后的版本，清掉失败原因。
func (s *Store) StartSpecWorkbench(ctx context.Context, id int64, revise bool, ref string, version int) error {
	status := model.SpecGenerating
	if revise {
		status = model.SpecRevising
	}
	res, err := s.db.ExecContext(ctx, `UPDATE project_specs SET status = ?, workbench_task_ref = ?, version = ?,
		failure_reason = NULL, updated_at = ? WHERE id = ?`,
		status, ref, version, s.Now(), id)
	if err != nil {
		return mapErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetSpecDir 记录规范会话的目标目录（相对项目根目录，正斜杠）。
func (s *Store) SetSpecDir(ctx context.Context, id int64, specDir string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE project_specs SET spec_dir = ?, updated_at = ? WHERE id = ?", specDir, s.Now(), id)
	return err
}

// SetSpecWorkbenchRef 只更新规范会话的侧车任务引用。
func (s *Store) SetSpecWorkbenchRef(ctx context.Context, id int64, ref string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE project_specs SET workbench_task_ref = ?, updated_at = ? WHERE id = ?", ref, s.Now(), id)
	return err
}

// SetSpecWorkbenchSession 记录工作台规范任务对应的会话号。
func (s *Store) SetSpecWorkbenchSession(ctx context.Context, id int64, sessionID string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE project_specs SET session_id = ?, updated_at = ? WHERE id = ?", sessionID, s.Now(), id)
	return err
}

// SetSpecReviewingWorkbench 记录工作台规范任务已交付：进入 reviewing，定位 spec.md 并记下修改时间指纹。
func (s *Store) SetSpecReviewingWorkbench(ctx context.Context, id int64, specPath, specDir, sessionID string, mtimeNS int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE project_specs SET status = ?, spec_path = ?, spec_dir = ?, session_id = ?,
		spec_mtime_ns = ?, failure_reason = NULL, updated_at = ? WHERE id = ? AND status NOT IN ('confirmed')`,
		model.SpecReviewing, specPath, specDir, sessionID, mtimeNS, s.Now(), id)
	return err
}

// ---- 草稿扩展列 ----

// WorkbenchDraftMeta 是草稿在工作台里的扩展列（旧 task_id 不在这里）。
type WorkbenchDraftMeta struct {
	WorkbenchTaskRef *string
	Version          int
	Budget           json.RawMessage
}

// GetDraftWorkbenchMeta 读取草稿的侧车任务引用、版本与冻结预算。
func (s *Store) GetDraftWorkbenchMeta(ctx context.Context, id int64) (*WorkbenchDraftMeta, error) {
	var ref sql.NullString
	var version int
	var budget string
	err := s.db.QueryRowContext(ctx, "SELECT workbench_task_ref, version, budget_json FROM task_drafts WHERE id = ?", id).
		Scan(&ref, &version, &budget)
	if err != nil {
		return nil, mapErr(err)
	}
	meta := &WorkbenchDraftMeta{WorkbenchTaskRef: ptrStrNull(ref), Version: version}
	if trimmed := trimJSONNull(budget); trimmed != "" {
		meta.Budget = json.RawMessage(trimmed)
	}
	return meta, nil
}

// SetDraftBudget 冻结一条未转正草稿的预算（JSON；nil 或 "null" 清空）。
func (s *Store) SetDraftBudget(ctx context.Context, id int64, budget json.RawMessage) error {
	raw := trimJSONNull(string(budget))
	if raw == "" {
		raw = "null"
	}
	res, err := s.db.ExecContext(ctx, "UPDATE task_drafts SET budget_json = ?, version = version + 1, updated_at = ? WHERE id = ? AND status = 'draft'",
		raw, s.Now(), id)
	if err != nil {
		return mapErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func trimJSONNull(raw string) string {
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case ' ', '\t', '\r', '\n':
			continue
		}
		if raw[i:] == "null" {
			return ""
		}
		return raw[i:]
	}
	return ""
}

// ---- 工作台草稿批量派发的幂等记录 ----

// ErrWorkbenchDispatchConflict 表示同一 requestId 的内容与已记录的派发不同。
var ErrWorkbenchDispatchConflict = errors.New("同一请求号的派发内容不同")

// ErrWorkbenchDraftChanged 表示提交事务时草稿状态或版本已经变化。
var ErrWorkbenchDraftChanged = errors.New("草稿在派发期间已被修改或转正")

// WorkbenchDispatchRecord 是一次成功派发的幂等记录。
type WorkbenchDispatchRecord struct {
	RequestID   string
	RequestHash string
	Response    []byte
	CreatedAt   int64
}

// GetWorkbenchDispatch 按 requestId 读取已成功派发的记录；没有返回 ErrNotFound。
func (s *Store) GetWorkbenchDispatch(ctx context.Context, requestID string) (*WorkbenchDispatchRecord, error) {
	var rec WorkbenchDispatchRecord
	var response string
	if err := s.db.QueryRowContext(ctx,
		"SELECT request_id, request_hash, response, created_at FROM workbench_dispatch_requests WHERE request_id = ?", requestID).
		Scan(&rec.RequestID, &rec.RequestHash, &response, &rec.CreatedAt); err != nil {
		return nil, mapErr(err)
	}
	rec.Response = []byte(response)
	return &rec, nil
}

// DraftDispatchUpdate 是派发成功时一条草稿的本地改写。
type DraftDispatchUpdate struct {
	DraftID          int64
	ExpectedVersion  int
	WorkbenchTaskRef string
}

// CommitWorkbenchDraftDispatch 在一个事务里把整批草稿标为 dispatched 并写 workbench_task_ref，
// 同时登记 requestId 的幂等记录。任何一条草稿状态或版本不符都整批回滚。
// 绝不写旧 task_id 列；旧附件 task_id 也保持 NULL，只写工作台引用。
func (s *Store) CommitWorkbenchDraftDispatch(ctx context.Context, requestID, requestHash string, updates []DraftDispatchUpdate, response []byte) error {
	now := s.Now()
	return s.InTx(ctx, func(tx *sql.Tx) error {
		var existingHash, existingResponse string
		err := tx.QueryRowContext(ctx, "SELECT request_hash, response FROM workbench_dispatch_requests WHERE request_id = ?", requestID).
			Scan(&existingHash, &existingResponse)
		if err == nil {
			if existingHash != requestHash {
				return ErrWorkbenchDispatchConflict
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		for _, u := range updates {
			res, err := tx.ExecContext(ctx, `UPDATE task_drafts SET status = 'dispatched', workbench_task_ref = ?, updated_at = ?
				WHERE id = ? AND status = 'draft' AND version = ?`,
				u.WorkbenchTaskRef, now, u.DraftID, u.ExpectedVersion)
			if err != nil {
				return mapErr(err)
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return ErrWorkbenchDraftChanged
			}
			if u.WorkbenchTaskRef != "" {
				// 只更新工作台引用列，旧 task_id 列保持原值（新草稿为 NULL）。
				if _, err := tx.ExecContext(ctx, `UPDATE task_attachments SET workbench_task_ref = ?
					WHERE draft_id = ? AND task_id IS NULL`, u.WorkbenchTaskRef, u.DraftID); err != nil {
					return err
				}
				// 草稿显式选择的附件可能没有 draft_id，也一并写工作台引用（不碰 task_id）。
				var idsJSON string
				if err := tx.QueryRowContext(ctx, "SELECT attachment_ids FROM task_drafts WHERE id = ?", u.DraftID).Scan(&idsJSON); err != nil {
					return err
				}
				var ids []int64
				if json.Unmarshal([]byte(idsJSON), &ids) == nil && len(ids) > 0 {
					holders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
					args := make([]any, 0, len(ids)+1)
					args = append(args, u.WorkbenchTaskRef)
					for _, id := range ids {
						args = append(args, id)
					}
					if _, err := tx.ExecContext(ctx, `UPDATE task_attachments SET workbench_task_ref = ?
						WHERE task_id IS NULL AND id IN (`+holders+`)`, args...); err != nil {
						return err
					}
				}
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO workbench_dispatch_requests (request_id, request_hash, response, created_at)
			VALUES (?, ?, ?, ?)`, requestID, requestHash, string(response), now)
		if err != nil {
			return mapErr(err)
		}
		return nil
	})
}
