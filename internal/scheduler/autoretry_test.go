package scheduler

// T138：自动重试的单元测试，覆盖 spec US3 场景 13、14 与 FR-144。
// 其他失败（崩溃、代码问题、超时、启动失败）自动重试一次：不必等重试间隔、续接会话、执行记录标明
// is_auto_retry；第二次仍失败转「失败」。额度不足不消耗这次机会；手动重试清零；重启不消耗。

import (
	"context"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/internal/store"
)

// autoRetryIsUsed 报告任务的自动重试机会是否已用（auto_retry_count = 1）。
func autoRetryIsUsed(t *model.Task) bool { return t.AutoRetryCount == 1 }

// TestAutoRetryOnceAfterCrash 覆盖场景 13：崩溃后自动重试一次，不等重试间隔，续接会话，执行记录标明 is_auto_retry。
func TestAutoRetryOnceAfterCrash(t *testing.T) {
	ts := newTestSched(t)
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	started := ts.clock.Now()
	ts.saySession("a", "sess-a")
	ts.crashExit("a")

	// 立刻回到执行中（时钟没有推进：不等重试间隔）
	if ts.clock.Now() != started {
		t.Fatalf("测试不应推进时钟，得到 %d ≠ %d", ts.clock.Now(), started)
	}
	got := ts.task(task.ID)
	if got.State != model.TaskRunning {
		t.Fatalf("其他失败后应立刻自动重试，得到 %s（%v）", got.State, got.FailureReason)
	}
	if !autoRetryIsUsed(got) {
		t.Errorf("自动重试后 auto_retry_count 应为 1，得到 %d", got.AutoRetryCount)
	}
	if ts.log.starts() != 2 {
		t.Errorf("应有两次启动，得到 %d", ts.log.starts())
	}
	// 续接会话
	if args := ts.log.args(1); !hasArgPair(args, "--resume", "sess-a") {
		t.Errorf("自动重试应续接会话，得到 %v", args)
	}
	// 执行记录：第一次 agent_failed，第二次 is_auto_retry = 1
	runs := ts.runs(task.ID)
	if len(runs) != 2 {
		t.Fatalf("应有两条执行记录，得到 %d", len(runs))
	}
	if r := runs[0]; r.EndReason != model.RunAgentFailed || r.FinishedAt == nil || r.ExitCode == nil || *r.ExitCode != 2 {
		t.Errorf("第一次执行应为 agent_failed、退出码 2，得到 %+v", r)
	}
	if r := runs[1]; !r.IsAutoRetry || !r.Resumed {
		t.Errorf("自动重试的执行记录应 is_auto_retry = 1 且 resumed = 1，得到 %+v", r)
	}
	// 事件：running → queued（自动重试）→ running
	if !ts.hasEvent(task.ID, model.TaskQueued, "退出码 2") {
		t.Error("应写事件说明失败原因（含退出码）")
	}
	// 第二次成功 → 完成
	ts.saySession("a", "sess-a")
	ts.okExit("a")
	if got := ts.task(task.ID); got.State != model.TaskDone {
		t.Errorf("自动重试成功应完成，得到 %s", got.State)
	}
}

// TestAutoRetrySecondFailureFails：第二次仍失败 → 转失败，原因记录退出码与输出末尾。
func TestAutoRetrySecondFailureFails(t *testing.T) {
	ts := newTestSched(t)
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	ts.saySession("a", "sess-a")
	ts.crashExit("a")
	if ts.task(task.ID).State != model.TaskRunning {
		t.Fatalf("前置：应已自动重试，得到 %s", ts.task(task.ID).State)
	}
	// 第二次：输出末尾有一段报错，然后又崩溃
	ts.proc("a").sayErr("FAIL: TestFoo (0.01s)")
	ts.proc("a").say("panic: something broke")
	ts.exitWith("a", 1)

	got := ts.task(task.ID)
	if got.State != model.TaskFailed {
		t.Fatalf("第二次失败应转为失败，得到 %s", got.State)
	}
	if got.FailureReason == nil {
		t.Fatal("失败任务应有 failure_reason")
	}
	reason := *got.FailureReason
	if !strings.Contains(reason, "退出码 1") || !strings.Contains(reason, "输出末尾") {
		t.Errorf("失败原因应记录退出码与输出末尾，得到 %q", reason)
	}
	if !strings.Contains(*got.FailureReason, "panic: something broke") || !strings.Contains(*got.FailureReason, "TestFoo") {
		t.Errorf("输出末尾应包含标准输出与标准错误的最后几行，得到 %v", got.FailureReason)
	}
	if ts.log.starts() != 2 {
		t.Errorf("不应再重试，得到 %d 次启动", ts.log.starts())
	}
	// 执行记录的 output_tail 也写上了
	if r := ts.runs(task.ID)[1]; !strings.Contains(r.OutputTail, "panic: something broke") {
		t.Errorf("执行记录的输出末尾应包含最后几行，得到 %q", r.OutputTail)
	}
	// 看板能分清：事件里标明这是第二次失败
	if !ts.hasEvent(task.ID, model.TaskFailed, "退出码 1") {
		t.Error("应写事件「running → failed」并说明原因")
	}
}

// TestAutoRetryExhaustedFailsDirectly 覆盖场景 14：已用过自动重试的任务再次因非额度原因失败 → 直接转失败。
func TestAutoRetryExhaustedFailsDirectly(t *testing.T) {
	ts := newTestSched(t)
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	ts.crashExit("a")
	ts.crashExit("a")
	if ts.task(task.ID).State != model.TaskFailed {
		t.Fatalf("第二次失败应转失败，得到 %s", ts.task(task.ID).State)
	}
	// 失败后不再有任何启动
	ts.advance(2 * time.Hour)
	ts.Drain()
	if ts.log.starts() != 2 {
		t.Errorf("已用过自动重试的任务不应再重试，得到 %d 次启动", ts.log.starts())
	}
	if n := len(ts.runs(task.ID)); n != 2 {
		t.Errorf("应只有两条执行记录，得到 %d", n)
	}
}

// TestAutoRetryQuotaDoesNotConsume：自动重试的那一次赶上额度不足 → 不消耗机会：进等待额度，auto_retry_count 不变，
// 之后仍享有那一次自动重试（规格 Edge Cases）。
func TestAutoRetryQuotaDoesNotConsume(t *testing.T) {
	ts := newTestSched(t)
	if err := ts.setSchedule(shortIntervals); err != nil {
		t.Fatal(err)
	}
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	ts.saySession("a", "sess-a")
	ts.crashExit("a") // 用掉…还没有：自动重试的那次还没结束
	if !autoRetryIsUsed(ts.task(task.ID)) {
		t.Fatal("前置：自动重试计数应为 1")
	}
	// 自动重试的那一次赶上额度不足
	ts.quotaExit("a")
	got := ts.task(task.ID)
	if got.State != model.TaskWaitingQuota {
		t.Fatalf("应进入等待额度，得到 %s", got.State)
	}
	if got.AutoRetryCount != 1 {
		t.Errorf("额度不足不消耗自动重试机会：auto_retry_count 应保持 1，得到 %d", got.AutoRetryCount)
	}
	// 到点重试：这一次是「自动重试的那一次」的延续，仍标 is_auto_retry；它若再因其他原因失败才转失败
	ts.advanceTo(*got.NextRetryAt)
	ts.Drain()
	runs := ts.runs(task.ID)
	if len(runs) != 3 || !runs[2].IsAutoRetry {
		t.Errorf("到点后的重试仍属于自动重试，得到 %+v", runs)
	}
	ts.saySession("a", "sess-a")
	ts.crashExit("a")
	if ts.task(task.ID).State != model.TaskFailed {
		t.Errorf("自动重试的那一次最终以其他失败结束 → 转失败，得到 %s", ts.task(task.ID).State)
	}
}

// TestAutoRetryManualRetryResets 覆盖 US4 场景 6：手动重试失败的任务 → 计数清零、手动重试次数加 1，又享有一次自动重试。
func TestAutoRetryManualRetryResets(t *testing.T) {
	ts := newTestSched(t)
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	ts.crashExit("a")
	ts.crashExit("a")
	if ts.task(task.ID).State != model.TaskFailed {
		t.Fatalf("前置：应为失败，得到 %s", ts.task(task.ID).State)
	}
	if _, err := ts.sched.Retry(context.Background(), task.ID); err != nil {
		t.Fatal(err)
	}
	got := ts.task(task.ID)
	if got.State != model.TaskQueued && got.State != model.TaskRunning {
		t.Fatalf("手动重试应回到排队，得到 %s", got.State)
	}
	if got.AutoRetryCount != 0 || got.ManualRetryCount != 1 || got.FailureReason != nil {
		t.Errorf("手动重试后应 auto_retry_count = 0、manual_retry_count = 1、清空失败原因，得到 auto=%d manual=%d reason=%v",
			got.AutoRetryCount, got.ManualRetryCount, got.FailureReason)
	}
	// 再次失败：又享有一次自动重试
	ts.Drain()
	ts.crashExit("a")
	if ts.task(task.ID).State != model.TaskRunning {
		t.Errorf("手动重试后仍享有一次自动重试，得到 %s", ts.task(task.ID).State)
	}
	// 这次执行不是自动重试（is_auto_retry = 0）
	if r := ts.runs(task.ID)[2]; r.IsAutoRetry {
		t.Errorf("手动重试后的第一次执行不应标 is_auto_retry：%+v", r)
	}
}

// TestAutoRetrySurvivesRestart：重启不消耗自动重试机会（FR-126）。
func TestAutoRetrySurvivesRestart(t *testing.T) {
	ts := newTestSched(t)
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	ts.saySession("a", "sess-a")
	ts.crashExit("a") // 自动重试已用：auto_retry_count = 1，第二次执行进行中
	if !autoRetryIsUsed(ts.task(task.ID)) {
		t.Fatal("前置：auto_retry_count 应为 1")
	}
	// 正常关闭：执行中的任务回到排队，计数不变
	if err := ts.sched.Close(); err != nil {
		t.Fatal(err)
	}
	ts.restart()
	got := ts.task(task.ID)
	if got.State != model.TaskQueued && got.State != model.TaskRunning {
		t.Fatalf("重启后应回到排队（或已重新启动），得到 %s", got.State)
	}
	if got.AutoRetryCount != 1 {
		t.Errorf("重启不消耗自动重试机会：auto_retry_count 应保持 1，得到 %d", got.AutoRetryCount)
	}
	// 执行记录的结束原因是「进程重启」
	if r := ts.runs(task.ID)[1]; r.EndReason != model.RunRestart {
		t.Errorf("被打断的执行记录应写 end_reason = restart，得到 %+v", r)
	}
	// 重启后再失败 → 直接转失败（机会已经用过）
	ts.Drain()
	if ts.task(task.ID).State != model.TaskRunning {
		t.Fatalf("前置：应已重新启动，得到 %s", ts.task(task.ID).State)
	}
	ts.saySession("a", "sess-a")
	ts.crashExit("a")
	if ts.task(task.ID).State != model.TaskFailed {
		t.Errorf("重启不返还自动重试机会：再失败应转失败，得到 %s", ts.task(task.ID).State)
	}
}

// TestAutoRetryTwiceTimeoutFails：超过 max_run_ms 按其他失败处理（自动重试一次）；连续两次超时转失败。
//
// 同步点说明：超时终止后，进程的退出报告是读 goroutine 读到 EOF 后异步入队的，Drain 返回时不保证
// 已处理完；处理完（conclude）后自动重试会立刻启动一个新的进程。所以这里不能用 settle()（等到空闲）
// ——重试的进程本来就在跑，永远等不到空闲；用「第 2 条执行记录建成」作为「第一次已处理完、重试已启动」。
func TestAutoRetryTwiceTimeoutFails(t *testing.T) {
	ts := newTestSched(t)
	maxRun := int64(5_000)
	if err := ts.setSchedule(func(s *model.ScheduleSettings) { shortIntervals(s) }); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.st.UpdateAgent(context.Background(), ts.agentID, ts.storeAgentInput(maxRun)); err != nil {
		t.Fatal(err)
	}
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	if ts.task(task.ID).State != model.TaskRunning {
		t.Fatalf("前置：应已启动，得到 %s", ts.task(task.ID).State)
	}
	if p := ts.procN("a", 0); p.terminated() {
		t.Fatal("前置：进程不应已结束")
	}

	// 超过最长运行时长：调度器终止进程，这次执行按其他失败处理 → 自动重试
	ts.advance(time.Duration(maxRun) * time.Millisecond)
	ts.Drain()
	ts.waitRunCount("a", 2) // 第一次的退出报告已处理，自动重试已启动
	if !ts.procN("a", 0).terminated() {
		t.Fatal("超过最长运行时长的进程应被终止")
	}
	runs := ts.runs(task.ID)
	if runs[0].EndReason != model.RunTimeout || runs[0].FinishedAt == nil {
		t.Fatalf("第一次执行应记为 timeout 且已结束，得到 %+v", runs[0])
	}
	got := ts.task(task.ID)
	if got.State != model.TaskRunning {
		t.Fatalf("超时按其他失败处理，应已自动重试，得到 %s", got.State)
	}
	if !autoRetryIsUsed(got) {
		t.Errorf("超时应消耗自动重试机会，得到 auto_retry_count = %d", got.AutoRetryCount)
	}
	if !runs[1].IsAutoRetry {
		t.Errorf("超时后的重试应标 is_auto_retry，得到 %+v", runs[1])
	}

	// 第二次也超时 → 转失败，原因「超过最长运行时长」
	if ts.procN("a", 1).terminated() {
		t.Fatal("前置：自动重试的进程不应已结束")
	}
	ts.advance(time.Duration(maxRun) * time.Millisecond)
	ts.Drain()
	ts.waitState("a", model.TaskFailed)
	got = ts.task(task.ID)
	if got.FailureReason == nil || !strings.Contains(*got.FailureReason, "超过最长运行时长") {
		t.Errorf("失败原因应写明超过最长运行时长，得到 %v", got.FailureReason)
	}
	if !ts.procN("a", 1).terminated() {
		t.Error("第二次超时的进程也应被终止")
	}
	if ts.log.starts() != 2 {
		t.Errorf("不应再重试，得到 %d 次启动", ts.log.starts())
	}
	runs = ts.runs(task.ID)
	if runs[1].EndReason != model.RunTimeout || runs[1].FinishedAt == nil {
		t.Errorf("第二次执行也应记为 timeout 且已结束，得到 %+v", runs[1])
	}
}

// TestAutoRetryStartFailed：进程启动失败按其他失败处理（自动重试一次，仍失败转失败），原因「agent 无法启动」。
// 启动失败后调度器自己请求再跑一轮，自动重试是异步发生的：用 waitRunCount 等它，不靠 Drain 的时序。
func TestAutoRetryStartFailed(t *testing.T) {
	ts := newTestSched(t)
	ts.Start()
	ts.failStarts("a", 1) // 只让第一次启动失败，自动重试的那次能起来
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()

	// 第一次启动失败 → 回排队 → 自动重试：等到第二条执行记录建成
	ts.waitRunCount("a", 2)
	// 重试的进程真的起来了（夹具里有一次成功的启动）
	if n := ts.log.starts(); n != 1 {
		t.Fatalf("自动重试应已启动（一次成功的启动），得到 %d", n)
	}
	if got := ts.task(task.ID); got.State != model.TaskRunning {
		t.Fatalf("自动重试应已启动，得到 %s（%v）", got.State, got.FailureReason)
	}
	runs := ts.runs(task.ID)
	if runs[0].EndReason != model.RunAgentFailed || runs[0].FinishedAt == nil {
		t.Errorf("启动失败的那次执行应记为 agent_failed 且已结束，得到 %+v", runs[0])
	}
	if !runs[1].IsAutoRetry {
		t.Errorf("自动重试的执行记录应 is_auto_retry = 1，得到 %+v", runs[1])
	}
	ts.okExit("a")
	if ts.task(task.ID).State != model.TaskDone {
		t.Errorf("应完成，得到 %s", ts.task(task.ID).State)
	}
}

// TestAutoRetryStartFailedWithoutExternalKick：启动失败后的自动重试不依赖任何外部事件。
// 测试在提交之后不递交任何事件（不 Tick、不 Drain）——Submit 事件自带的那一轮调度里首次启动失败，
// 此后自动重试必须由调度器自己发起（launch 失败后 kickNow）。少了那次唤醒，循环会一直阻塞在 select 上
// （此时没有超时时刻、没有等待额度的任务，定时器也不会响），任务一直躺在排队里，直到下一件不相关的事
// 碰巧唤醒它。真实运行里队列常常是空的，所以这不是理论问题。
func TestAutoRetryStartFailedWithoutExternalKick(t *testing.T) {
	ts := newTestSched(t)
	ts.Start()
	ts.failStarts("a", 1)
	task := ts.submit("a", model.TaskMedium)
	// 不 Drain：首次启动发生在 Submit 事件自带的那一轮调度里；此后不再递交任何事件，只等调度器自己的推送
	ts.waitRunCount("a", 2)
	if got := ts.task(task.ID); got.State != model.TaskRunning {
		t.Fatalf("自动重试应由调度器自己发起，得到 %s", got.State)
	}
	if n := ts.log.starts(); n != 1 {
		t.Errorf("重试应已启动一次，得到 %d 次成功启动", n)
	}
	if runs := ts.runs(task.ID); !runs[1].IsAutoRetry {
		t.Errorf("重试的执行记录应标 is_auto_retry，得到 %+v", runs[1])
	}
}

// TestAutoRetryStartFailedTwice：连续两次启动失败 → 转失败，原因「agent 无法启动」。
func TestAutoRetryStartFailedTwice(t *testing.T) {
	ts := newTestSched(t)
	ts.Start()
	ts.failStarts("a", 2) // 第一次与自动重试的那一次都起不来
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()

	got := ts.waitState("a", model.TaskFailed)
	if got.FailureReason == nil || !strings.Contains(*got.FailureReason, "agent 无法启动") {
		t.Errorf("失败原因应含「agent 无法启动」，得到 %v", got.FailureReason)
	}
	// 两次尝试都留下了执行记录（都记为 agent_failed）
	runs := ts.runs(task.ID)
	if len(runs) != 2 {
		t.Fatalf("应有两条执行记录，得到 %d", len(runs))
	}
	for i, r := range runs {
		if r.EndReason != model.RunAgentFailed || r.FinishedAt == nil {
			t.Errorf("第 %d 条执行记录应为 agent_failed 且已结束，得到 %+v", i, r)
		}
	}
	if !runs[1].IsAutoRetry {
		t.Errorf("第二次应是自动重试，得到 %+v", runs[1])
	}
	// 两次都起不来：没有任何成功的启动
	if n := ts.log.starts(); n != 0 {
		t.Errorf("不应有成功的启动，得到 %d", n)
	}
	// 转失败后不再重试
	ts.advance(2 * time.Hour)
	ts.Drain()
	if n := len(ts.runs(task.ID)); n != 2 {
		t.Errorf("已转失败，不应再有执行记录，得到 %d", n)
	}
}

// storeAgentInput 返回只改最长运行时长的 AgentInput：其余字段取 agent 当前的值（UpdateAgent 会整体覆盖它们）。
func (ts *testSched) storeAgentInput(maxRunMS int64) store.AgentInput {
	ts.t.Helper()
	a, err := ts.st.GetAgent(context.Background(), ts.agentID)
	if err != nil {
		ts.t.Fatal(err)
	}
	return store.AgentInput{
		Kind:          a.Kind,
		Name:          a.Name,
		ExePath:       a.ExePath,
		Version:       a.Version,
		CmdTemplate:   a.CmdTemplate,
		MaxRunMS:      &maxRunMS,
		MaxConcurrent: a.MaxConcurrent,
	}
}
