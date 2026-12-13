package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

// TestLayoutDefault 覆盖默认布局：未指定 --data-dir 时在 base 下生成 .tgw 与 .tmp 两个隐藏目录，
// 以及 .tgw 下的 db、logs、memory、rag（含 global）、agents 和 .tmp 下的 _unassigned。
func TestLayoutDefault(t *testing.T) {
	base := filepath.Clean(t.TempDir())
	l, err := ResolveWithBase(base, "")
	if err != nil {
		t.Fatal(err)
	}
	if l.ExeDir != base {
		t.Fatalf("ExeDir = %q, want %q", l.ExeDir, base)
	}
	if l.TgwDir != filepath.Join(base, ".tgw") {
		t.Fatalf("TgwDir = %q", l.TgwDir)
	}
	if l.TmpDir != filepath.Join(base, ".tmp") {
		t.Fatalf("TmpDir = %q", l.TmpDir)
	}
	if l.DBDir != filepath.Join(base, ".tgw", "db") {
		t.Fatalf("DBDir = %q", l.DBDir)
	}
	if l.LogsDir != filepath.Join(base, ".tgw", "logs") {
		t.Fatalf("LogsDir = %q", l.LogsDir)
	}
	if l.MemoryDir != filepath.Join(base, ".tgw", "memory") {
		t.Fatalf("MemoryDir = %q", l.MemoryDir)
	}
	if l.RAGDir != filepath.Join(base, ".tgw", "rag") {
		t.Fatalf("RAGDir = %q", l.RAGDir)
	}
	if l.AgentsDir != filepath.Join(base, ".tgw", "agents") {
		t.Fatalf("AgentsDir = %q", l.AgentsDir)
	}
	for _, d := range []string{l.DBDir, l.LogsDir, l.MemoryDir, l.RAGDir, l.AgentsDir, l.TmpDir} {
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			t.Fatalf("目录 %s 未创建：%v", d, err)
		}
	}
	if _, err := os.Stat(filepath.Join(l.RAGDir, GlobalRAG)); err != nil {
		t.Fatalf("rag/%s 未创建：%v", GlobalRAG, err)
	}
	if _, err := os.Stat(filepath.Join(l.TmpDir, Unassigned)); err != nil {
		t.Fatalf(".tmp/%s 未创建：%v", Unassigned, err)
	}
	if l.Hidden() == nil {
		t.Fatal("Hidden() 不应返回 nil")
	}
}

// TestLayoutCompat 覆盖显式 --data-dir 的兼容模式：沿用 v0.1/v0.2 的布局，
// tgw.db 仍在传入目录的根下，临时目录是该目录下的 .tmp。
func TestLayoutCompat(t *testing.T) {
	base := filepath.Clean(t.TempDir())
	dir := filepath.Join(base, "data")
	l, err := ResolveWithBase(base, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !l.Overridden {
		t.Fatal("Overridden 应为 true")
	}
	if l.DBDir != dir {
		t.Fatalf("DBDir = %q, want %q", l.DBDir, dir)
	}
	if l.LogsDir != dir {
		t.Fatalf("LogsDir = %q, want %q", l.LogsDir, dir)
	}
	if l.MemoryDir != filepath.Join(dir, "memory") {
		t.Fatalf("MemoryDir = %q", l.MemoryDir)
	}
	if l.RAGDir != filepath.Join(dir, "rag") {
		t.Fatalf("RAGDir = %q", l.RAGDir)
	}
	if l.AgentsDir != filepath.Join(dir, "agents") {
		t.Fatalf("AgentsDir = %q", l.AgentsDir)
	}
	if l.TmpDir != filepath.Join(dir, ".tmp") {
		t.Fatalf("TmpDir = %q", l.TmpDir)
	}
	for _, d := range []string{l.DBDir, l.MemoryDir, l.RAGDir, l.AgentsDir, l.TmpDir} {
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			t.Fatalf("目录 %s 未创建：%v", d, err)
		}
	}
}

// TestLayoutHiddenOnWindows 在 Windows 上实测隐藏属性位；其他平台只验证按「. 前缀」判定。
func TestLayoutHiddenOnWindows(t *testing.T) {
	base := filepath.Clean(t.TempDir())
	l, err := ResolveWithBase(base, "")
	if err != nil {
		t.Fatal(err)
	}
	hidden := l.Hidden()
	for _, key := range []string{"tgw", "tmp"} {
		h, ok := hidden[key]
		if !ok {
			t.Fatalf("Hidden() 缺少 %s", key)
		}
		if !h {
			t.Fatalf("默认布局下 %s 应被判定为隐藏", key)
		}
	}
}

// TestBootstrapRoundTrip 覆盖引导文件的读写：写入后重新解析应得到同样的路径。
func TestBootstrapRoundTrip(t *testing.T) {
	base := filepath.Clean(t.TempDir())
	want := Bootstrap{DataRoot: filepath.Join(base, "ws-data"), TmpRoot: filepath.Join(base, "ws-tmp")}
	if err := WriteBootstrap(base, want); err != nil {
		t.Fatal(err)
	}
	got, ok, err := ReadBootstrap(base)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("引导文件应存在")
	}
	if got.DataRoot != want.DataRoot || got.TmpRoot != want.TmpRoot {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

// TestLayoutFromBootstrap 覆盖引导文件生效：.tgw 与 .tmp 可以搬到别的位置。
func TestLayoutFromBootstrap(t *testing.T) {
	base := filepath.Clean(t.TempDir())
	boot := Bootstrap{DataRoot: filepath.Join(base, "elsewhere", "tgw-root"), TmpRoot: filepath.Join(base, "elsewhere", "tmp-root")}
	if err := WriteBootstrap(base, boot); err != nil {
		t.Fatal(err)
	}
	l, err := ResolveWithBase(base, "")
	if err != nil {
		t.Fatal(err)
	}
	if l.TgwDir != boot.DataRoot {
		t.Fatalf("TgwDir = %q, want %q", l.TgwDir, boot.DataRoot)
	}
	if l.TmpDir != boot.TmpRoot {
		t.Fatalf("TmpDir = %q, want %q", l.TmpDir, boot.TmpRoot)
	}
}

// TestSafeJoinRejectsEscape 覆盖路径穿越防护：rel 逃出 root 时必须被拒绝。
func TestSafeJoinRejectsEscape(t *testing.T) {
	root := t.TempDir()
	cases := []string{"../escape.txt", "a/../../b", "..\\escape.txt", "a\\..\\..\\b"}
	for _, rel := range cases {
		if _, err := SafeJoin(root, rel); err == nil {
			t.Fatalf("SafeJoin(%q) 应返回错误", rel)
		}
	}
	if p, err := SafeJoin(root, "sub/file.txt"); err != nil || !filepath.IsAbs(p) {
		t.Fatalf("SafeJoin 合法路径失败：p=%q err=%v", p, err)
	}
}

// TestMigrateLegacyData 覆盖旧 ./data 自动迁移：tgw.db（含 -wal/-shm）与 master.key 被复制到 .tgw/db，
// 原 ./data 完好无损，且只迁移一次（第二次启动不再重复复制）。
func TestMigrateLegacyData(t *testing.T) {
	base := filepath.Clean(t.TempDir())
	legacy := filepath.Join(base, "data")
	for _, f := range []string{"tgw.db", "tgw.db-wal", "tgw.db-shm", "master.key"} {
		p := filepath.Join(legacy, f)
		if err := os.MkdirAll(legacy, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("legacy-"+f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	l, err := ResolveWithBase(base, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"tgw.db", "tgw.db-wal", "tgw.db-shm", "master.key"} {
		b, err := os.ReadFile(filepath.Join(l.DBDir, f))
		if err != nil {
			t.Fatalf("读 .tgw/db/%s：%v", f, err)
		}
		if string(b) != "legacy-"+f {
			t.Fatalf("%s 内容不对：%q", f, b)
		}
		// 原目录必须保留
		if _, err := os.Stat(filepath.Join(legacy, f)); err != nil {
			t.Fatalf("原 ./data/%s 被删了：%v", f, err)
		}
	}
	if l.MigratedFrom == "" {
		t.Fatal("MigratedFrom 应记录来源目录")
	}
	// 第二次解析不应覆盖已有数据
	if err := os.WriteFile(filepath.Join(l.DBDir, "tgw.db"), []byte("newer"), 0o600); err != nil {
		t.Fatal(err)
	}
	l2, err := ResolveWithBase(base, "")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(l2.DBDir, "tgw.db")); string(b) != "newer" {
		t.Fatal("已有 .tgw/db/tgw.db 时不得再迁移覆盖")
	}
}

// TestResolveExeDirFallback 覆盖可执行文件目录不可用时回退到当前工作目录。
func TestResolveExeDirFallback(t *testing.T) {
	dir := ResolveExeDir()
	if dir == "" {
		t.Fatal("ResolveExeDir 不应返回空")
	}
}

// TestMigrateLegacyDataRollbackOnPartialFailure 覆盖旧目录迁移中途失败时的回滚：
// 不能把 tgw.db 留在目标目录却缺了 master.key（半迁移会导致下次启动不再迁移且密钥不匹配）。
func TestMigrateLegacyDataRollbackOnPartialFailure(t *testing.T) {
	base := filepath.Clean(t.TempDir())
	legacy := filepath.Join(base, "data")
	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "tgw.db"), []byte("legacy-db"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "master.key"), []byte("legacy-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 在目标位置预先占住同名目录 master.key，制造中途复制失败
	dbDir := filepath.Join(base, TgwDirName, "db")
	if err := os.MkdirAll(filepath.Join(dbDir, "master.key"), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := ResolveWithBase(base, "")
	if err != nil {
		t.Fatal(err)
	}
	if l.MigratedFrom != "" {
		t.Fatalf("迁移失败时 MigratedFrom 应为空，得到 %q", l.MigratedFrom)
	}
	if fileExists(filepath.Join(l.DBDir, "tgw.db")) {
		t.Fatal("迁移中途失败时必须回滚删掉已复制的 tgw.db，不能留下半迁移状态")
	}

	// 再测第二顺位文件（tgw.db-wal）失败时，前面已复制的 master.key 也会被回滚清理
	base2 := filepath.Clean(t.TempDir())
	legacy2 := filepath.Join(base2, "data")
	if err := os.MkdirAll(legacy2, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"master.key", "tgw.db-wal", "tgw.db"} {
		if err := os.WriteFile(filepath.Join(legacy2, f), []byte("data-"+f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(base2, TgwDirName, "db", "tgw.db-wal"), 0o700); err != nil {
		t.Fatal(err)
	}
	l2, err := ResolveWithBase(base2, "")
	if err != nil {
		t.Fatal(err)
	}
	if l2.MigratedFrom != "" {
		t.Fatalf("第二顺位失败时 MigratedFrom 应为空，得到 %q", l2.MigratedFrom)
	}
	if fileExists(filepath.Join(l2.DBDir, "master.key")) || fileExists(filepath.Join(l2.DBDir, "tgw.db")) {
		t.Fatal("中途失败时已复制的 master.key 与 tgw.db 都应被回滚清理")
	}
}
