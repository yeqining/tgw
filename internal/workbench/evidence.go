package workbench

import (
	"context"
	"regexp"

	"tgw/internal/model"
)

// 这里是侧车回调 TGW 的第二个无状态服务 evidence（contracts/workbench-api.md 第 3 节）：侧车按动作号来要某一类证据，
// TGW 只读、只算，返回脱敏的结果。额度判定需要的网关调用记录是 calls；项目资料（project）与冻结检查证据（check）
// 在 T733、T735 接通。检查结果不明时由工作台停在待核对，这里不重跑任何东西。

var executionID = regexp.MustCompile(`^ow-[A-Za-z0-9_.-]{1,120}(/[0-9]{1,9})?$`)

// EvidenceRequest 是侧车来要证据的请求。
type EvidenceRequest struct {
	// Kind 是证据类型：calls、project、check。
	Kind string `json:"kind"`
	// Action 是这次请求对应的动作号：只用于与侧车的动作记录对照，不参与判断。
	Action string `json:"action"`
	// Execution 是执行标识（任务号/轮次），calls 用。
	Execution string `json:"execution"`
	// Project 是项目号，project 与 check 用。
	Project string `json:"project"`
}

// AttemptEvidence 是一次上游尝试的结果。
type AttemptEvidence struct {
	Seq         int64  `json:"seq"`
	Upstream    string `json:"upstream"`
	Model       string `json:"model"`
	StartedAt   int64  `json:"startedAt"`
	FinishedAt  int64  `json:"finishedAt"`
	Outcome     string `json:"outcome"`
	HTTPStatus  *int   `json:"httpStatus"`
	RoutingHint string `json:"routingReason,omitempty"`
}

// CallEvidence 是一条模型调用的计量与结果：没有请求与响应内容，也没有 Key。
type CallEvidence struct {
	RequestID        string            `json:"requestId"`
	StartedAt        int64             `json:"startedAt"`
	FinishedAt       int64             `json:"finishedAt"`
	Model            string            `json:"model"`
	Protocol         string            `json:"protocol"`
	Outcome          string            `json:"outcome"`
	HTTPStatus       int               `json:"httpStatus"`
	ErrorCode        string            `json:"errorCode"`
	ErrorHint        string            `json:"errorHint"`
	InputTokens      *int64            `json:"inputTokens"`
	OutputTokens     *int64            `json:"outputTokens"`
	CacheReadTokens  *int64            `json:"cacheReadTokens"`
	CacheWriteTokens *int64            `json:"cacheWriteTokens"`
	Attempts         []AttemptEvidence `json:"attempts"`
}

// QuotaEvidence 是按最近一条模型调用得出的额度证据，判定口径沿用 002（scheduler/classify.go）。
type QuotaEvidence struct {
	Exhausted bool   `json:"exhausted"`
	Kind      string `json:"kind,omitempty"` // key_threshold、no_upstream、upstream_quota
	Since     int64  `json:"since,omitempty"`
}

// EvidenceResult 是某一类证据的脱敏结果。
type EvidenceResult struct {
	Kind      string         `json:"kind"`
	Action    string         `json:"action,omitempty"`
	Execution string         `json:"execution,omitempty"`
	Calls     []CallEvidence `json:"calls"`
	Quota     QuotaEvidence  `json:"quota"`
}

// evidence 分发一类证据。只读：TGW 不据此改任何任务的状态，也不记得这次请求。
func evidence(ctx context.Context, svc Service, req *EvidenceRequest) (*EvidenceResult, *Error) {
	if req.Action == "" || len(req.Action) > 128 {
		return nil, coded(CodeInvalidRequest, "需要动作号 action")
	}
	switch req.Kind {
	case "calls":
		// 旧任务的执行标识不查询：只认本工作台的 ow- 前缀。
		if !executionID.MatchString(req.Execution) {
			return nil, coded(CodeNotFound, "执行标识不是本工作台的：%q", req.Execution)
		}
		if svc.Calls == nil {
			return nil, coded(CodeNotWired, "网关调用记录还没有接通")
		}
		calls, err := svc.Calls(ctx, req.Execution)
		if err != nil {
			return nil, coded(CodeInternal, "读不到网关的调用记录")
		}
		return &EvidenceResult{Kind: "calls", Action: req.Action, Execution: req.Execution,
			Calls: callEvidence(calls), Quota: quotaEvidence(calls)}, nil
	case "project", "check":
		return nil, coded(CodeNotWired, "%s 类证据还没有接通", req.Kind)
	}
	return nil, coded(CodeInvalidRequest, "未知的证据类型：%q", req.Kind)
}

func callEvidence(calls []*model.Call) []CallEvidence {
	out := make([]CallEvidence, 0, len(calls))
	for _, c := range calls {
		e := CallEvidence{
			RequestID: c.RequestID, StartedAt: c.StartedAt, FinishedAt: c.FinishedAt,
			Model: c.ModelName, Protocol: string(c.InboundProtocol), Outcome: string(c.Outcome),
			HTTPStatus: c.HTTPStatus, ErrorCode: c.ErrorCode, ErrorHint: clip(c.ErrorHint, 512),
			InputTokens: c.InputTokens, OutputTokens: c.OutputTokens,
			CacheReadTokens: c.CacheReadTokens, CacheWriteTokens: c.CacheWriteTokens,
			Attempts: []AttemptEvidence{},
		}
		for _, a := range c.Attempts {
			e.Attempts = append(e.Attempts, AttemptEvidence{
				Seq: a.Seq, Upstream: a.UpstreamName, Model: a.UpstreamModel, StartedAt: a.StartedAt, FinishedAt: a.FinishedAt,
				Outcome: string(a.Outcome), HTTPStatus: a.HTTPStatus, RoutingHint: clip(a.RoutingReason, 128),
			})
		}
		out = append(out, e)
	}
	return out
}

// quotaEvidence 按开始时间最晚的一条模型调用判断额度是否耗尽。模型调用是三个推理端点上的调用
// （/v1/messages、/v1/chat/completions、/v1/responses）。失败只有在每次尝试都是限流或配额用完时才算额度问题——
// 没有尝试的失败无法证明是额度问题。
func quotaEvidence(calls []*model.Call) QuotaEvidence {
	var last *model.Call
	for _, c := range calls {
		switch c.InboundProtocol {
		case model.ProtocolAnthropic, model.ProtocolOpenAI, model.ProtocolResponses:
			if last == nil || c.StartedAt >= last.StartedAt {
				last = c
			}
		}
	}
	if last == nil {
		return QuotaEvidence{}
	}
	q := QuotaEvidence{Since: last.StartedAt}
	switch last.Outcome {
	case model.OutcomeRejectedThreshold:
		q.Exhausted, q.Kind = true, "key_threshold"
	case model.OutcomeUnavailable:
		q.Exhausted, q.Kind = true, "no_upstream"
	case model.OutcomeFailed:
		if allQuotaAttempts(last) {
			q.Exhausted, q.Kind = true, "upstream_quota"
		}
	}
	return q
}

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

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
