package scheduler

// 预授权调试检查（project__check）在 TGW 一侧的行为（契约第 11 节）：判定与撤权、启动前核对、双扣预算、
// 结果映射与失败消解、提交校验与冻结。检查程序由测试二进制自己充当（TestManagedCheckHelperProcess），
// 真的在 acceptance.Run 的独立副本里执行；工作根里事先放好固定文件 scripts/check.cmd。

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workerproto"
	"tgw/internal/workertools"
)

// TestManagedCheckHelperProcess 是被当成调试检查程序运行时的入口：`--` 之后是 `value` 时，读工作目录里的
// inputs/value.txt，内容是 ok 才以 0 退出，否则以 1 退出。正常跑测试时没有 `--`，直接返回。
func TestManagedCheckHelperProcess(t *testing.T) {
	i := -1
	for n, a := range os.Args {
		if a == "--" {
			i = n
			break
		}
	}
	if i < 0 || i+1 >= len(os.Args) {
		return
	}
	if os.Args[i+1] == "value" {
		b, err := os.ReadFile(filepath.Join("inputs", "value.txt"))
		if err == nil && strings.TrimSpace(string(b)) == "ok" {
			os.Exit(0)
		}
		os.Exit(1)
	}
}

func callCheck(n int, id string) toolCall {
	return toolCall{sdkID: fmt.Sprintf("sdk-%d", n), turn: "turn-1", call: fmt.Sprintf("call-%d", n),
		req: fmt.Sprintf("req-%d", n), tool: workertools.ToolCheck, args: map[string]any{"id": id}}
}

// checkPreset 返回一份开放调试的检查预设：程序是测试二进制的副本（可以替换它来测程序身份），固定文件
// 是 scripts/check.cmd，可变路径是 inputs。
func checkPreset(t *testing.T) model.CheckPreset {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("取不到测试二进制的路径：%v", err)
	}
	abs, err := filepath.Abs(exe)
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(abs)
	if err != nil {
		t.Fatalf("读不到测试二进制：%v", err)
	}
	prog := filepath.Join(t.TempDir(), "check-tool.exe")
	if err := os.WriteFile(prog, src, 0o755); err != nil {
		t.Fatal(err)
	}
	return model.CheckPreset{
		ID: "unit", Name: "内容检查", Program: prog, TimeoutSec: 60,
		Args:           []string{"-test.run=^TestManagedCheckHelperProcess$", "--", "value"},
		ProtectedPaths: []string{"scripts/check.cmd"}, MutablePaths: []string{"inputs"},
	}
}

// checkPolicy 可读 inputs 与 scripts，可写 inputs 并预授权其中的新建与修改，再预授权调试检查 ids。
func checkPolicy(ids ...string) *model.ExecutionPolicy {
	p := policyOf([]string{"inputs", "scripts"}, []string{"inputs"}, []string{"inputs"}, []string{"inputs"})
	p.DebugCheckIDs = ids
	return p
}

// newCheckProject 建一个以 wd 为根的项目，验收配置里只有这一份预设。
func newCheckProject(t *testing.T, f *managedFixture, wd string, preset model.CheckPreset) *model.Project {
	t.Helper()
	ctx := context.Background()
	proj, err := f.st.CreateProject(ctx, store.ProjectInput{Name: "调试项目", Cwd: wd})
	if err != nil {
		t.Fatalf("建项目失败：%v", err)
	}
	if _, err := f.st.PutAcceptanceConfig(ctx, proj.ID, model.AcceptanceConfig{Presets: []model.CheckPreset{preset}}); err != nil {
		t.Fatalf("写验收配置失败：%v", err)
	}
	return proj
}

// editAcceptance 改项目的验收配置（带版本比较）。
func editAcceptance(t *testing.T, f *managedFixture, projID int64, fn func(*model.AcceptanceConfig)) {
	t.Helper()
	ctx := context.Background()
	cfg, err := f.st.AcceptanceConfig(ctx, projID)
	if err != nil {
		t.Fatal(err)
	}
	fn(&cfg)
	if _, err := f.st.PutAcceptanceConfig(ctx, projID, cfg); err != nil {
		t.Fatalf("改验收配置失败：%v", err)
	}
}

// submitWithDebug 走完整的提交校验（PrepareSubmit：在这里冻结调试清单、锁定正式验收的检查）再受理，并登记
// 提示词供等待用。plan 非 nil 时任务带验收计划。
func submitWithDebug(t *testing.T, f *managedFixture, prompt, wd string, proj *model.Project, in *model.ExecutionPolicy, plan *model.AcceptancePlan) *model.Task {
	t.Helper()
	ctx := context.Background()
	p, err := workertools.NormalizePolicy(in)
	if err != nil {
		t.Fatalf("测试给的策略不合法：%v", err)
	}
	_, digest := p.CanonicalJSON()
	prepared, err := f.sched.PrepareSubmit(ctx, store.TaskInput{
		Cwd: wd, AgentID: &f.agentID, UserPrompt: prompt, NoSpec: true, ProjectID: &proj.ID, Execution: &p, PolicyDigest: digest,
		Acceptance: plan,
	})
	if err != nil {
		t.Fatalf("提交校验 %q 失败：%v", prompt, err)
	}
	task, err := f.sched.Submit(ctx, prepared)
	if err != nil {
		t.Fatalf("受理 %q 失败：%v", prompt, err)
	}
	f.idsMu.Lock()
	f.ids[prompt] = task.ID
	f.idsMu.Unlock()
	return task
}

// hookStart 让宿主在收到 start 帧时先执行 fn（提交之后、任何调用之前改动设置、程序或文件），再交给内层脚本。
func hookStart(fn func(), next hostScript) hostScript {
	done := false
	return func(h *fakeHost, fr workerproto.Frame) {
		if fr.Type == workerproto.TypeStart && !done {
			done = true
			fn()
		}
		next(h, fr)
	}
}

func dataText(r workerproto.ToolResultBody) string {
	raw, _ := json.Marshal(r.Result.Data)
	return string(raw)
}

// TestManagedCheckRunsOnIsolatedCopyAndChargesBothBudgets：预授权的调试检查直接授权（决定带授权号），TGW 在
// 独立副本上执行它并通过；回执带结论，动作行 confirmed、result_code = ok，证据只留预设摘要与结论；同一次
// 调用扣一份工具与一份调试预算；工作根没有被检查改动（契约 11.3）。
func TestManagedCheckRunsOnIsolatedCopyAndChargesBothBudgets(t *testing.T) {
	const prompt, session = "调试检查通过", "sess-check-ok"
	tr := &toolTrace{}
	f := newManaged(t, toolHost(t, tr, session, []toolCall{
		callCreate(1, "inputs/value.txt", "ok\n"),
		callCheck(2, "unit"),
	}))
	wd := f.workdir()
	writeWorkFile(t, wd, "scripts/check.cmd", "@echo off\r\n")
	proj := newCheckProject(t, f, wd, checkPreset(t))
	task := submitWithDebug(t, f, prompt, wd, proj, checkPolicy("unit"), nil)
	f.host(0)
	waitDone(t, f, prompt)

	if d := tr.decision(1); d.Action != workerproto.ActionApproveOnce || d.AuthorizationID == "" {
		t.Fatalf("预授权的调试检查应直接授权并带授权号：%+v", d)
	}
	r := tr.result(1)
	data := dataText(r)
	if !r.Result.OK || r.Result.Code != workertools.CodeOK || !strings.Contains(data, `"status":"passed"`) ||
		!strings.Contains(data, `"id":"unit"`) || !strings.Contains(data, `"debug":true`) || !strings.Contains(data, `"exitCode":0`) {
		t.Fatalf("调试检查应通过并带回结论：%+v %s", r, data)
	}
	if got := readWorkFile(t, wd, "inputs/value.txt"); got != "ok\n" {
		t.Errorf("检查在副本上执行，不应改动工作根：%q", got)
	}
	acts := toolActions(t, f, task.ID)
	if len(acts) != 2 {
		t.Fatalf("应有两条动作：%+v", acts)
	}
	chk := acts[1]
	b := bindingAt(t, f, task.ID)
	manifest, err := workertools.ParseDebugManifest(b.DebugChecks)
	if err != nil || manifest.Find("unit") == nil {
		t.Fatalf("绑定上应有冻结的调试清单：%v", err)
	}
	digest := manifest.Find("unit").DefinitionDigest
	if chk.Tool != workertools.ToolCheck || chk.Target != "unit" || chk.Status != model.ActionConfirmed ||
		chk.ResultCode != workertools.CodeOK || chk.ResolvedBy != "" || r.Result.Version != digest {
		t.Errorf("检查的动作行不对：%+v", chk)
	}
	if ev := workertools.ParseCheckEvidence(chk.Diff); ev == nil || ev.Kind != "check" || ev.Status != "passed" ||
		ev.ExitCode != 0 || ev.Preset != digest {
		t.Errorf("证据只记预设摘要、状态、退出码与耗时：%s", chk.Diff)
	}
	if b.UsedTool != 2 || b.UsedDebug != 1 {
		t.Errorf("调试检查应同时扣一份工具与一份调试预算：tool=%d debug=%d", b.UsedTool, b.UsedDebug)
	}
	ctx := context.Background()
	reserves, err := f.st.ListWorkerReservationsTx(ctx, nil, acts[1].RunID)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, r := range reserves {
		kinds[r.Kind]++
	}
	if kinds[model.ReserveTool] != 1 || kinds[model.ReserveDebug] != 1 || len(reserves) != 2 {
		t.Errorf("预扣记录应是一条工具 (0,1,0) 加一条调试 (0,1,1)：%+v", reserves)
	}
	// 事件（契约 11.3）：决定写「已授权（策略内）」，工具事件写成功，引用带预设编号。
	var decisionSeen, toolSeen, refSeen bool
	for _, e := range workerEventsOf(t, f, task.ID) {
		switch {
		case e.Kind == model.WorkerEventDecision && e.Summary == "已授权（策略内）：project__check unit":
			decisionSeen = true
		case e.Kind == model.WorkerEventTool && strings.HasPrefix(e.Summary, "工具成功：project__check unit"):
			toolSeen = true
			refSeen = strings.Contains(e.Refs, `"checkId":"unit"`)
		}
	}
	if !decisionSeen || !toolSeen || !refSeen {
		t.Errorf("事件不对：decision=%v tool=%v checkId=%v", decisionSeen, toolSeen, refSeen)
	}
}

// TestManagedCheckFailureIsResolvedByPassingRetestOnFinalVersion：检查未通过（非零退出）是声明的失败
// check_failed，动作行仍是 confirmed；模型修好后在最终版本上复测通过，前面的失败被这条回执消解，完成记成功
// （契约 11.3、11.4）。
func TestManagedCheckFailureIsResolvedByPassingRetestOnFinalVersion(t *testing.T) {
	const prompt, session = "检查失败后修复", "sess-check-resolve"
	tr := &toolTrace{}
	f := newManaged(t, toolHost(t, tr, session, []toolCall{
		callCreate(1, "inputs/value.txt", "bad\n"),
		callCheck(2, "unit"),
		callPatch(3, "inputs/value.txt", sha256hex("bad\n"), "bad", "ok"),
		callCheck(4, "unit"),
	}))
	wd := f.workdir()
	writeWorkFile(t, wd, "scripts/check.cmd", "@echo off\r\n")
	proj := newCheckProject(t, f, wd, checkPreset(t))
	task := submitWithDebug(t, f, prompt, wd, proj, checkPolicy("unit"), nil)
	f.host(0)
	waitDone(t, f, prompt)

	if r := tr.result(1); r.Result.OK || r.Result.Code != workertools.CodeCheckFailed ||
		!strings.Contains(dataText(r), `"status":"failed"`) {
		t.Fatalf("第一次检查应未通过（check_failed）：%+v", r)
	}
	if r := tr.result(3); !r.Result.OK || r.Result.Code != workertools.CodeOK {
		t.Fatalf("修复后的复测应通过：%+v", r)
	}
	acts := toolActions(t, f, task.ID)
	if len(acts) != 4 {
		t.Fatalf("应有四条动作：%+v", acts)
	}
	failed, fixed := acts[1], acts[3]
	if failed.Status != model.ActionConfirmed || failed.ResultCode != workertools.CodeCheckFailed || failed.Target != "unit" {
		t.Errorf("未通过的检查仍是执行完成并得到结论（confirmed、check_failed）：%+v", failed)
	}
	if ev := workertools.ParseCheckEvidence(failed.Diff); ev == nil || ev.Status != "failed" || ev.ExitCode != 1 {
		t.Errorf("未通过的证据不对：%s", failed.Diff)
	}
	if key := fixed.SessionID + "/" + fixed.TurnID + "/" + fixed.CallID; failed.ResolvedBy != key {
		t.Errorf("最终版本上的复测通过应消解前面的检查失败：resolved_by=%q，应为 %q", failed.ResolvedBy, key)
	}
	if fixed.Status != model.ActionConfirmed || fixed.ResultCode != workertools.CodeOK || fixed.ResolvedBy != "" {
		t.Errorf("复测通过的动作不对：%+v", fixed)
	}
	if b := bindingAt(t, f, task.ID); b.UsedTool != 4 || b.UsedDebug != 2 {
		t.Errorf("两次检查各扣一份调试预算：tool=%d debug=%d", b.UsedTool, b.UsedDebug)
	}
}

// TestManagedCheckRetestNotOnFinalVersionStaysUnresolved：复测通过之后又有已确认的写入，这次通过不在最终
// 交付版本上，前面的失败不消解；引擎报告完成也不记成功，停在待核对（契约 11.4）。
func TestManagedCheckRetestNotOnFinalVersionStaysUnresolved(t *testing.T) {
	const prompt, session = "复测后又改了", "sess-check-stale"
	tr := &toolTrace{}
	f := newManaged(t, toolHost(t, tr, session, []toolCall{
		callCreate(1, "inputs/value.txt", "bad\n"),
		callCheck(2, "unit"),
		callPatch(3, "inputs/value.txt", sha256hex("bad\n"), "bad", "ok"),
		callCheck(4, "unit"),
		callPatch(5, "inputs/value.txt", sha256hex("ok\n"), "ok", "fine"),
	}))
	wd := f.workdir()
	writeWorkFile(t, wd, "scripts/check.cmd", "@echo off\r\n")
	proj := newCheckProject(t, f, wd, checkPreset(t))
	task := submitWithDebug(t, f, prompt, wd, proj, checkPolicy("unit"), nil)
	f.host(0)
	f.waitState(prompt, model.TaskPaused)

	if _, results := tr.counts(); results != 5 {
		t.Fatalf("五次调用都应执行并返回结果，实际 %d 条", results)
	}
	if !tr.result(3).Result.OK || !tr.result(4).Result.OK {
		t.Fatalf("复测与之后的修改都应成功：%+v %+v", tr.result(3), tr.result(4))
	}
	acts := toolActions(t, f, task.ID)
	if len(acts) != 5 {
		t.Fatalf("应有五条动作：%+v", acts)
	}
	if acts[1].ResolvedBy != "" || acts[3].ResolvedBy != "" {
		t.Errorf("不在最终版本上的通过不能消解前面的失败：%+v %+v", acts[1], acts[3])
	}
	if b := bindingAt(t, f, task.ID); b.WaitReason != model.WaitReconcile {
		t.Errorf("应停在待核对：%+v", b)
	}
	if !f.hasEvent(task.ID, model.TaskPaused, "未消解的工具失败") {
		t.Errorf("任务事件应写明有未消解的工具失败：%+v", f.events(task.ID))
	}
}

// TestManagedCheckWithoutPreAuthIsHardDenied：策略没有勾选的预设是硬拒绝——决定 deny、不执行、不扣预算、
// 不因此挂起等人；未执行不是失败，任务照常完成（契约 11.3、11.4）。
func TestManagedCheckWithoutPreAuthIsHardDenied(t *testing.T) {
	const prompt, session = "没有勾选的检查", "sess-check-unpicked"
	tr := &toolTrace{}
	f := newManaged(t, toolHost(t, tr, session, []toolCall{callCheck(1, "unit")}))
	wd := f.workdir()
	writeWorkFile(t, wd, "scripts/check.cmd", "@echo off\r\n")
	proj := newCheckProject(t, f, wd, checkPreset(t))
	task := submitWithDebug(t, f, prompt, wd, proj, checkPolicy(), nil)
	f.host(0)
	waitDone(t, f, prompt)

	if n, m := tr.counts(); n != 1 || m != 0 {
		t.Fatalf("应收到 1 条拒绝的决定、没有结果，实际 %d 条决定、%d 条结果", n, m)
	}
	if d := tr.decision(0); d.Action != workerproto.ActionDeny || d.AuthorizationID != "" {
		t.Errorf("没有勾选的预设应硬拒绝（不带授权号）：%+v", d)
	}
	acts := toolActions(t, f, task.ID)
	if len(acts) != 1 || acts[0].Status != model.ActionDenied || acts[0].ResultCode != workertools.CodeDenied ||
		!strings.Contains(acts[0].ResultSummary, "检查预设没有预授权：unit") {
		t.Errorf("硬拒绝应记一条未执行的动作并写明原因：%+v", acts)
	}
	if !hasWorkerEvent(t, f, task.ID, model.WorkerEventDecision, "硬拒绝：project__check unit（检查预设没有预授权：unit）") {
		t.Errorf("决定事件应写明硬拒绝与原因：%+v", workerEventsOf(t, f, task.ID))
	}
	if b := bindingAt(t, f, task.ID); b.UsedTool != 0 || b.UsedDebug != 0 {
		t.Errorf("硬拒绝不扣预算：tool=%d debug=%d", b.UsedTool, b.UsedDebug)
	}
}

// TestManagedCheckPresetDriftIsHardDenied：提交之后预设被停用、改掉或删掉——决定前发现当前设置与冻结时不一致，
// 硬拒绝（撤权在提交之后也生效）（契约 11.3）。
func TestManagedCheckPresetDriftIsHardDenied(t *testing.T) {
	cases := []struct {
		name string
		want string
		edit func(*model.AcceptanceConfig)
	}{
		{"停用", "检查预设已停用：unit", func(c *model.AcceptanceConfig) { c.Presets[0].Disabled = true }},
		{"修改", "检查预设已被修改：unit", func(c *model.AcceptanceConfig) { c.Presets[0].Name = "改过的名字" }},
		{"删除", "检查预设已不存在：unit", func(c *model.AcceptanceConfig) { c.Presets = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := &toolTrace{}
			var f *managedFixture
			var proj *model.Project
			f = newManaged(t, hookStart(func() { editAcceptance(t, f, proj.ID, tc.edit) },
				toolHost(t, tr, "sess-drift", []toolCall{callCheck(1, "unit")})))
			wd := f.workdir()
			writeWorkFile(t, wd, "scripts/check.cmd", "@echo off\r\n")
			proj = newCheckProject(t, f, wd, checkPreset(t))
			task := submitWithDebug(t, f, tc.name, wd, proj, checkPolicy("unit"), nil)
			f.host(0)
			waitDone(t, f, tc.name)

			if n, m := tr.counts(); n != 1 || m != 0 {
				t.Fatalf("应收到 1 条拒绝的决定、没有结果，实际 %d 条决定、%d 条结果", n, m)
			}
			if d := tr.decision(0); d.Action != workerproto.ActionDeny || d.AuthorizationID != "" {
				t.Errorf("预设变了应硬拒绝（不带授权号）：%+v", d)
			}
			if acts := toolActions(t, f, task.ID); len(acts) != 1 || acts[0].Status != model.ActionDenied ||
				!strings.Contains(acts[0].ResultSummary, tc.want) {
				t.Errorf("硬拒绝应记一条未执行的动作并写明原因：%+v", acts)
			}
			if !hasWorkerEvent(t, f, task.ID, model.WorkerEventDecision, "硬拒绝：project__check unit（"+tc.want+"）") {
				t.Errorf("决定事件应写明硬拒绝与原因：%+v", workerEventsOf(t, f, task.ID))
			}
			if b := bindingAt(t, f, task.ID); b.UsedTool != 0 || b.UsedDebug != 0 {
				t.Errorf("硬拒绝不扣预算：tool=%d debug=%d", b.UsedTool, b.UsedDebug)
			}
		})
	}
}

// TestManagedCheckProtectionFailuresBlockSuccess：启动前核对不通过（程序被替换、固定文件变化、变化落在可变
// 路径之外或无法归属到本轮的写回执、文件被删）——不启动检查、不扣预算，回 denied、动作行 failed；这类失败
// 不消解，任务不记成功，停在待核对（契约 11.3、11.4）。
func TestManagedCheckProtectionFailuresBlockSuccess(t *testing.T) {
	cases := []struct {
		name   string
		want   string
		tamper func(t *testing.T, wd, prog string)
	}{
		{"程序被替换", "检查程序已被替换", func(t *testing.T, wd, prog string) {
			if err := os.WriteFile(prog, []byte("不是原来的程序"), 0o755); err != nil {
				t.Errorf("替换程序失败：%v", err)
			}
		}},
		{"固定文件变化", "固定文件已变化：scripts/check.cmd", func(t *testing.T, wd, prog string) {
			writeWorkFile(t, wd, "scripts/check.cmd", "@echo off\r\necho changed\r\n")
		}},
		{"可变路径之外的变化", "检查输入在允许变化的范围之外发生了变化：docs/new.md", func(t *testing.T, wd, prog string) {
			writeWorkFile(t, wd, "docs/new.md", "外部改动\n")
		}},
		{"无法归属的变化", "变化无法归属到本轮的写入回执：inputs/value.txt", func(t *testing.T, wd, prog string) {
			writeWorkFile(t, wd, "inputs/value.txt", "外部改成的 ok\n")
		}},
		{"输入被删除", "检查输入被删除：inputs/value.txt", func(t *testing.T, wd, prog string) {
			if err := os.Remove(filepath.Join(wd, "inputs", "value.txt")); err != nil {
				t.Errorf("删除输入失败：%v", err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := &toolTrace{}
			var wd, prog string
			f := newManaged(t, hookStart(func() { tc.tamper(t, wd, prog) },
				toolHost(t, tr, "sess-protect", []toolCall{callCheck(1, "unit")})))
			wd = f.workdir()
			writeWorkFile(t, wd, "scripts/check.cmd", "@echo off\r\n")
			writeWorkFile(t, wd, "inputs/value.txt", "bad\n")
			preset := checkPreset(t)
			prog = preset.Program
			proj := newCheckProject(t, f, wd, preset)
			task := submitWithDebug(t, f, tc.name, wd, proj, checkPolicy("unit"), nil)
			f.host(0)
			f.waitState(tc.name, model.TaskPaused)

			if decisions, results := tr.counts(); decisions != 1 || results != 1 {
				t.Fatalf("应收到 1 条授权的决定与 1 条结果，实际 %d 条决定、%d 条结果", decisions, results)
			}
			if r := tr.result(0); r.Result.OK || r.Result.Code != workertools.CodeDenied || !strings.Contains(r.Result.Summary, tc.want) {
				t.Errorf("启动前核对不通过应以 denied 结束：%+v", r)
			}
			acts := toolActions(t, f, task.ID)
			if len(acts) != 1 || acts[0].Status != model.ActionFailed || acts[0].ResultCode != workertools.CodeDenied ||
				acts[0].Diff != "" || acts[0].ResolvedBy != "" {
				t.Errorf("保护机制失效应记一条失败的动作，没有证据、不可消解：%+v", acts)
			}
			if b := bindingAt(t, f, task.ID); b.UsedTool != 0 || b.UsedDebug != 0 || b.WaitReason != model.WaitReconcile {
				t.Errorf("不启动就不扣预算，并停在待核对：tool=%d debug=%d reason=%s", b.UsedTool, b.UsedDebug, b.WaitReason)
			}
			if !f.hasEvent(task.ID, model.TaskPaused, "未消解的工具失败") {
				t.Errorf("任务事件应写明有未消解的工具失败：%+v", f.events(task.ID))
			}
		})
	}
}

// TestManagedCheckBudgetIsChargedAtomically：调试检查双扣 (0,1,1)，任一不足则两项都不扣——调用以 denied 结束，
// 授权作废而不消费；之后的模型请求以预算拒绝，宿主按预算耗尽收尾，任务停在等待追加预算（契约 11.3、10.6）。
func TestManagedCheckBudgetIsChargedAtomically(t *testing.T) {
	cases := []struct {
		name   string
		column string
		calls  []toolCall
		// denied 是被拒的那次调用在结果里的序号；sdk 是它的交互号；used 是被拒之前已用的工具预算。
		// 被拒的原因是哪一项预算用完，随 column 变。
		denied, used int
		sdk, short   string
	}{
		{"调试预算用完", "budget_debug", []toolCall{callCreate(1, "inputs/value.txt", "ok\n"), callCheck(2, "unit")},
			1, 1, "sdk-2", "调试预算不足，等待追加"},
		{"工具预算用完", "budget_tool", []toolCall{callCheck(1, "unit")}, 0, 0, "sdk-1", "工具预算不足，等待追加"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const session = "sess-check-budget"
			tr := &toolTrace{}
			var permits []workerproto.PermitBody
			var f *managedFixture
			next := 0
			advance := func(h *fakeHost) {
				if next >= len(tc.calls) {
					h.say(t, workerproto.TypeModelReserve, &workerproto.ReserveBody{
						RequestID: "reserve-end", OperationID: "attempt-end", SubmissionID: startOf(t, h).SubmissionID,
						Purpose: workerproto.PurposeInference,
					})
					return
				}
				sendApproval(t, h, session, tc.calls[next])
			}
			f = newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
				switch fr.Type {
				case workerproto.TypeStart:
					hostReady(t, h)
					hostSession(t, h, startOf(t, h), session)
					// 这一轮的某一项预算改成 0 份（启动事务刚分配过，这里是测试直接改库）。
					if _, err := f.st.DB().ExecContext(context.Background(),
						`UPDATE worker_bindings SET `+tc.column+` = 0 WHERE task_id = ?`, taskIDOfStart(t, h)); err != nil {
						t.Errorf("改预算失败：%v", err)
					}
				case workerproto.TypeInput:
					advance(h)
				case workerproto.TypeDecision:
					var d workerproto.DecisionBody
					if err := workerproto.DecodeBody(fr, &d); err != nil {
						t.Errorf("decision 帧不合法：%v", err)
						return
					}
					tr.addDecision(d)
					c := tc.calls[next]
					next++
					sendToolRequest(t, h, session, c, d.AuthorizationID)
				case workerproto.TypeToolResult:
					var r workerproto.ToolResultBody
					if err := workerproto.DecodeBody(fr, &r); err != nil {
						t.Errorf("tool.result 帧不合法：%v", err)
						return
					}
					tr.addResult(r)
					h.say(t, workerproto.TypeModelReserve, &workerproto.ReserveBody{
						RequestID: fmt.Sprintf("reserve-%d", len(permits)+1), OperationID: fmt.Sprintf("attempt_%d", len(permits)+1),
						SubmissionID: startOf(t, h).SubmissionID, Purpose: workerproto.PurposeInference,
					})
				case workerproto.TypeModelPermit:
					var p workerproto.PermitBody
					if err := workerproto.DecodeBody(fr, &p); err != nil {
						t.Errorf("model.permit 帧不合法：%v", err)
						return
					}
					permits = append(permits, p)
					if !p.Allowed {
						hostEndDetail(t, h, startOf(t, h), session, workerproto.EndLimited, workerproto.DetailBudget, 0)
						return
					}
					advance(h)
				}
			})
			wd := f.workdir()
			writeWorkFile(t, wd, "scripts/check.cmd", "@echo off\r\n")
			proj := newCheckProject(t, f, wd, checkPreset(t))
			task := submitWithDebug(t, f, tc.name, wd, proj, checkPolicy("unit"), nil)
			f.host(0)
			f.waitState(tc.name, model.TaskPaused)

			if decisions, results := tr.counts(); decisions != len(tc.calls) || results != len(tc.calls) {
				t.Fatalf("应收到 %d 条决定与 %d 条结果，实际 %d 条决定、%d 条结果", len(tc.calls), len(tc.calls), decisions, results)
			}
			r := tr.result(tc.denied)
			if r.Result.OK || r.Result.Code != workertools.CodeDenied || r.Result.Summary != tc.short {
				t.Errorf("预算不足的检查应以 denied 结束：%+v", r)
			}
			if len(permits) < 1 {
				t.Fatalf("被拒之后应再发一次模型请求：%+v", permits)
			}
			// 之前的请求都获准；被拒之后的模型请求一律以用完的那一项拒绝。
			want := "tool budget exhausted"
			if tc.column == "budget_debug" {
				want = "debug budget exhausted"
			}
			for i, p := range permits {
				last := i == len(permits)-1
				if last && (p.Allowed || p.Reason != want) {
					t.Errorf("之后的模型请求应以 %q 拒绝：%+v", want, p)
				}
				if !last && !p.Allowed {
					t.Errorf("被拒之前模型请求应获准：%+v", p)
				}
			}
			if ix := toolInteraction(t, f, task.ID, tc.sdk); ix.Consumed || ix.ExpireReason != model.ExpireBudget {
				t.Errorf("预算不足的授权应作废且不消费：%+v", ix)
			}
			if acts := toolActions(t, f, task.ID, model.ActionDenied); len(acts) != 1 || acts[0].Tool != workertools.ToolCheck ||
				acts[0].Target != "unit" || acts[0].ResultCode != workertools.CodeDenied {
				t.Errorf("预算不足应记一条未执行的检查动作：%+v", acts)
			}
			b := bindingAt(t, f, task.ID)
			if b.UsedTool != tc.used || b.UsedDebug != 0 {
				t.Errorf("双扣是一项不足两项都不扣：tool=%d（应为 %d） debug=%d", b.UsedTool, tc.used, b.UsedDebug)
			}
			if b.WaitReason != model.WaitBudget || !b.Waiting() {
				t.Errorf("应停在等待追加预算：%+v", b)
			}
			if f.hasEvent(task.ID, model.TaskPaused, "待核对") {
				t.Errorf("预算耗尽是确定的事实，不应记成待核对：%+v", f.events(task.ID))
			}
		})
	}
}

// TestSubmitDebugChecksAreValidatedAndFrozen：提交校验（契约 11.2）——没有项目、编号不存在、已停用、没有
// 固定文件、要读的路径不在可读范围内，都是 execution_invalid；合法时冻结调试清单（程序与固定文件的摘要、
// 全量快照），受理事务把它写进第 1 轮绑定；绕过提交校验直接受理带 debugCheckIds 的策略被拒绝。
func TestSubmitDebugChecksAreValidatedAndFrozen(t *testing.T) {
	ctx := context.Background()
	f := newManaged(t, waitingScript(t))
	wd := f.workdir()
	writeWorkFile(t, wd, "scripts/check.cmd", "@echo off\r\n")
	writeWorkFile(t, wd, "inputs/a.txt", "A\n")
	preset := checkPreset(t)
	proj := newCheckProject(t, f, wd, preset)

	in := func(p *model.ExecutionPolicy, withProject bool) store.TaskInput {
		in := store.TaskInput{Cwd: wd, AgentID: &f.agentID, UserPrompt: "带调试检查", NoSpec: true, Execution: p}
		if withProject {
			in.ProjectID = &proj.ID
		}
		return in
	}
	bad := []struct {
		name        string
		p           *model.ExecutionPolicy
		withProject bool
		want        string
	}{
		{"没有项目", checkPolicy("unit"), false, "只能在带项目的任务上使用"},
		{"编号不存在", checkPolicy("lint"), true, `没有编号为 "lint" 的检查预设`},
		{"固定文件不在可读范围", policyOf([]string{"inputs"}, []string{"inputs"}, []string{"inputs"}, []string{"inputs"}), true, "不在可读范围内"},
	}
	bad[2].p.DebugCheckIDs = []string{"unit"}
	for _, tc := range bad {
		_, err := f.sched.PrepareSubmit(ctx, in(tc.p, tc.withProject))
		if se := asSubmitErr(err); se == nil || se.Code != "execution_invalid" || !strings.Contains(se.Message, tc.want) {
			t.Errorf("%s：应是 execution_invalid（含「%s」），实际 %v", tc.name, tc.want, err)
		}
	}
	// 已停用、没有固定文件。
	editAcceptance(t, f, proj.ID, func(c *model.AcceptanceConfig) { c.Presets[0].Disabled = true })
	_, err := f.sched.PrepareSubmit(ctx, in(checkPolicy("unit"), true))
	if se := asSubmitErr(err); se == nil || !strings.Contains(se.Message, "已停用") {
		t.Errorf("已停用的预设不开放调试：%v", err)
	}
	bare := preset
	bare.Disabled, bare.ProtectedPaths = false, nil
	editAcceptance(t, f, proj.ID, func(c *model.AcceptanceConfig) { c.Presets = []model.CheckPreset{bare} })
	_, err = f.sched.PrepareSubmit(ctx, in(checkPolicy("unit"), true))
	if se := asSubmitErr(err); se == nil || !strings.Contains(se.Message, "没有声明固定文件") {
		t.Errorf("没有固定文件的预设不开放调试：%v", err)
	}
	editAcceptance(t, f, proj.ID, func(c *model.AcceptanceConfig) { c.Presets = []model.CheckPreset{preset} })

	// 合法：冻结清单里有程序与固定文件的摘要和全量快照，受理事务把它写进绑定。
	prepared, err := f.sched.PrepareSubmit(ctx, in(checkPolicy("unit"), true))
	if err != nil {
		t.Fatalf("合法的调试检查应通过校验：%v", err)
	}

	manifest, err := workertools.ParseDebugManifest(prepared.DebugChecks)
	if err != nil || manifest == nil || len(manifest.Checks) != 1 {
		t.Fatalf("提交校验应产出冻结的调试清单：%v", err)
	}
	spec := manifest.Find("unit")
	if spec == nil || spec.Program != preset.Program || len(spec.ProgramDigest) != 64 || len(spec.DefinitionDigest) != 64 ||
		len(spec.Protected) != 1 || spec.Protected[0].Path != "scripts/check.cmd" || spec.Protected[0].Digest != sha256hex("@echo off\r\n") ||
		strings.Join(spec.Mutable, ",") != "inputs" || spec.TimeoutSec != 60 || strings.Join(spec.Args, " ") != strings.Join(preset.Args, " ") {
		t.Errorf("冻结的检查不对：%+v", spec)
	}
	joined := ""
	for _, pair := range manifest.Snapshot {
		joined += pair[0] + " "
	}
	if !strings.Contains(joined, "scripts/check.cmd ") || !strings.Contains(joined, "inputs/a.txt ") {
		t.Errorf("快照清单应列出工作根里的全部文件：%q", joined)
	}
	// 没有经过提交校验的输入：带 debugCheckIds 却没有冻结的清单，受理拒绝，不留下授权。
	normalized, err := workertools.NormalizePolicy(checkPolicy("unit"))
	if err != nil {
		t.Fatal(err)
	}
	_, digest := normalized.CanonicalJSON()
	_, err = f.sched.Submit(ctx, store.TaskInput{Cwd: wd, AgentID: &f.agentID, UserPrompt: "绕过校验", NoSpec: true, FullPrompt: "full",
		ProjectID: &proj.ID, Execution: checkPolicy("unit"), PolicyDigest: digest})
	if se := asSubmitErr(err); se == nil || se.Code != "execution_invalid" {
		t.Errorf("带 debugCheckIds 而没有冻结清单的受理应拒绝：%v", err)
	}
	// 提交方回送预览时拿到的策略摘要（契约 10.7），受理事务据此核对预授权目录。
	prepared.PolicyDigest = digest
	task, err := f.sched.Submit(ctx, prepared)
	if err != nil {
		t.Fatalf("受理带调试检查的任务失败：%v", err)
	}
	f.host(0)
	if b := bindingAt(t, f, task.ID); b.DebugChecks != prepared.DebugChecks || b.PolicyDigest != digest {
		t.Errorf("受理事务应把冻结的调试清单与策略摘要写进绑定：%+v", b)
	}
}

// TestManagedFormalAcceptanceVerifiesLocksBeforeRunning：受管任务的正式验收在提交时锁定每一项自动检查的程序与
// 固定文件（契约 11.5、004 检查边界第 5 点）；取证前逐项核对——程序被替换、固定文件变化、预设停用都记检查异常
// 且不运行；原样时在独立副本上独立重跑，不依赖任何调试授权。执行成功后自动接入正式验收在 T509，这里直接取证。
func TestManagedFormalAcceptanceVerifiesLocksBeforeRunning(t *testing.T) {
	cases := []struct {
		name   string
		tamper func(t *testing.T, f *managedFixture, wd, prog string, projID int64)
		want   string
		reason string
	}{
		{"原样", func(*testing.T, *managedFixture, string, string, int64) {}, "passed", ""},
		{"程序被替换", func(t *testing.T, _ *managedFixture, _, prog string, _ int64) {
			if err := os.WriteFile(prog, []byte("不是原来的程序"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, "error", "检查异常：unit：检查程序已被替换"},
		{"固定文件变化", func(t *testing.T, _ *managedFixture, wd, _ string, _ int64) {
			writeWorkFile(t, wd, "scripts/check.cmd", "@echo off\r\necho changed\r\n")
		}, "error", "检查异常：unit：固定文件已变化：scripts/check.cmd"},
		{"预设停用", func(t *testing.T, f *managedFixture, _, _ string, projID int64) {
			editAcceptance(t, f, projID, func(c *model.AcceptanceConfig) { c.Presets[0].Disabled = true })
		}, "error", "检查预设已停用或移除"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := newManaged(t, waitingScript(t))
			wd := f.workdir()
			writeWorkFile(t, wd, "scripts/check.cmd", "@echo off\r\n")
			writeWorkFile(t, wd, "inputs/value.txt", "ok\n")
			preset := checkPreset(t)
			proj := newCheckProject(t, f, wd, preset)
			plan := &model.AcceptancePlan{Mode: "auto", CheckIDs: []string{"unit"}}
			task := submitWithDebug(t, f, tc.name, wd, proj, checkPolicy(), plan)
			f.host(0)
			// 提交时锁定的事实（与调试授权无关：策略里没有勾选任何调试检查）。
			locks, err := f.st.AcceptanceLocks(ctx, task.ID)
			if err != nil || len(locks) != 1 || locks[0].Program != preset.Program || len(locks[0].ProgramDigest) != 64 ||
				len(locks[0].Protected) != 1 || locks[0].Protected[0].Path != "scripts/check.cmd" {
				t.Fatalf("提交时应锁定程序与固定文件：%+v %v", locks, err)
			}
			if b := bindingAt(t, f, task.ID); b.DebugChecks != "" {
				t.Errorf("这个任务没有调试授权：%q", b.DebugChecks)
			}
			tc.tamper(t, f, wd, preset.Program, proj.ID)
			got, err := f.st.GetTask(ctx, task.ID)
			if err != nil {
				t.Fatal(err)
			}
			a, err := f.st.Acceptance(ctx, task.ID)
			if err != nil || a == nil {
				t.Fatalf("读验收记录失败：%v", err)
			}
			a.Status = "checking"
			f.sched.collectEvidence(ctx, got, a)
			if a.Status != tc.want || (tc.reason != "" && !strings.Contains(a.Reason, tc.reason)) {
				t.Fatalf("正式验收应是 %s（%s），实际 %s：%s（结果 %+v）", tc.want, tc.reason, a.Status, a.Reason, a.Results)
			}
			if tc.want == "passed" {
				if len(a.Results) != 1 || a.Results[0].ID != "unit" || a.Results[0].Status != "passed" {
					t.Errorf("正式验收应独立重跑检查并得到结论：%+v", a.Results)
				}
			} else if len(a.Results) != 0 {
				t.Errorf("锁定不成立或预设被撤时不运行检查：%+v", a.Results)
			}
		})
	}
}

// TestManagedCheckProtectionFailureIsNeverResolved：保护机制失效（固定文件被外部改掉，检查拒绝启动）之后，模型把
// 固定文件改回原样并复测通过——前面那次失败仍不消解，任务不记成功，停在待核对（契约 11.4）。
func TestManagedCheckProtectionFailureIsNeverResolved(t *testing.T) {
	const prompt, session = "保护失效后复测", "sess-check-protect-resolve"
	const original, changed = "@echo off\r\n", "@echo off\r\necho changed\r\n"
	tr := &toolTrace{}
	var wd string
	f := newManaged(t, hookStart(func() { writeWorkFile(t, wd, "scripts/check.cmd", changed) },
		toolHost(t, tr, session, []toolCall{
			callCheck(1, "unit"),
			callPatch(2, "scripts/check.cmd", sha256hex(changed), "echo changed\r\n", ""),
			callCheck(3, "unit"),
		})))
	wd = f.workdir()
	writeWorkFile(t, wd, "scripts/check.cmd", original)
	writeWorkFile(t, wd, "inputs/value.txt", "ok\n")
	// 固定文件不能同时列进可变路径（契约 11.1 的不重叠规则）；这里的策略允许模型修改 scripts，所以它能把固定文件改回去。
	preset := checkPreset(t)
	proj := newCheckProject(t, f, wd, preset)
	policy := checkPolicy("unit")
	policy.WriteRoots, policy.ModifyRoots = []string{"inputs", "scripts"}, []string{"inputs", "scripts"}
	task := submitWithDebug(t, f, prompt, wd, proj, policy, nil)
	f.host(0)
	f.waitState(prompt, model.TaskPaused)

	if decisions, results := tr.counts(); decisions != 3 || results != 3 {
		t.Fatalf("应收到 3 条决定与 3 条结果，实际 %d 条决定、%d 条结果", decisions, results)
	}
	if r := tr.result(0); r.Result.Code != workertools.CodeDenied || !strings.Contains(r.Result.Summary, "固定文件已变化") {
		t.Errorf("第一次检查应因固定文件变化而拒绝启动：%+v", r)
	}
	if !tr.result(1).Result.OK || !tr.result(2).Result.OK {
		t.Fatalf("改回固定文件与复测都应成功：%+v %+v", tr.result(1), tr.result(2))
	}
	if got := readWorkFile(t, wd, "scripts/check.cmd"); got != original {
		t.Errorf("固定文件应被改回原样：%q", got)
	}
	acts := toolActions(t, f, task.ID)
	if len(acts) != 3 || acts[0].Status != model.ActionFailed || acts[0].ResultCode != workertools.CodeDenied ||
		acts[0].ResolvedBy != "" || acts[2].Status != model.ActionConfirmed || acts[2].ResultCode != workertools.CodeOK ||
		acts[2].ResolvedBy != "" {
		t.Errorf("保护机制失效的失败不因之后的复测通过而消解：%+v", acts)
	}
	if b := bindingAt(t, f, task.ID); b.WaitReason != model.WaitReconcile {
		t.Errorf("应停在待核对：%+v", b)
	}
	if !f.hasEvent(task.ID, model.TaskPaused, "未消解的工具失败") {
		t.Errorf("任务事件应写明有未消解的工具失败：%+v", f.events(task.ID))
	}
}

// leaveRunningCheck 留一条停在 running 的调试检查动作（检查执行到一半进程消失）。
func leaveRunningCheck(t *testing.T, f *managedFixture, id int64, session string) {
	t.Helper()
	ctx := context.Background()
	wt, err := f.st.WorkerTaskTx(ctx, nil, id)
	if err != nil {
		t.Errorf("读运行态失败：%v", err)
		return
	}
	round := wt.ExecutionRound
	ixID := fmt.Sprintf("in-%d-1", id)
	auth := fmt.Sprintf("auth-%d-1", id)
	if err := f.st.InTx(ctx, func(tx *sql.Tx) error {
		if err := f.st.InsertWorkerInteractionTx(ctx, tx, &model.WorkerInteraction{
			TaskID: id, ExecutionRound: round, InteractionID: ixID, SDKInteractionID: "sdk-crash",
			SessionID: session, TurnID: "turn-1", RunID: "run-crash", Kind: workerproto.InteractionApproval,
			Tool: workertools.ToolCheck, ArgsDigest: sha256hex(`{"id":"unit"}`), PolicyVersion: 1, Target: "unit",
			Decision: model.InteractApproveOnce, AuthorizationID: auth, DecisionAt: f.clock.Now(), Delivered: true, Consumed: true,
		}); err != nil {
			return err
		}
		return f.st.InsertWorkerActionTx(ctx, tx, &model.WorkerAction{
			TaskID: id, ExecutionRound: round, ScopeID: "scope-crash", SessionID: session, TurnID: "turn-1",
			CallID: "call-crash", InteractionID: ixID, AuthorizationID: auth, RunID: "run-crash", Generation: 1,
			Tool: workertools.ToolCheck, ArgsDigest: sha256hex(`{"id":"unit"}`), PolicyVersion: 1, Target: "unit",
			Status: model.ActionRunning,
		})
	}); err != nil {
		t.Errorf("留一条 running 的调试检查动作失败：%v", err)
	}
}

// TestManagedToolUnknownCheckLeadsToReconcile：调试检查的动作停在 running（检查执行到一半进程消失）——收尾时改成
// unknown，不消解、不记成功，任务停在待核对（契约 11.4）。
func TestManagedToolUnknownCheckLeadsToReconcile(t *testing.T) {
	const prompt, session = "调试检查结果不明", "sess-check-unknown"
	var f *managedFixture
	f = newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), session)
		case workerproto.TypeInput:
			leaveRunningCheck(t, f, taskIDOfStart(t, h), session)
			hostEnd(t, h, startOf(t, h), session, workerproto.EndCompleted, 0)
		}
	})
	wd := f.workdir()
	writeWorkFile(t, wd, "scripts/check.cmd", "@echo off\r\n")
	proj := newCheckProject(t, f, wd, checkPreset(t))
	task := submitWithDebug(t, f, prompt, wd, proj, checkPolicy("unit"), nil)
	f.host(0)
	f.waitState(prompt, model.TaskPaused)

	if got := f.task(task.ID); got.State == model.TaskDone {
		t.Error("有结果不明的调试检查时不能记成功")
	}
	if b := bindingAt(t, f, task.ID); b.WaitReason != model.WaitReconcile {
		t.Errorf("应停在待核对：%+v", b)
	}
	if acts := toolActions(t, f, task.ID, model.ActionUnknown); len(acts) != 1 || acts[0].Tool != workertools.ToolCheck ||
		acts[0].Target != "unit" || acts[0].ResolvedBy != "" {
		t.Errorf("running 的调试检查收尾时应改成 unknown：%+v", acts)
	}
	if !f.hasEvent(task.ID, model.TaskPaused, "动作结果不明") || !f.hasEvent(task.ID, model.TaskPaused, "调试检查 1") {
		t.Errorf("任务事件应写明有调试检查结果不明：%+v", f.events(task.ID))
	}
}

// TestManagedRecoverWithUnknownCheckParksAtReconcile：TGW 在一条调试检查停在 running 时重启——恢复时把它改成
// unknown，不按重启回排队，任务停在待核对，也不重启宿主（契约 11.4）。
func TestManagedRecoverWithUnknownCheckParksAtReconcile(t *testing.T) {
	const prompt, session = "重启时有调试检查不明", "sess-recover-check"
	var f *managedFixture
	f = newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), session)
		case workerproto.TypeInput:
			leaveRunningCheck(t, f, taskIDOfStart(t, h), session)
		}
	})
	wd := f.workdir()
	writeWorkFile(t, wd, "scripts/check.cmd", "@echo off\r\n")
	proj := newCheckProject(t, f, wd, checkPreset(t))
	task := submitWithDebug(t, f, prompt, wd, proj, checkPolicy("unit"), nil)
	waitHost(t, func() bool { return hostSeen(f.host(0), workerproto.TypeInput) }, "宿主收到指令")
	waitHost(t, func() bool { return len(toolActions(t, f, task.ID, model.ActionRunning)) == 1 }, "留下 running 的调试检查")
	crashManaged(t, f)
	recoverAfterCrash(t, f)

	if got := f.task(task.ID); got.State != model.TaskPaused {
		t.Fatalf("有调试检查结果不明时恢复后应停在已暂停，实际 %s", got.State)
	}
	if n := f.hostCount(); n != 1 {
		t.Errorf("不应重启宿主（不能自动重做）：启动了 %d 个", n)
	}
	if b := bindingAt(t, f, task.ID); b.WaitReason != model.WaitReconcile {
		t.Errorf("应停在待核对：%+v", b)
	}
	if acts := toolActions(t, f, task.ID, model.ActionUnknown); len(acts) != 1 || acts[0].CallID != "call-crash" || acts[0].Tool != workertools.ToolCheck {
		t.Errorf("running 的调试检查恢复时应改成 unknown：%+v", acts)
	}
	if !f.hasEvent(task.ID, model.TaskPaused, "工具动作结果不明") || !f.hasEvent(task.ID, model.TaskPaused, "调试检查 1") {
		t.Errorf("任务事件应写明有调试检查结果不明：%+v", f.events(task.ID))
	}
}
