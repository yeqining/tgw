package scheduler

// 带存储层的调度器测试夹具（T132、T133、T138 及之后用）。
// 时钟是 model.Fake：测试自己推进时间，再 Drain() 让调度器跑一轮并等它空闲，全程没有 sleep 轮询。
// 进程不真的启动：Options.Start 换成假进程，测试决定它输出什么、何时以什么退出码结束。

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/taskexec"
)

// ---- 假进程 ----

// fakeProc 实现taskexec.Process：输出流是一对管道，测试往里写行；结束时关闭写端。
type fakeProc struct {
	stdoutR *io.PipeReader
	stdoutW *io.PipeWriter
	stderrR *io.PipeReader
	stderrW *io.PipeWriter
	done    chan struct{}

	mu      sync.Mutex
	stopped bool
	code    int
	terms   int // Terminate 被调用的次数
}

func newFakeProc() *fakeProc {
	or, ow := io.Pipe()
	er, ew := io.Pipe()
	return &fakeProc{stdoutR: or, stdoutW: ow, stderrR: er, stderrW: ew, done: make(chan struct{})}
}

func (p *fakeProc) Stdout() io.Reader     { return p.stdoutR }
func (p *fakeProc) Stderr() io.Reader     { return p.stderrR }
func (p *fakeProc) Done() <-chan struct{} { return p.done }
func (p *fakeProc) PID() int              { return 0 }

// Terminate 等价于进程被杀：记一次，以 -1 结束。可重复调用。
func (p *fakeProc) Terminate() {
	p.mu.Lock()
	p.terms++
	p.mu.Unlock()
	p.finish(-1)
}

// Wait 等进程结束并返回退出码。
func (p *fakeProc) Wait() (int, error) {
	<-p.done
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.code, nil
}

// say 往标准输出写一行（调度器的读 goroutine 会喂给适配器的解析器）。已结束时不做事。
func (p *fakeProc) say(line string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return
	}
	_, _ = io.WriteString(p.stdoutW, line+"\n")
}

// sayErr 往标准错误写一行。已结束时不做事。
func (p *fakeProc) sayErr(line string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return
	}
	_, _ = io.WriteString(p.stderrW, line+"\n")
}

// finish 以退出码 code 结束进程：关闭两个写端，调度器的读 goroutine 读到 EOF 后发出退出报告。
func (p *fakeProc) finish(code int) {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return
	}
	p.stopped = true
	p.code = code
	p.mu.Unlock()
	p.stdoutW.Close()
	p.stderrW.Close()
	close(p.done)
}

// terminated 报告进程是否已经结束。
func (p *fakeProc) terminated() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopped
}

// ---- 启动记录 ----

// procLog 记录调度器每次启动进程时的 Spec 与对应的假进程。
// Options.Start 的签名里没有任务编号，所以按提示词（Args 的最后一个位置参数）对应任务。
type procLog struct {
	mu    sync.Mutex
	specs []taskexec.Spec
	procs map[string]*fakeProc
	// failNext 非空时下一次启动返回这个错误（模拟进程起不来）。
	failNext error
}

func newProcLog() *procLog { return &procLog{procs: map[string]*fakeProc{}} }

// start 是 Options.Start 的假实现。
func (l *procLog) start(_ context.Context, spec taskexec.Spec) (taskexec.Process, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failNext != nil {
		err := l.failNext
		l.failNext = nil
		return nil, err
	}
	p := newFakeProc()
	l.specs = append(l.specs, spec)
	l.procs[promptOf(spec)] = p
	return p, nil
}

// promptOf 取 spec 对应的提示词（适配器把提示词放在最后一个位置参数）。
func promptOf(spec taskexec.Spec) string {
	if n := len(spec.Args); n > 0 {
		return spec.Args[n-1]
	}
	return ""
}

// starts 返回启动次数。
func (l *procLog) starts() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.specs)
}

// args 返回第 i 次启动的命令行参数（从 0 数）。
func (l *procLog) args(i int) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.specs[i].Args...)
}

// env 返回第 i 次启动的环境变量（从 0 数）。
func (l *procLog) env(i int) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.specs[i].Env...)
}

// proc 返回某个任务（按提交时的 prompt）对应的假进程；还没启动过则 nil。
// 适配器把完整提示词放在最后一个位置参数，而 submit 把完整提示词定为 "full:"+prompt。
func (l *procLog) proc(prompt string) *fakeProc {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.procs["full:"+prompt]
}

// last 返回最近一次启动的假进程。
func (l *procLog) last() *fakeProc {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.specs) == 0 {
		return nil
	}
	return l.procs[promptOf(l.specs[len(l.specs)-1])]
}

// ---- 夹具 ----

// testSched 是一个带存储、带已启用 agent 的调度器。
type testSched struct {
	t   *testing.T
	st  *store.Store
	dir string
	// clock 是存储与调度器共用的假时钟。
	clock *model.Fake
	sched *Scheduler
	log   *procLog
	// agentID 是已启用的 agent（种类 claude-code，适配器的行为与真实 Claude Code 一致）。
	agentID int64
	// notes 是调度器每次推送状态变化时投递的任务编号（带缓冲；满了丢最旧的也不影响等待）。
	notes chan int64
	// notified 是各任务被推送的次数。
	notifiedMu sync.Mutex
	notified   map[int64]int
	// ids 记提交时的 prompt → 任务编号。
	idsMu sync.Mutex
	ids   map[string]int64
}

func newTestSched(t *testing.T) *testSched {
	t.Helper()
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC))
	st, err := store.Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()

	// 登记并启用一个 agent：走生产路径（建 token group → 登记 → 启用），不直接写表
	g, err := st.CreateGroup(ctx, store.GroupInput{ModelName: "fake-model"})
	if err != nil {
		t.Fatal(err)
	}
	a, err := st.CreateAgent(ctx, store.AgentInput{Kind: model.KindClaudeCode, Name: "fake", ExePath: "fake.exe"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.EnableAgent(ctx, a.ID, store.EnableAgentInput{
		AckUnattended: true, MainGroupID: g.ID, BaseURL: "http://127.0.0.1:8787",
	}); err != nil {
		t.Fatal(err)
	}

	ts := &testSched{t: t, st: st, dir: dir, clock: clock, log: newProcLog(), agentID: a.ID,
		notified: map[int64]int{}, notes: make(chan int64, 256), ids: map[string]int64{}}
	ts.sched = New(Options{
		Store:   st,
		Clock:   clock,
		DataDir: dir,
		BaseURL: "http://127.0.0.1:8787",
		Start:   ts.log.start,
		Notify:  func(id int64) { ts.notify(id) },
	})
	return ts
}

func (ts *testSched) notify(id int64) {
	ts.notifiedMu.Lock()
	ts.notified[id]++
	ts.notifiedMu.Unlock()
	select {
	case ts.notes <- id:
	default: // 缓冲满了就丢：等待方按次数判断，不依赖每一条都送达
	}
}

// notifyCount 返回某个任务被推送状态变化的次数。
func (ts *testSched) notifyCount(id int64) int {
	ts.notifiedMu.Lock()
	defer ts.notifiedMu.Unlock()
	return ts.notified[id]
}

// waitNotified 等某个任务的推送次数达到 n（调度器每迁移一次任务就推送一次）。
// 最多等 5 秒，超时终止测试——永久挂死比一个明确的失败难查得多。
func (ts *testSched) waitNotified(id int64, n int) {
	ts.t.Helper()
	deadline := time.After(5 * time.Second)
	for ts.notifyCount(id) < n {
		select {
		case <-ts.notes:
		case <-deadline:
			ts.t.Fatalf("等任务 %d 的第 %d 次状态推送超时（已推 %d 次）", id, n, ts.notifyCount(id))
			return
		}
	}
}

// Start 启动调度器（测试自己决定何时启动，便于先摆好库里的状态）。结束时自动关闭。
func (ts *testSched) Start() {
	ts.t.Helper()
	ts.sched.Start()
	ts.t.Cleanup(func() { _ = ts.sched.Close() })
}

// workdir 建一个新的工作目录（每个任务各用一个，工作目录互斥不干扰）。
func (ts *testSched) workdir() string {
	ts.t.Helper()
	d := filepath.Join(ts.t.TempDir(), "work")
	if err := os.MkdirAll(d, 0o755); err != nil {
		ts.t.Fatal(err)
	}
	return d
}

// submit 受理一个任务；prompt 同时是标题与完整提示词，也是找回假进程的键。
func (ts *testSched) submit(prompt string, p model.TaskPriority) *model.Task {
	ts.t.Helper()
	task, err := ts.sched.Submit(context.Background(), SubmitInput{
		Cwd: ts.workdir(), Priority: p, AgentID: &ts.agentID, UserPrompt: prompt, FullPrompt: "full:" + prompt,
	})
	if err != nil {
		ts.t.Fatalf("提交 %q 失败：%v", prompt, err)
	}
	ts.idsMu.Lock()
	ts.ids[prompt] = task.ID
	ts.idsMu.Unlock()
	return task
}

// Drain 跑一轮调度并等它跑完。推进时钟、改设置、递交操作后调用。
// 进程还在跑时也能返回（它只等「这一轮」，不等「没有进程」）。
func (ts *testSched) Drain() { ts.sched.Tick() }

// settle 等调度器完全空闲：没有排队的事件，也没有执行中的进程。让进程退出之后调用——
// 退出报告是异步入队的，Tick 不保证它已被处理，而忙碌计数里含进程数，WaitIdle 一定等到它。
func (ts *testSched) settle() { ts.sched.WaitIdle() }

// advance 推进假时钟（墙钟与单调时钟一起）。
func (ts *testSched) advance(d time.Duration) { ts.clock.Advance(d) }

// task 读任务；不存在时终止测试。
func (ts *testSched) task(id int64) *model.Task {
	ts.t.Helper()
	task, err := ts.st.GetTask(context.Background(), id)
	if err != nil {
		ts.t.Fatalf("读任务 %d 失败：%v", id, err)
	}
	return task
}

// runs 读任务的全部执行记录。
func (ts *testSched) runs(id int64) []*model.TaskRun {
	ts.t.Helper()
	runs, err := ts.st.ListRuns(context.Background(), id)
	if err != nil {
		ts.t.Fatalf("读执行记录 %d 失败：%v", id, err)
	}
	return runs
}

// events 读任务的状态变化历史。
func (ts *testSched) events(id int64) []model.TaskEvent {
	ts.t.Helper()
	evs, err := ts.st.ListTaskEvents(context.Background(), id)
	if err != nil {
		ts.t.Fatalf("读事件 %d 失败：%v", id, err)
	}
	return evs
}

// hasEvent 报告任务的事件里是否有迁到 to 且原因含 substr 的记录。
func (ts *testSched) hasEvent(id int64, to model.TaskState, substr string) bool {
	for _, e := range ts.events(id) {
		if e.ToState == to && strings.Contains(e.Reason, substr) {
			return true
		}
	}
	return false
}

// setSchedule 修改调度设置并让调度器重新读设置。先过 model.Settings 的校验（接口层保存前的检查），
// 校验或保存出错时原样返回，测试据此断言非法取值被拒。
func (ts *testSched) setSchedule(mod func(s *model.ScheduleSettings)) error {
	settings, err := ts.st.GetSettings(context.Background())
	if err != nil {
		ts.t.Fatal(err)
	}
	mod(&settings.Schedule)
	if err := settings.Validate(); err != nil {
		return err
	}
	if err := ts.st.SetSettings(context.Background(), settings); err != nil {
		return err
	}
	ts.sched.Reconfigure()
	return nil
}

// runID 取任务当前（最后一条）执行记录的 run_id。
func (ts *testSched) runID(id int64) string {
	runs := ts.runs(id)
	if len(runs) == 0 {
		ts.t.Fatalf("任务 %d 还没有执行记录", id)
	}
	return runs[len(runs)-1].RunID
}

// recordCall 写一条属于该任务当前执行的调用记录（模拟网关记下的模型调用）。
func (ts *testSched) recordCall(id int64, proto model.Protocol, outcome model.CallOutcome, attempts ...model.AttemptOutcome) {
	ts.t.Helper()
	run := ts.runID(id)
	c := &model.Call{
		RequestID: "req-" + run, StartedAt: ts.clock.Now(), FinishedAt: ts.clock.Now(),
		ModelName: "fake-model", InboundProtocol: proto, Outcome: outcome, ErrorHint: "hint",
		AttemptCount: len(attempts), TaskRunID: &run,
	}
	for _, a := range attempts {
		c.Attempts = append(c.Attempts, model.Attempt{Outcome: a})
	}
	if err := ts.st.RecordCall(context.Background(), c); err != nil {
		ts.t.Fatalf("写调用记录失败：%v", err)
	}
}

// quotaExit 让任务的进程「因额度不足中断」：最后一条模型调用是 rejected_threshold，进程以 1 退出，
// 并等调度器处理完这次退出报告（任务已进入等待额度）。
func (ts *testSched) quotaExit(prompt string) {
	ts.t.Helper()
	ts.recordCall(ts.idOf(prompt), model.ProtocolAnthropic, model.OutcomeRejectedThreshold)
	ts.exitWith(prompt, 1)
}

// okExit 让任务的进程「顺利做完」：报告会话标识与完成标志，以 0 退出，并等调度器处理完退出报告。
func (ts *testSched) okExit(prompt string) {
	ts.t.Helper()
	p := ts.proc(prompt)
	p.say(`{"type":"system","subtype":"init","session_id":"sess-` + prompt + `"}`)
	p.say(`{"type":"result","subtype":"success","is_error":false}`)
	ts.exitWith(prompt, 0)
}

// crashExit 让任务的进程「崩溃」：报告会话标识后以 2 退出，没有任何调用记录（其他失败），并等退出报告处理完。
func (ts *testSched) crashExit(prompt string) {
	ts.t.Helper()
	p := ts.proc(prompt)
	p.say(`{"type":"system","subtype":"init","session_id":"sess-` + prompt + `"}`)
	ts.exitWith(prompt, 2)
}

// proc 取任务的假进程；还没启动则终止测试。
func (ts *testSched) proc(prompt string) *fakeProc {
	ts.t.Helper()
	p := ts.log.proc(prompt)
	if p == nil {
		ts.t.Fatalf("进程 %q 还没启动", prompt)
	}
	return p
}

// exitWith 让进程以 code 退出，然后等调度器处理完这次退出报告（任务已按判定迁移并推送了状态变化），
// 再跑一轮调度（空出的执行位已重新挑选）。
func (ts *testSched) exitWith(prompt string, code int) {
	ts.t.Helper()
	before := ts.notifyCount(ts.idOf(prompt))
	ts.proc(prompt).finish(code)
	ts.waitNotified(ts.idOf(prompt), before+1)
	ts.sched.Tick()
}

// idOf 按提交时的 prompt 找回任务编号。
func (ts *testSched) idOf(prompt string) int64 {
	ts.t.Helper()
	id, ok := ts.ids[prompt]
	if !ok {
		ts.t.Fatalf("没有提交过任务 %q", prompt)
	}
	return id
}

// 用短间隔跑测试：重试间隔取校验允许的最小值 1 分钟，等待上限 10 分钟。
func shortIntervals(s *model.ScheduleSettings) {
	s.RetryIntervalMS = 60_000
	s.QuotaWaitMaxMS = 600_000
}

// errStartFailed 是假进程「起不来」时返回的错误。
var errStartFailed = errors.New("exec: fake.exe not found")
