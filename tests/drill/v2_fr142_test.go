package drill

// T504a：FR-142「让路在阻塞任务重试运行期间持续」的故障演练。
// v2_yield_test.go 覆盖让路的触发与解除；这里专门覆盖旧实现会泄漏的窗口：
// 阻塞任务被调度器启动（queued → running）后，旧实现把 quota_blocked 清零、并把 running 排除出
// 阻塞集合，于是低优先级任务在它拿到成果之前被解除让路、重新抢额度。
//
// 全程在真实的 tgw.exe 进程与真实的 fakeagent 子进程上运行，调度设置走正常的设置接口，真实时钟。

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

// fr142HangingScript 是 A 与 H 用的假 agent 脚本：
//
//	首次执行：报新会话 → 用掉一次调用 → 挂住 5 分钟（A 靠它占住唯一额度）。
//	续接的执行：跳过首次的调用与挂住，再发起一次调用（额度仍被占着时它会被拒——这是让 H「再次受阻」
//	并触发 FR-141 的那一步），然后挂住 30 秒（给观察留出时间），最后成功结束。
//
// 重试时必须仍然发起调用：否则 H 第二次执行会直接成功，「再次受阻 → 暂停 A」不会发生。
func fr142HangingScript(t *testing.T) string {
	t.Helper()
	return writeFakeScript(t,
		map[string]any{"session": "new"},
		map[string]any{"call": 1, "unlessResume": true},
		map[string]any{"sleepMs": 300_000, "unlessResume": true},
		map[string]any{"call": 1},
		map[string]any{"sleepMs": 30_000},
		map[string]any{"exit": 0},
	)
}

// fr142QuickScript 是 B 用的脚本：不调用网关、不挂住，一启动就完成。
// 这样「B 是否被启动」只取决于调度，不取决于额度。
func fr142QuickScript(t *testing.T) string {
	t.Helper()
	return writeFakeScript(t,
		map[string]any{"session": "new"},
		map[string]any{"exit": 0},
	)
}

// fr142NoiseScript 是无关任务用的脚本：报会话后挂住 5 分钟。
// 它们必须一直是非终态，取消与改优先级才有效（对已完成的任务取消会被拒绝）。
func fr142NoiseScript(t *testing.T) string {
	t.Helper()
	return writeFakeScript(t,
		map[string]any{"session": "new"},
		map[string]any{"sleepMs": 300_000},
		map[string]any{"exit": 0},
	)
}

// TestV2DrillFR142YieldPersistsDuringRetry：
//
//	A（低）与 H（高）共用一个额度只有 1 次的 Key；B（低）与无关任务各用别的 agent。
//	A 先跑：用掉那 1 次额度后挂住。
//	H 提交 → 立即因额度不足受阻（waiting_quota）。此后才提交 B：它在下一次让路重算里转为让路中。
//	60 秒后 H 到期重试：额度仍被 A 占着 → 再次受阻 → 按 FR-141 暂停正在运行的 A（让路）。
//	清掉额度后 H 再重试才真正跑起来（脚本挂住 30 秒）。
//
// 断言（全部是行为断言；quotaBlocked 不经接口暴露）：
//  1. H 真正运行之前，B 一次都没被启动（旧实现在 H 第一次到期重试时就会放行 B）。
//  2. H 在 running 期间，B 保持让路中、启动增量为 0 —— 此间反复触发重新调度（取消一个无关任务、
//     反复改另一个无关任务的优先级），每次之后都检查。
//  3. H 被暂停（等人工）后退出有效阻塞集合，B 被解除让路并启动。
//  4. 收尾：H 继续后完成；A 解除让路后续接原会话完成，恰好两次执行。
func TestV2DrillFR142YieldPersistsDuringRetry(t *testing.T) {
	skipLegacyScheduler(t)
	reset(t)

	groupID := mustCreate("/api/groups", map[string]any{
		"modelName": uniqueName("drill-fr142-model"),
		"members":   []map[string]any{{"upstreamId": upC, "upstreamModel": modelFake, "weight": 1}},
	})
	withSchedule(t, func(s map[string]any) {
		s["pauseAll"] = false
		s["maxConcurrent"] = 4
		s["workdirExclusive"] = false
		s["retryIntervalMs"] = drillIntervalMS
		s["quotaWaitMaxMs"] = 12 * 3600 * 1000
	})

	disableOnCleanup := func(agentID int64) {
		t.Cleanup(func() {
			_ = gw.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/disable", agentID), nil, nil)
		})
	}

	// A 与 H：同一个 agent、同一个 Key，Key 上有唯一额度。
	hangAgent, keyID := createFakeAgent(t, uniqueName("fr142-hang"), groupID, fr142HangingScript(t))
	disableOnCleanup(hangAgent)
	addThreshold(t, "issued_key", keyID, "fr142-cap", "sliding", 5*3600*1000, 1)

	// B：另一个 agent，一启动就完成。
	quickAgent, _ := createFakeAgent(t, uniqueName("fr142-quick"), groupID, fr142QuickScript(t))
	disableOnCleanup(quickAgent)

	// 无关任务：第三个 agent，一直挂住。
	noiseAgent, _ := createFakeAgent(t, uniqueName("fr142-noise"), groupID, fr142NoiseScript(t))
	disableOnCleanup(noiseAgent)

	// A：低优先级，先跑，占掉唯一额度后挂住。
	aID := submitDrillTask(t, makeSpecWorkdir(t), "FR-142 低优先级 A（占额度后挂住）", "low", hangAgent)
	aSID := waitTaskSession(t, aID, 15*time.Second)
	waitKeyThresholdUsed(t, keyID, 1, 15*time.Second)

	// H：高优先级。额度已被 A 占满 → 立即受阻。
	hID := submitDrillTask(t, makeSpecWorkdir(t), "FR-142 高优先级 H", "high", hangAgent)
	waitTaskState(t, hID, "waiting_quota", 20*time.Second)

	// B：低优先级，H 已受阻之后才提交——它是被让路规则挡住的对象。
	bID := submitDrillTask(t, makeSpecWorkdir(t), "FR-142 低优先级 B（排队位）", "low", quickAgent)
	waitTaskYielding(t, bID, map[int64]bool{hID: true}, 10*time.Second)

	// 等 H 到期重试：仍被额度挡住 → 再次受阻 → 按 FR-141 暂停正在运行的 A。
	waitTaskYielding(t, aID, map[int64]bool{hID: true}, drillInterval+40*time.Second)
	hBlocked := getDrillTask(t, hID)
	if hBlocked.State != "waiting_quota" || len(hBlocked.Runs) < 2 {
		t.Fatalf("A 被暂停让路时 H 应已再次受阻（至少两次执行），得到 state=%s runs=%d", hBlocked.State, len(hBlocked.Runs))
	}

	// 断言 1：到这一步为止 B 一次都没被启动。
	// 旧实现在 H 第一次到期重试（running）时就把 B 解除让路并启动。
	if b := getDrillTask(t, bID); len(b.Runs) != 0 || b.State != "yielding" {
		t.Fatalf("H 重试并再次受阻后，B 不应被启动：state=%s runs=%d", b.State, len(b.Runs))
	}

	// 模拟外部额度周期重置，让 H 的下一次重试能真正运行起来。
	clearKeyThresholds(t, keyID)

	// 等 H 进入 running —— 旧实现会泄漏的窗口（带标记的 running 被排除出阻塞集合）。
	deadline := time.Now().Add(drillInterval + 40*time.Second)
	var hView drillTaskView
	for time.Now().Before(deadline) {
		hView = getDrillTask(t, hID)
		if hView.State == "running" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if hView.State != "running" {
		t.Fatalf("额度重置后 H 应重试进入运行，当前 %s", hView.State)
	}
	runsAtStart := len(hView.Runs)

	// 断言 2：H 运行期间反复触发重新调度；每次之后 B 都保持让路中、启动增量为 0。
	// 触发方式：取消一个无关任务（事件驱动），反复改另一个无关任务的优先级（每次都触发让路重算）。
	// 两个无关任务都是中优先级，同样给 H 让路，所以一直是非终态。
	cancelMe := submitDrillTask(t, makeSpecWorkdir(t), "FR-142 无关任务（将被取消）", "medium", noiseAgent)
	flipMe := submitDrillTask(t, makeSpecWorkdir(t), "FR-142 无关任务（反复改优先级）", "medium", noiseAgent)
	reschedules := 0
	for i := 0; i < 10; i++ {
		if getDrillTask(t, hID).State != "running" {
			break
		}
		if i == 0 {
			if r := gw.api(http.MethodPost, fmt.Sprintf("/api/tasks/%d/cancel", cancelMe), nil, nil); r.status != http.StatusAccepted {
				t.Fatalf("取消无关任务失败：status=%d body=%s", r.status, r.body)
			}
		} else {
			p := "low"
			if i%2 == 1 {
				p = "medium"
			}
			if r := gw.api(http.MethodPatch, fmt.Sprintf("/api/tasks/%d", flipMe), map[string]any{"priority": p}, nil); r.status != http.StatusAccepted {
				t.Fatalf("修改无关任务优先级失败：status=%d body=%s", r.status, r.body)
			}
		}
		reschedules++
		b := getDrillTask(t, bID)
		if len(b.Runs) != 0 || b.State != "yielding" {
			t.Fatalf("H 运行期间（第 %d 次重新调度后）B 不应被启动或解除让路：state=%s runs=%d yieldingTo=%v",
				reschedules, b.State, len(b.Runs), b.YieldingTo)
		}
		time.Sleep(150 * time.Millisecond)
	}
	if reschedules < 3 {
		t.Fatalf("H 运行期间应至少触发 3 次重新调度，实际 %d 次", reschedules)
	}
	if got := len(getDrillTask(t, hID).Runs); got != runsAtStart {
		t.Fatalf("H 在观察期间不应产生新的执行，得到 %d → %d", runsAtStart, got)
	}
	if got := getDrillTask(t, hID).State; got != "running" {
		t.Fatalf("观察结束时 H 应仍在运行（脚本挂住 30 秒），得到 %s", got)
	}

	// 断言 3：转等人工 —— 暂停 H → H 退出有效阻塞集合 → B 被解除让路并启动。
	if r := gw.api(http.MethodPost, fmt.Sprintf("/api/tasks/%d/pause", hID), nil, nil); r.status != http.StatusAccepted {
		t.Fatalf("暂停 H 失败：status=%d body=%s", r.status, r.body)
	}
	waitTaskState(t, hID, "paused", 10*time.Second)
	bDone := waitTaskState(t, bID, "done", 15*time.Second)
	if len(bDone.Runs) != 1 {
		t.Errorf("B 应恰好启动一次并完成，得到 %d 次：%+v", len(bDone.Runs), bDone.Runs)
	}
	t.Logf("FR-142 实测通过：H 运行期间触发 %d 次重新调度，B 启动增量 0；H 暂停后 B 解除让路并启动", reschedules)

	// 断言 4：继续 H 让它完成；A 解除让路后续接原会话完成，恰好两次执行。
	if r := gw.api(http.MethodPost, fmt.Sprintf("/api/tasks/%d/resume", hID), nil, nil); r.status != http.StatusAccepted {
		t.Fatalf("继续 H 失败：status=%d body=%s", r.status, r.body)
	}
	waitTaskState(t, hID, "done", 80*time.Second)
	aDone := waitTaskState(t, aID, "done", 80*time.Second)
	if aDone.SessionID == nil || *aDone.SessionID != aSID {
		t.Errorf("A 完成后会话标识应保持 %q，得到 %v", aSID, aDone.SessionID)
	}
	if len(aDone.Runs) != 2 || aDone.Runs[0].EndReason != "yielded" || !aDone.Runs[1].Resumed || aDone.Runs[1].EndReason != "success" {
		t.Errorf("A 应恰好两次执行（被让路终止 + 续接完成），得到 %+v", aDone.Runs)
	}
}

// TestV2DrillFR142YieldPersistsAcrossRestart：
//
//	T504a 完成条件里的「重启」。布局与上面的演练相同：A（低）占住唯一额度，H（高）因额度不足受阻，
//	B（低）转让路；A 被让路暂停、额度清掉后 H 真正运行起来——此时**强杀 tgw.exe 并在同一数据目录重启**。
//	重启后 H 被恢复为排队，它必须仍然带着阻塞标记，B 才不会被放行。H 重新运行完成后 B 才解除让路并启动。
//
//	旧实现在 H 启动（queued → running）时清掉 quota_blocked；Recover 只按 state = running 把任务放回
//	queued 并保留标记，而标记在启动那一刻就没了，所以重启后 H 是普通排队任务，B 会被放行。
func TestV2DrillFR142YieldPersistsAcrossRestart(t *testing.T) {
	skipLegacyScheduler(t)
	reset(t)

	groupID := mustCreate("/api/groups", map[string]any{
		"modelName": uniqueName("drill-fr142-restart-model"),
		"members":   []map[string]any{{"upstreamId": upC, "upstreamModel": modelFake, "weight": 1}},
	})
	withSchedule(t, func(s map[string]any) {
		s["pauseAll"] = false
		s["maxConcurrent"] = 4
		s["workdirExclusive"] = false
		s["retryIntervalMs"] = drillIntervalMS
		s["quotaWaitMaxMs"] = 12 * 3600 * 1000
	})

	// A 与 H 共用一个 agent 和它的 Key（唯一额度）；B 用另一个 agent，一启动就完成。
	hangAgent, keyID := createFakeAgent(t, uniqueName("fr142-restart-hang"), groupID, fr142HangingScript(t))
	t.Cleanup(func() {
		_ = gw.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/disable", hangAgent), nil, nil)
	})
	quickAgent, _ := createFakeAgent(t, uniqueName("fr142-restart-quick"), groupID, fr142QuickScript(t))
	t.Cleanup(func() {
		_ = gw.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/disable", quickAgent), nil, nil)
	})
	addThreshold(t, "issued_key", keyID, "fr142-restart-cap", "sliding", 5*3600*1000, 1)

	// A：低优先级，先跑，占掉唯一额度后挂住。
	aID := submitDrillTask(t, makeSpecWorkdir(t), "FR-142 重启：低优先级 A（占额度后挂住）", "low", hangAgent)
	waitTaskSession(t, aID, 15*time.Second)
	waitKeyThresholdUsed(t, keyID, 1, 15*time.Second)

	// H：高优先级，额度已被 A 占满 → 立即受阻。
	hID := submitDrillTask(t, makeSpecWorkdir(t), "FR-142 重启：高优先级 H", "high", hangAgent)
	waitTaskState(t, hID, "waiting_quota", 20*time.Second)

	// B：低优先级，H 已受阻之后才提交。
	bID := submitDrillTask(t, makeSpecWorkdir(t), "FR-142 重启：低优先级 B", "low", quickAgent)
	waitTaskYielding(t, bID, map[int64]bool{hID: true}, 10*time.Second)

	// 等 H 到期重试、再次受阻，按 FR-141 暂停正在运行的 A。H 真正运行之前 B 不得启动。
	waitTaskYielding(t, aID, map[int64]bool{hID: true}, drillInterval+40*time.Second)
	if b := getDrillTask(t, bID); len(b.Runs) != 0 || b.State != "yielding" {
		t.Fatalf("H 重试并再次受阻后，B 不应被启动：state=%s runs=%d", b.State, len(b.Runs))
	}

	// 额度恢复，H 的下一次重试真正运行起来（脚本挂住 30 秒，留出强杀的时间窗）。
	clearKeyThresholds(t, keyID)
	deadline := time.Now().Add(drillInterval + 40*time.Second)
	var hView drillTaskView
	for time.Now().Before(deadline) {
		hView = getDrillTask(t, hID)
		if hView.State == "running" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if hView.State != "running" {
		t.Fatalf("额度恢复后 H 应重试进入运行，当前 %s", hView.State)
	}

	// 强杀 tgw.exe 并在同一数据目录、同一端口重启（相当于崩溃后重启）。
	killedRun := len(getDrillTask(t, hID).Runs) // 被强杀的是第几条执行记录
	if err := restart(); err != nil {
		t.Fatalf("重启 TGW 失败：%v", err)
	}

	// 重启后 H 被恢复为排队，随后自动续跑。整个「排队 → 运行 → 完成」期间 B 都不得被启动，
	// 且保持让路中。直到 H 完成。
	reschedules := 0
	deadline = time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		h := getDrillTask(t, hID)
		if h.State == "done" {
			break // H 完成：此后 B 才允许启动，下面的断言不再适用
		}
		b := getDrillTask(t, bID)
		if len(b.Runs) != 0 {
			t.Fatalf("H 重启恢复后尚未完成，B 不应被启动：H state=%s，B state=%s runs=%d", h.State, b.State, len(b.Runs))
		}
		if h.State == "queued" || h.State == "running" {
			if b.State != "yielding" {
				t.Fatalf("H 处于 %s 时 B 应保持让路中，得到 %s（yieldingTo=%v）", h.State, b.State, b.YieldingTo)
			}
			reschedules++
		}
		if h.State == "failed" || h.State == "cancelled" {
			t.Fatalf("H 重启后应自动续跑完成，却进入 %s（failure=%v）", h.State, h.FailureReason)
		}
		time.Sleep(200 * time.Millisecond)
	}
	hDone := getDrillTask(t, hID)
	if hDone.State != "done" {
		t.Fatalf("H 应在重启后自动完成，当前 %s（failure=%v）", hDone.State, hDone.FailureReason)
	}
	if reschedules < 3 {
		t.Fatalf("应在 H 恢复后至少观察到 3 次 H 处于排队或运行且 B 仍让路，实际 %d 次", reschedules)
	}
	// 被强杀的那条执行记录应补写 finishedAt 与 end_reason = restart。
	// H 的执行序列：首次受阻（quota）→ 到期重试再受阻（quota）→ 真正运行时被强杀（restart）→ 重启后续接完成。
	if killedRun < 3 || killedRun > len(hDone.Runs) {
		t.Fatalf("执行记录数不对：强杀时是第 %d 条（前面应有两次受阻），现在共 %d 条：%+v", killedRun, len(hDone.Runs), hDone.Runs)
	}
	killed := hDone.Runs[killedRun-1]
	if killed.EndReason != "restart" || killed.FinishedAt == nil {
		t.Errorf("被强杀的执行记录（第 %d 条）应补写 finishedAt 且 endReason=restart，得到 %+v", killedRun, killed)
	}
	if len(hDone.Runs) != killedRun+1 || !hDone.Runs[killedRun].Resumed || hDone.Runs[killedRun].EndReason != "success" {
		t.Errorf("强杀之后应恰好一次续接执行并成功，得到共 %d 条：%+v", len(hDone.Runs), hDone.Runs)
	}
	if hDone.AutoRetryCount != 0 || hDone.ManualRetryCount != 0 {
		t.Errorf("重启不算自动或手动重试，得到 自动 %d / 手动 %d", hDone.AutoRetryCount, hDone.ManualRetryCount)
	}

	// H 完成后 B 才解除让路并启动，恰好一次。
	bDone := waitTaskState(t, bID, "done", 30*time.Second)
	if len(bDone.Runs) != 1 {
		t.Errorf("B 应恰好启动一次并完成，得到 %d 次：%+v", len(bDone.Runs), bDone.Runs)
	}
	// A 仍在给 H 让路：H 完成后 A 也解除让路，续接原会话完成。
	aDone := waitTaskState(t, aID, "done", 60*time.Second)
	if len(aDone.Runs) != 2 || aDone.Runs[0].EndReason != "yielded" || !aDone.Runs[1].Resumed {
		t.Errorf("A 应恰好两次执行（被让路终止 + 续接完成），得到 %+v", aDone.Runs)
	}
	t.Logf("FR-142 重启实测通过：H 带阻塞标记运行中重启 TGW，恢复后观察到 %d 次 H 排队或运行，B 启动增量 0；H 完成后 B 才启动", reschedules)
}
