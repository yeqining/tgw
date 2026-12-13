package integration

// 任务的操作接口（tasks.md T146；contracts/dashboard-api.md 1.5 节）。全部走真实 HTTP，与看板同一条路径。
//
// 写操作的约定：「递交调度器后返回 202，响应体是该任务此刻的状态」；当前状态不允许时 409，
// 其中对终态任务取消是 already_finished、对已完成或已取消的任务重试是 not_retryable，其余是 invalid_state。
//
// 额度与让路的构造复用 v2_restart_test.go 里已验证过的 rebootEnv / yieldEnv，不另造。

import (
	"net/http"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/tools/fakeupstream/fakeupstream"
)

// actionTask 是操作接口的响应体里本文件用到的字段。taskJSON 没有「重试次数」等几个字段，这里补上。
type actionTask struct {
	taskJSON
	AutoRetryCount   int     `json:"autoRetryCount"`
	ManualRetryCount int     `json:"manualRetryCount"`
	NextRetryAt      *int64  `json:"nextRetryAt"`
	FailureReason    *string `json:"failureReason"`
	QuotaBlocked     bool    `json:"quotaBlocked"`
}

// act 对任务 id 做一个操作，断言状态码，返回响应体里的任务。
func act(t *testing.T, se *SchedEnv, what string, id int64, action string, wantStatus int) actionTask {
	t.Helper()
	r := se.API(http.MethodPost, "/api/tasks/"+itoa(id)+"/"+action, nil)
	se.wants(r, wantStatus, what)
	var v actionTask
	se.decode(r, &v)
	return v
}

// TestV2TaskAPIPatchPriority：排队中的任务改优先级，立即体现在任务对象上（FR-117；合同 1.5 节）。
// 「改优先级触发让路规则重判」在 TestV2TaskAPIYieldPauseResume 里覆盖。
func TestV2TaskAPIPatchPriority(t *testing.T) {
	se, agentID, _ := specEnv(t, script(map[string]any{"exit": 0}))
	se.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = true }) // 停在排队里
	task := postTask(t, se, "actions-prio", map[string]any{"agentId": agentID, "priority": "low"})

	r := se.API(http.MethodPatch, "/api/tasks/"+itoa(task.ID), map[string]any{"priority": "high"})
	se.wants(r, http.StatusAccepted, "改优先级")
	var got actionTask
	se.decode(r, &got)
	if got.Priority != model.TaskHigh || got.Effective != model.TaskHigh {
		t.Errorf("响应体应已是高优先级，得到 %s（有效 %s）", got.Priority, got.Effective)
	}
	if st := se.Task(task.ID).Priority; st != model.TaskHigh {
		t.Errorf("库里的优先级应是高，得到 %s", st)
	}
	// 取值不合法：422
	r = se.API(http.MethodPatch, "/api/tasks/"+itoa(task.ID), map[string]any{"priority": "urgent"})
	if r.Status != http.StatusUnprocessableEntity {
		t.Errorf("不合法的优先级应返回 422，得到 %d %s", r.Status, r.Body)
	}
	// 没给 priority：400
	r = se.API(http.MethodPatch, "/api/tasks/"+itoa(task.ID), map[string]any{})
	if r.Status != http.StatusBadRequest {
		t.Errorf("没给 priority 应返回 400，得到 %d %s", r.Status, r.Body)
	}
}

// TestV2TaskAPIPauseRunning：执行中的任务点暂停 → 进程被终止、状态「已暂停」、执行位释放、会话标识保留；
// 点继续 → 回到排队，轮到它时续接原来的会话（US4 场景 4、5；FR-117）。
func TestV2TaskAPIPauseRunning(t *testing.T) {
	se, agentID, _ := specEnv(t, script(
		map[string]any{"session": "new"},
		map[string]any{"sleepMs": 20_000, "unlessResume": true}, // 首次执行占住执行位直到被暂停/取消；续接直接往下走
		map[string]any{"call": 1},
	))
	// 全局并发 1：「执行位被释放」靠「另一个任务随后能启动」来证明
	se.SetSchedule(func(s *model.ScheduleSettings) { s.MaxConcurrent = 1 })

	first := postTask(t, se, "actions-pause", map[string]any{"agentId": agentID})
	se.WaitState(first.ID, model.TaskRunning)
	sid := se.WaitSession(first.ID)
	if sid == "" {
		t.Fatal("前置：应取到会话标识")
	}

	// 响应体是递交时刻的状态：进程退出报告随后才处理，所以这里不断言它是已暂停；按推送等它落定。
	act(t, se, "暂停执行中的任务", first.ID, "pause", http.StatusAccepted)
	se.WaitState(first.ID, model.TaskPaused)

	// 进程被终止：执行记录的结束原因是 paused
	detail := getTask(t, se.Env, first.ID, "")
	if len(detail.Runs) != 1 {
		t.Fatalf("应有一条执行记录，得到 %d", len(detail.Runs))
	}
	if r := detail.Runs[0]; r.EndReason != model.RunPaused {
		t.Errorf("暂停应结束这次执行，end_reason = paused，得到 %q", r.EndReason)
	}
	if detail.SessionID == nil || *detail.SessionID != sid {
		t.Errorf("暂停应保留会话标识 %q，得到 %v", sid, detail.SessionID)
	}

	// 执行位被释放：并发上限 1，另一个任务现在能启动
	other := postTask(t, se, "actions-other", map[string]any{"agentId": agentID})
	se.WaitState(other.ID, model.TaskRunning)
	if st := se.Task(first.ID).State; st != model.TaskPaused {
		t.Fatalf("另一个任务启动时，被暂停的任务应仍是已暂停，得到 %s", st)
	}

	// 继续：响应体应是已回到排队
	got := act(t, se, "继续已暂停的任务", first.ID, "resume", http.StatusAccepted)
	if got.State != model.TaskQueued {
		t.Errorf("继续后响应体应是排队中，得到 %s", got.State)
	}

	// 轮到它时续接原来的会话并做完。另一个任务还占着唯一的执行位：取消它让位。
	// 不先等 running：续接跳过了 sleepMs，调用一次就结束，直接等 done 避免竞态。
	se.wants(se.API(http.MethodPost, "/api/tasks/"+itoa(other.ID)+"/cancel", nil), http.StatusAccepted, "取消占位的任务")
	se.WaitState(other.ID, model.TaskCancelled)
	se.WaitState(first.ID, model.TaskDone)
	detail = getTask(t, se.Env, first.ID, "")
	if len(detail.Runs) != 2 {
		t.Fatalf("应有两条执行记录，得到 %d", len(detail.Runs))
	}
	if r := detail.Runs[1]; !r.Resumed || r.IsAutoRetry {
		t.Errorf("继续后的执行应续接会话且不是自动重试：resumed=%v is_auto_retry=%v", r.Resumed, r.IsAutoRetry)
	}
	if detail.SessionID == nil || *detail.SessionID != sid {
		t.Errorf("续接完成后会话标识应仍是 %q，得到 %v", sid, detail.SessionID)
	}
}

// TestV2TaskAPIPauseNotRunning：排队中、等待额度的任务也能暂停（合同 1.5 节；迁移表在 2026-12-13 补齐入边）。
// 暂停后不被调度；等待额度的任务被暂停时 next_retry_at 清空；继续后立即参与调度、不等重试时刻。
func TestV2TaskAPIPauseNotRunning(t *testing.T) {
	// agent 的 Key 只能调 1 次：quotaScript 调 2 次，第一次执行成功 1 次、第二次被挡 → 等待额度
	se, agentID, _ := rebootEnv(t, quotaScript(), true)

	waiting := postTask(t, se, "actions-waiting", map[string]any{"agentId": agentID})
	w := se.WaitState(waiting.ID, model.TaskWaitingQuota)
	if w.NextRetryAt == nil {
		t.Fatal("前置：等待额度的任务应有下次重试时刻")
	}

	// 等待额度 → 已暂停：next_retry_at 清空
	got := act(t, se, "暂停等待额度的任务", waiting.ID, "pause", http.StatusAccepted)
	if got.State != model.TaskPaused {
		t.Errorf("等待额度的任务应能暂停，得到 %s", got.State)
	}
	if after := se.Task(waiting.ID); after.NextRetryAt != nil {
		t.Errorf("暂停后 next_retry_at 应清空，得到 %d", *after.NextRetryAt)
	}
	// 重试时刻到了也不会被调度：额度已经用完，若它被调度就会再进一次等待额度
	se.removeThresholdsOf(se.agentKeyID(agentID))
	se.AdvanceDrain(2 * time.Minute)
	if st := se.Task(waiting.ID).State; st != model.TaskPaused {
		t.Fatalf("已暂停的任务过了重试时刻也不应被调度，得到 %s", st)
	}
	if n := len(se.Runs(waiting.ID)); n != 1 {
		t.Errorf("暂停期间不应新建执行记录，得到 %d 条", n)
	}

	// 继续：回到排队并立即参与调度（额度已恢复，不等原定的重试时刻）——续接同一个会话并做完
	got = act(t, se, "继续已暂停的任务", waiting.ID, "resume", http.StatusAccepted)
	if got.State != model.TaskQueued {
		t.Errorf("继续后应是排队中，得到 %s", got.State)
	}
	se.WaitState(waiting.ID, model.TaskDone)
	runs := se.Runs(waiting.ID)
	if len(runs) != 2 {
		t.Fatalf("应有两条执行记录，得到 %d", len(runs))
	}
	if !runs[1].Resumed {
		t.Errorf("继续后的执行应续接会话：resumed=%v", runs[1].Resumed)
	}

	// 排队中 → 已暂停：全部暂停压住执行位，任务停在排队里
	se.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = true })
	queued := postTask(t, se, "actions-queued", map[string]any{"agentId": agentID})
	if queued.State != model.TaskQueued {
		t.Fatalf("前置：应在排队，得到 %s", queued.State)
	}
	got = act(t, se, "暂停排队中的任务", queued.ID, "pause", http.StatusAccepted)
	if got.State != model.TaskPaused {
		t.Errorf("排队中的任务应能暂停，得到 %s", got.State)
	}
	se.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = false })
	se.Drain()
	if st := se.Task(queued.ID).State; st != model.TaskPaused {
		t.Errorf("已暂停的任务放行调度后仍应是已暂停，得到 %s", st)
	}
	// 继续 → 回到排队 → 被调度并做完（额度已恢复，脚本调 2 次都成功）
	got = act(t, se, "继续排队中被暂停的任务", queued.ID, "resume", http.StatusAccepted)
	if got.State != model.TaskQueued {
		t.Errorf("继续后应是排队中，得到 %s", got.State)
	}
	se.WaitState(queued.ID, model.TaskDone)
}

// TestV2TaskAPIYieldPauseResume：让路中的任务被使用者暂停，是使用者压过了让路规则；之后点继续，
// 让路规则仍生效的话它再次转为让路中（FR-143）。
func TestV2TaskAPIYieldPauseResume(t *testing.T) {
	se, _, low, high := yieldEnv(t) // 结束时 PauseAll = true；low 在让路中，high 在等待额度（重试间隔 1 分钟）

	// 让 low 在让路状态停留 30 秒（未到 high 的 1 分钟重试时刻），再由使用者暂停
	se.Clock.Advance(30 * time.Second)
	got := act(t, se, "暂停让路中的任务", low, "pause", http.StatusAccepted)
	if got.State != model.TaskPaused {
		t.Errorf("让路中的任务应能暂停，得到 %s", got.State)
	}
	after := se.Task(low)
	if after.YieldingTo != nil || after.YieldSince != nil {
		t.Errorf("暂停应清掉让路的字段：yielding_to=%v yield_since=%v", after.YieldingTo, after.YieldSince)
	}
	if after.YieldMS != 30_000 {
		t.Errorf("暂停时应把之前的让路时长累加进 yield_ms：期望 30000，得到 %d", after.YieldMS)
	}
	// 让路规则不动已暂停的任务（「不替使用者改变决定」），暂停期间的 20 秒也不计入让路时长
	se.AdvanceDrain(20 * time.Second)
	if st := se.Task(low).State; st != model.TaskPaused {
		t.Fatalf("让路重算不应改动已暂停的任务，得到 %s", st)
	}

	// 继续：先回到排队；阻塞任务仍在，随后那一轮调度再次把它转为让路中
	got = act(t, se, "继续让路中被暂停的任务", low, "resume", http.StatusAccepted)
	if got.State != model.TaskQueued && got.State != model.TaskYielding {
		t.Errorf("继续后应是排队中（或已再次让路），得到 %s", got.State)
	}
	yielding := se.WaitState(low, model.TaskYielding)
	if yielding.YieldingTo == nil || *yielding.YieldingTo != high {
		t.Errorf("阻塞任务 #%d 仍在，应再次给它让路，得到 yielding_to=%v", high, yielding.YieldingTo)
	}
	// 让路的时间保留之前的 30 秒，不含暂停的那 20 秒
	if yielding.YieldMS != 30_000 {
		t.Errorf("让路时长应仍为 30000（不含暂停的 20 秒），得到 %d", yielding.YieldMS)
	}

	// 经 PATCH 改优先级触发让路规则重判：把 low 升到 high（与阻塞任务同级，不再严格低于它）→ 让路解除回排队
	r := se.API(http.MethodPatch, "/api/tasks/"+itoa(low), map[string]any{"priority": "high"})
	se.wants(r, http.StatusAccepted, "升优先级解除让路")
	se.Drain()
	released := se.WaitState(low, model.TaskQueued)
	if released.Priority != model.TaskHigh || released.YieldingTo != nil {
		t.Errorf("升到高优先级后应解除让路回排队，得到 priority=%s yielding_to=%v", released.Priority, released.YieldingTo)
	}
}

// TestV2TaskAPIRetry：失败的任务点重试 → 回到排队、自动重试计数清零、手动重试次数加 1；
// 等待额度的任务点重试 → 立即回到排队（FR-125）；已完成、已取消的任务点重试 → 409 not_retryable。
func TestV2TaskAPIRetry(t *testing.T) {
	// 脚本以 1 退出且不报告完成：其他失败 → 自动重试一次 → 仍失败 → failed
	se, agentID, _ := specEnv(t, script(map[string]any{"print": "boom"}, map[string]any{"exit": 1}))
	failed := postTask(t, se, "actions-retry", map[string]any{"agentId": agentID})
	f := se.WaitState(failed.ID, model.TaskFailed)
	if f.AutoRetryCount != 1 || f.ManualRetryCount != 0 {
		t.Fatalf("前置：自动重试一次后失败，计数应是自动 1 / 手动 0，得到 %d / %d", f.AutoRetryCount, f.ManualRetryCount)
	}
	if f.FailureReason == nil || *f.FailureReason == "" {
		t.Error("前置：失败原因应已写")
	}

	got := act(t, se, "重试失败的任务", failed.ID, "retry", http.StatusAccepted)
	if got.State != model.TaskQueued {
		t.Errorf("重试后响应体应是排队中，得到 %s", got.State)
	}
	if got.AutoRetryCount != 0 || got.ManualRetryCount != 1 {
		t.Errorf("重试应清零自动重试计数、手动重试加 1，得到自动 %d / 手动 %d", got.AutoRetryCount, got.ManualRetryCount)
	}
	if got.FailureReason != nil {
		t.Errorf("重试后失败原因应清空，得到 %q", *got.FailureReason)
	}
	// 它再失败一次：这一次仍先自动重试一次（计数已清零），所以最终 failed 且自动计数回到 1
	f = se.WaitState(failed.ID, model.TaskFailed)
	if f.AutoRetryCount != 1 || f.ManualRetryCount != 1 || len(se.Runs(failed.ID)) != 4 {
		t.Errorf("手动重试后应再走一次「失败 → 自动重试 → 失败」：自动 %d 手动 %d 执行 %d 条",
			f.AutoRetryCount, f.ManualRetryCount, len(se.Runs(failed.ID)))
	}

	// 等待额度的任务点重试 = 立即重试（FR-125）：不等重试时刻
	qs, qa, _ := rebootEnv(t, quotaScript(), true)
	w := postTask(t, qs, "actions-retry-waiting", map[string]any{"agentId": qa})
	if got := qs.WaitState(w.ID, model.TaskWaitingQuota); got.NextRetryAt == nil {
		t.Fatal("前置：应有下次重试时刻")
	}
	qs.removeThresholdsOf(qs.agentKeyID(qa)) // 恢复额度，否则立即重试还是额度不足
	got = act(t, qs, "立即重试等待额度的任务", w.ID, "retry", http.StatusAccepted)
	if got.State != model.TaskQueued || got.NextRetryAt != nil {
		t.Errorf("立即重试应回到排队并清空重试时刻，得到 %s next=%v", got.State, got.NextRetryAt)
	}
	qs.WaitState(w.ID, model.TaskDone) // 没有推进时钟，证明它不等重试时刻

	// 已完成、已取消的任务不能重试：见 TestV2TaskAPICancelAndInvalidState
}

// TestV2TaskAPICancelAndInvalidState：任何非终态可取消；终态取消 → 409 already_finished；
// 对不允许的状态做暂停/继续 → 409 invalid_state；执行中的任务取消 → 进程被终止、end_reason = cancelled。
func TestV2TaskAPICancelAndInvalidState(t *testing.T) {
	se := NewSched(t)
	up := se.FakeUpstream("u", fakeupstream.ProtoOpenAI)
	uid := se.AddUpstream("u", up.URL(), model.ProtocolOpenAI, modelFake)
	gid := se.AddGroup(modelFake, Member{Upstream: uid, Model: modelFake})
	// 两个 agent 共用一个组：slow 占住执行位（用来测「执行中取消」），quick 做完就退出（用来造一个已完成的任务）
	slow := se.AddFakeAgent(gid, FakeAgentOptions{Name: "slow",
		Script: script(map[string]any{"sleepMs": 20_000}, map[string]any{"call": 1})})
	quick := se.AddFakeAgent(gid, FakeAgentOptions{Name: "quick", Script: script(map[string]any{"call": 1})})

	// 执行中取消：进程被终止
	running := postTask(t, se, "actions-cancel-running", map[string]any{"agentId": slow})
	se.WaitState(running.ID, model.TaskRunning)
	act(t, se, "取消执行中的任务", running.ID, "cancel", http.StatusAccepted)
	se.WaitState(running.ID, model.TaskCancelled)
	if runs := se.Runs(running.ID); len(runs) != 1 || runs[0].EndReason != model.RunCancelled {
		t.Errorf("取消应终止进程，执行记录数 %d，end_reason %q", len(runs), runs[0].EndReason)
	}

	// 对已取消的任务：再取消 → already_finished；重试 → not_retryable；暂停、继续 → invalid_state
	r := se.API(http.MethodPost, "/api/tasks/"+itoa(running.ID)+"/cancel", nil)
	if r.Status != http.StatusConflict || decodeErr(t, r).Error.Code != "already_finished" {
		t.Errorf("终态取消应 409 already_finished，得到 %d %s", r.Status, r.Body)
	}
	r = se.API(http.MethodPost, "/api/tasks/"+itoa(running.ID)+"/retry", nil)
	if r.Status != http.StatusConflict || decodeErr(t, r).Error.Code != "not_retryable" {
		t.Errorf("已取消的任务重试应 409 not_retryable，得到 %d %s", r.Status, r.Body)
	}
	for _, a := range []string{"pause", "resume"} {
		r = se.API(http.MethodPost, "/api/tasks/"+itoa(running.ID)+"/"+a, nil)
		if r.Status != http.StatusConflict || decodeErr(t, r).Error.Code != "invalid_state" {
			t.Errorf("对已取消的任务%s应 409 invalid_state，得到 %d %s", map[string]string{"pause": "暂停", "resume": "继续"}[a], r.Status, r.Body)
		}
	}

	// 已完成的任务：重试 → not_retryable；取消 → already_finished
	finished := postTask(t, se, "actions-finished", map[string]any{"agentId": quick})
	se.WaitState(finished.ID, model.TaskDone)
	for a, code := range map[string]string{"retry": "not_retryable", "cancel": "already_finished"} {
		r = se.API(http.MethodPost, "/api/tasks/"+itoa(finished.ID)+"/"+a, nil)
		if r.Status != http.StatusConflict || decodeErr(t, r).Error.Code != code {
			t.Errorf("对已完成的任务%s应 409 %s，得到 %d %s", map[string]string{"retry": "重试", "cancel": "取消"}[a], code, r.Status, r.Body)
		}
	}

	// 排队中的任务：继续 → invalid_state（它不在暂停或让路中）；可以取消
	se.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = true })
	q := postTask(t, se, "actions-cancel-queued", map[string]any{"agentId": quick})
	r = se.API(http.MethodPost, "/api/tasks/"+itoa(q.ID)+"/resume", nil)
	if r.Status != http.StatusConflict || decodeErr(t, r).Error.Code != "invalid_state" {
		t.Errorf("对排队中的任务继续应 409 invalid_state，得到 %d %s", r.Status, r.Body)
	}
	got := act(t, se, "取消排队中的任务", q.ID, "cancel", http.StatusAccepted)
	if got.State != model.TaskCancelled {
		t.Errorf("取消后响应体应是已取消，得到 %s", got.State)
	}

	// 不存在的任务：404 not_found
	r = se.API(http.MethodPost, "/api/tasks/999999/cancel", nil)
	if r.Status != http.StatusNotFound || decodeErr(t, r).Error.Code != "not_found" {
		t.Errorf("不存在的任务应 404 not_found，得到 %d %s", r.Status, r.Body)
	}
	// 未知操作：404
	r = se.API(http.MethodPost, "/api/tasks/"+itoa(q.ID)+"/explode", nil)
	if r.Status != http.StatusNotFound {
		t.Errorf("未知的操作应 404，得到 %d %s", r.Status, r.Body)
	}
}
