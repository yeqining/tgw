package scheduler

// 发送前闸门在 TGW 一侧的行为（契约第 9 节）：model.reserve 的预扣与应答、余额用尽后的裁决、
// 以及终帧 limited 几种 detail 的去向。假宿主按收到的 model.permit 决定下一步，一次只发一条预扣。

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/internal/workerproto"
)

// reserveOnce 让假宿主发一条 model.reserve（请求号与操作号都取自 op）。
func reserveOnce(t *testing.T, h *fakeHost, st workerproto.StartBody, op string) {
	t.Helper()
	h.say(t, workerproto.TypeModelReserve, &workerproto.ReserveBody{
		RequestID: "reserve-" + op, OperationID: op, SubmissionID: st.SubmissionID, Purpose: workerproto.PurposeInference,
	})
}

// countReservations 数这个任务的预扣记录。
func countReservations(t *testing.T, f *managedFixture, id int64) int {
	t.Helper()
	var n int
	if err := f.st.DB().QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM worker_reservations WHERE task_id = ?`, id).Scan(&n); err != nil {
		t.Fatalf("数预扣记录：%v", err)
	}
	return n
}

// TestManagedBudgetGateExhaustsAndParksOnBudget：宿主一次一次地请求，TGW 每次预扣一份并回扣减之后的余额；
// 32 份用完之后第 33 次不许可、原因写明是模型预算。宿主按预算耗尽收尾（终帧 limited、detail 是 tgw_budget、
// 退出 0）：任务停在已暂停，细因 budget，等人追加；运行记录是 concluded，不是核对。
func TestManagedBudgetGateExhaustsAndParksOnBudget(t *testing.T) {
	const shares = 32
	var permits []workerproto.PermitBody
	f := newManaged(t, exhaustingHost(t, "sess-b", &permits, 0))
	f.submitManaged("预算用尽")
	id := f.idOf("预算用尽")
	f.host(0)
	f.waitState("预算用尽", model.TaskPaused)

	if len(permits) != shares+1 {
		t.Fatalf("应收到 %d 条 model.permit（%d 次许可与 1 次拒绝），实际 %d", shares+1, shares, len(permits))
	}
	for i := 0; i < shares; i++ {
		p := permits[i]
		want := workerproto.Budget{Model: shares - i - 1, Tool: 64, Debug: 3}
		if !p.Allowed || p.Reason != "" || p.Remaining != want || p.OperationID != fmt.Sprintf("attempt_%d", i+1) {
			t.Errorf("第 %d 条 model.permit 应为许可、余额 %v：%+v", i+1, want, p)
		}
		if p.ReplyTo == 0 || p.RequestID != fmt.Sprintf("reserve-attempt_%d", i+1) {
			t.Errorf("第 %d 条 model.permit 应回应它答复的那一帧：%+v", i+1, p)
		}
	}
	if last := permits[shares]; last.Allowed || last.Reason != "model budget exhausted" || last.OperationID != "attempt_33" {
		t.Errorf("第 33 条应为不许可并说明是模型预算：%+v", last)
	}

	ctx := context.Background()
	wt, _ := f.st.WorkerTaskTx(ctx, nil, id)
	b, _ := f.st.GetWorkerBindingTx(ctx, nil, id, wt.ExecutionRound)
	if b == nil || b.WaitReason != model.WaitBudget || !b.Waiting() || !wt.Pending {
		t.Errorf("应停在等待追加预算（未解除的等待连接）：workerTask=%+v binding=%+v", wt, b)
	}
	if b != nil && (b.BudgetModel != shares || b.UsedModel != shares || b.UsedTool != 0 || b.UsedDebug != 0) {
		t.Errorf("预算与已用量应为模型 32 份、用 32：binding=%+v", b)
	}
	if n := countReservations(t, f, id); n != shares {
		t.Errorf("预扣记录应有 %d 行（被拒不写行），实际 %d", shares, n)
	}
	wr, _ := f.st.LatestWorkerRunTx(ctx, nil, id)
	if wr == nil || wr.SettleState != model.WorkerSettleConcluded || wr.EndStatus != string(workerproto.EndLimited) || !wr.EndReceived {
		t.Errorf("运行记录应为按终帧收尾（concluded）：%+v", wr)
	}
	if wr != nil && (wr.ExitCode == nil || *wr.ExitCode != 0) {
		t.Errorf("预算耗尽的退出码应是 0：%+v", wr)
	}
	if !f.hasEvent(id, model.TaskPaused, "追加预算") {
		t.Errorf("任务事件里应记下等待追加预算：%+v", f.events(id))
	}
	// 预算耗尽是确定的事实：不进核对，不产生待办与决定。
	if f.hasEvent(id, model.TaskPaused, "待核对") {
		t.Errorf("预算耗尽不应记成待核对：%+v", f.events(id))
	}
	evs, err := f.st.ListWorkerEventsTx(ctx, nil, id, 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Kind == model.WorkerEventInteraction || e.Kind == model.WorkerEventDecision {
			t.Errorf("预算拒绝不应产生 %s 事件：%+v", e.Kind, e)
		}
	}
	// 每次预扣各一条事件：32 次允许、1 次被拒。
	allowed, denied := 0, 0
	for _, e := range evs {
		if e.Kind != model.WorkerEventReserve {
			continue
		}
		if e.Summary == "预扣 model" {
			allowed++
		} else if e.Summary == "预扣被拒：model budget exhausted" {
			denied++
		}
	}
	if allowed != shares || denied != 1 {
		t.Errorf("预扣事件应为 %d 条允许、1 条被拒，实际 %d 与 %d", shares, allowed, denied)
	}
}

// TestManagedBudgetClaimWithoutDenialGoesToReconcile：宿主说预算耗尽（limited + tgw_budget），但 TGW 没有
// 以余额不足拒绝过预扣。两边的认识不一致，追加预算解决不了它：进核对，不停在等人追加预算上。
func TestManagedBudgetClaimWithoutDenialGoesToReconcile(t *testing.T) {
	const prompt = "冒称预算耗尽"
	cases := []struct {
		name string
		// reserve 在宿主收到指令时调用；nil 表示一次预扣都不发。
		reserve func(t *testing.T, h *fakeHost, st workerproto.StartBody)
	}{
		{name: "一次预扣都没有", reserve: nil},
		{name: "预扣都被许可", reserve: func(t *testing.T, h *fakeHost, st workerproto.StartBody) {
			reserveOnce(t, h, st, "attempt_1")
		}},
		{name: "拒绝的原因是提交号不符", reserve: func(t *testing.T, h *fakeHost, st workerproto.StartBody) {
			h.say(t, workerproto.TypeModelReserve, &workerproto.ReserveBody{
				RequestID: "reserve-x", OperationID: "attempt_x", SubmissionID: "sub-someone-else", Purpose: workerproto.PurposeInference,
			})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var permits []workerproto.PermitBody
			f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
				switch fr.Type {
				case workerproto.TypeStart:
					hostReady(t, h)
					hostSession(t, h, startOf(t, h), "sess-c")
				case workerproto.TypeInput:
					if tc.reserve == nil {
						hostEndDetail(t, h, startOf(t, h), "sess-c", workerproto.EndLimited, workerproto.DetailBudget, 0)
						return
					}
					tc.reserve(t, h, startOf(t, h))
				case workerproto.TypeModelPermit:
					var p workerproto.PermitBody
					if err := workerproto.DecodeBody(fr, &p); err != nil {
						t.Errorf("model.permit 帧不合法：%v", err)
						return
					}
					permits = append(permits, p)
					hostEndDetail(t, h, startOf(t, h), "sess-c", workerproto.EndLimited, workerproto.DetailBudget, 0)
				}
			})
			f.submitManaged(prompt)
			h := f.host(0)
			f.waitState(prompt, model.TaskPaused)
			assertBudgetReconcile(t, f, prompt, tc.name, "终帧报告预算耗尽")
			// 宿主是自己正常退出的（发了终帧、退出 0）：TGW 不终止它。
			if h.terminated() {
				t.Errorf("%s：宿主自己退出了，TGW 不应终止进程树", tc.name)
			}
			if tc.name == "拒绝的原因是提交号不符" {
				if len(permits) != 1 || permits[0].Allowed || permits[0].Reason != "submission mismatch" {
					t.Errorf("提交号不符应回一条不许可并说明原因：%+v", permits)
				}
			}
		})
	}
}

// assertBudgetReconcile 断言任务停在待核对（不是等待追加预算），且原因是 detail 里写的那一条。
// 与 assertReconcile 不同：这里宿主是按终帧正常收尾的，不要求进程树被终止。
func assertBudgetReconcile(t *testing.T, f *managedFixture, prompt, what, wantDetail string) {
	t.Helper()
	id := f.idOf(prompt)
	ctx := context.Background()
	wt, _ := f.st.WorkerTaskTx(ctx, nil, id)
	b, _ := f.st.GetWorkerBindingTx(ctx, nil, id, wt.ExecutionRound)
	if b == nil || b.WaitReason != model.WaitReconcile || !b.Waiting() || !wt.Pending {
		t.Errorf("%s：应停在待核对：workerTask=%+v binding=%+v", what, wt, b)
	}
	if !f.hasEvent(id, model.TaskPaused, "待核对") {
		t.Errorf("%s：任务事件里应记下待核对：%+v", what, f.events(id))
	}
	wr, _ := f.st.LatestWorkerRunTx(ctx, nil, id)
	if wr == nil || wr.SettleState != model.WorkerSettleReconcile {
		t.Errorf("%s：运行记录应为 reconcile：%+v", what, wr)
	} else if !strings.Contains(wr.SettleDetail, wantDetail) {
		t.Errorf("%s：核对原因应写明「%s」：%q", what, wantDetail, wr.SettleDetail)
	}
}

// TestManagedLimitedOtherDetailsGoToReconcile：终帧 limited 的其它几种——许可不确定（permit_uncertain）、
// 引擎自带的限制（model_call_limit、output_token_limit）、没有说明——都按原因核对（契约第 3 节、9.3）。
func TestManagedLimitedOtherDetailsGoToReconcile(t *testing.T) {
	for _, detail := range []string{workerproto.DetailUncertain, "model_call_limit", "output_token_limit", ""} {
		t.Run("detail="+detail, func(t *testing.T) {
			prompt := "达到限制 " + detail
			f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
				switch fr.Type {
				case workerproto.TypeStart:
					hostReady(t, h)
					hostSession(t, h, startOf(t, h), "sess-u")
				case workerproto.TypeInput:
					hostEndDetail(t, h, startOf(t, h), "sess-u", workerproto.EndLimited, detail, 0)
				}
			})
			f.submitManaged(prompt)
			f.host(0)
			f.waitState(prompt, model.TaskPaused)
			want := "受管引擎报告达到限制"
			if detail == workerproto.DetailUncertain {
				// 许可不确定归在「报告达到限制」这一支：宿主等不到应答，TGW 这边没有任何预扣记录可查。
				want = "受管引擎报告达到限制：permit_uncertain"
			}
			assertBudgetReconcile(t, f, prompt, "detail="+detail, want)
		})
	}
}

// TestManagedBudgetDeniedWithBadExitGoesToReconcile：终帧说预算耗尽、TGW 也拒绝过，但退出码不是 0。
// 没有可信的正常退出记录：进核对，不补成功，也不停在等人追加预算上。
func TestManagedBudgetDeniedWithBadExitGoesToReconcile(t *testing.T) {
	const prompt = "预算耗尽但退出异常"
	var permits []workerproto.PermitBody
	f := newManaged(t, exhaustingHost(t, "sess-v", &permits, 3))
	f.submitManaged(prompt)
	f.host(0)
	f.waitState(prompt, model.TaskPaused)
	if len(permits) != 33 || permits[32].Allowed {
		t.Fatalf("应当走到第 33 次被拒：实际 %d 条 model.permit", len(permits))
	}
	assertBudgetReconcile(t, f, prompt, prompt, "没有可信的正常退出记录")
}

// exhaustingHost 是一个「把模型预算用完」的假宿主脚本：收到指令后一次一次地发 model.reserve（每次等上一条的
// 许可，操作号是新的一次发送）；被拒之后按预算耗尽收尾（终帧 limited、detail 是 tgw_budget）并以 exitCode 退出。
// 收到的 model.permit 逐条追加到 permits。
func exhaustingHost(t *testing.T, sessionID string, permits *[]workerproto.PermitBody, exitCode int) hostScript {
	return func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), sessionID)
		case workerproto.TypeInput:
			reserveOnce(t, h, startOf(t, h), "attempt_1")
		case workerproto.TypeModelPermit:
			var p workerproto.PermitBody
			if err := workerproto.DecodeBody(fr, &p); err != nil {
				t.Errorf("model.permit 帧不合法：%v", err)
				return
			}
			*permits = append(*permits, p)
			if p.Allowed {
				// 还有余额：再请求一次（操作号是新的一次发送）
				reserveOnce(t, h, startOf(t, h), fmt.Sprintf("attempt_%d", len(*permits)+1))
				return
			}
			// 被拒：引擎按预算耗尽收尾
			hostEndDetail(t, h, startOf(t, h), sessionID, workerproto.EndLimited, workerproto.DetailBudget, exitCode)
		}
	}
}

// TestManagedReserveReplayReadsBackTheOriginalPermit：同一个操作号再问一次（新的请求号），读回原来的允许，
// 余额不再减、不新建预扣记录（契约 9.5 的崩溃窗口：许可送达之前 TGW 崩溃，重放不能重新扣）。
func TestManagedReserveReplayReadsBackTheOriginalPermit(t *testing.T) {
	const prompt = "重放预扣"
	var permits []workerproto.PermitBody
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), "sess-r")
		case workerproto.TypeInput:
			// 第一次请求；许可到达后再用新的请求号问同一个操作号两次。
			reserveOnce(t, h, startOf(t, h), "attempt_1")
		case workerproto.TypeModelPermit:
			var p workerproto.PermitBody
			if err := workerproto.DecodeBody(fr, &p); err != nil {
				t.Errorf("model.permit 帧不合法：%v", err)
				return
			}
			permits = append(permits, p)
			switch len(permits) {
			case 1, 2:
				h.say(t, workerproto.TypeModelReserve, &workerproto.ReserveBody{
					RequestID: fmt.Sprintf("reserve-replay-%d", len(permits)), OperationID: "attempt_1", // 第 1、2 次重放
					SubmissionID: startOf(t, h).SubmissionID, Purpose: workerproto.PurposeInference,
				})
			default:
				hostEnd(t, h, startOf(t, h), "sess-r", workerproto.EndCompleted, 0)
			}
		}
	})
	task := f.submitManaged(prompt)
	id := task.ID
	f.host(0)
	f.waitState(prompt, model.TaskDone)

	if len(permits) != 3 {
		t.Fatalf("应有 3 条 model.permit（首次与两次重放），实际 %d", len(permits))
	}
	for i, p := range permits {
		if !p.Allowed || p.Remaining != (workerproto.Budget{Model: 31, Tool: 64, Debug: 3}) {
			t.Errorf("第 %d 条 model.permit 应为许可、余额 31/64/3（重放不重扣）：%+v", i+1, p)
		}
	}
	if permits[1].RequestID != "reserve-replay-1" || permits[2].RequestID != "reserve-replay-2" {
		t.Errorf("每条许可应回显它答复的那个请求号：%+v", permits)
	}
	if n := countReservations(t, f, id); n != 1 {
		t.Errorf("重放不应新建预扣记录，应有 1 行，实际 %d", n)
	}
	wt, _ := f.st.WorkerTaskTx(context.Background(), nil, id)
	if b, _ := f.st.GetWorkerBindingTx(context.Background(), nil, id, wt.ExecutionRound); b == nil || b.UsedModel != 1 {
		t.Errorf("重放不应重复扣减，已用量应为 1：binding=%+v", b)
	}
}

// TestManagedReserveWithForeignSubmissionIsDenied：提交号不是本次启动的，不许可并说明原因；不扣、不写预扣记录；
// 拒绝不中断执行，回合照常走到终帧。
func TestManagedReserveWithForeignSubmissionIsDenied(t *testing.T) {
	const prompt = "提交号不符"
	var permit *workerproto.PermitBody
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), "sess-f")
		case workerproto.TypeInput:
			h.say(t, workerproto.TypeModelReserve, &workerproto.ReserveBody{
				RequestID: "reserve-x", OperationID: "attempt_x", SubmissionID: "sub-someone-else", Purpose: workerproto.PurposeInference,
			})
		case workerproto.TypeModelPermit:
			permit = &workerproto.PermitBody{}
			if err := workerproto.DecodeBody(fr, permit); err != nil {
				t.Errorf("model.permit 帧不合法：%v", err)
			}
			hostEnd(t, h, startOf(t, h), "sess-f", workerproto.EndCompleted, 0)
		}
	})
	task := f.submitManaged(prompt)
	id := task.ID
	f.host(0)
	f.waitState(prompt, model.TaskDone)
	if permit == nil {
		t.Fatal("没有收到 model.permit")
	}
	if permit.Allowed || permit.Reason != "submission mismatch" || permit.OperationID != "attempt_x" || permit.Remaining != (workerproto.Budget{}) {
		t.Errorf("提交号不符应不许可、说明原因、不带余额：%+v", permit)
	}
	wt, _ := f.st.WorkerTaskTx(context.Background(), nil, id)
	if b, _ := f.st.GetWorkerBindingTx(context.Background(), nil, id, wt.ExecutionRound); b == nil || b.UsedModel != 0 || countReservations(t, f, id) != 0 {
		t.Errorf("不许可的预扣不扣、不写预扣记录：binding=%+v", b)
	}
}

// TestManagedReserveAfterCancelIsNotAnswered：调度器要求停止之后宿主又发来一条 model.reserve。TGW 不回应
// （契约 9.4：发 cancel 之后不再回应新的预扣），不写预扣记录、不扣。不回一条「不许可」是有意的：宿主把
// allowed:false 一律当作预算不足，会给一次正在被取消的执行留下「预算拒绝」的假象。
func TestManagedReserveAfterCancelIsNotAnswered(t *testing.T) {
	const prompt = "取消后的预扣"
	// 宿主收到 cancel 之后发一条预扣，过一小会儿再守约收尾，看这段时间里 TGW 会不会回 model.permit。
	// 等待放在单独的 goroutine 里：脚本是读线程同步调用的，在它里面睡会挡住读线程，TGW 回的帧要等收尾之后
	// 才被读到——那时 stdin 已经关了，回没回都看不见（2026-12-23 反向验证时发现这个盲点）。
	const settle = 700 * time.Millisecond
	// permits 在读线程（脚本）里加、在测试线程里读。
	var permits int32
	f := newManagedRaw(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), "sess-s")
		case workerproto.TypeInput:
			reserveOnce(t, h, startOf(t, h), "attempt_1")
		case workerproto.TypeModelPermit:
			atomic.AddInt32(&permits, 1)
		case workerproto.TypeCancel:
			h.say(t, workerproto.TypeModelReserve, &workerproto.ReserveBody{
				RequestID: "reserve-late", OperationID: "attempt_late", SubmissionID: startOf(t, h).SubmissionID,
				Purpose: workerproto.PurposeInference,
			})
			// 这段时间远小于 managedCancelGrace（10 秒）。读线程继续把 TGW 的帧交给脚本：TGW 真回了许可，这里会数到。
			// 不能在脚本里睡：脚本由读线程同步调用，睡着的读线程读不到 TGW 的回帧。
			go func() {
				time.Sleep(settle)
				hostEnd(t, h, startOf(t, h), "sess-s", workerproto.EndCancelled, 0)
			}()
		}
	})
	task := f.submitManaged(prompt)
	id := task.ID
	f.host(0)
	// 第一条预扣已经被答复（所以它已经发出去了），这时才取消。
	waitHost(t, func() bool { return atomic.LoadInt32(&permits) >= 1 }, "第一条预扣被答复")
	if _, err := f.sched.Cancel(context.Background(), id); err != nil {
		t.Fatalf("取消失败：%v", err)
	}
	f.waitTask(prompt, func(*model.Task) bool { return f.task(id).State == model.TaskCancelled }, "任务取消")

	if got := atomic.LoadInt32(&permits); got != 1 {
		t.Errorf("只应答复取消之前的那一条预扣（1 条 model.permit），实际 %d 条", got)
	}
	// 宿主是自己收尾退出的，没有被 TGW 终止。
	if f.host(0).terminated() {
		t.Error("守约收尾的宿主不应被 TGW 终止")
	}
	if n := countReservations(t, f, id); n != 1 {
		t.Errorf("取消之后的预扣不写预扣记录，应有 1 行，实际 %d", n)
	}
	ctx := context.Background()
	// 运行记录按终帧收尾（concluded），不是协议错误。
	if wr, _ := f.st.LatestWorkerRunTx(ctx, nil, id); wr == nil || !wr.EndReceived || wr.SettleState != model.WorkerSettleConcluded {
		t.Errorf("运行记录应按终帧收尾（concluded）：%+v", wr)
	}
	wt, _ := f.st.WorkerTaskTx(ctx, nil, id)
	if b, _ := f.st.GetWorkerBindingTx(ctx, nil, id, wt.ExecutionRound); b == nil || b.UsedModel != 1 {
		t.Errorf("取消之后的预扣不扣，已用量应为 1：binding=%+v", b)
	}
	// 事件里留下了这一条「没有处理」的预扣。
	evs, err := f.st.ListWorkerEventsTx(ctx, nil, id, 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	var noted int
	for _, e := range evs {
		if e.Kind == model.WorkerEventReserve && strings.Contains(e.Summary, "调度器已要求停止") {
			noted++
		}
	}
	if noted != 1 {
		t.Errorf("应有一条「预扣没有处理：调度器已要求停止」的事件，实际 %d 条", noted)
	}
}
