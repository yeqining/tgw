package integration

import (
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"tgw/internal/model"
)

// TestUpstreamModelsList 覆盖看板「读取模型列表」接口（contracts/dashboard-api.md 第 5 节）：
// 新增上游时用表单里的凭据与地址读取；接口地址以版本段结尾时读 /models，否则读 /v1/models；
// OpenAI 与 Anthropic 两种协议带各自的鉴权头；结果去重并排序。
func TestUpstreamModelsList(t *testing.T) {
	e := New(t)

	// 不带版本段的地址：读 /v1/models，用 Authorization: Bearer。
	openai := e.Custom("models-openai", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-form" {
			http.Error(w, "credential not forwarded", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		// 重复与空白项应被去掉，结果按字母顺序排列。
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"glm-4.6"},{"id":"glm-4.5-air"},{"id":"glm-4.6"},{"id":"  "}]}`)
	})
	r := e.API(http.MethodPost, "/api/upstreams/models", map[string]any{
		"baseUrl": openai.URL(), "protocol": "openai", "credential": "sk-form"})
	body := e.wants(r, http.StatusOK, "新增上游时读取模型列表")
	if !strings.Contains(body, `"models":["glm-4.5-air","glm-4.6"]`) {
		t.Errorf("模型列表应去重并排序：%s", body)
	}

	// 以版本段结尾的地址：只接 /models。Anthropic 协议用 x-api-key 与 anthropic-version。
	anthropic := e.Custom("models-anthropic", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/paas/v4/models" {
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
			return
		}
		if got := r.Header.Get("x-api-key"); got != "sk-ant" {
			http.Error(w, "x-api-key not forwarded", http.StatusUnauthorized)
			return
		}
		if r.Header.Get("anthropic-version") == "" {
			http.Error(w, "anthropic-version missing", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"type":"model","id":"claude-x","display_name":"Claude X"}],"has_more":false}`)
	})
	r = e.API(http.MethodPost, "/api/upstreams/models", map[string]any{
		"baseUrl": anthropic.URL() + "/api/paas/v4", "protocol": "anthropic", "credential": "sk-ant"})
	if body := e.wants(r, http.StatusOK, "以版本段结尾的地址读取 /models"); !strings.Contains(body, `"models":["claude-x"]`) {
		t.Errorf("应解析 Anthropic 格式的模型列表：%s", body)
	}
}

// TestUpstreamModelsSavedCredential 覆盖编辑已有上游时读取模型列表：表单里没填凭据就用已保存的；
// 但改了接口地址后不再把已保存的凭据发往新地址，除非使用者重新填写凭据。
func TestUpstreamModelsSavedCredential(t *testing.T) {
	e := New(t)

	var leaked atomic.Int64
	saved := e.Custom("saved", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-已保存" {
			http.Error(w, "credential not forwarded", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"saved-model"}]}`)
	})
	// 凭据里带中文，确认它经过表单 → 加密入库 → 解密后原样用于读取模型列表。
	uid := e.AddUpstream("已保存", saved.URL(), model.ProtocolOpenAI, "old")
	idPath := "/api/upstreams/models"

	r := e.API(http.MethodPost, idPath, map[string]any{"upstreamId": uid})
	if body := e.wants(r, http.StatusOK, "编辑时用已保存的凭据读取"); !strings.Contains(body, `"models":["saved-model"]`) {
		t.Errorf("应返回已保存上游的模型列表：%s", body)
	}

	// 改了接口地址但没重新填凭据：不把旧凭据发往新地址。
	other := e.Custom("other", func(w http.ResponseWriter, r *http.Request) {
		leaked.Add(1)
		http.Error(w, "should not be called", http.StatusUnauthorized)
	})
	r = e.API(http.MethodPost, idPath, map[string]any{"upstreamId": uid, "baseUrl": other.URL()})
	e.wants(r, http.StatusUnprocessableEntity, "改了地址后不外泄旧凭据")
	if n := leaked.Load(); n != 0 {
		t.Errorf("已保存的凭据不应发往新的接口地址，但新地址收到了 %d 次请求", n)
	}

	// 改了地址并重新填写凭据：用表单里的凭据。
	rewired := e.Custom("rewired", func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer sk-new" {
			http.Error(w, "credential not forwarded", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"new-model"}]}`)
	})
	r = e.API(http.MethodPost, idPath, map[string]any{"upstreamId": uid, "baseUrl": rewired.URL(), "credential": "sk-new"})
	if body := e.wants(r, http.StatusOK, "改了地址并重填凭据"); !strings.Contains(body, `"models":["new-model"]`) {
		t.Errorf("应使用表单里新填的凭据：%s", body)
	}
}

// TestUpstreamModelsFailures 覆盖读取失败时的提示：状态码不是 200、响应格式不对、上游连不上。
// 提示里可以带接口地址，但不能带凭据明文。
func TestUpstreamModelsFailures(t *testing.T) {
	e := New(t)

	secret := "sk-secret-不得回显"
	unauthorized := e.Custom("unauthorized", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid api key", http.StatusUnauthorized)
	})
	r := e.API(http.MethodPost, "/api/upstreams/models", map[string]any{
		"baseUrl": unauthorized.URL(), "protocol": "openai", "credential": secret})
	body := e.wants(r, http.StatusUnprocessableEntity, "上游拒绝时的提示")
	if !strings.Contains(body, "401") {
		t.Errorf("提示里应说明上游返回的状态码：%s", body)
	}

	malformed := e.Custom("malformed", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<html>not json</html>`)
	})
	r = e.API(http.MethodPost, "/api/upstreams/models", map[string]any{
		"baseUrl": malformed.URL(), "protocol": "openai", "credential": secret})
	e.wants(r, http.StatusUnprocessableEntity, "响应格式不对")

	r = e.API(http.MethodPost, "/api/upstreams/models", map[string]any{
		"baseUrl": e.DeadPort(), "protocol": "openai", "credential": secret})
	body = e.wants(r, http.StatusUnprocessableEntity, "上游连不上")

	// 三种失败的提示里都不能出现凭据明文。
	for _, b := range []string{body} {
		if strings.Contains(b, secret) {
			t.Errorf("错误提示里不应出现凭据明文：%s", b)
		}
	}

	// 编辑时不存在的上游：404。
	r = e.API(http.MethodPost, "/api/upstreams/models", map[string]any{"upstreamId": 99999})
	e.wants(r, http.StatusNotFound, "上游不存在")
}
