package scheduler

// T510：快照的会话与回执、跨轮事件游标、显式清除私有会话与留存维护。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"tgw/internal/agent"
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

// TestManagedSafetyPendingControlled 用受控夹具让假宿主发出 safety 中断，核对 T510 契约第 3 节的
// 安全待办：摘要取自代码、动作只有 reconcile；保护机制仍不安全时 409 safety_unresolved；安全待办
// 不允许带 resolution / remainingGoal / acceptedActiveMs；摘要不符 409 digest_mismatch；核对恢复后
// 202 回排队、新一代 resume 完成，并留下核对事件。
func TestManagedSafetyPendingControlled(t *testing.T) {
	ctx := context.Background()
	const session = "sess-safety"
	const code = "root_identity_changed"
	decisions := make(chan workerproto.DecisionBody, 2)
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		st := startOf(t, h)
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			if st.Mode == workerproto.ModeNew {
				hostSession(t, h, st, session)
			} else {
				// 核对后回排队：上一代以 interrupted 收尾，这一代是 resume，直接续完。
				hostEnd(t, h, st, session, workerproto.EndCompleted, 0)
			}
		case workerproto.TypeInput:
			h.say(t, workerproto.TypeInteraction, &workerproto.InteractionBody{
				RequestID: "ixreq-safety", SessionID: session, TurnID: "turn-1",
				SDKInteractionID: "sdk-safety", Kind: workerproto.InteractionSafety, Code: code,
			})
		case workerproto.TypeDecision:
			var d workerproto.DecisionBody
			if err := workerproto.DecodeBody(fr, &d); err != nil {
				t.Errorf("decision 帧不合法：%v", err)
				return
			}
			decisions <- d
			if d.Action != workerproto.ActionSuspend {
				t.Errorf("安全中断的决定应为 suspend，实测 %q", d.Action)
			}
			hostEnd(t, h, st, session, workerproto.EndInterrupted, 0)
		}
	})
	task := f.submitManaged("安全待办受控夹具")
	id := task.ID
	f.waitState("安全待办受控夹具", model.TaskPaused)
	snap, err := f.sched.ExecutionSnapshot(ctx, id)
	if err != nil || snap == nil {
		t.Fatalf("读快照失败：%v", err)
	}
	if snap.WaitReason != model.WaitSafety || len(snap.Pending) != 1 {
		t.Fatalf("应停在安全待办：waitReason=%q pending=%+v", snap.WaitReason, snap.Pending)
	}
	p := snap.Pending[0]
	if p.InteractionID != model.PendingIDSafety || p.Kind != "safety" || p.Code != code ||
		p.ExpectedDigest != model.SafetyDigest(code) || len(p.Actions) != 1 || p.Actions[0] != model.DecisionReconcile {
		t.Fatalf("安全待办字段不对：%+v", p)
	}
	if d := <-decisions; d.SDKInteractionID != "sdk-safety" {
		t.Fatalf("宿主收到的决定不对：%+v", d)
	}

	manifestPath := filepath.Join(f.dir, agent.ManagedManifestFile)
	backupPath := manifestPath + ".bak"
	if err := os.Rename(manifestPath, backupPath); err != nil {
		t.Fatalf("移走发行清单以制造不安全现场：%v", err)
	}
	restore := func() {
		if _, err := os.Stat(backupPath); err == nil {
			if err := os.Rename(backupPath, manifestPath); err != nil {
				t.Fatalf("恢复发行清单失败：%v", err)
			}
		}
	}
	t.Cleanup(restore)

	base := model.ExecutionDecision{
		Round: snap.Round, Version: snap.Version, Action: model.DecisionReconcile, ExpectedDigest: p.ExpectedDigest,
	}
	// 保护机制仍不安全：即使摘要正确也拒绝恢复。
	broken := base
	broken.RequestID = "safety-broken"
	if _, err := f.sched.DecideExecution(ctx, id, p.InteractionID, broken); !execErrIs(err, 409, "safety_unresolved") {
		t.Fatalf("发行清单不可用时应 409 safety_unresolved：%v", err)
	}
	restore()

	// 摘要不符。
	badDigest := base
	badDigest.RequestID = "safety-bad-digest"
	badDigest.ExpectedDigest = model.SafetyDigest("other_code")
	if _, err := f.sched.DecideExecution(ctx, id, p.InteractionID, badDigest); !execErrIs(err, 409, "digest_mismatch") {
		t.Fatalf("摘要不符应 409 digest_mismatch：%v", err)
	}
	// 安全待办只能带 expectedDigest：多带核对字段一律 422。
	ms := int64(1)
	for _, tc := range []struct {
		name   string
		mutate func(*model.ExecutionDecision)
	}{
		{"resolution", func(d *model.ExecutionDecision) { d.Resolution = model.ResolutionKeep }},
		{"remainingGoal", func(d *model.ExecutionDecision) { d.RemainingGoal = "继续做" }},
		{"acceptedActiveMs", func(d *model.ExecutionDecision) { d.AcceptedActiveMs = &ms }},
	} {
		bad := base
		bad.RequestID = "safety-bad-" + tc.name
		tc.mutate(&bad)
		if _, err := f.sched.DecideExecution(ctx, id, p.InteractionID, bad); !execErrIs(err, 422, "decision_invalid") {
			t.Fatalf("安全待办带 %s 应 422 decision_invalid：%v", tc.name, err)
		}
	}
	// 失败的请求不推进版本：沿用同一版本核对成功。
	ok := base
	ok.RequestID = "safety-ok"
	if _, err := f.sched.DecideExecution(ctx, id, p.InteractionID, ok); err != nil {
		t.Fatalf("保护机制恢复后的核对应受理：%v", err)
	}
	f.waitState("安全待办受控夹具", model.TaskDone)
	if f.hostCount() != 2 {
		t.Fatalf("核对后应以 resume 启动第二代宿主，实际启动 %d 次", f.hostCount())
	}
	if st := startOf(t, f.host(1)); st.Mode != workerproto.ModeResume || st.SessionID != session {
		t.Fatalf("第二代应为 resume 并带原会话：%+v", st)
	}
	after, err := f.sched.ExecutionSnapshot(ctx, id)
	if err != nil || after == nil || after.WaitReason != "" || len(after.Pending) != 0 {
		t.Fatalf("核对后等待与待办应清空：%+v %v", after, err)
	}
	page, err := f.sched.ExecutionEvents(ctx, id, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range page.Items {
		if it.Kind == model.WorkerEventDecision && strings.Contains(it.Summary, "已重新核对安全机制") {
			found = true
		}
	}
	if !found {
		t.Errorf("核对恢复应写决定事件：%+v", page.Items)
	}
}

func fileDigestOf(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", path, err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// TestManagedClearFailureRetryAndSentinels：删除会话目录失败时记 failed 并在快照保留重试入口，
// 用新请求号重试后 cleared；agent 目录内与工作目录里的哨兵文件摘要全程不变。
func TestManagedClearFailureRetryAndSentinels(t *testing.T) {
	ctx := context.Background()
	f := newManaged(t, completedScript(t))
	task := f.submitManaged("清除失败后重试")
	id := task.ID
	f.waitState("清除失败后重试", model.TaskDone)
	snap, err := f.sched.ExecutionSnapshot(ctx, id)
	if err != nil || snap == nil || snap.Session == nil || snap.Session.State != model.SessionStateRetained {
		t.Fatalf("完成后会话应为 retained：%+v %v", snap, err)
	}
	dir := scopeDirOf(f, id)
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("会话目录应存在：%v", err)
	}
	agentDir := filepath.Dir(dir)
	sentinelIn := filepath.Join(agentDir, "sentinel-keep.txt")
	sentinelOut := filepath.Join(f.workdir(), "sentinel-work.txt")
	for _, p := range []string{sentinelIn, sentinelOut} {
		if err := os.WriteFile(p, []byte("keep-"+filepath.Base(p)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	beforeIn, beforeOut := fileDigestOf(t, sentinelIn), fileDigestOf(t, sentinelOut)

	// 用普通文件占住 scope 目录路径，让删除失败（会话内容先挪到旁边）。
	backup := dir + ".backup"
	if err := os.Rename(dir, backup); err != nil {
		t.Fatalf("移走会话目录失败：%v", err)
	}
	if err := os.WriteFile(dir, []byte("blocker"), 0o644); err != nil {
		t.Fatalf("放置阻挡文件失败：%v", err)
	}
	out, err := f.sched.ClearExecutionSession(ctx, id, model.ExecutionSessionClear{
		Round: snap.Round, Version: snap.Version, RequestID: "clear-fail", Confirm: true,
	})
	if err != nil {
		t.Fatalf("删除失败应返回失败状态快照而不是报错：%v", err)
	}
	if out.Session == nil || out.Session.State != model.SessionStateFailed || !out.Session.CanClear || out.Session.Reason == "" {
		t.Fatalf("删除失败后会话应为 failed 且可重试：%+v", out.Session)
	}
	if _, err := os.Stat(backup); err != nil {
		t.Fatalf("失败时不应动到挪开的会话内容：%v", err)
	}
	if fileDigestOf(t, sentinelIn) != beforeIn || fileDigestOf(t, sentinelOut) != beforeOut {
		t.Fatal("清除失败时哨兵文件不应变化")
	}
	page, err := f.sched.ExecutionEvents(ctx, id, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	sawFail := false
	for _, it := range page.Items {
		if it.Kind == model.WorkerEventSession && strings.Contains(it.Summary, "清除失败") {
			sawFail = true
		}
	}
	if !sawFail {
		t.Errorf("清除失败应写会话事件：%+v", page.Items)
	}

	// 修复现场：撤掉阻挡文件、把会话目录挪回来。
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backup, dir); err != nil {
		t.Fatal(err)
	}
	retry, err := f.sched.ClearExecutionSession(ctx, id, model.ExecutionSessionClear{
		Round: out.Round, Version: out.Version, RequestID: "clear-retry", Confirm: true,
	})
	if err != nil {
		t.Fatalf("修复后用新请求号重试应成功：%v", err)
	}
	if retry.Session == nil || retry.Session.State != model.SessionStateCleared || retry.Session.CanClear {
		t.Fatalf("重试后会话应为 cleared：%+v", retry.Session)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("重试成功后会话目录应被删除：%v", err)
	}
	if fileDigestOf(t, sentinelIn) != beforeIn || fileDigestOf(t, sentinelOut) != beforeOut {
		t.Fatal("清除会话不应改动作用域外的哨兵文件")
	}
}

// TestManagedSweepRecoversStaleClearing：清除中崩溃留下 clearing 行，重启维护（SweepWorkerSessions）
// 无论目录还在还是已经删掉，都补完墓碑并写清除事件。
func TestManagedSweepRecoversStaleClearing(t *testing.T) {
	for _, removedBefore := range []bool{false, true} {
		name := "目录还在"
		if removedBefore {
			name = "目录已删"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			f := newManaged(t, completedScript(t))
			task := f.submitManaged("崩溃后恢复清除")
			id := task.ID
			f.waitState("崩溃后恢复清除", model.TaskDone)
			dir := scopeDirOf(f, id)
			scope := "task-" + strconv.FormatInt(id, 10)
			now := f.clock.Now()
			sess := &model.WorkerSession{
				AgentID: f.agentID, ScopeID: scope, State: model.WorkerSessionClearing,
				ClearRequestedAt: now, ReleasedAt: now, RequestID: "clear-crashed",
			}
			if err := f.st.SaveWorkerSessionTx(ctx, nil, sess); err != nil {
				t.Fatal(err)
			}
			if removedBefore {
				if err := os.RemoveAll(dir); err != nil {
					t.Fatal(err)
				}
			}
			snap, err := f.sched.ExecutionSnapshot(ctx, id)
			if err != nil || snap == nil || snap.Session == nil || snap.Session.State != model.SessionStateClearing || snap.Session.CanClear {
				t.Fatalf("清除中的快照应为 clearing 且不可再清：%+v %v", snap, err)
			}
			f.sched.SweepWorkerSessions(ctx)
			got, err := f.st.GetWorkerSessionTx(ctx, nil, f.agentID, scope)
			if err != nil || got == nil || got.State != model.WorkerSessionCleared || got.ClearedAt == 0 {
				t.Fatalf("重启维护应把遗留 clearing 补完为 cleared：%+v %v", got, err)
			}
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("恢复后会话目录应不存在：%v", err)
			}
			page, err := f.sched.ExecutionEvents(ctx, id, 0, 500)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, it := range page.Items {
				if it.Kind == model.WorkerEventSession && strings.Contains(it.Summary, "会话已清除") {
					found = true
				}
			}
			if !found {
				t.Errorf("恢复清除应写会话事件：%+v", page.Items)
			}
			after, err := f.sched.ExecutionSnapshot(ctx, id)
			if err != nil || after == nil || after.Session == nil || after.Session.State != model.SessionStateCleared {
				t.Fatalf("恢复后的快照应为 cleared：%+v %v", after, err)
			}
		})
	}
}
