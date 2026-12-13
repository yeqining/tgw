package main

import (
	"os"
	"path/filepath"
	"testing"
)

// 本文件验证启动入口的工作区布局选择（specs/003-project-workspace tasks.md T206）。

func TestResolveLayoutCompatByFlag(t *testing.T) {
	base := filepath.Clean(t.TempDir())
	dir := filepath.Join(base, "compat")
	l, err := resolveLayout(dir, "")
	if err != nil {
		t.Fatalf("resolveLayout(flag) 返回错误：%v", err)
	}
	if !l.Overridden {
		t.Fatalf("显式 --data-dir 时应当是兼容布局")
	}
	if l.LogsDir != dir {
		t.Fatalf("兼容布局日志目录 = %q，应为数据目录本身 %q", l.LogsDir, dir)
	}
	if _, err := os.Stat(filepath.Join(dir, "memory")); err != nil {
		t.Fatalf("兼容布局也应创建 memory 目录：%v", err)
	}
}

func TestResolveLayoutCompatByEnv(t *testing.T) {
	base := filepath.Clean(t.TempDir())
	envDir := filepath.Join(base, "from-env")
	l, err := resolveLayout("", envDir)
	if err != nil {
		t.Fatalf("resolveLayout(env) 返回错误：%v", err)
	}
	if !l.Overridden {
		t.Fatalf("显式 TGW_DATA_DIR 时应当是兼容布局")
	}
	if l.DBDir != envDir {
		t.Fatalf("兼容布局 DBDir = %q，应为 %q", l.DBDir, envDir)
	}
	if _, err := os.Stat(filepath.Join(base, ".tgw")); err == nil {
		t.Fatalf("兼容模式下不应在 exe 同级创建 .tgw")
	}
}

func TestResolveLayoutDefault(t *testing.T) {
	base := filepath.Clean(t.TempDir())
	l, err := resolveLayoutDefaultAt(base)
	if err != nil {
		t.Fatalf("resolveLayoutDefaultAt 返回错误：%v", err)
	}
	if l.Overridden {
		t.Fatalf("默认布局不应标记为 Overridden")
	}
	if want := filepath.Join(base, ".tgw", "db"); l.DBDir != want {
		t.Fatalf("默认布局 DBDir = %q，应为 %q", l.DBDir, want)
	}
	if want := filepath.Join(base, ".tmp"); l.TmpDir != want {
		t.Fatalf("默认布局 TmpDir = %q，应为 %q", l.TmpDir, want)
	}
	if _, err := os.Stat(filepath.Join(base, ".tgw", "logs")); err != nil {
		t.Fatalf("默认布局应创建 logs 目录：%v", err)
	}
}
