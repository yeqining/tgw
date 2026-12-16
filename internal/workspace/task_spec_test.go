package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSaveTaskSpecProtectExistingDirectory(t *testing.T) {
	cwd := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cwd, "specs", "001-demo"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveTaskSpec(cwd, "demo", "正文"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("不应写入已有目录：%v", err)
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "specs"), []byte("已有文件"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveTaskSpec(other, "demo", "正文"); err == nil {
		t.Fatal("应拒绝非目录的 specs")
	}
}
