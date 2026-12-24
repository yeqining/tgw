package scheduler

// 人工决定（006 契约第 12 节，T507）：任务详情里的待办快照、批准与拒绝、回答、预算追加、核对与收紧权限。
//
// 决定在调度循环里串行处理：判重（worker_decisions）先于版本核对，业务变更与决定记录在同一个事务里。
// 文件 IO（核对目标、读现场摘要）在事务之外做，收尾执行时还会再核一遍。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"tgw/internal/agent"
	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workerproto"
	"tgw/internal/workertools"
)

// executionDecision 是决定事件携带的内容。
type executionDecision struct {
	interactionID string
	req           model.ExecutionDecision
}

// DecideExecution 处理一条待办的决定（契约 12.2），返回最新快照。
func (s *Scheduler) DecideExecution(ctx context.Context, taskID int64, interactionID string, req model.ExecutionDecision) (*model.ExecutionSnapshot, error) {
	r, err := s.callRaw(ctx, event{kind: evExecutionDecision, taskID: taskID, arg: executionDecision{interactionID: interactionID, req: req}})
	if err != nil {
		return nil, err
	}
	return r.snapshot, nil
}

// RestrictExecution 收紧任务的执行策略（契约 12.6），返回最新快照。
func (s *Scheduler) RestrictExecution(ctx context.Context, taskID int64, req model.ExecutionRestrict) (*model.ExecutionSnapshot, error) {
	r, err := s.callRaw(ctx, event{kind: evExecutionRestrict, taskID: taskID, arg: req})
	if err != nil {
		return nil, err
	}
	return r.snapshot, nil
}

func validRequestID(id string) bool { return id != "" && len([]rune(id)) <= 128 }

func execInvalid(format string, args ...any) error {
	return &model.ExecutionError{Status: 422, Code: "decision_invalid", Message: fmt.Sprintf(format, args...)}
}

func execConflict(code, format string, args ...any) error {
	return &model.ExecutionError{Status: 409, Code: code, Message: fmt.Sprintf(format, args...)}
}

func execNotFound(format string, args ...any) error {
	return &model.ExecutionError{Status: 404, Code: "not_found", Message: fmt.Sprintf(format, args...)}
}

// managedTask 取任务并确认它是受管任务（非受管任务的决定接口回 404）。
func (s *Scheduler) managedTask(ctx context.Context, taskID int64) (*model.Task, *model.AgentProfile, error) {
	task, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil, execNotFound("任务（编号 %d）不存在", taskID)
		}
		return nil, nil, err
	}
	if task.AgentID == nil {
		return nil, nil, execNotFound("任务（编号 %d）没有执行 agent，不受受管执行管理", taskID)
	}
	prof, err := s.store.GetAgent(ctx, *task.AgentID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil, execNotFound("任务（编号 %d）的 agent 不存在", taskID)
		}
		return nil, nil, err
	}
	if prof.Kind != model.KindOpenWorker {
		return nil, nil, execNotFound("任务（编号 %d）的 agent 不是受管执行引擎", taskID)
	}
	return task, prof, nil
}

// decideExecution 在循环 goroutine 里处理一条决定。
func (s *Scheduler) decideExecution(taskID int64, in executionDecision) (*model.ExecutionSnapshot, error) {
	ctx := context.Background()
	task, prof, err := s.managedTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	req := in.req
	if !validRequestID(req.RequestID) {
		return nil, execInvalid("请求编号不能为空，也不能超过 128 个字符")
	}
	switch req.Action {
	case model.DecisionApproveOnce, model.DecisionDeny, model.DecisionAnswer, model.DecisionExtendBudget, model.DecisionReconcile:
	default:
		return nil, execInvalid("未知的动作：%q", req.Action)
	}
	hash := model.DecisionHash(in.interactionID, req)
	pre, err := s.decisionPrecheck(ctx, task, prof, in)
	if err != nil {
		return nil, err
	}
	err = s.store.InTx(ctx, func(tx *sql.Tx) error {
		return s.applyDecisionTx(ctx, tx, task, prof, in, hash, pre)
	})
	// 目标变化是提交后的业务冲突，事务失败必须优先返回存储错误。
	if err == nil && pre.targetNow == "changed" {
		s.notify(taskID)
		return nil, &model.ExecutionError{Status: 409, Code: "target_changed", Message: "目标已变化，原决定作废，将重新预览"}
	}
	if err != nil {
		return nil, err
	}
	s.notify(taskID)
	return s.executionSnapshot(ctx, taskID)
}

// decisionFacts 是事务之外预先读出的现场（文件 IO 不放进数据库事务）。
type decisionFacts struct {
	round     int
	version   int
	binding   *model.WorkerBinding
	ix        *model.WorkerInteraction
	targetNow string // 写目标此刻的摘要（不存在记 absent；非写工具为空串）
	scene     *reconcileScene
}

// reconcileScene 是核对现场：待核对的动作、现场摘要、活动时长下界与 keep 是否可用。
type reconcileScene struct {
	items   []model.ReconcileItem
	digest  string
	lower   *int64
	keepOK  bool
	keepWhy string
	current map[store.ActionKey]string
}

// decisionPrecheck 在事务之外读出现状并核对不需要写库的条件（动作是否适合待办、摘要、目标）。
func (s *Scheduler) decisionPrecheck(ctx context.Context, task *model.Task, prof *model.AgentProfile, in executionDecision) (*decisionFacts, error) {
	req := in.req
	wt, err := s.store.GetWorkerTaskTx(ctx, nil, task.ID)
	if err != nil {
		return nil, err
	}
	if wt == nil {
		return nil, execNotFound("任务（编号 %d）没有受管执行的记录", task.ID)
	}
	f := &decisionFacts{round: wt.ExecutionRound, version: wt.Version}
	if f.binding, err = s.store.GetWorkerBindingTx(ctx, nil, task.ID, f.round); err != nil {
		return nil, err
	}
	if f.binding == nil {
		return nil, execNotFound("任务（编号 %d）没有受管执行的绑定", task.ID)
	}
	// 判重先于版本：同一个请求号的重放直接放行到事务里返回原结果。
	if prev, err := s.store.GetWorkerDecisionTx(ctx, nil, task.ID, req.RequestID); err != nil {
		return nil, err
	} else if prev != nil {
		if prev.RequestHash != model.DecisionHash(in.interactionID, req) || prev.Action != req.Action {
			return nil, execConflict("decision_conflict", "请求编号 %s 已带着不同的内容处理过", req.RequestID)
		}
		return f, nil
	}
	if req.Round != f.round || req.Version != f.version {
		return nil, execConflict("version_conflict", "快照已过期（请求的是轮次 %d、版本 %d，现在是轮次 %d、版本 %d），请刷新后重试",
			req.Round, req.Version, f.round, f.version)
	}
	if in.interactionID != model.PendingIDBudget && in.interactionID != model.PendingIDReconcile && in.interactionID != model.PendingIDSafety {
		if f.ix, err = s.store.GetWorkerInteractionTx(ctx, nil, task.ID, f.round, in.interactionID); err != nil {
			return nil, err
		}
	}
	if task.State != model.TaskPaused || !f.binding.Waiting() {
		return nil, execConflict("pending_gone", "任务此刻不在等待（%s），没有可以处理的待办", task.State)
	}
	switch req.Action {
	case model.DecisionApproveOnce, model.DecisionDeny:
		ix := f.ix
		if (f.binding.WaitReason != model.WaitApproval && f.binding.WaitReason != model.WaitQuestion) || ix == nil || ix.ExpireReason != "" || ix.Kind != workerproto.InteractionApproval || ix.Decision != model.InteractSuspend {
			return nil, execConflict("pending_gone", "待办 %s 不是待批准的请求", in.interactionID)
		}
		if req.Action == model.DecisionApproveOnce && !canApprove(ix, f.binding) {
			return nil, execInvalid("无法安全预览该操作，只能拒绝")
		}
		if req.ExpectedDigest != model.PendingDigest(ix) {
			return nil, execConflict("digest_mismatch", "待办的审阅摘要与当前不符，请刷新后重试")
		}
		// 目标此刻的样子：新建要求仍不存在，修改要求仍是展示的写前版本。
		if ix.Tool == workertools.ToolCreate || ix.Tool == workertools.ToolPatch {
			cur, err := s.fileDigest(task.Cwd, ix.Target)
			if err != nil {
				return nil, err
			}
			f.targetNow = cur
			if ix.Tool == workertools.ToolCreate && cur != "absent" || ix.Tool == workertools.ToolPatch && cur != ix.BeforeDigest {
				// 目标已变：作废这条待办并放回排队，由下一代的重新核权生成新预览（契约 12.3）。
				f.targetNow = "changed"
			}
		}
	case model.DecisionAnswer:
		ix := f.ix
		if (f.binding.WaitReason != model.WaitApproval && f.binding.WaitReason != model.WaitQuestion) || ix == nil || ix.ExpireReason != "" || ix.Kind != workerproto.InteractionQuestion || ix.Decision != model.InteractSuspend {
			return nil, execConflict("pending_gone", "待办 %s 不是待回答的提问", in.interactionID)
		}
		var options []string
		if err := json.Unmarshal([]byte(ix.Options), &options); err != nil || len(options) == 0 {
			return nil, execInvalid("这条提问没有可选的选项")
		}
		ok := false
		for _, o := range options {
			if req.Answer == o {
				ok = true
				break
			}
		}
		if !ok {
			return nil, execInvalid("回答必须与给定的选项逐字一致")
		}
	case model.DecisionExtendBudget:
		if in.interactionID != model.PendingIDBudget {
			return nil, execConflict("pending_gone", "待办 %s 不是预算待办", in.interactionID)
		}
		if f.binding.WaitReason != model.WaitBudget {
			return nil, execInvalid("任务此刻不在等待追加预算（等待的是 %s）", waitReasonText(f.binding.WaitReason))
		}
	case model.DecisionReconcile:
		if f.binding.WaitReason != model.WaitReconcile && f.binding.WaitReason != model.WaitSafety {
			return nil, execInvalid("任务此刻没有待核对的现场（等待的是 %s）", waitReasonText(f.binding.WaitReason))
		}
		if f.binding.WaitReason == model.WaitSafety {
			if in.interactionID != model.PendingIDSafety {
				return nil, execConflict("pending_gone", "待办 %s 不是安全待办", in.interactionID)
			}
			if req.Resolution != "" || req.RemainingGoal != "" || req.AcceptedActiveMs != nil {
				return nil, execInvalid("安全待办的核对不带 resolution、remainingGoal 或 acceptedActiveMs")
			}
			if why := s.safetyProblem(task, f.binding); why != "" {
				return nil, execConflict("safety_unresolved", "保护机制仍不安全：%s", why)
			}
			if req.ExpectedDigest != model.SafetyDigest(s.safetyCode(ctx, task.ID, f.round)) {
				return nil, execConflict("digest_mismatch", "安全待办的摘要与当前不符，请刷新后重试")
			}
			return f, nil
		}
		if in.interactionID != model.PendingIDReconcile {
			return nil, execConflict("pending_gone", "待办 %s 不是核对待办", in.interactionID)
		}
		scene, err := s.reconcileState(ctx, task, prof, f.binding, f.round)
		if err != nil {
			return nil, err
		}
		f.scene = scene
		if req.ExpectedDigest != scene.digest {
			return nil, execConflict("digest_mismatch", "核对现场的摘要与当前不符，请刷新后重试")
		}
		switch req.Resolution {
		case model.ResolutionKeep:
			if !scene.keepOK {
				return nil, execInvalid("现在不能确认现场（只有重新规划）：%s", scene.keepWhy)
			}
			if scene.lower != nil && (req.AcceptedActiveMs == nil || *req.AcceptedActiveMs != *scene.lower) {
				return nil, execInvalid("活动时长有未核实的下界 %d 毫秒：确认现场必须回送相等的 acceptedActiveMs", *scene.lower)
			}
		case model.ResolutionReplan:
			goal := strings.TrimSpace(model.MaskKeyInText(req.RemainingGoal))
			if goal == "" || len([]rune(goal)) > 4000 {
				return nil, execInvalid("重新规划要写剩余目标（1 至 4000 个字符）")
			}
		default:
			return nil, execInvalid("核对要给出 resolution：keep 或 replan")
		}
	}
	return f, nil
}

// applyDecisionTx 在事务里落库一条决定：判重、再核版本、业务变更、决定记录、事件与任务迁移（契约 12.2）。
func (s *Scheduler) applyDecisionTx(ctx context.Context, tx *sql.Tx, task *model.Task, prof *model.AgentProfile, in executionDecision, hash string, pre *decisionFacts) error {
	req := in.req
	wt, err := s.store.GetWorkerTaskTx(ctx, tx, task.ID)
	if err != nil {
		return err
	}
	if wt == nil {
		return execNotFound("任务（编号 %d）没有受管执行的记录", task.ID)
	}
	if prev, err := s.store.GetWorkerDecisionTx(ctx, tx, task.ID, req.RequestID); err != nil {
		return err
	} else if prev != nil {
		if prev.RequestHash != hash || prev.Action != req.Action {
			return execConflict("decision_conflict", "请求编号 %s 已带着不同的内容处理过", req.RequestID)
		}
		return nil
	}
	// 事务里再看一眼版本与状态：预检之后没有别的写者（循环串行），这里防的是调用方的一致性问题。
	if req.Round != wt.ExecutionRound || req.Version != wt.Version {
		return execConflict("version_conflict", "快照已过期，请刷新后重试")
	}
	switch req.Action {
	case model.DecisionApproveOnce, model.DecisionDeny:
		return s.applyApprovalTx(ctx, tx, task, wt, in, hash, pre)
	case model.DecisionAnswer:
		return s.applyAnswerTx(ctx, tx, task, wt, in, hash, pre)
	case model.DecisionExtendBudget:
		return s.applyBudgetTx(ctx, tx, task, wt, in, hash, pre)
	case model.DecisionReconcile:
		return s.applyReconcileTx(ctx, tx, task, prof, wt, in, hash, pre)
	}
	return execInvalid("未知的动作：%q", req.Action)
}

// recordDecisionTx 写决定记录（首次成功与业务变更同事务）并把任务级决定版本加 1。
func (s *Scheduler) recordDecisionTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, requestID, action, hash, result string, version int) error {
	if result == "" {
		result = "{}"
	}
	if err := s.store.RecordWorkerDecisionTx(ctx, tx, &model.WorkerDecision{
		TaskID: taskID, RequestID: requestID, Action: action, RequestHash: hash, ExecutionRound: round, Version: version, Status: "applied", Result: result,
	}); err != nil {
		return err
	}
	return nil
}

// decisionEventTx 写一条人工决定的事件（脱敏说明 + decisionRefs）。
func (s *Scheduler) decisionEventTx(ctx context.Context, tx *sql.Tx, taskID int64, round int, summary, refs string) error {
	_, err := s.store.AppendWorkerEventTx(ctx, tx, &model.WorkerEvent{
		TaskID: taskID, ExecutionRound: round, Kind: model.WorkerEventDecision,
		Summary: clipBytes(model.MaskKeyInText(summary), managedEventLimit), Refs: refs,
	})
	return err
}

// pendingRefs 是决定事件里关于待办的业务引用（不记参数与正文）。
func pendingRefs(interactionID, kind, action, target, actionKey string) string {
	return fmt.Sprintf(`{"interactionId":%q,"kind":%q,"action":%q,"target":%q,"tool":%q}`, interactionID, kind, action, target, actionKey)
}

// applyApprovalTx 落库一条人工批准或拒绝（契约 12.3）。
func (s *Scheduler) applyApprovalTx(ctx context.Context, tx *sql.Tx, task *model.Task, wt *model.WorkerTask, in executionDecision, hash string, pre *decisionFacts) error {
	req := in.req
	round := wt.ExecutionRound
	ix := &model.WorkerInteraction{}
	// 事务里重读待办：以库里的为准。
	fresh, err := s.store.GetWorkerInteractionTx(ctx, tx, task.ID, round, in.interactionID)
	if err != nil {
		return err
	}
	if fresh == nil || fresh.Kind != workerproto.InteractionApproval || fresh.Decision != model.InteractSuspend {
		return execConflict("pending_gone", "待办 %s 已经不是待批准的请求", in.interactionID)
	}
	*ix = *fresh
	now := s.clock.Now()
	if pre.targetNow == "changed" {
		// 目标已变：这条待办作废、重新走授权；等待连接解除、任务放回排队，下一代的重新核权会生成新预览。
		ix.Decision, ix.AuthorizationID, ix.DecisionAt, ix.Delivered = model.InteractSuspend, "", 0, false
		ix.ExpireReason = model.ExpireTargetChanged
		if err := s.store.SaveWorkerInteractionTx(ctx, tx, ix); err != nil {
			return err
		}
		if err := s.decisionEventTx(ctx, tx, task.ID, round, "目标已变化，原决定作废，重新预览："+ix.Tool+" "+ix.Target,
			pendingRefs(ix.InteractionID, ix.Kind, "expired", ix.Target, ix.Tool)); err != nil {
			return err
		}
		if _, err := s.store.BumpWorkerVersionTx(ctx, tx, task.ID); err != nil {
			return err
		}
		if err := s.store.SetWorkerWaitTx(ctx, tx, task.ID, nil, ""); err != nil {
			return err
		}
		return s.requeueAfterDecisionTx(ctx, tx, task, round, "目标已变化，重新预览")
	}
	action := req.Action
	if action == model.DecisionApproveOnce {
		ix.AuthorizationID = "auth-" + strings.TrimPrefix(ix.InteractionID, "in-")
	}
	ix.Decision, ix.DecisionAt, ix.Delivered, ix.ExpireReason = action, now, false, ""
	ix.PolicyVersion = pre.binding.PolicyVersion
	if err := s.store.SaveWorkerInteractionTx(ctx, tx, ix); err != nil {
		return err
	}
	summary := "已批准（人工）：" + ix.Tool + " " + ix.Target + "，待投递"
	if action == model.DecisionDeny {
		summary = "已拒绝（人工）：" + ix.Tool + " " + ix.Target + "，待投递"
		// 记一条未执行的动作：之后的等价请求按它硬拒绝（契约 12.3）。
		turn := ix.TurnID
		if turn == "" {
			turn = "unknown"
		}
		wr, err := s.store.GetWorkerRunTx(ctx, tx, ix.RunID)
		if err != nil {
			return err
		}
		if wr == nil {
			return execConflict("pending_gone", "原执行记录不存在")
		}
		if err := s.store.InsertWorkerActionTx(ctx, tx, &model.WorkerAction{
			TaskID: task.ID, ExecutionRound: round, ScopeID: scopeIDForTask(task.ID), SessionID: ix.SessionID, TurnID: turn,
			CallID: "denied:" + ix.SDKInteractionID, InteractionID: ix.InteractionID, RunID: ix.RunID, Generation: wr.Generation,
			Tool: ix.Tool, ArgsDigest: ix.ArgsDigest, PolicyVersion: ix.PolicyVersion, Target: ix.Target, Change: changeOfTool(ix.Tool),
			Status: model.ActionDenied, ExpectedDigest: ix.AfterDigest, ResultCode: model.ActionUserDenied, ResultSummary: "使用者拒绝",
		}); err != nil {
			return err
		}
	}
	version := wt.Version + 1
	if _, err := s.store.BumpWorkerVersionTx(ctx, tx, task.ID); err != nil {
		return err
	}
	if err := s.recordDecisionTx(ctx, tx, task.ID, round, req.RequestID, action, hash,
		fmt.Sprintf(`{"version":%d,"interactionId":%q}`, version, ix.InteractionID), version); err != nil {
		return err
	}
	if err := s.decisionEventTx(ctx, tx, task.ID, round, summary, decisionRefs(ix, action)); err != nil {
		return err
	}
	return s.settlePendingsTx(ctx, tx, task, round, "待办已处理")
}

// changeOfTool 是工具对应的变更类型（非写工具为空串）。
func changeOfTool(tool string) string {
	switch tool {
	case workertools.ToolCreate:
		return model.ChangeCreate
	case workertools.ToolPatch:
		return model.ChangeModify
	}
	return ""
}

// applyAnswerTx 落库一条人工回答（契约 12.4）：正文加密，事件不记正文。
func (s *Scheduler) applyAnswerTx(ctx context.Context, tx *sql.Tx, task *model.Task, wt *model.WorkerTask, in executionDecision, hash string, pre *decisionFacts) error {
	req := in.req
	round := wt.ExecutionRound
	fresh, err := s.store.GetWorkerInteractionTx(ctx, tx, task.ID, round, in.interactionID)
	if err != nil {
		return err
	}
	if fresh == nil || fresh.Kind != workerproto.InteractionQuestion || fresh.Decision != model.InteractSuspend {
		return execConflict("pending_gone", "待办 %s 已经不是待回答的提问", in.interactionID)
	}
	ix := *fresh
	ix.Decision, ix.DecisionAt, ix.Delivered, ix.ExpireReason = model.DecisionAnswer, s.clock.Now(), false, ""
	ix.Answer = req.Answer
	ix.AnswerEnc = ""
	if err := s.store.SaveWorkerInteractionTx(ctx, tx, &ix); err != nil {
		return err
	}
	version := wt.Version + 1
	if _, err := s.store.BumpWorkerVersionTx(ctx, tx, task.ID); err != nil {
		return err
	}
	if err := s.recordDecisionTx(ctx, tx, task.ID, round, req.RequestID, model.DecisionAnswer, hash,
		fmt.Sprintf(`{"version":%d,"interactionId":%q}`, version, ix.InteractionID), version); err != nil {
		return err
	}
	summary := "已回答（人工）：" + clipBytes(ix.Question, 60) + "，待投递"
	if err := s.decisionEventTx(ctx, tx, task.ID, round, summary, decisionRefs(&ix, model.DecisionAnswer)); err != nil {
		return err
	}
	return s.settlePendingsTx(ctx, tx, task, round, "待办已处理")
}

// applyBudgetTx 追加一份预算（契约 12.5）：三项总额同时加，已用量不变，预算版本加 1。
func (s *Scheduler) applyBudgetTx(ctx context.Context, tx *sql.Tx, task *model.Task, wt *model.WorkerTask, in executionDecision, hash string, pre *decisionFacts) error {
	req := in.req
	round := wt.ExecutionRound
	res, err := s.store.ExtendWorkerBudgetTx(ctx, tx, task.ID, round, req.RequestID, hash, pre.binding.BudgetVersion, store.DefaultBudgetShare)
	if err != nil {
		if errors.Is(err, store.ErrBudgetVersion) {
			return execConflict("version_conflict", "追加预算失败：%s", err.Error())
		}
		return err
	}
	if _, err := s.store.BumpWorkerVersionTx(ctx, tx, task.ID); err != nil {
		return err
	}
	if err := s.store.SetWorkerWaitTx(ctx, tx, task.ID, nil, ""); err != nil {
		return err
	}
	if err := s.requeueAfterDecisionTx(ctx, tx, task, round, "已追加预算"); err != nil {
		return err
	}
	if err := s.decisionEventTx(ctx, tx, task.ID, round,
		fmt.Sprintf("已追加预算：模型 +%d、工具 +%d、调试 +%d（预算版本 %d）", store.DefaultBudgetShare.Model, store.DefaultBudgetShare.Tool, store.DefaultBudgetShare.Debug, res.Version),
		pendingRefs(model.PendingIDBudget, model.PendingIDBudget, model.DecisionExtendBudget, "", "")); err != nil {
		return err
	}
	return nil
}

// applyReconcileTx 落库核对结论（契约 12.7）。
func (s *Scheduler) applyReconcileTx(ctx context.Context, tx *sql.Tx, task *model.Task, prof *model.AgentProfile, wt *model.WorkerTask, in executionDecision, hash string, pre *decisionFacts) error {
	req := in.req
	round := wt.ExecutionRound
	if pre.binding.WaitReason == model.WaitSafety {
		version := wt.Version + 1
		if _, err := s.store.BumpWorkerVersionTx(ctx, tx, task.ID); err != nil {
			return err
		}
		if err := s.store.SetWorkerWaitTx(ctx, tx, task.ID, nil, ""); err != nil {
			return err
		}
		if err := s.requeueAfterDecisionTx(ctx, tx, task, round, "安全机制已恢复，重新验证"); err != nil {
			return err
		}
		if err := s.recordDecisionTx(ctx, tx, task.ID, round, req.RequestID, model.DecisionReconcile, hash,
			fmt.Sprintf(`{"version":%d,"resolution":"recheck"}`, version), version); err != nil {
			return err
		}
		return s.decisionEventTx(ctx, tx, task.ID, round, "已重新核对安全机制：继续执行",
			pendingRefs(model.PendingIDSafety, model.PendingIDSafety, model.DecisionReconcile, "", ""))
	}
	// 待核对的动作：unknown 与未消解的失败，按登记顺序。
	all, err := s.store.ListWorkerActionsTx(ctx, tx, task.ID, round)
	if err != nil {
		return err
	}
	items := reconcileActions(all)
	version := wt.Version + 1
	summary := "已确认现场，继续执行"
	if req.Resolution == model.ResolutionReplan {
		summary = "已重新规划：旧许可作废，按剩余目标另建续作"
	}
	for _, a := range items {
		a.Reconciled = req.Resolution
		if a.Status == model.ActionUnknown && a.WriteAction() && req.Resolution == model.ResolutionKeep {
			// 确认现场：写入结果按此刻的文件核对（契约 12.7）。等于预期写后摘要才算补上了回执。
			if pre.scene.current[reconcileKey(a)] == a.ExpectedDigest && a.ExpectedDigest != "" {
				a.Status, a.AfterDigest = model.ActionConfirmed, a.ExpectedDigest
				a.ResultCode, a.ResultSummary = workertools.CodeOK, "核对后确认写入已生效"
			}
		}
		if err := s.store.SaveWorkerActionTx(ctx, tx, a); err != nil {
			return err
		}
	}
	if req.Resolution == model.ResolutionReplan {
		// 作废所有还没消费的授权与还没投递的决定；旧会话不再引用，剩余目标存进绑定。
		if err := s.expireUndeliveredTx(ctx, tx, task.ID, round, model.ExpireReplan); err != nil {
			return err
		}
		if err := s.store.SetWorkerReplanGoalTx(ctx, tx, task.ID, round, strings.TrimSpace(model.MaskKeyInText(req.RemainingGoal))); err != nil {
			return err
		}
		empty, zero, noSession := "", int64(0), false
		if _, err := s.store.UpdateWorkerBindingTx(ctx, tx, task.ID, round, store.WorkerBindingPatch{SessionID: &empty, Cursor: &zero, HasSession: &noSession}); err != nil {
			return err
		}
	} else if pre.scene != nil && pre.scene.lower != nil && req.AcceptedActiveMs != nil {
		// 确认采用展示的下界：记为这一尝试的活动时长。
		ms := *req.AcceptedActiveMs
		if _, err := s.store.UpdateWorkerBindingTx(ctx, tx, task.ID, round, store.WorkerBindingPatch{ActiveMs: &ms}); err != nil {
			return err
		}
		summary += fmt.Sprintf("；活动时长采用核实的下界 %d 毫秒（可能遗漏的离线区间未计入）", ms)
	}
	if _, err := s.store.BumpWorkerVersionTx(ctx, tx, task.ID); err != nil {
		return err
	}
	if err := s.store.SetWorkerWaitTx(ctx, tx, task.ID, nil, ""); err != nil {
		return err
	}
	if err := s.requeueAfterDecisionTx(ctx, tx, task, round, summary); err != nil {
		return err
	}
	if err := s.recordDecisionTx(ctx, tx, task.ID, round, req.RequestID, model.DecisionReconcile, hash,
		fmt.Sprintf(`{"version":%d,"resolution":%q}`, version, req.Resolution), version); err != nil {
		return err
	}
	return s.decisionEventTx(ctx, tx, task.ID, round, summary,
		pendingRefs(model.PendingIDReconcile, model.PendingIDReconcile, model.DecisionReconcile, "", ""))
}

// 调用号可跨回合复用，不能拿另一回合的现场确认本次写入。
func reconcileKey(a *model.WorkerAction) store.ActionKey {
	return store.ActionKey{ScopeID: a.ScopeID, SessionID: a.SessionID, TurnID: a.TurnID, CallID: a.CallID}
}

// settlePendingsTx 在一条待办处理后核对还剩下的待办：都处理完了才解除等待连接并放回排队；
// 还有没处理的保持暂停，等待细因取剩下的主因（契约 12.3）。
func (s *Scheduler) settlePendingsTx(ctx context.Context, tx *sql.Tx, task *model.Task, round int, reason string) error {
	ixs, err := s.store.ListWorkerInteractionsTx(ctx, tx, task.ID, round, model.InteractSuspend)
	if err != nil {
		return err
	}
	kinds := map[string]int{}
	for _, ix := range ixs {
		if ix.ExpireReason == "" {
			kinds[ix.Kind]++
		}
	}
	if r := primaryWaitReason(kinds); r != "" {
		return s.store.SetWorkerWaitTx(ctx, tx, task.ID, nil, r)
	}
	if err := s.store.SetWorkerWaitTx(ctx, tx, task.ID, nil, ""); err != nil {
		return err
	}
	return s.requeueAfterDecisionTx(ctx, tx, task, round, reason)
}

// requeueAfterDecisionTx 把停在已暂停的任务放回排队（同一事务里的专用迁移）。
func (s *Scheduler) requeueAfterDecisionTx(ctx context.Context, tx *sql.Tx, task *model.Task, round int, reason string) error {
	cur, err := s.store.GetTask(ctx, task.ID)
	if err != nil {
		return err
	}
	if cur.State != model.TaskPaused {
		return nil
	}
	_, err = s.store.TransitionTx(ctx, tx, task.ID, model.TaskQueued, reason, model.SourceUser)
	return err
}

// ---- 收紧权限（契约 12.6） ----

// restrictExecution 在循环 goroutine 里处理收紧权限的请求。
func (s *Scheduler) restrictExecution(taskID int64, req model.ExecutionRestrict) (*model.ExecutionSnapshot, error) {
	ctx := context.Background()
	task, _, err := s.managedTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if !validRequestID(req.RequestID) {
		return nil, execInvalid("请求编号不能为空，也不能超过 128 个字符")
	}
	if req.Execution == nil {
		return nil, execInvalid("请给出要收紧的执行策略")
	}
	hash := model.RestrictHash(req)
	if prev, err := s.store.GetWorkerDecisionTx(ctx, nil, taskID, req.RequestID); err != nil {
		return nil, err
	} else if prev != nil {
		if prev.Action != model.DecisionRestrict || prev.RequestHash != hash {
			return nil, execConflict("decision_conflict", "请求编号已用于其他决定")
		}
		return s.executionSnapshot(ctx, taskID)
	}
	pre, err := s.restrictPrecheck(ctx, task, req)
	if err != nil {
		return nil, err
	}
	stopRunning := false
	parkDetail := ""
	err = s.store.InTx(ctx, func(tx *sql.Tx) error {
		wt, err := s.store.WorkerTaskTx(ctx, tx, task.ID)
		if err != nil {
			return err
		}
		if wt == nil {
			return execNotFound("任务（编号 %d）没有受管执行的记录", task.ID)
		}
		round := wt.ExecutionRound
		if prev, err := s.store.GetWorkerDecisionTx(ctx, tx, task.ID, req.RequestID); err != nil {
			return err
		} else if prev != nil {
			if prev.RequestHash != hash || prev.Action != model.DecisionRestrict {
				return execConflict("decision_conflict", "请求编号 %s 已带着不同的内容处理过", req.RequestID)
			}
			return nil
		}
		if task.State.Terminal() {
			return execConflict("pending_gone", "任务已经结束（%s），不能再收紧权限", task.State)
		}
		if req.Round != round || req.Version != wt.Version {
			return execConflict("version_conflict", "快照已过期（请求的是轮次 %d、版本 %d，现在是轮次 %d、版本 %d），请刷新后重试",
				req.Round, req.Version, round, wt.Version)
		}
		text, digest := pre.policy.CanonicalJSON()
		if err := s.store.RestrictWorkerPolicyTx(ctx, tx, task.ID, round, pre.binding.PolicyVersion, text, digest); err != nil {
			if errors.Is(err, store.ErrWorkerConflict) {
				return execConflict("version_conflict", "策略版本已变化，请刷新后重试")
			}
			return err
		}
		// 还没消费的一次性授权作废（含还没投递的）。
		ixs, err := s.store.ListWorkerInteractionsTx(ctx, tx, task.ID, round, model.InteractApproveOnce)
		if err != nil {
			return err
		}
		voided := 0
		for _, ix := range ixs {
			if ix.Consumed || ix.ExpireReason != "" {
				continue
			}
			ix.ExpireReason, ix.AuthorizationID = model.ExpireRestricted, ""
			if err := s.store.SaveWorkerInteractionTx(ctx, tx, ix); err != nil {
				return err
			}
			voided++
		}
		if _, err := s.store.BumpWorkerVersionTx(ctx, tx, task.ID); err != nil {
			return err
		}
		version := wt.Version + 1
		if err := s.recordDecisionTx(ctx, tx, task.ID, round, req.RequestID, model.DecisionRestrict, hash,
			fmt.Sprintf(`{"version":%d,"policyDigest":%q}`, version, digest), version); err != nil {
			return err
		}
		if err := s.decisionEventTx(ctx, tx, task.ID, round,
			fmt.Sprintf("策略已收紧（策略版本 %d，作废未消费的授权 %d 项）", pre.binding.PolicyVersion+1, voided),
			fmt.Sprintf(`{"action":%q,"policyDigest":%q,"policyVersion":%d}`, model.DecisionRestrict, digest, pre.binding.PolicyVersion+1)); err != nil {
			return err
		}
		// 在途的这一代按暂停停止（契约 12.6）：在途工具按 T506 的停止规则结束，由使用者决定是否继续；
		// 队列中的任务带着新策略等待启动，已暂停的任务保持暂停。
		if task.State == model.TaskRunning {
			stopRunning = true
		}
		// 旧会话含已撤权的内容时不能续接：停在待核对，只提供重新规划。
		if pre.revokedRead != "" {
			parkDetail = "旧会话读过已撤权的内容（" + pre.revokedRead + "），不能继续发送该上下文：请重新规划"
			if !task.State.Terminal() && task.State != model.TaskRunning {
				if _, err := s.store.TransitionTx(ctx, tx, task.ID, model.TaskPaused, "策略收紧："+parkDetail, model.SourceUser); err != nil && !errors.Is(err, store.ErrInvalidTransition) {
					return err
				}
				if err := s.store.SetWorkerWaitTx(ctx, tx, task.ID, nil, model.WaitReconcile); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if stopRunning {
		if rt := s.running[taskID]; rt != nil && rt.managed != nil {
			// 旧会话含已撤权的内容：收尾时停在待核对。
			if parkDetail != "" {
				rt.managed.afterStop = model.WaitReconcile
				rt.managed.afterStopDetail = parkDetail
			}
			s.requestStop(rt, stopRestrict)
		}
	}
	s.notify(taskID)
	return s.executionSnapshot(ctx, taskID)
}

// restrictFacts 是收紧权限预检的结果。
type restrictFacts struct {
	binding     *model.WorkerBinding
	policy      model.ExecutionPolicy
	revokedRead string
}

// restrictPrecheck 核对只能收紧（契约 12.6）：给出的数组都是当前策略的子集，必交物不许改。
func (s *Scheduler) restrictPrecheck(ctx context.Context, task *model.Task, req model.ExecutionRestrict) (*restrictFacts, error) {
	wt, err := s.store.GetWorkerTaskTx(ctx, nil, task.ID)
	if err != nil {
		return nil, err
	}
	if wt == nil {
		wt = &model.WorkerTask{ExecutionRound: 1, Version: 1}
	}
	if req.Round != wt.ExecutionRound || req.Version != wt.Version {
		return nil, execConflict("version_conflict", "快照已过期，请刷新后重试")
	}
	binding, err := s.store.GetWorkerBindingTx(ctx, nil, task.ID, wt.ExecutionRound)
	if err != nil {
		return nil, err
	}
	if binding == nil {
		return nil, execNotFound("任务（编号 %d）没有受管执行的绑定", task.ID)
	}
	old, err := workertools.ParsePolicy(binding.Policy)
	if err != nil {
		return nil, execInvalid("冻结的策略无法解析")
	}
	given := *req.Execution
	// 先规范化给出的部分：它自己是合法的策略（会带回缺省的目录）。
	norm, err := workertools.NormalizePolicy(&given)
	if err != nil {
		return nil, &model.ExecutionError{Status: 422, Code: "execution_invalid", Message: err.Error()}
	}
	subset := func(name string, want, cur []string) error {
		for _, r := range want {
			if !workertools.InRoots(cur, r) {
				return &model.ExecutionError{Status: 422, Code: "execution_invalid",
					Message: fmt.Sprintf("只能收紧：%s 里的 %q 不在当前策略里", name, r)}
			}
		}
		return nil
	}
	merged := old
	if given.ReadRoots != nil {
		if err := subset("readRoots", norm.ReadRoots, old.ReadRoots); err != nil {
			return nil, err
		}
		merged.ReadRoots = norm.ReadRoots
	}
	if given.WriteRoots != nil {
		if err := subset("writeRoots", norm.WriteRoots, old.WriteRoots); err != nil {
			return nil, err
		}
		merged.WriteRoots = norm.WriteRoots
	}
	if given.CreateRoots != nil {
		if err := subset("createRoots", norm.CreateRoots, old.CreateRoots); err != nil {
			return nil, err
		}
		merged.CreateRoots = norm.CreateRoots
	}
	if given.ModifyRoots != nil {
		if err := subset("modifyRoots", norm.ModifyRoots, old.ModifyRoots); err != nil {
			return nil, err
		}
		merged.ModifyRoots = norm.ModifyRoots
	}
	if given.DebugCheckIDs != nil {
		for _, id := range norm.DebugCheckIDs {
			found := false
			for _, o := range old.DebugCheckIDs {
				if o == id {
					found = true
					break
				}
			}
			if !found {
				return nil, &model.ExecutionError{Status: 422, Code: "execution_invalid",
					Message: fmt.Sprintf("只能收紧：debugCheckIds 里的 %q 不在当前策略里", id)}
			}
		}
		merged.DebugCheckIDs = norm.DebugCheckIDs
	}
	if given.RequiredFiles != nil {
		a, _ := json.Marshal(norm.RequiredFiles)
		b, _ := json.Marshal(old.RequiredFiles)
		if string(a) != string(b) {
			return nil, &model.ExecutionError{Status: 422, Code: "execution_invalid", Message: "收紧权限不能修改必交物"}
		}
	}
	// 收紧之后免批目录仍要在写范围内（本来就在旧的范围里，旧的范围只会变小）。
	final, err := workertools.NormalizePolicy(&merged)
	if err != nil {
		return nil, &model.ExecutionError{Status: 422, Code: "execution_invalid", Message: err.Error()}
	}
	f := &restrictFacts{binding: binding, policy: final}
	// 这一轮已经成功读过、此刻落在新可读范围之外的路径：旧会话含已撤权的内容。
	acts, err := s.store.ListWorkerActionsTx(ctx, nil, task.ID, wt.ExecutionRound, model.ActionConfirmed)
	if err != nil {
		return nil, err
	}
	for _, a := range acts {
		if a.SessionID != binding.SessionID || (a.Tool != workertools.ToolRead && a.Tool != workertools.ToolList && a.Tool != workertools.ToolSearch) {
			continue
		}
		if !workertools.InRoots(final.ReadRoots, a.Target) {
			f.revokedRead = a.Target
			break
		}
	}
	return f, nil
}

// voidDecisionsOnCancel 在任务被取消时作废未消费的许可与未投递的决定（契约 12.9）：expire_reason = cancelled。
func (s *Scheduler) voidDecisionsOnCancel(ctx context.Context, taskID int64) {
	wt, err := s.store.GetWorkerTaskTx(ctx, nil, taskID)
	if err != nil || wt == nil {
		return
	}
	_ = s.store.InTx(ctx, func(tx *sql.Tx) error {
		ixs, err := s.store.ListWorkerInteractionsTx(ctx, tx, taskID, wt.ExecutionRound)
		if err != nil {
			return err
		}
		for _, ix := range ixs {
			if ix.Consumed || ix.ExpireReason != "" {
				continue
			}
			switch ix.Decision {
			case model.InteractSuspend, model.InteractApproveOnce, model.InteractDeny, model.InteractAnswer:
			default:
				continue
			}
			ix.ExpireReason, ix.AuthorizationID, ix.Answer, ix.AnswerEnc = model.ExpireCancelled, "", "", ""
			if err := s.store.SaveWorkerInteractionTx(ctx, tx, ix); err != nil {
				return err
			}
		}
		return s.store.SetWorkerWaitTx(ctx, tx, taskID, nil, "")
	})
}

// ---- 现场与快照（契约 12.1） ----

// fileDigest 读工作根里一个文件此刻的摘要；不存在记 absent。
func (s *Scheduler) fileDigest(cwd, rel string) (string, error) {
	if rel == "" {
		return "", nil
	}
	eng, err := workertools.Open(cwd, s.managedExcludeDirs())
	if err != nil {
		return "", nil
	}
	defer eng.Close()
	existed, digest, err := eng.Baseline(rel)
	if err != nil {
		return "", nil
	}
	if !existed {
		return "absent", nil
	}
	return digest, nil
}

// safetyProblem 重验 TGW 自己的保护机制：发行清单、工作根身份、冻结策略（契约 12.7）。
func (s *Scheduler) safetyProblem(task *model.Task, binding *model.WorkerBinding) string {
	if _, err := agent.ReadManifest(s.managedDir()); err != nil {
		return "发行清单不可用：" + err.Error()
	}
	if _, err := workertools.ParsePolicy(binding.Policy); err != nil {
		return "冻结的策略不可用：" + err.Error()
	}
	eng, err := workertools.Open(task.Cwd, s.managedExcludeDirs())
	if err != nil {
		return "工作根打不开：" + err.Error()
	}
	defer eng.Close()
	if err := eng.CheckIdentity(binding.RootIdentity); err != nil {
		return "工作根身份已变化：" + err.Error()
	}
	return ""
}

// safetyCode 取当前安全待办的代码（safety 中断把代码记在 preview 上）。
func (s *Scheduler) safetyCode(ctx context.Context, taskID int64, round int) string {
	ixs, err := s.store.ListWorkerInteractionsTx(ctx, nil, taskID, round, model.InteractSuspend)
	if err != nil {
		return ""
	}
	for _, ix := range ixs {
		if ix.Kind == workerproto.InteractionSafety {
			return ix.Preview
		}
	}
	return ""
}

// reconcileActions 列出待核对的动作：本轮里 unknown 的动作与没有消解的失败，按登记顺序（契约 12.7）。
func reconcileActions(all []*model.WorkerAction) []*model.WorkerAction {
	out := []*model.WorkerAction{}
	for i, a := range all {
		if a.Reconciled != "" {
			continue
		}
		isCheck := a.Tool == workertools.ToolCheck
		switch {
		case a.Status == model.ActionUnknown:
			out = append(out, a)
		case a.Status == model.ActionFailed && findResolver(all, i) == nil:
			out = append(out, a)
		case a.Status == model.ActionConfirmed && isCheck && a.ResultCode == workertools.CodeCheckFailed && findResolver(all, i) == nil:
			out = append(out, a)
		}
	}
	return out
}

// lowerBound 是当前核对里活动时长未核实的下界（重启时进程还活着留下的下界；没有则 nil）。
func (s *Scheduler) activeLowerBound(ctx context.Context, taskID int64) *int64 {
	evs, err := s.store.ListWorkerEventsTx(ctx, nil, taskID, 0, 2000)
	if err != nil {
		return nil
	}
	for i := len(evs) - 1; i >= 0; i-- {
		e := evs[i]
		if e.Kind != model.WorkerEventStop {
			continue
		}
		var refs map[string]any
		if json.Unmarshal([]byte(e.Refs), &refs) != nil || refs["waitReason"] != model.WaitReconcile {
			continue
		}
		if v, ok := refs["activeLowerBoundMs"].(float64); ok {
			ms := int64(v)
			return &ms
		}
		return nil
	}
	return nil
}

// reconcileState 拼出核对现场：待核对的动作与此刻的文件摘要、现场摘要、下界、keep 是否可用（契约 12.7）。
func (s *Scheduler) reconcileState(ctx context.Context, task *model.Task, prof *model.AgentProfile, binding *model.WorkerBinding, round int) (*reconcileScene, error) {
	all, err := s.store.ListWorkerActionsTx(ctx, nil, task.ID, round)
	if err != nil {
		return nil, err
	}
	pending := reconcileActions(all)
	scene := &reconcileScene{items: make([]model.ReconcileItem, 0, len(pending)), current: make(map[store.ActionKey]string, len(pending))}
	for _, a := range pending {
		cur := ""
		if a.WriteAction() {
			cur, _ = s.fileDigest(task.Cwd, a.Target)
		}
		scene.current[reconcileKey(a)] = cur
		scene.items = append(scene.items, model.ReconcileItem{
			CallID: a.CallID, Tool: a.Tool, Target: a.Target, Status: a.Status, Before: a.BeforeDigest,
			Expected: a.ExpectedDigest, Current: cur, ResultCode: a.ResultCode,
		})
	}
	if binding.WaitingGeneration != nil {
		scene.lower = s.activeLowerBound(ctx, task.ID)
	}
	gen := 0
	if binding.WaitingGeneration != nil {
		gen = *binding.WaitingGeneration
	}
	scene.digest = model.SceneDigest(round, gen, scene.items, scene.lower)
	policy, err := managedPolicy(binding)
	if err != nil {
		scene.keepWhy = "冻结策略不可用"
		return scene, nil
	}
	for _, a := range all {
		if a.SessionID == binding.SessionID && a.Status == model.ActionConfirmed && (a.Tool == workertools.ToolRead || a.Tool == workertools.ToolSearch || a.Tool == workertools.ToolList) && !workertools.InRoots(policy.ReadRoots, a.Target) {
			scene.keepWhy = "旧会话读过已撤权的内容"
			return scene, nil
		}
	}
	// keep：会话还在、端点没变、保护机制可用（契约 12.7）。
	switch {
	case binding.SessionID == "":
		scene.keepWhy = "没有可以续接的会话"
	case s.endpointChanged(prof, binding):
		scene.keepWhy = "网关接入地址已变化，旧会话不可续接"
	default:
		if why := s.safetyProblem(task, binding); why != "" {
			scene.keepWhy = why
		} else {
			scene.keepOK = true
		}
	}
	return scene, nil
}

// endpointChanged 报告网关接入地址是否与创建会话时的不同。
func (s *Scheduler) endpointChanged(prof *model.AgentProfile, binding *model.WorkerBinding) bool {
	if binding.BaseURL == "" {
		return false
	}
	in, err := s.buildManagedInput(prof)
	if err != nil {
		return true
	}
	return binding.BaseURL != in.baseURL
}

// ExecutionSnapshot 读出任务此刻的执行快照（契约 12.1；详情接口与决定接口共用）。只读库与文件。
func (s *Scheduler) ExecutionSnapshot(ctx context.Context, taskID int64) (*model.ExecutionSnapshot, error) {
	return s.executionSnapshot(ctx, taskID)
}

func (s *Scheduler) executionSnapshot(ctx context.Context, taskID int64) (*model.ExecutionSnapshot, error) {
	task, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	wt, err := s.store.GetWorkerTaskTx(ctx, nil, taskID)
	if err != nil {
		return nil, err
	}
	if wt == nil {
		wt = &model.WorkerTask{ExecutionRound: 1, Version: 1}
	}
	round := wt.ExecutionRound
	binding, err := s.store.GetWorkerBindingTx(ctx, nil, taskID, round)
	if err != nil || binding == nil {
		return nil, err
	}
	snap := &model.ExecutionSnapshot{
		Round: round, Version: wt.Version, PolicyDigest: binding.PolicyDigest, PolicyVersion: binding.PolicyVersion,
		WaitReason: binding.WaitReason, Pending: []model.ExecutionPending{}, Artifacts: []model.ExecutionArtifact{}, LastSeq: wt.LastSeq,
		Budget: model.ExecutionBudget{
			Limit:     model.BudgetVec{Model: binding.BudgetModel, Tool: binding.BudgetTool, Debug: binding.BudgetDebug},
			Used:      model.BudgetVec{Model: binding.UsedModel, Tool: binding.UsedTool, Debug: binding.UsedDebug},
			Remaining: binding.BudgetLeft(), Attempt: binding.Attempt, ActiveMs: binding.ActiveMs,
		},
	}
	if json.Valid([]byte(binding.Baseline)) {
		snap.Baseline = json.RawMessage(binding.Baseline)
	}
	if p, err := workertools.ParsePolicy(binding.Policy); err == nil {
		snap.Policy = &p
	}
	var prof *model.AgentProfile
	if task.AgentID != nil {
		if pr, err := s.store.GetAgent(ctx, *task.AgentID); err == nil {
			prof = pr
			snap.Budget.MaxRunMs = prof.MaxRunMS
		}
	}
	snap.Artifacts = s.executionArtifacts(ctx, task, binding, round)
	if task.State != model.TaskPaused || !binding.Waiting() {
		return snap, nil
	}
	ixs, err := s.store.ListWorkerInteractionsTx(ctx, nil, taskID, round, model.InteractSuspend)
	if err != nil {
		return nil, err
	}
	switch binding.WaitReason {
	case model.WaitApproval, model.WaitQuestion:
		for _, ix := range ixs {
			if ix.ExpireReason == "" && (ix.Kind == workerproto.InteractionApproval || ix.Kind == workerproto.InteractionQuestion) {
				snap.Pending = append(snap.Pending, pendingOf(ix, binding))
			}
		}
	case model.WaitBudget:
		left := binding.BudgetLeft()
		b := snap.Budget
		snap.Pending = append(snap.Pending, model.ExecutionPending{
			InteractionID: model.PendingIDBudget, Kind: model.PendingIDBudget, Actions: []string{model.DecisionExtendBudget},
			Budget: &b, Summary: fmt.Sprintf("预算已用完（还剩 模型 %d、工具 %d、调试 %d）：追加一份可继续", left.Model, left.Tool, left.Debug),
		})
	case model.WaitReconcile:
		if prof != nil {
			scene, err := s.reconcileState(ctx, task, prof, binding, round)
			if err != nil {
				return nil, err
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
			if ix.Kind == workerproto.InteractionSafety {
				code = ix.Preview
			}
		}
		snap.Pending = append(snap.Pending, model.ExecutionPending{
			InteractionID: model.PendingIDSafety, Kind: model.PendingIDSafety, Actions: []string{model.DecisionReconcile},
			ExpectedDigest: model.SafetyDigest(code), Code: code, Summary: "引擎的安全检查不可用（" + code + "）",
		})
	}
	return snap, nil
}

func canApprove(ix *model.WorkerInteraction, b *model.WorkerBinding) bool {
	p, err := managedPolicy(b)
	if err != nil || changeOfTool(ix.Tool) == "" || ix.RootIdentity != b.RootIdentity {
		return false
	}
	d, _ := workertools.Classify(p, "", ix.Target, changeOfTool(ix.Tool))
	return d == workertools.Human && ix.Preview != "" && ix.AfterDigest != ""
}

// pendingOf 把一条待决的待办投影成快照里的一条（契约 12.1）。
func pendingOf(ix *model.WorkerInteraction, b *model.WorkerBinding) model.ExecutionPending {
	p := model.ExecutionPending{
		InteractionID: ix.InteractionID, Kind: ix.Kind,
		Source: &model.ExecutionSource{RunID: ix.RunID, TurnID: ix.TurnID},
	}
	switch ix.Kind {
	case workerproto.InteractionApproval:
		p.ExpectedDigest = model.PendingDigest(ix)
		p.Actions = []string{model.DecisionDeny}
		if canApprove(ix, b) {
			p.Actions = []string{model.DecisionApproveOnce, model.DecisionDeny}
			p.Diff = ix.Preview
		}
		p.Tool, p.Path, p.Before, p.After = ix.Tool, ix.Target, ix.BeforeDigest, ix.AfterDigest
		p.Summary = strings.TrimSpace("请求执行 " + ix.Tool + " " + ix.Target)
	case workerproto.InteractionQuestion:
		p.Actions = []string{model.DecisionAnswer}
		p.Question = ix.Question
		_ = json.Unmarshal([]byte(ix.Options), &p.Options)
		if p.Options == nil {
			p.Options = []string{}
		}
		p.Summary = "引擎提问：" + clipBytes(ix.Question, 120)
	}
	return p
}

// executionArtifacts 列出必交物的现状（契约 12.1）。
func (s *Scheduler) executionArtifacts(ctx context.Context, task *model.Task, binding *model.WorkerBinding, round int) []model.ExecutionArtifact {
	out := []model.ExecutionArtifact{}
	policy, err := workertools.ParsePolicy(binding.Policy)
	if err != nil || len(policy.RequiredFiles) == 0 {
		return out
	}
	base := map[string]baselineFile{}
	var blob struct {
		Files []baselineFile `json:"files"`
	}
	if json.Unmarshal([]byte(binding.Baseline), &blob) == nil {
		for _, f := range blob.Files {
			base[f.Path] = f
		}
	}
	acts, _ := s.store.ListWorkerActionsTx(ctx, nil, task.ID, round, model.ActionConfirmed)
	receipt := map[string]string{}
	for _, a := range acts {
		if a.WriteAction() {
			receipt[strings.ToLower(a.Target)] = a.AfterDigest
		}
	}
	for _, rf := range policy.RequiredFiles {
		a := model.ExecutionArtifact{Path: rf.Path, Change: rf.Change, Before: "absent"}
		if bf, ok := base[rf.Path]; ok && bf.Existed {
			a.Before = bf.Digest
		}
		cur, _ := s.fileDigest(task.Cwd, rf.Path)
		a.After = cur
		if got, ok := receipt[strings.ToLower(rf.Path)]; ok {
			a.Source = "engine"
			if cur == got {
				a.Status = "delivered"
			} else {
				a.Status = "changed"
			}
		} else if cur != a.Before {
			a.Source = "external"
			a.Status = "changed"
		} else {
			a.Source = "none"
			if cur == "absent" {
				a.Status = "missing"
			} else {
				a.Status = "delivered"
			}
		}
		out = append(out, a)
	}
	return out
}
