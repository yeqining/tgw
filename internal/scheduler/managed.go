package scheduler

// 受管引擎（OpenWorker）的执行路径（specs/006-openworker-execution/contracts/execution.md 第 2、3、8 节）。
//
// 与其他 agent 的区别：受管进程不是「一条命令行 + 一次性标准输入」，而是 TGW 启动后用双向管道
// 按 NDJSON 帧对话的宿主。这里做的事：
//
//   - launchManaged：分配代次、绑定 runId 与稳定提交号（与 StartRunTx 同一事务），起进程，交给 serve；
//   - serve（managed_serve.go）：在一个独立 goroutine 里读写管道。TGW 侧的状态机是
//     await-ready → ready → await-session → session → running → end。它只把「进程已回收、可以裁决」
//     作为事件递交给调度器循环，处理帧的过程绝不阻塞事件循环（契约第 8.6 节）；
//   - finishManaged（managed_finish.go）：按第 3 节的优先级裁决——先排除停止、中断与不确定，
//     再看终帧与退出码；worker_* 的收尾记录与任务迁移在同一个事务里。
//
// T506 起宿主注册应用工具（契约第 10、11 节，见 managed_tools.go）：应用工具的审批按冻结的策略判定
// （授权内 approve_once、等人 suspend、硬拒绝 deny），tool.request 经二次核对后执行。非应用工具的
// interaction（计划审批、提问、引擎自带工具）首次挂起，恢复时核对已存决定。model.reserve 自 T505b 起是真的预算闸门
// （契约第 9 节，见 onReserve）。

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"tgw/internal/agent"
	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/taskexec"
	"tgw/internal/workerproto"
	"tgw/internal/workertools"
)

// 受管进程的时限与上限（契约第 2 节末、第 8.2 与 8.6 节）。
const (
	// managedHandshakeTimeout 是握手与关键控制应答的上限：start 发出后等 ready，以及之后每一步等
	// 对端的下一个帧。等模型或工具的时间不计——宿主先发 progress{kind:"wait"}，TGW 收到后暂停计时。
	managedHandshakeTimeout = 30 * time.Second
	// managedExitGrace 是管道关闭后等进程自己退出的上限，超过就终止整棵树。
	managedExitGrace = 10 * time.Second
	// managedCancelGrace 是发出 cancel 后等宿主回终帧并退出的上限。
	managedCancelGrace = 10 * time.Second
	// managedStderrLimit 是保留的标准错误诊断的字节上限（契约第 8.6 节：256 KiB）。
	managedStderrLimit = 256 << 10
	// managedAckEvery 是每收到多少帧回一个 ack（告知已持久化到哪一帧；不对 ack 回 ack）。
	managedAckEvery = 16
	// managedEventLimit 是 worker_events 里一条进度摘要的字节上限（脱敏后）。
	managedEventLimit = 512
)

// 受管进程的环境变量（契约第 8.6 节）。Key 明文只经环境变量进入宿主，不进帧、不落盘。
const (
	envOWState  = "TGW_OPENWORKER_STATE"
	envOWWorksp = "TGW_OPENWORKER_WORKSPACE"
	envOWKey    = "TGW_OPENWORKER_KEY"
	envOWRunID  = "TGW_OPENWORKER_RUN_ID"
)

// defaultWorkerBudget 是每次提交的预算（规格评审决定：32 次模型请求、64 次工具调用、3 次调试检查）。
// 与 store.DefaultBudgetShare 是同一个值：那一处是追加预算时用的份额，这里是写进 start.budget 的形状。
var defaultWorkerBudget = workerproto.Budget{Model: 32, Tool: 64, Debug: 3}

// budgetOf 把一轮的预算总额与余额写成 start.budget 与 model.permit.remaining 的形状。
// remaining 是扣减之后的余额（总额减已用量，下限为 0）；total 是这一轮的总额。
func budgetOf(b *model.WorkerBinding) (total, remaining workerproto.Budget) {
	if b == nil {
		return
	}
	total = workerproto.Budget{Model: b.BudgetModel, Tool: b.BudgetTool, Debug: b.BudgetDebug}
	left := b.BudgetLeft()
	remaining = workerproto.Budget{Model: left.Model, Tool: left.Tool, Debug: left.Debug}
	return total, remaining
}

// errManagedWaiting 表示任务有未解除的等待连接（待批准、待回答、待核对），这一轮不启动它：
// 等待不占执行位，普通「继续」不能跳过待办（FR-510）。决定在 T507 落地。
var errManagedWaiting = errors.New("受管任务有未处理的等待连接，本轮不启动")

// TGW 侧的状态（契约第 8.2 节）。
const (
	mstAwaitReady   = "await-ready"
	mstAwaitSession = "await-session"
	mstRunning      = "running"
	mstEnd          = "end"
)

// denyKind 是 TGW 拒绝一次预扣的细因。宿主把 allowed:false 一律当作预算不足；TGW 自己要分得清。
type denyKind string

const (
	// denyBudget：余额不足。这是唯一一种「追加预算能解决」的拒绝。
	denyBudget denyKind = "budget"
	// denySubmission：提交号不是本次启动带来的（宿主发的请求对不上这次执行）。
	denySubmission denyKind = "submission"
	// denyConflict：同一个操作号带着不同的参数又来了。
	denyConflict denyKind = "conflict"
)

// managedRun 是一代受管进程在 TGW 侧的状态。
//
// 并发约定：serve goroutine 拥有除下面两组字段之外的全部状态——
//   - stopMu 保护的停止请求（循环 goroutine 任何时刻都可以 requestStop）；
//   - 两个 atomic 标志（看门狗 goroutine 写、serve 在进程回收后读）。
//
// finishManaged 在 serve 投递 evManagedDone 之后才运行，那时 serve 已经返回，不再碰这些字段。
type managedRun struct {
	taskID     int64
	runID      string
	generation int
	round      int
	mode       string
	// submissionID 是这次启动的稳定提交号：发送前就已持久化（data-model 第 1 节 worker_submissions）。
	submissionID string
	// scopeID 是 SDK 状态目录的名字；stateDir 是它的绝对路径（数据根下 agents/openworker/<agentId>/<scopeId>）。
	scopeID  string
	stateDir string
	// baseURL 是交给引擎的网关地址（含 /v1）；model 是主组模型名。
	baseURL string
	model   string
	// inputText 是发给宿主的指令文本。
	inputText string

	proc taskexec.PipeProcess
	out  *workerproto.LineReader
	in   *workerproto.Writer
	// tracker 核对对端的序号；sender 给本端的帧编号。
	tracker *workerproto.Tracker
	sender  *workerproto.Sender
	// lines 是读行 goroutine 送来的帧；serveDone 关闭后读行 goroutine 退出。
	lines     chan managedLine
	serveDone chan struct{}
	// unacked 是自上一个 ack 以来收到的帧数。
	unacked int

	// state 是 TGW 侧的状态机。
	state string
	// ready 是握手时宿主报告的版本信息；engineDigest 是宿主文件的 SHA-256（取自发行清单）。
	ready        *workerproto.ReadyBody
	engineDigest string
	// workStarted 表示指令已经发出（new / continue 模式），或这一代本就要接着跑原回合（resume 模式）。
	// 在它为真之前宿主不可能有任何副作用——没有输入就没有模型调用，也没有工具——
	// 所以那之前的失败都是「已确认的安全失败」，之后的任何不确定都要进核对。
	workStarted bool
	// end 是收到的终帧；nil 表示还没收到。
	end *workerproto.EndBody
	// interactions 记录这次执行里收到的待办，裁决与终帧核对用。
	interactions []workerproto.InteractionBody
	// seenRequests 是已处理过的请求号（requestId → 它所在的帧序号）：同一运行内必须唯一。
	seenRequests map[string]int
	// seenPending 是这次执行里收到过的 SDK 交互号；挂起终帧的 pending 必须是它的子集。
	seenPending map[string]bool
	// pendingKnown 报告终帧列出的每个待办都在这次执行里收到过。
	pendingKnown bool
	// manifest 是发行清单里宿主应当报告的版本与能力（ready 帧必须与它一致）。
	manifest *agent.Manifest
	// text 是尚未落库的文本进度（连续的 text 片段合并成一条事件）。
	text strings.Builder
	// lastOwnAck 是宿主 ack 过的本端最大帧序号。
	lastOwnAck int
	// lastFrameWasWait 报告最近一帧是不是 progress{kind:"wait"}（serve 据此暂停握手计时）。
	lastFrameWasWait bool
	// reservesDenied 是这次执行里被 TGW 拒绝的预扣次数；lastDenial 是最近一次拒绝的细因。
	// 终帧报告 tgw_budget 时，裁决拿它核对宿主的说法：只有 TGW 确实以余额不足拒绝过，才把任务停在
	// 「等人追加预算」上（契约 9.3）。
	reservesDenied int
	lastDenial     denyKind
	// incompatible 记下 ready 帧与发行清单不符时的说明。
	incompatible string
	// 应用工具（契约第 10 节）：冻结的策略与版本、工作根身份（首次启动之前冻结的）。
	policy        model.ExecutionPolicy
	policyVersion int
	rootIdentity  string
	// budgetStop 为真表示工具预算已用完：之后的一切模型请求都以预算拒绝，引擎随即按预算耗尽收尾（10.6）。
	budgetStop bool
	// budgetStopReason 是置停表时预扣被拒的原因（tool / debug budget exhausted）：之后拒绝模型请求时沿用。
	budgetStopReason string
	// debugManifest 是受理时冻结的调试清单（契约 11.2）；nil 表示没有调试授权。
	debugManifest *workertools.DebugManifest
	// afterStop / afterStopDetail：调度器在这一代收到停止请求之后要把等待细因改成核对（策略收紧后旧会话含
	// 已撤权的内容，契约 12.6）。
	afterStop       string
	afterStopDetail string
	// delivered 是这一代已经投递过人工决定的 SDK 交互号（重发时不再回答第二次）。
	delivered map[string]bool
	// contextAuth 是本轮冻结的资料授权（T511）；nil 表示没有资料授权（P1 与其他任务）。
	contextAuth *contextAuth
	// tools 是这次启动的 start.tools：六个 project 别名，按授权追加 context__attachment / context__search。
	tools []string
	// contextCache 是本次进程内已成功的资料工具结果（按动作键）：重放时只复用可证明的原结果。
	contextCache map[string]workerproto.ToolResult

	// exitCode 是进程退出后 Wait 的结果；nil 表示没能取到；被本端终止时是 -1。waitErr 是 Wait 的错误。
	exitCode *int
	waitErr  error
	// protoErr 是协议错误（串号、缺帧、截断、非法帧、状态机之外的帧……）。
	protoErr error
	// timedOut 表示握手或关键控制应答超时；graceExpired 表示给宿主收尾的宽限期到了、进程被本端终止。
	timedOut     bool
	graceExpired bool

	stopMu        sync.Mutex
	stopRequested string // 调度器要求停止的原因（cancel.reason）；空串表示没有
	stopCh        chan struct{}
	cancelSent    bool

	// sessionID 与 cursor 是这次执行拿到的会话引用与游标（session 帧写入；end 帧更新）。
	sessionID string
	cursor    int64
}

// managedLine 是读行 goroutine 交给 serve 的一行结果：err 为 nil 时 raw 是去掉换行的一帧。
type managedLine struct {
	raw []byte
	err error
}

// lastFrameWasWait 报告最近一帧是不是 progress{kind:"wait"}（serve 据此暂停握手计时）。

func newManagedRun(taskID int64, runID string, generation, round int, mode, scopeID, stateDir string) *managedRun {
	return &managedRun{taskID: taskID, runID: runID, generation: generation, round: round, mode: mode,
		submissionID: "sub-" + runID, scopeID: scopeID, stateDir: stateDir,
		state: mstAwaitReady, stopCh: make(chan struct{}), seenRequests: map[string]int{}, seenPending: map[string]bool{},
		delivered: map[string]bool{}, tools: workertools.Aliases, contextCache: map[string]workerproto.ToolResult{}}
}

// requestStop 记下调度器要求停止的原因：同一代次以第一个已接受者为准（契约第 3 节）。
// 任何 goroutine 都可以调用。
func (m *managedRun) requestStop(reason string) {
	m.stopMu.Lock()
	defer m.stopMu.Unlock()
	if m.stopRequested == "" {
		m.stopRequested = reason
		close(m.stopCh)
	}
}

// stopReason 返回已接受的停止原因；空串表示没有。
func (m *managedRun) stopReason() string {
	m.stopMu.Lock()
	defer m.stopMu.Unlock()
	return m.stopRequested
}

// 同一项目的同一规范在同一 agent 下才共享 SDK 状态目录。普通任务仍按任务隔离。
func managedScope(t *model.Task) string {
	if (t.TaskKind == model.TaskKindSpecGen || t.TaskKind == model.TaskKindSpecRevise) && t.ProjectID != nil && t.SpecSessionID != nil && t.AgentID != nil {
		return fmt.Sprintf("spec-%d-%d-%d", *t.ProjectID, *t.SpecSessionID, *t.AgentID)
	}
	return scopeIDForTask(t.ID)
}

func scopeIDForTask(taskID int64) string { return "task-" + strconv.FormatInt(taskID, 10) }

// managedDir 是受管引擎所在目录：Options.ManagedDir 优先，否则 tgw.exe 所在的目录。
// verifyManagedLaunch 在启动受管宿主之前核对发行包；测试夹具可通过 Options.VerifyManaged 替换。
func (s *Scheduler) verifyManagedLaunch() (*agent.Manifest, error) {
	dir := s.managedDir()
	if s.opts.VerifyManaged != nil {
		if err := s.opts.VerifyManaged(dir); err != nil {
			return nil, err
		}
		return agent.ReadManifest(dir)
	}
	return agent.VerifyManagedLaunch(dir)
}

func (s *Scheduler) managedDir() string {
	if s.opts.ManagedDir != "" {
		return s.opts.ManagedDir
	}
	return agent.ManagedDir()
}

// managedEnv 构造受管进程的环境：只保留运行所需的系统变量白名单（agent.ManagedBaseEnv，契约第 8.6 节），
// 再追加本次执行的四个 TGW_OPENWORKER_* 变量。父进程的凭据、代理、配置目录、外部 OPENWORKER_* 与上一次
// 残留的 TGW_OPENWORKER_* 都不会继承。
func managedEnv(stateDir, workspace, key, runID string) []string {
	return append(agent.ManagedBaseEnv(),
		envOWState+"="+stateDir,
		envOWWorksp+"="+workspace,
		envOWKey+"="+key,
		envOWRunID+"="+runID,
	)
}

// managedInput 是启动一次受管执行需要的、写库之前就要备好的输入。
type managedInput struct {
	exe     string
	model   string
	key     string
	baseURL string
}

// buildManagedInput 备好受管执行的输入：主组模型名、Key 明文、网关地址。
// 受管引擎没有适配器，也不建 agent 配置目录（状态目录在写库之后才知道 scope）。
func (s *Scheduler) buildManagedInput(prof *model.AgentProfile) (managedInput, error) {
	ctx := context.Background()
	in := managedInput{baseURL: strings.TrimRight(s.opts.BaseURL, "/") + "/v1"}
	if s.opts.BaseURL == "" {
		return in, errors.New("没有网关接入地址：无法启动受管引擎")
	}
	tiers, err := s.store.TiersOf(ctx, prof.ID)
	if err != nil {
		return in, err
	}
	for _, tr := range tiers {
		if tr.Tier != model.TierMain {
			continue
		}
		g, err := s.store.GetGroup(ctx, tr.TokenGroupID)
		if err != nil {
			return in, err
		}
		in.model = g.ModelName
	}
	if in.model == "" {
		return in, fmt.Errorf("受管 agent「%s」没有主 Token 组", prof.Name)
	}
	key, err := s.store.AgentKeySecret(ctx, prof.ID)
	if err != nil {
		return in, err
	}
	in.key = key
	return in, nil
}

// managedMode 按上一代进程留下的事实决定这一代的启动模式（契约第 2 节 start.mode）：
//
//	没有会话引用            → new      新建会话
//	上一代没有收到终帧或回合中断 → resume   恢复原回合（被调度器终止或 TGW 崩溃）
//	上一代的回合已经结束    → continue 续作：新提交号，只传已核实进度和剩余目标
func managedMode(b *model.WorkerBinding, last *model.WorkerRun) string {
	if b == nil || b.SessionID == "" {
		return workerproto.ModeNew
	}
	if last != nil && (!last.EndReceived || last.EndStatus == string(workerproto.EndInterrupted)) {
		return workerproto.ModeResume
	}
	return workerproto.ModeContinue
}

// managedInputText 恢复原回合时不重发原任务。续作仅列出本轮已确认的写回执。
func (s *Scheduler) managedInputText(mode string, t *model.Task, b *model.WorkerBinding, last *model.WorkerRun) (string, error) {
	if mode == workerproto.ModeResume {
		return "", nil
	}
	if b == nil || (mode == workerproto.ModeNew && b.ReplanGoal == "") {
		return t.FullPrompt + contextPromptSection(b), nil
	}
	actions, err := s.store.ListWorkerActionsTx(s.ctx(), nil, t.ID, b.ExecutionRound, model.ActionConfirmed)
	if err != nil {
		return "", err
	}
	var progress, remaining []string
	done := map[string]bool{}
	for _, a := range actions {
		if a.WriteAction() {
			progress = append(progress, a.Target+" ("+a.Change+")")
			done[strings.ToLower(a.Target)] = true
		}
	}
	if len(progress) == 0 {
		progress = append(progress, "没有已核实的进度")
	}
	policy, err := managedPolicy(b)
	if err != nil {
		return "", err
	}
	for _, file := range policy.RequiredFiles {
		if !done[strings.ToLower(file.Path)] {
			remaining = append(remaining, file.Path)
		}
	}
	why, goal := "上一回合已结束", strings.Join(remaining, "、")
	if last != nil && last.EndStatus != "" {
		why += "（" + last.EndStatus + "）"
	}
	if t.TaskKind == model.TaskKindSpecRevise && last == nil {
		return t.FullPrompt, nil
	}
	if b.ExecutionRound > 1 && len(policy.RequiredFiles) > 0 {
		why = fmt.Sprintf("第 %d 轮返工", b.ExecutionRound)
		goal = "按退回意见修改已有必交文件，至少实质修改一项，未改文件须与上次交付一致。修改前重新读取当前内容和版本"
	}
	if b.ReplanGoal != "" {
		why, goal = "重新规划", b.ReplanGoal
	}
	if goal == "" {
		goal = "按原任务说明完成剩余步骤"
	}
	return model.MaskKeyInText(fmt.Sprintf("续作：%s。已核实的进度：%s。剩余目标：%s。\n原任务说明：\n%s", why, strings.Join(progress, "、"), goal, t.FullPrompt)) + contextPromptSection(b), nil
}

// contextPromptSection 把选中的附件编号、脱敏显示名、大小、冻结版本与检索范围作为数据提供给模型
// （t511 第 3 节：正文只经工具回传）。没有资料授权（或已全部收紧为空）时返回空串。
func contextPromptSection(b *model.WorkerBinding) string {
	if b == nil || strings.TrimSpace(b.ContextPolicy) == "" {
		return ""
	}
	p, err := model.ParseContextPolicy(b.ContextPolicy)
	if err != nil || p == nil || !p.Enabled() {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("\n\n## 资料（只能经 context 工具读取，正文不在此处）\n")
	if len(p.Attachments) > 0 {
		sb.WriteString("\n已授权的附件（context.attachment 的 id 为编号）：\n")
		for _, a := range p.Attachments {
			fmt.Fprintf(&sb, "- 编号 %d：%s（%d 字节，版本 %s）\n", a.ID, a.Name, a.Size, a.Version)
		}
	}
	if p.Knowledge.Enabled {
		sb.WriteString("\n知识库检索范围：本项目与全局（context.search）。\n")
		if p.Knowledge.Embedding == "" {
			sb.WriteString("未配置嵌入服务：检索只使用本地关键词。\n")
		}
	}
	return sb.String()
}

// launchManaged 启动一次受管执行：备好输入 → 一个事务里写库（queued → running、task_runs、代次、
// 绑定、提交号）→ 起进程 → 起 serve goroutine。
//
// 写库之后进程若起不来，任务已经处于 running：这里自己结束它（与 launch 相同的规格边界情况
// 「agent 进程启动失败」），不留一个没有进程的 running 任务。
func (s *Scheduler) launchManaged(t *model.Task, prof *model.AgentProfile) error {
	ctx := context.Background()
	in, err := s.buildManagedInput(prof)
	if err != nil {
		return err
	}
	binding, last, err := s.managedHistory(t.ID)
	if err != nil {
		return err
	}
	// 有未解除的等待连接：不启动（FR-510）。端点变了的话把细因改成核对并说明（FR-512）。
	if binding.Waiting() {
		if binding.BaseURL != "" && binding.BaseURL != in.baseURL && binding.WaitReason != model.WaitReconcile {
			s.parkReconcile(t, binding.WaitingGeneration,
				fmt.Sprintf("网关接入地址已从 %s 变为 %s：续接必须使用创建会话时的同一地址，旧会话不可续接", binding.BaseURL, in.baseURL))
			return nil
		}
		return errManagedWaiting
	}
	if binding != nil && binding.SessionID != "" && binding.BaseURL != "" && binding.BaseURL != in.baseURL {
		s.parkReconcile(t, nil,
			fmt.Sprintf("网关接入地址已从 %s 变为 %s：续接必须使用创建会话时的同一地址，旧会话不可续接", binding.BaseURL, in.baseURL))
		return nil
	}
	// 已登记清除、已清除或清除失败的会话都不能续接（T510 数据模型 3.2）：停在待核对，由使用者重新规划或取消。
	if why := s.sessionStateProblem(ctx, binding); why != "" {
		s.parkReconcile(t, nil, why)
		return nil
	}
	// 返工确认到取得执行位之间可能排队很久。只在本轮尚无运行时核对原基线，续接时保留本轮写入。
	if binding != nil && binding.ExecutionRound > 1 && last == nil {
		items, err := s.executionArtifacts(ctx, t, binding)
		if err != nil {
			s.parkReconcile(t, nil, "返工基线无法核对："+err.Error())
			return nil
		}
		for _, item := range items {
			if item.Source != "carried" || item.Before != item.After {
				s.parkReconcile(t, nil, "返工前必交文件已变化："+item.Path)
				return nil
			}
		}
	}
	mode := managedMode(binding, last)
	inputText, err := s.managedInputText(mode, t, binding, last)
	if err != nil {
		return err
	}
	// 指令必须能放进一帧（契约第 8.3 节：超长由 TGW 拒绝，而不是拆帧）。
	if mode != workerproto.ModeResume {
		if _, err := workerproto.Encode("x", 1, 1, workerproto.TypeInput,
			&workerproto.InputBody{SubmissionID: "x", Text: inputText}); err != nil {
			return fmt.Errorf("发给受管引擎的指令超过一帧的上限：%w", err)
		}

	}
	s.checkSpecModified(ctx, t)
	wasBlocked := t.QuotaBlocked
	scopeID := managedScope(t)
	stateDir := filepath.Join(s.opts.DataDir, "agents", "openworker", strconv.FormatInt(prof.ID, 10), scopeID)

	// 计时与尝试（契约 9.6）：上一代以 timeout 或 agent_failed 结束的是失败重试，这一代是新尝试——
	// 尝试编号进位、当前尝试的活动毫秒从零计；其余结束原因（暂停、让路、关闭重启、额度等待、预算等待、
	// 待核对恢复、同轮续作）沿用同一尝试。预算的已用量不受新尝试影响。
	var prevEnd model.RunEndReason
	if last != nil && last.RunID != "" {
		if tr, e := s.store.GetRun(ctx, last.RunID); e == nil && tr != nil {
			prevEnd = tr.EndReason
		}
	}
	newAttempt := last != nil && (prevEnd == model.RunTimeout || prevEnd == model.RunAgentFailed)
	attempt := 1
	if last != nil && last.Attempt > 0 {
		attempt = last.Attempt
	}
	if newAttempt {
		attempt++
	}
	var (
		run               *model.TaskRun
		generation, round int
		activeAfter       int64
	)
	err = s.store.InTx(ctx, func(tx *sql.Tx) error {
		// 任务处于 queued 说明上一代进程已回收（它的退出报告处理完任务才离开 running）。
		generation, round, err = s.store.StartWorkerRunTx(ctx, tx, t.ID, mode)
		if err != nil {
			return err
		}
		run, err = s.store.StartRunTx(ctx, tx, t.ID, t.AutoRetryCount > 0, mode != workerproto.ModeNew)
		if err != nil {
			return err
		}
		if err := s.store.CreateWorkerRunTx(ctx, tx, &model.WorkerRun{
			RunID: run.RunID, TaskID: t.ID, ExecutionRound: round, Generation: generation, Mode: mode, Attempt: attempt,
		}); err != nil {
			return err
		}
		agentID := prof.ID
		bp := store.WorkerBindingPatch{
			AgentID: &agentID, ScopeID: &scopeID, StateDir: &stateDir, BaseURL: &in.baseURL, Attempt: &attempt,
		}
		if newAttempt {
			var zero int64
			bp.ActiveMs = &zero
		}
		bAfter, err := s.store.UpdateWorkerBindingTx(ctx, tx, t.ID, round, bp)
		if err != nil {
			return err
		}
		activeAfter = bAfter.ActiveMs
		if bAfter.ReplanGoal != "" {
			if err := s.store.SetWorkerReplanGoalTx(ctx, tx, t.ID, round, ""); err != nil {
				return err
			}
		}
		// 这一轮的第一份预算在这里分配（data-model 第 3 节第 2 条：启动事务持久化预算）。只对还没有预算的
		// 轮次生效：审批、回答、重启、续作、额度恢复、重试都沿用同一份余额，用户追加过的也保持追加后的值。
		if _, err := s.store.AllocateWorkerBudgetTx(ctx, tx, t.ID, round, store.DefaultBudgetShare); err != nil {
			return err
		}
		// 稳定提交号先落库再发送：不允许在引用未持久化时向 SDK 发输入（data-model 第 1 节）。
		return s.store.UpsertWorkerSubmissionTx(ctx, tx, &model.WorkerSubmission{
			ScopeID: scopeID, SessionID: bindingSession(binding), SubmissionID: "sub-" + run.RunID,
			TaskID: t.ID, ExecutionRound: round, State: model.SubmissionBeforeSend,
		})
	})
	if err != nil {
		return err
	}

	// ready 帧必须与发行清单一致（契约第 8.3 节）。启动任何受管进程之前先核对包：三个文件、摘要、协议，
	// 并运行宿主 --version 与清单比对（agent 启用时已经核对过一次，这里防的是启用之后包被换）。
	// 放在已建运行记录之后：失败走与「宿主启动失败」相同的收尾，进程启动 0 次且任务失败原因可查。
	mf, err := s.verifyManagedLaunch()
	if err != nil {
		detail := "受管引擎启动前校验未通过：" + err.Error()
		s.abortLaunch(t, run, run.RunID, detail)
		return errors.New(detail)
	}

	// 启动时的剩余时限（契约 9.6）：maxRunMs − 当前尝试的累计活动毫秒。非正时不启动进程、直接按超时裁决。
	var remaining time.Duration
	if prof.MaxRunMS != nil && *prof.MaxRunMS > 0 {
		remaining = time.Duration(*prof.MaxRunMS-activeAfter) * time.Millisecond
		if remaining <= 0 {
			s.timeoutBeforeLaunch(t, run, generation, round, scopeID, bindingSession(binding), activeAfter, *prof.MaxRunMS)
			return nil
		}
	}

	// 策略、基线与工作根身份（契约 10.7）：首次取得执行位、启动任何进程之前冻结基线。冻结失败不启动进程。
	bNow, err := s.store.GetWorkerBindingTx(ctx, nil, t.ID, round)
	if err != nil || bNow == nil {
		s.abortLaunch(t, run, runIDOf(run), "读取受管任务的绑定失败")
		if err == nil {
			err = fmt.Errorf("受管任务的绑定不存在")
		}
		return err
	}
	if bNow.BaselineAt == 0 {
		if err := s.freezeBaseline(t, bNow); err != nil {
			s.abortLaunch(t, run, runIDOf(run), err.Error())
			return err
		}
		if bNow, err = s.store.GetWorkerBindingTx(ctx, nil, t.ID, round); err != nil || bNow == nil {
			s.abortLaunch(t, run, runIDOf(run), "冻结基线之后读绑定失败")
			return fmt.Errorf("冻结基线之后读绑定失败：%v", err)
		}
	}
	policy, err := managedPolicy(bNow)
	if err != nil {
		s.abortLaunch(t, run, runIDOf(run), "冻结的策略不可用："+err.Error())
		return err
	}
	// 冻结的调试清单（契约 11.2）：解析失败或与策略里的编号对不上时不启动进程。
	debugManifest, err := workertools.ParseDebugManifest(bNow.DebugChecks)
	if err != nil {
		s.abortLaunch(t, run, runIDOf(run), "冻结的调试清单不可用："+err.Error())
		return err
	}
	for _, id := range policy.DebugCheckIDs {
		if debugManifest.Find(id) == nil {
			s.abortLaunch(t, run, runIDOf(run), "冻结的调试清单里没有策略授权的检查 "+id)
			return fmt.Errorf("冻结的调试清单里没有策略授权的检查 %s", id)
		}
	}
	// T511：冻结的资料授权与工具组合。P2 任务启动时引擎缺 context_tools 能力，停止并提示修复，
	// 不能降为无资料重跑（t511 第 3 节）。
	ctxAuth, err := s.loadContextAuth(ctx, nil, t.ID, round)
	if err != nil {
		s.abortLaunch(t, run, runIDOf(run), "冻结的资料授权不可用："+err.Error())
		return err
	}
	if strings.TrimSpace(bNow.ContextPolicy) != "" && !mf.HasCapability(agent.CapabilityContextTools) {
		detail := "受管引擎缺少 context_tools 资料能力：请修复或换回完整发行包后重试（不能降为无资料重跑）"
		s.abortLaunch(t, run, runIDOf(run), detail)
		return errors.New(detail)
	}
	toolList := workertools.Aliases
	if ctxAuth != nil {
		toolList = contextToolsFor(ctxAuth)
	}

	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		s.abortLaunch(t, run, runIDOf(run), "受管引擎的状态目录建不出来："+err.Error())
		return err
	}
	runDir := s.prepareRunDir(t, run.RunID)
	if runDir != "" {
		s.trackRunDir(runDir, t.ID)
	}
	proc, err := s.pipeFn(ctx, taskexec.PipeSpec{
		Exe: prof.ExePath, Args: []string{"--run"}, Cwd: t.Cwd,
		Env:         managedEnv(stateDir, t.Cwd, in.key, run.RunID),
		StderrLimit: managedStderrLimit,
	})
	if err != nil {
		s.abortLaunch(t, run, run.RunID, "受管宿主启动失败："+err.Error())
		return err
	}
	m := newManagedRun(t.ID, run.RunID, generation, round, mode, scopeID, stateDir)
	m.baseURL, m.model, m.inputText = in.baseURL, in.model, inputText
	m.manifest, m.engineDigest = mf, mf.Files[agent.ManagedHostFile]
	m.policy, m.policyVersion, m.rootIdentity = policy, bNow.PolicyVersion, bNow.RootIdentity
	m.contextAuth, m.tools = ctxAuth, toolList
	m.debugManifest = debugManifest
	// 续接与续作带上上一代的会话引用与游标（启动前已读过绑定）
	if binding != nil {
		m.sessionID, m.cursor = binding.SessionID, binding.Cursor
	}
	m.proc = proc
	m.in = workerproto.NewWriter(proc.Stdin())
	m.out = workerproto.NewLineReader(proc.Stdout())
	m.tracker = workerproto.NewTracker()
	m.sender = workerproto.NewSender(run.RunID, generation)
	rt := &runningTask{
		task: t, run: run, prof: prof, proc: proc, parser: nopParser{}, buf: newRing(s.tailLine),
		runDir: runDir, managed: m,
	}
	// 受管执行的时限看单调时钟：启动读数 + 剩余（契约 9.6）。墙钟的 deadline 不用于受管执行。
	rt.monoAtStart = s.clock.Mono()
	if remaining > 0 {
		rt.monoDeadline = rt.monoAtStart + remaining
	}
	rt.wasBlocked = wasBlocked
	s.running[t.ID] = rt
	s.busyAdd()
	pid := proc.PID()
	if err := s.store.InTx(ctx, func(tx *sql.Tx) error {
		_, e := s.store.UpdateWorkerRunTx(ctx, tx, run.RunID, store.WorkerRunPatch{PID: &pid})
		if e != nil {
			return e
		}
		_, e = s.store.AppendWorkerEventTx(ctx, tx, &model.WorkerEvent{
			TaskID: t.ID, ExecutionRound: round, RunID: run.RunID, Kind: model.WorkerEventRunStart,
			Summary: fmt.Sprintf("启动受管宿主：第 %d 代，模式 %s", generation, mode),
			Refs:    fmt.Sprintf(`{"runId":%q,"generation":%d,"mode":%q}`, run.RunID, generation, mode),
		})
		return e
	}); err != nil {
		slogErr("记录受管宿主启动失败", "task", t.ID, "err", err)
	}
	s.notify(t.ID)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		m.serve(s, rt)
		// serve 返回时进程已回收。把「可以裁决」交给循环：它按自己的节奏调用 finish。
		_ = s.enqueue(event{kind: evManagedDone, taskID: t.ID})
	}()
	return nil
}

// bindingSession 取绑定里的会话引用（没有绑定或没有会话时为空串）。
func bindingSession(b *model.WorkerBinding) string {
	if b == nil {
		return ""
	}
	return b.SessionID
}

func runIDOf(run *model.TaskRun) string {
	if run == nil {
		return ""
	}
	return run.RunID
}

// managedWaitReason 返回一个已暂停的受管任务未解除的等待细因；没有等待连接（或不是受管任务）时返回空串。
// 只对 paused 状态有意义：其他状态下等待连接随执行一起结束或被重新调度。
func (s *Scheduler) managedWaitReason(t *model.Task) (string, error) {
	if t.AgentID == nil {
		return "", nil
	}
	prof, err := s.store.GetAgent(context.Background(), *t.AgentID)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if prof.Kind != model.KindOpenWorker {
		return "", nil
	}
	wt, err := s.store.WorkerTaskTx(context.Background(), nil, t.ID)
	if err != nil {
		return "", err
	}
	b, err := s.store.GetWorkerBindingTx(context.Background(), nil, t.ID, wt.ExecutionRound)
	if err != nil || b == nil {
		return "", err
	}
	if !b.Waiting() {
		return "", nil
	}
	return b.WaitReason, nil
}

// managedHistory 读任务当前轮次的绑定与最近一代进程的记录（都没有时返回 nil）。
func (s *Scheduler) managedHistory(taskID int64) (*model.WorkerBinding, *model.WorkerRun, error) {
	ctx := context.Background()
	wt, err := s.store.WorkerTaskTx(ctx, nil, taskID)
	if err != nil {
		return nil, nil, err
	}
	b, err := s.store.GetWorkerBindingTx(ctx, nil, taskID, wt.ExecutionRound)
	if err != nil {
		return nil, nil, err
	}
	last, err := s.store.LatestWorkerRunTx(ctx, nil, taskID)
	if err != nil {
		return nil, nil, err
	}
	return b, last, nil
}

// parkReconcile 把一个排队中的受管任务停在「待核对」：任务转 paused，绑定记下等待连接与细因，
// 并写一条事件。同一事务里完成（data-model 第 3 节「收尾」与「事件」）。
func (s *Scheduler) parkReconcile(t *model.Task, generation *int, detail string) {
	ctx := context.Background()
	err := s.store.InTx(ctx, func(tx *sql.Tx) error {
		if _, err := s.store.TransitionTx(ctx, tx, t.ID, model.TaskPaused, "待核对："+detail, model.SourceAuto); err != nil {
			return err
		}
		if _, err := s.store.BumpWorkerVersionTx(ctx, tx, t.ID); err != nil {
			return err
		}
		if err := s.store.SetWorkerWaitTx(ctx, tx, t.ID, generation, model.WaitReconcile); err != nil {
			return err
		}
		_, err := s.store.AppendWorkerEventTx(ctx, tx, &model.WorkerEvent{
			TaskID: t.ID, Kind: model.WorkerEventStop, Summary: "待核对：" + detail,
			Refs: `{"waitReason":"reconcile"}`,
		})
		return err
	})
	if err != nil {
		slogErr("把受管任务停在待核对失败", "task", t.ID, "err", err)
		return
	}
	s.notify(t.ID)
}

// abortLaunch 结束一次没能起进程的受管执行：运行记录记为「被调度器中止」，任务按启动失败处理。
func (s *Scheduler) abortLaunch(t *model.Task, run *model.TaskRun, runID, detail string) {
	ctx := context.Background()
	if err := s.store.InTx(ctx, func(tx *sql.Tx) error {
		_, err := s.store.FinishWorkerRunTx(ctx, tx, runID, model.WorkerSettleAborted, detail)
		return err
	}); err != nil {
		slogErr("记录受管执行启动失败时出错", "task", t.ID, "err", err)
	}
	s.conclude(t, run, classify(classifyInput{StartError: detail}), finishExtra{})
	s.kickNow()
}

// nopParser 是受管执行用的空解析器：受管进程没有「输出流解析器」，完成与否只看终帧。
type nopParser struct{}

func (nopParser) Feed(string)            {}
func (nopParser) SessionID() string      { return "" }
func (nopParser) Outcome() agent.Outcome { return agent.Unknown }

// requestStop 请求终止一次执行：其他 agent 直接终止整棵进程树；受管执行（OpenWorker）先发 cancel
// 帧让宿主排空事件、发终帧并正常关闭会话存储，宽限期后才终止整棵树（契约第 2、3、8.6 节）。
// 记下终止原因（以第一个已接受者为准），迁移留给退出报告。
// 同一代次上只取第一个停止原因：已受理的停止不因后来的请求改变。
func (s *Scheduler) requestStop(rt *runningTask, reason string) {
	if rt.stop != "" {
		return
	}
	rt.stop = reason
	if rt.managed != nil {
		rt.managed.requestStop(reason)
		return
	}
	rt.proc.Terminate()
}
