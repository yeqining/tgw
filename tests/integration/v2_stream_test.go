package integration

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/tools/fakeupstream/fakeupstream"
)

// 这个文件对应 tasks.md 的 T145 与契约第 6 节：任务每次状态迁移、优先级修改、执行结束、token 用量更新后，
// /api/stream 推送 tasks.changed，数据是 {"taskIds":[…]}，每秒合并一次（FR-134：看板 5 秒内看到）。

// streamEvent 是 /api/stream 上读到的一条事件。
type streamEvent struct {
	name string
	data string
}

// openStream 订阅 /api/stream，返回事件通道与关闭函数。读 goroutine 在响应体关闭后退出。
// 通道带缓冲；测试不去读的期间最多积压 256 条，超出后读 goroutine 阻塞（响应体关闭时解除）。
func openStream(t *testing.T, e *Env) (<-chan streamEvent, func()) {
	t.Helper()
	resp, err := e.Client.Get(e.Server.URL + "/api/stream")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("事件流的状态不对：status=%d", resp.StatusCode)
	}
	ch := make(chan streamEvent, 256)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(ch)
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		cur := streamEvent{}
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				cur.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				cur.data = strings.TrimPrefix(line, "data: ")
			case line == "":
				if cur.name != "" {
					ch <- cur
				}
				cur = streamEvent{}
			}
		}
	}()
	return ch, func() {
		_ = resp.Body.Close()
		<-done
	}
}

// taskIDsOf 解析一条 tasks.changed 的数据；不是这个事件或数据不合形时终止测试。
func taskIDsOf(t *testing.T, ev streamEvent) []int64 {
	t.Helper()
	if ev.name != "tasks.changed" {
		t.Fatalf("想要 tasks.changed，收到 %s（%s）", ev.name, ev.data)
	}
	var d struct {
		TaskIDs []int64 `json:"taskIds"`
	}
	if err := json.Unmarshal([]byte(ev.data), &d); err != nil {
		t.Fatalf("tasks.changed 的数据不是 JSON：%s", ev.data)
	}
	return d.TaskIDs
}

// nextTaskChanged 等下一条 tasks.changed，最多 wait。期间别的 events 记进 skipped 供诊断。
func nextTaskChanged(t *testing.T, ch <-chan streamEvent, what string, wait time.Duration) streamEvent {
	t.Helper()
	deadline := time.After(wait)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("%s：事件流被关闭", what)
			}
			if ev.name == "tasks.changed" {
				return ev
			}
		case <-deadline:
			t.Fatalf("%s：%.0f 秒内没有等到 tasks.changed", what, wait.Seconds())
		}
	}
}

// contains 报告 ids 里有没有 id。
func containsID(ids []int64, id int64) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

// streamGroup 建一个假上游和一个只含它的 token group，返回组的 id。
// 一个用例里调一次，几个 agent 可以共用这一个组。
func streamGroup(se *SchedEnv) int64 {
	se.t.Helper()
	up := se.FakeUpstream("stream-u", fakeupstream.ProtoOpenAI)
	uid := se.AddUpstream("stream-u", up.URL(), model.ProtocolOpenAI, modelFake)
	return se.AddGroup(modelFake, Member{Upstream: uid, Model: modelFake})
}

// TestV2StreamTaskChangedCarriesIDs：事件带着**变化的那个**任务的编号，不捎带别的任务。
func TestV2StreamTaskChangedCarriesIDs(t *testing.T) {
	se := NewSched(t)
	agent := se.AddFakeAgent(streamGroup(se), FakeAgentOptions{Name: "a"})
	// 全部暂停：提交后任务停在排队里，不启动进程，这一段只看「提交」这一次变化。
	se.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = true })

	ch, closeStream := openStream(t, se.Env)
	defer closeStream()

	// 提交两个任务：事件要各带各的编号。
	submitted := se.Submit("stream-ids-1", model.TaskLow, agent)
	other := se.Submit("stream-ids-2", model.TaskLow, agent)

	deadline := time.After(5 * time.Second)
	seen1, seen2 := false, false
	for !(seen1 && seen2) {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatal("事件流被关闭")
			}
			if ev.name != "tasks.changed" {
				continue
			}
			ids := taskIDsOf(t, ev)
			if len(ids) == 0 {
				t.Errorf("tasks.changed 没有带任务编号：%s", ev.data)
			}
			seen1 = seen1 || containsID(ids, submitted.ID)
			seen2 = seen2 || containsID(ids, other.ID)
			for _, id := range ids {
				if id != submitted.ID && id != other.ID {
					t.Errorf("tasks.changed 带了没有变化过的任务 %d：%s", id, ev.data)
				}
			}
		case <-deadline:
			t.Fatalf("5 秒内没有收到两个任务的 tasks.changed（%v、%v）", seen1, seen2)
		}
	}
}

// TestV2StreamTaskChangedCoalesced：同一秒内的多次变化合并成一条事件（契约第 6 节「每秒合并一次」）。
// 用不启动进程的变化来制造：对排队中的任务连续改 5 次优先级，全部落在同一个合并窗口里。
func TestV2StreamTaskChangedCoalesced(t *testing.T) {
	se := NewSched(t)
	agent := se.AddFakeAgent(streamGroup(se), FakeAgentOptions{Name: "a"})
	se.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = true })
	task := se.Submit("stream-coalesce", model.TaskLow, agent)

	ch, closeStream := openStream(t, se.Env)
	defer closeStream()

	// 等到「提交」那一条并丢弃，从干净的状态开始数。
	nextTaskChanged(t, ch, "提交之后", 5*time.Second)

	prios := []model.TaskPriority{model.TaskHigh, model.TaskLow, model.TaskMedium, model.TaskHigh, model.TaskMedium}
	for _, p := range prios {
		if _, err := se.Sched.SetPriority(context.Background(), task.ID, p); err != nil {
			t.Fatalf("改优先级失败：%v", err)
		}
	}

	// 5 次变化必须在同一个合并窗口（1 秒）之内：读 1.5 秒，其间含这个任务的 tasks.changed 只应有一条。
	count := 0
	timer := time.NewTimer(1500 * time.Millisecond)
	defer timer.Stop()
loop:
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatal("事件流被关闭")
			}
			if ev.name == "tasks.changed" && containsID(taskIDsOf(t, ev), task.ID) {
				count++
			}
		case <-timer.C:
			break loop
		}
	}
	if count != 1 {
		t.Errorf("同一秒内 5 次变化应合并成 1 条 tasks.changed，收到 %d 条", count)
	}
	if got := se.Task(task.ID).Priority; got != model.TaskMedium {
		t.Errorf("最后一次优先级应是「中」，实际 %s", got)
	}
}

// TestV2StreamTaskChangedOnEveryChange：契约第 6 节列的状态变化之后看板都能收到含该任务的事件——
// 提交、执行结束、暂停、继续。
// 不在这里数「启动」与「执行中记下会话标识」各推了几次：推送每秒合并一次，真实进程的「受理 → 启动」
// 在几毫秒内连着发生，两条会合成一条，数不清。「会话标识落库也推送」改在调度器单测里按次数断言
// （TestSessionRecordedNotifiesDashboard），那里的假进程不退出、没有别的变化。
func TestV2StreamTaskChangedOnEveryChange(t *testing.T) {
	se := NewSched(t)
	// 假 agent 先睡 1.5 秒再调用网关并结束：让「执行结束」落在「受理」之后的下一个合并窗口（1 秒）里。
	// 不睡的话受理、启动、结束三次变化合成一条事件，下面第 2 步就没有事件可等。
	// 慢机器只会让它更晚结束，不会更早，所以这个间隔是下界、不是赌时序。
	gid := streamGroup(se)
	agent := se.AddFakeAgent(gid, FakeAgentOptions{
		Name:   "a",
		Script: script(map[string]any{"sleepMs": 1500}, map[string]any{"call": 1}),
	})

	ch, closeStream := openStream(t, se.Env)
	defer closeStream()

	// 1. 提交（受理：→ queued）。
	task := se.Submit("stream-every", model.TaskMedium, agent)
	ev := nextTaskChanged(t, ch, "提交之后", 5*time.Second)
	if !containsID(taskIDsOf(t, ev), task.ID) {
		t.Fatalf("提交之后的 tasks.changed 没有带任务 %d：%s", task.ID, ev.data)
	}

	// 2. 执行结束（→ done，token 用量更新）。启动的那条并进了上一条，所以这里不数条数，
	//    只要求「到达已完成之后」仍能等到一条含它的——它证明执行结束这次变化推送了。
	se.WaitState(task.ID, model.TaskDone)
	found := false
	deadline := time.After(5 * time.Second)
	for !found {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatal("事件流被关闭")
			}
			if ev.name == "tasks.changed" && containsID(taskIDsOf(t, ev), task.ID) {
				found = true
			}
		case <-deadline:
			t.Fatalf("任务到达已完成之后 5 秒内没有收到含它的 tasks.changed")
		}
	}

	// 3. 暂停与继续（对执行中的任务：终止进程 → 已暂停；继续 → 回到排队）。
	//    先等「受理」的事件发出（一个合并窗口过去）再暂停，暂停才一定落在新的窗口里。
	//    暂停之后任务不再执行，所以这里不受合并影响：每个操作之后恰好一条含它的事件。
	//    「继续」之前打开「全部暂停」，任务回到排队后不再启动，没有别的变化混进来。
	long := se.AddFakeAgent(gid, FakeAgentOptions{
		Name:   "long",
		Script: script(map[string]any{"sleepMs": 3000}, map[string]any{"call": 1}),
	})
	second := se.Submit("stream-pause", model.TaskMedium, long)
	nextTaskChanged(t, ch, "第二个任务提交之后", 5*time.Second)
	se.WaitState(second.ID, model.TaskRunning)

	if _, err := se.Sched.Pause(context.Background(), second.ID); err != nil {
		t.Fatalf("暂停失败：%v", err)
	}
	if ev := nextTaskChanged(t, ch, "暂停之后", 5*time.Second); !containsID(taskIDsOf(t, ev), second.ID) {
		t.Errorf("暂停之后的 tasks.changed 没有带任务 %d：%s", second.ID, ev.data)
	}

	se.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = true })
	if _, err := se.Sched.Resume(context.Background(), second.ID); err != nil {
		t.Fatalf("继续失败：%v", err)
	}
	if ev := nextTaskChanged(t, ch, "继续之后", 5*time.Second); !containsID(taskIDsOf(t, ev), second.ID) {
		t.Errorf("继续之后的 tasks.changed 没有带任务 %d：%s", second.ID, ev.data)
	}
}
