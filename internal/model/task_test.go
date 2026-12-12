package model

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestTaskStateTerminal 覆盖 data-model.md 3.1 节：终态只有三个，其余都可以变化。
func TestTaskStateTerminal(t *testing.T) {
	terminal := map[TaskState]bool{TaskDone: true, TaskFailed: true, TaskCancelled: true}
	for _, s := range AllTaskStates {
		if s.Terminal() != terminal[s] {
			t.Errorf("%s 的终态判定不对：得到 %v", s, s.Terminal())
		}
	}
	if len(AllTaskStates) != 8 {
		t.Errorf("任务状态应有 8 个，得到 %d：%v", len(AllTaskStates), AllTaskStates)
	}
	if !TaskFailed.Retryable() || TaskDone.Retryable() || TaskCancelled.Retryable() || TaskQueued.Retryable() {
		t.Errorf("只有 failed 可以手动重试")
	}
}

// TestTaskPriorityOrder 覆盖 data-model.md 第 1 节：优先级三档，序号 3、2、1。
func TestTaskPriorityOrder(t *testing.T) {
	if TaskHigh.Rank() != 3 || TaskMedium.Rank() != 2 || TaskLow.Rank() != 1 {
		t.Errorf("优先级序号不对：%d %d %d", TaskHigh.Rank(), TaskMedium.Rank(), TaskLow.Rank())
	}
	if !(TaskHigh.HigherThan(TaskMedium) && TaskMedium.HigherThan(TaskLow) && !TaskMedium.HigherThan(TaskMedium) && !TaskLow.HigherThan(TaskHigh)) {
		t.Errorf("优先级比较不对")
	}
	if DefaultTaskPriority != TaskMedium || len(AllTaskPriorities) != 3 {
		t.Errorf("默认优先级应为 medium，取值应有 3 个：%v", DefaultTaskPriority)
	}
	for _, p := range AllTaskPriorities {
		if !p.Valid() {
			t.Errorf("%s 应当是合法的优先级", p)
		}
	}
	if TaskPriority("urgent").Valid() {
		t.Errorf("urgent 不是合法的优先级")
	}
}

// TestRunEndReasons 覆盖 data-model.md 2.4 节的 end_reason 取值。
func TestRunEndReasons(t *testing.T) {
	for _, r := range []RunEndReason{RunSuccess, RunQuota, RunAgentFailed, RunTimeout, RunPaused, RunYielded, RunCancelled, RunRestart} {
		if !r.Valid() {
			t.Errorf("%s 应当是合法的结束原因", r)
		}
	}
	if RunEndReason("crashed").Valid() {
		t.Errorf("crashed 不是合法的结束原因")
	}
}

// TestQuotaKinds 覆盖 data-model.md 2.4 节的 quota_kind 取值。
func TestQuotaKinds(t *testing.T) {
	for _, k := range []QuotaKind{QuotaKeyThreshold, QuotaNoUpstream, QuotaUpstreamQuota} {
		if !k.Valid() {
			t.Errorf("%s 应当是合法的额度不足细分", k)
		}
	}
	if QuotaKind("other").Valid() {
		t.Errorf("other 不是合法的额度不足细分")
	}
}

// TestEffectivePriority 覆盖 data-model.md 3.2 节：有效优先级在挑选时现算，不落盘。
func TestEffectivePriority(t *testing.T) {
	const lowMax = 3_600_000
	mk := func(p TaskPriority, yieldSince int64) *Task {
		return &Task{Priority: p, QueuedAt: 1_000_000, YieldMSinceQueue: yieldSince}
	}
	cases := []struct {
		name string
		task *Task
		now  int64
		want TaskPriority
	}{
		{"低优先级未超时", mk(TaskLow, 0), 1_000_000 + lowMax, TaskLow},
		{"低优先级超过一毫秒就提升", mk(TaskLow, 0), 1_000_000 + lowMax + 1, TaskMedium},
		{"中优先级不受影响", mk(TaskMedium, 0), 10_000_000_000, TaskMedium},
		{"高优先级不受影响", mk(TaskHigh, 0), 10_000_000_000, TaskHigh},
		{"让路的时间不计入：净等待恰好在界限内", mk(TaskLow, 2*lowMax), 1_000_000 + 3*lowMax, TaskLow},
		{"让路的时间不计入：扣除后仍超时才提升", mk(TaskLow, lowMax), 1_000_000 + 3*lowMax + 1, TaskMedium},
	}
	for _, c := range cases {
		if got := c.task.EffectivePriority(c.now, lowMax); got != c.want {
			t.Errorf("%s：得到 %s，应为 %s", c.name, got, c.want)
		}
	}
	// lowMaxWaitMs = 0 表示关闭公平性提升（data-model.md 第 6 节）。
	if got := mk(TaskLow, 0).EffectivePriority(10_000_000_000, 0); got != TaskLow {
		t.Errorf("lowMaxWaitMs = 0 时不应提升：%s", got)
	}
}

func hasKeys(t *testing.T, b []byte, keys ...string) {
	t.Helper()
	for _, key := range keys {
		if !strings.Contains(string(b), `"`+key+`":`) {
			t.Errorf("JSON 里缺少字段 %s：%s", key, b)
		}
	}
}

// TestTaskJSON 确认任务对象的字段名与 contracts/dashboard-api.md 1.2 节一致。
func TestTaskJSON(t *testing.T) {
	specModified := int64(5)
	yieldTo := int64(3)
	task := Task{ID: 7, Title: "t", Cwd: `D:\code`, Priority: TaskHigh, State: TaskWaitingQuota,
		AgentID: int64Ptr(3), UserPrompt: "p", FullPrompt: "f", SpecPath: strPtr("s"),
		SpecModifiedAt: &specModified, QueuedAt: 1_700_000_000_000, StateSince: 1_700_000_000_001,
		WaitQuotaMS: 10, YieldMS: 20, YieldingTo: &yieldTo, ResumeState: TaskWaitingQuota,
		YieldMSinceQueue: 5, AutoRetryCount: 1, ManualRetryCount: 2, FailureReason: strPtr("x"),
		InputTokens: 30, OutputTokens: 4, CreatedAt: 1_700_000_000_000}
	b, err := json.Marshal(task)
	if err != nil {
		t.Fatal(err)
	}
	hasKeys(t, b, "id", "title", "cwd", "priority", "state", "stateSince", "nextRetryAt", "waitQuotaMs",
		"yieldMs", "yieldingTo", "agentId", "specPath", "noSpec", "specModifiedAt", "sessionId",
		"autoRetryCount", "manualRetryCount", "failureReason", "inputTokens", "outputTokens", "createdAt", "queuedAt")
	var back Task
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatalf("JSON 往返失败：%v", err)
	}
	if back.YieldingTo == nil || *back.YieldingTo != 3 || back.AgentID == nil || *back.AgentID != 3 || back.SpecModifiedAt == nil {
		t.Errorf("JSON 往复后数据不对：%+v", back)
	}
	// 让路前的状态是内部字段，不出现在 JSON 里（接口用 effectivePriority 等现算字段代替）
	if back.ResumeState != "" {
		t.Errorf("resumeState 不应参与 JSON：%+v", back)
	}
}

// TestAgentProfileJSON 确认 agent 对象的字段名与 contracts/dashboard-api.md 2.2 节一致；
// 密文字段不参与 JSON，接口层永远不返回它。
func TestAgentProfileJSON(t *testing.T) {
	p := AgentProfile{ID: 1, Kind: "claude-code", Name: "claude-code", ExePath: "x", Version: "2.1.325",
		Enabled: true, KeySecretCT: []byte("secret"), KeySecretNonce: []byte("n")}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	hasKeys(t, b, "id", "kind", "name", "exePath", "version", "enabled", "unattendedAck",
		"cmdTemplate", "maxRunMs", "maxConcurrent", "baseUrl", "createdAt", "updatedAt")
	if strings.Contains(string(b), "secret") {
		t.Errorf("密文不应出现在 JSON 里：%s", b)
	}
}

// TestTaskRunAndEventJSON 确认执行与事件对象的字段名与 contracts/dashboard-api.md 1.4 节一致。
func TestTaskRunAndEventJSON(t *testing.T) {
	code := 0
	run := TaskRun{RunID: "abc", TaskID: 7, Seq: 1, StartedAt: 1, FinishedAt: int64Ptr(2),
		EndReason: RunSuccess, ExitCode: &code, InputTokens: int64Ptr(30), OutputTokens: int64Ptr(4)}
	b, _ := json.Marshal(run)
	hasKeys(t, b, "runId", "seq", "isAutoRetry", "resumed", "startedAt", "finishedAt", "endReason",
		"exitCode", "quotaKind", "inputTokens", "outputTokens")
	if strings.Contains(string(b), "outputTail") {
		t.Errorf("执行对象的 JSON 默认不带输出末尾（由详情接口按行数截取）：%s", b)
	}
	ev := TaskEvent{ID: 1, TaskID: 7, At: 3, FromState: TaskQueued, ToState: TaskRunning, Reason: "r", Source: "auto"}
	b, _ = json.Marshal(ev)
	hasKeys(t, b, "id", "taskId", "at", "fromState", "toState", "reason", "source")
}

// TestScheduleSettingsJSON 确认调度设置的字段名与 data-model.md 2.1 节一致。
func TestScheduleSettingsJSON(t *testing.T) {
	b, err := json.Marshal(ScheduleSettings{})
	if err != nil {
		t.Fatal(err)
	}
	hasKeys(t, b, "maxConcurrent", "retryIntervalMs", "quotaWaitMaxMs", "lowMaxWaitMs",
		"workdirExclusive", "promptTemplate", "scanPaths", "pauseAll")
}

func int64Ptr(v int64) *int64 { return &v }

func strPtr(v string) *string { return &v }
