package scheduler

// T510：快照的会话与回执、跨轮事件游标、显式清除私有会话与留存维护。

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/internal/workerproto"
)

func scopeDirOf(f *managedFixture, taskID int64) string {
	return filepath.Join(f.testSched.dir, "agents", "openworker", strconv.FormatInt(f.agentID, 10), "task-"+strconv.FormatInt(taskID, 10))
}

func TestManagedSnapshotSessionEventsAndClear(t *testing.T) {
	ctx := context.Background()
	f := newManaged(t, completedScript(t))
	task := f.submitManaged("T510 快照与清除")
	f.waitState("T510 快照与清除", model.TaskDone)
	id := task.ID
	// 追加一条无 runId 的基线事件（新轮次基线那样，runId 为 null）。
	if _, err := f.st.AppendWorkerEventTx(ctx, nil, &model.WorkerEvent{
		TaskID: id, Kind: model.WorkerEventBaseline, Summary: "基线", At: f.clock.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	snap, err := f.sched.ExecutionSnapshot(ctx, id)
	if err != nil || snap == nil {
		t.Fatalf("读快照失败：%v", err)
	}
	if snap.Session == nil || snap.Session.State != model.SessionStateRetained || !snap.Session.CanClear ||
		snap.Session.ExpiresAt == nil || *snap.Session.ExpiresAt <= f.clock.Now() {
		t.Fatalf("完成的普通任务会话应为 retained 且可清除：%+v", snap.Session)
	}
	if snap.Receipts == nil || len(snap.Receipts) != 0 || snap.MinAfter != 0 || snap.LastSeq < 2 {
		t.Fatalf("快照的默认字段不对：receipts=%v minAfter=%d lastSeq=%d", snap.Receipts, snap.MinAfter, snap.LastSeq)
	}
	// 事件页：六个字段；空 page 的 nextAfter；游标越界。
	page, err := f.sched.ExecutionEvents(ctx, id, 0, 100)
	if err != nil || page == nil || len(page.Items) == 0 || page.NextAfter != snap.LastSeq || page.HasMore {
		t.Fatalf("事件页不对：%+v %v", page, err)
	}
	if page.Items[0].Seq != 1 || page.Items[0].Kind == "" || page.Items[0].Round != 1 {
		t.Errorf("首条事件不对：%+v", page.Items[0])
	}
	sawNilRun := false
	raw, _ := json.Marshal(page.Items)
	for _, item := range page.Items {
		if item.RunID == nil {
			sawNilRun = true
		}
	}
	if !sawNilRun {
		t.Errorf("没有 runId 的事件应为 null：%s", raw)
	}
	var keys map[string]any
	if err := json.Unmarshal([]byte(mustItemJSON(t, page)), &keys); err != nil {
		t.Fatal(err)
	}
	if len(keys) != 6 {
		t.Errorf("事件只应返回六个字段，实际 %v", keys)
	}
	empty, err := f.sched.ExecutionEvents(ctx, id, snap.LastSeq, 100)
	if err != nil || len(empty.Items) != 0 || empty.NextAfter != snap.LastSeq || empty.HasMore {
		t.Fatalf("空页应返回传入的 after：%+v %v", empty, err)
	}
	if _, err := f.sched.ExecutionEvents(ctx, id, snap.LastSeq+1, 100); !execErrIs(err, 409, "cursor_expired") {
		t.Fatalf("超过高水位应 409 cursor_expired：%v", err)
	}
	// 显式清除：缺确认 422，确认后 202、目录删除、状态 cleared；同号重放不重复删除。
	dir := scopeDirOf(f, id)
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("启动时创建的会话目录应存在：%v", err)
	}
	if _, err := f.sched.ClearExecutionSession(ctx, id, model.ExecutionSessionClear{
		Round: snap.Round, Version: snap.Version, RequestID: "clear-no-confirm",
	}); !execErrIs(err, 422, "decision_invalid") {
		t.Fatalf("缺确认应 422：%v", err)
	}
	req := model.ExecutionSessionClear{Round: snap.Round, Version: snap.Version, RequestID: "clear-1", Confirm: true}
	out, err := f.sched.ClearExecutionSession(ctx, id, req)
	if err != nil {
		t.Fatalf("清除应成功：%v", err)
	}
	if out.Session == nil || out.Session.State != model.SessionStateCleared || out.Session.CanClear {
		t.Fatalf("清除后会话应为 cleared 且不能再次清除：%+v", out.Session)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("清除后会话目录应被删除：%v", err)
	}
	if out.Version <= snap.Version {
		t.Errorf("清除应推进决定版本：%d → %d", snap.Version, out.Version)
	}
	// 重放同号同请求：不报错、不重复删除。
	replay, err := f.sched.ClearExecutionSession(ctx, id, req)
	if err != nil || replay.Session == nil || replay.Session.State != model.SessionStateCleared {
		t.Fatalf("同号重放应返回最新快照：%+v %v", replay, err)
	}
	// 同号不同内容 → 409 decision_conflict；新请求号在已清除 → 409。
	conflict := req
	conflict.Round++
	if _, err := f.sched.ClearExecutionSession(ctx, id, conflict); !execErrIs(err, 409, "decision_conflict") {
		t.Fatalf("同号不同内容应 409 decision_conflict：%v", err)
	}
	if _, err := f.sched.ClearExecutionSession(ctx, id, model.ExecutionSessionClear{
		Round: out.Round, Version: out.Version, RequestID: "clear-2", Confirm: true,
	}); !execErrIs(err, 409, "session_protected") {
		t.Fatalf("已清除后再次清除应 409：%v", err)
	}
}

func mustItemJSON(t *testing.T, page *model.ExecutionEventsPage) string {
	t.Helper()
	var first map[string]any
	raw, err := json.Marshal(page.Items[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &first); err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(first)
	return string(out)
}

func execErrIs(err error, status int, code string) bool {
	var ee *model.ExecutionError
	if !errors.As(err, &ee) {
		return false
	}
	return ee.Status == status && ee.Code == code
}

func TestManagedClearProtectedSessionRejected(t *testing.T) {
	ctx := context.Background()
	f := newManaged(t, waitingScript(t))
	task := f.submitManaged("运行中不能清除")
	f.host(0)
	f.waitState("运行中不能清除", model.TaskRunning)
	waitHost(t, func() bool {
		b, err := f.st.GetWorkerBindingTx(ctx, nil, task.ID, 1)
		return err == nil && b != nil && b.HasSession && b.SessionID != ""
	}, "运行中任务建立会话")
	snap, err := f.sched.ExecutionSnapshot(ctx, task.ID)
	if err != nil || snap == nil {
		t.Fatalf("读快照失败：%v", err)
	}
	if snap.Session == nil || snap.Session.State != model.SessionStateProtected || snap.Session.CanClear || snap.Session.ExpiresAt != nil || snap.Session.Reason == "" {
		t.Fatalf("运行中的任务会话应受保护：%+v", snap.Session)
	}
	_, err = f.sched.ClearExecutionSession(ctx, task.ID, model.ExecutionSessionClear{
		Round: snap.Round, Version: snap.Version, RequestID: "clear-running", Confirm: true,
	})
	if !execErrIs(err, 409, "session_protected") {
		t.Fatalf("受保护的会话不能清除：%v", err)
	}
	if _, err := os.Stat(scopeDirOf(f, task.ID)); err != nil {
		t.Fatalf("受保护时目录应仍在：%v", err)
	}
}

func TestManagedRejectsClearedSessionOnRetry(t *testing.T) {
	ctx := context.Background()
	failScript := func(t *testing.T) hostScript {
		return func(h *fakeHost, fr workerproto.Frame) {
			switch fr.Type {
			case workerproto.TypeStart:
				handshake(t, h, fr, "sess-fail")
			case workerproto.TypeInput:
				hostEnd(t, h, startOf(t, h), "sess-fail", workerproto.EndFailed, 3)
			}
		}
	}
	f := newManaged(t, failScript(t))
	task := f.submitManaged("失败后清除再重试")
	id := task.ID
	f.waitState("失败后清除再重试", model.TaskFailed)
	snap, err := f.sched.ExecutionSnapshot(ctx, id)
	if err != nil || snap == nil || snap.Session == nil || snap.Session.State != model.SessionStateRetained {
		t.Fatalf("失败任务的会话应可清除：%+v %v", snap, err)
	}
	out, err := f.sched.ClearExecutionSession(ctx, id, model.ExecutionSessionClear{
		Round: snap.Round, Version: snap.Version, RequestID: "clear-failed-1", Confirm: true,
	})
	if err != nil || out.Session == nil || out.Session.State != model.SessionStateCleared {
		t.Fatalf("清除失败任务的会话失败：%+v %v", out, err)
	}
	before := f.hostCount()
	if _, err := f.sched.Retry(ctx, id); err != nil {
		t.Fatalf("重试失败任务失败：%v", err)
	}
	waitTaskState(t, f.testSched, id, model.TaskPaused)
	if f.hostCount() != before {
		t.Fatalf("已清除的会话不能续接：宿主不应再启动（%d → %d）", before, f.hostCount())
	}
	after, err := f.sched.ExecutionSnapshot(ctx, id)
	if err != nil || after == nil || after.WaitReason != model.WaitReconcile || len(after.Pending) != 1 {
		t.Fatalf("应停在待核对：%+v %v", after, err)
	}
	p := after.Pending[0]
	if len(p.Resolutions) != 1 || p.Resolutions[0] != model.ResolutionReplan {
		t.Errorf("会话已清除时只提供重新规划：%v（%s）", p.Resolutions, p.Summary)
	}
}

func TestManagedSweepRetainsThenAutoClears(t *testing.T) {
	ctx := context.Background()
	f := newManaged(t, completedScript(t))
	task := f.submitManaged("保留期到了自动清理")
	f.waitState("保留期到了自动清理", model.TaskDone)
	id := task.ID
	dir := scopeDirOf(f, id)
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("会话目录应存在：%v", err)
	}
	f.sched.SweepWorkerSessions(ctx)
	scope := "task-" + strconv.FormatInt(id, 10)
	sess, err := f.st.GetWorkerSessionTx(ctx, nil, f.agentID, scope)
	if err != nil || sess == nil || sess.State != model.WorkerSessionRetained || sess.ReleasedAt == 0 {
		t.Fatalf("第一次维护应记 retained 与释放时刻：%+v %v", sess, err)
	}
	released := sess.ReleasedAt
	// 未到期不清理。
	f.clock.Advance(29 * 24 * time.Hour)
	f.sched.SweepWorkerSessions(ctx)
	if sess, _ = f.st.GetWorkerSessionTx(ctx, nil, f.agentID, scope); sess == nil || sess.State != model.WorkerSessionRetained {
		t.Fatalf("保留期未到不应清理：%+v", sess)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("保留期未到时目录应还在：%v", err)
	}
	// 到期自动清理并留墓碑。
	f.clock.Advance(2 * 24 * time.Hour)
	f.sched.SweepWorkerSessions(ctx)
	sess, err = f.st.GetWorkerSessionTx(ctx, nil, f.agentID, scope)
	if err != nil || sess == nil || sess.State != model.WorkerSessionCleared || sess.ClearedAt == 0 || sess.ReleasedAt != released {
		t.Fatalf("到期后应自动清除留墓碑：%+v %v", sess, err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("到期后会话目录应被删除：%v", err)
	}
	page, err := f.sched.ExecutionEvents(ctx, id, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range page.Items {
		if it.Kind == model.WorkerEventSession && strings.Contains(it.Summary, "自动清理") {
			found = true
		}
	}
	if !found {
		t.Errorf("自动清理应写会话事件：%+v", page.Items)
	}
}

// waitTaskState 等任务到达指定状态（假时钟下由调度器的事件循环推进）。
func waitTaskState(t *testing.T, ts *testSched, id int64, want model.TaskState) {
	t.Helper()
	waitHost(t, func() bool {
		task, err := ts.st.GetTask(context.Background(), id)
		return err == nil && task != nil && task.State == want
	}, "任务到达状态 "+string(want))
}
