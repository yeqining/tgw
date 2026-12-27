package cli

// v0.5（008 T724、T742、T743）：`tgw task` 是 OpenWorker 任务工作台的普通客户端。
// 本文件放工作台接口的数据模型、任务号校验、请求号与幂等重试等公共部分。

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"time"
)

// approvalRefusedMessage 是命令行拒绝代用户批准/回答待办时的统一说明（T742、FR-718）。
const approvalRefusedMessage = "命令行不代用户批准或回答待办决定：请在任务工作台（或看板）里由使用者本人处理待批准、待回答的事项。"

// retiredTaskIDError 表示使用了已退役的旧数字任务编号或旧 /tasks/<id> 链接。
// 命令行在本地直接拒绝（退出码 4），不访问任何旧接口、不触碰业务库。
type retiredTaskIDError struct {
	Raw string
}

func (e *retiredTaskIDError) Error() string {
	return fmt.Sprintf("任务 %s 已退役：v0.5 不再查询或操作旧数字编号任务，旧 /tasks/<id> 链接也已退役。请使用 ow- 开头的工作台任务号。", e.Raw)
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// validTaskIDSegment 与 internal/workbench.Forward 的校验一致：只含安全字符，不以点开头。
func validTaskIDSegment(s string) bool {
	if s == "" || s == "." || s == ".." || strings.HasPrefix(s, ".") {
		return false
	}
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '-', c == '.':
		default:
			return false
		}
	}
	return true
}

// parseWorkbenchTaskID 校验工作台任务号（ow- 前缀）。旧数字编号与旧 /tasks/<id> 链接返回
// *retiredTaskIDError（退出码 4）；其他非法写法返回普通用法错误（退出码 2）。
func parseWorkbenchTaskID(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("请指定一个任务编号（ow- 开头）")
	}
	low := strings.ToLower(s)
	// 旧链接形态：/tasks/<数字>、#/tasks/<数字>、http://host/tasks/<数字>
	if i := strings.Index(low, "/tasks/"); i >= 0 {
		rest := s[i+len("/tasks/"):]
		if j := strings.IndexAny(rest, "?#/"); j >= 0 {
			rest = rest[:j]
		}
		if isAllDigits(strings.TrimPrefix(rest, "#")) {
			return "", &retiredTaskIDError{Raw: s}
		}
	}
	if s == "#/tasks" || s == "/tasks" {
		return "", &retiredTaskIDError{Raw: s}
	}
	if strings.HasPrefix(s, "#") && isAllDigits(strings.TrimPrefix(s, "#")) {
		return "", &retiredTaskIDError{Raw: s}
	}
	if isAllDigits(s) {
		return "", &retiredTaskIDError{Raw: s}
	}
	if strings.HasPrefix(s, "ow-") {
		if len(s) > 3 && validTaskIDSegment(s) {
			return s, nil
		}
		return "", fmt.Errorf("无效的任务编号「%s」：工作台任务号形如 ow-…", raw)
	}
	return "", fmt.Errorf("无效的任务编号「%s」：工作台任务号形如 ow-…（旧数字编号已退役）", raw)
}

// newRequestID 为一次写操作生成幂等请求号。超时重试时沿用同一个号。
func newRequestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "cli-" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("cli-%d", time.Now().UnixNano())
}

// normalizeOnceAt 把 --once-at 的值规范化：RFC3339、常见的本地日期时间或 Unix 毫秒数。
// 返回要放进请求体的值（字符串或 int64）；不在这里判断是否已过期，由工作台按 FR-707 拒绝。
func normalizeOnceAt(raw string) (any, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, fmt.Errorf("--once-at 不能为空")
	}
	if isAllDigits(s) {
		var ms int64
		if _, err := fmt.Sscan(s, &ms); err == nil && ms > 0 {
			return ms, nil
		}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Format(time.RFC3339), nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t.Format(time.RFC3339), nil
		}
	}
	return nil, fmt.Errorf("无效的 --once-at「%s」：请用 RFC3339（如 2026-12-27T15:00:00+08:00）、YYYY-MM-DD HH:MM 或 Unix 毫秒数", raw)
}

// ---- 工作台响应模型（workbench-api.md 第 2 节） ----
// 侧车沿用上游字段命名，这里对可能的别名做宽松兼容，只取命令行要显示的字段。

type wbCheckResult struct {
	Name       string `json:"name"`
	ID         string `json:"id"`
	Summary    string `json:"summary"`
	Status     string `json:"status"`
	Passed     *bool  `json:"passed"`
	DurationMS int64  `json:"durationMs"`
}

type wbAcceptance struct {
	Status   string          `json:"status"`
	Round    int             `json:"round"`
	Version  int64           `json:"version"`
	Reason   string          `json:"reason"`
	Results  []wbCheckResult `json:"results"`
	Plan     json.RawMessage `json:"plan"`
	Digest   string          `json:"digest"`
	Action   string          `json:"action"`
	At       int64           `json:"at"`
	TaskID   string          `json:"taskId"`
	State    string          `json:"state"`
	Delivery json.RawMessage `json:"delivery"`
}

type wbPending struct {
	InboxItemID   string   `json:"inboxItemId"`
	InteractionID string   `json:"interactionId"`
	Kind          string   `json:"kind"`
	Actions       []string `json:"actions"`
	Summary       string   `json:"summary"`
	Title         string   `json:"title"`
	Question      string   `json:"question"`
	Status        string   `json:"status"`
}

type wbEvent struct {
	ID        int64  `json:"id"`
	Seq       int64  `json:"seq"`
	At        int64  `json:"at"`
	FromState string `json:"fromState"`
	ToState   string `json:"toState"`
	State     string `json:"state"`
	Reason    string `json:"reason"`
}

type wbBudget struct {
	Limit    *wbBudget `json:"limit,omitempty"`
	Used     *wbUsage  `json:"used,omitempty"`
	Model    int       `json:"model"`
	Tool     int       `json:"tool"`
	Debug    int       `json:"debug"`
	Requests int       `json:"requests"`
	Tools    int       `json:"tools"`
	Checks   int       `json:"checks"`
}

type wbUsage struct {
	InputTokens  int64 `json:"inputTokens"`
	OutputTokens int64 `json:"outputTokens"`
	Model        int   `json:"model"`
	Tool         int   `json:"tool"`
	Debug        int   `json:"debug"`
	Requests     int   `json:"requests"`
	Tools        int   `json:"tools"`
	Checks       int   `json:"checks"`
}

type wbRound struct {
	Number int    `json:"number"`
	Round  int    `json:"round"`
	State  string `json:"state"`
	RunID  string `json:"runId"`
}

type wbTask struct {
	ID                string          `json:"id"`
	TaskID            string          `json:"taskId"`
	PlanID            string          `json:"planId"`
	Title             string          `json:"title"`
	Instruction       string          `json:"instruction"`
	Prompt            string          `json:"prompt"`
	State             string          `json:"state"`
	Status            string          `json:"status"`
	Priority          string          `json:"priority"`
	EffectivePriority string          `json:"effectivePriority"`
	Executor          string          `json:"executor"`
	Cwd               string          `json:"cwd"`
	Workdir           string          `json:"workdir"`
	SessionID         string          `json:"sessionId"`
	QueuedAt          int64           `json:"queuedAt"`
	Since             int64           `json:"since"`
	StateSince        int64           `json:"stateSince"`
	StartedAt         int64           `json:"startedAt"`
	CreatedAt         int64           `json:"createdAt"`
	UpdatedAt         int64           `json:"updatedAt"`
	FinishedAt        *int64          `json:"finishedAt"`
	WaitReason        string          `json:"waitReason"`
	WaitQuotaMS       int64           `json:"waitQuotaMs"`
	YieldMS           int64           `json:"yieldMs"`
	Round             int             `json:"round"`
	CurrentRound      int             `json:"currentRound"`
	Rounds            []wbRound       `json:"rounds"`
	Budget            *wbBudget       `json:"budget"`
	Usage             *wbUsage        `json:"usage"`
	InputTokens       int64           `json:"inputTokens"`
	OutputTokens      int64           `json:"outputTokens"`
	Pending           []wbPending     `json:"pending"`
	NeedsAction       bool            `json:"needsAction"`
	DependsOn         []string        `json:"dependsOn"`
	BlockedBy         []string        `json:"blockedBy"`
	Acceptance        *wbAcceptance   `json:"acceptance"`
	AcceptanceStatus  string          `json:"acceptanceStatus"`
	Events            []wbEvent       `json:"events"`
	EventCursor       int64           `json:"eventCursor"`
	LastSeq           int64           `json:"lastSeq"`
	OutputTail        string          `json:"outputTail"`
	Output            []string        `json:"output"`
	Version           int64           `json:"version"`
	AutoRetryCount    int             `json:"autoRetryCount"`
	ManualRetryCount  int             `json:"manualRetryCount"`
	FailureReason     string          `json:"failureReason"`
	LastError         string          `json:"lastError"`
	SpecPath          string          `json:"specPath"`
	NoSpec            bool            `json:"noSpec"`
	ProjectID         json.RawMessage `json:"projectId"`
}

// decodeWbTask 解析任务详情，补齐常见别名（id/taskId、state/status、验收摘要）。
func decodeWbTask(raw []byte) (*wbTask, error) {
	var t wbTask
	if err := json.Unmarshal(raw, &t); err != nil {
		return nil, fmt.Errorf("解析任务详情失败：%w", err)
	}
	if t.ID == "" {
		t.ID = t.TaskID
	}
	if t.State == "" {
		t.State = t.Status
	}
	if t.Budget != nil && t.Budget.Limit != nil {
		t.Usage = t.Budget.Used
		t.Budget = t.Budget.Limit
	}
	if t.Acceptance != nil && t.Acceptance.Status == "" {
		t.Acceptance.Status = t.Acceptance.State
	}
	if t.Acceptance == nil && t.AcceptanceStatus != "" {
		t.Acceptance = &wbAcceptance{Status: t.AcceptanceStatus, Round: t.Round}
	}
	return &t, nil
}

func (t *wbTask) taskID() string {
	if t == nil {
		return ""
	}
	if t.ID != "" {
		return t.ID
	}
	return t.TaskID
}

func (t *wbTask) displayState() string {
	if t == nil {
		return ""
	}
	if t.State != "" {
		return t.State
	}
	return t.Status
}

func (t *wbTask) displayTitle() string {
	if t == nil {
		return ""
	}
	if s := strings.TrimSpace(t.Title); s != "" {
		return s
	}
	for _, p := range []string{t.Instruction, t.Prompt} {
		if s := strings.TrimSpace(p); s != "" {
			if i := strings.IndexAny(s, "\r\n"); i >= 0 {
				s = strings.TrimSpace(s[:i])
			}
			return s
		}
	}
	return "（无标题）"
}

func (t *wbTask) displayPriority() string {
	if t == nil {
		return ""
	}
	if t.Priority != "" {
		return t.Priority
	}
	return t.EffectivePriority
}

func (t *wbTask) displayExecutor() string {
	if t == nil {
		return ""
	}
	if s := strings.TrimSpace(t.Executor); s != "" {
		return s
	}
	return "—"
}

func (t *wbTask) displayCwd() string {
	if t == nil {
		return ""
	}
	if t.Cwd != "" {
		return t.Cwd
	}
	return t.Workdir
}

func (t *wbTask) displaySessionID() string {
	if t == nil {
		return ""
	}
	return strings.TrimSpace(t.SessionID)
}

func (t *wbTask) currentRound() int {
	if t == nil {
		return 1
	}
	if t.Round > 0 {
		return t.Round
	}
	if t.CurrentRound > 0 {
		return t.CurrentRound
	}
	if len(t.Rounds) > 0 {
		last := t.Rounds[len(t.Rounds)-1]
		if last.Number > 0 {
			return last.Number
		}
		if last.Round > 0 {
			return last.Round
		}
	}
	if t.Acceptance != nil && t.Acceptance.Round > 0 {
		return t.Acceptance.Round
	}
	return 1
}

func (t *wbTask) firstTimeMS() int64 {
	if t == nil {
		return 0
	}
	for _, v := range []int64{t.StateSince, t.Since, t.StartedAt, t.UpdatedAt, t.CreatedAt, t.QueuedAt} {
		if v > 0 {
			return v
		}
	}
	return 0
}

func (t *wbTask) displayOutput() string {
	if t == nil {
		return ""
	}
	if strings.TrimSpace(t.OutputTail) != "" {
		return t.OutputTail
	}
	if len(t.Output) > 0 {
		return strings.Join(t.Output, "\n")
	}
	return ""
}

func (t *wbTask) displayDeps() []string {
	if t == nil {
		return nil
	}
	if len(t.BlockedBy) > 0 {
		out := make([]string, 0, len(t.BlockedBy))
		for _, d := range t.BlockedBy {
			out = append(out, fmt.Sprint(d))
		}
		return out
	}
	if len(t.DependsOn) > 0 {
		out := make([]string, 0, len(t.DependsOn))
		for _, d := range t.DependsOn {
			out = append(out, fmt.Sprint(d))
		}
		return out
	}
	return nil
}

func (t *wbTask) pendingSummary() string {
	if t == nil {
		return ""
	}
	for _, p := range t.Pending {
		if p.Status != "" && (p.Status == "resolved" || p.Status == "done" || p.Status == "answered") {
			continue
		}
		for _, s := range []string{p.Summary, p.Title, p.Question} {
			if strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func (t *wbTask) pendingKind() string {
	if t == nil {
		return ""
	}
	for _, p := range t.Pending {
		if p.Status != "" && (p.Status == "resolved" || p.Status == "done" || p.Status == "answered") {
			continue
		}
		if strings.TrimSpace(p.Kind) != "" {
			return strings.TrimSpace(p.Kind)
		}
	}
	return ""
}

// waitReasonKey 返回当前等待/待办的原因键，用于提示去重与判断是否需要人工处理。
func (t *wbTask) waitReasonKey() string {
	if t == nil {
		return ""
	}
	if strings.TrimSpace(t.WaitReason) != "" {
		return strings.TrimSpace(t.WaitReason)
	}
	if k := t.pendingKind(); k != "" {
		return k
	}
	switch t.displayState() {
	case "waiting_pending", "paused":
		return "pending"
	case "waiting_review":
		return "review"
	case "waiting_dep":
		return "dependency"
	case "waiting_quota":
		return "quota"
	}
	return ""
}

func (t *wbTask) tokens() (int64, int64) {
	if t == nil {
		return 0, 0
	}
	if t.Usage != nil && (t.Usage.InputTokens > 0 || t.Usage.OutputTokens > 0) {
		return t.Usage.InputTokens, t.Usage.OutputTokens
	}
	return t.InputTokens, t.OutputTokens
}

func (t *wbTask) acceptanceStatus() string {
	if t == nil || t.Acceptance == nil {
		return ""
	}
	return normalizeAcceptanceStatus(t.Acceptance.Status)
}

// wbPlanResult 是 POST /api/workbench/plans 的响应（workbench-api.md 第 2 节）：{planId, taskId?}。
type wbPlanResult struct {
	PlanID    string  `json:"planId"`
	TaskID    string  `json:"taskId"`
	ID        string  `json:"id"`
	State     string  `json:"state"`
	Priority  string  `json:"priority"`
	SessionID string  `json:"sessionId"`
	Task      *wbTask `json:"task"`
	Plan      *struct {
		ID      string `json:"id"`
		Kind    string `json:"kind"`
		OnceAt  any    `json:"onceAt"`
		NextRun any    `json:"nextRunAt"`
	} `json:"plan"`
}

func (r *wbPlanResult) taskID() string {
	if r == nil {
		return ""
	}
	if r.TaskID != "" {
		return r.TaskID
	}
	if r.Task != nil && r.Task.taskID() != "" {
		return r.Task.taskID()
	}
	if strings.HasPrefix(r.ID, "ow-") {
		return r.ID
	}
	return ""
}

func (r *wbPlanResult) planID() string {
	if r == nil {
		return ""
	}
	if r.PlanID != "" {
		return r.PlanID
	}
	if r.Plan != nil && r.Plan.ID != "" {
		return r.Plan.ID
	}
	if r.ID != "" && r.taskID() == "" {
		return r.ID
	}
	return ""
}

// parseTaskList 解析 GET /api/workbench/tasks 的分页响应：兼容 {items}、{tasks} 与裸数组。
// 返回列表与下一页游标（没有时为空）。
func parseTaskList(raw []byte) ([]wbTask, string, error) {
	trim := bytes.TrimSpace(raw)
	if len(trim) == 0 {
		return nil, "", nil
	}
	if trim[0] == '[' {
		var items []wbTask
		if err := json.Unmarshal(trim, &items); err != nil {
			return nil, "", fmt.Errorf("解析任务列表失败：%w", err)
		}
		for i := range items {
			if items[i].ID == "" {
				items[i].ID = items[i].TaskID
			}
			if items[i].State == "" {
				items[i].State = items[i].Status
			}
		}
		return items, "", nil
	}
	var page struct {
		Items      []wbTask `json:"items"`
		Tasks      []wbTask `json:"tasks"`
		Next       string   `json:"next"`
		NextCursor string   `json:"nextCursor"`
		NextAfter  string   `json:"nextAfter"`
		Cursor     string   `json:"cursor"`
		After      string   `json:"after"`
	}
	if err := json.Unmarshal(trim, &page); err != nil {
		return nil, "", fmt.Errorf("解析任务列表失败：%w", err)
	}
	items := page.Items
	if items == nil {
		items = page.Tasks
	}
	for i := range items {
		if items[i].ID == "" {
			items[i].ID = items[i].TaskID
		}
		if items[i].State == "" {
			items[i].State = items[i].Status
		}
	}
	next := ""
	for _, v := range []string{page.NextAfter, page.NextCursor, page.Cursor, page.After, page.Next} {
		if strings.TrimSpace(v) != "" {
			next = strings.TrimSpace(v)
			break
		}
	}
	return items, next, nil
}

// parseAcceptanceResponse 解析 GET /acceptance 的响应：兼容直接对象与 {acceptance:{...}} 包装。
func parseAcceptanceResponse(raw []byte) (*wbAcceptance, string, string) {
	trim := bytes.TrimSpace(raw)
	if len(trim) == 0 {
		return nil, "", ""
	}
	var env struct {
		wbAcceptance
		Acceptance *wbAcceptance `json:"acceptance"`
		SessionID  string        `json:"sessionId"`
	}
	if err := json.Unmarshal(trim, &env); err != nil {
		return nil, "", ""
	}
	if env.Acceptance != nil {
		return env.Acceptance, env.TaskID, env.SessionID
	}
	acc := env.wbAcceptance
	if acc.Status == "" && acc.Round == 0 && len(acc.Results) == 0 && acc.Reason == "" {
		return nil, acc.TaskID, env.SessionID
	}
	return &acc, acc.TaskID, env.SessionID
}

// ---- 深链 ----

func workbenchTaskURL(baseURL, taskID string) string {
	return strings.TrimRight(baseURL, "/") + "/workbench/#/task/" + url.PathEscape(taskID)
}

func workbenchSessionURL(baseURL, sessionID string) string {
	return strings.TrimRight(baseURL, "/") + "/workbench/#/s/" + url.PathEscape(sessionID)
}

// 受管运行会话只允许订阅，待办操作在任务面板完成。普通会话仍可直达。
func workbenchLink(baseURL string, t *wbTask) string {
	if t != nil && t.displaySessionID() != "" && !strings.HasPrefix(t.displaySessionID(), "__run__") {
		return workbenchSessionURL(baseURL, t.displaySessionID())
	}
	if t != nil && t.taskID() != "" {
		return workbenchTaskURL(baseURL, t.taskID())
	}
	return strings.TrimRight(baseURL, "/") + "/workbench/"
}

func taskPath(taskID string) string {
	return "/api/workbench/tasks/" + url.PathEscape(taskID)
}

// ---- 幂等写请求 ----

// isTransientNetErr 判断传输错误是否值得用同一请求号重试：超时、连接被重置、响应中途断开。
// 连接被拒绝（服务没启动）不重试，直接按退出码 3 报错。
func isTransientNetErr(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, s := range []string{"connection reset", "unexpected eof", "broken pipe", "forcibly closed", "wsarecv", "timeout", "deadline exceeded"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// PostIdempotent 发送带 requestId 的幂等写请求。网络超时或响应丢失时沿用同一请求号重发
// （最多 3 次）；服务端按请求号返回原结果，异内容返回 409 由调用方报错。
func (c *Client) PostIdempotent(ctx context.Context, path string, body any, requestID string) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			wait := time.Duration(attempt) * 150 * time.Millisecond
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wait):
			}
		}
		raw, err := c.Post(ctx, path, body)
		if err == nil {
			return raw, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !isTransientNetErr(err) {
			return nil, err
		}
	}
	return nil, lastErr
}

// GetWithRetry 对只读 GET 做一次瞬态重试（读操作天然幂等）。
func (c *Client) GetWithRetry(ctx context.Context, path string) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt) * 150 * time.Millisecond):
			}
		}
		raw, err := c.Get(ctx, path)
		if err == nil {
			return raw, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !isTransientNetErr(err) {
			return nil, err
		}
	}
	return nil, lastErr
}

// respondStatus 保留给测试：报告 HTTP 状态错误体里是否带指定错误码。
func apiErrorCode(err error) string {
	if ae, ok := asAPIErr(err); ok {
		return ae.Code
	}
	return ""
}
