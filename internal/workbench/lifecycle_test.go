package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 冷启动加载侧车较慢：默认就绪上限是 60 秒（contracts/sidecar.md 第 1 节），不能把仍在启动的进程提前结束掉。
func TestLifecycleDefaultReadyTimeout(t *testing.T) {
	if got := New(Options{}).opt.ReadyTimeout; got != 60*time.Second {
		t.Fatalf("默认就绪上限应是 60 秒，实际 %s", got)
	}
}

// T704：就绪握手分两步（存活、鉴权），侧车只拿到白名单里的系统变量与本次注入的变量，令牌与专属 Key 不进日志，
// 重复启动幂等，停止后没有遗留进程。
func TestLifecycleReadyHandshake(t *testing.T) {
	ctx := context.Background()
	pkg, state := newFakePackage(t, "0.4.0")
	t.Setenv("TGW_SHOULD_NOT_LEAK", "secret-value") // 父进程里的无关变量与代理：侧车一个都不该看到
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9")
	t.Setenv("COWORKER_STATE_DIR", `C:\elsewhere`)
	m := newTestManager(pkg, state, "")
	t.Cleanup(m.Stop)

	if got := m.Status().State; got != StateStopped {
		t.Fatalf("启动前状态应是 stopped，实际 %s", got)
	}
	if err := m.Start(ctx); err != nil {
		t.Fatalf("启动失败：%v", err)
	}
	st := m.Status()
	if st.State != StateReady || st.PID <= 0 || st.Version != "0.4.0" || st.UpstreamCommit != "test-commit" {
		t.Fatalf("就绪后的状态不对：%+v", st)
	}

	caps, _ := sidecarCaps(t, m)
	if caps["pid"].(float64) != float64(st.PID) {
		t.Errorf("就绪握手对面的进程（%v）不是登记的进程（%d）", caps["pid"], st.PID)
	}
	for key, want := range map[string]string{
		"stateDir": state, "gateway": "http://127.0.0.1:18787/v1", "lock": "strict", "exitWithParent": "1",
		"parentPid": strconv.Itoa(os.Getpid()), "key": "sk-workbench-test-key", "internalUrl": "http://127.0.0.1:18787",
	} {
		if caps[key] != want {
			t.Errorf("侧车看到的 %s 是 %v，想要 %q", key, caps[key], want)
		}
	}
	if caps["internalToken"] == "" || len(caps["internalToken"].(string)) != 64 {
		t.Errorf("内部令牌应是每次启动随机生成的 32 字节：%v", caps["internalToken"])
	}
	names := caps["env"].([]any)
	for _, want := range []string{"COWORKER_STATE_DIR", "COWORKER_API_TOKEN", "COWORKER_STATE_LOCK", "TGW_WORKBENCH_KEY",
		"TGW_WORKBENCH_INTERNAL_TOKEN", "TGW_WORKBENCH_INTERNAL_URL", "TGW_GATEWAY_BASE_URL"} {
		if !hasEnv(names, want) {
			t.Errorf("侧车没有收到 %s：%v", want, names)
		}
	}
	for _, unwanted := range []string{"TGW_SHOULD_NOT_LEAK", "HTTPS_PROXY"} {
		if hasEnv(names, unwanted) {
			t.Errorf("侧车不该看到 %s：%v", unwanted, names)
		}
	}
	if caps["stateDir"] == `C:\elsewhere` {
		t.Error("侧车沿用了父进程里的 COWORKER_STATE_DIR")
	}

	base, token, err := m.endpoint()
	if err != nil {
		t.Fatal(err)
	}
	if code, _, _ := get(&http.Client{Timeout: 2 * time.Second}, base+"/v1/capabilities", ""); code != http.StatusUnauthorized {
		t.Errorf("不带令牌访问应 401，实际 %d", code)
	}
	if strings.Contains(m.Logs(), token) {
		t.Errorf("日志里出现了侧车令牌：%q", m.Logs())
	}

	// 已就绪时再启动是幂等的：还是同一个进程。
	if err := m.Start(ctx); err != nil || m.Status().PID != st.PID {
		t.Errorf("重复启动应幂等：err=%v pid=%d，想要 %d", err, m.Status().PID, st.PID)
	}
	// 输出里出现令牌与专属 Key 时，读出来已被抹掉。
	m.logs.write([]byte("token=" + token + " key=sk-workbench-test-key\n"))
	if logs := m.Logs(); strings.Contains(logs, token) || strings.Contains(logs, "sk-workbench-test-key") || !strings.Contains(logs, "…") {
		t.Errorf("日志没有脱敏：%q", logs)
	}

	oldPID := st.PID
	m.Stop()
	if st := m.Status(); st.State != StateStopped || st.PID != 0 || st.Code != "" {
		t.Errorf("停止后的状态不对：%+v", st)
	}
	if pidAlive(oldPID) {
		t.Error("停止后侧车进程还在")
	}
	m.Stop() // 重复停止
	if _, _, err := m.endpoint(); err == nil {
		t.Error("停止后不应再给出侧车的接入地址")
	}
	// 停止之后可以再次启动（新进程），状态目录原样复用。
	if err := m.Start(ctx); err != nil {
		t.Fatalf("再次启动失败：%v", err)
	}
	if pid := m.Status().PID; pid == 0 || pid == st.PID {
		t.Errorf("再次启动应是新进程：%d（原 %d）", pid, st.PID)
	}
	m.Stop()
}

// T704：组件缺失、版本不符、文件被替换、多出未登记的文件时拒绝启动，而且不拉起任何进程。
func TestLifecycleComponentChecks(t *testing.T) {
	cases := []struct {
		name, code string
		mutate     func(t *testing.T, pkg, state string) (string, string)
	}{
		{"目录不存在", CodeComponentMissing, func(_ *testing.T, pkg, state string) (string, string) {
			return pkg + "-missing", state
		}},
		{"清单版本不符", CodeVersionMismatch, func(t *testing.T, pkg, state string) (string, string) {
			mf, err := VerifyPackage(pkg, "0.4.0")
			if err != nil {
				t.Fatal(err)
			}
			mf.Version = "0.3.9"
			writeManifest(t, pkg, *mf)
			return pkg, state
		}},
		{"可执行文件被替换", CodeDigestMismatch, func(t *testing.T, pkg, state string) (string, string) {
			f, err := os.OpenFile(filepath.Join(pkg, sidecarExeName()), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = f.WriteString("tampered")
			_ = f.Close()
			return pkg, state
		}},
		{"多出未登记的文件", CodeDigestMismatch, func(t *testing.T, pkg, state string) (string, string) {
			if err := os.MkdirAll(filepath.Join(pkg, "_internal"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(pkg, "_internal", "extra.dll"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			return pkg, state
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pkg, state := newFakePackage(t, "0.4.0")
			pkg, state = c.mutate(t, pkg, state)
			m := newTestManager(pkg, state, "")
			t.Cleanup(m.Stop)
			err := m.Start(context.Background())
			var e *Error
			if !errors.As(err, &e) || e.Code != c.code {
				t.Fatalf("应返回 %s，实际 %v", c.code, err)
			}
			if st := m.Status(); st.State != StateError || st.Code != c.code || st.PID != 0 {
				t.Errorf("状态不对：%+v", st)
			}
			if m.proc != nil {
				t.Error("核对失败时不该有进程留在手上")
			}
			if got := Inspect(pkg, "0.4.0"); got.OK || got.Code != c.code {
				t.Errorf("Inspect 应报告 %s 不通过，实际 %+v", c.code, got)
			}
		})
	}
	if c := Inspect(filepath.Join(t.TempDir(), "nowhere"), "0.4.0"); c.OK || c.Code != CodeComponentMissing || c.Missing == nil {
		t.Errorf("缺目录时 Inspect 应报告 component_missing：%+v", c)
	}
}

// T704：进程起来了但不认令牌、或一直不就绪时，握手按超时失败并结束进程。
func TestLifecycleHandshakeFailures(t *testing.T) {
	ctx := context.Background()
	pkg, state := newFakePackage(t, "0.4.0")
	unauth := newTestManager(pkg, state, "unauth")
	t.Cleanup(unauth.Stop)
	err := unauth.Start(ctx)
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeNotReady || !strings.Contains(err.Error(), "不接受本次启动的令牌") {
		t.Fatalf("不认令牌时应以 not_ready 失败，实际 %v", err)
	}
	if unauth.proc != nil {
		t.Error("握手失败后进程应被结束")
	}

	pkg2, state2 := newFakePackage(t, "0.4.0")
	hang := newTestManager(pkg2, state2, "hang")
	hang.opt.ReadyTimeout = 400 * time.Millisecond
	t.Cleanup(hang.Stop)
	start := time.Now()
	err = hang.Start(ctx)
	if !errors.As(err, &e) || e.Code != CodeNotReady || !strings.Contains(err.Error(), "没有就绪") {
		t.Fatalf("一直不就绪时应以 not_ready 失败，实际 %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("握手应在超时后立即结束，实际用了 %s", took)
	}
	pid, _ := holderPID(filepath.Join(state2, LockFile))
	if pidAlive(pid) {
		t.Errorf("握手超时后进程（pid %d）还在", pid)
	}
}

// T711：受保护的就绪握手（补丁 0008）。/internal/ready 只认本次启动的令牌，报告构建版本、内部协议版本
// 与本进程号；与组件清单或拉起的子进程任何一项不符，都以 not_ready 失败并结束进程；不带这个接口的侧车
// （没打补丁 0008）同样拒绝。
func TestLifecycleProtectedReadyHandshake(t *testing.T) {
	ctx := context.Background()
	pkg, state := newFakePackage(t, "0.4.0")
	m := newTestManager(pkg, state, "")
	t.Cleanup(m.Stop)
	if err := m.Start(ctx); err != nil {
		t.Fatalf("启动失败：%v", err)
	}
	base, token, reason := m.endpoint()
	if reason != nil {
		t.Fatal(reason)
	}
	client := &http.Client{Timeout: 2 * time.Second}
	if code, _, _ := get(client, base+"/internal/ready", ""); code != http.StatusUnauthorized {
		t.Errorf("不带令牌访问 /internal/ready 应 401，实际 %d", code)
	}
	code, body, err := get(client, base+"/internal/ready", token)
	if err != nil || code != http.StatusOK {
		t.Fatalf("带令牌访问 /internal/ready 失败：status=%d err=%v body=%s", code, err, body)
	}
	var ready struct {
		Version  string `json:"version"`
		Protocol int    `json:"protocol"`
		PID      int    `json:"pid"`
	}
	if err := json.Unmarshal(body, &ready); err != nil {
		t.Fatal(err)
	}
	if ready.Version != fakeSidecarVersion || ready.Protocol != sidecarReadyProtocol || ready.PID != m.Status().PID {
		t.Errorf("就绪应答不对：%+v（进程 %d）", ready, m.Status().PID)
	}

	cases := []struct{ mode, want string }{
		{"badversion", "构建版本"},
		{"badprotocol", "内部协议版本"},
		{"badpid", "进程标识不符"},
		{"noready", "没有内部就绪接口"},
		{"ready-unauth", "不接受本次启动的令牌"},
	}
	for _, c := range cases {
		t.Run(c.mode, func(t *testing.T) {
			pkg, state := newFakePackage(t, "0.4.0")
			fail := newTestManager(pkg, state, c.mode)
			t.Cleanup(fail.Stop)
			err := fail.Start(ctx)
			var e *Error
			if !errors.As(err, &e) || e.Code != CodeNotReady || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("应返回 not_ready 并说明「%s」，实际 %v", c.want, err)
			}
			if fail.proc != nil {
				t.Error("握手失败后进程应被结束")
			}
			if st := fail.Status(); st.State != StateError || st.Code != CodeNotReady || st.PID != 0 {
				t.Errorf("状态不对：%+v", st)
			}
			if pid, _ := holderPID(filepath.Join(state, LockFile)); pidAlive(pid) {
				t.Errorf("握手失败后进程（pid %d）还在", pid)
			}
		})
	}
}

// T704：同一个状态目录只允许一个工作台。第二个实例以 already_running 失败，第一个不受影响；
// 第一个停止之后第二个才能启动。
func TestLifecycleSingleInstance(t *testing.T) {
	ctx := context.Background()
	pkg, state := newFakePackage(t, "0.4.0")
	first := newTestManager(pkg, state, "")
	second := newTestManager(pkg, state, "")
	t.Cleanup(first.Stop)
	t.Cleanup(second.Stop)
	if err := first.Start(ctx); err != nil {
		t.Fatal(err)
	}
	firstPID := first.Status().PID

	err := second.Start(ctx)
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeAlreadyRunning {
		t.Fatalf("第二个实例应以 already_running 失败，实际 %v", err)
	}
	if second.proc != nil || second.Status().State != StateError {
		t.Errorf("第二个实例失败后不该留着进程：%+v", second.Status())
	}
	// 第一个实例的侧车还活着，也没有被当成「遗留侧车」回收掉。
	if st := first.Status(); st.State != StateReady || st.PID != firstPID || !pidAlive(firstPID) {
		t.Errorf("第一个实例应不受影响：%+v", st)
	}
	if _, _, err := second.endpoint(); err == nil {
		t.Error("未就绪的实例不应给出接入地址")
	}
	first.Stop()
	if err := second.Start(ctx); err != nil {
		t.Fatalf("第一个实例停止后，第二个应能启动：%v", err)
	}
}

// T704：上一次异常退出留下的侧车（启动它的进程已经不在）在下一次启动前被回收；
// 锁文件里是别的程序时不碰。
func TestLifecycleReapsLeftover(t *testing.T) {
	pkg, state := newFakePackage(t, "0.4.0")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	// spawn 模式的假侧车：再拉起一个普通假侧车后自己退出，留下「启动它的进程已经不在」的侧车。
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(pkg, sidecarExeName()), "-test.run=^TestHelperSidecar$", "--", "--port", strconv.Itoa(port))
	cmd.Env = append(baseEnv(), "TGW_TEST_SIDECAR=1", "TGW_TEST_SIDECAR_MODE=spawn",
		"COWORKER_STATE_DIR="+state, "COWORKER_API_TOKEN=leftover-token")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("造遗留侧车失败：%v\n%s", err, out)
	}
	lock := filepath.Join(state, LockFile)
	if !waitUntil(10*time.Second, func() bool {
		pid, ok := holderPID(lock)
		return ok && pidAlive(pid)
	}) {
		t.Fatalf("遗留侧车没有起来：%s", out)
	}
	leftover, _ := holderPID(lock)

	m := newTestManager(pkg, state, "")
	t.Cleanup(m.Stop)
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("启动失败：%v", err)
	}
	if pidAlive(leftover) {
		t.Errorf("遗留侧车（pid %d）应被回收", leftover)
	}
	if st := m.Status(); st.State != StateReady || st.PID == leftover {
		t.Errorf("现在占着状态目录的应是新侧车：%+v（遗留 %d）", st, leftover)
	}
	m.Stop()

	// 锁文件里是别的程序（这里是测试进程自己）：不碰它，启动以 already_running 失败。
	if err := os.WriteFile(lock, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	m2 := newTestManager(pkg, state, "")
	t.Cleanup(m2.Stop)
	err = m2.Start(context.Background())
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeAlreadyRunning {
		t.Fatalf("锁文件里是别的程序时应以 already_running 失败，实际 %v", err)
	}
}

// T704：就绪后侧车自己退出（崩溃、被外部结束）时，状态变成带原因的错误，并通知接口层。
func TestLifecycleUnexpectedExit(t *testing.T) {
	pkg, state := newFakePackage(t, "0.4.0")
	m := newTestManager(pkg, state, "")
	t.Cleanup(m.Stop)
	notified := make(chan Status, 1)
	m.opt.OnExit = func(st Status) { notified <- st }
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	base, token, err := m.endpoint()
	if err != nil {
		t.Fatal(err)
	}
	// 假侧车处理这个请求时直接退出，不回响应：连接被断开是预期的。
	_, _, _ = get(&http.Client{Timeout: 2 * time.Second}, base+"/v1/__exit", token)
	var st Status
	select {
	case st = <-notified:
	case <-time.After(10 * time.Second):
		t.Fatal("侧车退出后没有通知接口层")
	}
	if st.State != StateError || st.Code != CodeSidecarExited || !strings.Contains(st.Message, "退出码 7") {
		t.Errorf("异常退出后的状态不对：%+v", st)
	}
	if got := m.Status(); got.State != StateError || got.Code != CodeSidecarExited || got.PID != 0 {
		t.Errorf("Status 应报告异常退出：%+v", got)
	}
	if _, _, err := m.endpoint(); err == nil {
		t.Error("侧车退出后不应再给出接入地址")
	}
	// 异常退出之后可以重新启动。
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("异常退出后重新启动失败：%v", err)
	}
}
