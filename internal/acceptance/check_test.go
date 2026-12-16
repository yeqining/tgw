package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
)

const sensitive = "synthetic-private-marker"

// 使用测试程序本身模拟可信检查工具，不依赖真实 agent、项目或外部服务。
func TestMain(m *testing.M) {
	if len(os.Args) < 3 || os.Args[1] != "check-helper" {
		os.Exit(m.Run())
	}
	fmt.Println(sensitive)
	fmt.Fprintln(os.Stderr, sensitive)
	switch os.Args[2] {
	case "ok":
	case "report":
		for _, v := range []string{"TGW_PRIVATE_MARKER", "OPENAI_API_KEY", "ANTHROPIC_AUTH_TOKEN", "TGW_PROJECT_MEMORY_DIR"} {
			if os.Getenv(v) != "" {
				os.Exit(11)
			}
		}
		if os.Getenv("PATH") == "" || os.Getenv("HOME") == "" || os.Getenv("CI") != "true" {
			os.Exit(12)
		}
		for _, file := range []string{".env.local", "master.key", ".tgw", "node_modules", "build"} {
			if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
				os.Exit(13)
			}
		}
		if b, err := os.ReadFile("input"); err != nil || string(b) != "v1" {
			os.Exit(14)
		}
		if os.WriteFile("result.txt", []byte(sensitive), 0600) != nil {
			os.Exit(15)
		}
	case "empty":
		if os.WriteFile("result.txt", nil, 0600) != nil {
			os.Exit(16)
		}
	case "failed":
		os.Exit(9)
	case "timeout":
		time.Sleep(time.Minute)
	case "mutate":
		if os.WriteFile("input", []byte("v2"), 0600) != nil {
			os.Exit(17)
		}
	case "external":
		if os.WriteFile(os.Args[3], []byte("v2"), 0600) != nil {
			os.Exit(18)
		}
	default:
		os.Exit(19)
	}
	os.Exit(0)
}

func put(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func digest(t *testing.T, cwd string) string {
	t.Helper()
	got, err := Fingerprint(t.Context(), cwd)
	if err != nil || len(got) != 64 {
		t.Fatalf("摘要 %q, %v", got, err)
	}
	return got
}

func preset(t *testing.T, mode string) model.CheckPreset {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return model.CheckPreset{ID: mode, Name: "检查 " + mode, Program: exe, Args: []string{"check-helper", mode}}
}

func TestFingerprintDeliveryScope(t *testing.T) {
	cwd := t.TempDir()
	put(t, cwd, "正文/用户说明.md", "内容")
	before := digest(t, cwd)
	for _, name := range []string{".env.local", "master.key", "data/tgw.db-wal", "build/output", ".git/HEAD", ".tgw/memory/summary", ".tmp/run/out", "node_modules/pkg/index.js"} {
		put(t, cwd, name, sensitive)
	}
	if digest(t, cwd) != before {
		t.Fatal("运行数据影响了摘要")
	}
	put(t, cwd, "正文/用户说明.md", "更改")
	changed := digest(t, cwd)
	if changed == before {
		t.Fatal("等长修改未改变摘要")
	}
	put(t, cwd, "new", "")
	if digest(t, cwd) == changed {
		t.Fatal("新增空文件未改变摘要")
	}
	if err := os.Remove(filepath.Join(cwd, "new")); err != nil {
		t.Fatal(err)
	}
	if digest(t, cwd) != changed {
		t.Fatal("删除文件未恢复摘要")
	}
	if err := os.Rename(filepath.Join(cwd, "正文"), filepath.Join(cwd, "素材")); err != nil {
		t.Fatal(err)
	}
	if digest(t, cwd) == changed {
		t.Fatal("改名未改变摘要")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Fingerprint(ctx, cwd); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消后 %v", err)
	}
	if _, err := Fingerprint(t.Context(), filepath.Join(cwd, sensitive)); err == nil || strings.Contains(err.Error(), sensitive) {
		t.Fatalf("错误含原路径 %v", err)
	}
}

func TestCheckIsolatedAndRedacted(t *testing.T) {
	cwd := t.TempDir()
	put(t, cwd, "input", "v1")
	for _, name := range []string{".env.local", "master.key", "build/output", ".tgw/data", "node_modules/pkg/index.js"} {
		put(t, cwd, name, sensitive)
	}
	for _, key := range []string{"TGW_PRIVATE_MARKER", "OPENAI_API_KEY", "ANTHROPIC_AUTH_TOKEN", "TGW_PROJECT_MEMORY_DIR"} {
		t.Setenv(key, sensitive)
	}
	p := preset(t, "report")
	p.Report = "result.txt"
	second := p
	second.ID = "another"
	results, err := Run(t.Context(), cwd, digest(t, cwd), []model.CheckPreset{p, second, preset(t, "failed")})
	if err != nil || len(results) != 3 || results[0].Status != "passed" || results[1].Status != "passed" || results[2].Status != "failed" || results[2].ExitCode == nil || *results[2].ExitCode != 9 {
		t.Fatalf("结果 %+v, %v", results, err)
	}
	if results[0].StartedAt <= 0 || len(results[0].Version) != 64 || results[0].Version == results[1].Version {
		t.Fatal("缺少版本或开始时间")
	}
	if b, _ := json.Marshal(results); strings.Contains(string(b), sensitive) {
		t.Fatal("结果泄露进程输出或报告正文")
	}
	if _, err := os.Stat(filepath.Join(cwd, "result.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("检查污染工作目录")
	}
}

func TestCheckIncompleteEvidence(t *testing.T) {
	for _, mode := range []string{"ok", "empty", "stale", "missing", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			cwd := t.TempDir()
			p := preset(t, mode)
			p.Report = "result.txt"
			switch mode {
			case "stale":
				put(t, cwd, p.Report, "旧报告")
			case "missing":
				p.Program = filepath.Join(cwd, sensitive)
			case "timeout":
				p.TimeoutSec = 1
			}
			results, err := Run(t.Context(), cwd, digest(t, cwd), []model.CheckPreset{p})
			if err != nil || len(results) != 1 || results[0].Status != "error" || strings.Contains(results[0].Summary, sensitive) {
				t.Fatalf("结果 %+v, %v", results, err)
			}
			if mode == "timeout" && !strings.Contains(results[0].Summary, "已停止") {
				t.Fatalf("超时原因 %s", results[0].Summary)
			}
		})
	}
}

func TestCheckRejectsChangedDelivery(t *testing.T) {
	for _, mode := range []string{"mutate", "external", "stale"} {
		t.Run(mode, func(t *testing.T) {
			cwd := t.TempDir()
			put(t, cwd, "input", "v1")
			before := digest(t, cwd)
			p := preset(t, mode)
			if mode == "stale" {
				put(t, cwd, "input", "v2")
			}
			if mode == "external" {
				p.Args = append(p.Args, filepath.Join(cwd, "input"))
			}
			results, err := Run(t.Context(), cwd, before, []model.CheckPreset{p})
			if err == nil || len(results) != 1 || results[0].Status != "error" {
				t.Fatalf("结果 %+v, %v", results, err)
			}
			if mode == "mutate" && digest(t, cwd) != before {
				t.Fatal("副本修改污染原项目")
			}
		})
	}
}

func TestCheckRejectsInvalidPlan(t *testing.T) {
	cwd := t.TempDir()
	p := preset(t, "ok")
	disabled := p
	disabled.Disabled = true
	traversal := p
	traversal.Report = "../report"
	for _, checks := range [][]model.CheckPreset{nil, {p, p}, {disabled}, {traversal}, {{}}} {
		if results, err := Run(t.Context(), cwd, digest(t, cwd), checks); err == nil || len(results) != 0 {
			t.Fatalf("无效计划被启动 %+v", checks)
		}
	}
}
