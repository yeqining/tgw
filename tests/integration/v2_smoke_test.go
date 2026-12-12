package integration

// T128 的冒烟用例：证明骨架接通的那条链路是真的——
//   提交 → 调度器启动真实的假 agent 进程 → 它经 HTTP 调用进程内的网关、转到假上游 → 进程退出 → 判定为完成。
// 每一步都在库里留下证据（任务状态、执行记录、调用记录的 task_run_id），逐个断言。

import (
	"testing"

	"tgw/internal/model"
	"tgw/tools/fakeupstream/fakeupstream"
)

// TestV2HarnessSmoke：一个任务走完「提交 → 执行 → 完成」的全过程。
func TestV2HarnessSmoke(t *testing.T) {
	se := NewSched(t)
	up := se.FakeUpstream("u", fakeupstream.ProtoOpenAI)
	uid := se.AddUpstream("u", up.URL(), model.ProtocolOpenAI, modelFake)
	gid := se.AddGroup(modelFake, Member{Upstream: uid, Model: modelFake})

	agentID := se.AddFakeAgent(gid, FakeAgentOptions{
		Script: script(
			map[string]any{"session": "sess-smoke"},
			map[string]any{"call": 2},
			map[string]any{"print": "done: smoke"},
			map[string]any{"exit": 0},
		),
	})

	task := se.Submit("smoke", model.TaskMedium, agentID)
	if task.State != model.TaskQueued {
		t.Fatalf("受理后应在排队，得到 %s", task.State)
	}

	// 受理时调度器自己跑了一轮（Submit 的回执在 pass 之前，随后那一轮会启动它）。
	se.WaitState(task.ID, model.TaskRunning)

	// 假 agent 是真实进程：它按脚本调用两次网关后退出。退出是真实时间里的异步事件，按状态推送等。
	got := se.WaitState(task.ID, model.TaskDone)

	_ = got
	if n := up.Requests(); n != 2 {
		t.Errorf("假上游应收到 2 个请求，得到 %d", n)
	}

	// 执行记录：一条，success，退出码 0
	runs := se.Runs(task.ID)
	if len(runs) != 1 {
		t.Fatalf("应有一条执行记录，得到 %d", len(runs))
	}
	r := runs[0]
	if r.EndReason != model.RunSuccess {
		t.Errorf("结束原因应为 success，得到 %s", r.EndReason)
	}
	if r.ExitCode == nil || *r.ExitCode != 0 {
		t.Errorf("退出码应为 0，得到 %v", r.ExitCode)
	}
	if r.FinishedAt == nil {
		t.Error("执行记录应已结束")
	}
	// 会话标识取自输出流（system/init 事件），记在任务上供之后续接
	if got.SessionID == nil || *got.SessionID != "sess-smoke" {
		t.Errorf("任务应记下会话标识 sess-smoke，得到 %v", got.SessionID)
	}
	// 输出末尾里有假 agent 打印的那一行；假 agent 写到标准错误的回显也在（stderr 同样进缓冲）
	if want := "done: smoke"; !containsLine(r.OutputTail, want) {
		t.Errorf("输出末尾应含 %q，得到 %q", want, r.OutputTail)
	}

	// 调用记录：两条，都带执行标识——调度器靠它把「这次执行的模型调用」找回来判定额度
	calls := se.CallsForRun(r.RunID)
	if len(calls) != 2 {
		t.Fatalf("这次执行应有 2 条调用记录，得到 %d", len(calls))
	}
	for i, c := range calls {
		if c.TaskRunID == nil || *c.TaskRunID != r.RunID {
			t.Errorf("第 %d 条调用应记下 task_run_id=%s，得到 %v", i, r.RunID, c.TaskRunID)
		}
		if c.Outcome != model.OutcomeSuccess {
			t.Errorf("第 %d 条调用应为 success，得到 %s", i, c.Outcome)
		}
		if c.KeyID == nil || *c.KeyID != se.agentKeyID(agentID) {
			t.Errorf("第 %d 条调用应记在 agent 的 Key 下，得到 %v", i, c.KeyID)
		}
	}
	// 全库只有这两条：没有别的调用混进来
	if all := se.Calls(); len(all) != 2 {
		t.Errorf("全库应有 2 条调用记录，得到 %d", len(all))
	}

	// 事件：受理 → 执行中 → 已完成
	var states []model.TaskState
	for _, e := range se.Events(task.ID) {
		states = append(states, e.ToState)
	}
	if got, want := joinStates(states), "queued>running>done"; got != want {
		t.Errorf("状态历史应为 %s，得到 %s", want, got)
	}
}

// TestV2HarnessQuotaRejected：骨架能表达「额度不足」——假 agent 经 agent 的 Key 调用网关，
// Key 上的阈值把它挡下，调用记录是 rejected_threshold，进程以非 0 退出，任务进等待额度。
// 这是 T134 的最小形态，放在这里是为了确认骨架具备构造它的手段。
func TestV2HarnessQuotaRejected(t *testing.T) {
	se := NewSched(t)
	up := se.FakeUpstream("u", fakeupstream.ProtoOpenAI)
	uid := se.AddUpstream("u", up.URL(), model.ProtocolOpenAI, modelFake)
	gid := se.AddGroup(modelFake, Member{Upstream: uid, Model: modelFake})
	agentID := se.AddFakeAgent(gid, FakeAgentOptions{
		// 调用 2 次；第一次成功、第二次被阈值挡下时 fakeagent 以 1 退出（它的 callGateway 见到非 200 就报错退出）
		Script: script(map[string]any{"call": 2}, map[string]any{"exit": 0}),
	})
	se.SetSchedule(shortIntervals)
	// agent 的 Key 上限 1 次
	se.AddThreshold(onKey(se.agentKeyID(agentID), "agent 1 次", model.WindowSliding, model.HourMS, 1))

	task := se.Submit("quota", model.TaskHigh, agentID)
	got := se.WaitState(task.ID, model.TaskWaitingQuota)

	if up.Requests() != 1 {
		t.Errorf("假上游应只收到 1 个请求（第二次没发出去），得到 %d", up.Requests())
	}
	if got.NextRetryAt == nil {
		t.Fatal("进入等待额度后应有下次重试时刻")
	}
	if want := got.StateSince + 60_000; *got.NextRetryAt != want {
		t.Errorf("下次重试时刻应为进入等待的时刻 + 间隔（1 分钟）：%d，得到 %d", want, *got.NextRetryAt)
	}
	r := se.lastRun(task.ID)
	if r.EndReason != model.RunQuota || r.QuotaKind != model.QuotaKeyThreshold {
		t.Errorf("执行记录应为 quota / key_threshold，得到 %s / %s", r.EndReason, r.QuotaKind)
	}
	calls := se.CallsForRun(r.RunID)
	if len(calls) != 2 {
		t.Fatalf("应有 2 条调用记录（一条成功、一条被拒），得到 %d", len(calls))
	}
	// 第一条真的到达了上游、成功了；第二条才是被阈值挡下的——两条的 key_id 都是 agent 的 Key，
	// 证明这是「额度用完」而不是别的拒绝（例如鉴权失败：那会是 rejected_auth）
	if calls[0].Outcome != model.OutcomeSuccess {
		t.Errorf("第一条调用应成功，得到 %s", calls[0].Outcome)
	}
	if calls[1].Outcome != model.OutcomeRejectedThreshold {
		t.Errorf("最后一条调用应为 rejected_threshold，得到 %s", calls[1].Outcome)
	}
	for i, c := range calls {
		if c.KeyID == nil || *c.KeyID != se.agentKeyID(agentID) {
			t.Errorf("第 %d 条调用应记在 agent 的 Key 下，得到 %v", i, c.KeyID)
		}
	}
}

// containsLine 报告多行文本里是否有整行等于 want 的那一行。
func containsLine(text, want string) bool {
	start := 0
	for start <= len(text) {
		end := start
		for end < len(text) && text[end] != '\n' {
			end++
		}
		if text[start:end] == want {
			return true
		}
		if end >= len(text) {
			break
		}
		start = end + 1
	}
	return false
}

// joinStates 把状态序列拼成 a>b>c，便于断言与报错。
func joinStates(states []model.TaskState) string {
	out := ""
	for i, s := range states {
		if i > 0 {
			out += ">"
		}
		out += string(s)
	}
	return out
}
