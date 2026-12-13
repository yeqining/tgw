package scheduler

import (
	"os"
	"strconv"
	"testing"

	"tgw/internal/agent"
	"tgw/internal/model"
)

// T129：排序与挑选的单元测试。Pick 是纯函数，输入排队中的任务与执行位现状，输出此刻可以启动的任务。

// task 造一个排队中的任务。默认各用各的工作目录（不触发互斥）；要测互斥时用 withCwd 设成同一个。
func task(id int64, prio model.TaskPriority, queuedAt int64, mods ...func(*model.Task)) *model.Task {
	t := &model.Task{ID: id, State: model.TaskQueued, Priority: prio, QueuedAt: queuedAt,
		Cwd: "/w/" + strconv.FormatInt(id, 10)}
	for _, m := range mods {
		m(t)
	}
	return t
}

func withAgent(a int64) func(*model.Task) { return func(t *model.Task) { t.AgentID = &a } }
func withCwd(c string) func(*model.Task)  { return func(t *model.Task) { t.Cwd = c } }

var defaultAgent = int64(1)

func slot(max int, mods ...func(*Slot)) Slot {
	s := Slot{
		MaxConcurrent:    max,
		WorkdirExclusive: true,
		RunningByAgent:   map[int64]int{},
		BusyCwds:         map[string]bool{},
		Enabled:          func(int64) bool { return true },
		MaxOf:            func(int64) *int { return nil },
		DefaultAgent:     &defaultAgent,
	}
	for _, m := range mods {
		m(&s)
	}
	return s
}

func ids(cs []candidate) []int64 {
	out := make([]int64, len(cs))
	for i, c := range cs {
		out[i] = c.task.ID
	}
	return out
}

func eq(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// 高 > 中 > 低；同级按进入排队时间。
func TestPickOrderByPriorityThenQueuedAt(t *testing.T) {
	queued := []*model.Task{
		task(1, model.TaskLow, 1),
		task(2, model.TaskHigh, 5),
		task(3, model.TaskMedium, 3),
		task(4, model.TaskHigh, 2), // 与 2 同级，更早排队 → 在前
		task(5, model.TaskMedium, 0),
	}
	got := ids(Pick(queued, slot(10), 100, 0))
	if !eq(got, []int64{4, 2, 5, 3, 1}) {
		t.Fatalf("顺序不对：%v", got)
	}
}

// FR-116：低优先级等待超过 lowMaxWaitMs 后按中优先级参与排序。
func TestPickLowPromotedAfterMaxWait(t *testing.T) {
	queued := []*model.Task{
		task(1, model.TaskLow, 0), // 已等待 100
		task(2, model.TaskMedium, 50),
	}
	got := ids(Pick(queued, slot(10), 100, 60))
	// 1 的有效优先级升为中，且 queued_at=0 早于 2 的 50 → 1 在前
	if !eq(got, []int64{1, 2}) {
		t.Fatalf("提升后应排在同级更早的位置：%v", got)
	}
	// 没超过阈值时不提升
	got = ids(Pick(queued, slot(10), 100, 200))
	if !eq(got, []int64{2, 1}) {
		t.Fatalf("未超过阈值不应提升：%v", got)
	}
	// 让路的时间不计入这段等待
	queued[0].YieldMSinceQueue = 90 // 排队 100，其中 90 在让路 → 实际只等了 10
	got = ids(Pick(queued, slot(10), 100, 60))
	if !eq(got, []int64{2, 1}) {
		t.Fatalf("让路时间不应计入等待：%v", got)
	}
}

// FR-113：maxConcurrent = 3 时第 4 个不启动。
func TestPickGlobalMaxConcurrent(t *testing.T) {
	queued := []*model.Task{task(1, model.TaskLow, 1), task(2, model.TaskLow, 2), task(3, model.TaskLow, 3), task(4, model.TaskLow, 4)}
	got := ids(Pick(queued, slot(3), 0, 0))
	if !eq(got, []int64{1, 2, 3}) {
		t.Fatalf("应只启动前 3 个：%v", got)
	}
}

// agent 级上限为 2 时该 agent 最多同时 2 个；全局有空位也不多启动。
func TestPickAgentMaxConcurrent(t *testing.T) {
	a := int64(7)
	queued := []*model.Task{task(1, model.TaskLow, 1, withAgent(a)), task(2, model.TaskLow, 2, withAgent(a)), task(3, model.TaskLow, 3, withAgent(a))}
	two := 2
	got := ids(Pick(queued, slot(10, func(s *Slot) { s.MaxOf = func(int64) *int { return &two } }), 0, 0))
	if !eq(got, []int64{1, 2}) {
		t.Fatalf("agent 上限 2 应只启动 2 个：%v", got)
	}
	// 已有 1 个在跑时只再启动 1 个
	got = ids(Pick(queued, slot(10, func(s *Slot) {
		s.MaxOf = func(int64) *int { return &two }
		s.RunningByAgent[a] = 1
	}), 0, 0))
	if !eq(got, []int64{1}) {
		t.Fatalf("已有 1 个在跑应只再启动 1 个：%v", got)
	}
}

// 工作目录互斥开着时同目录的第二个任务等待；第一个启动后目录被占。
func TestPickWorkdirExclusive(t *testing.T) {
	queued := []*model.Task{task(1, model.TaskHigh, 1, withCwd("/a")), task(2, model.TaskLow, 2, withCwd("/a")), task(3, model.TaskLow, 3, withCwd("/b"))}
	got := ids(Pick(queued, slot(3), 0, 0))
	if !eq(got, []int64{1, 3}) {
		t.Fatalf("同目录的第二个应等待：%v", got)
	}
	// 关掉互斥后两个都能启动
	got = ids(Pick(queued, slot(3, func(s *Slot) { s.WorkdirExclusive = false }), 0, 0))
	if !eq(got, []int64{1, 2, 3}) {
		t.Fatalf("关闭互斥后应都启动：%v", got)
	}
	// 目录已被执行中的任务占用
	got = ids(Pick(queued[1:], slot(3, func(s *Slot) { s.BusyCwds["/a"] = true }), 0, 0))
	if !eq(got, []int64{3}) {
		t.Fatalf("目录被占时同目录任务应等待：%v", got)
	}
}

// 「全部暂停」打开时不启动新的。
func TestPickPauseAll(t *testing.T) {
	queued := []*model.Task{task(1, model.TaskHigh, 1)}
	if got := ids(Pick(queued, slot(3, func(s *Slot) { s.PauseAll = true }), 0, 0)); len(got) != 0 {
		t.Fatalf("全部暂停时不应启动：%v", got)
	}
}

// 并发数从 3 改为 2 后，正在执行的 3 个继续跑完；降到 2 以下才启动新的（spec Edge Cases）。
func TestPickShrunkMaxDoesNotPreempt(t *testing.T) {
	queued := []*model.Task{task(1, model.TaskHigh, 1), task(2, model.TaskLow, 2)}
	// 已有 3 个在跑、上限改成 2：不启动（Pick 本来就不终止谁）
	got := ids(Pick(queued, slot(2, func(s *Slot) { s.RunningTotal = 3 }), 0, 0))
	if len(got) != 0 {
		t.Fatalf("执行中 3 个 ≥ 上限 2 时不应启动：%v", got)
	}
	// 跑完 2 个，剩 1 个：启动 1 个（到 2）
	got = ids(Pick(queued, slot(2, func(s *Slot) { s.RunningTotal = 1 }), 0, 0))
	if !eq(got, []int64{1}) {
		t.Fatalf("降到上限以下应启动：%v", got)
	}
}

// FR-115 否定行为：执行位占满时来了高优先级任务，正在执行的低优先级任务不会被终止。
// Pick 只决定「启动谁」，从不终止谁——这里断言它对执行中的任务没有任何输出。
func TestPickNeverPreempts(t *testing.T) {
	queued := []*model.Task{task(1, model.TaskHigh, 1)} // 高优先级，但执行位已满
	got := Pick(queued, slot(2, func(s *Slot) { s.RunningTotal = 2 }), 0, 0)
	if len(got) != 0 {
		t.Fatalf("执行位占满时高优先级任务只排队，不抢占：%v", ids(got))
	}
	// RunningByAgent/BusyCwds 描述的正在执行的任务不受影响：Slot 是值传递，Pick 不改调用方的表
	byAgent := map[int64]int{9: 1}
	busy := map[string]bool{"/x": true}
	s := slot(2)
	s.RunningByAgent = byAgent
	s.BusyCwds = busy
	Pick(queued, s, 0, 0)
	if byAgent[9] != 1 || !busy["/x"] {
		t.Fatal("Pick 不应改动调用方的执行位现状")
	}
}

// 没有可用 agent 的任务保持排队（默认 agent 被停用，而任务没有指定 agent）。
func TestPickNoAgentStaysQueued(t *testing.T) {
	queued := []*model.Task{task(1, model.TaskHigh, 1)}
	got := ids(Pick(queued, slot(3, func(s *Slot) { s.Enabled = func(int64) bool { return false }; s.DefaultAgent = nil }), 0, 0))
	if len(got) != 0 {
		t.Fatalf("没有可用 agent 时不应启动：%v", got)
	}
	// 指定了已停用的 agent
	a := int64(5)
	queued = []*model.Task{task(1, model.TaskHigh, 1, withAgent(a))}
	got = ids(Pick(queued, slot(3, func(s *Slot) { s.Enabled = func(int64) bool { return false } }), 0, 0))
	if len(got) != 0 {
		t.Fatalf("指定的 agent 未启用时不应启动：%v", got)
	}
}

// 只有 queued 的任务参与挑选。
func TestPickIgnoresNonQueued(t *testing.T) {
	queued := []*model.Task{
		task(1, model.TaskHigh, 1),
		task(2, model.TaskHigh, 2, func(t *model.Task) { t.State = model.TaskPaused }),
		task(3, model.TaskHigh, 3, func(t *model.Task) { t.State = model.TaskYielding }),
	}
	if got := ids(Pick(queued, slot(3), 0, 0)); !eq(got, []int64{1}) {
		t.Fatalf("只有 queued 参与：%v", got)
	}
}

// 启动执行前必须确保 agent 的隔离配置目录已创建（Codex 要求 CODEX_HOME 预先存在，不自行创建）。
func TestBuildRunCreatesConfigDir(t *testing.T) {
	ts := newTestSched(t)
	ts.Start()
	wantDir := agent.ConfigDirFor(ts.dir, "fake")
	if _, err := os.Stat(wantDir); !os.IsNotExist(err) {
		t.Fatalf("启动前配置目录不应存在：%v", err)
	}
	ts.submit("检查配置目录", model.TaskHigh)
	ts.waitState("检查配置目录", model.TaskRunning)
	info, err := os.Stat(wantDir)
	if err != nil || !info.IsDir() {
		t.Fatalf("启动执行前应已创建配置目录 %s：err=%v", wantDir, err)
	}
	p := ts.proc("检查配置目录")
	p.say(`{"type":"result","is_error":false}`)
	p.finish(0)
	ts.waitState("检查配置目录", model.TaskDone)
}
