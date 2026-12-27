package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"

	"tgw/internal/model"
)

// bindManagedSpecTx 规范任务与会话一次绑定。并发修订按上次生成任务号判重，失败回滚整个任务。
func (s *Store) bindManagedSpecTx(ctx context.Context, tx *sql.Tx, t *model.Task, in *TaskInput) error {
	if t.ProjectID == nil || t.SpecSessionID == nil || t.AgentID == nil || in.SpecDir == "" {
		return model.Invalid("受管规范缺少项目、会话、agent 或规范目录")
	}
	var sp model.ProjectSpec
	if err := scanSpec(tx.QueryRowContext(ctx, "SELECT "+specColumns+" FROM project_specs WHERE id=? AND project_id=?", *t.SpecSessionID, *t.ProjectID), &sp); err != nil {
		return err
	}
	status := model.SpecGenerating
	var session any
	if t.TaskKind == model.TaskKindSpecGen {
		if sp.Status != model.SpecGenerating || sp.GenTaskID != nil {
			return ErrConflict
		}
	} else {
		status = model.SpecRevising
		if sp.Status.Busy() || sp.SpecDir != in.SpecDir || !reflect.DeepEqual(sp.GenTaskID, in.SpecPreviousTaskID) {
			return ErrConflict
		}
		if sp.GenTaskID != nil && sp.SessionID != nil && sp.Status != model.SpecFailed {
			prev, err := s.GetWorkerBindingTx(ctx, tx, *sp.GenTaskID, 1)
			if err != nil {
				return err
			}
			if prev != nil && prev.AgentID != nil && *prev.AgentID == *t.AgentID && prev.HasSession && prev.SessionID != "" && prev.SessionID == *sp.SessionID && prev.WorkRoot == t.Cwd {
				usable, err := s.workerSessionUsableTx(ctx, tx, *prev.AgentID, prev.ScopeID)
				if err != nil {
					return err
				}
				if usable {
					if _, err = s.UpdateWorkerBindingTx(ctx, tx, t.ID, 1, WorkerBindingPatch{ScopeID: &prev.ScopeID, SessionID: &prev.SessionID, Cursor: &prev.Cursor, HasSession: &prev.HasSession, BaseURL: &prev.BaseURL}); err != nil {
						return err
					}
					session = prev.SessionID
				}
			}
		}
	}
	// 同一规范目录同一时间只允许一个写者，不覆盖另一会话的锁版目录。
	res, err := tx.ExecContext(ctx, `UPDATE project_specs SET status=?,gen_task_id=?,spec_dir=?,session_id=?,confirmed_at=NULL,spec_mtime_ns=NULL,failure_reason=NULL,updated_at=?
 WHERE id=? AND NOT EXISTS(SELECT 1 FROM project_specs WHERE project_id=? AND id<>? AND spec_dir=? COLLATE NOCASE AND status IN ('generating','revising','confirmed'))`,
		status, t.ID, in.SpecDir, session, s.Now(), sp.ID, sp.ProjectID, sp.ID, in.SpecDir)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrConflict
	}
	return nil
}

// FinishManagedSpecTx 受管任务只认绑定目录。任务成功与进入审阅同时提交，避免重启或延迟回调误选其他规范。
func (s *Store) FinishManagedSpecTx(ctx context.Context, tx *sql.Tx, t *model.Task, session string) error {
	if t.ProjectID == nil || t.SpecSessionID == nil {
		return ErrConflict
	}
	var dir string
	if err := tx.QueryRowContext(ctx, "SELECT spec_dir FROM project_specs WHERE id=? AND project_id=? AND gen_task_id=?", *t.SpecSessionID, *t.ProjectID, t.ID).Scan(&dir); err != nil {
		return err
	}
	if dir == "" {
		return ErrConflict
	}
	path := filepath.Join(t.Cwd, filepath.FromSlash(dir), "spec.md")
	_, err := tx.ExecContext(ctx, `UPDATE project_specs SET status='reviewing',spec_path=?,session_id=?,failure_reason=NULL,updated_at=? WHERE id=? AND gen_task_id=?`, path, session, s.Now(), *t.SpecSessionID, t.ID)
	return err
}

// ConfirmedSpecDirs 返回只读的规范目录。按绝对位置匹配，普通任务换项目或从子目录启动也受限。
func (s *Store) ConfirmedSpecDirs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT DISTINCT spec_path FROM project_specs WHERE status='confirmed' AND spec_path<>''")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var dirs []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		dirs = append(dirs, filepath.Dir(path))
	}
	return dirs, rows.Err()
}
