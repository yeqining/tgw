package cli

// v0.3：默认数据布局变为 tgw.exe 同级的 .tgw/db/tgw.db（可用引导文件 .tgw-bootstrap.json 改路径）。
// 命令行解析地址时必须认得新布局，否则默认启动下读不到数据库里的 listen。

import (
	"os"
	"path/filepath"
	"testing"

	"tgw/internal/workspace"
)

// TestResolveEndpointDefaultLayout 在 .tgw/db/tgw.db 有库时，不传 --data-dir 也能读出 listen。
func TestResolveEndpointDefaultLayout(t *testing.T) {
	base := filepath.Clean(t.TempDir())
	legacy := makeDBWithListen(t, "127.0.0.1", 9301)
	// 把库搬进默认布局的 .tgw/db
	dbDir := filepath.Join(base, ".tgw", "db")
	if err := os.MkdirAll(dbDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"tgw.db", "tgw.db-wal", "tgw.db-shm"} {
		src := filepath.Join(legacy, f)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dbDir, f), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got := ResolveEndpoint(EndpointOpts{ExeDir: base, Getenv: mapEnv(nil)})
	if got != "http://127.0.0.1:9301" {
		t.Fatalf("应从 .tgw/db/tgw.db 读出 9301，得到 %q", got)
	}
}

// TestResolveEndpointBootstrapLayout 引导文件把数据根目录搬走后，CLI 仍能找到库。
func TestResolveEndpointBootstrapLayout(t *testing.T) {
	base := filepath.Clean(t.TempDir())
	legacy := makeDBWithListen(t, "127.0.0.1", 9302)
	root := filepath.Join(base, "elsewhere", "data-root")
	if err := workspace.WriteBootstrap(base, workspace.Bootstrap{DataRoot: root}); err != nil {
		t.Fatal(err)
	}
	dbDir := filepath.Join(root, "db")
	if err := os.MkdirAll(dbDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"tgw.db", "tgw.db-wal", "tgw.db-shm"} {
		src := filepath.Join(legacy, f)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dbDir, f), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := ResolveEndpoint(EndpointOpts{ExeDir: base, Getenv: mapEnv(nil)})
	if got != "http://127.0.0.1:9302" {
		t.Fatalf("应从引导文件指定的目录读出 9302，得到 %q", got)
	}
}

// TestResolveEndpointDefaultLayoutMissingDB 新布局下没有库时回落到默认地址，且不创建任何文件。
func TestResolveEndpointDefaultLayoutMissingDB(t *testing.T) {
	base := filepath.Clean(t.TempDir())
	got := ResolveEndpoint(EndpointOpts{ExeDir: base, Getenv: mapEnv(nil)})
	if got != DefaultURL {
		t.Fatalf("应回落到默认地址 %s，得到 %q", DefaultURL, got)
	}
	if _, err := os.Stat(filepath.Join(base, ".tgw")); !os.IsNotExist(err) {
		t.Fatal("只读解析不应创建 .tgw 目录")
	}
}

// TestResolveEndpointLegacyDataDirStillWins 显式 --data-dir 时沿用旧规则，不受新布局影响。
func TestResolveEndpointLegacyDataDirStillWins(t *testing.T) {
	dbDir := makeDBWithListen(t, "127.0.0.1", 9303)
	base := filepath.Clean(t.TempDir())
	got := ResolveEndpoint(EndpointOpts{ExeDir: base, FlagDataDir: dbDir, Getenv: mapEnv(nil)})
	if got != "http://127.0.0.1:9303" {
		t.Fatalf("--data-dir 应优先，得到 %q", got)
	}
}
