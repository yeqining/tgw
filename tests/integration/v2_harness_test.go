package integration

// v0.2 调度的集成测试骨架（tasks.md T128）。在 v0.1 的 Env 上加调度器与假 agent：
// 调度器、网关、看板接口、存储都在同一个进程里，按 cmd/tgw 的接线方式组装；
// 假 agent 是**真实的子进程**（tools/fakeagent），经真实的 HTTP 往返调用进程内的网关，再转到假上游。
//
// 时钟是 model.Fake：与调度器的单元测试不同，这里进程真的在跑，所以「让事情发生」有两种方式——
//   - 推进假时钟后 Drain()：让调度器「认为时间到了」（重试时刻、超时、等待上限）；
//   - 让假 agent 自己按脚本结束：这是真实时间里的异步事件，要等它必须用 WaitState / Settle。
//
// 等待一律按状态推送同步（调度器每次迁移任务都调 Options.Notify），没有 sleep 轮询。

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"tgw/internal/agent"
	"tgw/internal/model"
	"tgw/internal/scheduler"
	"tgw/internal/store"
)

// schedWait 是等一个异步事件的上限。真实进程的启动与退出通常在几十毫秒内；
// 给到 10 秒是给整机内存紧张时留余量（调度器单测用 5 秒，这里还多了一次进程创建）。
const schedWait = 10 * time.Second

// SchedEnv 是带调度器的测试环境。
type SchedEnv struct {
	*Env
	// Sched 是调度器；测试结束后自动关闭（会终止还在跑的假 agent 进程）。
	Sched *scheduler.Scheduler
	// bin 是编译好的假 agent 二进制。
	bin string
	// notes 是调度器每次推送状态变化时投递的任务编号（带缓冲；满了丢最旧的也不影响等待）。
	// 它只该有**一个**读方：等待方（WaitTask、WaitState…）靠「收到一条就重新读库」工作，
	// 两个等待方同时读会互相抢走通知。要同时观察每一次推送的测试用 Watch，不要另起 goroutine 读它。
	notes chan int64
	// notified 是各任务被推送的次数，与 notes 配合：等待方按次数判断，不依赖每一条都送达。
	notifiedMu sync.Mutex
	notified   map[int64]int
	// watchers 是每一次推送都会被调用的观察者（与 notes 不同：每个观察者都收到每一条，不会被别人抢走）。
	watchersMu sync.Mutex
	watchers   map[int]func(taskID int64)
	nextWatch  int
}

// NewSched 启动一个带调度器的测试环境，并启动调度器。
func NewSched(t *testing.T) *SchedEnv {
	t.Helper()
	e := New(t)
	se := &SchedEnv{
		Env: e, notified: map[int64]int{}, notes: make(chan int64, 1024),
		watchers: map[int]func(int64){},
	}
	se.bin = fakeAgentBin(t)
	se.newSched()
	se.Sched.Start()
	// 测试结束后关闭**当前**的调度器（Restart / Crash 会把它换掉）
	t.Cleanup(func() { _ = se.Sched.Close() })
	return se
}

// newSched 按当前环境新建一个调度器（不启动）。时钟、存储、网关地址都不变——与「TGW 重启」一致：
// 进程重来一遍，数据目录与监听地址还是那些。
func (se *SchedEnv) newSched() {
	se.Sched = scheduler.New(scheduler.Options{
		Store:   se.Store,
		Clock:   se.Clock,
		DataDir: se.Dir,
		// 假 agent 经这个地址调用进程内的网关（httptest.Server 的地址）
		BaseURL: se.Server.URL,
		// 假 agent 不是第三种种类：给 kind = claude-code 的 agent 换上它的适配器
		AdapterFor: func(model.AgentKind) (agent.Adapter, bool) { return agent.Fake{}, true },
		// 与 cmd/tgw 的接线一致：任务变化既通知测试（等待方按推送同步），也推送给看板（tasks.changed）
		Notify: func(id int64) { se.note(id); se.Admin.NotifyTask(id) },
	})
	// 任务接口经这个钩子递交变更；不注入的话写接口一律 503（scheduler_unavailable）
	se.Admin.Scheduler = se.Sched
}

// Restart 模拟 TGW 正常关闭后重新启动：关闭调度器（终止全部 agent 进程、执行中的任务回排队），
// 再在同一个库上新建一个，先做启动恢复（Recover）再启动。
func (se *SchedEnv) Restart() {
	se.t.Helper()
	if err := se.Sched.Close(); err != nil {
		se.t.Fatalf("关闭调度器失败：%v", err)
	}
	se.newSched()
	if err := se.Sched.Recover(context.Background()); err != nil {
		se.t.Fatalf("启动恢复失败：%v", err)
	}
	se.Sched.Start()
}

// Crash 模拟 TGW 非正常退出后重新启动：没有关闭流程——执行中的任务在库里仍是 running、
// 执行记录没有 finished_at（Scheduler.Abandon 终止 agent 进程，但不走收尾）。
// 之后的启动靠 Recover 收尾。
func (se *SchedEnv) Crash() {
	se.t.Helper()
	se.Sched.Abandon()
	se.newSched()
	if err := se.Sched.Recover(context.Background()); err != nil {
		se.t.Fatalf("启动恢复失败：%v", err)
	}
	se.Sched.Start()
}

func (se *SchedEnv) note(id int64) {
	se.notifiedMu.Lock()
	se.notified[id]++
	se.notifiedMu.Unlock()
	se.watchersMu.Lock()
	fns := make([]func(int64), 0, len(se.watchers))
	for _, fn := range se.watchers {
		fns = append(fns, fn)
	}
	se.watchersMu.Unlock()
	for _, fn := range fns {
		fn(id)
	}
	select {
	case se.notes <- id:
	default:
	}
}

// Watch 登记一个每一次推送都会被调用的观察者，返回取消函数。观察者在调度器的循环 goroutine 里被调用，
// 不要阻塞。与 WaitTask 这类等待方不同：观察者收到**每一条**推送，不会与别的等待方互相抢走通知。
// 取消函数返回时保证观察者不会再被调用。
func (se *SchedEnv) Watch(fn func(taskID int64)) (cancel func()) {
	se.watchersMu.Lock()
	id := se.nextWatch
	se.nextWatch++
	se.watchers[id] = fn
	se.watchersMu.Unlock()
	return func() {
		se.watchersMu.Lock()
		delete(se.watchers, id)
		se.watchersMu.Unlock()
	}
}

// FakeAgentOptions 是登记一个使用假 agent 的 agent 时的可选项。
type FakeAgentOptions struct {
	// Script 是假 agent 的脚本（JSON 文本），放在 agent 的 cmd_template 里——假 agent 的适配器从那里取它。
	// 为空时调用网关一次后以 0 退出。
	Script string
	// Name 是 agent 的名字；为空时用 "fake"。
	Name string
	// SubagentGroup 是子 agent 配置的 token group；nil 表示不配置子 agent 档。
	SubagentGroup *int64
	// MaxRunMS 是最长运行时长；nil 表示不限。
	MaxRunMS *int64
	// MaxConcurrent 是这个 agent 的并发上限；nil 表示只受全局上限约束。
	MaxConcurrent *int
}

// AddFakeAgent 登记并启用一个使用假 agent 的 agent，返回它的 id。
// 走生产路径（登记 → 启用 → 可选的子 agent 档），不直接写表：Key 的签发与留存、两档的绑定
// 用的都是真实代码。绕过的只有扫描——可执行文件直接指向假 agent 的二进制。
func (se *SchedEnv) AddFakeAgent(mainGroup int64, opt FakeAgentOptions) int64 {
	se.t.Helper()
	ctx := context.Background()
	name := opt.Name
	if name == "" {
		name = "fake"
	}
	a, err := se.Store.CreateAgent(ctx, store.AgentInput{
		Kind: model.KindClaudeCode, Name: name, ExePath: se.bin, Version: "0.0.0-fake",
		CmdTemplate: strings.TrimSpace(opt.Script), MaxRunMS: opt.MaxRunMS, MaxConcurrent: opt.MaxConcurrent,
	})
	if err != nil {
		se.t.Fatalf("登记假 agent 失败：%v", err)
	}
	if _, _, err := se.Store.EnableAgent(ctx, a.ID, store.EnableAgentInput{
		AckUnattended: true, MainGroupID: mainGroup, BaseURL: se.Server.URL,
	}); err != nil {
		se.t.Fatalf("启用假 agent 失败：%v", err)
	}
	if opt.SubagentGroup != nil {
		if _, err := se.Store.SetTierTx(ctx, nil, a.ID, model.TierSubagent, *opt.SubagentGroup); err != nil {
			se.t.Fatalf("设置子 agent 配置失败：%v", err)
		}
	}
	// 刷新网关的快照。启用签发的 Key 只写进了库；网关鉴权查的是快照（snap.KeyByHash），不刷新就是 401。
	// 生产路径里这由接口层的 mutateAs 在事务提交后完成，这里直接调存储层所以要自己做。
	if err := se.Admin.Reload(ctx); err != nil {
		se.t.Fatalf("刷新快照失败：%v", err)
	}
	return a.ID
}

// Submit 受理一个任务：每个任务各用一个工作目录（工作目录互斥时互不干扰），返回任务。
// prompt 同时是任务描述与找回状态的键；FullPrompt 取 "full:" + prompt。
func (se *SchedEnv) Submit(prompt string, p model.TaskPriority, agentID int64) *model.Task {
	se.t.Helper()
	task, err := se.Sched.Submit(context.Background(), scheduler.SubmitInput{
		Cwd: se.workdir(), Priority: p, AgentID: &agentID, UserPrompt: prompt, FullPrompt: "full:" + prompt,
	})
	if err != nil {
		se.t.Fatalf("提交 %q 失败：%v", prompt, err)
	}
	return task
}

// workdir 建一个新的工作目录。
func (se *SchedEnv) workdir() string {
	se.t.Helper()
	d := filepath.Join(se.t.TempDir(), "work")
	if err := os.MkdirAll(d, 0o755); err != nil {
		se.t.Fatal(err)
	}
	return d
}

// Task 读任务；不存在时终止测试。
func (se *SchedEnv) Task(id int64) *model.Task {
	se.t.Helper()
	task, err := se.Store.GetTask(context.Background(), id)
	if err != nil {
		se.t.Fatalf("读任务 %d 失败：%v", id, err)
	}
	return task
}

// Runs 读任务的全部执行记录。
func (se *SchedEnv) Runs(id int64) []*model.TaskRun {
	se.t.Helper()
	runs, err := se.Store.ListRuns(context.Background(), id)
	if err != nil {
		se.t.Fatalf("读执行记录 %d 失败：%v", id, err)
	}
	return runs
}

// Events 读任务的状态变化历史。
func (se *SchedEnv) Events(id int64) []model.TaskEvent {
	se.t.Helper()
	evs, err := se.Store.ListTaskEvents(context.Background(), id)
	if err != nil {
		se.t.Fatalf("读事件 %d 失败：%v", id, err)
	}
	return evs
}

// CallsForRun 取一次执行的全部调用记录（含 attempts）。
func (se *SchedEnv) CallsForRun(runID string) []*model.Call {
	se.t.Helper()
	calls, err := se.Store.CallsForRun(context.Background(), runID)
	if err != nil {
		se.t.Fatalf("读执行 %s 的调用记录失败：%v", runID, err)
	}
	return calls
}

// SetSchedule 修改调度设置并让调度器重新读设置（并发数、重试间隔、全部暂停…）。
// 先过 model.Settings 的校验：非法取值直接终止测试。
func (se *SchedEnv) SetSchedule(mod func(s *model.ScheduleSettings)) {
	se.t.Helper()
	ctx := context.Background()
	settings, err := se.Store.GetSettings(ctx)
	if err != nil {
		se.t.Fatal(err)
	}
	mod(&settings.Schedule)
	if err := settings.Validate(); err != nil {
		se.t.Fatalf("调度设置不合法：%v", err)
	}
	if err := se.Store.SetSettings(ctx, settings); err != nil {
		se.t.Fatal(err)
	}
	// 与生产的 putSettings 一致：改完设置刷新看板的快照。任务接口从快照里取调度设置
	// （taskView 算有效优先级、列表的排序），不刷新的话接口层还在用旧值。
	if err := se.Admin.Reload(ctx); err != nil {
		se.t.Fatal(err)
	}
	se.Sched.Reconfigure()
}

// SetScheduleViaAPI 经 PUT /api/settings 修改调度设置（与看板的设置页同一条路径）：
// 整组替换 schedule，校验、保存、刷新快照、通知调度器都由接口完成。
func (se *SchedEnv) SetScheduleViaAPI(mod func(s *model.ScheduleSettings)) {
	se.t.Helper()
	ctx := context.Background()
	settings, err := se.Store.GetSettings(ctx)
	if err != nil {
		se.t.Fatal(err)
	}
	mod(&settings.Schedule)
	r := se.API(http.MethodPut, "/api/settings", map[string]any{"schedule": settings.Schedule})
	if r.Status != http.StatusOK {
		se.t.Fatalf("保存调度设置失败：status=%d body=%s", r.Status, r.Body)
	}
	se.Drain()
}

// Drain 跑一轮调度并等这一轮跑完（tasks.md T128 的「等待调度器空闲」）。
// 递交了操作、改了设置之后调用。它只等「这一轮跑完」，不等「没有进程在跑」——进程还在跑时也能返回。
func (se *SchedEnv) Drain() { se.Sched.Tick() }

// AdvanceDrain 推进假时钟 d，再跑一轮调度：让调度器「认为时间到了」（重试时刻、超时、等待上限）。
//
// 注意 d 是 time.Duration（纳秒）：写 60_000 是 60 微秒，不是 60 毫秒。要推进一分钟写 time.Minute。
// 库里的时刻是毫秒整数，换算时乘 time.Millisecond。
func (se *SchedEnv) AdvanceDrain(d time.Duration) {
	se.Clock.Advance(d)
	se.Sched.Tick()
}

// Settle 等调度器完全空闲：没有排队的事件，也没有执行中的进程。
// 假 agent 是真实进程，它的退出报告是异步入队的——让进程按脚本自己退出后用它。
// 注意：任务在自动重试、到点重试时本来就有新进程在跑，「等到空闲」可能永远等不到，那种场合用 WaitState。
func (se *SchedEnv) Settle() { se.Sched.WaitIdle() }

// WaitState 等任务进入状态 st（按状态推送同步，最多 schedWait）。
func (se *SchedEnv) WaitState(id int64, st model.TaskState) *model.Task {
	se.t.Helper()
	return se.WaitTask(id, func(got *model.Task) bool { return got.State == st }, "进入 "+string(st))
}

// WaitTask 等任务满足条件 cond（每收到一次状态推送就重新读库判断，最多 schedWait）。
// desc 用在超时时的报错里。
func (se *SchedEnv) WaitTask(id int64, cond func(*model.Task) bool, desc string) *model.Task {
	se.t.Helper()
	deadline := time.After(schedWait)
	for {
		got := se.Task(id)
		if cond(got) {
			return got
		}
		select {
		case <-se.notes:
		case <-deadline:
			reason := ""
			if got.FailureReason != nil {
				reason = *got.FailureReason
			}
			se.t.Fatalf("等任务 %d「%s」超时，当前 %s（%s）", id, desc, got.State, reason)
			return got
		}
	}
}

// WaitSession 等任务记下会话标识并返回它（最多 schedWait）。
//
// 会话标识落库不是状态迁移，但调度器写完也会推送（任务对象含 sessionId），所以按推送同步。
// 保留 5 毫秒的时间兜底：假 agent 是真实进程，从它打印标识到调度器写库是一条异步的链
// （管道 → 读 goroutine → 解析器 → 事件 → 循环），期间别的事件（启动、让路重算）也会推送，
// 等待方可能被那些推送唤醒而标识还没落库。
func (se *SchedEnv) WaitSession(id int64) string {
	se.t.Helper()
	deadline := time.After(schedWait)
	for {
		if sid := derefStr(se.Task(id).SessionID); sid != "" {
			return sid
		}
		select {
		case <-se.notes:
		case <-time.After(5 * time.Millisecond):
		case <-deadline:
			se.t.Fatalf("等任务 %d 的会话标识超时", id)
			return ""
		}
	}
}

// WaitRuns 等任务的执行记录达到 n 条。
func (se *SchedEnv) WaitRuns(id int64, n int) {
	se.t.Helper()
	deadline := time.After(schedWait)
	for len(se.Runs(id)) < n {
		select {
		case <-se.notes:
		case <-deadline:
			se.t.Fatalf("等任务 %d 的第 %d 条执行记录超时，已有 %d 条", id, n, len(se.Runs(id)))
			return
		}
	}
}

// lastRun 取任务最后一条执行记录；没有则终止测试。
func (se *SchedEnv) lastRun(id int64) *model.TaskRun {
	se.t.Helper()
	runs := se.Runs(id)
	if len(runs) == 0 {
		se.t.Fatalf("任务 %d 还没有执行记录", id)
	}
	return runs[len(runs)-1]
}

// shortIntervals 把重试间隔与等待上限调到校验允许的最小值：重试间隔 1 分钟、等待上限 10 分钟。
func shortIntervals(s *model.ScheduleSettings) {
	s.RetryIntervalMS = 60_000
	s.QuotaWaitMaxMS = 600_000
}

// agentKeyOf 返回某个 agent 的对外 Key 明文（解密留存的密文）。测试用它查这个 Key 上的阈值，
// 或直接以 agent 的身份调用网关。
func (se *SchedEnv) agentKeyOf(agentID int64) string {
	se.t.Helper()
	key, err := se.Store.AgentKeySecret(context.Background(), agentID)
	if err != nil {
		se.t.Fatalf("取 agent %d 的 Key 失败：%v", agentID, err)
	}
	return key
}

// agentKeyID 返回某个 agent 的对外 Key 的 id。
func (se *SchedEnv) agentKeyID(agentID int64) int64 {
	se.t.Helper()
	a, err := se.Store.GetAgent(context.Background(), agentID)
	if err != nil {
		se.t.Fatal(err)
	}
	if a.KeyID == nil {
		se.t.Fatalf("agent %d 没有启用，没有 Key", agentID)
	}
	return *a.KeyID
}

// script 把假 agent 的脚本编成 JSON 文本。每个步骤是一个 map，例如 {"call": 1}、{"exit": 0}、
// {"session": "s-1"}；键名与 tools/fakeagent 的 Step 一致（call、model、exit、sleepMs、print、session、report）。
func script(steps ...map[string]any) string {
	b, err := json.Marshal(steps)
	if err != nil {
		panic(err)
	}
	return string(b)
}
