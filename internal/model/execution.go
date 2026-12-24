package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// 受管任务的待办快照与人工决定（006 契约第 5 节、第 12 节；T507）。

// 没有交互号的待办用固定的待办号（契约 12.1）：预算、核对、安全。
const (
	PendingIDBudget    = "budget"
	PendingIDReconcile = "reconcile"
	PendingIDSafety    = "safety"
)

// 决定的动作（worker_decisions.action 与决定接口的 action）。extend_budget 在 worker.go。
const (
	DecisionApproveOnce = "approve_once"
	DecisionDeny        = "deny"
	DecisionAnswer      = "answer"
	DecisionReconcile   = "reconcile"
	DecisionRestrict    = "restrict"
)

// 核对的两种结论（契约 12.7）。
const (
	ResolutionKeep   = "keep"
	ResolutionReplan = "replan"
)

// 待办与授权作废的原因（worker_interactions.expire_reason；budget 在 worker_policy.go）。
const (
	ExpireTargetChanged = "target_changed"
	ExpireArgsChanged   = "args_changed"
	ExpireGone          = "gone"
	ExpireRestricted    = "restricted"
	ExpireReplan        = "replan"
	ExpireCancelled     = "cancelled"
)

// ActionUserDenied 是使用者拒绝的回执码：之后的等价请求按它硬拒绝（契约 12.3）。
const ActionUserDenied = "user_denied"

// ActionReconciledKeep / ActionReconciledReplan 与 ResolutionKeep / ResolutionReplan 同值，
// 写在 worker_actions.reconciled 上。

// ExecutionSource 是一条待办的来源：提出它的那一代进程与回合。
type ExecutionSource struct {
	RunID  string `json:"runId"`
	TurnID string `json:"turnId"`
}

// ReconcileItem 是待核对的一条动作（契约 12.7 的现场）。
type ReconcileItem struct {
	CallID     string `json:"callId"`
	Tool       string `json:"tool"`
	Target     string `json:"target"`
	Status     string `json:"status"`
	Before     string `json:"before"`
	Expected   string `json:"expected"`
	Current    string `json:"current"`
	ResultCode string `json:"resultCode"`
}

// ExecutionPending 是快照里的一条待办（契约 12.1）。
type ExecutionPending struct {
	InteractionID  string           `json:"interactionId"`
	Kind           string           `json:"kind"`
	Actions        []string         `json:"actions"`
	ExpectedDigest string           `json:"expectedDigest"`
	Summary        string           `json:"summary"`
	Tool           string           `json:"tool,omitempty"`
	Path           string           `json:"path,omitempty"`
	Diff           string           `json:"diff,omitempty"`
	Before         string           `json:"before,omitempty"`
	After          string           `json:"after,omitempty"`
	Source         *ExecutionSource `json:"source,omitempty"`
	Question       string           `json:"question,omitempty"`
	Options        []string         `json:"options,omitempty"`
	Budget         *ExecutionBudget `json:"budget,omitempty"`
	Resolutions    []string         `json:"resolutions,omitempty"`
	Items          []ReconcileItem  `json:"items,omitempty"`
	Code           string           `json:"code,omitempty"`
	// ActiveLowerBound 非 nil 时，核对必须回送相等的 acceptedActiveMs（契约 12.7）。
	ActiveLowerBound *int64 `json:"activeLowerBoundMs,omitempty"`
}

// ExecutionBudget 是预算与计时的快照。
type ExecutionBudget struct {
	Limit     BudgetVec `json:"limit"`
	Used      BudgetVec `json:"used"`
	Remaining BudgetVec `json:"remaining"`
	Attempt   int       `json:"attempt"`
	ActiveMs  int64     `json:"activeMs"`
	MaxRunMs  *int64    `json:"maxRunMs"`
}

// ExecutionArtifact 是一项必交物的现状（契约 12.1）。
type ExecutionArtifact struct {
	FromAcceptanceRound int    `json:"fromAcceptanceRound,omitempty"`
	FromSource          string `json:"fromSource,omitempty"`
	Path                string `json:"path"`
	Change              string `json:"change"`
	Before              string `json:"before"`
	After               string `json:"after"`
	Source              string `json:"source"`
	Status              string `json:"status"`
}

// ExecutionSnapshot 是任务详情里的 execution（契约 12.1）；决定接口返回的最新快照也是它。
type ExecutionSnapshot struct {
	Baseline      json.RawMessage     `json:"baseline"`
	Round         int                 `json:"round"`
	Version       int                 `json:"version"`
	Policy        *ExecutionPolicy    `json:"policy,omitempty"`
	PolicyDigest  string              `json:"policyDigest,omitempty"`
	PolicyVersion int                 `json:"policyVersion"`
	WaitReason    string              `json:"waitReason"`
	Pending       []ExecutionPending  `json:"pending"`
	Artifacts     []ExecutionArtifact `json:"artifacts"`
	Budget        ExecutionBudget     `json:"budget"`
	LastSeq       int64               `json:"lastSeq"`
}

// ExecutionDecision 是对一条待办的决定请求（契约 12.2）。
type ExecutionDecision struct {
	Round            int    `json:"round"`
	Version          int    `json:"version"`
	RequestID        string `json:"requestId"`
	Action           string `json:"action"`
	ExpectedDigest   string `json:"expectedDigest,omitempty"`
	Answer           string `json:"answer,omitempty"`
	Resolution       string `json:"resolution,omitempty"`
	RemainingGoal    string `json:"remainingGoal,omitempty"`
	AcceptedActiveMs *int64 `json:"acceptedActiveMs,omitempty"`
}

// ExecutionRestrict 是收紧权限的请求（契约 12.6）。
type ExecutionRestrict struct {
	Round     int              `json:"round"`
	Version   int              `json:"version"`
	RequestID string           `json:"requestId"`
	Execution *ExecutionPolicy `json:"execution"`
}

// ExecutionError 是决定接口的业务拒绝：Status 是 HTTP 状态码，Code 是 error.code，Extra 随错误附带。
type ExecutionError struct {
	Status  int
	Code    string
	Message string
	Extra   map[string]any
}

func (e *ExecutionError) Error() string { return e.Message }

func execErr(status int, code, format string, args ...any) *ExecutionError {
	return &ExecutionError{Status: status, Code: code, Message: fmt.Sprintf(format, args...)}
}

// DecisionHash 是一份决定请求的摘要（契约 12.2）：规范 JSON（键排序、无空白）的 SHA-256 十六进制。
// 不含 round、version 与 requestId。
func DecisionHash(interactionID string, d ExecutionDecision) string {
	body, _ := json.Marshal(map[string]any{
		"action": d.Action, "answer": d.Answer, "expectedDigest": d.ExpectedDigest, "interactionId": interactionID,
		"acceptedActiveMs": d.AcceptedActiveMs, "remainingGoal": d.RemainingGoal, "resolution": d.Resolution,
	})
	return hex.EncodeToString(sha256Sum(body))
}

// RestrictHash 是收紧权限请求的摘要：只取策略里给出的字段。
func RestrictHash(r ExecutionRestrict) string {
	body := []byte("null")
	if r.Execution != nil {
		body, _ = json.Marshal(map[string]any{
			"readRoots": r.Execution.ReadRoots, "writeRoots": r.Execution.WriteRoots, "createRoots": r.Execution.CreateRoots,
			"modifyRoots": r.Execution.ModifyRoots, "requiredFiles": r.Execution.RequiredFiles, "debugCheckIds": r.Execution.DebugCheckIDs,
		})
	}
	return hex.EncodeToString(sha256Sum(body))
}

// PendingDigest 是一条待办的审阅摘要（`sha256:` 加 64 位小写十六进制，契约 12.2）。
func PendingDigest(interaction *WorkerInteraction) string {
	body, _ := json.Marshal(map[string]any{
		"v": 1, "kind": interaction.Kind, "interactionId": interaction.InteractionID, "tool": interaction.Tool,
		"target": interaction.Target, "argsDigest": interaction.ArgsDigest, "beforeDigest": interaction.BeforeDigest,
		"afterDigest": interaction.AfterDigest,
	})
	return DigestPrefix + hex.EncodeToString(sha256Sum(body))
}

// SceneDigest 是核对现场的摘要（契约 12.7）。
func SceneDigest(round, generation int, items []ReconcileItem, activeLowerBound *int64) string {
	list := make([]map[string]string, 0, len(items))
	for _, it := range items {
		list = append(list, map[string]string{"after": "", "before": it.Before, "callId": it.CallID, "current": it.Current,
			"expected": it.Expected, "resultCode": it.ResultCode, "status": it.Status, "target": it.Target, "tool": it.Tool})
	}
	body, _ := json.Marshal(map[string]any{"v": 1, "round": round, "generation": generation, "actions": list,
		"activeLowerBoundMs": activeLowerBound})
	return DigestPrefix + hex.EncodeToString(sha256Sum(body))
}

// SafetyDigest 是安全待办的摘要（契约 12.7）。
func SafetyDigest(code string) string {
	body, _ := json.Marshal(map[string]any{"v": 1, "kind": "safety", "code": code})
	return DigestPrefix + hex.EncodeToString(sha256Sum(body))
}

// DigestPrefix 是摘要的固定前缀。
const DigestPrefix = "sha256:"

func sha256Sum(b []byte) []byte {
	sum := sha256.Sum256(b)
	return sum[:]
}

// ValidDecisionDigest 报告 s 是不是 `sha256:` 加 64 位小写十六进制。
func ValidDecisionDigest(s string) bool {
	if len(s) != len(DigestPrefix)+64 || s[:len(DigestPrefix)] != DigestPrefix {
		return false
	}
	for _, c := range s[len(DigestPrefix):] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
