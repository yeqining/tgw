package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"

	"tgw/internal/model"
)

// SpecInput 是新建一个规范会话的输入。
type SpecInput struct {
	ProjectID   int64
	Title       string
	Requirement string
}

const specColumns = `id, project_id, title, requirement, spec_dir, spec_path, status, session_id, gen_task_id,
	confirmed_at, spec_mtime_ns, failure_reason, created_at, updated_at`

func scanSpec(sc rowScanner, sp *model.ProjectSpec) error {
	var session sql.NullString
	var genTask, confirmed, mtime sql.NullInt64
	var failure sql.NullString
	if err := sc.Scan(&sp.ID, &sp.ProjectID, &sp.Title, &sp.Requirement, &sp.SpecDir, &sp.SpecPath, &sp.Status, &session,
		&genTask, &confirmed, &mtime, &failure, &sp.CreatedAt, &sp.UpdatedAt); err != nil {
		return mapErr(err)
	}
	sp.SessionID = ptrStrNull(session)
	sp.GenTaskID = ptrI64(genTask)
	sp.ConfirmedAt = ptrI64(confirmed)
	sp.SpecMtimeNS = ptrI64(mtime)
	sp.FailureReason = ptrStrNull(failure)
	return nil
}

// CreateSpec 新建一个规范会话，状态为 generating。
func (s *Store) CreateSpec(ctx context.Context, in SpecInput) (*model.ProjectSpec, error) {
	if err := model.ValidateSpecRequirement(in.Title, in.Requirement); err != nil {
		return nil, err
	}
	now := s.Now()
	sp := &model.ProjectSpec{
		ProjectID:   in.ProjectID,
		Title:       strings.TrimSpace(in.Title),
		Requirement: in.Requirement,
		Status:      model.SpecGenerating,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO project_specs (project_id, title, requirement, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)`, sp.ProjectID, sp.Title, sp.Requirement, sp.Status, sp.CreatedAt, sp.UpdatedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	sp.ID, _ = res.LastInsertId()
	return sp, nil
}

// ImportSpec 直接导入项目目录下已存在的 spec.md，进入 reviewing 状态（FR-208）。
func (s *Store) ImportSpec(ctx context.Context, projectID int64, title, specPath string) (*model.ProjectSpec, error) {
	if strings.TrimSpace(specPath) == "" {
		return nil, model.Invalid("规范文件路径不能为空")
	}
	p, err := s.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	clean := filepath.Clean(specPath)
	rel := specRelativeDir(p.Cwd, clean)
	t := strings.TrimSpace(title)
	if t == "" {
		t = filepath.Base(filepath.Dir(clean))
	}
	if len([]rune(t)) > 120 {
		t = string([]rune(t)[:120])
	}
	now := s.Now()
	sp := &model.ProjectSpec{
		ProjectID:   projectID,
		Title:       t,
		Requirement: "导入已有规范：" + rel,
		SpecDir:     rel,
		SpecPath:    clean,
		Status:      model.SpecReviewing,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO project_specs (project_id, title, requirement, spec_dir, spec_path,
		status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		sp.ProjectID, sp.Title, sp.Requirement, sp.SpecDir, sp.SpecPath, sp.Status, sp.CreatedAt, sp.UpdatedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	sp.ID, _ = res.LastInsertId()
	return sp, nil
}

// BindSpecGenTask 绑定规范生成/修订的任务编号；只在状态仍为 generating/revising 时写入，
// 防止极快结束的回调已经把状态切到 reviewing/failed 后被晚到的绑定覆盖回去。
func (s *Store) BindSpecGenTask(ctx context.Context, id, taskID int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE project_specs SET gen_task_id = ?, updated_at = ?
		WHERE id = ? AND status IN ('generating', 'revising')`, taskID, s.Now(), id)
	return err
}

// GetSpec 按主键读取规范会话。
func (s *Store) GetSpec(ctx context.Context, id int64) (*model.ProjectSpec, error) {
	sp := &model.ProjectSpec{}
	if err := scanSpec(s.db.QueryRowContext(ctx, "SELECT "+specColumns+" FROM project_specs WHERE id = ?", id), sp); err != nil {
		return nil, err
	}
	return sp, nil
}

// ListSpecs 返回一个项目下全部规范会话，最近更新的在前。
func (s *Store) ListSpecs(ctx context.Context, projectID int64) ([]*model.ProjectSpec, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+specColumns+
		" FROM project_specs WHERE project_id = ? ORDER BY updated_at DESC, id DESC", projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.ProjectSpec
	for rows.Next() {
		sp := &model.ProjectSpec{}
		if err := scanSpec(rows, sp); err != nil {
			return nil, err
		}
		out = append(out, sp)
	}
	return out, rows.Err()
}

// SetSpecGenerated 记录一次生成或修订的完成：定位到规范文件，进入 reviewing。
// specPath 是 spec.md 的绝对路径；specDir 取它在项目目录下的相对路径（不在项目目录下时取目录名）。
func (s *Store) SetSpecGenerated(ctx context.Context, id int64, specPath, sessionID string, taskID *int64) error {
	if strings.TrimSpace(specPath) == "" {
		return model.Invalid("规范文件路径不能为空")
	}
	projectDir, err := s.projectDir(ctx, id)
	if err != nil {
		return err
	}
	rel := specRelativeDir(projectDir, specPath)
	_, err = s.db.ExecContext(ctx, `UPDATE project_specs SET status = ?, spec_path = ?, spec_dir = ?, session_id = ?,
		gen_task_id = ?, failure_reason = NULL, updated_at = ? WHERE id = ?`,
		model.SpecReviewing, filepath.Clean(specPath), rel, sessionID, nullInt64(taskID), s.Now(), id)
	return err
}

// SetSpecFailed 记录生成或修订失败。
func (s *Store) SetSpecFailed(ctx context.Context, id int64, reason string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE project_specs SET status = ?, failure_reason = ?, updated_at = ? WHERE id = ?",
		model.SpecFailed, reason, s.Now(), id)
	return err
}

// SetSpecGenerating 让会话回到 generating（失败后重新生成）。
func (s *Store) SetSpecGenerating(ctx context.Context, id int64, sessionID string, taskID *int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE project_specs SET status = ?, session_id = ?, gen_task_id = ?,
		failure_reason = NULL, updated_at = ? WHERE id = ?`, model.SpecGenerating, sessionID, nullInt64(taskID), s.Now(), id)
	return err
}

// SetSpecRevising 记录使用者提出了修订意见：进入 revising。
func (s *Store) SetSpecRevising(ctx context.Context, id int64, sessionID string, taskID *int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE project_specs SET status = ?, session_id = ?, gen_task_id = ?,
		failure_reason = NULL, updated_at = ? WHERE id = ?`, model.SpecRevising, sessionID, nullInt64(taskID), s.Now(), id)
	return err
}

// SetSpecConfirmed 确认规范：记录确认时刻与 spec.md 的修改时间指纹。
func (s *Store) SetSpecConfirmed(ctx context.Context, id int64, mtimeNS int64) error {
	sp, err := s.GetSpec(ctx, id)
	if err != nil {
		return err
	}
	return s.ConfirmSpecVersion(ctx, sp, mtimeNS)
}

// ConfirmSpecVersion 避免文件核对期间开始的新修订被旧请求误确认。
func (s *Store) ConfirmSpecVersion(ctx context.Context, sp *model.ProjectSpec, mtimeNS int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE project_specs SET status=?,confirmed_at=?,spec_mtime_ns=?,updated_at=?
        WHERE id=? AND status=? AND gen_task_id IS ? AND spec_path=? AND status NOT IN ('generating','revising')`,
		model.SpecConfirmed, s.Now(), mtimeNS, s.Now(), sp.ID, sp.Status, nullInt64(sp.GenTaskID), sp.SpecPath)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrConflict
	}
	return nil
}

// SpecGenTaskDone 是规范生成任务结束时调度器要读的信息。
type SpecGenTaskDone struct {
	Spec    *model.ProjectSpec
	Project *model.Project
}

// SpecByGenTask 按生成任务的 ID 找到规范会话与所属项目。
func (s *Store) SpecByGenTask(ctx context.Context, taskID int64) (*SpecGenTaskDone, error) {
	sp := &model.ProjectSpec{}
	if err := scanSpec(s.db.QueryRowContext(ctx, "SELECT "+specColumns+" FROM project_specs WHERE gen_task_id = ?", taskID), sp); err != nil {
		return nil, err
	}
	p, err := s.GetProject(ctx, sp.ProjectID)
	if err != nil {
		return nil, err
	}
	return &SpecGenTaskDone{Spec: sp, Project: p}, nil
}

func (s *Store) projectDir(ctx context.Context, specID int64) (string, error) {
	var cwd string
	if err := s.db.QueryRowContext(ctx, "SELECT p.cwd FROM project_specs sp JOIN projects p ON p.id = sp.project_id WHERE sp.id = ?",
		specID).Scan(&cwd); err != nil {
		return "", err
	}
	return cwd, nil
}

// specRelativeDir 返回 spec.md 所在目录相对于项目目录的路径（统一成正斜杠）；逃出项目目录时只取目录名。
func specRelativeDir(projectDir, specPath string) string {
	dir := filepath.Dir(filepath.Clean(specPath))
	rel, err := filepath.Rel(filepath.Clean(projectDir), dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.Base(dir)
	}
	return filepath.ToSlash(rel)
}
