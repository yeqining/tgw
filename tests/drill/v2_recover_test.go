package drill

// v0.2 真实进程启动恢复演练（tasks.md T144）：
// 在未经修改的真实 tgw.exe 进程上，走真实的 ClaudeCode 适配器启动假 agent，
// 在任务执行中强杀 tgw.exe（模拟非正常退出，库里留下 running 任务与 finished_at IS NULL 的执行记录），
// 随后在同一数据目录重新启动 tgw.exe，验证 Recover + 第一轮调度自动续接原会话并完成任务。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var drillSeq atomic.Int64

// uniqueName 为演练中新建的模型组与 agent 生成进程内唯一名字，保证 -count=N 重复跑不撞名。
func uniqueName(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, drillSeq.Add(1))
}

type drillRunView struct {
	RunID       string `json:"runId"`
	StartedAt   int64  `json:"startedAt"`
	FinishedAt  *int64 `json:"finishedAt"`
	EndReason   string `json:"endReason"`
	ExitCode    *int   `json:"exitCode"`
	QuotaKind   string `json:"quotaKind"`
	Resumed     bool   `json:"resumed"`
	IsAutoRetry bool   `json:"isAutoRetry"`
}

type drillEventView struct {
	FromState string `json:"fromState"`
	ToState   string `json:"toState"`
	Reason    string `json:"reason"`
	Source    string `json:"source"`
}

type drillTaskView struct {
	ID               int64            `json:"id"`
	State            string           `json:"state"`
	Priority         string           `json:"priority"`
	SessionID        *string          `json:"sessionId"`
	NextRetryAt      *int64           `json:"nextRetryAt"`
	WaitQuotaMS      int64            `json:"waitQuotaMs"`
	YieldMS          int64            `json:"yieldMs"`
	YieldingTo       *int64           `json:"yieldingTo"`
	AutoRetryCount   int              `json:"autoRetryCount"`
	ManualRetryCount int              `json:"manualRetryCount"`
	FailureReason    *string          `json:"failureReason"`
	InputTokens      int64            `json:"inputTokens"`
	OutputTokens     int64            `json:"outputTokens"`
	OutputTail       string           `json:"outputTail"`
	Runs             []drillRunView   `json:"runs"`
	Events           []drillEventView `json:"events"`
}

// writeFakeScript 把假 agent 的步骤写进临时 JSON 文件，返回绝对路径。
func writeFakeScript(t *testing.T, steps ...map[string]any) string {
	t.Helper()
	b, err := json.Marshal(steps)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "script.json")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// makeSpecWorkdir 建一个带规格文档的临时工作目录。
func makeSpecWorkdir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "work")
	specDir := filepath.Join(dir, "specs", "001-drill")
	if err := os.MkdirAll(specDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(specDir, "spec.md"), []byte("# drill spec\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// createFakeAgent 经真实看板接口登记并启用一个使用 fakeagent 的 claude-code agent，返回 agentID 与其对外 Key 的 id。
func createFakeAgent(t *testing.T, name string, mainGroup int64, scriptPath string) (agentID int64, keyID int64) {
	t.Helper()
	return gw.createFakeAgent(t, name, mainGroup, scriptPath)
}

func (gw *gateway) createFakeAgent(t *testing.T, name string, mainGroup int64, scriptPath string) (agentID int64, keyID int64) {
	t.Helper()
	var created struct {
		ID int64 `json:"id"`
	}
	cmdTpl := fmt.Sprintf(`--script "@%s"`, scriptPath)
	r := gw.api(http.MethodPost, "/api/agents", map[string]any{
		"kind":        "claude-code",
		"name":        name,
		"exePath":     fakeAgentBin,
		"version":     "0.0.0-fake",
		"cmdTemplate": cmdTpl,
	}, &created)
	if r.status != http.StatusCreated || created.ID == 0 {
		t.Fatalf("登记假 agent 失败：status=%d body=%s", r.status, r.body)
	}
	r = gw.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/enable", created.ID), map[string]any{
		"ackUnattended": true,
		"mainGroupId":   mainGroup,
	}, nil)
	if r.status != http.StatusOK {
		t.Fatalf("启用假 agent 失败：status=%d body=%s", r.status, r.body)
	}
	var list []struct {
		ID  int64 `json:"id"`
		Key *struct {
			ID int64 `json:"id"`
		} `json:"key"`
	}
	r = gw.api(http.MethodGet, "/api/agents", nil, &list)
	if r.status != http.StatusOK {
		t.Fatalf("读取 agent 列表失败：status=%d body=%s", r.status, r.body)
	}
	for _, a := range list {
		if a.ID == created.ID && a.Key != nil {
			return created.ID, a.Key.ID
		}
	}
	t.Fatalf("启用后未找到 agent #%d 的 Key", created.ID)
	return 0, 0
}

// getDrillTask 读取任务详情（带输出末尾）。
func getDrillTask(t *testing.T, id int64) drillTaskView {
	t.Helper()
	var v drillTaskView
	r := gw.api(http.MethodGet, fmt.Sprintf("/api/tasks/%d", id), nil, &v)
	if r.status != http.StatusOK {
		t.Fatalf("读取任务 #%d 失败：status=%d body=%s", id, r.status, r.body)
	}
	return v
}

// waitTaskState 轮询等待任务到达指定状态。
func waitTaskState(t *testing.T, id int64, want string, timeout time.Duration) drillTaskView {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last drillTaskView
	for time.Now().Before(deadline) {
		last = getDrillTask(t, id)
		if last.State == want {
			return last
		}
		time.Sleep(100 * time.Millisecond)
	}
	reason := ""
	if last.FailureReason != nil {
		reason = *last.FailureReason
	}
	t.Fatalf("等任务 #%d 进入 %s 超时，当前 %s（%s）", id, want, last.State, reason)
	return last
}

// waitTaskSession 轮询等待任务记录非空的会话标识。
func waitTaskSession(t *testing.T, id int64, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		v := getDrillTask(t, id)
		if v.SessionID != nil && *v.SessionID != "" {
			return *v.SessionID
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("等任务 #%d 的会话标识超时", id)
	return ""
}

// TestV2DrillCrashRecover：T144 真实进程非正常退出后的启动恢复。
// 强杀正在执行任务的 tgw.exe，在同一数据目录重启，确认 Recover 补写 restart 执行记录、
// 任务自动续接原会话并完成，且不消耗自动重试机会。
func TestV2DrillCrashRecover(t *testing.T) {
	skipLegacyScheduler(t)
	reset(t)

	groupID := mustCreate("/api/groups", map[string]any{
		"modelName": uniqueName("drill-recover-model"),
		"members":   []map[string]any{{"upstreamId": upC, "upstreamModel": modelFake, "weight": 1}},
	})
	secret := "只有崩溃前知道的暗号：山茶"
	scriptPath := writeFakeScript(t,
		map[string]any{"session": "new"},
		map[string]any{"remember": secret},
		map[string]any{"sleepMs": 60_000, "unlessResume": true},
		map[string]any{"recall": true},
		map[string]any{"call": 1},
		map[string]any{"exit": 0},
	)
	agentID, _ := createFakeAgent(t, uniqueName("drill-recover-agent"), groupID, scriptPath)
	t.Cleanup(func() {
		_ = gw.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/disable", agentID), nil, nil)
	})

	cwd := makeSpecWorkdir(t)
	var created drillTaskView
	r := gw.api(http.MethodPost, "/api/tasks", map[string]any{
		"cwd":     cwd,
		"prompt":  "真实进程崩溃恢复演练",
		"agentId": agentID,
	}, &created)
	if r.status != http.StatusAccepted || created.ID == 0 {
		t.Fatalf("提交任务失败：status=%d body=%s", r.status, r.body)
	}

	waitTaskState(t, created.ID, "running", 15*time.Second)
	sid := waitTaskSession(t, created.ID, 15*time.Second)
	before := getDrillTask(t, created.ID)
	if len(before.Runs) != 1 || before.Runs[0].FinishedAt != nil {
		t.Fatalf("崩溃前应有 1 条未结束的执行记录，得到 %+v", before.Runs)
	}

	// 模拟非正常退出：直接 Kill tgw.exe（不走关闭流程），同一数据目录重启
	if err := restart(); err != nil {
		t.Fatalf("崩溃后重启 TGW 失败：%v", err)
	}

	// 启动恢复 + 第一轮调度应自动把任务续接跑完，无需任何外部操作
	done := waitTaskState(t, created.ID, "done", 20*time.Second)
	if done.AutoRetryCount != 0 || done.ManualRetryCount != 0 {
		t.Errorf("重启不消耗自动重试也不算手动重试，得到 自动 %d / 手动 %d", done.AutoRetryCount, done.ManualRetryCount)
	}
	if len(done.Runs) != 2 {
		t.Fatalf("应有 2 条执行记录（崩溃被打断 1 条 + 续接完成 1 条），得到 %d：%v", len(done.Runs), done.Runs)
	}
	if done.Runs[0].FinishedAt == nil || done.Runs[0].EndReason != "restart" {
		t.Errorf("第一条执行记录应补写 finishedAt 且 endReason=restart，得到 %+v", done.Runs[0])
	}
	if !done.Runs[1].Resumed || done.Runs[1].IsAutoRetry {
		t.Errorf("第二次执行应是续接且不是自动重试，得到 resumed=%v isAutoRetry=%v", done.Runs[1].Resumed, done.Runs[1].IsAutoRetry)
	}
	if done.SessionID == nil || *done.SessionID != sid {
		t.Errorf("会话标识应保持 %q，得到 %v", sid, done.SessionID)
	}
	if !strings.Contains(done.OutputTail, secret) {
		t.Errorf("续接后的输出应包含崩溃前会话里记下的暗号 %q；输出末尾：\n%s", secret, done.OutputTail)
	}
	hasRestartEv := false
	for _, ev := range done.Events {
		if ev.ToState == "queued" && ev.Source == "restart" {
			hasRestartEv = true
			break
		}
	}
	if !hasRestartEv {
		t.Errorf("事件历史应包含 source=restart 的回排队记录，得到 %+v", done.Events)
	}
}
