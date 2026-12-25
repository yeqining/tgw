package admin

// T510 的看板接口用例：待我处理筛选、跨轮事件参数与游标、显式清除会话。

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
	"tgw/internal/workspace"
)

func newT510API(t *testing.T) (*API, *store.Store, *model.Fake, string, int64) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC))
	st, err := store.Open(ctx, dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ag, err := st.CreateAgent(ctx, store.AgentInput{Kind: model.KindOpenWorker, Name: "ow", ExePath: "host.exe", Version: "0.1.0-test"})
	if err != nil {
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
	a := &API{Store: st, Clock: clock, Snap: &model.Holder{}, Scheduler: sched, hub: newHub()}
	return a, st, clock, dir, ag.ID
}

func t510SubmitManaged(t *testing.T, a *API, agentID int64) *model.Task {
	t.Helper()
	ctx := context.Background()
	wd := t.TempDir()
	task, err := a.Store.CreateTask(ctx, &store.TaskInput{
		Cwd: wd, AgentID: &agentID, UserPrompt: "看板 T510", FullPrompt: "看板 T510", NoSpec: true,
		Execution: &model.ExecutionPolicy{ReadRoots: []string{"."}, WriteRoots: []string{"."}, CreateRoots: []string{}, ModifyRoots: []string{}, RequiredFiles: []model.RequiredFile{}, DebugCheckIDs: []string{}},
	})
	if err != nil {
		t.Fatalf("建受管任务失败：%v", err)
	}
	return task
}

func TestTaskListNeedsActionFilter(t *testing.T) {
	a, st, _, _, agentID := newT510API(t)
	ctx := context.Background()
	t1 := t510SubmitManaged(t, a, agentID)
	t2 := t510SubmitManaged(t, a, agentID)
	for _, id := range []int64{t1.ID, t2.ID} {
		if _, err := st.TransitionTx(ctx, nil, id, model.TaskPaused, "手动暂停", model.SourceUser); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetWorkerWaitTx(ctx, nil, t1.ID, nil, model.WaitApproval); err != nil {
		t.Fatal(err)
	}
	get := func(query string) (int, []map[string]any, float64) {
		t.Helper()
		rec := httptest.NewRecorder()
		a.listTasks(rec, httptest.NewRequest(http.MethodGet, "/api/tasks?"+query, nil))
		var out struct {
			Items []map[string]any `json:"items"`
			Total float64          `json:"total"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("列表不是 JSON：%s", rec.Body.String())
		}
		return rec.Code, out.Items, out.Total
	}
	code, items, total := get("needsAction=true")
	if code != 200 || total != 1 || len(items) != 1 || int64(items[0]["id"].(float64)) != t1.ID {
		t.Fatalf("needsAction=true 应只返回待批准的任务：%d total=%v items=%v", code, total, items)
	}
	if items[0]["needsAction"] != true || items[0]["waitReason"] != "approval" {
		t.Errorf("列表项应带 needsAction 与 waitReason：%v", items[0])
	}
	code, items, total = get("waitReason=approval&waitReason=reconcile")
	if code != 200 || total != 1 || len(items) != 1 || int64(items[0]["id"].(float64)) != t1.ID {
		t.Fatalf("waitReason 并集不对：%d total=%v", code, total)
	}
	if code, _, total = get("needsAction=true&waitReason=question"); code != 200 || total != 0 {
		t.Fatalf("waitReason=question 应为空：%d total=%v", code, total)
	}
	if code, items, total = get(""); code != 200 || total != 2 || len(items) != 2 {
		t.Fatalf("不带筛选应返回全部两个任务：%d total=%v", code, total)
	}
	for _, it := range items {
		if int64(it["id"].(float64)) == t2.ID && it["needsAction"] == true {
			t.Errorf("普通暂停不应标 needsAction：%v", it)
		}
	}
}

func TestExecutionEventsEndpoint(t *testing.T) {
	a, st, clock, _, agentID := newT510API(t)
	ctx := context.Background()
	task := t510SubmitManaged(t, a, agentID)
	for i := 1; i <= 3; i++ {
		if _, err := st.AppendWorkerEventTx(ctx, nil, &model.WorkerEvent{
			TaskID: task.ID, Kind: model.WorkerEventProgress, Summary: fmt.Sprintf("进度 %d", i), At: clock.Now() + int64(i),
		}); err != nil {
			t.Fatal(err)
		}
	}
	get := func(id, query string) (int, map[string]any) {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/tasks/"+id+"/execution/events"+query, nil)
		req.SetPathValue("id", id)
		a.executionEvents(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	code, out := get(fmt.Sprint(task.ID), "?after=0&limit=2")
	if code != 200 {
		t.Fatalf("事件页应回 200：%d %v", code, out)
	}
	items := out["items"].([]any)
	if len(items) != 2 || out["nextAfter"].(float64) != 2 || out["hasMore"] != true {
		t.Fatalf("分页不对：%v", out)
	}
	if code, out = get(fmt.Sprint(task.ID), "?after=2&limit=10"); code != 200 || len(out["items"].([]any)) != 1 || out["nextAfter"].(float64) != 3 || out["hasMore"] != false {
		t.Fatalf("第二页不对：%d %v", code, out)
	}
	if code, out = get(fmt.Sprint(task.ID), "?after=3"); code != 200 || len(out["items"].([]any)) != 0 || out["nextAfter"].(float64) != 3 {
		t.Fatalf("空页不对：%d %v", code, out)
	}
	for _, q := range []string{"?after=-1", "?after=x", "?limit=0", "?limit=501", "?limit=x"} {
		if code, out = get(fmt.Sprint(task.ID), q); code != http.StatusUnprocessableEntity {
			t.Errorf("%s 应是 422：%d %v", q, code, out)
		}
	}
	if code, out = get(fmt.Sprint(task.ID), "?after=4"); code != http.StatusConflict {
		t.Errorf("after 超过 lastSeq 应是 409：%d %v", code, out)
	}
	if code, _ = get("999999", ""); code != http.StatusNotFound {
		t.Errorf("不存在的任务应 404：%d", code)
	}
	// 非受管任务没有受管记录：404。
	other, err := st.CreateAgent(ctx, store.AgentInput{Kind: model.KindClaudeCode, Name: "cc", ExePath: "claude.exe"})
	if err != nil {
		t.Fatal(err)
	}
	wd := t.TempDir()
	plain, err := st.CreateTask(ctx, &store.TaskInput{Cwd: wd, AgentID: &other.ID, UserPrompt: "普通", FullPrompt: "普通", NoSpec: true})
	if err != nil {
		t.Fatal(err)
	}
	if code, _ = get(fmt.Sprint(plain.ID), ""); code != http.StatusNotFound {
		t.Errorf("非受管任务应 404：%d", code)
	}
}

func TestExecutionSessionClearEndpoint(t *testing.T) {
	a, st, _, dir, agentID := newT510API(t)
	ctx := context.Background()
	task := t510SubmitManaged(t, a, agentID)
	has := true
	sid := "sess-admin"
	scope := fmt.Sprintf("task-%d", task.ID)
	if _, err := st.UpdateWorkerBindingTx(ctx, nil, task.ID, 1, store.WorkerBindingPatch{
		AgentID: &agentID, ScopeID: &scope, SessionID: &sid, HasSession: &has,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.WorkerTaskTx(ctx, nil, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `UPDATE tasks SET state = 'done' WHERE id = ?`, task.ID); err != nil {
		t.Fatal(err)
	}
	scopeDir := filepath.Join(dir, "agents", "openworker", fmt.Sprint(agentID), scope)
	if err := os.MkdirAll(scopeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	snap, err := a.Scheduler.ExecutionSnapshot(ctx, task.ID)
	if err != nil || snap == nil || snap.Session == nil || !snap.Session.CanClear {
		t.Fatalf("快照应显示可清除：%+v %v", snap, err)
	}
	del := func(body string) (int, map[string]any) {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/tasks/%d/execution/session", task.ID), strings.NewReader(body))
		req.SetPathValue("id", fmt.Sprint(task.ID))
		a.executionSessionClear(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	if code, _ := del(fmt.Sprintf(`{"round":%d,"version":%d,"requestId":"s-1","confirm":false}`, snap.Round, snap.Version)); code != http.StatusUnprocessableEntity {
		t.Errorf("缺确认应 422：%d", code)
	}
	if code, _ := del(fmt.Sprintf(`{"round":%d,"version":999,"requestId":"s-2","confirm":true}`, snap.Round)); code != http.StatusConflict {
		t.Errorf("旧版本应 409：%d", code)
	}
	code, out := del(fmt.Sprintf(`{"round":%d,"version":%d,"requestId":"s-3","confirm":true}`, snap.Round, snap.Version))
	if code != http.StatusAccepted {
		t.Fatalf("清除应 202：%d %v", code, out)
	}
	sess, _ := out["session"].(map[string]any)
	if sess == nil || sess["state"] != "cleared" || sess["canClear"] != false {
		t.Fatalf("清除后快照不对：%v", out["session"])
	}
	if _, err := os.Stat(scopeDir); !os.IsNotExist(err) {
		t.Errorf("会话目录应被删除：%v", err)
	}
}

// TestTaskListNeedsActionOnSecondPage：待办位于未筛选列表第 2 页时，needsAction 与 waitReason 在数据库
// 计数、排序与分页之前过滤，总数与首屏都是待办本身。
func TestTaskListNeedsActionOnSecondPage(t *testing.T) {
	a, st, _, _, agentID := newT510API(t)
	ctx := context.Background()
	wd := t.TempDir()
	for i := 1; i <= 55; i++ {
		if _, err := st.CreateTask(ctx, &store.TaskInput{
			Cwd: wd, UserPrompt: fmt.Sprintf("较早任务 %d", i), FullPrompt: "full", NoSpec: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	pending := t510SubmitManaged(t, a, agentID)
	if _, err := st.TransitionTx(ctx, nil, pending.ID, model.TaskPaused, "手动暂停", model.SourceUser); err != nil {
		t.Fatal(err)
	}
	if err := st.SetWorkerWaitTx(ctx, nil, pending.ID, nil, model.WaitApproval); err != nil {
		t.Fatal(err)
	}
	list := func(query string) (int, []map[string]any, float64) {
		t.Helper()
		rec := httptest.NewRecorder()
		a.listTasks(rec, httptest.NewRequest(http.MethodGet, "/api/tasks?"+query, nil))
		var out struct {
			Items []map[string]any `json:"items"`
			Total float64          `json:"total"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("列表不是 JSON：%s", rec.Body.String())
		}
		return rec.Code, out.Items, out.Total
	}
	code, first, total := list("page=1&pageSize=50")
	if code != 200 || total != 56 || len(first) != 50 {
		t.Fatalf("未筛选第一页应 50 条、总数 56：%d total=%v len=%d", code, total, len(first))
	}
	for _, it := range first {
		if int64(it["id"].(float64)) == pending.ID {
			t.Fatalf("夹具不对：待办任务不应在未筛选第一页")
		}
	}
	_, second, _ := list("page=2&pageSize=50")
	if len(second) != 6 {
		t.Fatalf("未筛选第二页应 6 条：%d", len(second))
	}
	onSecond := false
	for _, it := range second {
		if int64(it["id"].(float64)) == pending.ID {
			onSecond = true
		}
	}
	if !onSecond {
		t.Fatalf("待办任务应位于未筛选列表第 2 页：第 2 页 %v", second)
	}
	code, items, total := list("needsAction=true&page=1&pageSize=50")
	if code != 200 || total != 1 || len(items) != 1 || int64(items[0]["id"].(float64)) != pending.ID ||
		items[0]["needsAction"] != true || items[0]["waitReason"] != "approval" {
		t.Fatalf("筛选后总数与首屏应只有待办：%d total=%v items=%v", code, total, items)
	}
	if code, items, total = list("waitReason=approval"); code != 200 || total != 1 || len(items) != 1 || int64(items[0]["id"].(float64)) != pending.ID {
		t.Fatalf("waitReason=approval 应只返回该待办：%d total=%v items=%v", code, total, items)
	}
	if code, items, total = list("waitReason=question"); code != 200 || total != 0 || len(items) != 0 {
		t.Fatalf("waitReason=question 应为空：%d total=%v items=%v", code, total, items)
	}
}

// TestP1ManagedAttachmentsAndKnowledgeRejected：P1 阶段受管任务带附件提交或预览、显式请求知识库都返回 422，
// 不拼附件路径、不落任务；旧 agent 的附件提交仍按原流程受理并挂到任务上（T510 契约第 1 节）。
func TestP1ManagedAttachmentsAndKnowledgeRejected(t *testing.T) {
	a, st, _, dir, managedID := newT510API(t)
	ctx := context.Background()
	layout := &workspace.Layout{TgwDir: dir, TmpDir: filepath.Join(dir, ".tmp"), DBDir: dir, LogsDir: dir}
	a.Layout = layout
	rel, size, err := workspace.SaveAttachment(layout, "", "a.txt", strings.NewReader("hello"))
	if err != nil {
		t.Fatalf("写附件失败：%v", err)
	}
	att, err := st.AddAttachment(ctx, store.AttachmentInput{FileName: "a.txt", RelPath: rel, MimeType: "text/plain", SizeBytes: size})
	if err != nil {
		t.Fatalf("登记附件失败：%v", err)
	}
	grp, err := st.CreateGroup(ctx, store.GroupInput{ModelName: "ow-model"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.EnableAgent(ctx, managedID, store.EnableAgentInput{
		AckUnattended: true, MainGroupID: grp.ID, BaseURL: "http://127.0.0.1:8787",
	}); err != nil {
		t.Fatal(err)
	}
	old, err := st.CreateAgent(ctx, store.AgentInput{Kind: model.KindClaudeCode, Name: "cc", ExePath: "claude.exe"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.EnableAgent(ctx, old.ID, store.EnableAgentInput{
		AckUnattended: true, MainGroupID: grp.ID, BaseURL: "http://127.0.0.1:8787",
	}); err != nil {
		t.Fatal(err)
	}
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
	wd := t.TempDir()
	base := fmt.Sprintf(`{"cwd":%q,"prompt":"读附件","noSpec":true`, wd)
	withAtt := base + fmt.Sprintf(`,"agentId":%d,"attachmentIds":[%d]}`, managedID, att.ID)
	code, out := post(a.previewTask, "/api/tasks/preview", withAtt)
	if code != http.StatusUnprocessableEntity || errCode(out) != "capability_not_available" {
		t.Errorf("受管预览带附件应是 422 capability_not_available：%d %v", code, out)
	}
	code, out = post(a.createTask, "/api/tasks", withAtt)
	if code != http.StatusUnprocessableEntity || errCode(out) != "capability_not_available" {
		t.Errorf("受管提交带附件应是 422 capability_not_available：%d %v", code, out)
	}
	if tasks, _, err := st.ListTasks(ctx, store.TaskFilter{}); err != nil || len(tasks) != 0 {
		t.Errorf("受管带附件不应落任务：%d 条（%v）", len(tasks), err)
	}
	code, out = post(a.previewTask, "/api/tasks/preview", base+fmt.Sprintf(`,"agentId":%d,"execution":{"allowKnowledge":true}}`, managedID))
	if code != http.StatusUnprocessableEntity || errCode(out) != "execution_invalid" {
		t.Errorf("显式请求知识库应是 422 execution_invalid：%d %v", code, out)
	}

	// 旧 agent 的附件流程不变。
	oldBody := base + fmt.Sprintf(`,"agentId":%d,"attachmentIds":[%d]}`, old.ID, att.ID)
	if code, out = post(a.previewTask, "/api/tasks/preview", oldBody); code != http.StatusOK {
		t.Fatalf("旧 agent 预览带附件应仍为 200：%d %v", code, out)
	}
	code, out = post(a.createTask, "/api/tasks", oldBody)
	if code != http.StatusAccepted {
		t.Fatalf("旧 agent 提交带附件应受理（202）：%d %v", code, out)
	}
	id := int64(out["id"].(float64))
	task, err := st.GetTask(ctx, id)
	if err != nil {
		t.Fatalf("读任务失败：%v", err)
	}
	if !strings.Contains(task.UserPrompt, "任务附件（位于 .tmp 缓存目录，只读参考）") || !strings.Contains(task.UserPrompt, "a.txt") {
		t.Errorf("旧 agent 的提示词应带附件说明：%q", task.UserPrompt)
	}
	list, err := st.ListAttachments(ctx, store.AttachmentFilter{TaskID: &id})
	if err != nil || len(list) != 1 || list[0].ID != att.ID {
		t.Errorf("附件应挂到旧 agent 任务上：%v（%v）", list, err)
	}
}
