package integration

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"tgw/internal/model"
	"tgw/tools/fakeupstream/fakeupstream"
)

// anthropicGroup 建一个 token group，成员都是 Anthropic 协议的上游；返回 group id 与 Key 明文。
func (e *Env) anthropicGroup(modelName string, fakes ...*Fake) (int64, string) {
	e.t.Helper()
	ms := make([]Member, 0, len(fakes))
	for _, f := range fakes {
		ms = append(ms, Member{Upstream: e.AddUpstream(f.Name, f.URL(), model.ProtocolAnthropic, modelFake), Model: modelFake})
	}
	g := e.AddGroup(modelName, ms...)
	_, key := e.AddKey("key-"+modelName, g)
	return g, key
}

// lf 与 cr 是 SSE 流可能使用的行尾字符。
const (
	lf = string(rune(10))
	cr = string(rune(13))
)

// sseEvent 生成一条 SSE 事件。
func sseEvent(event, data, nl string) string {
	return "event: " + event + nl + "data: " + data + nl + nl
}

// anthropicSSE 生成一段 Anthropic Messages 的流式响应：前奏、心跳、若干文本增量、结束事件。
func anthropicSSE(id, text string, nl string, withStop bool) string {
	s := sseEvent("message_start", `{"type":"message_start","message":{"id":"`+id+`","type":"message","role":"assistant","model":"fake-model","content":[],"stop_reason":null,"usage":{"input_tokens":11,"output_tokens":1}}}`, nl)
	s += sseEvent("ping", `{"type":"ping"}`, nl)
	s += sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`, nl)
	for _, part := range strings.Fields(text) {
		data, _ := json.Marshal(map[string]any{"type": "content_block_delta", "index": 0,
			"delta": map[string]string{"type": "text_delta", "text": part + " "}})
		s += sseEvent("content_block_delta", string(data), nl)
		s += sseEvent("ping", `{"type":"ping"}`, nl)
	}
	s += sseEvent("content_block_stop", `{"type":"content_block_stop","index":0}`, nl)
	s += sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`, nl)
	if withStop {
		s += sseEvent("message_stop", `{"type":"message_stop"}`, nl)
	}
	return s
}

// writeChunked 把一段字节按固定步长分多次写出并逐段刷新，模拟被 TCP 包切碎的流。
func writeChunked(w http.ResponseWriter, s string, step int) {
	f, ok := w.(http.Flusher)
	for i := 0; i < len(s); i += step {
		end := i + step
		if end > len(s) {
			end = len(s)
		}
		io.WriteString(w, s[i:end])
		if ok {
			f.Flush()
		}
	}
}

// eventOrder 报告 body 里各事件类型第一次出现的位置是否按给定顺序递增；行尾可以是 LF 或 CRLF。
func eventOrder(body string, types ...string) bool {
	last := -1
	for _, typ := range types {
		i := strings.Index(body, "event: "+typ+lf)
		if j := strings.Index(body, "event: "+typ+cr); j >= 0 && (i < 0 || j < i) {
			i = j
		}
		if i < 0 || i < last {
			return false
		}
		last = i
	}
	return true
}

// TestUS5Relay 对应 User Story 5 场景 1、2：Claude Code 通过 TGW 调用 Anthropic 协议的上游。
func TestUS5Relay(t *testing.T) {
	e := New(t)
	a := e.FakeUpstream("A", fakeupstream.ProtoAnthropic)
	b := e.FakeUpstream("B", fakeupstream.ProtoAnthropic)
	_, key := e.anthropicGroup("cc", a, b)
	hdr := map[string]string{"anthropic-version": "2023-06-01", "anthropic-beta": "ctx-1,x-2"}

	// 非流式。
	r := e.Messages(key, "cc", false, hdr)
	body := e.wants(r, http.StatusOK, "Anthropic 非流式调用")
	var msg struct {
		Type    string           `json:"type"`
		Role    string           `json:"role"`
		Model   string           `json:"model"`
		Content []map[string]any `json:"content"`
		Usage   map[string]int64 `json:"usage"`
	}
	if err := json.Unmarshal([]byte(body), &msg); err != nil {
		t.Fatalf("响应不是合法 JSON：%v %s", err, body)
	}
	if msg.Type != "message" || msg.Role != "assistant" || len(msg.Content) == 0 || msg.Model != "cc" {
		t.Errorf("响应不符合 Anthropic Messages 格式，或模型名不是 token group 的：%s", body)
	}
	if msg.Usage["input_tokens"] == 0 || msg.Usage["output_tokens"] == 0 {
		t.Errorf("应保留上游返回的用量：%s", body)
	}
	if strings.Contains(body, "fake-model") {
		t.Errorf("响应不应暴露上游的真实模型名：%s", body)
	}

	// 流式：事件序列完整、顺序正确，心跳原样到达，模型名已改写。
	r = e.Messages(key, "cc", true, hdr)
	body = e.wants(r, http.StatusOK, "Anthropic 流式调用")
	if !strings.Contains(r.Header.Get("Content-Type"), "text/event-stream") {
		t.Errorf("Content-Type 不对：%q", r.Header.Get("Content-Type"))
	}
	if !eventOrder(body, "message_start", "content_block_start", "content_block_delta", "content_block_stop", "message_delta", "message_stop") {
		t.Errorf("事件序列应完整且有序：%q", body)
	}
	if !strings.Contains(body, "event: ping") || !strings.Contains(body, `"type":"ping"`) {
		t.Errorf("心跳事件应原样到达调用方：%q", body)
	}
	// 文本被拆成多个增量事件，这里只检查其中两段；选中的上游是随机的，所以不检查上游名。
	if !strings.Contains(body, `"text":"hello"`) || !strings.Contains(body, `"text":" from"`) ||
		strings.Contains(body, `"type":"error"`) || strings.Contains(body, "fake-model") {
		t.Errorf("流式内容不对：%q", body)
	}
	if !strings.HasSuffix(strings.TrimRight(body, "\r\n"), `{"type":"message_stop"}`) {
		t.Errorf("流应以 message_stop 结束：%q", body)
	}
	for i, c := range e.Calls() {
		if c.Outcome != model.OutcomeSuccess || c.Converted || c.Switched || c.InboundProtocol != model.ProtocolAnthropic ||
			c.InputTokens == nil || *c.InputTokens == 0 || c.OutputTokens == nil || *c.OutputTokens == 0 {
			t.Errorf("第 %d 条调用记录不对：%+v", i, c)
		}
	}
	if a.Requests()+b.Requests() != 2 {
		t.Errorf("应向上游发 2 个请求，A=%d B=%d", a.Requests(), b.Requests())
	}
}

// capture 记录自定义上游收到的请求。
type capture struct {
	beta, version, key, auth, query, path, body string
}

// echoUpstream 是一个把收到的请求信息放进响应文本的 Anthropic 协议上游，用来验证透传。
func echoUpstream(status int) (http.HandlerFunc, *capture) {
	c := &capture{}
	return func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		*c = capture{beta: r.Header.Get("anthropic-beta"), version: r.Header.Get("anthropic-version"),
			key: r.Header.Get("x-api-key"), auth: r.Header.Get("Authorization"), query: r.URL.RawQuery,
			path: r.URL.Path, body: string(raw)}
		keyOK := c.key == "sk-echo"
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("request-id", "req_echo")
		w.Header().Set("x-should-retry", "false")
		w.Header().Set("anthropic-ratelimit-requests-remaining", "9")
		w.Header().Set("Set-Cookie", "vendor=1")
		w.Header().Set("Server", "vendor-x")
		w.WriteHeader(status)
		if status != http.StatusOK {
			fmt.Fprintf(w, `{"type":"error","error":{"type":"invalid_request_error","message":"beta=%s version=%s"}}`, c.beta, c.version)
			return
		}
		fmt.Fprintf(w, `{"id":"msg_echo","type":"message","role":"assistant","model":"fake-model","content":[{"type":"text","text":"keyok=%v auth=%q query=%s path=%s has_max_tokens=%v"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":4}}`,
			keyOK, c.auth, c.query, c.path, strings.Contains(c.body, "max_tokens"))
	}, c
}

// TestUS5Passthrough 对应场景 3、4 与 contracts/gateway-api.md 第 5 节：请求头、查询串、错误体与响应头的透传。
func TestUS5Passthrough(t *testing.T) {
	e := New(t)
	handler, got := echoUpstream(http.StatusOK)
	x := e.Custom("echo", handler)
	_, key := e.anthropicGroup("echo", x)
	hdr := map[string]string{"anthropic-version": "2023-06-01", "anthropic-beta": "ctx-1,x-2", "x-stainless-lang": "js"}

	r := e.Messages(key, "echo", false, hdr)
	body := e.wants(r, http.StatusOK, "透传请求头")
	if !strings.Contains(body, "keyok=true") || !strings.Contains(body, `auth=""`) {
		t.Errorf("应换上上游凭据，且不转发调用方的 Authorization：%s body=%s", body, got.body)
	}
	if !strings.Contains(body, "query=beta=true") || !strings.Contains(body, "path=/v1/messages") {
		t.Errorf("查询串应原样透传：%s", body)
	}
	if got.beta != "ctx-1,x-2" || got.version != "2023-06-01" || got.key != "sk-echo" || got.auth != "" {
		t.Errorf("上游收到的请求头不对：%+v", got)
	}
	// 请求体里除模型名外的字段原样转发。
	if !strings.Contains(got.body, `"max_tokens":32`) || !strings.Contains(got.body, `"stream":false`) ||
		!strings.Contains(got.body, `"model":"fake-model"`) || strings.Contains(got.body, `"model":"echo"`) {
		t.Errorf("发往上游的请求体不对：%s", got.body)
	}
	// 响应头：重试与限流相关的头透传，可能带出上游信息的头不透传。
	h := r.Header
	if h.Get("request-id") != "req_echo" || h.Get("x-should-retry") != "false" ||
		h.Get("anthropic-ratelimit-requests-remaining") != "9" {
		t.Errorf("重试与限流相关的响应头应透传：%v", h)
	}
	if h.Get("Set-Cookie") != "" || h.Get("Server") != "" {
		t.Errorf("不应透传可能带出上游信息的响应头：%v", h)
	}

	// 上游因调用方请求返回 400：错误类型与文案原样到达（Claude Code 靠匹配文案做能力降级）。
	handler400, _ := echoUpstream(http.StatusBadRequest)
	y := e.Custom("echo400", handler400)
	yid := e.AddUpstream("echo400", y.URL(), model.ProtocolAnthropic, modelFake)
	gy := e.AddGroup("echo400", Member{Upstream: yid, Model: modelFake})
	_, ykey := e.AddKey("ykey", gy)
	r = e.Messages(ykey, "echo400", false, hdr)
	body = e.wants(r, http.StatusBadRequest, "上游的 400 原样返回")
	if !strings.Contains(body, `"type":"invalid_request_error"`) || !strings.Contains(body, "beta=ctx-1,x-2 version=2023-06-01") {
		t.Errorf("400 的错误体应原样返回：%s", body)
	}
	if h.Get("x-should-retry") != "false" && r.Header.Get("x-should-retry") != "false" {
		t.Errorf("x-should-retry 应透传：%v", r.Header)
	}
	if rt := e.Runtime(yid); rt.ConsecutiveFailures != 0 || rt.AutoState != model.AutoServing {
		t.Errorf("调用方请求错误不应让上游下架：%+v", rt)
	}
}

// TestUS5StreamBoundaries 对应「流式透传的边界」：分帧稳健性、补齐结束事件、输出前的错误事件仍可切换。
func TestUS5StreamBoundaries(t *testing.T) {
	e := New(t)
	const text = "hello from chunked"
	// 用 CRLF、7 字节一段的方式写出整段流，中间夹着心跳。
	chunked := e.Custom("chunked", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		writeChunked(w, anthropicSSE("msg_c", text, "\r\n", true), 7)
	})
	// 流在 message_delta 之后干净地结束，没有 message_stop。
	noStop := e.Custom("nostop", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		writeChunked(w, anthropicSSE("msg_n", text, "\n", false), 1000)
	})
	// 返回 200 之后、任何内容之前就是错误事件。
	inband := e.Custom("inband", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, sseEvent("error", `{"type":"error","error":{"type":"api_error","message":"upstream exploded"}}`, "\n"))
	})
	b := e.FakeUpstream("B", fakeupstream.ProtoAnthropic)
	ids := []int64{}
	for _, f := range []*Fake{chunked, noStop, inband, b} {
		ids = append(ids, e.AddUpstream(f.Name, f.URL(), model.ProtocolAnthropic, modelFake))
	}
	g := e.AddGroup("s", Member{Upstream: ids[0], Model: modelFake}, Member{Upstream: ids[1], Model: modelFake},
		Member{Upstream: ids[2], Model: modelFake}, Member{Upstream: ids[3], Model: modelFake})
	_, key := e.AddKey("k", g)
	hdr := map[string]string{"anthropic-version": "2023-06-01"}

	// 选路是随机的：反复调用，直到这三种上游各自被选中过一次，再分别断言。
	var seenChunked, seenNoStop, seenInband bool
	for i := 0; i < 80 && !(seenChunked && seenNoStop && seenInband); i++ {
		r := e.Messages(key, "s", true, hdr)
		body := e.wants(r, http.StatusOK, "流式调用")
		call := e.lastDetail()
		switch call.Attempts[0].UpstreamID {
		case ids[0]: // 用 CRLF、7 字节一段写出的流
			seenChunked = true
			if !eventOrder(body, "message_start", "content_block_start", "content_block_delta", "content_block_stop", "message_delta", "message_stop") ||
				!strings.Contains(body, `"text":"hello "`) || !strings.Contains(body, `"text":"chunked "`) ||
				!strings.Contains(body, "event: ping") || strings.Contains(body, `"type":"error"`) {
				t.Errorf("被切碎的 CRLF 流应被正确分帧并完整转发：%q", body)
			}
			if call.Switched {
				t.Errorf("正常的流不应发生切换：%+v", call.Attempts)
			}
		case ids[1]: // 流在 message_delta 之后结束，没有 message_stop
			seenNoStop = true
			if !strings.HasSuffix(strings.TrimRight(body, "\r\n"), `{"type":"message_stop"}`) || strings.Contains(body, `"type":"error"`) {
				t.Errorf("缺少 message_stop 的流应由网关补齐结束事件：%q", body)
			}
		case ids[2]: // 200 之后、内容之前就是错误事件
			seenInband = true
			// 后续成员是随机选的（可能是任何一个正常的上游），只要求流完整且不含那个错误。
			if !call.Switched || !eventOrder(body, "message_start", "content_block_delta", "message_stop") ||
				strings.Contains(body, "upstream exploded") || strings.Contains(body, `"type":"error"`) {
				t.Errorf("输出之前的错误事件应切换到其他成员，调用方不应看到它：%+v %q", call.Attempts, body)
			}
		}
	}
	if !seenChunked || !seenNoStop || !seenInband {
		t.Fatalf("三种上游应各自被选中过一次：%v %v %v", seenChunked, seenNoStop, seenInband)
	}
}
