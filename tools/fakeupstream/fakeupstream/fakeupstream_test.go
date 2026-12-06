package fakeupstream

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// bothProtos 让同一组用例分别在两种协议上跑。
var bothProtos = []struct {
	proto Proto
	path  string
}{
	{ProtoOpenAI, "/v1/chat/completions"},
	{ProtoAnthropic, "/v1/messages"},
}

// newTestServer 在进程内起一个假上游；name 用 "A"，响应文本因此是 "hello from A"。
func newTestServer(t *testing.T, proto Proto) (*Upstream, *httptest.Server) {
	t.Helper()
	u, err := New(Options{Name: "A", Proto: proto})
	if err != nil {
		t.Fatalf("New(%s) 返回错误：%v", proto, err)
	}
	srv := httptest.NewServer(u)
	t.Cleanup(srv.Close)
	return u, srv
}

// setControl 经 HTTP 设置模式，返回假上游回传的完整状态。
func setControl(t *testing.T, baseURL string, ctl Control) Control {
	t.Helper()
	got, err := PostControl(context.Background(), baseURL, ctl)
	if err != nil {
		t.Fatalf("PostControl(%+v) 返回错误：%v", ctl, err)
	}
	return got
}

// getStats 经 HTTP 读取计数。
func getStats(t *testing.T, baseURL string) Stats {
	t.Helper()
	got, err := GetStats(context.Background(), baseURL)
	if err != nil {
		t.Fatalf("GetStats 返回错误：%v", err)
	}
	return got
}

// postRaw 发出推理请求并读完响应体。连接被中途断开时读响应体会出错，
// 所以把读错误原样返回，由调用方决定是否算失败。
func postRaw(t *testing.T, baseURL, path, body string) (*http.Response, []byte, error) {
	t.Helper()
	resp, err := http.Post(baseURL+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s 发送失败：%v", path, err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	// 连接被中途断开时 ReadAll 仍会返回断开前读到的数据，同时带上读错误。
	raw, readErr := io.ReadAll(resp.Body)
	return resp, raw, readErr
}

// post 发出推理请求并要求响应完整可读。
func post(t *testing.T, baseURL, path, body string) (*http.Response, string) {
	t.Helper()
	resp, raw, err := postRaw(t, baseURL, path, body)
	if err != nil {
		t.Fatalf("POST %s 读取响应失败：%v", path, err)
	}
	return resp, string(raw)
}

func decodeJSON(t *testing.T, raw string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(raw), v); err != nil {
		t.Fatalf("响应体不是合法 JSON：%v\n%s", err, raw)
	}
}

// sseEvent 是 SSE 流里的一个事件：event 行（OpenAI 没有）加 data 行。
type sseEvent struct {
	event string
	data  string
}

// parseSSE 把 SSE 响应体拆成事件列表，保持顺序。
func parseSSE(t *testing.T, body string) []sseEvent {
	t.Helper()
	var events []sseEvent
	var cur sseEvent
	have := false
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		switch {
		case line == "":
			if have {
				events = append(events, cur)
				cur, have = sseEvent{}, false
			}
		case strings.HasPrefix(line, "event:"):
			// 按 SSE 规范去掉冒号后的一个空格。
			cur.event = strings.TrimPrefix(strings.TrimPrefix(line, "event:"), " ")
			have = true
		case strings.HasPrefix(line, "data:"):
			cur.data = strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " ")
			have = true
		default:
			t.Fatalf("SSE 里出现无法识别的行 %q", line)
		}
	}
	if have {
		events = append(events, cur)
	}
	return events
}

// contentFrames 统计流里的内容数据段数量并拼出内容文本。
func contentFrames(t *testing.T, proto Proto, events []sseEvent) (int, string) {
	t.Helper()
	n := 0
	var text strings.Builder
	for _, e := range events {
		switch proto {
		case ProtoOpenAI:
			var c openaiChunk
			if strings.HasPrefix(e.data, "{") {
				decodeJSON(t, e.data, &c)
			}
			for _, ch := range c.Choices {
				if ch.Delta != nil && ch.Delta.Content != "" {
					n++
					text.WriteString(ch.Delta.Content)
				}
			}
		case ProtoAnthropic:
			if e.event != "content_block_delta" {
				continue
			}
			var ev anthropicEvent
			decodeJSON(t, e.data, &ev)
			raw, err := json.Marshal(ev.Delta)
			if err != nil {
				t.Fatalf("序列化 delta 失败：%v", err)
			}
			var d anthropicTextDelta
			decodeJSON(t, string(raw), &d)
			if d.Type != "text_delta" {
				t.Errorf("content_block_delta 的类型是 %q，期望 text_delta", d.Type)
			}
			n++
			text.WriteString(d.Text)
		}
	}
	return n, text.String()
}

func TestNewRejectsUnknownProto(t *testing.T) {
	if _, err := New(Options{Proto: "grpc"}); err == nil {
		t.Fatal("Proto 为未知值时 New 应返回错误")
	}
	u, err := New(Options{})
	if err != nil {
		t.Fatalf("New(Options{}) 返回错误：%v", err)
	}
	if u.Proto() != ProtoOpenAI || u.Name() != "fake" {
		t.Errorf("默认值：proto=%q name=%q，期望 openai / fake", u.Proto(), u.Name())
	}
	if u.Control() != (Control{Mode: ModeOK}) {
		t.Errorf("初始模式是 %+v，期望 ok", u.Control())
	}
}

func TestSetControlRejectsInvalid(t *testing.T) {
	u, _ := newTestServer(t, ProtoOpenAI)
	for _, ctl := range []Control{
		{},
		{Mode: "nope"},
		{Mode: ModeSlow, DelayMs: -1},
		{Mode: ModeRateLimit, RetryAfter: -1},
		{Mode: ModeQuotaExhausted, ResetIn: -1},
	} {
		if err := u.SetControl(ctl); err == nil {
			t.Errorf("SetControl(%+v) 应返回错误", ctl)
		}
	}
	if u.Control() != (Control{Mode: ModeOK}) {
		t.Errorf("被拒绝的设置不应改变状态，现在是 %+v", u.Control())
	}
}

func TestControlEndpointValidation(t *testing.T) {
	u, srv := newTestServer(t, ProtoOpenAI)
	before := u.Control()

	for _, body := range []string{
		`{"mode":"nope"}`,
		`{}`,
		``,
		`not json`,
		`{"mode":"slow","delayMs":-1}`,
		`{"mode":"ok","retryAfter":-5}`,
		`{"mode":"quota_exhausted","resetIn":-1}`,
	} {
		resp, err := http.Post(srv.URL+controlPath, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("POST /__control 发送失败：%v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("请求体 %q 返回 %d，期望 400", body, resp.StatusCode)
		}
	}
	if got := u.Control(); got != before {
		t.Errorf("被拒绝的请求改变了状态：%+v", got)
	}

	resp, err := http.Get(srv.URL + controlPath)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET /__control 返回 %d，期望 405", resp.StatusCode)
	}
	if allow := resp.Header.Get("Allow"); allow != "POST" {
		t.Errorf("Allow 头是 %q，期望 POST", allow)
	}
}

func TestControlEndpointReturnsFullState(t *testing.T) {
	_, srv := newTestServer(t, ProtoOpenAI)
	resp, raw := post(t, srv.URL, controlPath, `{"mode":"slow","delayMs":1500}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("返回 %d，期望 200", resp.StatusCode)
	}

	// 完整状态：四个字段都要出现，包括取值为 0 的。
	var fields map[string]any
	decodeJSON(t, raw, &fields)
	for _, k := range []string{"mode", "delayMs", "retryAfter", "resetIn"} {
		if _, ok := fields[k]; !ok {
			t.Errorf("响应里缺少字段 %q：%s", k, raw)
		}
	}
	want := Control{Mode: ModeSlow, DelayMs: 1500}
	var got Control
	decodeJSON(t, raw, &got)
	if got != want {
		t.Errorf("返回的状态是 %+v，期望 %+v", got, want)
	}

	// 再次 POST 只带 mode：整体替换，delayMs 回到 0。
	if got := setControl(t, srv.URL, Control{Mode: ModeOK}); got != (Control{Mode: ModeOK}) {
		t.Errorf("整体替换后状态是 %+v，期望只有 mode=ok", got)
	}
}

func TestStats(t *testing.T) {
	u, srv := newTestServer(t, ProtoOpenAI)
	if got := getStats(t, srv.URL); got != (Stats{}) {
		t.Fatalf("初始计数是 %+v，期望全 0", got)
	}

	// 控制端点：两次成功、一次被拒绝，都计入 controlRequests。
	setControl(t, srv.URL, Control{Mode: ModeOK})
	resp, _ := http.Post(srv.URL+controlPath, "application/json", strings.NewReader(`{"mode":"nope"}`))
	resp.Body.Close()
	setControl(t, srv.URL, Control{Mode: ModeStatus500})

	// 推理端点：两次 200、一次 500，都计入 requests；404 与 405 不计。
	for i := 0; i < 2; i++ {
		post(t, srv.URL, "/v1/chat/completions", `{"model":"m"}`)
	}
	post(t, srv.URL, "/v1/chat/completions", `{"model":"m"}`)
	resp, _ = http.Get(srv.URL + "/v1/nothing")
	resp.Body.Close()
	resp, _ = http.Get(srv.URL + "/v1/chat/completions")
	resp.Body.Close()

	want := Stats{Requests: 3, ControlRequests: 3}
	if got := getStats(t, srv.URL); got != want {
		t.Errorf("GetStats 返回 %+v，期望 %+v", got, want)
	}
	// 读 /__stats 本身不改变计数。
	if got := u.Stats(); got != want {
		t.Errorf("Stats() 返回 %+v，期望 %+v", got, want)
	}
}

func TestRoutingByProto(t *testing.T) {
	t.Run("openai", func(t *testing.T) {
		_, srv := newTestServer(t, ProtoOpenAI)
		resp, _ := post(t, srv.URL, "/v1/messages", `{"model":"m"}`)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("openai 假上游对 /v1/messages 返回 %d，期望 404", resp.StatusCode)
		}
		resp, _ = post(t, srv.URL, "/v1/chat/completions", `{"model":"m"}`)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("POST /v1/chat/completions 返回 %d，期望 200", resp.StatusCode)
		}
		if got := getStats(t, srv.URL); got.Requests != 1 {
			t.Errorf("404 的请求也被计入 requests：%+v", got)
		}
		resp2, _ := http.Get(srv.URL + "/v1/chat/completions")
		resp2.Body.Close()
		if resp2.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("GET /v1/chat/completions 返回 %d，期望 405", resp2.StatusCode)
		}
	})
	t.Run("anthropic", func(t *testing.T) {
		_, srv := newTestServer(t, ProtoAnthropic)
		resp, _ := post(t, srv.URL, "/v1/chat/completions", `{"model":"m"}`)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("anthropic 假上游对 /v1/chat/completions 返回 %d，期望 404", resp.StatusCode)
		}
		resp, _ = post(t, srv.URL, "/v1/messages", `{"model":"m"}`)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("POST /v1/messages 返回 %d，期望 200", resp.StatusCode)
		}
	})
}

func TestTolerantRequestBody(t *testing.T) {
	for _, tc := range bothProtos {
		t.Run(string(tc.proto), func(t *testing.T) {
			_, srv := newTestServer(t, tc.proto)
			for _, body := range []string{``, `this is not json`, `null`, `[1,2]`} {
				resp, raw := post(t, srv.URL, tc.path, body)
				if resp.StatusCode != http.StatusOK {
					t.Errorf("请求体 %q 返回 %d，期望 200：%s", body, resp.StatusCode, raw)
				}
				if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
					t.Errorf("请求体 %q 的 Content-Type 是 %q，期望按非流式返回 JSON", body, ct)
				}
				if !strings.Contains(raw, "hello from A") {
					t.Errorf("请求体 %q 的响应里没有上游名：%s", body, raw)
				}
			}
		})
	}
}

func TestStartAndClose(t *testing.T) {
	u, err := New(Options{Name: "S", Proto: ProtoAnthropic})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = u.Close() })

	if err := u.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("Start 返回错误：%v", err)
	}
	baseURL := "http://" + u.Addr().String()

	setControl(t, baseURL, Control{Mode: ModeAuth401})
	resp, _ := post(t, baseURL, "/v1/messages", `{"model":"m"}`)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("返回 %d，期望 401", resp.StatusCode)
	}
	if got := getStats(t, baseURL); got.Requests != 1 {
		t.Errorf("计数是 %+v，期望 requests=1", got)
	}

	if err := u.Close(); err != nil {
		t.Fatalf("Close 返回错误：%v", err)
	}
	if _, err := http.Get(baseURL + statsPath); err == nil {
		t.Error("Close 之后仍然能连上")
	}

	// 再起一次：端口被占用时 ListenAndServe 返回错误而不是 ErrServerClosed。
	u2, _ := New(Options{Proto: ProtoOpenAI})
	t.Cleanup(func() { _ = u2.Close() })
	if err := u2.Start("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	u3, _ := New(Options{Proto: ProtoOpenAI})
	err = u3.ListenAndServe(u2.Addr().String())
	if err == nil || errors.Is(err, http.ErrServerClosed) {
		t.Errorf("端口被占用时 ListenAndServe 返回 %v，期望监听错误", err)
	}
}

func TestServeReturnsErrServerClosedOnClose(t *testing.T) {
	u, _ := New(Options{Proto: ProtoOpenAI})
	t.Cleanup(func() { _ = u.Close() })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- u.Serve(ln) }()
	baseURL := "http://" + ln.Addr().String()
	waitReachable(t, baseURL)

	resp, _ := post(t, baseURL, "/v1/chat/completions", `{"model":"m"}`)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("返回 %d，期望 200", resp.StatusCode)
	}
	if got := u.Addr().String(); got != ln.Addr().String() {
		t.Errorf("Addr() 是 %q，期望 %q", got, ln.Addr().String())
	}

	_ = u.Close()
	select {
	case err := <-served:
		if !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("Close 后 Serve 返回 %v，期望 http.ErrServerClosed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close 后 Serve 没有返回")
	}
}

// waitReachable 轮询到 /__stats 可访问为止。
func waitReachable(t *testing.T, baseURL string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(baseURL + statsPath)
		if err == nil {
			resp.Body.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("5 秒内 %s 没有可访问", baseURL)
}
