package scheduler

// 受管执行（OpenWorker）的测试夹具：在 testSched 之上登记一个 openworker 种类的 agent，
// 建一个「发行目录」（宿主、runner 与清单，摘要与文件一致），把 StartPipe 换成假宿主。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"tgw/internal/agent"
	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/taskexec"
	"tgw/internal/workerproto"
)

// managedFixture 是带受管 agent 的调度器夹具。
type managedFixture struct {
	*testSched
	t *testing.T
	// dir 是发行目录（宿主、runner、清单）。
	dir string
	// agentID 是已启用的受管 agent。
	agentID int64
	// start 是每次启动宿主时调用的函数：返回假宿主与它的脚本。为 nil 时用 newHost。
	start func(spec taskexec.PipeSpec) (*fakeHost, hostScript)
	// configure 在造调度器之前调用（可以改发行清单、给 Options 加布局或检索接口）；重启时再用一次。
	configure func(f *managedFixture, o *Options)
	// mu 保护下面三项：启动在循环 goroutine 里，测试线程读。
	mu     sync.Mutex
	hosts  []*fakeHost // 按启动顺序排列的假宿主
	specs  []taskexec.PipeSpec
	failIn int // 还要失败的启动次数
}

// newManaged 建夹具并启动调度器。宿主脚本被包进 obedient（收到 cancel 就回终帧并退出）；
// 要测「宿主不守约」的用例用 newManagedRaw。
func newManaged(t *testing.T, script hostScript) *managedFixture {
	return newManagedWith(t, script, true)
}

// newManagedRaw 与 newManaged 相同，但脚本原样使用（假宿主不响应 cancel）。
func newManagedRaw(t *testing.T, script hostScript) *managedFixture {
	return newManagedWith(t, script, false)
}

func newManagedWith(t *testing.T, script hostScript, wrap bool) *managedFixture {
	t.Helper()
	return newManagedConfig(t, script, wrap, nil)
}

// newManagedConfig 与 newManagedWith 相同，但在造调度器之前把发行目录与 Options 交给 configure 调整
// （T511：带 context_tools 的清单、工作区布局与检索接口）。
func newManagedConfig(t *testing.T, script hostScript, wrap bool, configure func(f *managedFixture, o *Options)) *managedFixture {
	t.Helper()
	ts := newTestSched(t)
	f := &managedFixture{testSched: ts, t: t, dir: filepath.Join(ts.dir, "dist"), configure: configure}
	f.writeManifest(t, nil)
	ctx := context.Background()
	g, err := ts.st.CreateGroup(ctx, store.GroupInput{ModelName: "ow-model"})
	if err != nil {
		t.Fatal(err)
	}
	a, err := ts.st.CreateAgent(ctx, store.AgentInput{Kind: model.KindOpenWorker, Name: "ow",
		ExePath: filepath.Join(f.dir, agent.ManagedHostFile), Version: "0.1.0-test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ts.st.EnableAgent(ctx, a.ID, store.EnableAgentInput{
		AckUnattended: true, MainGroupID: g.ID, BaseURL: "http://127.0.0.1:8787",
	}); err != nil {
		t.Fatal(err)
	}
	f.agentID = a.ID
	if wrap {
		script = obedient(script)
	}
	wrapped := script
	f.start = func(spec taskexec.PipeSpec) (*fakeHost, hostScript) {
		h := newFakeHost(spec)
		return h, wrapped
	}
	opts := Options{
		Store: ts.st, Clock: ts.clock, DataDir: ts.dir, BaseURL: "http://127.0.0.1:8787",
		ManagedDir: f.dir, StartPipe: f.startPipe, VerifyManaged: func(string) error { return nil },
		Notify: func(id int64) { ts.notify(id) },
	}
	if configure != nil {
		configure(f, &opts)
	}
	ts.sched = New(opts)
	ts.sched.Start()
	t.Cleanup(func() { _ = ts.sched.Close() })
	return f
}

// writeManifest 写发行目录里的三个文件：宿主与 runner 是占位内容，清单里的摘要与它们一致。
func (f *managedFixture) writeManifest(t *testing.T, override map[string]any) {
	t.Helper()
	if err := os.MkdirAll(f.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	digest := func(name, content string) string {
		if err := os.WriteFile(filepath.Join(f.dir, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(content))
		return hex.EncodeToString(sum[:])
	}
	m := map[string]any{
		"protocol": 1, "engineVersion": "0.1.0-test", "bridgeVersion": "0.4.0-test",
		"upstreamCommit": "0000000000000000000000000000000000000000",
		"files": map[string]string{
			agent.ManagedHostFile:   digest(agent.ManagedHostFile, "host"),
			agent.ManagedRunnerFile: digest(agent.ManagedRunnerFile, "runner"),
		},
		"capabilities": []string{"application_callbacks"},
	}
	for k, v := range override {
		m[k] = v
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, agent.ManagedManifestFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

// startPipe 是 Options.StartPipe 的假实现：新造一个假宿主，记下它，起它的脚本。
func (f *managedFixture) startPipe(_ context.Context, spec taskexec.PipeSpec) (taskexec.PipeProcess, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failIn > 0 {
		f.failIn--
		return nil, fmt.Errorf("宿主起不来（测试注入）")
	}
	h, script := f.start(spec)
	h.spec = spec
	f.hosts = append(f.hosts, h)
	f.specs = append(f.specs, spec)
	h.run(f.t, script)
	return h, nil
}

// restartAt 关掉调度器，再用另一个接入地址在同一个存储与发行目录上重建（模拟重启后监听地址变了）。
func (f *managedFixture) restartAt(baseURL string) {
	f.t.Helper()
	if err := f.sched.Close(); err != nil {
		f.t.Fatalf("关闭调度器失败：%v", err)
	}
	f.t.Cleanup(func() { _ = f.sched.Close() })
	opts := Options{
		Store: f.st, Clock: f.clock, DataDir: f.testSched.dir, BaseURL: baseURL,
		ManagedDir: f.dir, StartPipe: f.startPipe, VerifyManaged: func(string) error { return nil },
		Notify: func(id int64) { f.notify(id) },
	}
	if f.configure != nil {
		f.configure(f, &opts)
	}
	f.sched = New(opts)
	f.sched.Start()
}

// host 返回第 n 次启动的假宿主（从 0 数）；还没启动则终止测试。
func (f *managedFixture) host(n int) *fakeHost {
	f.t.Helper()
	waitHost(f.t, func() bool { return len(f.hostsOf()) > n }, fmt.Sprintf("第 %d 个宿主启动", n))
	return f.hostsOf()[n]
}

func (f *managedFixture) hostCount() int { return len(f.hostsOf()) }

func (f *managedFixture) hostsOf() []*fakeHost {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*fakeHost(nil), f.hosts...)
}

// submitManaged 受理一个交给受管 agent 的任务。
func (f *managedFixture) submitManaged(prompt string) *model.Task {
	f.t.Helper()
	task, err := f.sched.Submit(context.Background(), SubmitInput{
		Cwd: f.workdir(), AgentID: &f.agentID, UserPrompt: prompt, FullPrompt: "full:" + prompt,
	})
	if err != nil {
		f.t.Fatalf("提交 %q 失败：%v", prompt, err)
	}
	f.idsMu.Lock()
	f.ids[prompt] = task.ID
	f.idsMu.Unlock()
	return task
}

// ready 让假宿主按发行清单回 ready 帧。
func hostReady(t *testing.T, h *fakeHost) {
	t.Helper()
	h.say(t, workerproto.TypeReady, &workerproto.ReadyBody{
		Protocol: 1, EngineVersion: "0.1.0-test", BridgeVersion: "0.4.0-test", Capabilities: []string{"application_callbacks"},
	})
}

// hostSession 让假宿主回 session 帧（提交号回显 start 的值）。
func hostSession(t *testing.T, h *fakeHost, start workerproto.StartBody, sessionID string) {
	t.Helper()
	h.say(t, workerproto.TypeSession, &workerproto.SessionBody{SessionID: sessionID, SubmissionID: start.SubmissionID, Cursor: 3})
}

// hostEnd 让假宿主回终帧并退出。
func hostEnd(t *testing.T, h *fakeHost, start workerproto.StartBody, sessionID string, status workerproto.EndStatus, code int) {
	t.Helper()
	hostEndDetail(t, h, start, sessionID, status, "", code)
}

// hostEndDetail 同 hostEnd，带终帧的脱敏说明 detail（如 limited 的 tgw_budget）。
func hostEndDetail(t *testing.T, h *fakeHost, start workerproto.StartBody, sessionID string, status workerproto.EndStatus, detail string, code int) {
	t.Helper()
	h.say(t, workerproto.TypeEnd, &workerproto.EndBody{
		Status: status, SubmissionID: start.SubmissionID, SessionID: sessionID, Cursor: 7, Pending: []string{}, Detail: detail,
	})
	h.exit(code)
}

// startBody 取出宿主收到的 start 帧。
func startOf(t *testing.T, h *fakeHost) workerproto.StartBody {
	t.Helper()
	var b workerproto.StartBody
	for _, f := range h.sent() {
		if f.Type == workerproto.TypeStart {
			if err := workerproto.DecodeBody(f, &b); err != nil {
				t.Fatalf("start 帧不合法：%v", err)
			}
			return b
		}
	}
	t.Fatal("宿主还没有收到 start 帧")
	return b
}
