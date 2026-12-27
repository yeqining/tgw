package store

// T510 的存储层用例：迁移 018、待办筛选、事件游标与前缀清理、会话留存保护与同步。

import (
	"context"
	"errors"
	"testing"

	"tgw/internal/model"
)

func newWorkerStoreTask(t *testing.T, s *Store, prompt string) *model.Task {
	t.Helper()
	ctx := context.Background()
	wd := t.TempDir()
	task, err := s.CreateTask(ctx, &TaskInput{Cwd: wd, UserPrompt: prompt, FullPrompt: prompt, NoSpec: true})
	if err != nil {
		t.Fatalf("创建任务失败：%v", err)
	}
	return task
}

func TestMigration018WorkerSessionRetention(t *testing.T) {
	s, clock, _ := newTestStore(t)
	ctx := context.Background()
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = '018_worker_session_retention'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("迁移 018 应已登记：%d %v", n, err)
	}
	// worker_bindings.active_lower_bound_ms 可空、默认 NULL。
	task := newWorkerStoreTask(t, s, "迁移 018")
	if _, err := s.db.ExecContext(ctx, `INSERT INTO worker_bindings (task_id, execution_round, created_at, updated_at) VALUES (?, 1, ?, ?)`,
		task.ID, clock.Now(), clock.Now()); err != nil {
		t.Fatal(err)
	}
	b, err := s.GetWorkerBindingTx(ctx, nil, task.ID, 1)
	if err != nil || b == nil || b.ActiveLowerBoundMs != nil {
		t.Fatalf("新绑定的活动下界应为空：%+v %v", b, err)
	}
	ms := int64(4200)
	if err := s.SetWorkerActiveLowerBoundTx(ctx, nil, task.ID, 1, &ms); err != nil {
		t.Fatal(err)
	}
	if b, _ = s.GetWorkerBindingTx(ctx, nil, task.ID, 1); b == nil || b.ActiveLowerBoundMs == nil || *b.ActiveLowerBoundMs != 4200 {
		t.Fatalf("保存的活动下界不对：%+v", b)
	}
	if err := s.SetWorkerActiveLowerBoundTx(ctx, nil, task.ID, 1, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ = s.GetWorkerBindingTx(ctx, nil, task.ID, 1); b == nil || b.ActiveLowerBoundMs != nil {
		t.Fatalf("清除的活动下界应为空：%+v", b)
	}
	// worker_sessions 默认值与主键。
	ws := &model.WorkerSession{AgentID: 1, ScopeID: "task-9001", State: model.WorkerSessionRetained, ReleasedAt: 123}
	if err := s.SaveWorkerSessionTx(ctx, nil, ws); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetWorkerSessionTx(ctx, nil, 1, "task-9001")
	if err != nil || got == nil || got.State != model.WorkerSessionRetained || got.ReleasedAt != 123 || got.UpdatedAt == 0 {
		t.Fatalf("会话留存行不对：%+v %v", got, err)
	}
}

func TestTaskFilterNeedsAction(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	mk := func(prompt string, reason string, paused bool) *model.Task {
		task := newWorkerStoreTask(t, s, prompt)
		if _, err := s.WorkerTaskTx(ctx, nil, task.ID); err != nil {
			t.Fatal(err)
		}
		if paused {
			if _, err := s.TransitionTx(ctx, nil, task.ID, model.TaskPaused, "手动暂停", model.SourceUser); err != nil {
				t.Fatal(err)
			}
		}
		if reason != "" {
			if err := s.SetWorkerWaitTx(ctx, nil, task.ID, nil, reason); err != nil {
				t.Fatal(err)
			}
		}
		return task
	}
	approval := mk("等待批准", model.WaitApproval, true)
	question := mk("等待回答", model.WaitQuestion, true)
	reconcile := mk("等待核对", model.WaitReconcile, true)
	safety := mk("等待安全", model.WaitSafety, true)
	budgetPaused := mk("等待追加预算", model.WaitBudget, true)
	plainPaused := mk("普通暂停", "", true)
	budgetQueued := mk("排队中的预算等待", model.WaitBudget, false)
	_ = mk("无等待", "", false)

	list := func(f TaskFilter) ([]*model.Task, int) {
		t.Helper()
		tasks, total, err := s.ListTasks(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		return tasks, total
	}
	ids := func(tasks []*model.Task) []int64 {
		out := make([]int64, 0, len(tasks))
		for _, t := range tasks {
			out = append(out, t.ID)
		}
		return out
	}
	tasks, total := list(TaskFilter{NeedsAction: true})
	wantAction := map[int64]bool{approval.ID: true, question.ID: true, reconcile.ID: true, safety.ID: true, budgetPaused.ID: true}
	if total != 5 || len(ids(tasks)) != 5 {
		t.Fatalf("needsAction 应只返回五种细因的暂停任务：%v total=%d", ids(tasks), total)
	}
	for _, id := range ids(tasks) {
		if !wantAction[id] {
			t.Fatalf("needsAction 混入了非待办任务 #%d：%v", id, ids(tasks))
		}
	}
	tasks, total = list(TaskFilter{NeedsAction: true, WaitReasons: []string{model.WaitApproval}})
	if total != 1 || tasks[0].ID != approval.ID {
		t.Fatalf("waitReason=approval 应只返回待批准：%v total=%d", ids(tasks), total)
	}
	tasks, total = list(TaskFilter{NeedsAction: true, WaitReasons: []string{model.WaitQuestion, model.WaitReconcile}})
	if total != 2 || len(tasks) != 2 {
		t.Fatalf("多个 waitReason 取并集：%v total=%d", ids(tasks), total)
	}
	tasks, total = list(TaskFilter{NeedsAction: true, WaitReasons: []string{model.WaitReconcile, model.WaitSafety, model.WaitBudget}})
	if total != 3 || len(tasks) != 3 {
		t.Fatalf("待核对三因并集不对：%v total=%d", ids(tasks), total)
	}
	// 与状态、分页取交集：总数是筛选后的数，页内正确。
	tasks, total = list(TaskFilter{NeedsAction: true, States: []model.TaskState{model.TaskPaused}, Page: 2, PageSize: 1})
	if total != 5 || len(tasks) != 1 {
		t.Fatalf("筛选后分页不对：%v total=%d", ids(tasks), total)
	}
	if tasks, total = list(TaskFilter{WaitReasons: []string{model.WaitBudget}}); total != 1 || tasks[0].ID != budgetPaused.ID {
		t.Fatalf("waitReason=budget 应只返回暂停的预算待办（排队中的不算）：%v total=%d", ids(tasks), total)
	}
	// 普通暂停、无等待的都不算；needsAction=false 不限制全部 8 条。
	if tasks, total = list(TaskFilter{NeedsAction: false}); total != 8 || len(tasks) != 8 {
		t.Fatalf("needsAction=false 不筛选：%d %d", len(tasks), total)
	}
	if plainPaused.ID == 0 || budgetQueued.ID == 0 {
		t.Fatal("夹具异常")
	}
	// WorkerActionState / States 与筛选一致。
	states, err := s.WorkerActionStates(ctx, []int64{approval.ID, question.ID, reconcile.ID, safety.ID, budgetPaused.ID, plainPaused.ID, budgetQueued.ID})
	if err != nil || len(states) != 5 || states[approval.ID] != model.WaitApproval || states[question.ID] != model.WaitQuestion ||
		states[reconcile.ID] != model.WaitReconcile || states[safety.ID] != model.WaitSafety || states[budgetPaused.ID] != model.WaitBudget {
		t.Fatalf("批量待办细因不对：%v %v", states, err)
	}
	if reason, err := s.WorkerActionState(ctx, plainPaused.ID); err != nil || reason != "" {
		t.Fatalf("普通暂停不应有等待细因：%q %v", reason, err)
	}
}

func TestWorkerEventsPageCursor(t *testing.T) {
	s, clock, _ := newTestStore(t)
	ctx := context.Background()
	task := newWorkerStoreTask(t, s, "事件分页")
	if _, err := s.WorkerTaskTx(ctx, nil, task.ID); err != nil {
		t.Fatal(err)
	}
	base := clock.Now()
	for i := 1; i <= 5; i++ {
		if _, err := s.AppendWorkerEventTx(ctx, nil, &model.WorkerEvent{
			TaskID: task.ID, Kind: model.WorkerEventProgress, Summary: "进度", At: base + int64(i),
		}); err != nil {
			t.Fatal(err)
		}
	}
	items, next, more, err := s.WorkerEventsPage(ctx, task.ID, 0, 2)
	if err != nil || len(items) != 2 || items[0].Seq != 1 || items[1].Seq != 2 || next != 2 || !more {
		t.Fatalf("第一页不对：%+v next=%d more=%v err=%v", items, next, more, err)
	}
	items, next, more, err = s.WorkerEventsPage(ctx, task.ID, 2, 2)
	if err != nil || len(items) != 2 || items[0].Seq != 3 || items[1].Seq != 4 || next != 4 || !more {
		t.Fatalf("第二页不对：%+v next=%d more=%v err=%v", items, next, more, err)
	}
	items, next, more, err = s.WorkerEventsPage(ctx, task.ID, 4, 10)
	if err != nil || len(items) != 1 || items[0].Seq != 5 || next != 5 || more {
		t.Fatalf("最后一页不对：%+v next=%d more=%v err=%v", items, next, more, err)
	}
	items, next, more, err = s.WorkerEventsPage(ctx, task.ID, 5, 10)
	if err != nil || len(items) != 0 || next != 5 || more {
		t.Fatalf("空页应返回传入的 after：%+v next=%d more=%v err=%v", items, next, more, err)
	}
	if _, _, _, err = s.WorkerEventsPage(ctx, task.ID, 6, 10); !errors.Is(err, ErrCursorExpired) {
		t.Fatalf("超过高水位应 cursor_expired：%v", err)
	}
	// 清到 2 之后：after=1 过期，after=2 可读，after=0 也过期。
	if _, err := s.db.ExecContext(ctx, `UPDATE worker_tasks SET min_after = 2 WHERE task_id = ?`, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = s.WorkerEventsPage(ctx, task.ID, 1, 10); !errors.Is(err, ErrCursorExpired) {
		t.Fatalf("早于 minAfter 应 cursor_expired：%v", err)
	}
	if items, _, _, err = s.WorkerEventsPage(ctx, task.ID, 2, 10); err != nil || len(items) != 3 || items[0].Seq != 3 {
		t.Fatalf("从 minAfter 应读到 3 起：%+v %v", items, err)
	}
}

func TestPurgeWorkerEventsPrefixAndLowerBound(t *testing.T) {
	s, clock, _ := newTestStore(t)
	ctx := context.Background()
	task := newWorkerStoreTask(t, s, "前缀清理")
	if _, err := s.WorkerTaskTx(ctx, nil, task.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SetWorkerWaitTx(ctx, nil, task.ID, nil, model.WaitReconcile); err != nil {
		t.Fatal(err)
	}
	now := clock.Now()
	old := now - 5000
	// 旧前缀：seq 1 普通、seq 2 带活动下界的 stop；seq 3 未过期。
	for i, ev := range []*model.WorkerEvent{
		{TaskID: task.ID, Kind: model.WorkerEventProgress, Summary: "旧进度", At: old},
		{TaskID: task.ID, Kind: model.WorkerEventStop, Summary: "待核对", At: old + 1,
			Refs: `{"waitReason":"reconcile","activeLowerBoundMs":4200}`},
		{TaskID: task.ID, Kind: model.WorkerEventProgress, Summary: "新进度", At: now - 10},
		{TaskID: task.ID, Kind: model.WorkerEventProgress, Summary: "新进度 2", At: now - 5},
	} {
		if _, err := s.AppendWorkerEventTx(ctx, nil, ev); err != nil {
			t.Fatalf("第 %d 条事件：%v", i+1, err)
		}
	}
	deleted, err := s.PurgeWorkerEvents(ctx, now, 1000)
	if err != nil || deleted != 2 {
		t.Fatalf("应只删除超过保留期的连续前缀 2 条：%d %v", deleted, err)
	}
	wt, err := s.GetWorkerTaskTx(ctx, nil, task.ID)
	if err != nil || wt == nil || wt.MinAfter != 2 || wt.LastSeq != 4 {
		t.Fatalf("清理后 min_after 应为 2、last_seq 仍为 4：%+v %v", wt, err)
	}
	b, err := s.GetWorkerBindingTx(ctx, nil, task.ID, 1)
	if err != nil || b == nil || b.ActiveLowerBoundMs == nil || *b.ActiveLowerBoundMs != 4200 {
		t.Fatalf("旧事件里的下界应转存到绑定：%+v %v", b, err)
	}
	items, _, _, err := s.WorkerEventsPage(ctx, task.ID, 2, 10)
	if err != nil || len(items) != 2 || items[0].Seq != 3 {
		t.Fatalf("未过期的后缀应保留：%+v %v", items, err)
	}
	// 清空后的下一次追加仍按 last_seq + 1，不重置序号。
	seq, err := s.AppendWorkerEventTx(ctx, nil, &model.WorkerEvent{TaskID: task.ID, Kind: model.WorkerEventProgress, Summary: "继续"})
	if err != nil || seq != 5 {
		t.Fatalf("清理后追加序号应继续递增：%d %v", seq, err)
	}
}

func TestWorkerSessionProtectionAndRetention(t *testing.T) {
	s, clock, _ := newTestStore(t)
	ctx := context.Background()
	g, err := s.CreateGroup(ctx, GroupInput{ModelName: "m"})
	if err != nil {
		t.Fatal(err)
	}
	ag, err := s.CreateAgent(ctx, AgentInput{Kind: model.KindOpenWorker, Name: "ow", ExePath: "h.exe"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.EnableAgent(ctx, ag.ID, EnableAgentInput{AckUnattended: true, MainGroupID: g.ID, BaseURL: "http://127.0.0.1:8787"}); err != nil {
		t.Fatal(err)
	}
	task := newWorkerStoreTask(t, s, "会话留存")
	if _, err := s.WorkerTaskTx(ctx, nil, task.ID); err != nil {
		t.Fatal(err)
	}
	scope := "task-" + itoa(task.ID)
	has := true
	sid := "sess-1"
	if _, err := s.UpdateWorkerBindingTx(ctx, nil, task.ID, 1, WorkerBindingPatch{
		AgentID: &ag.ID, ScopeID: &scope, SessionID: &sid, HasSession: &has,
	}); err != nil {
		t.Fatal(err)
	}
	now := clock.Now()
	prot, reason, sess, err := s.SyncWorkerSessionTx(ctx, nil, ag.ID, scope, now)
	if err != nil || !prot || sess == nil || sess.State != model.WorkerSessionActive || reason == "" {
		t.Fatalf("未终结的任务应受保护：%v %q %+v %v", prot, reason, sess, err)
	}
	// 终结后解除保护并记下释放时刻。
	if _, err := s.db.ExecContext(ctx, `UPDATE tasks SET state = 'done' WHERE id = ?`, task.ID); err != nil {
		t.Fatal(err)
	}
	prot, _, sess, err = s.SyncWorkerSessionTx(ctx, nil, ag.ID, scope, now+100)
	if err != nil || prot || sess == nil || sess.State != model.WorkerSessionRetained || sess.ReleasedAt != now+100 {
		t.Fatalf("终结后应记 retained 与 released_at：%v %+v %v", prot, sess, err)
	}
	// 验收未结仍受保护，且 released_at 清零。
	if _, err := s.db.ExecContext(ctx, `INSERT INTO task_acceptance (task_id, status, version, snapshot, checks) VALUES (?, 'reviewing', 1, '{}', '[]')`, task.ID); err != nil {
		t.Fatal(err)
	}
	prot, reason, sess, err = s.SyncWorkerSessionTx(ctx, nil, ag.ID, scope, now+200)
	if err != nil || !prot || sess.State != model.WorkerSessionActive || sess.ReleasedAt != 0 || reason == "" {
		t.Fatalf("验收未结应重新受保护：%v %q %+v %v", prot, reason, sess, err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE task_acceptance SET status = 'passed' WHERE task_id = ?`, task.ID); err != nil {
		t.Fatal(err)
	}
	prot, _, sess, err = s.SyncWorkerSessionTx(ctx, nil, ag.ID, scope, now+300)
	if err != nil || prot || sess.State != model.WorkerSessionRetained || sess.ReleasedAt != now+300 {
		t.Fatalf("验收通过后解除保护：%v %+v %v", prot, sess, err)
	}
}

func TestSpecSharedSessionProtection(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	wd := t.TempDir()
	proj, err := s.CreateProject(ctx, ProjectInput{Name: "规范项目", Cwd: wd})
	if err != nil {
		t.Fatal(err)
	}
	sp, err := s.CreateSpec(ctx, SpecInput{ProjectID: proj.ID, Title: "特性", Requirement: "需求"})
	if err != nil {
		t.Fatal(err)
	}
	g, err := s.CreateGroup(ctx, GroupInput{ModelName: "m"})
	if err != nil {
		t.Fatal(err)
	}
	ag, err := s.CreateAgent(ctx, AgentInput{Kind: model.KindOpenWorker, Name: "ow", ExePath: "h.exe"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.EnableAgent(ctx, ag.ID, EnableAgentInput{AckUnattended: true, MainGroupID: g.ID, BaseURL: "http://127.0.0.1:8787"}); err != nil {
		t.Fatal(err)
	}
	scope := "spec-" + itoa(proj.ID) + "-" + itoa(sp.ID) + "-" + itoa(ag.ID)
	task, err := s.CreateTask(ctx, &TaskInput{
		Cwd: wd, AgentID: &ag.ID, UserPrompt: "规范生成", FullPrompt: "规范生成", NoSpec: true,
		ProjectID: &proj.ID, SpecSessionID: &sp.ID, TaskKind: model.TaskKindSpecGen,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.WorkerTaskTx(ctx, nil, task.ID); err != nil {
		t.Fatal(err)
	}
	has := true
	sid := "sess-spec"
	if _, err := s.UpdateWorkerBindingTx(ctx, nil, task.ID, 1, WorkerBindingPatch{
		AgentID: &ag.ID, ScopeID: &scope, SessionID: &sid, HasSession: &has,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE tasks SET state = 'done' WHERE id = ?`, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE project_specs SET status = 'confirmed', spec_dir = 'specs/001' WHERE id = ?`, sp.ID); err != nil {
		t.Fatal(err)
	}
	prot, reason, err := s.WorkerSessionProtected(ctx, nil, ag.ID, scope)
	if err != nil || !prot || reason == "" {
		t.Fatalf("规范仍可修订时共享会话应受保护：%v %q %v", prot, reason, err)
	}
	// 规范删掉（项目删除会级联）后解除保护。
	if _, err := s.db.ExecContext(ctx, `DELETE FROM project_specs WHERE id = ?`, sp.ID); err != nil {
		t.Fatal(err)
	}
	prot, reason, err = s.WorkerSessionProtected(ctx, nil, ag.ID, scope)
	if err != nil || prot {
		t.Fatalf("规范不存在后应解除保护：%v %q %v（scope=%s）", prot, reason, err, scope)
	}
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	var buf [24]byte
	i := len(buf)
	neg := v < 0
	if neg {
		v = -v
	}
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// TestWorkerEventsPurgeBoundary41：清理到 41 后，after=40 过期、after=41 从 42 开始；清空后再追加序号仍递增。
func TestWorkerEventsPurgeBoundary41(t *testing.T) {
	s, clock, _ := newTestStore(t)
	ctx := context.Background()
	task := newWorkerStoreTask(t, s, "事件清理边界")
	if _, err := s.WorkerTaskTx(ctx, nil, task.ID); err != nil {
		t.Fatal(err)
	}
	now := clock.Now()
	for i := 1; i <= 41; i++ {
		if _, err := s.AppendWorkerEventTx(ctx, nil, &model.WorkerEvent{
			TaskID: task.ID, Kind: model.WorkerEventProgress, Summary: "旧进度", At: now - 5000 + int64(i),
		}); err != nil {
			t.Fatalf("第 %d 条事件：%v", i, err)
		}
	}
	for i := 42; i <= 43; i++ {
		if _, err := s.AppendWorkerEventTx(ctx, nil, &model.WorkerEvent{
			TaskID: task.ID, Kind: model.WorkerEventProgress, Summary: "新进度", At: now - 10 + int64(i),
		}); err != nil {
			t.Fatalf("第 %d 条事件：%v", i, err)
		}
	}
	deleted, err := s.PurgeWorkerEvents(ctx, now, 1000)
	if err != nil || deleted != 41 {
		t.Fatalf("应清理连续前缀 41 条：%d %v", deleted, err)
	}
	wt, err := s.GetWorkerTaskTx(ctx, nil, task.ID)
	if err != nil || wt == nil || wt.MinAfter != 41 || wt.LastSeq != 43 {
		t.Fatalf("清理后应为 minAfter=41、lastSeq=43：%+v %v", wt, err)
	}
	if _, _, _, err := s.WorkerEventsPage(ctx, task.ID, 40, 100); !errors.Is(err, ErrCursorExpired) {
		t.Fatalf("after=40 应过期：%v", err)
	}
	items, next, more, err := s.WorkerEventsPage(ctx, task.ID, 41, 100)
	if err != nil || len(items) != 2 || items[0].Seq != 42 || items[1].Seq != 43 || next != 43 || more {
		t.Fatalf("after=41 应从 42 开始：%+v next=%d more=%v err=%v", items, next, more, err)
	}
	seq, err := s.AppendWorkerEventTx(ctx, nil, &model.WorkerEvent{TaskID: task.ID, Kind: model.WorkerEventProgress, Summary: "继续"})
	if err != nil || seq != 44 {
		t.Fatalf("清理后追加应继续递增到 44：%d %v", seq, err)
	}
	// 清空全部（含新追加的 44）后再追加仍递增。
	if deleted, err = s.PurgeWorkerEvents(ctx, now+10000, 1); err != nil || deleted != 3 {
		t.Fatalf("应清空剩余 3 条：%d %v", deleted, err)
	}
	if items, next, more, err = s.WorkerEventsPage(ctx, task.ID, 44, 100); err != nil || len(items) != 0 || next != 44 || more {
		t.Fatalf("清空后读 44 应为空页：%+v next=%d more=%v err=%v", items, next, more, err)
	}
	seq, err = s.AppendWorkerEventTx(ctx, nil, &model.WorkerEvent{TaskID: task.ID, Kind: model.WorkerEventProgress, Summary: "清空后继续"})
	if err != nil || seq != 45 {
		t.Fatalf("清空后追加应继续递增到 45：%d %v", seq, err)
	}
}
