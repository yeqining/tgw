package scheduler

import (
	"strconv"

	"tgw/internal/agent"
	"tgw/internal/model"
)

// verdict 是一次执行的判定结果（data-model.md 第 4 节）。
type verdict struct {
	// EndReason 写进 task_runs.end_reason。
	EndReason model.RunEndReason
	// QuotaKind 是额度不足的细分；EndReason 为 quota 时有效。
	QuotaKind model.QuotaKind
	// Failed 为真表示「其他失败」（agent_failed 或 timeout），需要走自动重试。
	Failed bool
	// Reason 是写进 task_events 与 failure_reason 的说明。
	Reason string
	// Outcome 是适配器报告的结果，写进说明。
	Outcome agent.Outcome
	// NotConfirmed 为真表示适配器没能从输出确认完成（执行记录上标明，data-model 第 4 节）。
	NotConfirmed bool
}

// lastModelCall 返回该次执行的调用记录里开始时间最晚的一条模型调用；没有则返回 nil。
// 「模型调用」是三个推理端点上的调用：/v1/messages、/v1/chat/completions、/v1/responses，对三种入站协议
// 一视同仁。/v1/models 不写调用记录，所以这里不用排除。调用记录已按 started_at 升序（store.CallsForRun）。
func lastModelCall(calls []*model.Call) *model.Call {
	var last *model.Call
	for _, c := range calls {
		switch c.InboundProtocol {
		case model.ProtocolAnthropic, model.ProtocolOpenAI, model.ProtocolResponses:
			last = c
		}
	}
	return last
}

// allQuotaAttempts 报告一条 failed 调用的全部 attempt 是否都是 rate_limited 或 quota_exhausted。
// 没有 attempt 的 failed 不算（无法证明是额度问题）。
func allQuotaAttempts(c *model.Call) bool {
	if len(c.Attempts) == 0 {
		return false
	}
	for _, a := range c.Attempts {
		if a.Outcome != model.AttemptRateLimited && a.Outcome != model.AttemptQuotaExhausted {
			return false
		}
	}
	return true
}

// input 是判定需要的全部事实。
type classifyInput struct {
	// Stop 非空表示进程是被调度器终止的（stopPause 等）。
	Stop string
	// TimedOut 为真表示超过了 max_run_ms。
	TimedOut bool
	// ExitCode 是进程退出码；nil 表示没有（启动失败或被信号终止）。
	ExitCode *int
	// Outcome 是适配器从输出流识别的结果。
	Outcome agent.Outcome
	// Calls 是这次执行的调用记录（含 attempts）。
	Calls []*model.Call
	// Tail 是输出末尾，写进失败原因。
	Tail string
	// StartError 非空表示进程没能启动。
	StartError string
}

// classify 按 data-model.md 第 4 节的表判定一次执行的结果。纯函数。
//
//	顺序：被调度器终止 → 超时 → 退出码 0 且报告完成 → 退出码非 0 且最后一条模型调用是额度信号 → 其余
func classify(in classifyInput) verdict {
	// 1. 被调度器终止。超时终止按「其他失败」处理（自动重试一次），其余终止不是失败
	if in.Stop != "" {
		v := verdict{EndReason: stopToEndReason(in.Stop), Reason: stopToReason(in.Stop)}
		v.Failed = in.Stop == stopTimeout
		return v
	}
	// 启动失败：规格边界情况「agent 进程启动失败」，按其他失败
	if in.StartError != "" {
		return verdict{EndReason: model.RunAgentFailed, Failed: true, Reason: "agent 无法启动：" + in.StartError}
	}
	// 2. 超过最长运行时长
	if in.TimedOut {
		return verdict{EndReason: model.RunTimeout, Failed: true, Reason: "超过最长运行时长"}
	}
	exitZero := in.ExitCode != nil && *in.ExitCode == 0
	// 3. 退出码 0 且 agent 报告完成
	if exitZero && in.Outcome == agent.Completed {
		return verdict{EndReason: model.RunSuccess, Outcome: in.Outcome}
	}
	// 退出码 0 却没报告完成：Codex 配置错误的情形，是假成功，按其他失败
	if exitZero {
		v := verdict{EndReason: model.RunAgentFailed, Failed: true, Outcome: in.Outcome}
		switch in.Outcome {
		case agent.Failed:
			v.Reason = "agent 报告失败"
		default:
			v.Reason = "agent 没有报告完成"
			v.NotConfirmed = true
		}
		return v
	}
	// 4 到 6：退出码非 0，看最后一条模型调用
	if last := lastModelCall(in.Calls); last != nil {
		switch last.Outcome {
		case model.OutcomeRejectedThreshold:
			return verdict{EndReason: model.RunQuota, QuotaKind: model.QuotaKeyThreshold,
				Reason: "额度不足：Key 的阈值已用完（" + last.ErrorHint + "）"}
		case model.OutcomeUnavailable:
			return verdict{EndReason: model.RunQuota, QuotaKind: model.QuotaNoUpstream, Reason: "额度不足：暂无可用上游"}
		case model.OutcomeFailed:
			if allQuotaAttempts(last) {
				return verdict{EndReason: model.RunQuota, QuotaKind: model.QuotaUpstreamQuota,
					Reason: "额度不足：上游限流或配额用完"}
			}
		}
	}
	// 7. 其余：其他失败
	reason := "agent 以非 0 退出"
	if in.ExitCode == nil {
		reason = "agent 异常退出"
	} else {
		reason = "agent 以退出码 " + strconv.Itoa(*in.ExitCode) + " 结束"
	}
	if last := lastModelCall(in.Calls); last != nil && hasAttempt(last, model.AttemptCredentialFail) {
		reason += "（凭据失效）"
	}
	return verdict{EndReason: model.RunAgentFailed, Failed: true, Reason: reason, Outcome: in.Outcome}
}

func hasAttempt(c *model.Call, o model.AttemptOutcome) bool {
	for _, a := range c.Attempts {
		if a.Outcome == o {
			return true
		}
	}
	return false
}

func stopToEndReason(stop string) model.RunEndReason {
	switch stop {
	case stopPause, stopRestrict:
		return model.RunPaused
	case stopShutdown:
		return model.RunRestart
	case stopCancel:
		return model.RunCancelled
	case stopYield:
		return model.RunYielded
	case stopTimeout:
		return model.RunTimeout
	}
	return model.RunAgentFailed
}

func stopToReason(stop string) string {
	switch stop {
	case stopPause:
		return "使用者暂停"
	case stopRestrict:
		return "策略已收紧"
	case stopShutdown:
		return "进程重启"
	case stopCancel:
		return "使用者取消"
	case stopYield:
		return "给更高优先级的任务让路"
	case stopTimeout:
		return "超过最长运行时长"
	}
	return "被调度器终止"
}
