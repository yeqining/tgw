// Package model 定义 TGW 的领域模型：实体、枚举、校验与设置默认值。
// 实体与 specs/001-token-gateway/data-model.md 第 2 节一一对应。
package model

// Protocol 是入站与上游使用的协议。
type Protocol string

const (
	ProtocolOpenAI    Protocol = "openai"    // OpenAI Chat Completions
	ProtocolAnthropic Protocol = "anthropic" // Anthropic Messages
	// ProtocolResponses 是 OpenAI 的 Responses API。它只用于**入站**：v0.2 没有这种协议的上游，
	// 所以这种入站一定经过协议转换（contracts/gateway-responses.md）。Valid 对它返回假。
	ProtocolResponses Protocol = "responses"
)

// Valid 报告 p 是否可以作**上游**协议。入站协议多一种（responses），上游协议没有。
// 这个方法只被用来校验上游（store/upstreams.go），不要拿它判断入站协议是否受支持。
func (p Protocol) Valid() bool {
	return p == ProtocolOpenAI || p == ProtocolAnthropic
}

// InboundValid 报告 p 是否是受支持的入站协议。
func (p Protocol) InboundValid() bool {
	return p.Valid() || p == ProtocolResponses
}

// KeyStatus 是对外 Key 的状态。
type KeyStatus string

const (
	KeyActive   KeyStatus = "active"
	KeyDisabled KeyStatus = "disabled"
	KeyRevoked  KeyStatus = "revoked"
)

// OwnerType 是阈值挂靠的对象类型。
type OwnerType string

const (
	OwnerUpstream  OwnerType = "upstream"
	OwnerIssuedKey OwnerType = "issued_key"
)

// WindowKind 是阈值的窗口语义。
type WindowKind string

const (
	WindowFixed    WindowKind = "fixed"    // 首次调用起算的固定窗口
	WindowSliding  WindowKind = "sliding"  // 滑动窗口
	WindowCalendar WindowKind = "calendar" // 日历对齐
)

// ThresholdUnit 是阈值的计量单位（FR-026）。
type ThresholdUnit string

const (
	// UnitRequests 按调用次数计量：一次调用计 1。
	UnitRequests ThresholdUnit = "requests"
	// UnitTokens 按窗口内消耗的 token 总量计量（输入与输出之和，FR-061）。
	UnitTokens ThresholdUnit = "tokens"
)

// ThresholdMode 是阈值的模式。
type ThresholdMode string

const (
	ModeEnforce ThresholdMode = "enforce" // 拦截
	ModeObserve ThresholdMode = "observe" // 仅观察
)

// EjectReason 是上游被自动下架的原因。
type EjectReason string

const (
	ReasonFailure      EjectReason = "failure"
	ReasonQuota        EjectReason = "quota_exhausted"
	ReasonThreshold    EjectReason = "threshold"
	ReasonCredential   EjectReason = "credential_invalid"
	ReasonModelMissing EjectReason = "model_not_found"
)

// AutoState 是与人工下架正交的自动健康状态。
type AutoState string

const (
	AutoServing AutoState = "serving"
	AutoEjected AutoState = "ejected"
)

// EffectiveState 是对外可见的服务状态。上游级多一种「部分可用」：它只有部分模型在架（规格 FR-013）。
// 成员级只用 serving、ejected、pinned_off 三种。
type EffectiveState string

const (
	StateServing   EffectiveState = "serving"
	StatePartial   EffectiveState = "partial"
	StateEjected   EffectiveState = "ejected"
	StatePinnedOff EffectiveState = "pinned_off"
)

// CallOutcome 是一次调用的结果。
type CallOutcome string

const (
	OutcomeSuccess            CallOutcome = "success"
	OutcomeFailed             CallOutcome = "failed"
	OutcomeUnavailable        CallOutcome = "unavailable"
	OutcomeRejectedAuth       CallOutcome = "rejected_auth"
	OutcomeRejectedModel      CallOutcome = "rejected_model"
	OutcomeRejectedThreshold  CallOutcome = "rejected_threshold"
	OutcomeRejectedBadRequest CallOutcome = "rejected_bad_request"
	OutcomeCallerError        CallOutcome = "caller_error"
	OutcomeCancelled          CallOutcome = "cancelled"
	OutcomeMidstreamFailure   CallOutcome = "midstream_failure"
)

// AttemptOutcome 是一次尝试的结果。
type AttemptOutcome string

const (
	AttemptSuccess          AttemptOutcome = "success"
	AttemptFailure          AttemptOutcome = "failure"
	AttemptCallerError      AttemptOutcome = "caller_error"
	AttemptRateLimited      AttemptOutcome = "rate_limited"
	AttemptQuotaExhausted   AttemptOutcome = "quota_exhausted"
	AttemptCredentialFail   AttemptOutcome = "credential_invalid"
	AttemptModelNotFound    AttemptOutcome = "model_not_found"
	AttemptCancelled        AttemptOutcome = "cancelled"
	AttemptMidstreamFailure AttemptOutcome = "midstream_failure"
)

// EventType 是事件的类型。
type EventType string

const (
	EventUpstreamEjected    EventType = "upstream_ejected"
	EventUpstreamRelisted   EventType = "upstream_relisted"
	EventUpstreamPinnedOff  EventType = "upstream_pinned_off"
	EventUpstreamPinnedOn   EventType = "upstream_pinned_on"
	EventThresholdEnforced  EventType = "threshold_enforced"
	EventThresholdRecovered EventType = "threshold_recovered"
	EventThresholdWouldEnf  EventType = "threshold_would_enforce"
	EventConfigChanged      EventType = "config_changed"
	EventProbeFinished      EventType = "probe_finished"
)

// QuotaRule 是使用者为某个上游配置的自定义配额耗尽识别规则。
type QuotaRule struct {
	ID               int64  `json:"id"`
	Name             string `json:"name"`
	MatchStatus      *int   `json:"matchStatus"`
	MatchBodyKeyword string `json:"matchBodyKeyword"`
	CooldownMS       *int64 `json:"cooldownMs"`
	Enabled          bool   `json:"enabled"`
}

// Upstream 是一家厂商的一个可调用入口。
type Upstream struct {
	ID                int64       `json:"id"`
	Name              string      `json:"name"`
	BaseURL           string      `json:"baseUrl"`
	Protocol          Protocol    `json:"protocol"`
	CredentialHint    string      `json:"credentialHint"`
	IsSubscription    bool        `json:"isSubscription"`
	Models            []string    `json:"models"`
	ConnectTimeoutMS  *int64      `json:"connectTimeoutMs"`
	ResponseTimeoutMS *int64      `json:"responseTimeoutMs"`
	Note              string      `json:"note"`
	QuotaRules        []QuotaRule `json:"quotaRules"`
	CreatedAt         int64       `json:"createdAt"`
	UpdatedAt         int64       `json:"updatedAt"`
}

// HasModel 报告上游是否能提供模型 name。
func (u *Upstream) HasModel(name string) bool {
	for _, m := range u.Models {
		if m == name {
			return true
		}
	}
	return false
}

// GroupMember 是 token group 里的一个成员。
type GroupMember struct {
	UpstreamID    int64  `json:"upstreamId"`
	UpstreamModel string `json:"upstreamModel"`
	Weight        int64  `json:"weight"`
}

// TokenGroup 是属性相近、可以互相替代的多个上游的集合。
type TokenGroup struct {
	RoutingStrategy string        `json:"routingStrategy"`
	ID              int64         `json:"id"`
	ModelName       string        `json:"modelName"`
	Note            string        `json:"note"`
	Members         []GroupMember `json:"members"`
	CreatedAt       int64         `json:"createdAt"`
	UpdatedAt       int64         `json:"updatedAt"`
}

// IssuedKey 是签发给调用方的访问凭据。明文不落库，只保存指纹与掩码。
type IssuedKey struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	KeyHash    []byte    `json:"-"`
	KeyHint    string    `json:"keyHint"`
	Status     KeyStatus `json:"status"`
	ExpiresAt  *int64    `json:"expiresAt"`
	GroupIDs   []int64   `json:"-"`
	CreatedAt  int64     `json:"createdAt"`
	RevokedAt  *int64    `json:"revokedAt"`
	LastUsedAt *int64    `json:"lastUsedAt"`
}

// Threshold 是一条「某个时间窗口内最多允许多少」的规则。
// Unit 决定 LimitCount 与用量的含义：requests 是调用次数，tokens 是 token 总量（FR-061）。
type Threshold struct {
	ID           int64         `json:"id"`
	OwnerType    OwnerType     `json:"ownerType"`
	OwnerID      int64         `json:"ownerId"`
	Name         string        `json:"name"`
	Unit         ThresholdUnit `json:"unit"`
	WindowKind   WindowKind    `json:"windowKind"`
	WindowSizeMS int64         `json:"windowSizeMs"`
	Timezone     string        `json:"timezone"`
	LimitCount   int64         `json:"limitCount"`
	Mode         ThresholdMode `json:"mode"`
	CreatedAt    int64         `json:"createdAt"`
	UpdatedAt    int64         `json:"updatedAt"`
}

// ThresholdUsage 是一条阈值当前的用量状态。
type ThresholdUsage struct {
	Used            int64  `json:"used"`
	Remaining       int64  `json:"remaining"`
	WindowStart     *int64 `json:"windowStart"`
	WindowEnd       *int64 `json:"windowEnd"`
	ResetAt         *int64 `json:"resetAt"`
	EnforcedSince   *int64 `json:"enforcedSince"`
	LastTriggeredAt *int64 `json:"lastTriggeredAt"`
}

// ThresholdView 是阈值及其用量，用于看板接口。
type ThresholdView struct {
	Threshold
	OwnerName string         `json:"ownerName"`
	Usage     ThresholdUsage `json:"usage"`
}

// UpstreamRuntime 是上游级运行状态的快照：人工下架、整个上游的下架（凭据失效、阈值达到上限）与最近请求结果。
// 故障、配额耗尽、瞬时限流、模型不存在都按「上游 + 模型」记在 MemberRuntime 里（data-model.md 2.10 节）。
type UpstreamRuntime struct {
	UpstreamID  int64       `json:"-"`
	PinnedOff   bool        `json:"pinnedOff"`
	AutoState   AutoState   `json:"autoState"`
	EjectReason EjectReason `json:"ejectReason"`
	EjectedAt   *int64      `json:"ejectedAt"`
	RecoverAt   *int64      `json:"recoverAt"`
	NeedsManual bool        `json:"needsManual"`
	// 最近一次发往该上游（任一模型）并得到结果的请求（真实调用与主动探测都算，规格 FR-062）。
	LastRequestAt      *int64         `json:"lastRequestAt"`
	LastRequestOK      *bool          `json:"lastRequestOk"`
	LastRequestOutcome AttemptOutcome `json:"lastRequestOutcome"`
	LastErrorHint      string         `json:"lastErrorHint"`
}

// MemberRuntime 是成员（上游 + 上游模型）运行状态的快照。字段含义与 2026-12-21 之前 UpstreamRuntime 里的同名字段一致，
// 只是计数与下架都只针对这一个模型。
type MemberRuntime struct {
	UpstreamID           int64       `json:"-"`
	Model                string      `json:"model"`
	AutoState            AutoState   `json:"autoState"`
	EjectReason          EjectReason `json:"ejectReason"`
	EjectedAt            *int64      `json:"ejectedAt"`
	RecoverAt            *int64      `json:"recoverAt"`
	ConsecutiveFailures  int         `json:"consecutiveFailures"`
	ConsecutiveEjections int         `json:"consecutiveEjections"`
	InRecovery           bool        `json:"inRecovery"`
	RecoverySuccesses    int         `json:"recoverySuccesses"`
	BackoffUntil         *int64      `json:"backoffUntil"`
	BackoffStreak        int         `json:"backoffStreak"`
	NeedsManual          bool        `json:"needsManual"`
	LastErrorHint        string      `json:"lastErrorHint"`
}

// Attempt 是一次调用里对某个上游的一次尝试。
type Attempt struct {
	CacheUsage
	RoutingReason string         `json:"routingReason"`
	Seq           int64          `json:"seq"`
	UpstreamID    int64          `json:"upstreamId"`
	UpstreamName  string         `json:"upstreamName"`
	UpstreamModel string         `json:"upstreamModel"`
	StartedAt     int64          `json:"startedAt"`
	FinishedAt    int64          `json:"finishedAt"`
	FirstByteMS   *int64         `json:"firstByteMs"`
	Outcome       AttemptOutcome `json:"outcome"`
	HTTPStatus    *int           `json:"httpStatus"`
	InputTokens   *int64         `json:"inputTokens"`
	OutputTokens  *int64         `json:"outputTokens"`
	ErrorHint     string         `json:"errorHint"`
}

// Charge 记录一次调用对一条阈值的扣减。
type Charge struct {
	ThresholdID   int64  `json:"thresholdId"`
	ThresholdName string `json:"thresholdName"`
	ChargedAt     int64  `json:"chargedAt"`
	RefundedAt    *int64 `json:"refundedAt"`
}

// Call 是一次调用的记录。请求与响应的正文不记录。
type Call struct {
	CacheUsage
	RoutingStrategy string      `json:"routingStrategy"`
	SessionSource   string      `json:"sessionSource"`
	SessionHash     string      `json:"sessionHash"`
	RoutingReason   string      `json:"routingReason"`
	SwitchReason    string      `json:"switchReason"`
	AffinityHit     bool        `json:"affinityHit"`
	AffinityChanged bool        `json:"affinityChanged"`
	RequestID       string      `json:"requestId"`
	StartedAt       int64       `json:"startedAt"`
	FinishedAt      int64       `json:"finishedAt"`
	KeyID           *int64      `json:"keyId"`
	KeyName         string      `json:"keyName"`
	TokenGroupID    *int64      `json:"-"`
	ModelName       string      `json:"modelName"`
	InboundProtocol Protocol    `json:"inboundProtocol"`
	Converted       bool        `json:"converted"`
	Switched        bool        `json:"switched"`
	Outcome         CallOutcome `json:"outcome"`
	HTTPStatus      int         `json:"httpStatus"`
	ErrorCode       string      `json:"errorCode"`
	ErrorHint       string      `json:"errorHint"`
	AttemptCount    int         `json:"attemptCount"`
	InputTokens     *int64      `json:"inputTokens"`
	OutputTokens    *int64      `json:"outputTokens"`
	IsProbe         bool        `json:"isProbe"`
	// TaskRunID 是这次调用所属的任务执行标识（v0.2，data-model.md 2.6 节）。
	// 网关从请求头 X-TGW-Task-Run 读出；不是由调度器发起的调用为 nil。
	TaskRunID *string `json:"taskRunId"`
	// WorkbenchSession、WorkbenchTask、WorkbenchRound 是工作台调用的归属（v0.5，FR-704、T714）：
	// 分别来自请求头 X-TGW-Workbench-Session、X-TGW-Workbench-Task、X-TGW-Workbench-Round。
	// 请求头缺失、调用不是工作台发起时为 nil。标识只用于记录归属与筛选，不参与鉴权、选路或执行配置。
	WorkbenchSession *string   `json:"workbenchSession"`
	WorkbenchTask    *string   `json:"workbenchTask"`
	WorkbenchRound   *string   `json:"workbenchRound"`
	Attempts         []Attempt `json:"attempts,omitempty"`
	Charges          []Charge  `json:"charges,omitempty"`
}

// Event 是一条状态变更记录。
type Event struct {
	ID         int64     `json:"id"`
	At         int64     `json:"at"`
	Type       EventType `json:"type"`
	ObjectType string    `json:"objectType"`
	ObjectID   int64     `json:"objectId"`
	ObjectName string    `json:"objectName"`
	Reason     string    `json:"reason"`
	Source     string    `json:"source"`
	Detail     string    `json:"detail"`
}

// CacheUsage 的空指针表示上游未报告，区别于明确的零。
type CacheUsage struct {
	CacheReadTokens  *int64 `json:"cacheReadTokens"`
	CacheWriteTokens *int64 `json:"cacheWriteTokens"`
}

const (
	RouteSession = "session"
	RouteLegacy  = "legacy"
	RouteRandom  = "random"
	RouteCache   = "cache"
	RoutePrimary = "primary"
)
