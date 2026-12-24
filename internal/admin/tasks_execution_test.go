package admin

// 受管任务的提交接口（006 contracts/execution.md 10.7、10.12）：预览回显解析后的策略与摘要、
// 提交时的摘要核对、详情里的 execution。用真实的存储与调度器，不起宿主进程。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
