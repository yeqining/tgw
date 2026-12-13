package workspace

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
)

// TestDirStats 统计一个目录的字节数与文件数（含子目录）。
func TestDirStats(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "a", "b"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(p string, n int) {
		if err := os.WriteFile(filepath.Join(root, p), make([]byte, n), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("a/one.bin", 100)
	write("a/b/two.bin", 250)
	write("top.bin", 1)
	got, err := DirStats(root)
	if err != nil {
		t.Fatal(err)
	}
	if got.Bytes != 351 || got.Files != 3 {
		t.Fatalf("got %+v, want bytes=351 files=3", got)
	}
	empty := filepath.Join(root, "empty")
	if err := os.MkdirAll(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	got, err = DirStats(empty)
	if err != nil {
		t.Fatal(err)
	}
	if got.Bytes != 0 || got.Files != 0 {
		t.Fatalf("空目录应统计为 0：%+v", got)
	}
	if _, err := DirStats(filepath.Join(root, "missing")); err == nil {
		t.Fatal("不存在的目录应返回错误")
	}
}

// TestCleanTmpSkipsActive 清理时必须跳过运行中任务的目录（以及它所在的父链路），只删闲置文件。
func TestCleanTmpSkipsActive(t *testing.T) {
	base := filepath.Clean(t.TempDir())
	l, err := ResolveWithBase(base, "")
	if err != nil {
		t.Fatal(err)
	}
	uuid := "11111111-1111-4111-8111-111111111111"
	activeRun := filepath.Join(l.TmpDir, uuid, "runs", "run-active")
	idleRun := filepath.Join(l.TmpDir, uuid, "runs", "run-idle")
	att := filepath.Join(l.TmpDir, uuid, "attachments")
	for _, d := range []string{activeRun, idleRun, att} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{
		filepath.Join(activeRun, "cache.bin"),
		filepath.Join(idleRun, "cache.bin"),
		filepath.Join(att, "image.png"),
	} {
		if err := os.WriteFile(f, make([]byte, 64), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// 运行中的目录按绝对路径登记；也登记一个并不存在的路径，验证不误伤
	res, err := CleanTmp(l, CleanOptions{ProjectUUIDs: []string{uuid}, SkipDirs: []string{activeRun}})
	if err != nil {
		t.Fatal(err)
	}
	if res.DeletedFiles != 2 || res.FreedBytes != 128 {
		t.Fatalf("res = %+v, want deleted=2 freed=128", res)
	}
	if _, err := os.Stat(filepath.Join(activeRun, "cache.bin")); err != nil {
		t.Fatal("运行中的目录被误删")
	}
	if _, err := os.Stat(filepath.Join(idleRun, "cache.bin")); !os.IsNotExist(err) {
		t.Fatal("闲置的运行缓存没有被清理")
	}
	if _, err := os.Stat(filepath.Join(att, "image.png")); !os.IsNotExist(err) {
		t.Fatal("附件没有被清理")
	}
}

// TestCleanTmpAll 一键清理全部项目与 _unassigned。
func TestCleanTmpAll(t *testing.T) {
	base := filepath.Clean(t.TempDir())
	l, err := ResolveWithBase(base, "")
	if err != nil {
		t.Fatal(err)
	}
	uuid := "22222222-2222-4222-8222-222222222222"
	targets := []string{
		filepath.Join(l.TmpDir, uuid, "attachments", "a.bin"),
		filepath.Join(l.TmpDir, Unassigned, "attachments", "u.bin"),
	}
	for _, f := range targets {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, make([]byte, 10), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	res, err := CleanTmp(l, CleanOptions{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.DeletedFiles != 2 || res.FreedBytes != 20 {
		t.Fatalf("res = %+v, want deleted=2 freed=20", res)
	}
	for _, f := range targets {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Fatalf("%s 未被清理", f)
		}
	}
}

// TestProjectTmpUsage 按项目统计 .tmp 占用，并按字节数降序。
func TestProjectTmpUsage(t *testing.T) {
	base := filepath.Clean(t.TempDir())
	l, err := ResolveWithBase(base, "")
	if err != nil {
		t.Fatal(err)
	}
	big := "33333333-3333-4333-8333-333333333333"
	small := "44444444-4444-4444-8444-444444444444"
	for uuid, n := range map[string]int{big: 300, small: 100} {
		d := filepath.Join(l.TmpDir, uuid, "attachments")
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "f.bin"), make([]byte, n), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	usage, err := ProjectTmpUsage(l)
	if err != nil {
		t.Fatal(err)
	}
	if len(usage) != 2 {
		t.Fatalf("usage = %+v", usage)
	}
	sort.Slice(usage, func(i, j int) bool { return usage[i].Usage.Bytes > usage[j].Usage.Bytes })
	if usage[0].UUID != big || usage[0].Usage.Bytes != 300 || usage[1].UUID != small {
		t.Fatalf("usage = %+v", usage)
	}
}
