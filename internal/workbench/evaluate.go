package workbench

import "sort"

// 这里是侧车回调 TGW 的第一个无状态服务 evaluate（contracts/workbench-api.md 第 3 节）：侧车把自己保存的
// 全部未收尾任务的调度字段送来，TGW 按快照算出此刻可以启动谁、谁在等什么、谁该让路，再把同一个版本号带回。
// 规则沿用 002 的挑选（scheduler.Pick）与让路判断（scheduler.EvaluateYield）：有效优先级降序、同级先到先执行，
// 低档连续排队超时按中档计；全局、执行器、项目与目录的约束；阻塞集合里优先级严格更高时才让路。
// 这里只做计算：不读写任务，不保存请求，不记住两次请求之间的关系；启不启动由侧车复核版本后在本地事务里决定。

// 任务的调度状态（侧车的状态机；这里只认字符串）。
const (
	TaskQueued         = "queued"
	TaskRunning        = "running"
	TaskWaitingQuota   = "waiting_quota"
	TaskYielded        = "yielded"
	TaskPaused         = "paused"
	TaskWaitingDep     = "waiting_dep"
	TaskWaitingPending = "waiting_pending"
	TaskWaitingReview  = "waiting_review"
)

// DefaultConcurrency 是全局并发上限的缺省值（规格 FR-709）。
const DefaultConcurrency = 3

// Task 是侧车送来的一个未收尾任务的调度字段：只有编号与调度信息，没有指令、正文或文件。
type Task struct {
	ID       string `json:"id"`
	State    string `json:"state"`
	Priority string `json:"priority"`
	// QueuedAt 是进入排队的时刻（毫秒），同级先到先执行的依据。
	QueuedAt int64 `json:"queuedAt"`
	// WaitMS 是连续排队的时长（毫秒），不含让路：低档提升的依据。
	WaitMS int64 `json:"waitMs"`
	// Since 是进入当前状态的时刻（毫秒）。
	Since int64 `json:"since"`
	// Executor 是执行器的名字；Project 是项目号；Cwd 是工作目录。都可以为空。
	Executor string `json:"executor"`
	Project  string `json:"project"`
	Cwd      string `json:"cwd"`
	// QuotaBlocked 为真表示它在等额度：与优先级一起构成让路的阻塞集合。
	QuotaBlocked bool `json:"quotaBlocked"`
}

// Limits 是侧车当前的调度设置。
type Limits struct {
	// Global 是全局并发上限；不大于 0 时取 DefaultConcurrency。
	Global int `json:"global"`
	// Paused 是全局暂停。
	Paused bool `json:"paused"`
	// WorkdirExclusive 为真时同一目录同时只跑一个任务。
	WorkdirExclusive bool `json:"workdirExclusive"`
	// LowMaxWaitMS 是低档连续排队多久后按中档计；不大于 0 表示关闭。
	LowMaxWaitMS int64 `json:"lowMaxWaitMs"`
	// Executors 是各执行器的并发上限，Projects 是各项目的并发上限；没列的、或不大于 0 的不受限。
	Executors map[string]int `json:"executors"`
	Projects  map[string]int `json:"projects"`
}

// EvaluateRequest 是侧车送来的调度快照。
type EvaluateRequest struct {
	Version int64  `json:"version"`
	Now     int64  `json:"now"`
	Limits  Limits `json:"limits"`
	Tasks   []Task `json:"tasks"`
}

// Yield 是对一个任务的让路建议：yield（应当让路）、keep（保持让路）、release（解除让路）。
type Yield struct {
	ID     string `json:"id"`
	To     string `json:"to,omitempty"`
	Action string `json:"action"`
}

// EvaluateResult 是同版本的建议。
type EvaluateResult struct {
	// Version 原样带回，侧车据此丢弃过期的结果。
	Version int64 `json:"version"`
	// Start 是此刻可以启动的任务，按启动顺序。
	Start []string `json:"start"`
	// Waiting 是排队中此刻不能启动的任务与原因。
	Waiting map[string]string `json:"waiting"`
	// Yield 是让路建议。
	Yield []Yield `json:"yield"`
}

// validate 报告快照是否合法：编号唯一、状态与优先级已知、上限不为负。
func (r *EvaluateRequest) validate() *Error {
	ids := map[string]bool{}
	for _, t := range r.Tasks {
		switch {
		case t.ID == "" || len(t.ID) > 160:
			return coded(CodeInvalidRequest, "任务编号无效：%q", t.ID)
		case ids[t.ID]:
			return coded(CodeInvalidRequest, "任务编号重复：%s", t.ID)
		}
		ids[t.ID] = true
		if !knownTaskState(t.State) {
			return coded(CodeInvalidRequest, "任务 %s 的状态未知：%s", t.ID, t.State)
		}
		if priorityRank(t.Priority) == 0 {
			return coded(CodeInvalidRequest, "任务 %s 的优先级未知：%s", t.ID, t.Priority)
		}
		if t.QueuedAt < 0 || t.WaitMS < 0 || t.Since < 0 {
			return coded(CodeInvalidRequest, "任务 %s 的时间不能为负", t.ID)
		}
	}
	if r.Limits.Global < 0 || r.Limits.LowMaxWaitMS < 0 {
		return coded(CodeInvalidRequest, "并发上限与排队时长不能为负")
	}
	for name, m := range map[string]map[string]int{"executors": r.Limits.Executors, "projects": r.Limits.Projects} {
		for k, v := range m {
			if v < 0 {
				return coded(CodeInvalidRequest, "%s 里 %s 的上限不能为负", name, k)
			}
		}
	}
	return nil
}

func knownTaskState(s string) bool {
	switch s {
	case TaskQueued, TaskRunning, TaskWaitingQuota, TaskYielded, TaskPaused, TaskWaitingDep, TaskWaitingPending, TaskWaitingReview:
		return true
	}
	return false
}

// priorityRank 给优先级排序：高 3、中 2、低 1；未知为 0。
func priorityRank(p string) int {
	switch p {
	case "high":
		return 3
	case "medium":
		return 2
	case "low":
		return 1
	}
	return 0
}

// effectiveRank 是此刻的有效优先级：低档连续排队（不含让路）超过上限时按中档计。
func effectiveRank(t Task, lowMaxWaitMS int64) int {
	rank := priorityRank(t.Priority)
	if rank == 1 && lowMaxWaitMS > 0 && t.WaitMS > lowMaxWaitMS {
		return 2
	}
	return rank
}

// Evaluate 按快照算出建议。纯函数。
//
// 启动：只有 queued 参与，按有效优先级降序、同级先到先执行；运行中的任务占着执行位、执行器与项目的名额和工作目录，
// 待前置、待人工、等额度与让路中的任务都不占。此刻不能启动的写进 Waiting 并给出原因。
// 只决定启动谁，从不终止谁：执行位占满时来了高优先级任务，正在执行的低优先级任务不受影响（规格 FR-709）。
func Evaluate(req *EvaluateRequest) EvaluateResult {
	res := EvaluateResult{Version: req.Version, Start: []string{}, Waiting: map[string]string{}}
	limits := req.Limits
	if limits.Global <= 0 {
		limits.Global = DefaultConcurrency
	}
	used, byExecutor, byProject, busy := 0, map[string]int{}, map[string]int{}, map[string]bool{}
	queued := make([]Task, 0, len(req.Tasks))
	for _, t := range req.Tasks {
		if t.State != TaskRunning {
			if t.State == TaskQueued {
				queued = append(queued, t)
			}
			continue
		}
		used++
		byExecutor[t.Executor]++
		byProject[t.Project]++
		busy[t.Cwd] = true
	}
	sort.SliceStable(queued, func(i, j int) bool {
		ri, rj := effectiveRank(queued[i], limits.LowMaxWaitMS), effectiveRank(queued[j], limits.LowMaxWaitMS)
		if ri != rj {
			return ri > rj
		}
		if queued[i].QueuedAt != queued[j].QueuedAt {
			return queued[i].QueuedAt < queued[j].QueuedAt
		}
		return queued[i].ID < queued[j].ID
	})
	for _, t := range queued {
		reason := ""
		switch {
		case limits.Paused:
			reason = "paused"
		case used >= limits.Global:
			reason = "no_slot"
		case limits.WorkdirExclusive && t.Cwd != "" && busy[t.Cwd]:
			reason = "workdir_busy"
		case reachedLimit(limits.Executors[t.Executor], byExecutor[t.Executor]):
			reason = "executor_limit"
		case reachedLimit(limits.Projects[t.Project], byProject[t.Project]):
			reason = "project_limit"
		}
		if reason != "" {
			res.Waiting[t.ID] = reason
			continue
		}
		used++
		byExecutor[t.Executor]++
		byProject[t.Project]++
		busy[t.Cwd] = true
		res.Start = append(res.Start, t.ID)
	}
	res.Yield = evaluateYield(req.Tasks)
	return res
}

// reachedLimit 报告用量是否到了上限；上限不大于 0 表示不受限。
func reachedLimit(limit, used int) bool {
	return limit > 0 && used >= limit
}

// evaluateYield 是让路判断（002 data-model 3.3 节）：对每个未收尾、未暂停、未运行的任务 x，
// 阻塞集合 B 里优先级严格高于 x 的任务存在时 x 应让路，否则不该让路。优先级相同的任务互不让路。
// 让路对象取 B 里优先级最高、最早进入等额度的那个。只给建议；运行中的任务不由这里暂停。
func evaluateYield(tasks []Task) []Yield {
	var blockers []Task
	for _, t := range tasks {
		if t.QuotaBlocked && (t.State == TaskQueued || t.State == TaskRunning || t.State == TaskWaitingQuota) {
			blockers = append(blockers, t)
		}
	}
	out := []Yield{}
	for _, x := range tasks {
		if x.State == TaskPaused || x.State == TaskRunning {
			continue
		}
		target := topBlocker(blockers, priorityRank(x.Priority))
		switch {
		case target != nil && (x.State == TaskQueued || x.State == TaskWaitingQuota):
			out = append(out, Yield{ID: x.ID, To: target.ID, Action: "yield"})
		case target != nil && x.State == TaskYielded:
			out = append(out, Yield{ID: x.ID, To: target.ID, Action: "keep"})
		case target == nil && x.State == TaskYielded:
			out = append(out, Yield{ID: x.ID, Action: "release"})
		}
	}
	return out
}

// topBlocker 返回阻塞集合里优先级严格高于 rank 的任务中，优先级最高、最早进入等额度的那个。
func topBlocker(blockers []Task, rank int) *Task {
	var best *Task
	for i := range blockers {
		t := &blockers[i]
		if priorityRank(t.Priority) <= rank {
			continue
		}
		if best == nil || priorityRank(t.Priority) > priorityRank(best.Priority) ||
			(priorityRank(t.Priority) == priorityRank(best.Priority) && t.Since < best.Since) {
			best = t
		}
	}
	return best
}
