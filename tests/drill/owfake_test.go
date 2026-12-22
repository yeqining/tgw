package drill

// 可脚本化的假上游（006 的受管演练用）：按调用顺序返回预设的 Chat Completions 流式响应。
// Phase 1 探针的 fake/server.py 是 Python 版；这里是 Go 版，同一份脚本的语义：
//
//	{"1": {"kind": "text", "text": "……"}}
//	{"2": {"kind": "tool", "calls": [{"id": "call-1", "name": "ask_user", "args": {"question": "…", "options": ["可以"]}}]}
//	{"3": {"kind": "status", "code": 429, "ecode": "rate_limit_exceeded"}}
//
// 自带的 tools/fakeupstream 只支持固定模式（ok、429、500……），不能按调用顺序给出工具调用；
// 受管引擎的演练要验证「第 N 次调用让模型提问」，所以需要这一份。
//
// 它只在本机回环地址上监听，记录每个请求的要点（模型、消息数、工具名、运行头是否存在），
// 不保存认证信息，也不保存 messages/tools 的正文。

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// scriptStep 是脚本里的一步。
type scriptStep struct {
	Kind  string         `json:"kind"` // text / tool / status
	Text  string         `json:"text,omitempty"`
	Calls []scriptedCall `json:"calls,omitempty"`
	Code  int            `json:"code,omitempty"`
	ECode string         `json:"ecode,omitempty"`
	Abort string         `json:"abort,omitempty"` // "before_usage"：流中断
	Patch map[string]any `json:"patch,omitempty"` // 追加到 delta 上的额外字段
}

type scriptedCall struct {
	ID   string         `json:"id"`
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
}

// scriptedUpstream 是一个正在运行的可脚本化假上游。
type scriptedUpstream struct {
	base string
	h    *scriptedHandler
}

// scriptedRequest 是一次推理请求的要点（不含认证信息与正文）。
type scriptedRequest struct {
	N            int      `json:"n"`
	Model        string   `json:"model"`
	Messages     int      `json:"messages"`
	ToolCalls    int      `json:"toolCalls"` // messages 里 role=tool 的条数
	Tools        []string `json:"tools"`     // 请求里声明的工具名
	HasRunHeader bool     `json:"hasRunHeader"`
	LastRole     string   `json:"lastRole"`
	LastToolID   string   `json:"lastToolId"`
	Stream       bool     `json:"stream"`
	Roles        []string `json:"roles"`       // messages 的角色序列（不含正文）
	LastContent  string   `json:"lastContent"` // 最后一条消息的 content 前 400 字节（续作提示词要用）
}

// scriptedHandler 按脚本应答。
type scriptedHandler struct {
	script map[int]scriptStep
	max    int
	mu     sync.Mutex
	calls  []scriptedRequest
	hold   map[int]chan struct{} // 需要卡住的调用序号（测试稍后放行）
}

func (h *scriptedHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/__calls":
		h.mu.Lock()
		data, _ := json.Marshal(h.calls)
		h.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
		return
	case "/__release":
		var body struct {
			N int `json:"n"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		h.mu.Lock()
		if ch, ok := h.hold[body.N]; ok {
			delete(h.hold, body.N)
			close(ch)
		}
		h.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.URL.Path != "/v1/chat/completions" || r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	var req struct {
		Model    string            `json:"model"`
		Stream   bool              `json:"stream"`
		Messages []json.RawMessage `json:"messages"`
		Tools    []struct {
			Type     string `json:"type"`
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	_ = json.Unmarshal(raw, &req)

	h.mu.Lock()
	n := len(h.calls) + 1
	summary := summarizeChat(n, req.Model, req.Stream, req.Messages, req.Tools, r.Header.Get("X-TGW-Task-Run") != "")
	h.calls = append(h.calls, summary)
	step, ok := h.script[n]
	hold := h.hold[n]
	if n > h.max {
		h.max = n
	}
	h.mu.Unlock()
	if hold != nil {
		<-hold
	}
	if !ok {
		writeScriptedError(w, http.StatusInternalServerError, "server_error", "", fmt.Sprintf("no script for call %d", n))
		return
	}
	switch step.Kind {
	case "status":
		writeScriptedError(w, step.Code, "rate_limit_error", step.ECode, "injected")
		return
	case "text", "tool", "":
		writeScriptedStream(w, req.Model, step)
	}
}

func summarizeChat(n int, model string, stream bool, messages []json.RawMessage, tools []struct {
	Type     string `json:"type"`
	Function struct {
		Name string `json:"name"`
	} `json:"function"`
}, hasRun bool) scriptedRequest {
	s := scriptedRequest{N: n, Model: model, Stream: stream, Messages: len(messages), HasRunHeader: hasRun, Tools: []string{}}
	for _, t := range tools {
		if t.Type == "function" {
			s.Tools = append(s.Tools, t.Function.Name)
		}
	}
	sort.Strings(s.Tools)
	for _, m := range messages {
		var mm struct {
			Role       string          `json:"role"`
			ToolCallID string          `json:"tool_call_id"`
			Content    json.RawMessage `json:"content"`
		}
		if json.Unmarshal(m, &mm) != nil {
			continue
		}
		s.Roles = append(s.Roles, mm.Role)
		s.LastRole = mm.Role
		s.LastContent = clipContent(mm.Content)
		if mm.Role == "tool" {
			s.ToolCalls++
			s.LastToolID = mm.ToolCallID
		}
	}
	return s
}

// clipContent 取一条消息的 content 的开头（字符串，或 text 片段数组拼起来），最多 400 字节；不是字符串时为空。
func clipContent(raw json.RawMessage) string {
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return clipRunes(str)
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var b strings.Builder
		for _, p := range parts {
			if p.Type == "text" {
				b.WriteString(p.Text)
			}
		}
		return clipRunes(b.String())
	}
	return ""
}

func clipRunes(s string) string {
	r := []rune(s)
	if len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return s
}

func writeScriptedError(w http.ResponseWriter, status int, etype, ecode, message string) {
	body, _ := json.Marshal(map[string]any{"error": map[string]any{
		"message": message, "type": etype, "code": ecode, "param": nil}})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", fmt.Sprint(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// writeScriptedStream 按步骤写出一段 chat.completion.chunk 流（与探针的 server.py 同一分片方式）。
func writeScriptedStream(w http.ResponseWriter, model string, step scriptStep) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Transfer-Encoding", "chunked")
	w.WriteHeader(http.StatusOK)
	cid := fmt.Sprintf("chatcmpl-script-%d", time.Now().UnixNano())
	now := time.Now().Unix()
	chunk := func(delta map[string]any, finish any) map[string]any {
		return map[string]any{"id": cid, "object": "chat.completion.chunk", "created": now, "model": model,
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}}
	}
	var frames []map[string]any
	if step.Kind == "tool" {
		frames = append(frames, chunk(map[string]any{"role": "assistant", "content": ""}, nil))
		for i, c := range step.Calls {
			args, _ := json.Marshal(c.Args)
			frames = append(frames, chunk(map[string]any{"tool_calls": []any{map[string]any{
				"index": i, "id": c.ID, "type": "function",
				"function": map[string]any{"name": c.Name, "arguments": string(args)}}}}, nil))
		}
		frames = append(frames, chunk(map[string]any{}, "tool_calls"))
	} else {
		text := step.Text
		parts := []string{text}
		if len(text) > 12 {
			parts = nil
			for i := 0; i < len(text); i += 12 {
				parts = append(parts, text[i:min(i+12, len(text))])
			}
		}
		frames = append(frames, chunk(map[string]any{"role": "assistant", "content": parts[0]}, nil))
		for _, p := range parts[1:] {
			frames = append(frames, chunk(map[string]any{"content": p}, nil))
		}
		frames = append(frames, chunk(map[string]any{}, "stop"))
	}
	write := func(data []byte) {
		_, _ = fmt.Fprintf(w, "%x\r\n", len(data))
		_, _ = w.Write(data)
		_, _ = w.Write([]byte("\r\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	for _, f := range frames {
		data, _ := json.Marshal(f)
		write([]byte("data: " + string(data) + "\n\n"))
	}
	if step.Abort == "before_usage" {
		// 流中断：发完内容就断开，不给 usage 与 [DONE]
		if hij, ok := w.(http.Hijacker); ok {
			conn, _, _ := hij.Hijack()
			_ = conn.Close()
		}
		return
	}
	usage := map[string]any{"prompt_tokens": 100, "completion_tokens": 20, "total_tokens": 120}
	data, _ := json.Marshal(map[string]any{"id": cid, "object": "chat.completion.chunk", "created": now,
		"model": model, "choices": []any{}, "usage": usage})
	write([]byte("data: " + string(data) + "\n\n"))
	write([]byte("data: [DONE]\n\n"))
	_, _ = w.Write([]byte("0\r\n\r\n"))
}

// startScriptedUpstream 在回环地址的空闲端口上起一个进程内的脚本化假上游。
func startScriptedUpstream(t *testing.T, steps map[int]scriptStep) *scriptedUpstream {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("脚本化假上游监听失败：%v", err)
	}
	h := &scriptedHandler{script: steps, hold: map[int]chan struct{}{}}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return &scriptedUpstream{base: "http://" + ln.Addr().String(), h: h}
}

// base 是上游的接入地址（不含 /v1）。
func (u *scriptedUpstream) Base() string { return u.base }

// calls 返回到目前为此收到的推理请求的要点。
func (u *scriptedUpstream) calls() []scriptedRequest {
	u.h.mu.Lock()
	defer u.h.mu.Unlock()
	return append([]scriptedRequest(nil), u.h.calls...)
}

// waitCalls 等到收到第 n 次推理请求，返回当时的请求要点（最多等 timeout）。
func (u *scriptedUpstream) waitCalls(t *testing.T, n int, timeout time.Duration) []scriptedRequest {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		calls := u.calls()
		if len(calls) >= n {
			return calls
		}
		if time.Now().After(deadline) {
			t.Fatalf("等假上游收到第 %d 次请求超时，已有 %d 次：%+v", n, len(calls), calls)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// hold 让第 n 次调用卡住（不回响应），直到 release 放行：用来制造「宿主在等模型」的状态。
func (u *scriptedUpstream) hold(n int) {
	u.h.mu.Lock()
	defer u.h.mu.Unlock()
	if _, ok := u.h.hold[n]; !ok {
		u.h.hold[n] = make(chan struct{})
	}
}

// release 放行被 hold 卡住的第 n 次调用。
func (u *scriptedUpstream) release(n int) {
	u.h.mu.Lock()
	ch := u.h.hold[n]
	delete(u.h.hold, n)
	u.h.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}
