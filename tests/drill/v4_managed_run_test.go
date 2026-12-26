package drill

// T505 的真实演练：真实 TGW 进程 + 发行包里的真实宿主（tgw-openworker.exe --run）+ 真实 runner，
// 经 TGW 的网关打到脚本化假上游。这是 Phase 2 注记要求的「用正式进程重放 Phase 1」的第一段：
// 调度器的受管路径真的把一个任务从 start 帧跑到终帧。T506 起应用工具接通（契约第 10 节），
// 演练里多了「模型调工具 → 宿主发 tool.request → TGW 执行 → 结果回到下一次模型请求」的一整圈。
//
// 每个演练用独立的数据目录、端口与状态目录，不碰使用者正在运行的实例，也不改 dist/ 本身。
// 发行包不在时跳过（没有 Rust 工具链的开发环境照常跑其余演练）。

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"

	_ "modernc.org/sqlite"
)

// managedWorld 是一次受管演练的环境：网关、脚本化假上游、受管 agent。
type managedWorld struct {
	g        *gateway
	dist     string
	exe      string // 演练实例的 tgw.exe（换端口重启时用）
	up       *scriptedUpstream
	agent    int64
	group    int64
	upstream int64
	model    string
}

// newManagedWorld 起一个带发行包的 TGW 进程，登记并启用受管 agent，建上游与组。
func newManagedWorld(t *testing.T, steps map[int]scriptStep) *managedWorld {
	t.Helper()
	return newManagedWorldWithBinary(t, steps, tgwBin)
}

func newManagedWorldWithBinary(t *testing.T, steps map[int]scriptStep, bin string) *managedWorld {
	t.Helper()
	return newManagedWorldMarks(t, steps, nil, bin)
}

// newManagedWorldMarks 与 newManagedWorldWithBinary 相同，另给一组合成标记，让假上游核对资料范围（T511）。
func newManagedWorldMarks(t *testing.T, steps map[int]scriptStep, markers []string, bin string) *managedWorld {
	t.Helper()
	dist := requireManagedDist(t)
	g, dir, exe := startManagedGatewayBinary(t, dist, bin)
	up := startScriptedUpstreamMarks(t, steps, markers)
	create := func(path string, body any) int64 {
		var v struct {
			ID int64 `json:"id"`
		}
		r := g.api(http.MethodPost, path, body, &v)
		if r.status >= 300 || v.ID == 0 {
			t.Fatalf("POST %s 失败：status=%d body=%s", path, r.status, r.body)
		}
		return v.ID
	}
	upID := create("/api/upstreams", map[string]any{"name": "ow-up", "baseUrl": up.Base(), "protocol": "openai",
		"credential": "sk-drill-ow", "models": []string{modelFake}})
	group := create("/api/groups", map[string]any{"modelName": "ow-model", "members": []map[string]any{
		{"upstreamId": upID, "upstreamModel": modelFake, "weight": 1}}})
	agentID := create("/api/agents", map[string]any{"kind": "openworker", "name": "ow"})
	r := g.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/enable", agentID),
		map[string]any{"ackUnattended": true, "ackManagedRisk": true, "mainGroupId": group}, nil)
	if r.status != http.StatusOK {
		t.Fatalf("启用受管 agent 失败：status=%d body=%s", r.status, r.body)
	}
	// 本演练的网关是自己启动的：t.TempDir() 在 TestMain 收尾之前清理，所以先停进程，否则数据目录删不掉。
	t.Cleanup(func() { stopProcess(g.cmd) })
	return &managedWorld{g: g, dist: dir, exe: exe, up: up, agent: agentID, group: group, upstream: upID, model: "ow-model"}
}

// submit 提交一个交给受管 agent 的任务。演练的工作目录是空的，所以跳过规格文档（noSpec）。
func (w *managedWorld) submit(t *testing.T, prompt string) int64 {
	t.Helper()
	return w.submitIn(t, t.TempDir(), prompt, nil)
}

// submitWith 在指定的工作目录里提交任务；project 非 0 时任务带项目（检查预设属于项目的验收配置）。
// execution 非 nil 时带执行策略：先预览拿到策略摘要，再回送摘要提交（契约 10.7、10.12）。返回任务编号。
func (w *managedWorld) submitWith(t *testing.T, cwd string, project int64, prompt string, execution map[string]any) int64 {
	t.Helper()
	return w.submitPlan(t, cwd, project, prompt, execution, nil)
}

func (w *managedWorld) submitPlan(t *testing.T, cwd string, project int64, prompt string, execution map[string]any, plan *model.AcceptancePlan) int64 {
	t.Helper()
	body := map[string]any{"agentId": w.agent, "cwd": cwd, "prompt": prompt, "noSpec": true}
	if plan != nil {
		body["acceptance"] = plan
	}
	if project != 0 {
		body["projectId"] = project
	}
	if execution != nil {
		body["execution"] = execution
		var preview struct {
			Execution    json.RawMessage `json:"execution"`
			PolicyDigest string          `json:"policyDigest"`
		}
		if r := w.g.api(http.MethodPost, "/api/tasks/preview", body, &preview); r.status != http.StatusOK || preview.PolicyDigest == "" {
			t.Fatalf("预览执行策略失败：status=%d body=%s", r.status, r.body)
		}
		body["policyDigest"] = preview.PolicyDigest
	}
	var created struct {
		ID int64 `json:"id"`
	}
	r := w.g.api(http.MethodPost, "/api/tasks", body, &created)
	if r.status >= 300 || created.ID == 0 {
		t.Fatalf("提交任务失败：status=%d body=%s", r.status, r.body)
	}
	return created.ID
}

// submitIn 在指定的工作目录里提交任务（不带项目）。
func (w *managedWorld) submitIn(t *testing.T, cwd, prompt string, execution map[string]any) int64 {
	t.Helper()
	return w.submitWith(t, cwd, 0, prompt, execution)
}

// taskView 是断言要用的任务字段。
type taskView struct {
	ID            int64   `json:"id"`
	State         string  `json:"state"`
	FailureReason *string `json:"failureReason"`
	SessionID     *string `json:"sessionId"`
	AutoRetry     int     `json:"autoRetryCount"`
	InputTokens   int64   `json:"inputTokens"`
	OutputTokens  int64   `json:"outputTokens"`
}

func (w *managedWorld) task(t *testing.T, id int64) taskView {
	t.Helper()
	var v taskView
	r := w.g.api(http.MethodGet, fmt.Sprintf("/api/tasks/%d", id), nil, &v)
	if r.status != http.StatusOK {
		t.Fatalf("读取任务 %d 失败：status=%d body=%s", id, r.status, r.body)
	}
	return v
}

// waitReasonNote 取任务事件里最近一条「待核对」的原因；没有时返回空串。
func (w *managedWorld) waitReasonNote(t *testing.T, id int64) string {
	t.Helper()
	db := w.openDB(t)
	var reason string
	err := db.QueryRowContext(t.Context(), `SELECT reason FROM task_events
		WHERE task_id = ? AND to_state = 'paused' AND reason LIKE '待核对%' ORDER BY id DESC LIMIT 1`, id).Scan(&reason)
	if err != nil && err != sql.ErrNoRows {
		t.Fatalf("读任务事件失败：%v", err)
	}
	return reason
}

// waitTaskState 等任务进入状态 st，返回最终的任务；超时返回 false。
func (w *managedWorld) waitTaskState(t *testing.T, id int64, st string, timeout time.Duration) (taskView, bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last taskView
	for {
		last = w.task(t, id)
		if last.State == st {
			return last, true
		}
		if time.Now().After(deadline) {
			return last, false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// openDB 只读打开演练实例的数据库，用来断言 worker_* 表（T510 之前它们还没有看板接口）。
// tgw.db 的键是主密钥加密的，worker_* 表里没有密文列，只读打开即可。
func (w *managedWorld) openDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := "file:" + filepath.ToSlash(filepath.Join(w.g.dataDir, "tgw.db")) + "?mode=ro"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("打开演练实例的数据库失败：%v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// workerRows 读任务在 worker_* 表里的关键事实。
type workerFacts struct {
	runs         []workerRunRow
	reservations []reservationRow
	binding      map[string]any
	events       []string
	sessionID    string
	// T506（契约 10.7）：待办与动作各记一行「工具：决定：是否消费」与「工具：状态：变更」。
	interactions []string
	actions      []string
}

type workerRunRow struct {
	RunID      string `json:"runId"`
	Generation int    `json:"generation"`
	Mode       string `json:"mode"`
	EndStatus  string `json:"endStatus"`
	Received   bool   `json:"endReceived"`
	ExitCode   *int   `json:"exitCode"`
	Settle     string `json:"settle"`
	Detail     string `json:"detail"`
	Attempt    int    `json:"attempt"`
	ActiveMs   int64  `json:"activeMs"`
	Reserved   int    `json:"reserved"`
	Calls      int    `json:"calls"`
	Usage      string `json:"usage"`
}

// reservationRow 是一条预扣记录（T505b）。purpose 取自参数指纹（用途与提交号）。
type reservationRow struct {
	Kind      string
	Operation string
	Purpose   string
	Allowed   bool
	CostModel int
}

func (w *managedWorld) workerFacts(t *testing.T, taskID int64) workerFacts {
	t.Helper()
	db := w.openDB(t)
	ctx := t.Context()
	var f workerFacts
	rows, err := db.QueryContext(ctx, `SELECT run_id, generation, mode, COALESCE(end_status,''), end_received, exit_code,
		settle_state, settle_detail, attempt, active_ms, reserved_count, call_count, usage_reconcile
		FROM worker_runs WHERE task_id = ? ORDER BY generation`, taskID)
	if err != nil {
		t.Fatalf("读 worker_runs 失败：%v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var r workerRunRow
		var received int
		if err := rows.Scan(&r.RunID, &r.Generation, &r.Mode, &r.EndStatus, &received, &r.ExitCode, &r.Settle, &r.Detail,
			&r.Attempt, &r.ActiveMs, &r.Reserved, &r.Calls, &r.Usage); err != nil {
			t.Fatal(err)
		}
		r.Received = received == 1
		f.runs = append(f.runs, r)
	}
	var waitGen, waitReason, sessionID sql.NullString
	// 预算、计时与用量（T505b）：预算三项、已用三项、预算版本、活动毫秒、尝试编号、轮次用量、未核实的代数。
	var budM, budT, budD, usedM, usedT, usedD, ver, activeMs, inTok, outTok, unverified int
	// T506：冻结的策略摘要、策略版本、工作根身份与基线（契约 10.7）。
	var policyDigest, rootIdentity, baseline sql.NullString
	var policyVersion int
	if err := db.QueryRowContext(ctx, `SELECT session_id, COALESCE(waiting_generation,''), COALESCE(wait_reason,''),
		budget_model, budget_tool, budget_debug, used_model, used_tool, used_debug, budget_version, active_ms,
		input_tokens, output_tokens, usage_unverified, COALESCE(policy_digest,''), policy_version,
		COALESCE(root_identity,''), COALESCE(baseline,'')
		FROM worker_bindings WHERE task_id = ? ORDER BY execution_round DESC LIMIT 1`, taskID).Scan(&sessionID, &waitGen, &waitReason,
		&budM, &budT, &budD, &usedM, &usedT, &usedD, &ver, &activeMs, &inTok, &outTok, &unverified,
		&policyDigest, &policyVersion, &rootIdentity, &baseline); err != nil && err != sql.ErrNoRows {
		t.Fatalf("读 worker_bindings 失败：%v", err)
	}
	f.binding = map[string]any{"waitGeneration": waitGen.String, "waitReason": waitReason.String,
		"budget": [3]int{budM, budT, budD}, "used": [3]int{usedM, usedT, usedD}, "budgetVersion": ver,
		"activeMs": int64(activeMs), "inTokens": int64(inTok), "outTokens": int64(outTok), "unverified": unverified,
		"policyDigest": policyDigest.String, "policyVersion": policyVersion, "rootIdentity": rootIdentity.String,
		"baseline": baseline.String}
	f.sessionID = sessionID.String
	// 预扣记录：用途取自参数指纹（"用途\x00提交号"）。
	res, err := db.QueryContext(ctx, `SELECT kind, operation_id, fingerprint, allowed, cost_model
		FROM worker_reservations WHERE task_id = ? ORDER BY created_at, rowid`, taskID)
	if err != nil {
		t.Fatalf("读 worker_reservations 失败：%v", err)
	}
	defer res.Close()
	for res.Next() {
		var r reservationRow
		var fp string
		var allowed int
		if err := res.Scan(&r.Kind, &r.Operation, &fp, &allowed, &r.CostModel); err != nil {
			t.Fatal(err)
		}
		r.Purpose, _, _ = strings.Cut(fp, "\x00")
		r.Allowed = allowed == 1
		f.reservations = append(f.reservations, r)
	}
	if err := res.Err(); err != nil {
		t.Fatal(err)
	}
	ixs, err := db.QueryContext(ctx, `SELECT tool || ':' || decision || ':' || consumed FROM worker_interactions
		WHERE task_id = ? ORDER BY rowid`, taskID)
	if err != nil {
		t.Fatalf("读 worker_interactions 失败：%v", err)
	}
	defer ixs.Close()
	for ixs.Next() {
		var s string
		if err := ixs.Scan(&s); err != nil {
			t.Fatal(err)
		}
		f.interactions = append(f.interactions, s)
	}
	if err := ixs.Err(); err != nil {
		t.Fatal(err)
	}
	acts, err := db.QueryContext(ctx, `SELECT tool || ':' || status || ':' || change FROM worker_actions
		WHERE task_id = ? ORDER BY rowid`, taskID)
	if err != nil {
		t.Fatalf("读 worker_actions 失败：%v", err)
	}
	defer acts.Close()
	for acts.Next() {
		var s string
		if err := acts.Scan(&s); err != nil {
			t.Fatal(err)
		}
		f.actions = append(f.actions, s)
	}
	if err := acts.Err(); err != nil {
		t.Fatal(err)
	}
	evs, err := db.QueryContext(ctx, `SELECT kind || ':' || summary FROM worker_events WHERE task_id = ? ORDER BY seq`, taskID)
	if err != nil {
		t.Fatalf("读 worker_events 失败：%v", err)
	}
	defer evs.Close()
	for evs.Next() {
		var s string
		if err := evs.Scan(&s); err != nil {
			t.Fatal(err)
		}
		f.events = append(f.events, s)
	}
	return f
}

// TestV4DrillManagedRunCompleted：受管路径的主链路。真实 TGW 进程启动发行包里的宿主，宿主内嵌的引擎
// 经 TGW 的网关调用模型，模型回一句文本，宿主发终帧并以 0 退出，任务转 done。
//
// 断言（tasks.md T505「用正式进程重放 Phase 1」的第一段；SC-502 的前置）：
//   - 握手、会话建立、指令投递、终帧、收尾全部走通；
//   - 引擎的每次模型请求都带运行编号，网关把它归到这次执行（调用记录的 task_run_id）；
//   - 假上游收到的请求里带着六个应用工具（T506 注册五个读写工具，T506a 注册调试检查；契约 10.1、11.3）；
//   - worker_* 表记下代次、模式、终帧、退出码与收尾状态；会话标识落到任务上。
func TestV4DrillManagedRunCompleted(t *testing.T) {
	skipLegacyScheduler(t)
	w := newManagedWorld(t, map[int]scriptStep{
		1: {Kind: "text", Text: "已读取两份输入并生成汇总，任务完成。"},
	})
	id := w.submit(t, "汇总 inputs 目录下的记录")
	task, ok := w.waitTaskState(t, id, "done", 60*time.Second)
	if !ok {
		t.Fatalf("受管任务应在 60 秒内完成，实测 %s（%v）；宿主诊断：\n%s", task.State, deref(task.FailureReason), w.g.log.String())
	}
	// 旧客户端不传 execution、摘要或验收方案，不能自动生成验收通过的记录。
	var detail struct {
		TaskKind          model.TaskKind
		Acceptance        *model.Acceptance
		AcceptanceHistory []model.Acceptance
	}
	if r := w.g.api("GET", fmt.Sprintf("/api/tasks/%d", id), nil, &detail); r.status != 200 || detail.TaskKind != model.TaskKindNormal || detail.Acceptance != nil || len(detail.AcceptanceHistory) != 0 {
		t.Fatalf("兼容提交应保留未验收状态 %d %+v", r.status, detail)
	}
	if task.SessionID == nil || *task.SessionID == "" {
		t.Error("任务上应记下会话标识（续接要用）")
	}
	calls := w.up.waitCalls(t, 1, 10*time.Second)
	if len(calls) != 1 {
		t.Errorf("假上游应收到 1 次模型请求，实测 %d 次：%+v", len(calls), calls)
	}
	// 运行编号的归属看网关的调用记录：网关不把它透传给上游（既有设计，见 006 实测记录第 10 节）。
	// 这里顺带记下上游确实没看到它——凭据与运行标识都不出网关。
	for _, c := range calls {
		if c.HasRunHeader {
			t.Error("网关不应把运行编号头透传给上游")
		}
		for _, name := range appToolNames {
			if !containsString(c.Tools, name) {
				t.Errorf("发给模型的工具列表应含 %s，实测 %v", name, c.Tools)
			}
		}
	}
	// 调用记录都归到这次执行。
	got := w.g.calls("")
	if len(got) != 1 || got[0].TaskRunID == nil || *got[0].TaskRunID == "" {
		t.Fatalf("网关应记下 1 条带执行编号的调用，实测 %d 条", len(got))
	}
	runID := *got[0].TaskRunID
	if got[0].Outcome != model.OutcomeSuccess {
		t.Errorf("调用应成功，实测 %s", got[0].Outcome)
	}
	facts := w.workerFacts(t, id)
	if len(facts.runs) != 1 {
		t.Fatalf("worker_runs 应有一条记录：%+v", facts.runs)
	}
	run := facts.runs[0]
	if run.RunID != runID || run.Generation != 1 || run.Mode != "new" || run.EndStatus != "completed" ||
		!run.Received || run.ExitCode == nil || *run.ExitCode != 0 || run.Settle != "concluded" {
		t.Errorf("运行记录不对：%+v（调用记录的执行编号 %s）", run, runID)
	}
	if facts.sessionID != *task.SessionID {
		t.Errorf("绑定里的会话标识 %q 与任务上的 %q 不一致", facts.sessionID, *task.SessionID)
	}
	if facts.binding["waitReason"] != "" || facts.binding["waitGeneration"] != "" {
		t.Errorf("完成的任务不应有等待连接：%+v", facts.binding)
	}
	// T506：启动之前先冻结基线（契约 10.7），所以第一条事件是 baseline。
	want := []string{"baseline", "run_start", "run_start", "session", "reserve", "progress", "run_end"}
	if len(facts.events) != len(want) {
		t.Errorf("事件应为 %d 条（%v），实测 %d 条：%q", len(want), want, len(facts.events), facts.events)
	} else {
		for i, kind := range want {
			if !hasPrefix(facts.events[i], kind+":") {
				t.Errorf("第 %d 条事件应为 %s，实测 %q（全部：%q）", i+1, kind, facts.events[i], facts.events)
			}
		}
	}
	// T505b（契约 9.5、9.7）：真实宿主的每次模型请求对应一条预扣记录、一条网关调用；对账 ok；
	// 预算扣模型一份；用量三方一致——轮次用量 = 任务用量 = 网关调用记录之和（SC-502「用量等于网关记录之和」）。
	if len(facts.reservations) != 1 {
		t.Fatalf("应有 1 条预扣记录（1 次模型请求），实测 %d 条：%+v", len(facts.reservations), facts.reservations)
	}
	rv := facts.reservations[0]
	if rv.Kind != "model" || !rv.Allowed || rv.CostModel != 1 || rv.Purpose != "inference" || !strings.HasPrefix(rv.Operation, "attempt_") {
		t.Errorf("预扣记录应是模型请求 (1,0,0)、用途 inference、操作号是引擎这一次发送的编号：%+v", rv)
	}
	if run.Reserved != 1 || run.Calls != 1 || run.Usage != "ok" {
		t.Errorf("运行记录的对账应是预扣 1、调用 1、ok：%+v", run)
	}
	budget, _ := facts.binding["budget"].([3]int)
	used, _ := facts.binding["used"].([3]int)
	if budget != [3]int{32, 64, 3} || used != [3]int{1, 0, 0} {
		t.Errorf("预算应是 32/64/3、模型已用 1：%+v", facts.binding)
	}
	if got[0].InputTokens == nil || got[0].OutputTokens == nil {
		t.Fatalf("成功的调用应有用量记录：%+v", got[0])
	}
	inTok, _ := facts.binding["inTokens"].(int64)
	outTok, _ := facts.binding["outTokens"].(int64)
	if inTok != *got[0].InputTokens || outTok != *got[0].OutputTokens {
		t.Errorf("轮次用量应等于网关记录（%d / %d），实测 %d / %d", *got[0].InputTokens, *got[0].OutputTokens, inTok, outTok)
	}
	if task.InputTokens != inTok || task.OutputTokens != outTok {
		t.Errorf("任务用量应等于网关记录之和：任务 %d / %d，网关 %d / %d", task.InputTokens, task.OutputTokens, inTok, outTok)
	}
	if facts.binding["unverified"] != 0 || facts.binding["budgetVersion"] != 0 || run.Attempt != 1 {
		t.Errorf("首次执行：未核实 0、预算版本 0、尝试 1：%+v / %+v", facts.binding, run)
	}
	// 文本进度只出现一次（TextDelta 与 Message 两种事件只映射前一种）。
	const said = "已读取两份输入并生成汇总，任务完成。"
	if n := strings.Count(strings.Join(facts.events, "\n"), said); n != 1 {
		t.Errorf("模型的最终输出应在进度事件里恰好出现 1 次，实测 %d 次：%q", n, facts.events)
	}
}

// TestV4DrillManagedSuspendOnQuestion：模型调用 ask_user 提问。T505 阶段 TGW 对每一条 interaction
// 都回 suspend：宿主发 end{interrupted} 并以 0 退出，任务转 paused（细因 question），执行位释放。
// 这段对应 Phase 1 的「等批准」一处。
func TestV4DrillManagedSuspendOnQuestion(t *testing.T) {
	skipLegacyScheduler(t)
	w := newManagedWorld(t, map[int]scriptStep{
		1: {Kind: "tool", Calls: []scriptedCall{{ID: "call-1", Name: "ask_user",
			Args: map[string]any{"question": "用哪种汇总方式？", "options": []any{"表格", "列表"}}}}},
	})
	id := w.submit(t, "汇总 inputs 目录下的记录")
	task, ok := w.waitTaskState(t, id, "paused", 60*time.Second)
	if !ok {
		t.Fatalf("提问后任务应在 60 秒内转 paused，实测 %s（%v）；宿主诊断：\n%s", task.State, deref(task.FailureReason), w.g.log.String())
	}
	calls := w.up.waitCalls(t, 1, 10*time.Second)
	if len(calls) != 1 {
		t.Errorf("提问之前假上游应只收到 1 次模型请求，实测 %d 次：%+v", len(calls), calls)
	}
	if task.SessionID == nil || *task.SessionID == "" {
		t.Fatal("挂起后任务上应保留会话标识（T507 续接要用）")
	}
	facts := w.workerFacts(t, id)
	if len(facts.runs) != 1 {
		t.Fatalf("worker_runs 应有一条记录：%+v", facts.runs)
	}
	run := facts.runs[0]
	if run.EndStatus != "interrupted" || !run.Received || run.ExitCode == nil || *run.ExitCode != 0 || run.Settle != "concluded" {
		t.Errorf("挂起的一代应收到终帧 interrupted、退出码 0、收尾 concluded：%+v", run)
	}
	if facts.binding["waitReason"] != "question" || facts.binding["waitGeneration"] == "" {
		t.Errorf("应有 question 的等待连接：%+v", facts.binding)
	}
	// 提问之前的那一次模型请求经过预算闸门，所以 session 之后有一条 reserve 事件（T505b）。
	// T505 阶段的决定（一律 suspend）不单独落事件，记在 run_end 的摘要里；decision 事件留给 T507 接通决定之后。
	want := []string{"baseline", "run_start", "run_start", "session", "reserve", "interaction", "decision", "run_end"}
	if len(facts.events) != len(want) {
		t.Errorf("事件应为 %d 条（%v），实测 %d 条：%q", len(want), want, len(facts.events), facts.events)
	} else {
		for i, kind := range want {
			if !hasPrefix(facts.events[i], kind+":") {
				t.Errorf("第 %d 条事件应为 %s，实测 %q（全部：%q）", i+1, kind, facts.events[i], facts.events)
			}
		}
	}
	if !strings.Contains(strings.Join(facts.events, "\n"), "用哪种汇总方式？") {
		t.Errorf("事件里应记下模型的问题：%q", facts.events)
	}
	// 提问前的一次模型调用对应一条预扣记录，对账 ok（T505b）。
	if len(facts.reservations) != 1 || facts.reservations[0].Purpose != "inference" || run.Reserved != 1 || run.Calls != 1 || run.Usage != "ok" {
		t.Errorf("提问前的一次模型调用应对应 1 条预扣记录、对账 ok：预扣 %+v，运行 %+v", facts.reservations, run)
	}
}

// TestV4DrillManagedUnknownToolName：假上游让模型输出一个不在工具列表里的调用名。
// 契约第 8.4 节把这一条留给 T505 的完成记录，以实测为准。
func TestV4DrillManagedUnknownToolName(t *testing.T) {
	skipLegacyScheduler(t)
	w := newManagedWorld(t, map[int]scriptStep{
		1: {Kind: "tool", Calls: []scriptedCall{{ID: "call-9", Name: "app__write",
			Args: map[string]any{"path": "out.txt", "content": "x"}}}},
		2: {Kind: "text", Text: "工具不可用，如实说明后结束。"},
	})
	id := w.submit(t, "写一个文件")
	task, ok := w.waitTaskState(t, id, "done", 60*time.Second)
	if !ok {
		t.Fatalf("任务应在 60 秒内完成，实测 %s（%v）；宿主诊断：\n%s", task.State, deref(task.FailureReason), w.g.log.String())
	}
	calls := w.up.waitCalls(t, 2, 10*time.Second)
	if len(calls) != 2 {
		t.Fatalf("假上游应收到 2 次模型请求，实测 %d 次：%+v", len(calls), calls)
	}
	for _, name := range appToolNames {
		if !containsString(calls[0].Tools, name) {
			t.Errorf("发给模型的工具列表应含 %s，实测 %v", name, calls[0].Tools)
		}
	}
	// 引擎没有替模型「发明」工具：第 2 次请求应带回一条 role=tool 的结果。
	if calls[1].ToolCalls != 1 || calls[1].LastToolID != "call-9" {
		t.Errorf("第 2 次请求应带回 call-9 的工具结果，实测 %+v", calls[1])
	}
	if n := w.countCalls(); n != 2 {
		t.Errorf("网关应记下 2 条调用，实测 %d", n)
	}
}

// act 对任务执行一个动作，返回状态码与错误码。
func (w *managedWorld) act(t *testing.T, id int64, action string) (int, string) {
	t.Helper()
	r := w.g.api(http.MethodPost, fmt.Sprintf("/api/tasks/%d/%s", id, action), nil, nil)
	return r.status, drillErrCode(r.body)
}

// TestV4DrillManagedPlainResumeRejected：挂起后有未处理的待办时，普通的「继续」不能跳过它（409）。
// T507 接通回答之前，这条路径一律关闭：任务保持 paused，执行位没有被重新占用。
func TestV4DrillManagedPlainResumeRejected(t *testing.T) {
	skipLegacyScheduler(t)
	w := newManagedWorld(t, map[int]scriptStep{
		1: {Kind: "tool", Calls: []scriptedCall{{ID: "call-1", Name: "ask_user",
			Args: map[string]any{"question": "用哪种汇总方式？", "options": []any{"表格", "列表"}}}}},
	})
	id := w.submit(t, "汇总 inputs 目录下的记录")
	task, ok := w.waitTaskState(t, id, "paused", 60*time.Second)
	if !ok {
		t.Fatalf("提问后任务应在 60 秒内转 paused，实测 %s（%v）；宿主诊断：\n%s", task.State, deref(task.FailureReason), w.g.log.String())
	}
	status, code := w.act(t, id, "resume")
	if status != http.StatusConflict || code != "pending_decision_required" {
		t.Errorf("普通继续应被拒绝（409 pending_decision_required），实测 status=%d code=%s", status, code)
	}
	// 等一拍，确认任务没有被动、宿主没有重启。
	time.Sleep(1500 * time.Millisecond)
	after := w.task(t, id)
	if after.State != "paused" {
		t.Errorf("被拒绝的继续不应改变任务状态，实测 %s", after.State)
	}
	if n := len(w.workerFacts(t, id).runs); n != 1 {
		t.Errorf("被拒绝的继续不应启动新一代宿主，实测 %d 代", n)
	}
}

// TestV4DrillManagedEndpointChanged（FR-512）：会话是在一个监听地址上创建的。任务在等模型时被手动暂停
// （没有待办，会话保留），TGW 换端口重启后「继续」：续接必须用创建会话时的同一地址，所以不启动宿主，
// 任务停在待核对，事件里写明新旧地址。
func TestV4DrillManagedEndpointChanged(t *testing.T) {
	skipLegacyScheduler(t)
	w := newManagedWorld(t, map[int]scriptStep{
		1: {Kind: "text", Text: "这一步不会被执行到。"},
	})
	w.up.hold(1) // 第 1 次模型请求卡住：宿主停在「等模型」
	id := w.submit(t, "换端口后续接")
	w.up.waitCalls(t, 1, 30*time.Second)
	// 暂停返回 202：任务迁移留给进程退出报告（宿主不收尾时等满 10 秒宽限期）。
	if status, code := w.act(t, id, "pause"); status != http.StatusAccepted {
		t.Fatalf("暂停失败：status=%d code=%s", status, code)
	}
	task, ok := w.waitTaskState(t, id, "paused", 30*time.Second)
	if !ok {
		t.Fatalf("暂停后任务应转 paused，实测 %s；宿主诊断：\n%s", task.State, w.g.log.String())
	}
	w.up.release(1)
	if task.SessionID == nil || *task.SessionID == "" {
		t.Fatal("暂停后任务上应保留会话标识")
	}
	// 重启 TGW，监听地址换成另一个端口；数据目录不变（会话、绑定、运行记录都在）。
	stopProcess(w.g.cmd)
	waitPortFreeDrill(w.g.port)
	oldBase := "http://127.0.0.1:" + strconv.Itoa(w.g.port) + "/v1"
	g, err := startGatewayExe(w.exe, w.g.dataDir, "127.0.0.1", freePort())
	if err != nil {
		t.Fatalf("换端口重启 TGW 失败：%v", err)
	}
	t.Cleanup(func() { stopProcess(g.cmd) })
	w.g = g
	// 重启后任务仍是 paused（会话与进度保留，FR-512）；没有待办，普通的「继续」可以被受理……
	task = w.task(t, id)
	if task.State != "paused" {
		t.Fatalf("重启后任务应仍是 paused，实测 %s", task.State)
	}
	if status, code := w.act(t, id, "resume"); status != http.StatusAccepted {
		t.Fatalf("继续应被受理（没有待办）：status=%d code=%s", status, code)
	}
	// ……但执行前重新核对：续接必须用创建会话时的同一地址，地址变了就停在待核对。
	deadline := time.Now().Add(15 * time.Second)
	var why string
	for time.Now().Before(deadline) {
		why = w.waitReasonNote(t, id)
		if why != "" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if why == "" {
		t.Fatalf("任务应停在待核对并写明原因，实测 %s；事件：%q；网关日志：\n%s", w.task(t, id).State, w.workerFacts(t, id).events, g.log.String())
	}
	for _, want := range []string{"待核对", oldBase, "http://127.0.0.1:" + strconv.Itoa(g.port) + "/v1"} {
		if !strings.Contains(why, want) {
			t.Errorf("待核对的原因应包含 %q，实测：%q", want, why)
		}
	}
	// 没有新一代宿主被启动，也没有新的模型请求。
	if runs := w.workerFacts(t, id).runs; len(runs) != 1 {
		t.Errorf("地址变了不应启动宿主续接，实测 %d 代：%+v", len(runs), runs)
	}
	if calls := w.up.calls(); len(calls) != 1 {
		t.Errorf("不应有新的模型请求，实测 %d 次", len(calls))
	}
}

// TestV4DrillManagedProviderFailure：上游报错时引擎不重发同一次请求（单次尝试补丁，SC-502 的额外重发 0 次）。
//
// 判据是「每次执行尝试恰好打上游 1 次」。第 1 代在第 1 步拿到错误后不重发，如实报 failed；
// 002 允许的一次自动重试起第 2 代（continue 模式），它在自己的第 1 步拿到正常回复。
// 引擎若自行重发，第 1 代之内就会出现第 2 次上游请求。
// 429 经网关会被改写并下架该上游（见 tasks.md 的 T501「同一组注入经 TGW」），所以单独给落点：
// 按 002 的额度规则转 waiting_quota，不起第 2 代。
func TestV4DrillManagedProviderFailure(t *testing.T) {
	skipLegacyScheduler(t)
	cases := []struct {
		name   string
		step   scriptStep
		ending string // 任务的落点
		runs   int    // worker_runs 的行数
	}{
		{"503", scriptStep{Kind: "status", Code: 503, ECode: "server_error"}, "done", 2},
		{"断流", scriptStep{Kind: "text", Text: "写了一半", Abort: "before_usage"}, "done", 2},
		{"429", scriptStep{Kind: "status", Code: 429, ECode: "rate_limit_exceeded"}, "waiting_quota", 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			steps := map[int]scriptStep{1: c.step, 2: scriptStep{Kind: "text", Text: "第二次尝试成功，任务完成。"}}
			w := newManagedWorld(t, steps)
			id := w.submit(t, "会失败的任务")
			task, ok := w.waitTaskState(t, id, c.ending, 60*time.Second)
			if !ok {
				t.Fatalf("任务应在 60 秒内转 %s，实测 %s（%v）；宿主诊断：\n%s", c.ending, task.State, deref(task.FailureReason), w.g.log.String())
			}
			// 每次执行 1 次上游请求：失败的次数等于执行的代数。
			if calls := w.up.calls(); len(calls) != c.runs {
				t.Errorf("引擎不应重发：假上游应收到 %d 次请求（每次执行 1 次），实测 %d 次：%+v", c.runs, len(calls), calls)
			}
			facts := w.workerFacts(t, id)
			if len(facts.runs) != c.runs {
				t.Fatalf("worker_runs 应有 %d 行，实测 %+v", c.runs, facts.runs)
			}
			first := facts.runs[0]
			if first.EndStatus != "failed" || !first.Received || first.Settle != "concluded" {
				t.Errorf("第 1 代应收到 failed 的终帧并收尾：%+v", first)
			}
			if first.ExitCode == nil || *first.ExitCode != 3 {
				t.Errorf("failed 的退出码应是 3：%+v", first)
			}
			if c.ending == "waiting_quota" {
				// 额度判定只看网关调用记录：上游被下架后没有可用上游，不起第 2 代，也不算自动重试。
				if task.AutoRetry != 0 {
					t.Errorf("额度等待不应计自动重试，实测 %d", task.AutoRetry)
				}
				return
			}
			second := facts.runs[1]
			if second.Mode != "continue" || second.Generation != 2 || second.EndStatus != "completed" ||
				!second.Received || second.ExitCode == nil || *second.ExitCode != 0 || second.Settle != "concluded" {
				t.Errorf("自动重试应起第 2 代（continue 模式）并完成：%+v", second)
			}
			// SC-502「每次均能按执行编号找到调用，续接后使用新执行编号」：重试是新一代，执行编号是新的；
			// 两次模型调用各自归到所属的那一代（网关调用记录的 task_run_id）。
			if first.RunID == "" || second.RunID == "" || first.RunID == second.RunID {
				t.Errorf("第 2 代应使用新的执行编号：第 1 代 %q，第 2 代 %q", first.RunID, second.RunID)
			}
			byRun := map[string]int{}
			for _, c := range w.g.calls("") {
				if c.TaskRunID == nil || *c.TaskRunID == "" {
					t.Errorf("有一条调用记录没有执行编号：%+v", c)
					continue
				}
				byRun[*c.TaskRunID]++
			}
			if byRun[first.RunID] != 1 || byRun[second.RunID] != 1 || len(byRun) != 2 {
				t.Errorf("两代应各有 1 次调用归到自己的执行编号（%s、%s），实测 %v", first.RunID, second.RunID, byRun)
			}
			// 第 2 代不重发原指令：发的是续作提示，原提示词只作为剩余目标跟在后面。
			calls := w.up.calls()
			if n := len(calls); n >= 2 {
				if !strings.HasPrefix(calls[n-1].LastContent, "续作：上一回合已结束（failed）") {
					t.Errorf("第 2 代应发续作提示，实测第 %d 次请求的最后一条消息：%q", n, calls[n-1].LastContent)
				}
			}
			if task.AutoRetry != 1 {
				t.Errorf("应记下 1 次自动重试，实测 %d", task.AutoRetry)
			}
		})
	}
}

// TestV4DrillManagedToolRoundtrip：应用工具的一整圈（契约第 10 节），按 quickstart 第 3 节场景 1 走：真实宿主把
// 六个工具注册给模型；模型先读 inputs/a.txt（两行 A、B）与 inputs/b.txt（一行 A），TGW 按策略授权并执行，
// 结果回到后续的模型请求；拿到两份真实、成功的工具结果之后，模型才在预授权目录里新建必交的 reports/summary.md，
// 再回读一遍，最后报告完成。
//
// 断言（SC-502「两次推理之间有工具往返」；T506 的「冻结策略和基线，接入列表、搜索、读、写与回执」在正式进程上走通）：
//   - 提交带执行策略（读 inputs 与 reports、写与免批新建只限 reports、必交 reports/summary.md 为新建），预览拿到的摘要
//     就是冻结在绑定上的摘要；基线在启动之前冻结，必交文件当时不存在；
//   - 假上游的 5 次请求：第 1 次带六个工具；第 3 次（写）之前带回了恰好两条工具结果；第 4、5 次各自带回上一步的结果；
//   - reports/summary.md 真的写入、回读到的内容一致；两份输入的 SHA-256 不变；
//   - worker_events 有 baseline、4 条 decision、4 条 tool；待办 4 条都已消费；动作 4 条 confirmed（3 读 1 建）；
//   - 预扣 9 条（5 次模型请求 + 4 次工具调用），预算已用 5 / 4 / 0；网关的 5 条调用都归到这次执行。
func TestV4DrillManagedToolRoundtrip(t *testing.T) {
	skipLegacyScheduler(t)
	const aText, bText, report = "A\nB\n", "A\n", "A=2\nB=1\n"
	w := newManagedWorld(t, map[int]scriptStep{
		1: {Kind: "tool", Calls: []scriptedCall{{ID: "call-read-a", Name: "project__read",
			Args: map[string]any{"path": "inputs/a.txt"}}}},
		2: {Kind: "tool", Calls: []scriptedCall{{ID: "call-read-b", Name: "project__read",
			Args: map[string]any{"path": "inputs/b.txt"}}}},
		3: {Kind: "tool", Calls: []scriptedCall{{ID: "call-create", Name: "project__create",
			Args: map[string]any{"path": "reports/summary.md", "content": report}}}},
		4: {Kind: "tool", Calls: []scriptedCall{{ID: "call-readback", Name: "project__read",
			Args: map[string]any{"path": "reports/summary.md"}}}},
		5: {Kind: "text", Text: "已写入报告并回读，任务完成。"},
	})
	cwd := t.TempDir()
	for rel, content := range map[string]string{"inputs/a.txt": aText, "inputs/b.txt": bText} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(cwd, filepath.FromSlash(rel))), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cwd, filepath.FromSlash(rel)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	id := w.submitIn(t, cwd, "读 inputs 下的两份记录，把统计写到 reports/summary.md", map[string]any{
		"readRoots":  []string{"inputs", "reports"},
		"writeRoots": []string{"reports"}, "createRoots": []string{"reports"},
		"requiredFiles": []map[string]any{{"path": "reports/summary.md", "change": "create"}},
	})
	task, ok := w.waitTaskState(t, id, "done", 90*time.Second)
	if !ok {
		t.Fatalf("带工具往返的任务应在 90 秒内完成，实测 %s（%v）；宿主诊断：\n%s；事件：%q",
			task.State, deref(task.FailureReason), w.g.log.String(), w.workerFacts(t, id).events)
	}
	calls := w.up.waitCalls(t, 5, 10*time.Second)
	if len(calls) != 5 {
		t.Fatalf("假上游应收到 5 次模型请求（读、读、写、回读、完成），实测 %d 次：%+v", len(calls), calls)
	}
	for _, name := range appToolNames {
		if !containsString(calls[0].Tools, name) {
			t.Errorf("第 1 次请求的工具列表应含 %s，实测 %v", name, calls[0].Tools)
		}
	}
	// 写请求之前恰好带回两条工具结果；之后每次请求带回上一步的结果。
	if calls[2].ToolCalls != 2 || calls[2].LastToolID != "call-read-b" {
		t.Errorf("第 3 次（写）请求应带着前两次读取的结果：%+v", calls[2])
	}
	// 工具结果以 JSON 文本回到模型（换行在 JSON 里写成 \n）。
	if !strings.Contains(calls[1].LastContent, `A\\nB`) || !strings.Contains(calls[2].LastContent, `A\\n\"`) {
		t.Errorf("两份输入的真实内容应回到模型：第 2 次 %q，第 3 次 %q", calls[1].LastContent, calls[2].LastContent)
	}
	if calls[3].ToolCalls != 3 || calls[3].LastToolID != "call-create" {
		t.Errorf("第 4 次（回读）请求应带回写入的结果：%+v", calls[3])
	}
	if calls[4].ToolCalls != 4 || calls[4].LastToolID != "call-readback" || !strings.Contains(calls[4].LastContent, "A=2") {
		t.Errorf("第 5 次请求应带回回读到的报告内容：%+v", calls[4])
	}
	got, err := os.ReadFile(filepath.Join(cwd, "reports", "summary.md"))
	if err != nil || string(got) != report {
		t.Fatalf("reports/summary.md 应写入模型给的内容：%q（%v）", got, err)
	}
	for rel, want := range map[string]string{"inputs/a.txt": aText, "inputs/b.txt": bText} {
		b, err := os.ReadFile(filepath.Join(cwd, filepath.FromSlash(rel)))
		if err != nil || string(b) != want {
			t.Errorf("输入 %s 不应被改动：%q（%v）", rel, b, err)
		}
	}

	facts := w.workerFacts(t, id)
	if len(facts.runs) != 1 || facts.runs[0].EndStatus != "completed" || facts.runs[0].Settle != "concluded" {
		t.Fatalf("运行记录不对：%+v", facts.runs)
	}
	if facts.binding["policyDigest"] == "" || facts.binding["policyVersion"] != 1 || facts.binding["rootIdentity"] == "" {
		t.Errorf("绑定上应有冻结的策略摘要、策略版本与工作根身份：%+v", facts.binding)
	}
	var baseline struct {
		RootIdentity string `json:"rootIdentity"`
		Files        []struct {
			Path    string `json:"path"`
			Change  string `json:"change"`
			Existed bool   `json:"existed"`
		} `json:"files"`
	}
	if err := json.Unmarshal([]byte(facts.binding["baseline"].(string)), &baseline); err != nil || len(baseline.Files) != 1 ||
		baseline.Files[0].Path != "reports/summary.md" || baseline.Files[0].Change != "create" || baseline.Files[0].Existed ||
		baseline.RootIdentity != facts.binding["rootIdentity"] {
		t.Errorf("基线应在启动之前冻结必交文件（当时不存在）：%s（%v）", facts.binding["baseline"], err)
	}
	events := strings.Join(facts.events, "\n")
	for _, want := range []string{"baseline:冻结基线", "必交物 1 项", "decision:已授权（策略内）：project__read inputs/a.txt",
		"decision:已授权（策略内）：project__read inputs/b.txt", "decision:已授权（策略内）：project__create reports/summary.md",
		"decision:已授权（策略内）：project__read reports/summary.md", "tool:工具成功：project__read inputs/a.txt",
		"tool:工具成功：project__read inputs/b.txt", "tool:工具成功：project__create reports/summary.md",
		"tool:工具成功：project__read reports/summary.md"} {
		if !strings.Contains(events, want) {
			t.Errorf("事件里应含 %q，实测：\n%s", want, events)
		}
	}
	wantIx := []string{"project__read:approve_once:1", "project__read:approve_once:1",
		"project__create:approve_once:1", "project__read:approve_once:1"}
	if strings.Join(facts.interactions, ",") != strings.Join(wantIx, ",") {
		t.Errorf("待办应是四条已消费的授权：%v", facts.interactions)
	}
	wantActs := []string{"project__read:confirmed:", "project__read:confirmed:", "project__create:confirmed:create", "project__read:confirmed:"}
	if strings.Join(facts.actions, ",") != strings.Join(wantActs, ",") {
		t.Errorf("动作应是三次读成功与一次新建成功：%v", facts.actions)
	}
	kinds := map[string]int{}
	for _, r := range facts.reservations {
		kinds[r.Kind]++
		if !r.Allowed {
			t.Errorf("预扣不应被拒：%+v", r)
		}
		// 契约 9.2 的实测边界：带工具往返的多回合里模型请求的用途都是 inference；工具预扣的指纹带工具名。
		if r.Kind == "model" && (r.Purpose != "inference" || r.CostModel != 1) ||
			r.Kind == "tool" && !strings.HasPrefix(r.Purpose, "project__") {
			t.Errorf("预扣的用途或向量不对：%+v", r)
		}
	}
	if kinds["model"] != 5 || kinds["tool"] != 4 || len(facts.reservations) != 9 {
		t.Errorf("预扣应是 5 次模型请求与 4 次工具调用：%+v", facts.reservations)
	}
	used, _ := facts.binding["used"].([3]int)
	if used != [3]int{5, 4, 0} {
		t.Errorf("预算已用应是模型 5、工具 4：%+v", facts.binding)
	}
	if facts.runs[0].Reserved != 9 || facts.runs[0].Calls != 5 || facts.runs[0].Usage != "ok" {
		t.Errorf("对账应是预扣 9、调用 5、ok：%+v", facts.runs[0])
	}
	for _, c := range w.g.calls("") {
		if c.TaskRunID == nil || *c.TaskRunID != facts.runs[0].RunID {
			t.Errorf("网关的调用记录应归到这次执行：%+v", c)
		}
	}
	if n := w.countCalls(); n != 5 {
		t.Errorf("网关应记下 5 条调用，实测 %d", n)
	}
}

// TestV4DrillManagedWriteSuspendsWithoutPreAuth：没有预授权的写入挂起等人决定（契约 10.4、10.7）。
// 真实宿主收到 suspend 后持久化待办、发终帧 interrupted 并以 0 退出；任务转 paused、细因 approval，
// 文件没有落盘，也没有动作行。解除在 T507。
func TestV4DrillManagedWriteSuspendsWithoutPreAuth(t *testing.T) {
	skipLegacyScheduler(t)
	w := newManagedWorld(t, map[int]scriptStep{
		1: {Kind: "tool", Calls: []scriptedCall{{ID: "call-create", Name: "project__create",
			Args: map[string]any{"path": "out/x.txt", "content": "x"}}}},
	})
	cwd := t.TempDir()
	id := w.submitIn(t, cwd, "写一个文件", nil) // 默认策略：不预授权写入
	task, ok := w.waitTaskState(t, id, "paused", 60*time.Second)
	if !ok {
		t.Fatalf("没有预授权的写入应在 60 秒内转 paused，实测 %s（%v）；宿主诊断：\n%s；事件：%q",
			task.State, deref(task.FailureReason), w.g.log.String(), w.workerFacts(t, id).events)
	}
	facts := w.workerFacts(t, id)
	if len(facts.runs) != 1 || facts.runs[0].EndStatus != "interrupted" || facts.runs[0].Settle != "concluded" ||
		facts.runs[0].ExitCode == nil || *facts.runs[0].ExitCode != 0 {
		t.Fatalf("挂起的一代应收到终帧 interrupted、退出码 0：%+v", facts.runs)
	}
	if facts.binding["waitReason"] != "approval" {
		t.Errorf("应停在待批准：%+v", facts.binding)
	}
	if strings.Join(facts.interactions, ",") != "project__create:suspend:0" {
		t.Errorf("待办应是未消费的挂起：%v", facts.interactions)
	}
	if len(facts.actions) != 0 {
		t.Errorf("挂起的调用不应有动作行：%v", facts.actions)
	}
	if !strings.Contains(strings.Join(facts.events, "\n"), "decision:挂起等人决定：project__create out/x.txt") {
		t.Errorf("事件应写明挂起等人决定：%q", facts.events)
	}
	if _, err := os.Stat(filepath.Join(cwd, "out", "x.txt")); !os.IsNotExist(err) {
		t.Errorf("挂起的写入不应落盘：%v", err)
	}
	if calls := w.up.calls(); len(calls) != 1 {
		t.Errorf("挂起前只应有 1 次模型请求，实测 %d 次", len(calls))
	}
}

// TestV4DrillManagedToolHardDenied：可写范围之外的写入是硬拒绝（契约 10.4）。真实宿主把 deny 交还给引擎，
// 模型在下一轮如实说明后结束；文件没有落盘，动作行记 denied，工具预算不扣。
func TestV4DrillManagedToolHardDenied(t *testing.T) {
	skipLegacyScheduler(t)
	w := newManagedWorld(t, map[int]scriptStep{
		1: {Kind: "tool", Calls: []scriptedCall{{ID: "call-create", Name: "project__create",
			Args: map[string]any{"path": "other/x.txt", "content": "x"}}}},
		2: {Kind: "text", Text: "写入被拒绝，如实说明后结束。"},
	})
	cwd := t.TempDir()
	id := w.submitIn(t, cwd, "写到范围之外", map[string]any{"writeRoots": []string{"out"}})
	task, ok := w.waitTaskState(t, id, "done", 90*time.Second)
	if !ok {
		t.Fatalf("被拒绝的写入之后任务应完成，实测 %s（%v）；宿主诊断：\n%s；事件：%q",
			task.State, deref(task.FailureReason), w.g.log.String(), w.workerFacts(t, id).events)
	}
	calls := w.up.waitCalls(t, 2, 10*time.Second)
	if len(calls) != 2 || calls[1].ToolCalls != 1 || calls[1].LastToolID != "call-create" {
		t.Fatalf("第 2 次请求应带回被拒绝的工具结果：%+v", calls)
	}
	facts := w.workerFacts(t, id)
	if !strings.Contains(strings.Join(facts.events, "\n"), "decision:硬拒绝：project__create other/x.txt") {
		t.Errorf("事件应写明硬拒绝：%q", facts.events)
	}
	if strings.Join(facts.interactions, ",") != "project__create:deny:0" {
		t.Errorf("待办应是未消费的拒绝：%v", facts.interactions)
	}
	if strings.Join(facts.actions, ",") != "project__create:denied:create" {
		t.Errorf("动作应是未执行的拒绝：%v", facts.actions)
	}
	used, _ := facts.binding["used"].([3]int)
	if used != [3]int{2, 0, 0} {
		t.Errorf("硬拒绝不占工具预算：%+v", facts.binding)
	}
	if _, err := os.Stat(filepath.Join(cwd, "other", "x.txt")); !os.IsNotExist(err) {
		t.Errorf("硬拒绝的写入不应落盘：%v", err)
	}
}

// managedDebugScript 是调试检查演练的检查入口：工作目录里的 inputs/value.txt 含 value=ok 才以 0 退出。
const managedDebugScript = "@echo off\r\nif not \"%~1\"==\"\" if not exist \"%~1\" exit /b 5\r\nfindstr /C:\"value=ok\" inputs\\value.txt >nul 2>&1\r\nif errorlevel 1 exit /b 1\r\nexit /b 0\r\n"

func debugRepairSteps() map[int]scriptStep {
	const bad = "value=bad\n"
	sum := sha256.Sum256([]byte(bad))
	return map[int]scriptStep{
		1: {Kind: "tool", Calls: []scriptedCall{{ID: "call-create", Name: "project__create",
			Args: map[string]any{"path": "inputs/value.txt", "content": bad}}}},
		2: {Kind: "tool", Calls: []scriptedCall{{ID: "call-check-1", Name: "project__check",
			Args: map[string]any{"id": "content"}}}},
		3: {Kind: "tool", Calls: []scriptedCall{{ID: "call-fix", Name: "project__patch",
			Args: map[string]any{"path": "inputs/value.txt", "baseDigest": hex.EncodeToString(sum[:]), "oldText": "bad", "newText": "ok"}}}},
		4: {Kind: "tool", Calls: []scriptedCall{{ID: "call-check-2", Name: "project__check",
			Args: map[string]any{"id": "content"}}}},
		5: {Kind: "text", Text: "检查未通过后已修复，复测通过，任务完成。"},
	}
}

// configureManagedChecks 为调试和正式验收登记不同的检查入口，正式验收额外要求工作目录外的依赖。
func (w *managedWorld) configureManagedChecks(t *testing.T, cwd string, projectID int64) (cmd, ready string, execution map[string]any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(cwd, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "scripts", "check.cmd"), []byte(managedDebugScript), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd = os.Getenv("ComSpec")
	if cmd == "" {
		cmd = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	}
	preset := map[string]any{"id": "content", "name": "内容检查", "program": cmd, "args": []string{"/c", `scripts\check.cmd`},
		"timeoutSec": 60, "protectedPaths": []string{"scripts/check.cmd"}, "mutablePaths": []string{"inputs"}}
	// 只有正式检查要求外部依赖就绪。它的状态不改变交付目录或预设定义。
	ready = filepath.Join(t.TempDir(), "ready")
	formal := map[string]any{"id": "formal", "name": "独立验收", "program": cmd, "args": []string{"/c", `scripts\check.cmd`, ready}, "timeoutSec": 60, "protectedPaths": []string{"scripts/check.cmd"}, "mutablePaths": []string{"inputs"}}
	if r := w.g.api(http.MethodPut, fmt.Sprintf("/api/projects/%d/acceptance", projectID),
		map[string]any{"presets": []map[string]any{preset, formal}}, nil); r.status != http.StatusOK {
		t.Fatalf("PUT 验收配置失败：status=%d body=%s", r.status, r.body)
	}
	execution = map[string]any{
		"readRoots": []string{"inputs", "scripts"}, "writeRoots": []string{"inputs"},
		"createRoots": []string{"inputs"}, "modifyRoots": []string{"inputs"}, "debugCheckIds": []string{"content"},
		"requiredFiles": []model.RequiredFile{{Path: "inputs/value.txt", Change: model.ChangeCreate}},
	}
	return cmd, ready, execution
}

// TestV4DrillManagedDebugCheckRepairAndRetest：预授权调试检查在正式进程上的一整圈（契约第 11 节，T506a）。
// 真实宿主把第六个工具 project__check 注册给模型；模型先建 inputs/value.txt（value=bad），调用预先勾选的检查
// 预设；TGW 完成启动前核对（程序与固定文件未被替换、变化都在可变路径里并能归属到本轮的写回执），在独立副本上
// 运行真实的检查程序（cmd.exe 执行固定的 scripts/check.cmd），以非零退出得到 check_failed；模型修好后再测一次
// 通过，前面的失败由最终版本上的复测通过消解，任务记成功。
//
// 断言：
//   - 预览逐项回显这一项检查（程序、固定文件、可变路径）并提示以 TGW 当前用户权限运行；
//   - 假上游的 5 次请求：第 1 次带六个工具；第 3 次带回 check_failed 的结果，第 5 次带回通过的结果；
//   - 两次检查各在独立副本上执行：固定文件 scripts/check.cmd 没有被改动，inputs/value.txt 是模型修好的内容；
//   - 待办 4 条都已消费；动作 4 条 confirmed（新建、检查失败、修改、检查通过），失败那条由复测通过消解；
//   - 事件里两次检查的决定都是已授权，工具事件的引用带 checkId；
//   - 预扣 9 条（5 次模型请求 + 2 次读写调用 + 2 条调试检查），预算已用 5 / 4 / 2（两条调试各同时扣工具与调试）。
func TestV4DrillManagedDebugCheckRepairAndRetest(t *testing.T) {
	skipLegacyScheduler(t)
	if runtime.GOOS != "windows" {
		t.Skip("检查程序是 cmd.exe 与批处理脚本，只在 Windows 上运行")
	}
	const fixed = "value=ok\n"
	w := newManagedWorld(t, debugRepairSteps())
	cwd := t.TempDir()
	var proj struct {
		ID int64 `json:"id"`
	}
	if r := w.g.api(http.MethodPost, "/api/projects", map[string]any{"name": "调试检查项目", "cwd": cwd}, &proj); r.status >= 300 || proj.ID == 0 {
		t.Fatalf("POST /api/projects 失败：status=%d body=%s", r.status, r.body)
	}
	cmd, ready, execution := w.configureManagedChecks(t, cwd, proj.ID)
	// 预览逐项展示这一项检查（契约 11.2）。
	var preview struct {
		DebugChecks []struct {
			ID        string   `json:"id"`
			Program   string   `json:"program"`
			Protected []string `json:"protected"`
			Mutable   []string `json:"mutable"`
		} `json:"debugChecks"`
		Warnings []string `json:"warnings"`
	}
	req := map[string]any{"agentId": w.agent, "cwd": cwd, "prompt": "把输入改成能通过检查", "noSpec": true,
		"projectId": proj.ID, "execution": execution}
	if r := w.g.api(http.MethodPost, "/api/tasks/preview", req, &preview); r.status != http.StatusOK || len(preview.DebugChecks) != 1 {
		t.Fatalf("预览应回显一项调试检查：status=%d body=%s", r.status, r.body)
	}
	shown := preview.DebugChecks[0]
	if shown.ID != "content" || !strings.EqualFold(shown.Program, cmd) || len(shown.Protected) != 1 ||
		shown.Protected[0] != "scripts/check.cmd" || len(shown.Mutable) != 1 || shown.Mutable[0] != "inputs" {
		t.Errorf("预览回显的调试检查不对：%+v", shown)
	}
	warned := false
	for _, s := range preview.Warnings {
		if s == "检查以 TGW 当前用户权限运行；可变路径里的项目代码即使由模型生成也会在检查时执行" {
			warned = true
		}
	}
	if !warned {
		t.Errorf("预览应提示调试检查的信任边界：%v", preview.Warnings)
	}

	plan := &model.AcceptancePlan{Mode: "both", CheckIDs: []string{"formal"}, Criteria: []string{"核对输入内容"}}
	id := w.submitPlan(t, cwd, proj.ID, "把输入改成能通过检查", execution, plan)
	task, ok := w.waitTaskState(t, id, "done", 150*time.Second)
	if !ok {
		t.Fatalf("带调试检查的任务应在 150 秒内完成，实测 %s（%v）；宿主诊断：\n%s；事件：%q",
			task.State, deref(task.FailureReason), w.g.log.String(), w.workerFacts(t, id).events)
	}
	calls := w.up.waitCalls(t, 5, 10*time.Second)
	if len(calls) != 5 {
		t.Fatalf("假上游应收到 5 次模型请求（新建、检查、修复、复测、完成），实测 %d 次：%+v", len(calls), calls)
	}
	for _, name := range appToolNames {
		if !containsString(calls[0].Tools, name) {
			t.Errorf("第 1 次请求的工具列表应含 %s，实测 %v", name, calls[0].Tools)
		}
	}
	if calls[2].ToolCalls != 2 || calls[2].LastToolID != "call-check-1" || !strings.Contains(calls[2].LastContent, "check_failed") {
		t.Errorf("第 3 次（修复）请求应带回未通过的检查结果：%+v", calls[2])
	}
	// 上游只留最后一条消息的前 400 字节：工具结果的 summary 在其中，data 里的 status 被截掉了。
	if calls[4].ToolCalls != 4 || calls[4].LastToolID != "call-check-2" || !strings.Contains(calls[4].LastContent, "调试检查通过") {
		t.Errorf("第 5 次请求应带回通过的复测结果：%+v", calls[4])
	}
	// 检查在独立副本上执行：固定文件没有被改动，输入是模型修好的内容。
	if b, err := os.ReadFile(filepath.Join(cwd, "scripts", "check.cmd")); err != nil || string(b) != managedDebugScript {
		t.Errorf("固定文件 scripts/check.cmd 不应被改动：%q（%v）", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(cwd, "inputs", "value.txt")); err != nil || string(b) != fixed {
		t.Errorf("inputs/value.txt 应是修好的内容：%q（%v）", b, err)
	}

	facts := w.workerFacts(t, id)
	if len(facts.runs) != 1 || facts.runs[0].EndStatus != "completed" || facts.runs[0].Settle != "concluded" {
		t.Fatalf("运行记录不对：%+v", facts.runs)
	}
	wantIx := []string{"project__create:approve_once:1", "project__check:approve_once:1",
		"project__patch:approve_once:1", "project__check:approve_once:1"}
	if strings.Join(facts.interactions, ",") != strings.Join(wantIx, ",") {
		t.Errorf("待办应是四条已消费的授权：%v", facts.interactions)
	}
	wantActs := []string{"project__create:confirmed:create", "project__check:confirmed:", "project__patch:confirmed:modify",
		"project__check:confirmed:"}
	if strings.Join(facts.actions, ",") != strings.Join(wantActs, ",") {
		t.Errorf("动作应是新建、检查未通过、修改、检查通过：%v", facts.actions)
	}
	events := strings.Join(facts.events, "\n")
	for _, want := range []string{"decision:已授权（策略内）：project__check content",
		"tool:工具未成功：project__check content（check_failed", "tool:工具成功：project__check content"} {
		if !strings.Contains(events, want) {
			t.Errorf("事件里应含 %q，实测：\n%s", want, events)
		}
	}
	db := w.openDB(t)
	ctx := t.Context()
	var resultCodes, resolvedBy [2]string
	rows, err := db.QueryContext(ctx, `SELECT result_code, resolved_by FROM worker_actions WHERE task_id = ? AND tool = 'project__check' ORDER BY rowid`, id)
	if err != nil {
		t.Fatal(err)
	}
	i := 0
	for rows.Next() {
		if i >= 2 {
			rows.Close()
			t.Fatalf("只应有两条检查动作：%v", facts.actions)
		}
		if err := rows.Scan(&resultCodes[i], &resolvedBy[i]); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		i++
	}
	rows.Close()
	if i != 2 || resultCodes[0] != "check_failed" || resultCodes[1] != "ok" || resolvedBy[0] == "" || resolvedBy[1] != "" {
		t.Errorf("第一次检查应是 check_failed 并由复测通过消解，第二次是 ok：结果 %v、消解 %v", resultCodes, resolvedBy)
	}
	var withCheckID int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM worker_events WHERE task_id = ? AND kind = 'tool'
		AND refs LIKE '%"checkId":"content"%'`, id).Scan(&withCheckID); err != nil || withCheckID != 2 {
		t.Errorf("两次检查的工具事件引用都应带 checkId：count=%d err=%v", withCheckID, err)
	}
	var frozen string
	if err := db.QueryRowContext(ctx, `SELECT debug_checks FROM worker_bindings WHERE task_id = ?`, id).Scan(&frozen); err != nil ||
		!strings.Contains(frozen, `"id":"content"`) || !strings.Contains(frozen, `"path":"scripts/check.cmd"`) {
		t.Errorf("绑定上应冻结调试清单（程序、固定文件、快照）：%q（%v）", frozen, err)
	}
	kinds := map[string]int{}
	for _, r := range facts.reservations {
		kinds[r.Kind]++
		if !r.Allowed {
			t.Errorf("预扣不应被拒：%+v", r)
		}
	}
	if kinds["model"] != 5 || kinds["tool"] != 2 || kinds["debug"] != 2 || len(facts.reservations) != 9 {
		t.Errorf("预扣应是 5 次模型请求、2 次读写调用与 2 条调试检查：%+v", facts.reservations)
	}
	used, _ := facts.binding["used"].([3]int)
	if used != [3]int{5, 4, 2} {
		t.Errorf("预算已用应是模型 5、工具 4、调试 2：%+v", facts.binding)
	}
	if facts.runs[0].Reserved != 9 || facts.runs[0].Calls != 5 || facts.runs[0].Usage != "ok" {
		t.Errorf("对账应是预扣 9、调用 5、ok：%+v", facts.runs[0])
	}
	// 调试复测已通过，正式检查仍须独立执行并如实记录缺少的依赖。
	failed := w.waitAcceptance(t, id, "failed")
	if len(failed.Results) != 1 || failed.Results[0].ID != "formal" || failed.Results[0].ExitCode == nil || *failed.Results[0].ExitCode != 5 {
		t.Fatalf("未记录正式检查失败 %+v", failed)
	}
	if err := os.WriteFile(ready, []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	w.acceptanceAction(t, id, failed, "rerun", "ready", 200)
	// 人工退回后只能对同一交付重跑，不能多启动一代。
	a := w.waitAcceptance(t, id, "reviewing")
	if a.Round != failed.Round || a.Digest != failed.Digest || a.RunID != failed.RunID || a.Version != failed.Version+2 || a.ExecutionRound != 1 || a.DeliverySource != "engine" || len(a.Results) != 1 || a.Results[0].Status != "passed" || a.Results[0].Version == "" || a.Digest == "" {
		t.Fatalf("未独立验收 %+v", a)
	}
	w.acceptanceAction(t, id, a, "reject", "reject", 200)
	rejected := w.waitAcceptance(t, id, "rejected")
	path := filepath.Join(cwd, "inputs", "value.txt")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	w.acceptanceAction(t, id, rejected, "rerun", "stale", 409)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	w.acceptanceAction(t, id, rejected, "rerun", "same", 200)
	w.acceptanceAction(t, id, rejected, "rerun", "same", 200)
	checked := w.waitAcceptance(t, id, "reviewing")
	if checked.Version != rejected.Version+2 || checked.Round != a.Round || checked.RunID != a.RunID || checked.Digest != a.Digest || len(checked.Results) != 1 || checked.Results[0].Status != "passed" || checked.Results[0].Version != a.Results[0].Version || len(w.up.calls()) != 5 || len(w.workerFacts(t, id).runs) != 1 {
		t.Fatalf("仅重跑改变执行或版本 %+v", checked)
	}
}

// appToolNames 是注册的应用工具的模型侧名字：T506 的五个读写工具（契约 10.1）与 T506a 的调试检查（契约 11.3）。
var appToolNames = []string{"project__list", "project__search", "project__read", "project__create", "project__patch", "project__check"}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func (w *managedWorld) countCalls() int { return len(w.g.calls("")) }

func hasPrefix(s, prefix string) bool { return len(s) >= len(prefix) && s[:len(prefix)] == prefix }

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
