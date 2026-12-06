package fakeupstream

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// postMessages 向 /v1/messages 发请求，带上 Claude Code 实际会发的头与查询串。
func postMessages(t *testing.T, baseURL, body string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, baseURL+"/v1/messages?beta=true", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", "sk-tgw-test")
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("anthropic-beta", "interleaved-thinking-2025-05-14,claude-code-20250219")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /v1/messages 发送失败：%v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	raw, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		t.Fatalf("POST /v1/messages 读取响应失败：%v", readErr)
	}
	return resp, string(raw)
}

func TestAnthropicNonStream(t *testing.T) {
	_, srv := newTestServer(t, ProtoAnthropic)
	resp, raw := postMessages(t, srv.URL,
		`{"model":"coding-test","max_tokens":64,"system":"be brief","messages":[{"role":"user","content":"hi"}]}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("返回 %d，期望 200：%s", resp.StatusCode, raw)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type 是 %q，期望 application/json", ct)
	}
	if !strings.HasPrefix(resp.Header.Get("request-id"), "req_") {
		t.Errorf("request-id 头是 %q，期望 req_ 前缀", resp.Header.Get("request-id"))
	}

	var got anthropicMessage
	decodeJSON(t, raw, &got)
	if !strings.HasPrefix(got.ID, "msg_") {
		t.Errorf("id 是 %q，期望 msg_ 前缀", got.ID)
	}
	if got.Type != "message" || got.Role != "assistant" {
		t.Errorf("type/role 是 %q/%q，期望 message/assistant", got.Type, got.Role)
	}
	if got.Model != "coding-test" {
		t.Errorf("model 是 %q，期望回显请求里的 coding-test", got.Model)
	}
	if len(got.Content) != 1 || got.Content[0].Type != "text" || got.Content[0].Text != "hello from A" {
		t.Errorf("content 是 %+v，期望一个 text 块、内容 hello from A", got.Content)
	}
	if got.StopReason == nil || *got.StopReason != "end_turn" {
		t.Errorf("stop_reason 是 %v，期望 end_turn", got.StopReason)
	}
	if got.StopSequence != nil {
		t.Errorf("stop_sequence 是 %v，期望 null", *got.StopSequence)
	}
	assertAnthropicUsage(t, got.Usage, true)
}

func assertAnthropicUsage(t *testing.T, u anthropicUsage, withOutput bool) {
	t.Helper()
	if u.InputTokens <= 0 {
		t.Errorf("input_tokens 是 %d，期望大于 0", u.InputTokens)
	}
	if withOutput && u.OutputTokens <= 0 {
		t.Errorf("output_tokens 是 %d，期望大于 0", u.OutputTokens)
	}
}

// eventTypes 返回流里各事件的名字。
func eventTypes(events []sseEvent) []string {
	types := make([]string, 0, len(events))
	for _, e := range events {
		types = append(types, e.event)
	}
	return types
}

func decodeAnthropicEvent(t *testing.T, e sseEvent) anthropicEvent {
	t.Helper()
	var ev anthropicEvent
	decodeJSON(t, e.data, &ev)
	if ev.Type != e.event {
		t.Errorf("event 行是 %q 但 data.type 是 %q", e.event, ev.Type)
	}
	return ev
}

func TestAnthropicStream(t *testing.T) {
	_, srv := newTestServer(t, ProtoAnthropic)
	resp, raw := postMessages(t, srv.URL, `{"model":"coding-test","max_tokens":64,"stream":true,"messages":[]}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("返回 %d，期望 200：%s", resp.StatusCode, raw)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("Content-Type 是 %q，期望 text/event-stream", ct)
	}

	events := parseSSE(t, raw)
	types := eventTypes(events)
	n := len(types)
	if n < 8 {
		t.Fatalf("只有 %d 个事件，流太短：\n%s", n, raw)
	}
	wantHead := []string{"message_start", "content_block_start", "ping"}
	wantTail := []string{"content_block_stop", "message_delta", "message_stop"}
	if got := strings.Join(types[:3], ","); got != strings.Join(wantHead, ",") {
		t.Errorf("前三个事件是 %s，期望 %s", got, strings.Join(wantHead, ","))
	}
	if got := strings.Join(types[n-3:], ","); got != strings.Join(wantTail, ",") {
		t.Errorf("最后三个事件是 %s，期望 %s", got, strings.Join(wantTail, ","))
	}
	for _, typ := range types[3 : n-3] {
		if typ != "content_block_delta" {
			t.Errorf("中间出现非内容事件 %q：%v", typ, types)
		}
	}

	// ping 夹在 content_block_start 与第一个 content_block_delta 之间，即内容事件之间。
	if types[2] != "ping" || types[3] != "content_block_delta" {
		t.Errorf("ping 的位置不对：%v", types)
	}

	// 输入用量在 message_start 里。
	start := decodeAnthropicEvent(t, events[0])
	if start.Message == nil || start.Message.Role != "assistant" || len(start.Message.Content) != 0 {
		t.Errorf("message_start 的 message 是 %+v，期望 assistant 且 content 为空", start.Message)
	} else {
		assertAnthropicUsage(t, start.Message.Usage, false)
		if start.Message.StopReason != nil {
			t.Errorf("message_start 的 stop_reason 是 %v，期望 null", *start.Message.StopReason)
		}
	}
	// 内容数据段拼出完整文本。
	if count, text := contentFrames(t, ProtoAnthropic, events); count < 2 || text != "hello from A" {
		t.Errorf("内容数据段 %d 个、文本 %q，期望至少 2 段且拼出 hello from A", count, text)
	}
	// 输出用量在 message_delta 里。
	delta := decodeAnthropicEvent(t, events[n-2])
	if delta.Usage == nil {
		t.Fatal("message_delta 里没有 usage")
	}
	assertAnthropicUsage(t, *delta.Usage, true)
	var sd anthropicStopDelta
	remarshal(t, delta.Delta, &sd)
	if sd.StopReason != "end_turn" {
		t.Errorf("message_delta 的 stop_reason 是 %q，期望 end_turn", sd.StopReason)
	}
	// message_stop 只有 type。
	if raw := events[n-1].data; raw != `{"type":"message_stop"}` {
		t.Errorf("message_stop 的 data 是 %s", raw)
	}
}

func remarshal(t *testing.T, in any, out any) {
	t.Helper()
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("序列化失败：%v", err)
	}
	decodeJSON(t, string(b), out)
}
