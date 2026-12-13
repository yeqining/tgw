package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

// submitTo 在调度器里受理一个任务：prompt 同时是标题、完整提示词与找回假进程的键。
// 布局必须在调用之前设好（它决定进程的环境变量）。
func (ts *testSched) submitTo(prompt string, p *model.Project) *model.Task {
	ts.t.Helper()
	task, err := ts.sched.Submit(context.Background(), SubmitInput{
		Cwd: ts.workdir(), Priority: model.TaskMedium, AgentID: &ts.agentID, UserPrompt: prompt, FullPrompt: "full:" + prompt,
		NoSpec: true, ProjectID: nilIfZero(p),
	})
	if err != nil {
		ts.t.Fatalf("提交 %q 失败：%v", prompt, err)
	}
	ts.idsMu.Lock()
	ts.ids[prompt] = task.ID
	ts.idsMu.Unlock()
	return task
}

func nilIfZero(p *model.Project) *int64 {
	if p == nil {
		return nil
	}
	return &p.ID
}

// envValue 在环境变量列表里按名字取值（没有时返回空串与 false）。
func envValue(env []string, name string) (string, bool) {
	prefix := name + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return strings.TrimPrefix(kv, prefix), true
		}
	}
	return "", false
}

// TestProjectRunDirAndEnv 验证 FR-231：项目任务启动时建运行目录 .tmp/<uuid>/runs/<runId>/，
// 注入 TEMP/TMP 与四个 TGW_PROJECT_* 环境变量；无项目任务落在 _unassigned；
// 运行中的目录由 ActiveRunDirs 报告、进程退出后不再报告（供 .tmp 清理跳过，FR-225）。
func TestProjectRunDirAndEnv(t *testing.T) {
	ts := newTestSched(t)
	ts.setLayout(newTestLayout(t))
	ctx := context.Background()
	p, err := ts.st.CreateProject(ctx, store.ProjectInput{Name: "运行目录", Cwd: ts.workdir()})
	if err != nil {
		t.Fatal(err)
	}
	ts.Start()
	task := ts.submitTo("p-run", p)
	free := ts.submitTo("free-run", nil)
	ts.Drain()

	l := ts.layout()
	runID := ts.runID(task.ID)
	runDir := filepath.Join(l.TmpDir, p.UUID, "runs", runID)
	if st, err := os.Stat(runDir); err != nil || !st.IsDir() {
		t.Fatalf("应创建运行目录 %s：%v", runDir, err)
	}
	env := ts.log.env(0)
	for _, name := range []string{"TEMP", "TMP"} {
		if v, ok := envValue(env, name); !ok || v != runDir {
			t.Errorf("%s 应指向运行目录：ok=%v value=%q want=%q", name, ok, v, runDir)
		}
	}
	for name, want := range map[string]string{
		EnvProjectID:        fmt.Sprint(p.ID),
		EnvProjectMemoryDir: filepath.Join(l.MemoryDir, p.UUID),
		EnvProjectRAGDir:    filepath.Join(l.RAGDir, p.UUID),
		EnvProjectTmpDir:    filepath.Join(l.TmpDir, p.UUID),
	} {
		if v, ok := envValue(env, name); !ok || v != want {
			t.Errorf("%s 应为 %q：ok=%v value=%q", name, want, ok, v)
		}
	}
	// 无项目的任务：没有 TGW_PROJECT_ID，临时目录落在 _unassigned 下
	env2 := ts.log.env(1)
	if _, ok := envValue(env2, EnvProjectID); ok {
		t.Errorf("无项目任务不应注入 %s", EnvProjectID)
	}
	freeDir := filepath.Join(l.TmpDir, workspace.Unassigned, "runs", ts.runID(free.ID))
	if v, _ := envValue(env2, "TEMP"); v != freeDir {
		t.Errorf("无项目任务的 TEMP 应落在 _unassigned：%q", v)
	}

	// 运行中的目录被报告；进程退出后不再报告
	active := ts.sched.ActiveRunDirs()
	if !containsFold(active, runDir) || !containsFold(active, freeDir) {
		t.Errorf("运行中的目录应都在 ActiveRunDirs 里：got=%v", active)
	}
	ts.okExit("p-run")
	if active = ts.sched.ActiveRunDirs(); containsFold(active, runDir) {
		t.Errorf("进程退出后不应再报告它的运行目录：got=%v", active)
	}
}

// containsFold 报告 paths 里是否有与 want 相同的路径（Windows 下不区分大小写）。
func containsFold(paths []string, want string) bool {
	for _, p := range paths {
		if strings.EqualFold(filepath.Clean(p), filepath.Clean(want)) {
			return true
		}
	}
	return false
}

// memoryOf 读一个任务的记忆文件；没有时返回 os.ErrNotExist。
func memoryOf(ts *testSched, uuid string, id int64) (string, error) {
	return workspace.ReadTaskMemory(ts.layout(), uuid, fmt.Sprintf("task-%d.md", id))
}

// TestTerminalArchivesMemory 验证 FR-227、FR-228：任务到达终态时自动归档记忆并更新索引，
// 正文（含输出尾段）不含 Key 明文；取消与失败同样归档；回排队（等待自动重试）不是终态、不归档。
func TestTerminalArchivesMemory(t *testing.T) {
	ts := newTestSched(t)
	ts.setLayout(newTestLayout(t))
	ctx := context.Background()
	p, err := ts.st.CreateProject(ctx, store.ProjectInput{Name: "归档", Cwd: ts.workdir()})
	if err != nil {
		t.Fatal(err)
	}
	ts.Start()
	done := ts.submitTo("arch-done", p)
	ts.Drain()
	ts.proc("arch-done").say("用 Key sk-tgw-0123456789abcdef0123456789abcdef01234567 调了一下")
	ts.okExit("arch-done")

	names, err := workspace.ListTaskMemories(ts.layout(), p.UUID)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 1 || names[0] != fmt.Sprintf("task-%d.md", done.ID) {
		t.Fatalf("任务完成后应归档且只归档这一份：got=%v", names)
	}
	body, err := memoryOf(ts, p.UUID, done.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(body, "0123456789abcdef") {
		t.Errorf("记忆正文不得含 Key 明文（FR-228）：\n%s", body)
	}
	// 脱敏保留末 4 位、中间用省略号代替：明文的主体不得出现
	for _, want := range []string{fmt.Sprintf("# 任务 %d：arch-done", done.ID), "sk-tgw-…4567"} {
		if !strings.Contains(body, want) {
			t.Errorf("记忆正文应包含 %q：\n%s", want, body)
		}
	}
	idx, err := workspace.ReadMemoryIndex(ts.layout(), p.UUID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(idx, fmt.Sprintf("tasks/task-%d.md", done.ID)) || !strings.Contains(idx, "arch-done") {
		t.Errorf("MEMORY.md 应登记这条任务：\n%s", idx)
	}

	// 失败与取消也归档（FR-227 的三个终态）。第一次其他失败会先自动重试，要崩两次才转 failed。
	ts.submitTo("arch-fail", p)
	ts.Drain()
	ts.crashExit("arch-fail")
	ts.crashExit("arch-fail")
	ts.waitState("arch-fail", model.TaskFailed)
	if _, err = memoryOf(ts, p.UUID, ts.idOf("arch-fail")); err != nil {
		t.Errorf("失败的任务应有记忆文件：%v", err)
	}
	ts.submitTo("arch-cancel", p)
	ts.Drain()
	if _, err := ts.sched.Cancel(ctx, ts.idOf("arch-cancel")); err != nil {
		t.Fatal(err)
	}
	ts.settle()
	if body, err = memoryOf(ts, p.UUID, ts.idOf("arch-cancel")); err != nil || !strings.Contains(body, "cancelled") {
		t.Errorf("取消的任务应有记忆文件且状态为 cancelled：err=%v\n%s", err, body)
	}

	// 其他失败且还有自动重试机会 → 回排队（crashExit 之后自动重试的那次已启动）：不是终态，不归档
	ts.submitTo("arch-retry", p)
	ts.Drain()
	ts.crashExit("arch-retry")
	if got := ts.task(ts.idOf("arch-retry")); got.State != model.TaskRunning || got.AutoRetryCount == 0 {
		t.Fatalf("前置：第一次失败后应已自动重试：%s autoRetry=%d", got.State, got.AutoRetryCount)
	}
	if _, err = memoryOf(ts, p.UUID, ts.idOf("arch-retry")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("还没到终态（等待自动重试）不应归档：err=%v", err)
	}
	// 第二次失败转 failed：这是终态，归档，且状态行写的是 failed
	ts.crashExit("arch-retry")
	ts.waitState("arch-retry", model.TaskFailed)
	if body, err = memoryOf(ts, p.UUID, ts.idOf("arch-retry")); err != nil || !strings.Contains(body, "- 状态：failed") {
		t.Errorf("转失败后应归档且状态为 failed：err=%v\n%s", err, body)
	}
	// 归档的份数恰好是这四个终态任务（done、两个 failed、cancelled），没有多出来
	if names, _ := workspace.ListTaskMemories(ts.layout(), p.UUID); len(names) != 4 {
		t.Errorf("应恰好归档 4 个终态任务：got=%v", names)
	}
}

// TestSpecGenCallback 验证 FR-210：spec_gen 任务成功后规范会话进入 reviewing、记录规范文件与会话标识；
// 失败或取消后标记 failed 并带原因；修订（FR-212）只认规范会话自己记录的目录。
func TestSpecGenCallback(t *testing.T) {
	ts := newTestSched(t)
	ts.setLayout(newTestLayout(t))
	ctx := context.Background()
	projDir := ts.workdir()
	p, err := ts.st.CreateProject(ctx, store.ProjectInput{Name: "规范回调", Cwd: projDir})
	if err != nil {
		t.Fatal(err)
	}
	sp, err := ts.st.CreateSpec(ctx, store.SpecInput{ProjectID: p.ID, Title: "登录页", Requirement: "做一个登录页"})
	if err != nil {
		t.Fatal(err)
	}
	// 提交一个规范任务并把它登记为该规范会话的当前任务（接口层发起生成/修订时做的事）
	submitSpec := func(prompt string, kind model.TaskKind) *model.Task {
		ts.t.Helper()
		task, err := ts.sched.Submit(ctx, SubmitInput{Cwd: projDir, Priority: model.TaskHigh, AgentID: &ts.agentID,
			UserPrompt: prompt, FullPrompt: "full:" + prompt, NoSpec: true, ProjectID: &p.ID, TaskKind: kind})
		if err != nil {
			ts.t.Fatalf("提交 %q 失败：%v", prompt, err)
		}
		// 这里不经事件循环直接写库：任务刚受理、还没被启动，调度器读的是另一张表里的任务状态
		var setErr error
		if kind == model.TaskKindSpecRevise {
			setErr = ts.st.SetSpecRevising(ctx, sp.ID, "", &task.ID)
		} else {
			setErr = ts.st.SetSpecGenerating(ctx, sp.ID, "", &task.ID)
		}
		if setErr != nil {
			ts.t.Fatalf("登记规范会话 %d 的任务失败：%v", sp.ID, setErr)
		}
		ts.idsMu.Lock()
		ts.ids[prompt] = task.ID
		ts.idsMu.Unlock()
		return task
	}
	ts.Start()

	// 失败：其他失败先用掉自动重试，再失败才转 failed；规范会话随之标记 failed，原因带输出末尾。
	// crashExit 内部会再跑一轮调度：回排队后自动重试的那次执行已经启动，直接让它再崩一次。
	submitSpec("spec-fail", model.TaskKindSpecGen)
	ts.Drain()
	ts.proc("spec-fail").sayErr("disk full")
	ts.crashExit("spec-fail")
	if got, _ := ts.st.GetSpec(ctx, sp.ID); got.Status != model.SpecGenerating {
		t.Fatalf("回排队（还会自动重试）时不应标记规范会话失败：%s", got.Status)
	}
	if got := ts.task(ts.idOf("spec-fail")); got.State != model.TaskRunning || got.AutoRetryCount == 0 {
		t.Fatalf("前置：自动重试的那次执行应已启动：%s autoRetry=%d", got.State, got.AutoRetryCount)
	}
	ts.proc("spec-fail").sayErr("disk full again")
	ts.crashExit("spec-fail")
	ts.waitState("spec-fail", model.TaskFailed)
	got, err := ts.st.GetSpec(ctx, sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != model.SpecFailed || got.FailureReason == nil || !strings.Contains(*got.FailureReason, "disk full again") {
		t.Errorf("生成失败后规范会话应为 failed 且原因带输出末尾：status=%s reason=%v", got.Status, got.FailureReason)
	}

	// 成功：任务启动后 agent 才写 spec.md，会话进入 reviewing 并记录文件、会话标识与任务编号
	ok := submitSpec("spec-ok", model.TaskKindSpecGen)
	ts.Drain()
	if ts.task(ok.ID).State != model.TaskRunning {
		t.Fatalf("前置：生成任务应已启动：%s", ts.task(ok.ID).State)
	}
	specPath := writeSpec(t, projDir, "specs/001-login/spec.md")
	ts.okExit("spec-ok")
	ts.waitState("spec-ok", model.TaskDone)
	got, err = ts.st.GetSpec(ctx, sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != model.SpecReviewing || got.FailureReason != nil {
		t.Errorf("生成成功后应进入 reviewing：status=%s reason=%v", got.Status, got.FailureReason)
	}
	if filepath.Clean(got.SpecPath) != filepath.Clean(specPath) || got.SpecDir != "specs/001-login" {
		t.Errorf("应记录这次写出的规范文件：%q dir=%q", got.SpecPath, got.SpecDir)
	}
	if got.SessionID == nil || *got.SessionID != "sess-spec-ok" {
		t.Errorf("应记录这次执行的会话标识：%v", got.SessionID)
	}
	if got.GenTaskID == nil || *got.GenTaskID != ok.ID {
		t.Errorf("gen_task_id 应指向这次成功的任务：%v", got.GenTaskID)
	}

	// 修订：项目里另有一份编号更大的规范，但修订只认会话自己记录的目录
	writeSpec(t, projDir, "specs/002-search/spec.md")
	rev := submitSpec("spec-revise", model.TaskKindSpecRevise)
	ts.Drain()
	// 修订只改自己目录下的文件：这里重写 001-login 的 spec.md（内容不变，文件被重新写过）
	writeSpec(t, projDir, "specs/001-login/spec.md")
	ts.okExit("spec-revise")
	ts.waitState("spec-revise", model.TaskDone)
	got, err = ts.st.GetSpec(ctx, sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != model.SpecReviewing || got.SpecDir != "specs/001-login" || got.GenTaskID == nil || *got.GenTaskID != rev.ID {
		t.Errorf("修订完成后应回到 reviewing 且仍指向原目录：status=%s dir=%q task=%v", got.Status, got.SpecDir, got.GenTaskID)
	}

	// 取消：规范会话不能永远停在 generating
	submitSpec("spec-cancel", model.TaskKindSpecGen)
	ts.Drain()
	if _, err := ts.sched.Cancel(ctx, ts.idOf("spec-cancel")); err != nil {
		t.Fatal(err)
	}
	ts.settle()
	if got, _ := ts.st.GetSpec(ctx, sp.ID); got.Status != model.SpecFailed {
		t.Errorf("取消后规范会话应标记 failed：%s", got.Status)
	}

	// 规范任务是内部任务，不进项目记忆（FR-227 只归档普通任务）
	if names, _ := workspace.ListTaskMemories(ts.layout(), p.UUID); len(names) != 0 {
		t.Errorf("规范生成/修订任务不应归档为任务记忆：%v", names)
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
