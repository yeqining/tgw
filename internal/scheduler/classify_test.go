package scheduler

import (
	"strings"
	"testing"

	"tgw/internal/agent"
	"tgw/internal/model"
)

// T131：执行结果判定的单元测试，data-model.md 第 4 节的表格每一行一个用例。
// classify 是纯函数：输入终止原因、超时、退出码、适配器报告、调用记录，输出判定。

func exit(code int) *int { return &code }

// call 造一条推理端点上的调用记录。proto 轮换三种入站协议，证明「最后一条模型调用的认定对三种一视同仁」。
func call(proto model.Protocol, outcome model.CallOutcome, attempts ...model.AttemptOutcome) *model.Call {
	c := &model.Call{InboundProtocol: proto, Outcome: outcome, ErrorHint: "hint"}
	for _, a := range attempts {
		c.Attempts = append(c.Attempts, model.Attempt{Outcome: a})
	}
	return c
}

var protocols = []model.Protocol{model.ProtocolAnthropic, model.ProtocolOpenAI, model.ProtocolResponses}

func TestClassifyTable(t *testing.T) {
	cases := []struct {
		name    string
		in      classifyInput
		wantEnd model.RunEndReason
		wantQK  model.QuotaKind
		wantF   bool // 其他失败
	}{
		// 1. 被调度器终止
		{"使用者暂停", classifyInput{Stop: stopPause}, model.RunPaused, "", false},
		{"使用者取消", classifyInput{Stop: stopCancel}, model.RunCancelled, "", false},
		{"让路暂停", classifyInput{Stop: stopYield}, model.RunYielded, "", false},
		{"进程重启", classifyInput{Stop: stopShutdown}, model.RunRestart, "", false},
		// 2. 超时
		{"超过最长运行时长", classifyInput{TimedOut: true, ExitCode: exit(-1)}, model.RunTimeout, "", true},
		// 3. 成功
		{"退出码 0 且报告完成", classifyInput{ExitCode: exit(0), Outcome: agent.Completed}, model.RunSuccess, "", false},
		// 4 到 6. 额度不足
		{"rejected_threshold", classifyInput{ExitCode: exit(1), Calls: []*model.Call{call(model.ProtocolAnthropic, model.OutcomeRejectedThreshold)}},
			model.RunQuota, model.QuotaKeyThreshold, false},
		{"unavailable", classifyInput{ExitCode: exit(1), Calls: []*model.Call{call(model.ProtocolAnthropic, model.OutcomeUnavailable)}},
			model.RunQuota, model.QuotaNoUpstream, false},
		{"failed 全部 attempt 为 rate_limited", classifyInput{ExitCode: exit(1), Calls: []*model.Call{
			call(model.ProtocolAnthropic, model.OutcomeFailed, model.AttemptRateLimited, model.AttemptRateLimited)}},
			model.RunQuota, model.QuotaUpstreamQuota, false},
		{"failed 全部 attempt 为 quota_exhausted", classifyInput{ExitCode: exit(1), Calls: []*model.Call{
			call(model.ProtocolAnthropic, model.OutcomeFailed, model.AttemptQuotaExhausted)}},
			model.RunQuota, model.QuotaUpstreamQuota, false},
		{"failed 混有 rate_limited 与 quota_exhausted", classifyInput{ExitCode: exit(1), Calls: []*model.Call{
			call(model.ProtocolAnthropic, model.OutcomeFailed, model.AttemptRateLimited, model.AttemptQuotaExhausted)}},
			model.RunQuota, model.QuotaUpstreamQuota, false},
		// 7. 其余 → 其他失败
		{"failed 含 failure", classifyInput{ExitCode: exit(1), Calls: []*model.Call{
			call(model.ProtocolAnthropic, model.OutcomeFailed, model.AttemptFailure, model.AttemptRateLimited)}},
			model.RunAgentFailed, "", true},
		{"failed 含 credential_fail", classifyInput{ExitCode: exit(1), Calls: []*model.Call{
			call(model.ProtocolAnthropic, model.OutcomeFailed, model.AttemptCredentialFail)}},
			model.RunAgentFailed, "", true},
		{"failed 没有 attempt（无法证明是额度）", classifyInput{ExitCode: exit(1), Calls: []*model.Call{
			call(model.ProtocolAnthropic, model.OutcomeFailed)}},
			model.RunAgentFailed, "", true},
		{"最后一条成功但退出码非 0（代码写错）", classifyInput{ExitCode: exit(1), Calls: []*model.Call{
			call(model.ProtocolAnthropic, model.OutcomeSuccess)}, Outcome: agent.Completed},
			model.RunAgentFailed, "", true},
		{"没有调用记录且退出码非 0（agent 启动后自己崩了）", classifyInput{ExitCode: exit(2)},
			model.RunAgentFailed, "", true},
		{"退出码 0 但报告 Failed", classifyInput{ExitCode: exit(0), Outcome: agent.Failed},
			model.RunAgentFailed, "", true},
		{"退出码 0 但报告 Unknown（Codex 配置错误）", classifyInput{ExitCode: exit(0), Outcome: agent.Unknown},
			model.RunAgentFailed, "", true},
	}
	for _, c := range cases {
		v := classify(c.in)
		if v.EndReason != c.wantEnd || v.QuotaKind != c.wantQK || v.Failed != c.wantF {
			t.Errorf("%s：得到 end=%s qk=%s failed=%v，想要 end=%s qk=%s failed=%v",
				c.name, v.EndReason, v.QuotaKind, v.Failed, c.wantEnd, c.wantQK, c.wantF)
		}
	}
}

// 「退出码 0 却没做成」的 failure_reason 含「agent 没有报告完成」，并标明未能从输出确认完成。
func TestClassifyFakeSuccess(t *testing.T) {
	for _, oc := range []agent.Outcome{agent.Unknown} {
		v := classify(classifyInput{ExitCode: exit(0), Outcome: oc})
		if !strings.Contains(v.Reason, "agent 没有报告完成") {
			t.Errorf("原因应含「agent 没有报告完成」，得到 %q", v.Reason)
		}
		if !v.NotConfirmed {
			t.Error("应标明未能从输出确认完成")
		}
	}
	// 明确报告失败的那种写「agent 报告失败」，不算「没有报告完成」
	v := classify(classifyInput{ExitCode: exit(0), Outcome: agent.Failed})
	if v.Reason != "agent 报告失败" || v.NotConfirmed {
		t.Errorf("明确报告失败时原因应为「agent 报告失败」且不标未确认，得到 %q/%v", v.Reason, v.NotConfirmed)
	}
}

// 启动失败：没有进程，按其他失败，原因「agent 无法启动」。
func TestClassifyStartFailed(t *testing.T) {
	v := classify(classifyInput{StartError: "exec: not found"})
	if v.EndReason != model.RunAgentFailed || !v.Failed || !strings.Contains(v.Reason, "agent 无法启动") {
		t.Errorf("启动失败应判为其他失败并写明原因，得到 %+v", v)
	}
}

// 最后一条模型调用的认定对三种入站协议一视同仁，且以最后一条为准。
func TestClassifyLastCallWinsAcrossProtocols(t *testing.T) {
	for _, proto := range protocols {
		// 先 caller_error，后 rejected_threshold → 额度不足（以最后一条为准）
		v := classify(classifyInput{ExitCode: exit(1), Calls: []*model.Call{
			call(proto, model.OutcomeCallerError), call(proto, model.OutcomeRejectedThreshold)}})
		if v.EndReason != model.RunQuota || v.QuotaKind != model.QuotaKeyThreshold {
			t.Errorf("%s：先 caller_error 后 rejected_threshold 应判额度不足，得到 %+v", proto, v)
		}
		// 先 rejected_threshold，后 success → 不是额度问题
		v = classify(classifyInput{ExitCode: exit(1), Calls: []*model.Call{
			call(proto, model.OutcomeRejectedThreshold), call(proto, model.OutcomeSuccess)}})
		if v.EndReason != model.RunAgentFailed || !v.Failed {
			t.Errorf("%s：先额度后成功应以最后一条为准判其他失败，得到 %+v", proto, v)
		}
		// unavailable 在三种协议下都判「暂无可用上游」
		v = classify(classifyInput{ExitCode: exit(1), Calls: []*model.Call{call(proto, model.OutcomeUnavailable)}})
		if v.QuotaKind != model.QuotaNoUpstream {
			t.Errorf("%s：unavailable 应判 no_upstream，得到 %+v", proto, v)
		}
	}
}

// 退出码 0 且报告完成时，即使有额度不足的调用记录也是成功（以退出码与完成标志为准）。
func TestClassifySuccessDespiteQuotaSignal(t *testing.T) {
	v := classify(classifyInput{ExitCode: exit(0), Outcome: agent.Completed, Calls: []*model.Call{
		call(model.ProtocolAnthropic, model.OutcomeRejectedThreshold)}})
	if v.EndReason != model.RunSuccess {
		t.Errorf("退出码 0 且报告完成应为成功，得到 %+v", v)
	}
}

// 被调度器终止优先于一切：即使调用记录显示额度不足、或超时，也按终止原因。
func TestClassifyStopTakesPrecedence(t *testing.T) {
	v := classify(classifyInput{Stop: stopCancel, Calls: []*model.Call{call(model.ProtocolAnthropic, model.OutcomeUnavailable)}})
	if v.EndReason != model.RunCancelled {
		t.Errorf("被终止时应按终止原因，得到 %+v", v)
	}
	v = classify(classifyInput{Stop: stopTimeout})
	if v.EndReason != model.RunTimeout || !v.Failed {
		t.Errorf("超时终止应判超时（其他失败），得到 %+v", v)
	}
}
