package integration

// T170：网关 /v1/responses 入站端点的集成测试（contracts/gateway-responses.md）。
//
// 真实转发链路：TGW 的路由、转换、组帧、收尾、调用记录都走一遍，假上游扮演 OpenAI 或 Anthropic 协议的上游。
// 每条用例同时断言响应形状**和**调用记录。入站请求体整理自 Codex 0.166.0 的真实请求（脱敏）。

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openai/openai-go/packages/ssestream"
	"github.com/openai/openai-go/responses"

	"tgw/internal/model"
	"tgw/tools/fakeupstream/fakeupstream"
)

// 上游的工具调用流。报文与 internal/convert/testdata 里 T167 样本的 input 一致（那里逐条验证过）。
//
// OpenAI 上游：get_weather(city=Paris)，用量 20/18。
const openAIUpstreamToolStream = "data: {\"id\":\"chatcmpl-7\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"fake-model\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":null,\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"get_weather\",\"arguments\":\"\"}}]},\"finish_reason\":null}]}\n\n" +
	"data: {\"id\":\"chatcmpl-7\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"fake-model\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"{\\\"city\\\":\\\"Paris\\\"}\"}}]},\"finish_reason\":null}]}\n\n" +
	"data: {\"id\":\"chatcmpl-7\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"fake-model\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n" +
	"data: {\"id\":\"chatcmpl-7\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"fake-model\",\"choices\":[],\"usage\":{\"prompt_tokens\":20,\"completion_tokens\":18,\"total_tokens\":38}}\n\n" +
	"data: [DONE]\n\n"

// Anthropic 上游：文本 Checking. + get_weather(city=Paris)，用量 15/22。
const anthropicUpstreamToolStream = "data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_2\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"fake-model\",\"content\":[],\"stop_reason\":null,\"stop_sequence\":null,\"usage\":{\"input_tokens\":15,\"output_tokens\":1}}}\n\n" +
	"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
	"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Checking.\"}}\n\n" +
	"data: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
	"data: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_9\",\"name\":\"get_weather\",\"input\":{}}}\n\n" +
	"data: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"city\\\":\\\"Paris\\\"}\"}}\n\n" +
	"data: {\"type\":\"content_block_stop\",\"index\":1}\n\n" +
	"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\",\"stop_sequence\":null},\"usage\":{\"output_tokens\":22}}\n\n" +
	"data: {\"type\":\"message_stop\"}\n\n"

// OpenAI 上游带工具调用的非流式响应，用量 20/18。
const openAIUpstreamToolResponse = `{"id":"chatcmpl-7","object":"chat.completion","created":1700000000,"model":"fake-model",` +
	`"choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]},"finish_reason":"tool_calls"}],` +
	`"usage":{"prompt_tokens":20,"completion_tokens":18,"total_tokens":38}}`

// Anthropic 上游带工具调用的非流式响应，用量 15/22。
const anthropicUpstreamToolResponse = `{"id":"msg_02","type":"message","role":"assistant","model":"fake-model",` +
	`"content":[{"type":"text","text":"Checking."},{"type":"tool_use","id":"toolu_9","name":"get_weather","input":{"city":"Paris"}}],` +
	`"stop_reason":"tool_use","stop_sequence":null,"usage":{"input_tokens":15,"output_tokens":22}}`

// responsesRequest 按 Codex 的形状拼一个 Responses 请求体。
func (e *Env) responsesRequest(modelName string, stream, withTools bool, extra map[string]any) []byte {
	e.t.Helper()
	req := map[string]any{
		"model": modelName, "stream": stream, "store": false,
		"input": []map[string]any{
			{"type": "message", "role": "developer", "content": []map[string]string{{"type": "input_text", "text": "You are a coding agent."}}},
			{"type": "message", "role": "user", "content": []map[string]string{{"type": "input_text", "text": "hi"}}},
		},
		"prompt_cache_key": "cache-1",
	}
	if withTools {
		req["tools"] = []map[string]any{{
			"type": "function", "name": "get_weather", "description": "短说明", "strict": false,
			"parameters": map[string]any{"type": "object", "properties": map[string]any{"city": map[string]string{"type": "string"}}, "required": []string{"city"}},
		}}
		req["tool_choice"] = "auto"
	}
	for k, v := range extra {
		req[k] = v
	}
	return e.json(req)
}

// Responses 以 Responses 格式发起一次调用（带工具定义）。
func (e *Env) Responses(key, modelName string, stream bool, hdr map[string]string) Resp {
	e.t.Helper()
	return e.Raw(http.MethodPost, "/v1/responses", key, e.responsesRequest(modelName, stream, true, nil), hdr)
}

// wantResponsesError 断言响应体是 Responses 的错误体形状（契约 4.1），返回错误码。
func wantResponsesError(t *testing.T, r Resp) string {
	t.Helper()
	var env struct {
		Error map[string]json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(r.Body, &env); err != nil || len(env.Error) != 4 {
		t.Errorf("status=%d 响应体应是 error 恰好四个键的对象：%s（%v）", r.Status, r.Body, err)
		return errorCode(string(r.Body))
	}
	if strings.Contains(string(r.Body), "request_id") {
		t.Errorf("Responses 错误体不应带 request_id：%s", r.Body)
	}
	return errorCode(string(r.Body))
}

// responsesEvents 用官方 SDK 读完一个 Responses 流：事件类型序列、拼出的文本、完成事件里的响应、
// 还原出的 function_call（call_id → name 与 arguments）。
func responsesEvents(t *testing.T, r Resp) (events []string, text string, done *responses.Response, calls map[string][2]string) {
	t.Helper()
	stream := ssestream.NewStream[responses.ResponseStreamEventUnion](ssestream.NewDecoder(sdkResponse(r)), nil)
	defer stream.Close()
	calls = map[string][2]string{}
	for stream.Next() {
		ev := stream.Current()
		events = append(events, ev.Type)
		switch ev.Type {
		case "response.output_text.delta":
			text += ev.Delta.OfString
		case "response.output_item.done":
			if ev.Item.Type == "function_call" {
				calls[ev.Item.CallID] = [2]string{ev.Item.Name, ev.Item.Arguments}
			}
		case "response.completed":
			resp := ev.Response
			done = &resp
		}
	}
	if err := stream.Err(); err != nil {
		t.Fatalf("官方 SDK 解析网关的流失败：%v\n响应体：\n%s", err, r.Body)
	}
	return events, text, done, calls
}

// endsWithCompleted 断言事件序列非空且以 response.completed 结束；返回 completed 事件里的响应。
// 不满足时记录错误并返回 nil——调用方拿到 nil 后不应再解引用。
func endsWithCompleted(t *testing.T, events []string, done *responses.Response, what, body string) *responses.Response {
	t.Helper()
	if len(events) == 0 {
		t.Errorf("%s：流里没有任何事件：%q", what, body)
		return nil
	}
	if events[len(events)-1] != "response.completed" || done == nil {
		t.Errorf("%s：流应以 response.completed 结束：%v\n%s", what, events, body)
		return nil
	}
	return done
}

// lastEvent 返回流里最后一个 event: 行的事件名。
func lastEvent(body string) string {
	i := strings.LastIndex(body, "event: ")
	if i < 0 {
		return ""
	}
	rest := body[i+len("event:"):]
	if j := strings.IndexAny(rest, "\r\n"); j >= 0 {
		rest = rest[:j]
	}
	return strings.TrimSpace(rest)
}

// recorder 是一个记录收到的请求体、按固定脚本应答的假上游。
type recorder struct {
	mu  sync.Mutex
	got []string // 收到的请求体，按顺序
	// reply 决定怎么应答第 n 个请求（从 0 数）；body 是这个请求的请求体。
	reply func(n int, body string, w http.ResponseWriter)
}

func (rc *recorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	rc.mu.Lock()
	rc.got = append(rc.got, string(body))
	n := len(rc.got) - 1
	rc.mu.Unlock()
	rc.reply(n, string(body), w)
}

func (rc *recorder) requests() []string {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return append([]string(nil), rc.got...)
}

// TestV2SamplesAreWellFormed 自检本文件与 us6_convert_test.go 里的上游流样本：每一段 data: 后面都是合法 JSON，
// 或是 [DONE]。样本手写错了会让「用量丢失」「事件被忽略」这类假象看起来像网关的缺陷（T170 就踩过一次：
// 一段 usage 的 JSON 多了个 ]，Watch 解析失败、用量没记上，排查了很久才发现是样本的问题）。
func TestV2SamplesAreWellFormed(t *testing.T) {
	for name, stream := range map[string]string{
		"openAIUpstreamStream":        openAIUpstreamStream,
		"openAIUpstreamToolStream":    openAIUpstreamToolStream,
		"anthropicUpstreamStream":     anthropicUpstreamStream,
		"anthropicUpstreamToolStream": anthropicUpstreamToolStream,
	} {
		for i, line := range strings.Split(stream, "\n") {
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			data := strings.TrimPrefix(line, "data: ")
			if data == "[DONE]" {
				continue
			}
			var v any
			if err := json.Unmarshal([]byte(data), &v); err != nil {
				t.Errorf("%s 第 %d 段不是合法 JSON：%v\n%s", name, i+1, err, data)
			}
		}
	}
	for name, body := range map[string]string{
		"openAIUpstreamResponse":        openAIUpstreamResponse,
		"openAIUpstreamToolResponse":    openAIUpstreamToolResponse,
		"anthropicUpstreamResponse":     anthropicUpstreamResponse,
		"anthropicUpstreamToolResponse": anthropicUpstreamToolResponse,
	} {
		var v any
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Errorf("%s 不是合法 JSON：%v", name, err)
		}
	}
}

// (a) 两种上游各测流式纯文本、流式工具调用、非流式。
func TestV2ResponsesHappyPath(t *testing.T) {
	for _, tc := range []struct {
		name            string
		proto           model.Protocol
		textStream      string
		toolStream      string
		textResp        string
		toolResp        string
		text            string // 流式纯文本时上游给的文本
		toolText        string // 流式工具调用时上游给的文本
		textIn, textOut int64
		toolIn, toolOut int64
		// nonStreamItems 是非流式工具调用响应里 output 的条目数：上游是 OpenAI 时转换器把「文本 + 工具调用」
		// 合成一条 function_call（样本里没有文本）；上游是 Anthropic 时 content 里的 text 块与 tool_use 块各成一条。
		nonStreamItems int
		nonStreamText  string // 非流式响应里那条 message 的文本；没有 message 条目时为空
	}{
		{"OpenAI 上游", model.ProtocolOpenAI, openAIUpstreamStream, openAIUpstreamToolStream,
			openAIUpstreamResponse, openAIUpstreamToolResponse, "Hello!", "", 10, 3, 20, 18, 1, ""},
		{"Anthropic 上游", model.ProtocolAnthropic, anthropicUpstreamStream, anthropicUpstreamToolStream,
			anthropicUpstreamResponse, anthropicUpstreamToolResponse, "Hello", "Checking.", 10, 3, 15, 22, 2, "Checking."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := New(t)
			// 假上游按请求体里有没有工具定义来决定回什么；上游协议由 TGW 转换后决定，这里按上游协议解析。
			rc := &recorder{reply: func(n int, body string, w http.ResponseWriter) {
				stream := strings.Contains(body, `"stream":true`)
				tools := strings.Contains(body, "get_weather")
				w.Header().Set("Content-Type", "application/json")
				if stream {
					w.Header().Set("Content-Type", "text/event-stream")
					switch {
					case tools:
						io.WriteString(w, tc.toolStream)
					default:
						io.WriteString(w, tc.textStream)
					}
					return
				}
				if tools {
					io.WriteString(w, tc.toolResp)
					return
				}
				io.WriteString(w, tc.textResp)
			}}
			up := e.Custom("up", rc.ServeHTTP)
			u := e.AddUpstream("up", up.URL(), tc.proto, modelFake)
			g := e.AddGroup("coding-test", Member{Upstream: u, Model: modelFake})
			_, key := e.AddKey("k", g)

			// 流式纯文本。
			r := e.Raw(http.MethodPost, "/v1/responses", key, e.responsesRequest("coding-test", true, false, nil), nil)
			body := e.wants(r, http.StatusOK, "流式纯文本")
			events, text, done, calls := responsesEvents(t, r)
			if lastEvent(body) != "response.completed" {
				t.Errorf("流应以 response.completed 结束：%v\n%s", events, body)
			}
			done = endsWithCompleted(t, events, done, "流式纯文本", body)
			if text != tc.text || len(calls) != 0 {
				t.Errorf("文本/工具调用不对：%q %+v", text, calls)
			}
			if done == nil || done.Usage.InputTokens != tc.textIn || done.Usage.OutputTokens != tc.textOut {
				t.Errorf("response.completed 的用量不对：%+v", done)
			} else if done.Model != "coding-test" {
				t.Errorf("响应里的模型名应是 token group 的模型名：%q", done.Model)
			}
			if strings.Contains(body, "fake-model") {
				t.Errorf("响应里不应出现上游的模型名：%s", body)
			}
			if strings.Contains(body, "[DONE]") || strings.Contains(body, "message_stop") {
				t.Errorf("Responses 流里不应出现别的协议的结束标记：%q", body)
			}
			if call := e.lastDetail(); call.InboundProtocol != model.ProtocolResponses || !call.Converted ||
				call.Outcome != model.OutcomeSuccess || call.HTTPStatus != 200 ||
				call.InputTokens == nil || *call.InputTokens != tc.textIn || call.OutputTokens == nil || *call.OutputTokens != tc.textOut {
				t.Errorf("调用记录不对：%+v", call)
			}

			// 流式工具调用。
			r = e.Responses(key, "coding-test", true, nil)
			e.wants(r, http.StatusOK, "流式工具调用")
			events, text, done, calls = responsesEvents(t, r)
			if endsWithCompleted(t, events, done, "流式工具调用", string(r.Body)) == nil || len(calls) != 1 {
				t.Fatalf("应走到 response.completed 且还原出一个 function_call：%v %+v\n%s", events, calls, r.Body)
			}
			for id, c := range calls {
				if c[0] != "get_weather" || c[1] != `{"city":"Paris"}` || id == "" {
					t.Errorf("function_call 不对：call_id=%q name=%q arguments=%q", id, c[0], c[1])
				}
			}
			if text != tc.toolText || done.Usage.InputTokens != tc.toolIn || done.Usage.OutputTokens != tc.toolOut {
				t.Errorf("文本/用量不对：%q %+v", text, done.Usage)
			}
			if call := e.lastDetail(); call.Outcome != model.OutcomeSuccess || *call.InputTokens != tc.toolIn || *call.OutputTokens != tc.toolOut {
				t.Errorf("流式工具调用的调用记录不对：%+v", call)
			}

			// 非流式。
			r = e.Responses(key, "coding-test", false, nil)
			body = e.wants(r, http.StatusOK, "非流式")
			var resp responses.Response
			if err := json.Unmarshal([]byte(body), &resp); err != nil {
				t.Fatalf("非流式响应不是 Responses 格式：%v\n%s", err, body)
			}
			if resp.Object != "response" || resp.Status != responses.ResponseStatusCompleted || resp.Model != "coding-test" {
				t.Errorf("object/status/model 不对：%q/%q/%q", resp.Object, resp.Status, resp.Model)
			}
			// 输出条目：恰好一条 function_call；上游是 Anthropic 时前面还多一条 message（样本里的 Checking.）。
			var fnCalls, messages int
			var messageText string
			for _, item := range resp.Output {
				switch item.Type {
				case "function_call":
					fnCalls++
					if item.Name != "get_weather" || item.Arguments != `{"city":"Paris"}` || item.CallID == "" {
						t.Errorf("function_call 条目不对：%+v", item)
					}
				case "message":
					messages++
					for _, c := range item.Content {
						messageText += c.Text
					}
				default:
					t.Errorf("非流式的输出里有不认识的条目类型 %q：%+v", item.Type, item)
				}
			}
			if len(resp.Output) != tc.nonStreamItems || fnCalls != 1 || messages != tc.nonStreamItems-1 || messageText != tc.nonStreamText {
				t.Errorf("非流式的输出条目不对（共 %d 个、function_call %d 个、message %d 个、文本 %q）：%+v",
					len(resp.Output), fnCalls, messages, messageText, resp.Output)
			}
			if resp.Usage.InputTokens != tc.toolIn || resp.Usage.OutputTokens != tc.toolOut {
				t.Errorf("非流式的用量不对：%+v", resp.Usage)
			}
			if strings.Contains(body, "fake-model") {
				t.Errorf("非流式响应里的模型名应是 token group 的模型名：%s", body)
			}
			if call := e.lastDetail(); call.InboundProtocol != model.ProtocolResponses || !call.Converted ||
				call.Outcome != model.OutcomeSuccess || call.InputTokens == nil || *call.InputTokens != tc.toolIn {
				t.Errorf("非流式的调用记录不对：%+v", call)
			}

			// 发往上游的请求是上游协议的形状：Responses 的 input 已经转成 messages，模型名换成上游的。
			got := rc.requests()
			if len(got) != 3 {
				t.Fatalf("上游应收到 3 个请求，得到 %d", len(got))
			}
			if !strings.Contains(got[0], `"messages"`) || strings.Contains(got[0], `"input"`) || !strings.Contains(got[0], `"fake-model"`) {
				t.Errorf("发往上游的请求应是上游协议的形状且模型名已换：%s", got[0])
			}
		})
	}
}

// (b) TGW 自己的四种错误：响应体是 Responses 错误体，调用记录正确。
func TestV2ResponsesGatewayErrors(t *testing.T) {
	e := New(t)
	f := e.FakeUpstream("coding-test", fakeupstream.ProtoOpenAI)
	u := e.AddUpstream("coding-test", f.URL(), model.ProtocolOpenAI, modelFake)
	g := e.AddGroup("coding-test", Member{Upstream: u, Model: modelFake})
	_, goodKey := e.AddKey("k", g)

	// 无效 Key：401。
	r := e.Responses("sk-wrong", "coding-test", false, nil)
	e.wants(r, http.StatusUnauthorized, "无效 Key")
	if code := wantResponsesError(t, r); code != "invalid_api_key" {
		t.Errorf("错误码不对：%q", code)
	}
	if call := e.lastDetail(); call.Outcome != model.OutcomeRejectedAuth || call.HTTPStatus != 401 ||
		call.InboundProtocol != model.ProtocolResponses {
		t.Errorf("调用记录不对：%+v", call)
	}
	// 模型不存在：404。
	r = e.Responses(goodKey, "no-such-model", false, nil)
	e.wants(r, http.StatusNotFound, "模型不存在")
	if code := wantResponsesError(t, r); code != "model_not_found" {
		t.Errorf("错误码不对：%q", code)
	}
	if call := e.lastDetail(); call.Outcome != model.OutcomeRejectedModel || call.HTTPStatus != 404 {
		t.Errorf("调用记录不对：%+v", call)
	}
	// 对外 Key 的阈值：429，带三个可重试提示的响应头。
	kid := keyID(e, goodKey)
	e.AddThreshold(onKey(kid, "1 小时 2 次", model.WindowFixed, model.HourMS, 2))
	for i := 0; i < 2; i++ {
		e.wants(e.Responses(goodKey, "coding-test", false, nil), http.StatusOK, "额度内的调用")
	}
	r = e.Responses(goodKey, "coding-test", false, nil)
	body := e.wants(r, http.StatusTooManyRequests, "Key 阈值")
	if code := wantResponsesError(t, r); code != "threshold_exceeded" || !strings.Contains(body, "1 小时 2 次") {
		t.Errorf("阈值拒绝的响应应说明命中的阈值：%s", r.Body)
	}
	if retryAfter(r) == "" || r.Header.Get("X-Tgw-Reason") != "threshold" || r.Header.Get("X-Tgw-Reset-At") == "" {
		t.Errorf("429 应带三个可重试提示的响应头：%v", r.Header)
	}
	if r.Header.Get("x-should-retry") != "" {
		t.Error("达到阈值是可重试的，不应带 x-should-retry: false")
	}
	if f.Requests() != 2 {
		t.Errorf("被阈值拒绝的调用不应请求上游，上游收到 %d 个请求", f.Requests())
	}
	if call := e.lastDetail(); call.Outcome != model.OutcomeRejectedThreshold || call.HTTPStatus != 429 || len(call.Attempts) != 0 {
		t.Errorf("应记为被阈值拒绝：%+v", call)
	}
	// 组内无可用成员：503，同样带三个响应头。换一个没有阈值的 Key——上面那个已经用满额度了。
	f.Set(fakeupstream.ModeStatus500)
	_, key2 := e.AddKey("k2", g)
	e.until("唯一的成员下架", 12, func() bool {
		e.wants(e.Responses(key2, "coding-test", false, nil), http.StatusBadGateway, "成员故障")
		return e.Runtime(u).AutoState == model.AutoEjected
	})
	r = e.Responses(key2, "coding-test", false, nil)
	body = e.wants(r, http.StatusServiceUnavailable, "无可用成员")
	if code := wantResponsesError(t, r); code != "no_upstream_available" || !strings.Contains(body, "暂无可用上游") {
		t.Errorf("503 的响应不对：%s", r.Body)
	}
	if retryAfter(r) == "" || r.Header.Get("X-Tgw-Reason") != "no_upstream" || r.Header.Get("X-Tgw-Reset-At") == "" {
		t.Errorf("503 应带三个可重试提示的响应头：%v", r.Header)
	}
	if call := e.lastDetail(); call.Outcome != model.OutcomeUnavailable || len(call.Attempts) != 0 {
		t.Errorf("应记为无可用成员：%+v", call)
	}
}

// (i) GET /v1/responses → 405，Responses 错误体。
func TestV2ResponsesMethodNotAllowed(t *testing.T) {
	e := New(t)
	r := e.Raw(http.MethodGet, "/v1/responses", "", nil, nil)
	e.wants(r, http.StatusMethodNotAllowed, "GET /v1/responses")
	if code := wantResponsesError(t, r); code != "method_not_allowed" {
		t.Errorf("错误码不对：%q", code)
	}
}

// (c) 首个内容事件之前失败 → 切换到另一个成员；调用方收到的响应完整（宪章 II）。
func TestV2ResponsesFailoverBeforeContent(t *testing.T) {
	e := New(t)
	// 一个连不上的成员 + 一个正常的成员。先选到谁由权重随机决定；选到连不上的那次应当切换。
	dead := e.AddUpstream("dead", e.DeadPort(), model.ProtocolOpenAI, modelFake)
	ok := e.Custom("ok", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(body), `"stream":true`) {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, anthropicUpstreamStream)
			return
		}
		io.WriteString(w, anthropicUpstreamResponse)
	})
	uok := e.AddUpstream("ok", ok.URL(), model.ProtocolAnthropic, modelFake)
	g := e.AddGroup("coding-test", Member{Upstream: dead, Model: modelFake, Weight: 1}, Member{Upstream: uok, Model: modelFake, Weight: 1})
	_, key := e.AddKey("k", g)

	switched := 0
	for i := 0; i < 16; i++ {
		// 每次换一个会话标识：否则第一次成功之后的会话粘滞会把后面的请求都钉在同一个成员上，
		// 再也没有机会先选到连不上的那个（responsesRequest 默认带 prompt_cache_key，那就是会话标识）。
		r := e.Raw(http.MethodPost, "/v1/responses", key,
			e.responsesRequest("coding-test", true, true, map[string]any{"prompt_cache_key": fmt.Sprintf("sess-%d", i)}), nil)
		e.wants(r, http.StatusOK, "切换成员的调用")
		events, text, done, _ := responsesEvents(t, r)
		if endsWithCompleted(t, events, done, "切换成员的调用", string(r.Body)) == nil || text != "Hello" {
			t.Fatalf("第 %d 次：切换后调用方收到的流应完整：%v %q\n%s", i, events, text, r.Body)
		}
		if strings.Contains(string(r.Body), `"event":"error"`) || strings.Contains(string(r.Body), `"type":"error"`) {
			t.Errorf("第 %d 次：切换成功的调用不应带错误帧：%s", i, r.Body)
		}
		call := e.lastDetail()
		if call.Outcome != model.OutcomeSuccess || len(call.Attempts) > 2 {
			t.Errorf("第 %d 次：调用记录不对：%+v", i, call)
		}
		if call.Switched {
			switched++
			if len(call.Attempts) != 2 || call.Attempts[0].UpstreamID != dead || call.Attempts[1].UpstreamID != uok {
				t.Errorf("第 %d 次：切换应从 dead 换到 ok：%+v", i, call.Attempts)
			}
		}
	}
	if switched == 0 {
		t.Skip("16 次里没有一次先选到连不上的成员（每次概率 1/2）；切换路径本次没有被覆盖")
	}
}

// (d) 上游在流中途断开 → 调用方收到 event: error 帧、没有 response.completed；调用记录 midstream_failure。
func TestV2ResponsesMidstreamDisconnect(t *testing.T) {
	for _, tc := range []struct {
		name   string
		proto  model.Protocol
		prefix string // 断开之前已经发出的几段
	}{
		{"OpenAI 上游", model.ProtocolOpenAI,
			"data: {\"id\":\"c\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"fake-model\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Hel\"},\"finish_reason\":null}]}\n\n"},
		{"Anthropic 上游", model.ProtocolAnthropic,
			"data: {\"type\":\"message_start\",\"message\":{\"id\":\"m\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"fake-model\",\"content\":[],\"stop_reason\":null,\"stop_sequence\":null,\"usage\":{\"input_tokens\":5,\"output_tokens\":1}}}\n\n" +
				"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
				"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Hel\"}}\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := New(t)
			hits := 0
			up := e.Custom("cut", func(w http.ResponseWriter, r *http.Request) {
				hits++
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				io.WriteString(w, tc.prefix) // 没有 [DONE] / message_stop 就结束
			})
			u := e.AddUpstream("cut", up.URL(), tc.proto, modelFake)
			g := e.AddGroup("coding-test", Member{Upstream: u, Model: modelFake})
			_, key := e.AddKey("k", g)
			r := e.Responses(key, "coding-test", true, nil)
			body := e.wants(r, http.StatusOK, "流中途断开")
			if n := strings.Count(body, "event: error\n"); n != 1 {
				t.Errorf("应恰好有一帧 event: error，得到 %d 帧：%q", n, body)
			}
			if lastEvent(body) != "error" {
				t.Errorf("流应以错误帧结束：%q", body)
			}
			if !strings.Contains(body, `"type":"error"`) || !strings.Contains(body, `"code":"server_error"`) || !strings.Contains(body, `"param":null`) {
				t.Errorf("错误帧的形状不对（契约 4.3）：%q", body)
			}
			if strings.Contains(body, "response.completed") || strings.Contains(body, "[DONE]") || strings.Contains(body, "message_stop") {
				t.Errorf("不完整的流不应带任何结束事件：%q", body)
			}
			if hits != 1 {
				t.Errorf("已输出到一半的流不应重放，上游应只收到 1 个请求，得到 %d", hits)
			}
			if call := e.lastDetail(); call.Outcome != model.OutcomeMidstreamFailure || call.HTTPStatus != 200 ||
				call.ErrorCode != "midstream_failure" || len(call.Attempts) != 1 || call.Attempts[0].Outcome != model.AttemptMidstreamFailure {
				t.Errorf("应记为流中途失败：%+v", call)
			}
		})
	}
}

// (e) 上游在流里报错：还没输出时切换到另一个成员；已经输出时同 (d)。
func TestV2ResponsesInbandError(t *testing.T) {
	// Anthropic 的 event: error 与 OpenAI 的 data: {"error":…} 各测一遍「未提交 → 切换」。
	for _, tc := range []struct {
		name   string
		proto  model.Protocol
		stream string
	}{
		{"Anthropic 流内错误", model.ProtocolAnthropic,
			"event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}\n\n"},
		{"OpenAI 流内错误", model.ProtocolOpenAI,
			"data: {\"error\":{\"message\":\"boom\",\"type\":\"server_error\",\"code\":\"server_error\"}}\n\n"},
	} {
		t.Run(tc.name+"，未提交时切换", func(t *testing.T) {
			e := New(t)
			bad := e.Custom("bad", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, tc.stream)
			})
			ubad := e.AddUpstream("bad", bad.URL(), tc.proto, modelFake)
			good := e.Custom("good", func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "application/json")
				if strings.Contains(string(body), `"stream":true`) {
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, openAIUpstreamStream)
					return
				}
				io.WriteString(w, openAIUpstreamResponse)
			})
			ugood := e.AddUpstream("good", good.URL(), model.ProtocolOpenAI, modelFake)
			g := e.AddGroup("coding-test", Member{Upstream: ubad, Model: modelFake}, Member{Upstream: ugood, Model: modelFake})
			_, key := e.AddKey("k", g)
			for i := 0; i < 12; i++ {
				r := e.Responses(key, "coding-test", true, nil)
				e.wants(r, http.StatusOK, "流内错误后切换")
				events, _, done, _ := responsesEvents(t, r)
				if endsWithCompleted(t, events, done, "流内错误后切换", string(r.Body)) == nil {
					t.Fatalf("第 %d 次：应拿到完整的响应：%v\n%s", i, events, r.Body)
				}
				for _, ev := range events {
					if ev == "error" {
						t.Errorf("第 %d 次：切换成功的流里不应有错误事件：%v", i, events)
					}
				}
				if call := e.lastDetail(); call.Outcome != model.OutcomeSuccess {
					t.Errorf("第 %d 次：调用记录不对：%+v", i, call)
				}
			}
		})
	}
	// 已提交：同 (d)。
	e := New(t)
	up := e.Custom("late", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w,
			"data: {\"type\":\"message_start\",\"message\":{\"id\":\"m\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"fake-model\",\"content\":[],\"stop_reason\":null,\"stop_sequence\":null,\"usage\":{\"input_tokens\":5,\"output_tokens\":1}}}\n\n"+
				"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"+
				"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Hi\"}}\n\n"+
				"event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}\n\n")
	})
	u := e.AddUpstream("late", up.URL(), model.ProtocolAnthropic, modelFake)
	g := e.AddGroup("coding-test", Member{Upstream: u, Model: modelFake})
	_, key := e.AddKey("k", g)
	r := e.Responses(key, "coding-test", true, nil)
	body := e.wants(r, http.StatusOK, "已提交后的流内错误")
	if lastEvent(body) != "error" || strings.Contains(body, "response.completed") {
		t.Errorf("应以错误帧结束且没有 response.completed：%q", body)
	}
	if call := e.lastDetail(); call.Outcome != model.OutcomeMidstreamFailure {
		t.Errorf("应记为流中途失败：%+v", call)
	}
}

// (f) OpenAI 上游拒绝 stream_options → 去掉它重发成功；第二个请求体是**转换后的请求减去 stream_options**，
// 不是用入站请求体重新构造的（守住 forward.go 那处隐患）。
func TestV2ResponsesStreamOptionsRetry(t *testing.T) {
	e := New(t)
	rc := &recorder{reply: func(n int, body string, w http.ResponseWriter) {
		if n == 0 {
			if !strings.Contains(body, `"stream_options"`) {
				t.Errorf("第一个请求应当带 stream_options（网关注入了 include_usage）：%s", body)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, rejectStreamOptions)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, openAIUpstreamStream)
	}}
	up := e.Custom("o", rc.ServeHTTP)
	u := e.AddUpstream("o", up.URL(), model.ProtocolOpenAI, modelFake)
	g := e.AddGroup("coding-test", Member{Upstream: u, Model: modelFake})
	_, key := e.AddKey("k", g)
	r := e.Responses(key, "coding-test", true, nil)
	body := e.wants(r, http.StatusOK, "拒绝 stream_options 后重试")
	events, text, done, _ := responsesEvents(t, r)
	if endsWithCompleted(t, events, done, "拒绝 stream_options 后重试", body) == nil || text != "Hello!" {
		t.Fatalf("重试后应成功：%v %q\n%s", events, text, body)
	}
	got := rc.requests()
	if len(got) != 2 {
		t.Fatalf("上游应收到 2 个请求，得到 %d", len(got))
	}
	var first, second map[string]json.RawMessage
	if json.Unmarshal([]byte(got[0]), &first) != nil || json.Unmarshal([]byte(got[1]), &second) != nil {
		t.Fatalf("发往上游的请求应是 JSON 对象：%s / %s", got[0], got[1])
	}
	if _, present := second["stream_options"]; present {
		t.Errorf("第二个请求不应带 stream_options：%s", got[1])
	}
	// 关键：第二个请求是转换后的形状（messages），不是入站的形状（input）。
	if _, present := second["messages"]; !present {
		t.Errorf("第二个请求应当保留转换结果（messages）：%s", got[1])
	}
	if _, present := second["input"]; present {
		t.Errorf("第二个请求退回了入站请求体的形状（input）——转换结果丢了：%s", got[1])
	}
	// 除了 stream_options，两个请求的其他字段相同。
	delete(first, "stream_options")
	a, _ := json.Marshal(first)
	b, _ := json.Marshal(second)
	if string(a) != string(b) {
		t.Errorf("第二个请求应当等于第一个请求减去 stream_options：\n%s\n%s", a, b)
	}
	if call := e.lastDetail(); call.Outcome != model.OutcomeSuccess || len(call.Attempts) != 1 {
		t.Errorf("重试同一次尝试内完成，调用记录应只有一次尝试且成功：%+v", call)
	}
}

// rejectStreamOptions 是上游拒绝 stream_options 时的 400 响应体（OpenAI 的错误体形状）。
const rejectStreamOptions = `{"error":{"message":"Unrecognized request argument supplied: stream_options","type":"invalid_request_error","param":null,"code":null}}`

// (f2) 同协议直通**不重发**：v0.1 契约（gateway-api.md 第 5 节）约定「上游不支持该选项（返回 400）时，TGW 不再重试，
// 用量记为空」。请求体是调用方自己的，400 原样返回。跨协议才重发（上一个用例）。
func TestV2StreamOptionsRetrySameProtocolKept(t *testing.T) {
	e := New(t)
	rc := &recorder{reply: func(n int, body string, w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, rejectStreamOptions)
	}}
	up := e.Custom("o", rc.ServeHTTP)
	u := e.AddUpstream("o", up.URL(), model.ProtocolOpenAI, modelFake)
	g := e.AddGroup("coding-test", Member{Upstream: u, Model: modelFake})
	_, key := e.AddKey("k", g)
	// OpenAI 入站、OpenAI 上游：同协议直通。调用方没有要用量，网关注入了 include_usage。
	r := e.Raw(http.MethodPost, "/v1/chat/completions", key, e.json(map[string]any{
		"model": "coding-test", "stream": true,
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	}), nil)
	e.wants(r, http.StatusBadRequest, "同协议直通时 400 原样返回")
	if len(rc.requests()) != 1 {
		t.Errorf("同协议直通不应重发，上游应只收到 1 个请求，得到 %d：%s", len(rc.requests()), rc.requests())
	}
	if !strings.Contains(string(r.Body), rejectStreamOptions) {
		t.Errorf("同协议直通时上游的错误体应原样返回：%s", r.Body)
	}
	if call := e.lastDetail(); call.Outcome != model.OutcomeCallerError || call.HTTPStatus != 400 ||
		len(call.Attempts) != 1 || call.Converted {
		t.Errorf("应记为调用方错误：%+v", call)
	}
}

// (f3) 跨协议重发后又被拒（这次文案里没有 stream_options）→ 不再重发，按 4.2 改写成 400 返回。
func TestV2ResponsesStreamOptionsRetryGivesUp(t *testing.T) {
	e := New(t)
	rc := &recorder{reply: func(n int, body string, w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		if n == 0 {
			io.WriteString(w, rejectStreamOptions)
			return
		}
		io.WriteString(w, `{"error":{"message":"max_tokens is too large","type":"invalid_request_error","param":"max_tokens","code":null}}`)
	}}
	up := e.Custom("o", rc.ServeHTTP)
	u := e.AddUpstream("o", up.URL(), model.ProtocolOpenAI, modelFake)
	g := e.AddGroup("coding-test", Member{Upstream: u, Model: modelFake})
	_, key := e.AddKey("k", g)
	r := e.Responses(key, "coding-test", true, nil)
	e.wants(r, http.StatusBadRequest, "重发后仍被拒")
	if len(rc.requests()) != 2 {
		t.Errorf("只应重发一次，上游应收到 2 个请求，得到 %d", len(rc.requests()))
	}
	if code := wantResponsesError(t, r); code != "invalid_request" {
		t.Errorf("错误码不对：%q", code)
	}
	// 保留的是**第二次**那个上游的错误文案，不是第一次的。
	if !strings.Contains(string(r.Body), "max_tokens is too large") || strings.Contains(string(r.Body), "stream_options") {
		t.Errorf("应保留最后一次上游的错误文案：%s", r.Body)
	}
	if call := e.lastDetail(); call.Outcome != model.OutcomeCallerError || call.HTTPStatus != 400 ||
		len(call.Attempts) != 1 || !call.Converted || call.Switched {
		t.Errorf("应记为调用方错误；重发算同一次尝试，不算切换成员：%+v", call)
	}
}

// (g) 会话粘滞：带 session-id 请求头的连续请求落到同一个成员；只带 prompt_cache_key 的也一样。
func TestV2ResponsesSessionAffinity(t *testing.T) {
	for _, tc := range []struct {
		name string
		hdr  map[string]string
	}{
		{"session-id 请求头", map[string]string{"session-id": "sess-1"}},
		{"prompt_cache_key", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := New(t)
			var aHits, bHits int
			serve := func(counter *int) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					*counter++
					w.Header().Set("Content-Type", "application/json")
					io.WriteString(w, openAIUpstreamResponse)
				}
			}
			a := e.Custom("a", serve(&aHits))
			b := e.Custom("b", serve(&bHits))
			ua := e.AddUpstream("a", a.URL(), model.ProtocolOpenAI, modelFake)
			ub := e.AddUpstream("b", b.URL(), model.ProtocolOpenAI, modelFake)
			g := e.AddGroup("coding-test", Member{Upstream: ua, Model: modelFake}, Member{Upstream: ub, Model: modelFake})
			_, key := e.AddKey("k", g)

			// 先用不同的会话把两个成员都「占」一遍，保证之后第一次请求落在哪里都有另一半可选。
			e.wants(e.Raw(http.MethodPost, "/v1/responses", key, e.responsesRequest("coding-test", false, true, map[string]any{"prompt_cache_key": "warm-a"}), map[string]string{"session-id": "warm-a"}), http.StatusOK, "预热")
			e.wants(e.Raw(http.MethodPost, "/v1/responses", key, e.responsesRequest("coding-test", false, true, map[string]any{"prompt_cache_key": "warm-b"}), map[string]string{"session-id": "warm-b"}), http.StatusOK, "预热")
			if aHits+bHits != 2 || aHits == bHits {
				t.Skipf("两次预热落在了同一个成员上（a=%d b=%d），这次运行没法可靠地验证粘滞", aHits, bHits)
			}

			first := func() int64 {
				r := e.Raw(http.MethodPost, "/v1/responses", key, e.responsesRequest("coding-test", false, true, nil), tc.hdr)
				e.wants(r, http.StatusOK, "粘滞的调用")
				return e.lastDetail().Attempts[0].UpstreamID
			}
			want := first()
			for i := 0; i < 10; i++ {
				if got := first(); got != want {
					t.Fatalf("同一个会话的第 %d 次请求落到了上游 %d，第一次是 %d", i+2, got, want)
				}
			}
			// 换一个会话标识也能正常调用（落点随机，不在这里断言它去了哪个成员）。
			// 请求头优先于 prompt_cache_key，所以 session-id 的情形下请求头也要换。
			otherHdr := map[string]string{}
			for k, v := range tc.hdr {
				otherHdr[k] = v + "-other"
			}
			e.wants(e.Raw(http.MethodPost, "/v1/responses", key,
				e.responsesRequest("coding-test", false, true, map[string]any{"prompt_cache_key": "other-session"}), otherHdr), http.StatusOK, "另一个会话")
		})
	}
}

// (h) X-TGW-Task-Run 请求头被读进调用记录：调度器靠它把一次执行里的调用归到那次执行上。
// 三个入站端点的对照用例在 v2_taskrun_test.go 的 TestV2TaskRunHeaderRecorded；这一条只看 Responses 入站的
// 流式调用，因为 agent 的调用几乎都是流式的，请求头要在流开始之前就被读走。
func TestV2ResponsesTaskRunHeader(t *testing.T) {
	e := New(t)
	u := e.AddUpstream("u", e.FakeUpstream("u", fakeupstream.ProtoOpenAI).URL(), model.ProtocolOpenAI, modelFake)
	g := e.AddGroup("coding-test", Member{Upstream: u, Model: modelFake})
	_, key := e.AddKey("k", g)

	r := e.Responses(key, "coding-test", true, map[string]string{"X-TGW-Task-Run": "run-resp-1"})
	if body := e.wants(r, http.StatusOK, "带执行标识的流式调用"); lastEvent(body) != "response.completed" {
		t.Errorf("流应以 response.completed 结束：%s", body)
	}
	call := e.lastDetail()
	if call.TaskRunID == nil || *call.TaskRunID != "run-resp-1" {
		t.Errorf("调用记录应记下 task_run_id=run-resp-1，得到 %v", call.TaskRunID)
	}
	if call.InboundProtocol != model.ProtocolResponses || call.Outcome != model.OutcomeSuccess {
		t.Errorf("调用记录不对：%+v", call)
	}
	// 请求头属于调用，不属于某一次尝试：换成员重试时不重复记。
	if len(call.Attempts) == 0 {
		t.Errorf("调用记录应带尝试记录：%+v", call)
	}
}

// TestV2ResponsesNoCredentialLeak 对应宪章原则 I 与 FR-053～FR-056：上游凭据与对外 Key 的明文不出现在
// /v1/responses 的响应、看板接口与落盘的数据里；可用性类错误不带上游地址与上游的错误文案。
// v0.1 的 TestNoCredentialLeak 只走 /v1/chat/completions；Responses 入站的转换与错误体是另一份代码。
func TestV2ResponsesNoCredentialLeak(t *testing.T) {
	for _, tc := range []struct {
		name     string
		proto    model.Protocol
		upProto  fakeupstream.Proto
		upPath   string // 假上游的推理端点，用来取它自己的错误文案
		errField string // 该协议的错误体里文案的键
	}{
		{"OpenAI 上游", model.ProtocolOpenAI, fakeupstream.ProtoOpenAI, "/v1/chat/completions", `"message":"`},
		{"Anthropic 上游", model.ProtocolAnthropic, fakeupstream.ProtoAnthropic, "/v1/messages", `"message":"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := New(t)
			const upstreamCred = "sk-upstream-SECRET-resp-5c81e2"
			a := e.FakeUpstream("A", tc.upProto)
			// 凭据头记录器套在假上游外面：记下 TGW 发给上游的凭据。假上游自己不校验凭据，
			// 不记这一笔的话，「响应里不含 upstreamCred」查的是一个可能从没出现在进程里的串。
			credRec := &credRecorder{}
			wrapped := e.Custom("A-wrapped", func(w http.ResponseWriter, r *http.Request) {
				credRec.record(r.Header)
				a.Up.ServeHTTP(w, r)
			})
			var created struct {
				ID int64 `json:"id"`
			}
			r := e.API(http.MethodPost, "/api/upstreams", map[string]any{"name": "A", "baseUrl": wrapped.URL(),
				"protocol": tc.proto, "credential": upstreamCred, "models": []string{modelFake}})
			if r.Status != http.StatusCreated {
				t.Fatalf("新增上游失败：status=%d body=%s", r.Status, r.Body)
			}
			e.decode(r, &created)
			dead := e.AddUpstream("dead", e.DeadPort(), tc.proto, modelFake)
			g := e.AddGroup("leak", Member{Upstream: created.ID, Model: modelFake}, Member{Upstream: dead, Model: modelFake})
			kid, key := e.AddKey("k", g)

			// 先取上游自己的错误文案：成员故障时可用性类错误不应把它带给调用方。
			a.Set(fakeupstream.ModeStatus500)
			resp, err := e.Client.Post(a.URL()+tc.upPath, "application/json", strings.NewReader(`{"model":"x","messages":[]}`))
			if err != nil {
				t.Fatal(err)
			}
			vendorErr, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			vendorMsg := string(vendorErr)
			if i := strings.Index(vendorMsg, tc.errField); i >= 0 {
				rest := vendorMsg[i+len(tc.errField):]
				vendorMsg = rest[:strings.Index(rest, `"`)]
			}
			if len(vendorMsg) < 8 || vendorMsg == string(vendorErr) {
				t.Fatalf("没能从上游的错误体里取出文案：%s", vendorErr)
			}
			base := a.Requests()

			type gained struct {
				what  string
				body  string
				hdrs  []string
				valid bool // 错误体是 Responses 的形状（且读到了错误码）
			}
			var got []gained
			collect := func(r Resp, status int, what string) {
				e.wants(r, status, what)
				hs := make([]string, 0, len(r.Header))
				for k, vs := range r.Header {
					for _, v := range vs {
						hs = append(hs, k+": "+v)
					}
				}
				valid := true
				if status != http.StatusOK {
					wantResponsesError(t, r)
					valid = errorCode(string(r.Body)) != ""
				}
				got = append(got, gained{what: what, body: string(r.Body), hdrs: hs, valid: valid})
			}

			// 成员全部故障：502；下架之后无可用成员：503（流式与非流式）。
			e.until("两个成员都下架", 12, func() bool {
				collect(e.Responses(key, "leak", false, nil), http.StatusBadGateway, "成员故障")
				return e.Runtime(created.ID).AutoState == model.AutoEjected && e.Runtime(dead).AutoState == model.AutoEjected
			})
			collect(e.Responses(key, "leak", false, nil), http.StatusServiceUnavailable, "无可用成员")
			collect(e.Responses(key, "leak", true, nil), http.StatusServiceUnavailable, "无可用成员时的流式请求")

			// 冷却结束、上游恢复：额度内的两次成功，之后被阈值拒绝。
			// 被拒绝（502/503）的调用不占额度，所以这里的两次就是全部的两次。
			e.AddThreshold(onKey(kid, "1 小时 2 次", model.WindowFixed, model.HourMS, 2))
			a.Set(fakeupstream.ModeOK)
			e.Advance(40 * time.Second)
			collect(e.Responses(key, "leak", false, nil), http.StatusOK, "额度内的调用（非流式）")
			collect(e.Responses(key, "leak", true, nil), http.StatusOK, "额度内的调用（流式）")
			collect(e.Responses(key, "leak", false, nil), http.StatusTooManyRequests, "阈值拒绝")

			// 认证与请求本身的问题：401、404、400。
			collect(e.Responses("sk-tgw-wrong", "leak", false, nil), http.StatusUnauthorized, "无效的 Key")
			collect(e.Responses(key, "nope", false, nil), http.StatusNotFound, "模型不存在")
			collect(e.Raw(http.MethodPost, "/v1/responses", key, []byte("bad"), nil), http.StatusBadRequest, "请求体不合法")

			// 上游收到的凭据正是创建上游时填的那一个，而且上游从没收到过对外 Key。
			// base 是经 TGW 到达上游的请求数的起点：在这之前的那次探测是本测试直接 POST 给假上游的，不经过 TGW。
			sent := credRec.seen()
			if n := a.Requests() - base; n < 2 || int64(len(sent)) != n {
				t.Fatalf("上游收到的每个请求都应记下凭据头：经 TGW 的请求 %d 个，记录 %d 条", n, len(sent))
			}
			for i, c := range sent {
				if c != upstreamCred {
					t.Errorf("第 %d 个发往上游的请求，凭据头不是上游自己的凭据：%q", i, c)
				}
				if strings.Contains(c, key) {
					t.Errorf("第 %d 个发往上游的请求带上了对外 Key", i)
				}
			}

			if len(got) < 8 {
				t.Fatalf("应收集到至少 8 个响应，得到 %d", len(got))
			}
			for _, g := range got {
				assertNoSecret(t, g.what, g.body, upstreamCred, key)
				for _, h := range g.hdrs {
					assertNoSecret(t, g.what+" 的响应头", h, upstreamCred, key)
				}
				if strings.Contains(g.body, wrapped.URL()) || strings.Contains(g.body, "127.0.0.1:") {
					t.Errorf("%s：响应里出现了上游地址：%s", g.what, g.body)
				}
				if strings.Contains(g.body, vendorMsg) {
					t.Errorf("%s：响应里出现了上游的错误文案：%s", g.what, g.body)
				}
				if !g.valid {
					t.Errorf("%s：错误体不是 Responses 的形状：%s", g.what, g.body)
				}
			}

			// 看板接口与调用记录里没有凭据明文。
			var adminBodies []string
			for _, path := range []string{"/api/upstreams", "/api/keys", "/api/calls", "/api/events", "/api/overview",
				"/api/groups", "/api/thresholds", "/api/settings", "/api/session"} {
				adminBodies = append(adminBodies, e.wants(e.API(http.MethodGet, path, nil), http.StatusOK, path))
			}
			for _, c := range e.Calls() {
				adminBodies = append(adminBodies, string(e.json(e.detail(c))))
			}
			for i, b := range adminBodies {
				assertNoSecret(t, fmt.Sprintf("第 %d 个看板响应或调用记录", i), b, upstreamCred, key)
			}

			// 落盘的数据里没有凭据明文：数据库（含预写日志）与主密钥文件。
			files, _ := filepath.Glob(filepath.Join(e.Dir, "*"))
			if len(files) < 2 {
				t.Fatalf("数据目录里应有数据库与主密钥文件：%v", files)
			}
			for _, f := range files {
				raw, err := readFileShared(f)
				if err != nil {
					t.Fatal(err)
				}
				assertNoSecret(t, "文件 "+filepath.Base(f), string(raw), upstreamCred, key)
			}
		})
	}
}

// credRecorder 记录 TGW 发给上游的凭据：Anthropic 上游放在 x-api-key，其余放在 Authorization: Bearer。
type credRecorder struct {
	mu    sync.Mutex
	creds []string
}

func (c *credRecorder) record(h http.Header) {
	cred := strings.TrimSpace(strings.TrimPrefix(h.Get("Authorization"), "Bearer "))
	if k := h.Get("x-api-key"); k != "" {
		cred = k
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.creds = append(c.creds, cred)
}

func (c *credRecorder) seen() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.creds...)
}

// assertNoSecret 断言 text 里没有出现任何一个 secret。
func assertNoSecret(t *testing.T, what, text string, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if strings.Contains(text, s) {
			t.Errorf("%s 里出现了凭据明文", what)
		}
	}
}
