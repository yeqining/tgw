package scheduler

// 受管执行的裁决与收尾（契约第 3 节）。
//
// 裁决顺序（契约第 3 节的表，从上到下）：
//
//	1. 调度器已接受的停止原因（暂停、取消、让路、关闭、超时）优先——取消先于其他；
//	2. 结果不确定（与发行清单不符、协议错误、超时、没有可信的退出记录）→ paused，细因 reconcile；
//	   例外：指令还没发出时宿主不可能有副作用，那是已确认的安全失败；
//	3. SDK Interrupted 且待办可核实 → paused，细因 approval / question / safety，不走失败重试；
//	4. Completed、退出 0、终帧唯一、无未决待办、工具与交付核验通过 → done / success；
//	5. 非零退出且最后一条模型调用符合原额度规则 → waiting_quota / quota；
//	6. 其余已确认的安全失败 → queued 或 failed（002 的一次自动重试）。
//
// 终帧 limited 的三种（契约 9.3）：TGW 的预算拒绝（detail 是 tgw_budget，且这次执行里 TGW 确实拒绝过
// 预扣）→ paused，细因 budget，等人追加一整份或取消（FR-518）；许可不确定（detail 是
// permit_uncertain）→ paused，细因 reconcile；引擎自带的限制与对不上的说法 → paused，细因 reconcile。
//
// judgeManaged 是纯函数（输入事实与调用记录，输出判定），finishManaged 负责把事实收齐并交给
// conclude——任务迁移、执行记录、用量与 worker_* 的收尾记录在同一个事务里。

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"tgw/internal/agent"
	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workerproto"
	"tgw/internal/workertools"
)

// managedFacts 是裁决需要的全部事实。纯函数 judgeManaged 的输入。
type managedFacts struct {
	afterStop, afterStopDetail string
	// stop 是调度器已接受的停止原因（stopPause 等）；空串表示宿主是自己结束的。
	stop string
	// mode 是这一代的启动模式（new / resume / continue）。
	mode string
	// workStarted 表示这一代有可能产生副作用：指令已发出，或这一代本就在恢复原回合（resume）。
	workStarted bool
	// end 是收到的终帧；nil 表示没有收到。
	end *workerproto.EndBody
	// exitCode 是进程退出码；nil 表示没能取到；被本端终止时是 -1。
	exitCode *int
	// protoErr 是协议错误；timedOut 表示握手或关键控制应答超时。
	protoErr error
	timedOut bool
	incompat string
	// kinds 是这次执行里收到的待办种类与条数。
	kinds map[string]int
	// pendingKnown 报告终帧列出的每个待办是否都在这次执行里收到过（挂起终帧必须可核实）。
	pendingKnown bool
	// seenPending 是这次执行里收到过的 SDK 交互号；终帧的 pending 必须是它的子集。
	// graceExpired 表示给宿主收尾的宽限期到了，进程被本端终止。
	graceExpired bool
	// budgetDenied 为真表示这次执行里 TGW 确实以「余额不足」拒绝过预扣；reservesDenied 是拒绝过的次数
	// （含提交号不符、参数冲突）。终帧报告 tgw_budget 时用它们核对宿主的说法：TGW 没有以余额不足
	// 拒绝过，就不是预算的事，不能把任务停在等人追加预算上。
	budgetDenied   bool
	reservesDenied int
	// usage 是收尾时对账得到的事实（契约 9.7）。网关有记录没有预扣、或有关联不明的调用时是缺陷：
	// 没有调度器停止原因的执行进核对（不能悄悄算成功）。
	usage usageReconcile
	// tools 是收尾时关于工具动作的事实（契约 11.4）：结果不明的动作、未消解的失败。
	tools toolFacts
}

// toolFacts 是收尾裁决要的工具动作事实（契约第 11.4 节）。
type toolFacts struct {
	// unknownWrites：没有回执的写动作（进程在写与回执之间消失）。不能自动重做。
	unknownWrites int
	// unknownChecks：没有回执的调试检查（检查执行到一半进程消失）。
	unknownChecks int
	// unknownContext：没有回执的资料工具动作（T511：结果不可证，不能复用或补造）。
	unknownContext int
	// unresolved：按消解规则找不到后续成功回执的失败（读、写、检查与其他）。
	unresolved int
}

// settleToolActionsTx 把这一轮里停在 running 的动作改成 unknown，并算出收尾裁决要的事实。
// 用调用方的事务（tx 为 nil 时 store 自己开一个）：重启恢复时它已经在事务里，不能再开第二个。
func (s *Scheduler) settleToolActionsTx(ctx context.Context, tx *sql.Tx, taskID int64, round int) (toolFacts, error) {
	running, err := s.store.ListWorkerActionsTx(ctx, tx, taskID, round, model.ActionRunning)
	if err != nil {
		return toolFacts{}, err
	}
	for _, a := range running {
		a.Status = model.ActionUnknown
		a.ResultCode, a.ResultSummary = workertools.CodeIO, "进程结束前没有写回回执"
		if err := s.store.SaveWorkerActionTx(ctx, tx, a); err != nil {
			return toolFacts{}, err
		}
	}
	all, err := s.store.ListWorkerActionsTx(ctx, tx, taskID, round, model.ActionConfirmed, model.ActionFailed, model.ActionUnknown)
	if err != nil {
		return toolFacts{}, err
	}
	facts, resolved := classifyActions(all)
	// 消解证据写回动作行：原失败保留，resolved_by 指向后续成功回执（契约 11.4）。
	for _, a := range all {
		if by := resolved[actionKeyText(a)]; by != "" && a.ResolvedBy != by {
			a.ResolvedBy = by
			if err := s.store.SaveWorkerActionTx(ctx, tx, a); err != nil {
				return toolFacts{}, err
			}
		}
	}
	return facts, nil
}

// actionKeyText 是动作键的文字形式（session/turn/call），消解证据用它指向后续成功回执。
func actionKeyText(a *model.WorkerAction) string {
	return a.SessionID + "/" + a.TurnID + "/" + a.CallID
}

// classifyActions 按登记顺序算出结果不明的动作与未消解的失败，并给出每条失败由哪条后续回执消解
// （契约 11.4 的表）。
func classifyActions(all []*model.WorkerAction) (toolFacts, map[string]string) {
	var out toolFacts
	resolved := map[string]string{}
	for i, a := range all {
		if a.Reconciled != "" {
			continue
		}
		isCheck := a.Tool == workertools.ToolCheck
		switch a.Status {
		case model.ActionUnknown:
			if a.WriteAction() {
				out.unknownWrites++
			} else if isCheck {
				out.unknownChecks++
			} else if workertools.IsContextTool(a.Tool) {
				out.unknownContext++
			}
		case model.ActionFailed:
			if r := findResolver(all, i); r != nil {
				resolved[actionKeyText(a)] = actionKeyText(r)
			} else {
				out.unresolved++
			}
		case model.ActionConfirmed:
			// 调试断言失败：执行完成但检查未通过，同样要等同一预设在最终版本上复测通过才算消解。
			if isCheck && a.ResultCode == workertools.CodeCheckFailed {
				if r := findResolver(all, i); r != nil {
					resolved[actionKeyText(a)] = actionKeyText(r)
				} else {
					out.unresolved++
				}
			}
		}
	}
	return out, resolved
}

// findResolver 为第 i 条失败找消解它的后续成功回执（契约 11.4）：
//   - 调试断言失败：同一冻结预设在最终交付版本上复测通过（之后没有别的已确认写回执）；
//   - 保护机制失效（检查因程序替换、固定文件变化、范围变化、撤权而未启动）：不消解；
//   - 写失败：同一目标的后续成功写回执达到原要求（写后摘要等于预期写后摘要）；
//   - 预期写后摘要算不出来的写失败（写前摘要不符）：同工具、同规范化参数的后续成功回执——同样的参数
//     成功，等于达成了原要求；
//   - 其余（含读失败）：同工具、同规范化参数的后续成功回执。
func findResolver(all []*model.WorkerAction, i int) *model.WorkerAction {
	a := all[i]
	if workertools.IsContextTool(a.Tool) {
		return findContextResolver(all, i)
	}
	isCheck := a.Tool == workertools.ToolCheck
	if isCheck {
		if a.Status == model.ActionFailed && a.ResultCode == workertools.CodeDenied {
			return nil
		}
		preset := ""
		if ev := workertools.ParseCheckEvidence(a.Diff); ev != nil {
			preset = ev.Preset
		}
		for j := i + 1; j < len(all); j++ {
			b := all[j]
			if b.Status != model.ActionConfirmed || b.Tool != workertools.ToolCheck || b.Target != a.Target ||
				b.ResultCode != workertools.CodeOK || hasLaterWrite(all, j) {
				continue
			}
			ev := workertools.ParseCheckEvidence(b.Diff)
			if ev != nil && (preset == "" || ev.Preset == preset) {
				return b
			}
		}
		return nil
	}
	for j := i + 1; j < len(all); j++ {
		b := all[j]
		if b.Status != model.ActionConfirmed {
			continue
		}
		if a.WriteAction() {
			// 写的原要求按预期写后摘要核对：后面用哪种写工具达成都算（新建失败后改用修改）。
			if b.WriteAction() && strings.EqualFold(b.Target, a.Target) && a.ExpectedDigest != "" && b.AfterDigest == a.ExpectedDigest {
				return b
			}
			if a.ExpectedDigest == "" && b.Tool == a.Tool && strings.EqualFold(b.Target, a.Target) && b.ArgsDigest == a.ArgsDigest {
				return b
			}
			continue
		}
		if b.Tool != a.Tool {
			continue
		}
		if strings.EqualFold(b.Target, a.Target) && (b.ArgsDigest == a.ArgsDigest ||
			(a.Tool == workertools.ToolRead && b.ArgsDigest == fullReadDigest(a.Target))) {
			return b
		}
	}
	return nil
}

// findContextResolver 为 T511 的资料工具失败找消解它的后续成功回执（t511 第 4.2 节）：
//   - 附件：同轮同授权范围、同附件同冻结版本的后续成功读取，且请求范围覆盖原失败请求范围；
//   - 检索：同轮同授权范围、同规范化参数的后续成功检索。
func findContextResolver(all []*model.WorkerAction, i int) *model.WorkerAction {
	a := all[i]
	ra := model.ParseContextReceiptStored(a.ContextReceipt)
	if ra == nil {
		return nil
	}
	for j := i + 1; j < len(all); j++ {
		b := all[j]
		if b.Status != model.ActionConfirmed || b.Tool != a.Tool || b.Reconciled != "" {
			continue
		}
		rb := model.ParseContextReceiptStored(b.ContextReceipt)
		if rb == nil || rb.PolicyDigest != ra.PolicyDigest {
			continue
		}
		if a.Tool == workertools.ToolContextAttachment {
			if ra.Request == nil || rb.Request == nil || rb.Request.AttachmentID != ra.Request.AttachmentID || rb.Version != ra.Version {
				continue
			}
			if rb.Request.Offset <= ra.Request.Offset && rb.Request.Offset+rb.Request.Length >= ra.Request.Offset+ra.Request.Length {
				return b
			}
			continue
		}
		if b.ArgsDigest == a.ArgsDigest {
			return b
		}
	}
	return nil
}

// hasLaterWrite 报告第 j 条之后还有没有已确认的写回执（有则第 j 条不是最终交付版本上的结果）。
func hasLaterWrite(all []*model.WorkerAction, j int) bool {
	for _, b := range all[j+1:] {
		if b.Status == model.ActionConfirmed && b.WriteAction() {
			return true
		}
	}
	return false
}

// fullReadDigest 是「从字节 0 起整段读」的规范化参数摘要：读失败由这样一次成功读取覆盖时算消解。
func fullReadDigest(target string) string {
	raw, _ := json.Marshal(map[string]string{"path": target})
	c, f := workertools.ParseArgs(workertools.ToolRead, raw)
	if f != nil {
		return ""
	}
	return c.Digest
}

// settleToolActions 是收尾（finishManaged）用的版本：查不到时按最保守的情况算（有结果不明的写入），
// 不能因为查询失败就把它记成没有。
func (s *Scheduler) settleToolActions(ctx context.Context, taskID int64, round int) toolFacts {
	var out toolFacts
	if err := s.store.InTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = s.settleToolActionsTx(ctx, tx, taskID, round)
		return err
	}); err != nil {
		slogErr("收尾时核对工具动作失败", "task", taskID, "err", err)
		return toolFacts{unknownWrites: 1}
	}
	return out
}

// managedVerdict 是裁决结果：任务怎么迁、worker_* 怎么收尾。
type managedVerdict struct {
	verdict
	delivery model.Delivery
	// settle 是这一代进程的收尾状态（concluded / reconcile / aborted）。
	settle string
	detail string
	// waitReason 非空表示任务带着等待连接停下（approval / question / safety / reconcile）。
	waitReason string
	// submissionState 是提交号的新状态。
	submissionState string
}

// waitReasonText 把等待细因写成给人看的话。
func waitReasonText(reason string) string {
	switch reason {
	case model.WaitApproval:
		return "批准"
	case model.WaitQuestion:
		return "回答"
	case model.WaitSafety:
		return "安全机制恢复"
	case model.WaitReconcile:
		return "核对"
	case model.WaitBudget:
		return "追加预算"
	}
	return reason
}

// primaryWaitReason 按契约第 3 节的顺序挑主因：安全、核对、预算、审批、问题。
func primaryWaitReason(kinds map[string]int) string {
	switch {
	case kinds[workerproto.InteractionSafety] > 0:
		return model.WaitSafety
	case kinds[workerproto.InteractionApproval] > 0:
		return model.WaitApproval
	case kinds[workerproto.InteractionQuestion] > 0:
		return model.WaitQuestion
	}
	return ""
}

// exitText 把退出码写成给人看的话。
func exitText(code *int) string {
	if code == nil {
		return "没有取到退出码"
	}
	return "退出码 " + strconv.Itoa(*code)
}

// reconcile 让收尾与交付核验对待核对状态的记录保持一致。
func reconcile(detail string) managedVerdict {
	return managedVerdict{
		verdict: verdict{EndReason: model.RunPaused, Reason: "待核对：" + detail},
		settle:  model.WorkerSettleReconcile, detail: detail, waitReason: model.WaitReconcile, submissionState: model.SubmissionReconcile,
	}
}

// judgeManaged 按契约第 3 节裁决一次受管执行。纯函数。
func judgeManaged(f managedFacts, calls []*model.Call) managedVerdict {
	hasPending := len(f.kinds) > 0
	pendingReason := primaryWaitReason(f.kinds)

	// 1. 调度器已接受的停止原因优先（取消先于其他已受理的停止原因）。
	if f.stop != "" {
		v := managedVerdict{
			verdict:         verdict{EndReason: stopToEndReason(f.stop), Reason: stopToReason(f.stop), Failed: f.stop == stopTimeout},
			settle:          model.WorkerSettleAborted,
			submissionState: model.SubmissionEnded,
		}
		v.detail = "调度器终止：" + f.stop
		if f.end != nil && !f.graceExpired {
			// 宿主收到 cancel 后在收尾宽限期之内自己排空事件、发了终帧并退出：这一代是按终帧收尾的，
			// 不是被终止的。任务的终态仍由停止原因决定（上面的迁移不变），运行记录如实记 concluded。
			v.settle = model.WorkerSettleConcluded
			v.detail = "宿主按 cancel 收尾：" + endSummary(f.end)
		}
		if f.stop == stopRestrict && f.afterStop == model.WaitReconcile {
			return reconcile(f.afterStopDetail)
		}
		if f.stop == stopTimeout {
			v.verdict.EndReason, v.verdict.Failed = model.RunTimeout, true
		}
		if hasPending && f.stop != stopCancel {
			// 手动暂停、停用、让路、关闭与超时都不丢待办：保留等待连接，看板显示「等待批准 / 回答」。
			// 取消先于待办——任务取消后待办不再弹出，等待连接随之解除。让路与关闭会把任务放回调度，
			// 届时 launchManaged 见到等待连接就不再启动它（FR-510：等待不占执行位）。
			v.waitReason = pendingReason
			v.detail += "（有未处理的待办）"
		}
		if f.usage.defect() {
			// 停止原因决定任务怎么迁移；对账异常写进这一代的说明里，事件与运行记录如实记下。
			v.detail += "；对账异常：" + f.usage.defectText()
		}
		if f.tools.unknownWrites > 0 {
			v.detail += fmt.Sprintf("；有 %d 个写入结果不明", f.tools.unknownWrites)
		}
		return v
	}

	// 2. 结果不确定的事实。
	// 对账发现网关有记录没有预扣（闸门漏了或请求不经闸门发出）、或有关联不明的调用（计费关联尚未核实）：
	// 先核对，不能算成功（契约 9.7）；额度判定等其余分支也不越过它。
	if f.usage.defect() {
		return reconcile(f.usage.defectText())
	}
	if f.tools.unknownWrites > 0 || f.tools.unknownChecks > 0 || f.tools.unknownContext > 0 {
		// 写后或检查中没有回执：不记成功、不自动重做，先核对（契约第 4 节第 4 条、11.4）。
		return reconcile(fmt.Sprintf("有 %d 个动作结果不明（写入 %d、调试检查 %d、资料读取 %d）：没有回执，不能自动重做",
			f.tools.unknownWrites+f.tools.unknownChecks+f.tools.unknownContext, f.tools.unknownWrites, f.tools.unknownChecks, f.tools.unknownContext))
	}
	if f.incompat != "" {
		return reconcile("宿主与发行清单不符：" + f.incompat)
	}
	if f.protoErr != nil || f.timedOut {
		detail := "握手或关键控制应答超时"
		if f.protoErr != nil {
			detail = f.protoErr.Error()
		}
		if !f.workStarted {
			// 指令还没发出：宿主没有收到输入就不可能有模型调用，更没有工具——这是已确认的安全失败。
			return managedVerdict{
				verdict: verdict{EndReason: model.RunAgentFailed, Failed: true,
					Reason: "受管宿主在收到指令之前失败：" + detail},
				settle:          model.WorkerSettleConcluded,
				detail:          detail,
				submissionState: model.SubmissionEnded,
			}
		}
		return reconcile("受管宿主没有正常收尾：" + detail)
	}
	if f.end == nil {
		// 没有终帧、也没有协议错误：只有「读行 goroutine 没送出任何东西」这种不可能的情形才会到这里
		return reconcile("没有收到终帧")
	}

	// 3 到 6：按终帧与退出码裁决。终帧的合法性与待办是否见过在收帧时已核对（onEnd）。
	switch f.end.Status {
	case workerproto.EndCompleted:
		if hasPending {
			return reconcile("终帧报告完成，但这次执行里出现过未处理的待办")
		}
		if f.mode != workerproto.ModeResume && !f.workStarted {
			return reconcile("宿主在收到指令之前就报告完成")
		}
		if f.exitCode == nil || *f.exitCode != 0 {
			// 收不到可信的正常退出记录不补成功（契约第 2 节）
			return reconcile("终帧报告完成，但没有可信的正常退出记录（" + exitText(f.exitCode) + "）")
		}
		if f.tools.unresolved > 0 {
			// 引擎报告完成，但有失败没有对应的后续成功回执：不记成功（FR-514；契约 11.4）。
			return reconcile(fmt.Sprintf("有 %d 个未消解的工具失败：没有按消解规则对应的后续成功回执", f.tools.unresolved))
		}
		return managedVerdict{
			verdict:         verdict{EndReason: model.RunSuccess, Outcome: agent.Completed},
			settle:          model.WorkerSettleConcluded,
			submissionState: model.SubmissionEnded,
		}

	case workerproto.EndInterrupted:
		if !f.pendingKnown {
			return reconcile("终帧列出的待办不是这次执行里收到的")
		}
		if f.exitCode == nil || *f.exitCode != 0 {
			return reconcile("终帧报告挂起，但没有可信的正常退出记录（" + exitText(f.exitCode) + "）")
		}
		// SDK Interrupted 且有可核实的请求：停在已暂停，不走失败重试、不归档终态，释放执行位
		return managedVerdict{
			verdict: verdict{EndReason: model.RunPaused,
				Reason: "等待" + waitReasonText(pendingReason) + "：受管引擎有 " + strconv.Itoa(len(f.end.Pending)) + " 项待办需要决定"},
			settle:          model.WorkerSettleConcluded,
			detail:          "挂起，等待" + waitReasonText(pendingReason),
			waitReason:      pendingReason,
			submissionState: model.SubmissionEnded,
		}

	case workerproto.EndFailed:
		if f.mode == workerproto.ModeResume {
			// 恢复原回合失败：无法确认上一代进程做到了哪一步，不能自动从头执行（FR-512）
			return reconcile("恢复原回合失败，无法确认上一代进程做了什么：" + f.end.Detail)
		}
		if f.exitCode == nil || *f.exitCode != 3 {
			return reconcile("终帧报告失败，但" + exitText(f.exitCode) + "不是约定的 3")
		}
		// 额度判定只看网关调用记录：引擎的报错文案与 HTTP 429 本身都不参与定性（契约第 3 节）
		v := managedVerdict{settle: model.WorkerSettleConcluded, detail: f.end.Detail, submissionState: model.SubmissionEnded}
		if last := lastModelCall(calls); last != nil {
			switch last.Outcome {
			case model.OutcomeRejectedThreshold:
				v.verdict = verdict{EndReason: model.RunQuota, QuotaKind: model.QuotaKeyThreshold,
					Reason: "额度不足：Key 的阈值已用完（" + last.ErrorHint + "）"}
				return v
			case model.OutcomeUnavailable:
				v.verdict = verdict{EndReason: model.RunQuota, QuotaKind: model.QuotaNoUpstream, Reason: "额度不足：暂无可用上游"}
				return v
			case model.OutcomeFailed:
				if allQuotaAttempts(last) {
					v.verdict = verdict{EndReason: model.RunQuota, QuotaKind: model.QuotaUpstreamQuota, Reason: "额度不足：上游限流或配额用完"}
					return v
				}
			}
		}
		v.verdict = verdict{EndReason: model.RunAgentFailed, Failed: true, Outcome: agent.Failed,
			Reason: "受管引擎报告失败" + failedDetail(f.end)}
		return v

	case workerproto.EndCancelled:
		return reconcile("宿主在没有被要求停止的情况下报告已取消")

	case workerproto.EndLimited:
		switch {
		case f.end.Detail == workerproto.DetailBudget && f.budgetDenied:
			// TGW 明确拒绝过预扣，引擎按预算耗尽正常收尾。
			// 预扣记录与已用量在拒绝之前就已经持久：回合停在这里是确定的事实，不需要核对。
			// 释放执行位，等人追加预算或取消；追加之后用新请求号重新请求被拒的动作（契约第 5 节）。
			// 这一代收到了终帧，所以追加后启动的下一代按 managedMode 是续作（continue），不会把已结束的回合
			// 当成未完成的来恢复。等待连接照旧记下这一代的代次（与待核对相同）。
			if f.exitCode == nil || *f.exitCode != 0 {
				return reconcile("终帧报告预算耗尽，但没有可信的正常退出记录（" + exitText(f.exitCode) + "）")
			}
			return managedVerdict{
				verdict: verdict{EndReason: model.RunPaused,
					Reason: "等待追加预算：受管引擎的请求被预算闸门拒绝（" + f.end.Detail + "）"},
				settle:          model.WorkerSettleConcluded,
				detail:          "预算不足，等待追加",
				waitReason:      model.WaitBudget,
				submissionState: model.SubmissionEnded,
			}
		case f.end.Detail == workerproto.DetailBudget && f.reservesDenied > 0:
			// 宿主说是预算拒绝，TGW 也拒绝过预扣，但原因不是余额不足（提交号不符、参数冲突）：
			// 两边对这一次执行的认识不一致。追加预算解决不了它，进核对。
			return reconcile("终帧报告预算耗尽，但 TGW 拒绝预扣的原因不是余额不足")
		case f.end.Detail == workerproto.DetailBudget:
			// 宿主说是预算拒绝，但 TGW 这次没有拒绝过预扣：两边的认识不一致（或是一个不经闸门的宿主）。
			// 追加预算解决不了它，进核对。
			return reconcile("终帧报告预算耗尽，但这次执行里 TGW 没有拒绝过预扣")
		default:
			// 许可不确定（permit_uncertain），或引擎自带的限制：按原因核对（契约第 3 节）
			return reconcile("受管引擎报告达到限制：" + f.end.Detail)
		}
	}
	return reconcile("终帧的状态无法识别")
}

// failedDetail 把终帧的脱敏说明接到失败原因后面（没有就留空）。
func failedDetail(end *workerproto.EndBody) string {
	parts := make([]string, 0, 2)
	if end.ProviderError != nil {
		p := end.ProviderError
		s := p.Category
		if p.HTTPStatus != nil {
			s += "，HTTP " + strconv.Itoa(*p.HTTPStatus)
		}
		if p.Code != "" {
			s += "，" + p.Code
		}
		parts = append(parts, "（上游："+s+"）")
	}
	if end.Detail != "" {
		parts = append(parts, "："+end.Detail)
	}
	return strings.Join(parts, "")
}

// facts 收齐这一代进程的事实。
func (m *managedRun) facts(usage usageReconcile, tools toolFacts) managedFacts {
	kinds := make(map[string]int, len(m.interactions))
	for _, ix := range m.interactions {
		kinds[ix.Kind]++
	}
	return managedFacts{
		afterStop: m.afterStop, afterStopDetail: m.afterStopDetail, stop: m.stopReason(), mode: m.mode, workStarted: m.workStarted || m.mode == workerproto.ModeResume,
		end: m.end, exitCode: m.exitCode, protoErr: m.protoErr, timedOut: m.timedOut, incompat: m.incompatible,
		kinds: kinds, pendingKnown: m.pendingKnown, graceExpired: m.graceExpired,
		budgetDenied: m.lastDenial == denyBudget, reservesDenied: m.reservesDenied, usage: usage,
		tools: tools,
	}
}

// finishManaged 处理一代受管进程的退出：收齐事实 → 裁决 → 同一个事务里结束执行记录、迁移任务、
// 累计用量并写 worker_* 的收尾记录（conclude）。只在循环 goroutine 里调用。
func (s *Scheduler) finishManaged(rt *runningTask) {
	if rt.exited {
		return
	}
	rt.exited = true
	delete(s.running, rt.task.ID)
	s.untrackRunDir(rt.runDir)
	ctx := context.Background()
	m := rt.managed

	tokens, _ := s.store.RunTokens(ctx, rt.run.RunID)
	calls, err := s.store.CallsForRun(ctx, rt.run.RunID)
	if err != nil {
		slogErr("读取执行的调用记录失败", "run", rt.run.RunID, "err", err)
	}
	tail := model.MaskKeyInText(m.proc.StderrTail())
	// 用量对账（契约 9.7）：核对这一代的预扣记录与网关调用记录。时间窗是这一代从启动到回收的墙钟区间。
	usage := usageReconcile{}
	if wr, e := s.store.GetWorkerRunTx(ctx, nil, rt.run.RunID); e != nil {
		slogErr("读取运行记录失败", "run", rt.run.RunID, "err", e)
	} else if wr != nil {
		to := s.clock.Now()
		if wr.ReapedAt != nil {
			to = *wr.ReapedAt
		}
		var keyID *int64
		if rt.prof != nil {
			keyID = rt.prof.KeyID
		}
		usage = s.reconcileUsage(ctx, rt.run.RunID, keyID, wr.StartedAt, to, calls)
	}
	v := judgeManaged(m.facts(usage, s.settleToolActions(ctx, rt.task.ID, m.round)), calls)
	if v.EndReason == model.RunSuccess {
		v = s.verifyManagedDelivery(ctx, rt.task, m.round, v)
	}
	gen := m.generation
	st := &managedSettle{
		delivery: v.delivery,
		round:    m.round, generation: gen, scopeID: m.scopeID, sessionID: m.sessionID, cursor: m.cursor,
		submissionID: m.submissionID, settle: v.settle, detail: v.detail, waitReason: v.waitReason,
		waitGeneration: &gen, endStatus: "", endReceived: m.end != nil, exitCode: m.exitCode,
		stopIntent: m.stopReason(), peerSeq: m.tracker.Through(), ownSeq: m.lastOwnAck,
		stderrTail: tail, submissionState: v.submissionState,
		usage: usage, inTokens: tokens.In, outTokens: tokens.Out,
	}
	if m.end != nil {
		st.endStatus = string(m.end.Status)
		st.endSummary = clipBytes(endSummary(m.end), managedEventLimit)
	}
	s.conclude(rt.task, rt.run, v.verdict, finishExtra{
		tokens: tokens, exit: m.exitCode, tail: tail, wasBlocked: rt.wasBlocked, sessionID: m.sessionID,
		stopped: rt.stop != "", runDir: rt.runDir, managed: st,
	})
	s.busyDone()
	s.maybeFinishShutdown()
}

// endSummary 把终帧写成一句脱敏的话（不含会话内容）。
func endSummary(end *workerproto.EndBody) string {
	s := "终帧 " + string(end.Status)
	if n := len(end.Pending); n > 0 {
		s += "，待办 " + strconv.Itoa(n) + " 项"
	}
	if end.ProviderError != nil {
		s += "，上游 " + end.ProviderError.Category
	}
	if end.Detail != "" {
		s += "：" + end.Detail
	}
	return s
}

// managedSettle 是一代受管进程收尾时要写进 worker_* 表的事实（与任务迁移在同一个事务里）。
type managedSettle struct {
	delivery        model.Delivery
	round           int
	generation      int
	scopeID         string
	sessionID       string
	cursor          int64
	submissionID    string
	settle          string
	detail          string
	waitReason      string
	waitGeneration  *int
	endStatus       string
	endSummary      string
	endReceived     bool
	exitCode        *int
	stopIntent      string
	peerSeq         int
	ownSeq          int
	stderrTail      string
	submissionState string
	// 用量与对账（契约 9.7）：这一代的对账事实与网关记录的用量。
	usage     usageReconcile
	inTokens  int64
	outTokens int64
}

// settleWorkerTx 写 worker_* 的收尾记录：运行记录（以 runId 判重，第一次为准）、绑定的会话与等待连接、
// 提交号状态、一条 run_end 事件。任务迁移已经在同一个事务里由 conclude 完成。
func (s *Scheduler) settleWorkerTx(ctx context.Context, tx *sql.Tx, taskID int64, runID string, st *managedSettle) error {
	// 诊断末尾在 persistRun 里已经写过一次（进程回收时立刻落库，TGW 在裁决之前被杀也不丢）。
	// 这里与任务迁移同一个事务再写一次：persistRun 失败时只记日志，这一处是它的兜底。
	reserved, calls, usageStatus := st.usage.Reserved, st.usage.Calls, st.usage.status()
	if _, err := s.store.UpdateWorkerRunTx(ctx, tx, runID, store.WorkerRunPatch{
		EndStatus: &st.endStatus, EndSummary: &st.endSummary, EndReceived: &st.endReceived, ExitCode: st.exitCode,
		LastPeerSeq: &st.peerSeq, LastOwnSeq: &st.ownSeq, StopIntent: &st.stopIntent, StderrTail: &st.stderrTail,
		ReservedCount: &reserved, CallCount: &calls, UsageReconcile: &usageStatus,
	}); err != nil {
		return err
	}
	hit, err := s.store.FinishWorkerRunTx(ctx, tx, runID, st.settle, st.detail)
	if err != nil {
		return err
	}
	if hit {
		// 轮次用量：核实的代累加到 worker_bindings.input_tokens / output_tokens；未核实的代（对账有缺陷）
		// 不写进累计（不把未知记为零），只把未核实的代数加一（契约 9.7）。
		if err := s.store.AddWorkerUsageTx(ctx, tx, taskID, st.round, st.inTokens, st.outTokens, !st.usage.defect()); err != nil {
			return err
		}
	}
	if st.sessionID != "" {
		hasSession := true
		if _, err := s.store.UpdateWorkerBindingTx(ctx, tx, taskID, st.round, store.WorkerBindingPatch{
			SessionID: &st.sessionID, Cursor: &st.cursor, HasSession: &hasSession,
		}); err != nil {
			return err
		}
	}
	if st.stopIntent == stopCancel || st.endReceived {
		reason := model.ExpireGone
		if st.stopIntent == stopCancel {
			reason = model.ExpireCancelled
		}
		if err := s.expireUndeliveredTx(ctx, tx, taskID, st.round, reason); err != nil {
			return err
		}
	}
	if st.waitReason != "" {
		if _, err := s.store.BumpWorkerVersionTx(ctx, tx, taskID); err != nil {
			return err
		}
	}
	var waitGen *int
	if st.waitReason != "" {
		waitGen = st.waitGeneration
	}
	if err := s.store.SetWorkerWaitTx(ctx, tx, taskID, waitGen, st.waitReason); err != nil {
		return err
	}
	if err := s.store.UpsertWorkerSubmissionTx(ctx, tx, &model.WorkerSubmission{
		ScopeID: st.scopeID, SessionID: st.sessionID, SubmissionID: st.submissionID, TaskID: taskID,
		ExecutionRound: st.round, State: st.submissionState,
	}); err != nil {
		return err
	}
	// 终帧的脱敏摘要（状态、待办数、上游分类）与裁决结果一起记：这才是这一代的结论。
	summary := fmt.Sprintf("第 %d 代结束：收尾 %s", st.generation, st.settle)
	if st.endStatus != "" {
		summary = fmt.Sprintf("第 %d 代结束：%s；收尾 %s", st.generation, st.endSummary, st.settle)
	}
	if st.detail != "" {
		summary += "（" + workerproto.Clip(st.detail, 200) + "）"
	}
	if n := st.usage.note(); n != "" {
		summary += "；" + n
	}
	_, err = s.store.AppendWorkerEventTx(ctx, tx, &model.WorkerEvent{
		TaskID: taskID, ExecutionRound: st.round, RunID: runID, Kind: model.WorkerEventRunEnd,
		Summary: clipBytes(model.MaskKeyInText(summary), managedEventLimit),
		Refs: fmt.Sprintf(`{"runId":%q,"generation":%d,"endStatus":%q,"settle":%q,"waitReason":%q,%s}`,
			runID, st.generation, st.endStatus, st.settle, st.waitReason, st.usage.refs()),
	})
	return err
}

// persistRun 在 serve 结束时写下这一代进程的事实（不涉及任务状态，也不写收尾状态——那是裁决的事）：
// 进程号、回收时刻、协议版本、引擎摘要、对端与本端已确认的帧序号、终帧、退出码、停止意图、诊断末尾。
func (m *managedRun) persistRun(s *Scheduler, rt *runningTask) {
	ctx := s.ctx()
	now := s.clock.Now()
	patch := store.WorkerRunPatch{
		ReapedAt: &now, LastPeerSeq: intPtr(m.tracker.Through()), LastOwnSeq: intPtr(m.lastOwnAck),
		ExitCode: m.exitCode, StopIntent: strPtr(m.stopReason()),
		StderrTail: strPtr(model.MaskKeyInText(m.proc.StderrTail())),
	}
	if m.ready != nil {
		pv, ev := m.ready.Protocol, m.ready.EngineVersion
		patch.ProtocolVersion, patch.EngineVersion = &pv, &ev
	}
	if m.engineDigest != "" {
		patch.EngineDigest = &m.engineDigest
	}
	if m.end != nil {
		es, got := string(m.end.Status), true
		patch.EndStatus, patch.EndReceived = &es, &got
		patch.EndSummary = strPtr(workerproto.Clip(m.end.Detail, 200))
	}
	if _, err := s.store.UpdateWorkerRunTx(ctx, nil, m.runID, patch); err != nil {
		slogErr("记录受管宿主进程的事实失败", "task", m.taskID, "run", m.runID, "err", err)
	}
	// 回收后的最后一段：补到回收时刻的单调读数（契约 9.6）。先写 reaped_at 再补尾段：
	// 两步之间被杀时 reaped_at 非空，重启恢复会用回收时刻与启动时刻之差补齐（见 Recover）。
	m.persistActive(s, rt)
}

func intPtr(v int) *int       { return &v }
func strPtr(v string) *string { return &v }
