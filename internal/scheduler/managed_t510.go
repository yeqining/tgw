package scheduler

// T510：跨轮事件游标、待办快照的会话与回执、私有会话的留存与清除（006 实施契约 t510.md 第 3 至 5 节）。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workertools"
)

// ExecutionEvents 返回任务跨轮事件的一页（T510 契约第 4 节）。任务没有受管绑定时 404。
func (s *Scheduler) ExecutionEvents(ctx context.Context, taskID, after int64, limit int) (*model.ExecutionEventsPage, error) {
	_, _, err := s.managedTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	wt, err := s.store.GetWorkerTaskTx(ctx, nil, taskID)
	if err != nil {
		return nil, err
	}
	if wt == nil {
		return nil, execNotFound("任务（编号 %d）没有受管执行的记录", taskID)
	}
	b, err := s.store.GetWorkerBindingTx(ctx, nil, taskID, wt.ExecutionRound)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, execNotFound("任务（编号 %d）没有受管执行的绑定", taskID)
	}
	evs, next, more, err := s.store.WorkerEventsPage(ctx, taskID, after, limit)
	if errors.Is(err, store.ErrCursorExpired) {
		return nil, execConflict("cursor_expired", "事件游标已过期（可读范围 %d 至 %d），请重新获取任务快照后从 minAfter 补齐", wt.MinAfter, wt.LastSeq)
	}
	if err != nil {
		return nil, err
	}
	page := &model.ExecutionEventsPage{Items: []model.ExecutionEventItem{}, NextAfter: next, HasMore: more}
	for _, e := range evs {
		item := model.ExecutionEventItem{Seq: e.Seq, Round: e.ExecutionRound, At: e.At, Kind: e.Kind, Summary: e.Summary}
		if e.RunID != "" {
			rid := e.RunID
			item.RunID = &rid
		}
		page.Items = append(page.Items, item)
	}
	return page, nil
}

// ---- 会话快照 ----

// sessionAgentID 取 binding 对应的 agent 编号；binding 上没有时退回任务的 agent。
func sessionAgentID(t *model.Task, b *model.WorkerBinding) int64 {
	if b != nil && b.AgentID != nil && *b.AgentID > 0 {
		return *b.AgentID
	}
	if t != nil && t.AgentID != nil && *t.AgentID > 0 {
		return *t.AgentID
	}
	return 0
}

// sessionView 拼出快照里的 execution.session。tx 里的留存行由调用方同步好（SyncWorkerSessionTx）。
// protected 是此刻引用保护的结果；sess 同步后的留存行（没有引用为 nil）。
func sessionView(task *model.Task, b *model.WorkerBinding, protected bool, reason string, sess *model.WorkerSession, now, retentionMS int64) *model.ExecutionSession {
	v := &model.ExecutionSession{State: model.SessionStateNone}
	if b == nil || !b.HasSession || b.SessionID == "" {
		return v
	}
	agentID := sessionAgentID(task, b)
	if agentID == 0 || b.ScopeID == "" {
		v.State, v.Reason = model.SessionStateProtected, "无法核实会话归属"
		return v
	}
	if protected {
		v.State, v.Reason = model.SessionStateProtected, reason
		return v
	}
	if sess == nil {
		// 没有留存行（不应出现）：按刚解除保护处理。
		exp := now + retentionMS
		v.State, v.CanClear, v.ExpiresAt = model.SessionStateRetained, true, &exp
		return v
	}
	switch sess.State {
	case model.WorkerSessionClearing:
		v.State, v.Reason = model.SessionStateClearing, "正在清除会话"
	case model.WorkerSessionFailed:
		v.State, v.CanClear, v.Reason = model.SessionStateFailed, true, sess.FailReason
	case model.WorkerSessionCleared:
		v.State = model.SessionStateCleared
	default:
		exp := sess.ReleasedAt + retentionMS
		v.State, v.CanClear, v.ExpiresAt = model.SessionStateRetained, true, &exp
	}
	return v
}

// sessionStateProblem 报告会话引用当前是否可用（clearing / cleared / failed 都禁止续接）；可用时返回空串。
func (s *Scheduler) sessionStateProblem(ctx context.Context, b *model.WorkerBinding) string {
	if b == nil || b.SessionID == "" || b.ScopeID == "" || b.AgentID == nil {
		return ""
	}
	sess, err := s.store.GetWorkerSessionTx(ctx, nil, *b.AgentID, b.ScopeID)
	if err != nil || sess == nil {
		return ""
	}
	switch sess.State {
	case model.WorkerSessionClearing:
		return "私有会话正在清除，不能续接"
	case model.WorkerSessionCleared:
		return "私有会话已清除，不能续接"
	case model.WorkerSessionFailed:
		return "私有会话清除失败，可能残缺，不能续接"
	}
	return ""
}

// ---- 显式清除 ----

// ClearExecutionSession 受理一条显式清除私有会话的请求（T510 契约第 5 节），返回最新快照。
func (s *Scheduler) ClearExecutionSession(ctx context.Context, taskID int64, req model.ExecutionSessionClear) (*model.ExecutionSnapshot, error) {
	r, err := s.callRaw(ctx, event{kind: evExecutionClear, taskID: taskID, arg: req})
	if err != nil {
		return nil, err
	}
	return r.snapshot, nil
}

func (s *Scheduler) clearExecutionSession(taskID int64, req model.ExecutionSessionClear) (*model.ExecutionSnapshot, error) {
	ctx := context.Background()
	task, _, err := s.managedTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if !validRequestID(req.RequestID) {
		return nil, execInvalid("请求编号不能为空，也不能超过 128 个字符")
	}
	if !req.Confirm {
		return nil, execInvalid("清除会话必须明确确认（confirm:true）：清除后将失去续接能力")
	}
	hash := model.SessionClearHash(req)
	if prev, err := s.store.GetWorkerDecisionTx(ctx, nil, taskID, req.RequestID); err != nil {
		return nil, err
	} else if prev != nil {
		if prev.Action != model.DecisionClearSession || prev.RequestHash != hash {
			return nil, execConflict("decision_conflict", "请求编号 %s 已带着不同的内容处理过", req.RequestID)
		}
		return s.executionSnapshot(ctx, taskID)
	}
	wt, err := s.store.GetWorkerTaskTx(ctx, nil, taskID)
	if err != nil {
		return nil, err
	}
	if wt == nil {
		return nil, execNotFound("任务（编号 %d）没有受管执行的记录", taskID)
	}
	round := wt.ExecutionRound
	if req.Round != round || req.Version != wt.Version {
		return nil, execConflict("version_conflict", "快照已过期（请求的是轮次 %d、版本 %d，现在是轮次 %d、版本 %d），请刷新后重试",
			req.Round, req.Version, round, wt.Version)
	}
	binding, err := s.store.GetWorkerBindingTx(ctx, nil, taskID, round)
	if err != nil {
		return nil, err
	}
	if binding == nil || !binding.HasSession || binding.SessionID == "" {
		return nil, execConflict("session_protected", "还没有建立会话，没有可以清除的会话")
	}
	agentID := sessionAgentID(task, binding)
	scope := binding.ScopeID
	if agentID == 0 || scope == "" {
		return nil, execConflict("session_protected", "无法核实会话归属，不能清除")
	}
	clearKey := strconv.FormatInt(agentID, 10) + "\x00" + scope
	s.clearingMu.Lock()
	s.clearing[clearKey] = true
	s.clearingMu.Unlock()
	defer func() {
		s.clearingMu.Lock()
		delete(s.clearing, clearKey)
		s.clearingMu.Unlock()
	}()
	var affected []int64
	err = s.store.InTx(ctx, func(tx *sql.Tx) error {
		if prev, err := s.store.GetWorkerDecisionTx(ctx, tx, taskID, req.RequestID); err != nil {
			return err
		} else if prev != nil {
			if prev.Action != model.DecisionClearSession || prev.RequestHash != hash {
				return execConflict("decision_conflict", "请求编号 %s 已带着不同的内容处理过", req.RequestID)
			}
			return nil
		}
		wt2, err := s.store.GetWorkerTaskTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if wt2 == nil {
			return execNotFound("任务（编号 %d）没有受管执行的记录", taskID)
		}
		if req.Round != wt2.ExecutionRound || req.Version != wt2.Version {
			return execConflict("version_conflict", "快照已过期，请刷新后重试")
		}
		prot, reason, err := s.store.WorkerSessionProtected(ctx, tx, agentID, scope)
		if err != nil {
			return err
		}
		if prot {
			return execConflict("session_protected", "会话仍受保护：%s", reason)
		}
		sess, err := s.store.GetWorkerSessionTx(ctx, tx, agentID, scope)
		if err != nil {
			return err
		}
		if sess != nil {
			switch sess.State {
			case model.WorkerSessionClearing:
				return execConflict("session_clearing", "会话正在清除中，请等待完成")
			case model.WorkerSessionCleared:
				return execConflict("session_protected", "会话已经清除，不能再次清除")
			}
		}
		affected, err = s.store.WorkerSessionTaskIDsTx(ctx, tx, agentID, scope)
		if err != nil {
			return err
		}
		if len(affected) == 0 {
			affected = []int64{taskID}
		}
		now := s.clock.Now()
		if sess == nil {
			sess = &model.WorkerSession{AgentID: agentID, ScopeID: scope}
		}
		sess.State, sess.FailReason, sess.ClearRequestedAt, sess.ClearedAt, sess.RequestID = model.WorkerSessionClearing, "", now, 0, req.RequestID
		if sess.ReleasedAt == 0 {
			sess.ReleasedAt = now
		}
		if err := s.store.SaveWorkerSessionTx(ctx, tx, sess); err != nil {
			return err
		}
		version := wt2.Version + 1
		for _, id := range affected {
			if _, err := s.store.BumpWorkerVersionTx(ctx, tx, id); err != nil {
				return err
			}
			if _, err := s.store.AppendWorkerEventTx(ctx, tx, &model.WorkerEvent{
				TaskID: id, Kind: model.WorkerEventSession, Summary: "已登记清除私有会话，清除后不能续接",
				Refs: fmt.Sprintf(`{"scope":%q,"action":%q}`, scope, model.DecisionClearSession),
			}); err != nil {
				return err
			}
		}
		return s.recordDecisionTx(ctx, tx, taskID, round, req.RequestID, model.DecisionClearSession, hash,
			fmt.Sprintf(`{"version":%d,"scope":%q,"state":%q}`, version, scope, model.WorkerSessionClearing), version)
	})
	if err != nil {
		return nil, err
	}
	// 文件操作在事务之外；失败记 failed 与脱敏原因，快照展示重试入口。
	delErr := s.removeSessionDir(agentID, scope)
	if err := s.finalizeSessionClear(ctx, agentID, scope, affected, delErr); err != nil {
		return nil, err
	}
	for _, id := range affected {
		s.notify(id)
	}
	return s.executionSnapshot(ctx, taskID)
}

// finalizeSessionClear 在文件删除之后提交墓碑（成功 cleared / 失败 failed），更新受影响任务的版本并通知。
func (s *Scheduler) finalizeSessionClear(ctx context.Context, agentID int64, scope string, affected []int64, delErr error) error {
	return s.store.InTx(ctx, func(tx *sql.Tx) error {
		sess, err := s.store.GetWorkerSessionTx(ctx, tx, agentID, scope)
		if err != nil || sess == nil {
			return err
		}
		now := s.clock.Now()
		summary := ""
		if delErr != nil {
			sess.State, sess.FailReason, sess.ClearedAt = model.WorkerSessionFailed, clipBytes(model.MaskKeyInText(delErr.Error()), 500), 0
			summary = "会话清除失败（" + sess.FailReason + "），可用新请求号重试"
		} else {
			sess.State, sess.FailReason, sess.ClearedAt = model.WorkerSessionCleared, "", now
			summary = "会话已清除，旧会话不能再续接"
		}
		if err := s.store.SaveWorkerSessionTx(ctx, tx, sess); err != nil {
			return err
		}
		for _, id := range affected {
			if _, err := s.store.BumpWorkerVersionTx(ctx, tx, id); err != nil {
				return err
			}
			if _, err := s.store.AppendWorkerEventTx(ctx, tx, &model.WorkerEvent{
				TaskID: id, Kind: model.WorkerEventSession, Summary: summary,
				Refs: fmt.Sprintf(`{"scope":%q,"action":%q,"state":%q}`, scope, model.DecisionClearSession, sess.State),
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func validScopeID(scope string) bool {
	if scope == "" || len(scope) > 128 {
		return false
	}
	for _, c := range scope {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// removeSessionDir 删除数据根下该 agent 的指定 scope 目录。只信任重新拼出的路径，逐段拒绝链接与重解析点。
func (s *Scheduler) removeSessionDir(agentID int64, scope string) error {
	if !validScopeID(scope) {
		return errors.New("会话目录名不合规")
	}
	if s.opts.DataDir == "" {
		return errors.New("数据根未配置，无法定位会话目录")
	}
	dataDir, err := filepath.Abs(s.opts.DataDir)
	if err != nil {
		return err
	}
	root := filepath.Join(dataDir, "agents", "openworker")
	target := filepath.Join(root, strconv.FormatInt(agentID, 10), scope)
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return errors.New("会话目录越界")
	}
	// 逐段核对：数据根、agents/openworker、agent 目录与 scope 目录本身都不能是链接或重解析点。
	checked := []string{dataDir, filepath.Join(dataDir, "agents"), root, filepath.Join(root, strconv.FormatInt(agentID, 10)), target}
	for _, p := range checked {
		fi, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			return nil // 已经不在了：视为已删除
		}
		if err != nil {
			return err
		}
		reparse, err := workertools.IsReparse(p)
		if err != nil {
			return err
		}
		if reparse {
			return errors.New("会话目录路径含链接或重解析点，拒绝删除")
		}
		if !fi.IsDir() {
			return errors.New("会话目录路径不是目录")
		}
	}
	if err := os.RemoveAll(target); err != nil {
		return err
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return errors.New("删除后会话目录仍然存在")
		}
		return err
	}
	return nil
}

// ---- 留存维护（保留期循环与重启恢复调用） ----

// SweepWorkerSessions 重新检查全部会话引用的保护状态，到期自动清理，并恢复中断的清除（T510 数据模型 3.2）。
// 自动清理与显式清除共用同一归属核验与状态转换；失败的清除不自动重试，留给使用者。
func (s *Scheduler) SweepWorkerSessions(ctx context.Context) {
	now := s.clock.Now()
	retentionMS, err := s.store.RetentionMS(ctx)
	if err != nil {
		slogErr("读取保留期失败", "err", err)
		return
	}
	scopes, err := s.store.WorkerSessionScopes(ctx)
	if err != nil {
		slogErr("列出会话作用域失败", "err", err)
		return
	}
	for _, sc := range scopes {
		var due bool
		var affected []int64
		err := s.store.InTx(ctx, func(tx *sql.Tx) error {
			prot, _, sess, err := s.store.SyncWorkerSessionTx(ctx, tx, sc.AgentID, sc.ScopeID, now)
			if err != nil || prot || sess == nil {
				return err
			}
			if sess.State != model.WorkerSessionRetained || sess.ReleasedAt == 0 || now < sess.ReleasedAt+retentionMS {
				return nil
			}
			affected, err = s.store.WorkerSessionTaskIDsTx(ctx, tx, sc.AgentID, sc.ScopeID)
			if err != nil {
				return err
			}
			sess.State, sess.FailReason, sess.ClearRequestedAt, sess.ClearedAt, sess.RequestID = model.WorkerSessionClearing, "", now, 0, "auto"
			if err := s.store.SaveWorkerSessionTx(ctx, tx, sess); err != nil {
				return err
			}
			for _, id := range affected {
				if _, err := s.store.BumpWorkerVersionTx(ctx, tx, id); err != nil {
					return err
				}
				if _, err := s.store.AppendWorkerEventTx(ctx, tx, &model.WorkerEvent{
					TaskID: id, Kind: model.WorkerEventSession, Summary: "私有会话已过保留期，开始自动清理",
					Refs: fmt.Sprintf(`{"scope":%q,"action":"auto_clear"}`, sc.ScopeID),
				}); err != nil {
					return err
				}
			}
			due = true
			return nil
		})
		if err != nil {
			slogErr("同步会话留存状态失败", "scope", sc.ScopeID, "err", err)
			continue
		}
		if due {
			s.finishAutoClear(ctx, sc.AgentID, sc.ScopeID, affected)
		}
	}
	// 恢复中断的清除：「登记后未删」与「已删未记完成」两种窗口都走同一条路径。
	clearing, err := s.store.WorkerSessionsByState(ctx, model.WorkerSessionClearing)
	if err != nil {
		slogErr("列出清除中的会话失败", "err", err)
		return
	}
	for _, sess := range clearing {
		key := strconv.FormatInt(sess.AgentID, 10) + "\x00" + sess.ScopeID
		s.clearingMu.Lock()
		inFlight := s.clearing[key]
		s.clearingMu.Unlock()
		if inFlight {
			// 本进程里刚受理的显式清除正在删文件，由受理方收尾；这里只恢复遗留的（含重启后）。
			continue
		}
		affected, err := s.store.WorkerSessionTaskIDs(ctx, sess.AgentID, sess.ScopeID)
		if err != nil {
			continue
		}
		s.finishAutoClear(ctx, sess.AgentID, sess.ScopeID, affected)
	}
}

// finishAutoClear 在事务外删除自动清理的会话目录并提交墓碑或失败状态。
func (s *Scheduler) finishAutoClear(ctx context.Context, agentID int64, scope string, affected []int64) {
	delErr := s.removeSessionDir(agentID, scope)
	if err := s.finalizeSessionClear(ctx, agentID, scope, affected, delErr); err != nil {
		slogErr("提交会话清除结果失败", "scope", scope, "err", err)
		return
	}
	for _, id := range affected {
		s.notify(id)
	}
}

// ---- 快照拼装（T510 契约第 3 节） ----

// snapshotBase 是一次读事务里取到的全部业务事实（文件核验在事务外做）。
type snapshotBase struct {
	task     *model.Task
	wt       *model.WorkerTask
	binding  *model.WorkerBinding
	prof     *model.AgentProfile
	ixs      []*model.WorkerInteraction
	receipts []model.ExecutionReceipt
	session  *model.ExecutionSession
	// T511：当前轮次的冻结资料范围（未启用为 nil）、授权行与跨轮动作。
	ctxPolicy *model.ContextPolicy
	ctxRows   []store.ContextAttachmentRow
	actions   []*model.WorkerAction
	sig       string
}

func snapshotSignature(task *model.Task, wt *model.WorkerTask, b *model.WorkerBinding) string {
	gen := -1
	if b.WaitingGeneration != nil {
		gen = *b.WaitingGeneration
	}
	return fmt.Sprintf("%d:%d:%d:%s:%d:%s:%d:%d:%s", wt.ExecutionRound, wt.Version, b.UpdatedAt, b.SessionID, gen,
		b.WaitReason, b.PolicyVersion, b.Cursor, task.State)
}

// readSnapshotBase 在一个事务里读取快照的数据库事实并同步会话留存状态。任务没有受管绑定时返回 nil。
func (s *Scheduler) readSnapshotBase(ctx context.Context, taskID int64, now, retentionMS int64) (*snapshotBase, error) {
	var base *snapshotBase
	err := s.store.InTx(ctx, func(tx *sql.Tx) error {
		task, err := s.store.GetTaskTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		wt, err := s.store.GetWorkerTaskTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if wt == nil {
			wt = &model.WorkerTask{ExecutionRound: 1, Version: 1}
		}
		b, err := s.store.GetWorkerBindingTx(ctx, tx, taskID, wt.ExecutionRound)
		if err != nil || b == nil {
			return err
		}
		base = &snapshotBase{task: task, wt: wt, binding: b}
		if task.AgentID != nil {
			if pr, err := s.store.GetAgentTx(ctx, tx, *task.AgentID); err == nil {
				base.prof = pr
			}
		}
		// 会话留存：每次读快照同步一下保护状态，保护解除后记下 released_at。
		var prot bool
		var reason string
		var sess *model.WorkerSession
		if b.HasSession && b.SessionID != "" && b.ScopeID != "" {
			if aid := sessionAgentID(task, b); aid != 0 {
				prot, reason, sess, err = s.store.SyncWorkerSessionTx(ctx, tx, aid, b.ScopeID, now)
				if err != nil {
					return err
				}
			}
		}
		base.session = sessionView(task, b, prot, reason, sess, now, retentionMS)
		if task.State == model.TaskPaused && b.Waiting() {
			if base.ixs, err = s.store.ListWorkerInteractionsTx(ctx, tx, taskID, wt.ExecutionRound, model.InteractSuspend); err != nil {
				return err
			}
		}
		actions, err := s.store.ListWorkerTaskActionsTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		base.actions = actions
		base.receipts = buildReceipts(actions)
		if strings.TrimSpace(b.ContextPolicy) != "" {
			if cp, perr := model.ParseContextPolicy(b.ContextPolicy); perr == nil && cp.Enabled() {
				base.ctxPolicy = cp
				rows, rerr := s.store.GetWorkerContextAttachmentsTx(ctx, tx, taskID, wt.ExecutionRound, false)
				if rerr != nil {
					return rerr
				}
				base.ctxRows = rows
			}
		}
		base.sig = snapshotSignature(task, base.wt, b)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return base, nil
}

func buildReceipts(actions []*model.WorkerAction) []model.ExecutionReceipt {
	out := []model.ExecutionReceipt{}
	for _, a := range actions {
		if !a.WriteAction() && a.Tool != workertools.ToolCheck {
			continue
		}
		r := model.ExecutionReceipt{
			Round: a.ExecutionRound, RunID: a.RunID, Tool: a.Tool, Target: a.Target, Status: a.Status,
			ResultCode: a.ResultCode, Summary: model.MaskKeyInText(a.ResultSummary), Diff: a.Diff,
		}
		if a.WriteAction() {
			r.Change, r.Before, r.After = a.Change, a.BeforeDigest, a.AfterDigest
		}
		out = append(out, r)
	}
	return out
}

// executionSnapshot 读出任务此刻的执行快照（契约 12.1、T510 契约第 3 节）。数据库事实来自同一读事务，
// 文件核验在事务外完成；期间若版本或绑定变化则重新取数。
func (s *Scheduler) executionSnapshot(ctx context.Context, taskID int64) (*model.ExecutionSnapshot, error) {
	retentionMS, err := s.store.RetentionMS(ctx)
	if err != nil {
		retentionMS = 30 * model.DayMS
	}
	for attempt := 0; attempt < 3; attempt++ {
		now := s.clock.Now()
		base, err := s.readSnapshotBase(ctx, taskID, now, retentionMS)
		if err != nil {
			return nil, err
		}
		if base == nil {
			return nil, nil
		}
		snap := s.snapshotFromBase(ctx, base)
		// 文件核验（必交物、核对现场）：事务之外。
		if base.binding.BaselineAt != 0 {
			items, aerr := s.executionArtifacts(ctx, base.task, base.binding)
			if aerr != nil {
				items = []model.ExecutionArtifact{}
				if snap.Policy != nil {
					for _, rf := range snap.Policy.RequiredFiles {
						items = append(items, model.ExecutionArtifact{Path: rf.Path, Change: rf.Change, Source: "none", Status: "changed"})
					}
				}
			}
			s.annotateDelivery(ctx, base.task.ID, items)
			snap.Artifacts = items
		}
		if base.task.State == model.TaskPaused && base.binding.Waiting() {
			if err := s.fillPending(ctx, snap, base); err != nil {
				return nil, err
			}
		}
		// 核对校验：版本、轮次或绑定在文件核验期间有没有变化。
		unchanged, err := s.snapshotUnchanged(ctx, taskID, base.sig)
		if err != nil {
			return nil, err
		}
		if unchanged {
			return snap, nil
		}
	}
	// 连续变化时返回最后一次读到的数据库事实（文件结果来自同一次尝试）。
	now := s.clock.Now()
	base, err := s.readSnapshotBase(ctx, taskID, now, retentionMS)
	if err != nil || base == nil {
		return nil, err
	}
	snap := s.snapshotFromBase(ctx, base)
	if base.binding.BaselineAt != 0 {
		items, _ := s.executionArtifacts(ctx, base.task, base.binding)
		s.annotateDelivery(ctx, base.task.ID, items)
		snap.Artifacts = items
	}
	if base.task.State == model.TaskPaused && base.binding.Waiting() {
		if err := s.fillPending(ctx, snap, base); err != nil {
			return nil, err
		}
	}
	return snap, nil
}

func (s *Scheduler) snapshotFromBase(ctx context.Context, base *snapshotBase) *model.ExecutionSnapshot {
	task, wt, b := base.task, base.wt, base.binding
	snap := &model.ExecutionSnapshot{
		Round: wt.ExecutionRound, Version: wt.Version, PolicyDigest: b.PolicyDigest, PolicyVersion: b.PolicyVersion,
		WaitReason: b.WaitReason, Pending: []model.ExecutionPending{}, Artifacts: []model.ExecutionArtifact{},
		Receipts: base.receipts, Session: base.session, LastSeq: wt.LastSeq, MinAfter: wt.MinAfter,
		Budget: model.ExecutionBudget{
			Limit:     model.BudgetVec{Model: b.BudgetModel, Tool: b.BudgetTool, Debug: b.BudgetDebug},
			Used:      model.BudgetVec{Model: b.UsedModel, Tool: b.UsedTool, Debug: b.UsedDebug},
			Remaining: b.BudgetLeft(), Attempt: b.Attempt, ActiveMs: b.ActiveMs,
		},
	}
	if snap.Receipts == nil {
		snap.Receipts = []model.ExecutionReceipt{}
	}
	if json.Valid([]byte(b.Baseline)) {
		snap.Baseline = json.RawMessage(b.Baseline)
	}
	if p, err := workertools.ParsePolicy(b.Policy); err == nil {
		snap.Policy = &p
	}
	if base.prof != nil {
		snap.Budget.MaxRunMs = base.prof.MaxRunMS
	}
	// T511：资料范围与跨轮回执（文件与文档可用性在事务外核对，不回显旧正文）。
	preview, receipts := s.contextSnapshot(ctx, base)
	snap.Context = preview
	snap.ContextReceipts = receipts
	_ = task
	return snap
}

// annotateDelivery 给 artifacts 补外部交付与沿用项的来源（T510 契约第 3 节）：不凭文件存在推断写入成功。
func (s *Scheduler) annotateDelivery(ctx context.Context, taskID int64, items []model.ExecutionArtifact) {
	acc, err := s.store.Acceptance(ctx, taskID)
	if err == nil && acc != nil {
		for i := range items {
			if items[i].Source == "external" {
				items[i].DeliverySource = "external"
			} else if items[i].Source == "engine" {
				items[i].DeliverySource = "engine"
			} else if items[i].Source == "carried" {
				if items[i].FromSource != "" {
					items[i].DeliverySource = items[i].FromSource
				} else if acc.DeliverySource != "" {
					items[i].DeliverySource = acc.DeliverySource
				}
			}
		}
		return
	}
	for i := range items {
		switch items[i].Source {
		case "external":
			items[i].DeliverySource = "external"
		case "engine":
			items[i].DeliverySource = "engine"
		}
	}
}

// fillPending 按等待细因填充待办列表（契约 12.1）。
func (s *Scheduler) fillPending(ctx context.Context, snap *model.ExecutionSnapshot, base *snapshotBase) error {
	task, b, ixs := base.task, base.binding, base.ixs
	switch b.WaitReason {
	case model.WaitApproval, model.WaitQuestion:
		for _, ix := range ixs {
			if ix.ExpireReason == "" && (ix.Kind == "approval" || ix.Kind == "question") {
				snap.Pending = append(snap.Pending, pendingOf(ix, b))
			}
		}
	case model.WaitBudget:
		left := b.BudgetLeft()
		bv := snap.Budget
		snap.Pending = append(snap.Pending, model.ExecutionPending{
			InteractionID: model.PendingIDBudget, Kind: model.PendingIDBudget, Actions: []string{model.DecisionExtendBudget},
			Budget: &bv, Summary: fmt.Sprintf("预算已用完（还剩 模型 %d、工具 %d、调试 %d）：追加一份可继续", left.Model, left.Tool, left.Debug),
		})
	case model.WaitReconcile:
		if base.prof != nil {
			scene, err := s.reconcileState(ctx, task, base.prof, b, snap.Round)
			if err != nil {
				return err
			}
			p := model.ExecutionPending{
				InteractionID: model.PendingIDReconcile, Kind: model.PendingIDReconcile, Actions: []string{model.DecisionReconcile},
				ExpectedDigest: scene.digest, Items: scene.items, ActiveLowerBound: scene.lower,
				Resolutions: []string{model.ResolutionReplan}, Summary: fmt.Sprintf("有 %d 项动作需要核对", len(scene.items)),
			}
			if scene.keepOK {
				p.Resolutions = []string{model.ResolutionKeep, model.ResolutionReplan}
			} else {
				p.Summary += "（" + scene.keepWhy + "）"
			}
			snap.Pending = append(snap.Pending, p)
		}
	case model.WaitSafety:
		code := ""
		for _, ix := range ixs {
			if ix.Kind == "safety" {
				code = ix.Preview
			}
		}
		snap.Pending = append(snap.Pending, model.ExecutionPending{
			InteractionID: model.PendingIDSafety, Kind: model.PendingIDSafety, Actions: []string{model.DecisionReconcile},
			ExpectedDigest: model.SafetyDigest(code), Code: code, Summary: "引擎的安全检查不可用（" + code + "）",
		})
	}
	return nil
}

// snapshotUnchanged 核对文件核验期间版本、轮次与绑定有没有变化。
func (s *Scheduler) snapshotUnchanged(ctx context.Context, taskID int64, sig string) (bool, error) {
	changed := false
	err := s.store.InTx(ctx, func(tx *sql.Tx) error {
		task, err := s.store.GetTaskTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		wt, err := s.store.GetWorkerTaskTx(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if wt == nil {
			changed = true
			return nil
		}
		b, err := s.store.GetWorkerBindingTx(ctx, tx, taskID, wt.ExecutionRound)
		if err != nil {
			return err
		}
		if b == nil {
			changed = true
			return nil
		}
		changed = snapshotSignature(task, wt, b) != sig
		return nil
	})
	return !changed, err
}
