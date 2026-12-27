// Package scheduler 是 v0.2 的调度器：把任务按优先级与并发上限交给 agent 进程执行，盯着它的额度与结果，
// 额度不足时等一会儿再续接同一个会话重试。
//
// 调度器是一个单一 goroutine 拥有的状态机（plan.md 第 2 节）：所有任务状态变更都经它排队执行。
// 接口层与命令行通过 Submit、Cancel、Pause、Resume、Retry、SetPriority、Reconfigure 递交变更，
// 这些方法把变更放进事件队列后立即返回，所以接口响应时间不依赖调度器当时的忙碌程度。
//
// 内部循环每次做三件事：收取变更 → 重新判断（重试时刻已到、等待上限、让路重算）→ 挑选并启动。
// 时钟可以替换（测试里用 model.Fake），测试靠 Tick() 主动推进并等待调度器空闲，不用 sleep 轮询。
//
// 并发约定：循环 goroutine 拥有全部可变状态（执行中的任务表）。每次执行另起三个 goroutine
// （读标准输出、读标准错误、等进程退出），它们只往事件队列送报告，不碰调度器的状态。
package scheduler

import (
	"context"
	"errors"
	"sync"
	"time"

	"tgw/internal/agent"
	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/taskexec"
	"tgw/internal/workspace"
)

// ErrNotFound 报告任务不存在。
var ErrNotFound = errors.New("任务不存在")

// ErrInvalidState 报告当前状态不允许这个操作（接口层映射为 409 invalid_state）。
var ErrInvalidState = errors.New("当前状态不允许这个操作")

// ErrStopped 报告调度器已关闭。
var ErrStopped = errors.New("调度器已关闭")

// DefaultTailLines 是输出环形缓冲的默认行数（FR-139）。
const DefaultTailLines = 2000

// Options 是 New 的参数。
type Options struct {
	Store *store.Store
	Clock model.Clock
	// DataDir 是数据目录：agent 隔离的配置目录在 data/agents/<名>/config 下。
	DataDir string
	// Layout 是 v0.3 的工作区布局：有它时按项目归档记忆、建运行临时目录并注入项目环境变量。
	// 不设时调度器按 v0.2 的行为工作（兼容模式与 v0.2 的单元测试）。
	Layout *workspace.Layout
	// BaseURL 是交给 agent 的接入地址（http://127.0.0.1:<port>）。
	BaseURL string
	// Start 覆盖进程启动（测试里换成不真正起进程的实现）。
	Start func(ctx context.Context, spec taskexec.Spec) (taskexec.Process, error)
	// StartPipe 覆盖受管引擎的启动（v0.4：双向管道的进程，规格 006）。为 nil 时用 taskexec.StartPipe。
	// 只有 kind = openworker 的 agent 走它；其余种类仍走 Start。
	StartPipe func(ctx context.Context, spec taskexec.PipeSpec) (taskexec.PipeProcess, error)
	// ManagedDir 是受管引擎所在目录（发行清单、宿主与 runner）。为空时用 tgw.exe 所在的目录
	// （agent.ManagedDir）。受管引擎只从这一个固定位置取，不看 agent 的 exePath 之外的任何路径。
	ManagedDir string
	// VerifyManaged 覆盖受管任务启动前的发行包核对（测试夹具用）：返回错误则不启动宿主。
	// 为 nil 时调用 agent.VerifyManagedLaunch：核对三个文件、摘要、协议与宿主 --version 清单一致性。
	VerifyManaged func(baseDir string) error
	// AdapterFor 覆盖「按种类选适配器」：返回 ok 为真时用它，否则回落到登记表（agent.NewAdapter）。
	// 集成测试与演练用它给 kind = claude-code 的 agent 换上假 agent 的适配器（agent.Fake）——
	// 假 agent 不是第三种种类（规格 data-model 2.2 节的 kind 只有 claude-code 与 codex），
	// 它是「可执行文件换成 fakeagent 的 Claude Code」，差别只在命令行怎么拼。生产代码不设它。
	AdapterFor func(kind model.AgentKind) (agent.Adapter, bool)
	// Notify 在任务状态变化后被调用（看板推送 tasks.changed）。在循环 goroutine 里调用，不要阻塞。
	Notify func(taskID int64)
	// ContextRetriever 是受管资料工具的知识库检索接口（T511 第 3.2 节）：由 cmd/tgw 注入 admin.RAGService
	// 的适配实现，调度器不导入 admin；只接受已绑定的项目与范围。
	ContextRetriever model.ContextRetriever
	// TailLines 是输出末尾保留的行数；0 表示默认 2000。
	TailLines int
}

// SubmitInput 是受理一个任务需要的全部信息（接口层已校验并生成 full_prompt）。
type SubmitInput = store.TaskInput

// Scheduler 是调度器。
type Scheduler struct {
	checkCtx   context.Context
	stopChecks context.CancelFunc
	checkSlots chan struct{}
	checking   map[int64]string
	checkWG    sync.WaitGroup
	opts       Options
	store      *store.Store
	clock      model.Clock
	startFn    func(ctx context.Context, spec taskexec.Spec) (taskexec.Process, error)
	pipeFn     func(ctx context.Context, spec taskexec.PipeSpec) (taskexec.PipeProcess, error)
	adapterFn  func(kind model.AgentKind) (agent.Adapter, bool)
	tailLine   int

	events    chan event
	done      chan struct{}
	kick      chan struct{}
	timer     *time.Timer
	timerCh   <-chan time.Time
	wg        sync.WaitGroup
	startOnce sync.Once
	closeOnce sync.Once
	closed    chan struct{}
	// started 报告 Start 是否已调用过（Abandon 据此判断循环是否已经起来）。startMu 保护它。
	startMu sync.Mutex
	started bool

	// busy 计「还没处理完的事」：队列里的事件数 + 执行中的进程数。递增在递交方，递减在循环里。
	busyMu sync.Mutex
	busy   int
	// idleCh 在 busy 归零时关闭并重建；idleMu 保护它的读写。
	idleMu sync.Mutex
	idleCh chan struct{}

	// ---- 以下字段只属于循环 goroutine ----
	running  map[int64]*runningTask
	schedule model.ScheduleSettings
	monoBase time.Duration
	// nextWake 是本轮算出的、下一次需要「因为时间到了」而醒来的墙钟时刻（最早还没到的重试时刻、
	// 等待额度上限到期的时刻取小者）；< 0 表示没有。armTimer 据此设定时器。
	nextWake int64
	// quotaEntered 记每个等待额度任务进入该状态时的单调时钟读数，供 promoteDue 做时钟回拨的保守判断。
	quotaEntered map[int64]time.Duration
	// specModTime 记每个带规格文档的任务上次观察到的文件修改时间，用来发现执行期间规格文档被修改（T161）。
	specModTime map[int64]time.Time
	// lastInterval 是上一轮调度看到的重试间隔；变化时已在等待的任务要重算下次重试时刻（FR-122）。
	lastInterval int64
	// shuttingDown 表示已收到关闭请求：不再启动新的执行，s.running 清空后循环退出。
	shuttingDown bool
	// pendingTicks 是等回执的 Tick（回执在一轮调度跑完后发，见 loop.replyTicks）。
	pendingTicks []chan reply

	// runDirMu 保护 runDirs。runDirs 是执行中任务的运行目录（绝对路径 → 任务编号）的副本，
	// 供 ActiveRunDirs 在循环之外读取（.tmp 清理要跳过它们，FR-225）。
	// s.running 只属于循环 goroutine，接口线程不能碰，所以另记一份带锁的。
	runDirMu sync.Mutex
	runDirs  map[string]int64

	// clearing 记正在本进程里执行文件删除的显式清除（agentID+scope），留存扫描不碰它们（T510）。
	clearingMu sync.Mutex
	clearing   map[string]bool
}

// ActiveRunDirs 返回此刻执行中的任务所占用的运行目录（.tmp/<uuid>/runs/<runId>/）。
// .tmp 清理必须跳过这些目录：它们正被 agent 进程占用，误删会让运行中的任务出错（FR-225）。
// 没有设置工作区布局（兼容模式）或没有执行中的任务时返回 nil。任何 goroutine 都可以调用。
func (s *Scheduler) ActiveRunDirs() []string {
	s.runDirMu.Lock()
	defer s.runDirMu.Unlock()
	if len(s.runDirs) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.runDirs))
	for d := range s.runDirs {
		out = append(out, d)
	}
	return out
}

// trackRunDir 记下一个执行中的任务的运行目录。
func (s *Scheduler) trackRunDir(dir string, taskID int64) {
	s.runDirMu.Lock()
	s.runDirs[dir] = taskID
	s.runDirMu.Unlock()
}

// untrackRunDir 在进程退出报告处理后忘掉它的运行目录。
func (s *Scheduler) untrackRunDir(dir string) {
	if dir == "" {
		return
	}
	s.runDirMu.Lock()
	delete(s.runDirs, dir)
	s.runDirMu.Unlock()
}

// runningTask 是一个执行中的任务。
type runningTask struct {
	task   *model.Task
	run    *model.TaskRun
	prof   *model.AgentProfile
	proc   taskexec.Process
	parser agent.OutputParser
	buf    *ring
	// stop 是「调度器主动终止」的原因（stopPause 等）；为空表示进程是自己退出的。
	stop string
	// monoAtStart 是启动时的单调时钟读数；deadline 是超时时刻（墙钟毫秒），nil 表示不限（非受管 agent）。
	monoAtStart time.Duration
	deadline    *int64
	// monoDeadline 是受管执行的单调超时读数（启动时的 Mono() + 剩余时限）；0 表示不限时（契约 9.6）。
	monoDeadline time.Duration
	// wasBlocked 表示这次执行启动前任务在阻塞集合里（quota_blocked = 1）：它再次受阻时触发让路的第二步。
	wasBlocked bool
	// exited 表示进程退出的报告已经处理过（以第一次为准）。
	exited bool
	// runDir 是这次执行的运行目录（.tmp/<uuid>/runs/<runId>/）；没有设置工作区布局时为空。
	runDir string
	// managed 非空表示这是受管引擎（OpenWorker）的一次执行：协议在 managed.go 里处理，
	// proc 是 PipeProcess，parser 不用（受管进程没有「输出流解析器」）。
	managed *managedRun
}

// 调度器主动终止进程的原因。
const (
	stopPause    = "paused"
	stopCancel   = "cancelled"
	stopYield    = "yielded"
	stopTimeout  = "timeout"
	stopShutdown = "restart"
	// stopRestrict 是策略收紧时对在途一代的停止：按暂停处理（契约 12.6）。
	stopRestrict = "restricted"
)

// event 是事件队列里的一项。
type event struct {
	kind   eventKind
	taskID int64
	arg    any
	// reply 把处理结果送回（同步的递交方法用）。
	reply chan reply
}

type reply struct {
	task *model.Task
	err  error
	// snapshot 是执行快照（决定与收紧权限的递交方法返回它）。
	snapshot *model.ExecutionSnapshot
}

type eventKind int

const (
	evSubmit eventKind = iota
	evAcceptance
	evEvidence
	evCancel
	evPause
	evResume
	evRetry
	evSetPriority
	evPauseAgent
	// evSession 报告「这次执行的输出流里取到了会话标识」：一取到就落库，不等进程退出（见 readOutput）。
	// 它一定排在同一个进程的 evExited 之前。
	evSession
	evExited // 进程退出报告：taskID 指向执行中的任务
	// evManagedDone 报告一次受管执行（OpenWorker）的宿主进程已回收，可以裁决了：
	// taskID 指向执行中的任务。受管执行不走 evExited——它没有「读输出流的三个 goroutine」，
	// 裁决只看终帧与退出码（见 managed.go）。
	evManagedDone
	// evTick 请求跑一轮调度（Tick 递交）：它排在队列里一定被处理，处理完才算空闲
	evTick
	evShutdown
	// evExecutionDecision / evExecutionRestrict 是对受管任务待办的决定与收紧权限（T507，契约第 12 节）。
	evExecutionDecision
	evExecutionRestrict
	// evExecutionClear 是显式清除私有会话（T510 契约第 5 节）。
	evExecutionClear
)

// New 创建调度器（不启动）。调用 Start 启动事件循环。
func New(o Options) *Scheduler {
	if o.Clock == nil {
		o.Clock = model.Real()
	}
	if o.Start == nil {
		o.Start = taskexec.Start
	}
	if o.TailLines <= 0 {
		o.TailLines = DefaultTailLines
	}
	if o.StartPipe == nil {
		o.StartPipe = taskexec.StartPipe
	}
	checkCtx, cancel := context.WithCancel(context.Background())
	return &Scheduler{checkCtx: checkCtx, stopChecks: cancel, checkSlots: make(chan struct{}, 2), checking: map[int64]string{},
		opts:         o,
		store:        o.Store,
		clock:        o.Clock,
		startFn:      o.Start,
		pipeFn:       o.StartPipe,
		adapterFn:    o.AdapterFor,
		tailLine:     o.TailLines,
		events:       make(chan event, 256),
		done:         make(chan struct{}),
		closed:       make(chan struct{}),
		kick:         make(chan struct{}, 1),
		running:      make(map[int64]*runningTask),
		idleCh:       make(chan struct{}),
		nextWake:     -1,
		quotaEntered: make(map[int64]time.Duration),
		specModTime:  make(map[int64]time.Time),
		runDirs:      make(map[string]int64),
		clearing:     make(map[string]bool),
	}
}

// Start 启动事件循环，并立刻跑第一轮调度。重复调用无事。
//
// 第一轮必须由 Start 自己发起：循环起来后只是阻塞在 select 上等事件。启动恢复（Recover）把被打断的
// 任务放回了排队、上次进程留下的等待额度任务也可能已经到了重试时刻——这些都不会产生事件。
// 不主动跑一轮的话，它们要等到下一件不相关的事（新的提交、使用者的操作）才会被处理；
// 队列里只有它们时就一直躺在库里。
func (s *Scheduler) Start() {
	s.startOnce.Do(func() {
		s.monoBase = s.clock.Mono()
		s.startMu.Lock()
		s.started = true
		s.startMu.Unlock()
		s.wg.Add(1)
		go s.loop()
		s.kickNow()
	})
}

// enqueue 把一个事件放进队列；队列满时阻塞，调度器已关闭时返回 ErrStopped。
func (s *Scheduler) enqueue(ev event) error {
	select {
	case <-s.closed:
		return ErrStopped
	default:
	}
	s.busyMu.Lock()
	s.busy++
	s.busyMu.Unlock()
	select {
	case s.events <- ev:
		return nil
	case <-s.closed:
		s.busyDone()
		return ErrStopped
	}
}

// busyDone 把忙碌计数减一；归零时发出空闲信号。
// 递减与「判断是否归零」在 busyMu 内；关闭信号在 idleMu 内（两把锁不同时持有，不会与 WaitIdle 死锁）。
func (s *Scheduler) busyDone() {
	s.busyMu.Lock()
	s.busy--
	if s.busy < 0 {
		s.busy = 0
	}
	zero := s.busy == 0
	s.busyMu.Unlock()
	if zero {
		s.idleMu.Lock()
		close(s.idleCh)
		s.idleCh = make(chan struct{})
		s.idleMu.Unlock()
	}
}

// Submit 受理一个任务：校验与 full_prompt 由接口层完成。返回任务与初始状态。
func (s *Scheduler) Submit(ctx context.Context, in SubmitInput) (*model.Task, error) {
	return s.call(ctx, event{kind: evSubmit, arg: in})
}

// Cancel 取消一个任务。任何非终态都可以取消；正在执行的终止进程。
func (s *Scheduler) Cancel(ctx context.Context, id int64) (*model.Task, error) {
	return s.call(ctx, event{kind: evCancel, taskID: id})
}

// Pause 暂停一个任务：排队中的直接转已暂停；正在执行的终止进程并保留会话。
func (s *Scheduler) Pause(ctx context.Context, id int64) (*model.Task, error) {
	return s.call(ctx, event{kind: evPause, taskID: id})
}

// Resume 让已暂停的任务回到排队；「让路中」的先放回排队，调度前再判断一次（FR-143）。
func (s *Scheduler) Resume(ctx context.Context, id int64) (*model.Task, error) {
	return s.call(ctx, event{kind: evResume, taskID: id})
}

// Retry 是重试接口：对 failed 的任务是手动重试（回到排队、自动重试计数清零、手动重试次数加 1）；
// 对 waiting_quota 的任务是「立即重试」（不等重试时刻，立刻回到排队，FR-125）。其余状态被拒绝（ErrInvalidState）。
func (s *Scheduler) Retry(ctx context.Context, id int64) (*model.Task, error) {
	return s.call(ctx, event{kind: evRetry, taskID: id})
}

// SetPriority 修改任务的优先级，随后让路规则重算（US3b 场景 14、16）。
func (s *Scheduler) SetPriority(ctx context.Context, id int64, p model.TaskPriority) (*model.Task, error) {
	if !p.Valid() {
		return nil, model.Invalid("优先级只能是 high、medium 或 low")
	}
	return s.call(ctx, event{kind: evSetPriority, taskID: id, arg: p})
}

// PauseAgentFor 终止该 agent 正在执行的全部任务并把它们置为已暂停（规格 FR-104：停用 agent 前调用）。
// 之后调度器不再为这个 agent 启动新的执行，直到它重新启用。
func (s *Scheduler) PauseAgentFor(ctx context.Context, agentID int64) error {
	_, err := s.call(ctx, event{kind: evPauseAgent, arg: agentID})
	return err
}

// Reconfigure 在调度设置变化后调用：让循环重新读设置并跑一轮。
func (s *Scheduler) Reconfigure() { s.kickNow() }

// call 递交一个事件并等结果。
func (s *Scheduler) call(ctx context.Context, ev event) (*model.Task, error) {
	r, err := s.callRaw(ctx, ev)
	return r.task, err
}

// callRaw 递交一个事件并等完整的回执（任务、执行快照、错误）。
func (s *Scheduler) callRaw(ctx context.Context, ev event) (reply, error) {
	ev.reply = make(chan reply, 1)
	if err := s.enqueue(ev); err != nil {
		return reply{}, err
	}
	select {
	case r := <-ev.reply:
		return r, r.err
	case <-ctx.Done():
		return reply{}, ctx.Err()
	}
}

// Tick 跑一轮调度并等这一轮跑完：测试在推进假时钟或摆完进程的输出后调用它（tasks.md T128）。
// 它递交一个必被处理的空事件并等循环的回执——回执到达时，队列里排在它前面的变更都已处理完，
// 随后那一轮调度也已跑完。执行中的进程不受影响（「跑完一轮」不等于「没有进程在跑」）。
func (s *Scheduler) Tick() {
	_, _ = s.call(context.Background(), event{kind: evTick})
}

// WaitIdle 等到调度器处理完已递交的全部变更、且没有执行中的进程。
// 测试里更常用 Tick()：它只等「这一轮跑完」，进程还在跑时也能返回。
func (s *Scheduler) WaitIdle() {
	for {
		// 先取空闲信号、再看忙碌计数（两步都在 idleMu 内）：若此刻已空闲，计数为 0 直接返回；
		// 否则等到的那个信号一定在计数归零时才发出，不会取到「归零之后新建的」那个。
		s.idleMu.Lock()
		ch := s.idleCh
		s.busyMu.Lock()
		idle := s.busy == 0
		s.busyMu.Unlock()
		s.idleMu.Unlock()
		if idle {
			return
		}
		select {
		case <-ch:
		case <-s.closed:
			return
		}
	}
}

// kickNow 请求循环立刻跑一轮（合并多次请求）。只用于「迟早要再跑一轮」的场合（设置变化）；
// 它不保证某一轮一定已跑完——测试要确定性地推进时用 Tick。
func (s *Scheduler) kickNow() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// Close 正常关闭：终止全部 agent 进程、把执行中的任务转为排队（保留会话），执行记录写 end_reason = restart，
// 然后停止循环。阻塞到全部退出报告处理完。调度器没启动过或已关闭时立即返回。
func (s *Scheduler) Close() error {
	s.closeOnce.Do(func() {
		if err := s.enqueue(event{kind: evShutdown}); err != nil {
			return // 已关闭（或从未启动后又被关闭）：循环退出时已关 closed
		}
		<-s.closed
		s.stopChecks()
		s.checkWG.Wait()
	})
	return nil
}

// Abandon 模拟「本进程非正常退出」：停止事件循环并终止全部 agent 进程，但**不走收尾流程**——
// 执行中的任务仍是 running，执行记录的 finished_at 仍为空，与 TGW 进程被杀时库里的状态一致
// （真实情形下循环 goroutine 随进程消失，agent 进程由操作系统收尾：Windows 的 Job Object、Unix 的进程组）。
// 之后的启动靠 Recover 恢复。只供测试与演练构造「非正常退出」；运行中的调度器不要调用。
// 阻塞到循环退出。调度器没启动过或已关闭时立即返回。
func (s *Scheduler) Abandon() {
	s.closeOnce.Do(func() {
		if s.startOnceDone() {
			close(s.done)
			<-s.closed
		}
	})
	s.stopChecks()
	s.checkWG.Wait()
	s.killRunning()
}

// startOnceDone 报告 Start 是否已经调用过（循环是否已经起来）。
func (s *Scheduler) startOnceDone() bool {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	return s.started
}

// killRunning 终止循环留下的全部 agent 进程。循环已退出，s.running 不再有并发访问。
func (s *Scheduler) killRunning() {
	for _, rt := range s.running {
		rt.proc.Terminate()
	}
}
