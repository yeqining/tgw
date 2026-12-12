package convert

// T054：用两家官方 SDK 解析转换后的流与非流式响应。
//
// golden_test.go 比对的是转换结果与固定样本逐字节一致；这里回答的是另一个问题：
// **官方客户端拿到转换结果能不能正常解析并还原出内容**。字段名拼错、事件顺序颠倒、
// 分帧不合规这类问题，自家的断言看不出来，SDK 的严格解析能看出来。
//
// 输入复用 T053 的固定样本（testdata/），T168 起也用 T167 的 Responses 入站样本。
// 两个 SDK 只在本文件里引用（tasks.md T054、T168），不进入运行时依赖。

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/packages/ssestream"
	openai "github.com/openai/openai-go"
	opensse "github.com/openai/openai-go/packages/ssestream"
	"github.com/openai/openai-go/responses"

	"tgw/internal/model"
	"tgw/internal/protocol"
)

// convertStream 跑完一份流样本的转换，并把输出按网关的方式组成完整的 SSE 响应体：
//
//   - 转换器转成 Anthropic 方向时输出的是完整的「event: …\ndata: …」帧，
//     转成 OpenAI 方向时输出的是不带前缀的裸 JSON；网关（internal/gateway/forward.go 的
//     normalizeSSE）会把后者补成「data: <json>\n\n」。这里做同样的规整。
//   - 上游的流已经带了结束事件（message_stop 或 [DONE]）就不再补；缺了才补
//     （网关 relay.ensureEnd 的收尾）。**Responses 入站不补**（contracts/gateway-responses.md 4.4 节）：
//     转换器不会自己造 response.completed，网关也不替它造——凭空补一个等于告诉调用方这次响应正常结束，
//     而实际上上游的流断在哪里并不知道。
//
// 这里不复用网关的函数（它没有导出，网关也不该为测试导出内部细节），
// 所以集成测试 tests/integration/us6_convert_test.go 再用真实转发链路验证一遍。
func convertStream(ctx context.Context, s goldenSample, from, to model.Protocol) []byte {
	translated := Request(from, to, s.Model, s.Request, true)
	var lines []string
	if err := json.Unmarshal(s.Input, &lines); err != nil {
		panic("流样本的 input 应是字符串数组：" + err.Error())
	}
	var body []byte
	var state any
	for _, line := range lines {
		for _, out := range Stream(ctx, from, to, s.Model, s.Request, translated, []byte(line), &state) {
			item := string(out)
			if !strings.HasPrefix(item, "data:") && !strings.HasPrefix(item, "event:") &&
				!strings.HasPrefix(item, "id:") && !strings.HasPrefix(item, ":") {
				item = "data: " + item
			}
			// 规整成以空行结尾的帧。转换器的输出有两种形态：完整的「event: …\ndata: …\n\n」
			// 与不带前缀、不带结尾的裸 JSON。不能无条件追加换行——那样完整的帧后面会多出一个空行，
			// 空行是一个 data 为空的事件，官方 SDK 的 Responses 解析器读到它会报
			// 「unexpected end of JSON input」（T168 实测）。
			body = append(body, strings.TrimRight(item, "\n")+"\n\n"...)
		}
	}
	if from == model.ProtocolResponses {
		return body
	}
	marker := `"message_stop"`
	if from == model.ProtocolOpenAI {
		marker = "[DONE]"
	}
	if strings.Contains(string(body), marker) {
		return body
	}
	if from == model.ProtocolAnthropic {
		return append(body, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"...)
	}
	return append(body, "data: [DONE]\n\n"...)
}

// sseResponse 用一段响应体造出一个 text/event-stream 响应，供 SDK 自己的解析器读取。
func sseResponse(body []byte) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(string(body))),
	}
}

// sample 读一份 T053 的固定样本。
func sample(t *testing.T, dir, name string) goldenSample {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + dir + "/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var s goldenSample
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("样本 %s/%s 不是合法 JSON：%v", dir, name, err)
	}
	return s
}

// anthropicView 是 Anthropic 官方 SDK 把一条流累积出来的内容。
type anthropicView struct {
	text     string            // 文本块拼起来
	tools    map[string]string // 工具名 → 参数 JSON
	toolIDs  map[string]string // 工具名 → 工具调用标识
	blockTps []string          // 内容块的类型，按顺序
	stop     string
	in, out  int64
	events   []string // 流里每个事件的 type，按顺序
}

// consumeAnthropic 用 Anthropic 官方 SDK 的解析器与累积器读完一段 Anthropic 流。
func consumeAnthropic(t *testing.T, body []byte) anthropicView {
	t.Helper()
	stream := ssestream.NewStream[anthropic.MessageStreamEventUnion](ssestream.NewDecoder(sseResponse(body)), nil)
	defer stream.Close()
	v := anthropicView{tools: map[string]string{}, toolIDs: map[string]string{}}
	acc := anthropic.Message{}
	for stream.Next() {
		ev := stream.Current()
		v.events = append(v.events, ev.Type)
		if err := acc.Accumulate(ev); err != nil {
			t.Fatalf("SDK 累积事件 %q（第 %d 个）失败：%v\n响应体：\n%s", ev.Type, len(v.events), err, body)
		}
	}
	if err := stream.Err(); err != nil {
		t.Fatalf("SDK 解析流失败：%v\n响应体：\n%s", err, body)
	}
	if len(v.events) == 0 {
		t.Fatal("SDK 一个事件都没解析出来；响应体：\n" + string(body))
	}
	v.stop = string(acc.StopReason)
	v.in, v.out = acc.Usage.InputTokens, acc.Usage.OutputTokens
	for _, cb := range acc.Content {
		v.blockTps = append(v.blockTps, cb.Type)
		switch cb.Type {
		case "text":
			v.text += cb.Text
		case "tool_use":
			v.tools[cb.Name] = string(cb.Input)
			v.toolIDs[cb.Name] = cb.ID
		default:
			t.Errorf("累积出了未预期的内容块类型 %q", cb.Type)
		}
	}
	return v
}

// openaiView 是 OpenAI 官方 SDK 把一条 chunk 流拼起来的内容。
type openaiView struct {
	text     string
	roles    []string         // 出现过的 delta.role
	tools    map[int64]string // tool_call 的 index → 拼接后的 arguments
	toolIDs  map[int64]string // tool_call 的 index → id
	toolName map[int64]string // tool_call 的 index → function.name
	finishes []string
	in, out  int64
	chunks   int
	objects  map[string]bool
}

// consumeOpenAI 用 OpenAI 官方 SDK 的解析器读完一条 chat.completion.chunk 流。
func consumeOpenAI(t *testing.T, body []byte) openaiView {
	t.Helper()
	stream := opensse.NewStream[openai.ChatCompletionChunk](opensse.NewDecoder(sseResponse(body)), nil)
	defer stream.Close()
	v := openaiView{tools: map[int64]string{}, toolIDs: map[int64]string{}, toolName: map[int64]string{}, objects: map[string]bool{}}
	for stream.Next() {
		chunk := stream.Current()
		v.chunks++
		v.objects[string(chunk.Object)] = true
		if chunk.Usage.TotalTokens > 0 {
			v.in, v.out = chunk.Usage.PromptTokens, chunk.Usage.CompletionTokens
		}
		for _, c := range chunk.Choices {
			if c.Delta.Role != "" {
				v.roles = append(v.roles, c.Delta.Role)
			}
			if c.FinishReason != "" {
				v.finishes = append(v.finishes, c.FinishReason)
			}
			v.text += c.Delta.Content
			for _, tc := range c.Delta.ToolCalls {
				if tc.ID != "" {
					v.toolIDs[tc.Index] = tc.ID
				}
				if tc.Function.Name != "" {
					v.toolName[tc.Index] = tc.Function.Name
				}
				v.tools[tc.Index] += tc.Function.Arguments
			}
		}
	}
	if err := stream.Err(); err != nil {
		t.Fatalf("SDK 解析流失败：%v\n响应体：\n%s", err, body)
	}
	if v.chunks == 0 {
		t.Fatal("SDK 一个事件都没解析出来；响应体：\n" + string(body))
	}
	return v
}

// wantEvents 断言 SDK 读出的事件顺序恰好是给定的序列。
func wantEvents(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("事件顺序 = %v，想要 %v", got, want)
	}
}

// TestSDKAnthropicInbound：入站 Anthropic、上游 OpenAI，转换后的流交给 Anthropic 官方 SDK。
func TestSDKAnthropicInbound(t *testing.T) {
	ctx := context.Background()
	from, to := model.ProtocolAnthropic, model.ProtocolOpenAI

	t.Run("stream-text", func(t *testing.T) {
		v := consumeAnthropic(t, convertStream(ctx, sample(t, "claude_to_openai", "stream-text.json"), from, to))
		if v.text != "Hello!" {
			t.Errorf("累积出的文本 = %q，想要 Hello!", v.text)
		}
		if v.stop != "end_turn" {
			t.Errorf("stop_reason = %q，想要 end_turn", v.stop)
		}
		if v.in != 10 || v.out != 3 {
			t.Errorf("用量（输入/输出）= %d/%d，想要 10/3", v.in, v.out)
		}
		wantEvents(t, v.events, "message_start", "content_block_start", "content_block_delta",
			"content_block_delta", "content_block_stop", "message_delta", "message_stop")
	})

	t.Run("stream-tool-calls", func(t *testing.T) {
		v := consumeAnthropic(t, convertStream(ctx, sample(t, "claude_to_openai", "stream-tool-calls.json"), from, to))
		if v.tools["get_weather"] != `{"city":"Paris"}` {
			t.Errorf("工具 get_weather 的参数 = %q，想要 {\"city\":\"Paris\"}", v.tools["get_weather"])
		}
		if v.toolIDs["get_weather"] != "call_1" {
			t.Errorf("工具 get_weather 的标识 = %q，想要 call_1", v.toolIDs["get_weather"])
		}
		if v.stop != "tool_use" {
			t.Errorf("stop_reason = %q，想要 tool_use", v.stop)
		}
		if v.text != "" {
			t.Errorf("不该有文本内容，得到 %q", v.text)
		}
		if v.in != 20 || v.out != 18 {
			t.Errorf("用量（输入/输出）= %d/%d，想要 20/18", v.in, v.out)
		}
		wantEvents(t, v.events, "message_start", "content_block_start", "content_block_delta",
			"content_block_stop", "message_delta", "message_stop")
	})

	t.Run("response-text", func(t *testing.T) {
		s := sample(t, "claude_to_openai", "response-text.json")
		translated := Request(from, to, s.Model, s.Request, false)
		out := Response(ctx, from, to, s.Model, s.Request, translated, s.Input)
		var msg anthropic.Message
		if err := json.Unmarshal(out, &msg); err != nil {
			t.Fatalf("Anthropic SDK 无法解析非流式响应：%v\n%s", err, out)
		}
		if len(msg.Content) != 1 || msg.Content[0].Type != "text" || msg.Content[0].Text != "Hello!" {
			t.Errorf("内容不符：%+v", msg.Content)
		}
		if msg.Role != "assistant" || msg.Type != "message" || msg.StopReason != "end_turn" {
			t.Errorf("role/type/stop_reason = %q/%q/%q", msg.Role, msg.Type, msg.StopReason)
		}
		if msg.Usage.InputTokens != 12 || msg.Usage.OutputTokens != 3 {
			t.Errorf("用量（输入/输出）= %d/%d，想要 12/3", msg.Usage.InputTokens, msg.Usage.OutputTokens)
		}
	})
}

// TestSDKOpenAIInbound：入站 OpenAI、上游 Anthropic，转换后的流交给 OpenAI 官方 SDK。
func TestSDKOpenAIInbound(t *testing.T) {
	ctx := context.Background()
	from, to := model.ProtocolOpenAI, model.ProtocolAnthropic

	t.Run("stream-text", func(t *testing.T) {
		v := consumeOpenAI(t, convertStream(ctx, sample(t, "openai_to_claude", "stream-text.json"), from, to))
		if v.text != "Hello" {
			t.Errorf("拼出的文本 = %q，想要 Hello", v.text)
		}
		if strings.Join(v.finishes, ",") != "stop" {
			t.Errorf("finish_reason = %q，想要 [stop]", v.finishes)
		}
		if strings.Join(v.roles, ",") != "assistant" {
			t.Errorf("delta.role = %q，想要恰有一个 assistant", v.roles)
		}
		if v.in != 10 || v.out != 3 {
			t.Errorf("用量（输入/输出）= %d/%d，想要 10/3", v.in, v.out)
		}
		if !v.objects["chat.completion.chunk"] || len(v.objects) != 1 {
			t.Errorf("chunk.object 的取值 = %v，想要只有 chat.completion.chunk", v.objects)
		}
	})

	t.Run("stream-tool-use", func(t *testing.T) {
		v := consumeOpenAI(t, convertStream(ctx, sample(t, "openai_to_claude", "stream-tool-use.json"), from, to))
		if v.text != "Checking." {
			t.Errorf("拼出的文本 = %q，想要 Checking.", v.text)
		}
		if v.tools[0] != `{"city":"Paris"}` {
			t.Errorf("工具调用的参数 = %q，想要 {\"city\":\"Paris\"}", v.tools[0])
		}
		if v.toolIDs[0] != "toolu_9" || v.toolName[0] != "get_weather" {
			t.Errorf("工具调用的标识/名称 = %q/%q，想要 toolu_9/get_weather", v.toolIDs[0], v.toolName[0])
		}
		if strings.Join(v.finishes, ",") != "tool_calls" {
			t.Errorf("finish_reason = %q，想要 [tool_calls]", v.finishes)
		}
		if v.in != 15 || v.out != 22 {
			t.Errorf("用量（输入/输出）= %d/%d，想要 15/22", v.in, v.out)
		}
	})

	t.Run("response-text", func(t *testing.T) {
		s := sample(t, "openai_to_claude", "response-text.json")
		translated := Request(from, to, s.Model, s.Request, false)
		out := Response(ctx, from, to, s.Model, s.Request, translated, s.Input)
		var cc openai.ChatCompletion
		if err := json.Unmarshal(out, &cc); err != nil {
			t.Fatalf("OpenAI SDK 无法解析非流式响应：%v\n%s", err, out)
		}
		if len(cc.Choices) != 1 || cc.Choices[0].Message.Content != "Hello!" || cc.Choices[0].Message.Role != "assistant" {
			t.Errorf("内容不符：%+v", cc.Choices)
		}
		if cc.Object != "chat.completion" || cc.Choices[0].FinishReason != "stop" {
			t.Errorf("object/finish_reason = %q/%q", cc.Object, cc.Choices[0].FinishReason)
		}
		if cc.Usage.PromptTokens != 12 || cc.Usage.CompletionTokens != 3 {
			t.Errorf("用量（输入/输出）= %d/%d，想要 12/3", cc.Usage.PromptTokens, cc.Usage.CompletionTokens)
		}
	})
}

// TestSDKRejectsMalformedStream 是个反向对照：证明 SDK 的解析确实是严格的，
// 上面那些断言不是因为 SDK 什么都接受才通过的。少一个 message_start 就累积不了。
func TestSDKRejectsMalformedStream(t *testing.T) {
	body := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"x\"}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	stream := ssestream.NewStream[anthropic.MessageStreamEventUnion](ssestream.NewDecoder(sseResponse([]byte(body))), nil)
	defer stream.Close()
	acc := anthropic.Message{}
	var err error
	for stream.Next() {
		if err == nil {
			err = acc.Accumulate(stream.Current())
		}
	}
	if err == nil {
		t.Fatal("缺少 message_start 的流本应累积失败，却成功了——SDK 的解析不如预期严格，上面的断言价值存疑")
	}
}

// responsesView 是 OpenAI 官方 SDK 把一条 Responses 事件流读出来的内容（T168）。
type responsesView struct {
	events    []string                 // 每个事件的 type，按顺序
	text      string                   // output_text.delta 拼接
	itemText  string                   // output_item.done 里 message 的完整文本
	calls     map[string]responsesCall // function_call 的 call_id → 内容
	callIDs   []string
	usage     responses.ResponseUsage // response.completed 里的用量
	completed bool
	statuses  []string // 每个 response.* 事件里 response.status
	sequence  []int64
}

type responsesCall struct {
	name, arguments, itemID string
}

// consumeResponses 用 OpenAI 官方 SDK 的解析器读完一条 Responses 事件流。
func consumeResponses(t *testing.T, body []byte) responsesView {
	t.Helper()
	stream := opensse.NewStream[responses.ResponseStreamEventUnion](opensse.NewDecoder(sseResponse(body)), nil)
	defer stream.Close()
	v := responsesView{calls: map[string]responsesCall{}}
	for stream.Next() {
		ev := stream.Current()
		v.events = append(v.events, ev.Type)
		v.sequence = append(v.sequence, ev.SequenceNumber)
		switch ev.Type {
		case "response.created", "response.in_progress", "response.completed":
			v.statuses = append(v.statuses, string(ev.Response.Status))
		case "response.output_text.delta":
			v.text += ev.Delta.OfString
		case "response.output_item.done":
			switch item := ev.Item; item.Type {
			case "message":
				for _, part := range item.Content {
					if part.Type == "output_text" {
						v.itemText += part.Text
					}
				}
			case "function_call":
				v.calls[item.CallID] = responsesCall{name: item.Name, arguments: item.Arguments, itemID: item.ID}
				v.callIDs = append(v.callIDs, item.CallID)
			default:
				t.Errorf("output_item.done 里出现未预期的条目类型 %q", item.Type)
			}
		}
		if ev.Type == "response.completed" {
			v.completed = true
			v.usage = ev.Response.Usage
		}
	}
	if err := stream.Err(); err != nil {
		t.Fatalf("SDK 解析流失败：%v\n响应体：\n%s", err, body)
	}
	return v
}

// TestSDKResponsesInbound（T168）：入站 Responses（请求体取自 Codex），上游分别是 OpenAI 与 Anthropic，
// 转换后的事件流交给 OpenAI 官方 SDK 的 Responses 解析器。
// 样本是 T167 的固定样本；期望值与 golden 样本的 want 一致。
func TestSDKResponsesInbound(t *testing.T) {
	ctx := context.Background()
	from := model.ProtocolResponses

	for _, tc := range []struct {
		dir string
		to  model.Protocol
	}{
		{"responses_to_openai", model.ProtocolOpenAI},
		{"responses_to_claude", model.ProtocolAnthropic},
	} {
		t.Run(tc.dir+"/stream-text", func(t *testing.T) {
			v := consumeResponses(t, convertStream(ctx, sample(t, tc.dir, "stream-text.json"), from, tc.to))
			if !v.completed {
				t.Fatalf("没有走到 response.completed：%v", v.events)
			}
			if v.events[len(v.events)-1] != "response.completed" {
				t.Errorf("最后一个事件应是 response.completed：%v", v.events)
			}
			if len(v.calls) != 0 {
				t.Errorf("不该有工具调用：%+v", v.calls)
			}
			// 上游样本的文本：OpenAI 上游是 Hello!，Anthropic 上游是 Hello（两个增量 Hel + lo）。
			wantText := "Hello!"
			if tc.to == model.ProtocolAnthropic {
				wantText = "Hello"
			}
			if v.text != wantText || v.itemText != wantText {
				t.Errorf("文本不对：增量拼出 %q，条目里 %q，都想要 %q", v.text, v.itemText, wantText)
			}
			if v.usage.InputTokens == 0 || v.usage.OutputTokens == 0 || v.usage.TotalTokens == 0 {
				t.Errorf("response.completed 的 usage 不该为空：%+v", v.usage)
			}
			if strings.Join(v.statuses, ",") != "in_progress,in_progress,completed" {
				t.Errorf("response.status 序列不对：%v", v.statuses)
			}
			if v.sequence[0] != 1 || v.sequence[len(v.sequence)-1] != int64(len(v.events)) {
				t.Errorf("sequence_number 应从 1 连续到事件数：%v", v.sequence)
			}
		})
		t.Run(tc.dir+"/stream-tool-calls", func(t *testing.T) {
			v := consumeResponses(t, convertStream(ctx, sample(t, tc.dir, "stream-tool-calls.json"), from, tc.to))
			if !v.completed {
				t.Fatalf("没有走到 response.completed：%v", v.events)
			}
			if len(v.calls) != 1 {
				t.Fatalf("应恰好还原出一个 function_call：%+v", v.calls)
			}
			call := v.calls[v.callIDs[0]]
			if call.name != "get_weather" || call.arguments != `{"city":"Paris"}` {
				t.Errorf("function_call 的 name/arguments 不对：%q / %q", call.name, call.arguments)
			}
			wantID := "call_1"
			if tc.to == model.ProtocolAnthropic {
				wantID = "toolu_9"
			}
			if v.callIDs[0] != wantID || call.itemID == "" {
				t.Errorf("function_call 的 call_id / item id 不对：%q / %q，想要 call_id %s", v.callIDs[0], call.itemID, wantID)
			}
			wantText := ""
			if tc.to == model.ProtocolAnthropic {
				wantText = "Checking."
			}
			if v.text != wantText {
				t.Errorf("文本不对：%q，想要 %q", v.text, wantText)
			}
			if v.usage.InputTokens == 0 || v.usage.OutputTokens == 0 {
				t.Errorf("response.completed 的 usage 不该为空：%+v", v.usage)
			}
		})
		t.Run(tc.dir+"/response-text", func(t *testing.T) {
			s := sample(t, tc.dir, "response-text.json")
			translated := Request(from, tc.to, s.Model, s.Request, false)
			out := Response(ctx, from, tc.to, s.Model, s.Request, translated, s.Input)
			var resp responses.Response
			if err := json.Unmarshal(out, &resp); err != nil {
				t.Fatalf("OpenAI SDK 无法解析非流式响应：%v\n%s", err, out)
			}
			if len(resp.Output) != 1 || resp.Output[0].Type != "message" || len(resp.Output[0].Content) != 1 ||
				resp.Output[0].Content[0].Text != "Hello!" {
				t.Errorf("内容不符：%+v", resp.Output)
			}
			if resp.Object != "response" || resp.Status != responses.ResponseStatusCompleted {
				t.Errorf("object/status = %q/%q", resp.Object, resp.Status)
			}
			if resp.Usage.InputTokens == 0 || resp.Usage.OutputTokens == 0 {
				t.Errorf("usage 不该为空：%+v", resp.Usage)
			}
		})
	}
}

// TestSDKResponsesInboundUsage 逐个核对用量：与上游样本里的数字一致（golden 的 want 也是这么定的）。
func TestSDKResponsesInboundUsage(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		dir  string
		to   model.Protocol
		name string
		in   int64
		out  int64
	}{
		{"responses_to_openai", model.ProtocolOpenAI, "stream-text", 10, 3},
		{"responses_to_openai", model.ProtocolOpenAI, "stream-tool-calls", 20, 18},
		{"responses_to_claude", model.ProtocolAnthropic, "stream-text", 10, 3},
		{"responses_to_claude", model.ProtocolAnthropic, "stream-tool-calls", 15, 22},
	} {
		v := consumeResponses(t, convertStream(ctx, sample(t, tc.dir, tc.name+".json"), model.ProtocolResponses, tc.to))
		if v.usage.InputTokens != tc.in || v.usage.OutputTokens != tc.out || v.usage.TotalTokens != tc.in+tc.out {
			t.Errorf("%s/%s：usage = %d/%d/%d，想要 %d/%d/%d", tc.dir, tc.name,
				v.usage.InputTokens, v.usage.OutputTokens, v.usage.TotalTokens, tc.in, tc.out, tc.in+tc.out)
		}
	}
}

// TestSDKResponsesStreamErrorFrame：TGW 在流中途失败时发的错误帧（contracts/gateway-responses.md 4.3）
// 没有 `error` 这个顶层键——这一点有实际后果：openai-go 的流读取器一见顶层 `error` 键就报
// 「received error while streaming」并停止，调用方拿到的是一句含糊的话；按现在的形状，它读到一个
// type = error 的事件，调用方自己判断。改错误帧的形状前先过这一条。
func TestSDKResponsesStreamErrorFrame(t *testing.T) {
	rec := httptest.NewRecorder()
	protocol.WriteStreamError(rec, model.ProtocolResponses, "上游中断")
	frame := rec.Body.String()
	if !strings.HasSuffix(frame, "\n\n") {
		t.Fatalf("错误帧应以空行结束：%q", frame)
	}
	body := append([]byte("event: response.created\ndata: {\"type\":\"response.created\",\"sequence_number\":1,\"response\":{\"id\":\"resp_1\",\"object\":\"response\",\"created_at\":0,\"status\":\"in_progress\",\"output\":[],\"error\":null,\"model\":\"m\"}}\n\n"), frame...)
	v := consumeResponses(t, body) // consumeResponses 在 SDK 报流错误时直接 Fatal
	if v.completed {
		t.Error("错误帧之后不该有 response.completed")
	}
	want := []string{"response.created", "error"}
	if strings.Join(v.events, ",") != strings.Join(want, ",") {
		t.Errorf("事件序列 = %v，想要 %v", v.events, want)
	}
}

// streamErr 只跑一遍读取，返回 SDK 的流错误。
func streamErr(body []byte) error {
	stream := opensse.NewStream[responses.ResponseStreamEventUnion](opensse.NewDecoder(sseResponse(body)), nil)
	defer stream.Close()
	for stream.Next() {
	}
	return stream.Err()
}

// TestSDKResponsesRejectsMalformed 是反向对照，同时如实记下这个 SDK 的严格程度（T168 实测）：
//
//   - data 不是 JSON 对象 → 报错；顶层带 error 键 → 报流错误。
//   - 但它**不**校验字段类型：sequence_number 给字符串也照样解析成功。
//
// 所以「官方 SDK 能读完」只证明分帧合法、顶层结构对，证明不了字段类型——那一层靠 golden 样本逐字节比对。
// 两条断言守住前两行；要是哪天 SDK 变严了，第三条会提醒我们把上面的断言也加严。
func TestSDKResponsesRejectsMalformed(t *testing.T) {
	if err := streamErr([]byte("event: response.output_text.delta\ndata: not-json\n\n")); err == nil {
		t.Error("data 不是 JSON 时官方 SDK 本应解析失败")
	}
	// 顶层带 error 键的帧：官方 SDK 把它当成流错误（见 TestSDKResponsesStreamErrorFrame 的说明）。
	body := "event: error\ndata: {\"error\":{\"message\":\"x\",\"type\":\"server_error\"}}\n\n"
	if err := streamErr([]byte(body)); err == nil {
		t.Error("顶层 error 键本应让官方 SDK 报流错误")
	}
	body = "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"sequence_number\":\"5\",\"item_id\":\"m\",\"output_index\":0,\"content_index\":0,\"delta\":\"x\",\"logprobs\":[]}\n\n"
	if err := streamErr([]byte(body)); err != nil {
		t.Logf("官方 SDK 现在会拒绝类型错误的字段了（%v）——可以把上面 TestSDKResponsesInbound 的断言加严", err)
	}
}
