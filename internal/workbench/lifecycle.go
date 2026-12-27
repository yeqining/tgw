package workbench

import (
	"context"
	"errors"
	"sync"
	"time"

	"tgw/internal/taskexec"
)

// State 是工作台组件的状态。
type State string

const (
	StateStopped  State = "stopped"  // 未启动（未启用，或已停用）
	StateStarting State = "starting" // 正在启动：核对组件、拉起侧车、等待就绪
	StateReady    State = "ready"    // 就绪
	StateError    State = "error"    // 启动失败，或就绪后进程异常退出；Status 的 Code 与 Message 说明原因
)

// Status 是组件状态，给启用页、状态接口与日志看。
type Status struct {
	State          State  `json:"state"`
	Version        string `json:"version,omitempty"`
	UpstreamCommit string `json:"upstreamCommit,omitempty"`
	PID            int    `json:"pid,omitempty"`
	Code           string `json:"code,omitempty"`
	Message        string `json:"message,omitempty"`
}

// Options 是 Manager 的装配参数。
type Options struct {
	// Version 是这个 TGW 的版本；侧车包的 manifest.json 必须与它相同。
	Version string
	// PackageDir 是侧车包目录：tgw.exe 旁的 workbench/（openworker-server.exe、_internal/、manifest.json）。
	PackageDir string
	// StateDir 是工作台状态根：<数据根>/workbench。首次启动时创建，之后原样打开。
	StateDir string
	// BaseURL 返回本进程的接入地址（http://127.0.0.1:<端口>）。侧车经它访问网关的模型接口与内部服务。
	BaseURL func() string
	// Key 返回工作台专属对外 Key 的明文；每次启动读一次，只放进子进程环境。
	Key func() (string, error)
	// Models 返回专属 Key 可用的对外模型名（TGW_WORKBENCH_MODELS）与默认模型（TGW_WORKBENCH_MODEL，
	// 空串时取清单第一个）；每次启动读一次，只放进子进程环境。为 nil 时不注入（T712）。
	Models func() (names []string, defaultModel string, err error)
	// OnExit 在就绪后的侧车进程退出时被调用（接口层据此推送状态）。
	OnExit func(Status)
	// ReadyTimeout 是就绪握手的上限，默认 60 秒：首次冷启动解包加载侧车较慢，20 秒会把仍在启动的进程结束掉
	// （contracts/sidecar.md 第 1 节）。
	ReadyTimeout time.Duration
	// SidecarArgs 与 ExtraEnv 只供测试换上假侧车（假侧车是测试程序自己的副本，要带 -test.run 参数与标记环境变量）；
	// 生产装配不设它们，用默认的 --host/--port 与最小环境。
	SidecarArgs func(port int) []string
	ExtraEnv    []string

	startPipe func(context.Context, taskexec.PipeSpec) (taskexec.PipeProcess, error)
}

// Manager 托管一个侧车进程：核对组件、回收遗留进程、启动与停止、就绪握手、输出留尾。
// TGW 里只有一个实例；并发调用是安全的。它不保存任何任务状态。
type Manager struct {
	opt      Options
	mu       sync.Mutex
	state    State
	err      error
	pkg      *PackageManifest
	proc     taskexec.PipeProcess
	port     int
	token    string
	starting bool
	gen      uint64 // 每次启动与每次停止各加一；启动流程据此发现「启动过程中被停止」
	logs     *logTail
	tickets  map[string]ticket // 已签发、还没用的工作台连接票据（ws.go）
	// internalToken 是本次启动给侧车的内部令牌（TGW_WORKBENCH_INTERNAL_TOKEN）；内部服务只认它。
	internalToken string
	// inspected 是最近一次组件核对的结果与时间（Components）。
	inspected   Components
	inspectedAt time.Time
}

// inspectTTL 是组件核对结果的缓存时间：核对要读完整个侧车包（约 100 MB），状态接口会被反复读取，不必每次都算。
const inspectTTL = 15 * time.Second

// Components 核对侧车包是否齐备、版本是否相符，给状态接口与启用页看。就绪时直接报告齐备（启动前已经核对过）；
// 其余状态现算，结果缓存一小段时间。
func (m *Manager) Components() Components {
	m.mu.Lock()
	ready, pkg, cached, at := m.state == StateReady, m.pkg, m.inspected, m.inspectedAt
	m.mu.Unlock()
	if ready && pkg != nil {
		return Components{OK: true, Version: pkg.Version, UpstreamCommit: pkg.UpstreamCommit, Files: len(pkg.Sidecar.Files)}
	}
	if !at.IsZero() && time.Since(at) < inspectTTL {
		return cached
	}
	c := Inspect(m.opt.PackageDir, m.opt.Version)
	m.mu.Lock()
	m.inspected, m.inspectedAt = c, time.Now()
	m.mu.Unlock()
	return c
}

// CheckComponents 现算一次组件核对（绕过 15 秒的组件缓存并写回最新结果）：启用前调用，修复组件后不必等缓存过期。
// 就绪时直接报告齐备（启动前已经核对过）。
func (m *Manager) CheckComponents() Components {
	m.mu.Lock()
	ready, pkg := m.state == StateReady, m.pkg
	m.mu.Unlock()
	if ready && pkg != nil {
		return Components{OK: true, Version: pkg.Version, UpstreamCommit: pkg.UpstreamCommit, Files: len(pkg.Sidecar.Files)}
	}
	c := Inspect(m.opt.PackageDir, m.opt.Version)
	m.mu.Lock()
	m.inspected, m.inspectedAt = c, time.Now()
	m.mu.Unlock()
	return c
}

func New(opt Options) *Manager {
	if opt.ReadyTimeout <= 0 {
		opt.ReadyTimeout = 60 * time.Second
	}
	if opt.startPipe == nil {
		opt.startPipe = taskexec.StartPipe
	}
	if opt.SidecarArgs == nil {
		opt.SidecarArgs = func(port int) []string {
			return []string{"--host", "127.0.0.1", "--port", itoa(port)}
		}
	}
	return &Manager{opt: opt, state: StateStopped, logs: newLogTail(16 << 10)}
}

// Status 返回组件状态。
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := Status{State: m.state}
	if m.pkg != nil {
		s.Version, s.UpstreamCommit = m.pkg.Version, m.pkg.UpstreamCommit
	}
	if m.proc != nil {
		s.PID = m.proc.PID()
	}
	var e *Error
	if errors.As(m.err, &e) {
		s.Code, s.Message = e.Code, e.Message
	} else if m.err != nil {
		s.Code, s.Message = CodeStartFailed, m.err.Error()
	}
	return s
}

// Logs 返回侧车输出的尾部（已脱敏）。
func (m *Manager) Logs() string {
	m.mu.Lock()
	proc := m.proc
	m.mu.Unlock()
	if proc == nil {
		return m.logs.String()
	}
	return m.logs.redact(m.logs.String() + "\n" + proc.StderrTail())
}

// endpoint 返回侧车的接入地址与本次启动的令牌；未就绪时返回原因。
func (m *Manager) endpoint() (base, token string, err *Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state != StateReady || m.proc == nil {
		return "", "", m.reasonLocked()
	}
	return "http://127.0.0.1:" + itoa(m.port), m.token, nil
}

// reasonLocked 返回工作台当前不能用的原因，调用方持有 m.mu。未启用、启动中与各种失败分别给出不同的错误码，
// 看板据此区分「去启用」「稍等重试」与「修复组件」（规格 FR-702）。
func (m *Manager) reasonLocked() *Error {
	switch m.state {
	case StateStopped:
		return coded(CodeDisabled, "工作台未启用")
	case StateStarting:
		return coded(CodeNotReady, "工作台正在启动")
	}
	var e *Error
	if errors.As(m.err, &e) {
		return coded(e.Code, "%s", e.Message)
	}
	if m.err != nil {
		return coded(CodeStartFailed, "%s", m.err.Error())
	}
	return coded(CodeNotReady, "工作台没有就绪")
}

// Start 核对组件、回收遗留侧车、拉起侧车并等到就绪。已就绪时直接返回。
// 失败时进程一定已经被结束，原因以带错误码的 Error 返回，并留在 Status 里。
func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	if m.starting || m.proc != nil {
		ready := m.state == StateReady
		m.mu.Unlock()
		if ready {
			return nil
		}
		return coded(CodeStartFailed, "工作台正在启动")
	}
	m.starting, m.state, m.err = true, StateStarting, nil
	m.gen++
	gen := m.gen
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.starting = false
		m.mu.Unlock()
	}()
	return m.launch(ctx, gen)
}

// stoppedIn 报告从第 gen 次启动开始到现在，Stop 是否被调用过。
func (m *Manager) stoppedIn(gen uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.gen != gen
}

// Stop 结束侧车进程树并回收端口，可以重复调用。启动过程中调用时：进程已经拉起的立即结束，
// 还没拉起的不再拉起，正在进行的启动以「被停止」收尾。
func (m *Manager) Stop() {
	m.mu.Lock()
	proc := m.proc
	m.proc, m.state, m.err, m.gen, m.internalToken = nil, StateStopped, nil, m.gen+1, ""
	m.mu.Unlock()
	if proc != nil {
		proc.Terminate()
		<-proc.Done()
	}
}

// fail 记下启动失败。进程已经不在手上（Stop 已把它收走）时保留 Stop 写下的状态。
func (m *Manager) fail(proc taskexec.PipeProcess, err error) error {
	m.mu.Lock()
	if m.proc == proc {
		m.proc, m.internalToken = nil, ""
		m.state, m.err = StateError, err
	}
	m.mu.Unlock()
	return err
}

// watch 等就绪后的侧车退出。这种退出不是 Stop 造成的（崩溃、被外部结束）：记为错误并通知接口层。
func (m *Manager) watch(proc taskexec.PipeProcess) {
	code, _ := proc.Wait()
	m.mu.Lock()
	if m.proc != proc { // Stop 已经处理过它
		m.mu.Unlock()
		return
	}
	m.proc, m.internalToken = nil, ""
	m.state = StateError
	m.err = coded(CodeSidecarExited, "工作台进程已退出（退出码 %d）", code)
	st := Status{State: m.state, Code: CodeSidecarExited, Message: m.err.Error()}
	if m.pkg != nil {
		st.Version, st.UpstreamCommit = m.pkg.Version, m.pkg.UpstreamCommit
	}
	fn := m.opt.OnExit
	m.mu.Unlock()
	if fn != nil {
		fn(st)
	}
}
