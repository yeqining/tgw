package main

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"tgw/tools/fakeagent/fakeagent"
)

func newTestFlagSet() *flag.FlagSet {
	fs := flag.NewFlagSet("fakeagent", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	return fs
}

func TestParseFlags(t *testing.T) {
	script, kind, resume, err := parseFlags(newTestFlagSet(), []string{
		"-script", `[{"call":1},{"exit":0}]`, "-kind", "codex", "-resume-check", "r.flag",
	})
	if err != nil || len(script) != 2 || kind != fakeagent.KindCodex || resume != "r.flag" {
		t.Fatalf("解析不对：%+v %s %q err=%v", script, kind, resume, err)
	}
	// 默认 kind
	_, kind, _, err = parseFlags(newTestFlagSet(), []string{"-script", `[]`})
	if err != nil || kind != fakeagent.KindClaudeCode {
		t.Errorf("默认 kind 应为 claude-code：%s err=%v", kind, err)
	}
	// @文件
	f := filepath.Join(t.TempDir(), "s.json")
	if err := os.WriteFile(f, []byte(`{"steps":[{"exit":0}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := parseFlags(newTestFlagSet(), []string{"-script", "@" + f}); err != nil {
		t.Errorf("@文件 应能解析：%v", err)
	}
	// 错误：没有脚本、文件不存在、kind 非法、脚本非法
	for _, args := range [][]string{
		{},
		{"-script", "@nope.json"},
		{"-script", `[]`, "-kind", "gemini"},
		{"-script", `{`},
	} {
		if _, _, _, err := parseFlags(newTestFlagSet(), args); err == nil {
			t.Errorf("%v 应报错", args)
		}
	}
}
