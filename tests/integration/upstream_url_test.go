package integration

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"tgw/internal/model"
)

// TestUpstreamAddressStyles 覆盖各家的地址写法：接口地址以版本段结尾时（例如智谱的 /api/paas/v4）
// 网关只补 /chat/completions；带前缀的 Anthropic 兼容地址（例如 /anthropic）则补 /v1/messages。
// 两者对同一家上游分别对应「带版本」与「不带版本」的写法，与直连厂商时的地址一致。
func TestUpstreamAddressStyles(t *testing.T) {
	e := New(t)

	// 智谱风格：OpenAI 兼容端点在自己的版本路径下。
	vendor := e.Custom("v4", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/paas/v4/chat/completions" {
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-智谱" {
			http.Error(w, "credential not forwarded", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-x","object":"chat.completion","model":"glm","choices":[{"index":0,"message":{"role":"assistant","content":"pong"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}`)
	})
	uid := e.AddUpstream("智谱", vendor.URL()+"/api/paas/v4", model.ProtocolOpenAI, "glm")
	g := e.AddGroup("glm-test", Member{Upstream: uid, Model: "glm"})
	_, key := e.AddKey("k", g)

	body := e.wants(e.Chat(key, "glm-test", false), http.StatusOK, "以版本段结尾的接口地址")
	if !strings.Contains(body, "pong") {
		t.Errorf("应返回上游的回复：%s", body)
	}
	// 立即检测走同一个地址。
	probe := e.wants(e.API(http.MethodPost, "/api/upstreams/"+strconv.FormatInt(uid, 10)+"/probe", nil), http.StatusOK, "检测")
	if !strings.Contains(probe, `"ok":true`) {
		t.Errorf("检测应成功：%s", probe)
	}

	// DeepSeek 风格：Anthropic 兼容端点在 /anthropic 前缀下。
	deepseek := e.Custom("anthropic", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/anthropic/v1/messages" {
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","model":"deepseek","content":[{"type":"text","text":"pong"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":1}}`)
	})
	uid2 := e.AddUpstream("DeepSeek", deepseek.URL()+"/anthropic", model.ProtocolAnthropic, "deepseek")
	g2 := e.AddGroup("ds-test", Member{Upstream: uid2, Model: "deepseek"})
	_, key2 := e.AddKey("k2", g2)

	if body := e.wants(e.Messages(key2, "ds-test", false, nil), http.StatusOK, "带前缀的 Anthropic 地址"); !strings.Contains(body, "pong") {
		t.Errorf("应返回上游的回复：%s", body)
	}
}
