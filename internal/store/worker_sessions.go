package store

// 私有会话的留存与清除（specs/006-openworker-execution/data-model.md 第 3.2 节、迁移 018；T510）。
// 会话以 TGW 分配的 (agent_id, scope_id) 归并该 agent 下同一 scope 的全部轮次与共享规范任务。

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"tgw/internal/model"
)

const workerSessionColumns = `agent_id, scope_id, state, released_at, fail_reason, clear_requested_at, cleared_at, request_id, updated_at`

func scanWorkerSession(r rowScanner, w *model.WorkerSession) error {
	return r.Scan(&w.AgentID, &w.ScopeID, &w.State, &w.ReleasedAt, &w.FailReason, &w.ClearRequestedAt, &w.ClearedAt, &w.RequestID, &w.UpdatedAt)
}

// GetWorkerSessionTx 取一个 scope 的留存状态（没有返回 nil, nil）。
func (s *Store) GetWorkerSessionTx(ctx context.Context, tx *sql.Tx, agentID int64, scopeID string) (*model.WorkerSession, error) {
	w := &model.WorkerSession{}
	err := scanWorkerSession(s.queryer(tx).QueryRowContext(ctx,
		`SELECT `+workerSessionColumns+` FROM worker_sessions WHERE agent_id = ? AND scope_id = ?`, agentID, scopeID), w)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return w, err
}

// SaveWorkerSessionTx 写入或更新一个 scope 的留存状态。
func (s *Store) SaveWorkerSessionTx(ctx context.Context, tx *sql.Tx, w *model.WorkerSession) error {
	now := s.Now()
	w.UpdatedAt = now
	_, err := s.queryer(tx).ExecContext(ctx,
		`INSERT INTO worker_sessions (`+workerSessionColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (agent_id, scope_id) DO UPDATE SET state = excluded.state, released_at = excluded.released_at,
		   fail_reason = excluded.fail_reason, clear_requested_at = excluded.clear_requested_at,
		   cleared_at = excluded.cleared_at, request_id = excluded.request_id, updated_at = excluded.updated_at`,
		w.AgentID, w.ScopeID, w.State, w.ReleasedAt, w.FailReason, w.ClearRequestedAt, w.ClearedAt, w.RequestID, now)
	return err
}

// ListWorkerSessionsTx 列出指定状态的会话（自动清理按 retained / clearing 扫）。
func (s *Store) ListWorkerSessionsTx(ctx context.Context, tx *sql.Tx, states ...string) ([]*model.WorkerSession, error) {
	if len(states) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(states))
	for _, st := range states {
		args = append(args, st)
	}
	rows, err := s.queryer(tx).QueryContext(ctx,
		`SELECT `+workerSessionColumns+` FROM worker_sessions WHERE state IN (`+placeholders(len(states))+`) ORDER BY agent_id, scope_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.WorkerSession
	for rows.Next() {
		w := &model.WorkerSession{}
		if err := scanWorkerSession(rows, w); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// WorkerSessionTaskIDsTx 返回共享这个 scope 的任务编号（按任务去重，含各轮次与共享规范任务）。
func (s *Store) WorkerSessionTaskIDsTx(ctx context.Context, tx *sql.Tx, agentID int64, scopeID string) ([]int64, error) {
	rows, err := s.queryer(tx).QueryContext(ctx,
		`SELECT DISTINCT t.id FROM worker_bindings wb JOIN tasks t ON t.id = wb.task_id
		  WHERE wb.scope_id = ? AND COALESCE(wb.agent_id, t.agent_id) = ? AND wb.has_session = 1 AND wb.session_id <> ''
		  ORDER BY t.id`, scopeID, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// WorkerSessionScope 是一个已建立会话的 (agent, scope) 作用域。
type WorkerSessionScope struct {
	AgentID int64
	ScopeID string
}

// WorkerSessionScopes 列出全部已建立会话的 (agent, scope)（留存维护用）。
func (s *Store) WorkerSessionScopes(ctx context.Context) ([]WorkerSessionScope, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT COALESCE(wb.agent_id, t.agent_id), wb.scope_id
		   FROM worker_bindings wb JOIN tasks t ON t.id = wb.task_id
		  WHERE wb.has_session = 1 AND wb.session_id <> '' AND wb.scope_id <> ''
		    AND COALESCE(wb.agent_id, t.agent_id) IS NOT NULL ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkerSessionScope
	for rows.Next() {
		var sc WorkerSessionScope
		if err := rows.Scan(&sc.AgentID, &sc.ScopeID); err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

// WorkerSessionsByState 按状态列出留存行（不留事务版本）。
func (s *Store) WorkerSessionsByState(ctx context.Context, states ...string) ([]*model.WorkerSession, error) {
	return s.ListWorkerSessionsTx(ctx, nil, states...)
}

// WorkerSessionTaskIDs 是 WorkerSessionTaskIDsTx 的非事务版本。
func (s *Store) WorkerSessionTaskIDs(ctx context.Context, agentID int64, scopeID string) ([]int64, error) {
	return s.WorkerSessionTaskIDsTx(ctx, nil, agentID, scopeID)
}

// workerSessionUsableTx 报告一个 scope 当前能否被新引用续接（clearing / cleared / failed 都不行）。
func (s *Store) workerSessionUsableTx(ctx context.Context, tx *sql.Tx, agentID int64, scopeID string) (bool, error) {
	sess, err := s.GetWorkerSessionTx(ctx, tx, agentID, scopeID)
	if err != nil || sess == nil {
		return err == nil, err
	}
	return sess.State == model.WorkerSessionActive || sess.State == model.WorkerSessionRetained, nil
}

// WorkerSessionRef 是共享一个 scope 的一项任务引用与保护相关的现状。
type WorkerSessionRef struct {
	TaskID          int64
	State           model.TaskState
	Kind            model.TaskKind
	ProjectID       *int64
	SpecSessionID   *int64
	AgentID         *int64
	AcceptanceState string
	OpenRun         bool
}

// WorkerSessionRefsTx 返回共享这个 scope 的全部已建立会话的引用（每个任务一行）。
func (s *Store) WorkerSessionRefsTx(ctx context.Context, tx *sql.Tx, agentID int64, scopeID string) ([]WorkerSessionRef, error) {
	rows, err := s.queryer(tx).QueryContext(ctx,
		`SELECT t.id, t.state, t.task_kind, t.project_id, t.spec_session_id, COALESCE(t.agent_id, 0),
		        COALESCE((SELECT status FROM task_acceptance a WHERE a.task_id = t.id), ''),
		        EXISTS(SELECT 1 FROM worker_runs wr WHERE wr.task_id = t.id AND wr.settle_state = 'pending')
		   FROM worker_bindings wb JOIN tasks t ON t.id = wb.task_id
		  WHERE wb.scope_id = ? AND COALESCE(wb.agent_id, t.agent_id) = ? AND wb.has_session = 1 AND wb.session_id <> ''
		  GROUP BY t.id ORDER BY t.id`, scopeID, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkerSessionRef
	for rows.Next() {
		var r WorkerSessionRef
		var open int
		if err := rows.Scan(&r.TaskID, &r.State, &r.Kind, &r.ProjectID, &r.SpecSessionID, &r.AgentID, &r.AcceptanceState, &open); err != nil {
			return nil, err
		}
		r.OpenRun = open == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

// WorkerSessionProtected 报告一个 scope 此刻是否受保护，以及脱敏的原因（T510 契约第 5 节）。
// 没有已建立会话的引用时返回 false（不补造引用）。
func (s *Store) WorkerSessionProtected(ctx context.Context, tx *sql.Tx, agentID int64, scopeID string) (bool, string, error) {
	refs, err := s.WorkerSessionRefsTx(ctx, tx, agentID, scopeID)
	if err != nil {
		return false, "", err
	}
	return s.sessionProtectedFromRefs(ctx, tx, refs, agentID, scopeID)
}

// specSessionProtected 核对共享规范会话：同一项目、规范与 agent 仍在且规范仍可修订时保留。
func (s *Store) specSessionProtected(ctx context.Context, tx *sql.Tx, r WorkerSessionRef, agentID int64, scopeID string) (bool, string, error) {
	parts := strings.Split(scopeID, "-")
	if len(parts) != 4 || parts[0] != "spec" {
		// 无法核实归属时不猜路径删除。
		return true, "无法核实规范共享会话的归属", nil
	}
	pid, err1 := strconv.ParseInt(parts[1], 10, 64)
	sid, err2 := strconv.ParseInt(parts[2], 10, 64)
	aid, err3 := strconv.ParseInt(parts[3], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || aid != agentID {
		return true, "无法核实规范共享会话的归属", nil
	}
	// 规范或项目被删除时外键会把任务上的引用置空；这时按 scope 里的编号核对是否还在。
	if r.ProjectID != nil && *r.ProjectID != pid || r.SpecSessionID != nil && *r.SpecSessionID != sid {
		return true, "无法核实规范共享会话的归属", nil
	}
	var status, specDir string
	err := s.queryer(tx).QueryRowContext(ctx,
		`SELECT ps.status, ps.spec_dir FROM project_specs ps JOIN projects p ON p.id = ps.project_id
		  WHERE ps.id = ? AND ps.project_id = ?`, sid, pid).Scan(&status, &specDir)
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	if strings.TrimSpace(specDir) == "" {
		return false, "", nil
	}
	var enabled int
	err = s.queryer(tx).QueryRowContext(ctx, `SELECT enabled FROM agent_profiles WHERE id = ?`, aid).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	if enabled != 1 {
		return false, "", nil
	}
	return true, fmt.Sprintf("规范 #%d 仍可由该会话修订", sid), nil
}

// SyncWorkerSessionTx 按此刻的引用保护状态同步留存行（T510 数据模型 3.2）：
//   - 没有已建立会话的引用：不建行；
//   - 受保护：行保持/回到 active，released_at 归零（不碰 clearing/failed/cleared 的清除状态）；
//   - 保护已解除且还没有释放时刻：记 retained 与 released_at = now。
//
// 返回值：是否受保护、脱敏原因、留存行（没有引用时 nil）。
func (s *Store) SyncWorkerSessionTx(ctx context.Context, tx *sql.Tx, agentID int64, scopeID string, now int64) (bool, string, *model.WorkerSession, error) {
	refs, err := s.WorkerSessionRefsTx(ctx, tx, agentID, scopeID)
	if err != nil {
		return false, "", nil, err
	}
	sess, err := s.GetWorkerSessionTx(ctx, tx, agentID, scopeID)
	if err != nil {
		return false, "", nil, err
	}
	prot, reason, err := s.sessionProtectedFromRefs(ctx, tx, refs, agentID, scopeID)
	if err != nil {
		return false, "", nil, err
	}
	if len(refs) == 0 {
		return false, "", sess, nil
	}
	if prot {
		if sess == nil {
			sess = &model.WorkerSession{AgentID: agentID, ScopeID: scopeID, State: model.WorkerSessionActive}
			if err := s.SaveWorkerSessionTx(ctx, tx, sess); err != nil {
				return false, "", nil, err
			}
		} else if sess.State == model.WorkerSessionRetained || (sess.State == model.WorkerSessionActive && sess.ReleasedAt != 0) {
			sess.State, sess.ReleasedAt = model.WorkerSessionActive, 0
			if err := s.SaveWorkerSessionTx(ctx, tx, sess); err != nil {
				return false, "", nil, err
			}
		}
		return true, reason, sess, nil
	}
	switch {
	case sess == nil:
		sess = &model.WorkerSession{AgentID: agentID, ScopeID: scopeID, State: model.WorkerSessionRetained, ReleasedAt: now}
		if err := s.SaveWorkerSessionTx(ctx, tx, sess); err != nil {
			return false, "", nil, err
		}
	case sess.State == model.WorkerSessionActive || (sess.State == model.WorkerSessionRetained && sess.ReleasedAt == 0):
		sess.State, sess.ReleasedAt = model.WorkerSessionRetained, now
		if err := s.SaveWorkerSessionTx(ctx, tx, sess); err != nil {
			return false, "", nil, err
		}
	}
	return false, "", sess, nil
}

func (s *Store) sessionProtectedFromRefs(ctx context.Context, tx *sql.Tx, refs []WorkerSessionRef, agentID int64, scopeID string) (bool, string, error) {
	for _, r := range refs {
		if !r.State.Terminal() {
			return true, fmt.Sprintf("任务 #%d 尚未结束（%s）", r.TaskID, r.State), nil
		}
		if r.OpenRun {
			return true, fmt.Sprintf("任务 #%d 仍有在途进程", r.TaskID), nil
		}
		if r.AcceptanceState != "" && r.AcceptanceState != "passed" {
			return true, fmt.Sprintf("任务 #%d 的验收未结（%s）", r.TaskID, r.AcceptanceState), nil
		}
		if r.Kind == model.TaskKindSpecGen || r.Kind == model.TaskKindSpecRevise {
			prot, reason, err := s.specSessionProtected(ctx, tx, r, agentID, scopeID)
			if err != nil {
				return false, "", err
			}
			if prot {
				return true, reason, nil
			}
		}
	}
	return false, "", nil
}

// WorkerActionState 返回任务当前是否在等待人工处理（待我处理）与等待细因（T510 契约第 3 节）：
// 任务已暂停、worker_tasks.pending = 1、当前绑定有等待原因时返回该原因，否则为空串。
func (s *Store) WorkerActionState(ctx context.Context, taskID int64) (string, error) {
	var reason string
	err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(wb.wait_reason, '') FROM worker_tasks wt
		   JOIN tasks t ON t.id = wt.task_id
		   JOIN worker_bindings wb ON wb.task_id = wt.task_id AND wb.execution_round = wt.execution_round
		  WHERE wt.task_id = ? AND wt.pending = 1 AND t.state = 'paused' AND COALESCE(wb.wait_reason, '') <> ''`, taskID).Scan(&reason)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return reason, err
}

// WorkerActionStates 批量返回多个任务里在等待人工处理的任务与等待细因（列表拼装用，避免逐行查询）。
func (s *Store) WorkerActionStates(ctx context.Context, taskIDs []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(taskIDs) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(taskIDs))
	for _, id := range taskIDs {
		args = append(args, id)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT wt.task_id, COALESCE(wb.wait_reason, '') FROM worker_tasks wt
		   JOIN tasks t ON t.id = wt.task_id
		   JOIN worker_bindings wb ON wb.task_id = wt.task_id AND wb.execution_round = wt.execution_round
		  WHERE wt.task_id IN (`+placeholders(len(taskIDs))+`) AND wt.pending = 1 AND t.state = 'paused' AND COALESCE(wb.wait_reason, '') <> ''`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var reason string
		if err := rows.Scan(&id, &reason); err != nil {
			return nil, err
		}
		out[id] = reason
	}
	return out, rows.Err()
}
