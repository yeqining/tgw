package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// 受管任务的执行策略与应用工具的持久状态（specs/006-openworker-execution/contracts/execution.md
// 第 5 节、第 10 节；data-model.md 第 1 节）。规范化、校验与判定在 internal/workertools，
// 这里只有数据的形状。

// ExecutionPolicy 是一项受管任务冻结的执行策略（契约第 5 节的 `execution`）。
//
// 目录都是工作根的相对路径：`.` 是工作根，`[]`（显式空数组）关闭对应能力。缺省 readRoots 与
// writeRoots 是 ["."]，其余为空。规范 JSON 是这里字段的顺序，数组已排序去重（契约 10.7）。
type ExecutionPolicy struct {
	ReadRoots     []string       `json:"readRoots"`
	WriteRoots    []string       `json:"writeRoots"`
	CreateRoots   []string       `json:"createRoots"`
	ModifyRoots   []string       `json:"modifyRoots"`
	RequiredFiles []RequiredFile `json:"requiredFiles"`
	// DebugCheckIDs 是逐项预授权的调试检查预设编号（契约第 11 节；T506a 开放）。
	DebugCheckIDs []string `json:"debugCheckIds"`
	// AllowKnowledge 是 P2 知识库开关（契约第 5 节）。只有完整包（含 context_tools 能力）的项目任务可开启，
	// 是否具备能力在提交校验里判（T511）。它不进入 v1 规范 JSON（摘要不变），资料授权另存 context_policy。
	AllowKnowledge bool `json:"allowKnowledge,omitempty"`
	// AllowKnowledgeSet 报告请求里是否显式给出了 allowKnowledge（收紧权限时要区分省略与显式 false）。
	AllowKnowledgeSet bool `json:"-"`
}

// UnmarshalJSON 在解析 ExecutionPolicy 时记下请求里有没有出现 allowKnowledge。
func (p *ExecutionPolicy) UnmarshalJSON(data []byte) error {
	type plain ExecutionPolicy
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*p = ExecutionPolicy(v)
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err == nil {
		if _, ok := keys["allowKnowledge"]; ok {
			p.AllowKnowledgeSet = true
		}
	}
	return nil
}

// canonicalPolicy 是规范 JSON 的形状：字段顺序固定（契约 10.7），数组不为 nil（空数组写成 []）。
type canonicalPolicy struct {
	V             int            `json:"v"`
	ReadRoots     []string       `json:"readRoots"`
	WriteRoots    []string       `json:"writeRoots"`
	CreateRoots   []string       `json:"createRoots"`
	ModifyRoots   []string       `json:"modifyRoots"`
	RequiredFiles []RequiredFile `json:"requiredFiles"`
	DebugCheckIDs []string       `json:"debugCheckIds"`
}

// CanonicalJSON 返回策略的规范 JSON 文本与摘要（`sha256:` 加 64 位小写十六进制，契约 10.7）。
// 传入的应是已规范化的策略（目录已排序去重）。
func (p ExecutionPolicy) CanonicalJSON() (string, string) {
	c := canonicalPolicy{
		V: 1, ReadRoots: nonNilStrings(p.ReadRoots), WriteRoots: nonNilStrings(p.WriteRoots),
		CreateRoots: nonNilStrings(p.CreateRoots), ModifyRoots: nonNilStrings(p.ModifyRoots),
		RequiredFiles: nonNilFiles(p.RequiredFiles), DebugCheckIDs: nonNilStrings(p.DebugCheckIDs),
	}
	b, _ := json.Marshal(c)
	sum := sha256.Sum256(b)
	return string(b), "sha256:" + hex.EncodeToString(sum[:])
}

func nonNilStrings(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func nonNilFiles(v []RequiredFile) []RequiredFile {
	if v == nil {
		return []RequiredFile{}
	}
	return v
}

// RequiredFile 是一项必交的相对路径与「新建或修改」要求（FR-507）。
type RequiredFile struct {
	Path   string `json:"path"`
	Change string `json:"change"` // create / modify / either
}

// 必交物的变更要求。
const (
	ChangeCreate = "create"
	ChangeModify = "modify"
	ChangeEither = "either"
)

// 待办的决定（worker_interactions.decision）。
const (
	InteractPending     = ""
	InteractApproveOnce = "approve_once"
	InteractDeny        = "deny"
	InteractSuspend     = "suspend"
	InteractAnswer      = "answer"
)

// 授权失效的原因（worker_interactions.expire_reason）。
const (
	ExpireBudget = "budget"
)

// 工具动作的状态（worker_actions.status，契约 10.7）。
const (
	ActionDenied    = "denied"    // 硬拒绝或预算不足：没有执行
	ActionRunning   = "running"   // 意图已登记，文件操作进行中
	ActionConfirmed = "confirmed" // 执行并回读成功
	ActionFailed    = "failed"    // 声明的失败（结果码说明原因）
	ActionUnknown   = "unknown"   // 写后没有回执：结果不明，不自动重做
)

// WorkerInteraction 是一条待办（worker_interactions）：TGW 的待办号与 SDK 的交互号分开存。
type WorkerInteraction struct {
	TaskID           int64
	ExecutionRound   int
	InteractionID    string
	SDKInteractionID string
	SessionID        string
	TurnID           string
	RunID            string
	Kind             string
	Tool             string
	ArgsDigest       string
	PolicyVersion    int
	RootIdentity     string
	Target           string
	BeforeDigest     string
	AfterDigest      string
	Preview          string
	Decision         string
	AuthorizationID  string
	DecisionAt       int64
	Delivered        bool
	Consumed         bool
	ExpireReason     string
	// Question 与 Options 是提问待办的脱敏问题与选项（JSON 数组文本，迁移 016）；Answer 是答复正文的明文，
	// 只在落库前与投递时短暂存在，库里只有加密的 AnswerEnc（契约 12.4）。
	Question  string
	Options   string
	Answer    string
	AnswerEnc string
	CreatedAt int64
	UpdatedAt int64
}

// WorkerAction 是一个工具调用键的意图与回执（worker_actions）。
type WorkerAction struct {
	TaskID          int64
	ExecutionRound  int
	ScopeID         string
	SessionID       string
	TurnID          string
	CallID          string
	InteractionID   string
	AuthorizationID string
	RunID           string
	Generation      int
	Tool            string
	ArgsDigest      string
	PolicyVersion   int
	Target          string
	Change          string
	Status          string
	BeforeIdentity  string
	BeforeDigest    string
	ExpectedDigest  string
	AfterDigest     string
	ResultCode      string
	ResultSummary   string
	Diff            string
	// ResolvedBy 是消解这条失败回执的后续成功动作（`session/turn/call`）；空串未消解（契约 11.4）。
	ResolvedBy string
	// Reconciled 是使用者核对（reconcile）的结论：`keep` 或 `replan`，空串未核对（契约 12.7）。
	Reconciled string
	// ContextReceipt 是资料工具回执的 JSON 文本（T511；无正文、无查询词、无绝对路径）；无资料时为空。
	ContextReceipt string
	CreatedAt      int64
	UpdatedAt      int64
}

// WriteAction 报告这是不是有副作用的动作（新建或修改）。
func (a *WorkerAction) WriteAction() bool {
	return a != nil && (a.Change == ChangeCreate || a.Change == ChangeModify)
}
