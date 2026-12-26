package drill

// T705（008）：真实进程里的工作台入口。没有启用时 /workbench/ 是「未启用」的说明页，/workbench/api/ 与连接入口
// 一律 503 workbench_disabled，连接票据不签发；看板与网关照常；不创建工作台状态目录，也不拉起侧车。

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func workbenchErrorCode(t *testing.T, body []byte) string {
	t.Helper()
	var out struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.Error.Code == "" {
		t.Fatalf("响应不是看板错误体：%v（%s）", err, body)
	}
	return out.Error.Code
}

func TestV5DrillWorkbenchEntryDisabled(t *testing.T) {
	dir := t.TempDir()
	port := freePort()
	g, err := startGateway(dir, "127.0.0.1", port)
	if err != nil {
		t.Fatal(err)
	}
	defer stopProcess(g.cmd)
	page := func(method, path, body string, headers map[string]string) resp {
		return send(g.client, method, g.base+path, []byte(body), headers)
	}
	html := map[string]string{"Accept": "text/html,application/xhtml+xml"}
	session := map[string]string{"X-TGW-Session": g.token}

	// 看板照常。
	if r := page(http.MethodGet, "/", "", html); r.status != http.StatusOK {
		t.Fatalf("看板首页实际 %d：%s", r.status, r.body)
	}

	// /workbench/ 是说明页：说明未启用、网关不受影响，并链接回看板的工作台入口；不缓存。
	for _, path := range []string{"/workbench/", "/workbench/s/s1"} {
		r := page(http.MethodGet, path, "", html)
		body := string(r.body)
		if r.status != http.StatusServiceUnavailable || !strings.Contains(body, "任务工作台未启用") ||
			!strings.Contains(body, `href="/workbench"`) || !strings.Contains(body, `href="/"`) ||
			!strings.HasPrefix(r.header.Get("Content-Type"), "text/html") || r.header.Get("Cache-Control") != "no-store" {
			t.Errorf("未启用时 %s 应是说明页，实际 %d：%s（头 %v）", path, r.status, body, r.header)
		}
	}

	// 接口与连接入口：503 workbench_disabled，不伪装成空结果。
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/workbench/api/sessions"}, {http.MethodGet, "/workbench/api/automations"},
		{http.MethodPost, "/workbench/api/sessions/s1"}, {http.MethodGet, "/workbench/ws/session/s1"},
	} {
		r := page(c.method, c.path, `{}`, session)
		if r.status != http.StatusServiceUnavailable || workbenchErrorCode(t, r.body) != "workbench_disabled" {
			t.Errorf("未启用时 %s %s 应 503 workbench_disabled，实际 %d：%s", c.method, c.path, r.status, r.body)
		}
	}

	// 连接票据：没有会话凭证不签发；有凭证但未启用时说明原因。
	const good = `{"target":"/workbench/ws/session/s1"}`
	if r := page(http.MethodPost, "/api/workbench/ws-ticket", good, nil); r.status != http.StatusUnauthorized || workbenchErrorCode(t, r.body) != "missing_session" {
		t.Errorf("没有会话凭证不应签发票据，实际 %d：%s", r.status, r.body)
	}
	if r := page(http.MethodPost, "/api/workbench/ws-ticket", good, session); r.status != http.StatusServiceUnavailable || workbenchErrorCode(t, r.body) != "workbench_disabled" {
		t.Errorf("未启用时不应签发票据，实际 %d：%s", r.status, r.body)
	}

	// Host 不是本机地址：拒绝。
	req, _ := http.NewRequest(http.MethodGet, g.base+"/workbench/", nil)
	req.Host = "evil.example"
	res, err := g.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, 512)
	n, _ := res.Body.Read(raw)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden || workbenchErrorCode(t, raw[:n]) != "forbidden_host" {
		t.Errorf("Host 不是本机地址应 403 forbidden_host，实际 %d：%s", res.StatusCode, raw[:n])
	}

	// 状态接口（T707）：真实进程里如实报告未启用与组件缺失（演练用的程序旁边没有侧车包）。
	var status struct {
		State      string `json:"state"`
		Code       string `json:"code"`
		Components struct {
			OK   bool   `json:"ok"`
			Code string `json:"code"`
		} `json:"components"`
	}
	if r := page(http.MethodGet, "/api/workbench", "", nil); r.status != http.StatusOK || json.Unmarshal(r.body, &status) != nil ||
		status.State != "stopped" || status.Code != "" || status.Components.OK || status.Components.Code != "component_missing" {
		t.Errorf("GET /api/workbench 应报告 stopped 与组件缺失，实际 %d：%s", r.status, r.body)
	}

	// 没有启用就没有工作台状态目录。
	if _, err := os.Stat(filepath.Join(dir, "workbench")); !os.IsNotExist(err) {
		t.Errorf("未启用时不应创建工作台状态目录（err=%v）", err)
	}

	// 侧车回调 TGW 的内部服务（T706）在真实进程里挂上了，但工作台没有运行：没有有效令牌，一律 401，读不到任何东西。
	for _, c := range []struct{ method, path, body, token string }{
		{http.MethodPost, "/internal/workbench/evaluate", `{"version":1,"tasks":[]}`, "guess"},
		{http.MethodPost, "/internal/workbench/evaluate", `{"version":1,"tasks":[]}`, ""},
		{http.MethodPost, "/internal/workbench/evidence", `{"kind":"calls","action":"a1","execution":"ow-1/1"}`, "guess"},
	} {
		headers := map[string]string{}
		if c.token != "" {
			headers["X-TGW-Workbench-Token"] = c.token
		}
		if r := page(c.method, c.path, c.body, headers); r.status != http.StatusUnauthorized || workbenchErrorCode(t, r.body) != "unauthorized" {
			t.Errorf("工作台没有运行时 %s 应 401 unauthorized，实际 %d：%s", c.path, r.status, r.body)
		}
	}
}
