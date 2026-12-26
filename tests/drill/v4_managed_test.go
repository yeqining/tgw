package drill

// T504 的真实启用复验。tasks.md：「T504 在组件尚未交付时允许用测试清单验证缺件和迁移，真实启用须在
// T505a 自检通过后复验」。这里用 T505a 构建出的真实发行包（third_party/openworker/dist/ 下的
// tgw-openworker.exe、openworker-harness.exe、openworker-manifest.json），宿主真的启动 runner 做握手。
//
// 受管引擎按「tgw.exe 同目录的发行清单」发现，所以本演练把构建出的 tgw.exe 与发行包复制进一个独立目录，
// 从那里另起一个 TGW 进程（自己的数据目录与端口）。不改动 dist/ 本身，不碰共用实例和使用者正在运行的实例。
//
// 发行包不在时跳过（没有 Rust 工具链的开发环境照常跑其余演练）；在的时候，缺件或自检不为 ok 即失败。

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"tgw/internal/agent"
)

// managedDist 是 T505a 的发行包目录里三个文件。
type managedDist struct{ dir string }

// distManagedDir 是发行包目录。
func distManagedDir() string {
	return filepath.Join(repoRoot(), "third_party", "openworker", "dist")
}

// requireManagedDist 确认发行包齐全；不在时跳过本演练。
func requireManagedDist(t *testing.T) managedDist {
	t.Helper()
	dir := distManagedDir()
	for _, name := range []string{agent.ManagedHostFile, agent.ManagedRunnerFile, agent.ManagedManifestFile} {
		if st, err := os.Stat(filepath.Join(dir, name)); err != nil || st.IsDir() {
			t.Skipf("没有发行包（缺 %s）；先运行 scripts/openworker-build.ps1。跳过", name)
		}
	}
	return managedDist{dir: dir}
}

// startManagedGateway 把 tgw.exe 与发行包复制进一个独立目录，从那里启动一个 TGW 进程。
// 受管引擎按「tgw.exe 同目录的发行清单」发现，所以启动的必须是发行目录里的这一份，不是共用的 tgwBin。
func startManagedGateway(t *testing.T, dist managedDist) (*gateway, string, string) {
	t.Helper()
	return startManagedGatewayBinary(t, dist, tgwBin)
}

func startManagedGatewayBinary(t *testing.T, dist managedDist, bin string) (*gateway, string, string) {
	t.Helper()
	dir := t.TempDir()
	for _, src := range []string{bin, filepath.Join(dist.dir, agent.ManagedHostFile), filepath.Join(dist.dir, agent.ManagedRunnerFile), filepath.Join(dist.dir, agent.ManagedManifestFile)} {
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatalf("读取 %s 失败：%v", src, err)
		}
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(src)), data, 0o755); err != nil {
			t.Fatalf("写入 %s 失败：%v", filepath.Base(src), err)
		}
	}
	exe := filepath.Join(dir, filepath.Base(bin))
	g, err := startGatewayExe(exe, filepath.Join(dir, "data"), "127.0.0.1", freePort())
	if err != nil {
		t.Fatalf("启动带发行包的 TGW 失败：%v", err)
	}
	return g, dir, exe
}

type drillManagedView struct {
	Version      string   `json:"version"`
	Protocol     int      `json:"protocol"`
	SelfTest     string   `json:"selfTest"`
	Reason       string   `json:"reason"`
	Capabilities []string `json:"capabilities"`
}

type drillManagedAgent struct {
	ID      int64             `json:"id"`
	Kind    string            `json:"kind"`
	Enabled bool              `json:"enabled"`
	Managed *drillManagedView `json:"managed"`
	Key     *struct {
		ID int64 `json:"id"`
	} `json:"key"`
	Main *struct {
		GroupID int64 `json:"groupId"`
	} `json:"main"`
	Sub *struct {
		GroupID int64 `json:"groupId"`
	} `json:"subagent"`
}

func drillErrCode(body []byte) string {
	var e struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &e)
	return e.Error.Code
}

func waitPortFreeDrill(port int) {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 200*time.Millisecond)
		if err != nil {
			return
		}
		c.Close()
		time.Sleep(100 * time.Millisecond)
	}
}

// TestV4DrillManagedRealPackage 用真实发行包验证受管 kind 的发现、登记、启用与自检失败禁用。
func TestV4DrillManagedRealPackage(t *testing.T) {
	skipLegacyScheduler(t)
	dist := requireManagedDist(t)
	g, dir, exe := startManagedGateway(t, dist)

	get := func(id int64) drillManagedAgent {
		var a drillManagedAgent
		r := g.api(http.MethodGet, fmt.Sprintf("/api/agents/%d", id), nil, &a)
		if r.status != http.StatusOK {
			t.Fatalf("读取受管 agent 失败：status=%d body=%s", r.status, r.body)
		}
		return a
	}
	enable := func(id, group int64, ackRisk bool) (int, string) {
		r := g.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/enable", id), map[string]any{
			"ackUnattended": true, "ackManagedRisk": ackRisk, "mainGroupId": group}, nil)
		return r.status, drillErrCode(r.body)
	}

	// 1. 发现：扫描返回的 managed 来自真实的宿主（它真的启动 runner 做了一次握手）。
	var scan struct {
		Found []struct {
			Kind string `json:"kind"`
		} `json:"found"`
		Managed *drillManagedView `json:"managed"`
	}
	if r := g.api(http.MethodPost, "/api/agents/scan", nil, &scan); r.status != http.StatusOK {
		t.Fatalf("扫描失败：status=%d body=%s", r.status, r.body)
	}
	if scan.Managed == nil {
		t.Fatal("扫描没有返回 managed：发行包没有被识别")
	}
	if m := scan.Managed; m.SelfTest != "ok" {
		t.Fatalf("真实发行包的自检应 ok，实测 %s：%s", m.SelfTest, m.Reason)
	}
	var mf agent.Manifest
	raw, err := os.ReadFile(filepath.Join(dir, agent.ManagedManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &mf); err != nil {
		t.Fatal(err)
	}
	if m := scan.Managed; m.Version != mf.EngineVersion || m.Protocol != mf.Protocol || strings.Join(m.Capabilities, ",") != strings.Join(mf.Capabilities, ",") {
		t.Errorf("managed 与发行清单不一致：got %+v；清单 version=%s protocol=%d capabilities=%v", m, mf.EngineVersion, mf.Protocol, mf.Capabilities)
	}
	for _, f := range scan.Found {
		if f.Kind == "openworker" {
			t.Error("受管种类不按名字扫描，不应出现在扫描结果里")
		}
	}

	// 2. 登记：不必带 exePath；一个库只有一份受管引擎。
	var created struct {
		ID int64 `json:"id"`
	}
	r := g.api(http.MethodPost, "/api/agents", map[string]any{"kind": "openworker", "name": "ow-real"}, &created)
	if r.status != http.StatusCreated {
		t.Fatalf("登记受管 agent 应 201：%d %s", r.status, r.body)
	}
	id := created.ID
	if a := get(id); a.Kind != "openworker" || a.Managed == nil || a.Managed.SelfTest != "ok" {
		t.Fatalf("登记后的 agent 不对：%+v", a)
	}
	r = g.api(http.MethodPost, "/api/agents", map[string]any{"kind": "openworker", "name": "ow-real-2"}, nil)
	if r.status != http.StatusConflict || drillErrCode(r.body) != "managed_already_registered" {
		t.Errorf("重复登记应 409 managed_already_registered：%d %s", r.status, r.body)
	}

	// 3. 启用：缺风险确认被拒且不留痕迹；齐备后成功，Key 只绑主组。
	// 上游与组要建在本演练的网关实例上（共用的 mustCreate 用的是全局 gw）。
	create := func(path string, body any) int64 {
		var v struct {
			ID int64 `json:"id"`
		}
		r := g.api(http.MethodPost, path, body, &v)
		if r.status >= 300 || v.ID == 0 {
			t.Fatalf("POST %s 失败：status=%d body=%s", path, r.status, r.body)
		}
		return v.ID
	}
	up := create("/api/upstreams", map[string]any{"name": "ow-up", "baseUrl": fakeA.base, "protocol": "openai", "credential": "sk-drill-ow", "models": []string{modelFake}})
	group := create("/api/groups", map[string]any{"modelName": "ow-real-model", "members": []map[string]any{
		{"upstreamId": up, "upstreamModel": modelFake, "weight": 1}}})
	if status, code := enable(id, group, false); status != http.StatusUnprocessableEntity || code != "managed_risk_ack_required" {
		t.Errorf("缺 ackManagedRisk 应 422 managed_risk_ack_required：%d %s", status, code)
	}
	if a := get(id); a.Enabled || a.Key != nil {
		t.Errorf("被拒绝的启用不应留下痕迹：%+v", a)
	}
	if status, code := enable(id, group, true); status != http.StatusOK {
		t.Fatalf("启用真实发行包的受管 agent 失败：%d %s", status, code)
	}
	a := get(id)
	if !a.Enabled || a.Key == nil || a.Main == nil || a.Main.GroupID != group || a.Sub != nil {
		t.Fatalf("启用后的状态不对：%+v", a)
	}

	// 4. 重启（同一目录、同一数据目录）：仍是启用状态，自检仍然 ok。
	port, dataDir := g.port, g.dataDir
	stopProcess(g.cmd)
	waitPortFreeDrill(port)
	g, err = startGatewayExe(exe, dataDir, "127.0.0.1", port)
	if err != nil {
		t.Fatalf("带发行包的 TGW 重启失败：%v", err)
	}
	if a := get(id); !a.Enabled || a.Managed == nil || a.Managed.SelfTest != "ok" {
		t.Fatalf("重启后受管 agent 应仍启用且自检 ok：%+v", a)
	}

	// 5. 包坏了：runner 被换后自检变 missing，启用被拒；包修好后恢复。
	runner := filepath.Join(dir, agent.ManagedRunnerFile)
	good, err := os.ReadFile(runner)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(runner, []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	if a := get(id); a.Managed == nil || a.Managed.SelfTest != "missing" {
		t.Fatalf("runner 被换后自检应 missing：%+v", a.Managed)
	}
	if r := g.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/disable", id), nil, nil); r.status != http.StatusOK {
		t.Fatalf("停用失败：%d %s", r.status, r.body)
	}
	if status, code := enable(id, group, true); status != http.StatusUnprocessableEntity || code != "managed_self_test_failed" {
		t.Errorf("自检失败时启用应 422 managed_self_test_failed：%d %s", status, code)
	}
	if err := os.WriteFile(runner, good, 0o755); err != nil {
		t.Fatal(err)
	}
	if status, code := enable(id, group, true); status != http.StatusOK {
		t.Fatalf("包修好后启用应成功：%d %s", status, code)
	}

	// 本演练的网关是自己启动的：t.TempDir() 在 TestMain 收尾之前清理，所以在这里先停进程，
	// 否则数据目录里的 tgw.db 还被占着，清理失败会让整个用例判失败。
	stopProcess(g.cmd)
}
