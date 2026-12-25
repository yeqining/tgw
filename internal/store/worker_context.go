package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"tgw/internal/model"
)

// T511 资料授权与回执的持久操作（contracts/t511.md、data-model 第 5 节）。
// 全部是 *Tx 方法：tx 为 nil 时自己开事务并提交，否则沿用调用方的事务。

// ErrContextConflict 表示资料授权的冻结或附件归属更新与当前状态不符（预览后归属或版本变化、批次冲突）。
// 接口层映射为 409 policy_digest_mismatch 并整批回滚。
var ErrContextConflict = errors.New("资料授权或附件归属已变化")

// ErrAttachmentInUse 表示附件仍在受管任务的授权或受保护的有效期内，不能删除。
var ErrAttachmentInUse = errors.New("附件仍被受管任务使用")

const workerContextAttachmentColumns = `task_id, execution_round, attachment_id, name, size_bytes, version,
	cache_root, rel_path, file_identity, revoked_at, created_at, updated_at`

// ContextAttachmentRow 是 worker_context_attachments 的一行（冻结的附件授权与文件定位）。
type ContextAttachmentRow struct {
	TaskID         int64
	ExecutionRound int
	AttachmentID   int64
	Name           string
	Size           int64
	Version        string
	CacheRoot      string
	RelPath        string
	FileIdentity   string
	RevokedAt      int64
	CreatedAt      int64
	UpdatedAt      int64
}

// Binding 转成摘要里的附件形状。
func (r ContextAttachmentRow) Binding() model.ContextAttachment {
	return model.ContextAttachment{ID: r.AttachmentID, Name: r.Name, Size: r.Size, Version: r.Version}
}

// SetWorkerContextPolicyTx 在受理事务里冻结这一轮的资料授权（T511）。已有授权时返回 ErrWorkerConflict
// ——授权只在受理或确认返工时写一次。contextJSON 为空表示没有资料授权，不写。
func (s *Store) SetWorkerContextPolicyTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, contextJSON, digest string, replanRequired bool) error {
	if strings.TrimSpace(contextJSON) == "" {
		return nil
	}
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	res, err := own.ExecContext(ctx,
		`UPDATE worker_bindings SET context_policy = ?, context_digest = ?, context_replan_required = ?, updated_at = ?
		  WHERE task_id = ? AND execution_round = ? AND context_policy = ''`,
		contextJSON, digest, replanRequired, s.Now(), taskID, round)
	if err != nil {
		return finish(err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return finish(ErrWorkerConflict)
	}
	return finish(nil)
}

// InsertWorkerContextAttachmentTx 写入一项冻结的附件授权。同一个任务轮次同一编号已有记录时返回
// ErrContextConflict（重复授权由库挡住）。
func (s *Store) InsertWorkerContextAttachmentTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, b model.ContextAttachmentBinding, revokedAt int64) error {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	now := s.Now()
	_, err = own.ExecContext(ctx, `INSERT INTO worker_context_attachments (`+workerContextAttachmentColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		taskID, round, b.ID, b.Name, b.Size, b.Version, b.CacheRoot, b.RelPath, b.FileIdentity, revokedAt, now, now)
	if err != nil {
		if mapErr(err) == ErrConflict {
			return finish(ErrContextConflict)
		}
		return finish(err)
	}
	return finish(nil)
}

// ClaimAttachmentForTaskTx 把一项未分配的附件（或 allowedDraftID 指定的本草稿附件）绑到任务上。
// 归属条件不成立（已被别的任务或草稿占用、跨项目）时影响行数不为 1，返回 ErrContextConflict——
// 受理事务据此整批回滚。
func (s *Store) ClaimAttachmentForTaskTx(ctx context.Context, tx *sql.Tx, attachmentID, taskID, projectID int64, allowedDraftID *int64) error {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	var res sql.Result
	if allowedDraftID == nil {
		res, err = own.ExecContext(ctx,
			`UPDATE task_attachments SET task_id = ? WHERE id = ? AND project_id = ? AND task_id IS NULL AND draft_id IS NULL`,
			taskID, attachmentID, projectID)
	} else {
		res, err = own.ExecContext(ctx,
			`UPDATE task_attachments SET task_id = ? WHERE id = ? AND project_id = ? AND task_id IS NULL AND (draft_id IS NULL OR draft_id = ?)`,
			taskID, attachmentID, projectID, *allowedDraftID)
	}
	if err != nil {
		return finish(err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return finish(ErrContextConflict)
	}
	return finish(nil)
}

// GetWorkerContextAttachmentsTx 列出这一轮冻结的附件授权（按编号升序）。includeRevoked 为假时只要未撤销的。
func (s *Store) GetWorkerContextAttachmentsTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, includeRevoked bool) ([]ContextAttachmentRow, error) {
	q := `SELECT ` + workerContextAttachmentColumns + ` FROM worker_context_attachments WHERE task_id = ? AND execution_round = ?`
	if !includeRevoked {
		q += ` AND revoked_at = 0`
	}
	q += ` ORDER BY attachment_id`
	rows, err := s.queryer(tx).QueryContext(ctx, q, taskID, round)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ContextAttachmentRow
	for rows.Next() {
		var r ContextAttachmentRow
		if err := rows.Scan(&r.TaskID, &r.ExecutionRound, &r.AttachmentID, &r.Name, &r.Size, &r.Version,
			&r.CacheRoot, &r.RelPath, &r.FileIdentity, &r.RevokedAt, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetWorkerContextAttachmentTx 取一项冻结的附件授权（不存在返回 nil, nil）。
func (s *Store) GetWorkerContextAttachmentTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, attachmentID int64) (*ContextAttachmentRow, error) {
	var r ContextAttachmentRow
	err := s.queryer(tx).QueryRowContext(ctx,
		`SELECT `+workerContextAttachmentColumns+` FROM worker_context_attachments
		  WHERE task_id = ? AND execution_round = ? AND attachment_id = ?`, taskID, round, attachmentID).
		Scan(&r.TaskID, &r.ExecutionRound, &r.AttachmentID, &r.Name, &r.Size, &r.Version,
			&r.CacheRoot, &r.RelPath, &r.FileIdentity, &r.RevokedAt, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// RevokeWorkerContextAttachmentsTx 逐项撤销不在 keep 里的附件授权（写 revoked_at，不删除历史）。
// 返回本次新撤销的项数；已撤销的保持原时刻。
func (s *Store) RevokeWorkerContextAttachmentsTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, keep []int64, at int64) (int, error) {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return 0, err
	}
	rows, err := s.GetWorkerContextAttachmentsTx(ctx, tx, taskID, round, false)
	if err != nil {
		return 0, finish(err)
	}
	keepSet := map[int64]bool{}
	for _, id := range keep {
		keepSet[id] = true
	}
	n := 0
	for _, r := range rows {
		if keepSet[r.AttachmentID] {
			continue
		}
		res, err := own.ExecContext(ctx,
			`UPDATE worker_context_attachments SET revoked_at = ?, updated_at = ? WHERE task_id = ? AND execution_round = ? AND attachment_id = ? AND revoked_at = 0`,
			at, s.Now(), taskID, round, r.AttachmentID)
		if err != nil {
			return 0, finish(err)
		}
		if k, _ := res.RowsAffected(); k > 0 {
			n++
		}
	}
	return n, finish(nil)
}

// RestrictWorkerPolicyAndContextTx 把一个任务轮次的策略与资料授权一起收紧（t511 第 4.3 节）：
// 策略、摘要、资料授权、资料摘要、策略版本加 1 在同一个条件更新里；资料授权没变时 contextJSON/contextDigest
// 传当前值。expectVersion 不符时返回 ErrWorkerConflict。
func (s *Store) RestrictWorkerPolicyAndContextTx(ctx context.Context, tx *sql.Tx, taskID int64, round, expectVersion int,
	policyJSON, policyDigest, contextJSON, contextDigest string, replanRequired bool) error {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	res, err := own.ExecContext(ctx,
		`UPDATE worker_bindings SET policy = ?, policy_digest = ?, context_policy = ?, context_digest = ?,
		        context_replan_required = CASE WHEN context_replan_required = 1 OR ? = 1 THEN 1 ELSE 0 END,
		        policy_version = policy_version + 1, updated_at = ?
		  WHERE task_id = ? AND execution_round = ? AND policy_version = ?`,
		policyJSON, policyDigest, contextJSON, contextDigest, replanRequired, s.Now(), taskID, round, expectVersion)
	if err != nil {
		return finish(err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return finish(ErrWorkerConflict)
	}
	return finish(nil)
}

// ClearWorkerContextReplanTx 在重新规划到干净会话后清掉资料收紧留下的「只能重新规划」标记。
func (s *Store) ClearWorkerContextReplanTx(ctx context.Context, tx *sql.Tx, taskID int64, round int) error {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	_, err = own.ExecContext(ctx,
		`UPDATE worker_bindings SET context_replan_required = 0, updated_at = ? WHERE task_id = ? AND execution_round = ?`,
		s.Now(), taskID, round)
	return finish(err)
}

// ProtectedContextAttachment 是一项仍受保护的资料附件（用于缓存清理与显式删除的保护检查）。
type ProtectedContextAttachment struct {
	AttachmentID int64
	CacheRoot    string
	RelPath      string
}

// ListProtectedContextAttachments 列出当前仍受保护、不能清理或删除的附件附件文件：
//   - 当前轮次（worker_tasks.execution_round）未撤销的授权，且任务未终结，或验收存在且未通过；
//   - 或任务这一轮还有在途运行（settle_state = 'pending'）：撤权后仍要等旧进程与读取结束。
//
// 历史轮次只读的来源回执不永久占用文件（data-model 5.2）。
func (s *Store) ListProtectedContextAttachments(ctx context.Context) ([]ProtectedContextAttachment, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT DISTINCT wca.attachment_id, wca.cache_root, wca.rel_path
  FROM worker_context_attachments wca
  JOIN worker_tasks wt ON wt.task_id = wca.task_id AND wt.execution_round = wca.execution_round
  JOIN tasks t ON t.id = wca.task_id
 WHERE wca.revoked_at = 0
   AND (t.state NOT IN ('done', 'failed', 'cancelled')
        OR EXISTS (SELECT 1 FROM task_acceptance a WHERE a.task_id = t.id AND a.status <> 'passed')
        OR EXISTS (SELECT 1 FROM worker_runs r WHERE r.task_id = wca.task_id AND r.execution_round = wca.execution_round AND r.settle_state = 'pending'))
UNION
SELECT DISTINCT wca.attachment_id, wca.cache_root, wca.rel_path
  FROM worker_context_attachments wca
  JOIN worker_runs r ON r.task_id = wca.task_id AND r.execution_round = wca.execution_round AND r.settle_state = 'pending'
 ORDER BY 1, 2, 3`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProtectedContextAttachment
	for rows.Next() {
		var p ProtectedContextAttachment
		if err := rows.Scan(&p.AttachmentID, &p.CacheRoot, &p.RelPath); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// AttachmentProtected 报告一项附件此刻是否仍受保护（清理与删除共用同一判定）。
func (s *Store) AttachmentProtected(ctx context.Context, attachmentID int64) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM (
  SELECT 1 FROM worker_context_attachments wca
    JOIN worker_tasks wt ON wt.task_id = wca.task_id AND wt.execution_round = wca.execution_round
    JOIN tasks t ON t.id = wca.task_id
   WHERE wca.attachment_id = ? AND wca.revoked_at = 0
     AND (t.state NOT IN ('done', 'failed', 'cancelled')
          OR EXISTS (SELECT 1 FROM task_acceptance a WHERE a.task_id = t.id AND a.status <> 'passed')
          OR EXISTS (SELECT 1 FROM worker_runs r WHERE r.task_id = wca.task_id AND r.execution_round = wca.execution_round AND r.settle_state = 'pending'))
  UNION ALL
  SELECT 1 FROM worker_context_attachments wca
    JOIN worker_runs r ON r.task_id = wca.task_id AND r.execution_round = wca.execution_round AND r.settle_state = 'pending'
   WHERE wca.attachment_id = ?
)`, attachmentID, attachmentID).Scan(&n)
	return n > 0, err
}

// DeleteAttachmentIfUnused 在一个事务里核对保护引用并删除附件记录；受保护时返回 ErrAttachmentInUse，
// 不删除任何东西（文件本体由调用方随后删除）。
func (s *Store) DeleteAttachmentIfUnused(ctx context.Context, id int64) error {
	return s.InTx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `
SELECT COUNT(*) FROM (
  SELECT 1 FROM worker_context_attachments wca
    JOIN worker_tasks wt ON wt.task_id = wca.task_id AND wt.execution_round = wca.execution_round
    JOIN tasks t ON t.id = wca.task_id
   WHERE wca.attachment_id = ? AND wca.revoked_at = 0
     AND (t.state NOT IN ('done', 'failed', 'cancelled')
          OR EXISTS (SELECT 1 FROM task_acceptance a WHERE a.task_id = t.id AND a.status <> 'passed')
          OR EXISTS (SELECT 1 FROM worker_runs r WHERE r.task_id = wca.task_id AND r.execution_round = wca.execution_round AND r.settle_state = 'pending'))
  UNION ALL
  SELECT 1 FROM worker_context_attachments wca
    JOIN worker_runs r ON r.task_id = wca.task_id AND r.execution_round = wca.execution_round AND r.settle_state = 'pending'
   WHERE wca.attachment_id = ?
)`, id, id).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return ErrAttachmentInUse
		}
		res, err := tx.ExecContext(ctx, "DELETE FROM task_attachments WHERE id = ?", id)
		if err != nil {
			return mapErr(err)
		}
		if k, _ := res.RowsAffected(); k == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// GetWorkerContextAttachmentForReworkTx 取上一轮的资料授权行与策略文本，供确认返工时继承尚有效的部分。
func (s *Store) GetWorkerContextAttachmentForReworkTx(ctx context.Context, tx *sql.Tx, taskID int64, round int) (string, string, []ContextAttachmentRow, error) {
	b, err := s.GetWorkerBindingTx(ctx, tx, taskID, round)
	if err != nil || b == nil {
		return "", "", nil, err
	}
	rows, err := s.GetWorkerContextAttachmentsTx(ctx, tx, taskID, round, false)
	if err != nil {
		return "", "", nil, err
	}
	return b.ContextPolicy, b.ContextDigest, rows, nil
}
