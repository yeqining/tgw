package workbench

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 假侧车：把测试程序自己复制成 openworker-server.exe。环境变量 TGW_TEST_SIDECAR=1 时 TestHelperSidecar
// 不做断言，而是按上游侧车的方式起一个最小服务——在状态目录写锁文件（记自己的 pid），提供两步握手用到的
// /v1/health 与 /v1/capabilities，并且像上游一样在状态目录被别的引擎占着时以退出码 3 退出。
// TGW_TEST_SIDECAR_MODE：unauth（一律 401）、hang（不提供 /v1/health）、spawn（再拉起一个假侧车后自己退出，
// 用来造「启动它的进程已经不在」的遗留侧车）。
func TestHelperSidecar(t *testing.T) {
	if os.Getenv("TGW_TEST_SIDECAR") != "1" {
		t.Skip("只在作为假侧车的子进程里运行")
	}
	os.Exit(helperSidecar())
}

func helperSidecar() int {
	// 参数在「--」之后：--host 127.0.0.1 --port <端口>（与上游侧车的命令行一致）。
	port := ""
	args := os.Args
	for i, a := range os.Args {
		if a == "--" {
			args = os.Args[i+1:]
		}
	}
	for i, a := range args {
		if a == "--port" && i+1 < len(args) {
			port = args[i+1]
		}
	}
	state := os.Getenv("COWORKER_STATE_DIR")
	token := os.Getenv("COWORKER_API_TOKEN")
	if state == "" || token == "" || port == "" {
		fmt.Fprintln(os.Stderr, "fake sidecar: missing --port, COWORKER_STATE_DIR or COWORKER_API_TOKEN")
		return 2
	}
	mode := os.Getenv("TGW_TEST_SIDECAR_MODE")
	if mode == "spawn" {
		self, _ := os.Executable()
		cmd := exec.Command(self, "-test.run=^TestHelperSidecar$", "--", "--port", port)
		cmd.Env = append(baseEnv(), "TGW_TEST_SIDECAR=1", "TGW_TEST_SIDECAR_MODE=", "COWORKER_STATE_DIR="+state, "COWORKER_API_TOKEN="+token)
		if err := cmd.Start(); err != nil {
			return 4
		}
		return 0
	}
	if err := os.MkdirAll(state, 0o700); err != nil {
		return 4
	}
	lock := filepath.Join(state, LockFile)
	if pid, ok := holderPID(lock); ok && pid != os.Getpid() && pidAlive(pid) {
		fmt.Fprintf(os.Stderr, "error: another engine (pid %d) already holds the state dir %s\n", pid, state)
		return 3
	}
	if err := os.WriteFile(lock, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return 4
	}
	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		return 4
	}
	fmt.Println("fake sidecar listening on", port)
	mux := http.NewServeMux()
	if mode != "hang" {
		mux.HandleFunc("/v1/health", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		})
	}
	mux.HandleFunc("/v1/capabilities", func(w http.ResponseWriter, r *http.Request) {
		if mode == "unauth" || r.Header.Get("X-OpenWorker-Token") != token {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"missing or invalid OpenWorker sidecar token"}`))
			return
		}
		var names []string
		for _, kv := range os.Environ() {
			if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "TGW_") || strings.HasPrefix(k, "COWORKER_") {
				names = append(names, k)
			}
		}
		sort.Strings(names)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"mode": "desktop", "pid": os.Getpid(), "env": names,
			"stateDir": state, "gateway": os.Getenv("TGW_GATEWAY_BASE_URL"), "lock": os.Getenv("COWORKER_STATE_LOCK"),
			"exitWithParent": os.Getenv("COWORKER_EXIT_WITH_PARENT"), "parentPid": os.Getenv("COWORKER_PARENT_PID"),
			"key": os.Getenv("TGW_WORKBENCH_KEY"), "internalUrl": os.Getenv("TGW_WORKBENCH_INTERNAL_URL"),
			"internalToken": os.Getenv("TGW_WORKBENCH_INTERNAL_TOKEN"),
		})
	})
	mux.HandleFunc("/v1/__exit", func(http.ResponseWriter, *http.Request) { os.Exit(7) })
	_ = http.Serve(ln, mux)
	return 0
}

// newFakePackage 造一个侧车包目录：openworker-server.exe 是测试程序自己的副本，manifest.json 记着它的摘要。
func newFakePackage(t *testing.T, version string) (pkgDir, stateDir string) {
	t.Helper()
	root := t.TempDir()
	pkgDir = filepath.Join(root, "workbench")
	stateDir = filepath.Join(root, "state")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	sum, err := copyFile(self, filepath.Join(pkgDir, sidecarExeName()))
	if err != nil {
		t.Fatal(err)
	}
	writeManifest(t, pkgDir, PackageManifest{Version: version, UpstreamCommit: "test-commit",
		Sidecar: &Tree{Digest: "test", Files: map[string]string{sidecarExeName(): sum}}})
	return pkgDir, stateDir
}

func writeManifest(t *testing.T, pkgDir string, mf PackageManifest) {
	t.Helper()
	raw, _ := json.Marshal(mf)
	if err := os.WriteFile(filepath.Join(pkgDir, ManifestFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func copyFile(src, dst string) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return "", err
	}
	defer out.Close()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(out, h), in); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// newTestManager 用假侧车装配一个 Manager。
func newTestManager(pkgDir, stateDir, mode string) *Manager {
	extra := []string{"TGW_TEST_SIDECAR=1"}
	if mode != "" {
		extra = append(extra, "TGW_TEST_SIDECAR_MODE="+mode)
	}
	return New(Options{
		Version: "0.4.0", PackageDir: pkgDir, StateDir: stateDir,
		BaseURL:      func() string { return "http://127.0.0.1:18787" },
		Key:          func() (string, error) { return "sk-workbench-test-key", nil },
		ReadyTimeout: 10 * time.Second,
		sidecarArgs: func(port int) []string {
			return []string{"-test.run=^TestHelperSidecar$", "--", "--host", "127.0.0.1", "--port", strconv.Itoa(port)}
		},
		extraEnv: extra,
	})
}

// sidecarCaps 带令牌访问假侧车的 /v1/capabilities，并解析它报回的事实。
func sidecarCaps(t *testing.T, m *Manager) (map[string]any, int) {
	t.Helper()
	base, token, err := m.endpoint()
	if err != nil {
		t.Fatal(err)
	}
	code, raw, err := get(&http.Client{Timeout: 2 * time.Second}, base+"/v1/capabilities", token)
	if err != nil || code != http.StatusOK {
		t.Fatalf("访问假侧车失败：status=%d err=%v body=%s", code, err, raw)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out, code
}

func hasEnv(names []any, want string) bool {
	for _, n := range names {
		if n == want {
			return true
		}
	}
	return false
}

func waitUntil(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return cond()
}
