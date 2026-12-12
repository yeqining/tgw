package integration

// T136：重启恢复的集成测试，对应 spec SC-103、US3b 场景 12 与 Edge Cases「TGW 进程重启时任务正在执行」。
//
// 两种重启路径，库里的样子不同（data-model.md 第 5 节）：
//
//	Restart  正常关闭：收尾流程跑完，执行中的任务已回排队、执行记录已写 restart
//	Crash    非正常退出：没有收尾流程，库里留着 running 的任务与没结束的执行记录，由下一次启动的 Recover 收尾
//
// 「仍能续接会话」的证据不靠执行记录上的 resumed 标志，而靠假 agent 真的答出了「只有之前的会话才知道的信息」
// （做法与 v2_quota_test.go 的 SC-102 相同）：重启前把会话记录里的暗号换掉，续接上了才答得出新的那句。
// 假 agent 的会话记录在工作目录下，工作目录在测试的临时目录里，重启后仍在。

import (
	"context"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/tools/fakeupstream/fakeupstream"
)

// restartHoldMS 是「把自己挂住」的时长：要盖过测试从「任务进入执行中」到「重启」之间的全部动作。
// 它只是上限——重启会终止进程，任务不会真的跑这么久。
const restartHoldMS = 60_000

// reboots 是两种重启路径，每个用例各走一遍。
var reboots = []struct {
	name   string
	reboot func(*SchedEnv)
}{
	{"正常关闭后启动", (*SchedEnv).Restart},
	{"非正常退出后启动", (*SchedEnv).Crash},
}

// rebootEnv 搭一个带调度器、一个假上游与一个假 agent 的环境，返回环境、agent 的 id 与假上游。
func rebootEnv(t *testing.T, agentScript string, quotaLimit bool) (*SchedEnv, int64, *Fake) {
	t.Helper()
	se := NewSched(t)
	up := se.FakeUpstream("u", fakeupstream.ProtoOpenAI)
	uid := se.AddUpstream("u", up.URL(), model.ProtocolOpenAI, modelFake)
	gid := se.AddGroup(modelFake, Member{Upstream: uid, Model: modelFake})
	agentID := se.AddFakeAgent(gid, FakeAgentOptions{Script: agentScript})
	se.SetSchedule(shortIntervals) // 重试间隔 1 分钟
	if quotaLimit {
		se.AddThreshold(onKey(se.agentKeyID(agentID), "agent 1 次", model.WindowSliding, model.HourMS, 1))
	}
	return se, agentID, up
}

// TestV2RestartWaitingQuota：SC-103——任务处于「等待额度」时重启 TGW；重启后状态、下次重试时刻、
// 重试次数不变，到点重试时仍能续接同一个会话。
func TestV2RestartWaitingQuota(t *testing.T) {
	for _, tc := range reboots {
		t.Run(tc.name, func(t *testing.T) {
			se, agentID, up := rebootEnv(t, quotaScript(), true)

			task := se.Submit("restart-quota", model.TaskHigh, agentID)
			waiting := se.WaitState(task.ID, model.TaskWaitingQuota)
			sessionID := derefStr(waiting.SessionID)
			if sessionID == "" {
				t.Fatal("前置：额度不足被打断前应已记下会话标识")
			}

			// 重启前把会话记录里的暗号换掉：只有续接上同一个会话，之后的执行才答得出这一句
			replaced := "只有之前的会话才知道：枇杷"
			if err := overwriteSession(sessionDirOf(task), sessionID, replaced); err != nil {
				t.Fatal(err)
			}

			tc.reboot(se)
			// 等重启后的第一轮调度跑完再读库：Start 只是「请求」跑一轮，返回时它可能还没跑。
			// 这里递交一次 Drain 只为等它；「第一轮由调度器自己发起、不需要外部事件」由 TestV2RestartRunning 验证
			// （那里从头到尾不递交任何事件，只等状态推送）。
			se.Drain()

			after := se.Task(task.ID)
			if after.State != model.TaskWaitingQuota {
				t.Fatalf("重启后应仍是等待额度，得到 %s", after.State)
			}
			if derefInt64(after.NextRetryAt) != derefInt64(waiting.NextRetryAt) {
				t.Errorf("下次重试时刻应不变：原为 %d，得到 %d", derefInt64(waiting.NextRetryAt), derefInt64(after.NextRetryAt))
			}
			if after.AutoRetryCount != waiting.AutoRetryCount || after.ManualRetryCount != waiting.ManualRetryCount {
				t.Errorf("重试次数应不变：原为自动 %d / 手动 %d，得到 %d / %d",
					waiting.AutoRetryCount, waiting.ManualRetryCount, after.AutoRetryCount, after.ManualRetryCount)
			}
			if derefStr(after.SessionID) != sessionID {
				t.Errorf("会话标识应不变：原为 %q，得到 %v", sessionID, after.SessionID)
			}
			if n := len(se.Runs(task.ID)); n != 1 {
				t.Errorf("重启不应新建执行记录（等待额度的任务不占执行位），得到 %d 条", n)
			}
			// 没到重试时刻：重启后的第一轮调度不该动它
			se.AdvanceDrain(time.Minute - time.Millisecond)
			if got := se.Task(task.ID).State; got != model.TaskWaitingQuota {
				t.Fatalf("重试时刻未到，应仍在等待额度，得到 %s", got)
			}

			// 额度恢复，到点重试：续接同一个会话并做完
			se.removeThresholdsOf(se.agentKeyID(agentID))
			se.AdvanceDrain(time.Millisecond)
			se.WaitState(task.ID, model.TaskDone)

			runs := se.Runs(task.ID)
			if len(runs) != 2 {
				t.Fatalf("应有两条执行记录，得到 %d", len(runs))
			}
			second := runs[1]
			if !second.Resumed || second.IsAutoRetry {
				t.Errorf("第二次执行应是续接且不是自动重试，得到 resumed=%v is_auto_retry=%v", second.Resumed, second.IsAutoRetry)
			}
			if second.StartedAt < derefInt64(waiting.NextRetryAt) {
				t.Errorf("重试应在原定的重试时刻之后开始：重试时刻 %d，开始 %d", derefInt64(waiting.NextRetryAt), second.StartedAt)
			}
			if !containsLine(second.OutputTail, replaced) {
				t.Errorf("重启后的重试应续接同一个会话、答出之前会话里记下的信息 %q；输出末尾：\n%s", replaced, second.OutputTail)
			}
			if got := reportedSession(second.OutputTail); got != sessionID {
				t.Errorf("第二次执行报出的应是同一个会话标识 %s，得到 %q", sessionID, got)
			}
			if n := up.Requests(); n != 3 {
				t.Errorf("假上游应收到 3 个请求（重启前 1 个、重试 2 个），得到 %d", n)
			}
		})
	}
}

// TestV2RestartYieldingReassessed：US3b 场景 12——任务处于「让路中」时重启，系统重新判断让路规则：
// 仍有更高优先级的阻塞任务则保持让路，否则回到排队。
//
// 让路中的任务原本在排队、从未启动；解除后回排队，轮到它时从头开始（没有会话可续接）。
func TestV2RestartYieldingReassessed(t *testing.T) {
	for _, tc := range reboots {
		// 分支一：阻塞任务仍在等待额度 → 保持让路，不被调度
		t.Run(tc.name+"：阻塞任务仍在则保持让路", func(t *testing.T) {
			se, _, low, high := yieldEnv(t)
			before := se.Task(low)

			tc.reboot(se)
			se.Drain() // 等第一轮（让路重算在那一轮里）跑完再读库

			after := se.Task(low)
			if after.State != model.TaskYielding {
				t.Fatalf("仍有更高优先级的阻塞任务，重启后应保持让路中，得到 %s", after.State)
			}
			if derefInt64(after.YieldingTo) != high {
				t.Errorf("应仍在给任务 #%d 让路，得到 yielding_to=%v", high, after.YieldingTo)
			}
			// 让路中的任务不占执行位，重启不打断它：让路开始以来的时长只会随假时钟增长
			if after.YieldMS < before.YieldMS {
				t.Errorf("累计让路时长不应因重启而减少：重启前 %d，重启后 %d", before.YieldMS, after.YieldMS)
			}
			// 「全部暂停」是 yieldEnv 为了压住执行位而打开的；关掉它，让路规则才是低优先级任务没被启动的唯一原因
			se.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = false })
			se.Settle()
			if got := se.Task(low).State; got != model.TaskYielding {
				t.Fatalf("阻塞任务仍在等待额度，让路中的任务不应被调度，得到 %s", got)
			}
			if n := len(se.Runs(low)); n != 0 {
				t.Errorf("让路中的任务不应被执行，得到 %d 条执行记录", n)
			}
		})

		// 分支二：阻塞任务已终结 → 让路解除，回到排队，重启后由第一轮调度启动
		t.Run(tc.name+"：阻塞任务已终结则回到排队", func(t *testing.T) {
			se, agentID, low, high := yieldEnv(t)

			// 高优先级任务取消：让路的原因消失，低优先级任务回到排队。
			// 执行位此刻被「全部暂停」压着，它回到排队后不会被启动——这正是要重启的状态。
			if _, err := se.Sched.Cancel(context.Background(), high); err != nil {
				t.Fatal(err)
			}
			back := se.WaitState(low, model.TaskQueued)
			if back.YieldingTo != nil {
				t.Fatalf("解除让路后不应再有让路对象，得到任务 #%d", derefInt64(back.YieldingTo))
			}

			tc.reboot(se)
			se.Drain() // 等第一轮跑完再读库（「全部暂停」开着，排队中的任务不会被启动）
			queued := se.Task(low)
			if queued.State != model.TaskQueued {
				t.Fatalf("重启后任务应在排队中，得到 %s", queued.State)
			}
			if n := len(se.Runs(low)); n != 0 {
				t.Fatalf("前置：让路中的任务从未启动，得到 %d 条执行记录", n)
			}

			// 额度恢复（阈值已在高优先级任务上用掉，不放开的话它也做不完），放行后由第一轮调度启动
			se.removeThresholdsOf(se.agentKeyID(agentID))
			se.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = false })
			se.WaitState(low, model.TaskDone)

			runs := se.Runs(low)
			if len(runs) != 1 || runs[0].Resumed {
				t.Errorf("从未启动过的任务应从头开始执行一次，得到 %+v", runs)
			}
			// 状态历史里让路的那一段：queued → yielding → queued，随后才是 running
			var states []model.TaskState
			for _, e := range se.Events(low) {
				states = append(states, e.ToState)
			}
			if got, want := joinStates(states), "queued>yielding>queued>running>done"; got != want {
				t.Errorf("状态历史应为 %s，得到 %s", want, got)
			}
		})
	}
}

// yieldEnv 搭出让路场景，返回环境与低、高优先级两个任务。返回时：高优先级任务在等待额度（它是阻塞任务），
// 低优先级任务在让路中且从未启动；「全部暂停」打开着（见下）。
//
// 构造：全局并发数 1，agent 的 Key 上限 1 次。高优先级任务的脚本调用网关 2 次——第 1 次成功、第 2 次被挡，
// 于是因额度不足被打断。低优先级任务排在它后面：高优先级任务受阻后它转为让路，不会启动。
// 因为让路规则只在有阻塞任务时才压得住它，场景的分支二里阻塞任务会被取消——那时要靠「全部暂停」
// 保证它停在排队里，所以两个分支都在「全部暂停」打开的状态下重启，由测试自己决定何时放行。
func yieldEnv(t *testing.T) (se *SchedEnv, agentID, low, high int64) {
	t.Helper()
	se, agentID, _ = rebootEnv(t, script(map[string]any{"call": 2}, map[string]any{"exit": 0}), true)
	se.SetSchedule(func(s *model.ScheduleSettings) {
		s.MaxConcurrent = 1
		s.PauseAll = true
	})
	// 两个任务共用挂在 agent 上的那份脚本（调用网关 2 次），用优先级与启动先后把它们区分开：
	// 唯一的执行位给高优先级任务——它第 1 次调用成功、第 2 次被挡，因额度不足被打断。
	// 不报会话标识：这里只关心让路规则。
	hTask := se.Submit("yield-high", model.TaskHigh, agentID)
	// 低优先级任务排在它后面：高优先级任务受阻后它转为让路，轮不到它启动
	lTask := se.Submit("yield-low", model.TaskLow, agentID)

	// 放行：唯一执行位给高优先级任务；它受阻后，随后那一轮调度把低优先级任务转为让路
	se.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = false })
	se.WaitState(hTask.ID, model.TaskWaitingQuota)
	low = lTask.ID
	high = hTask.ID

	// 压住执行位（分支二里阻塞任务终结后，低优先级任务要停在排队里）
	se.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = true })
	got := se.WaitState(low, model.TaskYielding)
	if derefInt64(got.YieldingTo) != high {
		t.Fatalf("前置：低优先级任务应给任务 #%d 让路，得到 yielding_to=%v", high, got.YieldingTo)
	}
	if n := len(se.Runs(low)); n != 0 {
		t.Fatalf("前置：低优先级任务不应被执行，得到 %d 条执行记录", n)
	}
	if got := se.Task(high); !got.QuotaBlocked {
		t.Fatalf("前置：高优先级任务应在阻塞集合里，得到 %+v", got)
	}
	return se, agentID, low, high
}

// TestV2RestartRunning：Edge Cases「TGW 进程重启时任务正在执行」——agent 进程随之终止；重启后任务回到排队，
// 执行记录的结束原因为「进程重启」，不消耗自动重试机会；轮到它时续接原来的会话。
func TestV2RestartRunning(t *testing.T) {
	for _, tc := range reboots {
		t.Run(tc.name, func(t *testing.T) {
			// 同一份脚本跑两次：第一次报出新会话、记下暗号、把自己挂住（等着被重启终止）；
			// 第二次是续接——挂住的那一步标了 unlessResume，所以直接往下走；remember 不覆盖，recall 答出的是
			// 会话里原有的内容。
			holdScript := script(
				map[string]any{"session": "new"},
				map[string]any{"remember": quotaSecret},
				map[string]any{"sleepMs": restartHoldMS, "unlessResume": true},
				map[string]any{"recall": true},
				map[string]any{"exit": 0},
			)
			se, agentID, _ := rebootEnv(t, holdScript, false)
			task := se.Submit("restart-running", model.TaskMedium, agentID)
			se.WaitState(task.ID, model.TaskRunning)
			sessionID := se.WaitSession(task.ID)
			first := se.lastRun(task.ID)

			// 续接的证据：把会话记录里的暗号换掉
			replaced := "只有之前的会话才知道：枇杷"
			if err := overwriteSession(sessionDirOf(task), sessionID, replaced); err != nil {
				t.Fatal(err)
			}

			tc.reboot(se)

			// 被打断的执行记录：结束原因为「进程重启」；回排队的来源是 restart（不是重试）
			runs := se.Runs(task.ID)
			if len(runs) < 1 || runs[0].RunID != first.RunID {
				t.Fatalf("第一条执行记录应仍在，得到 %+v", runs)
			}
			if runs[0].FinishedAt == nil || runs[0].EndReason != model.RunRestart {
				t.Errorf("被打断的执行应结束且原因为 restart，得到 finished=%d reason=%q", derefInt64(runs[0].FinishedAt), runs[0].EndReason)
			}
			if !hasRestartEvent(se, task.ID) {
				t.Errorf("状态历史应有来源为 restart 的回排队，得到 %+v", se.Events(task.ID))
			}

			done := se.WaitState(task.ID, model.TaskDone)
			if done.AutoRetryCount != 0 {
				t.Errorf("重启不消耗自动重试机会：auto_retry_count 应为 0，得到 %d", done.AutoRetryCount)
			}
			if done.ManualRetryCount != 0 {
				t.Errorf("重启不算手动重试：manual_retry_count 应为 0，得到 %d", done.ManualRetryCount)
			}
			runs = se.Runs(task.ID)
			if len(runs) != 2 {
				t.Fatalf("应有两条执行记录，得到 %d", len(runs))
			}
			second := runs[1]
			if !second.Resumed || second.IsAutoRetry {
				t.Errorf("恢复后的执行应是续接且不是自动重试，得到 resumed=%v is_auto_retry=%v", second.Resumed, second.IsAutoRetry)
			}
			if second.StartedAt < derefInt64(runs[0].FinishedAt) {
				t.Errorf("恢复后的执行应在被打断的执行结束之后开始：结束 %d，开始 %d", derefInt64(runs[0].FinishedAt), second.StartedAt)
			}
			if !containsLine(second.OutputTail, replaced) {
				t.Errorf("轮到它时应续接原来的会话、答出之前会话里记下的信息 %q；输出末尾：\n%s", replaced, second.OutputTail)
			}
			if got := reportedSession(second.OutputTail); got != sessionID {
				t.Errorf("恢复后的执行报出的应是同一个会话标识 %s，得到 %q；输出末尾：\n%s", sessionID, got, second.OutputTail)
			}
			// 状态历史：queued → running → queued（restart）→ running → done，中间没有失败
			var states []model.TaskState
			for _, e := range se.Events(task.ID) {
				states = append(states, e.ToState)
				if e.ToState == model.TaskFailed {
					t.Errorf("重启不应导致失败：%+v", e)
				}
			}
			if got, want := joinStates(states), "queued>running>queued>running>done"; got != want {
				t.Errorf("状态历史应为 %s，得到 %s", want, got)
			}
		})
	}
}

// hasRestartEvent 报告任务的历史里是否有「来源为进程重启」的回排队。
func hasRestartEvent(se *SchedEnv, taskID int64) bool {
	for _, e := range se.Events(taskID) {
		if e.ToState == model.TaskQueued && e.Source == model.SourceRestart {
			return true
		}
	}
	return false
}
