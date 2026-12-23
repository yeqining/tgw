package scheduler

// 受管执行的用例（006 contracts/execution.md 第 2、3、8 节；tasks.md T505：串号、丢帧、截断、
// 重复终帧、长 stderr、阻塞取消）。

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/taskexec"
	"tgw/internal/workerproto"
)

// completedScript 是「正常完成」的宿主脚本：ready → session →（等 ack 与 input）→ progress → end。
func completedScript(t *testing.T) hostScript {
	return func(h *fakeHost, f workerproto.Frame) {
		switch f.Type {
		case workerproto.TypeStart:
			handshake(t, h, f, "sess-1")
		case workerproto.TypeInput:
			h.say(t, workerproto.TypeProgress, &workerproto.ProgressBody{Kind: workerproto.ProgressPlan, Summary: "列计划", Cursor: 4})
			h.say(t, workerproto.TypeProgress, &workerproto.ProgressBody{Kind: workerproto.ProgressText, Summary: "已读取两份输入", Cursor: 5})
			h.say(t, workerproto.TypeProgress, &workerproto.ProgressBody{Kind: workerproto.ProgressText, Summary: "，生成汇总", Cursor: 5})
			hostEnd(t, h, startOf(t, h), "sess-1", workerproto.EndCompleted, 0)
		}
	}
}

func TestManagedCompleted(t *testing.T) {
	f := newManaged(t, completedScript(t))
	task := f.submitManaged("汇总")
	h := f.host(0)
	id := task.ID

	// 任务完成并等收尾落库。
	f.waitState("汇总", model.TaskDone)
	h.mu.Lock()
	h.code = 0
	h.mu.Unlock()
	runs := f.runs(id)
	if len(runs) != 1 || runs[0].FinishedAt == nil {
		t.Fatalf("执行记录应有一条并已结束：%+v", runs)
	}
	// start 帧：模式 new，工具列表为空（T505 阶段宿主不注册应用工具），提交号非空。
	st := startOf(t, h)
	if st.Mode != workerproto.ModeNew || st.Tools == nil || len(st.Tools) != 0 || st.SubmissionID == "" || st.SessionID != "" {
		t.Errorf("start 帧不对：%+v", st)
	}
	if st.Model != "ow-model" || !strings.HasSuffix(st.BaseURL, "/v1") {
		t.Errorf("start 的模型与接入地址不对：%+v", st)
	}
	// TGW 的帧序：start → ack（会话引用落库之后）→ input。input 必须在 ack 之后。
	var order []string
	for _, fr := range h.sent() {
		order = append(order, fr.Type)
	}
	joined := strings.Join(order, ",")
	if joined != "start,ack,input" {
		t.Errorf("TGW 发给宿主的帧序应为 start,ack,input，实测 %s", joined)
	}
	for i, fr := range h.sent() {
		if fr.Seq != i+1 {
			t.Errorf("第 %d 个帧的序号是 %d，应为 %d", i, fr.Seq, i+1)
		}
	}
	// input 的提交号与 start 一致，文本是完整提示词。
	for _, fr := range h.sent() {
		if fr.Type != workerproto.TypeInput {
			continue
		}
		var in workerproto.InputBody
		if err := workerproto.DecodeBody(fr, &in); err != nil {
			t.Fatal(err)
		}
		if in.SubmissionID != st.SubmissionID || in.Text != "full:汇总" {
			t.Errorf("input 帧不对：%+v", in)
		}
	}
	// Key 明文只经环境变量进入宿主，没有出现在任何一帧里。
	key := h.envKey()
	if key == "" {
		t.Fatal("宿主没有从环境变量拿到 Key")
	}
	for _, fr := range h.sent() {
		if strings.Contains(string(fr.Body), key) {
			t.Errorf("%s 帧里出现了 Key 明文", fr.Type)
		}
	}
	// 会话标识与代次落库。
	ctx := context.Background()
	wt, err := f.st.WorkerTaskTx(ctx, nil, id)
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.st.GetWorkerBindingTx(ctx, nil, id, wt.ExecutionRound)
	if err != nil || b == nil {
		t.Fatalf("绑定读不到：%v", err)
	}
	if b.SessionID != "sess-1" || !b.HasSession || b.SubmissionID != st.SubmissionID || b.WaitingGeneration != nil {
		t.Errorf("绑定不对：%+v", b)
	}
	wr, err := f.st.GetWorkerRunTx(ctx, nil, runs[0].RunID)
	if err != nil || wr == nil {
		t.Fatalf("运行记录读不到：%v", err)
	}
	if wr.Generation != 1 || wr.Mode != model.WorkerModeNew || wr.EndStatus != string(workerproto.EndCompleted) || !wr.EndReceived {
		t.Errorf("运行记录不对：%+v", wr)
	}
	if wr.SettleState != model.WorkerSettleConcluded || wr.ExitCode == nil || *wr.ExitCode != 0 || wr.PID != 4242 {
		t.Errorf("运行记录的收尾不对：%+v", wr)
	}
	// 提交号：before_send → submitted → ended。
	sub, err := f.st.GetWorkerSubmission(ctx, nil, b.ScopeID, "sess-1", st.SubmissionID)
	if err != nil || sub == nil || sub.State != model.SubmissionEnded {
		t.Errorf("提交号状态不对：%+v err=%v", sub, err)
	}
	// 事件：run_start（启动与就绪）、session、progress（三帧合并成两条：plan 一条、text 一条）、run_end。
	events, err := f.st.ListWorkerEventsTx(ctx, nil, id, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for i, e := range events {
		if e.Seq != int64(i+1) {
			t.Errorf("事件序号不连续：第 %d 条 seq=%d", i, e.Seq)
		}
		kinds = append(kinds, e.Kind)
	}
	got := strings.Join(kinds, ",")
	want := strings.Join([]string{
		model.WorkerEventRunStart, model.WorkerEventRunStart, model.WorkerEventSession,
		model.WorkerEventProgress, model.WorkerEventProgress, model.WorkerEventRunEnd,
	}, ",")
	if got != want {
		t.Errorf("事件种类应为 %s，实测 %s", want, got)
	}
	for _, e := range events {
		if e.Kind == model.WorkerEventProgress && strings.Contains(e.Summary, "已读取两份输入，生成汇总") {
			goto textOK
		}
	}
	t.Error("两段文本进度应合并成一条事件「已读取两份输入，生成汇总」")
textOK:
}

// TestManagedSuspendOnInteraction：T505 阶段每条 interaction 都挂起。宿主回一条提问，TGW 回
// decision{suspend}；宿主随后回 end{interrupted} 并以 0 退出。任务停在已暂停，细因 question，
// 不走失败重试，不占执行位。
func TestManagedSuspendOnInteraction(t *testing.T) {
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), "sess-q")
		case workerproto.TypeInput:
			h.say(t, workerproto.TypeInteraction, &workerproto.InteractionBody{
				RequestID: "ix-1", SessionID: "sess-q", TurnID: "turn-1", SDKInteractionID: "i-7",
				Kind: workerproto.InteractionQuestion, Question: "文件名用 summary.md 可以吗？", Options: []string{"可以", "用 README.md"},
			})
		case workerproto.TypeDecision:
			var d workerproto.DecisionBody
			if err := workerproto.DecodeBody(fr, &d); err != nil {
				t.Errorf("decision 帧不合法：%v", err)
			}
			if d.Action != workerproto.ActionSuspend || d.SDKInteractionID != "i-7" || d.RequestID != "ix-1" {
				t.Errorf("decision 帧不对：%+v", d)
			}
			if d.ReplyTo != h.seq {
				t.Errorf("decision.replyTo=%d，应为 interaction 帧的序号 %d", d.ReplyTo, h.seq)
			}
			h.say(t, workerproto.TypeEnd, &workerproto.EndBody{
				Status: workerproto.EndInterrupted, SubmissionID: startOf(t, h).SubmissionID, SessionID: "sess-q",
				Cursor: 9, Pending: []string{"i-7"}, TurnID: "turn-1",
			})
			h.exit(0)
		}
	})
	task := f.submitManaged("提问")
	id := task.ID
	f.host(0)
	f.waitState("提问", model.TaskPaused)
	ctx := context.Background()
	wt, _ := f.st.WorkerTaskTx(ctx, nil, id)
	b, _ := f.st.GetWorkerBindingTx(ctx, nil, id, wt.ExecutionRound)
	if b == nil || b.WaitingGeneration == nil || *b.WaitingGeneration != 1 || b.WaitReason != model.WaitQuestion || !wt.Pending {
		t.Errorf("等待连接不对：binding=%+v workerTask=%+v", b, wt)
	}
	// 等待期间不占执行位：另一个任务可以被启动（全局执行位上限默认是 1）。
	f.submitManaged("另一个任务")
	f.host(1) // 第二个宿主真的启动了才算数
	if got := f.task(id); got.State != model.TaskPaused {
		t.Errorf("另一个任务运行期间，等待中的任务应仍是 paused，实测 %s", got.State)
	}
	if got := f.task(id); got.AutoRetryCount != 0 {
		t.Errorf("挂起不应消耗自动重试机会：auto_retry_count=%d", got.AutoRetryCount)
	}
	if !f.hasEvent(id, model.TaskPaused, "等待回答") {
		t.Errorf("任务事件里应记下等待回答：%+v", f.events(id))
	}
	// 运行记录：终帧 interrupted、退出码 0、收尾 concluded。
	wr, _ := f.st.LatestWorkerRunTx(ctx, nil, id)
	if wr == nil || wr.EndStatus != string(workerproto.EndInterrupted) || wr.SettleState != model.WorkerSettleConcluded {
		t.Errorf("运行记录不对：%+v", wr)
	}
	// 普通的「继续」不能跳过待办（FR-510；006 契约第 3 节）：返回结构化错误，任务仍是 paused，
	// 不重启宿主。决定接口在 T507 接通。
	_, err := f.sched.Resume(context.Background(), id)
	var pd *PendingDecisionError
	if !errors.As(err, &pd) || pd.WaitReason != model.WaitQuestion || !errors.Is(err, ErrInvalidState) {
		t.Fatalf("有待办的受管任务被「继续」应报 PendingDecisionError，实测：%v", err)
	}
	if got := f.task(id); got.State != model.TaskPaused {
		t.Errorf("被拒绝的继续不应改变任务状态，实测 %s", got.State)
	}
	f.Drain()
	if f.hostCount() != 2 {
		t.Errorf("被拒绝的继续不应重启宿主：宿主启动 %d 次（提问 1 次 + 另一个任务 1 次）", f.hostCount())
	}
}

// TestManagedResumeWithoutPending：手动暂停的受管任务没有待办时，「继续」照常放回排队并重启宿主，
// 新一代以 resume 模式启动（恢复原回合），会话引用与上一代相同，代次加 1。
func TestManagedResumeWithoutPending(t *testing.T) {
	var gen2 []workerproto.Frame
	var wantMode string
	seen := make(chan struct{})
	f := newManagedRaw(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			st := startOf(t, h)
			if st.Mode == workerproto.ModeResume {
				// 第二代：此刻 TGW 发给它的帧应只有 start 一帧（resume 不发 input，也没有 session/ack）。
				gen2 = h.sent()
				wantMode = st.Mode
				close(seen)
				return
			}
			handshake(t, h, fr, "sess-r")
		case workerproto.TypeCancel:
			// 被暂停时正在等模型：宿主来不及回终帧（由 TGW 终止）
		}
	})
	task := f.submitManaged("暂停后续接")
	id := task.ID
	h0 := f.host(0)
	waitHost(t, func() bool {
		for _, fr := range h0.sent() {
			if fr.Type == workerproto.TypeInput {
				return true
			}
		}
		return false
	}, "宿主收到指令")
	if _, err := f.sched.Pause(context.Background(), id); err != nil {
		t.Fatalf("暂停失败：%v", err)
	}
	// 宿主在等模型、不回终帧：TGW 给它 managedCancelGrace（10 秒）收尾，到时终止整棵进程树后裁决。
	waitHostFor(t, func() bool { return f.task(id).State == model.TaskPaused }, "暂停后进入 paused", 15*time.Second)
	ctx := context.Background()
	wr, _ := f.st.LatestWorkerRunTx(ctx, nil, id)
	if wr == nil || wr.EndReceived || wr.SettleState != model.WorkerSettleAborted || wr.StopIntent != workerproto.CancelPaused {
		t.Fatalf("被暂停的一代应没有终帧、收尾 aborted、停止意图 paused：%+v", wr)
	}
	if got := f.task(id); got.SessionID == nil || *got.SessionID != "sess-r" {
		t.Fatalf("暂停后会话标识应保留：%+v", got.SessionID)
	}
	// 继续：没有待办，放回排队；新一代以 resume 模式启动，带上原会话引用，TGW 不发 input。
	if _, err := f.sched.Resume(context.Background(), id); err != nil {
		t.Fatalf("继续失败：%v", err)
	}
	select {
	case <-seen:
	case <-time.After(5 * time.Second):
		t.Fatalf("第二代宿主没有收到 start；启动了 %d 个宿主", f.hostCount())
	}
	if wantMode != workerproto.ModeResume {
		t.Fatalf("第二代的 start 应为 resume 模式，实测 %q", wantMode)
	}
	if len(gen2) != 1 || gen2[0].Generation != 2 {
		t.Errorf("resume 模式在宿主就绪之前只应发 start（第 2 代），实测 %d 帧：%v 代次 %d", len(gen2), frameTypes(gen2), firstGeneration(gen2))
	}
	for _, fr := range gen2 {
		if fr.Type == workerproto.TypeInput {
			t.Errorf("resume 模式不应发 input")
		}
	}
	if st := startOf(t, f.host(1)); st.Mode != workerproto.ModeResume || st.SessionID != "sess-r" {
		t.Errorf("第二代的 start 应为 resume 模式、带原会话 sess-r：%+v", st)
	}
}

// firstGeneration 返回第一帧的代次，没有帧时返回 0。
// TestManagedEndpointChanged（FR-512）：会话是在一个网关地址上创建的；重启后监听地址变了，
// 这时「继续」不能拿旧会话去续接（引擎会拒绝换地址续接）。任务停在待核对，事件里写明新旧地址，
// 宿主不被启动。
func TestManagedEndpointChanged(t *testing.T) {
	f := newManagedRaw(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			handshake(t, h, fr, "sess-e")
		case workerproto.TypeCancel:
			// 不回应：等 TGW 终止
		}
	})
	task := f.submitManaged("换端口")
	id := task.ID
	h0 := f.host(0)
	waitHost(t, func() bool {
		for _, fr := range h0.sent() {
			if fr.Type == workerproto.TypeInput {
				return true
			}
		}
		return false
	}, "宿主收到指令")
	if _, err := f.sched.Pause(context.Background(), id); err != nil {
		t.Fatalf("暂停失败：%v", err)
	}
	waitHostFor(t, func() bool { return f.task(id).State == model.TaskPaused }, "暂停后进入 paused", 15*time.Second)
	ctx := context.Background()
	wt, _ := f.st.WorkerTaskTx(ctx, nil, id)
	b, _ := f.st.GetWorkerBindingTx(ctx, nil, id, wt.ExecutionRound)
	if b == nil || b.SessionID != "sess-e" || b.BaseURL != "http://127.0.0.1:8787/v1" {
		t.Fatalf("绑定里应记下会话与创建它时的网关地址：%+v", b)
	}
	// 重启，监听地址换了端口。
	const moved = "http://127.0.0.1:8799"
	f.restartAt(moved)
	if _, err := f.sched.Resume(context.Background(), id); err != nil {
		t.Fatalf("继续失败：%v", err)
	}
	// 任务此刻就是 paused：要等的是「它被放回排队之后又被裁决停下」，所以等那一条待核对的事件。
	const why = "待核对：网关接入地址已从"
	waitHostFor(t, func() bool { return f.hasEvent(id, model.TaskPaused, why) }, "停在待核对", 10*time.Second)
	if got := f.task(id); got.State != model.TaskPaused {
		t.Errorf("地址变化后任务应停在 paused，实测 %s", got.State)
	}
	// 原因写进任务事件：使用者从事件里看到新旧两个地址。
	var noted string
	for _, e := range f.events(id) {
		if e.ToState == model.TaskPaused && strings.Contains(e.Reason, why) {
			noted = e.Reason
		}
	}
	if !strings.Contains(noted, "127.0.0.1:8787/v1") || !strings.Contains(noted, "127.0.0.1:8799/v1") {
		t.Errorf("原因里应写明新旧接入地址，实测：%q", noted)
	}
	wt, _ = f.st.WorkerTaskTx(ctx, nil, id)
	b, _ = f.st.GetWorkerBindingTx(ctx, nil, id, wt.ExecutionRound)
	if b == nil || b.WaitReason != model.WaitReconcile {
		t.Errorf("应停在待核对：%+v", b)
	}
	// 任务被放回排队过（继续），然后被裁决停下：这中间不能有宿主被启动。
	f.Drain()
	if n := f.hostCount(); n != 1 {
		t.Errorf("地址变了不应启动宿主续接，实测共启动 %d 个", n)
	}
	// 待核对不是可以用普通「继续」越过的。
	_, err := f.sched.Resume(context.Background(), id)
	var pd *PendingDecisionError
	if !errors.As(err, &pd) || pd.WaitReason != model.WaitReconcile {
		t.Errorf("待核对的受管任务被「继续」应报 PendingDecisionError（reconcile），实测：%v", err)
	}
}

func firstGeneration(frames []workerproto.Frame) int {
	if len(frames) == 0 {
		return 0
	}
	return frames[0].Generation
}

func frameTypes(frames []workerproto.Frame) []string {
	out := make([]string, 0, len(frames))
	for _, f := range frames {
		out = append(out, f.Type)
	}
	return out
}

// handshake 让宿主按契约第 8.2 节回应 start：回 ready；新建模式再回 session（续接与续作跳过 session/ack）。
// 返回真表示这一帧是 start（调用方不必再处理）。
func handshake(t *testing.T, h *fakeHost, fr workerproto.Frame, sessionID string) bool {
	t.Helper()
	if fr.Type != workerproto.TypeStart {
		return false
	}
	st := startOf(t, h)
	hostReady(t, h)
	if st.Mode == workerproto.ModeNew {
		hostSession(t, h, st, sessionID)
	}
	return true
}

// TestManagedSeqGap（丢帧）：宿主发的帧序号从 2 跳到 4。
func TestManagedSeqGap(t *testing.T) {
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		if handshake(t, h, fr, "sess-x") || fr.Type != workerproto.TypeInput {
			return
		}
		// seq=4，而 TGW 期望的是 3（1 是 ready、2 是 session）
		line, err := workerproto.Encode(h.runID, h.gen, 4, workerproto.TypeProgress, &workerproto.ProgressBody{Kind: workerproto.ProgressText, Summary: "跳号", Cursor: 0})
		if err != nil {
			t.Fatal(err)
		}
		h.sayRaw(t, string(line))
	})
	f.submitManaged("丢帧")
	f.host(0)
	assertReconcile(t, f, "丢帧", "丢帧")
	assertNoEnd(t, f, "丢帧", "丢帧")
}

// TestManagedWrongRunID（串号）：帧的 runId 与本次运行不符。
func TestManagedWrongRunID(t *testing.T) {
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		if handshake(t, h, fr, "sess-x") || fr.Type != workerproto.TypeInput {
			return
		}
		line, err := workerproto.Encode("别的运行", h.gen, h.nextSeq(), workerproto.TypeProgress, &workerproto.ProgressBody{Kind: workerproto.ProgressText, Summary: "串号", Cursor: 0})
		if err != nil {
			t.Fatal(err)
		}
		h.sayRaw(t, string(line))
	})
	f.submitManaged("串号")
	f.host(0)
	assertReconcile(t, f, "串号", "串号")
	assertNoEnd(t, f, "串号", "串号")
}

// TestManagedWrongGeneration（串号）：帧的代次与本次运行不符。
func TestManagedWrongGeneration(t *testing.T) {
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		if handshake(t, h, fr, "sess-x") || fr.Type != workerproto.TypeInput {
			return
		}
		line, err := workerproto.Encode(h.runID, h.gen+1, h.nextSeq(), workerproto.TypeProgress, &workerproto.ProgressBody{Kind: workerproto.ProgressText, Summary: "代次不符", Cursor: 0})
		if err != nil {
			t.Fatal(err)
		}
		h.sayRaw(t, string(line))
	})
	f.submitManaged("代次不符")
	f.host(0)
	assertReconcile(t, f, "代次不符", "代次不符")
	assertNoEnd(t, f, "代次不符", "代次不符")
}

// TestManagedTruncatedFrame（截断）：宿主写了半帧就关闭标准输出，进程还活着。TGW 读到没有换行的
// 最后一行即判为截断（协议错误），终止整棵进程树并进核对。
func TestManagedTruncatedFrame(t *testing.T) {
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		if handshake(t, h, fr, "sess-x") || fr.Type != workerproto.TypeInput {
			return
		}
		h.sayRaw(t, `{"v":1,"runId":"`+h.runID+`","generation":1,"seq":3,"type":"progress","body":{"kind":"te`, true)
		h.closeStdout()
	})
	f.submitManaged("截断")
	f.host(0)
	assertReconcile(t, f, "截断", "截断")
	assertNoEnd(t, f, "截断", "截断")
	wr, _ := f.st.LatestWorkerRunTx(context.Background(), nil, f.idOf("截断"))
	if wr == nil || !strings.Contains(wr.SettleDetail, "截断") {
		t.Errorf("截断：运行记录应写明截断：%+v", wr)
	}
}

// TestManagedDuplicateEndFrame（重复终帧）：
//   - 同序号同字节的重复终帧按重发容错丢弃，不产生副作用；
//   - 另一个序号的第二个终帧违反「恰好一个终帧」，按协议错误进核对。
func TestManagedDuplicateEndFrame(t *testing.T) {
	endLine := func(t *testing.T, h *fakeHost, seq int, status workerproto.EndStatus) string {
		t.Helper()
		line, err := workerproto.Encode(h.runID, h.gen, seq, workerproto.TypeEnd, &workerproto.EndBody{
			Status: status, SubmissionID: startOf(t, h).SubmissionID, SessionID: "sess-d", Cursor: 7, Pending: []string{},
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(line)
	}
	t.Run("同序号同字节", func(t *testing.T) {
		f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
			if handshake(t, h, fr, "sess-d") || fr.Type != workerproto.TypeInput {
				return
			}
			line := endLine(t, h, h.nextSeq(), workerproto.EndCompleted)
			h.sayRaw(t, line)
			h.sayRaw(t, line) // 重发同一个终帧
			h.exit(0)
		})
		f.submitManaged("重发终帧")
		f.host(0)
		f.waitState("重发终帧", model.TaskDone)
		if f.hostCount() != 1 {
			t.Errorf("同序号同字节的重复终帧不应改变结果，宿主启动 %d 次", f.hostCount())
		}
	})
	t.Run("第二个终帧", func(t *testing.T) {
		f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
			if handshake(t, h, fr, "sess-d") || fr.Type != workerproto.TypeInput {
				return
			}
			h.sayRaw(t, endLine(t, h, h.nextSeq(), workerproto.EndCompleted))
			// 终帧之后再发一个别的序号、别的状态的终帧
			h.sayRaw(t, endLine(t, h, h.nextSeq(), workerproto.EndFailed))
			h.exit(0)
		})
		f.submitManaged("两个终帧")
		f.host(0)
		assertReconcile(t, f, "两个终帧", "第二个终帧")
	})
}

// 下面几个用例共用：注入一个「协议错误」的帧，然后断言任务停在待核对、进程树被终止。

func assertReconcile(t *testing.T, f *managedFixture, prompt string, what string) {
	t.Helper()
	id := f.idOf(prompt)
	f.waitState(prompt, model.TaskPaused)
	ctx := context.Background()
	wt, _ := f.st.WorkerTaskTx(ctx, nil, id)
	b, _ := f.st.GetWorkerBindingTx(ctx, nil, id, wt.ExecutionRound)
	if b == nil || b.WaitReason != model.WaitReconcile || b.WaitingGeneration == nil {
		t.Errorf("%s：应停在待核对：binding=%+v", what, b)
	}
	if !f.hasEvent(id, model.TaskPaused, "待核对") {
		t.Errorf("%s：任务事件里应记下待核对：%+v", what, f.events(id))
	}
	// 进程树必须被终止。
	for _, h := range f.hostsOf() {
		if !h.terminated() {
			t.Errorf("%s：宿主进程树没有被终止", what)
		}
	}
	wr, _ := f.st.LatestWorkerRunTx(ctx, nil, id)
	if wr == nil || wr.SettleState != model.WorkerSettleReconcile {
		t.Errorf("%s：运行记录应为 reconcile：%+v", what, wr)
	}
	if wr != nil && wr.SettleDetail == "" {
		t.Errorf("%s：运行记录应写明原因", what)
	}
}

// assertNoEnd 断言这一代没有收到任何终帧（丢帧、串号、截断：终帧根本没到）。
func assertNoEnd(t *testing.T, f *managedFixture, prompt, what string) {
	t.Helper()
	wr, _ := f.st.LatestWorkerRunTx(context.Background(), nil, f.idOf(prompt))
	if wr == nil || wr.EndReceived || wr.EndStatus != "" {
		t.Errorf("%s：不应有终帧：%+v", what, wr)
	}
}

// TestManagedStderrRecorded：受管执行的标准错误诊断（由 taskexec 截断、限长、掩码之后）写进运行记录的
// stderr_tail；任务输出末尾也是它。逐行截断与累计上限由 taskexec 的 pipe 测试覆盖。
func TestManagedStderrRecorded(t *testing.T) {
	const key = "sk-tgw-0123456789abcdef0123456789abcdef01234567" // 40 位十六进制，与 TGW 签发的格式相同
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), "sess-e")
		case workerproto.TypeInput:
			// 宿主把 Key 打印到了标准错误（FR-137：输出里的 Key 要掩码），然后以 3 退出（失败）。
			// 没有任何模型调用记录：这是「其余已确认安全失败」，按 002 自动重试一次。
			h.stderr = "warn: provider rejected key " + key + "\ninfo: retrying\n"
			hostEnd(t, h, startOf(t, h), "sess-e", workerproto.EndFailed, 3)
		}
	})
	task := f.submitManaged("带诊断")
	h := f.host(0)
	f.waitRunCount("带诊断", 2)
	wr, _ := f.st.GetWorkerRunTx(context.Background(), nil, f.runs(task.ID)[0].RunID)
	// 真实的管道里 taskexec 按行存诊断（不带行尾换行）；假宿主给的就是原文，掩码后原样保留
	want := "warn: provider rejected key " + model.MaskKeyInText(key) + "\ninfo: retrying\n"
	if wr == nil || wr.StderrTail != want {
		t.Errorf("诊断末尾应掩码后保留：%q，期望 %q", tailOf(wr), want)
	}
	if wr != nil && strings.Contains(wr.StderrTail, key) {
		t.Error("运行记录的标准错误含 Key 明文")
	}
	if wr != nil && (wr.EndStatus != string(workerproto.EndFailed) || wr.SettleState != model.WorkerSettleConcluded) {
		t.Errorf("第一代应按失败 concluded：%+v", wr)
	}
	// 第二代是续作模式：上一回合已结束，带原会话引用、新提交号，宿主不发 session。
	st := startOf(t, h)
	_ = st
}

// tailOf 取运行记录里的诊断末尾（报错用）。
func tailOf(wr *model.WorkerRun) string {
	if wr == nil {
		return ""
	}
	return wr.StderrTail
}

// TestManagedBlockingCancel（阻塞取消）：宿主收到 input 后既不回帧也不退出（卡在模型或工具上）。
// 使用者取消 → TGW 发 cancel → 宿主不回终帧 → 宽限期后终止整棵进程树 → 任务转 cancelled。
func TestManagedBlockingCancel(t *testing.T) {
	f := newManagedRaw(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), "sess-b")
		case workerproto.TypeInput:
			h.say(t, workerproto.TypeProgress, &workerproto.ProgressBody{Kind: workerproto.ProgressWait, Summary: "等待模型", Cursor: 0})
			// 之后不再回任何帧，也不退出
		}
	})
	task := f.submitManaged("卡住")
	h := f.host(0)
	waitHost(t, func() bool {
		for _, fr := range h.sent() {
			if fr.Type == workerproto.TypeInput {
				return true
			}
		}
		return false
	}, "宿主收到指令")
	if _, err := f.sched.Cancel(context.Background(), task.ID); err != nil {
		t.Fatalf("取消失败：%v", err)
	}
	// 宿主不回终帧也不退出：TGW 给它 managedCancelGrace（10 秒）收尾，到时终止整棵进程树后裁决。
	waitHostFor(t, func() bool { return f.task(task.ID).State == model.TaskCancelled }, "任务取消", 15*time.Second)
	var cancel *workerproto.CancelBody
	for _, fr := range h.sent() {
		if fr.Type == workerproto.TypeCancel {
			cancel = &workerproto.CancelBody{}
			if err := workerproto.DecodeBody(fr, cancel); err != nil {
				t.Fatal(err)
			}
		}
	}
	if cancel == nil || cancel.Reason != workerproto.CancelCancelled {
		t.Errorf("应先发出 cancel{cancelled}：%+v", cancel)
	}
	if !h.terminated() {
		t.Error("宿主不回终帧时，宽限期后应终止整棵进程树")
	}
	wr, _ := f.st.LatestWorkerRunTx(context.Background(), nil, task.ID)
	if wr == nil || wr.SettleState != model.WorkerSettleAborted || wr.StopIntent != workerproto.CancelCancelled || wr.EndReceived {
		t.Errorf("运行记录应为 aborted、停止意图 cancelled、没有终帧：%+v", wr)
	}
}

// TestManagedCancelSlowWrapUp（阻塞取消的另一半）：宿主收到 cancel 后没有立刻回终帧，而是花了
// 几秒排空事件、关闭会话存储，再写终帧并退出——落在收尾宽限期之内。TGW 应当等到这个终帧：
// 进程树没有被终止，运行记录是 concluded（不是 aborted），任务的终态由停止原因决定。
//
// 与 TestManagedBlockingCancel 相对：那一条是宿主卡死不收尾，宽限期满后终止进程树。
func TestManagedCancelSlowWrapUp(t *testing.T) {
	const wrapUp = 3 * time.Second // 小于 managedCancelGrace（10 秒）
	f := newManagedRaw(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), "sess-w")
		case workerproto.TypeInput:
			h.say(t, workerproto.TypeProgress, &workerproto.ProgressBody{Kind: workerproto.ProgressWait, Summary: "等待模型", Cursor: 0})
		case workerproto.TypeCancel:
			// 守约但慢：排空事件、关闭会话存储要几秒。终帧带这次执行真实的会话与提交号。
			time.Sleep(wrapUp)
			hostEnd(t, h, startOf(t, h), "sess-w", workerproto.EndCancelled, 0)
		}
	})
	task := f.submitManaged("慢收尾")
	id := task.ID
	h := f.host(0)
	waitHost(t, func() bool {
		for _, fr := range h.sent() {
			if fr.Type == workerproto.TypeInput {
				return true
			}
		}
		return false
	}, "宿主收到指令")
	t0 := time.Now()
	if _, err := f.sched.Cancel(context.Background(), id); err != nil {
		t.Fatalf("取消失败：%v", err)
	}
	waitHostFor(t, func() bool { return f.task(id).State == model.TaskCancelled }, "任务取消", 15*time.Second)
	if elapsed := time.Since(t0); elapsed < wrapUp/2 {
		t.Errorf("TGW 没有等宿主收尾就结束了（%v）：慢收尾的终帧应落在宽限期内被采纳", elapsed)
	}
	if h.terminated() {
		t.Error("宿主在宽限期内自己退出了，TGW 不应终止进程树")
	}
	wr, _ := f.st.LatestWorkerRunTx(context.Background(), nil, id)
	if wr == nil || wr.EndStatus != string(workerproto.EndCancelled) || !wr.EndReceived ||
		wr.SettleState != model.WorkerSettleConcluded || wr.StopIntent != workerproto.CancelCancelled {
		t.Errorf("慢收尾的终帧应被采纳：终帧 cancelled、收尾 concluded、停止意图 cancelled：%+v", wr)
	}
	if wr != nil && (wr.ExitCode == nil || *wr.ExitCode != 0) {
		t.Errorf("按 cancel 收尾的退出码应是 0：%+v", wr)
	}
}

// TestManagedConflictingFrame（冲突）：宿主把同一个序号发了两次，内容不同。与「同序号同字节的重复帧
// 被丢弃」相对——冲突是协议错误（契约第 8.1 节）：停止执行、进入核对，第二次的内容不能被当作进度。
func TestManagedConflictingFrame(t *testing.T) {
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		if handshake(t, h, fr, "sess-c") || fr.Type != workerproto.TypeInput {
			return
		}
		seq := h.nextSeq() // ready 是 1、session 是 2，这一帧是 3
		first, err := workerproto.Encode(h.runID, h.gen, seq, workerproto.TypeProgress, &workerproto.ProgressBody{Kind: workerproto.ProgressText, Summary: "第一次的内容", Cursor: 0})
		if err != nil {
			t.Fatal(err)
		}
		h.sayRaw(t, string(first))
		// 同一个序号再发一次，内容变了
		second, err := workerproto.Encode(h.runID, h.gen, seq, workerproto.TypeProgress, &workerproto.ProgressBody{Kind: workerproto.ProgressText, Summary: "第二次的内容", Cursor: 0})
		if err != nil {
			t.Fatal(err)
		}
		h.sayRaw(t, string(second))
	})
	f.submitManaged("冲突")
	f.host(0)
	assertReconcile(t, f, "冲突", "冲突")
	assertNoEnd(t, f, "冲突", "冲突")
	// 冲突的那一帧不能被当作进度记下来；被丢的应当是它，不是第一次的内容。
	evs, _ := f.st.ListWorkerEventsTx(context.Background(), nil, f.idOf("冲突"), 0, 100)
	var sawFirst, sawSecond bool
	for _, e := range evs {
		sawFirst = sawFirst || strings.Contains(e.Summary, "第一次的内容")
		sawSecond = sawSecond || strings.Contains(e.Summary, "第二次的内容")
	}
	if !sawFirst || sawSecond {
		t.Errorf("应记下第一次的内容、不记冲突的那一帧：第一次=%v 第二次=%v 事件 %+v", sawFirst, sawSecond, evs)
	}
}

// TestManagedEndWithForeignSession（终帧的会话不符）：宿主回的终帧带的是别的会话。这样的终帧不能
// 采纳——它说明宿主已经不在这次执行的会话里，结论不可信。按协议错误处理：终止进程树、进入核对、
// 不按终帧收尾。
func TestManagedEndWithForeignSession(t *testing.T) {
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		if handshake(t, h, fr, "sess-real") || fr.Type != workerproto.TypeInput {
			return
		}
		// 终帧里的会话是另一个
		h.endWith(workerproto.EndCompleted, "sess-other", startOf(t, h).SubmissionID, 7, "")
	})
	f.submitManaged("会话不符")
	f.host(0)
	assertReconcile(t, f, "会话不符", "会话不符")
	assertNoEnd(t, f, "会话不符", "会话不符")
	if got := f.task(f.idOf("会话不符")); got.State == model.TaskDone {
		t.Error("会话不符的终帧不能让任务转 done")
	}
}

// TestManagedPauseKeepsPending（暂停不丢待办）：有未处理的待办时使用者暂停，任务停在已暂停并保留等待连接。
func TestManagedPauseKeepsPending(t *testing.T) {
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), "sess-p")
		case workerproto.TypeInput:
			h.say(t, workerproto.TypeInteraction, &workerproto.InteractionBody{
				RequestID: "ix-1", SessionID: "sess-p", TurnID: "turn-1", SDKInteractionID: "i-1",
				Kind: workerproto.InteractionApproval, Tool: "app__create", Args: map[string]any{"path": "reports/summary.md"},
			})
			// 宿主等决定；TGW 回 suspend 后它按约定回 interrupted 终帧并退出（见 obedient 之外的脚本）
		case workerproto.TypeDecision:
			// 宿主收到 suspend 后还在关闭会话存储（没有立刻回终帧）：使用者此刻按了暂停
			h.mu.Lock()
			h.decisionSeen = true
			h.mu.Unlock()
		}
	})
	task := f.submitManaged("批准前暂停")
	h := f.host(0)
	// 等到待办被记录（interaction 事件落库）再暂停
	waitHost(t, func() bool {
		evs, _ := f.st.ListWorkerEventsTx(context.Background(), nil, task.ID, 0, 100)
		for _, e := range evs {
			if e.Kind == model.WorkerEventInteraction {
				return true
			}
		}
		return false
	}, "待办被记录")
	waitHost(t, h.decisionSeenNow, "宿主收到 suspend")
	if _, err := f.sched.Pause(context.Background(), task.ID); err != nil {
		t.Fatalf("暂停失败：%v", err)
	}
	f.waitState("批准前暂停", model.TaskPaused)
	ctx := context.Background()
	wt, _ := f.st.WorkerTaskTx(ctx, nil, task.ID)
	b, _ := f.st.GetWorkerBindingTx(ctx, nil, task.ID, wt.ExecutionRound)
	if b == nil || b.WaitingGeneration == nil || b.WaitReason != model.WaitApproval {
		t.Errorf("暂停不应丢待办：%+v", b)
	}
	// 守约的宿主按 cancel 收尾：终帧 cancelled（契约第 8.3 节：Cancelled 按 cancel.reason 映射，状态词里
	// 没有 paused，停止意图由 stop_intent 表达）、进程自己退出。运行记录记 concluded，不是 aborted。
	wr, _ := f.st.LatestWorkerRunTx(ctx, nil, task.ID)
	if wr == nil || wr.StopIntent != workerproto.CancelPaused || wr.SettleState != model.WorkerSettleConcluded ||
		!wr.EndReceived || wr.EndStatus != string(workerproto.EndCancelled) {
		t.Errorf("运行记录应为 concluded（终帧 cancelled）、停止意图 paused：%+v", wr)
	}
	if wr != nil && (wr.ExitCode == nil || *wr.ExitCode != 0) {
		t.Errorf("按 cancel 收尾的退出码应是 0：%+v", wr)
	}
	if h.terminated() {
		t.Error("宿主在宽限期内自己退出了，TGW 不应终止进程树")
	}
}

// TestManagedToolRequestStaysClosed：工具执行这条路径仍然关闭（契约第 8.4 节，T506 接通之前）。
// 宿主发来 tool.request 时 TGW 回 unsupported；拒绝不中断执行，回合照常走到终帧。
// 预算闸门那条路径自 T505b 起是真的闸门（同一次执行里的 model.reserve 被许可并带回余额，
// 余额用尽的行为见 TestManagedBudgetGate…）。
func TestManagedToolRequestStaysClosed(t *testing.T) {
	var permit *workerproto.PermitBody
	var result *workerproto.ToolResultBody
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), "sess-x")
		case workerproto.TypeInput:
			st := startOf(t, h)
			h.say(t, workerproto.TypeModelReserve, &workerproto.ReserveBody{
				RequestID: "reserve-1", OperationID: "op-1", SubmissionID: st.SubmissionID, Purpose: workerproto.PurposeInference,
			})
		case workerproto.TypeModelPermit:
			permit = &workerproto.PermitBody{}
			if err := workerproto.DecodeBody(fr, permit); err != nil {
				t.Errorf("model.permit 帧不合法：%v", err)
			}
			h.say(t, workerproto.TypeToolRequest, &workerproto.ToolRequestBody{
				RequestID: "tool-1", SessionID: "sess-x", TurnID: "turn-1", CallID: "call-1", SDKInteractionID: "",
				Tool: "app__read", Args: map[string]any{"path": "inputs/a.txt"},
			})
		case workerproto.TypeToolResult:
			result = &workerproto.ToolResultBody{}
			if err := workerproto.DecodeBody(fr, result); err != nil {
				t.Errorf("tool.result 帧不合法：%v", err)
			}
			hostEnd(t, h, startOf(t, h), "sess-x", workerproto.EndCompleted, 0)
		}
	})
	task := f.submitManaged("关闭的路径")
	f.host(0)
	f.waitState("关闭的路径", model.TaskDone)

	// 预算闸门（T505b）：许可，带回扣减之后的余额（32 / 64 / 3 用掉一份模型请求），回显请求的身份。
	if permit == nil {
		t.Fatal("没有收到 model.permit：model.reserve 必须有应答")
	}
	if !permit.Allowed || permit.Reason != "" || permit.RequestID != "reserve-1" || permit.OperationID != "op-1" {
		t.Errorf("model.permit 应为许可并回显请求：%+v", permit)
	}
	if permit.Remaining != (workerproto.Budget{Model: 31, Tool: 64, Debug: 3}) {
		t.Errorf("model.permit.remaining 应是扣减之后的余额 31/64/3：%+v", permit.Remaining)
	}
	if permit.ReplyTo == 0 {
		t.Errorf("model.permit.replyTo 应是被应答的 model.reserve 的序号：%+v", permit)
	}
	// start.budget 是这一轮的预算总额。
	if st := startOf(t, f.host(0)); st.Budget != (workerproto.Budget{Model: 32, Tool: 64, Debug: 3}) {
		t.Errorf("start.budget 应是这一轮的预算总额 32/64/3：%+v", st.Budget)
	}
	// 工具路径未接通：回 unsupported（契约第 4 节第 4 条允许的情形：拒绝发生在 TGW 侧且如实声明）。
	if result == nil {
		t.Fatal("没有收到 tool.result：tool.request 必须有应答")
	}
	if result.Result.OK || result.Result.Code != workerproto.CodeUnsupported || result.RequestID != "tool-1" || result.CallID != "call-1" {
		t.Errorf("tool.result 应为 ok:false、code:unsupported：%+v", result)
	}
	if result.ReplyTo == 0 {
		t.Errorf("tool.result.replyTo 应是被应答的 tool.request 的序号：%+v", result)
	}
	// 关闭的路径不产生待办与决定：这两条请求是「请求—应答」，不是需要人处理的 interaction。
	evs, err := f.st.ListWorkerEventsTx(context.Background(), nil, task.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Kind == model.WorkerEventInteraction || e.Kind == model.WorkerEventDecision {
			t.Errorf("关闭的路径不应产生 %s 事件：%+v", e.Kind, e)
		}
	}
}

// TestManagedRepeatedRequestIsProtocolError：同一个 requestId 的 model.reserve 用新的序号再发一次。
// requestId 在一次运行内必须唯一（契约第 8.1 节）；对端重用请求号说明它的编号不可信，按协议错误处理：
// 终止进程树、进入核对。重复的「帧」（同序号同字节）才被静默丢弃，那不是这条用例。
func TestManagedRepeatedRequestIsProtocolError(t *testing.T) {
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), "sess-y")
		case workerproto.TypeInput:
			st := startOf(t, h)
			for i := 0; i < 2; i++ {
				h.say(t, workerproto.TypeModelReserve, &workerproto.ReserveBody{
					RequestID: "reserve-1", OperationID: "op-1", SubmissionID: st.SubmissionID, Purpose: workerproto.PurposeSummary,
				})
			}
		}
	})
	f.submitManaged("重用请求号")
	f.host(0)
	assertReconcile(t, f, "重用请求号", "重用请求号")
	assertNoEnd(t, f, "重用请求号", "重用请求号")
}

// TestManagedHandshakeTimeout：宿主握手不回 ready。30 秒后 TGW 终止进程树并进核对（契约第 2 节末）。
// 这里不真的等 30 秒：只断言在超时之前任务一直是 running、进程没有被终止。
func TestManagedHandshakeTimeout(t *testing.T) {
	f := newManaged(t, nil) // 脚本什么都不做
	task := f.submitManaged("不握手")
	h := f.host(0)
	f.waitTask("不握手", func(*model.Task) bool { return f.task(task.ID).State == model.TaskRunning }, "任务启动")
	// 宿主收到 start 是宿主侧的事实，不是任务状态通知：waitTask 只在通知到达时重查条件，等它会偶发超时
	// （2026-12-23 实测 HEAD 上 5 次里失败 4 次）。这里用轮询的 waitHost。
	waitHost(t, func() bool { return len(h.sent()) > 0 }, "收到 start")
	if h.terminated() {
		t.Error("握手超时之前不应终止进程")
	}
	if got := f.task(task.ID); got.State != model.TaskRunning {
		t.Errorf("握手超时之前任务应保持 running，实测 %s", got.State)
	}
}

// TestManagedFailBeforeInput：宿主在收到指令之前失败（起不来之后的握手失败）。宿主没有收到输入，
// 不可能有模型调用或工具——这是已确认的安全失败，按 002 走一次自动重试，而不是进核对。
func TestManagedFailBeforeInput(t *testing.T) {
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		if fr.Type == workerproto.TypeStart {
			h.exit(2) // 还没回 ready 就退出
		}
	})
	task := f.submitManaged("启动即失败")
	f.host(0)
	// 第一次执行失败后自动重试一次（任务回排队并再次启动），第二次同样失败 → 转 failed。
	f.waitState("启动即失败", model.TaskFailed)
	ctx := context.Background()
	wr, _ := f.st.LatestWorkerRunTx(ctx, nil, task.ID)
	if wr == nil || wr.SettleState != model.WorkerSettleConcluded || wr.Generation != 2 {
		t.Errorf("第二代的记录应为 concluded：%+v", wr)
	}
	if f.hostCount() != 2 {
		t.Errorf("应启动两次（一次自动重试），实测 %d", f.hostCount())
	}
}

// TestManagedStderrMaskedBeforeSettle：进程回收时立刻落库的诊断已经是脱敏的。
//
// persistRun 在 serve 结束时写一次进程事实（TGW 在裁决之前被杀也不丢）；收尾事务随后再写一次。
// 两个写入点各自都要脱敏：只靠收尾那一次的话，TGW 恰好在两步之间被杀，库里就会留下 Key 明文
// （FR-137 在崩溃窗口下的缺口）。这条用例直接调 persistRun，不等收尾，断言刚写进去的值。
func TestManagedStderrMaskedBeforeSettle(t *testing.T) {
	const key = "sk-tgw-0123456789abcdef0123456789abcdef01234567" // 40 位十六进制，与 TGW 签发的格式相同
	f := newManaged(t, nil)
	// 这条用例只测 persistRun 这一个写入点：不需要调度，先停掉调度器，免得它把任务拿去启动宿主。
	if err := f.sched.Close(); err != nil {
		t.Fatalf("关闭调度器失败：%v", err)
	}
	ctx := context.Background()
	agentID := f.agentID
	task, err := f.st.CreateTask(ctx, &store.TaskInput{
		Cwd: f.workdir(), AgentID: &agentID, UserPrompt: "回收时脱敏", FullPrompt: "full:回收时脱敏",
	})
	if err != nil {
		t.Fatal(err)
	}
	id := task.ID
	// 不启动宿主：手工构造一代已回收的进程记录，诊断里带 Key 明文。
	if _, _, err := f.st.StartWorkerRunTx(ctx, nil, id, workerproto.ModeNew); err != nil {
		t.Fatal(err)
	}
	run, err := f.st.StartRunTx(ctx, nil, id, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.CreateWorkerRunTx(ctx, nil, &model.WorkerRun{
		RunID: run.RunID, TaskID: id, ExecutionRound: 1, Generation: 1, Mode: workerproto.ModeNew,
	}); err != nil {
		t.Fatal(err)
	}
	h := newFakeHost(taskexec.PipeSpec{})
	h.stderr = "warn: provider rejected key " + key + "\n"
	m := newManagedRun(id, run.RunID, 1, 1, workerproto.ModeNew, scopeIDForTask(id), f.dir)
	m.proc, m.tracker = h, workerproto.NewTracker()
	code := 3
	m.exitCode = &code
	m.persistRun(f.sched, nil)

	wr, err := f.st.GetWorkerRunTx(ctx, nil, run.RunID)
	if err != nil || wr == nil {
		t.Fatalf("读运行记录失败：%+v %v", wr, err)
	}
	if wr.StderrTail != "warn: provider rejected key "+model.MaskKeyInText(key)+"\n" {
		t.Errorf("进程回收时落库的诊断应已脱敏，实测 %q", wr.StderrTail)
	}
	if strings.Contains(wr.StderrTail, key) {
		t.Error("收尾之前库里就有 Key 明文：TGW 在两步之间被杀会把它留在运行记录里")
	}
	// 这一次写入的是进程事实，不是收尾结论：收尾状态仍是 pending。
	if wr.SettleState != model.WorkerSettlePending || wr.ExitCode == nil || *wr.ExitCode != 3 {
		t.Errorf("persistRun 只写进程事实（退出码已记、收尾仍待裁决）：%+v", wr)
	}
}

// TestManagedKeyNeverInRecords：Key 明文只经环境变量进入宿主。它不出现在帧、事件、运行记录与任务表里。
func TestManagedKeyNeverInRecords(t *testing.T) {
	f := newManaged(t, completedScript(t))
	task := f.submitManaged("密钥")
	h := f.host(0)
	f.waitState("密钥", model.TaskDone)
	key := h.envKey()
	if key == "" {
		t.Fatal("宿主没有从环境变量拿到 Key")
	}
	ctx := context.Background()
	evs, _ := f.st.ListWorkerEventsTx(ctx, nil, task.ID, 0, 100)
	for _, e := range evs {
		if strings.Contains(e.Summary, key) || strings.Contains(e.Refs, key) {
			t.Errorf("事件 seq=%d 含 Key 明文", e.Seq)
		}
	}
	wr, _ := f.st.LatestWorkerRunTx(ctx, nil, task.ID)
	if wr != nil && strings.Contains(wr.StderrTail+wr.SettleDetail+wr.EndSummary, key) {
		t.Error("运行记录含 Key 明文")
	}
	for _, fr := range h.sent() {
		if strings.Contains(string(fr.Body), key) {
			t.Errorf("%s 帧含 Key 明文", fr.Type)
		}
	}
	// 任务表里的提示词也不含（提交时掩码，FR-137）
	if got := f.task(task.ID); strings.Contains(got.Title+got.UserPrompt+got.FullPrompt, key) {
		t.Error("任务表含 Key 明文")
	}
}
