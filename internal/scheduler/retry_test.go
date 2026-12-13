package scheduler

// T132：等待与重试的单元测试，覆盖 spec US3 的场景 1 到 5、7 到 11 与 FR-121 到 FR-126。
// 用带存储的调度器与假进程：额度不足 → 等待额度 → 到点重试，全程用假时钟推进。

import (
	"context"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
)

const minMS = 60_000 // 1 分钟

// TestRetryEntersWaiting 覆盖场景 1、2：额度不足 → 等待额度，下次重试时刻 = 进入时刻 + 间隔，不占执行位。
func TestRetryEntersWaiting(t *testing.T) {
	ts := newTestSched(t)
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain() // 启动
	if ts.task(task.ID).State != model.TaskRunning {
		t.Fatalf("应先启动，得到 %s", ts.task(task.ID).State)
	}
	ts.quotaExit("a")

	got := ts.task(task.ID)
	if got.State != model.TaskWaitingQuota {
		t.Fatalf("额度不足后应进入等待额度，得到 %s", got.State)
	}
	if got.NextRetryAt == nil {
		t.Fatal("应有下次重试时刻")
	}
	interval := ts.mustSchedule().RetryIntervalMS
	if want := got.StateSince + interval; *got.NextRetryAt != want {
		t.Errorf("下次重试时刻应为进入时刻 + 间隔：得到 %d，想要 %d", *got.NextRetryAt, want)
	}
	if !got.QuotaBlocked {
		t.Error("进入等待额度后应在阻塞集合里（quota_blocked = 1）")
	}
	// 不占执行位：默认并发 3，另提交 3 个任务应全部启动
	for _, n := range []string{"b", "c", "d"} {
		ts.submit(n, model.TaskMedium)
	}
	ts.Drain()
	for _, n := range []string{"b", "c", "d"} {
		if ts.log.lastOf("full:"+n) == nil {
			t.Errorf("等待额度的任务不应占用执行位：%q 没被启动", n)
		}
	}
	// 事件写明原因
	if !ts.hasEvent(task.ID, model.TaskWaitingQuota, "额度不足") {
		t.Error("迁到等待额度的事件应写明额度不足")
	}
	// 执行记录：结束原因是 quota，细分是 key_threshold
	r := ts.runs(task.ID)[0]
	if r.EndReason != model.RunQuota || r.QuotaKind != model.QuotaKeyThreshold || r.FinishedAt == nil {
		t.Errorf("执行记录应为 quota/key_threshold 且已结束，得到 %+v", r)
	}
}

// mustSchedule 读当前的调度设置。
func (ts *testSched) mustSchedule() model.ScheduleSettings {
	st, err := ts.st.GetSettings(context.Background())
	if err != nil {
		ts.t.Fatal(err)
	}
	return st.Schedule
}

// TestRetryNotDueStaysWaiting：重试时刻没到之前一直是等待额度，不会被启动。
func TestRetryNotDueStaysWaiting(t *testing.T) {
	ts := newTestSched(t)
	if err := ts.setSchedule(shortIntervals); err != nil {
		t.Fatal(err)
	}
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	ts.quotaExit("a")
	due := *ts.task(task.ID).NextRetryAt

	ts.advanceTo(due - 1)
	ts.Drain()
	if ts.task(task.ID).State != model.TaskWaitingQuota || ts.log.starts() != 1 {
		t.Errorf("重试时刻没到不应重试：state=%s starts=%d", ts.task(task.ID).State, ts.log.starts())
	}
}

// TestRetryDueResumesSession 覆盖场景 5：重试时刻到了、有空闲执行位 → 启动并续接同一个会话，任务回到执行中。
func TestRetryDueResumesSession(t *testing.T) {
	ts := newTestSched(t)
	if err := ts.setSchedule(shortIntervals); err != nil {
		t.Fatal(err)
	}
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	// 第一次执行报告过会话标识，然后额度不足中断
	ts.lastProc("a").say(`{"type":"system","subtype":"init","session_id":"sess-a"}`)
	ts.quotaExit("a")
	due := *ts.task(task.ID).NextRetryAt

	ts.advanceTo(due)
	ts.Drain()
	got := ts.task(task.ID)
	if got.State != model.TaskRunning {
		t.Fatalf("重试时刻到了应回到执行中，得到 %s（原因 %v）", got.State, got.FailureReason)
	}
	if ts.log.starts() != 2 {
		t.Errorf("应启动第二次执行，得到 %d 次", ts.log.starts())
	}
	// 续接：启动参数含 --resume <会话标识>
	args := ts.log.args(1)
	if !hasArgPair(args, "--resume", "sess-a") {
		t.Errorf("重试应续接会话，启动参数应含 --resume sess-a，得到 %v", args)
	}
	// 执行记录标明续接
	runs := ts.runs(task.ID)
	if len(runs) != 2 || !runs[1].Resumed {
		t.Errorf("第二次执行记录应 resumed = 1，得到 %+v", runs)
	}
	if got.NextRetryAt != nil {
		t.Error("回到执行中后 next_retry_at 应清空")
	}
}

// advanceTo 把假时钟推进到墙钟时刻 at（Unix 毫秒）。
func (ts *testSched) advanceTo(at int64) {
	ts.advance(time.Duration(at-ts.clock.Now()) * time.Millisecond)
}

// TestRetryIntervalChanged 覆盖场景 3：间隔 30 分钟改 10 分钟后，已在等待的任务按新间隔重算（以进入等待的时刻为起点）。
func TestRetryIntervalChanged(t *testing.T) {
	ts := newTestSched(t)
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	entered := ts.task(task.ID).StateSince // 进入 running 的时刻；随后进入 waiting 的时刻另取
	_ = entered
	ts.quotaExit("a")
	entered = ts.task(task.ID).StateSince
	if got := *ts.task(task.ID).NextRetryAt; got != entered+30*minMS {
		t.Fatalf("默认间隔 30 分钟：下次重试应为进入时刻 + 30 分钟，得到差值 %d", got-entered)
	}

	// 改为 10 分钟（等待上限也得跟着合法：默认 12 小时 ≥ 20 分钟）
	if err := ts.setSchedule(func(s *model.ScheduleSettings) { s.RetryIntervalMS = 10 * minMS }); err != nil {
		t.Fatal(err)
	}
	ts.Drain()
	if got := *ts.task(task.ID).NextRetryAt; got != entered+10*minMS {
		t.Errorf("间隔改为 10 分钟后应以进入时刻为起点重算，得到差值 %d 毫秒", got-entered)
	}
}

// TestRetryDueRanksByPriority 覆盖场景 4：到点的任务按优先级与其他任务一起排序，不因到了时间而插队。
func TestRetryDueRanksByPriority(t *testing.T) {
	ts := newTestSched(t)
	if err := ts.setSchedule(func(s *model.ScheduleSettings) {
		shortIntervals(s)
		s.MaxConcurrent = 1
	}); err != nil {
		t.Fatal(err)
	}
	ts.Start()
	// low 执行一次后因额度不足进入等待（它的重试时刻随后到）
	low := ts.submit("low", model.TaskLow)
	ts.Drain()
	if ts.task(low.ID).State != model.TaskRunning {
		t.Fatalf("前置：low 应被启动，得到 %s", ts.task(low.ID).State)
	}
	ts.quotaExit("low")
	due := *ts.task(low.ID).NextRetryAt
	// 用 hold 占住唯一的执行位，此时提交的 high 只能排队（进入队列的时间晚于 low）
	ts.submit("hold", model.TaskMedium)
	high := ts.submit("high", model.TaskHigh)
	ts.Drain()
	if ts.task(high.ID).State != model.TaskQueued {
		t.Fatalf("前置：high 应在排队，得到 %s", ts.task(high.ID).State)
	}
	// 到点：low 回到队列。它比 high 先进入队列，但优先级更低
	ts.advanceTo(due)
	ts.Drain()
	if ts.task(low.ID).State != model.TaskQueued {
		t.Fatalf("前置：到点后 low 应回到排队，得到 %s", ts.task(low.ID).State)
	}
	if !ts.hasEvent(low.ID, model.TaskQueued, "重试时刻已到") {
		t.Error("应写事件「重试时刻已到」")
	}
	// 再提交一个中优先级任务：它进入队列的时间比 low 晚
	mid := ts.submit("mid", model.TaskMedium)
	// 执行位空出来：到点的 low 不因「到了时间」而插队——先按优先级（high、mid 都高于 low）
	ts.okExit("hold")
	if ts.task(high.ID).State != model.TaskRunning {
		t.Errorf("空出的执行位应先给更高优先级的 high：high=%s low=%s", ts.task(high.ID).State, ts.task(low.ID).State)
	}
	ts.okExit("high")
	if ts.task(mid.ID).State != model.TaskRunning {
		t.Fatalf("中优先级应先于到点的低优先级：mid=%s low=%s", ts.task(mid.ID).State, ts.task(low.ID).State)
	}
	// 同级按进入排队的先后：low 等待够久后按中优先级参与排序（FR-116），与此时新提交的中优先级任务相比，
	// 它进入队列更早，先被调度
	ts.advanceTo(ts.clock.Now() + ts.mustSchedule().LowMaxWaitMS + 1)
	late := ts.submit("late", model.TaskMedium)
	ts.Drain()
	ts.okExit("mid")
	if ts.task(low.ID).State != model.TaskRunning || ts.task(late.ID).State != model.TaskQueued {
		t.Errorf("同级应按进入排队的先后：low 先于 late，得到 low=%s late=%s", ts.task(low.ID).State, ts.task(late.ID).State)
	}
}

// TestRetryWaitLimitFails 覆盖场景 7：累计等待达到上限 → 失败，原因含「额度不足，已等待」，不再自动重试。
func TestRetryWaitLimitFails(t *testing.T) {
	ts := newTestSched(t)
	if err := ts.setSchedule(shortIntervals); err != nil {
		t.Fatal(err)
	}
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	ts.quotaExit("a")

	// 每次到点重试都仍受阻，直到累计等待达到上限（10 分钟）：循环推进
	for i := 0; i < 20; i++ {
		got := ts.task(task.ID)
		if got.State == model.TaskFailed {
			break
		}
		if got.State != model.TaskWaitingQuota {
			t.Fatalf("第 %d 轮：应为等待额度，得到 %s", i, got.State)
		}
		ts.advanceTo(*got.NextRetryAt)
		ts.Drain()
		if ts.task(task.ID).State == model.TaskRunning {
			ts.quotaExit("a")
			ts.Drain()
		}
	}
	got := ts.task(task.ID)
	if got.State != model.TaskFailed {
		t.Fatalf("累计等待达到上限应转为失败，得到 %s（已等 %d 毫秒）", got.State, got.WaitQuotaMS)
	}
	if got.FailureReason == nil || !strings.Contains(*got.FailureReason, "额度不足，已等待") {
		t.Errorf("失败原因应含「额度不足，已等待」，得到 %v", got.FailureReason)
	}
	starts := ts.log.starts()
	ts.advance(60 * time.Minute)
	ts.Drain()
	if ts.log.starts() != starts {
		t.Error("转为失败后不再自动重试")
	}
	// 让路的时间不计入：这里没有让路，等待时长应达到上限
	if got.WaitQuotaMS < ts.mustSchedule().QuotaWaitMaxMS {
		t.Errorf("累计等待应达到上限 %d，得到 %d", ts.mustSchedule().QuotaWaitMaxMS, got.WaitQuotaMS)
	}
}

// TestRetryCancelWhileWaiting 覆盖场景 9：等待期间取消 → 已取消，不再重试。
func TestRetryCancelWhileWaiting(t *testing.T) {
	ts := newTestSched(t)
	if err := ts.setSchedule(shortIntervals); err != nil {
		t.Fatal(err)
	}
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	ts.quotaExit("a")
	if ts.task(task.ID).State != model.TaskWaitingQuota {
		t.Fatal("前置：应在等待额度")
	}

	if _, err := ts.sched.Cancel(context.Background(), task.ID); err != nil {
		t.Fatal(err)
	}
	got := ts.task(task.ID)
	if got.State != model.TaskCancelled {
		t.Errorf("等待期间取消应为已取消，得到 %s", got.State)
	}
	if !ts.hasEvent(task.ID, model.TaskCancelled, "使用者取消") {
		t.Error("应写事件「使用者取消」")
	}
	ts.advance(8 * time.Hour)
	ts.Drain()
	if ts.log.starts() != 1 {
		t.Error("取消后不再重试")
	}
}

// TestRetryImmediateClearsNextRetry：使用者点「立即重试」→ 不等重试时刻，立刻按优先级排队。
func TestRetryImmediateClearsNextRetry(t *testing.T) {
	ts := newTestSched(t)
	if err := ts.setSchedule(func(s *model.ScheduleSettings) {
		shortIntervals(s)
		s.MaxConcurrent = 1
	}); err != nil {
		t.Fatal(err)
	}
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	ts.quotaExit("a")
	// 执行位被另一个任务占着，所以立即重试后它先排队
	ts.submit("hold", model.TaskMedium)
	ts.Drain()
	if ts.task(task.ID).NextRetryAt == nil {
		t.Fatal("前置：应有下次重试时刻")
	}

	if _, err := ts.sched.Retry(context.Background(), task.ID); err != nil {
		t.Fatal(err)
	}
	got := ts.task(task.ID)
	if got.State != model.TaskQueued || got.NextRetryAt != nil {
		t.Errorf("立即重试应回到排队并清空 next_retry_at，得到 state=%s next=%v", got.State, got.NextRetryAt)
	}
	if !ts.hasEvent(task.ID, model.TaskQueued, "立即重试") {
		t.Error("应写事件「使用者立即重试」")
	}
	// 时间没有推进，它已经在排队里了
	ts.okExit("hold")
	if ts.task(task.ID).State != model.TaskRunning {
		t.Errorf("执行位空出后应立刻启动（不等重试时刻），得到 %s", ts.task(task.ID).State)
	}
}

// TestRetrySurvivesRestart 覆盖场景 10：等待额度时重启 → 状态、下次重试时刻不变，重试时仍能续接会话。
func TestRetrySurvivesRestart(t *testing.T) {
	ts := newTestSched(t)
	if err := ts.setSchedule(shortIntervals); err != nil {
		t.Fatal(err)
	}
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	ts.lastProc("a").say(`{"type":"system","subtype":"init","session_id":"sess-a"}`)
	ts.quotaExit("a")
	before := ts.task(task.ID)
	if before.State != model.TaskWaitingQuota || before.NextRetryAt == nil {
		t.Fatalf("前置：应在等待额度，得到 %+v", before)
	}

	// 正常关闭再启动（同一份数据库）
	if err := ts.sched.Close(); err != nil {
		t.Fatal(err)
	}
	ts.restart()
	got := ts.task(task.ID)
	if got.State != model.TaskWaitingQuota || *got.NextRetryAt != *before.NextRetryAt {
		t.Errorf("重启后应仍是等待额度且重试时刻不变：得到 state=%s next=%v，想要 %s/%v",
			got.State, got.NextRetryAt, before.State, before.NextRetryAt)
	}
	ts.advanceTo(*got.NextRetryAt)
	ts.Drain()
	if ts.task(task.ID).State != model.TaskRunning {
		t.Fatalf("到点后应重试，得到 %s", ts.task(task.ID).State)
	}
	if args := ts.log.args(1); !hasArgPair(args, "--resume", "sess-a") {
		t.Errorf("重启后的重试仍应续接会话，得到 %v", args)
	}
}

// restart 关闭后用同一个存储与时钟再建一个调度器并启动（模拟 TGW 重启）。
func (ts *testSched) restart() {
	ts.t.Helper()
	ts.sched = New(Options{
		Store: ts.st, Clock: ts.clock, DataDir: ts.dir, BaseURL: "http://127.0.0.1:8787",
		Start: ts.log.start, Notify: func(id int64) { ts.notify(id) },
	})
	if err := ts.sched.Recover(context.Background()); err != nil {
		ts.t.Fatal(err)
	}
	ts.sched.Start()
	ts.t.Cleanup(func() { _ = ts.sched.Close() })
}

// waitStartsAfterRestart 等任务在重启后被调度器启动，**中途不递交任何事件**。
// Start 只「请求」跑第一轮，不保证测试读到状态时它已经跑完，所以要等；而「等」本身不能是 Tick/Drain
// ——那等于测试替调度器跑了第一轮，就测不出「启动后没人触发调度」这类缺陷（见 TestRestartRunsFirstPass）。
func (ts *testSched) waitRunning(prompt string) *model.Task {
	ts.t.Helper()
	return ts.waitTask(prompt, func(got *model.Task) bool { return got.State == model.TaskRunning }, "进入 running")
}

// TestRestartRunsFirstPass：进程重启后，恢复到排队的任务由调度器自己启动，不需要任何外部事件。
// 这是 SC-103「重启后一切恢复」的前提。循环起来后只是阻塞在 select 上等事件，而启动恢复
// （Recover）把任务放回排队这件事不产生事件——Start 必须自己跑第一轮，否则任务要等到下一件
// 不相关的事（新的提交、使用者的操作）才会被处理，队列里只有它时就一直躺在库里。
func TestRestartRunsFirstPass(t *testing.T) {
	ts := newTestSched(t)
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	// 正常关闭：执行中的任务回到排队
	if err := ts.sched.Close(); err != nil {
		t.Fatal(err)
	}
	ts.restart()
	// 中途不递交任何事件（不 Tick、不 Drain），只等调度器自己的推送
	if got := ts.waitRunning("a"); got.State != model.TaskRunning {
		t.Fatalf("重启后恢复的任务应由调度器自己启动，得到 %s", got.State)
	}
	if n := len(ts.runs(task.ID)); n != 2 {
		t.Errorf("重启后应新建一条执行记录（共 2 条），得到 %d", n)
	}
}

// TestRestartRunsDueRetry：重启时已经过了重试时刻的等待额度任务，同样由第一轮调度启动（不需要外部事件）。
func TestRestartRunsDueRetry(t *testing.T) {
	ts := newTestSched(t)
	if err := ts.setSchedule(shortIntervals); err != nil {
		t.Fatal(err)
	}
	ts.Start()
	ts.submit("a", model.TaskMedium)
	ts.Drain()
	ts.saySession("a", "sess-a")
	ts.quotaExit("a")
	// 关机期间时间过去了，早已过了重试时刻
	if err := ts.sched.Close(); err != nil {
		t.Fatal(err)
	}
	ts.advance(30 * time.Minute)
	ts.restart()
	// 中途不递交任何事件
	if got := ts.waitRunning("a"); got.State != model.TaskRunning {
		t.Fatalf("重启后已到期的重试应由调度器自己启动，得到 %s", got.State)
	}
	if args := ts.log.args(1); !hasArgPair(args, "--resume", "sess-a") {
		t.Errorf("重启后的重试应续接会话，得到 %v", args)
	}
}

// TestRetryAfterQuotaRestored 覆盖场景 11：等待期间额度补足 → 下一次重试推进到完成。
func TestRetryAfterQuotaRestored(t *testing.T) {
	ts := newTestSched(t)
	if err := ts.setSchedule(shortIntervals); err != nil {
		t.Fatal(err)
	}
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	ts.quotaExit("a")

	// 使用者补足了额度（这里不模拟具体操作，下一次执行不再受阻即可）
	ts.advanceTo(*ts.task(task.ID).NextRetryAt)
	ts.Drain()
	if ts.task(task.ID).State != model.TaskRunning {
		t.Fatalf("到点应重试，得到 %s", ts.task(task.ID).State)
	}
	ts.okExit("a")
	if got := ts.task(task.ID); got.State != model.TaskDone {
		t.Errorf("重试成功应完成，得到 %s（%v）", got.State, got.FailureReason)
	}
}

// TestRetryIntervalRejected：重试间隔为 0 或负数被拒绝保存，提示最小值 1 分钟。
func TestRetryIntervalRejected(t *testing.T) {
	ts := newTestSched(t)
	for _, v := range []int64{0, -1, -60_000, 59_999} {
		err := ts.setSchedule(func(s *model.ScheduleSettings) { s.RetryIntervalMS = v })
		if err == nil {
			t.Errorf("重试间隔 %d 应被拒绝", v)
			continue
		}
		if !strings.Contains(err.Error(), "1 分钟") {
			t.Errorf("错误应提示最小值 1 分钟，得到 %v", err)
		}
	}
	// 被拒后设置没变
	if got := ts.mustSchedule().RetryIntervalMS; got != 30*minMS {
		t.Errorf("被拒的修改不应生效，得到 %d", got)
	}
}

// TestRetryMonoSkewStillArmsTimer 回归真实进程演练暴露的定时漏洞：
// 墙钟到达 next_retry_at 时若单调时钟还差几毫秒（例如事务耗时或系统时间微前跳），
// promoteDue 按保守策略跳过本次重试，但下一轮定时器仍必须设在单调时钟满的那一刻，
// 绝不能因为 next_retry_at <= now 就漏设而睡死到等待上限（12 小时）。
func TestRetryMonoSkewStillArmsTimer(t *testing.T) {
	ts := newTestSched(t)
	if err := ts.setSchedule(shortIntervals); err != nil {
		t.Fatal(err)
	}
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	ts.quotaExit("a")

	got := ts.task(task.ID)
	if got.State != model.TaskWaitingQuota || got.NextRetryAt == nil {
		t.Fatalf("前置：应进入等待额度，得到 %s nextRetry=%v", got.State, got.NextRetryAt)
	}
	// 单调时钟只走 59.95 秒（还差 50ms），墙钟却微前跳 100ms 已越过 next_retry_at
	ts.clock.Advance(time.Minute - 50*time.Millisecond)
	ts.clock.SetWall(time.UnixMilli(*got.NextRetryAt + 50))
	ts.Drain()

	if st := ts.task(task.ID).State; st != model.TaskWaitingQuota {
		t.Fatalf("单调时长还差 50ms，保守策略下应仍在 waiting_quota，得到 %s", st)
	}
	now := ts.clock.Now()
	wantMax := now + 500 // 应设在约 now + 50ms，绝不是 10 分钟后的等待上限
	if ts.sched.nextWake <= 0 || ts.sched.nextWake > wantMax {
		t.Fatalf("墙钟已到但单调未满时，nextWake 仍应指向单调到期（约 %d），得到 %d（距今 %dms）",
			now+50, ts.sched.nextWake, ts.sched.nextWake-now)
	}

	// 再过 50ms 单调时长满，立即启动重试
	ts.clock.Advance(50 * time.Millisecond)
	ts.Drain()
	if st := ts.task(task.ID).State; st != model.TaskRunning {
		t.Fatalf("单调时长满后应立即重试启动，得到 %s", st)
	}
}

// hasArgPair 报告 args 里是否依次有 flag 与紧随其后的值 value。
func hasArgPair(args []string, flag, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}
