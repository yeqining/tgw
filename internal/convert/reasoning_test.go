package convert

import (
	"encoding/json"
	"testing"

	"tgw/internal/model"
)

// assistantHistory 构造一条「用户提问 → assistant 思考 + 调工具 → 工具结果」的 Anthropic 请求。
// withThinking 决定 assistant 消息里有没有 thinking 块；signature 为空（我们转出去的响应没有签名）。
func assistantHistory(withThinking bool, thinking string, signature string) string {
	think := ""
	if withThinking {
		think = `{"type":"thinking","thinking":` + mustJSON(thinking) +
			`, "signature":` + mustJSON(signature) + `},`
	}
	return `{"model":"HIGH_M","max_tokens":1024,"stream":false,` +
		`"thinking":{"type":"enabled","budget_tokens":2048},"messages":[` +
		`{"role":"user","content":"read a.txt"},` +
		`{"role":"assistant","content":[` + think +
		`{"type":"text","text":"calling tool"},` +
		`{"type":"tool_use","id":"toolu_01","name":"read_file","input":{"path":"a.txt"}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_01","content":"file body"}]}],` +
		`"tools":[{"name":"read_file","description":"read","input_schema":{"type":"object","properties":{"path":{"type":"string"}}}}]}`
}

func mustJSON(s string) string { b, _ := json.Marshal(s); return string(b) }

func convertedMessages(t *testing.T, body string) []map[string]any {
	t.Helper()
	out := Request(model.ProtocolAnthropic, model.ProtocolOpenAI, "glm-5.4", []byte(body), false)
	var got struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("转换结果不是合法 JSON：%v\n%s", err, out)
	}
	return got.Messages
}

// TestReasoningContentPassedBack 是 2026-12-23 报错的回归：Anthropic 入站转 OpenAI 上游时，
// assistant 消息的 thinking 文本要以 reasoning_content 回传给上游（思考模式的 GLM 缺它会 400）。
func TestReasoningContentPassedBack(t *testing.T) {
	msgs := convertedMessages(t, assistantHistory(true, "先看看文件长度", ""))
	var assistant map[string]any
	for _, m := range msgs {
		if m["role"] == "assistant" {
			assistant = m
		}
	}
	if assistant == nil {
		t.Fatalf("转换结果里没有 assistant 消息：%+v", msgs)
	}
	if got, _ := assistant["reasoning_content"].(string); got != "先看看文件长度" {
		t.Errorf("assistant 的 reasoning_content = %v，想要 thinking 文本", assistant["reasoning_content"])
	}
	if _, ok := assistant["tool_calls"]; !ok {
		t.Errorf("assistant 的 tool_calls 应保留：%v", assistant)
	}
}

// TestReasoningContentPlaceholder 固定另一边：带工具调用但拿不到 thinking 文本（例如上一轮是直通
// 到上游的 Anthropic 协议、或 thinking 为空）时，思考模式下补一个空白占位，而不是什么都不带。
func TestReasoningContentPlaceholder(t *testing.T) {
	msgs := convertedMessages(t, assistantHistory(false, "", ""))
	var assistant map[string]any
	for _, m := range msgs {
		if m["role"] == "assistant" {
			assistant = m
		}
	}
	if assistant == nil {
		t.Fatalf("转换结果里没有 assistant 消息：%+v", msgs)
	}
	if got, _ := assistant["reasoning_content"].(string); got != " " {
		t.Errorf("没有 thinking 文本时 assistant 的 reasoning_content = %v，想要一个空白占位", assistant["reasoning_content"])
	}
}

// TestReasoningContentOnlyWhenThinking 确认不做多余改动：请求没有开启思考模式时，不补占位；
// 没有 thinking 块的请求转换结果与以前一致。
func TestReasoningContentOnlyWhenThinking(t *testing.T) {
	body := `{"model":"HIGH_M","max_tokens":64,"messages":[` +
		`{"role":"user","content":"hi"},` +
		`{"role":"assistant","content":[{"type":"text","text":"hello"},` +
		`{"type":"tool_use","id":"toolu_01","name":"read_file","input":{}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_01","content":"x"}]}]}`
	msgs := convertedMessages(t, body)
	for _, m := range msgs {
		if m["role"] == "assistant" {
			if _, exists := m["reasoning_content"]; exists {
				t.Errorf("没有开启思考模式时不应补 reasoning_content：%v", m)
			}
		}
	}
}
