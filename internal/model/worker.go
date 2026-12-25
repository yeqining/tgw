package model

// OpenWorker 受管执行的持久状态（specs/006-openworker-execution/data-model.md 第 1 节、契约第 8 节）。

// WorkerRunMode 是一代受管进程的启动模式（start.mode）。
const (
	WorkerModeNew      = "new"
	WorkerModeResume   = "resume"
	WorkerModeContinue = "continue"
)

// WorkerSettle 是一代进程在 TGW 里的收尾状态（worker_runs.settle_state）。
const (
	// WorkerSettlePending：运行中，或已退出但尚未裁决。
	WorkerSettlePending = "pending"
	// WorkerSettleConcluded：已按终帧与退出码裁决完毕。
	WorkerSettleConcluded = "concluded"
	// WorkerSettleReconcile：结果不确定，需要核对（第 3 节）。
	WorkerSettleReconcile = "reconcile"
	// WorkerSettleAborted：被调度器中止（主动终止，没收到终帧也不是异常）。
	WorkerSettleAborted = "aborted"
)

// WorkerWaitReason 是等待连接的细因（第 3 节）：「paused 细因」。approval / question / reconcile 由 T505
// 交付；budget 由 T505b 交付（预算不足时等人追加）；safety 属于后续任务。
const (
	WaitApproval  = "approval"
	WaitQuestion  = "question"
	WaitReconcile = "reconcile"
	WaitSafety    = "safety"
	WaitBudget    = "budget"
)

// 预扣的种类（worker_reservations.kind）与每种的扣减向量（data-model 第 3 节第 3 条）。
// 三种计数分开：预算是「次数」，用量是网关调用记录里的 token（FR-504：不能用预扣数代替）。
const (
	ReserveModel = "model" // 模型请求 (1,0,0)
	ReserveTool  = "tool"  // 实际执行的工具 (0,1,0)
	ReserveDebug = "debug" // 调试检查 (0,1,1)
)

// WorkerReservation 是一次成功的预扣（worker_reservations）。被拒的预扣不写行、不扣，只记事件
// （「预算不足的拒绝仅记录待办与事件，不占成功预扣唯一键」）。
type WorkerReservation struct {
	TaskID         int64
	ExecutionRound int
	Kind           string
	OperationID    string
	RunID          string
	Fingerprint    string
	CostModel      int
	CostTool       int
	CostDebug      int
	BudgetVersion  int
	Allowed        bool
	Reason         string
	CreatedAt      int64
}

// 决定的动作（worker_decisions.action）。判重域是 (task_id, request_id)，跨轮次唯一。
const (
	DecisionExtendBudget = "extend_budget"
)

// 决定的响应状态（worker_decisions.status）。
const (
	DecisionApplied  = "applied"  // 首次成功
	DecisionRejected = "rejected" // 业务上拒绝（如预算版本过期）
	DecisionConflict = "conflict" // 同请求号、不同内容
)

// WorkerDecision 是一条请求的决定（worker_decisions）：同一个请求号重放时返回它，不重复生效。
type WorkerDecision struct {
	TaskID         int64
	RequestID      string
	Action         string
	RequestHash    string
	ExecutionRound int
	Version        int
	Status         string
	Result         string // JSON 对象文本（脱敏）
	CreatedAt      int64
}

// WorkerTask 是每任务一行的运行态（worker_tasks）。
type WorkerTask struct {
	TaskID         int64
	ExecutionRound int
	NextGeneration int
	LastSeq        int64
	MinAfter       int64
	Pending        bool
	// Version 是任务级决定版本（迁移 016，契约 12.1）：只在策略、待办或可用动作变化时加 1。
	Version   int
	CreatedAt int64
	UpdatedAt int64
}

// WorkerBinding 是每次执行轮次一行的绑定（worker_bindings）。
type WorkerBinding struct {
	TaskID            int64
	ExecutionRound    int
	AgentID           *int64
	ProjectID         *int64
	ScopeID           string
	StateDir          string
	SessionID         string
	SubmissionID      string
	Cursor            int64
	WaitingGeneration *int
	WaitReason        string
	HasSession        bool
	BaseURL           string
	// 预算总额、已用量与预算版本（data-model 第 2 节）。预算按执行轮次分配：首次提交是 32 / 64 / 3，
	// 审批、回答、重启、续作、额度恢复、重试都沿用同一份余额；用户明确追加时三项总额各加一份、
	// 版本加 1、已用量不变；确认返工开新轮才新分配一份。0 表示这一轮还没有分配预算。
	BudgetModel   int
	BudgetTool    int
	BudgetDebug   int
	UsedModel     int
	UsedTool      int
	UsedDebug     int
	BudgetVersion int
	// 这一轮的活动毫秒（跨进程累计，单调时钟；契约 9.6）与尝试编号（失败重试开始新的尝试）。
	ActiveMs int64
	Attempt  int
	// 当前轮的用量（契约 9.7）：只累计已核实的代；UsageUnverified 是这一轮里有几代的用量未核实。
	InputTokens     int64
	OutputTokens    int64
	UsageUnverified int
	// 冻结的执行策略与它的摘要、策略版本（契约 10.7）。Policy 是规范 JSON 文本；空串表示 T506 之前
	// 提交的任务——按默认策略执行，不补造。
	Policy        string
	PolicyDigest  string
	PolicyVersion int
	WorkRoot      string
	RootIdentity  string
	Baseline      string
	BaselineAt    int64
	// DebugChecks 是受理时冻结的调试清单（规范 JSON 文本，契约 11.2）；空串表示没有调试授权。
	DebugChecks string
	// ReplanGoal 是核对时使用者写的剩余目标（契约 12.7）；下一次启动取走后清空。
	ReplanGoal string
	// ContextPolicy 与 ContextDigest 是这一轮冻结的资料授权（T511；迁移 019）。未授权时为空串。
	ContextPolicy string
	ContextDigest string
	// ContextReplanRequired 为真表示资料授权收紧后旧会话含已撤权或可能已外发的上下文（t511 第 4.3 节），
	// 核对时不能 keep，只能重新规划至干净会话。
	ContextReplanRequired bool
	// ActiveLowerBoundMs 是当前待核对里未核实的活动时长下界（T510，迁移 018）：重启时进程未回收留下，
	// 独立于可清理的事件保存；核对结清后清空。
	ActiveLowerBoundMs *int64
	CreatedAt          int64
	UpdatedAt          int64
}

// BudgetVec 是预算的三元组（模型、工具、调试）。
type BudgetVec struct {
	Model int `json:"model"`
	Tool  int `json:"tool"`
	Debug int `json:"debug"`
}

// BudgetLeft 报告三项余额：总额减已用量，下限为 0。
func (b *WorkerBinding) BudgetLeft() BudgetVec {
	if b == nil {
		return BudgetVec{}
	}
	return BudgetVec{Model: max(b.BudgetModel-b.UsedModel, 0), Tool: max(b.BudgetTool-b.UsedTool, 0), Debug: max(b.BudgetDebug-b.UsedDebug, 0)}
}

// Waiting 报告这一轮是否有未解除的等待连接（待批准、待回答、待核对……）。
//
// 等待连接存在的标志是 WaitReason 非空，不是 WaitingGeneration 非空：待批准、待回答要连到提出请求的
// 那一代进程（有代次），而「待核对」不绑定到某一代（代次为空）。只看代次会把待核对漏掉——
// 普通的「继续」就能跳过它（FR-510）。两者由 SetWorkerWaitTx 一起写入、一起清除。
func (b *WorkerBinding) Waiting() bool { return b != nil && b.WaitReason != "" }

// WorkerRun 是每代进程一行（worker_runs）。
type WorkerRun struct {
	RunID           string
	TaskID          int64
	ExecutionRound  int
	Generation      int
	Attempt         int
	Mode            string
	StartedAt       int64
	ReapedAt        *int64
	PID             int
	ProtocolVersion int
	EngineVersion   string
	EngineDigest    string
	LastPeerSeq     int
	LastOwnSeq      int
	EndStatus       string
	EndSummary      string
	EndReceived     bool
	ExitCode        *int
	SettleState     string
	StopIntent      string
	SettleDetail    string
	StderrTail      string
	// 这一代进程的活动时长（毫秒）：运行中每秒固化一次，回收时补齐尾段（契约 9.6）。
	ActiveMs int64
	// 这一代的对账事实（契约 9.7）：允许预扣数、网关调用数、对账结论（空串 未对账 / ok / defect）。
	ReservedCount  int
	CallCount      int
	UsageReconcile string
	CreatedAt      int64
	UpdatedAt      int64
}

// 对账结论（worker_runs.usage_reconcile，契约 9.7）。
const (
	UsageReconcileOK     = "ok"
	UsageReconcileDefect = "defect"
)

// WorkerSubmission 是提交号的状态（worker_submissions.state）。
const (
	SubmissionBeforeSend = "before_send"
	SubmissionSubmitted  = "submitted"
	SubmissionEnded      = "ended"
	SubmissionReconcile  = "reconcile"
)

// WorkerSubmission 是一次会话里提交过的一个 submissionId。
type WorkerSubmission struct {
	ScopeID        string
	SessionID      string
	SubmissionID   string
	TaskID         int64
	ExecutionRound int
	State          string
	TurnID         string
	CreatedAt      int64
	UpdatedAt      int64
}

// WorkerEvent 是任务级单调序号的脱敏事件（worker_events）。
type WorkerEvent struct {
	TaskID         int64
	Seq            int64
	ExecutionRound int
	RunID          string
	At             int64
	Kind           string
	Summary        string
	Refs           string // JSON 对象文本
	SourceCursor   *int64
}

// 事件种类（worker_events.kind）。T505 用到这些；后续任务可加新的。
const (
	WorkerEventRunStart    = "run_start"
	WorkerEventRunEnd      = "run_end"
	WorkerEventProgress    = "progress"
	WorkerEventInteraction = "interaction"
	WorkerEventDecision    = "decision"
	WorkerEventSubmission  = "submission"
	WorkerEventSession     = "session"
	WorkerEventStop        = "stop"
	// 预扣：允许与被拒各一条（T505b）。被拒的预扣不占预扣表的唯一键，结果只留在这里。
	WorkerEventReserve = "reserve"
	// 预算：分配第一份、用户追加（T505b）。
	WorkerEventBudget = "budget"
	// 工具：一个调用得到了结果（T506）——成功回执或声明的失败。
	WorkerEventTool = "tool"
	// 基线：必交物与工作根身份在首次启动之前冻结（T506）。
	WorkerEventBaseline = "baseline"
)

// 私有会话的留存状态（worker_sessions.state，T510 契约第 5 节）。
const (
	WorkerSessionActive   = "active"
	WorkerSessionRetained = "retained"
	WorkerSessionClearing = "clearing"
	WorkerSessionFailed   = "failed"
	WorkerSessionCleared  = "cleared"
)

// WorkerSession 是按 (agent_id, scope_id) 归并的私有会话留存与清除状态（迁移 018）。
type WorkerSession struct {
	AgentID          int64
	ScopeID          string
	State            string
	ReleasedAt       int64
	FailReason       string
	ClearRequestedAt int64
	ClearedAt        int64
	RequestID        string
	UpdatedAt        int64
}
