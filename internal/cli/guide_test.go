package cli

// T158：规格引导文案的单元测试（contracts/cli.md 第 4.1.1 节）。

import (
	"strings"
	"testing"
)

func TestFormatSpecMissing(t *testing.T) {
	out := FormatSpecMissing("D:/code/demo", "")
	for _, want := range []string{
		"D:/code/demo",
		"specs/*/spec.md",
		"/speckit.specify",
		"/speckit.plan",
		"/speckit.tasks",
		"--no-spec",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("缺规格文档时的引导应包含 %q，得到：\n%s", want, out)
		}
	}

	// 优先使用服务端返回的 guide
	custom := FormatSpecMissing("/proj", "自定义引导：/speckit.specify 与 --no-spec")
	if !strings.Contains(custom, "/proj") || !strings.Contains(custom, "自定义引导") {
		t.Errorf("应包含工作目录与服务端引导文案：\n%s", custom)
	}
}

func TestFormatSpecAmbiguous(t *testing.T) {
	cands := []string{
		"/proj/specs/001-a/spec.md",
		"/proj/specs/002-b/spec.md",
	}
	out := FormatSpecAmbiguous("/proj", cands)
	for _, want := range append([]string{"/proj", "--spec"}, cands...) {
		if !strings.Contains(out, want) {
			t.Errorf("多份规格文档提示应包含 %q，得到：\n%s", want, out)
		}
	}
}
