package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"tgw/internal/model"
)

// 预算、预扣与计时的持久操作（specs/006-openworker-execution/data-model.md 第 2、3 节；实施细则在
// contracts/execution.md 第 9 节）。与 worker.go 的约定相同：全部是 *Tx 方法，tx 为 nil 时自己开事务并提交。
//
// 三种计数分开：预算是「次数」（这里的预扣记录与已用量），用量是网关调用记录里的 token，时限是活动毫秒。

// 预算不足时 Reason 的取值：说明哪一项用完。宿主把它原样带回引擎（turn_budget_denied.reason）。
const (
	reasonModelBudget = "model budget exhausted"
	reasonToolBudget  = "tool budget exhausted"
	reasonDebugBudget = "debug budget exhausted"
)

// ErrBudgetVersion 表示请求声明的预算版本不是当前版本（过期），或同一请求号带着不同的内容重来（冲突）。
// 与 ErrWorkerConflict 不同：那是「worker 状态被并发修改」的内部情形；这是对调用方的业务回答（409）。
var ErrBudgetVersion = errors.New("预算版本不是当前版本，或同一请求号的内容不同")

// ReserveInput 是一次预扣请求（宿主的 model.reserve，或工具、调试的预扣）。
type ReserveInput struct {
	TaskID         int64
	ExecutionRound int
	Kind           string // model / tool / debug
	OperationID    string // 业务键：引擎一次发送的稳定 ID，或动作键
	RunID          string // 发起它的那一代进程
	Fingerprint    string // 参数指纹：同一操作号带着不同参数再来是冲突，不是重放
	CostModel      int
	CostTool       int
	CostDebug      int
}

// ReserveResult 是预扣事务的结果。
type ReserveResult struct {
	// Allowed 为真表示这一次请求获准发出（首次允许，或重放时读回原来的允许）。
	Allowed bool
	// Replayed 为真表示业务键已有记录，这次没有扣减：读回的是原来的结果。
	Replayed bool
	// 不许可的原因（Allowed 为假时非空）。
	Reason string
	// 决策之后的绑定（余额在决策之后：允许时已扣减，重放与拒绝时不变）。
	Binding *model.WorkerBinding
}

// ReserveWorkerBudgetTx 是预扣事务（契约 9.5）。下面几步在同一个事务里完成，之后调用方才回许可：
//
//  1. 查重：按业务键 (task_id, execution_round, kind, operation_id) 找已有记录。有记录说明是重放，
//     返回当时的结果，不重新扣减、不新建记录。指纹或发起运行不同则报 ErrBudgetVersion（不是重放）。
//  2. 读这一轮的预算（绑定行）。这一轮还没有分配过预算（三项总额都是 0）时不许可。
//  3. 核对余额：三项总额减已用量。任一项不足则不许可，Reason 写明哪一项；不写预扣记录、不扣。
//  4. 允许：写预扣记录、这一轮的已用量加上扣减向量、一条事件。
//
// 运行写入前提（runId、代次、停止标志）由调度器在调用之前核对——它持有运行态；这里只保证「记录存在且属于
// 这个任务与轮次」。两个预扣抢最后一份时只有一个成功：主键唯一 + 同一事务里的读与写。
func (s *Store) ReserveWorkerBudgetTx(ctx context.Context, tx *sql.Tx, in ReserveInput) (*ReserveResult, error) {
	if in.Kind != model.ReserveModel && in.Kind != model.ReserveTool && in.Kind != model.ReserveDebug {
		return nil, fmt.Errorf("未知的预扣种类 %q", in.Kind)
	}
	if in.OperationID == "" || in.RunID == "" || in.Fingerprint == "" {
		return nil, errors.New("预扣请求缺少操作号、运行编号或参数指纹")
	}
	if in.CostModel < 0 || in.CostTool < 0 || in.CostDebug < 0 {
		return nil, errors.New("预扣的扣减向量不能为负")
	}
	if in.CostModel == 0 && in.CostTool == 0 && in.CostDebug == 0 {
		// 什么都不扣的预扣不是预扣：向量由 TGW 按种类定（模型 (1,0,0)、工具 (0,1,0)、调试 (0,1,1)），
		// 零向量只可能是调用方的错。放过去就是一次不计数的许可。
		return nil, errors.New("预扣的扣减向量不能全为 0")
	}
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return nil, err
	}
	now := s.Now()

	// 1. 查重。
	prev := &model.WorkerReservation{}
	err = own.QueryRowContext(ctx,
		`SELECT task_id, execution_round, kind, operation_id, run_id, fingerprint, cost_model, cost_tool, cost_debug,
		        budget_version, allowed, reason, created_at
		   FROM worker_reservations WHERE task_id = ? AND execution_round = ? AND kind = ? AND operation_id = ?`,
		in.TaskID, in.ExecutionRound, in.Kind, in.OperationID).
		Scan(&prev.TaskID, &prev.ExecutionRound, &prev.Kind, &prev.OperationID, &prev.RunID, &prev.Fingerprint,
			&prev.CostModel, &prev.CostTool, &prev.CostDebug, &prev.BudgetVersion, &prev.Allowed, &prev.Reason, &prev.CreatedAt)
	if err == nil {
		if prev.Fingerprint != in.Fingerprint || prev.RunID != in.RunID {
			return nil, finish(fmt.Errorf("%w：操作 %s 已由运行 %s 以别的参数预扣过", ErrBudgetVersion, in.OperationID, prev.RunID))
		}
		b, err := ensureWorkerBindingTx(ctx, own, in.TaskID, in.ExecutionRound, now)
		if err != nil {
			return nil, finish(err)
		}
		// 能存下行的只有允许的预扣（被拒的不写行）；所以读回来的一定是允许。
		return &ReserveResult{Allowed: true, Replayed: true, Binding: b}, finish(nil)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, finish(err)
	}

	// 2. 读这一轮的预算。
	b, err := ensureWorkerBindingTx(ctx, own, in.TaskID, in.ExecutionRound, now)
	if err != nil {
		return nil, finish(err)
	}
	if b.BudgetModel == 0 && b.BudgetTool == 0 && b.BudgetDebug == 0 {
		return s.denyReserveTx(ctx, own, finish, in, b, "这一轮还没有分配预算")
	}

	// 3. 核对余额。逐项判断，Reason 写第一个用完的项。
	left := b.BudgetLeft()
	switch {
	case in.CostModel > left.Model:
		return s.denyReserveTx(ctx, own, finish, in, b, reasonModelBudget)
	case in.CostTool > left.Tool:
		return s.denyReserveTx(ctx, own, finish, in, b, reasonToolBudget)
	case in.CostDebug > left.Debug:
		return s.denyReserveTx(ctx, own, finish, in, b, reasonDebugBudget)
	}

	// 4. 允许：记录、已用量、事件。
	res, err := own.ExecContext(ctx,
		`INSERT INTO worker_reservations (task_id, execution_round, kind, operation_id, run_id, fingerprint,
		        cost_model, cost_tool, cost_debug, budget_version, allowed, reason, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, '', ?)`,
		in.TaskID, in.ExecutionRound, in.Kind, in.OperationID, in.RunID, in.Fingerprint,
		in.CostModel, in.CostTool, in.CostDebug, b.BudgetVersion, now)
	if err != nil {
		return nil, finish(err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, finish(fmt.Errorf("%w：预扣 %s 没有写入", ErrWorkerConflict, in.OperationID))
	}
	b, err = s.addUsedBudgetTx(ctx, own, in.TaskID, in.ExecutionRound, in.CostModel, in.CostTool, in.CostDebug)
	if err != nil {
		return nil, finish(err)
	}
	if _, err := s.AppendWorkerEventTx(ctx, own, &model.WorkerEvent{
		TaskID: in.TaskID, ExecutionRound: in.ExecutionRound, RunID: in.RunID, Kind: model.WorkerEventReserve,
		Summary: "预扣 " + in.Kind,
		Refs:    reserveRefs(in.Kind, in.OperationID, true, "", b.BudgetLeft()),
	}); err != nil {
		return nil, finish(err)
	}
	return &ReserveResult{Allowed: true, Binding: b}, finish(nil)
}

// denyReserveTx 是预扣被拒：只记一条事件，不写预扣记录、不扣（数据模型第 3 节第 4 条：预算不足的拒绝
// 不占成功预扣唯一键）。同一个操作号之后带着足够的预算再来时，走的仍然是首次预扣的路径。
func (s *Store) denyReserveTx(ctx context.Context, tx *sql.Tx, finish func(error) error, in ReserveInput, b *model.WorkerBinding, reason string) (*ReserveResult, error) {
	if _, err := s.AppendWorkerEventTx(ctx, tx, &model.WorkerEvent{
		TaskID: in.TaskID, ExecutionRound: in.ExecutionRound, RunID: in.RunID, Kind: model.WorkerEventReserve,
		Summary: "预扣被拒：" + reason,
		Refs:    reserveRefs(in.Kind, in.OperationID, false, reason, b.BudgetLeft()),
	}); err != nil {
		return nil, finish(err)
	}
	return &ReserveResult{Allowed: false, Reason: reason, Binding: b}, finish(nil)
}

// reserveRefs 组预扣事件的业务引用（JSON 对象，不含参数原文）。remaining 是决策之后的余额。
func reserveRefs(kind, operationID string, allowed bool, reason string, remaining model.BudgetVec) string {
	b, _ := json.Marshal(map[string]any{
		"kind": kind, "operationId": operationID, "allowed": allowed, "reason": reason,
		"remaining": map[string]int{"model": remaining.Model, "tool": remaining.Tool, "debug": remaining.Debug},
	})
	return string(b)
}

// addUsedBudgetTx 把扣减向量加到这一轮的已用量上，返回更新后的绑定。
func (s *Store) addUsedBudgetTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, modelN, toolN, debugN int) (*model.WorkerBinding, error) {
	if _, err := tx.ExecContext(ctx,
		`UPDATE worker_bindings SET used_model = used_model + ?, used_tool = used_tool + ?, used_debug = used_debug + ?,
		        updated_at = ?
		  WHERE task_id = ? AND execution_round = ?`,
		modelN, toolN, debugN, s.Now(), taskID, round); err != nil {
		return nil, err
	}
	return ensureWorkerBindingTx(ctx, tx, taskID, round, s.Now())
}

// GetWorkerReservationTx 取一条预扣记录（不存在返回 nil, nil）。
func (s *Store) GetWorkerReservationTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, kind, operationID string) (*model.WorkerReservation, error) {
	r := &model.WorkerReservation{}
	err := s.queryer(tx).QueryRowContext(ctx,
		`SELECT task_id, execution_round, kind, operation_id, run_id, fingerprint, cost_model, cost_tool, cost_debug,
		        budget_version, allowed, reason, created_at
		   FROM worker_reservations WHERE task_id = ? AND execution_round = ? AND kind = ? AND operation_id = ?`,
		taskID, round, kind, operationID).
		Scan(&r.TaskID, &r.ExecutionRound, &r.Kind, &r.OperationID, &r.RunID, &r.Fingerprint,
			&r.CostModel, &r.CostTool, &r.CostDebug, &r.BudgetVersion, &r.Allowed, &r.Reason, &r.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// ListWorkerReservationsTx 列出一次运行里的预扣记录（对账用：与这一代的网关调用记录逐条核对）。
func (s *Store) ListWorkerReservationsTx(ctx context.Context, tx *sql.Tx, runID string) ([]*model.WorkerReservation, error) {
	rows, err := s.queryer(tx).QueryContext(ctx,
		`SELECT task_id, execution_round, kind, operation_id, run_id, fingerprint, cost_model, cost_tool, cost_debug,
		        budget_version, allowed, reason, created_at
		   FROM worker_reservations WHERE run_id = ? ORDER BY created_at, rowid`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.WorkerReservation
	for rows.Next() {
		r := &model.WorkerReservation{}
		if err := rows.Scan(&r.TaskID, &r.ExecutionRound, &r.Kind, &r.OperationID, &r.RunID, &r.Fingerprint,
			&r.CostModel, &r.CostTool, &r.CostDebug, &r.BudgetVersion, &r.Allowed, &r.Reason, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// BudgetShare 是用户明确追加预算时三项总额各加的一份（数据模型第 2 节「用户明确追加」；契约第 5 节）。
type BudgetShare struct{ Model, Tool, Debug int }

// DefaultBudgetShare 是首次提交与每次追加的一份：32、64、3。
var DefaultBudgetShare = BudgetShare{Model: 32, Tool: 64, Debug: 3}

// AllocateWorkerBudgetTx 给执行轮次分配第一份预算：只在三项总额都还是 0 的轮次上生效（幂等）。
// 已有预算的轮次原样返回——审批、回答、重启、续作、额度恢复、重试都沿用同一份余额，不重新分配。
func (s *Store) AllocateWorkerBudgetTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, share BudgetShare) (*model.WorkerBinding, error) {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return nil, err
	}
	now := s.Now()
	b, err := ensureWorkerBindingTx(ctx, own, taskID, round, now)
	if err != nil {
		return nil, finish(err)
	}
	if b.BudgetModel != 0 || b.BudgetTool != 0 || b.BudgetDebug != 0 {
		return b, finish(nil)
	}
	if share.Model < 0 || share.Tool < 0 || share.Debug < 0 {
		return nil, finish(errors.New("预算份额不能为负"))
	}
	if _, err := own.ExecContext(ctx,
		`UPDATE worker_bindings SET budget_model = ?, budget_tool = ?, budget_debug = ?, updated_at = ?
		  WHERE task_id = ? AND execution_round = ?`,
		share.Model, share.Tool, share.Debug, now, taskID, round); err != nil {
		return nil, finish(err)
	}
	b, err = ensureWorkerBindingTx(ctx, own, taskID, round, now)
	if err != nil {
		return nil, finish(err)
	}
	return b, finish(nil)
}

// ExtendBudgetResult 是追加预算的结果。
type ExtendBudgetResult struct {
	// Applied 为真表示这一次调用真的加了预算（首次）。
	Applied bool
	// Version 是这次追加之后的预算版本。
	Version int
	// Binding 是决策之后的绑定。
	Binding *model.WorkerBinding
}

// ExtendWorkerBudgetTx 用户明确追加一份预算（契约第 5 节的 extend_budget，契约 9.5）：
//
//   - requestID 已有决定：请求摘要相同则返回原结果（不重复加，Applied 为假）；不同则报 ErrBudgetVersion。
//   - 新请求：expectedVersion 必须等于当前预算版本，否则报 ErrBudgetVersion（过期）。
//   - 成功：三项总额各加 share（已用量不变），budget_version 加 1，写一条 worker_decisions。
//
// 查重、核版本、更新与写决定在同一个事务里。HTTP 端点在 T507 接通；这里是它背后的原子操作。
func (s *Store) ExtendWorkerBudgetTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, requestID, requestHash string, expectedVersion int, share BudgetShare) (*ExtendBudgetResult, error) {
	if requestID == "" || requestHash == "" {
		return nil, errors.New("追加预算缺少请求号或请求摘要")
	}
	if share.Model < 0 || share.Tool < 0 || share.Debug < 0 {
		return nil, errors.New("预算份额不能为负")
	}
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return nil, err
	}
	now := s.Now()

	// 查重：同一请求号只生效一次。
	prev := &model.WorkerDecision{}
	err = own.QueryRowContext(ctx,
		`SELECT task_id, request_id, action, request_hash, execution_round, version, status, result, created_at
		   FROM worker_decisions WHERE task_id = ? AND request_id = ?`, taskID, requestID).
		Scan(&prev.TaskID, &prev.RequestID, &prev.Action, &prev.RequestHash, &prev.ExecutionRound, &prev.Version, &prev.Status, &prev.Result, &prev.CreatedAt)
	if err == nil {
		if prev.Action != model.DecisionExtendBudget || prev.RequestHash != requestHash {
			return nil, finish(fmt.Errorf("%w：请求 %s 已带着不同的内容处理过", ErrBudgetVersion, requestID))
		}
		b, err := ensureWorkerBindingTx(ctx, own, taskID, round, now)
		if err != nil {
			return nil, finish(err)
		}
		return &ExtendBudgetResult{Applied: false, Version: prev.Version, Binding: b}, finish(nil)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, finish(err)
	}

	// 核对版本。
	b, err := ensureWorkerBindingTx(ctx, own, taskID, round, now)
	if err != nil {
		return nil, finish(err)
	}
	if b.BudgetModel == 0 && b.BudgetTool == 0 && b.BudgetDebug == 0 {
		return nil, finish(fmt.Errorf("%w：这一轮还没有分配预算，无从追加", ErrBudgetVersion))
	}
	if b.BudgetVersion != expectedVersion {
		return nil, finish(fmt.Errorf("%w：请求声明版本 %d，当前是 %d", ErrBudgetVersion, expectedVersion, b.BudgetVersion))
	}

	// 追加：总额各加一份，版本加 1，已用量不动。
	version := b.BudgetVersion + 1
	if _, err := own.ExecContext(ctx,
		`UPDATE worker_bindings SET budget_model = budget_model + ?, budget_tool = budget_tool + ?, budget_debug = budget_debug + ?,
		        budget_version = ?, updated_at = ?
		  WHERE task_id = ? AND execution_round = ? AND budget_version = ?`,
		share.Model, share.Tool, share.Debug, version, now, taskID, round, expectedVersion); err != nil {
		return nil, finish(err)
	}
	b, err = ensureWorkerBindingTx(ctx, own, taskID, round, now)
	if err != nil {
		return nil, finish(err)
	}
	if b.BudgetVersion != version {
		// 条件更新没有命中：别的调用在读完之后追加过。以库里的为准。
		return nil, finish(fmt.Errorf("%w：追加预算时版本已被推进到 %d", ErrBudgetVersion, b.BudgetVersion))
	}
	result, _ := json.Marshal(map[string]any{
		"version": version, "budget": map[string]int{"model": b.BudgetModel, "tool": b.BudgetTool, "debug": b.BudgetDebug},
		"used": map[string]int{"model": b.UsedModel, "tool": b.UsedTool, "debug": b.UsedDebug},
	})
	if _, err := own.ExecContext(ctx,
		`INSERT INTO worker_decisions (task_id, request_id, action, request_hash, execution_round, version, status, result, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		taskID, requestID, model.DecisionExtendBudget, requestHash, round, version, model.DecisionApplied, string(result), now); err != nil {
		return nil, finish(err)
	}
	if _, err := s.AppendWorkerEventTx(ctx, own, &model.WorkerEvent{
		TaskID: taskID, ExecutionRound: round, Kind: model.WorkerEventBudget,
		Summary: fmt.Sprintf("追加预算：版本 %d，三项总额 %d / %d / %d", version, b.BudgetModel, b.BudgetTool, b.BudgetDebug),
		Refs:    string(result),
	}); err != nil {
		return nil, finish(err)
	}
	return &ExtendBudgetResult{Applied: true, Version: version, Binding: b}, finish(nil)
}

// SetWorkerActiveMsTx 固化活动毫秒（契约 9.6）。
//
// runActiveMs 是这一代进程到此刻的活动毫秒（调用方按单调时钟算出的累计值）。这一代的 worker_runs.active_ms
// 取它；这一轮的累计值加上「比上次固化多出来的那一段」——两个数都从库里的旧值推出来，调用方只需要给一个数。
// 只增不减：传进来的值不比库里的大就不动（固化的乱序不应该把时间吃回去）。返回这一轮当前的累计值。
//
// 每一条返回路径都经 finish 结束事务：哪怕没有写入，BEGIN IMMEDIATE 也已经拿着写锁，不提交就放不掉。
func (s *Store) SetWorkerActiveMsTx(ctx context.Context, tx *sql.Tx, runID string, runActiveMs int64) (roundActiveMs int64, err error) {
	if runActiveMs < 0 {
		return 0, errors.New("活动时长不能为负")
	}
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return 0, err
	}
	wr, err := s.GetWorkerRunTx(ctx, own, runID)
	if err != nil {
		return 0, finish(err)
	}
	if wr == nil {
		return 0, finish(fmt.Errorf("%w：运行 %s 不存在", ErrWorkerConflict, runID))
	}
	if wr.ActiveMs < runActiveMs {
		delta := runActiveMs - wr.ActiveMs
		now := s.Now()
		if _, err := own.ExecContext(ctx,
			`UPDATE worker_runs SET active_ms = ?, updated_at = ? WHERE run_id = ?`, runActiveMs, now, runID); err != nil {
			return 0, finish(err)
		}
		if _, err := own.ExecContext(ctx,
			`UPDATE worker_bindings SET active_ms = active_ms + ?, updated_at = ?
			  WHERE task_id = ? AND execution_round = ?`, delta, now, wr.TaskID, wr.ExecutionRound); err != nil {
			return 0, finish(err)
		}
	}
	roundActiveMs, err = s.roundActiveMsTx(ctx, own, wr.TaskID, wr.ExecutionRound)
	if err != nil {
		return 0, finish(err)
	}
	return roundActiveMs, finish(nil)
}

// roundActiveMsTx 读这一轮的累计活动毫秒。
func (s *Store) roundActiveMsTx(ctx context.Context, tx *sql.Tx, taskID int64, round int) (int64, error) {
	b, err := ensureWorkerBindingTx(ctx, tx, taskID, round, s.Now())
	if err != nil {
		return 0, err
	}
	return b.ActiveMs, nil
}
