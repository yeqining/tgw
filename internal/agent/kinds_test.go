package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"tgw/internal/model"
)

// TestKindsRegistry 覆盖 T111：Claude Code 与 Codex 各自的版本命令、候选位置；位置含 PATH 与至少一个常见安装目录。
func TestKindsRegistry(t *testing.T) {
	kinds := Kinds()
	if len(kinds) < 2 {
		t.Fatalf("至少应登记 claude-code 与 codex：%+v", kinds)
	}
	byKind := map[Kind]KindInfo{}
	for _, k := range kinds {
		byKind[k.Kind] = k
	}
	cc, ok := byKind[model.KindClaudeCode]
	if !ok {
		t.Fatal("缺少 claude-code")
	}
	cx, ok := byKind[model.KindCodex]
	if !ok {
		t.Fatal("缺少 codex")
	}
	// 版本命令
	if len(cc.VersionArgs) == 0 || cc.VersionArgs[0] != "--version" {
		t.Errorf("Claude Code 的版本命令应是 --version：%v", cc.VersionArgs)
	}
	if len(cx.VersionArgs) == 0 || cx.VersionArgs[0] != "--version" {
		t.Errorf("Codex 的版本命令应是 --version：%v", cx.VersionArgs)
	}
	// 可执行文件名
	if len(cc.ExeNames) == 0 || cc.ExeNames[0] != "claude" {
		t.Errorf("Claude Code 的可执行名应是 claude：%v", cc.ExeNames)
	}
	if len(cx.ExeNames) == 0 || cx.ExeNames[0] != "codex" {
		t.Errorf("Codex 的可执行名应是 codex：%v", cx.ExeNames)
	}
	// 候选位置：每个至少一个该 agent 的常见安装目录，且展开成绝对路径
	for _, ki := range []KindInfo{cc, cx} {
		cands := ki.Candidates()
		if len(cands) == 0 {
			t.Errorf("%s 没有候选位置", ki.Kind)
		}
		for _, c := range cands {
			if !filepath.IsAbs(c) || strings.Contains(c, "%") || strings.Contains(c, "~") {
				t.Errorf("%s 的候选位置应展开为绝对路径：%q", ki.Kind, c)
			}
		}
	}
	if runtime.GOOS == "windows" {
		if !containsSuffix(cc.Candidates(), filepath.Join("npm", "")) && !containsDir(cc.Candidates(), "npm") {
			t.Errorf("Windows 上 Claude Code 的候选位置应含 %%APPDATA%%\\npm：%v", cc.Candidates())
		}
	} else {
		if !containsDir(cc.Candidates(), ".local") && !containsDir(cc.Candidates(), "local") {
			t.Errorf("Unix 上 Claude Code 的候选位置应含 ~/.local/bin 或 /usr/local/bin：%v", cc.Candidates())
		}
	}
	// 子 agent 支持：claude-code 支持，codex 不支持
	if !cc.NewAdapter().SupportsSubagent() {
		t.Error("claude-code 应支持子 agent 配置")
	}
	if cx.NewAdapter().SupportsSubagent() {
		t.Error("codex 不应支持子 agent 配置")
	}
	if SupportsSubagent(model.KindClaudeCode) != true || SupportsSubagent(model.KindCodex) != false {
		t.Error("SupportsSubagent 不对")
	}
	// Lookup / NewAdapter
	if _, ok := Lookup("gemini"); ok {
		t.Error("未登记的种类不应被找到")
	}
	if a, ok := NewAdapter(model.KindCodex); !ok || a.Kind() != model.KindCodex {
		t.Errorf("NewAdapter(codex) 不对：%v %v", a, ok)
	}
	if _, ok := NewAdapter("nope"); ok {
		t.Error("未登记的种类不应有适配器")
	}
}

func containsSuffix(dirs []string, suffix string) bool {
	for _, d := range dirs {
		if strings.HasSuffix(d, suffix) {
			return true
		}
	}
	return false
}

func containsDir(dirs []string, name string) bool {
	for _, d := range dirs {
		if strings.Contains(filepath.ToSlash(d), name) {
			return true
		}
	}
	return false
}

// TestExpandPath：环境变量与 ~ 被展开。
func TestExpandPath(t *testing.T) {
	t.Setenv("TGW_TEST_AGENT_DIR", filepath.Join(t.TempDir(), "x"))
	if got := ExpandPath("$TGW_TEST_AGENT_DIR"); got != os.Getenv("TGW_TEST_AGENT_DIR") {
		t.Errorf("$VAR 没展开：%q", got)
	}
	home, _ := os.UserHomeDir()
	if got := ExpandPath("~/bin"); got != filepath.Join(home, "bin") {
		t.Errorf("~ 没展开：%q", got)
	}
	if runtime.GOOS == "windows" {
		if got := ExpandPath("%TGW_TEST_AGENT_DIR%"); got != os.Getenv("TGW_TEST_AGENT_DIR") {
			t.Errorf("%%VAR%% 没展开：%q", got)
		}
	}
}

// TestGroupInstalls：Windows 上 npm 的 .cmd、无扩展名脚本、.ps1 三个文件算同一个安装（去重），.exe 优先。
func TestGroupInstalls(t *testing.T) {
	dir := t.TempDir()
	paths := []string{
		filepath.Join(dir, "claude.cmd"),
		filepath.Join(dir, "claude"),
		filepath.Join(dir, "claude.ps1"),
		filepath.Join(dir, "other.cmd"),
	}
	g := groupInstalls(paths)
	if runtime.GOOS == "windows" {
		if len(g) != 2 {
			t.Fatalf("三个同主名的文件应算一个安装，加 other 共 2 个：%+v", g)
		}
		if len(g[0].All) != 3 || g[0].ExePath != paths[0] {
			t.Errorf("claude 的三个候选应合并且 .cmd 为启动路径（无 .exe 时）：%+v", g[0])
		}
	} else if len(g) != 4 {
		t.Fatalf("Unix 上不同路径就是不同安装：%+v", g)
	}
	// .exe 优先
	g = groupInstalls([]string{filepath.Join(dir, "codex.cmd"), filepath.Join(dir, "codex.exe")})
	if runtime.GOOS == "windows" && (len(g) != 1 || g[0].ExePath != filepath.Join(dir, "codex.exe")) {
		t.Errorf(".exe 应优先于 .cmd：%+v", g)
	}
}
