package integration

// T130：调度并发与优先级的集成测试，对应 spec SC-101 与 SC-115。
//
// 观察手段：假 agent 是真实进程，用 sleepMs 把自己挂住，占住执行位；调度器每次迁移任务都推送一次
// （Options.Notify），测试在收到推送时读库——迁移在循环 goroutine 里串行发生、通知也在同一处发出，
// 所以「收到通知后读库」看到的一定是某次迁移已提交之后的状态。
//
// 「先后」的依据是 task_events 的 id：每条迁移在同一事务里插入一行，id 单调递增，所以按 id 排序就是
// 迁移实际发生的顺序。不能按 at 排序——时钟是 model.Fake，30 个任务可以在同一个毫秒里全部开始。

import (
	"context"
	"fmt"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/tools/fakeupstream/fakeupstream"
)

// holdMS 是假 agent 把自己挂住的时长（真实时间）。任务在「全部暂停」下全部提交完才放行，所以它不需要
// 盖住提交耗时。它只需保证同一轮挑选里先后启动的两个任务，在后一个的推送时刻前一个还没退出——
// 这样观察器就能数到「占满执行位」的那一刻；取 1200 远大于一次进程创建的耗时，余量充足。
const holdMS = 1200

// runningEvents 返回全部任务进入 running 的迁移（task_events 的行），按 id 升序，即实际发生的先后。
func (se *SchedEnv) runningEvents() []model.TaskEvent {
	se.t.Helper()
	rows, err := se.Store.DB().QueryContext(context.Background(),
		"SELECT id, task_id, at, from_state, to_state, reason, source FROM task_events WHERE to_state = 'running' ORDER BY id")
	if err != nil {
		se.t.Fatalf("读 task_events 失败：%v", err)
	}
	defer rows.Close()
	var out []model.TaskEvent
	for rows.Next() {
		var e model.TaskEvent
		if err := rows.Scan(&e.ID, &e.TaskID, &e.At, &e.FromState, &e.ToState, &e.Reason, &e.Source); err != nil {
			se.t.Fatalf("读 task_events 失败：%v", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		se.t.Fatalf("读 task_events 失败：%v", err)
	}
	return out
}

// startOrder 返回任务进入 running 的先后（按 task_events 的 id，即迁移实际发生的顺序）。
func (se *SchedEnv) startOrder() []int64 {
	evs := se.runningEvents()
	out := make([]int64, 0, len(evs))
	for _, e := range evs {
		out = append(out, e.TaskID)
	}
	return out
}

// runningPeak 记录观察到的「某个 agent 同时处于执行中」的任务数的最大值。它是一个观察者（SchedEnv.Watch）：
// 调度器每次推送时读库数一遍。推送在迁移提交之后、下一件迁移之前、循环 goroutine 里发出，所以数到的是
// 每一步之后的状态——任何一个「执行位超了」的中间状态都会落在某次读库里。
type runningPeak struct {
	agentID int64
	max     int
	cancel  func()
}

// watchRunning 登记一个盯着「这个 agent 同时执行中的任务数」的观察者。stop() 取消它并返回最大值。
// 本文件的任务都提交给同一个 agent，全局执行位又是唯一的另一个上限，所以这个数就是同时执行中的任务数。
func (se *SchedEnv) watchRunning(agentID int64) *runningPeak {
	p := &runningPeak{agentID: agentID}
	p.cancel = se.Watch(func(int64) {
		n, err := se.Store.RunningCount(context.Background(), &p.agentID)
		if err == nil && n > p.max {
			p.max = n
		}
	})
	return p
}

func (p *runningPeak) stop() int {
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	return p.max
}

// concurrencyEnv 搭一个带调度器与一个假 agent 的环境，返回环境与 agent 的 id。假 agent 每次执行都把自己
// 挂住 holdMS 后以 0 退出。脚本不调用网关：这里只关心执行位与先后，不需要额度与调用记录。
// 打开「全部暂停」：任务可以排队，但一个都不会启动，直到测试关掉它——这样「同时提交」才成立。
func concurrencyEnv(t *testing.T) (*SchedEnv, int64) {
	t.Helper()
	se := NewSched(t)
	up := se.FakeUpstream("u", fakeupstream.ProtoOpenAI)
	uid := se.AddUpstream("u", up.URL(), model.ProtocolOpenAI, modelFake)
	gid := se.AddGroup(modelFake, Member{Upstream: uid, Model: modelFake})
	agentID := se.AddFakeAgent(gid, FakeAgentOptions{
		Script: script(map[string]any{"sleepMs": holdMS}, map[string]any{"exit": 0}),
	})
	se.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = true })
	return se, agentID
}

// waitAllStarted 等这些任务全部开始过（进入过 running），最多 90 秒。
func (se *SchedEnv) waitAllStarted(ids []int64) {
	se.t.Helper()
	deadline := time.After(90 * time.Second)
	for {
		started := map[int64]bool{}
		for _, e := range se.runningEvents() {
			started[e.TaskID] = true
		}
		n := 0
		for _, id := range ids {
			if started[id] {
				n++
			}
		}
		if n == len(ids) {
			return
		}
		select {
		case <-se.notes:
		case <-deadline:
			se.t.Fatalf("等 %d 个任务全部开始超时，已开始 %d 个", len(ids), n)
			return
		}
	}
}

// TestV2ConcurrencyPriorityFirst：SC-101——同时提交 30 个任务（高、中、低各 10 个），执行位 2；
// 高优先级任务全部开始执行之前，没有任何一个中或低优先级任务开始执行。重复 5 次结果一致。
//
// 每个任务跑 holdMS，执行位 2，10 个高优先级任务要跑 5 批共约 12.5 秒，5 轮合计约 65 秒。
func TestV2ConcurrencyPriorityFirst(t *testing.T) {
	for round := 0; round < 5; round++ {
		se, agentID := concurrencyEnv(t)
		se.SetSchedule(func(s *model.ScheduleSettings) { s.MaxConcurrent = 2 })

		var high, others []int64
		for i := 0; i < 30; i++ {
			p := []model.TaskPriority{model.TaskHigh, model.TaskMedium, model.TaskLow}[i%3]
			task := se.Submit(fmt.Sprintf("t%02d", i), p, agentID)
			if p == model.TaskHigh {
				high = append(high, task.ID)
			} else {
				others = append(others, task.ID)
			}
		}
		p := se.watchRunning(agentID)
		// 全部任务都已排队，此刻才放行：之前任何一个都没有机会启动
		se.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = false })
		se.waitAllStarted(high)
		order := se.startOrder()
		peak := p.stop()

		if len(order) < len(high) {
			t.Fatalf("第 %d 轮：进入执行中的迁移只有 %d 条", round, len(order))
		}
		firstOther := -1
		for i, id := range order {
			if indexOfID(others, id) >= 0 {
				firstOther = i
				break
			}
		}
		if firstOther < 0 {
			firstOther = len(order)
		}
		for _, id := range high {
			if i := indexOfID(order, id); i < 0 || i >= firstOther {
				t.Fatalf("第 %d 轮：高优先级任务 %d 应在中/低优先级任务之前开始；开始顺序 %v", round, id, order)
			}
		}
		// 执行位要恰好占满：观察到大于 2 是超限；一次都没到 2 说明这轮没真正制造竞争，「先后」的结论没有分量
		if peak != 2 {
			t.Fatalf("第 %d 轮：执行位 2 应被占满且不超过，观察到的最大同时执行数是 %d", round, peak)
		}
	}
}

// TestV2ConcurrencyDefaultIsThree：SC-115——出厂设置（并发数 3）下同时提交 6 个任务，任意时刻最多 3 个
// 处于执行中；把全局并发数改为 2 后再提交 6 个，任意时刻最多 2 个处于执行中。
//
// 全新的库，调度设置就是出厂值；第一段不碰 MaxConcurrent。两段都是先排队、后放行。
func TestV2ConcurrencyDefaultIsThree(t *testing.T) {
	se, agentID := concurrencyEnv(t)
	for i := 0; i < 6; i++ {
		task := se.Submit(fmt.Sprintf("first-%d", i), model.TaskMedium, agentID)
		if got := se.Task(task.ID).State; got != model.TaskQueued {
			t.Fatalf("全部暂停时提交的任务应停在排队，实际 %s", got)
		}
	}
	var first []int64
	tasks, _, err := se.Store.ListTasks(context.Background(), store.TaskFilter{AgentID: &agentID})
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		first = append(first, task.ID)
	}
	p := se.watchRunning(agentID)
	se.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = false })
	se.waitAllStarted(first)
	peak := p.stop()
	if peak != 3 {
		t.Fatalf("出厂设置下同时执行中的任务应恰好占满 3 个执行位，观察到的最大值是 %d", peak)
	}
	se.Settle()

	// 第二段：并发数改为 2。上一批已全部跑完（工作目录互斥开着，每个任务各用各的目录，互不干扰）
	se.SetSchedule(func(s *model.ScheduleSettings) {
		s.MaxConcurrent = 2
		s.PauseAll = true
	})
	var second []int64
	for i := 0; i < 6; i++ {
		second = append(second, se.Submit(fmt.Sprintf("second-%d", i), model.TaskMedium, agentID).ID)
	}
	p2 := se.watchRunning(agentID)
	se.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = false })
	se.waitAllStarted(second)
	if peak := p2.stop(); peak != 2 {
		t.Fatalf("并发数改为 2 后同时执行中的任务应恰好占满 2 个执行位，观察到的最大值是 %d", peak)
	}
}

func indexOfID(ids []int64, id int64) int {
	for i, x := range ids {
		if x == id {
			return i
		}
	}
	return -1
}
