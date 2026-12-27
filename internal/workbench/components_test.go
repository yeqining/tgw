package workbench

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// T707：组件核对给状态接口与启用页看。就绪时直接报告齐备；其余状态现算，结果缓存一小段时间。
func TestComponentsCheck(t *testing.T) {
	pkg, state := newFakePackage(t, "0.4.0")
	m := newTestManager(pkg, state, "")
	t.Cleanup(m.Stop)
	if c := m.Components(); !c.OK || c.Version != "0.4.0" || c.UpstreamCommit != "test-commit" || c.Files != 1 || c.Code != "" {
		t.Fatalf("包齐备时应报告可用：%+v", c)
	}

	// 包被改坏：缓存期内仍是上一次的结果，缓存过期后如实反映。
	exe := filepath.Join(pkg, sidecarExeName())
	raw, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	if c := m.Components(); !c.OK {
		t.Fatalf("缓存期内应沿用上一次的核对结果：%+v", c)
	}
	m.mu.Lock()
	m.inspectedAt = time.Time{}
	m.mu.Unlock()
	if c := m.Components(); c.OK || c.Code != CodeComponentMissing || len(c.Missing) != 1 || c.Missing[0] != sidecarExeName() {
		t.Fatalf("可执行文件缺失应报 component_missing 并列出缺的文件：%+v", c)
	}
	if err := os.WriteFile(exe, raw, 0o755); err != nil {
		t.Fatal(err)
	}

	// 版本与这个 TGW 不一致；根本没有侧车包。
	mismatch := New(Options{Version: "9.9.9", PackageDir: pkg, StateDir: state})
	t.Cleanup(mismatch.Stop)
	if c := mismatch.Components(); c.OK || c.Code != CodeVersionMismatch || c.Version != "0.4.0" {
		t.Fatalf("版本不符时应报 version_mismatch 并带上包的版本：%+v", c)
	}
	absent := New(Options{Version: "0.4.0", PackageDir: filepath.Join(t.TempDir(), "nope")})
	t.Cleanup(absent.Stop)
	if c := absent.Components(); c.OK || c.Code != CodeComponentMissing {
		t.Fatalf("没有侧车包时应报 component_missing：%+v", c)
	}

	// 清单没有记侧车构建版本（旧构建脚本的产物）：不能做就绪握手的版本核对，按组件缺失处理。
	mf, err := VerifyPackage(pkg, "0.4.0")
	if err != nil {
		t.Fatal(err)
	}
	noVersion := *mf
	noVersion.SidecarVersion = ""
	writeManifest(t, pkg, noVersion)
	if c := Inspect(pkg, "0.4.0"); c.OK || c.Code != CodeComponentMissing || !strings.Contains(c.Message, "sidecarVersion") {
		t.Fatalf("清单缺 sidecarVersion 应报 component_missing：%+v", c)
	}
	writeManifest(t, pkg, *mf)

	// 就绪之后不再核对：启动前已经核对过，直接报告齐备——运行期间往包目录里放一个未登记的文件也不会被发现。
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("启动失败：%v", err)
	}
	stray := filepath.Join(pkg, "stray.dll")
	if err := os.WriteFile(stray, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if c := m.Components(); !c.OK || c.Version != "0.4.0" || c.UpstreamCommit != "test-commit" || c.Files != 1 {
		t.Fatalf("就绪时应报告齐备：%+v", c)
	}
	// 停止后重新核对：启动时已经把缓存作废，这时能发现多出来的文件。
	m.Stop()
	if c := m.Components(); c.OK || c.Code != CodeDigestMismatch || !strings.Contains(c.Message, "stray.dll") {
		t.Fatalf("停止后应重新核对并发现未登记的文件：%+v", c)
	}
}
