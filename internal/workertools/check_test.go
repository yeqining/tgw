package workertools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
)

// 预授权调试检查（契约第 11 节）：冻结清单的构建与校验、启动前核对、结果映射。
// 检查程序用测试二进制自己充当（TestCheckHelperProcess 按 `--` 之后的参数决定退出码或睡眠）。

// TestCheckHelperProcess 是被当成检查程序运行时的入口：`--` 之后跟 `ok`、`fail` 或 `sleep`。
// 正常跑测试时没有 `--`，直接返回。
func TestCheckHelperProcess(t *testing.T) {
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
	switch os.Args[i+1] {
	case "ok":
		t.Log("检查输出里的原文不应进入证据")
		os.Exit(0)
	case "fail":
		t.Log("断言失败：A 应为 2")
		os.Exit(1)
	case "sleep":
		time.Sleep(20 * time.Second)
		os.Exit(0)
	}
}

// checkProgram 返回测试二进制的绝对路径（充当检查程序）。
func checkProgram(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("取不到测试二进制的路径：%v", err)
	}
	abs, err := filepath.Abs(exe)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func checkProject(t *testing.T) (string, model.CheckPreset) {
	t.Helper()
	dir := t.TempDir()
	put(t, dir, "scripts/check.cmd", "@echo off\r\necho check\r\n")
	put(t, dir, "inputs/a.txt", "A\nB\n")
	put(t, dir, "src/main.go", "package main\n")
	return dir, model.CheckPreset{
		ID: "unit", Name: "单元检查", Program: checkProgram(t), TimeoutSec: 60,
		ProtectedPaths: []string{"scripts/check.cmd"}, MutablePaths: []string{"inputs", "src"},
	}
}

func checkCall(id string) []byte {
	b, _ := json.Marshal(map[string]string{"id": id})
	return b
}

func TestBuildDebugManifestFreezesProgramProtectedAndSnapshot(t *testing.T) {
	dir, preset := checkProject(t)
	ctx := context.Background()
	manifest, err := BuildDebugManifest(ctx, dir, []model.CheckPreset{preset}, []string{"unit"})
	if err != nil {
		t.Fatalf("合法预设应能冻结：%v", err)
	}
	spec := manifest.Find("unit")
	if spec == nil || spec.ID != "unit" || spec.Program != filepath.Clean(preset.Program) || len(spec.ProgramDigest) != 64 ||
		len(spec.DefinitionDigest) != 64 || spec.TimeoutSec != 60 {
		t.Fatalf("冻结的检查不对：%+v", spec)
	}
	if len(spec.Protected) != 1 || spec.Protected[0].Path != "scripts/check.cmd" ||
		spec.Protected[0].Digest != fileDigestOf(t, filepath.Join(dir, "scripts", "check.cmd")) {
		t.Errorf("固定文件应冻结路径与内容摘要：%+v", spec.Protected)
	}
	if strings.Join(spec.Mutable, ",") != "inputs,src" {
		t.Errorf("可变路径应排序：%v", spec.Mutable)
	}
	// 快照清单列出交付范围内的全部普通文件。
	joined := ""
	for _, pair := range manifest.Snapshot {
		joined += pair[0] + " "
	}
	if !strings.Contains(joined, "inputs/a.txt ") || !strings.Contains(joined, "src/main.go ") || !strings.Contains(joined, "scripts/check.cmd ") {
		t.Errorf("快照清单应含三份文件：%q", joined)
	}
	raw, _ := json.Marshal(manifest)
	back, err := ParseDebugManifest(string(raw))
	if err != nil || back.Find("unit") == nil || len(back.Snapshot) != 3 {
		t.Fatalf("冻结清单应能解析回来：%v %+v", err, back)
	}
	if none, err := ParseDebugManifest(""); none != nil || err != nil {
		t.Errorf("空串表示没有调试授权：%+v %v", none, err)
	}
	if _, err := ParseDebugManifest(`{"v":2}`); err == nil {
		t.Error("不认识的版本应报错")
	}

	// 资格与字段校验（契约 11.1）。
	base := preset
	bad := []struct {
		name    string
		presets []model.CheckPreset
		ids     []string
		want    string
	}{
		{"没有这个预设", []model.CheckPreset{base}, []string{"lint"}, "没有编号"},
		{"已停用", []model.CheckPreset{{ID: "unit", Name: "n", Program: base.Program, Disabled: true}}, []string{"unit"}, "已停用"},
		{"没有固定文件", []model.CheckPreset{{ID: "unit", Name: "n", Program: base.Program}}, []string{"unit"}, "没有声明固定文件"},
		{"通配符", []model.CheckPreset{{ID: "unit", Name: "n", Program: base.Program, ProtectedPaths: []string{"src/*.go"}}}, []string{"unit"}, "通配符"},
		{"根", []model.CheckPreset{{ID: "unit", Name: "n", Program: base.Program, ProtectedPaths: []string{"."}}}, []string{"unit"}, "不能是工作根"},
		{"父级", []model.CheckPreset{{ID: "unit", Name: "n", Program: base.Program, ProtectedPaths: []string{"../x"}}}, []string{"unit"}, "不能有 . 或 .."},
		{"重叠", []model.CheckPreset{{ID: "unit", Name: "n", Program: base.Program, ProtectedPaths: []string{"src/a.go"}, MutablePaths: []string{"src"}}}, []string{"unit"}, "不得重叠"},
		{"排除项", []model.CheckPreset{{ID: "unit", Name: "n", Program: base.Program, ProtectedPaths: []string{"node_modules/x.js"}}}, []string{"unit"}, "排除项"},
		{"程序找不到", []model.CheckPreset{{ID: "unit", Name: "n", Program: "tgw-no-such-program-xyz", ProtectedPaths: []string{"scripts/check.cmd"}}}, []string{"unit"}, "无法把检查程序"},
		{"程序是相对路径", []model.CheckPreset{{ID: "unit", Name: "n", Program: "bin/tool", ProtectedPaths: []string{"scripts/check.cmd"}}}, []string{"unit"}, "绝对路径或 PATH"},
		{"固定文件不存在", []model.CheckPreset{{ID: "unit", Name: "n", Program: base.Program, ProtectedPaths: []string{"scripts/none.cmd"}}}, []string{"unit"}, "固定文件"},
	}
	for _, c := range bad {
		if _, err := BuildDebugManifest(ctx, dir, c.presets, c.ids); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s：应报含「%s」的错，实际 %v", c.name, c.want, err)
		}
	}
	// PATH 里的名字：两个目录各有一个同名程序 → 无法唯一确定。
	bin1, bin2 := t.TempDir(), t.TempDir()
	for _, b := range []string{bin1, bin2} {
		if err := os.WriteFile(filepath.Join(b, "tgw-ambiguous-tool.exe"), []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin1+string(os.PathListSeparator)+bin2+string(os.PathListSeparator)+os.Getenv("PATH"))
	amb := base
	amb.Program = "tgw-ambiguous-tool"
	if _, err := BuildDebugManifest(ctx, dir, []model.CheckPreset{amb}, []string{"unit"}); err == nil || !strings.Contains(err.Error(), "候选") {
		t.Errorf("PATH 里有多个候选应拒绝，实际 %v", err)
	}
	// 只有一个候选时固定成那个绝对路径。
	t.Setenv("PATH", bin1+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.Remove(filepath.Join(bin2, "tgw-ambiguous-tool.exe")); err != nil {
		t.Fatal(err)
	}
	m, err := BuildDebugManifest(ctx, dir, []model.CheckPreset{amb}, []string{"unit"})
	if err != nil || m.Find("unit") == nil || !strings.EqualFold(m.Find("unit").Program, filepath.Join(bin1, "tgw-ambiguous-tool.exe")) {
		t.Errorf("PATH 里唯一的候选应固定成绝对路径：%v %+v", err, m)
	}
}

func fileDigestOf(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha(string(b))
}

func TestCheckPrepareVerifiesProgramProtectedAndScope(t *testing.T) {
	dir, preset := checkProject(t)
	// 程序用测试二进制的副本：可以替换它来测程序身份。
	prog := filepath.Join(t.TempDir(), "tool.exe")
	src, err := os.ReadFile(preset.Program)
	if err != nil {
		t.Fatalf("读不到测试二进制：%v", err)
	}
	if err := os.WriteFile(prog, src, 0o755); err != nil {
		t.Fatal(err)
	}
	preset.Program = prog
	manifest, err := BuildDebugManifest(context.Background(), dir, []model.CheckPreset{preset}, []string{"unit"})
	if err != nil {
		t.Fatal(err)
	}
	policy := policyOf(t, func(p *model.ExecutionPolicy) { p.DebugCheckIDs = []string{"unit"} })
	open := func(receipts map[string]string) *Engine {
		e, err := Open(dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { e.Close() })
		e.SetDebugContext(DebugContext{Manifest: manifest, Receipts: receipts})
		return e
	}
	// 通过：计划带着冻结的检查与启动前算出的交付摘要。
	e := open(nil)
	plan, f := e.Prepare(policy, ToolCheck, checkCall("unit"))
	if f != nil {
		t.Fatalf("没有变化时应通过启动前核对：%v", f)
	}
	if plan.Check == nil || plan.Check.Fingerprint == "" || plan.Check.Preset.Program != prog || plan.Kind != "check" || plan.Change != "" {
		t.Errorf("检查计划不对：%+v", plan.Check)
	}
	// 没有预授权 / 没有这一项 / 没有调试上下文。
	if _, f := e.Prepare(policy, ToolCheck, checkCall("lint")); f == nil || f.Code != CodeDenied || !strings.Contains(f.Summary, "没有预授权") {
		t.Errorf("没有勾选的预设应拒绝：%v", f)
	}
	bare, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer bare.Close()
	if _, f := bare.Prepare(policy, ToolCheck, checkCall("unit")); f == nil || !strings.Contains(f.Summary, "没有调试授权") {
		t.Errorf("没有调试上下文应拒绝：%v", f)
	}

	// 程序被替换。
	other, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	other.SetDebugContext(DebugContext{Manifest: manifest})
	if err := os.WriteFile(prog, append(src, []byte("x")...), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, f := other.Prepare(policy, ToolCheck, checkCall("unit")); f == nil || f.Code != CodeDenied || !strings.Contains(f.Summary, "检查程序已被替换") {
		t.Errorf("程序被替换应拒绝启动：%v", f)
	}
	if err := os.WriteFile(prog, src, 0o755); err != nil {
		t.Fatal(err)
	}

	// 固定文件变化。
	put(t, dir, "scripts/check.cmd", "@echo off\r\necho changed\r\n")
	if _, f := other.Prepare(policy, ToolCheck, checkCall("unit")); f == nil || !strings.Contains(f.Summary, "固定文件已变化：scripts/check.cmd") {
		t.Errorf("固定文件变化应拒绝启动：%v", f)
	}
	put(t, dir, "scripts/check.cmd", "@echo off\r\necho check\r\n")

	// 变更范围：可变路径之外的变化、不能归属的变化、删除，都拒绝；能归属的通过。
	put(t, dir, "docs/new.md", "外部改动\n")
	if _, f := other.Prepare(policy, ToolCheck, checkCall("unit")); f == nil || !strings.Contains(f.Summary, "范围之外") {
		t.Errorf("可变路径之外的变化应拒绝启动：%v", f)
	}
	if err := os.Remove(filepath.Join(dir, "docs", "new.md")); err != nil {
		t.Fatal(err)
	}
	put(t, dir, "src/main.go", "package main\n// 模型改了\n")
	if _, f := other.Prepare(policy, ToolCheck, checkCall("unit")); f == nil || !strings.Contains(f.Summary, "无法归属") {
		t.Errorf("不能归属到本轮写回执的变化应拒绝启动：%v", f)
	}
	withReceipt := open(map[string]string{"src/main.go": sha("package main\n// 模型改了\n")})
	if plan, f := withReceipt.Prepare(policy, ToolCheck, checkCall("unit")); f != nil || plan.Check == nil {
		t.Errorf("能归属的变化应通过：%v", f)
	}
	if err := os.Remove(filepath.Join(dir, "inputs", "a.txt")); err != nil {
		t.Fatal(err)
	}
	if _, f := withReceipt.Prepare(policy, ToolCheck, checkCall("unit")); f == nil || !strings.Contains(f.Summary, "被删除") {
		t.Errorf("检查输入被删除应拒绝启动：%v", f)
	}
}

func TestCheckRunMapsResultsAndKeepsEvidenceSanitized(t *testing.T) {
	dir, preset := checkProject(t)
	preset.Args = []string{"-test.run=^TestCheckHelperProcess$", "--", "ok"}
	manifest, err := BuildDebugManifest(context.Background(), dir, []model.CheckPreset{preset}, []string{"unit"})
	if err != nil {
		t.Fatal(err)
	}
	policy := policyOf(t, func(p *model.ExecutionPolicy) { p.DebugCheckIDs = []string{"unit"} })
	run := func(presetArgs []string) Outcome {
		preset.Args = presetArgs
		m, err := BuildDebugManifest(context.Background(), dir, []model.CheckPreset{preset}, []string{"unit"})
		if err != nil {
			t.Fatal(err)
		}
		e, err := Open(dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		e.SetDebugContext(DebugContext{Manifest: m})
		plan, f := e.Prepare(policy, ToolCheck, checkCall("unit"))
		if f != nil {
			t.Fatalf("启动前核对失败：%v", f)
		}
		return e.Apply(context.Background(), plan, nil)
	}
	// 通过：ok，动作 confirmed，证据里只有预设摘要、状态、退出码与耗时。
	out := run([]string{"-test.run=^TestCheckHelperProcess$", "--", "ok"})
	if !out.Result.OK || out.Result.Code != CodeOK || out.Status != model.ActionConfirmed || out.Result.Version != manifest.Find("unit").DefinitionDigest {
		t.Errorf("通过应映射成 ok 与 confirmed：%+v", out)
	}
	data, _ := out.Result.Data.(map[string]any)
	if data["status"] != "passed" || data["id"] != "unit" || data["debug"] != true || data["presetDigest"] != manifest.Find("unit").DefinitionDigest {
		t.Errorf("结果的 data 不对：%+v", data)
	}
	ev := ParseCheckEvidence(out.Diff)
	if ev == nil || ev.Kind != "check" || ev.Status != "passed" || ev.ExitCode != 0 || ev.Preset != manifest.Find("unit").DefinitionDigest {
		t.Errorf("证据不对：%s", out.Diff)
	}
	// 未通过（非零退出）：声明的失败 check_failed，动作仍是 confirmed（执行完成并得到结论）。
	out = run([]string{"-test.run=^TestCheckHelperProcess$", "--", "fail"})
	if out.Result.OK || out.Result.Code != CodeCheckFailed || out.Status != model.ActionConfirmed {
		t.Errorf("非零退出应是 check_failed 与 confirmed：%+v", out)
	}
	if ev := ParseCheckEvidence(out.Diff); ev == nil || ev.Status != "failed" || ev.ExitCode != 1 {
		t.Errorf("未通过的证据不对：%s", out.Diff)
	}
	if strings.Contains(out.Result.Summary+out.Result.Data.(map[string]any)["id"].(string), "断言失败") {
		t.Error("进程输出不得进入结果")
	}
	// 超时：异常，io 与 failed。
	preset.TimeoutSec = 1
	out = run([]string{"-test.run=^TestCheckHelperProcess$", "--", "sleep"})
	if out.Result.OK || out.Result.Code != CodeIO || out.Status != model.ActionFailed || !strings.Contains(out.Result.Summary, "调试检查未能完成") {
		t.Errorf("超时应是 io 与 failed：%+v", out)
	}
	// 无法启动：异常。
	preset.TimeoutSec = 60
	preset.Program = filepath.Join(t.TempDir(), "missing-tool.exe")
	if _, err := BuildDebugManifest(context.Background(), dir, []model.CheckPreset{preset}, []string{"unit"}); err == nil {
		t.Error("程序不存在时不应通过冻结")
	}
}

func TestProgramCandidatesIgnoreTheCurrentDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tgw-cwd-tool.exe"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	old, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(old) }()
	for _, c := range programCandidates("tgw-cwd-tool") {
		if strings.EqualFold(filepath.Dir(c), dir) && !strings.Contains(os.Getenv("PATH"), dir) {
			t.Errorf("不应在当前目录里找检查程序：%s", c)
		}
	}
	if got := programCandidates(`bin\tool`); got != nil {
		t.Errorf("带路径分隔符的程序名不接受：%v", got)
	}
}

// TestLockCheckAndVerify：正式验收的锁定与核对（契约 11.5、004 检查边界第 5 点）——程序固定成唯一的绝对路径
// 并记摘要，声明的固定文件记摘要；程序被替换、固定文件变化或缺失时核对不成立；没有固定文件时只锁程序。
func TestLockCheckAndVerify(t *testing.T) {
	dir, preset := checkProject(t)
	// 程序用测试二进制的副本：可以替换它来测程序身份。
	src := mustRead(t, preset.Program)
	preset.Program = filepath.Join(t.TempDir(), "lock-tool.exe")
	if err := os.WriteFile(preset.Program, src, 0o755); err != nil {
		t.Fatal(err)
	}
	lock, err := LockCheck(dir, preset)
	if err != nil {
		t.Fatalf("合法的预设应能锁定：%v", err)
	}
	if lock.ID != "unit" || lock.Program != filepath.Clean(preset.Program) || len(lock.ProgramDigest) != 64 ||
		len(lock.Protected) != 1 || lock.Protected[0].Path != "scripts/check.cmd" ||
		lock.Protected[0].Digest != fileDigestOf(t, filepath.Join(dir, "scripts", "check.cmd")) {
		t.Fatalf("锁定的事实不对：%+v", lock)
	}
	if reason := VerifyCheckLock(dir, *lock); reason != "" {
		t.Errorf("没有变化时应核对通过：%s", reason)
	}
	// 程序被替换。
	if err := os.WriteFile(preset.Program, []byte("不是原来的程序"), 0o755); err != nil {
		t.Fatal(err)
	}
	if reason := VerifyCheckLock(dir, *lock); !strings.Contains(reason, "检查程序已被替换") {
		t.Errorf("程序被替换应核对不成立：%q", reason)
	}
	if err := os.WriteFile(preset.Program, src, 0o755); err != nil {
		t.Fatal(err)
	}
	// 固定文件变化、缺失。
	put(t, dir, "scripts/check.cmd", "@echo off\r\necho changed\r\n")
	if reason := VerifyCheckLock(dir, *lock); !strings.Contains(reason, "固定文件已变化：scripts/check.cmd") {
		t.Errorf("固定文件变化应核对不成立：%q", reason)
	}
	if err := os.Remove(filepath.Join(dir, "scripts", "check.cmd")); err != nil {
		t.Fatal(err)
	}
	if reason := VerifyCheckLock(dir, *lock); !strings.Contains(reason, "固定文件缺失或不可读：scripts/check.cmd") {
		t.Errorf("固定文件缺失应核对不成立：%q", reason)
	}
	// 没有声明固定文件：只锁程序；程序不可用时同样不成立。
	bare := model.CheckPreset{ID: "bare", Name: "只锁程序", Program: checkProgram(t)}
	bareLock, err := LockCheck(dir, bare)
	if err != nil || len(bareLock.Protected) != 0 {
		t.Fatalf("没有固定文件时应只锁程序：%+v %v", bareLock, err)
	}
	if reason := VerifyCheckLock(dir, *bareLock); reason != "" {
		t.Errorf("只锁程序时程序未变应核对通过：%s", reason)
	}
	missing := *bareLock
	missing.Program = filepath.Join(t.TempDir(), "missing-tool.exe")
	if reason := VerifyCheckLock(dir, missing); !strings.Contains(reason, "检查程序已替换或不可用") {
		t.Errorf("程序不可用应核对不成立：%q", reason)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
