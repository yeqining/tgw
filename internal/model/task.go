package model

// 本文件是 v0.2 长任务调度平台的领域模型，实体与字段逐个来自
// specs/002-task-scheduler/data-model.md 第 2 节；状态迁移见第 3 节。

// AgentKind 是 agent 的种类（internal/agent 登记表里的标识）。
type AgentKind string

const (
	KindClaudeCode AgentKind = "claude-code"
	KindCodex      AgentKind = "codex"
	// KindOpenWorker 是 v0.4 随包交付的受管执行引擎（specs/006-openworker-execution）。
	// 它不是本机扫描出来的命令行工具，而是由 TGW 启动并管制的专用进程。
	KindOpenWorker AgentKind = "openworker"
)

// Valid 报告 k 是否是已登记的 agent 种类。
func (k AgentKind) Valid() bool {
	return k == KindClaudeCode || k == KindCodex || k == KindOpenWorker
}

// SupportsSubagent 报告这种 agent 是否支持子 agent 配置。只有 Claude Code 有指定子 agent 模型的
// 配置项（research 第 7.1 节已实测）；Codex 的多 agent 能力不在 v0.2 能控制的范围（research 第 8.3 节）。
// OpenWorker 只走主组（006 FR-502：受管引擎固定单主组），没有子 agent 档。
func (k AgentKind) SupportsSubagent() bool { return k == KindClaudeCode }

// AgentTierName 是 agent 两档配置之一：主配置（父 agent 用）与子 agent 配置（data-model.md 2.2b）。
type AgentTierName string

const (
	TierMain     AgentTierName = "main"
	TierSubagent AgentTierName = "subagent"
)

// Valid 报告 t 是否是合法的档位名。
func (t AgentTierName) Valid() bool { return t == TierMain || t == TierSubagent }

// TaskState 是任务的状态（data-model.md 3.1 节）。
type TaskState string

const (
	TaskQueued       TaskState = "queued"
	TaskRunning      TaskState = "running"
	TaskWaitingQuota TaskState = "waiting_quota"
	TaskYielding     TaskState = "yielding"
	TaskPaused       TaskState = "paused"
	TaskDone         TaskState = "done"
	TaskFailed       TaskState = "failed"
	TaskCancelled    TaskState = "cancelled"
)

// AllTaskStates 是全部任务状态。
var AllTaskStates = []TaskState{
	TaskQueued, TaskRunning, TaskWaitingQuota, TaskYielding, TaskPaused, TaskDone, TaskFailed, TaskCancelled,
}

// Terminal 报告任务是否到达终态。终态只有 done、failed、cancelled。
func (s TaskState) Terminal() bool { return s == TaskDone || s == TaskFailed || s == TaskCancelled }

// Retryable 报告使用者能否对任务点「重试」。只有 failed 可以（US4 场景 7）。
func (s TaskState) Retryable() bool { return s == TaskFailed }

// Valid 报告 s 是否是八个状态之一。
func (s TaskState) Valid() bool {
	for _, v := range AllTaskStates {
		if v == s {
			return true
		}
	}
	return false
}

// TaskPriority 是任务的优先级，序号 3、2、1（data-model.md 第 1 节）。
type TaskPriority string

const (
	TaskHigh   TaskPriority = "high"
	TaskMedium TaskPriority = "medium"
	TaskLow    TaskPriority = "low"
)

// AllTaskPriorities 是全部优先级。
var AllTaskPriorities = []TaskPriority{TaskHigh, TaskMedium, TaskLow}

// DefaultTaskPriority 是未指定优先级时的默认值（FR-111）。
const DefaultTaskPriority = TaskMedium

// Rank 返回优先级的序号：高 3、中 2、低 1。
func (p TaskPriority) Rank() int {
	switch p {
	case TaskHigh:
		return 3
	case TaskMedium:
		return 2
	case TaskLow:
		return 1
	}
	return 0
}

// HigherThan 报告 p 是否**严格**高于 o。优先级相同的任务互不让路（data-model.md 3.3 节）。
func (p TaskPriority) HigherThan(o TaskPriority) bool { return p.Rank() > o.Rank() }

// Valid 报告 p 是否是合法的优先级。
func (p TaskPriority) Valid() bool { return p == TaskHigh || p == TaskMedium || p == TaskLow }

// RunEndReason 是一次执行的结束原因（data-model.md 2.4 节）。
type RunEndReason string

const (
	RunSuccess     RunEndReason = "success"
	RunQuota       RunEndReason = "quota"
	RunAgentFailed RunEndReason = "agent_failed"
	RunTimeout     RunEndReason = "timeout"
	RunPaused      RunEndReason = "paused"
	RunYielded     RunEndReason = "yielded"
	RunCancelled   RunEndReason = "cancelled"
	RunRestart     RunEndReason = "restart"
)

// Valid 报告 r 是否是合法的结束原因。
func (r RunEndReason) Valid() bool {
	switch r {
	case RunSuccess, RunQuota, RunAgentFailed, RunTimeout, RunPaused, RunYielded, RunCancelled, RunRestart:
		return true
	}
	return false
}

// QuotaKind 是额度不足的细分（data-model.md 2.4 节）。
type QuotaKind string

const (
	QuotaKeyThreshold  QuotaKind = "key_threshold"
	QuotaNoUpstream    QuotaKind = "no_upstream"
	QuotaUpstreamQuota QuotaKind = "upstream_quota"
)

// Valid 报告 k 是否是合法的额度不足细分。
func (k QuotaKind) Valid() bool {
	return k == QuotaKeyThreshold || k == QuotaNoUpstream || k == QuotaUpstreamQuota
}

// 任务事件的来源（data-model.md 2.5 节）。SourceRestart 是系统自己的一种：进程重启后把执行中的任务
// 放回排队——它不是重试，不消耗自动重试机会（FR-126）。
const (
	SourceAuto    = "auto"
	SourceUser    = "user"
	SourceRestart = "restart"
)

// AgentTier 是 agent 的一档配置：这一档用哪个 token group（data-model.md 2.2b）。
type AgentTier struct {
	AgentID      int64         `json:"-"`
	Tier         AgentTierName `json:"tier"`
	TokenGroupID int64         `json:"groupId"`
	CreatedAt    int64         `json:"createdAt"`
	UpdatedAt    int64         `json:"updatedAt"`
}

// AgentProfile 是 agent 的定义（data-model.md 2.2 节）。
// KeySecretCT 与 KeySecretNonce 是对外 Key 明文的密文与随机数（data-model.md 第 7 节）：
// AAD 为 "agent-key:" + id，所以这份密文不能被挪到别的 agent 上解密。它们不参与 JSON，接口层永远不返回。
type AgentProfile struct {
	ID             int64     `json:"id"`
	Kind           AgentKind `json:"kind"`
	Name           string    `json:"name"`
	ExePath        string    `json:"exePath"`
	Version        string    `json:"version"`
	Enabled        bool      `json:"enabled"`
	UnattendedAck  bool      `json:"unattendedAck"`
	CmdTemplate    string    `json:"cmdTemplate"`
	MaxRunMS       *int64    `json:"maxRunMs"`
	MaxConcurrent  *int      `json:"maxConcurrent"`
	KeyID          *int64    `json:"-"`
	BaseURL        string    `json:"baseUrl"`
	CreatedAt      int64     `json:"createdAt"`
	UpdatedAt      int64     `json:"updatedAt"`
	KeySecretCT    []byte    `json:"-"`
	KeySecretNonce []byte    `json:"-"`
}

// SupportsSubagent 报告这种 agent 是否能配置子 agent 档。由种类决定（规格 Assumptions）。
func (a *AgentProfile) SupportsSubagent() bool { return a.Kind.SupportsSubagent() }

// Task 是一次交给 agent 的完整工作（data-model.md 2.3 节）。
type Task struct {
	ID         int64        `json:"id"`
	Title      string       `json:"title"`
	Cwd        string       `json:"cwd"`
	Priority   TaskPriority `json:"priority"`
	AgentID    *int64       `json:"agentId"`
	UserPrompt string       `json:"-"`
	FullPrompt string       `json:"-"`
	SpecPath   *string      `json:"specPath"`
	NoSpec     bool         `json:"noSpec"`
	// SpecModifiedAt 是执行期间发现规格文档被修改的时刻（US5 场景 9）。
	SpecModifiedAt *int64    `json:"specModifiedAt"`
	State          TaskState `json:"state"`
	SessionID      *string   `json:"sessionId"`
	// QueuedAt 是进入排队的时刻（公平性的起点；只在手动重试时重置）。
	QueuedAt       int64     `json:"queuedAt"`
	StateSince     int64     `json:"stateSince"`
	NextRetryAt    *int64    `json:"nextRetryAt"`
	WaitQuotaMS    int64     `json:"waitQuotaMs"`
	YieldMS        int64     `json:"yieldMs"`
	YieldingTo     *int64    `json:"yieldingTo"`
	YieldSince     *int64    `json:"-"`
	YieldPauseDone bool      `json:"-"`
	QuotaBlocked   bool      `json:"-"`
	ResumeState    TaskState `json:"-"`
	// YieldMSinceQueue 是自当前 QueuedAt 起累计的让路时长，计算有效优先级时扣除；QueuedAt 重置时清零。
	YieldMSinceQueue int64   `json:"-"`
	AutoRetryCount   int     `json:"autoRetryCount"`
	ManualRetryCount int     `json:"manualRetryCount"`
	FailureReason    *string `json:"failureReason"`
	InputTokens      int64   `json:"inputTokens"`
	OutputTokens     int64   `json:"outputTokens"`
	// v0.3：任务所属的项目与规范会话（data-model 2.6 节）。无项目的任务三者为 nil / nil / normal，行为与 v0.2 相同。
	ProjectID     *int64   `json:"projectId"`
	SpecSessionID *int64   `json:"specSessionId"`
	TaskKind      TaskKind `json:"taskKind"`
	CreatedAt     int64    `json:"createdAt"`
}

// YieldSinceOr 返回让路开始的时刻；没有记录时退回 state_since。
func (t *Task) YieldSinceOr(fallback int64) int64 {
	if t.YieldSince != nil {
		return *t.YieldSince
	}
	return fallback
}

// EffectivePriority 返回此刻的有效优先级（data-model.md 3.2 节）：low 且在 queued 上连续等待
// （不含让路）超过 lowMaxWaitMS 时按 medium 计。现算，不落盘。lowMaxWaitMS 为 0 表示关闭公平性提升。
func (t *Task) EffectivePriority(now, lowMaxWaitMS int64) TaskPriority {
	if t.Priority != TaskLow || lowMaxWaitMS <= 0 {
		return t.Priority
	}
	if now-t.QueuedAt-t.YieldMSinceQueue > lowMaxWaitMS {
		return TaskMedium
	}
	return t.Priority
}

// TaskRun 是为一个任务启动一次 agent 进程（data-model.md 2.4 节）。
// OutputTail 不参与 JSON，由详情接口按行数截取后返回。
type TaskRun struct {
	RunID        string       `json:"runId"`
	TaskID       int64        `json:"-"`
	Seq          int          `json:"seq"`
	IsAutoRetry  bool         `json:"isAutoRetry"`
	Resumed      bool         `json:"resumed"`
	StartedAt    int64        `json:"startedAt"`
	FinishedAt   *int64       `json:"finishedAt"`
	EndReason    RunEndReason `json:"endReason"`
	ExitCode     *int         `json:"exitCode"`
	QuotaKind    QuotaKind    `json:"quotaKind"`
	InputTokens  *int64       `json:"inputTokens"`
	OutputTokens *int64       `json:"outputTokens"`
	OutputTail   string       `json:"-"`
	// 受管运行（OpenWorker）补执行轮次、代次与尝试（T510 契约第 3 节）；旧 agent 的运行省略这三项。
	ExecutionRound int `json:"executionRound,omitempty"`
	Generation     int `json:"generation,omitempty"`
	Attempt        int `json:"attempt,omitempty"`
}

// TaskEvent 是一条任务状态变更记录（data-model.md 2.5 节）。
type TaskEvent struct {
	ID        int64     `json:"id"`
	TaskID    int64     `json:"taskId"`
	At        int64     `json:"at"`
	FromState TaskState `json:"fromState"`
	ToState   TaskState `json:"toState"`
	Reason    string    `json:"reason"`
	Source    string    `json:"source"`
}
