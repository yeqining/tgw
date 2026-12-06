package integration

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"tgw/internal/model"
	"tgw/tools/fakeupstream/fakeupstream"
)

// dataLine 取出流里某个事件类型的数据行并解析成 JSON。
func eventData(t *testing.T, body, event string) map[string]any {
	t.Helper()
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) == "event: "+event {
			for j := i + 1; j < len(lines); j++ {
				if strings.HasPrefix(lines[j], "data: ") {
					var m map[string]any
					if err := json.Unmarshal([]byte(lines[j][6:]), &m); err != nil {
						t.Fatalf("事件 %s 的数据不是 JSON：%v %q", event, err, lines[j])
					}
					return m
				}
			}
		}
	}
	t.Fatalf("流里没有事件 %s：%q", event, body)
	return nil
}

// TestUS6AnthropicInboundOpenAIUpstream 对应 User Story 6 场景 1、3：入站是 Anthropic Messages，
// 组内只有 OpenAI 协议的上游，转换后调用仍然成功。
func TestUS6AnthropicInboundOpenAIUpstream(t *testing.T) {
	e := New(t)
	o := e.FakeUpstream("o", fakeupstream.ProtoOpenAI)
	uo := e.AddUpstream("o", o.URL(), model.ProtocolOpenAI, modelFake)
	g := e.AddGroup("mixed", Member{Upstream: uo, Model: modelFake})
	_, key := e.AddKey("k", g)
	hdr := map[string]string{"anthropic-version": "2023-06-01"}

	r := e.Messages(key, "mixed", false, hdr)
	body := e.wants(r, http.StatusOK, "跨协议非流式调用")
	var msg struct {
		Type    string           `json:"type"`
		Role    string           `json:"role"`
		Model   string           `json:"model"`
		Content []map[string]any `json:"content"`
	}
	if err := json.Unmarshal([]byte(body), &msg); err != nil {
		t.Fatalf("转换后的响应不是合法 JSON：%v %s", err, body)
	}
	if msg.Type != "message" || msg.Role != "assistant" || len(msg.Content) == 0 {
		t.Errorf("转换后的响应不符合 Anthropic Messages 格式：%s", body)
	}
	if text, _ := msg.Content[0]["text"].(string); !strings.Contains(text, "hello from o") {
		t.Errorf("上游的输出内容应保留：%s", body)
	}
	if msg.Model != "mixed" {
		t.Errorf("转换后的模型名应是 token group 的模型名，得到 %q", msg.Model)
	}
	if call := e.lastDetail(); !call.Converted || call.Outcome != model.OutcomeSuccess || len(call.Attempts) != 1 {
		t.Errorf("调用记录应标明经过了协议转换：%+v", call)
	}

	r = e.Messages(key, "mixed", true, hdr)
	body = e.wants(r, http.StatusOK, "跨协议流式调用")
	if !strings.Contains(r.Header.Get("Content-Type"), "text/event-stream") {
		t.Errorf("Content-Type 不对：%q", r.Header.Get("Content-Type"))
	}
	if !eventOrder(body, "message_start", "content_block_start", "content_block_delta", "content_block_stop", "message_delta", "message_stop") {
		t.Errorf("转换后的流应包含完整、有序的 Anthropic 事件：%q", body)
	}
	if strings.Contains(body, `"type":"error"`) || strings.Contains(body, "[DONE]") || strings.Contains(body, "fake-model") {
		t.Errorf("转换后的流不应残留 OpenAI 格式或上游模型名：%q", body)
	}
	// 用量：上游的用量到流末尾才知道，网关把它补进 message_delta。
	delta := eventData(t, body, "message_delta")
	usage, _ := delta["usage"].(map[string]any)
	if out, _ := usage["output_tokens"].(float64); out <= 0 {
		t.Errorf("message_delta 里应有非零的输出用量：%q", body)
	}
	if in, _ := usage["input_tokens"].(float64); in <= 0 {
		t.Errorf("message_delta 里应有非零的输入用量：%q", body)
	}
	if call := e.lastDetail(); !call.Converted || call.InputTokens == nil || *call.InputTokens == 0 {
		t.Errorf("调用记录应保存从上游事件里提取的用量：%+v", call)
	}
}

// TestUS6OpenAIInboundAnthropicUpstream 对应场景 1 的另一个方向：入站是 OpenAI Chat Completions，上游是 Anthropic 协议。
func TestUS6OpenAIInboundAnthropicUpstream(t *testing.T) {
	e := New(t)
	a := e.FakeUpstream("a", fakeupstream.ProtoAnthropic)
	ua := e.AddUpstream("a", a.URL(), model.ProtocolAnthropic, modelFake)
	g := e.AddGroup("oa", Member{Upstream: ua, Model: modelFake})
	_, key := e.AddKey("k", g)

	r := e.Chat(key, "oa", false)
	body := e.wants(r, http.StatusOK, "跨协议非流式调用")
	var chat struct {
		Object  string           `json:"object"`
		Model   string           `json:"model"`
		Choices []map[string]any `json:"choices"`
		Usage   map[string]any   `json:"usage"`
	}
	if err := json.Unmarshal([]byte(body), &chat); err != nil {
		t.Fatalf("转换后的响应不是合法 JSON：%v %s", err, body)
	}
	if chat.Object != "chat.completion" || len(chat.Choices) == 0 || chat.Model != "oa" {
		t.Errorf("转换后的响应不符合 OpenAI Chat Completions 格式：%s", body)
	}
	if msg, _ := chat.Choices[0]["message"].(map[string]any); !strings.Contains(msg["content"].(string), "hello from a") {
		t.Errorf("上游的输出内容应保留：%s", body)
	}
	if in, _ := chat.Usage["prompt_tokens"].(float64); in == 0 {
		t.Errorf("用量应保留：%s", body)
	}

	r = e.Chat(key, "oa", true)
	body = e.wants(r, http.StatusOK, "跨协议流式调用")
	if !strings.Contains(body, `"object":"chat.completion.chunk"`) || !strings.Contains(body, "hello") ||
		!strings.Contains(body, `"finish_reason":"stop"`) {
		t.Errorf("转换后的流应是 OpenAI 的数据段：%q", body)
	}
	if !strings.HasSuffix(strings.TrimRight(body, "\n"), "data: [DONE]") {
		t.Errorf("转换后的流应以 [DONE] 结束：%q", body)
	}
	if strings.Contains(body, `"type":"message_start"`) || strings.Contains(body, "fake-model") {
		t.Errorf("转换后的流不应残留 Anthropic 格式或上游模型名：%q", body)
	}
}

// TestUS6SameProtocolPreferred 对应场景 2：同协议成员优先，没有时才转换。
func TestUS6SameProtocolPreferred(t *testing.T) {
	e := New(t)
	o := e.FakeUpstream("o", fakeupstream.ProtoOpenAI)
	a := e.FakeUpstream("a", fakeupstream.ProtoAnthropic)
	uo := e.AddUpstream("o", o.URL(), model.ProtocolOpenAI, modelFake)
	ua := e.AddUpstream("a", a.URL(), model.ProtocolAnthropic, modelFake)
	g := e.AddGroup("both", Member{Upstream: uo, Model: modelFake, Weight: 1}, Member{Upstream: ua, Model: modelFake, Weight: 100})
	_, key := e.AddKey("k", g)
	hdr := map[string]string{"anthropic-version": "2023-06-01"}

	// 入站是 Anthropic：即使另一个成员权重高得多，也只选同协议的上游。
	for i := 0; i < 15; i++ {
		e.wants(e.Messages(key, "both", false, hdr), http.StatusOK, "Anthropic 入站")
	}
	if o.Requests() != 0 || a.Requests() != 15 {
		t.Errorf("应优先选同协议的上游：openai=%d anthropic=%d", o.Requests(), a.Requests())
	}
	// 入站是 OpenAI：只选 OpenAI 协议的上游。
	for i := 0; i < 15; i++ {
		e.wants(e.Chat(key, "both", false), http.StatusOK, "OpenAI 入站")
	}
	if o.Requests() != 15 || a.Requests() != 15 {
		t.Errorf("应优先选同协议的上游：openai=%d anthropic=%d", o.Requests(), a.Requests())
	}
	for _, c := range e.Calls() {
		if d := e.detail(c); d.Converted {
			t.Errorf("有同协议成员时不应发生转换：%+v", d)
		}
	}

	// 同协议的成员都下架后，回退到需要转换的成员。入站是 Anthropic 时只会选中 Anthropic 协议的上游，
	// 所以让它连续失败即可。
	a.Set(fakeupstream.ModeStatus500)
	e.until("Anthropic 上游因故障下架", 80, func() bool {
		e.Messages(key, "both", false, hdr)
		return e.Runtime(ua).AutoState == model.AutoEjected
	})
	a.Set(fakeupstream.ModeOK)
	r := e.Messages(key, "both", true, hdr)
	body := e.wants(r, http.StatusOK, "回退到需要转换的成员")
	if !eventOrder(body, "message_start", "content_block_delta", "message_stop") || strings.Contains(body, `"type":"error"`) {
		t.Errorf("回退后的流应完整：%q", body)
	}
	if call := e.lastDetail(); !call.Converted || call.Attempts[0].UpstreamID != uo {
		t.Errorf("应回退到 OpenAI 协议的成员并做转换：%+v", call)
	}
}

// TestUS6CallerErrorConverted 覆盖跨协议时的调用方请求错误：状态码与上游文案保留，格式改成入站协议的。
func TestUS6CallerErrorConverted(t *testing.T) {
	e := New(t)
	x := e.Custom("bad", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"message":"tools.0: unsupported tool type","type":"invalid_request_error","param":"tools.0","code":null}}`)
	})
	ux := e.AddUpstream("bad", x.URL(), model.ProtocolOpenAI, modelFake)
	g := e.AddGroup("bad", Member{Upstream: ux, Model: modelFake})
	_, key := e.AddKey("k", g)

	r := e.Messages(key, "bad", false, map[string]string{"anthropic-version": "2023-06-01"})
	body := e.wants(r, http.StatusBadRequest, "跨协议的调用方错误")
	var env struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatalf("错误响应不是合法 JSON：%v %s", err, body)
	}
	if env.Type != "error" || env.Error.Type != "invalid_request_error" || !strings.Contains(env.Error.Message, "tools.0: unsupported tool type") {
		t.Errorf("错误应改成入站协议的格式并保留上游文案：%s", body)
	}
	if strings.Contains(body, `"param"`) {
		t.Errorf("不应残留 OpenAI 错误格式的字段：%s", body)
	}
	if call := e.lastDetail(); call.Outcome != model.OutcomeCallerError || !call.Converted {
		t.Errorf("调用记录不对：%+v", call)
	}
}
