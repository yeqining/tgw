package fakeupstream

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestOpenAINonStream(t *testing.T) {
	_, srv := newTestServer(t, ProtoOpenAI)
	before := time.Now().Unix()
	resp, raw := post(t, srv.URL, "/v1/chat/completions",
		`{"model":"coding-test","messages":[{"role":"user","content":"hi"}]}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("返回 %d，期望 200：%s", resp.StatusCode, raw)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type 是 %q，期望 application/json", ct)
	}

	var got openaiChunk
	decodeJSON(t, raw, &got)
	if !strings.HasPrefix(got.ID, "chatcmpl-") {
		t.Errorf("id 是 %q，期望 chatcmpl- 前缀", got.ID)
	}
	if got.Object != "chat.completion" {
		t.Errorf("object 是 %q，期望 chat.completion", got.Object)
	}
	if got.Created < before || got.Created > time.Now().Unix() {
		t.Errorf("created 是 %d，不在请求前后之间", got.Created)
	}
	if got.Model != "coding-test" {
		t.Errorf("model 是 %q，期望回显请求里的 coding-test", got.Model)
	}
	if len(got.Choices) != 1 {
		t.Fatalf("choices 有 %d 项，期望 1", len(got.Choices))
	}
	c := got.Choices[0]
	if c.Index != 0 || c.Message == nil || c.Delta != nil {
		t.Errorf("choice 形态不对：%+v", c)
	} else {
		if c.Message.Role != "assistant" || c.Message.Content != "hello from A" {
			t.Errorf("message 是 %+v，期望 assistant / hello from A", *c.Message)
		}
	}
	if c.FinishReason == nil || *c.FinishReason != "stop" {
		t.Errorf("finish_reason 是 %v，期望 stop", c.FinishReason)
	}
	assertUsage(t, got.Usage)
}

func assertUsage(t *testing.T, u *openaiUsage) {
	t.Helper()
	if u == nil {
		t.Fatal("响应里没有 usage")
	}
	if u.PromptTokens <= 0 || u.CompletionTokens <= 0 {
		t.Errorf("用量是 %+v，期望都大于 0", *u)
	}
	if u.TotalTokens != u.PromptTokens+u.CompletionTokens {
		t.Errorf("total_tokens 是 %d，期望 %d", u.TotalTokens, u.PromptTokens+u.CompletionTokens)
	}
}

// decodeOpenAIChunks 解析 [DONE] 之前的各个数据段，并核对公共字段。
func decodeOpenAIChunks(t *testing.T, events []sseEvent) []openaiChunk {
	t.Helper()
	chunks := make([]openaiChunk, 0, len(events))
	for _, e := range events {
		if e.event != "" {
			t.Errorf("OpenAI 的数据段不应带 event 行，出现 %q", e.event)
		}
		var c openaiChunk
		decodeJSON(t, e.data, &c)
		if c.Object != "chat.completion.chunk" {
			t.Errorf("object 是 %q，期望 chat.completion.chunk", c.Object)
		}
		if c.ID == "" || c.Created == 0 || c.Model != "coding-test" {
			t.Errorf("数据段公共字段不对：%s", e.data)
		}
		chunks = append(chunks, c)
	}
	return chunks
}

func TestOpenAIStream(t *testing.T) {
	_, srv := newTestServer(t, ProtoOpenAI)
	resp, raw := post(t, srv.URL, "/v1/chat/completions",
		`{"model":"coding-test","stream":true,"messages":[]}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("返回 %d，期望 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("Content-Type 是 %q，期望 text/event-stream", ct)
	}

	events := parseSSE(t, raw)
	if len(events) < 4 {
		t.Fatalf("只有 %d 个数据段，流太短：\n%s", len(events), raw)
	}
	last := events[len(events)-1]
	if last.data != "[DONE]" {
		t.Errorf("最后一个数据段是 %q，期望 [DONE]", last.data)
	}
	chunks := decodeOpenAIChunks(t, events[:len(events)-1])

	// 最后一个块带 finish_reason: "stop"，其余为 null，且没有用量数据段。
	for i, c := range chunks {
		if len(c.Choices) != 1 {
			t.Errorf("第 %d 个块的 choices 有 %d 项，期望 1", i, len(c.Choices))
			continue
		}
		wantFinish := "<nil>"
		if i == len(chunks)-1 {
			wantFinish = "stop"
		}
		if got := finishString(c.Choices[0].FinishReason); got != wantFinish {
			t.Errorf("第 %d 个块的 finish_reason 是 %s，期望 %s", i, got, wantFinish)
		}
		if c.Usage != nil {
			t.Errorf("请求没有要求用量，第 %d 个块却带了 usage", i)
		}
	}
	if n, text := contentFrames(t, ProtoOpenAI, events); n < 2 || text != "hello from A" {
		t.Errorf("内容数据段 %d 个、文本 %q，期望至少 2 段且拼出 hello from A", n, text)
	}
	if first := chunks[0].Choices[0].Delta; first == nil || first.Role != "assistant" {
		t.Errorf("第一个块的 delta 是 %v，期望带 role: assistant", first)
	}
}

func TestOpenAIStreamIncludeUsage(t *testing.T) {
	_, srv := newTestServer(t, ProtoOpenAI)
	resp, raw := post(t, srv.URL, "/v1/chat/completions",
		`{"model":"coding-test","stream":true,"stream_options":{"include_usage":true},"messages":[]}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("返回 %d，期望 200", resp.StatusCode)
	}

	events := parseSSE(t, raw)
	if events[len(events)-1].data != "[DONE]" {
		t.Fatalf("最后一段不是 [DONE]：\n%s", raw)
	}
	chunks := decodeOpenAIChunks(t, events[:len(events)-1])
	if len(chunks) < 3 {
		t.Fatalf("只有 %d 个块：\n%s", len(chunks), raw)
	}

	// 倒数第二个是结束块；最后一个只含 usage、choices 为空数组。
	finish := chunks[len(chunks)-2]
	if len(finish.Choices) != 1 || finish.Choices[0].Delta == nil || finish.Choices[0].Delta.Content != "" {
		t.Errorf("结束块的 choices 是 %+v，期望只有一个空 delta", finish.Choices)
	} else if got := finishString(finish.Choices[0].FinishReason); got != "stop" {
		t.Errorf("结束块的 finish_reason 是 %s，期望 stop", got)
	}
	usage := chunks[len(chunks)-1]
	if len(usage.Choices) != 0 {
		t.Errorf("用量数据段的 choices 是 %+v，期望空数组", usage.Choices)
	}
	assertUsage(t, usage.Usage)

	// 用量数据段的字段只有公共字段加 choices 与 usage。
	var fields map[string]json.RawMessage
	decodeJSON(t, events[len(events)-2].data, &fields)
	gotKeys := make([]string, 0, len(fields))
	for k := range fields {
		gotKeys = append(gotKeys, k)
	}
	sort.Strings(gotKeys)
	if want := "choices,created,id,model,object,usage"; strings.Join(gotKeys, ",") != want {
		t.Errorf("用量数据段的字段是 %v，期望 %s", gotKeys, want)
	}
	if string(fields["choices"]) != "[]" {
		t.Errorf("用量数据段的 choices 是 %s，期望 []", fields["choices"])
	}
}

func finishString(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}
