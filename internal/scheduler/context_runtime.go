package scheduler

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workerproto"
	"tgw/internal/workertools"
)

// T511 资料工具的 TGW 一侧（contracts/t511.md 第 3、4 节）：
// 授权的冻结表示、工具组合、审批判定、附件读取与检索执行、进程内重放、回执与可用性。

// contextAuth 是一轮冻结的资料授权在内存里的表示：策略原文与摘要、策略对象、未撤销的附件行。
type contextAuth struct {
	policyJSON  string
	digest      string
	policy      model.ContextPolicy
	attachments map[int64]store.ContextAttachmentRow
}

// buildContextAuth 从绑定与未撤销的授权行构造授权；核对策略元数据与逐项记录一致（数据模型 5.1）。
func (s *Scheduler) buildContextAuth(b *model.WorkerBinding, rows []store.ContextAttachmentRow) (*contextAuth, error) {
	if b == nil || strings.TrimSpace(b.ContextPolicy) == "" {
		return nil, nil
	}
	p, err := model.ParseContextPolicy(b.ContextPolicy)
	if err != nil || p == nil {
		if err == nil {
			err = errors.New("资料授权为空")
		}
		return nil, err
	}
	byID := map[int64]store.ContextAttachmentRow{}
	for _, r := range rows {
		if r.RevokedAt != 0 {
			continue
		}
		byID[r.AttachmentID] = r
	}
	if len(byID) != len(p.Attachments) {
		return nil, errors.New("资料授权的附件元数据与逐项记录不符")
	}
	for _, a := range p.Attachments {
		r, ok := byID[a.ID]
		if !ok || r.Name != a.Name || r.Size != a.Size || r.Version != a.Version || r.CacheRoot == "" || r.RelPath == "" {
			return nil, errors.New("资料授权的附件元数据与逐项记录不符")
		}
	}
	// 读取一律从「当前缓存根」按登记的相对路径打开（t511 第 3.1 节）；行里冻结的缓存根只作记录。
	if cur := s.contextCacheRoot(); cur != "" {
		for id, r := range byID {
			r.CacheRoot = cur
			byID[id] = r
		}
	}
	return &contextAuth{policyJSON: b.ContextPolicy, digest: b.ContextDigest, policy: *p, attachments: byID}, nil
}

// contextCacheRoot 是此刻的附件缓存根（.tmp）；工作区布局不可用时返回空串，表示沿用行里冻结的根。
func (s *Scheduler) contextCacheRoot() string {
	if s == nil || s.opts.Layout == nil {
		return ""
	}
	abs, err := filepath.Abs(s.opts.Layout.CurrentTmpDir())
	if err != nil {
		return ""
	}
	return abs
}

// loadContextAuth 读任务当前轮次的资料授权（没有或为空返回 nil, nil）。
func (s *Scheduler) loadContextAuth(ctx context.Context, tx *sql.Tx, taskID int64, round int) (*contextAuth, error) {
	b, err := s.store.GetWorkerBindingTx(ctx, tx, taskID, round)
	if err != nil || b == nil {
		return nil, err
	}
	rows, err := s.store.GetWorkerContextAttachmentsTx(ctx, tx, taskID, round, false)
	if err != nil {
		return nil, err
	}
	return s.buildContextAuth(b, rows)
}

// allows 报告一项资料工具调用是否在本轮授权的范围内。
func (a *contextAuth) allows(c *workertools.Call) bool {
	if a == nil || c == nil {
		return false
	}
	switch c.Kind {
	case "context_attachment":
		_, ok := a.attachments[c.AttachmentID]
		return ok
	case "context_search":
		return a.policy.Knowledge.Enabled
	}
	return false
}

// contextToolsFor 是这次启动的 start.tools：六个 project 别名，按授权依次追加资料别名。
func contextToolsFor(auth *contextAuth) []string {
	out := append([]string{}, workertools.Aliases...)
	if auth == nil {
		return out
	}
	if len(auth.attachments) > 0 {
		out = append(out, workertools.ToolContextAttachment)
	}
	if auth.policy.Knowledge.Enabled {
		out = append(out, workertools.ToolContextSearch)
	}
	return out
}

// contextAuthStillValid 在送回结果前复核当前轮次、代次、授权版本与逐项授权（t511 第 3 节）。
func (s *Scheduler) contextAuthStillValid(ctx context.Context, m *managedRun, auth *contextAuth, c *workertools.Call) (bool, string) {
	if auth == nil {
		return false, "没有资料授权"
	}
	wt, err := s.store.GetWorkerTaskTx(ctx, nil, m.taskID)
	if err != nil || wt == nil || wt.ExecutionRound != m.round {
		return false, "任务轮次已变化，资料授权失效"
	}
	b, err := s.store.GetWorkerBindingTx(ctx, nil, m.taskID, m.round)
	if err != nil || b == nil {
		return false, "资料授权不可读"
	}
	if b.PolicyVersion != m.policyVersion || b.ContextDigest != auth.digest || b.ContextPolicy != auth.policyJSON {
		return false, "资料授权已变更或撤销"
	}
	rows, err := s.store.GetWorkerContextAttachmentsTx(ctx, nil, m.taskID, m.round, false)
	if err != nil {
		return false, "资料授权无法复核"
	}
	fresh, err := s.buildContextAuth(b, rows)
	if err != nil {
		return false, "资料授权无法复核"
	}
	if !fresh.allows(c) {
		return false, "资料授权已变更或撤销"
	}
	return true, ""
}

// decideContextTool 的处理：资料工具只有「授权内自动允许」与「硬拒绝」两种（t511 第 3 节），
// 不落到等人决定；未授权不暴露资料是否存在。
func (m *managedRun) decideContextTool(s *Scheduler, f workerproto.Frame, b *workerproto.InteractionBody) bool {
	v := workertools.Verdict{Tool: b.Tool}
	var c *workertools.Call
	if raw, err := json.Marshal(b.Args); err == nil {
		if parsed, fail := workertools.ParseArgs(b.Tool, raw); fail == nil {
			c = parsed
		}
	}
	if c == nil {
		v.Decision, v.Code, v.Reason = workertools.Hard, workertools.CodeDenied, "参数不符合资料工具的结构"
	} else {
		v.Kind, v.Target, v.ArgsDigest = c.Kind, c.Target, c.Digest
		if m.contextAuth != nil && m.contextAuth.allows(c) {
			v.Decision = workertools.Auto
		} else {
			v.Decision, v.Code, v.Reason = workertools.Hard, workertools.CodeDenied, "没有该项资料授权"
		}
	}
	action := workerproto.ActionDeny
	if v.Decision == workertools.Auto {
		action = workerproto.ActionApproveOnce
	}
	ix, err := s.persistInteraction(m, b, &v, action)
	if err != nil {
		m.fail(fmt.Errorf("持久化资料工具的决定失败：%v", err))
		return false
	}
	if err := s.recordEventTx(m, model.WorkerEventDecision, decisionSummary(b.Tool, v.Target, action, v.Reason), decisionRefs(ix, action)); err != nil {
		m.fail(fmt.Errorf("记录资料工具的决定失败：%v", err))
		return false
	}
	_ = m.sendDecisionWith(f.Seq, b, action, ix.AuthorizationID)
	return false
}

// executeContextTool 是一次新的资料工具调用：预扣工具预算 → 登记意图并消费授权 → 执行 → 复核授权 → 回执与回包。
func (m *managedRun) executeContextTool(s *Scheduler, rt *runningTask, f workerproto.Frame, b *workerproto.ToolRequestBody, ix *model.WorkerInteraction, c *workertools.Call) bool {
	ctx := s.ctx()
	if m.contextAuth == nil || !m.contextAuth.allows(c) {
		return m.finishContextDenied(s, f, b, ix, c, workertools.Result{OK: false, Code: workertools.CodeDenied, Summary: "没有该项资料授权"})
	}
	key := store.ActionKey{ScopeID: m.scopeID, SessionID: b.SessionID, TurnID: b.TurnID, CallID: b.CallID}
	res, err := s.store.ReserveWorkerBudgetTx(ctx, nil, store.ReserveInput{
		TaskID: m.taskID, ExecutionRound: m.round, Kind: model.ReserveTool, OperationID: actionOperation(key),
		RunID: m.runID, Fingerprint: b.Tool + "\x00" + c.Digest, CostTool: 1,
	})
	if err != nil {
		m.fail(fmt.Errorf("%w：工具预扣失败：%v", workerproto.ErrProtocol, err))
		return false
	}
	if !res.Allowed {
		// 预算不足：不执行、不消费授权、之后模型请求以预算拒绝（与 project 工具同一规则）。
		m.reservesDenied++
		m.lastDenial = denyBudget
		m.budgetStop, m.budgetStopReason = true, res.Reason
		short := "工具预算不足，等待追加"
		if res.Reason == store.ReasonDebugBudget {
			short = "调试预算不足，等待追加"
		}
		return m.finishContextBudgetDenied(s, f, b, ix, c, short)
	}
	action := &model.WorkerAction{
		TaskID: m.taskID, ExecutionRound: m.round, ScopeID: key.ScopeID, SessionID: key.SessionID, TurnID: key.TurnID,
		CallID: key.CallID, InteractionID: ix.InteractionID, AuthorizationID: ix.AuthorizationID, RunID: m.runID,
		Generation: m.generation, Tool: b.Tool, ArgsDigest: c.Digest, PolicyVersion: m.policyVersion,
		Target: c.Target, Status: model.ActionRunning,
	}
	if err := s.store.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.store.InsertWorkerActionTx(ctx, tx, action); err != nil {
			return err
		}
		ix.Consumed = true
		return s.store.SaveWorkerInteractionTx(ctx, tx, ix)
	}); err != nil {
		m.fail(fmt.Errorf("%w：登记工具意图失败：%v", workerproto.ErrProtocol, err))
		return false
	}
	reqInfo := &model.ContextReceiptRequest{Limit: c.Limit}
	if c.Kind == "context_attachment" {
		reqInfo = &model.ContextReceiptRequest{AttachmentID: c.AttachmentID, Offset: c.Offset, Length: c.Length}
	}
	stored := model.ContextReceiptStored{PolicyDigest: m.contextAuth.digest, Request: reqInfo}
	var result workertools.Result
	var sources []model.ContextSource
	if c.Kind == "context_attachment" {
		row, ok := m.contextAuth.attachments[c.AttachmentID]
		if !ok {
			result = workertools.Result{OK: false, Code: workertools.CodeDenied, Summary: "没有该项资料授权"}
		} else {
			stored.Version = row.Version
			slice := workertools.ReadContextAttachment(workertools.AttachmentSource{
				ID: row.AttachmentID, Name: row.Name, Size: row.Size, Version: row.Version,
				CacheRoot: row.CacheRoot, RelPath: row.RelPath, FileIdentity: row.FileIdentity,
			}, c.Offset, c.Length)
			result = slice.Result
			if slice.Failure == nil {
				sources = []model.ContextSource{slice.Source}
			}
		}
	} else {
		out := m.contextSearch(s, m.contextAuth, c)
		stored.Mode, stored.Reranked, stored.Degraded, stored.Reason = out.Mode, out.Reranked, out.Degraded, out.Reason
		if out.Failure != "" {
			fail := workertools.ContextSearchFailure(workertools.ContextSearchOutput{Failure: out.Failure})
			result = workertools.ContextFailureResult(fail)
		} else {
			result, sources = workertools.PackContextSearch(out)
			if data, ok := result.Data.(map[string]any); ok {
				if tr, _ := data["truncated"].(bool); tr {
					stored.Truncated = true
				}
			}
		}
	}
	stored.Sources = sources
	action.ContextReceipt = model.ContextReceiptJSON(stored)
	if m.stopReason() != "" {
		// 调度器已要求停止：记录中止结论，不回结果（回合随 cancel 被丢弃）。
		action.Status = model.ActionFailed
		action.ResultCode, action.ResultSummary = workertools.CodeInterrupted, "执行被中止"
		m.saveContextNoReply(s, action, b, ix, result)
		return false
	}
	if okAuth, why := s.contextAuthStillValid(ctx, m, m.contextAuth, c); !okAuth {
		action.Status, action.ResultCode, action.ResultSummary = model.ActionFailed, workertools.CodeDenied, clipBytes(why, 200)
		result = workertools.Result{OK: false, Code: workertools.CodeDenied, Summary: why}
		return m.finishContextTool(s, f, b, ix, c, action, result)
	}
	if result.OK {
		action.Status, action.ResultCode, action.ResultSummary = model.ActionConfirmed, result.Code, clipBytes(result.Summary, 200)
	} else {
		action.Status, action.ResultCode, action.ResultSummary = model.ActionFailed, result.Code, clipBytes(result.Summary, 200)
	}
	ok := m.finishContextTool(s, f, b, ix, c, action, result)
	if ok && result.OK {
		m.contextCache[actionKeyText(action)] = toolResult(result)
	}
	return ok
}

// finishContextDenied 记一条执行前就拒绝的调用（授权不在范围内）：不消费授权、不扣预算、回声明失败。
func (m *managedRun) finishContextDenied(s *Scheduler, f workerproto.Frame, b *workerproto.ToolRequestBody, ix *model.WorkerInteraction, c *workertools.Call, result workertools.Result) bool {
	ctx := s.ctx()
	key := store.ActionKey{ScopeID: m.scopeID, SessionID: b.SessionID, TurnID: b.TurnID, CallID: b.CallID}
	action := &model.WorkerAction{
		TaskID: m.taskID, ExecutionRound: m.round, ScopeID: key.ScopeID, SessionID: key.SessionID, TurnID: key.TurnID,
		CallID: key.CallID, InteractionID: ix.InteractionID, AuthorizationID: ix.AuthorizationID, RunID: m.runID,
		Generation: m.generation, Tool: b.Tool, ArgsDigest: c.Digest, PolicyVersion: m.policyVersion,
		Target: c.Target, Status: model.ActionDenied, ResultCode: result.Code, ResultSummary: clipBytes(result.Summary, 200),
	}
	out := workertools.Outcome{Result: result, Status: model.ActionDenied}
	if err := s.store.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.store.InsertWorkerActionTx(ctx, tx, action); err != nil {
			return err
		}
		ix.Consumed = true
		if err := s.store.SaveWorkerInteractionTx(ctx, tx, ix); err != nil {
			return err
		}
		_, err := s.store.AppendWorkerEventTx(ctx, tx, &model.WorkerEvent{
			TaskID: m.taskID, ExecutionRound: m.round, RunID: m.runID, Kind: model.WorkerEventTool,
			Summary: clipBytes(model.MaskKeyInText(toolSummary(b.Tool, c.Target, out)), managedEventLimit),
			Refs:    checkRefs(b, ix.InteractionID, out, c.Target),
		})
		return err
	}); err != nil {
		m.fail(fmt.Errorf("%w：写工具回执失败：%v", workerproto.ErrProtocol, err))
		return false
	}
	return m.send(workerproto.TypeToolResult, &workerproto.ToolResultBody{
		ReplyTo: f.Seq, RequestID: b.RequestID, CallID: b.CallID, TurnID: b.TurnID, Result: toolResult(result),
	}) == nil
}

// finishContextBudgetDenied 处理工具预算不足：授权作废不消费，记 denied 动作，回声明失败。
func (m *managedRun) finishContextBudgetDenied(s *Scheduler, f workerproto.Frame, b *workerproto.ToolRequestBody, ix *model.WorkerInteraction, c *workertools.Call, summary string) bool {
	ctx := s.ctx()
	key := store.ActionKey{ScopeID: m.scopeID, SessionID: b.SessionID, TurnID: b.TurnID, CallID: b.CallID}
	result := workertools.Result{OK: false, Code: workertools.CodeDenied, Summary: summary}
	action := &model.WorkerAction{
		TaskID: m.taskID, ExecutionRound: m.round, ScopeID: key.ScopeID, SessionID: key.SessionID, TurnID: key.TurnID,
		CallID: key.CallID, InteractionID: ix.InteractionID, AuthorizationID: ix.AuthorizationID, RunID: m.runID,
		Generation: m.generation, Tool: b.Tool, ArgsDigest: c.Digest, PolicyVersion: m.policyVersion,
		Target: c.Target, Status: model.ActionDenied, ResultCode: workertools.CodeDenied, ResultSummary: summary,
	}
	out := workertools.Outcome{Result: result, Status: model.ActionDenied}
	if err := s.store.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.store.InsertWorkerActionTx(ctx, tx, action); err != nil {
			return err
		}
		ix.ExpireReason = model.ExpireBudget
		if err := s.store.SaveWorkerInteractionTx(ctx, tx, ix); err != nil {
			return err
		}
		_, err := s.store.AppendWorkerEventTx(ctx, tx, &model.WorkerEvent{
			TaskID: m.taskID, ExecutionRound: m.round, RunID: m.runID, Kind: model.WorkerEventTool,
			Summary: clipBytes(model.MaskKeyInText(toolSummary(b.Tool, c.Target, out)), managedEventLimit),
			Refs:    checkRefs(b, ix.InteractionID, out, c.Target),
		})
		return err
	}); err != nil {
		m.fail(fmt.Errorf("%w：写工具回执失败：%v", workerproto.ErrProtocol, err))
		return false
	}
	return m.send(workerproto.TypeToolResult, &workerproto.ToolResultBody{
		ReplyTo: f.Seq, RequestID: b.RequestID, CallID: b.CallID, TurnID: b.TurnID, Result: toolResult(result),
	}) == nil
}

// finishContextTool 在一个事务里保存动作与回执、写工具事件，再回 tool.result。
func (m *managedRun) finishContextTool(s *Scheduler, f workerproto.Frame, b *workerproto.ToolRequestBody, ix *model.WorkerInteraction, c *workertools.Call, action *model.WorkerAction, result workertools.Result) bool {
	ctx := s.ctx()
	out := workertools.Outcome{Result: result, Status: action.Status}
	if err := s.store.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.store.SaveWorkerActionTx(ctx, tx, action); err != nil {
			return err
		}
		_, err := s.store.AppendWorkerEventTx(ctx, tx, &model.WorkerEvent{
			TaskID: m.taskID, ExecutionRound: m.round, RunID: m.runID, Kind: model.WorkerEventTool,
			Summary: clipBytes(model.MaskKeyInText(toolSummary(b.Tool, c.Target, out)), managedEventLimit),
			Refs:    checkRefs(b, ix.InteractionID, out, c.Target),
		})
		return err
	}); err != nil {
		m.fail(fmt.Errorf("%w：写工具回执失败：%v", workerproto.ErrProtocol, err))
		return false
	}
	return m.send(workerproto.TypeToolResult, &workerproto.ToolResultBody{
		ReplyTo: f.Seq, RequestID: b.RequestID, CallID: b.CallID, TurnID: b.TurnID, Result: toolResult(result),
	}) == nil
}

// saveContextNoReply 在调度器已要求停止时保存动作结论与事件，不回 tool.result。
func (m *managedRun) saveContextNoReply(s *Scheduler, action *model.WorkerAction, b *workerproto.ToolRequestBody, ix *model.WorkerInteraction, result workertools.Result) {
	ctx := s.ctx()
	out := workertools.Outcome{Result: result, Status: action.Status}
	_ = s.store.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.store.SaveWorkerActionTx(ctx, tx, action); err != nil {
			return err
		}
		_, err := s.store.AppendWorkerEventTx(ctx, tx, &model.WorkerEvent{
			TaskID: m.taskID, ExecutionRound: m.round, RunID: m.runID, Kind: model.WorkerEventTool,
			Summary: clipBytes(model.MaskKeyInText(toolSummary(b.Tool, action.Target, out)), managedEventLimit),
			Refs:    checkRefs(b, ix.InteractionID, out, action.Target),
		})
		return err
	})
}

// replayContextTool 处理同一调用键的资料工具重放（数据模型 5.1 第 4 条）：
//   - 已存的拒绝与声明失败直接回存好的结论（不触发外部请求、不重新预扣）；
//   - 成功的调用只在本次进程内仍有原结果、且身份/授权/来源版本均仍有效时复用原结果；
//   - 进程丢失、原结果不可证或来源已变时停下核对（协议错误），绝不重发检索或补造正文。
func (m *managedRun) replayContextTool(s *Scheduler, rt *runningTask, f workerproto.Frame, b *workerproto.ToolRequestBody, prior *model.WorkerAction, c *workertools.Call) bool {
	reply := func(r workerproto.ToolResult) bool {
		return m.send(workerproto.TypeToolResult, &workerproto.ToolResultBody{
			ReplyTo: f.Seq, RequestID: b.RequestID, CallID: b.CallID, TurnID: b.TurnID, Result: r,
		}) == nil
	}
	if prior.Status == model.ActionDenied {
		code := prior.ResultCode
		if code == "" {
			code = workertools.CodeDenied
		}
		return reply(workerproto.ToolResult{OK: false, Code: code, Summary: prior.ResultSummary})
	}
	if prior.Status == model.ActionFailed {
		code := prior.ResultCode
		if code == "" {
			code = workertools.CodeIO
		}
		return reply(workerproto.ToolResult{OK: false, Code: code, Summary: prior.ResultSummary})
	}
	if prior.Status != model.ActionConfirmed {
		m.fail(fmt.Errorf("%w：资料工具的原动作状态是 %s，无法证明结果", workerproto.ErrProtocol, prior.Status))
		return false
	}
	cached, ok := m.contextCache[actionKeyText(prior)]
	if !ok {
		m.fail(fmt.Errorf("%w：资料工具重放无法证明原结果（当前进程没有原结果）", workerproto.ErrProtocol))
		return false
	}
	if okAuth, why := s.contextAuthStillValid(s.ctx(), m, m.contextAuth, c); !okAuth {
		m.fail(fmt.Errorf("%w：资料工具重放时%s", workerproto.ErrProtocol, why))
		return false
	}
	if why := m.contextSourceStillValid(s, prior, c); why != "" {
		m.fail(fmt.Errorf("%w：资料工具重放时%s，不能复用原结果", workerproto.ErrProtocol, why))
		return false
	}
	cached.Summary += "（重放已存回执）"
	return reply(cached)
}

// contextSourceStillValid 复核原结果的来源仍与冻结版本一致（附件整文件版本与身份；检索命中的文档版本与范围）。
func (m *managedRun) contextSourceStillValid(s *Scheduler, prior *model.WorkerAction, c *workertools.Call) string {
	auth := m.contextAuth
	if auth == nil {
		return "没有资料授权"
	}
	if c.Kind == "context_attachment" {
		row, ok := auth.attachments[c.AttachmentID]
		if !ok {
			return "附件授权已撤销"
		}
		version, _, identity, code, reason := workertools.SnapshotAttachment(row.CacheRoot, row.RelPath)
		if code != "" {
			return "原附件已不可用（" + reason + "）"
		}
		if version != row.Version || (row.FileIdentity != "" && identity != row.FileIdentity) {
			return "附件内容或身份已变化"
		}
		return ""
	}
	rec := model.ParseContextReceiptStored(prior.ContextReceipt)
	if rec == nil {
		return "缺少可核对的来源回执"
	}
	for _, src := range rec.Sources {
		if src.Scope == "" || src.DocID == 0 {
			continue
		}
		doc, err := s.store.GetRAGDocument(s.ctx(), src.DocID)
		if err != nil {
			return "原检索来源已不可读取"
		}
		switch src.Scope {
		case "project":
			if doc.ProjectID == nil || *doc.ProjectID != auth.policy.ProjectID {
				return "原检索来源已不属于本项目"
			}
		case "global":
			if doc.ProjectID != nil {
				return "原检索来源已不再是全局资料"
			}
		default:
			return "原检索来源的范围无法确认"
		}
		sum := sha256.Sum256([]byte(doc.Content))
		if hex.EncodeToString(sum[:]) != src.Version {
			return "原检索来源的内容已变化"
		}
	}
	return ""
}

// contextSearch 调用注入的检索接口：取消/停止信号传递到检索，迟到结果丢弃。
func (m *managedRun) contextSearch(s *Scheduler, auth *contextAuth, c *workertools.Call) model.ContextSearchResult {
	if s.opts.ContextRetriever == nil {
		return model.ContextSearchResult{Mode: "keyword", Failure: workertools.CodeIO}
	}
	ctx, cancel := context.WithCancel(s.ctx())
	defer cancel()
	done := make(chan struct{})
	go func() {
		select {
		case <-m.stopCh:
			cancel()
		case <-done:
		}
	}()
	defer close(done)
	res, err := s.opts.ContextRetriever.ContextSearch(ctx, model.ContextSearchRequest{
		ProjectID: auth.policy.ProjectID, ProjectUUID: auth.policy.ProjectUUID,
		Query: c.Query, Limit: c.Limit, Scopes: append([]string{}, model.ContextScopes...),
		EmbeddingFP: auth.policy.Knowledge.Embedding, RerankFP: auth.policy.Knowledge.Rerank,
	})
	if err != nil {
		if ctx.Err() != nil || m.stopReason() != "" {
			return model.ContextSearchResult{Mode: "keyword", Failure: workertools.CodeInterrupted}
		}
		return model.ContextSearchResult{Mode: "keyword", Failure: workertools.CodeIO}
	}
	if res.Failure == "" && m.stopReason() != "" {
		res.Failure = workertools.CodeInterrupted
	}
	if res.Mode == "" {
		res.Mode = "keyword"
	}
	return res
}

// ---- 快照里的资料范围与跨轮回执 ----

// contextSnapshot 生成详情里的 execution.context（当前可用范围）与 execution.contextReceipts（跨轮回执）。
// 文件与文档可用性核对在事务之外做；不回显旧正文。
func (s *Scheduler) contextSnapshot(ctx context.Context, base *snapshotBase) (*model.ContextPreview, []model.ContextReceipt) {
	receipts := []model.ContextReceipt{}
	empty := model.EmptyContextPreview()
	preview := empty
	if base.ctxPolicy != nil && base.ctxPolicy.Enabled() {
		var embedOrigin, embedModel, embedFP, rerankOrigin, rerankModel, rerankFP string
		if cfg, _, err := s.store.GetRAGModelConfig(ctx, model.RAGModelEmbedding); err == nil && cfg.Configured() {
			embedFP = model.ContextServiceFingerprint(cfg.BaseURL, cfg.Model)
			embedOrigin, embedModel = model.ContextServiceOrigin(cfg.BaseURL), strings.TrimSpace(cfg.Model)
		}
		if cfg, _, err := s.store.GetRAGModelConfig(ctx, model.RAGModelRerank); err == nil && cfg.Configured() {
			rerankFP = model.ContextServiceFingerprint(cfg.BaseURL, cfg.Model)
			rerankOrigin, rerankModel = model.ContextServiceOrigin(cfg.BaseURL), strings.TrimSpace(cfg.Model)
		}
		preview = base.ctxPolicy.Preview(embedOrigin, embedModel, embedFP, rerankOrigin, rerankModel, rerankFP)
	}
	for _, a := range base.actions {
		if !workertools.IsContextTool(a.Tool) {
			continue
		}
		cr := model.ContextReceipt{
			Round: a.ExecutionRound, RunID: a.RunID, Tool: a.Tool, Status: a.Status,
			ResultCode: a.ResultCode, Summary: model.MaskKeyInText(a.ResultSummary), Sources: []model.ContextSource{},
		}
		if rec := model.ParseContextReceiptStored(a.ContextReceipt); rec != nil {
			cr.Sources = append([]model.ContextSource{}, rec.Sources...)
			cr.Mode, cr.Reranked, cr.Degraded, cr.Reason, cr.Truncated = rec.Mode, rec.Reranked, rec.Degraded, rec.Reason, rec.Truncated
		}
		for i := range cr.Sources {
			cr.Sources[i].Availability = s.contextAvailability(ctx, base, &cr.Sources[i])
		}
		receipts = append(receipts, cr)
	}
	return &preview, receipts
}

// contextAvailability 核对一条历史来源此刻的可用性：仅对仍有权查看的来源做状态核对。
func (s *Scheduler) contextAvailability(ctx context.Context, base *snapshotBase, src *model.ContextSource) string {
	if src.Scope != "" || src.DocID != 0 {
		if base.ctxPolicy == nil || !base.ctxPolicy.Knowledge.Enabled {
			return model.SourceRevoked
		}
		doc, err := s.store.GetRAGDocument(ctx, src.DocID)
		if errors.Is(err, store.ErrNotFound) {
			return model.SourceMissing
		}
		if err != nil {
			return model.SourceUnknown
		}
		switch src.Scope {
		case "project":
			if doc.ProjectID == nil || *doc.ProjectID != base.ctxPolicy.ProjectID {
				return model.SourceRevoked
			}
		case "global":
			if doc.ProjectID != nil {
				return model.SourceRevoked
			}
		default:
			return model.SourceUnknown
		}
		sum := sha256.Sum256([]byte(doc.Content))
		if hex.EncodeToString(sum[:]) != src.Version {
			return model.SourceChanged
		}
		return model.SourceAvailable
	}
	if src.ID == 0 {
		return model.SourceUnknown
	}
	if base.ctxPolicy == nil || !policyHasAttachment(base.ctxPolicy, src.ID) {
		return model.SourceRevoked
	}
	var row *store.ContextAttachmentRow
	for i := range base.ctxRows {
		if base.ctxRows[i].AttachmentID == src.ID {
			row = &base.ctxRows[i]
			break
		}
	}
	if row == nil {
		return model.SourceRevoked
	}
	if src.Version != "" && row.Version != src.Version {
		return model.SourceRevoked
	}
	root := s.contextCacheRoot()
	if root == "" {
		root = row.CacheRoot
	}
	version, code := workertools.AttachmentVersion(root, row.RelPath)
	switch code {
	case "":
		if version == src.Version {
			return model.SourceAvailable
		}
		return model.SourceChanged
	case workertools.CodeMissing:
		return model.SourceMissing
	default:
		return model.SourceUnknown
	}
}

func policyHasAttachment(p *model.ContextPolicy, id int64) bool {
	if p == nil {
		return false
	}
	for _, a := range p.Attachments {
		if a.ID == id {
			return true
		}
	}
	return false
}
