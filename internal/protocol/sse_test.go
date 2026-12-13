package protocol

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/internal/signals"
)

// feed 把输入按 step 指定的步长切片后送入解析器。
func feed(in string, step int) []Event {
	p := &Parser{}
	var out []Event
	b := []byte(in)
	for i := 0; i < len(b); i += step {
		end := i + step
		if end > len(b) {
			end = len(b)
		}
		out = append(out, p.Push(b[i:end])...)
	}
	return append(out, p.Flush()...)
}

func TestSSESplitAtEveryByte(t *testing.T) {
	in := "event: message_start\ndata: {\"a\":1}\n\n" +
		"event: ping\r\ndata: {\"b\":2}\r\n\r\n" +
		": comment\n\n" +
		"data: line1\ndata: line2\n\n" +
		"data: last-without-blank"
	full := feed(in, len(in))
	for step := 1; step <= 12; step++ {
		got := feed(in, step)
		if len(got) != 4 || len(full) != 4 {
			t.Fatalf("step=%d：事件数不对 got=%d full=%d", step, len(got), len(full))
		}
		for i := range got {
			if got[i].Type != full[i].Type || !bytes.Equal(got[i].Data, full[i].Data) || !bytes.Equal(got[i].Raw, full[i].Raw) {
				t.Fatalf("step=%d 第 %d 条事件不一致：\n got=%q %q\nfull=%q %q", step, i, got[i].Type, got[i].Data, full[i].Type, full[i].Data)
			}
		}
	}
	want := []Event{
		{Type: "message_start", Data: []byte(`{"a":1}`)},
		{Type: "ping", Data: []byte(`{"b":2}`)},
		{Type: "", Data: []byte("line1\nline2")},
		{Type: "", Data: []byte("last-without-blank")},
	}
	for i, w := range want {
		if full[i].Type != w.Type || !bytes.Equal(full[i].Data, w.Data) {
			t.Errorf("第 %d 条事件解析不对：type=%q data=%q", i, full[i].Type, full[i].Data)
		}
	}
	if string(full[1].Raw) != "event: ping\r\ndata: {\"b\":2}\r\n\r\n" {
		t.Errorf("原始字节应原样保留：%q", full[1].Raw)
	}
}

func TestSSENoEventsWithoutData(t *testing.T) {
	// 只有注释或只有空行时不产生事件。
	if got := feed(": keep-alive\n\n\n", 1); len(got) != 0 {
		t.Errorf("不应产生事件：%+v", got)
	}
	p := &Parser{}
	if got := p.Push([]byte("event: ping\r")); got != nil {
		t.Errorf("行尾的 CR 还不能确定是否 CR LF，不应产出事件：%+v", got)
	}
	if got := p.Flush(); len(got) != 0 {
		t.Errorf("没有 data 行时 Flush 不应产出事件：%+v", got)
	}
}

func TestAPIErrorFormats(t *testing.T) {
	reset := time.Date(2026, 12, 5, 4, 0, 0, 0, time.UTC).UnixMilli()
	now := reset - 30_000
	cases := []struct {
		name   string
		err    *APIError
		status int
		oai    string
		claude string
	}{
		{"Key 无效", ErrInvalidKey(), 401, "invalid_api_key", "authentication_error"},
		{"无权访问模型", ErrModelNotAllowed("g"), 403, "model_not_allowed", "permission_error"},
		{"模型不存在", ErrModelNotFound("g"), 404, "model_not_found", "not_found_error"},
		{"请求无法处理", ErrBadRequest("缺少 model"), 400, "invalid_request", "invalid_request_error"},
		{"阈值", ErrThreshold("每天 100 次", &reset), 429, "threshold_exceeded", "rate_limit_error"},
		{"无可用上游", ErrNoUpstream(&reset), 503, "no_upstream_available", "overloaded_error"},
		{"上游失败", ErrUpstreamFailed(), 502, "upstream_failed", "api_error"},
	}
	for _, c := range cases {
		// OpenAI
		rec := httptest.NewRecorder()
		WriteError(rec, model.ProtocolOpenAI, c.err, "req1", now)
		if rec.Code != c.status || !strings.Contains(rec.Body.String(), `"code":"`+c.oai+`"`) ||
			!strings.Contains(rec.Body.String(), `"message"`) || rec.Header().Get("X-TGW-Request-Id") != "req1" {
			t.Errorf("%s OpenAI：status=%d body=%s", c.name, rec.Code, rec.Body.String())
		}
		// Anthropic
		rec = httptest.NewRecorder()
		WriteError(rec, model.ProtocolAnthropic, c.err, "req1", now)
		if rec.Code != c.status || !strings.Contains(rec.Body.String(), `"type":"`+c.claude+`"`) ||
			!strings.Contains(rec.Body.String(), `"request_id":"req1"`) {
			t.Errorf("%s Anthropic：status=%d body=%s", c.name, rec.Code, rec.Body.String())
		}
		// Responses（T169，contracts/gateway-responses.md 4.1）：形状与 OpenAI 方向相同——type、code、message、param 四个键，没有 request_id
		rec = httptest.NewRecorder()
		WriteError(rec, model.ProtocolResponses, c.err, "req1", now)
		body := rec.Body.String()
		var env struct {
			Error map[string]json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal([]byte(body), &env); err != nil || len(env.Error) != 4 {
			t.Errorf("%s Responses：响应体应是只含 error 且 error 恰好四个键的对象：%s（%v）", c.name, body, err)
		}
		if rec.Code != c.status || !strings.Contains(body, `"code":"`+c.oai+`"`) ||
			!strings.Contains(body, `"message":`) || !strings.Contains(body, `"param":null`) ||
			strings.Contains(body, "request_id") || rec.Header().Get("X-TGW-Request-Id") != "req1" {
			t.Errorf("%s Responses：status=%d body=%s", c.name, rec.Code, body)
		}
		// 可重试提示与不可重试提示
		h := rec.Header()
		switch c.status {
		case 429, 503:
			if h.Get("Retry-After") != "30" || h.Get("X-TGW-Reset-At") != time.UnixMilli(reset).UTC().Format(time.RFC3339) ||
				h.Get("X-TGW-Reason") == "" || h.Get("x-should-retry") != "" {
				t.Errorf("%s：可重试提示的头不对：%v", c.name, h)
			}
		case 401, 403, 404, 400:
			if h.Get("x-should-retry") != "false" || h.Get("Retry-After") != "" {
				t.Errorf("%s：不可重试提示的头不对：%v", c.name, h)
			}
		}
	}
	if e := ErrNoUpstream(nil); strings.Contains(e.Message, "将于") {
		t.Errorf("没有恢复时刻时不应写时间：%q", e.Message)
	}
	if e := ErrThreshold("t", &reset); !strings.Contains(e.Message, "阈值「t」已达到上限") {
		t.Errorf("阈值拒绝的说明应写明是哪条阈值：%q", e.Message)
	}
}

func TestStreamError(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteStreamError(rec, model.ProtocolAnthropic, "上游中断")
	if got := rec.Body.String(); !strings.HasPrefix(got, "event: error\n") || !strings.Contains(got, `"api_error"`) {
		t.Errorf("Anthropic 流内错误格式不对：%q", got)
	}
	rec = httptest.NewRecorder()
	WriteStreamError(rec, model.ProtocolOpenAI, "上游中断")
	got := rec.Body.String()
	if !strings.HasPrefix(got, "data: {") || !strings.Contains(got, `"upstream_disconnected"`) || strings.Contains(got, "[DONE]") {
		t.Errorf("OpenAI 流内错误格式不对，且不能发 [DONE]：%q", got)
	}
	// Responses（T169，contracts/gateway-responses.md 4.3）：一帧 event: error，type 是 error，不带 response.completed
	rec = httptest.NewRecorder()
	WriteStreamError(rec, model.ProtocolResponses, "上游中断")
	got = rec.Body.String()
	if !strings.HasPrefix(got, "event: error\ndata: {") || !strings.Contains(got, `"type":"error"`) ||
		!strings.Contains(got, `"code":"server_error"`) || !strings.Contains(got, "上游中断") ||
		!strings.Contains(got, `"param":null`) || strings.Contains(got, "response.completed") ||
		!strings.HasSuffix(got, "\n\n") {
		t.Errorf("Responses 流内错误格式不对：%q", got)
	}
}

// TestProtocolValidity（T169）：responses 只能作入站协议；Valid 的语义是「可作上游协议」。
func TestProtocolValidity(t *testing.T) {
	for _, p := range []model.Protocol{model.ProtocolOpenAI, model.ProtocolAnthropic} {
		if !p.Valid() || !p.InboundValid() {
			t.Errorf("%q 应当既能作上游协议也能作入站协议", p)
		}
	}
	if model.ProtocolResponses.Valid() {
		t.Errorf("responses 不能作上游协议：网关没有这种协议的上游")
	}
	if !model.ProtocolResponses.InboundValid() {
		t.Errorf("responses 是受支持的入站协议")
	}
	for _, p := range []model.Protocol{"", "gemini", "Responses"} {
		if p.Valid() || p.InboundValid() {
			t.Errorf("%q 不应是受支持的协议", p)
		}
	}
}

func TestWatchAnthropicStream(t *testing.T) {
	w := NewWatch(model.ProtocolAnthropic, false)
	ok, _, _ := w.Observe(Event{Type: "ping", Data: []byte(`{"type":"ping"}`)})
	ok2, drop, errRes := w.Observe(Event{Type: "message_start", Data: []byte(`{"type":"message_start","message":{"usage":{"input_tokens":5,"cache_creation_input_tokens":3,"cache_read_input_tokens":7}}}`)})
	if ok != EventOther || ok2 != EventOther || drop || errRes != nil {
		t.Fatalf("前奏事件不应算内容：%v %v %v %v", ok, ok2, drop, errRes)
	}
	if w.Usage.Input == nil || *w.Usage.Input != 15 {
		t.Errorf("输入用量应包含缓存部分：%+v", w.Usage)
	}
	c, _, _ := w.Observe(Event{Type: "content_block_delta", Data: []byte(`{"type":"content_block_delta","delta":{"text":"Hi"}}`)})
	if c != EventContent {
		t.Errorf("内容增量应算内容事件：%v", c)
	}
	w.Observe(Event{Type: "message_delta", Data: []byte(`{"type":"message_delta","usage":{"output_tokens":2}}`)})
	if w.Usage.Output == nil || *w.Usage.Output != 2 || !w.SawFinish {
		t.Errorf("输出用量不对：%+v", w.Usage)
	}
	w.Observe(Event{Type: "message_stop", Data: []byte(`{"type":"message_stop"}`)})
	if !w.SawDone {
		t.Error("应识别 message_stop")
	}
	_, _, errRes = w.Observe(Event{Type: "error", Data: []byte(`{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`)})
	if errRes == nil || errRes.Kind != signals.KindRateLimited {
		t.Errorf("流内错误事件应被识别为瞬时限流：%+v", errRes)
	}
}

// TestWatchAnthropicInputTokensInDelta 覆盖一种真实的上游行为（2026-12-13 在内网上游 glm-5.4 上实测）：
// message_start 里 input_tokens 是占位的 0，真实的输入用量到 message_delta 才给出。
// 观察器必须取到它，否则调用记录里 Anthropic 协议的输入用量恒为 0（规格 FR-011、FR-052）。
func TestWatchAnthropicInputTokensInDelta(t *testing.T) {
	w := NewWatch(model.ProtocolAnthropic, false)
	w.Observe(Event{Type: "message_start", Data: []byte(`{"type":"message_start","message":{"usage":{"input_tokens":0,"output_tokens":0}}}`)})
	w.Observe(Event{Type: "content_block_delta", Data: []byte(`{"type":"content_block_delta","delta":{"text":"Hi"}}`)})
	w.Observe(Event{Type: "message_delta", Data: []byte(`{"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"input_tokens":17,"output_tokens":64,"cache_read_input_tokens":0}}`)})
	if w.Usage.Input == nil || *w.Usage.Input != 17 {
		t.Errorf("message_delta 里给出的输入用量应被取到：in=%v out=%v", deref(w.Usage.Input), deref(w.Usage.Output))
	}
	if w.Usage.Output == nil || *w.Usage.Output != 64 {
		t.Errorf("输出用量应为 64：%+v", w.Usage)
	}
	if !w.SawFinish {
		t.Error("message_delta 是结束标志")
	}
}

// TestWatchAnthropicInputTokensPreferAccurate：message_start 已给出准确的输入用量时，
// message_delta 里的值不应把它改小（取两者中更完整的那个）；message_delta 带缓存读取时也应计入。
func TestWatchAnthropicInputTokensPreferAccurate(t *testing.T) {
	w := NewWatch(model.ProtocolAnthropic, false)
	w.Observe(Event{Type: "message_start", Data: []byte(`{"type":"message_start","message":{"usage":{"input_tokens":120,"cache_creation_input_tokens":3,"cache_read_input_tokens":7,"output_tokens":1}}}`)})
	if *w.Usage.Input != 130 {
		t.Fatalf("message_start 的输入用量应含缓存部分：in=%v", deref(w.Usage.Input))
	}
	// 有的上游在 message_delta 里只回显 output，不带回 input（或带回 0）——不能把已取到的 130 覆盖掉。
	w.Observe(Event{Type: "message_delta", Data: []byte(`{"type":"message_delta","usage":{"output_tokens":9}}`)})
	if *w.Usage.Input != 130 || *w.Usage.Output != 9 {
		t.Errorf("message_delta 不带回 input 时应保留 message_start 的值：in=%v out=%v", deref(w.Usage.Input), deref(w.Usage.Output))
	}
	// message_delta 带回更大的 input（含缓存读取）时取更大的。
	w2 := NewWatch(model.ProtocolAnthropic, false)
	w2.Observe(Event{Type: "message_start", Data: []byte(`{"type":"message_start","message":{"usage":{"input_tokens":100,"output_tokens":1}}}`)})
	w2.Observe(Event{Type: "message_delta", Data: []byte(`{"type":"message_delta","usage":{"input_tokens":100,"cache_read_input_tokens":40,"output_tokens":9}}`)})
	if *w2.Usage.Input != 140 {
		t.Errorf("message_delta 带缓存读取时应计入：in=%v", deref(w2.Usage.Input))
	}
}

func deref(p *int64) int64 {
	if p == nil {
		return -1
	}
	return *p
}

func TestWatchOpenAIStream(t *testing.T) {
	// 注入了 include_usage：只含用量的数据段要去掉。
	w := NewWatch(model.ProtocolOpenAI, true)
	c, _, _ := w.Observe(Event{Data: []byte(`{"choices":[{"delta":{"role":"assistant"}}]}`)})
	if c != EventContent {
		t.Errorf("带 choices 的数据段应算内容事件：%v", c)
	}
	c, drop, _ := w.Observe(Event{Data: []byte(`{"choices":[],"usage":{"prompt_tokens":9,"completion_tokens":4}}`)})
	if !drop || c != EventOther || w.Usage.Input == nil || *w.Usage.Input != 9 || *w.Usage.Output != 4 {
		t.Errorf("注入时只含用量的数据段应被去掉并记录用量：drop=%v usage=%+v", drop, w.Usage)
	}
	w.Observe(Event{Data: []byte(`[DONE]`)})
	if !w.SawDone {
		t.Error("应识别 [DONE]")
	}
	// 没有注入时，调用方自己要求的用量数据段必须保留。
	w = NewWatch(model.ProtocolOpenAI, false)
	if _, drop, _ := w.Observe(Event{Data: []byte(`{"choices":[],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)}); drop {
		t.Error("调用方要求的用量数据段不应被去掉")
	}
	// 流内错误。
	_, _, errRes := w.Observe(Event{Data: []byte(`{"error":{"message":"quota","type":"insufficient_quota","code":"insufficient_quota"}}`)})
	if errRes == nil || errRes.Kind != signals.KindQuotaExhausted {
		t.Errorf("OpenAI 流内错误应被识别：%+v", errRes)
	}
}

// TestWatchOpenAIFinishReason（契约 gateway-responses.md 4.4）：OpenAI 上游的「结束」只认非空的 finish_reason，
// 不认「数据段里有 choices」。带 choices 但 finish_reason 为 null 的数据段是普通的内容增量；把它当结束标志，
// 上游在发出第一段内容后就断开时流会被判成完整的，调用方拿到一个没有结束事件的流、调用记录却是 success。
func TestWatchOpenAIFinishReason(t *testing.T) {
	w := NewWatch(model.ProtocolOpenAI, false)
	c, _, _ := w.Observe(Event{Data: []byte(`{"choices":[{"index":0,"delta":{"content":"Hel"},"finish_reason":null}]}`)})
	if c != EventContent {
		t.Errorf("带内容的数据段应算内容事件：%v", c)
	}
	if w.SawFinish || w.SawDone {
		t.Errorf("finish_reason 为 null 的数据段不是结束标志：SawFinish=%v SawDone=%v", w.SawFinish, w.SawDone)
	}
	w.Observe(Event{Data: []byte(`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)})
	if !w.SawFinish {
		t.Error("非空的 finish_reason 应被识别为结束标志")
	}
	// 有的上游把 finish_reason 字段整个省略，同样不算结束。
	w = NewWatch(model.ProtocolOpenAI, false)
	w.Observe(Event{Data: []byte(`{"choices":[{"index":0,"delta":{"content":"a"}}]}`)})
	if w.SawFinish {
		t.Error("省略 finish_reason 的数据段不是结束标志")
	}
	// finish_reason 是空串时也不算（只有 null 与非空两种合法取值，空串按未结束处理）。
	w = NewWatch(model.ProtocolOpenAI, false)
	w.Observe(Event{Data: []byte(`{"choices":[{"index":0,"delta":{},"finish_reason":""}]}`)})
	if w.SawFinish {
		t.Error("finish_reason 为空串的数据段不是结束标志")
	}
	// 只含用量的数据段没有 choices，不影响。
	w = NewWatch(model.ProtocolOpenAI, true)
	w.Observe(Event{Data: []byte(`{"choices":[],"usage":{"prompt_tokens":9,"completion_tokens":4}}`)})
	if w.SawFinish {
		t.Error("只含用量的数据段不是结束标志")
	}
}

func TestExtractUsageNonStream(t *testing.T) {
	u := ExtractUsage(model.ProtocolOpenAI, []byte(`{"usage":{"prompt_tokens":3,"completion_tokens":4}}`))
	if *u.Input != 3 || *u.Output != 4 {
		t.Errorf("OpenAI 用量不对：%+v", u)
	}
	u = ExtractUsage(model.ProtocolAnthropic, []byte(`{"usage":{"input_tokens":3,"cache_read_input_tokens":2,"output_tokens":4}}`))
	if *u.Input != 5 || *u.Output != 4 {
		t.Errorf("Anthropic 用量不对：%+v", u)
	}
	if u := ExtractUsage(model.ProtocolOpenAI, []byte(`{}`)); u.Input != nil {
		t.Errorf("没有用量时应为空：%+v", u)
	}
}

func TestUpstreamHeaders(t *testing.T) {
	in := http.Header{}
	in.Set("Authorization", "Bearer sk-tgw-caller")
	in.Set("x-api-key", "sk-tgw-caller")
	in.Set("anthropic-version", "2023-06-01")
	in.Set("anthropic-beta", "x-1,ctx-2")
	in.Set("anthropic-ratelimit-unified-overage-status", "allowed")
	in.Set("Cookie", "a=b")
	in.Set("Accept-Encoding", "gzip")
	in.Set("OpenAI-Organization", "org-x")
	out := UpstreamRequestHeaders(in, "upstream-secret", model.ProtocolAnthropic)
	if out.Get("x-api-key") != "upstream-secret" || out.Get("Authorization") != "" || out.Get("Cookie") != "" ||
		out.Get("Accept-Encoding") != "" || out.Get("OpenAI-Organization") != "" {
		t.Errorf("应换上上游凭据且不转发调用方的凭据与主机信息：%v", out)
	}
	if out.Get("anthropic-beta") != "x-1,ctx-2" || out.Get("anthropic-version") != "2023-06-01" {
		t.Errorf("协议特有的请求头应原样转发：%v", out)
	}
	out = UpstreamRequestHeaders(http.Header{}, "k", model.ProtocolOpenAI)
	if out.Get("Authorization") != "Bearer k" || out.Get("x-api-key") != "" || out.Get("Content-Type") != "application/json" {
		t.Errorf("OpenAI 协议应使用 Bearer：%v", out)
	}
	out = UpstreamRequestHeaders(http.Header{}, "k", model.ProtocolAnthropic)
	if out.Get("anthropic-version") == "" {
		t.Error("缺少 anthropic-version 时应补默认值")
	}
}

func TestPassthroughAndExtractKey(t *testing.T) {
	in := http.Header{}
	in.Set("Retry-After", "5")
	in.Set("x-should-retry", "false")
	in.Set("anthropic-ratelimit-unified-representative-claim", "x")
	in.Set("Set-Cookie", "a=b")
	in.Set("Server", "vendor/1.0")
	in.Set("X-Ratelimit-Remaining-Requests", "9")
	out := PassthroughResponseHeaders(in)
	if out.Get("Retry-After") != "5" || out.Get("x-should-retry") != "false" ||
		out.Get("Anthropic-Ratelimit-Unified-Representative-Claim") != "x" || out.Get("X-Ratelimit-Remaining-Requests") != "9" {
		t.Errorf("重试与限流相关的头应透传：%v", out)
	}
	if out.Get("Set-Cookie") != "" || out.Get("Server") != "" {
		t.Errorf("不应透传可能带出上游信息的头：%v", out)
	}
	h := http.Header{}
	h.Set("X-Api-Key", "k1")
	h.Set("Authorization", "Bearer k2")
	if ExtractKey(h) != "k1" {
		t.Error("x-api-key 应优先于 Authorization")
	}
	h.Del("X-Api-Key")
	if ExtractKey(h) != "k2" {
		t.Error("应能从 Bearer 里取 Key")
	}
	h.Set("Authorization", "Basic abc")
	if ExtractKey(h) != "" {
		t.Error("非 Bearer 的 Authorization 不应被当作 Key")
	}
}

func TestModelsEndpoint(t *testing.T) {
	h := http.Header{}
	if ModelsResponseFormat(h) != model.ProtocolOpenAI {
		t.Error("没有 anthropic-version 时应为 OpenAI 格式")
	}
	body := string(EncodeModels(model.ProtocolOpenAI, []string{"a", "b\"x"}))
	if !strings.Contains(body, `"id":"a"`) || !strings.Contains(body, `"owned_by":"tgw"`) || strings.Contains(body, `"b"x"`) {
		t.Errorf("OpenAI 模型列表不对：%s", body)
	}
	h.Set("anthropic-version", "2023-06-01")
	if ModelsResponseFormat(h) != model.ProtocolAnthropic {
		t.Error("带 anthropic-version 时应为 Anthropic 格式")
	}
	if body := string(EncodeModels(model.ProtocolAnthropic, []string{"g"})); !strings.Contains(body, `"type":"model"`) || !strings.Contains(body, `"has_more":false`) {
		t.Errorf("Anthropic 模型列表不对：%s", body)
	}
}
