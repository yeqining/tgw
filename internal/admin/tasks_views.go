package admin

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"tgw/internal/model"
	"tgw/internal/store"
)

// 本文件是任务的查看接口（tasks.md T148；contracts/dashboard-api.md 第 1.2 到 1.4 节与第 4 节）。
// 只读，直接查库：任务的状态由调度器迁移，这里不碰它。

// DefaultTailLines 与 MaxTailLines 是详情里输出末尾的默认与最大行数。
const (
	DefaultTailLines = 200
	MaxTailLines     = 2000
)

// taskView 是任务对象（contracts 2.2 节的 1.2）。在 model.Task 之上补服务端现算或 join 来的字段。
type taskView struct {
	Acceptance *model.Acceptance `json:"acceptance,omitempty"`
	BlockedBy  []int64           `json:"blockedBy,omitempty"`
	*model.Task
	// EffectivePriority 由服务端现算（data-model 3.2 节），看板直接显示。
	EffectivePriority model.TaskPriority `json:"effectivePriority"`
	// Agent 是所用 agent 的编号与名字；agent 已被删除时只有编号。
	Agent *taskAgentRef `json:"agent"`
	// CurrentRun 只在 running 时非空。
	CurrentRun *taskRunRef `json:"currentRun"`
	// ProjectName 是所属项目的名称（v0.3，FR-207）；无项目或项目已删时为空串。
	ProjectName string `json:"projectName"`
	// NeedsAction 与 WaitReason 是「待我处理」的标记与细因（T510 契约第 3 节）；旧任务可为 false / 省略。
	NeedsAction bool   `json:"needsAction"`
	WaitReason  string `json:"waitReason,omitempty"`
}

type taskAgentRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type taskRunRef struct {
	RunID       string `json:"runId"`
	Seq         int    `json:"seq"`
	StartedAt   int64  `json:"startedAt"`
	IsAutoRetry bool   `json:"isAutoRetry"`
}

// taskDetailView 是任务详情（contracts 1.4 节）：任务对象另加执行列表、事件历史与输出末尾。
type taskDetailView struct {
	AcceptanceHistory []*model.Acceptance `json:"acceptanceHistory,omitempty"`
	// Execution 是受管任务的执行信息（006 契约 10.12）；非受管任务与 T506 之前没有绑定时为 null。
	Execution *model.ExecutionSnapshot `json:"execution"`
	*taskView
	UserPrompt string            `json:"userPrompt"`
	FullPrompt string            `json:"fullPrompt"`
	Runs       []*model.TaskRun  `json:"runs"`
	Events     []model.TaskEvent `json:"events"`
	OutputTail string            `json:"outputTail"`
}

func (a *API) taskView(ctx context.Context, t *model.Task) *taskView {
	v := a.taskViewBase(ctx, t)
	if reason, err := a.Store.WorkerActionState(ctx, t.ID); err == nil && reason != "" {
		v.WaitReason, v.NeedsAction = reason, true
	}
	return v
}

// taskViewBase 只拼任务行与关联信息；待我处理标记由调用方补（列表批量查，详情单条查）。
func (a *API) taskViewBase(ctx context.Context, t *model.Task) *taskView {
	settings := a.Snap.Load().Settings
	v := &taskView{
		Task:              t,
		EffectivePriority: t.EffectivePriority(a.Clock.Now(), settings.Schedule.LowMaxWaitMS),
	}
	v.Acceptance, _ = a.Store.Acceptance(ctx, t.ID)
	if !t.State.Terminal() {
		v.BlockedBy, _ = a.Store.BlockedBy(ctx, t.ID)
		if len(v.BlockedBy) > 0 {
			v.EffectivePriority = t.Priority
		}
	}
	if t.AgentID != nil {
		ref := &taskAgentRef{ID: *t.AgentID}
		if p, err := a.Store.GetAgent(ctx, *t.AgentID); err == nil {
			ref.Name = p.Name
		}
		v.Agent = ref
	}
	if t.ProjectID != nil {
		if p, err := a.Store.GetProject(ctx, *t.ProjectID); err == nil {
			v.ProjectName = p.Name
		}
	}
	if t.State == model.TaskRunning {
		if runs, err := a.Store.ListRuns(ctx, t.ID); err == nil && len(runs) > 0 {
			last := runs[len(runs)-1]
			if last.FinishedAt == nil {
				v.CurrentRun = &taskRunRef{RunID: last.RunID, Seq: last.Seq, StartedAt: last.StartedAt, IsAutoRetry: last.IsAutoRetry}
			}
		}
	}
	return v
}

// schedulerLowMaxWait 返回调度设置里的 lowMaxWaitMs（读不到时用默认值）。
func (a *API) schedulerLowMaxWait() int64 {
	return a.Snap.Load().Settings.Schedule.LowMaxWaitMS
}

// listTasks 处理 GET /api/tasks（contracts 1.3 节）。
func (a *API) listTasks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.TaskFilter{Acceptance: q.Get("acceptance"),
		Cwd:          q.Get("cwd"),
		Q:            q.Get("q"),
		IncludeOld:   isTrue(q.Get("includeFinished")),
		LowMaxWaitMS: a.schedulerLowMaxWait(),
	}
	// 取值不合法的筛选项被忽略：看板的筛选项是固定的一组，手写的 URL 里写错一个不该让整个列表失败
	for _, v := range queryParams(q, "state") {
		if st := model.TaskState(v); st.Valid() {
			f.States = append(f.States, st)
		}
	}
	for _, v := range queryParams(q, "priority") {
		if p := model.TaskPriority(v); p.Valid() {
			f.Priorities = append(f.Priorities, p)
		}
	}
	f.AgentIDs = queryInt64s(q, "agentId")
	if isTrue(q.Get("needsAction")) {
		f.NeedsAction = true
	}
	for _, v := range queryParams(q, "waitReason") {
		if store.ValidWaitReason(v) {
			f.WaitReasons = append(f.WaitReasons, v)
		}
	}
	if len(f.WaitReasons) > 0 {
		f.NeedsAction = true
	}
	if v := strings.TrimSpace(q.Get("projectId")); v != "" {
		if pid, err := strconv.ParseInt(v, 10, 64); err == nil && pid > 0 {
			f.ProjectID = &pid
		}
	}
	if v := q.Get("page"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			f.Page = p
		}
	}
	if v := q.Get("pageSize"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			f.PageSize = p
		}
	}
	tasks, total, err := a.Store.ListTasks(r.Context(), f)
	if err != nil {
		fail(w, err)
		return
	}
	items := make([]*taskView, 0, len(tasks))
	ids := make([]int64, 0, len(tasks))
	for _, t := range tasks {
		items = append(items, a.taskViewBase(r.Context(), t))
		ids = append(ids, t.ID)
	}
	if states, err := a.Store.WorkerActionStates(r.Context(), ids); err == nil {
		for _, v := range items {
			if reason := states[v.ID]; reason != "" {
				v.WaitReason, v.NeedsAction = reason, true
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "page": f.Page, "pageSize": f.PageSize})
}

// getTask 处理 GET /api/tasks/{id}（contracts 1.4 节）。
func (a *API) getTask(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	t, err := a.Store.GetTask(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	runs, err := a.Store.ListRuns(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	events, err := a.Store.ListTaskEvents(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	n := DefaultTailLines
	if v := r.URL.Query().Get("tailLines"); v != "" {
		if parsed, err := strconv.Atoi(v); err == nil {
			n = parsed
		}
	}
	// 最近一次执行的输出。落库前已掩码（FR-137），这里再过一遍不改变内容，只是多一道保险。
	tail := ""
	if len(runs) > 0 {
		tail = model.MaskKeyInText(runs[len(runs)-1].OutputTail)
	}
	// 契约（contracts 1.4 节）里 runs 与 events 恒为数组。刚受理、尚未被执行的任务没有任何行，
	// 存储层此时返回 nil，直接序列化会变成 null；看板会读 runs.length 而整页崩溃，这里补成空数组。
	if runs == nil {
		runs = []*model.TaskRun{}
	}
	// 受管运行补执行轮次、代次与尝试（T510 契约第 3 节）；旧 agent 的运行没有 worker_runs 行，保持省略。
	for _, run := range runs {
		if wr, err := a.Store.GetWorkerRunTx(r.Context(), nil, run.RunID); err == nil && wr != nil {
			run.ExecutionRound, run.Generation, run.Attempt = wr.ExecutionRound, wr.Generation, wr.Attempt
		}
	}
	if events == nil {
		events = []model.TaskEvent{}
	}
	history, err := a.Store.AcceptanceHistory(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	var snap *model.ExecutionSnapshot
	if a.Scheduler != nil {
		snap, err = a.Scheduler.ExecutionSnapshot(r.Context(), id)
		if err != nil {
			fail(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, &taskDetailView{AcceptanceHistory: history,
		Execution:  snap,
		taskView:   a.taskView(r.Context(), t),
		UserPrompt: model.MaskKeyInText(t.UserPrompt),
		FullPrompt: model.MaskKeyInText(t.FullPrompt),
		Runs:       runs,
		Events:     events,
		OutputTail: tailLines(tail, n),
	})
}

// getTaskPrompt 处理 GET /api/tasks/{id}/prompt：实际发给 agent 的完整提示词，Key 已掩码（FR-130）。
func (a *API) getTaskPrompt(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	t, err := a.Store.GetTask(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": t.ID, "fullPrompt": model.MaskKeyInText(t.FullPrompt)})
}

// listTaskCwds 处理 GET /api/tasks/cwds（contracts 第 4 节）：最近 20 个使用过的工作目录。
// 不提供浏览目录树的接口（规格 FR-138）。
func (a *API) listTaskCwds(w http.ResponseWriter, r *http.Request) {
	cwds, err := a.Store.RecentCwds(r.Context(), 20, a.Clock.Now())
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": cwds})
}

// tailLines 取输出末尾的最后 n 行（上限 MaxTailLines）；n ≤ 0 时用默认值。末尾的换行不算一行。
func tailLines(s string, n int) string {
	if n <= 0 {
		n = DefaultTailLines
	}
	if n > MaxTailLines {
		n = MaxTailLines
	}
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// queryParams 取可重复的查询参数里的非空值。
func queryParams(q map[string][]string, key string) []string {
	var out []string
	for _, v := range q[key] {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// queryInt64s 取可重复的整数查询参数（大于 0 的才算）。
func queryInt64s(q map[string][]string, key string) []int64 {
	var out []int64
	for _, v := range q[key] {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			out = append(out, n)
		}
	}
	return out
}

func isTrue(v string) bool {
	return v == "1" || strings.EqualFold(v, "true") || v == "yes"
}
