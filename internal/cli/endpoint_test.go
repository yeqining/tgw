package cli

// T122：地址解析的单元测试（contracts/cli.md 第 2 节）。

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"tgw/internal/crypto"
	"tgw/internal/model"
	"tgw/internal/store"
)

func mapEnv(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func makeDBWithListen(t *testing.T, addr string, port int) string {
	t.Helper()
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), dir, model.Real(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	settings, err := st.GetSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	settings.Listen = model.ListenSettings{Address: addr, Port: port}
	if err := st.SetSettings(context.Background(), settings); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestResolveEndpointPriority 验证五级优先级：
// --url > TGW_URL > TGW_LISTEN > 只读打开数据库里的 listen > 默认 127.0.0.1:8787。
func TestResolveEndpointPriority(t *testing.T) {
	dbDir := makeDBWithListen(t, "127.0.0.1", 9104)

	// 1. --url 最高
	got := ResolveEndpoint(EndpointOpts{
		FlagURL:     "http://127.0.0.1:9101/",
		FlagDataDir: dbDir,
		Getenv:      mapEnv(map[string]string{"TGW_URL": "http://127.0.0.1:9102", "TGW_LISTEN": "127.0.0.1:9103"}),
	})
	if got != "http://127.0.0.1:9101" {
		t.Errorf("--url 应优先并去掉末尾斜杠，得到 %q", got)
	}

	// 2. TGW_URL 次之
	got = ResolveEndpoint(EndpointOpts{
		FlagDataDir: dbDir,
		Getenv:      mapEnv(map[string]string{"TGW_URL": "http://127.0.0.1:9102/", "TGW_LISTEN": "127.0.0.1:9103"}),
	})
	if got != "http://127.0.0.1:9102" {
		t.Errorf("TGW_URL 应优先于 TGW_LISTEN 与 DB，得到 %q", got)
	}

	// 3. TGW_LISTEN（含通配地址转 127.0.0.1）
	got = ResolveEndpoint(EndpointOpts{
		FlagDataDir: dbDir,
		Getenv:      mapEnv(map[string]string{"TGW_LISTEN": "0.0.0.0:9103"}),
	})
	if got != "http://127.0.0.1:9103" {
		t.Errorf("TGW_LISTEN 0.0.0.0:9103 应转为 http://127.0.0.1:9103，得到 %q", got)
	}

	// 4. 数据库里的 listen（经 --data-dir 或 TGW_DATA_DIR）
	got = ResolveEndpoint(EndpointOpts{
		FlagDataDir: dbDir,
		Getenv:      mapEnv(nil),
	})
	if got != "http://127.0.0.1:9104" {
		t.Errorf("应从数据库读出 listen 端口 9104，得到 %q", got)
	}
	got = ResolveEndpoint(EndpointOpts{
		Getenv: mapEnv(map[string]string{"TGW_DATA_DIR": dbDir}),
	})
	if got != "http://127.0.0.1:9104" {
		t.Errorf("应通过 TGW_DATA_DIR 从数据库读出 9104，得到 %q", got)
	}

	// 数据库里存通配地址 0.0.0.0 时转为 127.0.0.1
	wildDir := makeDBWithListen(t, "0.0.0.0", 9105)
	got = ResolveEndpoint(EndpointOpts{FlagDataDir: wildDir, Getenv: mapEnv(nil)})
	if got != "http://127.0.0.1:9105" {
		t.Errorf("数据库里的 0.0.0.0 应转为 127.0.0.1，得到 %q", got)
	}
}

// TestResolveEndpointMissingDBDoesNotCreateFile 验证：数据库或目录不存在时不算错误，回落到默认地址，
// 且只读打开绝不创建目录或 tgw.db 文件。
func TestResolveEndpointMissingDBDoesNotCreateFile(t *testing.T) {
	base := t.TempDir()
	missingDir := filepath.Join(base, "never-created-data")

	got := ResolveEndpoint(EndpointOpts{FlagDataDir: missingDir, Getenv: mapEnv(nil)})
	if got != DefaultURL {
		t.Errorf("数据库不存在时应回落到默认地址 %s，得到 %q", DefaultURL, got)
	}
	if _, err := os.Stat(missingDir); !os.IsNotExist(err) {
		t.Errorf("只读解析不应创建不存在的数据目录 %s", missingDir)
	}

	// 空目录存在但里面没有 tgw.db：同样不创建文件
	emptyDir := filepath.Join(base, "empty-data")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	got = ResolveEndpoint(EndpointOpts{FlagDataDir: emptyDir, Getenv: mapEnv(nil)})
	if got != DefaultURL {
		t.Errorf("tgw.db 不存在时应回落到默认地址 %s，得到 %q", DefaultURL, got)
	}
	if _, err := os.Stat(filepath.Join(emptyDir, "tgw.db")); !os.IsNotExist(err) {
		t.Errorf("只读打开不应创建 tgw.db 文件")
	}
}
