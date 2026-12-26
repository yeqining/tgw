package drill

// T137：让路、等待额度与双档分流的端到端演练（spec SC-110、SC-111、SC-112、SC-113、SC-116）。
// 全部用例在真实的 tgw.exe 进程与真实的 fakeagent 子进程上运行，调度设置一律走正常的设置接口。

import (
	"database/sql"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// drillIntervalMS 是让路与等待演练用的重试间隔：规格 SC-102 称之为「演练值（1 分钟）」，
// 也是校验允许的最小值（FR-121）。调度设置一律经 PUT /api/settings 保存，不绕过校验。
const (
	drillIntervalMS = int64(60_000)
	drillInterval   = time.Duration(drillIntervalMS) * time.Millisecond
)

// openDrillDB 直接打开演练网关使用的 SQLite 库。只用来构造现实中要等很久才出现的状态
// （让路 13 小时）与按时间顺序读调用记录；不改调度设置。
func openDrillDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := "file:" + filepath.ToSlash(filepath.Join(dataDir, "tgw.db")) + "?_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("打开演练数据库失败：%v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func submitDrillTask(t *testing.T, cwd, prompt, priority string, agentID int64) int64 {
	t.Helper()
	var created drillTaskView
	body := map[string]any{
		"cwd":     cwd,
		"prompt":  prompt,
		"agentId": agentID,
	}
	if priority != "" {
		body["priority"] = priority
	}
	r := gw.api(http.MethodPost, "/api/tasks", body, &created)
	if r.status != http.StatusAccepted || created.ID == 0 {
		t.Fatalf("提交任务失败：status=%d body=%s", r.status, r.body)
	}
	id := created.ID
	t.Cleanup(func() {
		v := getDrillTask(t, id)
		if v.State != "done" && v.State != "failed" && v.State != "cancelled" {
			_ = gw.api(http.MethodPost, fmt.Sprintf("/api/tasks/%d/cancel", id), nil, nil)
		}
	})
	return id
}

func clearKeyThresholds(t *testing.T, keyID int64) {
	t.Helper()
	for _, th := range gw.thresholdsOf("issued_key", keyID) {
		r := gw.api(http.MethodDelete, fmt.Sprintf("/api/thresholds/%d", th.ID), nil, nil)
		if r.status >= 300 {
			t.Fatalf("删除阈值 #%d 失败：status=%d body=%s", th.ID, r.status, r.body)
		}
	}
}

func waitKeyThresholdUsed(t *testing.T, keyID int64, want int64, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		ths := gw.thresholdsOf("issued_key", keyID)
		if len(ths) > 0 && ths[0].Usage.Used >= want {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("等 Key #%d 阈值已用量达到 %d 超时", keyID, want)
}

func waitTaskYielding(t *testing.T, taskID int64, allowedBlockers map[int64]bool, timeout time.Duration) drillTaskView {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last drillTaskView
	for time.Now().Before(deadline) {
		last = getDrillTask(t, taskID)
		if last.State == "yielding" && last.YieldingTo != nil && allowedBlockers[*last.YieldingTo] {
			return last
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("等任务 #%d 进入让路中（目标在 %v 中）超时，当前 state=%s yieldingTo=%v", taskID, allowedBlockers, last.State, last.YieldingTo)
	return last
}

// yieldScript 是让路演练共用的假 agent 脚本：首次执行报新会话、记住暗号、用掉一次调用后把自己挂住
// （3 分钟，确保在等高优先级 1 分钟后重试受阻期间仍处于 running）；
// 续接的那次跳过首次调用与挂住，直接再调用一次、答出暗号、成功结束。
func yieldScript(t *testing.T, secret string) string {
	t.Helper()
	return writeFakeScript(t,
		map[string]any{"session": "new"},
		map[string]any{"remember": secret},
		map[string]any{"call": 1, "unlessResume": true},
		map[string]any{"sleepMs": 180_000, "unlessResume": true},
		map[string]any{"call": 1},
		map[string]any{"recall": true},
		map[string]any{"exit": 0},
	)
}

// TestV2DrillSC116DualTierRouting 对应 SC-116（高低档真的分开走）：
// 同一份假 agent 脚本按 CLAUDE_CODE_SUBAGENT_MODEL 是否设置决定要不要发起子模型调用。
// 断言：未配子档时只调主组 1 次；主配置用组 A、子 agent 配置用组 B 时，两次调用按各自的模型名
// 分别落到组 A 与组 B，都记在同一个 key_id 下；agent 接口的 main.usage.requests 与 subagent.usage.requests 各自准确。
// 这一项验证的是网关按模型名分流与按组归集用量（真实 Claude Code 的子 agent 是否换模型由 T101 (e) 实测过）。
func TestV2DrillSC116DualTierRouting(t *testing.T) {
	skipLegacyScheduler(t)
	reset(t)

	modelA := uniqueName("drill-tier-main")
	modelB := uniqueName("drill-tier-sub")
	groupA := mustCreate("/api/groups", map[string]any{
		"modelName": modelA,
		"members":   []map[string]any{{"upstreamId": upC, "upstreamModel": modelFake, "weight": 1}},
	})
	groupB := mustCreate("/api/groups", map[string]any{
		"modelName": modelB,
		"members":   []map[string]any{{"upstreamId": upC, "upstreamModel": modelFake, "weight": 1}},
	})

	script := writeFakeScript(t,
		map[string]any{"call": 1},
		map[string]any{"call": 1, "model": "$subagent"},
		map[string]any{"exit": 0},
	)

	type tierResp struct {
		GroupID int64 `json:"groupId"`
		Usage   struct {
			Requests int64 `json:"requests"`
		} `json:"usage"`
	}
	type agentResp struct {
		ID       int64     `json:"id"`
		Main     *tierResp `json:"main"`
		Subagent *tierResp `json:"subagent"`
	}
	findAgent := func(id int64) agentResp {
		var list []agentResp
		r := gw.api(http.MethodGet, "/api/agents", nil, &list)
		if r.status != http.StatusOK {
			t.Fatalf("读取 agent 列表失败：status=%d body=%s", r.status, r.body)
		}
		for _, a := range list {
			if a.ID == id {
				return a
			}
		}
		t.Fatalf("未找到 agent #%d", id)
		return agentResp{}
	}
	type callRow struct {
		keyID, groupID int64
		model          string
	}
	callsFor := func(keyID int64) []callRow {
		db := openDrillDB(t)
		rows, err := db.Query(`SELECT key_id, token_group_id, model_name FROM calls WHERE key_id = ? ORDER BY started_at, rowid`, keyID)
		if err != nil {
			t.Fatalf("查询调用记录失败：%v", err)
		}
		defer rows.Close()
		var out []callRow
		for rows.Next() {
			var c callRow
			if err := rows.Scan(&c.keyID, &c.groupID, &c.model); err != nil {
				t.Fatalf("读取调用记录失败：%v", err)
			}
			out = append(out, c)
		}
		return out
	}

	// 1. 只配主配置组 A：未设 CLAUDE_CODE_SUBAGENT_MODEL → 只调组 A 1 次
	soloAgent, soloKey := createFakeAgent(t, uniqueName("sc116-solo"), groupA, script)
	t.Cleanup(func() {
		_ = gw.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/disable", soloAgent), nil, nil)
	})
	waitTaskState(t, submitDrillTask(t, makeSpecWorkdir(t), "SC-116 单档验证", "medium", soloAgent), "done", 15*time.Second)

	soloCalls := callsFor(soloKey)
	if len(soloCalls) != 1 || soloCalls[0].groupID != groupA || soloCalls[0].model != modelA || soloCalls[0].keyID != soloKey {
		t.Errorf("未配子 agent 档时应只调用组 A（#%d，%s）1 次，得到 %+v", groupA, modelA, soloCalls)
	}
	soloView := findAgent(soloAgent)
	if soloView.Main == nil || soloView.Main.Usage.Requests != 1 || soloView.Subagent != nil {
		t.Errorf("单档 agent 的用量不对：main=%+v subagent=%+v", soloView.Main, soloView.Subagent)
	}

	// 2. 主配置用组 A，子 agent 配置用组 B：同一份脚本按环境变量分别走组 A 与组 B
	dualAgent, dualKey := createFakeAgent(t, uniqueName("sc116-dual"), groupA, script)
	t.Cleanup(func() {
		_ = gw.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/disable", dualAgent), nil, nil)
	})
	if r := gw.api(http.MethodPut, fmt.Sprintf("/api/agents/%d/subagent", dualAgent), map[string]any{"groupId": groupB}, nil); r.status != http.StatusOK {
		t.Fatalf("设置子 agent 组失败：status=%d body=%s", r.status, r.body)
	}
	waitTaskState(t, submitDrillTask(t, makeSpecWorkdir(t), "SC-116 双档分流验证", "medium", dualAgent), "done", 15*time.Second)

	dualCalls := callsFor(dualKey)
	if len(dualCalls) != 2 {
		t.Fatalf("双档应产生 2 条调用记录，得到 %d 条：%+v", len(dualCalls), dualCalls)
	}
	if dualCalls[0].keyID != dualKey || dualCalls[0].groupID != groupA || dualCalls[0].model != modelA {
		t.Errorf("第 1 条调用应属于 Key #%d、组 A（#%d，%s），得到 %+v", dualKey, groupA, modelA, dualCalls[0])
	}
	if dualCalls[1].keyID != dualKey || dualCalls[1].groupID != groupB || dualCalls[1].model != modelB {
		t.Errorf("第 2 条调用应属于 Key #%d、组 B（#%d，%s），得到 %+v", dualKey, groupB, modelB, dualCalls[1])
	}
	dualView := findAgent(dualAgent)
	if dualView.Main == nil || dualView.Main.GroupID != groupA || dualView.Main.Usage.Requests != 1 {
		t.Errorf("main 应绑定组 A 且 usage.requests 为 1，得到 %+v", dualView.Main)
	}
	if dualView.Subagent == nil || dualView.Subagent.GroupID != groupB || dualView.Subagent.Usage.Requests != 1 {
		t.Errorf("subagent 应绑定组 B 且 usage.requests 为 1，得到 %+v", dualView.Subagent)
	}
	t.Logf("SC-116 实测通过：单档 1 次走组 A；双档先走组 A（#%d，%s）再走组 B（#%d，%s），都记在 Key #%d 下",
		groupA, modelA, groupB, modelB, dualKey)
}

// TestV2DrillSC112NoYieldWithoutPressure 对应 SC-112（让路不影响无额度压力时的运行）：
// 没有任何任务因额度不足在等待时，同时提交高、中、低优先级各 10 个（共 30 个），运行期间没有任何任务进入「让路中」。
func TestV2DrillSC112NoYieldWithoutPressure(t *testing.T) {
	skipLegacyScheduler(t)
	reset(t)

	groupID := mustCreate("/api/groups", map[string]any{
		"modelName": uniqueName("drill-sc112-model"),
		"members":   []map[string]any{{"upstreamId": upC, "upstreamModel": modelFake, "weight": 1}},
	})
	agentID, _ := createFakeAgent(t, uniqueName("sc112-agent"), groupID, writeFakeScript(t,
		map[string]any{"call": 1},
		map[string]any{"exit": 0},
	))
	t.Cleanup(func() {
		_ = gw.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/disable", agentID), nil, nil)
	})

	// 先「全部暂停」把 30 个任务同时压进队列，再一起放开，制造三种优先级并发的局面
	withSchedule(t, func(s map[string]any) {
		s["maxConcurrent"] = 3
		s["workdirExclusive"] = false
		s["pauseAll"] = true
	})

	cwd := makeSpecWorkdir(t)
	var ids []int64
	for _, p := range []string{"high", "medium", "low"} {
		for i := 0; i < 10; i++ {
			ids = append(ids, submitDrillTask(t, cwd, fmt.Sprintf("SC-112 %s-%d", p, i+1), p, agentID))
		}
	}
	var cur struct {
		Schedule map[string]any `json:"schedule"`
	}
	if r := gw.api(http.MethodGet, "/api/settings", nil, &cur); r.status != http.StatusOK {
		t.Fatalf("读取调度设置失败：status=%d body=%s", r.status, r.body)
	}
	cur.Schedule["pauseAll"] = false
	if r := gw.api(http.MethodPut, "/api/settings", map[string]any{"schedule": cur.Schedule}, nil); r.status != http.StatusOK {
		t.Fatalf("放开调度失败：status=%d body=%s", r.status, r.body)
	}

	for _, id := range ids {
		v := waitTaskState(t, id, "done", 60*time.Second)
		if v.YieldMS != 0 {
			t.Errorf("SC-112：任务 #%d 没有额度压力却累计了让路时长 %dms", id, v.YieldMS)
		}
		for _, ev := range v.Events {
			if ev.ToState == "yielding" || ev.FromState == "yielding" {
				t.Errorf("SC-112：任务 #%d 没有额度压力却进出过让路中，事件：%+v", id, ev)
			}
		}
	}
	t.Logf("SC-112 实测通过：高、中、低各 10 个共 30 个任务全部完成，没有一个进入让路中")
}

// TestV2DrillSC111HighPriorityYieldsLowFiveRounds 对应 SC-111（额度不够时高优先级能继续跑）：
// 高、低优先级任务共用一个额度很小的 Key。高优先级受阻后，正在运行的低优先级被暂停让路；
// 高优先级到达「已完成」后，低优先级自动恢复并续接原来的会话，最终到达「已完成」。
// 5 对独立的（高优先级、低优先级、小额度 Key）同时运行，均使用校验允许的 1 分钟演练重试间隔，
// 全程不调用任何任务人工操作接口。
func TestV2DrillSC111HighPriorityYieldsLowFiveRounds(t *testing.T) {
	skipLegacyScheduler(t)
	reset(t)

	groupID := mustCreate("/api/groups", map[string]any{
		"modelName": uniqueName("drill-sc111-model"),
		"members":   []map[string]any{{"upstreamId": upC, "upstreamModel": modelFake, "weight": 1}},
	})
	withSchedule(t, func(s map[string]any) {
		s["pauseAll"] = false
		s["maxConcurrent"] = 10 // 足够同时跑 5 对任务
		s["workdirExclusive"] = false
		s["retryIntervalMs"] = drillIntervalMS
		s["quotaWaitMaxMs"] = 12 * 3600 * 1000
	})

	type pair struct {
		round   int
		secret  string
		agentID int64
		keyID   int64
		lowID   int64
		lowSID  string
		highID  int64
	}
	const rounds = 5
	pairs := make([]pair, 0, rounds)
	highSet := make(map[int64]bool, rounds)
	start := time.Now()

	// 第 1 步：建 5 对独立的 agent + 1 次上限 Key，先启动 5 个低优先级任务并确认各自占满唯一额度
	for round := 1; round <= rounds; round++ {
		secret := fmt.Sprintf("SC-111-第%d轮暗号-木兰", round)
		agentID, keyID := createFakeAgent(t, uniqueName(fmt.Sprintf("sc111-r%d", round)), groupID, yieldScript(t, secret))
		aid := agentID
		t.Cleanup(func() {
			_ = gw.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/disable", aid), nil, nil)
		})
		addThreshold(t, "issued_key", keyID, fmt.Sprintf("sc111-r%d-cap", round), "sliding", 5*3600*1000, 1)

		cwd := makeSpecWorkdir(t)
		lowID := submitDrillTask(t, cwd, fmt.Sprintf("SC-111 第%d轮 低优先级任务", round), "low", agentID)
		pairs = append(pairs, pair{round: round, secret: secret, agentID: agentID, keyID: keyID, lowID: lowID})
	}
	for i := range pairs {
		pairs[i].lowSID = waitTaskSession(t, pairs[i].lowID, 15*time.Second)
		waitKeyThresholdUsed(t, pairs[i].keyID, 1, 15*time.Second)
	}

	// 第 2 步：在每对同一个 Key 下提交高优先级任务；此后不再调用任何任务人工操作接口
	for i := range pairs {
		p := &pairs[i]
		p.highID = submitDrillTask(t, makeSpecWorkdir(t), fmt.Sprintf("SC-111 第%d轮 高优先级任务", p.round), "high", p.agentID)
		highSet[p.highID] = true
	}

	// 第 3 步：等高优先级第一次受阻 → 1 分钟后重试仍受阻 → 全部 5 个正在运行的低优先级被暂停让路
	for _, p := range pairs {
		yielding := waitTaskYielding(t, p.lowID, highSet, drillInterval+40*time.Second)
		if yielding.SessionID == nil || *yielding.SessionID != p.lowSID {
			t.Errorf("第 %d 轮：低优先级让路时应保留原会话 %q，得到 %v", p.round, p.lowSID, yielding.SessionID)
		}
	}

	// 第 4 步：5 个高优先级全部到达 waiting_quota（已经过第二次受阻）后，模拟外部 Key 额度周期重置
	for _, p := range pairs {
		waitTaskState(t, p.highID, "waiting_quota", 15*time.Second)
		clearKeyThresholds(t, p.keyID)
	}

	// 第 5 步：等 5 个高优先级全部自动重试完成，随后 5 个低优先级自动解除让路并续接各自原会话完成
	for _, p := range pairs {
		highDone := waitTaskState(t, p.highID, "done", drillInterval+40*time.Second)
		if len(highDone.Runs) < 2 {
			t.Errorf("第 %d 轮：高优先级应至少经历受阻与成功，得到 %d 次执行", p.round, len(highDone.Runs))
		}
	}
	for _, p := range pairs {
		lowDone := waitTaskState(t, p.lowID, "done", 30*time.Second)
		if len(lowDone.Runs) != 2 {
			t.Fatalf("第 %d 轮：低优先级应恰好两次执行（被让路终止 + 续接完成），得到 %d 次：%+v", p.round, len(lowDone.Runs), lowDone.Runs)
		}
		if lowDone.Runs[0].EndReason != "yielded" || lowDone.Runs[0].FinishedAt == nil {
			t.Errorf("第 %d 轮：低优先级第一次执行应以 yielded 结束，得到 %+v", p.round, lowDone.Runs[0])
		}
		if !lowDone.Runs[1].Resumed || lowDone.Runs[1].EndReason != "success" {
			t.Errorf("第 %d 轮：低优先级第二次执行应续接并成功，得到 resumed=%v endReason=%q", p.round, lowDone.Runs[1].Resumed, lowDone.Runs[1].EndReason)
		}
		if lowDone.SessionID == nil || *lowDone.SessionID != p.lowSID {
			t.Errorf("第 %d 轮：低优先级完成后会话标识应保持 %q，得到 %v", p.round, p.lowSID, lowDone.SessionID)
		}
		if !strings.Contains(lowDone.OutputTail, p.secret) {
			t.Errorf("第 %d 轮：低优先级续接后的输出应包含让路前记住的暗号 %q；输出末尾：\n%s", p.round, p.secret, lowDone.OutputTail)
		}
		if lowDone.AutoRetryCount != 0 || lowDone.ManualRetryCount != 0 {
			t.Errorf("第 %d 轮：让路恢复不算自动/手动重试，得到 自动 %d / 手动 %d", p.round, lowDone.AutoRetryCount, lowDone.ManualRetryCount)
		}
		if lowDone.YieldMS <= 0 {
			t.Errorf("第 %d 轮：低优先级应有累计让路时长，得到 %dms", p.round, lowDone.YieldMS)
		}
		if lowDone.WaitQuotaMS != 0 {
			t.Errorf("第 %d 轮：低优先级从未等待额度，累计等待应为 0，得到 %dms", p.round, lowDone.WaitQuotaMS)
		}
	}
	t.Logf("SC-111 实测通过：5 对高/低优先级任务共耗时 %v；全部自动完成「高优先级受阻 → 暂停运行中的低优先级 → 高优先级完成 → 低优先级自动恢复并续接原会话」",
		time.Since(start).Round(time.Second))
}

// TestV2DrillSC113YieldTimeNotCountedAsQuotaWait 对应 SC-113（让路时间不算等待）：
// 低优先级任务让路 13 小时（超过 12 小时的等待上限）后解除让路，并再经历一次等待额度以触发
// expireQuotaWait（12 小时上限检查）；断言不被判为额度不足失败，且最终自动续接完成。
func TestV2DrillSC113YieldTimeNotCountedAsQuotaWait(t *testing.T) {
	skipLegacyScheduler(t)
	reset(t)

	groupID := mustCreate("/api/groups", map[string]any{
		"modelName": uniqueName("drill-sc113-model"),
		"members":   []map[string]any{{"upstreamId": upC, "upstreamModel": modelFake, "weight": 1}},
	})
	const quotaMaxMS = int64(12 * 3600 * 1000)
	const yield13hMS = int64(13 * 3600 * 1000)
	withSchedule(t, func(s map[string]any) {
		s["pauseAll"] = false
		s["maxConcurrent"] = 3
		s["workdirExclusive"] = false
		s["retryIntervalMs"] = drillIntervalMS
		s["quotaWaitMaxMs"] = quotaMaxMS
	})

	// 共用脚本：首次调 2 次（第 1 次消耗 1 个额度，第 2 次撞阈值进 waiting_quota）；续接时只调 1 次即完成
	secret := "SC-113-让路十三小时后仍然记得的暗号"
	script := writeFakeScript(t,
		map[string]any{"session": "new"},
		map[string]any{"remember": secret},
		map[string]any{"call": 1, "unlessResume": true},
		map[string]any{"call": 1},
		map[string]any{"recall": true},
		map[string]any{"exit": 0},
	)
	agentID, keyID := createFakeAgent(t, uniqueName("sc113-agent"), groupID, script)
	t.Cleanup(func() {
		_ = gw.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/disable", agentID), nil, nil)
	})
	addThreshold(t, "issued_key", keyID, "sc113-cap-1", "sliding", 5*3600*1000, 1)

	// 1. 高优先级先受阻进 waiting_quota（< 2 秒），随后提交的低优先级立刻转入 yielding
	highID := submitDrillTask(t, makeSpecWorkdir(t), "SC-113 高优先级任务", "high", agentID)
	waitTaskState(t, highID, "waiting_quota", 15*time.Second)

	lowID := submitDrillTask(t, makeSpecWorkdir(t), "SC-113 低优先级任务", "low", agentID)
	waitTaskYielding(t, lowID, map[int64]bool{highID: true}, 15*time.Second)

	// 2. 直接把数据库里低优先级的 yield_since / state_since 往回拨 13 小时（tasks.md T137 建议的构造方式）
	db := openDrillDB(t)
	thirteenHoursAgo := time.Now().Add(-13 * time.Hour).UnixMilli()
	res, err := db.Exec(`UPDATE tasks SET yield_since = ?, state_since = ? WHERE id = ? AND state = 'yielding'`,
		thirteenHoursAgo, thirteenHoursAgo, lowID)
	if err != nil {
		t.Fatalf("改写低优先级让路开始时刻失败：%v", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		t.Fatalf("期望更新 1 行 yielding 任务，实际更新 %d 行", n)
	}

	// 3. 把共用 Key 的阈值换为 2 次（已有 1 次用量）：1 分钟后高优先级重试吃掉第 2 个额度并完成，
	// 低优先级随之自动解除让路并启动；它一调用立刻撞上限 2 次进 waiting_quota——强制触发 expireQuotaWait（12 小时上限检查）
	clearKeyThresholds(t, keyID)
	addThreshold(t, "issued_key", keyID, "sc113-cap-2", "sliding", 5*3600*1000, 2)

	waitTaskState(t, highID, "done", drillInterval+30*time.Second)
	waiting := waitTaskState(t, lowID, "waiting_quota", 20*time.Second)
	if waiting.YieldMS < yield13hMS {
		t.Fatalf("SC-113：累计让路时长应不少于 13 小时（%dms），得到 %dms", yield13hMS, waiting.YieldMS)
	}
	if waiting.WaitQuotaMS >= quotaMaxMS {
		t.Fatalf("SC-113：让路时长混入了等待额度累计：waitQuotaMs=%d >= 上限 %d", waiting.WaitQuotaMS, quotaMaxMS)
	}

	// 4. 放开阈值，等低优先级自动完成（未被误判为额度不足失败）
	clearKeyThresholds(t, keyID)
	lowDone := waitTaskState(t, lowID, "done", drillInterval+30*time.Second)
	if lowDone.FailureReason != nil {
		t.Errorf("SC-113：不应有失败原因，得到 %q", *lowDone.FailureReason)
	}
	if lowDone.YieldMS < yield13hMS {
		t.Errorf("SC-113：最终累计让路时长应不少于 13 小时，得到 %dms", lowDone.YieldMS)
	}
	if lowDone.WaitQuotaMS >= quotaMaxMS {
		t.Errorf("SC-113：最终等待额度累计不应包含让路时间，得到 %dms", lowDone.WaitQuotaMS)
	}
	if !strings.Contains(lowDone.OutputTail, secret) {
		t.Errorf("SC-113：续接后的输出应包含暗号 %q；输出末尾：\n%s", secret, lowDone.OutputTail)
	}
	t.Logf("SC-113 实测通过：让路 %.2f 小时后解除并经历等待额度检查，waitQuotaMs=%dms（上限 12h），未被判失败并最终完成",
		float64(lowDone.YieldMS)/3_600_000, lowDone.WaitQuotaMS)
}

// TestV2DrillSC110WaitAndFinishUnattended 对应 SC-110（睡一觉能跑完）：
// 提交一个要调用两次模型的任务，中途额度耗尽；没有任何人工介入，任务最终到达「已完成」。
// 用的都是校验允许的取值：重试间隔 1 分钟，Key 的滑动窗口 1 分钟内最多 1 次。
func TestV2DrillSC110WaitAndFinishUnattended(t *testing.T) {
	skipLegacyScheduler(t)
	reset(t)

	groupID := mustCreate("/api/groups", map[string]any{
		"modelName": uniqueName("drill-sc110-model"),
		"members":   []map[string]any{{"upstreamId": upC, "upstreamModel": modelFake, "weight": 1}},
	})
	withSchedule(t, func(s map[string]any) {
		s["pauseAll"] = false
		s["maxConcurrent"] = 3
		s["workdirExclusive"] = false
		s["retryIntervalMs"] = drillIntervalMS
		s["quotaWaitMaxMs"] = 12 * 3600 * 1000
	})

	secret := "SC-110-睡前记住的上下文"
	script := writeFakeScript(t,
		map[string]any{"session": "new"},
		map[string]any{"remember": secret},
		map[string]any{"call": 1, "unlessResume": true},
		map[string]any{"call": 1},
		map[string]any{"recall": true},
		map[string]any{"exit": 0},
	)
	agentID, keyID := createFakeAgent(t, uniqueName("sc110-agent"), groupID, script)
	t.Cleanup(func() {
		_ = gw.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/disable", agentID), nil, nil)
	})
	// 第一次调用放行并占满窗口，第二次调用被拒 → 任务进入等待额度
	addThreshold(t, "issued_key", keyID, "sc110-1m-1call", "sliding", 60_000, 1)

	taskID := submitDrillTask(t, makeSpecWorkdir(t), "SC-110 睡一觉能跑完", "medium", agentID)

	// 之后不再做任何操作：既不改设置也不碰阈值，等调度器自己重试
	waiting := waitTaskState(t, taskID, "waiting_quota", 20*time.Second)
	if waiting.NextRetryAt == nil || waiting.SessionID == nil {
		t.Fatalf("SC-110：进入等待额度后应有下次重试时刻与会话标识，得到 nextRetryAt=%v sessionId=%v", waiting.NextRetryAt, waiting.SessionID)
	}
	sid := *waiting.SessionID
	waitedAt := time.Now()

	done := waitTaskState(t, taskID, "done", 2*drillInterval+30*time.Second)

	if done.AutoRetryCount != 0 || done.ManualRetryCount != 0 {
		t.Errorf("SC-110：等待额度的重试不消耗自动重试机会，得到 自动 %d / 手动 %d", done.AutoRetryCount, done.ManualRetryCount)
	}
	if len(done.Runs) < 2 {
		t.Fatalf("SC-110：至少应有两次执行，得到 %d 次：%+v", len(done.Runs), done.Runs)
	}
	if done.Runs[0].EndReason != "quota" || done.Runs[0].QuotaKind != "key_threshold" {
		t.Errorf("SC-110：第一次执行应因 key_threshold 结束，得到 endReason=%q quotaKind=%q", done.Runs[0].EndReason, done.Runs[0].QuotaKind)
	}
	for _, r := range done.Runs[1:] {
		if !r.Resumed {
			t.Errorf("SC-110：等待额度后的每一次执行都应续接会话，得到 %+v", r)
		}
	}
	if done.SessionID == nil || *done.SessionID != sid {
		t.Errorf("SC-110：会话标识应保持 %q，得到 %v", sid, done.SessionID)
	}
	if !strings.Contains(done.OutputTail, secret) {
		t.Errorf("SC-110：续接后的输出应包含睡前记住的 %q；输出末尾：\n%s", secret, done.OutputTail)
	}
	t.Logf("SC-110 实测通过：进入等待额度后 %.0f 秒自动恢复并完成（共 %d 次执行），全程无人工介入",
		time.Since(waitedAt).Seconds(), len(done.Runs))
}
