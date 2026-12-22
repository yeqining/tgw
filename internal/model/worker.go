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

// WorkerWaitReason 是等待连接的细因（第 3 节）：「paused 细因」。T505 只用到 approval / question /
// reconcile；safety / budget 属于后续任务。
const (
	WaitApproval  = "approval"
	WaitQuestion  = "question"
	WaitReconcile = "reconcile"
	WaitSafety    = "safety"
	WaitBudget    = "budget"
)

// WorkerTask 是每任务一行的运行态（worker_tasks）。
type WorkerTask struct {
	TaskID         int64
	ExecutionRound int
	NextGeneration int
	LastSeq        int64
	MinAfter       int64
	Pending        bool
	CreatedAt      int64
	UpdatedAt      int64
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
	CreatedAt         int64
	UpdatedAt         int64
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
	CreatedAt       int64
	UpdatedAt       int64
}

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
)
