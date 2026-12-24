package model

// 验收方案引用项目内的预设，正式提交时由服务端冻结实际检查定义。
type AcceptancePlan struct {
	Mode     string   `json:"mode"`
	CheckIDs []string `json:"checkIds,omitempty"`
	Criteria []string `json:"criteria,omitempty"`
}
type CheckPreset struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Program    string   `json:"program"`
	Args       []string `json:"args"`
	TimeoutSec int      `json:"timeoutSec"`
	Report     string   `json:"report,omitempty"`
	Disabled   bool     `json:"disabled,omitempty"`
	// ProtectedPaths 与 MutablePaths 是 OpenWorker 调试检查的信任边界（006 契约第 11 节）：固定文件与允许
	// 随任务变化的输入。既有 agent 与正式验收不读它们；不用时序列化结果与以前相同。
	ProtectedPaths []string `json:"protectedPaths,omitempty"`
	MutablePaths   []string `json:"mutablePaths,omitempty"`
}
type CheckResult struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Summary    string `json:"summary"`
	DurationMS int64  `json:"durationMs"`
	ExitCode   *int   `json:"exitCode"`
	StartedAt  int64  `json:"startedAt"`
	Version    string `json:"version"`
}
type AcceptanceConfig struct {
	Presets     []CheckPreset   `json:"presets"`
	DefaultPlan *AcceptancePlan `json:"defaultPlan"`
	Version     int64           `json:"version"`
}

// CheckLock 是受管任务的正式验收在提交时锁定的一项检查事实（004 检查边界第 5 点、006 契约 11.5）：
// 程序固定成唯一的绝对路径并记摘要，声明的固定文件记摘要。验收前逐项核对，替换或撤销都记检查异常。
// 只存摘要与路径，不存检查进程的输出与报告正文。
type CheckLock struct {
	ID            string       `json:"id"`
	Program       string       `json:"program"`
	ProgramDigest string       `json:"programDigest"`
	Protected     []LockedFile `json:"protected,omitempty"`
}

// LockedFile 是一项被锁定的固定文件：工作根内的规范相对路径与内容摘要。
type LockedFile struct {
	Path   string `json:"path"`
	Digest string `json:"digest"`
}

// Delivery 保留受管执行核验过的交付清单，旧任务不补造证据。
type Delivery struct {
	ExecutionRound int                 `json:"executionRound,omitempty"`
	DeliverySource string              `json:"deliverySource,omitempty"`
	Artifacts      []ExecutionArtifact `json:"artifacts,omitempty"`
}

type Acceptance struct {
	Delivery
	Plan    AcceptancePlan `json:"plan"`
	Source  string         `json:"source"`
	Status  string         `json:"status"`
	Round   int            `json:"round"`
	Version int64          `json:"version"`
	Digest  string         `json:"digest"`
	Reason  string         `json:"reason"`
	Results []CheckResult  `json:"results"`
	At      int64          `json:"at"`
	RunID   string         `json:"runId,omitempty"`
}
type AcceptanceAction struct {
	Version   int64  `json:"version"`
	RequestID string `json:"requestId"`
	Reason    string `json:"reason"`
	Checked   []int  `json:"checked"`
}
