package scheduler

import (
	"context"
	"strings"
	"testing"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workspace"
)

// 本文件验证 v0.3 调度器的项目扩展（specs/003-project-workspace tasks.md T213）：
// 项目并发上限、按项目继承配置并注入记忆/知识库/附件、运行临时目录与环境变量、终态记忆归档与规范回调。

func withProject(p int64) func(*model.Task) { return func(t *model.Task) { t.ProjectID = &p } }

// TestPickProjectMaxConcurrent 验证项目并发上限（FR-205；SC-201）：同一项目的执行数达到上限后，
// 该项目的其余任务暂不启动；别的项目互不阻塞；没有项目的任务不受这条约束。
func TestPickProjectMaxConcurrent(t *testing.T) {
	running := map[int64]int{}
	s := slot(10, func(s *Slot) {
		s.RunningByProject = running
		s.MaxOfProject = func(id int64) int { return map[int64]int{1: 1, 2: 2}[id] }
	})
	queued := []*model.Task{
		task(1, model.TaskHigh, 1, withProject(1)),
		task(2, model.TaskHigh, 2, withProject(1)),
		task(3, model.TaskHigh, 3, withProject(2)),
		task(4, model.TaskHigh, 4, withProject(2)),
		task(5, model.TaskHigh, 5, withProject(2)),
		task(6, model.TaskHigh, 6),
	}
	got := ids(Pick(queued, s, 100, 0))
	// 项目 1 上限 1：只启动第一条；项目 2 上限 2：启动两条；无项目的不受限
	if want := []int64{1, 3, 4, 6}; !eq(got, want) {
		t.Errorf("项目并发上限不符：got=%v want=%v", got, want)
	}
	// 已有一个项目 1 的任务在跑：它的排队任务全部等着
	s2 := slot(10, func(s *Slot) {
		s.RunningByProject = map[int64]int{1: 1}
		s.MaxOfProject = func(id int64) int { return 1 }
	})
	got = ids(Pick([]*model.Task{task(1, model.TaskHigh, 1, withProject(1)), task(2, model.TaskHigh, 2, withProject(2))}, s2, 100, 0))
	if want := []int64{2}; !eq(got, want) {
		t.Errorf("已达上限的项目不应再启动，别的项目照常：got=%v want=%v", got, want)
	}
	// 本轮之内也不能超过：上限 1 时两条同项目任务只能启动一条
	got = ids(Pick([]*model.Task{task(1, model.TaskHigh, 1, withProject(9)), task(2, model.TaskHigh, 2, withProject(9))}, s2, 100, 0))
	if want := []int64{1}; !eq(got, want) {
		t.Errorf("同一轮内也应遵守项目上限：got=%v want=%v", got, want)
	}
}

// TestProjectSerialEndToEnd 验证 SC-201 的端到端行为：同一项目（上限 1）同时提交 3 个任务，
// 任意时刻至多 1 个在执行，前一个完成后下一个自动启动；别的项目不被阻塞。
func TestProjectSerialEndToEnd(t *testing.T) {
	ts := newTestSched(t)
	ctx := context.Background()
	pA, err := ts.st.CreateProject(ctx, store.ProjectInput{Name: "A", Cwd: ts.workdir()})
	if err != nil {
		t.Fatal(err)
	}
	pB, err := ts.st.CreateProject(ctx, store.ProjectInput{Name: "B", Cwd: ts.workdir()})
	if err != nil {
		t.Fatal(err)
	}
	sub := func(name string, p *model.Project) *model.Task {
		ts.t.Helper()
		task, err := ts.sched.Submit(ctx, SubmitInput{Cwd: ts.workdir(), Priority: model.TaskMedium, AgentID: &ts.agentID,
			UserPrompt: name, FullPrompt: "full:" + name, NoSpec: true, ProjectID: &p.ID})
		if err != nil {
			ts.t.Fatalf("提交 %s 失败：%v", name, err)
		}
		ts.idsMu.Lock()
		ts.ids[name] = task.ID
		ts.idsMu.Unlock()
		return task
	}
	// Submit 经事件队列递交、要等循环回执：调度器必须先启动
	ts.Start()
	a1 := sub("a1", pA)
	a2 := sub("a2", pA)
	a3 := sub("a3", pA)
	b1 := sub("b1", pB)
	ts.Drain()

	running := func() int {
		n := 0
		for _, id := range []int64{a1.ID, a2.ID, a3.ID} {
			if ts.task(id).State == model.TaskRunning {
				n++
			}
		}
		return n
	}
	if running() != 1 || ts.task(b1.ID).State != model.TaskRunning {
		t.Fatalf("项目 A 应只启动 1 个、项目 B 应启动 1 个：a1=%s a2=%s a3=%s b1=%s",
			ts.task(a1.ID).State, ts.task(a2.ID).State, ts.task(a3.ID).State, ts.task(b1.ID).State)
	}
	ts.okExit("a1")
	ts.okExit("b1")
	if n := running(); n != 1 {
		t.Fatalf("a1 完成后项目 A 应恰好启动下一个：running=%d a2=%s a3=%s", n, ts.task(a2.ID).State, ts.task(a3.ID).State)
	}
	if ts.task(a2.ID).State != model.TaskRunning {
		t.Errorf("应按提交顺序启动 a2：%s", ts.task(a2.ID).State)
	}
	ts.okExit("a2")
	if ts.task(a3.ID).State != model.TaskRunning {
		t.Errorf("a2 完成后应启动 a3：%s", ts.task(a3.ID).State)
	}
	ts.okExit("a3")
	for _, id := range []int64{a1.ID, a2.ID, a3.ID, b1.ID} {
		if st := ts.task(id).State; st != model.TaskDone {
			t.Errorf("任务 %d 应完成，得到 %s", id, st)
		}
	}
}

// TestPrepareSubmitInheritsProject 验证按项目提交任务时的继承（FR-204）：未显式给出的 cwd、agent、优先级
// 取项目配置；并自动附加记忆摘要与工作区目录指引（FR-230）。
func TestPrepareSubmitInheritsProject(t *testing.T) {
	ts := newTestSched(t)
	ts.setLayout(newTestLayout(t))
	ctx := context.Background()
	projDir := ts.workdir()
	high := model.TaskHigh
	p, err := ts.st.CreateProject(ctx, store.ProjectInput{Name: "继承", Cwd: projDir, Priority: high,
		DefaultPrompt: "提交前跑一遍测试", DefaultAgentID: &ts.agentID})
	if err != nil {
		t.Fatal(err)
	}
	// 写一条长期记忆
	if err := workspace.WriteMemoryIndex(ts.layout(), p.UUID, "# 项目记忆\n\n- 构建命令是 go build ./...\n"); err != nil {
		t.Fatal(err)
	}
	in, err := ts.sched.PrepareSubmit(ctx, store.TaskInput{ProjectID: &p.ID, UserPrompt: "加一个接口", NoSpec: true})
	if err != nil {
		t.Fatalf("受理失败：%v", err)
	}
	if in.Cwd != projDir {
		t.Errorf("cwd 应继承项目目录：%s", in.Cwd)
	}
	if in.AgentID == nil || *in.AgentID != ts.agentID {
		t.Errorf("agent 应继承项目配置：%v", in.AgentID)
	}
	if in.Priority != model.TaskHigh {
		t.Errorf("优先级应继承项目配置：%s", in.Priority)
	}
	for _, want := range []string{"加一个接口", "提交前跑一遍测试", "构建命令是 go build", "TGW_PROJECT_MEMORY_DIR",
		"TGW_PROJECT_RAG_DIR", "TGW_PROJECT_TMP_DIR", ts.layout().MemoryDir} {
		if !strings.Contains(in.FullPrompt, want) {
			t.Errorf("完整提示词应包含 %q：\n%s", want, in.FullPrompt)
		}
	}
	// 显式给出的值不被项目配置覆盖
	low := model.TaskLow
	other := ts.workdir()
	in2, err := ts.sched.PrepareSubmit(ctx, store.TaskInput{ProjectID: &p.ID, UserPrompt: "x", NoSpec: true, Priority: low, Cwd: other})
	if err != nil {
		t.Fatal(err)
	}
	if in2.Priority != model.TaskLow || in2.Cwd != other {
		t.Errorf("显式给出的优先级与目录应保留：prio=%s cwd=%s", in2.Priority, in2.Cwd)
	}
	// 没有项目、也没有记忆：提示词与 v0.2 完全一致，不多出任何段落
	in3, err := ts.sched.PrepareSubmit(ctx, store.TaskInput{UserPrompt: "普通任务", NoSpec: true, Cwd: ts.workdir(), AgentID: &ts.agentID})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(in3.FullPrompt, "TGW_PROJECT_") || strings.Contains(in3.FullPrompt, "项目记忆") {
		t.Errorf("无项目任务的提示词不应带项目段落（FR-236 兼容）：\n%s", in3.FullPrompt)
	}
	// 不存在的项目
	bad := int64(9999)
	if _, err := ts.sched.PrepareSubmit(ctx, store.TaskInput{ProjectID: &bad, UserPrompt: "x", NoSpec: true}); err == nil {
		t.Errorf("不存在的项目应被拒绝")
	}
}

// newTestLayout 给夹具建一个独立的工作区布局（兼容模式：库仍在夹具自己的临时目录下）。
func newTestLayout(t *testing.T) *workspace.Layout {
	t.Helper()
	l, err := workspace.ResolveWithBase(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return l
}
