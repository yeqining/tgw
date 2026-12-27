package scheduler

// 受管执行的计时（契约 9.6）：运行中固化、回收补尾段、单调截止与剩余时限、新尝试归零、重启恢复。

import (
	"context"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workerproto"
)

// shortActiveTick 把运行中固化活动毫秒的间隔调短（默认 1 秒）。测试结束时还原。
func shortActiveTick(t *testing.T) {
	t.Helper()
	old := managedActiveTick
	managedActiveTick = 20 * time.Millisecond
	t.Cleanup(func() { managedActiveTick = old })
}

// waitingScript 让假宿主停在等模型上，按启动模式照协议来：
//   - new：握手后开会话（session 帧），收到指令（input）后发一条 progress{kind:"wait"}；
//   - continue：握手后不发 session，等 TGW 投递指令，然后发 progress{kind:"wait"}；
//   - resume：握手后自己接着跑（TGW 不发指令），直接发 progress{kind:"wait"}。
//
// 之后不再发帧。测试结束靠 obedient 的取消收尾或 Abandon 终止进程。
func waitingScript(t *testing.T) hostScript {
	t.Helper()
	wait := func(h *fakeHost) {
		h.say(t, workerproto.TypeProgress, &workerproto.ProgressBody{Kind: workerproto.ProgressWait, Summary: "等待模型", Cursor: 0})
	}
	return func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			switch startOf(t, h).Mode {
			case workerproto.ModeNew:
				hostSession(t, h, startOf(t, h), "sess-t")
			case workerproto.ModeResume:
				wait(h)
			}
		case workerproto.TypeInput:
			wait(h)
		}
	}
}

// hostSeen 报告假宿主是否收到过某类帧。
func hostSeen(h *fakeHost, typ string) bool {
	for _, fr := range h.sent() {
		if fr.Type == typ {
			return true
		}
	}
	return false
}

// setManagedMaxRun 给受管 agent 设置最长运行时长（毫秒）。
func setManagedMaxRun(t *testing.T, f *managedFixture, ms int64) {
	t.Helper()
	if _, err := f.st.UpdateAgent(context.Background(), f.agentID, store.AgentInput{Name: "ow", MaxRunMS: &ms}); err != nil {
		t.Fatalf("设置最长运行时长：%v", err)
	}
}

// bindingAt 读任务当前轮次的绑定。
func bindingAt(t *testing.T, f *managedFixture, id int64) *model.WorkerBinding {
	t.Helper()
	ctx := context.Background()
	wt, err := f.st.WorkerTaskTx(ctx, nil, id)
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.st.GetWorkerBindingTx(ctx, nil, id, wt.ExecutionRound)
	if err != nil || b == nil {
		t.Fatalf("读绑定失败：%v", err)
	}
	return b
}

// workerRunById 读一代进程的运行记录。
func workerRunById(t *testing.T, f *managedFixture, runID string) *model.WorkerRun {
	t.Helper()
	wr, err := f.st.GetWorkerRunTx(context.Background(), nil, runID)
	if err != nil || wr == nil {
		t.Fatalf("读运行记录 %s 失败：%v", runID, err)
	}
	return wr
}

// recoverAfterCrash 用同一个存储、假时钟与发行目录新建调度器并走启动恢复（Abandon 之后调用）。
func recoverAfterCrash(t *testing.T, f *managedFixture) {
	t.Helper()
	f.sched = New(Options{
		Store: f.st, Clock: f.clock, DataDir: f.testSched.dir, BaseURL: "http://127.0.0.1:8787",
		ManagedDir: f.dir, StartPipe: f.startPipe, VerifyManaged: func(string) error { return nil },
		Notify: func(id int64) { f.notify(id) },
	})
	if err := f.sched.Recover(context.Background()); err != nil {
		t.Fatalf("启动恢复失败：%v", err)
	}
	f.sched.Start()
	t.Cleanup(func() { _ = f.sched.Close() })
}

// TestManagedActiveMsPersistedWhileRunning：运行中按 ticker 固化活动毫秒（这一代的值与当前尝试的累计）。
// 进程回收时补齐尾段：把回收前的最后一段也算进去（契约 9.6）。
func TestManagedActiveMsPersistedWhileRunning(t *testing.T) {
	shortActiveTick(t)
	f := newManaged(t, waitingScript(t))
	task := f.submitManaged("计时固化")
	id := task.ID
	h := f.host(0)
	waitHost(t, func() bool { return hostSeen(h, workerproto.TypeInput) }, "宿主收到指令")
	ctx := context.Background()

	f.clock.Advance(1200 * time.Millisecond)
	waitHost(t, func() bool {
		wr, _ := f.st.LatestWorkerRunTx(ctx, nil, id)
		return wr != nil && wr.ActiveMs >= 1200
	}, "活动毫秒固化为 1200")
	if b := bindingAt(t, f, id); b.ActiveMs != 1200 || b.Attempt != 1 {
		t.Errorf("当前尝试的累计应为 1200 毫秒、尝试编号 1：%+v", b)
	}
	if wr, _ := f.st.LatestWorkerRunTx(ctx, nil, id); wr.ActiveMs != 1200 || wr.Attempt != 1 {
		t.Errorf("这一代的活动毫秒应为 1200、尝试编号 1：%+v", wr)
	}

	// 正常停止：回收时补齐尾段（回收时刻的单调读数）。
	f.clock.Advance(300 * time.Millisecond)
	if _, err := f.sched.Cancel(ctx, id); err != nil {
		t.Fatalf("取消失败：%v", err)
	}
	f.waitTask("计时固化", func(*model.Task) bool { return f.task(id).State == model.TaskCancelled }, "任务取消")
	if wr, _ := f.st.LatestWorkerRunTx(ctx, nil, id); wr.ActiveMs != 1500 {
		t.Errorf("回收后这一代的活动毫秒应补齐为 1500：%+v", wr)
	}
	if b := bindingAt(t, f, id); b.ActiveMs != 1500 {
		t.Errorf("回收后当前尝试的累计应为 1500：%+v", b)
	}
}

// TestManagedTimeoutUsesMonoDeadlineAndNewAttemptResetsActive：受管执行的时限按单调时钟扣（启动读数 + 剩余）。
// 超时按 002 的失败处理自动重试；失败重试是新尝试：attempt 加一、活动毫秒归零、预算继承。
func TestManagedTimeoutUsesMonoDeadlineAndNewAttemptResetsActive(t *testing.T) {
	const maxRun = int64(10000)
	f := newManaged(t, waitingScript(t))
	setManagedMaxRun(t, f, maxRun)
	task := f.submitManaged("受管超时")
	id := task.ID
	waitHost(t, func() bool { return hostSeen(f.host(0), workerproto.TypeInput) }, "宿主收到指令")
	ctx := context.Background()

	// 距时限还差 1 秒：仍是 running，进程没有被终止。
	f.clock.Advance(time.Duration(maxRun-1000) * time.Millisecond)
	f.sched.Tick()
	if got := f.task(id).State; got != model.TaskRunning {
		t.Fatalf("时限未到不应停：%s", got)
	}
	if f.host(0).terminated() {
		t.Fatal("时限未到不应终止宿主")
	}

	// 到时限：cancel{timeout}，宿主守约收尾 → 按超时失败 → 自动重试 → 新尝试。
	f.clock.Advance(1000 * time.Millisecond)
	f.sched.Tick()
	waitHost(t, func() bool { return f.hostCount() >= 2 }, "自动重试的第二次启动")
	waitHost(t, func() bool { return hostSeen(f.host(1), workerproto.TypeInput) }, "第二次启动收到指令")
	runs, err := f.st.ListRuns(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 || runs[0].EndReason != model.RunTimeout || !runs[1].IsAutoRetry {
		t.Fatalf("第一次应记为超时、第二次是自动重试：%+v", runs)
	}
	wr1 := workerRunById(t, f, runs[0].RunID)
	if wr1.SettleState != model.WorkerSettleConcluded || wr1.StopIntent != workerproto.CancelTimeout ||
		wr1.ActiveMs != maxRun || wr1.Attempt != 1 {
		t.Errorf("第一代：concluded、停止意图 timeout、活动 10000 毫秒、尝试 1：%+v", wr1)
	}
	b := bindingAt(t, f, id)
	if b.Attempt != 2 || b.ActiveMs != 0 {
		t.Errorf("失败重试是新尝试：尝试编号 2、活动毫秒归零：%+v", b)
	}
	if b.BudgetModel != 32 || b.BudgetTool != 64 || b.BudgetDebug != 3 || b.UsedModel != 0 {
		t.Errorf("新尝试的预算继承同一份：%+v", b)
	}
	wr2 := workerRunById(t, f, runs[1].RunID)
	if wr2.Attempt != 2 || wr2.Generation != 2 {
		t.Errorf("第二代尝试编号应为 2：%+v", wr2)
	}

	// 第二次也超时 → 转失败；这一代的活动毫秒是完整的 10000。
	f.clock.Advance(time.Duration(maxRun) * time.Millisecond)
	f.sched.Tick()
	f.waitTask("受管超时", func(*model.Task) bool { return f.task(id).State == model.TaskFailed }, "第二次超时后失败")
	wr2 = workerRunById(t, f, runs[1].RunID)
	if wr2.ActiveMs != maxRun || wr2.StopIntent != workerproto.CancelTimeout {
		t.Errorf("第二代超时后活动毫秒应为 10000：%+v", wr2)
	}
	if b := bindingAt(t, f, id); b.Attempt != 2 || b.ActiveMs != maxRun {
		t.Errorf("没有下一次重试时尝试仍为 2、累计 10000：%+v", b)
	}
}

// TestManagedResumeKeepsActiveMsAndRemainingTime：暂停再继续沿用同一尝试：已用活动毫秒不重置，
// 剩余时限从原来的时限里扣（契约 9.6：「超时不得借审批恢复绕过」）。超时后的自动重试才是新尝试。
func TestManagedResumeKeepsActiveMsAndRemainingTime(t *testing.T) {
	const maxRun = int64(10000)
	f := newManaged(t, waitingScript(t))
	setManagedMaxRun(t, f, maxRun)
	task := f.submitManaged("暂停续接")
	id := task.ID
	waitHost(t, func() bool { return hostSeen(f.host(0), workerproto.TypeInput) }, "宿主收到指令")
	ctx := context.Background()

	// 运行 4000 毫秒后手动暂停：这一代与当前尝试的累计都是 4000。
	f.clock.Advance(4000 * time.Millisecond)
	f.sched.Tick()
	if _, err := f.sched.Pause(ctx, id); err != nil {
		t.Fatalf("暂停失败：%v", err)
	}
	f.waitTask("暂停续接", func(*model.Task) bool { return f.task(id).State == model.TaskPaused }, "任务暂停")
	runs, _ := f.st.ListRuns(ctx, id)
	if len(runs) != 1 || runs[0].EndReason != model.RunPaused {
		t.Fatalf("暂停的一代应记为 paused：%+v", runs)
	}
	if wr := workerRunById(t, f, runs[0].RunID); wr.ActiveMs != 4000 {
		t.Errorf("暂停时这一代活动 4000 毫秒：%+v", wr)
	}
	if b := bindingAt(t, f, id); b.ActiveMs != 4000 || b.Attempt != 1 {
		t.Errorf("暂停后当前尝试累计 4000、尝试 1：%+v", b)
	}

	// 继续：同一尝试沿用已用的 4000 毫秒，剩余 6000；新的一代（generation 2）从零记这一代的值。
	if _, err := f.sched.Resume(ctx, id); err != nil {
		t.Fatalf("继续失败：%v", err)
	}
	waitHost(t, func() bool { return f.hostCount() >= 2 }, "继续后的第二代")
	waitHost(t, func() bool { return hostSeen(f.host(1), workerproto.TypeInput) }, "第二代收到指令")
	runs, _ = f.st.ListRuns(ctx, id)
	if len(runs) != 2 {
		t.Fatalf("应有两代执行记录：%d", len(runs))
	}
	wr2 := workerRunById(t, f, runs[1].RunID)
	if wr2.Generation != 2 || wr2.Attempt != 1 || wr2.ActiveMs != 0 {
		t.Errorf("继续沿用同一尝试，第二代从零计时：%+v", wr2)
	}
	// 剩余 6000 毫秒：差 1 毫秒到时限时仍在跑。
	f.clock.Advance(5999 * time.Millisecond)
	f.sched.Tick()
	if got := f.task(id).State; got != model.TaskRunning {
		t.Fatalf("剩余时限内不应停：%s", got)
	}
	f.clock.Advance(time.Millisecond)
	f.sched.Tick()
	waitHost(t, func() bool { return f.hostCount() >= 3 }, "超时后的自动重试")
	runs, _ = f.st.ListRuns(ctx, id)
	if len(runs) != 3 || runs[1].EndReason != model.RunTimeout {
		t.Fatalf("第二代应在剩余时限用完后超时：%+v", runs)
	}
	if wr := workerRunById(t, f, runs[1].RunID); wr.ActiveMs != 6000 {
		t.Errorf("第二代用了 6000 毫秒：%+v", wr)
	}
	// 超时后的自动重试是新尝试：归零。
	if b := bindingAt(t, f, id); b.Attempt != 2 || b.ActiveMs != 0 {
		t.Errorf("超时后的重试是新尝试（尝试 2、归零）：%+v", b)
	}
}

// TestManagedRemainingTimeExhaustedDoesNotLaunch：启动时剩余时限非正（使用者把 max_run_ms 调到低于已用活动时长）
// → 不启动进程，直接按超时裁决；随后 002 的自动重试是新尝试，从零计时限。
func TestManagedRemainingTimeExhaustedDoesNotLaunch(t *testing.T) {
	f := newManaged(t, waitingScript(t))
	setManagedMaxRun(t, f, 10000)
	task := f.submitManaged("时限已用完")
	id := task.ID
	waitHost(t, func() bool { return hostSeen(f.host(0), workerproto.TypeInput) }, "宿主收到指令")
	ctx := context.Background()
	f.clock.Advance(4000 * time.Millisecond)
	f.sched.Tick()
	if _, err := f.sched.Pause(ctx, id); err != nil {
		t.Fatalf("暂停失败：%v", err)
	}
	f.waitTask("时限已用完", func(*model.Task) bool { return f.task(id).State == model.TaskPaused }, "任务暂停")
	// 使用者把上限调到 2000 毫秒：当前尝试已用 4000，剩余为负。
	setManagedMaxRun(t, f, 2000)
	if _, err := f.sched.Resume(ctx, id); err != nil {
		t.Fatalf("继续失败：%v", err)
	}
	waitHost(t, func() bool { return f.hostCount() >= 2 }, "自动重试的第二次启动")
	waitHost(t, func() bool { return hostSeen(f.host(1), workerproto.TypeStart) }, "重试的宿主收到 start")
	runs, _ := f.st.ListRuns(ctx, id)
	if len(runs) != 3 {
		t.Fatalf("应有三次执行记录（暂停、未启动的超时、重试）：%d", len(runs))
	}
	if runs[1].EndReason != model.RunTimeout || !runs[2].IsAutoRetry {
		t.Errorf("第二次记超时、第三次是自动重试：%+v / %+v", runs[1], runs[2])
	}
	wr2 := workerRunById(t, f, runs[1].RunID)
	if wr2.SettleState != model.WorkerSettleConcluded || wr2.EndReceived || wr2.ExitCode != nil || wr2.ActiveMs != 0 {
		t.Errorf("时限用完未启动的一代：concluded、没有终帧与退出码、活动 0：%+v", wr2)
	}
	if wr2.Attempt != 1 || wr2.Generation != 2 {
		t.Errorf("沿用同一尝试 1、代次 2：%+v", wr2)
	}
	wr3 := workerRunById(t, f, runs[2].RunID)
	if wr3.Attempt != 2 {
		t.Errorf("超时后的重试是新尝试：%+v", wr3)
	}
	if b := bindingAt(t, f, id); b.Attempt != 2 || b.ActiveMs != 0 {
		t.Errorf("新尝试归零：%+v", b)
	}
	if got := f.task(id).State; got != model.TaskRunning {
		t.Errorf("重试应已启动：%s", got)
	}
}

// crashManaged 模拟 TGW 在受管宿主运行中被杀：调度器 Abandon（不走收尾流程、终止进程），等 serve goroutine 退出
// （它们还会写下 persistRun 的回收事实）。
func crashManaged(t *testing.T, f *managedFixture) {
	t.Helper()
	f.sched.Abandon()
	f.sched.wg.Wait()
}

// TestManagedRecoverWithoutReapedParksAtReconcile：TGW 在受管宿主还活着时被杀（这一代没有 reaped_at）。
// 重启恢复不把离线时长算进去：保留最后固化的 active_ms 作下界，worker_runs 收尾 reconcile，任务停在待核对，
// 不重启宿主（契约 9.6）。
func TestManagedRecoverWithoutReapedParksAtReconcile(t *testing.T) {
	shortActiveTick(t)
	f := newManaged(t, waitingScript(t))
	task := f.submitManaged("崩溃待核对")
	id := task.ID
	waitHost(t, func() bool { return hostSeen(f.host(0), workerproto.TypeInput) }, "宿主收到指令")
	ctx := context.Background()
	f.clock.Advance(3000 * time.Millisecond)
	waitHost(t, func() bool {
		wr, _ := f.st.LatestWorkerRunTx(ctx, nil, id)
		return wr != nil && wr.ActiveMs >= 3000
	}, "活动毫秒固化为 3000")
	crashManaged(t, f)
	// 模拟「进程还活着时 TGW 被杀」：库里这一代不应有 reaped_at。测试里 Abandon 之后 serve 的 persistRun
	// 会补写它（真实崩溃时进程随 TGW 一起消失，没有这一步），这里抹掉。
	runs, _ := f.st.ListRuns(ctx, id)
	if _, err := f.st.DB().ExecContext(ctx, `UPDATE worker_runs SET reaped_at = NULL WHERE run_id = ?`, runs[0].RunID); err != nil {
		t.Fatal(err)
	}
	recoverAfterCrash(t, f)

	if got := f.task(id).State; got != model.TaskPaused {
		t.Fatalf("恢复后任务应停在 paused，实测 %s", got)
	}
	runs, _ = f.st.ListRuns(ctx, id)
	if runs[0].EndReason != model.RunPaused || runs[0].FinishedAt == nil {
		t.Errorf("被打断的执行应补写结束，原因 paused：%+v", runs[0])
	}
	wr := workerRunById(t, f, runs[0].RunID)
	if wr.SettleState != model.WorkerSettleReconcile || wr.ReapedAt != nil || wr.ActiveMs != 3000 {
		t.Errorf("这一代应记 reconcile、没有 reaped_at、活动 3000 作下界：%+v", wr)
	}
	b := bindingAt(t, f, id)
	if b.WaitReason != model.WaitReconcile || b.WaitingGeneration == nil || *b.WaitingGeneration != 1 {
		t.Errorf("应记等待连接 reconcile（第 1 代）：%+v", b)
	}
	if wt, _ := f.st.WorkerTaskTx(ctx, nil, id); wt == nil || !wt.Pending {
		t.Errorf("worker_tasks 应为待处理：%+v", wt)
	}
	evs, _ := f.st.ListWorkerEventsTx(ctx, nil, id, 0, 200)
	found := false
	for _, e := range evs {
		if strings.Contains(e.Summary, "下界 3000 毫秒") && strings.Contains(e.Summary, "离线区间未计入") {
			found = true
		}
	}
	if !found {
		t.Errorf("事件应写明下界与未计入的离线区间：%+v", evs)
	}
	// 等待连接未解除：不重启宿主。
	if f.hostCount() != 1 {
		t.Errorf("停在待核对时不应重启宿主：%d 次启动", f.hostCount())
	}
}

// 有完成帧但没有裁决，不论用量是否核实都不能自动派发。对账异常只能记一次。
func TestManagedRecoverCompletedBeforeSettlement(t *testing.T) {
	for _, defect := range []bool{false, true} {
		name := "verified"
		if defect {
			name = "defect"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			f := newManaged(t, waitingScript(t))
			id := f.submitManaged("完成终帧后崩溃").ID
			waitHost(t, func() bool { return hostSeen(f.host(0), workerproto.TypeInput) }, "宿主收到指令")
			crashManaged(t, f)
			wr, err := f.st.LatestWorkerRunTx(ctx, nil, id)
			if err != nil || wr == nil || wr.ReapedAt == nil {
				t.Fatalf("缺少回收事实 %v %+v", err, wr)
			}
			end, received, code := string(workerproto.EndCompleted), true, 0
			if _, err := f.st.UpdateWorkerRunTx(ctx, nil, wr.RunID, store.WorkerRunPatch{EndStatus: &end, EndReceived: &received, ExitCode: &code}); err != nil {
				t.Fatal(err)
			}
			want := 0
			if defect {
				recordCall(t, f, "unreserved", &wr.RunID, nil, 50, 10)
				want = 1
			}
			recoverAfterCrash(t, f)
			b := bindingAt(t, f, id)
			if f.task(id).State != model.TaskPaused || b.WaitReason != model.WaitReconcile || b.UsageUnverified != want || f.sched.activeLowerBound(ctx, id, b) != nil || f.hostCount() != 1 {
				t.Fatalf("已回收的完成帧应停在核对，未核实代数应为 %d：%+v", want, b)
			}
		})
	}
}

// TestManagedRecoverReapedRunRefillsTailAndRequeues：进程已被回收、没有终帧、还没裁决就被杀（reaped_at 非空）。
// 计时可信：用 reaped_at − started_at 补足这一代的活动时长，然后照常按重启回排队（同一尝试，不消耗自动重试）。
func TestManagedRecoverReapedRunRefillsTailAndRequeues(t *testing.T) {
	shortActiveTick(t)
	f := newManaged(t, waitingScript(t))
	task := f.submitManaged("崩溃回收后")
	id := task.ID
	waitHost(t, func() bool { return hostSeen(f.host(0), workerproto.TypeInput) }, "宿主收到指令")
	ctx := context.Background()
	f.clock.Advance(3000 * time.Millisecond)
	waitHost(t, func() bool {
		wr, _ := f.st.LatestWorkerRunTx(ctx, nil, id)
		return wr != nil && wr.ActiveMs >= 3000
	}, "活动毫秒固化为 3000")
	// 墙钟比单调时钟多走 500 毫秒（模拟回收时刻在最后一次固化之后半秒）：回收时刻与启动时刻之差 3500。
	f.clock.SetWall(f.clock.NowTime().Add(500 * time.Millisecond))
	crashManaged(t, f)
	runs, _ := f.st.ListRuns(ctx, id)
	wr := workerRunById(t, f, runs[0].RunID)
	if wr.ReapedAt == nil || wr.ActiveMs != 3000 {
		t.Fatalf("前置：进程回收后应有 reaped_at、活动毫秒 3000：%+v", wr)
	}
	recoverAfterCrash(t, f)

	// 恢复后的第一轮调度会重新启动（resume 模式，上一代没有收到终帧）。
	waitHost(t, func() bool { return f.hostCount() >= 2 }, "恢复后的续接启动")
	waitHost(t, func() bool { return hostSeen(f.host(1), workerproto.TypeStart) }, "续接的宿主收到 start")
	runs, _ = f.st.ListRuns(ctx, id)
	if len(runs) != 2 || runs[0].EndReason != model.RunRestart || runs[1].IsAutoRetry {
		t.Fatalf("按重启回排队（不消耗自动重试）：%+v", runs)
	}
	wr = workerRunById(t, f, runs[0].RunID)
	if wr.ActiveMs != 3500 || wr.SettleState != model.WorkerSettleAborted {
		t.Errorf("这一代应按回收时刻补齐为 3500 毫秒、收尾 aborted：%+v", wr)
	}
	wr2 := workerRunById(t, f, runs[1].RunID)
	if wr2.Generation != 2 || wr2.Attempt != 1 || wr2.Mode != workerproto.ModeResume {
		t.Errorf("恢复后是同一尝试的第 2 代、resume 模式：%+v", wr2)
	}
	if b := bindingAt(t, f, id); b.ActiveMs != 3500 || b.Attempt != 1 {
		t.Errorf("当前尝试累计 3500、尝试 1：%+v", b)
	}
}

// TestManagedTimingMatchesSC511Timeline：按 SC-511 的那组数字走一遍——假时钟设置 60 秒，运行 20 秒、
// 等待 10 分钟、再运行 40 秒后超时。等待（这里是手动暂停）不计入活动时长；继续后沿用同一尝试，
// 剩余 40 秒用完才超时（契约 9.6）。
func TestManagedTimingMatchesSC511Timeline(t *testing.T) {
	const limit = 60 * time.Second
	f := newManaged(t, waitingScript(t))
	setManagedMaxRun(t, f, limit.Milliseconds())
	task := f.submitManaged("SC-511 计时")
	id := task.ID
	ctx := context.Background()
	waitHost(t, func() bool { return hostSeen(f.host(0), workerproto.TypeInput) }, "宿主收到指令")

	// 运行 20 秒。
	f.clock.Advance(20 * time.Second)
	f.sched.Tick()
	if got := f.task(id).State; got != model.TaskRunning {
		t.Fatalf("运行 20 秒不应停：%s", got)
	}
	// 等待 10 分钟：手动暂停，暂停期间假时钟走过 10 分钟。
	if _, err := f.sched.Pause(ctx, id); err != nil {
		t.Fatalf("暂停失败：%v", err)
	}
	f.waitTask("SC-511 计时", func(*model.Task) bool { return f.task(id).State == model.TaskPaused }, "任务暂停")
	f.clock.Advance(10 * time.Minute)
	f.sched.Tick()
	if got := f.task(id).State; got != model.TaskPaused {
		t.Fatalf("暂停 10 分钟后应仍是 paused：%s", got)
	}
	if b := bindingAt(t, f, id); b.ActiveMs != 20000 {
		t.Errorf("等待不计时：当前尝试的累计应仍是 20000 毫秒：%+v", b)
	}
	// 再运行 40 秒后超时：继续后沿用同一尝试，剩余 60 − 20 = 40 秒。
	if _, err := f.sched.Resume(ctx, id); err != nil {
		t.Fatalf("继续失败：%v", err)
	}
	waitHost(t, func() bool { return f.hostCount() >= 2 && hostSeen(f.host(1), workerproto.TypeInput) }, "继续后的第二代")
	f.clock.Advance(40*time.Second - time.Millisecond)
	f.sched.Tick()
	if got := f.task(id).State; got != model.TaskRunning {
		t.Fatalf("再运行 39.999 秒不应停：%s", got)
	}
	f.clock.Advance(time.Millisecond)
	f.sched.Tick()
	// 超时按 002 自动重试一次（新尝试）；等第三代起来再看前两代的记录。
	waitHost(t, func() bool { return f.hostCount() >= 3 }, "超时后的自动重试")
	runs, _ := f.st.ListRuns(ctx, id)
	if len(runs) != 3 || runs[0].EndReason != model.RunPaused || runs[1].EndReason != model.RunTimeout {
		t.Fatalf("应记为 暂停 → 超时 → 自动重试：%+v", runs)
	}
	if wr := workerRunById(t, f, runs[0].RunID); wr.ActiveMs != 20000 || wr.Attempt != 1 {
		t.Errorf("第一代运行 20 秒、尝试 1：%+v", wr)
	}
	if wr := workerRunById(t, f, runs[1].RunID); wr.ActiveMs != 40000 || wr.Attempt != 1 || wr.StopIntent != workerproto.CancelTimeout {
		t.Errorf("第二代再运行 40 秒后超时、仍是尝试 1：%+v", wr)
	}
	// 超时后的自动重试是新尝试：尝试编号 2、活动毫秒从零计（剩余时限重新给满）。
	if b := bindingAt(t, f, id); b.Attempt != 2 || b.ActiveMs != 0 {
		t.Errorf("超时后的自动重试是新尝试（尝试 2、活动毫秒归零）：%+v", b)
	}
}
