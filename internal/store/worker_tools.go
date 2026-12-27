package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

// 应用工具的持久操作（specs/006-openworker-execution/contracts/execution.md 第 10 节）：
// 策略冻结、基线、待办（worker_interactions）与动作（worker_actions）。
// 与 worker.go 的约定相同：全部是 *Tx 方法，tx 为 nil 时自己开事务，否则沿用调用方的事务。

// FreezeWorkerPolicyTx 在受理事务里冻结第 1 轮的策略（plan.md 第 3 节「提交」）：建绑定行并写入规范
// JSON、摘要与工作根。绑定行已经存在说明这项任务的策略冻结过：返回 ErrWorkerConflict，不覆盖
// （放宽只影响新提交，FR-503）。
func (s *Store) FreezeWorkerPolicyTx(ctx context.Context, tx *sql.Tx, taskID int64, policyJSON, digest, workRoot string) error {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	now := s.Now()
	res, err := own.ExecContext(ctx,
		`INSERT OR IGNORE INTO worker_bindings (task_id, execution_round, policy, policy_digest, policy_version, work_root, created_at, updated_at)
		 VALUES (?, 1, ?, ?, 1, ?, ?, ?)`, taskID, policyJSON, digest, workRoot, now, now)
	if err != nil {
		return finish(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return finish(err)
	}
	if n == 0 {
		return finish(ErrWorkerConflict)
	}
	return finish(nil)
}

// SetWorkerDebugChecksTx 在受理事务里把冻结的调试清单写到第 1 轮绑定上（契约 11.2）。已有清单时返回
// ErrWorkerConflict——调试清单只在受理时写一次。
func (s *Store) SetWorkerDebugChecksTx(ctx context.Context, tx *sql.Tx, taskID int64, debugChecks string) error {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	res, err := own.ExecContext(ctx,
		`UPDATE worker_bindings SET debug_checks = ?, updated_at = ? WHERE task_id = ? AND execution_round = 1 AND debug_checks = ''`,
		debugChecks, s.Now(), taskID)
	if err != nil {
		return finish(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return finish(ErrWorkerConflict)
	}
	return finish(nil)
}

// SetWorkerBaselineTx 冻结这一轮的基线：首次启动之前调用一次（契约 10.7）。`baseline_at` 已经非 0 时
// 返回 ErrWorkerConflict——基线冻结之后不再改写。
func (s *Store) SetWorkerBaselineTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, rootIdentity, baseline string, at int64) error {
	own, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	res, err := own.ExecContext(ctx,
		`UPDATE worker_bindings SET root_identity = ?, baseline = ?, baseline_at = ?, updated_at = ?
		  WHERE task_id = ? AND execution_round = ? AND baseline_at = 0`,
		rootIdentity, baseline, at, s.Now(), taskID, round)
	if err != nil {
		return finish(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return finish(ErrWorkerConflict)
	}
	return finish(nil)
}

// ---- 待办 ----

const workerInteractionColumns = `task_id, execution_round, interaction_id, sdk_interaction_id, session_id, turn_id, run_id,
	kind, tool, args_digest, policy_version, root_identity, target, before_digest, after_digest, preview,
	decision, authorization_id, decision_at, delivered, consumed, expire_reason, question, options, answer_enc, created_at, updated_at`

func scanWorkerInteraction(r rowScanner, in *model.WorkerInteraction) error {
	var delivered, consumed int
	if err := r.Scan(&in.TaskID, &in.ExecutionRound, &in.InteractionID, &in.SDKInteractionID, &in.SessionID, &in.TurnID,
		&in.RunID, &in.Kind, &in.Tool, &in.ArgsDigest, &in.PolicyVersion, &in.RootIdentity, &in.Target,
		&in.BeforeDigest, &in.AfterDigest, &in.Preview, &in.Decision, &in.AuthorizationID, &in.DecisionAt,
		&delivered, &consumed, &in.ExpireReason, &in.Question, &in.Options, &in.AnswerEnc, &in.CreatedAt, &in.UpdatedAt); err != nil {
		return err
	}
	in.Delivered, in.Consumed = delivered == 1, consumed == 1
	return nil
}

// NextWorkerInteractionIDTx 生成下一个待办号：`in-<任务号>-<序号>`，序号是这一任务已有的待办数加一。
func (s *Store) NextWorkerInteractionIDTx(ctx context.Context, tx *sql.Tx, taskID int64) (string, error) {
	var n int
	if err := s.queryer(tx).QueryRowContext(ctx,
		`SELECT COUNT(*) FROM worker_interactions WHERE task_id = ?`, taskID).Scan(&n); err != nil {
		return "", err
	}
	return fmt.Sprintf("in-%d-%d", taskID, n+1), nil
}

// InsertWorkerInteractionTx 写入一条待办。同一个待办号或同一个 SDK 交互号（同一轮）已有记录时
// 返回 ErrConflict——重复的 interaction 帧由调用方按重放处理，不走这里。答复正文（in.Answer）加密后落库。
func (s *Store) InsertWorkerInteractionTx(ctx context.Context, tx *sql.Tx, in *model.WorkerInteraction) error {
	now := s.Now()
	in.CreatedAt, in.UpdatedAt = now, now
	enc, err := s.sealAnswer(in.TaskID, in.Answer)
	if err != nil {
		return err
	}
	in.AnswerEnc = enc
	_, err = s.queryer(tx).ExecContext(ctx,
		`INSERT INTO worker_interactions (`+workerInteractionColumns+`)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.TaskID, in.ExecutionRound, in.InteractionID, in.SDKInteractionID, in.SessionID, in.TurnID, in.RunID,
		in.Kind, in.Tool, in.ArgsDigest, in.PolicyVersion, in.RootIdentity, in.Target, in.BeforeDigest,
		in.AfterDigest, in.Preview, in.Decision, in.AuthorizationID, in.DecisionAt, in.Delivered, in.Consumed,
		in.ExpireReason, in.Question, in.Options, in.AnswerEnc, in.CreatedAt, in.UpdatedAt)
	return mapErr(err)
}

// GetWorkerInteractionTx 按待办号取（不存在返回 nil, nil）。
func (s *Store) GetWorkerInteractionTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, interactionID string) (*model.WorkerInteraction, error) {
	in := &model.WorkerInteraction{}
	err := scanWorkerInteraction(s.queryer(tx).QueryRowContext(ctx,
		`SELECT `+workerInteractionColumns+` FROM worker_interactions
		  WHERE task_id = ? AND execution_round = ? AND interaction_id = ?`, taskID, round, interactionID), in)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return in, err
}

// GetWorkerInteractionBySDKTx 按 SDK 交互号取这一轮的待办（不存在返回 nil, nil）。
func (s *Store) GetWorkerInteractionBySDKTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, sdkID string) (*model.WorkerInteraction, error) {
	in := &model.WorkerInteraction{}
	err := scanWorkerInteraction(s.queryer(tx).QueryRowContext(ctx,
		`SELECT `+workerInteractionColumns+` FROM worker_interactions
		  WHERE task_id = ? AND execution_round = ? AND sdk_interaction_id = ?`, taskID, round, sdkID), in)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return in, err
}

// SaveWorkerInteractionTx 重发时更新同一 SDK 交互号的归属、核权事实与答复（契约 12.3）。
// 答复正文：in.Answer 非空时加密写入，Answer 与 AnswerEnc 都为空串时清除。
func (s *Store) SaveWorkerInteractionTx(ctx context.Context, tx *sql.Tx, in *model.WorkerInteraction) error {
	enc := in.AnswerEnc
	if in.Answer != "" {
		var err error
		if enc, err = s.sealAnswer(in.TaskID, in.Answer); err != nil {
			return err
		}
	}
	in.AnswerEnc = enc
	res, err := s.queryer(tx).ExecContext(ctx,
		`UPDATE worker_interactions SET session_id=?, turn_id=?, run_id=?, kind=?, tool=?, args_digest=?, policy_version=?, root_identity=?, target=?, decision = ?, authorization_id = ?, decision_at = ?, delivered = ?, consumed = ?,
		        expire_reason = ?, before_digest = ?, after_digest = ?, preview = ?, question = ?, options = ?, answer_enc = ?,
		        updated_at = ?
		  WHERE task_id = ? AND execution_round = ? AND interaction_id = ?`,
		in.SessionID, in.TurnID, in.RunID, in.Kind, in.Tool, in.ArgsDigest, in.PolicyVersion, in.RootIdentity, in.Target,
		in.Decision, in.AuthorizationID, in.DecisionAt, in.Delivered, in.Consumed, in.ExpireReason,
		in.BeforeDigest, in.AfterDigest, in.Preview, in.Question, in.Options, in.AnswerEnc, s.Now(),
		in.TaskID, in.ExecutionRound, in.InteractionID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrWorkerConflict
	}
	return nil
}

// ListWorkerInteractionsTx 按登记顺序列出任务本轮的待办；不给决定状态时全列。
func (s *Store) ListWorkerInteractionsTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, decisions ...string) ([]*model.WorkerInteraction, error) {
	q := `SELECT ` + workerInteractionColumns + ` FROM worker_interactions WHERE task_id = ? AND execution_round = ?`
	args := []any{taskID, round}
	if len(decisions) > 0 {
		q += ` AND decision IN (` + strings.TrimSuffix(strings.Repeat("?,", len(decisions)), ",") + `)`
		for _, d := range decisions {
			args = append(args, d)
		}
	}
	q += ` ORDER BY created_at, rowid`
	rows, err := s.queryer(tx).QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*model.WorkerInteraction{}
	for rows.Next() {
		in := &model.WorkerInteraction{}
		if err := scanWorkerInteraction(rows, in); err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

// sealAnswer 加密答复正文（契约 12.4）：随机数与密文各自 base64，用点连接；空串原样返回。
func (s *Store) sealAnswer(taskID int64, answer string) (string, error) {
	if answer == "" {
		return "", nil
	}
	ct, nonce, err := crypto.Seal(s.key, answerAAD(taskID), []byte(answer))
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(nonce) + "." + base64.StdEncoding.EncodeToString(ct), nil
}

// OpenWorkerAnswer 解密一条待办的答复正文（库里存的是 sealAnswer 的输出）。
func (s *Store) OpenWorkerAnswer(taskID int64, enc string) (string, error) {
	if enc == "" {
		return "", nil
	}
	nonceText, ctText, ok := strings.Cut(enc, ".")
	if !ok {
		return "", errors.New("答复正文不是预期的格式")
	}
	nonce, err := base64.StdEncoding.DecodeString(nonceText)
	if err != nil {
		return "", err
	}
	ct, err := base64.StdEncoding.DecodeString(ctText)
	if err != nil {
		return "", err
	}
	plain, err := crypto.Open(s.key, answerAAD(taskID), ct, nonce)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func answerAAD(taskID int64) []byte {
	return []byte(fmt.Sprintf("worker-interaction-answer:%d", taskID))
}

// ---- 动作 ----

// resolved_by 由迁移 015 加入（T506a）：消解这条失败回执的后续成功动作，空串未消解；
// reconciled 由迁移 016 加入（T507）：使用者核对的结论（” / keep / replan）。
const workerActionColumns = `task_id, execution_round, scope_id, session_id, turn_id, call_id, interaction_id, authorization_id,
	run_id, generation, tool, args_digest, policy_version, target, change, status,
	before_identity, before_digest, expected_digest, after_digest, result_code, result_summary, diff, resolved_by, reconciled, context_receipt, created_at, updated_at`

func scanWorkerAction(r rowScanner, a *model.WorkerAction) error {
	return r.Scan(&a.TaskID, &a.ExecutionRound, &a.ScopeID, &a.SessionID, &a.TurnID, &a.CallID, &a.InteractionID,
		&a.AuthorizationID, &a.RunID, &a.Generation, &a.Tool, &a.ArgsDigest, &a.PolicyVersion, &a.Target,
		&a.Change, &a.Status, &a.BeforeIdentity, &a.BeforeDigest, &a.ExpectedDigest, &a.AfterDigest,
		&a.ResultCode, &a.ResultSummary, &a.Diff, &a.ResolvedBy, &a.Reconciled, &a.ContextReceipt, &a.CreatedAt, &a.UpdatedAt)
}

// ActionKey 是工具调用的业务键（契约 10.5）：scope、会话、回合与调用号。
type ActionKey struct {
	ScopeID, SessionID, TurnID, CallID string
}

// InsertWorkerActionTx 登记一个调用键的意图（或硬拒绝的事实）。同一个调用键已有记录时返回
// ErrConflict——重放由调用方先查再决定，不走这里。
func (s *Store) InsertWorkerActionTx(ctx context.Context, tx *sql.Tx, a *model.WorkerAction) error {
	now := s.Now()
	a.CreatedAt, a.UpdatedAt = now, now
	_, err := s.queryer(tx).ExecContext(ctx,
		`INSERT INTO worker_actions (`+workerActionColumns+`)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.TaskID, a.ExecutionRound, a.ScopeID, a.SessionID, a.TurnID, a.CallID, a.InteractionID, a.AuthorizationID,
		a.RunID, a.Generation, a.Tool, a.ArgsDigest, a.PolicyVersion, a.Target, a.Change, a.Status,
		a.BeforeIdentity, a.BeforeDigest, a.ExpectedDigest, a.AfterDigest, a.ResultCode, a.ResultSummary, a.Diff,
		a.ResolvedBy, a.Reconciled, a.ContextReceipt, a.CreatedAt, a.UpdatedAt)
	return mapErr(err)
}

// GetWorkerActionTx 按调用键取动作（不存在返回 nil, nil）。
func (s *Store) GetWorkerActionTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, key ActionKey) (*model.WorkerAction, error) {
	a := &model.WorkerAction{}
	err := scanWorkerAction(s.queryer(tx).QueryRowContext(ctx,
		`SELECT `+workerActionColumns+` FROM worker_actions
		  WHERE task_id = ? AND execution_round = ? AND scope_id = ? AND session_id = ? AND turn_id = ? AND call_id = ?`,
		taskID, round, key.ScopeID, key.SessionID, key.TurnID, key.CallID), a)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return a, err
}

// SaveWorkerActionTx 写回动作的状态与结果（行必须已存在）：状态、实际写后摘要、结果码与说明、脱敏差异。
func (s *Store) SaveWorkerActionTx(ctx context.Context, tx *sql.Tx, a *model.WorkerAction) error {
	res, err := s.queryer(tx).ExecContext(ctx,
		`UPDATE worker_actions SET status = ?, after_digest = ?, result_code = ?, result_summary = ?, diff = ?, resolved_by = ?,
		        reconciled = ?, context_receipt = ?, updated_at = ?
		  WHERE task_id = ? AND execution_round = ? AND scope_id = ? AND session_id = ? AND turn_id = ? AND call_id = ?`,
		a.Status, a.AfterDigest, a.ResultCode, a.ResultSummary, a.Diff, a.ResolvedBy, a.Reconciled, a.ContextReceipt, s.Now(),
		a.TaskID, a.ExecutionRound, a.ScopeID, a.SessionID, a.TurnID, a.CallID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrWorkerConflict
	}
	return nil
}

type WorkerSessionTarget struct{ Tool, Target string }

// WorkerSessionTargets 仅投影同一会话内已确认的工具与目标，供跨轮撤权判定使用。
func (s *Store) WorkerSessionTargets(ctx context.Context, b *model.WorkerBinding) ([]WorkerSessionTarget, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT tool,target FROM worker_actions
 WHERE scope_id=? AND session_id=? AND status=? ORDER BY target,tool`,
		b.ScopeID, b.SessionID, model.ActionConfirmed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkerSessionTarget
	for rows.Next() {
		var a WorkerSessionTarget
		if err := rows.Scan(&a.Tool, &a.Target); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListWorkerTaskActionsTx 列出任务所有执行轮次的动作（按轮次与登记顺序）：详情快照的 receipts 用。
func (s *Store) ListWorkerTaskActionsTx(ctx context.Context, tx *sql.Tx, taskID int64) ([]*model.WorkerAction, error) {
	rows, err := s.queryer(tx).QueryContext(ctx,
		`SELECT `+workerActionColumns+` FROM worker_actions WHERE task_id = ? ORDER BY execution_round, rowid`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.WorkerAction
	for rows.Next() {
		a := &model.WorkerAction{}
		if err := scanWorkerAction(rows, a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListWorkerActionsTx 列出这一轮里的动作（按登记顺序）。给出 statuses 时只要状态在其中的；不给时全列。
func (s *Store) ListWorkerActionsTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, statuses ...string) ([]*model.WorkerAction, error) {
	args := []any{taskID, round}
	where := ""
	if len(statuses) > 0 {
		parts := make([]string, 0, len(statuses))
		for _, st := range statuses {
			parts = append(parts, "status = ?")
			args = append(args, st)
		}
		where = " AND (" + strings.Join(parts, " OR ") + ")"
	}
	rows, err := s.queryer(tx).QueryContext(ctx,
		`SELECT `+workerActionColumns+` FROM worker_actions WHERE task_id = ? AND execution_round = ?`+where+` ORDER BY rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.WorkerAction
	for rows.Next() {
		a := &model.WorkerAction{}
		if err := scanWorkerAction(rows, a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
