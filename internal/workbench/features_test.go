package workbench

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// 外联开关快照与按版本修改（T711，补丁 0008）：默认全关、九项齐全并带外发范围；修改要核对版本、
// 开启要确认、由 TGW 管理的项不能改；侧车的拒绝原样带回。

type outboundTestSnapshot struct {
	Version  int `json:"version"`
	Features []struct {
		Key     string `json:"key"`
		Title   string `json:"title"`
		Enabled bool   `json:"enabled"`
		Managed bool   `json:"managed"`
		Scope   struct {
			Data      string `json:"data"`
			Recipient string `json:"recipient"`
			Effect    string `json:"effect"`
		} `json:"scope"`
	} `json:"features"`
}

func startFeatureManager(t *testing.T) *Manager {
	t.Helper()
	pkg, state := newFakePackage(t, "0.4.0")
	m := newTestManager(pkg, state, "")
	t.Cleanup(m.Stop)
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("启动失败：%v", err)
	}
	return m
}

func readOutbound(t *testing.T, m *Manager) outboundTestSnapshot {
	t.Helper()
	body, err := m.OutboundSettings(context.Background())
	if err != nil {
		t.Fatalf("读取外联设置失败：%v", err)
	}
	var snap outboundTestSnapshot
	if err := json.Unmarshal(body, &snap); err != nil {
		t.Fatalf("外联设置不是合法的 JSON：%v（%s）", err, body)
	}
	return snap
}

func updateOutbound(t *testing.T, m *Manager, body string) (int, string, string) {
	t.Helper()
	status, raw, err := m.UpdateOutboundSettings(context.Background(), []byte(body))
	if err != nil {
		t.Fatalf("更新外联设置失败：%v", err)
	}
	var e struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &e)
	return status, e.Error.Code, string(raw)
}

func enableOutbound(t *testing.T, m *Manager, version int, keys ...string) {
	t.Helper()
	changes := map[string]map[string]any{}
	for _, k := range keys {
		changes[k] = map[string]any{"enabled": true, "confirm": true}
	}
	raw, _ := json.Marshal(map[string]any{"version": version, "outbound": changes})
	status, body, err := m.UpdateOutboundSettings(context.Background(), raw)
	if err != nil || status != 200 {
		t.Fatalf("开启 %v 失败：status=%d err=%v body=%s", keys, status, err, body)
	}
}

func wantWorkbenchCode(t *testing.T, err *Error, code string) {
	t.Helper()
	if err == nil || err.Code != code {
		t.Fatalf("应返回 %s，实际 %v", code, err)
	}
}

func TestOutboundSettingsReadAndUpdate(t *testing.T) {
	m := startFeatureManager(t)
	snap := readOutbound(t, m)
	wantKeys := []string{"auto_update", "telemetry", "cloud_account", "connectors", "remote_machines",
		"cloud_machines", "downloads", "web_search", "voice"}
	if snap.Version != 0 || len(snap.Features) != len(wantKeys) {
		t.Fatalf("默认快照应是版本 0、九项外联：%+v", snap)
	}
	for i, f := range snap.Features {
		if f.Key != wantKeys[i] {
			t.Errorf("第 %d 项应是 %s，实际 %s", i, wantKeys[i], f.Key)
		}
		if f.Enabled {
			t.Errorf("%s 默认应关闭", f.Key)
		}
		if f.Managed != (f.Key == "auto_update") {
			t.Errorf("%s 的 managed 不对：%v", f.Key, f.Managed)
		}
		if f.Title == "" || f.Scope.Data == "" || f.Scope.Recipient == "" || f.Scope.Effect == "" {
			t.Errorf("%s 缺少名称或外发范围：%+v", f.Key, f)
		}
	}

	cases := []struct {
		name, body, code string
		status           int
	}{
		{"开启缺确认", `{"version":0,"outbound":{"web_search":{"enabled":true}}}`, "confirm_required", 400},
		{"版本不符", `{"version":5,"outbound":{"web_search":{"enabled":true,"confirm":true}}}`, "version_conflict", 409},
		{"由 TGW 管理的项", `{"version":0,"outbound":{"auto_update":{"enabled":true,"confirm":true}}}`, "managed_by_tgw", 422},
		{"未知外联项", `{"version":0,"outbound":{"bogus":{"enabled":true,"confirm":true}}}`, "unknown_feature", 400},
		{"开关不是布尔值", `{"version":0,"outbound":{"web_search":{"enabled":"yes"}}}`, "outbound_error", 400},
		{"正文不是 JSON", `not json`, "invalid_request", 400},
	}
	for _, c := range cases {
		status, code, raw := updateOutbound(t, m, c.body)
		if status != c.status || code != c.code {
			t.Errorf("%s：应 %d %s，实际 %d %s：%s", c.name, c.status, c.code, status, code, raw)
		}
	}
	if snap := readOutbound(t, m); snap.Version != 0 {
		t.Fatalf("被拒绝的修改不应改变版本：%+v", snap)
	}

	status, _, raw := updateOutbound(t, m, `{"version":0,"outbound":{"web_search":{"enabled":true,"confirm":true}}}`)
	if status != 200 {
		t.Fatalf("确认后开启应 200，实际 %d：%s", status, raw)
	}
	snap = readOutbound(t, m)
	if snap.Version != 1 {
		t.Fatalf("修改后版本应是 1：%+v", snap)
	}
	for _, f := range snap.Features {
		if f.Enabled != (f.Key == "web_search") {
			t.Errorf("只有 web_search 应开启，%s 是 %v", f.Key, f.Enabled)
		}
	}
	// 关闭不需要确认，版本再加一。
	status, _, raw = updateOutbound(t, m, `{"version":1,"outbound":{"web_search":{"enabled":false}}}`)
	if status != 200 {
		t.Fatalf("关闭应 200，实际 %d：%s", status, raw)
	}
	snap = readOutbound(t, m)
	if snap.Version != 2 {
		t.Fatalf("关闭后版本应是 2：%+v", snap)
	}
	for _, f := range snap.Features {
		if f.Enabled {
			t.Errorf("关闭后不应有开启项，%s 仍是开启", f.Key)
		}
	}
}

func TestFeatureActionFixedRange(t *testing.T) {
	ctx := context.Background()
	m := startFeatureManager(t)
	call := func(feature, action, body string) (int, string, *Error) {
		status, raw, err := m.FeatureAction(ctx, feature, action, []byte(body))
		return status, string(raw), err
	}
	fail := func(feature, action, body, code string) {
		t.Helper()
		_, _, err := call(feature, action, body)
		wantWorkbenchCode(t, err, code)
	}

	// 默认全关：三个固定动作都被 TGW 的开关检查拦下，到不了侧车。
	for _, c := range []struct{ feature, action, body string }{
		{"web_search", "search", `{"query":"x"}`},
		{"downloads", "install_tool", `{"name":"rg"}`},
		{"cloud_account", "sign_in", ``},
	} {
		fail(c.feature, c.action, c.body, CodeFeatureDisabled)
	}
	// 未知能力 404；已知能力里固定表没有的动作一律 not_wired，不会转发到任意路径。
	fail("bogus", "search", `{"query":"x"}`, CodeNotFound)
	fail("web_search", "delete", `{}`, CodeNotWired)
	fail("web_search", "proxy", `{"url":"https://evil.example"}`, CodeNotWired)
	fail("telemetry", "send", `{}`, CodeNotWired)
	fail("connectors", "send", `{}`, CodeNotWired)
	fail("auto_update", "install", `{}`, CodeNotWired)
	fail("voice", "transcribe", `{}`, CodeNotWired)
	if hits := sidecarHits(t, m); len(hits) != 0 {
		t.Fatalf("被拦下的动作不应到达侧车：%v", hits)
	}

	enableOutbound(t, m, 0, "web_search", "downloads", "cloud_account")
	sidecarHits(t, m) // 清掉开启时的那次 PATCH 记录

	// 白名单正文：多余字段、空搜索词、超长搜索词、越界的 maxResults、不是 JSON 都拒绝。
	for _, c := range []struct{ feature, action, body string }{
		{"web_search", "search", `{"query":"x","url":"https://evil.example"}`},
		{"web_search", "search", `{"query":"   "}`},
		{"web_search", "search", `{"query":"` + strings.Repeat("a", 401) + `"}`},
		{"web_search", "search", `{"query":"x","maxResults":0}`},
		{"web_search", "search", `{"query":"x","maxResults":11}`},
		{"web_search", "search", `not json`},
		{"web_search", "search", ``},
		{"downloads", "install_tool", `{"name":"rg","url":"https://evil.example"}`},
		{"downloads", "install_tool", `{"name":"  "}`},
		{"downloads", "install_tool", `{}`},
		{"cloud_account", "sign_in", `{"redirect":"https://evil.example"}`},
	} {
		_, _, err := call(c.feature, c.action, c.body)
		wantWorkbenchCode(t, err, CodeInvalidRequest)
	}
	if hits := sidecarHits(t, m); len(hits) != 0 {
		t.Fatalf("正文不合格的动作不应到达侧车：%v", hits)
	}

	// 合格的动作只把白名单字段转发到侧车的固定路径：搜索词去掉首尾空白，按字符数计长。
	status, raw, err := call("web_search", "search", `{"query":"  联网 测试  ","maxResults":3}`)
	if err != nil || status != 200 {
		t.Fatalf("搜索应 200：status=%d err=%v body=%s", status, err, raw)
	}
	var echoed struct {
		Echo map[string]any `json:"echo"`
	}
	if json.Unmarshal([]byte(raw), &echoed) != nil || len(echoed.Echo) != 2 ||
		echoed.Echo["query"] != "联网 测试" || echoed.Echo["maxResults"] != float64(3) {
		t.Errorf("侧车收到的正文只应有 query 与 maxResults：%s", raw)
	}
	long := strings.Repeat("搜", 400)
	if status, raw, err := call("web_search", "search", `{"query":"`+long+`"}`); err != nil || status != 200 {
		t.Errorf("400 个汉字（800 字节）的搜索词应可用：status=%d err=%v body=%s", status, err, raw)
	}
	if status, raw, err := call("downloads", "install_tool", `{"name":" rg "}`); err != nil || status != 200 || string(raw) != `{"echo":{"name":"rg"}}` {
		t.Errorf("安装工具应只转发 name：status=%d err=%v body=%s", status, err, raw)
	}
	if status, raw, err := call("cloud_account", "sign_in", ``); err != nil || status != 200 || string(raw) != `{"echo":{}}` {
		t.Errorf("登录动作应转发空对象：status=%d err=%v body=%s", status, err, raw)
	}
	if status, raw, err := call("cloud_account", "sign_in", `{}`); err != nil || status != 200 || string(raw) != `{"echo":{}}` {
		t.Errorf("登录动作接受 {}：status=%d err=%v body=%s", status, err, raw)
	}
	hits := sidecarHits(t, m)
	want := []string{
		`feature web_search/search {"query":"联网 测试","maxResults":3}`,
		`feature web_search/search {"query":"` + long + `"}`,
		`feature downloads/install_tool {"name":"rg"}`,
		`feature cloud_account/sign_in {}`,
		`feature cloud_account/sign_in {}`,
	}
	if len(hits) != len(want) {
		t.Fatalf("侧车应收到 %d 个动作，实际 %d：%v", len(want), len(hits), hits)
	}
	for i := range want {
		if hits[i] != want[i] {
			t.Errorf("第 %d 个动作不对：\n  实际 %s\n  想要 %s", i, hits[i], want[i])
		}
	}
}

// 工作台没有运行（未启用）时，读设置、改设置与固定动作都返回 workbench_disabled，不发任何请求。
func TestOutboundSettingsNotReady(t *testing.T) {
	off := New(Options{})
	ctx := context.Background()
	if _, err := off.OutboundSettings(ctx); err == nil || err.Code != CodeDisabled {
		t.Errorf("未启用时读设置应 workbench_disabled，实际 %v", err)
	}
	if _, _, err := off.UpdateOutboundSettings(ctx, []byte(`{}`)); err == nil || err.Code != CodeDisabled {
		t.Errorf("未启用时改设置应 workbench_disabled，实际 %v", err)
	}
	if _, _, err := off.FeatureAction(ctx, "web_search", "search", []byte(`{"query":"x"}`)); err == nil || err.Code != CodeDisabled {
		t.Errorf("未启用时动作应 workbench_disabled，实际 %v", err)
	}
}
