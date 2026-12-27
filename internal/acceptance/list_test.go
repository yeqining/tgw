package acceptance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestListSharesScopeAndExclusionsWithFingerprint：List 与 Fingerprint 用同一范围、同一排除规则与同一上限
// （006 契约 11.2 的调试快照）：逐个文件给出内容摘要，排除项不出现、排除了它们的变化也不改变版本。
func TestListSharesScopeAndExclusionsWithFingerprint(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	digest := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:])
	}
	entries := func() string {
		t.Helper()
		got, err := List(ctx, dir)
		if err != nil {
			t.Fatalf("List 失败：%v", err)
		}
		parts := make([]string, 0, len(got))
		for _, e := range got {
			parts = append(parts, e.Path+"="+e.Digest[:12])
		}
		return strings.Join(parts, " ")
	}

	write("inputs/a.txt", "A\nB\n")
	write("src/main.go", "package main\n")
	write(".env", "X=1\n")
	write("logs/a.log", "x")
	write("node_modules/x/index.js", "x")
	if got := entries(); got != "inputs/a.txt="+digest("A\nB\n")[:12]+" src/main.go="+digest("package main\n")[:12] {
		t.Fatalf("清单应只含交付范围内的文件、带内容摘要：%s", got)
	}
	// 内容变化与新增都反映在清单里。
	write("src/main.go", "package main\n// 改了\n")
	write("reports/r.md", "r\n")
	before := entries()
	if !strings.Contains(before, "reports/r.md=") || !strings.Contains(before, "src/main.go="+digest("package main\n// 改了\n")[:12]) {
		t.Fatalf("内容变化与新增应反映在清单里：%s", before)
	}
	// 排除项的变化不改变清单，也不改变交付版本。
	f1, err := Fingerprint(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	write("node_modules/y.js", "y")
	write(".env", "X=2\n")
	f2, err := Fingerprint(ctx, dir)
	if err != nil || f1 != f2 {
		t.Fatalf("排除项的变化不应改变交付版本：%s / %s（%v）", f1, f2, err)
	}
	if after := entries(); after != before {
		t.Fatalf("排除项的变化不应改变清单：%s vs %s", before, after)
	}
}
