package scheduler

import (
	"context"
	"strings"
	"testing"

	"tgw/internal/model"
	"tgw/internal/workerproto"
)

// 受管执行的用量对账（契约 9.7）：每代收尾核对预扣记录与网关调用记录，结论进运行记录、run_end 事件与轮次用量。
// 网关调用记录直接写进存储（假宿主不经网关）：属于这次执行的带 task_run_id，关联不明的只带这个 agent 的 Key。

// recordCall 写一条网关调用记录。runID 为 nil 表示没有归属到任何执行；in、out 是这次调用的用量。
func recordCall(t *testing.T, f *managedFixture, id string, runID *string, keyID *int64, in, out int64) {
	t.Helper()
	tok := func(v int64) *int64 { return &v }
	if err := f.st.RecordCall(context.Background(), &model.Call{
		RequestID: id, StartedAt: f.clock.Now(), FinishedAt: f.clock.Now() + 1, KeyID: keyID, ModelName: "ow-model",
		Outcome: model.OutcomeSuccess, HTTPStatus: 200, TaskRunID: runID, InputTokens: tok(in), OutputTokens: tok(out),
	}); err != nil {
		t.Errorf("写调用记录 %s 失败：%v", id, err)
	}
}

// agentKeyID 取受管 agent 的对外 Key 的编号。
func agentKeyID(t *testing.T, f *managedFixture) *int64 {
	t.Helper()
	a, err := f.st.GetAgent(context.Background(), f.agentID)
	if err != nil || a == nil || a.KeyID == nil {
		t.Fatalf("读受管 agent 的 Key 失败：%+v %v", a, err)
	}
	return a.KeyID
}

// runEndEvent 取任务最后一条 run_end 事件。
func runEndEvent(t *testing.T, f *managedFixture, id int64) *model.WorkerEvent {
	t.Helper()
	evs, err := f.st.ListWorkerEventsTx(context.Background(), nil, id, 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Kind == model.WorkerEventRunEnd {
			return evs[i]
		}
	}
	t.Fatalf("没有 run_end 事件：%+v", evs)
	return nil
}

// TestManagedUsageReconcileCountsReservationsAndCalls：宿主两次预扣都获许可，但没有发出请求（网关没有记录）。
// 对账是 ok：预扣保留、不退款（unsent 记 2），结论与五个数写进运行记录与 run_end 事件，任务照常完成。
func TestManagedUsageReconcileCountsReservationsAndCalls(t *testing.T) {
	var f *managedFixture
	f = newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), "sess-u")
		case workerproto.TypeInput:
			reserveOnce(t, h, startOf(t, h), "attempt_1")
		case workerproto.TypeModelPermit:
			var p workerproto.PermitBody
			if err := workerproto.DecodeBody(fr, &p); err != nil || !p.Allowed {
				t.Errorf("model.permit 应为许可：%+v err=%v", p, err)
				return
			}
			if p.OperationID == "attempt_1" {
				reserveOnce(t, h, startOf(t, h), "attempt_2")
				return
			}
			hostEnd(t, h, startOf(t, h), "sess-u", workerproto.EndCompleted, 0)
		}
	})
	task := f.submitManaged("对账计数")
	id := task.ID
	f.waitState("对账计数", model.TaskDone)
	ctx := context.Background()
	runs, _ := f.st.ListRuns(ctx, id)
	wr := workerRunById(t, f, runs[0].RunID)
	if wr.ReservedCount != 2 || wr.CallCount != 0 || wr.UsageReconcile != model.UsageReconcileOK {
		t.Errorf("运行记录应记预扣 2、调用 0、对账 ok：%+v", wr)
	}
	ev := runEndEvent(t, f, id)
	want := `"reserved":2,"calls":0,"unsent":2,"unreserved":0,"unassociated":0,"usage":"ok"`
	if !strings.Contains(ev.Refs, want) {
		t.Errorf("run_end 事件的 Refs 应带对账事实 %s，实际 %s", want, ev.Refs)
	}
	if !strings.Contains(ev.Summary, "其中 2 条预扣没有对应的调用") {
		t.Errorf("run_end 事件的摘要应说明有 2 条预扣没有对应的调用，实际 %q", ev.Summary)
	}
	b := bindingAt(t, f, id)
	if b.UsedModel != 2 || b.InputTokens != 0 || b.OutputTokens != 0 || b.UsageUnverified != 0 {
		t.Errorf("预扣保留、不退款；没有网关记录所以轮次用量是 0：%+v", b)
	}
}

// TestManagedUsageLeakGoesToReconcile：宿主报告完成，但网关记录了这次执行的一次调用、没有对应的预扣——
// 请求没有经过预算闸门。不能悄悄算成功：任务停在待核对，运行记录与事件记下缺陷，这一代的用量不写进
// 轮次累计（只把未核实的代数加一）。
func TestManagedUsageLeakGoesToReconcile(t *testing.T) {
	var f *managedFixture
	f = newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), "sess-k")
		case workerproto.TypeInput:
			// 一次没有预扣的调用：闸门漏了，或请求不是经闸门发出的。
			run := h.runID
			recordCall(t, f, "leak-1", &run, nil, 50, 10)
			hostEnd(t, h, startOf(t, h), "sess-k", workerproto.EndCompleted, 0)
		}
	})
	task := f.submitManaged("对账泄漏")
	id := task.ID
	f.waitTask("对账泄漏", func(*model.Task) bool { return f.task(id).State == model.TaskPaused }, "任务待核对")
	assertBudgetReconcile(t, f, "对账泄漏", "泄漏", "有 1 次请求没有经过预算闸门")
	ctx := context.Background()
	runs, _ := f.st.ListRuns(ctx, id)
	wr := workerRunById(t, f, runs[0].RunID)
	if wr.ReservedCount != 0 || wr.CallCount != 1 || wr.UsageReconcile != model.UsageReconcileDefect {
		t.Errorf("运行记录应记预扣 0、调用 1、对账 defect：%+v", wr)
	}
	ev := runEndEvent(t, f, id)
	if !strings.Contains(ev.Refs, `"reserved":0,"calls":1,"unsent":0,"unreserved":1,"unassociated":0,"usage":"defect"`) {
		t.Errorf("run_end 事件的 Refs 应带对账缺陷，实际 %s", ev.Refs)
	}
	b := bindingAt(t, f, id)
	if b.InputTokens != 0 || b.OutputTokens != 0 || b.UsageUnverified != 1 {
		t.Errorf("有缺陷的一代不写进轮次用量（不把未知记为零），未核实的代数加一：%+v", b)
	}
	// 任务级用量照旧按 task_run_id 汇总（002 的口径），不受对账结论影响。
	if got := f.task(id); got.InputTokens != 50 || got.OutputTokens != 10 {
		t.Errorf("任务级用量应仍是网关记录之和 50 / 10：%+v", got)
	}
	if runs[0].EndReason != model.RunPaused || runs[0].InputTokens == nil || *runs[0].InputTokens != 50 {
		t.Errorf("执行记录应记为 paused、用量 50：%+v", runs[0])
	}
}

// TestManagedUsageUnassociatedCallGoesToReconcile：执行期间这个 agent 的 Key 有一次调用没有归属到任何执行
// （请求没带执行标识）。计费关联尚未核实：宿主报告完成也进核对。
func TestManagedUsageUnassociatedCallGoesToReconcile(t *testing.T) {
	var f *managedFixture
	f = newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), "sess-a")
		case workerproto.TypeInput:
			recordCall(t, f, "unassoc-1", nil, agentKeyID(t, f), 70, 20)
			hostEnd(t, h, startOf(t, h), "sess-a", workerproto.EndCompleted, 0)
		}
	})
	task := f.submitManaged("对账关联")
	id := task.ID
	f.waitTask("对账关联", func(*model.Task) bool { return f.task(id).State == model.TaskPaused }, "任务待核对")
	assertBudgetReconcile(t, f, "对账关联", "关联不明", "没有归属到任何执行")
	ctx := context.Background()
	runs, _ := f.st.ListRuns(ctx, id)
	wr := workerRunById(t, f, runs[0].RunID)
	if wr.UsageReconcile != model.UsageReconcileDefect || wr.CallCount != 0 {
		t.Errorf("运行记录应记对账 defect（这次执行自己没有调用记录）：%+v", wr)
	}
	ev := runEndEvent(t, f, id)
	if !strings.Contains(ev.Refs, `"unassociated":1,"usage":"defect"`) {
		t.Errorf("run_end 事件的 Refs 应记 1 次关联不明的调用，实际 %s", ev.Refs)
	}
	if b := bindingAt(t, f, id); b.UsageUnverified != 1 {
		t.Errorf("未核实的代数应加一：%+v", b)
	}
}

// TestManagedUsageLeakWithStopKeepsStopVerdict：调度器已接受的停止原因优先。取消时发现对账缺陷，
// 任务仍按取消收尾；缺陷写进这一代的说明、运行记录与事件。
func TestManagedUsageLeakWithStopKeepsStopVerdict(t *testing.T) {
	var f *managedFixture
	f = newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), "sess-s")
		case workerproto.TypeInput:
			// 一次没有预扣的调用，然后停在等模型上，等测试取消。
			run := h.runID
			recordCall(t, f, "leak-stop", &run, nil, 10, 5)
			h.say(t, workerproto.TypeProgress, &workerproto.ProgressBody{Kind: workerproto.ProgressWait, Summary: "等待模型", Cursor: 0})
		}
	})
	task := f.submitManaged("停止时发现泄漏")
	id := task.ID
	ctx := context.Background()
	waitHost(t, func() bool { c, _ := f.st.GetCall(ctx, "leak-stop"); return c != nil }, "泄漏的调用已写上")
	if _, err := f.sched.Cancel(ctx, id); err != nil {
		t.Fatalf("取消失败：%v", err)
	}
	f.waitTask("停止时发现泄漏", func(*model.Task) bool { return f.task(id).State == model.TaskCancelled }, "任务取消")
	runs, _ := f.st.ListRuns(ctx, id)
	if runs[0].EndReason != model.RunCancelled {
		t.Fatalf("已接受的取消优先：execution 应记为 cancelled，实际 %q", runs[0].EndReason)
	}
	wr := workerRunById(t, f, runs[0].RunID)
	if wr.UsageReconcile != model.UsageReconcileDefect || wr.CallCount != 1 || wr.ReservedCount != 0 {
		t.Errorf("运行记录应记对账 defect（调用 1、预扣 0）：%+v", wr)
	}
	if !strings.Contains(wr.SettleDetail, "对账异常") || !strings.Contains(wr.SettleDetail, "没有经过预算闸门") {
		t.Errorf("这一代的说明应带上对账异常：%q", wr.SettleDetail)
	}
	if ev := runEndEvent(t, f, id); !strings.Contains(ev.Refs, `"unreserved":1,"unassociated":0,"usage":"defect"`) {
		t.Errorf("run_end 事件的 Refs 应带对账缺陷：%s", ev.Refs)
	}
	if b := bindingAt(t, f, id); b.UsageUnverified != 1 || b.InputTokens != 0 {
		t.Errorf("有缺陷的一代不写进轮次用量，未核实的代数加一：%+v", b)
	}
}

// TestManagedUsageAccumulatesAcrossGenerations：同一轮的几代核实用量累加到轮次用量。
// 第一代预扣一次、网关记录一次（100 / 20），被手动暂停；第二代（continue）再来一次（50 / 10）后完成。
func TestManagedUsageAccumulatesAcrossGenerations(t *testing.T) {
	var f *managedFixture
	f = newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			if startOf(t, h).Mode == workerproto.ModeNew {
				hostSession(t, h, startOf(t, h), "sess-c")
			}
		case workerproto.TypeInput:
			reserveOnce(t, h, startOf(t, h), "attempt_"+h.runID)
		case workerproto.TypeModelPermit:
			var p workerproto.PermitBody
			if err := workerproto.DecodeBody(fr, &p); err != nil || !p.Allowed {
				t.Errorf("model.permit 应为许可：%+v err=%v", p, err)
				return
			}
			run := h.runID
			if startOf(t, h).Mode == workerproto.ModeNew {
				recordCall(t, f, "call-1", &run, nil, 100, 20)
				h.say(t, workerproto.TypeProgress, &workerproto.ProgressBody{Kind: workerproto.ProgressWait, Summary: "等待模型", Cursor: 0})
				return
			}
			recordCall(t, f, "call-2", &run, nil, 50, 10)
			hostEnd(t, h, startOf(t, h), "sess-c", workerproto.EndCompleted, 0)
		}
	})
	task := f.submitManaged("轮次用量")
	id := task.ID
	_ = f.host(0)
	ctx := context.Background()
	waitHost(t, func() bool { c, _ := f.st.GetCall(ctx, "call-1"); return c != nil }, "第一代的调用已写上")
	if _, err := f.sched.Pause(ctx, id); err != nil {
		t.Fatalf("暂停失败：%v", err)
	}
	f.waitTask("轮次用量", func(*model.Task) bool { return f.task(id).State == model.TaskPaused }, "任务暂停")
	if b := bindingAt(t, f, id); b.InputTokens != 100 || b.OutputTokens != 20 || b.UsageUnverified != 0 {
		t.Errorf("第一代核实后轮次用量应为 100 / 20：%+v", b)
	}
	if _, err := f.sched.Resume(ctx, id); err != nil {
		t.Fatalf("继续失败：%v", err)
	}
	f.waitState("轮次用量", model.TaskDone)
	if b := bindingAt(t, f, id); b.InputTokens != 150 || b.OutputTokens != 30 || b.UsageUnverified != 0 {
		t.Errorf("两代核实后轮次用量应为 150 / 30：%+v", b)
	}
	runs, _ := f.st.ListRuns(ctx, id)
	if len(runs) != 2 {
		t.Fatalf("应有两代执行记录：%d", len(runs))
	}
	if wr := workerRunById(t, f, runs[0].RunID); wr.ReservedCount != 1 || wr.CallCount != 1 || wr.UsageReconcile != model.UsageReconcileOK {
		t.Errorf("第一代的对账应为 1 / 1 / ok：%+v", wr)
	}
	if wr := workerRunById(t, f, runs[1].RunID); wr.ReservedCount != 1 || wr.CallCount != 1 || wr.UsageReconcile != model.UsageReconcileOK {
		t.Errorf("第二代的对账应为 1 / 1 / ok：%+v", wr)
	}
	if got := f.task(id); got.InputTokens != 150 || got.OutputTokens != 30 {
		t.Errorf("任务级用量应为 150 / 30：%+v", got)
	}
}
