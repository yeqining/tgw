package convert

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"

	"tgw/internal/model"
)

const openAIRequest = `{"model":"coding-test","max_tokens":64,"messages":[` +
	`{"role":"system","content":"You are terse."},` +
	`{"role":"user","content":"Say hi."}],"stream":false}`

// TestRequestOpenAIToAnthropic 验证依赖可用：请求能从 OpenAI 格式转成 Anthropic 格式，并带上上游模型名。
func TestRequestOpenAIToAnthropic(t *testing.T) {
	out := Request(model.ProtocolOpenAI, model.ProtocolAnthropic, "glm-5.4", []byte(openAIRequest), false)
	if len(out) == 0 || !json.Valid(out) {
		t.Fatalf("转换结果不是合法 JSON：%s", out)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("解析转换结果失败：%v", err)
	}
	if got["model"] != "glm-5.4" {
		t.Errorf("model = %v，想要 glm-5.4", got["model"])
	}
	if _, ok := got["max_tokens"]; !ok {
		t.Errorf("Anthropic 请求缺少 max_tokens：%s", out)
	}
	if _, ok := got["system"]; !ok {
		t.Errorf("Anthropic 请求缺少 system：%s", out)
	}
}

// TestMaxTokensDefaults 固定转换库对输出长度的处理。Anthropic 协议要求 max_tokens，而 OpenAI 客户端常不带它：
// 转换库会补一个默认值（v8.1.15 里是 32000），并把 max_completion_tokens 换算成 max_tokens。
// 默认值由转换库决定；升级依赖后它如果变了，要同步更新 README 的「已知限制」。
func TestMaxTokensDefaults(t *testing.T) {
	convert := func(body string) map[string]any {
		out := Request(model.ProtocolOpenAI, model.ProtocolAnthropic, "m", []byte(body), false)
		var got map[string]any
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("转换结果不是合法 JSON：%v\n%s", err, out)
		}
		return got
	}

	missing := convert(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	if v, ok := missing["max_tokens"].(float64); !ok || v != 32000 {
		t.Errorf("不带 max_tokens 时转换库应补默认值 32000，得到 %v", missing["max_tokens"])
	}
	if completion := convert(`{"model":"m","max_completion_tokens":77,"messages":[{"role":"user","content":"hi"}]}`); completion["max_tokens"] != float64(77) {
		t.Errorf("max_completion_tokens 应换算成 max_tokens，得到 %v", completion["max_tokens"])
	}
	if explicit := convert(`{"model":"m","max_tokens":512,"messages":[{"role":"user","content":"hi"}]}`); explicit["max_tokens"] != float64(512) {
		t.Errorf("调用方给出的 max_tokens 应原样保留，得到 %v", explicit["max_tokens"])
	}
}

// TestKnownConversionLosses 固定转换库已知的损失（README 的「已知限制」写的是这里验证的行为）：
// OpenAI 请求转成 Anthropic 请求时 temperature 没有映射，top_p 与 stop 有；反方向的 temperature 保留。
// 升级依赖后如果这些行为变了，这个测试会失败，届时同步更新 README。
func TestKnownConversionLosses(t *testing.T) {
	toClaude := Request(model.ProtocolOpenAI, model.ProtocolAnthropic, "claude-x", []byte(`{"model":"m","max_tokens":64,`+
		`"temperature":0.5,"top_p":0.9,"stop":["END"],"messages":[{"role":"user","content":"hi"}]}`), false)
	var claude map[string]any
	if err := json.Unmarshal(toClaude, &claude); err != nil {
		t.Fatalf("转换结果不是合法 JSON：%v\n%s", err, toClaude)
	}
	if _, ok := claude["temperature"]; ok {
		t.Errorf("转换库开始映射 temperature 了（%v）：更新 README 的「已知限制」", claude["temperature"])
	}
	if claude["top_p"] != 0.9 {
		t.Errorf("top_p 应原样保留，得到 %v", claude["top_p"])
	}
	if stops, ok := claude["stop_sequences"].([]any); !ok || len(stops) != 1 || stops[0] != "END" {
		t.Errorf("stop 应转换成 stop_sequences，得到 %v", claude["stop_sequences"])
	}

	toOpenAI := Request(model.ProtocolAnthropic, model.ProtocolOpenAI, "gpt-x", []byte(`{"model":"m","max_tokens":64,"temperature":0.5,`+
		`"system":"sys","messages":[{"role":"user","content":"hi"}]}`), false)
	var openAI map[string]any
	if err := json.Unmarshal(toOpenAI, &openAI); err != nil {
		t.Fatalf("转换结果不是合法 JSON：%v\n%s", err, toOpenAI)
	}
	if openAI["temperature"] != 0.5 || openAI["max_tokens"] != float64(64) {
		t.Errorf("Anthropic → OpenAI 应保留 temperature 与 max_tokens，得到 %v / %v", openAI["temperature"], openAI["max_tokens"])
	}
}

// TestSupported 报告两个方向都有转换器。
func TestSupported(t *testing.T) {
	if !Supported(model.ProtocolOpenAI, model.ProtocolAnthropic) {
		t.Error("缺少 OpenAI → Anthropic 的转换器")
	}
	if !Supported(model.ProtocolAnthropic, model.ProtocolOpenAI) {
		t.Error("缺少 Anthropic → OpenAI 的转换器")
	}
	if Needed(model.ProtocolOpenAI, model.ProtocolOpenAI) {
		t.Error("同协议不应需要转换")
	}
	// T171：Responses 入站的两个方向（上游只有这两种协议）。
	for _, to := range []model.Protocol{model.ProtocolOpenAI, model.ProtocolAnthropic} {
		if !Supported(model.ProtocolResponses, to) {
			t.Errorf("缺少 Responses → %s 的请求转换器", to)
		}
		if !Needed(model.ProtocolResponses, to) {
			t.Errorf("Responses 入站到 %s 上游一定经过转换", to)
		}
	}
}

// TestFormatMapping 守住每个协议取值映射到转换库的格式名。
// 转换库对没有注册转换器的方向不报错（只改 model 就原样返回），所以映射漏了不会失败、只会静默转错。
func TestFormatMapping(t *testing.T) {
	cases := map[model.Protocol]sdk.Format{
		model.ProtocolOpenAI:    sdk.FormatOpenAI,
		model.ProtocolAnthropic: sdk.FormatClaude,
		model.ProtocolResponses: sdk.FormatOpenAIResponse,
	}
	for p, want := range cases {
		if got := format(p); got != want {
			t.Errorf("format(%q) = %q，应为 %q", p, got, want)
		}
	}
	// 没有转换器的方向必须被 Supported 报出来，而不是悄悄当成转换成功。
	if Supported(model.ProtocolResponses, model.ProtocolResponses) {
		t.Error("不存在 Responses 上游；这个方向不应有转换器")
	}
}

// TestStreamClaudeToOpenAI 验证流式转换：一段完整的 Anthropic 流能转成 OpenAI 的数据段。
// 转换器会累积状态，单条输入事件可能产出零到多条输出，所以按整段流断言。
func TestStreamClaudeToOpenAI(t *testing.T) {
	original := []byte(`{"model":"coding-test","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"Say hi."}]}`)
	translated := Request(model.ProtocolOpenAI, model.ProtocolAnthropic, "glm-5.4", original, true)
	events := [][]byte{
		[]byte(`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"glm-5.4","usage":{"input_tokens":5,"output_tokens":1}}}`),
		[]byte(`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
		[]byte(`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hi"}}`),
		[]byte(`data: {"type":"content_block_stop","index":0}`),
		[]byte(`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`),
		[]byte(`data: {"type":"message_stop"}`),
	}
	var state any
	var all []byte
	for _, ev := range events {
		for _, chunk := range Stream(context.Background(), model.ProtocolOpenAI, model.ProtocolAnthropic, "glm-5.4", original, translated, ev, &state) {
			all = append(all, chunk...)
			all = append(all, '\n')
		}
	}
	out := string(all)
	if !strings.Contains(out, `"choices"`) {
		t.Fatalf("流式输出里没有 OpenAI 的 choices：%q", out)
	}
	if !strings.Contains(out, `"finish_reason":"stop"`) && !strings.Contains(out, `"finish_reason": "stop"`) {
		t.Errorf("流式输出缺少 finish_reason=stop：%q", out)
	}
}

func TestStableToolPrefix(t *testing.T) {
	a := stableTools([]byte(`{"tools":[{"type":"function","function":{"name":"z","parameters":{"max":9007199254740993,"min":0}}},{"type":"function","function":{"name":"a"}}]}`))
	b := stableTools([]byte(`{"tools":[{"function":{"parameters":{"min":0,"max":9007199254740993},"name":"z"},"type":"function"},{"function":{"name":"a"},"type":"function"}]}`))
	if string(a) != string(b) || !strings.Contains(string(a), "9007199254740993") || strings.Index(string(a), `"z"`) > strings.Index(string(a), `"a"`) {
		t.Fatalf("工具顺序、数字或稳定性异常 %s %s", a, b)
	}
}
