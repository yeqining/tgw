package convert

// T054：用两家官方 SDK 解析转换后的流与非流式响应。
//
// golden_test.go 比对的是转换结果与固定样本逐字节一致；这里回答的是另一个问题：
// **官方客户端拿到转换结果能不能正常解析并还原出内容**。字段名拼错、事件顺序颠倒、
// 分帧不合规这类问题，自家的断言看不出来，SDK 的严格解析能看出来。
//
// 输入复用 T053 的固定样本（testdata/）。两个 SDK 只在本文件里引用（tasks.md T054），
// 不进入运行时依赖。

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/packages/ssestream"
	openai "github.com/openai/openai-go"
	opensse "github.com/openai/openai-go/packages/ssestream"

	"tgw/internal/model"
)

// convertStream 跑完一份流样本的转换，并把输出按网关的方式组成完整的 SSE 响应体：
//
//   - 转换器转成 Anthropic 方向时输出的是完整的「event: …\ndata: …」帧，
//     转成 OpenAI 方向时输出的是不带前缀的裸 JSON；网关（internal/gateway/forward.go 的
//     normalizeSSE）会把后者补成「data: <json>\n\n」。这里做同样的规整。
//   - 上游的流已经带了结束事件（message_stop 或 [DONE]）就不再补；缺了才补
//     （网关 relay.ensureEnd 的收尾）。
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
	sawEnd := false
	for _, line := range lines {
		for _, out := range Stream(ctx, from, to, s.Model, s.Request, translated, []byte(line), &state) {
			item := string(out)
			if !strings.HasPrefix(item, "data:") && !strings.HasPrefix(item, "event:") &&
				!strings.HasPrefix(item, "id:") && !strings.HasPrefix(item, ":") {
				item = "data: " + item
			}
			if !strings.HasSuffix(item, "\n") {
				item += "\n"
			}
			body = append(body, item+"\n"...)
		}
	}
	marker := `"message_stop"`
	if from == model.ProtocolOpenAI {
		marker = "[DONE]"
	}
	sawEnd = strings.Contains(string(body), marker)
	if !sawEnd {
		if from == model.ProtocolAnthropic {
			body = append(body, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"...)
		} else {
			body = append(body, "data: [DONE]\n\n"...)
		}
	}
	return body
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
