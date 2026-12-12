package integration

// T054 的集成部分：跨协议调用经过**真实的转发链路**（网关的转换、组帧、收尾）之后，
// 把 TGW 实际写给调用方的字节交给两家官方 SDK 解析。
//
// internal/convert/sdk_consume_test.go 直接测转换层，那里的 SSE 组帧是测试自己按网关的做法补的；
// 这里不补任何东西，网关写什么 SDK 就读什么，所以能发现组帧与收尾上的问题。

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/packages/ssestream"
	openai "github.com/openai/openai-go"
	opensse "github.com/openai/openai-go/packages/ssestream"

	"tgw/internal/model"
)

// 上游报文取自 internal/convert/testdata 里的固定样本（T053），与转换层的测试用同一批。
const (
	// OpenAI 上游的流：文本 Hello!，用量 10/3。
	openAIUpstreamStream = "data: {\"id\":\"chatcmpl-5\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"fake-model\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"\"},\"finish_reason\":null}]}\n\n" +
		"data: {\"id\":\"chatcmpl-5\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"fake-model\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hel\"},\"finish_reason\":null}]}\n\n" +
		"data: {\"id\":\"chatcmpl-5\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"fake-model\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"lo!\"},\"finish_reason\":null}]}\n\n" +
		"data: {\"id\":\"chatcmpl-5\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"fake-model\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
		"data: {\"id\":\"chatcmpl-5\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"fake-model\",\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":3,\"total_tokens\":13}}\n\n" +
		"data: [DONE]\n\n"
	// OpenAI 上游的非流式响应。
	openAIUpstreamResponse = `{"id":"chatcmpl-1","object":"chat.completion","created":1700000000,"model":"fake-model",` +
		`"choices":[{"index":0,"message":{"role":"assistant","content":"Hello!"},"finish_reason":"stop"}],` +
		`"usage":{"prompt_tokens":12,"completion_tokens":3,"total_tokens":15}}`
	// Anthropic 上游的流：文本 Hello，用量 10/3，中间夹一个 ping。
	anthropicUpstreamStream = "data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"fake-model\",\"content\":[],\"stop_reason\":null,\"stop_sequence\":null,\"usage\":{\"input_tokens\":10,\"output_tokens\":1}}}\n\n" +
		"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"data: {\"type\":\"ping\"}\n\n" +
		"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Hel\"}}\n\n" +
		"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"lo\"}}\n\n" +
		"data: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\",\"stop_sequence\":null},\"usage\":{\"input_tokens\":10,\"output_tokens\":3}}\n\n" +
		"data: {\"type\":\"message_stop\"}\n\n"
	// Anthropic 上游的非流式响应。
	anthropicUpstreamResponse = `{"id":"msg_01","type":"message","role":"assistant","model":"fake-model",` +
		`"content":[{"type":"text","text":"Hello!"}],"stop_reason":"end_turn","stop_sequence":null,` +
		`"usage":{"input_tokens":12,"output_tokens":3}}`
)

// fixedUpstream 挂一个上游：请求体里 "stream": true 时返回 SSE，否则返回 JSON。
func (e *Env) fixedUpstream(name string, sse, plain string) *Fake {
	return e.Custom(name, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"stream":true`) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			io.WriteString(w, sse)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, plain)
	})
}

// sdkResponse 把网关的实际响应包装成 SDK 解析器要的 http.Response。
func sdkResponse(r Resp) *http.Response {
	return &http.Response{
		StatusCode: r.Status,
		Header:     r.Header,
		Body:       io.NopCloser(strings.NewReader(string(r.Body))),
	}
}

// TestUS6ConvertSDKAnthropicInbound：入站 Anthropic、上游 OpenAI。真实链路 + Anthropic 官方 SDK。
func TestUS6ConvertSDKAnthropicInbound(t *testing.T) {
	e := New(t)
	o := e.fixedUpstream("o", openAIUpstreamStream, openAIUpstreamResponse)
	uo := e.AddUpstream("o", o.URL(), model.ProtocolOpenAI, modelFake)
	g := e.AddGroup("sdk-a", Member{Upstream: uo, Model: modelFake})
	_, key := e.AddKey("k", g)
	hdr := map[string]string{"anthropic-version": "2023-06-01"}

	// 非流式。
	r := e.Messages(key, "sdk-a", false, hdr)
	body := e.wants(r, http.StatusOK, "跨协议非流式")
	var msg anthropic.Message
	if err := json.Unmarshal([]byte(body), &msg); err != nil {
		t.Fatalf("Anthropic SDK 无法解析网关的非流式响应：%v\n%s", err, body)
	}
	if len(msg.Content) != 1 || msg.Content[0].Text != "Hello!" || msg.StopReason != "end_turn" {
		t.Errorf("内容/结束原因不符：%+v / %q", msg.Content, msg.StopReason)
	}
	if msg.Model != "sdk-a" {
		t.Errorf("模型名应是 token group 的模型名，得到 %q", msg.Model)
	}
	if msg.Usage.InputTokens != 12 || msg.Usage.OutputTokens != 3 {
		t.Errorf("用量（输入/输出）= %d/%d，想要 12/3", msg.Usage.InputTokens, msg.Usage.OutputTokens)
	}

	// 流式：把网关写出的字节原样交给 SDK。
	r = e.Messages(key, "sdk-a", true, hdr)
	body = e.wants(r, http.StatusOK, "跨协议流式")
	if ct := r.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q，想要 text/event-stream", ct)
	}
	stream := ssestream.NewStream[anthropic.MessageStreamEventUnion](ssestream.NewDecoder(sdkResponse(r)), nil)
	defer stream.Close()
	acc := anthropic.Message{}
	var events []string
	for stream.Next() {
		ev := stream.Current()
		events = append(events, ev.Type)
		if err := acc.Accumulate(ev); err != nil {
			t.Fatalf("SDK 累积事件 %q 失败：%v\n响应体：\n%s", ev.Type, err, body)
		}
	}
	if err := stream.Err(); err != nil {
		t.Fatalf("SDK 解析网关的流失败：%v\n响应体：\n%s", err, body)
	}
	if got := strings.Join(events, ","); got != "message_start,content_block_start,content_block_delta,content_block_delta,content_block_stop,message_delta,message_stop" {
		t.Errorf("SDK 读出的事件顺序不对：\n  得到 %s\n响应体：\n%s", got, body)
	}
	if len(acc.Content) != 1 || acc.Content[0].Text != "Hello!" {
		t.Errorf("SDK 累积出的文本不符：%+v", acc.Content)
	}
	if acc.StopReason != "end_turn" {
		t.Errorf("stop_reason = %q，想要 end_turn", acc.StopReason)
	}
	// 网关把上游流末尾才拿到的用量补进了 message_delta，SDK 应当能累积到它。
	if acc.Usage.InputTokens != 10 || acc.Usage.OutputTokens != 3 {
		t.Errorf("用量（输入/输出）= %d/%d，想要 10/3", acc.Usage.InputTokens, acc.Usage.OutputTokens)
	}
	if call := e.lastDetail(); !call.Converted || call.Outcome != model.OutcomeSuccess {
		t.Errorf("调用记录应标明经过转换且成功：%+v", call)
	}
}

// TestUS6ConvertSDKOpenAIInbound：入站 OpenAI、上游 Anthropic。真实链路 + OpenAI 官方 SDK。
func TestUS6ConvertSDKOpenAIInbound(t *testing.T) {
	e := New(t)
	a := e.fixedUpstream("a", anthropicUpstreamStream, anthropicUpstreamResponse)
	ua := e.AddUpstream("a", a.URL(), model.ProtocolAnthropic, modelFake)
	g := e.AddGroup("sdk-o", Member{Upstream: ua, Model: modelFake})
	_, key := e.AddKey("k", g)

	// 非流式。
	r := e.Chat(key, "sdk-o", false)
	body := e.wants(r, http.StatusOK, "跨协议非流式")
	var cc openai.ChatCompletion
	if err := json.Unmarshal([]byte(body), &cc); err != nil {
		t.Fatalf("OpenAI SDK 无法解析网关的非流式响应：%v\n%s", err, body)
	}
	if len(cc.Choices) != 1 || cc.Choices[0].Message.Content != "Hello!" || cc.Choices[0].FinishReason != "stop" {
		t.Errorf("内容/结束原因不符：%+v", cc.Choices)
	}
	if cc.Object != "chat.completion" || cc.Model != "sdk-o" {
		t.Errorf("object/model = %q/%q", cc.Object, cc.Model)
	}
	if cc.Usage.PromptTokens != 12 || cc.Usage.CompletionTokens != 3 {
		t.Errorf("用量（输入/输出）= %d/%d，想要 12/3", cc.Usage.PromptTokens, cc.Usage.CompletionTokens)
	}

	// 流式。
	r = e.Chat(key, "sdk-o", true)
	body = e.wants(r, http.StatusOK, "跨协议流式")
	if ct := r.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q，想要 text/event-stream", ct)
	}
	stream := opensse.NewStream[openai.ChatCompletionChunk](opensse.NewDecoder(sdkResponse(r)), nil)
	defer stream.Close()
	var text, finish string
	var objects, roles []string
	var in, out int64
	chunks := 0
	for stream.Next() {
		chunk := stream.Current()
		chunks++
		objects = append(objects, string(chunk.Object))
		for _, c := range chunk.Choices {
			text += c.Delta.Content
			if c.Delta.Role != "" {
				roles = append(roles, c.Delta.Role)
			}
			if c.FinishReason != "" {
				finish = c.FinishReason
			}
		}
		if chunk.Usage.TotalTokens > 0 {
			in, out = chunk.Usage.PromptTokens, chunk.Usage.CompletionTokens
		}
	}
	if err := stream.Err(); err != nil {
		t.Fatalf("SDK 解析网关的流失败：%v\n响应体：\n%s", err, body)
	}
	if chunks == 0 {
		t.Fatalf("SDK 一个数据段都没解析出来；响应体：\n%s", body)
	}
	if text != "Hello" || finish != "stop" {
		t.Errorf("拼出的文本/finish_reason = %q/%q，想要 Hello/stop", text, finish)
	}
	if strings.Join(roles, ",") != "assistant" {
		t.Errorf("delta.role = %q，想要恰有一个 assistant", roles)
	}
	if in != 10 || out != 3 {
		t.Errorf("用量（输入/输出）= %d/%d，想要 10/3", in, out)
	}
	for _, o := range objects {
		if o != "chat.completion.chunk" {
			t.Errorf("chunk.object = %q，想要 chat.completion.chunk", o)
		}
	}
	// 网关的收尾：以 [DONE] 结束（SDK 的解析器把它当数据段读出，不报错）。
	if !strings.HasSuffix(strings.TrimRight(body, "\n"), "data: [DONE]") {
		t.Errorf("网关的流应以 [DONE] 结束：%q", body)
	}
	if call := e.lastDetail(); !call.Converted || call.Outcome != model.OutcomeSuccess {
		t.Errorf("调用记录应标明经过转换且成功：%+v", call)
	}
}
