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

type Acceptance struct {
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
