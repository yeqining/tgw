package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/tools/fakeupstream/fakeupstream"
)

// pair 建两个 OpenAI 协议的假上游、一个 token group 与一个对外 Key，供多数测试复用。
// 返回：假上游 A、假上游 B、上游 A 的 id、上游 B 的 id、token group 的 id、Key 明文。
func (e *Env) pair(modelName string) (*Fake, *Fake, int64, int64, int64, string) {
	e.t.Helper()
	a := e.FakeUpstream("A", fakeupstream.ProtoOpenAI)
	b := e.FakeUpstream("B", fakeupstream.ProtoOpenAI)
	ua := e.AddUpstream("A", a.URL(), model.ProtocolOpenAI, modelFake)
	ub := e.AddUpstream("B", b.URL(), model.ProtocolOpenAI, modelFake)
	g := e.AddGroup(modelName, Member{Upstream: ua, Model: modelFake}, Member{Upstream: ub, Model: modelFake})
	_, key := e.AddKey("agent-1", g)
	return a, b, ua, ub, g, key
}

// keyPath 是对外 Key 的接口路径。
func keyPath(id int64, suffix string) string {
	return "/api/keys/" + strconv.FormatInt(id, 10) + suffix
}

// TestUS1BasicRelay 对应 User Story 1 场景 1、2：一个 Key 调用一组上游，流式与非流式都成功。
func TestUS1BasicRelay(t *testing.T) {
	e := New(t)
	a, b, _, _, _, key := e.pair("coding-test")

	r := e.Chat(key, "coding-test", false)
	body := e.wants(r, http.StatusOK, "非流式调用")
	var chat struct {
		Model   string           `json:"model"`
		Choices []map[string]any `json:"choices"`
		Usage   map[string]int64 `json:"usage"`
		Object  string           `json:"object"`
	}
	if err := json.Unmarshal([]byte(body), &chat); err != nil {
		t.Fatalf("响应不是合法 JSON：%v %s", err, body)
	}
	if chat.Object != "chat.completion" || len(chat.Choices) == 0 {
		t.Errorf("响应不符合 OpenAI Chat Completions 格式：%s", body)
	}
	// 响应里的模型名是 token group 的模型名，而不是上游的真实模型名（规格 FR-008）。
	if chat.Model != "coding-test" {
		t.Errorf("响应中的模型名是 %q，想要 coding-test", chat.Model)
	}
	if strings.Contains(body, "fake-model") {
		t.Errorf("响应不应暴露上游的真实模型名：%s", body)
	}
	if chat.Usage["prompt_tokens"] == 0 || chat.Usage["completion_tokens"] == 0 {
		t.Errorf("上游返回的用量应原样保留：%s", body)
	}
	if id := r.Header.Get("X-Tgw-Request-Id"); len(id) != 26 {
		t.Errorf("应返回 26 位的请求标识，得到 %q", id)
	}
	if a.Requests()+b.Requests() != 1 {
		t.Errorf("应当只向上游发一个请求，A=%d B=%d", a.Requests(), b.Requests())
	}

	r = e.Chat(key, "coding-test", true)
	body = e.wants(r, http.StatusOK, "流式调用")
	if !strings.Contains(r.Header.Get("Content-Type"), "text/event-stream") {
		t.Errorf("流式响应的 Content-Type 不对：%q", r.Header.Get("Content-Type"))
	}
	if n := count(body, "data: "); n < 3 {
		t.Errorf("流式响应应逐段到达，得到 %d 段：%q", n, body)
	}
	if !strings.HasSuffix(strings.TrimRight(body, "\n"), "data: [DONE]") {
		t.Errorf("流式响应应以 [DONE] 结束：%q", body)
	}
	// 调用方没有要求用量时，看不到因注入 include_usage 多出的只含用量的数据段。
	if strings.Contains(body, `"choices":[]`) || strings.Contains(body, `"prompt_tokens"`) {
		t.Errorf("不应把只含用量的数据段发给调用方：%q", body)
	}
	if strings.Contains(body, "fake-model") {
		t.Errorf("流式响应里的模型名应改写为 token group 的模型名：%q", body)
	}

	// 调用方自己要求用量时，用量数据段必须保留。
	e.wants(e.Raw(http.MethodPost, "/v1/chat/completions", key, e.json(map[string]any{
		"model": "coding-test", "stream": true, "stream_options": map[string]bool{"include_usage": true},
		"messages": []map[string]string{{"role": "user", "content": "hi"}}}), nil), http.StatusOK, "调用方要求用量")

	// 调用记录里有这些调用，带用量。
	calls := e.Calls()
	if len(calls) != 3 {
		t.Fatalf("应有 3 条调用记录，得到 %d", len(calls))
	}
	for i, c := range calls {
		if c.Outcome != model.OutcomeSuccess || c.HTTPStatus != 200 || c.ModelName != "coding-test" ||
			c.InputTokens == nil || *c.InputTokens == 0 || c.Switched || c.Converted {
			t.Errorf("第 %d 条调用记录不对：%+v", i, c)
		}
		detail, _ := e.Store.GetCall(context.Background(), c.RequestID)
		if len(detail.Attempts) != 1 || detail.Attempts[0].Outcome != model.AttemptSuccess || detail.Attempts[0].HTTPStatus == nil {
			t.Errorf("第 %d 条调用应有一次成功的尝试：%+v", i, detail.Attempts)
		}
	}
}

// TestUS1Auth 对应 User Story 1 场景 3、4、5、6：鉴权、模型范围、模型列表与调用方断开。
func TestUS1Auth(t *testing.T) {
	e := New(t)
	a, b, ua, ub, g, key := e.pair("coding-test")
	e.AddGroup("other-model", Member{Upstream: ub, Model: modelFake})

	// 模型列表只包含这个 Key 可用的 token group。
	r := e.Raw(http.MethodGet, "/v1/models", key, nil, nil)
	body := e.wants(r, http.StatusOK, "模型列表")
	if !strings.Contains(body, `"id":"coding-test"`) || strings.Contains(body, "other-model") || strings.Contains(body, modelFake) {
		t.Errorf("模型列表应只含该 Key 可用的模型：%s", body)
	}
	// Anthropic 格式的模型列表。
	r = e.Raw(http.MethodGet, "/v1/models", key, nil, map[string]string{"anthropic-version": "2023-06-01"})
	body = e.wants(r, http.StatusOK, "Anthropic 格式的模型列表")
	if !strings.Contains(body, `"type":"model"`) || !strings.Contains(body, `"has_more":false`) {
		t.Errorf("带 anthropic-version 时应返回 Anthropic 格式：%s", body)
	}

	e.wants(e.Chat("sk-tgw-"+"0000000000000000000000000000000000000000", "coding-test", false), http.StatusUnauthorized, "不存在的 Key")
	e.wants(e.Chat("", "coding-test", false), http.StatusUnauthorized, "缺少 Key")

	// 停用、过期、吊销的 Key 都不能调用。
	kid, k := e.AddKey("disabled", g)
	e.wants(e.API(http.MethodPost, keyPath(kid, "/disable"), nil), http.StatusOK, "停用 Key")
	e.wants(e.Chat(k, "coding-test", false), http.StatusUnauthorized, "已停用的 Key")
	e.wants(e.API(http.MethodPost, keyPath(kid, "/enable"), nil), http.StatusOK, "重新启用 Key")
	e.wants(e.Chat(k, "coding-test", false), http.StatusOK, "重新启用后可以调用")

	kid, k = e.AddKey("expired", g)
	e.wants(e.API(http.MethodPatch, keyPath(kid, ""), map[string]any{"expiresAt": e.Clock.Now() - 1000}), http.StatusOK, "设置过期时间")
	e.wants(e.Chat(k, "coding-test", false), http.StatusUnauthorized, "已过期的 Key")

	kid, k = e.AddKey("revoked", g)
	e.wants(e.API(http.MethodPost, keyPath(kid, "/revoke"), nil), http.StatusOK, "吊销 Key")
	e.wants(e.Chat(k, "coding-test", false), http.StatusUnauthorized, "已吊销的 Key")
	e.wants(e.API(http.MethodPost, keyPath(kid, "/enable"), nil), http.StatusUnprocessableEntity, "吊销不可逆")

	// 无权访问的模型与不存在的模型。
	e.wants(e.Chat(key, "other-model", false), http.StatusForbidden, "无权访问的模型")
	e.wants(e.Chat(key, "no-such-model", false), http.StatusNotFound, "不存在的模型")

	// 请求体不合法。
	e.wants(e.Raw(http.MethodPost, "/v1/chat/completions", key, []byte("not json"), nil), http.StatusBadRequest, "请求体不是 JSON")
	e.wants(e.Raw(http.MethodPost, "/v1/chat/completions", key, []byte(`{"messages":[]}`), nil), http.StatusBadRequest, "缺少 model")

	// 首版不提供的能力与方法。
	e.wants(e.Raw(http.MethodPost, "/v1/messages/count_tokens", key, []byte(`{}`), nil), http.StatusNotFound, "count_tokens")
	e.wants(e.Raw(http.MethodGet, "/v1/chat/completions", key, nil, nil), http.StatusMethodNotAllowed, "不支持的方法")

	// 上面这些拒绝都不应产生上游请求，只有「重新启用后」那一次成功调用到达了上游。
	if a.Requests()+b.Requests() != 1 {
		t.Errorf("被拒绝的调用不应产生上游请求：A=%d B=%d", a.Requests(), b.Requests())
	}

	// 被拒绝的调用都有记录；Key 的明文不出现在列表里。
	calls := e.Calls()
	rejected := map[model.CallOutcome]int{}
	for _, c := range calls {
		rejected[c.Outcome]++
	}
	// 成功的 3 次是：重新启用后的那次调用，以及两次 GET /v1/models。
	if rejected[model.OutcomeRejectedAuth] != 5 || rejected[model.OutcomeRejectedModel] != 2 ||
		rejected[model.OutcomeRejectedBadRequest] != 2 || rejected[model.OutcomeSuccess] != 3 {
		t.Errorf("调用记录的结果分布不对：%v", rejected)
	}
	keys := e.wants(e.API(http.MethodGet, "/api/keys", nil), http.StatusOK, "Key 列表")
	if strings.Contains(keys, key) || !strings.Contains(keys, `"keyHint":"sk-tgw-…`) {
		t.Errorf("Key 列表里只能有掩码：%s", keys)
	}

	// 调用方断开：记为取消，不计入上游失败（规格 User Story 1 场景 6）。
	released := make(chan struct{})
	slow := e.Custom("slow", func(w http.ResponseWriter, r *http.Request) {
		// 先读完请求体：Go 的服务端在处理器读完请求体之后才开始监测连接是否断开。
		io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
			close(released)
		case <-time.After(20 * time.Second):
		}
	})
	us := e.AddUpstream("slow", slow.URL(), model.ProtocolOpenAI, modelFake)
	e.AddGroup("slow-model", Member{Upstream: us, Model: modelFake})
	_, slowKey := e.AddKey("slow-key", groupIDByName(e, "slow-model"))
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, e.Server.URL+"/v1/chat/completions",
		strings.NewReader(string(e.json(map[string]any{"model": "slow-model", "messages": []map[string]string{{"role": "user", "content": "hi"}}}))))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+slowKey)
	if resp, err := e.Client.Do(req); err == nil {
		resp.Body.Close()
	} else if !strings.Contains(err.Error(), "context deadline exceeded") {
		t.Fatalf("调用方断开的方式不对：%v", err)
	}
	select {
	case <-released:
	case <-time.After(3 * time.Second):
		t.Error("调用方断开后，网关应当及时中止发往上游的请求")
	}
	// 调用方已经离开，记录是在请求收尾时写的：等它落定。
	var call *model.Call
	for i := 0; i < 100; i++ {
		if call = e.LastCall(); call.Outcome != store.OutcomePending {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if call.Outcome != model.OutcomeCancelled {
		t.Errorf("调用方断开应记为取消，得到 %s", call.Outcome)
	}
	if rt := e.Runtime(us); rt.ConsecutiveFailures != 0 || rt.AutoState != model.AutoServing {
		t.Errorf("调用方断开不应计入上游失败：%+v", rt)
	}
	if rt := e.Runtime(ua); rt.ConsecutiveFailures != 0 {
		t.Errorf("上游 A 不应有失败记录：%+v", rt)
	}
}

// groupIDByName 按 token group 的模型名取 id。
func groupIDByName(e *Env, modelName string) int64 {
	e.t.Helper()
	if g := e.Snap.Load().GroupByModel(modelName); g != nil {
		return g.ID
	}
	e.t.Fatalf("找不到 token group %s", modelName)
	return 0
}
