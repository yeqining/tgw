// Package config 的测试。
package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveDataDirPrecedence(t *testing.T) {
	t.Setenv(EnvDataDir, "")
	dir := t.TempDir()

	got, err := ResolveDataDir(filepath.Join(dir, "from-flag"))
	if err != nil {
		t.Fatalf("ResolveDataDir(flag) 返回错误：%v", err)
	}
	if want := filepath.Join(dir, "from-flag"); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if st, err := os.Stat(got); err != nil || !st.IsDir() {
		t.Errorf("目录没有被创建：%v", err)
	}

	t.Setenv(EnvDataDir, filepath.Join(dir, "from-env"))
	got, err = ResolveDataDir("")
	if err != nil {
		t.Fatalf("ResolveDataDir(env) 返回错误：%v", err)
	}
	if want := filepath.Join(dir, "from-env"); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
