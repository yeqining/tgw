package admin

// 受管任务的提交接口（006 contracts/execution.md 10.7、10.12）：预览回显解析后的策略与摘要、
// 提交时的摘要核对、详情里的 execution。用真实的存储与调度器，不起宿主进程。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
	"tgw/internal/scheduler"
	"tgw/internal/store"
	"tgw/internal/taskexec"
)

// TestTaskPreviewSubmitAndExecutionView：预览只读、回显规范策略与摘要；带预授权目录的提交必须回送摘要；
// 详情回显冻结的策略、摘要、版本与预算。
func TestTaskPreviewSubmitAndExecutionView(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC))
	st, err := store.Open(ctx, dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	g, err := st.CreateGroup(ctx, store.GroupInput{ModelName: "ow-model"})
	if err != nil {
		t.Fatal(err)
	}
	ag, err := st.CreateAgent(ctx, store.AgentInput{Kind: model.KindOpenWorker, Name: "ow", ExePath: "host.exe", Version: "0.1.0-test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.EnableAgent(ctx, ag.ID, store.EnableAgentInput{
		AckUnattended: true, MainGroupID: g.ID, BaseURL: "http://127.0.0.1:8787",
	}); err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateAgent(ctx, store.AgentInput{Kind: model.KindClaudeCode, Name: "cc", ExePath: "claude.exe"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.EnableAgent(ctx, other.ID, store.EnableAgentInput{
		AckUnattended: true, MainGroupID: g.ID, BaseURL: "http://127.0.0.1:8787",
	}); err != nil {
		t.Fatal(err)
	}
	sched := scheduler.New(scheduler.Options{
		Store: st, Clock: clock, DataDir: dir, BaseURL: "http://127.0.0.1:8787",
		StartPipe: func(context.Context, taskexec.PipeSpec) (taskexec.PipeProcess, error) {
			return nil, fmt.Errorf("测试不启动宿主")
		},
	})
	sched.Start()
	t.Cleanup(func() { _ = sched.Close() })
	a := &API{Store: st, Clock: clock, Snap: &model.Holder{}, Scheduler: sched}
	wd := t.TempDir()

	post := func(h func(http.ResponseWriter, *http.Request), path, body string) (int, map[string]any) {
		t.Helper()
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s 的响应不是 JSON：%s", path, rec.Body.String())
		}
		return rec.Code, out
	}
	errCode := func(out map[string]any) string {
		e, _ := out["error"].(map[string]any)
		code, _ := e["code"].(string)
		return code
	}
	execution := `,"execution":{"writeRoots":["out"],"createRoots":["out"]}`
	base := fmt.Sprintf(`{"cwd":%q,"prompt":"写一份报告","noSpec":true`, wd)

	// 预览：只读，回显解析后的 agent、规范策略、默认预算、摘要与提示。
	code, out := post(a.previewTask, "/api/tasks/preview", base+`,"agentId":`+fmt.Sprint(ag.ID)+execution+`}`)
	if code != http.StatusOK {
		t.Fatalf("预览应回 200：%d %v", code, out)
	}
	if out["source"] != "api" || out["agentId"] != float64(ag.ID) {
		t.Errorf("预览应回显 agent 与来源：%v", out)
	}
	if b, _ := json.Marshal(out["budget"]); string(b) != `{"debug":3,"model":32,"tool":64}` {
		t.Errorf("预览的默认预算不对：%s", b)
	}
	ex, _ := out["execution"].(map[string]any)
	if ex == nil || len(ex["writeRoots"].([]any)) != 1 || len(ex["createRoots"].([]any)) != 1 ||
		len(ex["readRoots"].([]any)) != 1 || ex["readRoots"].([]any)[0] != "." {
		t.Errorf("预览回显的策略不对：%v", out["execution"])
	}
	digest, _ := out["policyDigest"].(string)
	if !strings.HasPrefix(digest, "sha256:") || len(digest) != 71 {
		t.Errorf("预览的策略摘要不对：%q", digest)
	}
	if w, _ := out["warnings"].([]any); len(w) == 0 {
		t.Errorf("未预授权修改应有提示：%v", out["warnings"])
	}
	if tasks, _, err := st.ListTasks(ctx, store.TaskFilter{}); err != nil || len(tasks) != 0 {
		t.Errorf("预览不写任何东西：%d 条任务（%v）", len(tasks), err)
	}
	// 非受管 agent：execution 是 null，没有摘要。
	code, out = post(a.previewTask, "/api/tasks/preview", base+`,"agentId":`+fmt.Sprint(other.ID)+`}`)
	if code != http.StatusOK || out["execution"] != nil || out["policyDigest"] != "" {
		t.Errorf("非受管 agent 的预览不应带策略：%d %v", code, out)
	}
	// 非受管 agent 带 execution：422 execution_not_supported。
	code, out = post(a.previewTask, "/api/tasks/preview", base+`,"agentId":`+fmt.Sprint(other.ID)+execution+`}`)
	if code != http.StatusUnprocessableEntity || errCode(out) != "execution_not_supported" {
		t.Errorf("非受管 agent 带 execution 应是 422 execution_not_supported：%d %v", code, out)
	}
	// 不合法的策略：422 execution_invalid。
	code, out = post(a.previewTask, "/api/tasks/preview", base+`,"agentId":`+fmt.Sprint(ag.ID)+
		`,"execution":{"createRoots":["."]}}`)
	if code != http.StatusUnprocessableEntity || errCode(out) != "execution_invalid" {
		t.Errorf("不合法的策略应是 422 execution_invalid：%d %v", code, out)
	}

	// 提交：带预授权目录而不回送摘要 → 422；摘要不符 → 409；回送预览的摘要 → 202。
	submit := base + `,"agentId":` + fmt.Sprint(ag.ID) + execution
	code, out = post(a.createTask, "/api/tasks", submit+`}`)
	if code != http.StatusUnprocessableEntity || errCode(out) != "policy_digest_required" {
		t.Errorf("不回送摘要应是 422 policy_digest_required：%d %v", code, out)
	}
	code, out = post(a.createTask, "/api/tasks", submit+`,"policyDigest":"sha256:`+strings.Repeat("0", 64)+`"}`)
	if code != http.StatusConflict || errCode(out) != "policy_digest_mismatch" {
		t.Errorf("摘要不符应是 409 policy_digest_mismatch：%d %v", code, out)
	}
	code, out = post(a.createTask, "/api/tasks", submit+`,"policyDigest":`+fmt.Sprintf("%q", digest)+`}`)
	if code != http.StatusAccepted {
		t.Fatalf("回送正确摘要应受理（202）：%d %v", code, out)
	}
	id := int64(out["id"].(float64))

	// 详情：execution 回显冻结的策略、摘要、版本、预算与基线（基线在启动之前冻结，这里没有宿主，未冻结）。
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/tasks/%d", id), nil)
	req.SetPathValue("id", fmt.Sprint(id))
	a.getTask(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("详情应回 200：%d %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Execution *struct {
			Round        int                                   `json:"round"`
			Policy       *model.ExecutionPolicy                `json:"policy"`
			PolicyDigest string                                `json:"policyDigest"`
			Version      int                                   `json:"version"`
			Budget       struct{ Limit, Used model.BudgetVec } `json:"budget"`
			Baseline     json.RawMessage                       `json:"baseline"`
		} `json:"execution"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("详情不是 JSON：%s", rec.Body.String())
	}
	ev := detail.Execution
	if ev == nil || ev.Round != 1 || ev.Version != 1 || ev.PolicyDigest != digest || ev.Policy == nil ||
		len(ev.Policy.CreateRoots) != 1 || ev.Policy.CreateRoots[0] != "out" || len(ev.Policy.WriteRoots) != 1 ||
		ev.Policy.WriteRoots[0] != "out" {
		t.Fatalf("详情回显的 execution 不对：%s", rec.Body.String())
	}
	if string(ev.Baseline) != "null" {
		t.Errorf("没有冻结基线时 baseline 应是 null：%s", ev.Baseline)
	}
	// 非受管任务没有 execution。
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/tasks/999999", nil)
	req.SetPathValue("id", "999999")
	a.getTask(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("不存在的任务应回 404：%d", rec.Code)
	}
}

// TestTaskPreviewShowsDebugChecks：预览回显每一项预授权的调试检查（程序、参数、超时、固定文件与可变路径）
// 并给出「以 TGW 当前用户权限运行」的提示；没有调试授权时是空数组；不合法的调试授权是 422（契约 11.2）。
func TestTaskPreviewShowsDebugChecks(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC))
	st, err := store.Open(ctx, dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	g, err := st.CreateGroup(ctx, store.GroupInput{ModelName: "ow-model"})
	if err != nil {
		t.Fatal(err)
	}
	ag, err := st.CreateAgent(ctx, store.AgentInput{Kind: model.KindOpenWorker, Name: "ow", ExePath: "host.exe", Version: "0.1.0-test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.EnableAgent(ctx, ag.ID, store.EnableAgentInput{
		AckUnattended: true, MainGroupID: g.ID, BaseURL: "http://127.0.0.1:8787",
	}); err != nil {
		t.Fatal(err)
	}
	sched := scheduler.New(scheduler.Options{
		Store: st, Clock: clock, DataDir: dir, BaseURL: "http://127.0.0.1:8787",
		StartPipe: func(context.Context, taskexec.PipeSpec) (taskexec.PipeProcess, error) {
			return nil, fmt.Errorf("测试不启动宿主")
		},
	})
	sched.Start()
	t.Cleanup(func() { _ = sched.Close() })
	a := &API{Store: st, Clock: clock, Snap: &model.Holder{}, Scheduler: sched}
	wd := t.TempDir()
	if err := os.MkdirAll(filepath.Join(wd, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wd, "scripts", "check.cmd"), []byte("@echo off\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	proj, err := st.CreateProject(ctx, store.ProjectInput{Name: "调试项目", Cwd: wd})
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exe, _ = filepath.Abs(exe)
	preset := model.CheckPreset{ID: "unit", Name: "内容检查", Program: exe, Args: []string{"-test.run=^TestNothing$"},
		ProtectedPaths: []string{"scripts/check.cmd"}, MutablePaths: []string{"inputs"}}
	if _, err := st.PutAcceptanceConfig(ctx, proj.ID, model.AcceptanceConfig{Presets: []model.CheckPreset{preset}}); err != nil {
		t.Fatal(err)
	}

	post := func(body string) (int, map[string]any) {
		t.Helper()
		rec := httptest.NewRecorder()
		a.previewTask(rec, httptest.NewRequest(http.MethodPost, "/api/tasks/preview", strings.NewReader(body)))
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("预览的响应不是 JSON：%s", rec.Body.String())
		}
		return rec.Code, out
	}
	policy := `,"execution":{"readRoots":["inputs","scripts"],"writeRoots":["inputs"],"createRoots":["inputs"],"debugCheckIds":%s}`
	base := fmt.Sprintf(`{"cwd":%q,"prompt":"带调试检查","noSpec":true,"agentId":%d,"projectId":%d`, wd, ag.ID, proj.ID)

	// 预授权一项：逐项展示程序、参数、超时（缺省 300 秒）、固定文件与可变路径。
	code, out := post(base + fmt.Sprintf(policy, `["unit"]`) + `}`)
	if code != http.StatusOK {
		t.Fatalf("预览应回 200：%d %v", code, out)
	}
	list, _ := out["debugChecks"].([]any)
	if len(list) != 1 {
		t.Fatalf("预览应回显一项调试检查：%v", out["debugChecks"])
	}
	c, _ := list[0].(map[string]any)
	if c["id"] != "unit" || c["name"] != "内容检查" || c["program"] != exe || len(c["programDigest"].(string)) != 64 ||
		len(c["definitionDigest"].(string)) != 64 || c["timeoutSec"] != float64(300) || c["report"] != "" ||
		len(c["args"].([]any)) != 1 || len(c["protected"].([]any)) != 1 || c["protected"].([]any)[0] != "scripts/check.cmd" ||
		len(c["mutable"].([]any)) != 1 || c["mutable"].([]any)[0] != "inputs" {
		t.Errorf("回显的调试检查不对：%v", c)
	}
	warned := false
	for _, w := range out["warnings"].([]any) {
		if s, _ := w.(string); s == "检查以 TGW 当前用户权限运行；可变路径里的项目代码即使由模型生成也会在检查时执行" {
			warned = true
		}
	}
	if !warned {
		t.Errorf("预览应提示调试检查的信任边界：%v", out["warnings"])
	}
	if tasks, _, err := st.ListTasks(ctx, store.TaskFilter{}); err != nil || len(tasks) != 0 {
		t.Errorf("预览不写任何东西：%d 条任务（%v）", len(tasks), err)
	}
	// 正式验收的检查带可变路径：预览给出同样的风险提示（契约 11.5）。
	code, out = post(base + `,"acceptance":{"mode":"auto","checkIds":["unit"]}` + fmt.Sprintf(policy, `[]`) + `}`)
	if code != http.StatusOK {
		t.Fatalf("带验收计划的预览应回 200：%d %v", code, out)
	}
	acceptanceWarned := false
	for _, w := range out["warnings"].([]any) {
		if s, _ := w.(string); s == "验收检查 unit 的可变路径（inputs）里的项目代码会在验收时以 TGW 当前用户权限执行" {
			acceptanceWarned = true
		}
	}
	if !acceptanceWarned {
		t.Errorf("验收计划含带可变路径的预设时应提示风险：%v", out["warnings"])
	}
	// 没有调试授权：空数组，没有那条提示。
	code, out = post(base + fmt.Sprintf(policy, `[]`) + `}`)
	if code != http.StatusOK || len(out["debugChecks"].([]any)) != 0 {
		t.Errorf("没有调试授权时应是空数组：%d %v", code, out["debugChecks"])
	}
	// 不合法：编号不存在；没有项目。
	if code, out = post(base + fmt.Sprintf(policy, `["lint"]`) + `}`); code != http.StatusUnprocessableEntity {
		t.Errorf("不存在的预设应是 422：%d %v", code, out)
	}
	noProject := fmt.Sprintf(`{"cwd":%q,"prompt":"带调试检查","noSpec":true,"agentId":%d`, wd, ag.ID)
	if code, out = post(noProject + fmt.Sprintf(policy, `["unit"]`) + `}`); code != http.StatusUnprocessableEntity {
		t.Errorf("没有项目的调试检查应是 422：%d %v", code, out)
	}
}
