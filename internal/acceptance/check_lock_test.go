package acceptance

// T735：从 internal/workertools/check.go 迁来的冻结检查锁定、漂移复核、定义摘要与证据解析
// （004 检查边界第 5 点、006 契约 11.3 与 11.5）。行为与原实现一致；调度器仍经 workertools 的同名入口调用。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tgw/internal/model"
)

func copyTestProgram(t *testing.T) string {
	t.Helper()
	src, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "lock-tool.exe")
	if err := os.WriteFile(dst, raw, 0o755); err != nil {
		t.Fatal(err)
	}
	return dst
}

func TestLockCheckAndVerify(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "scripts/check.cmd", "@echo off\r\necho ok\r\n")
	program := copyTestProgram(t)
	preset := model.CheckPreset{ID: "unit", Name: "单元检查", Program: program, Args: []string{"check-helper", "ok"},
		ProtectedPaths: []string{"scripts/check.cmd"}}
	lock, err := LockCheck(dir, preset)
	if err != nil {
		t.Fatalf("合法的预设应能锁定：%v", err)
	}
	wantFile, _ := digestLockFile(filepath.Join(dir, "scripts", "check.cmd"))
	if lock.ID != "unit" || lock.Program != filepath.Clean(program) || len(lock.ProgramDigest) != 64 ||
		len(lock.Protected) != 1 || lock.Protected[0].Path != "scripts/check.cmd" || lock.Protected[0].Digest != wantFile {
		t.Fatalf("锁定的事实不对：%+v", lock)
	}
	if reason := VerifyCheckLock(dir, *lock); reason != "" {
		t.Errorf("没有变化时应核对通过：%s", reason)
	}
	// 程序被替换，随后恢复。
	original, _ := os.ReadFile(program)
	if err := os.WriteFile(program, []byte("不是原来的程序"), 0o755); err != nil {
		t.Fatal(err)
	}
	if reason := VerifyCheckLock(dir, *lock); !strings.Contains(reason, "检查程序已被替换") {
		t.Errorf("程序被替换应核对不成立：%q", reason)
	}
	if err := os.WriteFile(program, original, 0o755); err != nil {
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
	bare := model.CheckPreset{ID: "bare", Name: "只锁程序", Program: program}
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

func TestLockCheckRejectsInvalidPresetPaths(t *testing.T) {
	dir := t.TempDir()
	program := copyTestProgram(t)
	put(t, dir, "scripts/check.cmd", "x")
	base := model.CheckPreset{ID: "unit", Name: "单元", Program: program}
	for _, c := range []struct {
		name string
		p    model.CheckPreset
		want string
	}{
		{"通配符", model.CheckPreset{ID: "a", Name: "a", Program: program, ProtectedPaths: []string{"scripts/*.cmd"}}, "通配符"},
		{"路径穿越", model.CheckPreset{ID: "a", Name: "a", Program: program, ProtectedPaths: []string{"../secret"}}, "不合法"},
		{"绝对路径", model.CheckPreset{ID: "a", Name: "a", Program: program, ProtectedPaths: []string{"/etc/passwd"}}, "不合法"},
		{"排除项", model.CheckPreset{ID: "a", Name: "a", Program: program, ProtectedPaths: []string{".env"}}, "排除项"},
		{"保护与可变重叠", model.CheckPreset{ID: "a", Name: "a", Program: program,
			ProtectedPaths: []string{"scripts"}, MutablePaths: []string{"scripts/check.cmd"}}, "不得重叠"},
		{"程序不在 PATH 里", model.CheckPreset{ID: "a", Name: "a", Program: "tgw-surely-missing-tool-xyz"}, "无法把检查程序"},
	} {
		if _, err := LockCheck(dir, c.p); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s：应报含 %q 的错误，实际 %v", c.name, c.want, err)
		}
	}
	if _, err := LockCheck(dir, base); err != nil {
		t.Fatalf("基准预设应能锁定：%v", err)
	}
}

func TestDefinitionDigestAndEvidence(t *testing.T) {
	dir := t.TempDir()
	p := preset(t, "ok")
	p.ProtectedPaths = []string{"input"}
	p.MutablePaths = []string{"out"}
	put(t, dir, "input", "v1")
	// 定义摘要是定义 JSON 的 SHA-256：与 Run 记下的检查版本同一算法。
	definition, _ := json.Marshal(p)
	want := digestHex(definition)
	if got := DefinitionDigest(p); got != want || len(got) != 64 {
		t.Fatalf("定义摘要不对：想要 %s，实际 %s", want, got)
	}
	results, err := Run(context.Background(), dir, digest(t, dir), []model.CheckPreset{p})
	if err != nil || len(results) != 1 || results[0].Version != DefinitionDigest(p) {
		t.Fatalf("Run 记的版本应与定义摘要一致：%+v %v", results, err)
	}
	// 证据解析。
	raw := `{"kind":"check","preset":"` + DefinitionDigest(p) + `","status":"failed","exitCode":9,"durationMs":12}`
	ev := ParseCheckEvidence(raw)
	if ev == nil || ev.Kind != "check" || ev.Status != "failed" || ev.ExitCode != 9 || ev.DurationMS != 12 || ev.Preset != DefinitionDigest(p) {
		t.Fatalf("证据解析不对：%+v", ev)
	}
	for _, other := range []string{`{"kind":"write","status":"passed"}`, `not json`, ``} {
		if got := ParseCheckEvidence(other); got != nil {
			t.Errorf("%q 不是检查证据，应返回 nil，实际 %+v", other, got)
		}
	}
	// 预期摘要不符时 Run 报摘要漂移，调用方据此返回 digest_mismatch。
	if _, err := Run(context.Background(), dir, strings.Repeat("0", 64), []model.CheckPreset{p}); err == nil || !IsDigestMismatch(err) {
		t.Fatalf("摘要不符应识别为漂移：%v", err)
	}
	if IsDigestMismatch(nil) {
		t.Fatal("nil 不是摘要漂移")
	}
}

func digestHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
