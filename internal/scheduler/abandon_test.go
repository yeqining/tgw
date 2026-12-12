package scheduler

// 非正常退出后的启动恢复（data-model.md 第 5 节「非正常退出后启动」）。
//
// 重启有两种路径，库里的样子不同：
//   - 正常关闭（Close）：收尾流程跑完，执行中的任务已经回排队，执行记录已经写 end_reason = restart；
//     启动时 Recover 找不到没结束的执行，无事可做。
//   - 非正常退出（进程被杀、崩溃、断电）：收尾流程没有跑。库里留着 state = running 的任务和
//     finished_at 为空的执行记录，由下一次启动的 Recover 收尾。
//
// 本文件覆盖第二条。别的重启用例都走 Close，Recover 里「补写 finished_at、end_reason = restart、
// running 转回 queued」那个分支此前从未被测试执行过。Abandon 模拟非正常退出：停掉循环、终止进程，
// 不走收尾流程。

import (
	"context"
	"testing"
	"time"

	"tgw/internal/model"
)

// waitProcArgs 等某个任务的第 n 次进程启动（从 0 数）并返回那次的命令行参数（最多 5 秒）。
//
// 「状态已是 running」不等于「进程已经启动」：StartRunTx 先把任务迁到 running，进程随后才起。
// 两者之间去读启动记录会读不到（或读到上一次的）。这里按状态推送重新查启动记录，直到它出现。
func (ts *testSched) waitProcArgs(prompt string, n int) []string {
	ts.t.Helper()
	key := "full:" + prompt
	id := ts.idOf(prompt)
	deadline := time.After(5 * time.Second)
	for {
		if p := ts.log.procN(key, n); p != nil {
			return ts.log.args(n)
		}
		select {
		case <-ts.notes:
		case <-deadline:
			ts.t.Fatalf("等任务 %d「%s」的第 %d 次进程启动超时", id, prompt, n)
			return nil
		}
	}
}

// waitSession 等任务上的会话标识变成 sid（最多 5 秒）。
//
// 这是夹具里唯一按时间轮询的等待：别处的同步点都是状态推送，而「会话标识落库」不是状态迁移、不推送
// （看板上它不单独占一格）。要等的是一条异步的链：测试写入管道 → 读 goroutine 喂解析器 → 投递 evSession →
// 循环写库。期间任务的状态一直是 running，没有推送可等。
func (ts *testSched) waitSession(prompt, sid string) {
	ts.t.Helper()
	id := ts.idOf(prompt)
	deadline := time.Now().Add(5 * time.Second)
	for deref(ts.task(id).SessionID) != sid {
		if time.Now().After(deadline) {
			ts.t.Fatalf("等任务 %d 的会话标识变成 %q 超时，得到 %v", id, sid, ts.task(id).SessionID)
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// assertCrashLeftover 断言库里的样子与「进程被杀」之后一致：任务仍是 running，执行记录没结束。
func assertCrashLeftover(t *testing.T, ts *testSched, taskID int64) *model.TaskRun {
	t.Helper()
	if got := ts.task(taskID).State; got != model.TaskRunning {
		t.Fatalf("前置：非正常退出后库里应仍是 running（没有收尾流程），得到 %s", got)
	}
	runs := ts.runs(taskID)
	r := runs[len(runs)-1]
	if r.FinishedAt != nil || r.EndReason != "" {
		t.Fatalf("前置：被打断的执行记录应没有 finished_at、没有 end_reason，得到 %+v", r)
	}
	return r
}

// TestCrashRecoverRequeues：执行中的任务在非正常退出后，下一次启动时由 Recover 收尾——
// 执行记录补写结束（end_reason = restart），任务回到排队，随后由第一轮调度启动并续接原来的会话。
func TestCrashRecoverRequeues(t *testing.T) {
	ts := newTestSched(t)
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	ts.saySession("a", "sess-a")
	ts.waitSession("a", "sess-a") // 标识已落库，此刻杀进程才谈得上「保持」
	ts.sched.Abandon()

	first := assertCrashLeftover(t, ts, task.ID)
	if deref(ts.task(task.ID).SessionID) != "sess-a" {
		t.Errorf("非正常退出不动库：会话标识应仍是进程报出的那个，得到 %v", ts.task(task.ID).SessionID)
	}

	ts.restart()
	// Recover 在 Start 之前跑完：启动时库里的样子就应当是收尾过的
	if got := ts.task(task.ID).State; got != model.TaskQueued && got != model.TaskRunning {
		t.Fatalf("恢复后任务应回到排队（或已被第一轮调度启动），得到 %s", got)
	}
	r := ts.runs(task.ID)[0]
	if r.RunID != first.RunID {
		t.Fatalf("执行记录不应被替换：%s → %s", first.RunID, r.RunID)
	}
	if r.FinishedAt == nil || r.EndReason != model.RunRestart {
		t.Errorf("被打断的执行应补写 finished_at 与 end_reason = restart，得到 finished=%v reason=%q",
			r.FinishedAt, r.EndReason)
	}
	// 补写的 finished_at 是恢复的时刻（假时钟在这里没有走过，所以等于开始时刻）
	if *r.FinishedAt < r.StartedAt {
		t.Errorf("补写的 finished_at 应晚于开始时刻：开始 %d，结束 %d", r.StartedAt, *r.FinishedAt)
	}
	// 回排队不是重试（FR-126）：不消耗自动重试机会，事件的来源标 restart
	got := ts.task(task.ID)
	if got.AutoRetryCount != 0 {
		t.Errorf("重启不消耗自动重试机会：auto_retry_count 应保持 0，得到 %d", got.AutoRetryCount)
	}
	if !ts.hasEvent(task.ID, model.TaskQueued, "进程重启") {
		t.Errorf("状态历史应有「进程重启」引起的回排队，得到 %+v", ts.events(task.ID))
	}
	for _, e := range ts.events(task.ID) {
		if e.ToState == model.TaskQueued && e.Reason == "进程重启" && e.Source != model.SourceRestart {
			t.Errorf("重启导致的回排队事件来源应为 restart，得到 %q", e.Source)
		}
	}
	// 恢复后由第一轮调度重新启动。等的是「第 2 条执行记录出现」而不是「状态是 running」：
	// 若 Recover 没有把它放回排队，任务本来就停在 running，「等到 running」会直接通过。
	ts.waitRunCount("a", 2)
	// 轮到它时续接原来的会话（进程是被重启打断的，不是它自己退出的，旧会话仍然有效）
	if args := ts.waitProcArgs("a", 1); !hasArgPair(args, "--resume", "sess-a") {
		t.Errorf("恢复后的执行应续接原来的会话，得到 %v", args)
	}
	if runs := ts.runs(task.ID); len(runs) != 2 || !runs[1].Resumed {
		t.Errorf("恢复后应新建一条续接的执行记录（共 2 条），得到 %+v", runs)
	}
}

// TestCrashRecoverKeepsAutoRetryUsed：已经用过自动重试的任务被重启打断，恢复后机会仍然是「已用」——
// 重启不返还机会，也不会把它重新变成「还有一次」（那会让失败的任务无限重试）。
func TestCrashRecoverKeepsAutoRetryUsed(t *testing.T) {
	ts := newTestSched(t)
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	ts.saySession("a", "sess-a")
	ts.crashExit("a") // 自动重试已用：auto_retry_count = 1，第二次执行进行中
	ts.Drain()
	if ts.task(task.ID).State != model.TaskRunning || !autoRetryIsUsed(ts.task(task.ID)) {
		t.Fatalf("前置：应在第二次执行中且 auto_retry_count = 1，得到 %+v", ts.task(task.ID))
	}
	ts.sched.Abandon()

	ts.restart()
	if got := ts.task(task.ID); got.AutoRetryCount != 1 {
		t.Errorf("重启不返还自动重试机会：auto_retry_count 应保持 1，得到 %d", got.AutoRetryCount)
	}
	// 恢复后的这次执行（第 3 条执行记录）再失败 → 直接转失败
	ts.waitProcArgs("a", 2)
	ts.saySession("a", "sess-a")
	ts.crashExit("a")
	if got := ts.task(task.ID); got.State != model.TaskFailed {
		t.Errorf("机会已用完，再失败应直接转失败，得到 %s", got.State)
	}
	if n := len(ts.runs(task.ID)); n != 3 {
		t.Errorf("应有 3 条执行记录（首次、自动重试、重启后恢复），得到 %d", n)
	}
}

// TestCrashRecoverKeepsQuotaWait：等待额度的任务不占执行位，重启不打断它——状态、下次重试时刻、
// 累计等待时长都保持，到点后仍续接同一个会话（spec US3 场景 10、FR-126）。
func TestCrashRecoverKeepsQuotaWait(t *testing.T) {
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

	// 关机期间时钟照走一会儿（还没到重试时刻：间隔是 1 分钟）
	ts.sched.Abandon()
	ts.advance(10 * time.Second)
	ts.restart()

	got := ts.task(task.ID)
	if got.State != model.TaskWaitingQuota {
		t.Fatalf("恢复后应仍是等待额度（等待额度的任务不占执行位，重启不打断它），得到 %s", got.State)
	}
	if derefI64(got.NextRetryAt) != derefI64(before.NextRetryAt) {
		t.Errorf("下次重试时刻应不变：原为 %v，得到 %v", before.NextRetryAt, got.NextRetryAt)
	}
	if got.WaitQuotaMS != before.WaitQuotaMS {
		t.Errorf("累计等待时长应不变：原为 %d，得到 %d", before.WaitQuotaMS, got.WaitQuotaMS)
	}
	if deref(got.SessionID) != "sess-a" {
		t.Errorf("会话标识应保持，得到 %q", deref(got.SessionID))
	}
	// 没到重试时刻：跑多少轮都不该启动
	ts.Drain()
	if ts.task(task.ID).State != model.TaskWaitingQuota {
		t.Fatalf("重试时刻未到，不应启动，得到 %s", ts.task(task.ID).State)
	}
	// 到点后按原时刻重试，续接同一个会话（spec US3 场景 10）
	ts.advanceTo(*got.NextRetryAt)
	ts.Drain()
	if args := ts.waitProcArgs("a", 1); !hasArgPair(args, "--resume", "sess-a") {
		t.Errorf("到点后的重试应续接同一个会话，得到 %v", args)
	}
}

// TestCrashRecoverReassessesYield：让路中的任务在非正常退出后重新判断让路规则（US3b 场景 12、FR-143）——
// 仍有更高优先级的阻塞任务时保持让路，没有时回到排队。两条分支各验一次，同一个阻塞任务用取消来终结。
func TestCrashReassessesYield(t *testing.T) {
	ts := newTestSched(t)
	ts.Start()
	low := ts.submit("low", model.TaskLow)
	ts.Drain()
	ts.saySession("low", "sess-low")
	ts.quotaExit("low") // 低优先级任务自己也在等额度：它在阻塞集合里，但没有比它低的任务可让
	if got := ts.task(low.ID); got.State != model.TaskWaitingQuota {
		t.Fatalf("前置：low 应在等待额度，得到 %s", got.State)
	}
	high := ts.submit("high", model.TaskHigh)
	ts.Drain()
	ts.lastProc("high").say(`{"type":"system","subtype":"init","session_id":"sess-high"}`)
	ts.quotaExit("high") // 高优先级受阻：low 给它让路
	if got := ts.task(low.ID); got.State != model.TaskYielding {
		t.Fatalf("前置：low 应在让路中，得到 %s", got.State)
	}
	before := ts.task(low.ID)

	ts.sched.Abandon()
	ts.restart()

	// 分支一：high 仍在等待额度 → low 保持让路
	got := ts.task(low.ID)
	if got.State != model.TaskYielding {
		t.Fatalf("阻塞任务仍在等待额度，让路中的任务应保持让路，得到 %s", got.State)
	}
	if derefI64(got.YieldingTo) != high.ID {
		t.Errorf("应仍在给 high 让路，得到 yielding_to=%v", got.YieldingTo)
	}
	if derefI64(got.NextRetryAt) != derefI64(before.NextRetryAt) {
		t.Errorf("让路中下次重试时刻应保持：原为 %v，得到 %v", before.NextRetryAt, got.NextRetryAt)
	}

	// 分支二：阻塞任务终结 → 让路解除，low 回到它让路前的状态（等待额度），下次重试时刻不变
	if _, err := ts.sched.Cancel(context.Background(), high.ID); err != nil {
		t.Fatal(err)
	}
	ts.Drain()
	got = ts.task(low.ID)
	if got.State != model.TaskWaitingQuota {
		t.Fatalf("阻塞任务终结后 low 应回到等待额度，得到 %s", got.State)
	}
	if derefI64(got.NextRetryAt) != derefI64(before.NextRetryAt) {
		t.Errorf("解除让路后下次重试时刻应不变：原为 %v，得到 %v", before.NextRetryAt, got.NextRetryAt)
	}
}

// TestCrashRecoverYieldReleased：让路中的任务在非正常退出后启动时，若已没有更高优先级的阻塞任务则解除让路、
// 回到排队（US3b 场景 12 的另一半、FR-143）。让路任务原本是 queued 的，解除后仍回 queued 并续接原来的会话。
//
// 构造：low 在 running 被让路暂停过（resume_state = queued、有会话标识），此刻在 yielding；high 是阻塞任务。
// 进程在「high 已被取消、但让路重算还没跑」的瞬间被杀是不可能在测试里卡住的，所以直接改库：
// 用调度器之外的连接把 high 置为终态（等价于「关机期间它到达了终态」——真实情形里这个状态只会由
// 「上一轮重算尚未执行」留下，这里要验的只是 Recover 之后的第一次让路重算会把它纠正过来）。
func TestCrashRecoverYieldReleased(t *testing.T) {
	ts := newTestSched(t)
	ts.Start()
	low := ts.submit("low", model.TaskLow)
	ts.Drain()
	ts.saySession("low", "sess-low")
	ts.quotaExit("low")
	if got := ts.task(low.ID); got.State != model.TaskWaitingQuota {
		t.Fatalf("前置：low 应在等待额度，得到 %s", got.State)
	}
	high := ts.submit("high", model.TaskHigh)
	ts.Drain()
	ts.lastProc("high").say(`{"type":"system","subtype":"init","session_id":"sess-high"}`)
	ts.quotaExit("high")
	if got := ts.task(low.ID); got.State != model.TaskYielding {
		t.Fatalf("前置：low 应在让路中，得到 %s", got.State)
	}

	ts.sched.Abandon()
	// 「关机期间阻塞任务到达终态」：没有调度器在跑，直接改库
	if _, err := ts.st.DB().ExecContext(context.Background(),
		`UPDATE tasks SET state = 'cancelled', quota_blocked = 0 WHERE id = ?`, high.ID); err != nil {
		t.Fatal(err)
	}

	ts.restart()
	// Recover 之后的第一轮让路重算解除让路：low 回到让路前的状态（等待额度），下次重试时刻不变
	ts.Drain()
	got := ts.task(low.ID)
	if got.State != model.TaskWaitingQuota {
		t.Fatalf("已没有更高优先级的阻塞任务，让路应解除并回到让路前的状态，得到 %s", got.State)
	}
	if got.NextRetryAt == nil {
		t.Error("回到等待额度后下次重试时刻应保持")
	}
	if got.YieldingTo != nil {
		t.Errorf("解除让路后不应再有让路对象，得到 %v", got.YieldingTo)
	}
}

// derefI64 返回指针指向的值；nil 返回 0。
func derefI64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}
