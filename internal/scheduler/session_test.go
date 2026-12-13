package scheduler

// T133：续接会话的单元测试（FR-123）。第一次执行后任务记下会话标识；重试时续接同一个会话；
// 会话标识丢失时从头开始并写事件「会话已丢失，重新开始」。

import (
	"context"
	"testing"
	"time"

	"tgw/internal/model"
)

// TestSessionRecordedAndResumed：第一次执行记下会话标识；之后的执行续接它（启动参数含 --resume，执行记录 resumed = 1）。
func TestSessionRecordedAndResumed(t *testing.T) {
	ts := newTestSched(t)
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()

	// 第一次执行：没有 --resume，执行记录不是续接
	if args := ts.log.args(0); hasArg(args, "--resume") {
		t.Errorf("首次执行不应带 --resume：%v", args)
	}
	if r := ts.runs(task.ID)[0]; r.Resumed {
		t.Errorf("首次执行记录不应标 resumed：%+v", r)
	}
	// 输出里报告了会话标识，随后因额度不足中断
	ts.proc("a").say(`{"type":"system","subtype":"init","session_id":"sess-a","model":"m"}`)
	ts.quotaExit("a")
	if got := ts.task(task.ID); got.SessionID == nil || *got.SessionID != "sess-a" {
		t.Fatalf("第一次执行后应记下会话标识，得到 %v", got.SessionID)
	}

	// 第二次执行（重试时刻到）：续接同一个会话
	ts.advanceTo(*ts.task(task.ID).NextRetryAt)
	ts.Drain()
	if ts.task(task.ID).State != model.TaskRunning {
		t.Fatalf("重试应启动，得到 %s", ts.task(task.ID).State)
	}
	if args := ts.log.args(1); !hasArgPair(args, "--resume", "sess-a") {
		t.Errorf("重试应带 --resume sess-a，得到 %v", args)
	}
	if r := ts.runs(task.ID)[1]; !r.Resumed {
		t.Errorf("重试的执行记录应 resumed = 1：%+v", r)
	}
	// 续接成功：agent 又报出同一个会话标识
	ts.proc("a").say(`{"type":"system","subtype":"init","session_id":"sess-a"}`)
	ts.okExit("a")
	if ts.task(task.ID).State != model.TaskDone {
		t.Errorf("应完成，得到 %s", ts.task(task.ID).State)
	}
	// 没有丢会话，不该有「会话已丢失」的事件
	if ts.hasEvent(task.ID, model.TaskQueued, "会话已丢失") {
		t.Error("续接成功时不应记「会话已丢失」")
	}
}

// TestSessionLostStartsOver：带着旧会话标识续接，但这次执行的输出里没有再给出会话标识 →
// 这次执行从头开始：任务上的会话标识清空，写事件「会话已丢失，重新开始」，下一次执行不再带 --resume。
func TestSessionLostStartsOver(t *testing.T) {
	ts := newTestSched(t)
	if err := ts.setSchedule(shortIntervals); err != nil {
		t.Fatal(err)
	}
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	ts.saySession("a", "sess-old")
	ts.crashExit("a") // 其他失败 → 自动重试一次
	if ts.task(task.ID).SessionID == nil {
		t.Fatal("前置：应记下会话标识")
	}

	// 自动重试：带 --resume 启动，但 agent 没能续上（输出里没有会话标识），然后又失败
	if args := ts.log.args(1); !hasArgPair(args, "--resume", "sess-old") {
		t.Fatalf("前置：自动重试应带 --resume sess-old，得到 %v", args)
	}
	ts.crashExit("a")
	got := ts.task(task.ID)
	if got.State != model.TaskFailed {
		t.Fatalf("第二次失败应转为失败，得到 %s", got.State)
	}
	// 会话已丢失：记下这一事实，并清掉任务上的会话标识（下次从头开始）
	if !ts.hasEvent(task.ID, model.TaskFailed, "会话已丢失，重新开始") {
		t.Error("续接失败应写事件「会话已丢失，重新开始」")
	}
	if got.SessionID != nil {
		t.Errorf("会话丢失后应清空任务上的会话标识，得到 %q", *got.SessionID)
	}

	// 使用者手动重试：从头开始（没有 --resume），执行记录不是续接
	if _, err := ts.sched.Retry(context.Background(), task.ID); err != nil {
		t.Fatal(err)
	}
	ts.Drain()
	if ts.task(task.ID).State != model.TaskRunning {
		t.Fatalf("手动重试应启动，得到 %s", ts.task(task.ID).State)
	}
	if args := ts.log.args(2); hasArg(args, "--resume") {
		t.Errorf("会话丢失后应从头开始，不应带 --resume：%v", args)
	}
	if runs := ts.runs(task.ID); runs[2].Resumed {
		t.Errorf("从头开始的执行记录不应标 resumed：%+v", runs[2])
	}
}

// TestSessionNewIDReplacesOld：续接成功时 agent 报出的会话标识（可能已变）覆盖旧的。
func TestSessionNewIDReplacesOld(t *testing.T) {
	ts := newTestSched(t)
	if err := ts.setSchedule(shortIntervals); err != nil {
		t.Fatal(err)
	}
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	ts.saySession("a", "sess-1")
	ts.crashExit("a")
	ts.saySession("a", "sess-2")
	ts.crashExit("a")
	if got := ts.task(task.ID); got.SessionID == nil || *got.SessionID != "sess-2" {
		t.Errorf("应以这次执行报出的会话标识为准，得到 %v", got.SessionID)
	}
	if ts.hasEvent(task.ID, model.TaskFailed, "会话已丢失") {
		t.Error("agent 报出了会话标识，不算丢失")
	}
}

// TestSessionNeverReported：第一次执行就没报会话标识 → 重试时不带 --resume，也不算「丢失」。
func TestSessionNeverReported(t *testing.T) {
	ts := newTestSched(t)
	if err := ts.setSchedule(shortIntervals); err != nil {
		t.Fatal(err)
	}
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	ts.quotaExit("a") // 没输出会话标识就中断了
	if ts.task(task.ID).SessionID != nil {
		t.Fatalf("没报会话标识时任务上不应有，得到 %q", *ts.task(task.ID).SessionID)
	}
	ts.advanceTo(*ts.task(task.ID).NextRetryAt)
	ts.Drain()
	if args := ts.log.args(1); hasArg(args, "--resume") {
		t.Errorf("没有会话标识可续接，不应带 --resume：%v", args)
	}
	if ts.runs(task.ID)[1].Resumed {
		t.Error("没有会话标识时执行记录不应标 resumed")
	}
	if ts.hasEvent(task.ID, model.TaskQueued, "会话已丢失") {
		t.Error("从来没有会话标识，不算丢失")
	}
}

// TestSessionKeptWhenStopped：续接执行被调度器暂停时没报会话标识（进程被杀，输出流可能没来得及报）→
// 不算丢失：会话标识保留，之后继续时仍带 --resume。
func TestSessionKeptWhenStopped(t *testing.T) {
	ts := newTestSched(t)
	if err := ts.setSchedule(shortIntervals); err != nil {
		t.Fatal(err)
	}
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	ts.saySession("a", "sess-a")
	ts.quotaExit("a")
	ts.advanceTo(*ts.task(task.ID).NextRetryAt)
	ts.Drain()
	if !hasArgPair(ts.log.args(1), "--resume", "sess-a") {
		t.Fatalf("前置：重试应带 --resume，得到 %v", ts.log.args(1))
	}
	// 这次续接执行还没报会话标识就被使用者暂停
	if _, err := ts.sched.Pause(context.Background(), task.ID); err != nil {
		t.Fatal(err)
	}
	ts.settle()
	if got := ts.task(task.ID); got.State != model.TaskPaused {
		t.Fatalf("应为已暂停，得到 %s", got.State)
	}
	if got := ts.task(task.ID); got.SessionID == nil || *got.SessionID != "sess-a" {
		t.Errorf("被调度器终止的执行不算会话丢失，应保留会话标识，得到 %v", got.SessionID)
	}
	if ts.hasEvent(task.ID, model.TaskPaused, "会话已丢失") {
		t.Error("不应记「会话已丢失」")
	}
	// 继续后仍续接同一个会话
	if _, err := ts.sched.Resume(context.Background(), task.ID); err != nil {
		t.Fatal(err)
	}
	ts.Drain()
	if !hasArgPair(ts.log.args(2), "--resume", "sess-a") {
		t.Errorf("继续后应仍带 --resume sess-a，得到 %v", ts.log.args(2))
	}
}

// TestSessionRecordedNotifiesDashboard：会话标识一取到就落库（不是状态迁移），落库后也要推送一次——
// 任务对象含会话标识（contracts/dashboard-api.md），从报出到进程退出可能相隔很久，不推送的话
// 看板在这段时间里一直显示「没有会话标识」。进程此时不退出，所以计数的变化只能来自这次落库。
// 放在调度器单测里而不是端到端用例里：推送每秒合并一次，真实进程的「启动」与「报标识」会落进同一条事件，
// 端到端数不清；这里的假进程不退出、没有别的变化，按次数断言才站得住。
func TestSessionRecordedNotifiesDashboard(t *testing.T) {
	ts := newTestSched(t)
	ts.Start()
	task := ts.submit("a", model.TaskMedium)
	ts.Drain()
	if ts.task(task.ID).State != model.TaskRunning {
		t.Fatalf("前置：应在执行，得到 %s", ts.task(task.ID).State)
	}
	// 到这里恰好两次推送：受理一次、启动一次。等它们都送到，后面多出来的那次才是会话标识带来的。
	ts.waitNotified(task.ID, 2)
	before := ts.notifyCount(task.ID)
	if before != 2 {
		t.Fatalf("前置：受理与启动各推一次，应已推 2 次，得到 %d", before)
	}

	ts.saySession("a", "sess-n")
	// 等这次落库带来的推送（最多 5 秒；没有推送就是被测的缺陷）。
	ts.waitNotified(task.ID, before+1)
	if got := ts.task(task.ID); got.SessionID == nil || *got.SessionID != "sess-n" {
		t.Errorf("前置：应已记下会话标识，得到 %v", got.SessionID)
	}
	if got := ts.task(task.ID).State; got != model.TaskRunning {
		t.Errorf("记下会话标识不应改变状态，得到 %s", got)
	}
	// 假进程没有退出：此后不该再有推送（证明上面那一次不是别的变化捎带的）。
	time.Sleep(50 * time.Millisecond)
	if n := ts.notifyCount(task.ID); n != before+1 {
		t.Errorf("进程未退出，不应再有推送：期望 %d 次，得到 %d", before+1, n)
	}
}

// hasArg 报告 args 里是否有 flag。
func hasArg(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}
