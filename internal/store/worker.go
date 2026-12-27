package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"tgw/internal/model"
)

// OpenWorker 受管执行的持久操作（specs/006-openworker-execution/data-model.md 第 1 节、第 3 节）。
// 全部是 *Tx 方法：tx 为 nil 时自己开事务并提交，否则沿用调用方的事务（不提交）。
// 只有调度器通过 store 事务调用它们。

// queryer 返回 tx（非 nil）或连接池本身，供只读查询共用。
func (s *Store) queryer(tx *sql.Tx) interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
} {
	if tx != nil {
		return tx
	}
	return s.db
}

// ErrWorkerConflict 表示 worker 表的条件更新没有命中（例如代次已被别人推进、或任务已不在这个状态）。
var ErrWorkerConflict = errors.New("worker 状态已被并发修改")

// workerEventKindOK 是允许写进 worker_events 的种类（防止拼写错误悄悄写进库里）。
var workerEventKindOK = map[string]bool{
	model.WorkerEventRunStart: true, model.WorkerEventRunEnd: true, model.WorkerEventProgress: true,
	model.WorkerEventInteraction: true, model.WorkerEventDecision: true, model.WorkerEventSubmission: true,
	model.WorkerEventSession: true, model.WorkerEventStop: true,
	model.WorkerEventReserve: true, model.WorkerEventBudget: true,
	model.WorkerEventTool: true, model.WorkerEventBaseline: true,
}

// ensureWorkerTaskTx 取任务的 worker_tasks 行，没有就建一行（execution_round=1, next_generation=1）。
func ensureWorkerTaskTx(ctx context.Context, tx *sql.Tx, taskID, now int64) (*model.WorkerTask, error) {
	wt := &model.WorkerTask{}
	err := tx.QueryRowContext(ctx,
		`SELECT task_id, execution_round, next_generation, last_seq, min_after, pending, version, created_at, updated_at
		   FROM worker_tasks WHERE task_id = ?`, taskID).
		Scan(&wt.TaskID, &wt.ExecutionRound, &wt.NextGeneration, &wt.LastSeq, &wt.MinAfter, &wt.Pending, &wt.Version, &wt.CreatedAt, &wt.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.ExecContext(ctx,
			`INSERT INTO worker_tasks (task_id, execution_round, next_generation, last_seq, min_after, pending, version, created_at, updated_at)
			 VALUES (?, 1, 1, 0, 0, 0, 1, ?, ?)`, taskID, now, now)
		if err != nil {
			return nil, err
		}
		wt = &model.WorkerTask{TaskID: taskID, ExecutionRound: 1, NextGeneration: 1, Version: 1, CreatedAt: now, UpdatedAt: now}
		return wt, nil
	}
	if err != nil {
		return nil, err
	}
	return wt, nil
}

// GetWorkerTaskTx 取任务的运行态（没有返回 nil, nil；不建行——读接口用）。
func (s *Store) GetWorkerTaskTx(ctx context.Context, tx *sql.Tx, taskID int64) (*model.WorkerTask, error) {
	wt := &model.WorkerTask{}
	err := s.queryer(tx).QueryRowContext(ctx,
		`SELECT task_id, execution_round, next_generation, last_seq, min_after, pending, version, created_at, updated_at
		   FROM worker_tasks WHERE task_id = ?`, taskID).
		Scan(&wt.TaskID, &wt.ExecutionRound, &wt.NextGeneration, &wt.LastSeq, &wt.MinAfter, &wt.Pending, &wt.Version, &wt.CreatedAt, &wt.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return wt, err
}

// WorkerTaskTx 取任务的运行态（没有则建）。tx 不可为 nil（它要在调用方的事务里建行）。
func (s *Store) WorkerTaskTx(ctx context.Context, tx *sql.Tx, taskID int64) (*model.WorkerTask, error) {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return nil, err
	}
	wt, err := ensureWorkerTaskTx(ctx, own, taskID, s.Now())
	return wt, finish(err)
}

// EnsureWorkerBindingTx 取 (task, execution_round) 的绑定，没有就建一行默认值。
func ensureWorkerBindingTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, now int64) (*model.WorkerBinding, error) {
	b := &model.WorkerBinding{}
	err := scanWorkerBinding(tx.QueryRowContext(ctx,
		`SELECT `+workerBindingColumns+` FROM worker_bindings WHERE task_id = ? AND execution_round = ?`, taskID, round), b)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.ExecContext(ctx,
			`INSERT INTO worker_bindings (task_id, execution_round, created_at, updated_at) VALUES (?, ?, ?, ?)`, taskID, round, now, now)
		if err != nil {
			return nil, err
		}
		return &model.WorkerBinding{TaskID: taskID, ExecutionRound: round, Attempt: 1, PolicyVersion: 1, CreatedAt: now, UpdatedAt: now}, nil
	}
	if err != nil {
		return nil, err
	}
	return b, nil
}

// workerBindingColumns 与 scanWorkerBinding 的顺序必须一致。预算、已用量、版本、活动毫秒、尝试编号
// 由迁移 012 加入（T505b）；旧的绑定行在这些列上是表定义的默认值。
// 策略、摘要、版本、工作根、身份、基线与冻结时刻由迁移 014 加入（T506）；旧的绑定行在它们上是默认值。
// 调试清单由迁移 015 加入（T506a）；旧的绑定行是空串（没有调试授权）。
const workerBindingColumns = `task_id, execution_round, agent_id, project_id, scope_id, state_dir, session_id, submission_id, cursor,
	waiting_generation, COALESCE(wait_reason, ''), has_session, base_url,
	budget_model, budget_tool, budget_debug, used_model, used_tool, used_debug, budget_version, active_ms, attempt,
	input_tokens, output_tokens, usage_unverified,
	policy, policy_digest, policy_version, work_root, root_identity, baseline, baseline_at, debug_checks, replan_goal,
	context_policy, context_digest, context_replan_required,
	active_lower_bound_ms, created_at, updated_at`

func scanWorkerBinding(r rowScanner, b *model.WorkerBinding) error {
	var waitGen, lower sql.NullInt64
	var hasSession, replanRequired int
	if err := r.Scan(&b.TaskID, &b.ExecutionRound, &b.AgentID, &b.ProjectID, &b.ScopeID, &b.StateDir,
		&b.SessionID, &b.SubmissionID, &b.Cursor, &waitGen, &b.WaitReason, &hasSession, &b.BaseURL,
		&b.BudgetModel, &b.BudgetTool, &b.BudgetDebug, &b.UsedModel, &b.UsedTool, &b.UsedDebug,
		&b.BudgetVersion, &b.ActiveMs, &b.Attempt,
		&b.InputTokens, &b.OutputTokens, &b.UsageUnverified,
		&b.Policy, &b.PolicyDigest, &b.PolicyVersion, &b.WorkRoot, &b.RootIdentity, &b.Baseline, &b.BaselineAt,
		&b.DebugChecks, &b.ReplanGoal, &b.ContextPolicy, &b.ContextDigest, &replanRequired,
		&lower, &b.CreatedAt, &b.UpdatedAt); err != nil {
		return err
	}
	b.ContextReplanRequired = replanRequired != 0
	if waitGen.Valid {
		g := int(waitGen.Int64)
		b.WaitingGeneration = &g
	}
	if lower.Valid {
		v := lower.Int64
		b.ActiveLowerBoundMs = &v
	}
	b.HasSession = hasSession == 1
	return nil
}

// GetWorkerBindingTx 取绑定（不存在返回 nil, nil）。
func (s *Store) GetWorkerBindingTx(ctx context.Context, tx *sql.Tx, taskID int64, round int) (*model.WorkerBinding, error) {
	q := s.queryer(tx)
	b := &model.WorkerBinding{}
	err := scanWorkerBinding(q.QueryRowContext(ctx,
		`SELECT `+workerBindingColumns+` FROM worker_bindings WHERE task_id = ? AND execution_round = ?`, taskID, round), b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return b, err
}

// StartWorkerRunTx 在 StartRunTx 的同一事务里登记新代次：
//   - worker_tasks 存在则 next_generation 加 1 并返回新代次（从 1 起）；
//   - 绑定行不存在则建（execution_round 取 worker_tasks 的当前值）；
//   - 写入 worker_runs 行（收尾状态 pending）。
//
// 调用方随后用 StartRunTx 拿 runId 并立即（同一事务）回填到 worker_runs（见 BindWorkerRunTx）。
// 这里返回新的代次与轮次，由调用方决定下一步。
func (s *Store) StartWorkerRunTx(ctx context.Context, tx *sql.Tx, taskID int64, mode string) (generation int, round int, err error) {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return 0, 0, err
	}
	now := s.Now()
	wt, err := ensureWorkerTaskTx(ctx, own, taskID, now)
	if err != nil {
		return 0, 0, finish(err)
	}
	generation = wt.NextGeneration
	round = wt.ExecutionRound
	if _, err := own.ExecContext(ctx, `UPDATE worker_tasks SET next_generation = next_generation + 1, updated_at = ? WHERE task_id = ?`, now, taskID); err != nil {
		return 0, 0, finish(err)
	}
	if _, err := ensureWorkerBindingTx(ctx, own, taskID, round, now); err != nil {
		return 0, 0, finish(err)
	}
	return generation, round, finish(nil)
}

// CreateWorkerRunTx 写入一代进程的记录（run_id 由 StartRunTx 生成）。
func (s *Store) CreateWorkerRunTx(ctx context.Context, tx *sql.Tx, r *model.WorkerRun) error {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	now := s.Now()
	if r.StartedAt == 0 {
		r.StartedAt = now
	}
	if r.SettleState == "" {
		r.SettleState = model.WorkerSettlePending
	}
	if r.Attempt < 1 {
		r.Attempt = 1
	}
	_, err = own.ExecContext(ctx,
		`INSERT INTO worker_runs (run_id, task_id, execution_round, generation, attempt, mode, started_at, pid,
		        settle_state, stop_intent, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.RunID, r.TaskID, r.ExecutionRound, r.Generation, r.Attempt, r.Mode, r.StartedAt, r.PID, r.SettleState, r.StopIntent, now, now)
	if err != nil {
		return finish(err)
	}
	r.CreatedAt, r.UpdatedAt = now, now
	return finish(nil)
}

const workerRunColumns = `run_id, task_id, execution_round, generation, attempt, mode, started_at, reaped_at, pid,
	protocol_version, engine_version, engine_digest, last_peer_seq, last_own_seq,
	COALESCE(end_status, ''), end_summary, end_received, exit_code, settle_state, stop_intent, settle_detail, stderr_tail, active_ms,
	reserved_count, call_count, usage_reconcile,
	created_at, updated_at`

func scanWorkerRun(r rowScanner, wr *model.WorkerRun) error {
	var reaped sql.NullInt64
	var endReceived int
	if err := r.Scan(&wr.RunID, &wr.TaskID, &wr.ExecutionRound, &wr.Generation, &wr.Attempt, &wr.Mode,
		&wr.StartedAt, &reaped, &wr.PID, &wr.ProtocolVersion, &wr.EngineVersion, &wr.EngineDigest,
		&wr.LastPeerSeq, &wr.LastOwnSeq, &wr.EndStatus, &wr.EndSummary, &endReceived, &wr.ExitCode,
		&wr.SettleState, &wr.StopIntent, &wr.SettleDetail, &wr.StderrTail, &wr.ActiveMs,
		&wr.ReservedCount, &wr.CallCount, &wr.UsageReconcile, &wr.CreatedAt, &wr.UpdatedAt); err != nil {
		return err
	}
	if reaped.Valid {
		v := reaped.Int64
		wr.ReapedAt = &v
	}
	wr.EndReceived = endReceived == 1
	return nil
}

// GetWorkerRunTx 取一代进程的记录（不存在返回 nil, nil）。
func (s *Store) GetWorkerRunTx(ctx context.Context, tx *sql.Tx, runID string) (*model.WorkerRun, error) {
	q := s.queryer(tx)
	wr := &model.WorkerRun{}
	err := scanWorkerRun(q.QueryRowContext(ctx, `SELECT `+workerRunColumns+` FROM worker_runs WHERE run_id = ?`, runID), wr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return wr, err
}

// StartWorkerReworkTx 与验收历史、返工排队同事务。仅继承会话和权限，旧轮的尝试、用量、待办和提交号不带入新轮。
func (s *Store) StartWorkerReworkTx(ctx context.Context, tx *sql.Tx, taskID int64, previous int, baseline string) error {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	now := s.Now()
	r, err := own.ExecContext(ctx, `UPDATE worker_tasks SET execution_round=execution_round+1,version=version+1,updated_at=?
 WHERE task_id=? AND execution_round=? AND pending=0`, now, taskID, previous)
	if err != nil {
		return finish(err)
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return finish(ErrAcceptanceConflict)
	}
	r, err = own.ExecContext(ctx, `INSERT INTO worker_bindings
 (task_id,execution_round,agent_id,project_id,scope_id,state_dir,session_id,cursor,has_session,base_url,
 policy,policy_digest,policy_version,work_root,root_identity,debug_checks,baseline,baseline_at,context_policy,context_digest,created_at,updated_at)
 SELECT task_id,execution_round+1,agent_id,project_id,scope_id,state_dir,session_id,cursor,has_session,base_url,
 policy,policy_digest,policy_version,work_root,root_identity,debug_checks,?,?,context_policy,context_digest,?,?
 FROM worker_bindings WHERE task_id=? AND execution_round=? AND baseline_at<>0 AND root_identity<>''`, baseline, now, now, now, taskID, previous)
	if err != nil {
		return finish(err)
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return finish(ErrAcceptanceConflict)
	}
	// T511：返工新轮只继承尚有效的原授权与冻结版本（不继承项目新默认、不重新读文件）。
	// 未撤销的逐项授权必须与资料策略一致，否则拒绝返工（数据模型 5.1 第 5 条）。
	summary := fmt.Sprintf("确认返工：执行轮次 %d，沿用上次登记的交付基线", previous+1)
	nb, err := s.GetWorkerBindingTx(ctx, own, taskID, previous+1)
	if err != nil {
		return finish(err)
	}
	if nb == nil {
		return finish(ErrAcceptanceConflict)
	}
	if strings.TrimSpace(nb.ContextPolicy) != "" {
		policy, perr := model.ParseContextPolicy(nb.ContextPolicy)
		if perr != nil {
			return finish(ErrAcceptanceConflict)
		}
		rows, rerr := s.GetWorkerContextAttachmentsTx(ctx, own, taskID, previous, false)
		if rerr != nil {
			return finish(rerr)
		}
		if policy == nil || len(policy.Attachments) != len(rows) {
			return finish(ErrAcceptanceConflict)
		}
		byID := map[int64]ContextAttachmentRow{}
		for _, row := range rows {
			byID[row.AttachmentID] = row
		}
		for _, a := range policy.Attachments {
			row, ok := byID[a.ID]
			if !ok || row.Name != a.Name || row.Size != a.Size || row.Version != a.Version {
				return finish(ErrAcceptanceConflict)
			}
			binding := model.ContextAttachmentBinding{ID: row.AttachmentID, Name: row.Name, Size: row.Size, Version: row.Version,
				CacheRoot: row.CacheRoot, RelPath: row.RelPath, FileIdentity: row.FileIdentity}
			if err := s.InsertWorkerContextAttachmentTx(ctx, own, taskID, previous+1, binding, 0); err != nil {
				return finish(err)
			}
		}
		if len(rows) > 0 {
			summary += fmt.Sprintf("；沿用已授权的资料附件 %d 项（冻结版本不变）", len(rows))
		}
	}
	_, err = s.AppendWorkerEventTx(ctx, own, &model.WorkerEvent{TaskID: taskID, ExecutionRound: previous + 1, Kind: model.WorkerEventBaseline,
		Summary: summary})
	return finish(err)
}

// LatestWorkerRunTx 取任务当前轮次里最近的一代进程（没有返回 nil, nil）。
func (s *Store) LatestWorkerRunTx(ctx context.Context, tx *sql.Tx, taskID int64) (*model.WorkerRun, error) {
	q := s.queryer(tx)
	wr := &model.WorkerRun{}
	err := scanWorkerRun(q.QueryRowContext(ctx,
		`SELECT `+workerRunColumns+` FROM worker_runs WHERE task_id = ? AND execution_round =
 (SELECT execution_round FROM worker_tasks WHERE task_id=?) ORDER BY generation DESC LIMIT 1`, taskID, taskID), wr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return wr, err
}

// WorkerRunPatch 是一代进程记录上可以更新的字段（nil 表示不动）。
type WorkerRunPatch struct {
	ReapedAt        *int64
	PID             *int
	ProtocolVersion *int
	EngineVersion   *string
	EngineDigest    *string
	LastPeerSeq     *int
	LastOwnSeq      *int
	EndStatus       *string
	EndSummary      *string
	EndReceived     *bool
	ExitCode        *int
	SettleState     *string
	StopIntent      *string
	SettleDetail    *string
	StderrTail      *string
	ReservedCount   *int
	CallCount       *int
	UsageReconcile  *string
}

// UpdateWorkerRunTx 更新一代进程记录的若干字段（整行合并：读出来改再写回）。
// 条件：记录存在。返回更新后的记录。
func (s *Store) UpdateWorkerRunTx(ctx context.Context, tx *sql.Tx, runID string, p WorkerRunPatch) (*model.WorkerRun, error) {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return nil, err
	}
	wr, err := s.GetWorkerRunTx(ctx, own, runID)
	if err != nil {
		return nil, finish(err)
	}
	if wr == nil {
		return nil, finish(fmt.Errorf("%w：run %s 不存在", ErrWorkerConflict, runID))
	}
	if p.ReapedAt != nil {
		wr.ReapedAt = p.ReapedAt
	}
	if p.PID != nil {
		wr.PID = *p.PID
	}
	if p.ProtocolVersion != nil {
		wr.ProtocolVersion = *p.ProtocolVersion
	}
	if p.EngineVersion != nil {
		wr.EngineVersion = *p.EngineVersion
	}
	if p.EngineDigest != nil {
		wr.EngineDigest = *p.EngineDigest
	}
	if p.LastPeerSeq != nil && *p.LastPeerSeq > wr.LastPeerSeq {
		wr.LastPeerSeq = *p.LastPeerSeq
	}
	if p.LastOwnSeq != nil && *p.LastOwnSeq > wr.LastOwnSeq {
		wr.LastOwnSeq = *p.LastOwnSeq
	}
	if p.EndStatus != nil {
		wr.EndStatus = *p.EndStatus
	}
	if p.EndSummary != nil {
		wr.EndSummary = *p.EndSummary
	}
	if p.EndReceived != nil {
		wr.EndReceived = *p.EndReceived
	}
	if p.ExitCode != nil {
		wr.ExitCode = p.ExitCode
	}
	if p.SettleState != nil {
		wr.SettleState = *p.SettleState
	}
	if p.StopIntent != nil && *p.StopIntent != "" {
		wr.StopIntent = *p.StopIntent
	}
	if p.SettleDetail != nil {
		wr.SettleDetail = *p.SettleDetail
	}
	if p.StderrTail != nil {
		wr.StderrTail = *p.StderrTail
	}
	if p.ReservedCount != nil {
		wr.ReservedCount = *p.ReservedCount
	}
	if p.CallCount != nil {
		wr.CallCount = *p.CallCount
	}
	if p.UsageReconcile != nil {
		wr.UsageReconcile = *p.UsageReconcile
	}
	now := s.Now()
	wr.UpdatedAt = now
	_, err = own.ExecContext(ctx,
		`UPDATE worker_runs SET reaped_at = ?, pid = ?, protocol_version = ?, engine_version = ?, engine_digest = ?,
		        last_peer_seq = ?, last_own_seq = ?, end_status = ?, end_summary = ?, end_received = ?, exit_code = ?,
		        settle_state = ?, stop_intent = ?, settle_detail = ?, stderr_tail = ?, active_ms = ?, reserved_count = ?,
		        call_count = ?, usage_reconcile = ?, updated_at = ?
		  WHERE run_id = ?`,
		wr.ReapedAt, wr.PID, wr.ProtocolVersion, wr.EngineVersion, wr.EngineDigest, wr.LastPeerSeq, wr.LastOwnSeq,
		nullIfEmpty(wr.EndStatus), wr.EndSummary, boolInt(wr.EndReceived), wr.ExitCode, wr.SettleState, wr.StopIntent,
		wr.SettleDetail, wr.StderrTail, wr.ActiveMs, wr.ReservedCount, wr.CallCount, wr.UsageReconcile, now, runID)
	if err != nil {
		return nil, finish(err)
	}
	return wr, finish(nil)
}

// FinishWorkerRunTx 给一代进程记下收尾状态（conditions：settle_state 仍是 pending 才改）。
// 返回是否命中（false 表示它已被别的路径裁决过——以第一次为准）。
func (s *Store) FinishWorkerRunTx(ctx context.Context, tx *sql.Tx, runID, settleState, detail string) (bool, error) {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return false, err
	}
	res, err := own.ExecContext(ctx,
		`UPDATE worker_runs SET settle_state = ?, settle_detail = ?, updated_at = ? WHERE run_id = ? AND settle_state = 'pending'`,
		settleState, detail, s.Now(), runID)
	if err != nil {
		return false, finish(err)
	}
	n, _ := res.RowsAffected()
	return n == 1, finish(nil)
}

// UpdateWorkerBindingTx 更新绑定的若干字段。只更新非零值字段（指针为 nil 的不动）。
type WorkerBindingPatch struct {
	AgentID           *int64
	ProjectID         *int64
	ScopeID           *string
	StateDir          *string
	SessionID         *string
	SubmissionID      *string
	Cursor            *int64
	SetWaiting        bool // 为真时写 WaitingGeneration 与 WaitReason（nil/空串表示清除）
	WaitingGeneration *int
	WaitReason        string
	HasSession        *bool
	BaseURL           *string
	// Attempt 与 ActiveMs 只在启动事务里用（契约 9.6 的新尝试：尝试编号进位、活动毫秒归零）。
	Attempt  *int
	ActiveMs *int64
}

// UpdateWorkerBindingTx 按 patch 更新绑定行（不存在则先建）。
func (s *Store) UpdateWorkerBindingTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, p WorkerBindingPatch) (*model.WorkerBinding, error) {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return nil, err
	}
	now := s.Now()
	b, err := ensureWorkerBindingTx(ctx, own, taskID, round, now)
	if err != nil {
		return nil, finish(err)
	}
	if p.AgentID != nil {
		b.AgentID = p.AgentID
	}
	if p.ProjectID != nil {
		b.ProjectID = p.ProjectID
	}
	if p.ScopeID != nil {
		b.ScopeID = *p.ScopeID
	}
	if p.StateDir != nil {
		b.StateDir = *p.StateDir
	}
	if p.SessionID != nil {
		b.SessionID = *p.SessionID
	}
	if p.SubmissionID != nil {
		b.SubmissionID = *p.SubmissionID
	}
	if p.Cursor != nil {
		b.Cursor = *p.Cursor
	}
	if p.SetWaiting {
		b.WaitingGeneration = p.WaitingGeneration
		b.WaitReason = p.WaitReason
	}
	if p.HasSession != nil {
		b.HasSession = *p.HasSession
	}
	if p.BaseURL != nil {
		b.BaseURL = *p.BaseURL
	}
	if p.Attempt != nil {
		b.Attempt = *p.Attempt
	}
	if p.ActiveMs != nil {
		b.ActiveMs = *p.ActiveMs
	}
	var waitGen any
	if b.WaitingGeneration != nil {
		waitGen = *b.WaitingGeneration
	}
	// 整行合并写回：预算、已用量、版本、活动毫秒与尝试编号也带回去（它们由 worker_budget.go 里的
	// 专用函数在各自的事务里修改；这里读出来的是最新值）。不带的话这次更新会把它们冲成 0。
	_, err = own.ExecContext(ctx,
		`UPDATE worker_bindings SET agent_id = ?, project_id = ?, scope_id = ?, state_dir = ?, session_id = ?,
		        submission_id = ?, cursor = ?, waiting_generation = ?, wait_reason = ?, has_session = ?, base_url = ?,
		        budget_model = ?, budget_tool = ?, budget_debug = ?, used_model = ?, used_tool = ?, used_debug = ?,
		        budget_version = ?, active_ms = ?, attempt = ?, input_tokens = ?, output_tokens = ?, usage_unverified = ?,
		        updated_at = ?
		  WHERE task_id = ? AND execution_round = ?`,
		b.AgentID, b.ProjectID, b.ScopeID, b.StateDir, b.SessionID, b.SubmissionID, b.Cursor, waitGen,
		nullIfEmpty(b.WaitReason), boolInt(b.HasSession), b.BaseURL,
		b.BudgetModel, b.BudgetTool, b.BudgetDebug, b.UsedModel, b.UsedTool, b.UsedDebug,
		b.BudgetVersion, b.ActiveMs, b.Attempt, b.InputTokens, b.OutputTokens, b.UsageUnverified, now, taskID, round)
	if err != nil {
		return nil, finish(err)
	}
	b.UpdatedAt = now
	return b, finish(nil)
}

// UpsertWorkerSubmissionTx 写入或更新一个提交号的状态。
func (s *Store) UpsertWorkerSubmissionTx(ctx context.Context, tx *sql.Tx, sub *model.WorkerSubmission) error {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	now := s.Now()
	_, err = own.ExecContext(ctx,
		`INSERT INTO worker_submissions (scope_id, session_id, submission_id, task_id, execution_round, state, turn_id, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (scope_id, session_id, submission_id) DO UPDATE SET
		   state = excluded.state, turn_id = CASE WHEN excluded.turn_id <> '' THEN excluded.turn_id ELSE worker_submissions.turn_id END,
		   updated_at = excluded.updated_at`,
		sub.ScopeID, sub.SessionID, sub.SubmissionID, sub.TaskID, sub.ExecutionRound, sub.State, sub.TurnID, now, now)
	if err != nil {
		return finish(err)
	}
	return finish(nil)
}

// GetWorkerSubmission 按主键取一个提交号（不存在返回 nil, nil）。
func (s *Store) GetWorkerSubmission(ctx context.Context, tx *sql.Tx, scopeID, sessionID, submissionID string) (*model.WorkerSubmission, error) {
	q := s.queryer(tx)
	sub := &model.WorkerSubmission{}
	err := q.QueryRowContext(ctx,
		`SELECT scope_id, session_id, submission_id, task_id, execution_round, state, turn_id, created_at, updated_at
		   FROM worker_submissions WHERE scope_id = ? AND session_id = ? AND submission_id = ?`,
		scopeID, sessionID, submissionID).
		Scan(&sub.ScopeID, &sub.SessionID, &sub.SubmissionID, &sub.TaskID, &sub.ExecutionRound, &sub.State, &sub.TurnID, &sub.CreatedAt, &sub.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return sub, err
}

// AppendWorkerEventTx 追加一条任务级事件：last_seq 加 1 并在同一事务里写 worker_events 行。
// 返回新事件的序号。kind 必须是登记过的种类。
func (s *Store) AppendWorkerEventTx(ctx context.Context, tx *sql.Tx, ev *model.WorkerEvent) (int64, error) {
	if !workerEventKindOK[ev.Kind] {
		return 0, fmt.Errorf("未知的 worker 事件种类 %q", ev.Kind)
	}
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return 0, err
	}
	now := s.Now()
	if ev.At == 0 {
		ev.At = now
	}
	wt, err := ensureWorkerTaskTx(ctx, own, ev.TaskID, now)
	if err != nil {
		return 0, finish(err)
	}
	seq := wt.LastSeq + 1
	if ev.ExecutionRound == 0 {
		ev.ExecutionRound = wt.ExecutionRound
	}
	var sourceCursor any
	if ev.SourceCursor != nil {
		sourceCursor = *ev.SourceCursor
	}
	if _, err := own.ExecContext(ctx,
		`INSERT INTO worker_events (task_id, seq, execution_round, run_id, at, kind, summary, refs, source_cursor)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.TaskID, seq, ev.ExecutionRound, nullIfEmpty(ev.RunID), ev.At, ev.Kind, ev.Summary, refsOrEmpty(ev.Refs), sourceCursor); err != nil {
		return 0, finish(err)
	}
	if _, err := own.ExecContext(ctx, `UPDATE worker_tasks SET last_seq = ?, updated_at = ? WHERE task_id = ?`, seq, now, ev.TaskID); err != nil {
		return 0, finish(err)
	}
	ev.Seq = seq
	return seq, finish(nil)
}

// ListWorkerEventsTx 按序号升序取事件：after 之后的至多 limit 条（after 为排他游标）。
func (s *Store) ListWorkerEventsTx(ctx context.Context, tx *sql.Tx, taskID, after int64, limit int) ([]*model.WorkerEvent, error) {
	if limit <= 0 {
		limit = 100
	}
	q := s.queryer(tx)
	rows, err := q.QueryContext(ctx,
		`SELECT task_id, seq, execution_round, COALESCE(run_id, ''), at, kind, summary, refs, source_cursor
		   FROM worker_events WHERE task_id = ? AND seq > ? ORDER BY seq LIMIT ?`, taskID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.WorkerEvent
	for rows.Next() {
		e := &model.WorkerEvent{}
		if err := rows.Scan(&e.TaskID, &e.Seq, &e.ExecutionRound, &e.RunID, &e.At, &e.Kind, &e.Summary, &e.Refs, &e.SourceCursor); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// SetWorkerWaitTx 设置任务的等待连接：哪一代进程、在等什么（细因）。并同时更新 worker_bindings。
// 离开待核对时一并清掉独立保存的活动时长下界（迁移 018）：下界只属于当前这一次待核对。
func (s *Store) SetWorkerWaitTx(ctx context.Context, tx *sql.Tx, taskID int64, generation *int, reason string) error {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	now := s.Now()
	wt, err := ensureWorkerTaskTx(ctx, own, taskID, now)
	if err != nil {
		return finish(err)
	}
	// 待处理标志跟随「是否有等待连接」，不是「是否有代次」：待核对不绑定到某一代进程，
	// 但同样是未解除的等待（worker_tasks.pending，data-model 第 1 节）。
	pending := 0
	if reason != "" {
		pending = 1
	}
	if _, err := own.ExecContext(ctx, `UPDATE worker_tasks SET pending = ?, updated_at = ? WHERE task_id = ?`, pending, now, taskID); err != nil {
		return finish(err)
	}
	if _, err := s.UpdateWorkerBindingTx(ctx, own, taskID, wt.ExecutionRound, WorkerBindingPatch{
		SetWaiting: true, WaitingGeneration: generation, WaitReason: reason}); err != nil {
		return finish(err)
	}
	if reason != model.WaitReconcile {
		if _, err := own.ExecContext(ctx, `UPDATE worker_bindings SET active_lower_bound_ms = NULL
			  WHERE task_id = ? AND execution_round = ? AND active_lower_bound_ms IS NOT NULL`, taskID, wt.ExecutionRound); err != nil {
			return finish(err)
		}
	}
	return finish(nil)
}

// SetWorkerActiveLowerBoundTx 保存或清除当前待核对的活动时长下界（nil 清除，迁移 018）。
func (s *Store) SetWorkerActiveLowerBoundTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, ms *int64) error {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	var v any
	if ms != nil {
		v = *ms
	}
	_, err = own.ExecContext(ctx, `UPDATE worker_bindings SET active_lower_bound_ms = ?, updated_at = ?
		  WHERE task_id = ? AND execution_round = ?`, v, s.Now(), taskID, round)
	return finish(err)
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func refsOrEmpty(s string) string {
	if s == "" {
		return "{}"
	}
	return s
}
