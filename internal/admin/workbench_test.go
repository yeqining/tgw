package admin

// T705（008）：工作台的同源入口 /workbench/ 与连接票据接口套上看板守卫；没有装配侧车托管（或没有启用）时
// 一律回答「工作台未启用」，不伪装成空结果。网关接口不受影响。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func workbenchCode(t *testing.T, rw *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rw.Body.Bytes(), &body); err != nil || body.Error.Code == "" {
		t.Fatalf("响应不是看板错误体：%v（%s）", err, rw.Body.String())
	}
	return body.Error.Code
}

func workbenchDo(h http.Handler, method, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, req)
	return rw
}

func TestWorkbenchEntryBehindGuard(t *testing.T) {
	a := &API{guard: newGuard()}
	session := map[string]string{"X-TGW-Session": a.guard.token}
	html := map[string]string{"Accept": "text/html,application/xhtml+xml"}

	// 没有装配侧车托管：页面是「未启用」的说明页并链接回看板，接口与连接入口是 503 workbench_disabled。
	entry := a.WorkbenchHandler()
	for _, path := range []string{"/workbench/", "/workbench/s/s1", "/workbench/assets/app.js"} {
		rw := workbenchDo(entry, http.MethodGet, "http://127.0.0.1:8787"+path, "", html)
		if rw.Code != http.StatusServiceUnavailable || !strings.Contains(rw.Body.String(), "任务工作台未启用") ||
			!strings.Contains(rw.Body.String(), `href="/workbench"`) || !strings.Contains(rw.Body.String(), `href="/"`) {
			t.Errorf("未启用时 %s 应是说明页，实际 %d：%s", path, rw.Code, rw.Body.String())
		}
		if rw.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s 不应被缓存，实际 Cache-Control=%q", path, rw.Header().Get("Cache-Control"))
		}
	}
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/workbench/api/sessions"}, {http.MethodGet, "/workbench/api/automations"},
		{http.MethodPost, "/workbench/api/sessions/s1"}, {http.MethodDelete, "/workbench/api/sessions/s1"},
		{http.MethodGet, "/workbench/ws/session/s1"}, {http.MethodGet, "/workbench/ws/events"},
	} {
		rw := workbenchDo(entry, c.method, "http://127.0.0.1:8787"+c.path, `{}`, session)
		if rw.Code != http.StatusServiceUnavailable || workbenchCode(t, rw) != "workbench_disabled" {
			t.Errorf("未启用时 %s %s 应 503 workbench_disabled，实际 %d：%s", c.method, c.path, rw.Code, rw.Body.String())
		}
	}

	// 看板守卫：Host 不是本机地址时拒绝；入口上的写操作要求会话凭证，并拒绝跨站与不同源的请求。
	if rw := workbenchDo(entry, http.MethodGet, "http://evil.example/workbench/", "", html); rw.Code != http.StatusForbidden || workbenchCode(t, rw) != "forbidden_host" {
		t.Errorf("Host 不是本机地址应 403 forbidden_host，实际 %d：%s", rw.Code, rw.Body.String())
	}
	// 代理接口的读请求也要求看板会话；没有会话凭证时 401，带凭证才到达代理（未启用 503）。
	if rw := workbenchDo(entry, http.MethodGet, "http://127.0.0.1:8787/workbench/api/sessions", "", nil); rw.Code != http.StatusUnauthorized || workbenchCode(t, rw) != "missing_session" {
		t.Errorf("GET /workbench/api/sessions 没有会话凭证应 401 missing_session，实际 %d：%s", rw.Code, rw.Body.String())
	}
	if rw := workbenchDo(entry, http.MethodGet, "http://127.0.0.1:8787/workbench/api/sessions", "", session); rw.Code != http.StatusServiceUnavailable || workbenchCode(t, rw) != "workbench_disabled" {
		t.Errorf("GET /workbench/api/sessions 带会话凭证但未启用应 503 workbench_disabled，实际 %d：%s", rw.Code, rw.Body.String())
	}
	if rw := workbenchDo(entry, http.MethodPost, "http://127.0.0.1:8787/workbench/api/sessions/s1", `{}`, nil); rw.Code != http.StatusUnauthorized || workbenchCode(t, rw) != "missing_session" {
		t.Errorf("没有会话凭证的写操作应 401 missing_session，实际 %d：%s", rw.Code, rw.Body.String())
	}
	crossSite := map[string]string{"X-TGW-Session": a.guard.token, "Sec-Fetch-Site": "cross-site"}
	if rw := workbenchDo(entry, http.MethodPost, "http://127.0.0.1:8787/workbench/api/sessions/s1", `{}`, crossSite); rw.Code != http.StatusForbidden || workbenchCode(t, rw) != "cross_site" {
		t.Errorf("跨站写操作应 403 cross_site，实际 %d：%s", rw.Code, rw.Body.String())
	}
	crossOrigin := map[string]string{"X-TGW-Session": a.guard.token, "Origin": "http://evil.example"}
	if rw := workbenchDo(entry, http.MethodPost, "http://127.0.0.1:8787/workbench/api/sessions/s1", `{}`, crossOrigin); rw.Code != http.StatusForbidden || workbenchCode(t, rw) != "cross_origin" {
		t.Errorf("不同源的写操作应 403 cross_origin，实际 %d：%s", rw.Code, rw.Body.String())
	}

	// 连接票据：受保护的写操作；地址有效但工作台未启用时 503，地址无效时 403。
	api := a.Handler()
	ticket := func(body string, headers map[string]string) *httptest.ResponseRecorder {
		return workbenchDo(api, http.MethodPost, "http://127.0.0.1:8787/api/workbench/ws-ticket", body, headers)
	}
	const good = `{"target":"/workbench/ws/session/s1?agent=code"}`
	if rw := ticket(good, nil); rw.Code != http.StatusUnauthorized || workbenchCode(t, rw) != "missing_session" {
		t.Errorf("没有会话凭证不应签发票据，实际 %d：%s", rw.Code, rw.Body.String())
	}
	if rw := ticket(good, crossSite); rw.Code != http.StatusForbidden {
		t.Errorf("跨站请求不应签发票据，实际 %d：%s", rw.Code, rw.Body.String())
	}
	if rw := ticket(good, crossOrigin); rw.Code != http.StatusForbidden {
		t.Errorf("不同源的请求不应签发票据，实际 %d：%s", rw.Code, rw.Body.String())
	}
	for _, c := range []struct {
		body, code string
		status     int
	}{
		{`{"target":"/workbench/ws/machine"}`, "bypass_forbidden", http.StatusForbidden},
		{`{"target":"/api/session"}`, "bypass_forbidden", http.StatusForbidden},
		{`{"target":""}`, "invalid_request", http.StatusBadRequest},
		{`not json`, "invalid_request", http.StatusBadRequest},
	} {
		if rw := ticket(c.body, session); rw.Code != c.status || workbenchCode(t, rw) != c.code {
			t.Errorf("正文 %s 应 %d %s，实际 %d：%s", c.body, c.status, c.code, rw.Code, rw.Body.String())
		}
	}
	if rw := ticket(good, session); rw.Code != http.StatusServiceUnavailable || workbenchCode(t, rw) != "workbench_disabled" {
		t.Errorf("工作台未启用时应 503 workbench_disabled，实际 %d：%s", rw.Code, rw.Body.String())
	}

	// 状态接口（T707）：如实报告未启用与组件缺失，不伪装成就绪；启用页读它。
	rw := workbenchDo(api, http.MethodGet, "http://127.0.0.1:8787/api/workbench", "", nil)
	var status struct {
		State      string `json:"state"`
		Code       string `json:"code"`
		Components struct {
			OK      bool     `json:"ok"`
			Code    string   `json:"code"`
			Missing []string `json:"missing"`
		} `json:"components"`
	}
	if err := json.Unmarshal(rw.Body.Bytes(), &status); err != nil || rw.Code != http.StatusOK {
		t.Fatalf("GET /api/workbench 应 200，实际 %d：%s", rw.Code, rw.Body.String())
	}
	if status.State != "stopped" || status.Code != "" || status.Components.OK || status.Components.Code != "component_missing" {
		t.Errorf("没有装配侧车时应报告 stopped 与组件缺失，实际 %s", rw.Body.String())
	}

	// 网关接口照常。
	if rw := workbenchDo(api, http.MethodGet, "http://127.0.0.1:8787/api/health", "", nil); rw.Code != http.StatusOK {
		t.Errorf("GET /api/health 实际 %d：%s", rw.Code, rw.Body.String())
	}
}

// T711（008）：外联设置与固定外联动作的接口。没有装配侧车托管（未启用）时一律 503 workbench_disabled；
// 写操作套看板守卫：要会话凭证、拒绝跨站；正文超过上限 400。转发与逐项校验的细节在 internal/workbench
// 用假侧车核对（TestOutboundSettingsReadAndUpdate、TestFeatureActionFixedRange）。
func TestWorkbenchSettingsAndFeaturesBehindGuard(t *testing.T) {
	a := &API{guard: newGuard()}
	session := map[string]string{"X-TGW-Session": a.guard.token}
	api := a.Handler()
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/workbench/settings", ""},
		{http.MethodPatch, "/api/workbench/settings", `{"version":0,"outbound":{"web_search":{"enabled":true,"confirm":true}}}`},
		{http.MethodPost, "/api/workbench/features/web_search/search", `{"query":"x"}`},
		{http.MethodPost, "/api/workbench/features/cloud_account/sign_in", ``},
	} {
		rw := workbenchDo(api, c.method, "http://127.0.0.1:8787"+c.path, c.body, session)
		if rw.Code != http.StatusServiceUnavailable || workbenchCode(t, rw) != "workbench_disabled" {
			t.Errorf("未启用时 %s %s 应 503 workbench_disabled，实际 %d：%s", c.method, c.path, rw.Code, rw.Body.String())
		}
	}
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPatch, "/api/workbench/settings", `{}`},
		{http.MethodPost, "/api/workbench/features/web_search/search", `{"query":"x"}`},
	} {
		if rw := workbenchDo(api, c.method, "http://127.0.0.1:8787"+c.path, c.body, nil); rw.Code != http.StatusUnauthorized || workbenchCode(t, rw) != "missing_session" {
			t.Errorf("%s %s 没有会话凭证应 401 missing_session，实际 %d：%s", c.method, c.path, rw.Code, rw.Body.String())
		}
		cross := map[string]string{"X-TGW-Session": a.guard.token, "Sec-Fetch-Site": "cross-site"}
		if rw := workbenchDo(api, c.method, "http://127.0.0.1:8787"+c.path, c.body, cross); rw.Code != http.StatusForbidden || workbenchCode(t, rw) != "cross_site" {
			t.Errorf("%s %s 跨站应 403 cross_site，实际 %d：%s", c.method, c.path, rw.Code, rw.Body.String())
		}
	}
	// 读设置是读操作：没有会话凭证也到达处理函数（未启用回答 503）。
	if rw := workbenchDo(api, http.MethodGet, "http://127.0.0.1:8787/api/workbench/settings", "", nil); rw.Code != http.StatusServiceUnavailable || workbenchCode(t, rw) != "workbench_disabled" {
		t.Errorf("GET /api/workbench/settings 未启用应 503 workbench_disabled，实际 %d：%s", rw.Code, rw.Body.String())
	}
	// 正文上限（64 KiB）：超出的受保护写操作在转给工作台之前就回答 400。
	big := strings.Repeat("x", workbenchSettingsBodyLimit+1)
	if rw := workbenchDo(api, http.MethodPatch, "http://127.0.0.1:8787/api/workbench/settings", big, session); rw.Code != http.StatusBadRequest || workbenchCode(t, rw) != "invalid_request" {
		t.Errorf("正文过大应 400 invalid_request，实际 %d：%s", rw.Code, rw.Body.String())
	}
}
