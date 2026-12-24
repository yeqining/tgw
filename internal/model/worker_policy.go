package model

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
	DebugCheckIDs []int64        `json:"debugCheckIds"`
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
	CreatedAt        int64
	UpdatedAt        int64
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
	CreatedAt       int64
	UpdatedAt       int64
}

// WriteAction 报告这是不是有副作用的动作（新建或修改）。
func (a *WorkerAction) WriteAction() bool {
	return a != nil && (a.Change == ChangeCreate || a.Change == ChangeModify)
}
