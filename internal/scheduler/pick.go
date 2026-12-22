package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"tgw/internal/agent"
	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/taskexec"
)

// Slot 描述挑选时「执行位与约束」的现状：全局执行中的数量、各 agent 执行中的数量、被占用的工作目录。
// 它是纯函数 Pick 的输入之一，便于表驱动单测（T129）。
type Slot struct {
	MaxConcurrent    int
	PauseAll         bool
	WorkdirExclusive bool
	RunningTotal     int
	// RunningByAgent 是各 agent 当前执行中的任务数。
	RunningByAgent map[int64]int
	// BusyCwds 是有任务正在其中执行的工作目录。
	BusyCwds map[string]bool
	// RunningByProject 是各项目当前执行中的任务数（v0.3，FR-205）。
	RunningByProject map[int64]int
	// Enabled 报告一个 agent 是否已启用。
	Enabled func(agentID int64) bool
	// DefaultAgent 是 agent_id 为空的任务使用的 agent；没有已启用的 agent 时为 nil。
	DefaultAgent *int64
	// MaxOf 返回 agent 的并发上限；nil 表示只受全局上限约束。
	MaxOf func(agentID int64) *int
	// MaxOfProject 返回项目的并发上限（同项目串行时为 1）；返回 0 或本身为 nil 表示这个项目不受限。
	MaxOfProject func(projectID int64) int
}

// candidate 是一个可参与挑选的排队中任务及其解析出的 agent。
type candidate struct {
	task  *model.Task
	agent int64
}

// Pick 从排队中的任务里按排序规则挑出此刻可以启动的，直到执行位用完。它是纯函数，不改任何状态。
//
// 排序（plan.md 第 2 节）：有效优先级降序，进入排队的时间升序。有效优先级在挑选时现算（FR-116）：
// low 在 queued 上连续等待（不含让路）超过 lowMaxWaitMs 时按 medium 计。
//
// 此刻可运行（全部满足）：全局未满、「全部暂停」关闭、agent 已启用且未超它的上限、同一工作目录没有
// 正在执行的任务（互斥开着时）、所属项目的执行数未达项目并发上限（v0.3，FR-205：同一个工程目录里
// 同时只跑一个任务，防止并发改同一批文件；没有项目的任务不受这条约束）。
//
// 否定行为（FR-115）：执行位占满时来了高优先级任务，正在执行的低优先级任务不会被终止——这里只决定
// 「启动谁」，从不终止谁。
func Pick(queued []*model.Task, slot Slot, now, lowMaxWaitMS int64) []candidate {
	cs := make([]candidate, 0, len(queued))
	for _, t := range queued {
		if t.State != model.TaskQueued {
			continue
		}
		aid := slot.DefaultAgent
		if t.AgentID != nil {
			aid = t.AgentID
		}
		if aid == nil || slot.Enabled == nil || !slot.Enabled(*aid) {
			continue
		}
		cs = append(cs, candidate{task: t, agent: *aid})
	}
	sort.SliceStable(cs, func(i, j int) bool {
		pi, pj := cs[i].task.EffectivePriority(now, lowMaxWaitMS).Rank(), cs[j].task.EffectivePriority(now, lowMaxWaitMS).Rank()
		if pi != pj {
			return pi > pj
		}
		return cs[i].task.QueuedAt < cs[j].task.QueuedAt
	})
	used := slot.RunningTotal
	byAgent := make(map[int64]int, len(slot.RunningByAgent))
	for k, v := range slot.RunningByAgent {
		byAgent[k] = v
	}
	busy := make(map[string]bool, len(slot.BusyCwds))
	for k, v := range slot.BusyCwds {
		busy[k] = v
	}
	byProject := make(map[int64]int, len(slot.RunningByProject))
	for k, v := range slot.RunningByProject {
		byProject[k] = v
	}
	var out []candidate
	for _, c := range cs {
		if slot.PauseAll || used >= slot.MaxConcurrent {
			break
		}
		if slot.WorkdirExclusive && busy[c.task.Cwd] {
			continue
		}
		if slot.MaxOf != nil {
			if m := slot.MaxOf(c.agent); m != nil && byAgent[c.agent] >= *m {
				continue
			}
		}
		pid := c.task.ProjectID
		if pid != nil && slot.MaxOfProject != nil {
			if m := slot.MaxOfProject(*pid); m > 0 && byProject[*pid] >= m {
				continue
			}
		}
		used++
		byAgent[c.agent]++
		if pid != nil {
			byProject[*pid]++
		}
		busy[c.task.Cwd] = true
		out = append(out, c)
	}
	return out
}

// ErrNoAgent 报告任务指定的 agent 不存在或未启用，任务保持排队。
var ErrNoAgent = errors.New("没有可用的 agent")

// pickAndStart 取出排队中的任务与执行位现状，调用 Pick，逐个启动。
// 启动失败的按「其他失败」处理（规格边界情况：agent 进程启动失败）。
func (s *Scheduler) pickAndStart() {
	if s.shuttingDown || len(s.running) >= s.schedule.MaxConcurrent || s.schedule.PauseAll {
		return
	}
	ctx := context.Background()
	queued, err := s.store.PickableTasks(ctx)
	if err != nil {
		slogErr("读取排队中的任务失败", err)
		return
	}
	if len(queued) == 0 {
		return
	}
	profs, err := s.store.ListAgents(ctx)
	if err != nil {
		slogErr("读取 agent 列表失败", err)
		return
	}
	slot := s.slot(profs)
	for _, c := range Pick(queued, slot, s.clock.Now(), s.schedule.LowMaxWaitMS) {
		if err := s.launch(c.task, c.agent); err != nil {
			slogErr("启动执行失败", "task", c.task.ID, "err", err)
		}
	}
}

// slot 用当前的执行中任务表构造 Pick 的输入。
func (s *Scheduler) slot(profs []*model.AgentProfile) Slot {
	enabled := make(map[int64]bool, len(profs))
	maxOf := make(map[int64]*int, len(profs))
	var def *int64
	for _, p := range profs {
		enabled[p.ID] = p.Enabled
		maxOf[p.ID] = p.MaxConcurrent
		if p.Enabled && def == nil {
			id := p.ID
			def = &id
		}
	}
	byAgent := make(map[int64]int, len(s.running))
	busy := make(map[string]bool, len(s.running))
	for _, cwd := range s.checking {
		busy[cwd] = true
	}
	byProject := make(map[int64]int, len(s.running))
	for _, rt := range s.running {
		if rt.task.AgentID != nil {
			byAgent[*rt.task.AgentID]++
		} else if def != nil {
			byAgent[*def]++
		}
		busy[rt.task.Cwd] = true
		if rt.task.ProjectID != nil {
			byProject[*rt.task.ProjectID]++
		}
	}
	// 项目并发上限（FR-205）：读不到项目列表时不限制——宁可多跑，也不让全部任务卡住。
	maxOfProject := make(map[int64]int)
	projects, err := s.store.ListProjects(context.Background())
	if err != nil {
		slogErr("读取项目列表失败，本轮不按项目限流", "err", err)
	} else {
		for _, p := range projects {
			maxOfProject[p.ID] = p.MaxConcurrent
		}
	}
	return Slot{
		MaxConcurrent:    s.schedule.MaxConcurrent,
		PauseAll:         s.schedule.PauseAll,
		WorkdirExclusive: s.schedule.WorkdirExclusive,
		RunningTotal:     len(s.running),
		RunningByAgent:   byAgent,
		BusyCwds:         busy,
		RunningByProject: byProject,
		Enabled:          func(id int64) bool { return enabled[id] },
		DefaultAgent:     def,
		MaxOf:            func(id int64) *int { return maxOf[id] },
		MaxOfProject:     func(id int64) int { return maxOfProject[id] },
	}
}

// pickAdapter 按种类选适配器：Options.AdapterFor 命中时用它的，否则查登记表。
func (s *Scheduler) pickAdapter(kind model.AgentKind) (agent.Adapter, bool) {
	if s.adapterFn != nil {
		if ad, ok := s.adapterFn(kind); ok {
			return ad, true
		}
	}
	return agent.NewAdapter(kind)
}

// buildRun 为一次执行准备适配器的输入：agent 定义、两档的模型名、Key 明文。
// 不含 RunID 与项目环境变量：它们依赖写库时才生成的执行编号，由 launch 随后补上（见 attachRunEnv）。
func (s *Scheduler) buildRun(t *model.Task, prof *model.AgentProfile) (agent.Run, error) {
	ctx := context.Background()
	tiers, err := s.store.TiersOf(ctx, prof.ID)
	if err != nil {
		return agent.Run{}, err
	}
	var mainModel, subModel string
	for _, tr := range tiers {
		g, err := s.store.GetGroup(ctx, tr.TokenGroupID)
		if err != nil {
			return agent.Run{}, err
		}
		switch tr.Tier {
		case model.TierMain:
			mainModel = g.ModelName
		case model.TierSubagent:
			subModel = g.ModelName
		}
	}
	key, err := s.store.AgentKeySecret(ctx, prof.ID)
	if err != nil {
		return agent.Run{}, err
	}
	configDir := agent.ConfigDirFor(s.opts.DataDir, prof.Name)
	if s.opts.DataDir != "" {
		// Codex 要求 CODEX_HOME 指向的目录预先存在（不会自行创建），在启动子进程前确保目录就绪。
		if err := os.MkdirAll(configDir, 0o700); err != nil {
			return agent.Run{}, fmt.Errorf("创建 agent 配置目录 %s 失败：%w", configDir, err)
		}
	}
	run := agent.Run{
		ExePath:       prof.ExePath,
		Prompt:        t.FullPrompt,
		SessionID:     deref(t.SessionID),
		BaseURL:       s.opts.BaseURL,
		KeyPlaintext:  key,
		MainModel:     mainModel,
		SubagentModel: subModel,
		Cwd:           t.Cwd,
		ConfigDir:     configDir,
		CmdTemplate:   prof.CmdTemplate,
	}
	return run, nil
}

// attachRunEnv 给一次执行补上项目环境变量（v0.3，FR-231）。runDir 是这次执行的运行目录；
// 空串（兼容模式，没有设置工作区布局）时不注入任何变量，行为与 v0.2 相同（FR-236）。
//
// 与 buildRun 分开：buildRun 必须在写库之前跑完（任务一变成 running，配置目录就得已经就绪），
// 而运行目录的名字里有写库时才生成的 RunID。
func (s *Scheduler) attachRunEnv(run *agent.Run, t *model.Task, runDir string) {
	run.ExtraEnv = s.runEnv(t, runDir)
}

// runEnv 生成这次执行额外注入的环境变量（FR-231）。runDir 为空表示不注入。
// 只放适配器默认变量之外的项：它们在默认变量之后追加（agent.Run.ExtraEnv），
// 同名时后出现的生效——所以这里不给 Key 与接入地址，不会覆盖适配器设的值。
func (s *Scheduler) runEnv(t *model.Task, runDir string) []string {
	if runDir == "" {
		return nil
	}
	env := []string{"TEMP=" + runDir, "TMP=" + runDir}
	if s.opts.Layout == nil || t.ProjectID == nil {
		return env
	}
	env = append(env, EnvProjectID+"="+fmt.Sprint(*t.ProjectID))
	// 项目在排队期间被删除（读到的是删除前的旧副本）：只给编号，不给目录
	p, err := s.store.GetProject(context.Background(), *t.ProjectID)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			slogErr("读取项目失败，本次执行不注入项目目录", "project", *t.ProjectID, "err", err)
		}
		return env
	}
	memoryDir, ragDir, tmpDir := projectDirs(s.opts.Layout, p.UUID)
	return append(env,
		EnvProjectMemoryDir+"="+memoryDir,
		EnvProjectRAGDir+"="+ragDir,
		EnvProjectTmpDir+"="+tmpDir,
	)
}

// prepareRunDir 创建这次执行的运行目录 .tmp/<uuid>/runs/<runId>/（FR-231），返回它的绝对路径。
// 没有设置工作区布局时返回空串（兼容模式不建目录）。创建失败不阻止执行：
// agent 仍可以用系统默认的临时目录，只是这次的缓存不会被 TGW 的清理统计到。
func (s *Scheduler) prepareRunDir(t *model.Task, runID string) string {
	l := s.opts.Layout
	if l == nil || runID == "" {
		return ""
	}
	uuid := ""
	if t.ProjectID != nil {
		p, err := s.store.GetProject(context.Background(), *t.ProjectID)
		if err == nil {
			uuid = p.UUID
		} else if !errors.Is(err, store.ErrNotFound) {
			slogErr("读取项目失败，运行目录落在 _unassigned", "project", *t.ProjectID, "err", err)
		}
	}
	_, _, tmpDir := projectDirs(l, uuid)
	dir := filepath.Join(tmpDir, "runs", runID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		slogErr("创建运行目录失败，本次执行使用系统默认临时目录", "dir", dir, "err", err)
		return ""
	}
	return dir
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// launch 启动一次执行：读 agent 与两档配置 → 写库（queued → running、新建 task_runs）→ 建运行目录 →
// 起进程 → 起读进程的 goroutine。RunID 在写库时生成，随后放进环境变量随每个请求进入网关，
// 也是运行目录名的最后一段（.tmp/<uuid>/runs/<runId>/，v0.3）。
//
// 写库之后进程若起不来，任务已经处于 running、执行记录已建：这里自己结束它（规格边界情况
// 「agent 进程启动失败」按其他失败处理），不留一个没有进程的 running 任务。
func (s *Scheduler) launch(t *model.Task, agentID int64) error {
	ctx := context.Background()
	prof, err := s.store.GetAgent(ctx, agentID)
	if err != nil {
		return err
	}
	if prof.Kind == model.KindOpenWorker {
		return s.launchManaged(t, prof)
	}
	ad, ok := s.pickAdapter(prof.Kind)
	if !ok {
		return ErrNoAgent
	}
	// 适配器的输入要在写库之前备好：任务一变成 running，配置目录就必须已经就绪
	in, err := s.buildRun(t, prof)
	if err != nil {
		return err
	}
	// 开始新的执行时检查规格文档是否被修改过（tasks.md T161；US5 场景 9）。发现被修改只记录不打断。
	s.checkSpecModified(ctx, t)
	// 启动前记下它是否在阻塞集合里：StartRunTx 会把 quota_blocked 置 0，
	// 而它再次受阻时要靠这个标记触发让路的第二步
	wasBlocked := t.QuotaBlocked
	run, err := s.store.StartRunTx(ctx, nil, t.ID, t.AutoRetryCount > 0, t.SessionID != nil)
	if err != nil {
		return err
	}
	in.RunID = run.RunID
	// 运行目录的名字里有 RunID，所以只能在写库之后建；项目环境变量指向它（v0.3，FR-231）
	runDir := s.prepareRunDir(t, run.RunID)
	if runDir != "" {
		s.trackRunDir(runDir, t.ID)
	}
	s.attachRunEnv(&in, t, runDir)
	args, env, stdin := ad.Build(in)
	// 环境变量在父进程环境的基础上追加由 taskexec.Start 负责，这里只给适配器要设置的项
	spec := taskexec.Spec{Exe: in.ExePath, Args: args, Cwd: t.Cwd, Env: env, Stdin: stdin}
	spec.Exe, spec.Args = agent.WrapScript(spec.Exe, spec.Args)
	proc, err := s.startFn(ctx, spec)
	if err != nil {
		// 进程没起来：任务已是 running、执行记录已建，这里按「agent 无法启动」结束这次执行
		s.conclude(t, run, classify(classifyInput{StartError: err.Error()}), finishExtra{runDir: runDir})
		// 任务已回到排队（还有自动重试机会时），但本轮挑选用的是启动前的排队列表、不会重来，
		// 也没有别的事件会唤醒循环：请求再跑一轮，由它决定是否重试。
		// 如果本轮已经为同一个任务失败过（连续起不来），conclude 已把它转为失败，再跑一轮也无事发生。
		s.kickNow()
		return err
	}
	s.notify(t.ID)
	rt := &runningTask{
		task:   t,
		run:    run,
		prof:   prof,
		proc:   proc,
		parser: ad.NewOutput(),
		buf:    newRing(s.tailLine),
		runDir: runDir,
	}
	if prof.MaxRunMS != nil && *prof.MaxRunMS > 0 {
		d := s.clock.Now() + *prof.MaxRunMS
		rt.deadline = &d
	}
	rt.monoAtStart = s.clock.Mono()
	rt.wasBlocked = wasBlocked
	s.running[t.ID] = rt
	s.busyAdd()
	s.readOutput(rt)
	return nil
}
