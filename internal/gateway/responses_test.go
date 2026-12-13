package gateway

// T172 的单元测试：路由、结束标记、stream_options 的重试、会话标识。
// 这里测的是网关自己那几处按入站协议分叉的逻辑，不起数据库；
// 完整的转发链路（转换、组帧、调用记录）在 tests/integration/v2_responses_test.go（T170）。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tgw/internal/agent"
	"tgw/internal/model"
	"tgw/internal/protocol"
	"tgw/internal/signals"
)

// TestResponsesRoute：/v1/responses 的方法与路径分派。这里没有数据库，所以只测不写调用记录的那几条分支
// （405 与 404）；POST 进入 serve 之后要写调用记录，放在集成测试里（T170）。
func TestResponsesRoute(t *testing.T) {
	h := New(&model.Holder{}, nil, nil, nil, model.NewFake(time.Unix(0, 0)), nil)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/responses", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET /v1/responses 应为 405，得到 %d：%s", rec.Code, rec.Body)
	}
	assertResponsesError(t, rec)
	if !strings.Contains(rec.Body.String(), `"code":"method_not_allowed"`) {
		t.Errorf("405 的错误码不对：%s", rec.Body)
	}
	// DELETE 等其他方法同样是 405。
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/v1/responses", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("DELETE /v1/responses 应为 405，得到 %d", rec.Code)
	}

	// 另外两个端点的 405 仍按各自的协议回答（回归）。
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/chat/completions", nil))
	if rec.Code != http.StatusMethodNotAllowed || !strings.Contains(rec.Body.String(), `"param":null`) {
		t.Errorf("GET /v1/chat/completions 应为 405 且是 OpenAI 错误体，得到 %d：%s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/messages", nil))
	if rec.Code != http.StatusMethodNotAllowed || !strings.Contains(rec.Body.String(), `"request_id"`) {
		t.Errorf("GET /v1/messages 应为 405 且是 Anthropic 错误体，得到 %d：%s", rec.Code, rec.Body)
	}
	// 未知路径仍是 404，不是 405。
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/responses/resp_1", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("/v1/responses/resp_1 应为 404，得到 %d", rec.Code)
	}
}

// assertResponsesError 断言响应体是 Responses 的错误体形状（contracts/gateway-responses.md 4.1）。
func assertResponsesError(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	var env struct {
		Error map[string]json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || len(env.Error) != 4 {
		t.Errorf("响应体应是 error 恰好四个键的对象：%s（%v）", rec.Body, err)
	}
	if strings.Contains(rec.Body.String(), "request_id") {
		t.Errorf("Responses 错误体不应带 request_id：%s", rec.Body)
	}
}

// TestResponsesParseMetaSession（T172 e，契约第 3 节）：Responses 入站的会话标识取
// session-id 请求头，其次请求体的 prompt_cache_key；**不**落到 user 字段——它在 Responses 里是另一个含义。
func TestResponsesParseMetaSession(t *testing.T) {
	// parseMeta 现在不知道入站协议；T172 要给它加上。这个测试在实现前编译不过，是预期的红。
	cases := []struct {
		name   string
		header http.Header
		body   string
		want   string
	}{
		{"session-id 请求头优先", http.Header{"Session-Id": {"sess-hdr"}},
			`{"model":"m","prompt_cache_key":"sess-body"}`, "sess-hdr"},
		{"没有请求头时取 prompt_cache_key", http.Header{},
			`{"model":"m","prompt_cache_key":"sess-body"}`, "sess-body"},
		{"都没有时为空", http.Header{}, `{"model":"m"}`, ""},
		{"不读 user 字段", http.Header{}, `{"model":"m","user":"u-123"}`, ""},
		{"不读 metadata.user_id", http.Header{}, `{"model":"m","metadata":{"user_id":"x_session_y"}}`, ""},
	}
	for _, c := range cases {
		m, err := parseMeta(model.ProtocolResponses, []byte(c.body), c.header)
		if err != nil {
			t.Errorf("%s：%v", c.name, err)
			continue
		}
		if m.Model != "m" || m.Session != c.want {
			t.Errorf("%s：model=%q session=%q，想要 m/%q", c.name, m.Model, m.Session, c.want)
		}
	}
	// 另外两个端点的取法不变（回归）。
	m, err := parseMeta(model.ProtocolAnthropic, []byte(`{"model":"m","metadata":{"user_id":"x_session_y"}}`), http.Header{})
	if err != nil || m.Session != "y" {
		t.Errorf("Anthropic 入站仍应从 metadata.user_id 取会话标识：%q %v", m.Session, err)
	}
	m, err = parseMeta(model.ProtocolOpenAI, []byte(`{"model":"m","user":"u"}`), http.Header{})
	if err != nil || m.Session != "u" {
		t.Errorf("OpenAI 入站仍应从 user 取会话标识：%q %v", m.Session, err)
	}
	// Responses 请求缺少 model 时的错误与别的端点一致。
	if _, err := parseMeta(model.ProtocolResponses, []byte(`{"input":"hi"}`), http.Header{}); err == nil {
		t.Error("缺少 model 字段应当报错")
	}
}

// TestParseMetaTaskRun（T139）：三个入站端点读同一个请求头 X-TGW-Task-Run，供调度器把调用记录关联到任务执行。
// 这是网关对调度器的唯一一处感知（plan.md 第 5 节）：只读请求头，不依赖调度器。
func TestParseMetaTaskRun(t *testing.T) {
	body := []byte(`{"model":"m","input":"hi"}`)
	for _, proto := range []model.Protocol{model.ProtocolAnthropic, model.ProtocolOpenAI, model.ProtocolResponses} {
		h := http.Header{}
		h.Set(agent.RunIDHeader, "run-abc-123")
		m, err := parseMeta(proto, body, h)
		if err != nil {
			t.Fatalf("%s：%v", proto, err)
		}
		if m.TaskRunID != "run-abc-123" {
			t.Errorf("%s：TaskRunID=%q，想要 run-abc-123", proto, m.TaskRunID)
		}
		// 不带请求头时为空（使用者自己用 Key 的调用、主动探测）
		m, err = parseMeta(proto, body, http.Header{})
		if err != nil || m.TaskRunID != "" {
			t.Errorf("%s：不带请求头时 TaskRunID 应为空，得到 %q（%v）", proto, m.TaskRunID, err)
		}
	}
	// 请求头只有空白时也当作没有
	h := http.Header{}
	h.Set(agent.RunIDHeader, "   ")
	if m, err := parseMeta(model.ProtocolAnthropic, body, h); err != nil || m.TaskRunID != "" {
		t.Errorf("空白请求头应视为没有：TaskRunID=%q（%v）", m.TaskRunID, err)
	}
}

// TestResponsesEndMarker（T172 c）：结束标记按入站协议取。
func TestResponsesEndMarker(t *testing.T) {
	rl := func(inbound model.Protocol) *relay {
		return &relay{inbound: inbound, w: httptest.NewRecorder(), upstreamModel: "up", groupModel: "group"}
	}
	// OpenAI：只有 [DONE] 算结束；responses 的事件里不含它。
	r := rl(model.ProtocolOpenAI)
	r.write([]byte("event: response.completed\ndata: {\"type\":\"response.completed\"}\n\n"))
	if r.sawEnd {
		t.Error("OpenAI 入站不应把 response.completed 当成结束标记")
	}
	r.write([]byte("data: [DONE]\n\n"))
	if !r.sawEnd {
		t.Error("OpenAI 入站应识别 [DONE]")
	}
	// Anthropic：只有 message_stop 算结束。
	r = rl(model.ProtocolAnthropic)
	r.write([]byte("event: response.completed\ndata: {\"type\":\"response.completed\"}\n\n"))
	if r.sawEnd {
		t.Error("Anthropic 入站不应把 response.completed 当成结束标记")
	}
	r.write([]byte("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	if !r.sawEnd {
		t.Error("Anthropic 入站应识别 message_stop")
	}
	// Responses：response.completed 算结束；[DONE] 与 message_stop 都不算。
	r = rl(model.ProtocolResponses)
	r.write([]byte("data: [DONE]\n\n"))
	r.write([]byte("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	if r.sawEnd {
		t.Error("Responses 入站不应把 [DONE] 或 message_stop 当成结束标记")
	}
	r.write([]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{}}\n\n"))
	if !r.sawEnd {
		t.Error("Responses 入站应识别 response.completed")
	}
	// 事件名出现在 data 里也要认得（转换器输出的帧带 event: 行与 data: 行，标记在 data 的 type 里）。
	r = rl(model.ProtocolResponses)
	r.write([]byte("data: {\"type\":\"response.completed\"}\n\n"))
	if !r.sawEnd {
		t.Error("标记在 data 的 type 字段里也应识别")
	}
}

// TestResponsesEnsureEnd（T172 c，契约 4.4）：Responses 入站缺结束事件时什么都不补。
func TestResponsesEnsureEnd(t *testing.T) {
	rec := httptest.NewRecorder()
	r := &relay{inbound: model.ProtocolResponses, w: rec, upstreamModel: "up", groupModel: "group"}
	r.ensureEnd()
	if rec.Body.Len() != 0 {
		t.Errorf("Responses 入站不应补结束事件，却写了：%q", rec.Body)
	}
	// 另外两个端点照旧补（回归）。
	rec = httptest.NewRecorder()
	(&relay{inbound: model.ProtocolOpenAI, w: rec}).ensureEnd()
	if rec.Body.String() != "data: [DONE]\n\n" {
		t.Errorf("OpenAI 入站应补 [DONE]，得到 %q", rec.Body)
	}
	rec = httptest.NewRecorder()
	(&relay{inbound: model.ProtocolAnthropic, w: rec}).ensureEnd()
	if !strings.Contains(rec.Body.String(), `"message_stop"`) {
		t.Errorf("Anthropic 入站应补 message_stop，得到 %q", rec.Body)
	}
}

// TestStripStreamOptions（T172 d）：上游拒绝 stream_options 后，重试的请求体是**已发出的请求**减去这个键。
func TestStripStreamOptions(t *testing.T) {
	converted := []byte(`{"model":"up","stream":true,"messages":[{"role":"user","content":"hi"}],"stream_options":{"include_usage":true},"max_tokens":8}`)
	out, err := stripStreamOptions(converted)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("结果不是 JSON 对象：%v", err)
	}
	if _, present := m["stream_options"]; present {
		t.Errorf("stream_options 应当被去掉：%s", out)
	}
	// 其他键原样保留——尤其是转换后的 messages，不能变回入站的 input。
	if string(m["model"]) != `"up"` || !strings.Contains(string(m["messages"]), "hi") || string(m["max_tokens"]) != "8" {
		t.Errorf("其他字段应当保留：%s", out)
	}
	if _, present := m["input"]; present {
		t.Errorf("重试的请求不应退回入站请求体的形状：%s", out)
	}
	// 本来就没有这个键时不改变内容。
	same := []byte(`{"model":"up","stream":true,"messages":[]}`)
	out, err = stripStreamOptions(same)
	if err != nil || string(out) != string(same) {
		t.Errorf("没有 stream_options 时应当原样返回：%s %v", out, err)
	}
	// 不是 JSON 对象时报错，调用方据此放弃重试。
	if _, err = stripStreamOptions([]byte(`[1]`)); err == nil {
		t.Error("非对象 JSON 应当报错")
	}
}

// TestStreamErrorFrameIsResponses：WriteStreamError 对 Responses 入站的帧，event 行与 data 的 type 都是 error。
// 放在这里是为了与 ensureEnd 的「不补」放在一起看：中途失败时调用方收到的是这一帧，之后流关闭。
func TestStreamErrorFrameIsResponses(t *testing.T) {
	rec := httptest.NewRecorder()
	protocol.WriteStreamError(rec, model.ProtocolResponses, "上游连接中断，响应不完整")
	got := rec.Body.String()
	if !strings.HasPrefix(got, "event: error\ndata: {\"code\":\"server_error\",\"message\":\"上游连接中断，响应不完整\",\"param\":null,\"type\":\"error\"}\n\n") {
		t.Errorf("错误帧不对：%q", got)
	}
	if strings.Contains(got, "response.completed") || strings.Contains(got, "[DONE]") {
		t.Errorf("错误帧之后不应有结束事件：%q", got)
	}
}

// TestBrokenAfterEndIsSuccess 覆盖真实 Codex 的行为（2026-12-13 T163 实测）：
// 调用方读到结束事件（response.completed / message_stop / [DONE]）后立即关闭连接，不等上游返回 EOF。
// 此时流内容与用量已经全部送达，网关必须判为成功并保留用量，不能误判为 cancelled 或丢掉用量。
func TestBrokenAfterEndIsSuccess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 模拟调用方已断开
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

	w := protocol.NewWatch(model.ProtocolOpenAI, false)
	w.Observe(protocol.Event{Data: []byte(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)})
	w.Observe(protocol.Event{Data: []byte(`{"choices":[],"usage":{"prompt_tokens":120,"completion_tokens":34}}`)})
	w.Observe(protocol.Event{Data: []byte(`[DONE]`)})

	rl := &relay{
		w:         httptest.NewRecorder(),
		inbound:   model.ProtocolResponses,
		watch:     w,
		committed: true,
		sawEnd:    true,
	}
	wd := &watchdog{}
	out := rl.broken(req, wd, context.Canceled)
	if out.res.Kind != signals.KindSuccess {
		t.Errorf("已送达结束事件后调用方断开应判为成功，得到 %v", out.res.Kind)
	}
	if out.usage.Input == nil || *out.usage.Input != 120 || out.usage.Output == nil || *out.usage.Output != 34 {
		t.Errorf("应保留已观测到的用量 120/34，得到 %+v", out.usage)
	}
}

// TestBrokenBeforeEndIsCancelled 确认没有送达结束事件时，调用方主动断开仍判为取消。
func TestBrokenBeforeEndIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

	w := protocol.NewWatch(model.ProtocolOpenAI, false)
	w.Observe(protocol.Event{Data: []byte(`{"choices":[{"delta":{"content":"hi"}}]}`)})

	rl := &relay{
		w:         httptest.NewRecorder(),
		inbound:   model.ProtocolResponses,
		watch:     w,
		committed: true,
		sawEnd:    false,
	}
	wd := &watchdog{}
	out := rl.broken(req, wd, context.Canceled)
	if out.res.Kind != signals.KindCancelled {
		t.Errorf("尚未送达结束事件时调用方断开应判为取消，得到 %v", out.res.Kind)
	}
}
