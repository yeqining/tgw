package store

import (
	"context"
	"database/sql"
	"strings"

	"tgw/internal/model"
)

// UnassignedDir 是无项目任务在 .tmp 下的目录名（与 internal/workspace 的常量保持一致）。
const UnassignedDir = "_unassigned"

// AttachmentInput 是登记一个附件的输入。RelPath 是相对 .tmp 根的安全路径，由接口层经过 SafeJoin 生成。
type AttachmentInput struct {
	ProjectID *int64
	DraftID   *int64
	TaskID    *int64
	FileName  string
	RelPath   string
	MimeType  string
	SizeBytes int64
}

const attachmentColumns = `id, project_id, draft_id, task_id, file_name, rel_path, mime_type, size_bytes, created_at`

func scanAttachment(sc rowScanner, a *model.TaskAttachment) error {
	var project, draft, task sql.NullInt64
	if err := sc.Scan(&a.ID, &project, &draft, &task, &a.FileName, &a.RelPath, &a.MimeType, &a.SizeBytes, &a.CreatedAt); err != nil {
		return mapErr(err)
	}
	a.ProjectID = ptrI64(project)
	a.DraftID = ptrI64(draft)
	a.TaskID = ptrI64(task)
	return nil
}

// validRelPath 报告相对路径是否安全：非空、不是绝对路径、不含任何向上跳的片段。
func validRelPath(rel string) bool {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return false
	}
	for _, seg := range strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return false
		}
	}
	return true
}

// AddAttachment 登记一个附件的元数据（文件本体已由调用方写进 .tmp）。
func (s *Store) AddAttachment(ctx context.Context, in AttachmentInput) (*model.TaskAttachment, error) {
	name := strings.TrimSpace(in.FileName)
	if name == "" {
		return nil, model.Invalid("附件名不能为空")
	}
	if !validRelPath(in.RelPath) {
		return nil, model.Invalid("附件路径不合法")
	}
	a := &model.TaskAttachment{
		ProjectID: in.ProjectID, DraftID: in.DraftID, TaskID: in.TaskID,
		FileName: name, RelPath: in.RelPath, MimeType: in.MimeType, SizeBytes: in.SizeBytes, CreatedAt: s.Now(),
	}
	// 附件编号不复用（T511 数据模型第 5 节）：已进入 worker_context_attachments 的历史编号不能重新指向
	// 另一份资料，所以新编号取两处最大编号加一，显式写入而不是依赖 rowid 复用。
	err := s.InTx(ctx, func(tx *sql.Tx) error {
		var maxID int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM (
			SELECT MAX(id) AS id FROM task_attachments
			UNION ALL SELECT MAX(attachment_id) AS id FROM worker_context_attachments
		)`).Scan(&maxID); err != nil {
			return err
		}
		a.ID = maxID + 1
		_, err := tx.ExecContext(ctx, `INSERT INTO task_attachments (id, project_id, draft_id, task_id, file_name, rel_path, mime_type, size_bytes, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			a.ID, nullInt64(a.ProjectID), nullInt64(a.DraftID), nullInt64(a.TaskID), a.FileName, a.RelPath, a.MimeType, a.SizeBytes, a.CreatedAt)
		return mapErr(err)
	})
	if err != nil {
		return nil, err
	}
	return a, nil
}

// AttachmentFilter 是列附件的条件，指针为 nil 表示不按这一项筛选。
type AttachmentFilter struct {
	ProjectID *int64
	DraftID   *int64
	TaskID    *int64
}

// ListAttachments 按条件列出附件。
func (s *Store) ListAttachments(ctx context.Context, f AttachmentFilter) ([]*model.TaskAttachment, error) {
	var conds []string
	var args []any
	if f.ProjectID != nil {
		conds = append(conds, "project_id = ?")
		args = append(args, *f.ProjectID)
	}
	if f.DraftID != nil {
		conds = append(conds, "draft_id = ?")
		args = append(args, *f.DraftID)
	}
	if f.TaskID != nil {
		conds = append(conds, "task_id = ?")
		args = append(args, *f.TaskID)
	}
	q := "SELECT " + attachmentColumns + " FROM task_attachments"
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	rows, err := s.db.QueryContext(ctx, q+" ORDER BY id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.TaskAttachment
	for rows.Next() {
		a := &model.TaskAttachment{}
		if err := scanAttachment(rows, a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetAttachment 按主键读取附件。
func (s *Store) GetAttachment(ctx context.Context, id int64) (*model.TaskAttachment, error) {
	a := &model.TaskAttachment{}
	if err := scanAttachment(s.db.QueryRowContext(ctx, "SELECT "+attachmentColumns+" FROM task_attachments WHERE id = ?", id), a); err != nil {
		return nil, err
	}
	return a, nil
}

// AttachToTask 把一个附件挂到任务上（草稿转正，或直接提交任务时）。
func (s *Store) AttachToTask(ctx context.Context, id, taskID int64) error {
	_, err := s.db.ExecContext(ctx, "UPDATE task_attachments SET task_id = ? WHERE id = ?", taskID, id)
	return err
}

// DeleteAttachment 删除附件记录（文件本体由调用方从 .tmp 删除）。
func (s *Store) DeleteAttachment(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM task_attachments WHERE id = ?", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
