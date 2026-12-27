package workbench

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"tgw/internal/taskexec"
)

var (
	// errStopped：启动过程中 Stop 被调用。
	errStopped = &Error{Code: CodeStartFailed, Message: "工作台启动过程中被停止"}
	// errNotSidecar：锁文件里的进程不是随包的工作台。
	errNotSidecar = errors.New("不是随包的工作台进程")
)

// launch 是一次完整的启动：核对组件 → 回收遗留侧车 → 拉起进程 → 分两步握手（存活、鉴权）→ 就绪。
// 任何一步失败都结束刚拉起的进程，并把原因记成带错误码的 Error。gen 是这次启动的代号，见 Manager.gen。
func (m *Manager) launch(ctx context.Context, gen uint64) error {
	if m.stoppedIn(gen) {
		return errStopped
	}
	pkg, err := VerifyPackage(m.opt.PackageDir, m.opt.Version)
	if err != nil {
		return m.fail(nil, err)
	}
	if err := ensureStateDir(m.opt.StateDir); err != nil {
		return m.fail(nil, coded(CodeStartFailed, "无法使用工作台状态目录：%v", err))
	}
	if err := m.reapLeftover(); err != nil {
		return m.fail(nil, err)
	}
	if m.opt.Key == nil { // 没有装配专属 Key 的读取（T712 之前）：不能启动
		return m.fail(nil, coded(CodeDisabled, "工作台未启用：没有装配专属 Key"))
	}
	key, err := m.opt.Key()
	if err != nil {
		return m.fail(nil, coded(CodeStartFailed, "读不到工作台专属 Key：%v", err))
	}
	models, defaultModel := "", ""
	if m.opt.Models != nil {
		names, def, err := m.opt.Models()
		if err != nil {
			return m.fail(nil, coded(CodeStartFailed, "读不到工作台可用的模型清单：%v", err))
		}
		models, defaultModel = modelEnv(names, def)
	}
	port, err := freePort()
	if err != nil {
		return m.fail(nil, coded(CodeStartFailed, "找不到空闲的本机端口：%v", err))
	}
	if m.stoppedIn(gen) {
		return errStopped
	}
	base := m.opt.BaseURL()
	env := sidecarEnv{
		StateDir:      m.opt.StateDir,
		APIToken:      randomHex(32),
		InternalToken: randomHex(32),
		GatewayURL:    base + "/v1",
		InternalURL:   base,
		Key:           key,
		Models:        models,
		Model:         defaultModel,
		ParentPID:     os.Getpid(),
		Extra:         m.opt.ExtraEnv,
	}
	proc, err := m.opt.startPipe(ctx, taskexec.PipeSpec{
		Exe: m.sidecarPath(), Args: m.opt.SidecarArgs(port), Cwd: m.opt.PackageDir,
		Env: env.list(), StderrLimit: 8 << 10,
	})
	if err != nil {
		return m.fail(nil, coded(CodeStartFailed, "无法启动工作台进程：%v", err))
	}
	m.mu.Lock()
	interrupted := m.gen != gen // 拉起之后才发现启动过程中被停止
	if !interrupted {
		m.proc, m.port, m.token, m.pkg = proc, port, env.APIToken, pkg
		m.internalToken, m.inspectedAt = env.InternalToken, time.Time{} // 组件已经核对过，缓存作废
		m.logs.reset(env.secrets())
	}
	m.mu.Unlock()
	if interrupted {
		m.discard(proc)
		return errStopped
	}
	go m.pump(proc.Stdout())

	if err := m.waitReady(proc, port, env.APIToken, pkg.SidecarVersion); err != nil {
		return m.fail(proc, err)
	}
	m.mu.Lock()
	stopped := m.proc != proc // 握手期间 Stop 被调用过
	if !stopped {
		m.state = StateReady
	}
	m.mu.Unlock()
	if stopped {
		proc.Wait() // Stop 已经结束并等它退出，这里只收尾
		return errStopped
	}
	go m.watch(proc)
	return nil
}

// discard 结束一个不在手上的进程并等它退出。
func (m *Manager) discard(proc taskexec.PipeProcess) {

	proc.Terminate()
	<-proc.Done()
	proc.Wait()
}

// sidecarPath 是随包侧车的可执行文件。
func (m *Manager) sidecarPath() string {
	return m.opt.PackageDir + string(os.PathSeparator) + sidecarExeName()
}

// sidecarReadyProtocol 是这个 TGW 期望的侧车内部协议版本（补丁 0008 的 READY_PROTOCOL，
// contracts/sidecar.md 第 1 节）。侧车改了内部接口的字段或含义就加一，TGW 与它不一致时拒绝就绪。
const sidecarReadyProtocol = 1

// waitReady 分三步握手（contracts/sidecar.md 第 1 节）：先等进程存活（/v1/health 不需要令牌），
// 再等它接受本次启动的令牌（/v1/capabilities），最后受保护地核对构建版本、协议版本与进程标识
// （/internal/ready，补丁 0008）。分步进行，启动失败时能分清「没起来」「起来了但不认令牌」与「不是配套的侧车」。
// 返回错误时进程已经被结束，Wait 也已经调用过。
func (m *Manager) waitReady(proc taskexec.PipeProcess, port int, token, wantVersion string) error {
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(m.opt.ReadyTimeout)
	live := false
	for time.Now().Before(deadline) {
		select {
		case <-proc.Done():
			code, _ := proc.Wait()
			return exitError(code)
		default:
		}
		if !live {
			if code, _, err := get(client, base+"/v1/health", ""); err == nil && code == http.StatusOK {
				live = true
			}
		} else {
			code, body, err := get(client, base+"/v1/capabilities", token)
			switch {
			case err == nil && code == http.StatusOK:
				var caps struct {
					Mode string `json:"mode"`
				}
				if json.Unmarshal(body, &caps) != nil || caps.Mode != "desktop" {
					return m.discardAs(proc, CodeNotReady, "工作台进程报告的运行模式不是 desktop")
				}
				reason := m.checkReady(client, base, token, wantVersion, proc.PID())
				if reason == nil {
					return nil
				}
				if !errors.Is(reason, errRetryReady) {
					return m.discardAs(proc, CodeNotReady, "%s", reason.Error())
				}
			case err == nil && code == http.StatusUnauthorized:
				return m.discardAs(proc, CodeNotReady, "工作台进程不接受本次启动的令牌")
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	return m.discardAs(proc, CodeNotReady, "工作台在 %s 内没有就绪", m.opt.ReadyTimeout)
}

// errRetryReady 表示这次 /internal/ready 还没给出结论（网络还没通或暂时 5xx），继续等到超时。
var errRetryReady = errors.New("稍后重试")

// checkReady 核对受保护的 /internal/ready（补丁 0008）：本次启动的令牌、构建版本与清单一致、协议版本是
// 这个 TGW 认识的、进程号就是拉起的那个子进程。返回 nil 表示通过；errRetryReady 表示还没到时候；
// 其余是确定的失败原因，调用方结束进程。
func (m *Manager) checkReady(client *http.Client, base, token, wantVersion string, pid int) error {
	code, body, err := get(client, base+"/internal/ready", token)
	if err != nil || code >= 500 {
		return errRetryReady
	}
	switch code {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return errors.New("工作台进程不接受本次启动的令牌")
	case http.StatusNotFound:
		return errors.New("工作台进程没有内部就绪接口：侧车不带补丁 0008，请重新安装完整的 TGW")
	default:
		return fmt.Errorf("工作台进程的就绪接口回答了 %d", code)
	}
	var ready struct {
		Version  string `json:"version"`
		Protocol int    `json:"protocol"`
		PID      int    `json:"pid"`
	}
	if json.Unmarshal(body, &ready) != nil {
		return errors.New("工作台进程的就绪应答不是合法的 JSON")
	}
	if ready.Protocol != sidecarReadyProtocol {
		return fmt.Errorf("工作台进程的内部协议版本是 %d，这个 TGW 需要 %d", ready.Protocol, sidecarReadyProtocol)
	}
	if wantVersion == "" || ready.Version != wantVersion {
		return fmt.Errorf("工作台进程的构建版本是 %q，组件清单记录的是 %q", ready.Version, wantVersion)
	}
	if ready.PID != pid {
		return fmt.Errorf("工作台进程标识不符：进程报告 %d，拉起的是 %d", ready.PID, pid)
	}
	return nil
}

// discardAs 结束握手失败的进程，并返回带错误码的原因。
func (m *Manager) discardAs(proc taskexec.PipeProcess, code string, format string, a ...any) error {
	m.discard(proc)
	return coded(code, format, a...)
}

// exitError 把侧车握手期间的退出翻译成原因。上游用退出码 3 表示状态目录被另一个引擎占着。
func exitError(code int) *Error {
	if code == 3 {
		return coded(CodeAlreadyRunning, "另一个工作台进程正在使用这个状态目录")
	}
	return coded(CodeSidecarExited, "工作台进程在就绪前退出（退出码 %d）", code)
}

func get(client *http.Client, url, token string) (int, []byte, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return 0, nil, err
	}
	if token != "" {
		req.Header.Set("X-OpenWorker-Token", token)
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	return res.StatusCode, body, nil
}

// pump 持续读侧车的标准输出。taskexec 的管道有存量上限，没人读时读端会暂停，子进程写满管道后就会卡住。
func (m *Manager) pump(r io.Reader) {
	if r == nil {
		return
	}
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			_, _ = m.logs.write(buf[:n])
		}
		if err != nil {
			return
		}
	}
}

// reapLeftover 回收上一次异常退出留下的侧车：状态目录的锁文件里记着持有者的 pid。
// 只在它确实是随包的 openworker-server、而且启动它的进程已经不在时才结束它，别的进程一律不碰
// （contracts/sidecar.md 第 1 节）。
func (m *Manager) reapLeftover() error {
	pid, ok := holderPID(m.opt.StateDir + string(os.PathSeparator) + LockFile)
	if !ok {
		return nil
	}
	if err := reapProcess(pid, m.sidecarPath()); err != nil {
		if errors.Is(err, errNotSidecar) {
			return coded(CodeAlreadyRunning, "工作台状态目录被另一个进程（pid %d）占着：%v", pid, err)
		}
		return coded(CodeAlreadyRunning, "无法回收遗留的工作台进程（pid %d）：%v", pid, err)
	}
	return nil
}

// holderPID 读锁文件里记的 pid；文件不存在或内容不是数字时返回假。
func holderPID(path string) (int, bool) {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 || len(raw) > 20 {
		return 0, false
	}
	n := 0
	for _, c := range raw {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, n > 0
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		panic("crypto/rand 不可用：" + err.Error())
	}
	return hex.EncodeToString(buf)
}

// freePort 取一个当前空闲的回环端口。
func freePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

// ensureStateDir 创建工作台状态根。目录已存在时原样使用，不动里面的任何文件。
func ensureStateDir(dir string) error {
	if st, err := os.Stat(dir); err == nil {
		if !st.IsDir() {
			return errors.New("工作台状态目录被同名文件占用")
		}
		return nil
	}
	return os.MkdirAll(dir, 0o700)
}
