package integration

// T504 的用例：受管 kind 的发现、登记、启用与各条拒绝规则。夹具在 v4_managed_fixture_test.go。
// 每个用例造一个发行包目录并交给 e.Admin.ManagedDir；测试宿主的行为由 t.Setenv 设的环境变量控制
//（宿主是子进程，继承本进程的环境；所以这些用例不能并行）。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tgw/internal/model"
)

// managedAgentJSON 是 agent 对象加上受管种类的 managed 字段。002 的 agentJSON 不动。
type managedAgentJSON struct {
	agentJSON
	Managed *managedJSON `json:"managed"`
}

// useManaged 让测试环境从 fm.Dir 发现受管引擎。
func (e *Env) useManaged(fm *fakeManaged) { e.Admin.ManagedDir = fm.Dir }

// scanResponse 是 POST /api/agents/scan 的响应。
type scanResponse struct {
	Found      []json.RawMessage `json:"found"`
	Registered []int64           `json:"registered"`
	Managed    *managedJSON      `json:"managed"`
}

// getManagedAgent 取 agent 对象（带 managed 字段）并断言 200。
func (e *Env) getManagedAgent(id int64) *managedAgentJSON {
	e.t.Helper()
	r := e.API("GET", "/api/agents/"+itoa(id), nil)
	e.wants(r, 200, "取 agent")
	var a managedAgentJSON
	e.decode(r, &a)
	return &a
}

// scanManaged 调一次扫描并断言 200。
func (e *Env) scanManaged(body any) scanResponse {
	e.t.Helper()
	r := e.API("POST", "/api/agents/scan", body)
	e.wants(r, 200, "扫描")
	var v scanResponse
	e.decode(r, &v)
	return v
}

// managedGroup 建一个 token group 供启用时绑定，返回 id。
func (e *Env) managedGroup(t *testing.T) int64 {
	t.Helper()
	up := e.AddUpstream("ow-up", e.FakeUpstream("ow-up", "openai").URL(), model.ProtocolOpenAI, modelFake)
	return e.AddGroup("ow-model", Member{Upstream: up, Model: modelFake})
}

// registerManaged 登记一个受管 agent（自检通过的前提下），返回 id。
func (e *Env) registerManaged(t *testing.T, name string) int64 {
	t.Helper()
	r := e.API("POST", "/api/agents", map[string]any{"kind": "openworker", "name": name})
	if r.Status != 201 {
		t.Fatalf("登记受管 agent 应 201：%d %s", r.Status, r.Body)
	}
	var a managedAgentJSON
	e.decode(r, &a)
	return a.ID
}

// enableManaged 带齐两项确认启用受管 agent。
func (e *Env) enableManaged(t *testing.T, id, group int64) {
	t.Helper()
	r := e.API("POST", "/api/agents/"+itoa(id)+"/enable",
		map[string]any{"ackUnattended": true, "ackManagedRisk": true, "mainGroupId": group})
	if r.Status != 200 {
		t.Fatalf("启用受管 agent 应 200：%d %s", r.Status, r.Body)
	}
}

// errCode 返回错误响应的 code。
func errCode(e *Env, r Resp) string { return e.decodeErr(r).Error.Code }

// TestV4ManagedScan 只从发行清单的固定位置发现：请求里的 paths 被忽略，别处的同名程序不算数。
func TestV4ManagedScan(t *testing.T) {
	e := New(t)

	// 包里没有引擎：managed 是 null，即使请求指定了「扫描目录」。
	e.Admin.ManagedDir = t.TempDir()
	if r := e.scanManaged(map[string]any{"paths": []string{t.TempDir()}}); r.Managed != nil {
		t.Fatalf("包里没有引擎时 managed 应为 null：%+v", r.Managed)
	}

	// 包里有引擎且自检通过。
	fm := newFakeManaged(t)
	e.useManaged(fm)
	r := e.scanManaged(map[string]any{"paths": []string{t.TempDir()}})
	if r.Managed == nil {
		t.Fatal("包里有引擎时 managed 不应为 null")
	}
	m := *r.Managed
	if m.SelfTest != "ok" || m.Version != "0.1.0-beta.7" || m.Protocol != 1 || m.Reason != "" {
		t.Errorf("自检应为 ok：%+v", m)
	}
	if len(m.Capabilities) != 1 || m.Capabilities[0] != "application_callbacks" {
		t.Errorf("能力：%v", m.Capabilities)
	}

	// 诱饵目录里放一个同名的宿主，但没有 runner 与清单：如果被扫到，结果会是 missing。
	decoy := t.TempDir()
	data, err := os.ReadFile(filepath.Join(fm.Dir, managedHostFile()))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(decoy, managedHostFile()), data, 0o755); err != nil {
		t.Fatal(err)
	}
	r = e.scanManaged(map[string]any{"paths": []string{decoy}})
	if r.Managed == nil || r.Managed.SelfTest != "ok" {
		t.Fatalf("应从发行包发现、不受请求里的 paths 影响，得到：%+v", r.Managed)
	}

	// found 里不出现受管种类：它不按名字扫描。
	for _, raw := range r.Found {
		if strings.Contains(string(raw), "openworker") {
			t.Errorf("found 里不应有受管种类：%s", raw)
		}
	}
}

// TestV4ManagedSelfTestStates 四种自检结果在看板上的呈现，以及自检不落库、每次现算。
func TestV4ManagedSelfTestStates(t *testing.T) {
	// ok：登记后每次读取现算。
	e := New(t)
	fm := newFakeManaged(t)
	e.useManaged(fm)
	id := e.registerManaged(t, "ow")
	a := e.getManagedAgent(id)
	if a.Managed == nil || a.Managed.SelfTest != "ok" {
		t.Fatalf("登记后的 managed 应为 ok：%+v", a.Managed)
	}
	if a.ExePath != filepath.Join(fm.Dir, managedHostFile()) || a.Version != "0.1.0-beta.7" {
		t.Errorf("路径与版本应取自包内：%s %s", a.ExePath, a.Version)
	}
	if a.SupportsSubagent {
		t.Error("受管种类不支持子 agent 档")
	}
	// 包换了：runner 被改过 → missing，不需要重新登记就能看到。
	if err := os.WriteFile(fm.runner, []byte("replaced"), 0o644); err != nil {
		t.Fatal(err)
	}
	if a = e.getManagedAgent(id); a.Managed == nil || a.Managed.SelfTest != "missing" || !strings.Contains(a.Managed.Reason, "openworker-harness") {
		t.Errorf("runner 被换过应为 missing 并点名文件：%+v", a.Managed)
	}

	// incompatible：--version 报的协议与清单不同。
	e = New(t)
	fmProto := newFakeManaged(t)
	e.useManaged(fmProto)
	fmProto.setConfig(t, map[string]string{"FAKE_HOST_PROTOCOL": "2"})
	r := e.scanManaged(nil)
	fmProto.setConfig(t, nil)
	if r.Managed == nil || r.Managed.SelfTest != "incompatible" || !strings.Contains(r.Managed.Reason, "不一致") {
		t.Fatalf("--version 与清单不一致应为 incompatible：%+v", r.Managed)
	}

	// failed：--self-test 没通过，原因原样带出。
	e = New(t)
	fmSelf := newFakeManaged(t)
	e.useManaged(fmSelf)
	fmSelf.setConfig(t, map[string]string{"FAKE_HOST_SELFTEST_OK": "false", "FAKE_HOST_SELFTEST_MSG": "runner 没有响应"})
	r = e.scanManaged(nil)
	fmSelf.setConfig(t, nil)
	if r.Managed == nil || r.Managed.SelfTest != "failed" || !strings.Contains(r.Managed.Reason, "runner 没有响应") {
		t.Fatalf("自检失败应为 failed 并带原因：%+v", r.Managed)
	}

	// 普通种类没有 managed 字段：用假 agent 登记一个 Claude Code。
	e = New(t)
	e.Admin.ManagedDir = t.TempDir()
	found := e.scanFakeAgents(fakeAgentBin(t))
	ccID := e.registerFake(found["claude-code"], "cc")
	if raw := e.API("GET", "/api/agents/"+itoa(ccID), nil); strings.Contains(string(raw.Body), "\"managed\"") {
		t.Errorf("普通种类不应有 managed 字段：%s", raw.Body)
	}
}

// TestV4ManagedRegister 登记规则：路径与版本取自包内；自检不通过时拒绝；重复登记 409；不接受命令模板。
func TestV4ManagedRegister(t *testing.T) {
	e := New(t)
	fm := newFakeManaged(t)
	e.useManaged(fm)

	// 自检不通过时不能登记。
	fm.setConfig(t, map[string]string{"FAKE_HOST_SELFTEST_OK": "false"})
	r := e.API("POST", "/api/agents", map[string]any{"kind": "openworker", "name": "ow", "exePath": `C:\whatever\x.exe`})
	fm.setConfig(t, nil)
	if r.Status != 422 || errCode(e, r) != "managed_self_test_failed" {
		t.Fatalf("自检不通过时应 422 managed_self_test_failed：%d %s", r.Status, r.Body)
	}

	// 请求体里的 exePath 与 version 被忽略：取自包内。
	r = e.API("POST", "/api/agents", map[string]any{"kind": "openworker", "name": "ow", "exePath": `C:\whatever\x.exe`, "version": "9.9.9"})
	if r.Status != 201 {
		t.Fatalf("登记应 201：%d %s", r.Status, r.Body)
	}
	var a managedAgentJSON
	e.decode(r, &a)
	if a.Kind != "openworker" || a.ExePath == "" || strings.Contains(a.ExePath, "whatever") || a.Version != "0.1.0-beta.7" {
		t.Errorf("路径与版本应取自包内：%s %s", a.ExePath, a.Version)
	}
	if a.Enabled {
		t.Error("登记后不应自动启用（默认不启用）")
	}

	// 重复登记：409。
	r = e.API("POST", "/api/agents", map[string]any{"kind": "openworker", "name": "ow2"})
	if r.Status != 409 || errCode(e, r) != "managed_already_registered" {
		t.Fatalf("重复登记应 409 managed_already_registered：%d %s", r.Status, r.Body)
	}

	// 删掉后可以重新登记，但带命令模板不行。
	if r := e.API("DELETE", "/api/agents/"+itoa(a.ID), nil); r.Status != 204 {
		t.Fatalf("未启用的受管 agent 应可删除：%d %s", r.Status, r.Body)
	}
	r = e.API("POST", "/api/agents", map[string]any{"kind": "openworker", "name": "ow2", "cmdTemplate": "{exe} --yolo"})
	if r.Status != 422 || errCode(e, r) != "managed_field_not_allowed" {
		t.Fatalf("受管种类带命令模板应 422 managed_field_not_allowed：%d %s", r.Status, r.Body)
	}
}

// TestV4ManagedPatch 受管种类的修改：名字、时限、并发可以改；命令模板不行；子组不行。
func TestV4ManagedPatch(t *testing.T) {
	e := New(t)
	e.useManaged(newFakeManaged(t))
	id := e.registerManaged(t, "ow")

	r := e.API("PATCH", "/api/agents/"+itoa(id), map[string]any{"name": "renamed", "maxRunMs": 60000, "maxConcurrent": 1})
	if r.Status != 200 {
		t.Fatalf("改名与时限应 200：%d %s", r.Status, r.Body)
	}
	got := e.getAgent(id)
	if got.Name != "renamed" || got.MaxRunMS == nil || *got.MaxRunMS != 60000 || got.MaxConcurrent == nil || *got.MaxConcurrent != 1 {
		t.Errorf("修改没有生效：%+v", got)
	}

	r = e.API("PATCH", "/api/agents/"+itoa(id), map[string]any{"cmdTemplate": "{exe} --yolo"})
	if r.Status != 422 || errCode(e, r) != "managed_field_not_allowed" {
		t.Fatalf("受管种类改命令模板应 422：%d %s", r.Status, r.Body)
	}
	if got = e.getAgent(id); got.CmdTemplate != "" {
		t.Errorf("被拒绝的命令模板不应写入：%q", got.CmdTemplate)
	}

	// 子组：受管种类只走主组（FR-502）。要先启用，否则先撞上 agent_disabled。
	g := e.managedGroup(t)
	e.enableManaged(t, id, g)
	// 另一个组（子 agent 配置用），必须与主组不同，否则先撞上 group_unchanged。
	up2 := e.AddUpstream("ow-up2", e.FakeUpstream("ow-up2", "openai").URL(), model.ProtocolOpenAI, modelFake)
	g2 := e.AddGroup("ow-model2", Member{Upstream: up2, Model: modelFake})
	r = e.API("PUT", "/api/agents/"+itoa(id)+"/subagent", map[string]any{"groupId": g2})
	if r.Status != 422 || errCode(e, r) != "subagent_unsupported" {
		t.Fatalf("受管种类设子组应 422 subagent_unsupported：%d %s", r.Status, r.Body)
	}
}

// TestV4ManagedEnable 启用规则：自检不通过 422；风险确认缺失 422；齐备时成功，只绑主组。
func TestV4ManagedEnable(t *testing.T) {
	e := New(t)
	fm := newFakeManaged(t)
	e.useManaged(fm)
	id := e.registerManaged(t, "ow")
	g := e.managedGroup(t)

	// 缺 ackUnattended：沿用 002。
	r := e.API("POST", "/api/agents/"+itoa(id)+"/enable", map[string]any{"mainGroupId": g})
	if r.Status != 422 || errCode(e, r) != "unattended_ack_required" {
		t.Fatalf("缺 ackUnattended 应 422：%d %s", r.Status, r.Body)
	}

	// 自检不通过：先报自检，并给出原因。
	fm.setConfig(t, map[string]string{"FAKE_HOST_SELFTEST_OK": "false", "FAKE_HOST_SELFTEST_MSG": "runner 没有响应"})
	r = e.API("POST", "/api/agents/"+itoa(id)+"/enable", map[string]any{"ackUnattended": true, "ackManagedRisk": true, "mainGroupId": g})
	fm.setConfig(t, nil)
	if r.Status != 422 || errCode(e, r) != "managed_self_test_failed" || !strings.Contains(string(r.Body), "runner 没有响应") {
		t.Fatalf("自检不通过时启用应 422 并带原因：%d %s", r.Status, r.Body)
	}

	// 缺风险确认。
	r = e.API("POST", "/api/agents/"+itoa(id)+"/enable", map[string]any{"ackUnattended": true, "mainGroupId": g})
	if r.Status != 422 || errCode(e, r) != "managed_risk_ack_required" {
		t.Fatalf("缺 ackManagedRisk 应 422 managed_risk_ack_required：%d %s", r.Status, r.Body)
	}
	if a := e.getAgent(id); a.Enabled || a.Key != nil {
		t.Fatalf("被拒绝的启用不应留下任何痕迹：%+v", a)
	}

	// 齐备：成功，Key 只绑主组。
	e.enableManaged(t, id, g)
	a := e.getAgent(id)
	if !a.Enabled || !a.UnattendedAck || a.Key == nil || a.Key.ID == 0 {
		t.Fatalf("启用后应有 Key：%+v", a)
	}
	if a.Main == nil || a.Main.GroupID != g || a.Subagent != nil {
		t.Errorf("受管种类应只有主组：%+v %+v", a.Main, a.Subagent)
	}
	e.assertInvariant(id, "启用受管 agent")
}

// TestV4ManagedDisableReuse 停用后重新启用：组沿用，但风险确认每次都要；停用期间包坏了会被自检挡住。
func TestV4ManagedDisableReuse(t *testing.T) {
	e := New(t)
	fm := newFakeManaged(t)
	e.useManaged(fm)
	id := e.registerManaged(t, "ow")
	g := e.managedGroup(t)
	e.enableManaged(t, id, g)

	if r := e.API("POST", "/api/agents/"+itoa(id)+"/disable", nil); r.Status != 200 {
		t.Fatalf("停用应 200：%d %s", r.Status, r.Body)
	}
	r := e.API("POST", "/api/agents/"+itoa(id)+"/enable", map[string]any{"ackUnattended": true, "mainGroupId": g})
	if r.Status != 422 || errCode(e, r) != "managed_risk_ack_required" {
		t.Fatalf("重新启用仍要风险确认：%d %s", r.Status, r.Body)
	}
	if err := os.WriteFile(fm.runner, []byte("replaced"), 0o644); err != nil {
		t.Fatal(err)
	}
	r = e.API("POST", "/api/agents/"+itoa(id)+"/enable", map[string]any{"ackUnattended": true, "ackManagedRisk": true, "mainGroupId": g})
	if r.Status != 422 || errCode(e, r) != "managed_self_test_failed" {
		t.Fatalf("包坏了时重新启用应 422：%d %s", r.Status, r.Body)
	}
	if a := e.getAgent(id); a.Enabled {
		t.Error("被拒绝的重新启用不应把 agent 置为启用")
	}
}
