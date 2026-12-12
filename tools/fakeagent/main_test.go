package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tgw/tools/fakeagent/fakeagent"
)

// runArgs 以给定参数运行 main 的逻辑，返回标准输出、退出码与解析错误。
func runArgs(args []string) (string, int, error) {
	var buf bytes.Buffer
	code, err := run(&buf, os.Stderr, args)
	return buf.String(), code, err
}

func TestParseFlags(t *testing.T) {
	script, kind, resume, err := parseFlags([]string{
		"-script", `[{"call":1},{"exit":0}]`, "-kind", "codex", "-resume-check", "r.flag",
	})
	if err != nil || len(script) != 2 || kind != fakeagent.KindCodex || resume != "r.flag" {
		t.Fatalf("解析不对：%+v %s %q err=%v", script, kind, resume, err)
	}
	// 默认 kind
	_, kind, _, err = parseFlags([]string{"-script", `[]`})
	if err != nil || kind != fakeagent.KindClaudeCode {
		t.Errorf("默认 kind 应为 claude-code：%s err=%v", kind, err)
	}
	// --version：不需要 --script，退出码 0，只打印一行版本（扫描就是靠这一调用验证候选能运行）
	out, code, err := runArgs([]string{"--version", "-kind", "codex"})
	if err != nil || code != 0 {
		t.Fatalf("--version 应成功退出：code=%d err=%v 输出=%s", code, err, out)
	}
	if n := strings.Count(strings.TrimSpace(out), "\n"); n != 0 {
		t.Errorf("--version 应只打印一行，得到 %d 行：%s", n+1, out)
	}
	if !strings.HasPrefix(strings.TrimSpace(out), "fakeagent codex ") {
		t.Errorf("--version 的输出应以「fakeagent codex 」开头，得到 %q", out)
	}
	// 默认 kind 的 --version
	out, code, _ = runArgs([]string{"--version"})
	if code != 0 || !strings.HasPrefix(strings.TrimSpace(out), "fakeagent claude-code ") {
		t.Errorf("默认 kind 的 --version 不对：code=%d 输出=%q", code, out)
	}
	// @文件
	f := filepath.Join(t.TempDir(), "s.json")
	if err := os.WriteFile(f, []byte(`{"steps":[{"exit":0}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := parseFlags([]string{"-script", "@" + f}); err != nil {
		t.Errorf("@文件 应能解析：%v", err)
	}
	// 错误：没有脚本、文件不存在、kind 非法、脚本非法
	for _, args := range [][]string{
		{},
		{"-script", "@nope.json"},
		{"-script", `[]`, "-kind", "gemini"},
		{"-script", `{`},
	} {
		if _, _, _, err := parseFlags(args); err == nil {
			t.Errorf("%v 应报错", args)
		}
	}
}
