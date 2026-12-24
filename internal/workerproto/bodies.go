package workerproto

import (
	"fmt"
	"strings"
)

// 各帧的 body 结构（契约第 8.3 节）。字段名的 JSON 标签就是线上名字。
// 两端各自用同一份结构编解码：未知字段与重复键由 DecodeBody 拒绝。

// Budget 是剩余额度向量（FR-518）。
type Budget struct {
	Model int `json:"model"`
	Tool  int `json:"tool"`
	Debug int `json:"debug"`
}

// StartBody 是 TGW → 宿主的首帧。
type StartBody struct {
	TaskID       string   `json:"taskId"`
	Round        int      `json:"round"`
	SubmissionID string   `json:"submissionId"`
	Mode         string   `json:"mode"` // new / resume / continue
	SessionID    string   `json:"sessionId"`
	Cursor       int      `json:"cursor"`
	Model        string   `json:"model"`
	BaseURL      string   `json:"baseUrl"`
	Tools        []string `json:"tools"`
	Budget       Budget   `json:"budget"`
}

// 运行模式。
const (
	ModeNew      = "new"
	ModeResume   = "resume"
	ModeContinue = "continue"
)

// Validate 核对 start 的字段取值。
func (b StartBody) Validate() error {
	switch b.Mode {
	case ModeNew, ModeResume, ModeContinue:
	default:
		return protoErr("start.mode 是 %q，只接受 new / resume / continue", b.Mode)
	}
	if b.TaskID == "" || b.SubmissionID == "" || b.Model == "" || b.BaseURL == "" {
		return protoErr("start 缺少必填字段（taskId、submissionId、model、baseUrl）")
	}
	if b.Round < 1 {
		return protoErr("start.round 是 %d，应为正整数", b.Round)
	}
	if b.Mode == ModeNew && (b.SessionID != "" || b.Cursor != 0) {
		return protoErr("新建会话时 sessionId 与 cursor 应为空")
	}
	if b.Mode != ModeNew && b.SessionID == "" {
		return protoErr("%s 模式必须带 sessionId", b.Mode)
	}
	if b.Tools == nil {
		return protoErr("start.tools 应为数组（可为空数组）")
	}
	if b.Budget.Model < 0 || b.Budget.Tool < 0 || b.Budget.Debug < 0 {
		return protoErr("start.budget 不能为负")
	}
	return nil
}

// ReadyBody 是宿主的 ready 帧。protocol/engineVersion/capabilities 须与发行清单一致。
type ReadyBody struct {
	Protocol      int      `json:"protocol"`
	EngineVersion string   `json:"engineVersion"`
	BridgeVersion string   `json:"bridgeVersion"`
	Capabilities  []string `json:"capabilities"`
}

// Validate 核对 ready 的必填字段。
func (b ReadyBody) Validate() error {
	if b.Protocol < 1 || b.EngineVersion == "" || b.BridgeVersion == "" || b.Capabilities == nil {
		return protoErr("ready 缺少必填字段（protocol、engineVersion、bridgeVersion、capabilities）")
	}
	return nil
}

// SessionBody 是宿主的 session 帧：会话引用与当前游标。
type SessionBody struct {
	SessionID    string `json:"sessionId"`
	SubmissionID string `json:"submissionId"`
	Cursor       int    `json:"cursor"`
}

// Validate 核对 session 的必填字段。
func (b SessionBody) Validate() error {
	if b.SessionID == "" || b.SubmissionID == "" {
		return protoErr("session 缺少 sessionId 或 submissionId")
	}
	if b.Cursor < 0 {
		return protoErr("session.cursor 不能为负")
	}
	return nil
}

// InputBody 是 TGW → 宿主的指令帧。
type InputBody struct {
	SubmissionID string `json:"submissionId"`
	Text         string `json:"text"`
}

// Validate 核对 input。
func (b InputBody) Validate() error {
	if b.SubmissionID == "" || strings.TrimSpace(b.Text) == "" {
		return protoErr("input 缺少 submissionId 或 text")
	}
	return nil
}

// ProgressBody 是宿主 → TGW 的进度帧。
type ProgressBody struct {
	Kind    string `json:"kind"` // plan / tool / text / wait / usage
	Summary string `json:"summary"`
	Cursor  int    `json:"cursor"`
}

// 进度的种类。
const (
	ProgressPlan  = "plan"
	ProgressTool  = "tool"
	ProgressText  = "text"
	ProgressWait  = "wait"
	ProgressUsage = "usage"
)

// Validate 核对 progress 的取值。
func (b ProgressBody) Validate() error {
	switch b.Kind {
	case ProgressPlan, ProgressTool, ProgressText, ProgressWait, ProgressUsage:
	default:
		return protoErr("progress.kind 是 %q", b.Kind)
	}
	if len(b.Summary) > MaxSummary {
		return protoErr("progress.summary %d 字节，超过上限 %d", len(b.Summary), MaxSummary)
	}
	if b.Cursor < 0 {
		return protoErr("progress.cursor 不能为负")
	}
	return nil
}

// ReserveBody 是宿主 → TGW 的预扣请求。
type ReserveBody struct {
	RequestID    string `json:"requestId"`
	OperationID  string `json:"operationId"`
	SubmissionID string `json:"submissionId"`
	Purpose      string `json:"purpose"` // inference / compaction / summary
}

// 预扣的用途。8.3 定的三个值；引擎里其余几种用途（auto_approver、guardrail、helper、title、probe）
// 如实上报引擎里的小写名称（契约 9.2）。
const (
	PurposeInference  = "inference"
	PurposeCompaction = "compaction"
	PurposeSummary    = "summary"
)

// maxPurposeLen 是 purpose 的字节上限。
const maxPurposeLen = 64

// purposeName 报告 s 是不是一个合法的用途名：非空、只含小写字母、数字、连字符与下划线。
//
// 不限定为已知的几个值（契约 9.2）：任何模型请求都要预扣，出现没见过的用途时照常预扣、照常记录，
// 不能因为校验失败把请求挡在闸门的外面或里面。允许下划线是因为引擎的用途名是 snake_case
// （`auto_approver`、`guardrail`）；上限仍然要有：它是写进数据库的键。
func purposeName(s string) bool {
	if s == "" || len(s) > maxPurposeLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

// Validate 核对 model.reserve。
func (b ReserveBody) Validate() error {
	if b.RequestID == "" || b.OperationID == "" || b.SubmissionID == "" {
		return protoErr("model.reserve 缺少 requestId、operationId 或 submissionId")
	}
	if !purposeName(b.Purpose) {
		return protoErr("model.reserve.purpose 是 %q，应为非空的小写名称", b.Purpose)
	}
	return nil
}

// PermitBody 是 TGW → 宿主的预扣应答。
type PermitBody struct {
	ReplyTo     int    `json:"replyTo"`
	RequestID   string `json:"requestId"`
	OperationID string `json:"operationId"`
	Allowed     bool   `json:"allowed"`
	Remaining   Budget `json:"remaining"`
	Reason      string `json:"reason"`
}

// Validate 核对 model.permit。
func (b PermitBody) Validate() error {
	if b.ReplyTo < 1 || b.RequestID == "" || b.OperationID == "" {
		return protoErr("model.permit 缺少 replyTo、requestId 或 operationId")
	}
	return nil
}

// InteractionBody 是宿主 → TGW 的中断帧。
type InteractionBody struct {
	RequestID        string   `json:"requestId"`
	SessionID        string   `json:"sessionId"`
	TurnID           string   `json:"turnId"`
	SDKInteractionID string   `json:"sdkInteractionId"`
	Kind             string   `json:"kind"` // approval / question / safety
	Tool             string   `json:"tool,omitempty"`
	Args             any      `json:"args,omitempty"`
	Question         string   `json:"question,omitempty"`
	Options          []string `json:"options,omitempty"`
	Code             string   `json:"code,omitempty"`
}

// 中断的种类。
const (
	InteractionApproval = "approval"
	InteractionQuestion = "question"
	InteractionSafety   = "safety"
)

// Validate 核对 interaction。
func (b InteractionBody) Validate() error {
	if b.RequestID == "" || b.SessionID == "" || b.TurnID == "" || b.SDKInteractionID == "" {
		return protoErr("interaction 缺少 requestId、sessionId、turnId 或 sdkInteractionId")
	}
	switch b.Kind {
	case InteractionApproval:
		if b.Tool == "" {
			return protoErr("approval 类型的中断必须带 tool")
		}
	case InteractionQuestion:
		if b.Question == "" {
			return protoErr("question 类型的中断必须带 question")
		}
		if b.Options == nil {
			return protoErr("question 类型的中断必须带 options 数组")
		}
	case InteractionSafety:
		if b.Code == "" {
			return protoErr("safety 类型的中断必须带 code")
		}
	default:
		return protoErr("interaction.kind 是 %q", b.Kind)
	}
	return nil
}

// DecisionBody 是 TGW → 宿主对 interaction 的决定。
type DecisionBody struct {
	ReplyTo          int    `json:"replyTo"`
	RequestID        string `json:"requestId"`
	SDKInteractionID string `json:"sdkInteractionId"`
	Action           string `json:"action"` // approve_once / deny / answer / suspend / cancel
	Answer           string `json:"answer,omitempty"`
	// AuthorizationID 是 approve_once 随带的一次授权号（T506 起应用工具的决定带它，契约第 10.2 节）。
	AuthorizationID string `json:"authorizationId,omitempty"`
}

// 决定的动作。
const (
	ActionApproveOnce = "approve_once"
	ActionDeny        = "deny"
	ActionAnswer      = "answer"
	ActionSuspend     = "suspend"
	ActionCancel      = "cancel"
)

// Validate 核对 decision。
func (b DecisionBody) Validate() error {
	if b.ReplyTo < 1 || b.RequestID == "" || b.SDKInteractionID == "" {
		return protoErr("decision 缺少 replyTo、requestId 或 sdkInteractionId")
	}
	switch b.Action {
	case ActionApproveOnce, ActionDeny, ActionSuspend, ActionCancel:
	case ActionAnswer:
		if b.Answer == "" {
			return protoErr("answer 动作必须带 answer")
		}
	default:
		return protoErr("decision.action 是 %q", b.Action)
	}
	return nil
}

// ToolRequestBody 是宿主 → TGW 的工具调用请求。
type ToolRequestBody struct {
	RequestID        string `json:"requestId"`
	SessionID        string `json:"sessionId"`
	TurnID           string `json:"turnId"`
	CallID           string `json:"callId"`
	SDKInteractionID string `json:"sdkInteractionId"`
	AuthorizationID  string `json:"authorizationId"`
	Tool             string `json:"tool"`
	Args             any    `json:"args"`
}

// Validate 核对 tool.request。
func (b ToolRequestBody) Validate() error {
	if b.RequestID == "" || b.SessionID == "" || b.TurnID == "" || b.CallID == "" || b.Tool == "" {
		return protoErr("tool.request 缺少 requestId、sessionId、turnId、callId 或 tool")
	}
	return nil
}

// ToolResultBody 是 TGW → 宿主的工具结果。
type ToolResultBody struct {
	ReplyTo   int        `json:"replyTo"`
	RequestID string     `json:"requestId"`
	CallID    string     `json:"callId"`
	TurnID    string     `json:"turnId"`
	Result    ToolResult `json:"result"`
}

// ToolResult 是 plan 第 4 节约定的共用输出形状。
type ToolResult struct {
	OK         bool           `json:"ok"`
	Code       string         `json:"code"`
	Summary    string         `json:"summary"`
	Version    string         `json:"version,omitempty"`
	Data       map[string]any `json:"data,omitempty"`
	NextOffset *int           `json:"nextOffset,omitempty"`
}

// 工具结果的错误码（plan 第 4 节「默认值与验证」）。
const (
	CodeInvalid     = "invalid"
	CodeDenied      = "denied"
	CodeConflict    = "conflict"
	CodeMissing     = "missing"
	CodeUnsupported = "unsupported"
	CodeTooLarge    = "too_large"
	CodeIO          = "io"
	CodeInterrupted = "interrupted"
	CodeCheckFailed = "check_failed"
)

// Validate 核对 tool.result。
func (b ToolResultBody) Validate() error {
	if b.ReplyTo < 1 || b.RequestID == "" || b.CallID == "" || b.TurnID == "" {
		return protoErr("tool.result 缺少 replyTo、requestId、callId 或 turnId")
	}
	if !b.Result.OK && b.Result.Code == "" {
		return protoErr("tool.result 失败时必须带 code")
	}
	return nil
}

// AckBody 确认已持久化的对端连续序号。
type AckBody struct {
	Through int `json:"through"`
}

// Validate 核对 ack。
func (b AckBody) Validate() error {
	if b.Through < 1 {
		return protoErr("ack.through 是 %d，应为正整数", b.Through)
	}
	return nil
}

// CancelBody 是 TGW → 宿主的终止原因。
type CancelBody struct {
	Reason string `json:"reason"` // cancelled / paused / yielded / restart / timeout
}

// 终止原因，与 002 的 end_reason 词表对齐。
const (
	CancelCancelled = "cancelled"
	CancelPaused    = "paused"
	CancelYielded   = "yielded"
	CancelRestart   = "restart"
	CancelTimeout   = "timeout"
)

// Validate 核对 cancel。
func (b CancelBody) Validate() error {
	switch b.Reason {
	case CancelCancelled, CancelPaused, CancelYielded, CancelRestart, CancelTimeout:
		return nil
	}
	return protoErr("cancel.reason 是 %q", b.Reason)
}

// ProviderError 是真实上游错误的脱敏摘要（第 6 节的字段名）。
type ProviderError struct {
	Category   string `json:"category"`
	Retryable  bool   `json:"retryable"`
	HTTPStatus *int   `json:"http_status,omitempty"`
	Code       string `json:"code,omitempty"`
}

// 终帧 status=limited 时 detail 的两个约定取值（契约 9.1、9.3）。其余取值是引擎自带的限制原因
// （如 model_call_limit、output_token_limit），由 TGW 按原因核对。
const (
	// DetailBudget：请求被 TGW 的预算闸门拒绝（余额不足）。TGW 转 paused，细因 budget。
	DetailBudget = "tgw_budget"
	// DetailUncertain：宿主等不到 model.permit，或应答与请求对不上。TGW 转 paused，细因 reconcile。
	DetailUncertain = "permit_uncertain"
)

// EndBody 是宿主的终帧。
type EndBody struct {
	Status        EndStatus      `json:"status"`
	SubmissionID  string         `json:"submissionId"`
	SessionID     string         `json:"sessionId"`
	Cursor        int            `json:"cursor"`
	Pending       []string       `json:"pending"`
	TurnID        string         `json:"turnId,omitempty"`
	ProviderError *ProviderError `json:"providerError,omitempty"`
	Detail        string         `json:"detail,omitempty"`
}

// Validate 核对 end。
func (b EndBody) Validate() error {
	switch b.Status {
	case EndCompleted, EndInterrupted, EndFailed, EndCancelled, EndLimited:
	default:
		return protoErr("end.status 是 %q", b.Status)
	}
	if b.SessionID == "" {
		return protoErr("end 缺少 sessionId")
	}
	if b.Pending == nil {
		return protoErr("end.pending 应为数组（非挂起时为空数组）")
	}
	if b.Status == EndInterrupted && len(b.Pending) == 0 {
		return protoErr("interrupted 终帧的 pending 不能为空")
	}
	if b.Status != EndInterrupted && len(b.Pending) != 0 {
		return protoErr("非挂起终帧的 pending 应为空")
	}
	if b.Cursor < 0 {
		return protoErr("end.cursor 不能为负")
	}
	if len(b.Detail) > MaxDetail {
		return protoErr("end.detail %d 字节，超过上限 %d", len(b.Detail), MaxDetail)
	}
	if b.Status != EndFailed && b.Status != EndLimited && b.ProviderError != nil {
		return protoErr("只有失败类终帧才附 providerError")
	}
	return nil
}

// Describe 把帧写成一句话摘要（供任务事件与脱敏日志用）。不含工具参数、正文等可能敏感的内容。
func Describe(f Frame) string {
	switch f.Type {
	case TypeReady:
		var b ReadyBody
		if DecodeBody(f, &b) == nil {
			return fmt.Sprintf("ready %s/%s", b.EngineVersion, b.BridgeVersion)
		}
	case TypeSession:
		var b SessionBody
		if DecodeBody(f, &b) == nil {
			return fmt.Sprintf("session %s", b.SessionID)
		}
	case TypeProgress:
		var b ProgressBody
		if DecodeBody(f, &b) == nil {
			return Clip(fmt.Sprintf("progress[%s] %s", b.Kind, b.Summary), 512)
		}
	case TypeInteraction:
		var b InteractionBody
		if DecodeBody(f, &b) == nil {
			switch b.Kind {
			case InteractionApproval:
				return Clip(fmt.Sprintf("interaction approval %s", b.Tool), 256)
			case InteractionQuestion:
				return Clip(fmt.Sprintf("interaction question %s", b.Question), 256)
			default:
				return Clip(fmt.Sprintf("interaction %s %s", b.Kind, b.Code), 256)
			}
		}
	case TypeEnd:
		var b EndBody
		if DecodeBody(f, &b) == nil {
			s := "end " + string(b.Status)
			if len(b.Pending) > 0 {
				s += fmt.Sprintf("（待办 %d 项）", len(b.Pending))
			}
			if b.ProviderError != nil {
				s += fmt.Sprintf("（%s retryable=%v", b.ProviderError.Category, b.ProviderError.Retryable)
				if b.ProviderError.HTTPStatus != nil {
					s += fmt.Sprintf(" HTTP %d", *b.ProviderError.HTTPStatus)
				}
				s += "）"
			}
			if b.Detail != "" {
				s += "：" + b.Detail
			}
			return Clip(s, 512)
		}
	}
	return f.Type
}
