package admin

// v0.5（008 T733、T734、T736）：工作台项目空间隔离、规范生成/修订/确认/拆草稿、草稿批量派发，
// 以及 memory/RAG 对 workbench 项目的读写与对 legacy 项目的隔离。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workbench"
	"tgw/internal/workspace"
)

// attachSpecSidecar 用同一套假侧车重新装配 Manager，并加上 T733/T734 需要的环境变量。
func attachSpecSidecar(e *workbenchTestEnv, extra []string) {
	e.t.Helper()
	ctx := context.Background()
	envFile := filepath.Join(e.t.TempDir(), "sidecar-env.json")
	m := workbench.New(workbench.Options{
		Version:    "0.4.0-test",
		PackageDir: e.pkgDir,
		StateDir:   e.stateDir,
		BaseURL:    func() string { return "http://127.0.0.1:18787" },
		Key:        func() (string, error) { return e.st.WorkbenchKey(ctx) },
		Models: func() ([]string, string, error) {
			names, err := e.st.WorkbenchModelNames(ctx)
			if err != nil {
				return nil, "", err
			}
			if len(names) == 0 {
				return nil, "", nil
			}
			return names, names[0], nil
		},
		ReadyTimeout: 10 * time.Second,
		SidecarArgs: func(port int) []string {
			return []string{"-test.run=^TestHelperWorkbenchSidecar$", "--", "--host", "127.0.0.1", "--port", strconv.Itoa(port)}
		},
		ExtraEnv: append([]string{"TGW_ADMIN_TEST_SIDECAR=1", "TGW_ADMIN_TEST_ENV_FILE=" + envFile}, extra...),
	})
	e.t.Cleanup(m.Stop)
	e.m, e.envFile = m, envFile
	e.api.Workbench = m
}

func enableTestWorkbench(t *testing.T, e *workbenchTestEnv) {
	t.Helper()
	rw := e.do(http.MethodPost, "/api/workbench/enable", e.enableBody(e.groupID), true)
	if rw.Code != http.StatusCreated && rw.Code != http.StatusOK {
		t.Fatalf("启用工作台失败：%d %s", rw.Code, rw.Body.String())
	}
}

func createWBProject(t *testing.T, e *workbenchTestEnv, name string) (int64, string) {
	t.Helper()
	cwd := t.TempDir()
	body, _ := json.Marshal(map[string]any{"name": name, "cwd": cwd})
	rw := e.do(http.MethodPost, "/api/projects", string(body), true)
	if rw.Code != http.StatusCreated {
		t.Fatalf("创建项目失败：%d %s", rw.Code, rw.Body.String())
	}
	var out struct {
		ID  int64  `json:"id"`
		Cwd string `json:"cwd"`
	}
	if err := json.Unmarshal(rw.Body.Bytes(), &out); err != nil || out.ID == 0 {
		t.Fatalf("项目响应不对：%s", rw.Body.String())
	}
	return out.ID, out.Cwd
}

func writeJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

type sidecarLogLine struct {
	Method string `json:"method"`
	URI    string `json:"uri"`
	Body   string `json:"body"`
}

func readSidecarLog(t *testing.T, path string) []sidecarLogLine {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var out []sidecarLogLine
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var item sidecarLogLine
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			t.Fatalf("侧车请求日志不是 JSON：%s", line)
		}
		out = append(out, item)
	}
	return out
}

func TestWorkbenchProjectSpaceIsolation(t *testing.T) {
	e := newWorkbenchTestEnv(t)
	ctx := context.Background()
	// 准备一个旧项目与旧规范/旧草稿。
	legacyDir := t.TempDir()
	legacy, err := e.st.CreateProject(ctx, store.ProjectInput{Name: "旧项目", Cwd: legacyDir})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateSpec(ctx, store.SpecInput{ProjectID: legacy.ID, Title: "旧规范", Requirement: "旧需求"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateDraft(ctx, legacy.ID, nil, store.DraftInput{Title: "旧草稿", UserPrompt: "旧任务"}); err != nil {
		t.Fatal(err)
	}
	legacyDoc, err := e.st.AddRAGDocument(ctx, store.RAGInput{ProjectID: &legacy.ID, Title: "旧资料", FileName: "old.md", RelPath: "p/old.md", Content: "旧资料内容"})
	if err != nil {
		t.Fatal(err)
	}

	e.api.LegacyTasksRetired = true
	e.api.Layout = &workspace.Layout{TgwDir: t.TempDir(), TmpDir: t.TempDir(), DBDir: t.TempDir(), LogsDir: t.TempDir(),
		MemoryDir: t.TempDir(), RAGDir: t.TempDir()}

	// 新项目经 API 创建后属于 space = 'workbench'；旧项目不可见。
	newID, _ := createWBProject(t, e, "工作台项目")
	space, err := e.st.ProjectSpaceOf(ctx, newID)
	if err != nil || space != store.ProjectSpaceWorkbench {
		t.Fatalf("新项目应属于 workbench 空间，实际 %q err=%v", space, err)
	}
	space, err = e.st.ProjectSpaceOf(ctx, legacy.ID)
	if err != nil || space != store.ProjectSpaceLegacy {
		t.Fatalf("旧项目应保持 legacy 空间，实际 %q err=%v", space, err)
	}

	rw := e.do(http.MethodGet, "/api/projects", "", false)
	if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), "工作台项目") || strings.Contains(rw.Body.String(), "旧项目") {
		t.Fatalf("项目列表应只含工作台项目：%d %s", rw.Code, rw.Body.String())
	}
	for _, path := range []string{
		"/api/projects/" + strconv.FormatInt(legacy.ID, 10),
		"/api/projects/" + strconv.FormatInt(legacy.ID, 10) + "/specs",
		"/api/projects/" + strconv.FormatInt(legacy.ID, 10) + "/drafts",
		"/api/projects/" + strconv.FormatInt(legacy.ID, 10) + "/attachments",
		"/api/projects/" + strconv.FormatInt(legacy.ID, 10) + "/memory",
		"/api/rag/documents?projectId=" + strconv.FormatInt(legacy.ID, 10),
		"/api/rag/search?q=%E6%97%A7%E8%B5%84%E6%96%99&projectId=" + strconv.FormatInt(legacy.ID, 10),
	} {
		rw := e.do(http.MethodGet, path, "", false)
		if rw.Code != http.StatusNotFound {
			t.Errorf("旧项目资源 %s 应 404，实际 %d：%s", path, rw.Code, rw.Body.String())
		}
	}
	// 新项目可读写记忆（脱敏）与资料库。
	memBody, _ := json.Marshal(map[string]string{"content": "项目约定：密钥 sk-tgw-0123456789abcdef0123456789abcdef01234567 不能入库"})
	rw = e.do(http.MethodPut, "/api/projects/"+strconv.FormatInt(newID, 10)+"/memory", string(memBody), true)
	if rw.Code != http.StatusOK || strings.Contains(rw.Body.String(), "sk-tgw-0123456789abcdef0123456789abcdef01234567") {
		t.Fatalf("工作台项目记忆应可写且脱敏：%d %s", rw.Code, rw.Body.String())
	}
	rw = e.do(http.MethodGet, "/api/projects/"+strconv.FormatInt(newID, 10)+"/memory", "", false)
	if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), "项目约定") {
		t.Fatalf("工作台项目记忆应可读：%d %s", rw.Code, rw.Body.String())
	}
	newDoc, err := e.st.AddRAGDocument(ctx, store.RAGInput{ProjectID: &newID, Title: "新资料", FileName: "new.md", RelPath: "p/new.md", Content: "登录流程说明"})
	if err != nil {
		t.Fatal(err)
	}
	_ = newDoc
	globalDoc, err := e.st.AddRAGDocument(ctx, store.RAGInput{Title: "全局资料", FileName: "g.md", RelPath: "global/g.md", Content: "全局说明"})
	if err != nil {
		t.Fatal(err)
	}
	_ = globalDoc
	rw = e.do(http.MethodGet, "/api/rag/documents", "", false)
	if rw.Code != http.StatusOK || strings.Contains(rw.Body.String(), "旧资料") || !strings.Contains(rw.Body.String(), "新资料") {
		t.Fatalf("资料库列表应只含工作台项目与全局资料：%d %s", rw.Code, rw.Body.String())
	}
	rw = e.do(http.MethodGet, "/api/rag/search?q=%E7%99%BB%E5%BD%95%E6%B5%81%E7%A8%8B&projectId="+strconv.FormatInt(newID, 10), "", false)
	if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), "新资料") || strings.Contains(rw.Body.String(), "旧资料") {
		t.Fatalf("工作台项目资料检索应命中新资料：%d %s", rw.Code, rw.Body.String())
	}
	if _, err := e.st.GetRAGDocument(ctx, legacyDoc.ID); err != nil {
		t.Fatalf("旧资料不应被删除或改写：%v", err)
	}
}

func TestWorkbenchSpecGenerateReviseConfirm(t *testing.T) {
	e := newWorkbenchTestEnv(t)
	reqLog := filepath.Join(t.TempDir(), "requests.jsonl")
	stateFile := filepath.Join(t.TempDir(), "spec-state.json")
	dispatchFile := filepath.Join(t.TempDir(), "dispatch-state.json")
	attachSpecSidecar(e, []string{
		"TGW_ADMIN_TEST_REQUESTS_FILE=" + reqLog,
		"TGW_ADMIN_TEST_SPEC_STATE_FILE=" + stateFile,
		"TGW_ADMIN_TEST_DISPATCH_FILE=" + dispatchFile,
	})
	e.api.LegacyTasksRetired = true
	enableTestWorkbench(t, e)
	ctx := context.Background()

	projID, cwd := createWBProject(t, e, "规范项目")
	proj, err := e.st.GetProject(ctx, projID)
	if err != nil {
		t.Fatal(err)
	}
	_ = cwd

	// 1. 生成规范：接受任务 → generating，带 workbench_task_ref。
	rw := e.do(http.MethodPost, fmt.Sprintf("/api/projects/%d/specs", projID), `{"mode":"generate","title":"登录","requirement":"支持登录","requestId":"spec-1"}`, true)
	if rw.Code != http.StatusAccepted {
		t.Fatalf("生成规范应 202：%d %s", rw.Code, rw.Body.String())
	}
	var detail struct {
		ID               int64   `json:"id"`
		Status           string  `json:"status"`
		SpecDir          string  `json:"specDir"`
		SpecPath         string  `json:"specPath"`
		SessionID        *string `json:"sessionId"`
		WorkbenchTaskRef string  `json:"workbenchTaskRef"`
		Version          int     `json:"version"`
		FailureReason    *string `json:"failureReason"`
		Files            []struct {
			Name    string `json:"name"`
			Exists  bool   `json:"exists"`
			Content string `json:"content"`
		} `json:"files"`
	}
	if err := json.Unmarshal(rw.Body.Bytes(), &detail); err != nil || detail.ID == 0 {
		t.Fatalf("规范详情响应不对：%s", rw.Body.String())
	}
	specID := detail.ID
	if detail.Status != "generating" || detail.WorkbenchTaskRef != "ow-spec-1" || detail.Version != 1 || detail.SpecDir == "" {
		t.Fatalf("生成受理后的规范状态不对：%+v", detail)
	}
	for i := 1; i < 10; i++ {
		again := e.do(http.MethodPost, fmt.Sprintf("/api/projects/%d/specs", projID), `{"mode":"generate","title":"登录","requirement":"支持登录","requestId":"spec-1"}`, true)
		var item struct {
			ID  int64  `json:"id"`
			Ref string `json:"workbenchTaskRef"`
		}
		if again.Code != http.StatusAccepted || json.Unmarshal(again.Body.Bytes(), &item) != nil || item.ID != specID || item.Ref != detail.WorkbenchTaskRef {
			t.Fatalf("重发第 %d 次返回不同规范：%d %s", i, again.Code, again.Body.String())
		}
	}
	conflict := e.do(http.MethodPost, fmt.Sprintf("/api/projects/%d/specs", projID), `{"mode":"generate","title":"其他","requirement":"异内容","requestId":"spec-1"}`, true)
	if conflict.Code != 409 {
		t.Fatalf("同号异内容应 409，得到 %d", conflict.Code)
	}
	logs := readSidecarLog(t, reqLog)
	if len(logs) != 1 || logs[0].URI != "/internal/tgw/plans" {
		t.Fatalf("侧车应收到一次创建计划请求：%+v", logs)
	}
	var planBody map[string]any
	if err := json.Unmarshal([]byte(logs[0].Body), &planBody); err != nil {
		t.Fatal(err)
	}
	instr, _ := planBody["instruction"].(string)
	if planBody["kind"] != "instant" || planBody["confirm"] != true || planBody["projectId"] != float64(projID) ||
		planBody["requestId"] != fmt.Sprintf("tgw-spec-%d-gen-1", specID) || !strings.Contains(instr, detail.SpecDir) ||
		!strings.Contains(instr, "支持登录") {
		t.Fatalf("创建计划请求体不对：%v", planBody)
	}
	// 计划列表（0009 GUI）：GET /api/workbench/plans 是读操作，不带会话头也放行；查询串原样转给侧车。
	rw = e.do(http.MethodGet, "/api/workbench/plans?limit=10", "", false)
	if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), `"uri":"/internal/tgw/plans?limit=10"`) {
		t.Fatalf("计划列表应原样转发到侧车：%d %s", rw.Code, rw.Body.String())
	}
	// 数据只在 workbench 项目下；旧 tasks 表不写工作台任务。
	var taskRows int
	if err := e.st.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM tasks").Scan(&taskRows); err != nil || taskRows != 0 {
		t.Fatalf("工作台规范任务不应写旧 tasks 表：%d %v", taskRows, err)
	}

	// 2. 侧车任务运行中 → 仍为 generating。
	writeJSONFile(t, stateFile, map[string]any{"id": "ow-spec-1", "state": "running"})
	rw = e.do(http.MethodGet, fmt.Sprintf("/api/projects/%d/specs/%d", projID, specID), "", false)
	if rw.Code != http.StatusOK || json.Unmarshal(rw.Body.Bytes(), &detail) != nil || detail.Status != "generating" {
		t.Fatalf("运行中的规范应保持 generating：%d %s", rw.Code, rw.Body.String())
	}

	// 3. 侧车交付后进入 reviewing，文件从磁盘读取。
	specDirAbs := filepath.Join(proj.Cwd, filepath.FromSlash(detail.SpecDir))
	if err := os.MkdirAll(specDirAbs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(specDirAbs, "spec.md"), []byte("# 登录规格\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(specDirAbs, "plan.md"), []byte("# 计划\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(specDirAbs, "tasks.md"), []byte("# 任务\n\n## Phase 1: 基础\n- [ ] T001 实现登录接口\n- [ ] T002 补充登录测试\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeJSONFile(t, stateFile, map[string]any{"id": "ow-spec-1", "state": "waiting_review", "sessionId": "sess-spec-1", "acceptance": map[string]any{"status": "reviewing"}})
	rw = e.do(http.MethodGet, fmt.Sprintf("/api/projects/%d/specs/%d", projID, specID), "", false)
	if rw.Code != http.StatusOK {
		t.Fatalf("读取规范详情失败：%d %s", rw.Code, rw.Body.String())
	}
	detail = struct {
		ID               int64   `json:"id"`
		Status           string  `json:"status"`
		SpecDir          string  `json:"specDir"`
		SpecPath         string  `json:"specPath"`
		SessionID        *string `json:"sessionId"`
		WorkbenchTaskRef string  `json:"workbenchTaskRef"`
		Version          int     `json:"version"`
		FailureReason    *string `json:"failureReason"`
		Files            []struct {
			Name    string `json:"name"`
			Exists  bool   `json:"exists"`
			Content string `json:"content"`
		} `json:"files"`
	}{}
	if err := json.Unmarshal(rw.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Status != "reviewing" || detail.SpecPath == "" || detail.SessionID == nil || *detail.SessionID != "sess-spec-1" {
		t.Fatalf("交付后应为 reviewing：%+v", detail)
	}
	seenSpec := false
	for _, f := range detail.Files {
		if f.Name == "spec.md" && f.Exists && strings.Contains(f.Content, "登录规格") {
			seenSpec = true
		}
	}
	if !seenSpec {
		t.Fatalf("规范详情应读取磁盘上的 spec.md：%+v", detail.Files)
	}

	// 4. 确认前复核 mtime：文件被改过 → 409；还原后确认成功。
	var mtimeNS int64
	if err := e.st.DB().QueryRowContext(ctx, "SELECT spec_mtime_ns FROM project_specs WHERE id = ?", specID).Scan(&mtimeNS); err != nil || mtimeNS <= 0 {
		t.Fatalf("应记录 spec.md 的 mtime：%d %v", mtimeNS, err)
	}
	specFile := filepath.Join(specDirAbs, "spec.md")
	future := time.Now().Add(2 * time.Hour)
	if err := os.Chtimes(specFile, future, future); err != nil {
		t.Fatal(err)
	}
	rw = e.do(http.MethodPost, fmt.Sprintf("/api/projects/%d/specs/%d/confirm", projID, specID), `{}`, true)
	if rw.Code != http.StatusConflict || workbenchCode(t, rw) != "spec_delivery_changed" {
		t.Fatalf("文件改动后确认应 409 spec_delivery_changed：%d %s", rw.Code, rw.Body.String())
	}
	if err := os.Chtimes(specFile, time.Unix(0, mtimeNS), time.Unix(0, mtimeNS)); err != nil {
		t.Fatal(err)
	}
	rw = e.do(http.MethodPost, fmt.Sprintf("/api/projects/%d/specs/%d/confirm", projID, specID), `{}`, true)
	if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), `"status":"confirmed"`) {
		t.Fatalf("确认规范应成功：%d %s", rw.Code, rw.Body.String())
	}

	// 5. 修订：版本递增、新的侧车任务引用、instruction 含目标目录与反馈。
	rw = e.do(http.MethodPost, fmt.Sprintf("/api/projects/%d/specs/%d/revise", projID, specID), `{"feedback":"补充退出登录"}`, true)
	if rw.Code != http.StatusAccepted {
		t.Fatalf("修订规范应 202：%d %s", rw.Code, rw.Body.String())
	}
	if err := json.Unmarshal(rw.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Status != "revising" || detail.Version != 2 || detail.WorkbenchTaskRef != "ow-spec-2" {
		t.Fatalf("修订受理后的状态不对：%+v", detail)
	}
	logs = readSidecarLog(t, reqLog)
	if len(logs) != 2 {
		t.Fatalf("修订应再发一次创建计划请求：%+v", logs)
	}
	var reviseBody map[string]any
	if err := json.Unmarshal([]byte(logs[1].Body), &reviseBody); err != nil {
		t.Fatal(err)
	}
	rinstr, _ := reviseBody["instruction"].(string)
	if reviseBody["requestId"] != fmt.Sprintf("tgw-spec-%d-rev-2", specID) || !strings.Contains(rinstr, "补充退出登录") || !strings.Contains(rinstr, detail.SpecDir) {
		t.Fatalf("修订计划请求体不对：%v", reviseBody)
	}
	writeJSONFile(t, stateFile, map[string]any{"id": "ow-spec-2", "state": "done", "acceptance": map[string]any{"status": "passed"}})
	rw = e.do(http.MethodGet, fmt.Sprintf("/api/projects/%d/specs/%d", projID, specID), "", false)
	if rw.Code != http.StatusOK || json.Unmarshal(rw.Body.Bytes(), &detail) != nil || detail.Status != "reviewing" || detail.Version != 2 {
		t.Fatalf("修订交付后应回到 reviewing：%d %s", rw.Code, rw.Body.String())
	}
	rw = e.do(http.MethodPost, fmt.Sprintf("/api/projects/%d/specs/%d/confirm", projID, specID), `{}`, true)
	if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), `"status":"confirmed"`) {
		t.Fatalf("修订后确认应成功：%d %s", rw.Code, rw.Body.String())
	}

	// 6. 拆草稿：沿用 workspace 解析 tasks.md，草稿落在工作台项目下，不写旧 task_id。
	rw = e.do(http.MethodPost, fmt.Sprintf("/api/projects/%d/specs/%d/generate-queue", projID, specID), `{}`, true)
	if rw.Code != http.StatusCreated {
		t.Fatalf("拆草稿应 201：%d %s", rw.Code, rw.Body.String())
	}
	var queue struct {
		Items []struct {
			ID       int64  `json:"id"`
			Title    string `json:"title"`
			TaskID   *int64 `json:"taskId"`
			Status   string `json:"status"`
			Priority string `json:"priority"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rw.Body.Bytes(), &queue); err != nil || len(queue.Items) != 2 {
		t.Fatalf("应拆出 2 条草稿：%s", rw.Body.String())
	}
	for _, it := range queue.Items {
		if it.Status != "draft" || it.TaskID != nil || it.Priority != string(proj.DefaultPriority) {
			t.Errorf("草稿字段不对：%+v", it)
		}
		var version int
		var ref *string
		var taskID *int64
		if err := e.st.DB().QueryRowContext(ctx, "SELECT version, workbench_task_ref, task_id FROM task_drafts WHERE id = ?", it.ID).
			Scan(&version, &ref, &taskID); err != nil {
			t.Fatal(err)
		}
		if version != 1 || ref != nil || taskID != nil {
			t.Errorf("工作台草稿应 version=1、无旧 task_id：id=%d version=%d ref=%v task=%v", it.ID, version, ref, taskID)
		}
	}
}

func TestWorkbenchDraftsDispatch(t *testing.T) {
	e := newWorkbenchTestEnv(t)
	reqLog := filepath.Join(t.TempDir(), "requests.jsonl")
	dispatchFile := filepath.Join(t.TempDir(), "dispatch-state.json")
	attachSpecSidecar(e, []string{
		"TGW_ADMIN_TEST_REQUESTS_FILE=" + reqLog,
		"TGW_ADMIN_TEST_DISPATCH_FILE=" + dispatchFile,
	})
	e.api.LegacyTasksRetired = true
	enableTestWorkbench(t, e)
	ctx := context.Background()

	// 两个工作台项目 + 一个旧项目。
	p1, p1Cwd := createWBProject(t, e, "批次项目一")
	p2, _ := createWBProject(t, e, "批次项目二")
	legacy, err := e.st.CreateProject(ctx, store.ProjectInput{Name: "旧项目", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	proj1, _ := e.st.GetProject(ctx, p1)
	proj2, _ := e.st.GetProject(ctx, p2)

	mkDraft := func(projectID int64, title string, dependsOn []int64, attIDs []int64) int64 {
		d, derr := e.st.CreateDraft(ctx, projectID, nil, store.DraftInput{
			Title: title, UserPrompt: "完成 " + title, Priority: "high", DependsOn: dependsOn, AttachmentIDs: attIDs,
			Acceptance: &model.AcceptancePlan{Mode: "manual", Criteria: []string{"结论正确"}},
		})
		if derr != nil {
			t.Fatalf("创建草稿 %s 失败：%v", title, derr)
		}
		return d.ID
	}
	// d1 带附件与预算，d2 依赖 d1，同批派发。
	att, err := e.st.AddAttachment(ctx, store.AttachmentInput{ProjectID: &p1, FileName: "notes.txt", RelPath: proj1.UUID + "/attachments/notes.txt", MimeType: "text/plain", SizeBytes: 5})
	if err != nil {
		t.Fatal(err)
	}
	d1 := mkDraft(p1, "任务一", nil, []int64{att.ID})
	if err := e.st.SetDraftBudget(ctx, d1, json.RawMessage(`{"model":10,"tool":20,"debug":2}`)); err != nil {
		t.Fatal(err)
	}
	d2 := mkDraft(p1, "任务二", []int64{d1}, nil)
	d3 := mkDraft(p2, "别的项目", nil, nil)
	d4 := mkDraft(legacy.ID, "旧项目草稿", nil, nil)
	d5 := mkDraft(p1, "任务五", nil, nil)
	d6 := mkDraft(p1, "自依赖", nil, nil)
	if _, err := e.st.DB().ExecContext(ctx, "UPDATE task_drafts SET depends_on = ? WHERE id = ?", fmt.Sprintf("[%d]", d6), d6); err != nil {
		t.Fatal(err)
	}
	d7 := mkDraft(p1, "缺前置", []int64{999999}, nil)
	d8 := mkDraft(p1, "跨项目前置", []int64{d3}, nil)
	d10 := mkDraft(p1, "未选链前置", nil, nil)
	d9 := mkDraft(p1, "部分选链", []int64{d10}, nil)
	d11 := mkDraft(p1, "环一", nil, nil)
	d12 := mkDraft(p1, "环二", nil, nil)
	if _, err := e.st.DB().ExecContext(ctx, "UPDATE task_drafts SET depends_on = ? WHERE id = ?", fmt.Sprintf("[%d]", d12), d11); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().ExecContext(ctx, "UPDATE task_drafts SET depends_on = ? WHERE id = ?", fmt.Sprintf("[%d]", d11), d12); err != nil {
		t.Fatal(err)
	}
	metaOf := func(id int64) *store.WorkbenchDraftMeta {
		m, err := e.st.GetDraftWorkbenchMeta(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	dispatch := func(body map[string]any) (int, string) {
		raw, _ := json.Marshal(body)
		rw := e.do(http.MethodPost, "/api/workbench/drafts/dispatch", string(raw), true)
		return rw.Code, rw.Body.String()
	}
	assertUntouched := func(ids ...int64) {
		t.Helper()
		for _, id := range ids {
			d, err := e.st.GetDraft(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			m := metaOf(id)
			if d.Status != "draft" || m.WorkbenchTaskRef != nil || d.TaskID != nil {
				t.Fatalf("失败后草稿 %d 不应被改写：status=%s ref=%v task=%v", id, d.Status, m.WorkbenchTaskRef, d.TaskID)
			}
		}
	}
	logCount := func() int { return len(readSidecarLog(t, reqLog)) }

	// --- 校验失败：整批 409/400，本地零改写，侧车零请求 ---
	if code, body := dispatch(map[string]any{"draftIds": []int64{d1}}); code != http.StatusBadRequest || !strings.Contains(body, "confirm_required") {
		t.Fatalf("缺 confirm 应 400 confirm_required：%d %s", code, body)
	}
	if code, body := dispatch(map[string]any{"draftIds": []int64{d1, 999999}, "confirm": true}); code != http.StatusConflict || !strings.Contains(body, "draft_missing") {
		t.Fatalf("缺草稿应整批 409 draft_missing：%d %s", code, body)
	}
	if code, body := dispatch(map[string]any{"draftIds": []int64{d1, d4}, "confirm": true}); code != http.StatusConflict || !strings.Contains(body, "not_workbench_project") {
		t.Fatalf("旧项目草稿应整批 409 not_workbench_project：%d %s", code, body)
	}
	if code, body := dispatch(map[string]any{"draftIds": []int64{d1, d3}, "confirm": true}); code != http.StatusConflict || !strings.Contains(body, "mixed_projects") {
		t.Fatalf("跨项目批次应整批 409 mixed_projects：%d %s", code, body)
	}
	if code, body := dispatch(map[string]any{"draftIds": []int64{d5}, "versions": map[string]int{strconv.FormatInt(d5, 10): 99}, "confirm": true}); code != http.StatusConflict || !strings.Contains(body, "version_conflict") {
		t.Fatalf("版本不符应整批 409 version_conflict：%d %s", code, body)
	}
	for _, tc := range []struct {
		name string
		ids  []int64
		code string
	}{
		{"自依赖", []int64{d6}, "self_dependency"},
		{"缺前置", []int64{d7}, "dependency_missing"},
		{"跨项目前置", []int64{d8}, "cross_project_dependency"},
		{"部分选链", []int64{d9}, "dependency_not_in_batch"},
		{"循环依赖", []int64{d11, d12}, "dependency_cycle"},
	} {
		if code, body := dispatch(map[string]any{"draftIds": tc.ids, "confirm": true}); code != http.StatusConflict || !strings.Contains(body, tc.code) {
			t.Errorf("%s 应整批 409 %s：%d %s", tc.name, tc.code, code, body)
		}
	}
	if n := logCount(); n != 0 {
		t.Fatalf("校验失败不应请求侧车，实际 %d 次", n)
	}
	assertUntouched(d1, d2, d3, d4, d5, d6, d7, d8, d9, d10, d11, d12)

	// --- 侧车 501 not_wired：原样返回，本地零改写、无幂等记录 ---
	writeJSONFile(t, dispatchFile, map[string]any{"status": 501, "body": map[string]any{"error": map[string]any{"code": "not_wired", "message": "批量派发还没有接通"}}})
	if code, body := dispatch(map[string]any{"draftIds": []int64{d1}, "confirm": true, "requestId": "req-fail"}); code != http.StatusNotImplemented || !strings.Contains(body, "not_wired") {
		t.Fatalf("侧车 501 应原样带回：%d %s", code, body)
	}
	if logCount() != 1 {
		t.Fatalf("应转发一次草稿派发到侧车，实际 %d", logCount())
	}
	assertUntouched(d1)
	if _, err := e.st.GetWorkbenchDispatch(ctx, "req-fail"); err == nil {
		t.Fatal("侧车失败不应留下幂等记录")
	}

	// --- 侧车 409：原样返回，本地零改写 ---
	d13 := mkDraft(p1, "侧车拒绝", nil, nil)
	writeJSONFile(t, dispatchFile, map[string]any{"status": 409, "body": map[string]any{"error": map[string]any{"code": "version_conflict", "message": "侧车拒绝整批"}}})
	if code, body := dispatch(map[string]any{"draftIds": []int64{d13}, "confirm": true, "requestId": "req-409"}); code != http.StatusConflict || !strings.Contains(body, "侧车拒绝整批") {
		t.Fatalf("侧车 409 应原样带回：%d %s", code, body)
	}
	assertUntouched(d13)

	// --- 成功：冻结草稿引用、侧车建任务、TGW 单事务标记 dispatched 并写 workbench_task_ref ---
	writeJSONFile(t, dispatchFile, map[string]any{"status": 201})
	body := map[string]any{"draftIds": []int64{d1, d2}, "confirm": true, "requestId": "req-good"}
	code, resp := dispatch(body)
	if code != http.StatusCreated {
		t.Fatalf("批量派发应 201：%d %s", code, resp)
	}
	for _, want := range []string{`"workbenchTaskRef":"ow-` + strconv.FormatInt(d1, 10) + `"`, `"workbenchTaskRef":"ow-` + strconv.FormatInt(d2, 10) + `"`, `"requestId":"req-good"`} {
		if !strings.Contains(resp, want) {
			t.Errorf("派发响应缺少 %q：%s", want, resp)
		}
	}
	for _, id := range []int64{d1, d2} {
		d, err := e.st.GetDraft(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		m := metaOf(id)
		if d.Status != "dispatched" || m.WorkbenchTaskRef == nil || *m.WorkbenchTaskRef != "ow-"+strconv.FormatInt(id, 10) {
			t.Errorf("草稿 %d 应标 dispatched 并写 workbench_task_ref：status=%s ref=%v", id, d.Status, m.WorkbenchTaskRef)
		}
		if d.TaskID != nil {
			t.Errorf("工作台派发不得写旧 task_id 列：草稿 %d taskId=%v", id, d.TaskID)
		}
	}
	if d2v := metaOf(d2); d2v.Version != 1 {
		t.Errorf("派发不应改草稿版本：%d", d2v.Version)
	}
	// 附件只写工作台引用，旧 task_id 保持 NULL。
	var attTaskID *int64
	var attRef *string
	if err := e.st.DB().QueryRowContext(ctx, "SELECT task_id, workbench_task_ref FROM task_attachments WHERE id = ?", att.ID).Scan(&attTaskID, &attRef); err != nil {
		t.Fatal(err)
	}
	if attTaskID != nil || attRef == nil || *attRef != "ow-"+strconv.FormatInt(d1, 10) {
		t.Errorf("附件旧 task_id 应保持 NULL、写工作台引用：task=%v ref=%v", attTaskID, attRef)
	}
	// 检查发给侧车的冻结草稿引用。
	logs := readSidecarLog(t, reqLog)
	last := logs[len(logs)-1]
	if last.URI != "/internal/tgw/drafts/dispatch" {
		t.Fatalf("侧车收到的不是草稿派发：%s", last.URI)
	}
	var sent struct {
		Confirm   bool    `json:"confirm"`
		RequestID string  `json:"requestId"`
		ProjectID int64   `json:"projectId"`
		Cwd       string  `json:"cwd"`
		DraftIDs  []int64 `json:"draftIds"`
		Drafts    []struct {
			DraftID     string          `json:"draftId"`
			Version     int             `json:"version"`
			Title       string          `json:"title"`
			Prompt      string          `json:"prompt"`
			Priority    string          `json:"priority"`
			DependsOn   []string        `json:"dependsOn"`
			Acceptance  json.RawMessage `json:"acceptance"`
			Budget      json.RawMessage `json:"budget"`
			ProjectID   int64           `json:"projectId"`
			ProjectUUID string          `json:"projectUuid"`
			Attachments []struct {
				ID       int64  `json:"id"`
				FileName string `json:"fileName"`
			} `json:"attachments"`
		} `json:"drafts"`
	}
	if err := json.Unmarshal([]byte(last.Body), &sent); err != nil {
		t.Fatal(err)
	}
	if !sent.Confirm || sent.RequestID != "req-good" || sent.ProjectID != p1 || len(sent.Drafts) != 2 || sent.Drafts[0].ProjectUUID != proj1.UUID || sent.Drafts[1].ProjectUUID == proj2.UUID {
		t.Fatalf("派发请求外层不对：%+v", sent)
	}
	if sent.Cwd != p1Cwd || sent.Cwd == "" {
		t.Fatalf("派发应把项目目录作为 cwd 交给侧车：got %q want %q", sent.Cwd, p1Cwd)
	}
	f0, f1 := sent.Drafts[0], sent.Drafts[1]
	if f0.DraftID != strconv.FormatInt(d1, 10) || f0.Version != 2 || f0.Title != "任务一" || f0.Prompt != "完成 任务一" ||
		f0.Priority != "high" || f0.ProjectID != p1 || len(f0.Attachments) != 1 || f0.Attachments[0].ID != att.ID || f0.Attachments[0].FileName != "notes.txt" {
		t.Errorf("草稿一冻结引用不对：%+v", f0)
	}
	if !strings.Contains(string(f0.Acceptance), "manual") || !strings.Contains(string(f0.Budget), `"model":10`) {
		t.Errorf("草稿一应带验收与预算：acceptance=%s budget=%s", f0.Acceptance, f0.Budget)
	}
	if f1.DraftID != strconv.FormatInt(d2, 10) || len(f1.DependsOn) != 1 || f1.DependsOn[0] != strconv.FormatInt(d1, 10) {
		t.Errorf("草稿二依赖冻结不对：%+v", f1)
	}
	if strings.Contains(last.Body, "rel_path") || strings.Contains(last.Body, "attachments/notes.txt") {
		t.Errorf("冻结引用不应带附件磁盘路径：%s", last.Body)
	}

	// --- 幂等：同一 requestId 同内容重放返回原结果，不再请求侧车 ---
	callsBefore := logCount()
	code, resp2 := dispatch(body)
	if code != http.StatusOK || resp2 != resp {
		t.Fatalf("同 requestId 重放应返回原结果：%d %s", code, resp2)
	}
	if logCount() != callsBefore {
		t.Fatal("同 requestId 重放不应再次请求侧车")
	}
	// 同 requestId 异内容 → 409。
	if code, resp := dispatch(map[string]any{"draftIds": []int64{d3}, "confirm": true, "requestId": "req-good"}); code != http.StatusConflict || !strings.Contains(resp, "request_conflict") {
		t.Fatalf("同 requestId 异内容应 409 request_conflict：%d %s", code, resp)
	}
	// 已派发的草稿用新请求号 → 409 already_dispatched。
	if code, resp := dispatch(map[string]any{"draftIds": []int64{d1}, "confirm": true, "requestId": "req-again"}); code != http.StatusConflict || !strings.Contains(resp, "already_dispatched") {
		t.Fatalf("已派发草稿应 409 already_dispatched：%d %s", code, resp)
	}
	// 依赖已派发的已有草稿允许：新草稿 d14 依赖 d2（已 dispatched），单独一批派发成功。
	d14 := mkDraft(p1, "依赖已有任务", []int64{d2}, nil)
	if code, resp := dispatch(map[string]any{"draftIds": []int64{d14}, "confirm": true, "requestId": "req-dep-done"}); code != http.StatusCreated {
		t.Fatalf("依赖已派发草稿应可派发：%d %s", code, resp)
	}
	if m := metaOf(d14); m.WorkbenchTaskRef == nil || *m.WorkbenchTaskRef != "ow-"+strconv.FormatInt(d14, 10) {
		t.Fatalf("d14 应记录工作台任务引用：%+v", m)
	}
	var taskRows int
	if err := e.st.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM tasks").Scan(&taskRows); err != nil || taskRows != 0 {
		t.Fatalf("工作台草稿派发不得写旧 tasks 表：%d %v", taskRows, err)
	}

	// 未单独指定验收方式的草稿沿用项目默认方案；项目也没有默认方案时传 null（侧车按人工验收）。
	if _, err := e.st.PutAcceptanceConfig(ctx, p1, model.AcceptanceConfig{
		Presets:     []model.CheckPreset{},
		DefaultPlan: &model.AcceptancePlan{Mode: "manual", Criteria: []string{"项目默认标准"}},
	}); err != nil {
		t.Fatal(err)
	}
	nilAcc, err := e.st.CreateDraft(ctx, p1, nil, store.DraftInput{Title: "默认验收", UserPrompt: "完成 默认验收", Priority: "medium"})
	if err != nil {
		t.Fatal(err)
	}
	if code, resp := dispatch(map[string]any{"draftIds": []int64{nilAcc.ID}, "confirm": true, "requestId": "req-default-plan"}); code != http.StatusCreated {
		t.Fatalf("未指定验收方式的草稿应可派发：%d %s", code, resp)
	}
	logs = readSidecarLog(t, reqLog)
	last = logs[len(logs)-1]
	if !strings.Contains(last.Body, `"criteria":["项目默认标准"]`) {
		t.Errorf("未指定验收方式应沿用项目默认方案：%s", last.Body)
	}
	plain, err := e.st.CreateDraft(ctx, p2, nil, store.DraftInput{Title: "无默认验收", UserPrompt: "完成 无默认验收", Priority: "medium"})
	if err != nil {
		t.Fatal(err)
	}
	if code, resp := dispatch(map[string]any{"draftIds": []int64{plain.ID}, "confirm": true, "requestId": "req-no-plan"}); code != http.StatusCreated {
		t.Fatalf("无默认验收方案的草稿应可派发：%d %s", code, resp)
	}
	logs = readSidecarLog(t, reqLog)
	last = logs[len(logs)-1]
	if !strings.Contains(last.Body, `"acceptance":null`) {
		t.Errorf("草稿与项目都未指定验收方式时应传 null：%s", last.Body)
	}
}
