package integration

// v0.4 T504：受管 kind 的接入（specs/006-openworker-execution/contracts/execution.md 第 5 节「受管种类的登记与启用」、
// 第 7 节自检入口）。逐项走真实的 HTTP 往返，受管引擎用 tools/fakemanagedhost 充当，
// 放进一个临时的「发行包」目录（宿主、runner、清单三件套，清单的摘要与文件一致）。
//
// 这个文件是夹具；用例在 v4_managed_agents_test.go。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"tgw/internal/agent"
)

// fakeManaged 是一个临时的「发行包」目录，以及往里写环境变量（控制测试宿主的行为）的办法。
type fakeManaged struct {
	Dir    string
	runner string
}

// setConfig 写宿主同目录的 fakemanagedhost.json，模拟自检/版本/能力异常。
// 受管自检子进程的环境已按契约白名单过滤，测试不能再用 t.Setenv 传递状态。
// 传 nil 或空映射表示恢复默认（全部正常）。
func (fm *fakeManaged) setConfig(t *testing.T, kv map[string]string) {
	t.Helper()
	path := filepath.Join(fm.Dir, "fakemanagedhost.json")
	if len(kv) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return
	}
	raw, err := json.Marshal(kv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

// manifestJSON 是发行清单（plan.md 第 2 节）。
type manifestJSON struct {
	Protocol       int               `json:"protocol"`
	EngineVersion  string            `json:"engineVersion"`
	BridgeVersion  string            `json:"bridgeVersion"`
	UpstreamCommit string            `json:"upstreamCommit"`
	Files          map[string]string `json:"files"`
	Capabilities   []string          `json:"capabilities"`
}

// managedJSON 是看板返回的 managed 字段。
type managedJSON struct {
	Version      string   `json:"version"`
	Protocol     int      `json:"protocol"`
	SelfTest     string   `json:"selfTest"`
	Reason       string   `json:"reason"`
	Capabilities []string `json:"capabilities"`
}

var (
	fakeManagedOnce sync.Once
	fakeManagedBin  string
	fakeManagedErr  error
	fakeManagedDir  string
)

// fakeManagedHostBin 编译 tools/fakemanagedhost，返回二进制路径（整个包只编译一次）。
func fakeManagedHostBin(t *testing.T) string {
	t.Helper()
	fakeManagedOnce.Do(func() {
		dir, err := os.MkdirTemp("", "tgw-int-fakemanaged-*")
		if err != nil {
			fakeManagedErr = fmt.Errorf("创建临时目录失败：%w", err)
			return
		}
		fakeManagedDir = dir // 由 TestMain 统一清理
		bin := filepath.Join(dir, exeName("fakemanagedhost"))
		root, _ := filepath.Abs(filepath.Join("..", ".."))
		cmd := exec.Command("go", "build", "-o", bin, "./tools/fakemanagedhost")
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			fakeManagedErr = fmt.Errorf("编译 fakemanagedhost 失败：%v\n%s", err, out)
			return
		}
		fakeManagedBin = bin
	})
	if fakeManagedErr != nil {
		t.Fatal(fakeManagedErr)
	}
	return fakeManagedBin
}

// newFakeManaged 造一个发行包目录：把测试宿主复制成 tgw-openworker.exe，放一个任意的 runner，
// 写清单。返回的目录交给 e.Admin.ManagedDir。
func newFakeManaged(t *testing.T) *fakeManaged {
	t.Helper()
	bin := fakeManagedHostBin(t)
	dir := t.TempDir()
	fm := &fakeManaged{Dir: dir}
	// 文件名取自实现里的常量：非 Windows 平台上没有 .exe 后缀。
	host := filepath.Join(dir, managedHostFile())
	if data, err := os.ReadFile(bin); err != nil {
		t.Fatal(err)
	} else if err := os.WriteFile(host, data, 0o755); err != nil {
		t.Fatal(err)
	}
	fm.runner = filepath.Join(dir, managedRunnerFile())
	if err := os.WriteFile(fm.runner, []byte("fake runner bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	fm.WriteManifest(t, manifestJSON{Protocol: 1, EngineVersion: "0.1.0-beta.7", BridgeVersion: "0.4.0",
		UpstreamCommit: "5cc16c2", Capabilities: []string{"application_callbacks"},
		Files: map[string]string{managedHostFile(): sha256File(t, host), managedRunnerFile(): sha256File(t, fm.runner)}})
	return fm
}

// WriteManifest 把清单写进目录（会覆盖）。
func (fm *fakeManaged) WriteManifest(t *testing.T, m manifestJSON) {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fm.Dir, agent.ManagedManifestFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func sha256File(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func managedHostFile() string   { return agent.ManagedHostFile }
func managedRunnerFile() string { return agent.ManagedRunnerFile }
