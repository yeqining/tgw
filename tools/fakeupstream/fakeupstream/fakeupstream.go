// Package fakeupstream 是演练用的假上游：按控制端点设定的模式，模仿 OpenAI Chat Completions
// 或 Anthropic Messages 协议对推理请求作出响应，用来验证网关的切换、冷却、阈值等行为。
// 行为说明见 specs/001-token-gateway/quickstart.md 第 3 节；单独运行见仓库的
// tools/fakeupstream 命令。
//
// 集成测试在进程内使用：
//
//	u, err := fakeupstream.New(fakeupstream.Options{Name: "A", Proto: fakeupstream.ProtoOpenAI})
//	if err != nil {
//		t.Fatal(err)
//	}
//	srv := httptest.NewServer(u) // Upstream 实现了 http.Handler
//	defer srv.Close()
//	err = u.SetControl(fakeupstream.Control{Mode: fakeupstream.ModeStatus500})
//	stats := u.Stats() // 或经 HTTP：GetStats(ctx, srv.URL)
//
// 对单独运行的实例，用 PostControl 与 GetStats 经 HTTP 控制与读取计数。
package fakeupstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Proto 是假上游模仿的协议，决定推理端点的路径与响应格式。
type Proto string

const (
	// ProtoOpenAI 模仿 OpenAI Chat Completions，端点 POST /v1/chat/completions。
	ProtoOpenAI Proto = "openai"
	// ProtoAnthropic 模仿 Anthropic Messages，端点 POST /v1/messages（查询串忽略）。
	ProtoAnthropic Proto = "anthropic"
)

// Path 返回该协议的推理端点路径。
func (p Proto) Path() string {
	switch p {
	case ProtoOpenAI:
		return "/v1/chat/completions"
	case ProtoAnthropic:
		return "/v1/messages"
	}
	return ""
}

const (
	controlPath = "/__control"
	statsPath   = "/__stats"
)

// Options 是 New 的参数。
type Options struct {
	// Name 是上游名，出现在响应文本（"hello from <name>"）与日志里；为空时取 "fake"。
	Name string
	// Proto 是模仿的协议；为空时取 ProtoOpenAI。
	Proto Proto
	// Logger 是日志输出；为 nil 时不输出任何日志。
	Logger *log.Logger
}

// Stats 是计数器，对应 GET /__stats。
type Stats struct {
	// Requests 是收到的推理请求数，不论最终返回什么状态码。
	Requests int64 `json:"requests"`
	// ControlRequests 是收到的 POST /__control 请求数，包括被拒绝（400）的。
	ControlRequests int64 `json:"controlRequests"`
}

// Upstream 是一个假上游。它实现了 http.Handler，可以直接交给 httptest.NewServer；
// 零值不可用，请用 New 创建。
type Upstream struct {
	name   string
	kind   Proto
	proto  protocol
	logger *log.Logger
	srv    *http.Server
	ctx    context.Context
	cancel context.CancelFunc

	mu    sync.Mutex
	ln    net.Listener
	ctl   Control
	stats Stats
}

// New 按参数创建假上游。Proto 不是 ProtoOpenAI 或 ProtoAnthropic 时返回错误。
func New(opts Options) (*Upstream, error) {
	proto := opts.Proto
	if proto == "" {
		proto = ProtoOpenAI
	}
	name := strings.TrimSpace(opts.Name)
	if name == "" {
		name = "fake"
	}
	var p protocol
	switch proto {
	case ProtoOpenAI:
		p = openaiProtocol{name: name}
	case ProtoAnthropic:
		p = anthropicProtocol{name: name}
	default:
		return nil, fmt.Errorf("不支持的协议 %q：只能是 %q 或 %q", string(proto), ProtoOpenAI, ProtoAnthropic)
	}
	ctx, cancel := context.WithCancel(context.Background())
	u := &Upstream{
		name:   name,
		kind:   proto,
		proto:  p,
		logger: opts.Logger,
		ctx:    ctx,
		cancel: cancel,
		ctl:    Control{Mode: ModeOK}, // 启动时正常响应
	}
	errorLog := opts.Logger
	if errorLog == nil {
		errorLog = log.New(io.Discard, "", 0)
	}
	u.srv = &http.Server{Handler: u, ErrorLog: errorLog, ReadHeaderTimeout: 10 * time.Second}
	return u, nil
}

// Name 返回上游名。
func (u *Upstream) Name() string {
	return u.name
}

// Proto 返回模仿的协议。
func (u *Upstream) Proto() Proto {
	return u.kind
}

// SetControl 整体替换当前模式；mode 未知或数值为负时返回错误，状态不变。
func (u *Upstream) SetControl(ctl Control) error {
	if err := ctl.validate(); err != nil {
		return err
	}
	u.mu.Lock()
	u.ctl = ctl
	u.mu.Unlock()
	u.logf("控制端点：mode=%s delayMs=%d retryAfter=%d resetIn=%d", ctl.Mode, ctl.DelayMs, ctl.RetryAfter, ctl.ResetIn)
	return nil
}

// Control 返回当前模式。
func (u *Upstream) Control() Control {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.ctl
}

// Stats 返回当前计数。
func (u *Upstream) Stats() Stats {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.stats
}

// Start 在 addr 上监听并在后台开始服务；端口可以写 0，实际地址用 Addr 取。
// 关闭用 Close。
func (u *Upstream) Start(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("监听 %s 失败：%w", addr, err)
	}
	u.mu.Lock()
	u.ln = ln
	u.mu.Unlock()
	go func() {
		if err := u.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			u.logf("HTTP 服务结束：%v", err)
		}
	}()
	return nil
}

// Addr 返回 Start 或 Serve 所用的监听地址；还没有监听时返回 nil。
func (u *Upstream) Addr() net.Addr {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ln == nil {
		return nil
	}
	return u.ln.Addr()
}

// Serve 在 ln 上阻塞服务，直到 Close。
func (u *Upstream) Serve(ln net.Listener) error {
	u.mu.Lock()
	u.ln = ln
	u.mu.Unlock()
	return u.srv.Serve(ln)
}

// ListenAndServe 在 addr 上监听并阻塞服务，直到 Close（此时返回 http.ErrServerClosed）。
func (u *Upstream) ListenAndServe(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("监听 %s 失败：%w", addr, err)
	}
	return u.Serve(ln)
}

// Close 立即关闭监听与所有连接，正在等待的 slow 请求也随之结束。
func (u *Upstream) Close() error {
	u.cancel()
	return u.srv.Close()
}

// ServeHTTP 路由：推理端点、/__control 与 /__stats；其他路径 404。
func (u *Upstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case controlPath:
		if r.Method != http.MethodPost {
			methodNotAllowed(w, http.MethodPost)
			return
		}
		u.handleControl(w, r)
	case statsPath:
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		writeJSON(w, http.StatusOK, u.Stats())
	case u.proto.path():
		if r.Method != http.MethodPost {
			methodNotAllowed(w, http.MethodPost)
			return
		}
		u.handleInference(w, r)
	default:
		http.NotFound(w, r)
	}
}

func methodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

// handleControl 处理 POST /__control：整体替换模式，返回 200 与当前完整状态。
func (u *Upstream) handleControl(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	u.stats.ControlRequests++
	u.mu.Unlock()

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeControlError(w, "读取请求体失败："+err.Error())
		return
	}
	var ctl Control
	if err := json.Unmarshal(body, &ctl); err != nil {
		writeControlError(w, "请求体不是合法的 Control JSON："+err.Error())
		return
	}
	if err := u.SetControl(ctl); err != nil {
		writeControlError(w, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ctl)
}

func writeControlError(w http.ResponseWriter, msg string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
}

// handleInference 处理推理请求：先计数，再按当前模式行动。
func (u *Upstream) handleInference(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, maxRequestBytes))
	req := parseInferenceRequest(body)

	u.mu.Lock()
	u.stats.Requests++
	ctl := u.ctl
	u.mu.Unlock()

	withQuery := r.URL.Path
	if r.URL.RawQuery != "" {
		withQuery += "?" + r.URL.RawQuery
	}
	u.logf("%s %s stream=%t mode=%s -> %s", r.Method, withQuery, req.Stream, ctl.Mode, describeOutcome(ctl, req))

	switch ctl.Mode {
	case ModeOK:
		u.proto.respond(w, body, req, 0)
	case ModeStatus500:
		u.writeUpstreamError(w, http.StatusInternalServerError, errInternal)
	case ModeAuth401:
		u.writeUpstreamError(w, http.StatusUnauthorized, errUnauthorized)
	case ModeRateLimit:
		if ctl.RetryAfter > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(ctl.RetryAfter))
		}
		u.writeUpstreamError(w, http.StatusTooManyRequests, errRateLimited)
	case ModeQuotaExhausted:
		// 模仿智谱：业务错误码放在 429 响应体里，重置时刻写在文案里；两种协议都用这个响应体。
		if secs := ctl.quotaRetryAfterSeconds(); secs > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(secs))
		}
		w.Header().Set("x-should-retry", "true")
		writeJSON(w, http.StatusTooManyRequests, zhipuError{Error: zhipuErrorBody{
			Code:    "1316",
			Message: quotaMessage(ctl.ResetIn),
		}})
	case ModeSlow:
		if !u.wait(r, ctl.slowDelay()) {
			return
		}
		u.proto.respond(w, body, req, 0)
	case ModeMidFail:
		if req.Stream {
			u.proto.respond(w, body, req, midFailContentFrames)
		} else {
			u.proto.respond(w, body, req, 0)
		}
	default:
		u.writeUpstreamError(w, http.StatusInternalServerError, errInternal)
	}
}

// describeOutcome 是日志里对这次请求打算返回什么的简述。
func describeOutcome(ctl Control, req inferenceRequest) string {
	switch ctl.Mode {
	case ModeStatus500:
		return "500"
	case ModeAuth401:
		return "401"
	case ModeRateLimit, ModeQuotaExhausted:
		return "429"
	case ModeMidFail:
		if req.Stream {
			return "200，发出两段内容后断开连接"
		}
		return "200（非流式退化为 ok）"
	default:
		return "200"
	}
}

// writeUpstreamError 按假上游的协议写出错误体。
func (u *Upstream) writeUpstreamError(w http.ResponseWriter, status int, kind errorKind) {
	w.Header().Set("x-should-retry", strconv.FormatBool(status >= 500 || status == http.StatusTooManyRequests))
	u.proto.writeError(w, status, kind)
}

// wait 等待 d；请求被取消或假上游被关闭时提前返回 false。
func (u *Upstream) wait(r *http.Request, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-r.Context().Done():
		return false
	case <-u.ctx.Done():
		return false
	}
}

func (u *Upstream) logf(format string, args ...any) {
	if u.logger != nil {
		u.logger.Printf(format, args...)
	}
}

// zhipuError 是智谱风格的错误体：业务错误码放在 error.code 里。
type zhipuError struct {
	Error zhipuErrorBody `json:"error"`
}

type zhipuErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// quotaMessage 生成 1316（5 小时使用上限）的文案，重置时刻为当前时间加 resetIn 分钟。
func quotaMessage(resetIn int) string {
	reset := time.Now().Add(time.Duration(resetIn) * time.Minute)
	return "已达到 5 小时使用上限。您的限额将在 " + reset.Format("2006-01-02 15:04:05") + " 重置"
}

// PostControl 通过 HTTP 设置单独运行的假上游的模式，baseURL 形如 http://127.0.0.1:9901。
// 成功时返回假上游回传的完整状态。
func PostControl(ctx context.Context, baseURL string, ctl Control) (Control, error) {
	var got Control
	err := callJSON(ctx, http.MethodPost, baseURL+controlPath, ctl, &got)
	return got, err
}

// GetStats 通过 HTTP 读取单独运行的假上游的计数。
func GetStats(ctx context.Context, baseURL string) (Stats, error) {
	var got Stats
	err := callJSON(ctx, http.MethodGet, baseURL+statsPath, nil, &got)
	return got, err
}

func callJSON(ctx context.Context, method, url string, in any, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("%s %s 返回 %d：%s", method, url, resp.StatusCode, bytes.TrimSpace(msg))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
