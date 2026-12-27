package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"tgw/internal/workbench/ui"
)

// upstreamDir 是上游快照里登记 HTTP 路由的两个文件所在的目录（其余路由不在桌面侧车里：remote/service.py
// 是另一种运行方式的独立应用，入口 coworker/server/run.py 不会装配它）。
const upstreamDir = "../../third_party/openworker/app/upstream/coworker"

var (
	reRoute  = regexp.MustCompile(`@app\.(get|post|patch|put|delete)\("([^"]+)"\)`)
	reMulti  = regexp.MustCompile(`@app\.api_route\(\s*"([^"]+)",\s*methods=\[([^\]]*)\]`)
	reMethod = regexp.MustCompile(`"([A-Z]+)"`)
)

// upstreamRoutes 从上游快照读出 HTTP 路由表（「方法 路径」）。FastAPI 的 {参数} 与 ServeMux 的写法相同。
func upstreamRoutes(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, name := range []string{"server/app.py", "remote/acceptor.py"} {
		raw, err := os.ReadFile(filepath.Join(upstreamDir, name))
		if err != nil {
			t.Fatal(err)
		}
		src := string(raw)
		for _, m := range reRoute.FindAllStringSubmatch(src, -1) {
			out = append(out, strings.ToUpper(m[1])+" "+m[2])
		}
		for _, m := range reMulti.FindAllStringSubmatch(src, -1) {
			for _, meth := range reMethod.FindAllStringSubmatch(m[2], -1) {
				out = append(out, meth[1]+" "+m[1])
			}
		}
	}
	return out
}

// T705：代理的放行范围按上游路由表逐条核对。放行的路由固定在 testdata/allowed_routes.txt：上游多了或少了
// 一条放行的路由，这里都会失败——新增的读取默认是拒绝的，核对之后再登记。
func TestProxyRouteTableCoversUpstream(t *testing.T) {
	routes := upstreamRoutes(t)
	if len(routes) < 280 {
		t.Fatalf("从上游快照只读出 %d 条路由，路由表可能换了写法", len(routes))
	}
	gate := newRouteGate()
	seen := map[string]bool{}
	var allowed []string
	unreachable := 0
	for _, r := range routes {
		if seen[r] {
			continue
		}
		seen[r] = true
		method, path, _ := strings.Cut(r, " ")
		if !strings.HasPrefix(path, "/v1/") { // 代理只映射到 /v1/，回调与 /j/ 到不了
			unreachable++
			continue
		}
		if gate.verdictOf(method, path) != verdictDeny {
			allowed = append(allowed, r)
		}
	}
	sort.Strings(allowed)
	if unreachable < 4 {
		t.Errorf("上游的 /v1/ 以外的路由（回调等）应有 4 条以上，实际 %d", unreachable)
	}
	golden := readRouteGolden(t)
	switch {
	case len(golden) == 0:
		t.Fatalf("testdata/allowed_routes.txt 为空；当前放行 %d 条：\n%s", len(allowed), strings.Join(allowed, "\n"))
	case strings.Join(golden, "\n") != strings.Join(allowed, "\n"):
		t.Fatalf("放行的路由与 testdata/allowed_routes.txt 不一致。\n只在登记表里（现在被拒绝，界面会坏）：\n%s\n只在当前裁定里（新增的放行路由，核对后再登记）：\n%s",
			strings.Join(missing(golden, allowed), "\n"), strings.Join(missing(allowed, golden), "\n"))
	}
}

func missing(a, b []string) []string {
	var out []string
	for _, x := range a {
		if !contains(b, x) {
			out = append(out, "  "+x)
		}
	}
	return out
}

func contains(list []string, want string) bool {
	for _, x := range list {
		if x == want {
			return true
		}
	}
	return false
}

func readRouteGolden(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile("testdata/allowed_routes.txt")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return out
}

// newProxyServer 起一个就绪的工作台（假侧车），并把同源入口挂在 httptest 服务上。
func newProxyServer(t *testing.T, started bool) (*Manager, *httptest.Server) {
	t.Helper()
	pkg, state := newFakePackage(t, "0.4.0")
	m := newTestManager(pkg, state, "")
	t.Cleanup(m.Stop)
	if started {
		if err := m.Start(context.Background()); err != nil {
			t.Fatalf("启动假侧车失败：%v", err)
		}
	}
	srv := httptest.NewServer(m.Handler())
	t.Cleanup(srv.Close)
	return m, srv
}

// call 经 httptest 服务请求同源入口，返回状态码、响应头与正文。
func call(t *testing.T, srv *httptest.Server, method, path, body string, headers map[string]string) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, res.Header, string(raw)
}

func errorCode(t *testing.T, status int, body string) string {
	t.Helper()
	var out struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || out.Error.Code == "" || out.Error.Message == "" {
		t.Fatalf("状态 %d 的正文不是契约的错误体：%s", status, body)
	}
	return out.Error.Code
}

// T705：拒绝清单。关闭的能力、未列入放行清单的写操作与无效路径都是 403 bypass_forbidden，侧车一个请求都收不到。
func TestProxyGateDeniesClosedPaths(t *testing.T) {
	m, srv := newProxyServer(t, true)
	sidecarHits(t, m)
	const body = `{"resolution":"allow","api_key":"sk-x","mode":"bypass-approvals","granted":true,"writable":true}`
	cases := []struct{ method, path string }{
		// 计划与自动化（上游的 8 条路由都在内）
		{"GET", "/workbench/api/automations"}, {"POST", "/workbench/api/automations"},
		{"GET", "/workbench/api/automations/a1"}, {"PATCH", "/workbench/api/automations/a1"}, {"DELETE", "/workbench/api/automations/a1"},
		{"POST", "/workbench/api/automations/a1/run"}, {"POST", "/workbench/api/automations/a1/runs/r1/finalize"}, {"POST", "/workbench/api/automations/a1/seen"},
		// 模型与提供方凭据
		{"GET", "/workbench/api/providers"}, {"POST", "/workbench/api/providers"}, {"POST", "/workbench/api/providers/custom"},
		{"POST", "/workbench/api/providers/verify"}, {"GET", "/workbench/api/providers/openai/models"}, {"POST", "/workbench/api/providers/openai-codex/signin"},
		{"POST", "/workbench/api/settings/model-key"}, {"POST", "/workbench/api/settings/default-model"}, {"POST", "/workbench/api/settings/models/add"},
		{"POST", "/workbench/api/settings/models/remove"}, {"GET", "/workbench/api/settings/model-config"}, {"POST", "/workbench/api/settings/model-config"},
		{"GET", "/workbench/api/llamacpp/setup"}, {"POST", "/workbench/api/llamacpp/install"}, {"POST", "/workbench/api/llamacpp/start"},
		// 云、连接器、远程、语音通道、更新与遥测
		{"GET", "/workbench/api/cloud/status"}, {"POST", "/workbench/api/cloud/login"}, {"POST", "/workbench/api/cloud/telemetry"},
		{"GET", "/workbench/api/cloud/machines"}, {"PATCH", "/workbench/api/cloud/machines/m1/secrets"},
		{"GET", "/workbench/api/connectors"}, {"POST", "/workbench/api/connectors/github/connect"}, {"GET", "/workbench/api/connectors/slack/status"},
		{"GET", "/workbench/api/machines"}, {"POST", "/workbench/api/remote/arm"}, {"POST", "/workbench/api/remote/device/start"}, {"GET", "/workbench/api/wallet"},
		{"GET", "/workbench/api/messaging/dm-route"}, {"POST", "/workbench/api/messaging/dm-route"}, {"GET", "/workbench/api/channels/recent"},
		{"GET", "/workbench/api/subscriptions"}, {"POST", "/workbench/api/subscriptions/remove"}, {"GET", "/workbench/api/unrouted"},
		{"PUT", "/workbench/api/observability/settings"}, {"GET", "/workbench/api/observability/status"}, {"POST", "/workbench/api/observability/test"},
		// MCP、浏览器、联网搜索、团队看板
		{"GET", "/workbench/api/mcp"}, {"POST", "/workbench/api/mcp"}, {"POST", "/workbench/api/mcp/config/reveal"}, {"GET", "/workbench/api/mcp/x/tools"},
		{"GET", "/workbench/api/browser/state"}, {"POST", "/workbench/api/browser/screenshot"},
		{"GET", "/workbench/api/web-search"}, {"POST", "/workbench/api/web-search"}, {"PUT", "/workbench/api/web-search/keys/k1"},
		{"GET", "/workbench/api/board/items"}, {"POST", "/workbench/api/board/items"}, {"GET", "/workbench/api/teams/t1/chat"},
		{"GET", "/workbench/api/sessions/s1/board"}, {"GET", "/workbench/api/sessions/s1/board/item"},
		// 权限相关的设置
		{"POST", "/workbench/api/settings/auto-approve"}, {"POST", "/workbench/api/settings/auto-approve-reviewer"},
		{"POST", "/workbench/api/settings/auto-approve-shadow"}, {"GET", "/workbench/api/settings/auto-approve-shadow-summary"},
		{"POST", "/workbench/api/settings/sandbox"}, {"GET", "/workbench/api/settings/sandbox/setup"}, {"POST", "/workbench/api/settings/worktrees"},
		{"POST", "/workbench/api/settings/scratch-base"}, {"POST", "/workbench/api/settings/onboarded"},
		// 其余写操作默认拒绝：角色、技能、工作目录、会话的权限与绑定、收件箱路由
		{"POST", "/workbench/api/personas"}, {"DELETE", "/workbench/api/personas/p1"}, {"POST", "/workbench/api/personas/p1/enable"},
		{"POST", "/workbench/api/personas/p1/export"}, {"POST", "/workbench/api/personas/install"}, {"POST", "/workbench/api/personas/p1/connections"},
		{"POST", "/workbench/api/skills"}, {"PATCH", "/workbench/api/skills/s1"}, {"DELETE", "/workbench/api/skills/s1"},
		{"POST", "/workbench/api/skills/upload"}, {"POST", "/workbench/api/skills/upload/confirm"}, {"POST", "/workbench/api/skills/s1/reveal"},
		{"POST", "/workbench/api/workspaces/open"}, {"POST", "/workbench/api/workspaces/pick"}, {"POST", "/workbench/api/workspaces/temp"},
		{"POST", "/workbench/api/workspaces/trust"}, {"PUT", "/workbench/api/observability/settings"},
		{"POST", "/workbench/api/sessions/s1/roots"}, {"DELETE", "/workbench/api/sessions/s1/roots"}, {"POST", "/workbench/api/sessions/s1/sites"},
		{"POST", "/workbench/api/sessions/s1/unattended"}, {"POST", "/workbench/api/sessions/s1/save-as-project"},
		{"POST", "/workbench/api/sessions/s1/project-name"}, {"PUT", "/workbench/api/sessions/s1/bindings"},
		{"POST", "/workbench/api/sessions/s1/skills"}, {"POST", "/workbench/api/sessions/s1/connections"},
		{"POST", "/workbench/api/sessions/s1/artifacts/reveal"}, {"POST", "/workbench/api/inbox/routing/binding"},
		{"POST", "/workbench/api/v1/sessions"}, {"POST", "/workbench/api/no/such/route"},
		// 侧车自己的模型接口不开放（界面启动要读 /v1/health，见 policy.go）
		{"GET", "/workbench/api/chat/completions"}, {"POST", "/workbench/api/chat/completions"},
		{"GET", "/workbench/api/_debug/inject_inbound"},
		// 路径里带点段、编码的点段或反斜杠
		{"GET", "/workbench/api/sessions/%2e%2e/providers"}, {"GET", "/workbench/api/sessions/..%2fproviders"},
		{"GET", "/workbench/api/sessions/s1/..%5c..%5cproviders"},
	}
	for _, tc := range cases {
		status, _, respBody := call(t, srv, tc.method, tc.path, body, nil)
		if status != http.StatusForbidden {
			t.Errorf("%s %s 应 403，实际 %d：%s", tc.method, tc.path, status, respBody)
			continue
		}
		if code := errorCode(t, status, respBody); code != CodeBypassForbidden {
			t.Errorf("%s %s 的错误码是 %s，想要 %s", tc.method, tc.path, code, CodeBypassForbidden)
		}
	}
	// 侧车一个请求都不该收到。
	if hits := sidecarHits(t, m); len(hits) != 0 {
		t.Fatalf("被拒绝的请求到了侧车：%s", strings.Join(hits, " | "))
	}
	// 闸门自己也不认点段：不经 ServeMux 的路径清理直接问它，同样是拒绝。
	gate := newRouteGate()
	for _, p := range []string{"/v1/sessions/../providers", "/v1//sessions", "/v1/./sessions", "/v1", "/v1/", "oauth/callback", "/v1/sessions/a\\b"} {
		if got := gate.verdictOf(http.MethodGet, p); got != verdictDeny {
			t.Errorf("verdictOf(GET %s) = %d，想要拒绝", p, got)
		}
	}
}

// T705：放行的请求带着本次启动的侧车令牌到侧车；浏览器带来的同名头、会话凭证、Cookie、来源与转发头都不转过去，
// 返回里的 Cookie 与 CORS 头被剥掉；令牌不出现在任何给浏览器的字节里。
func TestProxyForwardsWithSidecarToken(t *testing.T) {
	m, srv := newProxyServer(t, true)
	base, token, reason := m.endpoint()
	if reason != nil {
		t.Fatal(reason)
	}
	sidecarHits(t, m)
	status, header, body := call(t, srv, http.MethodGet, "/workbench/api/capabilities", "", map[string]string{
		"X-OpenWorker-Token": "browser-guess", "X-OpenWorker-Actor": "someone", "X-OpenWorker-Other": "x", "X-OCW-Org": "evil",
		"Cookie": "tgw_session=dashboard-secret", "X-TGW-Session": "dashboard-secret", "Origin": "http://evil.example",
		"Referer": "http://evil.example/x", "X-Forwarded-For": "203.0.113.9", "X-Forwarded-Host": "evil.example", "Forwarded": "for=203.0.113.9",
	})
	if status != http.StatusOK {
		t.Fatalf("应 200，实际 %d：%s", status, body)
	}
	var out struct {
		Seen map[string]string `json:"seen"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if out.Seen["tokenOK"] != "true" || out.Seen["method"] != "GET" || out.Seen["uri"] != "/v1/capabilities" || out.Seen["host"] != strings.TrimPrefix(base, "http://") {
		t.Errorf("侧车看到的请求不对：%v", out.Seen)
	}
	for _, h := range []string{"actor", "cookie", "session", "origin", "referer", "forwarded", "org", "otherToken"} {
		if out.Seen[h] != "" {
			t.Errorf("侧车看到了不该转过去的 %s：%q", h, out.Seen[h])
		}
	}
	if header.Get("Set-Cookie") != "" || header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("返回里应剥掉 Cookie 与 CORS 头，实际 %v", header)
	}
	for _, raw := range []string{body, header.Get("Set-Cookie")} {
		if strings.Contains(raw, token) {
			t.Error("侧车令牌出现在给浏览器的响应里")
		}
	}

	// 放行的写操作：正文、查询串原样带到侧车。
	status, _, body = call(t, srv, http.MethodPatch, "/workbench/api/sessions/s1", `{"title":"新名字"}`, map[string]string{"X-TGW-Session": "dashboard-secret"})
	if status != http.StatusOK || !strings.Contains(body, `"uri":"/v1/sessions/s1"`) || !strings.Contains(body, `"body":"{\"title\":\"新名字\"}"`) {
		t.Fatalf("写操作没有原样转发：status=%d body=%s", status, body)
	}
	status, _, body = call(t, srv, http.MethodGet, "/workbench/api/sessions/s1/messages?limit=5&before=m9", "", nil)
	if status != http.StatusOK || !strings.Contains(body, `"uri":"/v1/sessions/s1/messages?limit=5&before=m9"`) {
		t.Fatalf("查询串没有带过去：status=%d body=%s", status, body)
	}
	// 界面以 /workbench/api 为 base 后拼 /v1/...：/workbench/api/v1/... 不能变成 /v1/v1/...。
	status, _, body = call(t, srv, http.MethodGet, "/workbench/api/v1/settings", "", nil)
	if status != http.StatusOK || !strings.Contains(body, `"uri":"/v1/settings"`) {
		t.Fatalf("界面的 /workbench/api/v1/... 没有映射到 /v1/...：status=%d body=%s", status, body)
	}
	want := []string{
		`PATCH /v1/sessions/s1 {"title":"新名字"}`,
		`GET /v1/sessions/s1/messages?limit=5&before=m9 `,
		`GET /v1/settings `,
	}
	if hits := sidecarHits(t, m); strings.Join(hits, "\n") != strings.Join(want, "\n") {
		t.Fatalf("侧车收到的请求不对：\n想要 %q\n实际 %q", want, hits)
	}
}

// T705：收件箱决定只放行拒绝与回答；放行一类的不开放（FR-703、FR-711）。
func TestProxyInboxResolution(t *testing.T) {
	m, srv := newProxyServer(t, true)
	sidecarHits(t, m)
	for _, tc := range []struct {
		body string
		pass bool
	}{
		{`{"resolution":"deny"}`, true}, {`{"resolution":" Deny "}`, true}, {`{"resolution":"superseded"}`, true},
		{`{"resolution":"这是我的回答，可以继续"}`, true}, {`{"resolution":"allow me to think"}`, true}, // 回答正文里出现 allow 不算决定
		{`{}`, true}, {``, true}, {`{"resolution":""}`, true},
		{`{"resolution":"allow"}`, false}, {`{"resolution":" ALLOW "}`, false}, {`{"resolution":"always"}`, false},
		{`{"resolution":"always_tool"}`, false}, {`{"resolution":"always_command"}`, false}, {`{"resolution":"always_domain"}`, false},
		{`{"resolution":"always_site"}`, false},
		{`{"resolution":"always_trust"}`, false}, {`{"resolution":"always_task"}`, false}, {`{"resolution":"once"}`, false},
		{`{"resolution":"this_run"}`, false}, {`{"resolution":"readonly_session"}`, false},
		{`{"resolution":123}`, false}, {`{"resolution":true}`, false}, {`{"resolution":null}`, false},
		{`["allow"]`, false}, {`not json`, false},
	} {
		status, _, body := call(t, srv, http.MethodPost, "/workbench/api/inbox/i1/resolve", tc.body, nil)
		if tc.pass && status != http.StatusOK {
			t.Errorf("正文 %s 应放行，实际 %d：%s", tc.body, status, body)
		}
		if !tc.pass && (status != http.StatusForbidden || errorCode(t, status, body) != CodeBypassForbidden) {
			t.Errorf("正文 %s 应 403 %s，实际 %d：%s", tc.body, CodeBypassForbidden, status, body)
		}
	}
	for _, bad := range []string{`{"resolution":"deny"}`, ``} {
		if status, _, body := call(t, srv, http.MethodPost, "/workbench/api/sessions/s1/unattended", bad, nil); status != http.StatusForbidden {
			t.Errorf("放行的决定不能挪到别的接口：实际 %d：%s", status, body)
		}
	}
	want := []string{
		`POST /v1/inbox/i1/resolve {"resolution":"deny"}`,
		`POST /v1/inbox/i1/resolve {"resolution":" Deny "}`,
		`POST /v1/inbox/i1/resolve {"resolution":"superseded"}`,
		`POST /v1/inbox/i1/resolve {"resolution":"这是我的回答，可以继续"}`,
		`POST /v1/inbox/i1/resolve {"resolution":"allow me to think"}`,
		`POST /v1/inbox/i1/resolve {}`,
		`POST /v1/inbox/i1/resolve `,
		`POST /v1/inbox/i1/resolve {"resolution":""}`,
	}
	if hits := sidecarHits(t, m); strings.Join(hits, "\n") != strings.Join(want, "\n") {
		t.Fatalf("侧车收到的决定不对：\n想要 %q\n实际 %q", want, hits)
	}
}

// T705：工作台没有就绪时，接口回答 503 与原因（未启用、启动中、组件缺失各有错误码，不伪装成空结果）；
// 页面导航得到「工作台未启用」的说明页。
func TestProxyUnavailable(t *testing.T) {
	m, srv := newProxyServer(t, false)
	status, header, body := call(t, srv, http.MethodGet, "/workbench/api/sessions", "", nil)
	if status != http.StatusServiceUnavailable || errorCode(t, status, body) != CodeDisabled || header.Get("Cache-Control") != "no-store" {
		t.Fatalf("未启用时应 503 workbench_disabled，实际 %d：%s（头 %v）", status, body, header)
	}
	if status, _, body := call(t, srv, http.MethodPost, "/workbench/api/sessions/s1", `{}`, nil); status != http.StatusServiceUnavailable || errorCode(t, status, body) != CodeDisabled {
		t.Fatalf("未启用时写操作应 503 workbench_disabled，实际 %d：%s", status, body)
	}
	status, header, body = call(t, srv, http.MethodGet, "/workbench/", "", map[string]string{"Accept": "text/html,application/xhtml+xml"})
	if status != http.StatusServiceUnavailable || !strings.Contains(body, "任务工作台未启用") || !strings.Contains(body, `href="/workbench"`) ||
		!strings.Contains(body, `href="/"`) || header.Get("Cache-Control") != "no-store" || !strings.HasPrefix(header.Get("Content-Type"), "text/html") {
		t.Fatalf("未启用时 /workbench/ 应是说明页，实际 %d：%s（头 %v）", status, body, header)
	}
	for _, want := range []string{"网关、配置与调用记录不受影响", "工作台未启用"} {
		if !strings.Contains(body, want) {
			t.Errorf("说明页缺少「%s」：%s", want, body)
		}
	}

	// 启动中：503 not_ready，并提示稍后重试。
	m.mu.Lock()
	m.state = StateStarting
	m.mu.Unlock()
	status, header, body = call(t, srv, http.MethodGet, "/workbench/api/sessions", "", nil)
	if status != http.StatusServiceUnavailable || errorCode(t, status, body) != CodeNotReady || header.Get("Retry-After") == "" {
		t.Fatalf("启动中应 503 not_ready 并带 Retry-After，实际 %d：%s（头 %v）", status, body, header)
	}
	m.mu.Lock()
	m.state, m.err = StateStopped, nil
	m.mu.Unlock()

	// 启动失败：原因是组件缺失时的错误码。
	broken := New(Options{Version: "0.4.0", PackageDir: filepath.Join(t.TempDir(), "missing"), StateDir: filepath.Join(t.TempDir(), "state"),
		BaseURL: func() string { return "http://127.0.0.1:18787" }, Key: func() (string, error) { return "k", nil }})
	t.Cleanup(broken.Stop)
	if err := broken.Start(context.Background()); err == nil {
		t.Fatal("组件缺失时不应启动成功")
	}
	brokenSrv := httptest.NewServer(broken.Handler())
	t.Cleanup(brokenSrv.Close)
	status, _, body = call(t, brokenSrv, http.MethodGet, "/workbench/api/sessions", "", nil)
	if status != http.StatusServiceUnavailable || errorCode(t, status, body) != CodeComponentMissing {
		t.Fatalf("组件缺失应 503 component_missing，实际 %d：%s", status, body)
	}
}

// T705：/workbench/ 托管界面构建产物，一律不缓存；hash 路由下找不到的路径回退到入口页面，占位文件不对外提供。
func TestProxyStaticHostsUI(t *testing.T) {
	dist, built := ui.Dist()
	if !built {
		t.Skip("工作台界面还没有构建（scripts/workbench-build.ps1）；本用例需要 internal/workbench/ui/dist/ 里有构建产物")
	}
	m, srv := newProxyServer(t, true)
	index, err := fs.ReadFile(dist, "index.html")
	if err != nil || len(index) == 0 {
		t.Fatal("界面入口页面读不出来")
	}
	status, header, body := call(t, srv, http.MethodGet, "/workbench/", "", nil)
	if status != http.StatusOK || body != string(index) || header.Get("Cache-Control") != "no-store" ||
		!strings.HasPrefix(header.Get("Content-Type"), "text/html") || header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("/workbench/ 应返回入口页面且不缓存，实际 %d：%q（头 %v）", status, body[:min(len(body), 200)], header)
	}
	scripts, err := fs.Glob(dist, "assets/*.js")
	if err != nil || len(scripts) == 0 {
		t.Fatalf("构建产物里没有 assets/*.js：%v", err)
	}
	status, header, body = call(t, srv, http.MethodGet, "/workbench/"+scripts[0], "", nil)
	wantJS, _ := fs.ReadFile(dist, scripts[0])
	if status != http.StatusOK || body != string(wantJS) || !strings.Contains(header.Get("Content-Type"), "javascript") || header.Get("Cache-Control") != "no-store" {
		t.Fatalf("脚本应按 JavaScript 类型原样返回，实际 %d：%q（头 %v）", status, body[:min(len(body), 120)], header)
	}
	for _, p := range []string{"/workbench", "/workbench/s/s1", "/workbench/settings/general", "/workbench/.keep", "/workbench/assets"} {
		status, header, body = call(t, srv, http.MethodGet, p, "", nil)
		if status != http.StatusOK || body != string(index) || !strings.HasPrefix(header.Get("Content-Type"), "text/html") {
			t.Errorf("%s 应回退到入口页面，实际 %d：%q（头 %v）", p, status, body[:min(len(body), 120)], header)
		}
	}
	if status, _, _ := call(t, srv, http.MethodPost, "/workbench/", "", nil); status != http.StatusMethodNotAllowed {
		t.Errorf("静态入口只接受 GET、HEAD，POST 实际 %d", status)
	}
	if status, _, _ := call(t, srv, http.MethodHead, "/workbench/", "", nil); status != http.StatusOK {
		t.Errorf("HEAD /workbench/ 实际 %d", status)
	}

	// 没有就绪时不提供界面。
	m.Stop()
	if status, _, _ := call(t, srv, http.MethodGet, "/workbench/", "", map[string]string{"Accept": "text/html"}); status != http.StatusServiceUnavailable {
		t.Errorf("停止后 /workbench/ 应 503，实际 %d", status)
	}
}

// T705：连接票据只对有效的连接地址签发，30 秒内用一次；没有票据、来源不同源或票据与地址不符都拒绝升级。
func TestWebSocketTicket(t *testing.T) {
	m, srv := newProxyServer(t, true)
	const target = "/workbench/ws/session/s1?agent=code"
	for _, bad := range []string{
		"/workbench/ws/machine", "/workbench/ws/machines/m1/p/x", "/workbench/ws/cloud/machines/m1/p/x",
		"/workbench/ws/session/../s1", "/workbench/ws/session/..", "/workbench/ws/session/", "/ws/session/s1",
		"http://evil.example/workbench/ws/session/s1", "/workbench/ws/session/s1#x", "/workbench/ws/session/s1\r\nInjected: 1",
		"/workbench/ws/session/" + strings.Repeat("a", 200), "/workbench/ws/session/s1%2Fextra", "/workbench/api/sessions", "",
		// 超过 4096 字节的连接地址。
		"/workbench/ws/session/s1?workspace=" + strings.Repeat("a", 4100),
	} {
		if id, err := m.NewTicket(bad); err == nil || id != "" {
			t.Errorf("%q 不该签发票据，实际 %q err=%v", bad, id, err)
		} else {
			var e *Error
			if !errors.As(err, &e) || e.Code != CodeBypassForbidden {
				t.Errorf("%q 应以 %s 拒绝，实际 %v", bad, CodeBypassForbidden, err)
			}
		}
	}
	// 工作目录编在查询串里：中文与长路径编出来可以超过 512 字节（T710 前这里是 512，真实目录会被拒）。
	longWorkdir := "/workbench/ws/session/s1?workspace=" + strings.Repeat("%E9%A1%B9%E7%9B%AE", 100) + "&agent=code"
	if len(longWorkdir) <= 512 {
		t.Fatalf("长目录样例太短：%d", len(longWorkdir))
	}
	for _, ok := range []string{target, "/workbench/ws/events", "/workbench/ws/session/abc_DEF-1.2", "/workbench/ws/events?since=9", longWorkdir} {
		if id, err := m.NewTicket(ok); err != nil || len(id) != 64 {
			t.Errorf("%q 应签发票据，实际 %q err=%v", ok, id, err)
		}
	}

	// 没有票据。
	if _, res := wsDial(t, srv, target, srv.URL, "openworker"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("没有票据应 403，实际 %d", res.StatusCode)
	}
	// 伪造的票据。
	if _, res := wsDial(t, srv, target, srv.URL, "openworker", strings.Repeat("0", 64)); res.StatusCode != http.StatusForbidden {
		t.Fatalf("伪造的票据应 403，实际 %d", res.StatusCode)
	}
	// 票据与地址不符：用掉但不放行。
	other, err := m.NewTicket("/workbench/ws/session/s2")
	if err != nil {
		t.Fatal(err)
	}
	if _, res := wsDial(t, srv, target, srv.URL, "openworker", other); res.StatusCode != http.StatusForbidden {
		t.Fatalf("别的地址的票据应 403，实际 %d", res.StatusCode)
	}
	if _, res := wsDial(t, srv, "/workbench/ws/session/s2", srv.URL, "openworker", other); res.StatusCode != http.StatusForbidden {
		t.Fatalf("票据已经用掉，应 403，实际 %d", res.StatusCode)
	}
	// 来源不同源。
	cross, _ := m.NewTicket(target)
	if _, res := wsDial(t, srv, target, "http://evil.example", "openworker", cross); res.StatusCode != http.StatusForbidden {
		t.Fatalf("跨站来源应 403，实际 %d", res.StatusCode)
	}
	// 票据清单里多带一项也不行。
	extra, _ := m.NewTicket(target)
	if _, res := wsDial(t, srv, target, srv.URL, "openworker", extra, "another"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("多带一项子协议应 403，实际 %d", res.StatusCode)
	}
	// 过期的票据。
	m.mu.Lock()
	m.tickets["expired"] = ticket{target: target, expires: time.Now().Add(-time.Second)}
	m.mu.Unlock()
	if _, res := wsDial(t, srv, target, srv.URL, "openworker", "expired"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("过期的票据应 403，实际 %d", res.StatusCode)
	}
	// 不开放的连接地址即使带着有效票据也不行（票据签不出来，用内部的）。
	m.mu.Lock()
	m.tickets["machine"] = ticket{target: "/workbench/ws/machine", expires: time.Now().Add(time.Minute)}
	m.mu.Unlock()
	if _, res := wsDial(t, srv, "/workbench/ws/machine", srv.URL, "openworker", "machine"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("机器通道不开放，应 403，实际 %d", res.StatusCode)
	}
	if hits := sidecarHits(t, m); len(hits) != 0 {
		t.Fatalf("被拒绝的连接不该到侧车：%s", strings.Join(hits, " | "))
	}

	// 没有就绪时不签发票据，连接入口回答 503 workbench_disabled。
	idle, idleSrv := newProxyServer(t, false)
	if id, err := idle.NewTicket(target); err == nil || id != "" {
		t.Error("未启用时不应签发票据")
	}
	if _, res := wsDial(t, idleSrv, target, idleSrv.URL, "openworker", "any"); res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("未启用时连接入口应 503，实际 %d", res.StatusCode)
	}
}

// T705：连接代理完成握手（Accept 由侧车按浏览器的密钥算出）、双向转发，浏览器发给侧车的消息逐条过帧权限。
func TestWebSocketRelay(t *testing.T) {
	m, srv := newProxyServer(t, true)
	_, token, reason := m.endpoint()
	if reason != nil {
		t.Fatal(reason)
	}
	const target = "/workbench/ws/session/s1?agent=code"

	t.Run("握手与原样转发", func(t *testing.T) {
		sidecarHits(t, m)
		ticket, err := m.NewTicket(target)
		if err != nil {
			t.Fatal(err)
		}
		c, res := wsDial(t, srv, target, srv.URL, "openworker", ticket)
		if got := res.Header.Get("Sec-WebSocket-Accept"); got != wsAcceptKey(wsTestKey) || got == "" {
			t.Errorf("应答里的 Sec-WebSocket-Accept 不对：%q", got)
		}
		if got := res.Header.Get("Sec-WebSocket-Protocol"); got != wsSubprotocol {
			t.Errorf("应答的子协议应是 openworker，实际 %q", got)
		}
		for name, values := range res.Header {
			if strings.Contains(strings.Join(values, " ")+name, token) {
				t.Error("握手应答里出现了侧车令牌")
			}
		}
		op, payload := c.read(t) // 侧车连上先推的 hello
		var hello struct {
			Type string `json:"type"`
			Data struct {
				URI string `json:"uri"`
			} `json:"data"`
		}
		if op != 0x1 || json.Unmarshal(payload, &hello) != nil || hello.Type != "hello" || hello.Data.URI != "/ws/session/s1?agent=code" {
			t.Fatalf("hello 不对：opcode=%d payload=%s", op, payload)
		}
		c.sendText(t, `{"type":"user_message","text":"你好","model":"gpt-x"}`)
		c.expectEcho(t, `{"type":"user_message","text":"你好","model":"gpt-x"}`)
		// 分三条分片发的同一条消息：收齐、通过后一起转给侧车。
		c.send(t, 0x1, []byte(`{"type":"user_mes`), false)
		c.send(t, 0x0, []byte(`sage","text":"a`), false)
		c.send(t, 0x0, []byte(`gain"}`), true)
		c.expectEcho(t, `{"type":"user_message","text":"again"}`)
		// ping 与关闭帧原样转发。
		c.send(t, 0x9, []byte("p"), true)
		c.sendText(t, `{"type":"interrupt"}`)
		c.expectEcho(t, `{"type":"interrupt"}`)
		c.send(t, 0x8, []byte{0x03, 0xe8}, true)
		if op, _ = c.read(t); op != 0x8 {
			t.Fatalf("关闭后应收到关闭帧，实际 opcode=%d", op)
		}
		want := []string{
			fmt.Sprintf(`ws open /ws/session/s1?agent=code protocols="openworker, %s"`, token),
			`ws message {"type":"user_message","text":"你好","model":"gpt-x"}`,
			`ws message {"type":"user_message","text":"again"}`,
			`ws message {"type":"interrupt"}`,
		}
		if hits := sidecarHits(t, m); strings.Join(hits, "\n") != strings.Join(want, "\n") {
			t.Fatalf("侧车收到的不对：\n想要 %q\n实际 %q", want, hits)
		}
	})

	t.Run("不放行的消息到不了侧车", func(t *testing.T) {
		sidecarHits(t, m)
		dial := func() *wsClient {
			ticket, err := m.NewTicket(target)
			if err != nil {
				t.Fatal(err)
			}
			c, _ := wsDial(t, srv, target, srv.URL, "openworker", ticket)
			c.read(t) // hello
			return c
		}
		c := dial()
		for _, tc := range []struct{ frame, notice string }{
			{`{"type":"set_mode","mode":"bypass-approvals"}`, "普通对话不能更改执行模式：写入与检查请创建任务"},
			{`{"type":"set_mode","mode":"auto-approve"}`, "普通对话不能更改执行模式：写入与检查请创建任务"},
			{`{"type":"set_mode","mode":"plan"}`, "普通对话不能更改执行模式：写入与检查请创建任务"},
			{`{"type":"approval","decision":"once"}`, "普通对话不开放放行类的决定：写入与检查请创建任务"},
			{`{"type":"approval","decision":"allow"}`, "普通对话不开放放行类的决定：写入与检查请创建任务"},
			{`{"type":"approval","decision":"always_tool"}`, "普通对话不开放放行类的决定：写入与检查请创建任务"},
			{`{"type":"approval","decision":"ALWAYS_TASK"}`, "普通对话不开放放行类的决定：写入与检查请创建任务"},
			{`{"type":"approval"}`, "普通对话不开放放行类的决定：写入与检查请创建任务"},
			{`{"type":"retry"}`, "不能在这里重新触发：请重新发送消息"},
			{`{"type":"directory_response","granted":true,"path":"C:\\","writable":true}`, "普通对话没有项目访问权：写入与检查请创建任务"},
			{`{"type":"plan_response","approved":true,"mode":"code"}`, "普通对话没有项目访问权：写入与检查请创建任务"},
			{`{"type":"tool_response","approved":true}`, "普通对话没有项目访问权：写入与检查请创建任务"},
			{`{"type":"connector_response","approved":true}`, "普通对话没有项目访问权：写入与检查请创建任务"},
			{`{"type":"allow_anyway","name":"run_shell","arguments":{}}`, "普通对话没有项目访问权：写入与检查请创建任务"},
			{`{"type":"team_response","approved":true}`, "普通对话没有项目访问权：写入与检查请创建任务"},
			{`{"type":"items_response","approved":true}`, "普通对话没有项目访问权：写入与检查请创建任务"},
			{`{"type":"telemetry_opt_in"}`, "这种工作台消息不开放：telemetry_opt_in"},
			{`{"decision":"allow"}`, "无法识别的工作台消息"},
			{`not json`, "无法识别的工作台消息"},
		} {
			c.sendText(t, tc.frame)
			c.expectNotice(t, tc.notice)
		}
		// 二进制帧。
		c.send(t, 0x2, []byte{0, 1, 2}, true)
		c.expectNotice(t, "工作台连接只接受文本消息")
		// 被拒绝之后连接仍然可用。
		c.sendText(t, `{"type":"question_response","answer":"用方案 A"}`)
		c.expectEcho(t, `{"type":"question_response","answer":"用方案 A"}`)
		c.sendText(t, `{"type":"approval","decision":"deny"}`)
		c.expectEcho(t, `{"type":"approval","decision":"deny"}`)
		c.sendText(t, `{"type":"set_model","model":"gpt-x"}`)
		c.expectEcho(t, `{"type":"set_model","model":"gpt-x"}`)
		c.send(t, 0x8, []byte{0x03, 0xe8}, true)
		c.read(t)
		want := []string{
			`ws message {"type":"question_response","answer":"用方案 A"}`,
			`ws message {"type":"approval","decision":"deny"}`,
			`ws message {"type":"set_model","model":"gpt-x"}`,
		}
		var got []string
		for _, h := range sidecarHits(t, m) {
			if !strings.HasPrefix(h, "ws open ") {
				got = append(got, h)
			}
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("侧车收到的不对：\n想要 %q\n实际 %q", want, got)
		}
	})

	t.Run("不符合协议的帧关闭连接", func(t *testing.T) {
		ticket, err := m.NewTicket(target)
		if err != nil {
			t.Fatal(err)
		}
		c, _ := wsDial(t, srv, target, srv.URL, "openworker", ticket)
		c.read(t)
		c.sendRaw(t, 0x81, 0x00) // 不带掩码的文本帧：浏览器不会发，只有绕过页面脚本才会出现
		if op, payload := c.read(t); op != 0x8 || len(payload) < 2 || payload[0] != byte(closeProtocol>>8) {
			t.Fatalf("应收到 1002 关闭帧，实际 opcode=%d payload=%x", op, payload)
		}

		ticket, _ = m.NewTicket(target)
		c, _ = wsDial(t, srv, target, srv.URL, "openworker", ticket)
		c.read(t)
		c.send(t, 0x0, []byte(`{"type":"user_message"}`), true) // 没有开头的续帧
		if op, payload := c.read(t); op != 0x8 || payload[0] != byte(closeProtocol>>8) {
			t.Fatalf("没有开头的续帧应 1002，实际 opcode=%d payload=%x", op, payload)
		}

		ticket, _ = m.NewTicket(target)
		c, _ = wsDial(t, srv, target, srv.URL, "openworker", ticket)
		c.read(t)
		// 声明 20 MiB 正文的帧（上限与侧车相同，16 MiB）：读完帧头就关闭，不读正文。
		head := []byte{0x81, 0x80 | 127, 0, 0, 0, 0, 0x01, 0x40, 0x00, 0x00, 1, 2, 3, 4}
		if _, err := c.conn.Write(head); err != nil {
			t.Fatal(err)
		}
		if op, payload := c.read(t); op != 0x8 || payload[0] != byte(1009>>8) {
			t.Fatalf("过大的消息应 1009，实际 opcode=%d payload=%x", op, payload)
		}

		// 分片累计超过上限（17 个 1 MiB 的分片）：同样 1009，侧车一个字节都收不到。
		sidecarHits(t, m)
		ticket, _ = m.NewTicket(target)
		c, _ = wsDial(t, srv, target, srv.URL, "openworker", ticket)
		c.read(t)
		chunk := bytes.Repeat([]byte("a"), 1<<20)
		for i := range 17 {
			opcode := byte(0x1)
			if i > 0 {
				opcode = 0x0
			}
			c.sendQuiet(opcode, chunk, false)
		}
		if op, payload := c.read(t); op != 0x8 || payload[0] != byte(1009>>8) {
			t.Fatalf("分片累计过大的消息应 1009，实际 opcode=%d payload=%x", op, payload)
		}
		if hits := sidecarHits(t, m); len(hits) != 1 || !strings.HasPrefix(hits[0], "ws open ") {
			t.Fatalf("过大的分片消息不该到侧车：%q", hits)
		}
	})

	t.Run("事件流只读", func(t *testing.T) {
		sidecarHits(t, m)
		const events = "/workbench/ws/events"
		ticket, err := m.NewTicket(events)
		if err != nil {
			t.Fatal(err)
		}
		c, _ := wsDial(t, srv, events, srv.URL, "openworker", ticket)
		if op, payload := c.read(t); op != 0x1 || !strings.Contains(string(payload), `"automation_run_started"`) {
			t.Fatalf("应收到侧车推的事件，实际 opcode=%d payload=%s", op, payload)
		}
		c.sendText(t, `{"type":"user_message","text":"不该到侧车"}`)
		c.sendText(t, `{"type":"approval","decision":"allow"}`)
		// 丢弃不提示：发一条会被回显不了的消息之后，连接应当仍然可用，并且没有任何回音或提示。
		c.send(t, 0x9, []byte("p"), true)
		c.send(t, 0x8, []byte{0x03, 0xe8}, true)
		if op, _ := c.read(t); op != 0x8 {
			t.Fatalf("关闭后应收到关闭帧（中间不该有别的帧），实际 opcode=%d", op)
		}
		hits := sidecarHits(t, m)
		if len(hits) != 1 || !strings.HasPrefix(hits[0], `ws open /ws/events protocols="openworker, `) {
			t.Fatalf("事件流只该有一次连接，不该收到数据帧：%q", hits)
		}
	})
}
