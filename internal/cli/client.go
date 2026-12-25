package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"tgw/internal/model"
)

// 退出码（contracts/cli.md 第 5 节）。
const (
	ExitOK          = 0
	ExitTaskFailed  = 1
	ExitUsage       = 2
	ExitConnect     = 3
	ExitNotFound    = 4
	ExitRejected    = 5
	ExitInterrupted = 130
)

// apiError 表示服务端返回了非 2xx 的 HTTP 响应。
type apiError struct {
	Status     int
	Code       string
	Message    string
	Guide      string
	Candidates []string
	Agents     []agentRef
	RawBody    []byte
}

func (e *apiError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("服务端返回 HTTP %d", e.Status)
}

// connectError 表示无法连接到 TGW（连接被拒或超时 3 秒，对应退出码 3）。
type connectError struct {
	BaseURL string
	Cause   error
}

func (e *connectError) Error() string {
	return fmt.Sprintf("无法连接 TGW（%s）。\n请先启动 TGW：tgw\n如果服务监听在别的地址，用 --url 或环境变量 TGW_URL 指定。", e.BaseURL)
}

func (e *connectError) Unwrap() error { return e.Cause }

// Client 是命令行访问 TGW 看板 HTTP 接口的客户端（contracts/cli.md 第 3、6 节）。
// 写操作自动先 GET /api/session 取会话凭证并带 X-TGW-Session 请求头，不绕过任何访问保护。
type Client struct {
	BaseURL string
	HTTP    *http.Client
	Stream  *http.Client
	token   string
}

// NewClient 创建一个带 3 秒连接超时的客户端。
func NewClient(baseURL string) *Client {
	base := normalizeBaseURL(baseURL)
	if base == "" {
		base = DefaultURL
	}
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	tr := &http.Transport{DialContext: dialer.DialContext}
	return &Client{
		BaseURL: base,
		HTTP:    &http.Client{Transport: tr, Timeout: 15 * time.Second},
		// Stream 不设总超时（跟随模式可能持续数小时），仅连上时受 3 秒 Dial 超时与 ResponseHeaderTimeout 约束。
		Stream: &http.Client{Transport: &http.Transport{
			DialContext:           dialer.DialContext,
			ResponseHeaderTimeout: 5 * time.Second,
		}},
	}
}

// ensureSession 取得一次会话凭证（缓存在本次命令行执行内）。
func (c *Client) ensureSession(ctx context.Context) (string, error) {
	if c.token != "" {
		return c.token, nil
	}
	raw, err := c.do(ctx, http.MethodGet, "/api/session", nil, false)
	if err != nil {
		return "", err
	}
	var sess struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &sess); err != nil || sess.Token == "" {
		return "", fmt.Errorf("解析 /api/session 响应失败")
	}
	c.token = sess.Token
	return c.token, nil
}

// Get 发起只读 GET 请求，返回原始响应体。
func (c *Client) Get(ctx context.Context, path string) ([]byte, error) {
	return c.do(ctx, http.MethodGet, path, nil, false)
}

// Post 发起带会话凭证的 POST 请求，返回原始响应体。
func (c *Client) Post(ctx context.Context, path string, body any) ([]byte, error) {
	return c.do(ctx, http.MethodPost, path, body, true)
}

// Patch 发起带会话凭证的 PATCH 请求，返回原始响应体。
func (c *Client) Patch(ctx context.Context, path string, body any) ([]byte, error) {
	return c.do(ctx, http.MethodPatch, path, body, true)
}

// OpenStream 打开 GET /api/stream SSE 响应，由调用方负责关闭 Body。
func (c *Client) OpenStream(ctx context.Context) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/api/stream", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := c.Stream.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &connectError{BaseURL: c.BaseURL, Cause: err}
	}
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, parseAPIError(resp.StatusCode, raw)
	}
	return resp, nil
}

func (c *Client) do(ctx context.Context, method, path string, body any, needSession bool) ([]byte, error) {
	var token string
	if needSession {
		var err error
		if token, err = c.ensureSession(ctx); err != nil {
			return nil, err
		}
	}
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, rdr)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("X-TGW-Session", token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &connectError{BaseURL: c.BaseURL, Cause: err}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, parseAPIError(resp.StatusCode, raw)
	}
	return raw, nil
}

func parseAPIError(status int, raw []byte) *apiError {
	ae := &apiError{Status: status, RawBody: raw}
	var env struct {
		Error struct {
			Code       string     `json:"code"`
			Message    string     `json:"message"`
			Guide      string     `json:"guide"`
			Candidates []string   `json:"candidates"`
			Agents     []agentRef `json:"agents"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &env) == nil {
		ae.Code = env.Error.Code
		ae.Message = env.Error.Message
		ae.Guide = env.Error.Guide
		ae.Candidates = env.Error.Candidates
		ae.Agents = env.Error.Agents
	}
	return ae
}

// isConnectErr 报告 err 是否是连接 TGW 失败。
func isConnectErr(err error) (*connectError, bool) {
	var ce *connectError
	return ce, errors.As(err, &ce)
}

// asAPIErr 取出服务端错误响应。
func asAPIErr(err error) (*apiError, bool) {
	var ae *apiError
	return ae, errors.As(err, &ae)
}

// ---- 看板接口响应模型（供命令行格式化输出） ----

type agentRef struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Enabled bool   `json:"enabled"`
}

type taskRunRef struct {
	RunID       string `json:"runId"`
	Seq         int    `json:"seq"`
	StartedAt   int64  `json:"startedAt"`
	IsAutoRetry bool   `json:"isAutoRetry"`
}

type taskItem struct {
	Acceptance       *model.Acceptance `json:"acceptance"`
	BlockedBy        []int64           `json:"blockedBy"`
	ID               int64             `json:"id"`
	Title            string            `json:"title"`
	Cwd              string            `json:"cwd"`
	Priority         string            `json:"priority"`
	Effective        string            `json:"effectivePriority"`
	AgentID          *int64            `json:"agentId"`
	Agent            *agentRef         `json:"agent"`
	SpecPath         *string           `json:"specPath"`
	NoSpec           bool              `json:"noSpec"`
	SpecModifiedAt   *int64            `json:"specModifiedAt"`
	State            string            `json:"state"`
	SessionID        *string           `json:"sessionId"`
	QueuedAt         int64             `json:"queuedAt"`
	StateSince       int64             `json:"stateSince"`
	NextRetryAt      *int64            `json:"nextRetryAt"`
	WaitQuotaMS      int64             `json:"waitQuotaMs"`
	YieldMS          int64             `json:"yieldMs"`
	YieldingTo       *int64            `json:"yieldingTo"`
	YieldSince       *int64            `json:"yieldSince"`
	AutoRetryCount   int               `json:"autoRetryCount"`
	ManualRetryCount int               `json:"manualRetryCount"`
	FailureReason    *string           `json:"failureReason"`
	InputTokens      int64             `json:"inputTokens"`
	OutputTokens     int64             `json:"outputTokens"`
	CreatedAt        int64             `json:"createdAt"`
	CurrentRun       *taskRunRef       `json:"currentRun"`
	// Execution 是受管任务的执行快照（T510 契约第 3 节）；旧任务与列表项为 null/省略。
	Execution *executionSnapshot `json:"execution,omitempty"`
}

type taskRunDetail struct {
	RunID       string `json:"runId"`
	Seq         int    `json:"seq"`
	StartedAt   int64  `json:"startedAt"`
	FinishedAt  *int64 `json:"finishedAt"`
	EndReason   string `json:"endReason"`
	Resumed     bool   `json:"resumed"`
	IsAutoRetry bool   `json:"isAutoRetry"`
}

type taskEventDetail struct {
	ID        int64  `json:"id"`
	At        int64  `json:"at"`
	FromState string `json:"fromState"`
	ToState   string `json:"toState"`
	Reason    string `json:"reason"`
	Source    string `json:"source"`
}

type taskDetail struct {
	taskItem
	UserPrompt string            `json:"userPrompt"`
	FullPrompt string            `json:"fullPrompt"`
	Runs       []taskRunDetail   `json:"runs"`
	Events     []taskEventDetail `json:"events"`
	OutputTail string            `json:"outputTail"`
}

// executionPending 是受管任务待办里命令行要显示的字段（T510 契约第 3 节）。
type executionPending struct {
	InteractionID string   `json:"interactionId"`
	Kind          string   `json:"kind"`
	Actions       []string `json:"actions"`
	Summary       string   `json:"summary"`
	Tool          string   `json:"tool"`
	Path          string   `json:"path"`
	Question      string   `json:"question"`
	Options       []string `json:"options"`
}

// executionSnapshot 是任务详情里的 execution 里命令行关心的部分。
type executionSnapshot struct {
	Round      int                `json:"round"`
	Version    int                `json:"version"`
	WaitReason string             `json:"waitReason"`
	Pending    []executionPending `json:"pending"`
	MinAfter   int64              `json:"minAfter"`
	LastSeq    int64              `json:"lastSeq"`
}

// previewInfo 是 POST /api/tasks/preview 的响应（T510 契约第 2 节）。
type previewInfo struct {
	AgentID      int64                  `json:"agentId"`
	Source       string                 `json:"source"`
	Execution    *model.ExecutionPolicy `json:"execution"`
	Acceptance   *model.AcceptancePlan  `json:"acceptance"`
	Budget       *previewBudget         `json:"budget"`
	PolicyDigest string                 `json:"policyDigest"`
	Warnings     []string               `json:"warnings"`
	DebugChecks  []previewDebugCheck    `json:"debugChecks"`
	DependsOn    []int64                `json:"dependsOn"`
}

type previewBudget struct {
	Model int `json:"model"`
	Tool  int `json:"tool"`
	Debug int `json:"debug"`
}

type previewDebugCheck struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Program    string   `json:"program"`
	Args       []string `json:"args"`
	TimeoutSec int      `json:"timeoutSec"`
	Protected  []string `json:"protected"`
	Mutable    []string `json:"mutable"`
}

// ResolveAgentID 按名字（或数字编号）查找已登记的 agent，返回它的 id。
// 找不到时返回 *apiError（422 agent_unavailable，附带已启用的 agent 列表，对应退出码 5）。
func (c *Client) ResolveAgentID(ctx context.Context, nameOrID string) (int64, error) {
	raw, err := c.Get(ctx, "/api/agents")
	if err != nil {
		return 0, err
	}
	var list []agentRef
	if err := json.Unmarshal(raw, &list); err != nil {
		return 0, fmt.Errorf("解析 agent 列表失败：%w", err)
	}
	q := strings.TrimSpace(nameOrID)
	// 先精确按名字匹配（同时支持按 kind 匹配唯一的那一个，以及数字 id）
	for _, a := range list {
		if a.Name == q {
			return a.ID, nil
		}
	}
	if id, err := strconv.ParseInt(q, 10, 64); err == nil && id > 0 {
		for _, a := range list {
			if a.ID == id {
				return a.ID, nil
			}
		}
	}
	// 再按 kind 匹配（如果只有唯一一个同种类的已启用 agent，如 --agent claude-code）
	var byKind []agentRef
	for _, a := range list {
		if a.Kind == q && a.Enabled {
			byKind = append(byKind, a)
		}
	}
	if len(byKind) == 1 {
		return byKind[0].ID, nil
	}
	var enabled []agentRef
	for _, a := range list {
		if a.Enabled {
			enabled = append(enabled, a)
		}
	}
	return 0, &apiError{
		Status:  http.StatusUnprocessableEntity,
		Code:    "agent_unavailable",
		Message: fmt.Sprintf("找不到指定的 agent「%s」", q),
		Agents:  enabled,
	}
}

// listProjects 读取已登记的项目。服务端没有这个接口（连接的是 v0.2 及更早的版本）时返回 ok = false。
func (c *Client) listProjects(ctx context.Context) (list []projectRef, ok bool, err error) {
	raw, err := c.Get(ctx, "/api/projects")
	if err != nil {
		if ae, isAPI := asAPIErr(err); isAPI && ae.Status == http.StatusNotFound {
			return nil, false, nil
		}
		return nil, false, err
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, false, fmt.Errorf("解析项目列表失败：%w", err)
	}
	return list, true, nil
}

// ResolveProjectID 按 --project 的写法（名称、UUID 或数字编号）找到已登记的项目，返回它的 id。
// 找不到、或服务端没有项目接口时返回 err（命令行按用法错误处理：这是参数解析阶段的错误，
// 发生在提交之前，与服务端拒绝受理不同）。err 的文本里带有可用的项目名，方便使用者照着改。
func (c *Client) ResolveProjectID(ctx context.Context, nameOrID string) (int64, error) {
	q := strings.TrimSpace(nameOrID)
	list, ok, err := c.listProjects(ctx)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, fmt.Errorf("找不到项目「%s」：当前连接的 TGW 不支持项目（需要 0.3.0 及以上版本）", q)
	}
	for _, p := range list {
		if p.Name == q || p.UUID == q {
			return p.ID, nil
		}
	}
	if id, err := strconv.ParseInt(q, 10, 64); err == nil && id > 0 {
		for _, p := range list {
			if p.ID == id {
				return p.ID, nil
			}
		}
	}
	var names []string
	for _, p := range list {
		names = append(names, p.Name)
	}
	msg := fmt.Sprintf("找不到指定的项目「%s」", q)
	if len(names) > 0 {
		msg += "；已登记的项目：" + strings.Join(names, "、")
	} else {
		msg += "（还没有登记任何项目，先在看板的「项目」页登记一个）"
	}
	return 0, errors.New(msg)
}

// AutoProjectID 按工作目录找到它所属的已登记项目（规格 FR-204：包含子目录匹配）。
// 不属于任何项目、或服务端不支持项目时返回 (0, nil)——任务照常提交为普通任务。
func (c *Client) AutoProjectID(ctx context.Context, cwd string) (int64, error) {
	list, ok, err := c.listProjects(ctx)
	if err != nil || !ok {
		return 0, err
	}
	return matchProject(cwd, list), nil
}
