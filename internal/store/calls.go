package store

import (
	"context"
	"database/sql"
	"strings"

	"tgw/internal/model"
)

// OutcomePending 是调用已受理、尚未结束时的临时结果。
const OutcomePending = "pending"

// StartCallTx 在请求被受理时写入一条结果待定的记录。它与随后的阈值扣减在同一个事务里，
// 这样扣减记录可以引用这次调用（research.md D-8）。task_run_id 是调度器发起的调用所属的执行标识
// （请求头 X-TGW-Task-Run，data-model.md 2.6 节）；workbench_session / workbench_task / workbench_round
// 是工作台调用的归属（008 FR-704、T714，请求头 X-TGW-Workbench-*）；其他调用为空。
func StartCallTx(ctx context.Context, tx *sql.Tx, call *model.Call) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO calls
		(request_id, started_at, finished_at, key_id, key_name, token_group_id, model_name,
		 inbound_protocol, converted, switched, outcome, is_probe, task_run_id,
		 workbench_session, workbench_task, workbench_round)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		call.RequestID, call.StartedAt, call.StartedAt, nullInt64(call.KeyID), call.KeyName,
		nullInt64(call.TokenGroupID), call.ModelName, call.InboundProtocol,
		call.Converted, call.Switched, OutcomePending, call.IsProbe, nullStr(call.TaskRunID),
		nullStr(call.WorkbenchSession), nullStr(call.WorkbenchTask), nullStr(call.WorkbenchRound))
	return err
}

func writeAttempts(ctx context.Context, tx *sql.Tx, requestID string, attempts []model.Attempt) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM call_attempts WHERE request_id = ?", requestID); err != nil {
		return err
	}
	for _, a := range attempts {
		var status, fb, in, out any
		if a.HTTPStatus != nil {
			status = *a.HTTPStatus
		}
		if a.FirstByteMS != nil {
			fb = *a.FirstByteMS
		}
		if a.InputTokens != nil {
			in = *a.InputTokens
		}
		if a.OutputTokens != nil {
			out = *a.OutputTokens
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO call_attempts
			(request_id, seq, upstream_id, upstream_name, upstream_model, started_at, finished_at, first_byte_ms,
			 outcome, http_status, input_tokens, output_tokens, error_hint, cache_read_tokens, cache_write_tokens, routing_reason) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			requestID, a.Seq, a.UpstreamID, a.UpstreamName, a.UpstreamModel, a.StartedAt, a.FinishedAt, fb,
			a.Outcome, status, in, out, redactHint(a.ErrorHint), a.CacheReadTokens, a.CacheWriteTokens, a.RoutingReason); err != nil {
			return err
		}
	}
	return nil
}

func finishCallTx(ctx context.Context, tx *sql.Tx, call *model.Call) error {
	if _, err := tx.ExecContext(ctx, `UPDATE calls SET finished_at = ?, converted = ?, switched = ?, outcome = ?,
		http_status = ?, error_code = ?, error_hint = ?, attempt_count = ?, input_tokens = ?, output_tokens = ?,
		cache_read_tokens = ?, cache_write_tokens = ?, routing_reason = ?,
		session_source = ?, session_hash = ?, switch_reason = ?, routing_strategy = ?, affinity_hit = ?, affinity_changed = ?
		WHERE request_id = ?`,
		call.FinishedAt, call.Converted, call.Switched, call.Outcome, call.HTTPStatus,
		call.ErrorCode, redactHint(call.ErrorHint), len(call.Attempts),
		nullInt64(call.InputTokens), nullInt64(call.OutputTokens),
		call.CacheReadTokens, call.CacheWriteTokens, call.RoutingReason,
		call.SessionSource, call.SessionHash, call.SwitchReason, call.RoutingStrategy, call.AffinityHit, call.AffinityChanged, call.RequestID); err != nil {
		return err
	}
	return writeAttempts(ctx, tx, call.RequestID, call.Attempts)
}

// FinishCall 在调用结束时写入结果与每次尝试。
func (s *Store) FinishCall(ctx context.Context, call *model.Call) error {
	tx, err := s.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := finishCallTx(ctx, tx, call); err != nil {
		return err
	}
	return tx.Commit()
}

// RecordCall 一次性写入一条已经结束的调用（被拒绝的调用、探测）。
func (s *Store) RecordCall(ctx context.Context, call *model.Call) error {
	tx, err := s.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := StartCallTx(ctx, tx, call); err != nil {
		return err
	}
	if err := finishCallTx(ctx, tx, call); err != nil {
		return err
	}
	return tx.Commit()
}

// redactHint 防止上游返回的大段文本进入 error_hint；只保留一行、最多 200 个字符。
func redactHint(s string) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > 200 {
		r = r[:200]
	}
	return string(r)
}

// CallFilter 是调用日志的筛选条件。From、To 为 Unix 毫秒。
// WorkbenchSession / WorkbenchTask / WorkbenchRound 按工作台调用归属筛选（T714）；为空表示不筛选，
// 历史行这几列为 NULL，不会被任何非空筛选命中。
type CallFilter struct {
	TaskRunID                  string
	WorkbenchSession           string
	WorkbenchTask              string
	WorkbenchRound             string
	From, To                   int64
	KeyID, GroupID, UpstreamID *int64
	Outcome                    string
	Switched, Probe            *bool
	Page, PageSize             int
}

func (f *CallFilter) normalize() {
	if f.PageSize < 1 {
		f.PageSize = 50
	}
	if f.PageSize > 500 {
		f.PageSize = 500
	}
	if f.Page < 1 {
		f.Page = 1
	}
}

func (f *CallFilter) where() (string, []any) {
	var conds []string
	var args []any
	if f.From > 0 {
		conds = append(conds, "c.started_at >= ?")
		args = append(args, f.From)
	}
	if f.To > 0 {
		conds = append(conds, "c.started_at <= ?")
		args = append(args, f.To)
	}
	if f.KeyID != nil {
		conds = append(conds, "c.key_id = ?")
		args = append(args, *f.KeyID)
	}
	if f.GroupID != nil {
		conds = append(conds, "c.token_group_id = ?")
		args = append(args, *f.GroupID)
	}
	if f.Outcome != "" {
		conds = append(conds, "c.outcome = ?")
		args = append(args, f.Outcome)
	}
	if f.TaskRunID != "" {
		conds = append(conds, "c.task_run_id = ?")
		args = append(args, f.TaskRunID)
	}
	if f.WorkbenchSession != "" {
		conds = append(conds, "c.workbench_session = ?")
		args = append(args, f.WorkbenchSession)
	}
	if f.WorkbenchTask != "" {
		conds = append(conds, "c.workbench_task = ?")
		args = append(args, f.WorkbenchTask)
	}
	if f.WorkbenchRound != "" {
		conds = append(conds, "c.workbench_round = ?")
		args = append(args, f.WorkbenchRound)
	}
	if f.Switched != nil {
		conds = append(conds, "c.switched = ?")
		args = append(args, *f.Switched)
	}
	if f.Probe != nil {
		conds = append(conds, "c.is_probe = ?")
		args = append(args, *f.Probe)
	}
	if f.UpstreamID != nil {
		conds = append(conds, "EXISTS (SELECT 1 FROM call_attempts a WHERE a.request_id = c.request_id AND a.upstream_id = ?)")
		args = append(args, *f.UpstreamID)
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

const callColumns = `request_id, started_at, finished_at, key_id, key_name, token_group_id, model_name,
	inbound_protocol, converted, switched, outcome, http_status, error_code, error_hint,
	attempt_count, input_tokens, output_tokens, is_probe, task_run_id,
	workbench_session, workbench_task, workbench_round,
	cache_read_tokens, cache_write_tokens, routing_reason, session_source, session_hash, switch_reason, routing_strategy, affinity_hit, affinity_changed`

func scanCall(sc rowScanner, c *model.Call) error {
	var keyID, groupID, inTok, outTok sql.NullInt64
	var taskRunID, wbSession, wbTask, wbRound sql.NullString
	var conv, switched, probe int64
	if err := sc.Scan(&c.RequestID, &c.StartedAt, &c.FinishedAt, &keyID, &c.KeyName, &groupID, &c.ModelName,
		&c.InboundProtocol, &conv, &switched, &c.Outcome, &c.HTTPStatus, &c.ErrorCode, &c.ErrorHint,
		&c.AttemptCount, &inTok, &outTok, &probe, &taskRunID,
		&wbSession, &wbTask, &wbRound,
		&c.CacheReadTokens, &c.CacheWriteTokens, &c.RoutingReason,
		&c.SessionSource, &c.SessionHash, &c.SwitchReason, &c.RoutingStrategy, &c.AffinityHit, &c.AffinityChanged); err != nil {
		return mapErr(err)
	}
	c.KeyID = ptrI64(keyID)
	c.TokenGroupID = ptrI64(groupID)
	c.TaskRunID = ptrStrNull(taskRunID)
	c.WorkbenchSession = ptrStrNull(wbSession)
	c.WorkbenchTask = ptrStrNull(wbTask)
	c.WorkbenchRound = ptrStrNull(wbRound)
	c.InputTokens = ptrI64(inTok)
	c.OutputTokens = ptrI64(outTok)
	c.Converted = conv != 0
	c.Switched = switched != 0
	c.IsProbe = probe != 0
	c.Attempts = []model.Attempt{}
	c.Charges = []model.Charge{}
	return nil
}

// ListCalls 按开始时间倒序返回调用记录，同时返回符合条件的总数。
func (s *Store) ListCalls(ctx context.Context, f CallFilter) ([]*model.Call, int, error) {
	f.normalize()
	where, args := f.where()
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM calls c"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+callColumns+" FROM calls c"+where+
		" ORDER BY c.started_at DESC, c.request_id LIMIT ? OFFSET ?",
		append(args, f.PageSize, (f.Page-1)*f.PageSize)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*model.Call
	for rows.Next() {
		c := &model.Call{}
		if err := scanCall(rows, c); err != nil {
			return nil, 0, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	// 看板的调用日志要在每条记录上直接看到每次尝试（规格 FR-045），所以列表也带上尝试明细。
	if err := s.attachAttempts(ctx, out); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

const attemptColumns = `seq, upstream_id, upstream_name, upstream_model, started_at, finished_at,
	first_byte_ms, outcome, http_status, input_tokens, output_tokens, error_hint, cache_read_tokens, cache_write_tokens, routing_reason`

// attemptDests 是读取一条尝试所需的全部目标列；多带前缀列的查询可以复用它。
func attemptDests(a *model.Attempt, fb, status, in, out *sql.NullInt64) []any {
	return []any{&a.Seq, &a.UpstreamID, &a.UpstreamName, &a.UpstreamModel, &a.StartedAt, &a.FinishedAt,
		fb, &a.Outcome, status, in, out, &a.ErrorHint, &a.CacheReadTokens, &a.CacheWriteTokens, &a.RoutingReason}
}

func fillAttempt(a *model.Attempt, fb, status, in, out sql.NullInt64) {
	a.FirstByteMS = ptrI64(fb)
	if status.Valid {
		v := int(status.Int64)
		a.HTTPStatus = &v
	}
	a.InputTokens = ptrI64(in)
	a.OutputTokens = ptrI64(out)
}

func scanAttempt(sc rowScanner, a *model.Attempt) error {
	var fb, status, in, out sql.NullInt64
	if err := sc.Scan(attemptDests(a, &fb, &status, &in, &out)...); err != nil {
		return mapErr(err)
	}
	fillAttempt(a, fb, status, in, out)
	return nil
}

// attachAttempts 用一次查询给一批调用记录附上每次尝试，避免逐条读取。
func (s *Store) attachAttempts(ctx context.Context, calls []*model.Call) error {
	if len(calls) == 0 {
		return nil
	}
	ids := make([]any, len(calls))
	byID := make(map[string]*model.Call, len(calls))
	for i, c := range calls {
		ids[i] = c.RequestID
		byID[c.RequestID] = c
	}
	rows, err := s.db.QueryContext(ctx, "SELECT request_id, "+attemptColumns+
		" FROM call_attempts WHERE request_id IN ("+strings.TrimSuffix(strings.Repeat("?, ", len(ids)), ", ")+")"+
		" ORDER BY request_id, seq", ids...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var requestID string
		var a model.Attempt
		var fb, status, in, out sql.NullInt64
		if err := rows.Scan(append([]any{&requestID}, attemptDests(&a, &fb, &status, &in, &out)...)...); err != nil {
			return mapErr(err)
		}
		fillAttempt(&a, fb, status, in, out)
		if c := byID[requestID]; c != nil {
			c.Attempts = append(c.Attempts, a)
		}
	}
	return rows.Err()
}

// GetCall 返回一次调用的记录与每次尝试。
func (s *Store) GetCall(ctx context.Context, requestID string) (*model.Call, error) {
	c := &model.Call{}
	if err := scanCall(s.db.QueryRowContext(ctx,
		"SELECT "+callColumns+" FROM calls c WHERE c.request_id = ?", requestID), c); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+attemptColumns+" FROM call_attempts WHERE request_id = ? ORDER BY seq", requestID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a model.Attempt
		if err := scanAttempt(rows, &a); err != nil {
			return nil, err
		}
		c.Attempts = append(c.Attempts, a)
	}
	return c, rows.Err()
}

// FailStaleCalls 把进程重启时未完成的调用标记为失败；返回受影响的行数。
func (s *Store) FailStaleCalls(ctx context.Context, now int64) (int64, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE calls SET finished_at = ?, outcome = ?, error_code = ?, error_hint = ?
		WHERE outcome = ?`, now, model.OutcomeFailed, "interrupted", "进程重启时调用尚未完成", OutcomePending)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CallsSince 返回某时刻之后的调用记录（供统计与演练使用）。
func (s *Store) CallsSince(ctx context.Context, since int64) ([]*model.Call, error) {
	f := CallFilter{From: since, PageSize: 500}
	return s.AllCalls(ctx, f)
}

// AllCalls 返回符合条件的全部调用记录，不分页（仅用于统计与测试，调用方要保证结果集可控）。
func (s *Store) AllCalls(ctx context.Context, f CallFilter) ([]*model.Call, error) {
	where, args := f.where()
	rows, err := s.db.QueryContext(ctx, "SELECT "+callColumns+" FROM calls c"+where+" ORDER BY c.started_at, c.rowid", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Call
	for rows.Next() {
		c := &model.Call{}
		if err := scanCall(rows, c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CallsForWorkbenchExecution 返回工作台某个执行标识（ow-<任务号> 或 ow-<任务号>/<轮次>）的调用记录，
// 按开始时间升序。供内部 calls 证据使用（contracts/workbench-api.md 第 3 节）：不是 ow- 开头的旧执行
// 标识不查询，返回空。
func (s *Store) CallsForWorkbenchExecution(ctx context.Context, execution string) ([]*model.Call, error) {
	if !strings.HasPrefix(execution, "ow-") {
		return nil, nil
	}
	task, round := execution, ""
	if i := strings.IndexByte(execution, '/'); i >= 0 {
		task, round = execution[:i], execution[i+1:]
	}
	if task == "ow-" {
		return nil, nil
	}
	return s.AllCalls(ctx, CallFilter{WorkbenchTask: task, WorkbenchRound: round})
}

// RunProject 只为使用该 Key 的活动执行提供项目偏好，查不到时仍按普通请求选路。
func (s *Store) RunProject(ctx context.Context, run string, keyID int64) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT t.project_id FROM task_runs r JOIN tasks t ON t.id=r.task_id
 JOIN agent_profiles a ON a.id=t.agent_id WHERE r.run_id=? AND r.finished_at IS NULL AND a.key_id=? AND t.project_id IS NOT NULL`, run, keyID).Scan(&id)
	return id, err
}
