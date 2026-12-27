package scheduler

// 应用工具的 TGW 一侧（契约第 10 节）：策略与基线、审批的决定、`tool.request` 的二次核对、
// 工具预算预扣、意图与回执、收尾时的裁决调整。帧循环里的入口在 managed_serve.go。

import (
	"context"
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

// managedPolicy 读冻结在绑定上的策略；T506 之前提交的绑定（空串）按默认策略执行，不补造。
func managedPolicy(b *model.WorkerBinding) (model.ExecutionPolicy, error) {
	if b == nil {
		return workertools.DefaultPolicy(), nil
	}
	return workertools.ParsePolicy(b.Policy)
}

// managedExcludeDirs 是工具引擎按绝对路径排除的目录：TGW 自己的运行数据目录。
func (s *Scheduler) managedExcludeDirs() []string {
	if s.opts.DataDir == "" {
		return nil
	}
	if abs, err := filepath.Abs(s.opts.DataDir); err == nil {
		return []string{abs}
	}
	return []string{s.opts.DataDir}
}

// openToolRoot 打开这项任务的工作根，并核对它的身份仍是冻结时的那个（契约 10.7）。
// 身份不同说明工作根被替换或换成了链接：调用方按协议错误终止进程，转待核对。
func (m *managedRun) openToolRoot(s *Scheduler, rt *runningTask) (*workertools.Engine, error) {
	eng, err := workertools.Open(rt.task.Cwd, s.managedExcludeDirs())
	if err != nil {
		return nil, fmt.Errorf("工作根打不开：%w", err)
	}
	if err := eng.CheckIdentity(m.rootIdentity); err != nil {
		eng.Close()
		// 契约 10.7：身份不同说明工作根被替换或换成了链接——记一条事件，调用方终止进程、转待核对。
		_ = s.recordEventTx(m, model.WorkerEventTool, "工作根身份已变化，停止执行："+err.Error(), `{"status":"root"}`)
		return nil, err
	}
	eng.SetReadOnlyDirs(func() ([]string, error) { return s.store.ConfirmedSpecDirs(s.ctx()) })
	return eng, nil
}

// baselineFile 是冻结基线里的一项必交文件。
type baselineFile struct {
	FromAcceptanceRound int    `json:"fromAcceptanceRound,omitempty"`
	FromSource          string `json:"fromSource,omitempty"`
	Path                string `json:"path"`
	Change              string `json:"change"`
	Existed             bool   `json:"existed"`
	Digest              string `json:"digest"`
}

type managedBaseline struct {
	RootIdentity string         `json:"rootIdentity"`
	Files        []baselineFile `json:"files"`
}

// freezeBaseline 在首次取得执行位、启动任何进程之前冻结必交物基线与工作根身份（契约 10.7）。
// 冻结失败时任务不启动进程，按启动失败处理（abortLaunch）。
func (s *Scheduler) freezeBaseline(t *model.Task, b *model.WorkerBinding) error {
	policy, err := managedPolicy(b)
	if err != nil {
		return fmt.Errorf("基线无法冻结：%w", err)
	}
	eng, err := workertools.Open(t.Cwd, s.managedExcludeDirs())
	if err != nil {
		return fmt.Errorf("基线无法冻结：工作根打不开：%w", err)
	}
	defer eng.Close()
	files := make([]baselineFile, 0, len(policy.RequiredFiles))
	for _, rf := range policy.RequiredFiles {
		existed, digest, err := eng.Baseline(rf.Path)
		if err != nil {
			return fmt.Errorf("基线无法冻结：必交文件 %s：%w", rf.Path, err)
		}
		files = append(files, baselineFile{Path: rf.Path, Change: rf.Change, Existed: existed, Digest: digest})
	}
	identity := eng.Identity()
	payload, _ := json.Marshal(managedBaseline{RootIdentity: identity, Files: files})
	ctx := s.ctx()
	if err := s.store.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.store.SetWorkerBaselineTx(ctx, tx, t.ID, b.ExecutionRound, identity, string(payload), s.clock.Now()); err != nil {
			return err
		}
		_, err := s.store.AppendWorkerEventTx(ctx, tx, &model.WorkerEvent{
			TaskID: t.ID, ExecutionRound: b.ExecutionRound, Kind: model.WorkerEventBaseline,
			Summary: fmt.Sprintf("冻结基线：工作根身份 %s，必交物 %d 项", identity, len(files)),
			Refs:    fmt.Sprintf(`{"rootIdentity":%q,"requiredFiles":%d}`, identity, len(files)),
		})
		return err
	}); err != nil {
		return fmt.Errorf("基线无法冻结：%w", err)
	}
	return nil
}

// isAppTool 报告 alias 是不是注册的应用工具（模型侧别名：T506 的五个读写工具，T506a 的调试检查）。
func isAppTool(alias string) bool {
	for _, a := range workertools.Aliases {
		if a == alias {
			return true
		}
	}
	return false
}

// checkPresetDrift 核对调试检查的预设在项目当前设置里是否仍是冻结时的那一版（契约 11.3）。返回空串表示
// 仍一致；否则是硬拒绝的原因。
func (s *Scheduler) checkPresetDrift(ctx context.Context, rt *runningTask, m *managedRun, id string) string {
	spec := m.debugManifest.Find(id)
	if spec == nil {
		return "检查预设没有预授权：" + id
	}
	if rt.task.ProjectID == nil {
		return "任务没有项目，调试检查不可用"
	}
	config, err := s.store.AcceptanceConfig(ctx, *rt.task.ProjectID)
	if err != nil {
		return "读不到项目的检查预设"
	}
	for _, p := range config.Presets {
		if p.ID != id {
			continue
		}
		if p.Disabled {
			return "检查预设已停用：" + id
		}
		if workertools.DefinitionDigest(p) != spec.DefinitionDigest {
			return "检查预设已被修改：" + id
		}
		return ""
	}
	return "检查预设已不存在：" + id
}

// confirmedReceipts 读出本轮已确认的写回执：规范目标（小写）→ 写后摘要。调试检查的启动前核对用它判断
// 工作根里的变化能不能归属到本任务（契约 11.3）。
func (s *Scheduler) confirmedReceipts(ctx context.Context, m *managedRun) (map[string]string, error) {
	acts, err := s.store.ListWorkerActionsTx(ctx, nil, m.taskID, m.round, model.ActionConfirmed)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, a := range acts {
		if a.WriteAction() {
			out[strings.ToLower(a.Target)] = a.AfterDigest
		}
	}
	return out, nil
}

// evaluateTool 核对一次调用的参数与路径并按冻结的策略判定（不执行）。args 是协议帧里的参数对象。
func (m *managedRun) evaluateTool(s *Scheduler, rt *runningTask, alias string, args any) (workertools.Verdict, error) {
	eng, err := m.openToolRoot(s, rt)
	if err != nil {
		return workertools.Verdict{}, err
	}
	defer eng.Close()
	raw, err := json.Marshal(args)
	if err != nil {
		return workertools.Verdict{}, errors.New("参数不是 JSON 对象")
	}
	return eng.Evaluate(m.policy, alias, raw), nil
}

// toolArgs 把协议帧里的参数对象重新编码成字节（参数只能从帧里来）。
func toolArgs(args any) ([]byte, error) {
	raw, err := json.Marshal(args)
	if err != nil || len(raw) == 0 || raw[0] != '{' {
		return nil, errors.New("参数不是 JSON 对象")
	}
	return raw, nil
}

// actionOperation 是工具预扣的操作号：动作键（scope、会话、回合、调用号）的十六进制（契约 10.6）。
func actionOperation(k store.ActionKey) string {
	return hex.EncodeToString([]byte(k.ScopeID + "\x00" + k.SessionID + "\x00" + k.TurnID + "\x00" + k.CallID))
}

// toolResult 把工具引擎的结果转成协议帧的结果。
func toolResult(r workertools.Result) workerproto.ToolResult {
	out := workerproto.ToolResult{OK: r.OK, Code: r.Code, Summary: r.Summary, Version: r.Version, NextOffset: r.NextOffset}
	if data, ok := r.Data.(map[string]any); ok {
		out.Data = data
	}
	return out
}

// toolRefs 是工具事件的业务引用（契约 10.10：interactionId、callId、tool、ok、code；不含参数与原文）。
func toolRefs(b *workerproto.ToolRequestBody, interactionID string, ok bool, target, code, status string) string {
	return fmt.Sprintf(`{"requestId":%q,"sdkInteractionId":%q,"interactionId":%q,"callId":%q,"tool":%q,"target":%q,"ok":%t,"code":%q,"status":%q}`,
		b.RequestID, b.SDKInteractionID, interactionID, b.CallID, b.Tool, target, ok, code, status)
}

// checkRefs 是工具事件的引用；调试检查的引用另带预设编号（契约 11.3）。
func checkRefs(b *workerproto.ToolRequestBody, interactionID string, out workertools.Outcome, target string) string {
	refs := toolRefs(b, interactionID, out.Result.OK, target, out.Result.Code, out.Status)
	if b.Tool == workertools.ToolCheck {
		refs = fmt.Sprintf(`%s,"checkId":%q}`, strings.TrimSuffix(refs, "}"), target)
	}
	return refs
}

// toolSummary 是工具事件的一句脱敏说明（契约 10.10）。
func toolSummary(tool, target string, out workertools.Outcome) string {
	if out.Result.OK {
		version := out.Result.Version
		if len(version) > 12 {
			version = version[:12]
		}
		return fmt.Sprintf("工具成功：%s %s（版本 %s）", tool, target, version)
	}
	return fmt.Sprintf("工具未成功：%s %s（%s：%s）", tool, target, out.Result.Code, clipBytes(out.Result.Summary, 200))
}

// onToolRequest 处理工具请求：二次核对（10.5）→ 预扣（10.6）→ 登记意图、执行、写回执（10.8）→ 回 tool.result。
func (m *managedRun) onToolRequest(s *Scheduler, rt *runningTask, f workerproto.Frame) {
	var b workerproto.ToolRequestBody
	if err := workerproto.DecodeBody(f, &b); err != nil {
		m.fail(err)
		return
	}
	if !m.newRequest(f.Seq, b.RequestID) {
		return
	}
	if reason := m.stopReason(); reason != "" {
		// 调度器已要求停止：不再执行、不回结果（回合随 cancel 被引擎丢弃）。
		_ = s.recordEventTx(m, model.WorkerEventTool, "工具请求没有处理：调度器已要求停止（"+reason+"）",
			toolRefs(&b, "", false, "", "", "stopping"))
		return
	}
	args, err := toolArgs(b.Args)
	if err != nil {
		m.fail(fmt.Errorf("%w：tool.request 的%s", workerproto.ErrProtocol, err))
		return
	}
	ix, prior, c, err := s.correlateTool(m, &b, args)
	if err != nil {
		// 关联失败：不回 tool.result，按协议错误终止进程，任务转待核对（契约 10.5）。
		_ = s.recordEventTx(m, model.WorkerEventTool, "关联失败，停止执行："+err.Error(), toolRefs(&b, "", false, "", "", "correlation"))
		m.fail(fmt.Errorf("%w：tool.request 与已登记的授权不符：%v", workerproto.ErrProtocol, err))
		return
	}
	if prior != nil && prior.Status == model.ActionUnknown && prior.Reconciled == model.ResolutionKeep {
		m.resumeIntent(s, rt, f, &b, ix, c, prior, args)
		return
	}
	if workertools.IsContextTool(b.Tool) {
		if prior != nil {
			m.replayContextTool(s, rt, f, &b, prior, c)
			return
		}
		m.executeContextTool(s, rt, f, &b, ix, c)
		return
	}
	if prior != nil {
		m.replayTool(s, rt, f, &b, prior, args)
		return
	}
	m.executeTool(s, rt, f, &b, ix, c, args)
}

// correlateTool 是 TGW 对 tool.request 的二次核对（契约 10.5 的表）。任何一项不成立都是关联失败：
// 返回 error，调用方不回 tool.result、终止进程。prior 非 nil 表示这是重放（已存回执）。
func (s *Scheduler) correlateTool(m *managedRun, b *workerproto.ToolRequestBody, args []byte) (*model.WorkerInteraction, *model.WorkerAction, *workertools.Call, error) {
	ctx := s.ctx()
	if b.SessionID != m.sessionID {
		return nil, nil, nil, fmt.Errorf("会话 %q 不是本次执行的 %q", b.SessionID, m.sessionID)
	}
	c, f := workertools.ParseArgs(b.Tool, args)
	if f != nil {
		return nil, nil, nil, fmt.Errorf("参数不符合注册的结构（%s）", f.Code)
	}
	ix, err := s.store.GetWorkerInteractionBySDKTx(ctx, nil, m.taskID, m.round, b.SDKInteractionID)
	if err != nil {
		return nil, nil, nil, err
	}
	if ix == nil {
		return nil, nil, nil, fmt.Errorf("没有交互号 %q 的授权", b.SDKInteractionID)
	}
	if ix.Decision != model.InteractApproveOnce || !ix.Delivered || ix.ExpireReason != "" || ix.PolicyVersion != m.policyVersion || ix.RootIdentity != m.rootIdentity {
		return nil, nil, nil, fmt.Errorf("交互 %s 的决定是 %q，没有一次授权", ix.InteractionID, ix.Decision)
	}
	if ix.SessionID != b.SessionID || ix.TurnID != b.TurnID || ix.Tool != b.Tool || ix.AuthorizationID != b.AuthorizationID || ix.ArgsDigest != c.Digest {
		return nil, nil, nil, errors.New("会话、回合、工具、授权号或参数与授权记录不一致")
	}
	key := store.ActionKey{ScopeID: m.scopeID, SessionID: b.SessionID, TurnID: b.TurnID, CallID: b.CallID}
	prior, err := s.store.GetWorkerActionTx(ctx, nil, m.taskID, m.round, key)
	if err != nil {
		return nil, nil, nil, err
	}
	// 只有人工核对过的原调用可跨代次重放；更换调用键不能复用旧授权。
	kept := prior != nil && prior.Reconciled == model.ResolutionKeep && prior.InteractionID == ix.InteractionID && prior.AuthorizationID == ix.AuthorizationID && prior.PolicyVersion == m.policyVersion && prior.ArgsDigest == c.Digest && prior.Tool == b.Tool && ix.Consumed
	if ix.RunID != m.runID && !kept {
		return nil, nil, nil, fmt.Errorf("授权来自另一代进程（%s），当前是 %s", ix.RunID, m.runID)
	}
	if kept && prior.Status == model.ActionUnknown && (prior.WriteAction() || b.Tool == workertools.ToolCheck) {
		return ix, prior, c, nil
	}
	if prior != nil {
		if prior.Tool != b.Tool || prior.ArgsDigest != c.Digest {
			return nil, nil, nil, errors.New("同一个调用键带着不同的工具或参数")
		}
		if prior.Status != model.ActionConfirmed && prior.Status != model.ActionDenied &&
			!(workertools.IsContextTool(b.Tool) && prior.Status == model.ActionFailed) {
			return nil, nil, nil, fmt.Errorf("这个调用键已有状态为 %s 的记录，不能再执行", prior.Status)
		}
		return ix, prior, c, nil
	}
	if ix.Consumed {
		return nil, nil, nil, errors.New("授权已被消费")
	}
	return ix, nil, c, nil
}

// resumeIntent 只处理人工核对过且已预扣的原调用（契约 12.7）。
// 同一个键保留首次预扣，不放宽新调用的授权；重新执行前撤销旧核对标记，二次中断仍须核对。
func (m *managedRun) resumeIntent(s *Scheduler, rt *runningTask, f workerproto.Frame, b *workerproto.ToolRequestBody, ix *model.WorkerInteraction, c *workertools.Call, a *model.WorkerAction, args []byte) {
	ctx := s.ctx()
	key := store.ActionKey{ScopeID: m.scopeID, SessionID: b.SessionID, TurnID: b.TurnID, CallID: b.CallID}
	kind := model.ReserveTool
	if b.Tool == workertools.ToolCheck {
		kind = model.ReserveDebug
	}
	res, err := s.store.GetWorkerReservationTx(ctx, nil, m.taskID, m.round, kind, actionOperation(key))
	if err != nil || res == nil || !res.Allowed || res.RunID != a.RunID || res.Fingerprint != b.Tool+"\x00"+c.Digest {
		m.fail(fmt.Errorf("%w：原意图缺少对应预扣", workerproto.ErrProtocol))
		return
	}
	eng, err := m.openToolRoot(s, rt)
	if err != nil {
		m.fail(err)
		return
	}
	defer eng.Close()
	fail := func(code, msg string) {
		a.Reconciled = ""
		m.finishTool(s, f, b, ix, c, a, workertools.Outcome{Status: model.ActionFailed, Result: workertools.Result{Code: code, Summary: msg}})
	}
	if a.WriteAction() {
		exists, cur, err := eng.Baseline(a.Target)
		if err != nil {
			fail(workertools.CodeConflict, "无法核对写入现场")
			return
		}
		if !exists {
			cur = "absent"
		}
		if cur == a.ExpectedDigest && exists {
			a.Status, a.AfterDigest, a.ResultCode, a.ResultSummary = model.ActionConfirmed, cur, workertools.CodeOK, "核对后确认写入已生效"
			if err := s.store.SaveWorkerActionTx(ctx, nil, a); err != nil {
				m.fail(err)
				return
			}
			m.replayTool(s, rt, f, b, a, args)
			return
		}
		if cur != a.BeforeDigest {
			fail(workertools.CodeConflict, "核对后目标已变化")
			return
		}
	} else {
		if why := s.checkPresetDrift(ctx, rt, m, a.Target); why != "" {
			fail(workertools.CodeDenied, why)
			return
		}
		receipts, err := s.confirmedReceipts(ctx, m)
		if err != nil {
			m.fail(err)
			return
		}
		eng.SetDebugContext(workertools.DebugContext{Manifest: m.debugManifest, Receipts: receipts})
	}
	approval := *ix
	approval.Consumed = false // 仅限这份已核对过调用键的内存副本，库内的授权始终保持已消费。
	plan, pre := eng.PrepareWithApproval(m.policy, b.Tool, args, &approval)
	if pre != nil {
		fail(pre.Code, pre.Summary)
		return
	}
	if a.WriteAction() && (plan.BeforeDigest != a.BeforeDigest || plan.AfterDigest != a.ExpectedDigest) {
		fail(workertools.CodeConflict, "写入意图已变化")
		return
	}
	if m.stopReason() != "" {
		return
	}
	a.Status, a.Reconciled = model.ActionRunning, ""
	if err := s.store.SaveWorkerActionTx(ctx, nil, a); err != nil {
		m.fail(err)
		return
	}
	out := eng.Apply(ctx, plan, func() bool { return m.stopReason() != "" })
	m.finishTool(s, f, b, ix, c, a, out)
}

// executeTool 是第一次出现的调用键：执行前再核一遍路径与策略、预扣工具预算、登记意图、执行、写回执。
func (m *managedRun) executeTool(s *Scheduler, rt *runningTask, f workerproto.Frame, b *workerproto.ToolRequestBody, ix *model.WorkerInteraction, c *workertools.Call, args []byte) bool {
	ctx := s.ctx()
	eng, err := m.openToolRoot(s, rt)
	if err != nil {
		m.fail(fmt.Errorf("%w：%v", workerproto.ErrProtocol, err))
		return false
	}
	defer eng.Close()
	if b.Tool == workertools.ToolCheck {
		// 调试检查的启动前核对要用本轮已确认的写回执（契约 11.3）。
		receipts, err := s.confirmedReceipts(ctx, m)
		if err != nil {
			m.fail(fmt.Errorf("%w：读已确认的回执失败：%v", workerproto.ErrProtocol, err))
			return false
		}
		eng.SetDebugContext(workertools.DebugContext{Manifest: m.debugManifest, Receipts: receipts})
	}
	plan, pre := eng.PrepareWithApproval(m.policy, b.Tool, args, ix)
	if pre != nil {
		// 执行前的核对没有通过（路径变了、策略不允许）：声明的失败，没有任何写入。
		return m.finishTool(s, f, b, ix, c, nil, workertools.Outcome{
			Result: workertools.Result{OK: false, Code: pre.Code, Summary: pre.Summary}, Status: model.ActionFailed})
	}
	key := store.ActionKey{ScopeID: m.scopeID, SessionID: b.SessionID, TurnID: b.TurnID, CallID: b.CallID}
	// 工具扣 (0,1,0)；调试检查双扣 (0,1,1)，任一不足则两项都不扣（契约 11.3、data-model 第 3 节）。
	kind, costTool, costDebug := model.ReserveTool, 1, 0
	if b.Tool == workertools.ToolCheck {
		kind, costTool, costDebug = model.ReserveDebug, 1, 1
	}
	res, err := s.store.ReserveWorkerBudgetTx(ctx, nil, store.ReserveInput{
		TaskID: m.taskID, ExecutionRound: m.round, Kind: kind, OperationID: actionOperation(key),
		RunID: m.runID, Fingerprint: b.Tool + "\x00" + c.Digest, CostTool: costTool, CostDebug: costDebug,
	})
	if err != nil {
		m.fail(fmt.Errorf("%w：工具预扣失败：%v", workerproto.ErrProtocol, err))
		return false
	}
	if !res.Allowed {
		// 预算不足：声明的失败；授权作废、不消费；之后的一切模型请求都以预算拒绝，引擎随即收尾
		// （契约 10.6）。说明里写明是哪一项用完。
		short := "工具预算不足，等待追加"
		if res.Reason == store.ReasonDebugBudget {
			short = "调试预算不足，等待追加"
		}
		m.reservesDenied++
		m.lastDenial = denyBudget
		m.budgetStop, m.budgetStopReason = true, res.Reason
		return m.finishTool(s, f, b, ix, c, nil, workertools.Outcome{
			Result: workertools.Result{OK: false, Code: workertools.CodeDenied, Summary: short},
			Status: model.ActionDenied})
	}
	action := &model.WorkerAction{
		TaskID: m.taskID, ExecutionRound: m.round, ScopeID: key.ScopeID, SessionID: key.SessionID, TurnID: key.TurnID,
		CallID: key.CallID, InteractionID: ix.InteractionID, AuthorizationID: ix.AuthorizationID, RunID: m.runID,
		Generation: m.generation, Tool: b.Tool, ArgsDigest: c.Digest, PolicyVersion: m.policyVersion,
		Target: c.Target, Change: c.Change, Status: model.ActionRunning,
		BeforeIdentity: plan.BeforeIdentity, BeforeDigest: plan.BeforeDigest, ExpectedDigest: plan.AfterDigest,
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
	out := eng.Apply(ctx, plan, func() bool { return m.stopReason() != "" })
	return m.finishTool(s, f, b, ix, c, action, out)
}

// finishTool 在一个事务里写回执与工具事件，再回 tool.result。action 为 nil 表示没有登记意图就
// 结束的调用（执行前核对失败、预算不足）：直接记一条失败或未执行的回执。
func (m *managedRun) finishTool(s *Scheduler, f workerproto.Frame, b *workerproto.ToolRequestBody, ix *model.WorkerInteraction, c *workertools.Call, action *model.WorkerAction, out workertools.Outcome) bool {
	ctx := s.ctx()
	if err := s.store.InTx(ctx, func(tx *sql.Tx) error {
		if action == nil {
			action = &model.WorkerAction{
				TaskID: m.taskID, ExecutionRound: m.round, ScopeID: m.scopeID, SessionID: b.SessionID, TurnID: b.TurnID,
				CallID: b.CallID, InteractionID: ix.InteractionID, AuthorizationID: ix.AuthorizationID, RunID: m.runID,
				Generation: m.generation, Tool: b.Tool, ArgsDigest: c.Digest, PolicyVersion: m.policyVersion,
				Target: c.Target, Change: c.Change, Status: out.Status,
				ResultCode: out.Result.Code, ResultSummary: clipBytes(out.Result.Summary, 200),
			}
			if c.Change != "" {
				// 写入的失败回执带上写前版本与预期写后摘要：消解时要按「同一目标达成原要求」核对（契约 11.4）。
				action.BeforeDigest, action.ExpectedDigest = ix.BeforeDigest, ix.AfterDigest
			}
			if err := s.store.InsertWorkerActionTx(ctx, tx, action); err != nil {
				return err
			}
			if out.Status == model.ActionDenied {
				ix.ExpireReason = model.ExpireBudget // 授权作废、不消费：追加预算后重新核权
			} else {
				ix.Consumed = true
			}
			if err := s.store.SaveWorkerInteractionTx(ctx, tx, ix); err != nil {
				return err
			}
		} else {
			action.Status, action.AfterDigest = out.Status, out.AfterDigest
			action.ResultCode, action.ResultSummary, action.Diff = out.Result.Code, clipBytes(out.Result.Summary, 200), out.Diff
			if err := s.store.SaveWorkerActionTx(ctx, tx, action); err != nil {
				return err
			}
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
		ReplyTo: f.Seq, RequestID: b.RequestID, CallID: b.CallID, TurnID: b.TurnID, Result: toolResult(out.Result)}) == nil
}

// replayTool 是同一个调用键的重放（契约 10.5）：不再预扣。未执行的返回已存的拒绝；写动作返回已存回执
// （不会写第二遍）；读动作没有副作用，按现在的文件重新读一遍。
func (m *managedRun) replayTool(s *Scheduler, rt *runningTask, f workerproto.Frame, b *workerproto.ToolRequestBody, prior *model.WorkerAction, args []byte) bool {
	reply := func(r workerproto.ToolResult) bool {
		return m.send(workerproto.TypeToolResult, &workerproto.ToolResultBody{
			ReplyTo: f.Seq, RequestID: b.RequestID, CallID: b.CallID, TurnID: b.TurnID, Result: r}) == nil
	}
	if prior.Status == model.ActionDenied {
		code := prior.ResultCode
		if code == "" {
			code = workertools.CodeDenied
		}
		return reply(workerproto.ToolResult{OK: false, Code: code, Summary: prior.ResultSummary})
	}
	if prior.Tool == workertools.ToolCheck {
		// 调试检查有副作用地运行过（独立副本上执行项目代码）：重放返回已存的回执，不重新运行。
		return reply(storedCheckResult(prior))
	}
	if prior.WriteAction() {
		verb := "已新建"
		if prior.Change == model.ChangeModify {
			verb = "已修改"
		}
		return reply(workerproto.ToolResult{OK: true, Code: workertools.CodeOK, Version: prior.AfterDigest,
			Summary: verb + " " + prior.Target + "（重放已存回执）",
			Data:    map[string]any{"path": prior.Target, "change": prior.Change, "digest": prior.AfterDigest}})
	}
	eng, err := m.openToolRoot(s, rt)
	if err != nil {
		m.fail(fmt.Errorf("%w：%v", workerproto.ErrProtocol, err))
		return false
	}
	defer eng.Close()
	plan, pre := eng.Prepare(m.policy, b.Tool, args)
	if pre != nil {
		return reply(workerproto.ToolResult{OK: false, Code: pre.Code, Summary: pre.Summary})
	}
	return reply(toolResult(eng.Apply(s.ctx(), plan, nil).Result))
}

// storedCheckResult 把一条调试检查的回执还原成工具结果（重放用）：证据取自动作行的 diff。
func storedCheckResult(a *model.WorkerAction) workerproto.ToolResult {
	r := workerproto.ToolResult{OK: a.ResultCode == workertools.CodeOK, Code: a.ResultCode, Summary: a.ResultSummary}
	if ev := workertools.ParseCheckEvidence(a.Diff); ev != nil {
		r.Version = ev.Preset
		r.Data = map[string]any{"id": a.Target, "status": ev.Status, "exitCode": ev.ExitCode,
			"durationMs": ev.DurationMS, "presetDigest": ev.Preset, "debug": true}
	}
	return r
}

// persistInteraction 把待办与决定先落库（契约 10.2 第 2 步）。v 为 nil 表示不是应用工具（引擎自带的
// 工具、计划审批、提问）：只记待办与 suspend 的决定。同一轮里同一个 SDK 交互号再次出现（恢复时引擎
// 重发原待办）时沿用原来的待办号，重新核权后覆盖决定，不建第二份待办。
func (s *Scheduler) persistInteraction(m *managedRun, b *workerproto.InteractionBody, v *workertools.Verdict, action string) (*model.WorkerInteraction, error) {
	ctx := s.ctx()
	var ix *model.WorkerInteraction
	err := s.store.InTx(ctx, func(tx *sql.Tx) error {
		id, err := s.store.NextWorkerInteractionIDTx(ctx, tx, m.taskID)
		if err != nil {
			return err
		}
		ix = &model.WorkerInteraction{
			TaskID: m.taskID, ExecutionRound: m.round, InteractionID: id, SDKInteractionID: b.SDKInteractionID,
			SessionID: m.sessionID, TurnID: b.TurnID, RunID: m.runID, Kind: b.Kind, Tool: b.Tool,
			PolicyVersion: m.policyVersion, RootIdentity: m.rootIdentity,
			Decision: action, DecisionAt: s.clock.Now(), Delivered: true,
		}
		if b.Kind == workerproto.InteractionQuestion {
			options, err := json.Marshal(b.Options)
			if err != nil {
				return err
			}
			ix.Question, ix.Options = model.MaskKeyInText(b.Question), string(options)
		} else if b.Kind == workerproto.InteractionSafety {
			ix.Preview = b.Code
		}
		if v != nil {
			ix.ArgsDigest, ix.Target = v.ArgsDigest, v.Target
			ix.BeforeDigest, ix.AfterDigest, ix.Preview = v.BeforeDigest, v.AfterDigest, v.Preview
		}
		if action == workerproto.ActionApproveOnce {
			ix.AuthorizationID = "auth-" + strings.TrimPrefix(id, "in-")
		}
		again := false
		if err := s.store.InsertWorkerInteractionTx(ctx, tx, ix); err != nil {
			if !errors.Is(err, store.ErrConflict) {
				return err
			}
			old, e := s.store.GetWorkerInteractionBySDKTx(ctx, tx, m.taskID, m.round, b.SDKInteractionID)
			if e != nil {
				return e
			}
			if old == nil {
				return err
			}
			if old.Consumed {
				return fmt.Errorf("%w：交互号已消费，不能重新授权", workerproto.ErrProtocol)
			}
			again, ix.InteractionID = true, old.InteractionID
			if err := s.store.SaveWorkerInteractionTx(ctx, tx, ix); err != nil {
				return err
			}
		}
		if action == workerproto.ActionSuspend {
			_, err := s.store.BumpWorkerVersionTx(ctx, tx, m.taskID)
			return err
		}
		if action == workerproto.ActionDeny && v != nil && !again {
			return s.deniedActionTx(ctx, tx, m, ix, v.Change, "denied:"+b.SDKInteractionID, workertools.CodeDenied, v.Reason)
		}
		return nil
	})
	return ix, err
}

// deniedActionTx 记一条「没有执行」的动作（硬拒绝、预算不足）：不消费授权或把授权标为失效。
func (s *Scheduler) deniedActionTx(ctx context.Context, tx *sql.Tx, m *managedRun, ix *model.WorkerInteraction, change, callID, code, summary string) error {
	turn := ix.TurnID
	if turn == "" {
		turn = "unknown"
	}
	return s.store.InsertWorkerActionTx(ctx, tx, &model.WorkerAction{
		TaskID: m.taskID, ExecutionRound: m.round, ScopeID: m.scopeID, SessionID: m.sessionID, TurnID: turn,
		CallID: callID, InteractionID: ix.InteractionID, RunID: m.runID, Generation: m.generation,
		Tool: ix.Tool, ArgsDigest: ix.ArgsDigest, PolicyVersion: m.policyVersion, Target: ix.Target, Change: change,
		Status: model.ActionDenied, ResultCode: code, ResultSummary: clipBytes(summary, 200),
	})
}

// decisionSummary 是一条决定的脱敏说明（路径是规范目标，不含正文）。
func decisionSummary(tool, target, action, reason string) string {
	where := strings.TrimSpace(tool + " " + target)
	switch action {
	case workerproto.ActionApproveOnce:
		return "已授权（策略内）：" + where
	case workerproto.ActionDeny:
		return "硬拒绝：" + where + "（" + reason + "）"
	default:
		return "挂起等人决定：" + where
	}
}

func decisionRefs(ix *model.WorkerInteraction, action string) string {
	return fmt.Sprintf(`{"runId":%q,"interactionId":%q,"sdkInteractionId":%q,"tool":%q,"action":%q,"target":%q}`,
		ix.RunID, ix.InteractionID, ix.SDKInteractionID, ix.Tool, action, ix.Target)
}

// decideTool 按冻结的策略判定一条应用工具的审批并回决定（契约 10.4）：授权内 approve_once（带一次
// 授权号）、等人决定 suspend、硬拒绝 deny。决定先落库、写事件，再发帧。
func (m *managedRun) decideTool(s *Scheduler, rt *runningTask, f workerproto.Frame, b *workerproto.InteractionBody) bool {
	v, err := m.evaluateTool(s, rt, b.Tool, b.Args)
	if err != nil {
		m.fail(fmt.Errorf("%w：%v", workerproto.ErrProtocol, err))
		return false
	}
	if v.Decision == workertools.Auto && b.Tool == workertools.ToolCheck {
		// 调试检查（契约 11.3）：决定前再核对项目当前设置里的预设——撤权、停用、替换都是硬拒绝。
		if reason := s.checkPresetDrift(s.ctx(), rt, m, v.Target); reason != "" {
			v.Decision, v.Code, v.Reason = workertools.Hard, workertools.CodeDenied, reason
		}
	}
	if v.Change != "" && v.Decision != workertools.Hard {
		acts, err := s.store.ListWorkerActionsTx(s.ctx(), nil, m.taskID, m.round, model.ActionDenied)
		if err != nil {
			m.fail(err)
			return false
		}
		for _, a := range acts {
			if a.ResultCode == model.ActionUserDenied && a.Tool == b.Tool && strings.EqualFold(a.Target, v.Target) && a.ExpectedDigest == v.AfterDigest {
				v.Decision, v.Code, v.Reason = workertools.Hard, workertools.CodeDenied, "使用者已拒绝过等价的操作"
				break
			}
		}
	}
	action := workerproto.ActionDeny
	switch v.Decision {
	case workertools.Auto:
		action = workerproto.ActionApproveOnce
	case workertools.Human:
		action = workerproto.ActionSuspend
	}
	ix, err := s.persistInteraction(m, b, &v, action)
	if err != nil {
		m.fail(fmt.Errorf("持久化应用工具的决定失败：%v", err))
		return false
	}
	if err := s.recordEventTx(m, model.WorkerEventDecision, decisionSummary(b.Tool, v.Target, action, v.Reason), decisionRefs(ix, action)); err != nil {
		m.fail(fmt.Errorf("记录应用工具的决定失败：%v", err))
		return false
	}
	if action == workerproto.ActionSuspend {
		m.interactions = append(m.interactions, *b)
	}
	// 写失败时 send 已经记下协议错误并终止进程；serve 的循环据此结束。
	_ = m.sendDecisionWith(f.Seq, b, action, ix.AuthorizationID)
	return false
}
