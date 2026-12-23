package integration

// 2026-12-23 的两项修改经真实转发链路的验证（规格 FR-011、FR-045、FR-052）：
// ① Anthropic 入站转 OpenAI 上游时，assistant 历史里的 thinking 文本要作为 reasoning_content 回传；
// ② 调用记录里每次尝试要带上游模型与错误摘要。

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"tgw/internal/model"
)

// TestAnthropicInboundPassesReasoningBack：上游在思考模式下缺 reasoning_content 会 400（2026-12-23 的报错）。
// 这里用自定义上游截获 TGW 发往上游的请求体，确认 assistant 消息带上了 reasoning_content。
func TestAnthropicInboundPassesReasoningBack(t *testing.T) {
	e := New(t)
	var gotBody string
	up := e.Custom("thinking-upstream", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"fake-model",`+
			`"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],`+
			`"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	})
	uo := e.AddUpstream("thinking-upstream", up.URL(), model.ProtocolOpenAI, modelFake)
	g := e.AddGroup("m", Member{Upstream: uo, Model: modelFake})
	_, key := e.AddKey("k", g)
	body := e.json(map[string]any{
		"model": "m", "max_tokens": 128, "stream": false,
		"thinking": map[string]any{"type": "enabled", "budget_tokens": 2048},
		"messages": []any{
			map[string]any{"role": "user", "content": "read a.txt"},
			map[string]any{"role": "assistant", "content": []any{
				map[string]any{"type": "thinking", "thinking": "先看看文件", "signature": ""},
				map[string]any{"type": "tool_use", "id": "toolu_01", "name": "read_file", "input": map[string]any{"path": "a.txt"}},
			}},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "toolu_01", "content": "file body"},
			}},
		},
	})
	r := e.Raw(http.MethodPost, "/v1/messages?beta=true", key, body, map[string]string{"anthropic-version": "2023-06-01"})
	if r.Status != http.StatusOK {
		t.Fatalf("调用应成功：status=%d body=%s", r.Status, r.Body)
	}
	var sent struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal([]byte(gotBody), &sent); err != nil {
		t.Fatalf("发往上游的请求不是合法 JSON：%v\n%s", err, gotBody)
	}
	var assistant map[string]any
	for _, m := range sent.Messages {
		if m["role"] == "assistant" {
			assistant = m
		}
	}
	if assistant == nil {
		t.Fatalf("发往上游的请求里没有 assistant 消息：%s", gotBody)
	}
	if rc, _ := assistant["reasoning_content"].(string); rc != "先看看文件" {
		t.Errorf("assistant 的 reasoning_content = %v，想要 thinking 文本；上游看到的请求：%s", assistant["reasoning_content"], gotBody)
	}
}

// TestCallRecordCarriesUpstreamModelAndHint：每次尝试带上游模型与错误摘要；调用级的错误摘要取最后
// 那次尝试的摘要（上游以 400 拒绝时摘要就是上游文案）。探测尝试也带上游模型。
func TestCallRecordCarriesUpstreamModelAndHint(t *testing.T) {
	e := New(t)
	const upstreamHint = "The reasoning_content in the thinking mode must be passed back to the API"
	up := e.Custom("bad", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"message":"`+upstreamHint+`","type":"invalid_request_error"}}`)
	})
	uo := e.AddUpstream("bad", up.URL(), model.ProtocolOpenAI, "glm-5.4")
	g := e.AddGroup("m", Member{Upstream: uo, Model: "glm-5.4"})
	_, key := e.AddKey("k", g)
	r := e.Raw(http.MethodPost, "/v1/messages?beta=true", key, e.json(map[string]any{
		"model": "m", "max_tokens": 32, "stream": false,
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	}), map[string]string{"anthropic-version": "2023-06-01"})
	if r.Status != http.StatusBadRequest {
		t.Fatalf("上游拒绝应返回 400：status=%d body=%s", r.Status, r.Body)
	}
	call := e.lastDetail()
	if len(call.Attempts) != 1 {
		t.Fatalf("应有 1 次尝试：%+v", call.Attempts)
	}
	at := call.Attempts[0]
	if at.UpstreamModel != "glm-5.4" {
		t.Errorf("尝试的上游模型 = %q，想要 glm-5.4", at.UpstreamModel)
	}
	if !strings.Contains(at.ErrorHint, "reasoning_content") {
		t.Errorf("尝试的错误摘要应保留上游文案，得到 %q", at.ErrorHint)
	}
	if !strings.Contains(call.ErrorHint, "reasoning_content") {
		t.Errorf("调用的错误摘要应保留上游文案，得到 %q", call.ErrorHint)
	}
}

// TestOpenAIInboundReplaysReasoningContent：OpenAI 入站、同协议直通时，思考模式的上游以「缺少
// reasoning_content」返回 400：TGW 补占位重试一次并记住该上游模型，之后的请求主动补（规格 FR-010 补充）。
func TestOpenAIInboundReplaysReasoningContent(t *testing.T) {
	e := New(t)
	var mu sync.Mutex
	var bodies []string
	up := e.Custom("thinking", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		mu.Unlock()
		var req struct {
			Messages []map[string]any `json:"messages"`
		}
		_ = json.Unmarshal(raw, &req)
		for _, m := range req.Messages {
			if m["role"] != "assistant" {
				continue
			}
			if tc, ok := m["tool_calls"]; ok && tc != nil {
				if rc, _ := m["reasoning_content"].(string); rc == "" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					io.WriteString(w, `{"error":{"message":"The `+"`reasoning_content`"+` in the thinking mode must be passed back to the API.","type":"invalid_request_error"}}`)
					return
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"deepseek-v4.1-flash-1214",`+
			`"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],`+
			`"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	})
	uo := e.AddUpstream("thinking", up.URL(), model.ProtocolOpenAI, "deepseek-v4.1-flash-1214")
	g := e.AddGroup("m", Member{Upstream: uo, Model: "deepseek-v4.1-flash-1214"})
	_, key := e.AddKey("k", g)
	body := e.json(map[string]any{
		"model": "m", "max_tokens": 32, "stream": false,
		"messages": []any{
			map[string]any{"role": "user", "content": "read a.txt"},
			map[string]any{"role": "assistant", "content": "", "tool_calls": []any{
				map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": "read", "arguments": "{}"}},
			}},
			map[string]any{"role": "tool", "tool_call_id": "c1", "content": "file body"},
		},
	})
	call := func() Resp { return e.Raw(http.MethodPost, "/v1/chat/completions", key, body, nil) }
	if r := call(); r.Status != http.StatusOK {
		t.Fatalf("补占位重试后应成功：status=%d body=%s", r.Status, r.Body)
	}
	mu.Lock()
	n := len(bodies)
	last := bodies[n-1]
	mu.Unlock()
	if n != 2 {
		t.Errorf("第一次调用应向上游发 2 次请求（原请求 400、补占位重试），实际 %d 次", n)
	}
	if !strings.Contains(last, `"reasoning_content":" "`) {
		t.Errorf("重试请求应带 reasoning_content 占位：%s", last)
	}
	// 第二次调用：已记住该成员要求回传，第一次发往上游就带占位。
	if r := call(); r.Status != http.StatusOK {
		t.Fatalf("第二次调用应成功：status=%d body=%s", r.Status, r.Body)
	}
	mu.Lock()
	n = len(bodies)
	mu.Unlock()
	if n != 3 {
		t.Errorf("第二次调用应只向上游发 1 次请求（主动补占位，不再先 400），累计应为 3，实际 %d", n)
	}
}

// TestOpenAIInboundOther400PassesThrough：其余 400 仍按同协议透传的约定原样返回，不重试。
func TestOpenAIInboundOther400PassesThrough(t *testing.T) {
	e := New(t)
	up := e.Custom("badreq", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"message":"invalid params, unknown model","type":"invalid_request_error"}}`)
	})
	uo := e.AddUpstream("badreq", up.URL(), model.ProtocolOpenAI, "glm-5.4")
	g := e.AddGroup("m", Member{Upstream: uo, Model: "glm-5.4"})
	_, key := e.AddKey("k", g)
	r := e.Raw(http.MethodPost, "/v1/chat/completions", key, e.json(map[string]any{
		"model": "m", "max_tokens": 32, "stream": false,
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	}), nil)
	if r.Status != http.StatusBadRequest {
		t.Fatalf("应原样返回 400：status=%d body=%s", r.Status, r.Body)
	}
	if !strings.Contains(string(r.Body), "unknown model") {
		t.Errorf("上游的 400 响应体应原样返回：%s", r.Body)
	}
}
