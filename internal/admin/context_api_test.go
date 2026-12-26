package admin

// T511 看板接口的用例（contracts/t511.md 第 1、2、4 节）：预览里的资料范围与服务提示、摘要必须回送与过期冲突、
// 草稿的显式选择与旧草稿拦截、附件可选项与保护删除、缓存清理跳过受保护附件。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tgw/internal/agent"
	"tgw/internal/crypto"
	"tgw/internal/model"
	"tgw/internal/scheduler"
	"tgw/internal/store"
	"tgw/internal/taskexec"
	"tgw/internal/workspace"
)

type contextAPIEnv struct {
	t       *testing.T
	a       *API
	st      *store.Store
	layout  *workspace.Layout
	agentID int64
	proj    *model.Project
}

func newContextAPIEnv(t *testing.T, caps []string) *contextAPIEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC))
	layout, err := workspace.ResolveWithBase(filepath.Join(dir, "base-tgw"), filepath.Join(dir, "base-tmp"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, layout.DBDir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ag, err := st.CreateAgent(ctx, store.AgentInput{Kind: model.KindOpenWorker, Name: "ow", ExePath: "host.exe", Version: "0.1.0-test"})
	if err != nil {
		t.Fatal(err)
	}
	grp, err := st.CreateGroup(ctx, store.GroupInput{ModelName: "ow-model"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.EnableAgent(ctx, ag.ID, store.EnableAgentInput{AckUnattended: true, MainGroupID: grp.ID, BaseURL: "http://127.0.0.1:8787"}); err != nil {
		t.Fatal(err)
	}
	dist := filepath.Join(dir, "dist")
	writeAdminManifest(t, dist, caps)
	sched := scheduler.New(scheduler.Options{
		Store: st, Clock: clock, DataDir: dir, BaseURL: "http://127.0.0.1:8787",
		Layout: layout, ManagedDir: dist,
		StartPipe: func(context.Context, taskexec.PipeSpec) (taskexec.PipeProcess, error) {
			return nil, fmt.Errorf("测试不启动宿主")
		},
	})
	sched.Start()
	t.Cleanup(func() { _ = sched.Close() })
	a := &API{Store: st, Clock: clock, Snap: &model.Holder{}, Scheduler: sched, hub: newHub(), Layout: layout, ManagedDir: dist}
	proj, err := st.CreateProject(ctx, store.ProjectInput{Name: "甲", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return &contextAPIEnv{t: t, a: a, st: st, layout: layout, agentID: ag.ID, proj: proj}
}

func writeAdminManifest(t *testing.T, dir string, caps []string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sum := func(name, content string) string {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
		h := sha256.Sum256([]byte(content))
		return hex.EncodeToString(h[:])
	}
	raw, err := json.Marshal(map[string]any{
		"protocol": 1, "engineVersion": "0.1.0-test", "bridgeVersion": "0.4.0-test",
		"upstreamCommit": strings.Repeat("0", 40),
		"files": map[string]string{
			agent.ManagedHostFile:   sum(agent.ManagedHostFile, "host"),
			agent.ManagedRunnerFile: sum(agent.ManagedRunnerFile, "runner"),
		},
		"capabilities": caps,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, agent.ManagedManifestFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (e *contextAPIEnv) call(h http.HandlerFunc, method, path string, vals map[string]string, body any) (int, map[string]any) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, ok := body.(string)
		if !ok {
			b, err := json.Marshal(body)
			if err != nil {
				e.t.Fatal(err)
			}
			raw = string(b)
		}
		rd = strings.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, rd)
	for k, v := range vals {
		req.SetPathValue(k, v)
	}
	rec := httptest.NewRecorder()
	h(rec, req)
	var out map[string]any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			e.t.Fatalf("%s %s 的响应不是 JSON：%s", method, path, rec.Body.String())
		}
	}
	return rec.Code, out
}

func errCodeOf(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

func (e *contextAPIEnv) addAttachment(name, content string) *model.TaskAttachment {
	e.t.Helper()
	rel, size, err := workspace.SaveAttachment(e.layout, e.proj.UUID, name, strings.NewReader(content))
	if err != nil {
		e.t.Fatal(err)
	}
	att, err := e.st.AddAttachment(context.Background(), store.AttachmentInput{
		ProjectID: &e.proj.ID, FileName: name, RelPath: rel, MimeType: "text/plain", SizeBytes: size,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return att
}

func (e *contextAPIEnv) submitBody(atts []int64, knowledge bool, digest string) map[string]any {
	body := map[string]any{
		"cwd": e.proj.Cwd, "prompt": "读资料", "noSpec": true, "projectId": e.proj.ID, "agentId": e.agentID,
		"attachmentIds": atts, "execution": map[string]any{"allowKnowledge": knowledge},
	}
	if digest != "" {
		body["policyDigest"] = digest
	}
	return body
}

// TestTaskPreviewContextServicesAndDigestFlow：预览回显资料范围（脱敏的服务地址与模型、看不到正文与路径）、
// 给出提示；提交缺摘要 422、摘要过期 409；回送摘要后受理并冻结授权；详情快照带上资料范围与空回执。
func TestTaskPreviewContextServicesAndDigestFlow(t *testing.T) {
	e := newContextAPIEnv(t, []string{"application_callbacks", "context_tools"})
	ctx := context.Background()
	att := e.addAttachment("资料.txt", "甲的资料 MARK-CONTEXT")
	// 配置嵌入与重排（不建索引）：预览只展示脱敏的目标，不调用服务。
	if _, _, err := e.st.SaveRAGModelConfig(ctx, model.RAGModelEmbedding, model.RAGModelConfigInput{BaseURL: "http://127.0.0.1:9001/v1", Model: "bge-m3", APIKey: "sk-secret-embed"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.st.SaveRAGModelConfig(ctx, model.RAGModelRerank, model.RAGModelConfigInput{BaseURL: "http://127.0.0.1:9002/v1", Model: "bge-rerank", APIKey: "sk-secret-rerank"}); err != nil {
		t.Fatal(err)
	}
	code, out := e.call(e.a.previewTask, http.MethodPost, "/api/tasks/preview", nil, e.submitBody([]int64{att.ID}, true, ""))
	if code != http.StatusOK {
		t.Fatalf("预览应 200：%d %v", code, out)
	}
	raw, _ := json.Marshal(out)
	for _, leak := range []string{"MARK-CONTEXT", "sk-secret-embed", "sk-secret-rerank", e.layout.CurrentTmpDir()} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("预览不应带出正文、凭据或路径 %q：%s", leak, raw)
		}
	}
	cp, _ := out["context"].(map[string]any)
	atts, _ := cp["attachments"].([]any)
	kn, _ := cp["knowledge"].(map[string]any)
	if len(atts) != 1 || atts[0].(map[string]any)["id"] != float64(att.ID) || atts[0].(map[string]any)["name"] != "资料.txt" || atts[0].(map[string]any)["size"] != float64(att.SizeBytes) {
		t.Errorf("预览的资料附件不符：%v", cp)
	}
	if kn["enabled"] != true || fmt.Sprint(kn["scopes"]) != "[project global]" {
		t.Errorf("预览的知识库范围应为固定的项目与全局：%v", kn)
	}
	emb, _ := kn["embedding"].(map[string]any)
	rr, _ := kn["rerank"].(map[string]any)
	if emb["origin"] != "http://127.0.0.1:9001" || emb["model"] != "bge-m3" || rr["origin"] != "http://127.0.0.1:9002" || rr["model"] != "bge-rerank" {
		t.Errorf("预览的服务标识应脱敏到 origin 与模型：%v %v", emb, rr)
	}
	warnings, _ := out["warnings"].([]any)
	joined := fmt.Sprint(warnings)
	if !strings.Contains(joined, "查询词") || !strings.Contains(joined, "推理上游") {
		t.Errorf("开启知识库时应提示数据去向：%v", warnings)
	}
	digest, _ := out["policyDigest"].(string)
	if digest == "" {
		t.Fatal("开启资料能力的预览应给出 policyDigest")
	}

	// 缺摘要：422 policy_digest_required，不落任务。
	code, out = e.call(e.a.createTask, http.MethodPost, "/api/tasks", nil, e.submitBody([]int64{att.ID}, true, ""))
	if code != http.StatusUnprocessableEntity || errCodeOf(out) != "policy_digest_required" {
		t.Fatalf("缺摘要应 422 policy_digest_required：%d %v", code, out)
	}
	// 摘要过期（预览之后配置变了）：409 policy_digest_mismatch。
	if _, _, err := e.st.SaveRAGModelConfig(ctx, model.RAGModelEmbedding, model.RAGModelConfigInput{BaseURL: "http://127.0.0.1:9001/v1", Model: "bge-m3-v2", APIKey: "sk-secret-embed"}); err != nil {
		t.Fatal(err)
	}
	code, out = e.call(e.a.createTask, http.MethodPost, "/api/tasks", nil, e.submitBody([]int64{att.ID}, true, digest))
	if code != http.StatusConflict || errCodeOf(out) != "policy_digest_mismatch" {
		t.Fatalf("服务范围变化后旧摘要应 409 policy_digest_mismatch：%d %v", code, out)
	}
	if tasks, _, err := e.st.ListTasks(ctx, store.TaskFilter{}); err != nil || len(tasks) != 0 {
		t.Fatalf("失败的提交不应落任务：%d %v", len(tasks), err)
	}
	// 重新预览后提交成功；任务、附件归属、本轮绑定与逐项授权一起落库。
	_, out = e.call(e.a.previewTask, http.MethodPost, "/api/tasks/preview", nil, e.submitBody([]int64{att.ID}, true, ""))
	digest, _ = out["policyDigest"].(string)
	code, out = e.call(e.a.createTask, http.MethodPost, "/api/tasks", nil, e.submitBody([]int64{att.ID}, true, digest))
	if code != http.StatusAccepted {
		t.Fatalf("回送摘要后应受理：%d %v", code, out)
	}
	id := int64(out["id"].(float64))
	task, err := e.st.GetTask(ctx, id)
	if err != nil || task.ProjectID == nil || *task.ProjectID != e.proj.ID {
		t.Fatalf("任务不符：%+v %v", task, err)
	}
	if got, _ := e.st.GetAttachment(ctx, att.ID); got.TaskID == nil || *got.TaskID != id {
		t.Errorf("所选附件应归到任务上：%+v", got)
	}
	b, err := e.st.GetWorkerBindingTx(ctx, nil, id, 1)
	if err != nil || b == nil || b.ContextPolicy == "" || b.ContextDigest == "" {
		t.Fatalf("本轮绑定应冻结资料授权：%+v %v", b, err)
	}
	rows, err := e.st.GetWorkerContextAttachmentsTx(ctx, nil, id, 1, false)
	if err != nil || len(rows) != 1 || rows[0].AttachmentID != att.ID {
		t.Fatalf("逐项授权应落库：%+v %v", rows, err)
	}
	// 详情快照的 execution.context 与 contextReceipts。
	snap, err := e.a.Scheduler.ExecutionSnapshot(ctx, id)
	if err != nil || snap == nil || snap.Context == nil || len(snap.Context.Attachments) != 1 || !snap.Context.Knowledge.Enabled || snap.ContextReceipts == nil || len(snap.ContextReceipts) != 0 {
		t.Errorf("详情快照应带当前资料范围与空的跨轮回执：%+v %v", snap, err)
	}
}

// TestDraftAttachmentSelectionAndLegacyDraft：草稿的显式选择（保存、省略保留、[] 清空、null 回到未选择）、
// 预览只认服务端保存的选择、旧草稿有关联附件却从未选择时拒绝受管调度、调度回送批次摘要、同一附件不能分给两个任务。
func TestDraftAttachmentSelectionAndLegacyDraft(t *testing.T) {
	e := newContextAPIEnv(t, []string{"application_callbacks", "context_tools"})
	ctx := context.Background()
	attA := e.addAttachment("a.txt", "甲的资料 A")
	attB := e.addAttachment("b.txt", "甲的资料 B")
	pv := map[string]string{"id": fmt.Sprint(e.proj.ID)}

	// 创建草稿：显式选择两个附件。
	code, out := e.call(e.a.createProjectDraft, http.MethodPost, "/api/projects/{id}/drafts", pv, map[string]any{
		"prompt": "草稿任务", "noSpec": true, "agentId": e.agentID, "attachmentIds": []int64{attB.ID, attA.ID},
	})
	if code != http.StatusCreated {
		t.Fatalf("建草稿应 201：%d %v", code, out)
	}
	draftID := int64(out["id"].(float64))
	sel, _ := out["attachmentIds"].([]any)
	if len(sel) != 2 || sel[0] != float64(attA.ID) || sel[1] != float64(attB.ID) {
		t.Errorf("草稿保存的选择应排序后原样返回：%v", out["attachmentIds"])
	}
	// 预览：只从服务端读已保存的选择（请求体里的 attachmentIds 被忽略）。
	code, out = e.call(e.a.previewTask, http.MethodPost, "/api/tasks/preview", nil, map[string]any{
		"projectId": e.proj.ID, "draftId": draftID, "prompt": "草稿任务", "noSpec": true,
		"attachmentIds": []int64{}, "execution": map[string]any{},
	})
	if code != http.StatusOK {
		t.Fatalf("草稿预览应 200：%d %v", code, out)
	}
	cp, _ := out["context"].(map[string]any)
	if atts, _ := cp["attachments"].([]any); len(atts) != 2 {
		t.Errorf("草稿预览应列出保存的两个选择，而不是请求体里的空数组：%v", cp)
	}
	digest, _ := out["policyDigest"].(string)
	if digest == "" || out["source"] != "draft" {
		t.Errorf("草稿预览应给出批次摘要：%v", out)
	}
	// 省略 attachmentIds 的修订保留原选择；其它字段照常更新。
	code, out = e.call(e.a.patchProjectDraft, http.MethodPatch, "/api/projects/{id}/drafts/{draftId}", map[string]string{
		"id": fmt.Sprint(e.proj.ID), "draftId": fmt.Sprint(draftID),
	}, map[string]any{"title": "改标题", "prompt": "草稿任务", "noSpec": true, "priority": "high"})
	if code != http.StatusOK {
		t.Fatalf("修订草稿应 200：%d %v", code, out)
	}
	if sel, _ := out["attachmentIds"].([]any); len(sel) != 2 {
		t.Errorf("省略 attachmentIds 应保留原选择：%v", out["attachmentIds"])
	}
	// [] 清空选择。
	code, out = e.call(e.a.patchProjectDraft, http.MethodPatch, "/api/projects/{id}/drafts/{draftId}", map[string]string{
		"id": fmt.Sprint(e.proj.ID), "draftId": fmt.Sprint(draftID),
	}, map[string]any{"title": "改标题", "prompt": "草稿任务", "noSpec": true, "attachmentIds": []int64{}})
	if code != http.StatusOK {
		t.Fatalf("清空选择应 200：%d %v", code, out)
	}
	if sel, ok := out["attachmentIds"].([]any); !ok || len(sel) != 0 {
		t.Errorf("显式空数组应保存为空：%v", out["attachmentIds"])
	}
	// 非法选择：重复、负数、跨项目。
	other, err := e.st.CreateProject(ctx, store.ProjectInput{Name: "乙", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	rel, size, err := workspace.SaveAttachment(e.layout, other.UUID, "y.txt", strings.NewReader("乙的资料"))
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := e.st.AddAttachment(ctx, store.AttachmentInput{ProjectID: &other.ID, FileName: "y.txt", RelPath: rel, MimeType: "text/plain", SizeBytes: size})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []any{[]int64{attA.ID, attA.ID}, []int64{-1}, []int64{foreign.ID}} {
		code, out = e.call(e.a.patchProjectDraft, http.MethodPatch, "/api/projects/{id}/drafts/{draftId}", map[string]string{
			"id": fmt.Sprint(e.proj.ID), "draftId": fmt.Sprint(draftID),
		}, map[string]any{"title": "改标题", "prompt": "草稿任务", "noSpec": true, "attachmentIds": bad})
		if code != http.StatusUnprocessableEntity {
			t.Errorf("非法选择 %v 应 422：%d %v", bad, code, out)
		}
	}
	// null 回到尚未显式选择。
	code, out = e.call(e.a.patchProjectDraft, http.MethodPatch, "/api/projects/{id}/drafts/{draftId}", map[string]string{
		"id": fmt.Sprint(e.proj.ID), "draftId": fmt.Sprint(draftID),
	}, `{"title":"改标题","prompt":"草稿任务","noSpec":true,"attachmentIds":null}`)
	if code != http.StatusOK || out["attachmentIds"] != nil {
		t.Errorf("null 应回到尚未显式选择：%d %v", code, out["attachmentIds"])
	}

	// 旧草稿：有挂了附件的记录，但从未显式选择。受管预览要明确拒绝；保存 [] 后可以调度。
	legacy, err := e.st.CreateDraft(ctx, e.proj.ID, nil, store.DraftInput{UserPrompt: "旧草稿", NoSpec: true, AgentID: &e.agentID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().ExecContext(ctx, "UPDATE task_attachments SET draft_id = ? WHERE id = ?", legacy.ID, attA.ID); err != nil {
		t.Fatal(err)
	}
	code, out = e.call(e.a.previewTask, http.MethodPost, "/api/tasks/preview", nil, map[string]any{
		"projectId": e.proj.ID, "draftId": legacy.ID, "prompt": "旧草稿", "noSpec": true,
	})
	if code != http.StatusUnprocessableEntity || errCodeOf(out) != "execution_invalid" {
		t.Fatalf("旧草稿有关联附件却未选择时受管预览应 422：%d %v", code, out)
	}
	code, out = e.call(e.a.patchProjectDraft, http.MethodPatch, "/api/projects/{id}/drafts/{draftId}", map[string]string{
		"id": fmt.Sprint(e.proj.ID), "draftId": fmt.Sprint(legacy.ID),
	}, map[string]any{"title": "旧草稿", "prompt": "旧草稿", "noSpec": true, "attachmentIds": []int64{}})
	if code != http.StatusOK {
		t.Fatalf("显式保存空选择应成功：%d %v", code, out)
	}
	code, out = e.call(e.a.previewTask, http.MethodPost, "/api/tasks/preview", nil, map[string]any{
		"projectId": e.proj.ID, "draftId": legacy.ID, "prompt": "旧草稿", "noSpec": true,
	})
	if code != http.StatusOK {
		t.Fatalf("显式选择后应能预览：%d %v", code, out)
	}
	if cp, _ := out["context"].(map[string]any); len(cp["attachments"].([]any)) != 0 {
		t.Errorf("显式空选择应没有附件授权：%v", cp)
	}
	// 给刚建的第一条草稿保存选择：attB 由草稿持有；两份草稿都选 attB 时整批冲突回滚（409，不留任务）。
	if _, err := e.st.DB().ExecContext(ctx, "UPDATE task_attachments SET draft_id = NULL WHERE id = ?", attA.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{draftID} {
		code, out = e.call(e.a.patchProjectDraft, http.MethodPatch, "/api/projects/{id}/drafts/{draftId}", map[string]string{
			"id": fmt.Sprint(e.proj.ID), "draftId": fmt.Sprint(id),
		}, map[string]any{"title": "改标题", "prompt": "草稿任务", "noSpec": true, "attachmentIds": []int64{attB.ID}})
		if code != http.StatusOK {
			t.Fatalf("给草稿选 attB 应成功：%d %v", code, out)
		}
	}
	// 旧草稿也选 attB（attB 目前挂在草稿一上，选不上 → 在保存时就被挡住）；改成 attA 再把 attA 也改成未归属后选 attB 来制造批量冲突。
	second, err := e.st.CreateDraft(ctx, e.proj.ID, nil, store.DraftInput{UserPrompt: "第二份", NoSpec: true, AgentID: &e.agentID, AttachmentIDs: []int64{}})
	if err != nil {
		t.Fatal(err)
	}
	// 两份草稿都在保存后指向同一附件（直接改库模拟历史状态），批量调度时受理事务只能成功一个。
	if _, err := e.st.DB().ExecContext(ctx, "UPDATE task_drafts SET attachment_ids = ? WHERE id = ?", fmt.Sprintf("[%d]", attB.ID), second.ID); err != nil {
		t.Fatal(err)
	}
	previewBody := map[string]any{"projectId": e.proj.ID, "draftId": draftID, "prompt": "草稿任务", "noSpec": true}
	_, out = e.call(e.a.previewTask, http.MethodPost, "/api/tasks/preview", nil, previewBody)
	digestOne, _ := out["policyDigest"].(string)
	_, out = e.call(e.a.previewTask, http.MethodPost, "/api/tasks/preview", nil, map[string]any{
		"projectId": e.proj.ID, "draftId": second.ID, "prompt": "第二份", "noSpec": true,
	})
	digestTwo, _ := out["policyDigest"].(string)
	dispatch := func(ids []int64, digests map[string]string) (int, map[string]any) {
		dm := map[string]string{}
		for k, v := range digests {
			dm[k] = v
		}
		return e.call(e.a.dispatchProjectDrafts, http.MethodPost, "/api/projects/{id}/drafts/dispatch", pv, map[string]any{
			"draftIds": ids, "policyDigests": dm,
		})
	}
	keys := map[string]string{fmt.Sprint(draftID): digestOne, fmt.Sprint(second.ID): digestTwo}
	// 缺摘要：422。
	if code, out = dispatch([]int64{draftID}, nil); code != http.StatusUnprocessableEntity || errCodeOf(out) != "policy_digest_required" {
		t.Fatalf("开启资料能力的草稿调度缺摘要应 422：%d %v", code, out)
	}
	// 两份草稿抢同一个附件：整批冲突 409，两份都不转正、任务 0 条、授权 0 条。
	code, out = dispatch([]int64{draftID, second.ID}, keys)
	if code != http.StatusConflict {
		t.Fatalf("同一附件在一批里分给两个任务应 409：%d %v", code, out)
	}
	if tasks, _, err := e.st.ListTasks(ctx, store.TaskFilter{}); err != nil || len(tasks) != 0 {
		t.Fatalf("失败的批次不应留下任务：%d %v", len(tasks), err)
	}
	for _, did := range []int64{draftID, second.ID} {
		d, _ := e.st.GetDraft(ctx, did)
		if d.Status != model.DraftStatusDraft {
			t.Errorf("失败的批次不应转正草稿 %d：%s", did, d.Status)
		}
	}
	// 只调度一份：成功，附件归到任务上。
	code, out = dispatch([]int64{draftID}, map[string]string{fmt.Sprint(draftID): digestOne})
	if code != http.StatusAccepted {
		t.Fatalf("草稿调度应 202：%d %v", code, out)
	}
	items, _ := out["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("应转正一份草稿：%v", out)
	}
	taskID := int64(items[0].(map[string]any)["id"].(float64))
	if got, _ := e.st.GetAttachment(ctx, attB.ID); got.TaskID == nil || *got.TaskID != taskID {
		t.Errorf("草稿所选附件应归到任务上：%+v", got)
	}
}

// TestAttachmentAvailabilityProtectionAndCacheClean：附件列表给出受管可用性与不可用原因；仍被受管任务使用的
// 附件不能显式删除（409 attachment_in_use）；缓存清理保留受保护文件并报告跳过数，其它文件照常清理。
func TestAttachmentAvailabilityProtectionAndCacheClean(t *testing.T) {
	e := newContextAPIEnv(t, []string{"application_callbacks", "context_tools"})
	ctx := context.Background()
	good := e.addAttachment("good.txt", "可以给受管任务的文本")
	binRel, binSize, err := workspace.SaveAttachment(e.layout, e.proj.UUID, "bin.dat", strings.NewReader("a\x00b"))
	if err != nil {
		t.Fatal(err)
	}
	binAtt, err := e.st.AddAttachment(ctx, store.AttachmentInput{ProjectID: &e.proj.ID, FileName: "bin.dat", RelPath: binRel, MimeType: "application/octet-stream", SizeBytes: binSize})
	if err != nil {
		t.Fatal(err)
	}
	gone := e.addAttachment("gone.txt", "马上被清掉")
	goneAbs, _ := workspace.AttachmentAbsPath(e.layout, gone.RelPath)
	if err := os.Remove(goneAbs); err != nil {
		t.Fatal(err)
	}
	// 列表：可用 / 非文本 / 文件不存在。
	pv := map[string]string{"id": fmt.Sprint(e.proj.ID)}
	code, out := e.call(e.a.listProjectAttachments, http.MethodGet, "/api/projects/{id}/attachments", pv, nil)
	if code != http.StatusOK {
		t.Fatalf("附件列表应 200：%d %v", code, out)
	}
	byID := map[float64]map[string]any{}
	for _, it := range out["items"].([]any) {
		m := it.(map[string]any)
		byID[m["id"].(float64)] = m
	}
	if byID[float64(good.ID)]["available"] != true {
		t.Errorf("文本附件应可用：%v", byID[float64(good.ID)])
	}
	if byID[float64(binAtt.ID)]["available"] != false || !strings.Contains(fmt.Sprint(byID[float64(binAtt.ID)]["unavailableReason"]), "文本") {
		t.Errorf("含 NUL 的二进制附件应不可用并说明原因：%v", byID[float64(binAtt.ID)])
	}
	if byID[float64(gone.ID)]["available"] != false || !strings.Contains(fmt.Sprint(byID[float64(gone.ID)]["unavailableReason"]), "不存在") {
		t.Errorf("已清理的附件应不可用并提示重新上传：%v", byID[float64(gone.ID)])
	}
	// 受管任务占用 good 之后：显式删除 409，缓存清理跳过它并保留文件，未受保护的照常清理。
	// 这个夹具的宿主是文本占位：调度循环一转起来，启动就失败、任务被判为 failed，未要求验收的任务随即
	// 不再占用附件。这里让任务要求人工验收——验收未结的任务即使执行失败，资料授权仍然受保护
	// （判定见 protectedContextAttachmentsSQL），用例于是不取决于调度循环与断言谁先执行。
	digestBody := e.submitBody([]int64{good.ID}, false, "")
	digestBody["acceptance"] = map[string]any{"mode": "manual", "criteria": []string{"交付说明齐全"}}
	digestBody["requireAcceptance"] = true
	_, out = e.call(e.a.previewTask, http.MethodPost, "/api/tasks/preview", nil, digestBody)
	digestBody["policyDigest"] = out["policyDigest"]
	code, out = e.call(e.a.createTask, http.MethodPost, "/api/tasks", nil, digestBody)
	if code != http.StatusAccepted {
		t.Fatalf("受理带附件的受管任务应 202：%d %v", code, out)
	}
	// 等调度循环把这次受理之后的那一轮跑完：此后任务已经 failed，下面的保护断言针对的是「验收未结」。
	e.a.Scheduler.(interface{ Tick() }).Tick()
	delVals := map[string]string{"id": fmt.Sprint(e.proj.ID), "attId": fmt.Sprint(good.ID)}
	code, out = e.call(e.a.deleteProjectAttachment, http.MethodDelete, "/api/projects/{id}/attachments/{attId}", delVals, nil)
	if code != http.StatusConflict || errCodeOf(out) != "attachment_in_use" {
		t.Fatalf("仍被受管任务使用的附件删除应 409 attachment_in_use：%d %v", code, out)
	}
	extra := e.addAttachment("extra.txt", "没人使用的附件")
	extraAbs, _ := workspace.AttachmentAbsPath(e.layout, extra.RelPath)
	goodAbs, _ := workspace.AttachmentAbsPath(e.layout, good.RelPath)
	if _, err := os.Stat(goodAbs); err != nil {
		t.Fatalf("前置：受保护附件文件应在：%v", err)
	}
	code, out = e.call(e.a.cleanSystemCache, http.MethodPost, "/api/system/cache/clean", nil, map[string]any{"all": true})
	if code != http.StatusOK {
		t.Fatalf("清理缓存应 200：%d %v", code, out)
	}
	if out["skippedAttachments"] != float64(1) {
		t.Errorf("应报告跳过 1 个受保护附件：%v", out)
	}
	if _, err := os.Stat(goodAbs); err != nil {
		t.Errorf("受保护的附件文件不应被清理：%v", err)
	}
	if _, err := os.Stat(extraAbs); !os.IsNotExist(err) {
		t.Errorf("未受保护的附件文件应被清理：%v", err)
	}
	// 不受保护的附件可以直接删除。
	delVals["attId"] = fmt.Sprint(extra.ID)
	if code, out = e.call(e.a.deleteProjectAttachment, http.MethodDelete, "/api/projects/{id}/attachments/{attId}", delVals, nil); code != http.StatusOK {
		t.Errorf("未受保护的附件应能删除：%d %v", code, out)
	}
}

// TestMixedOldAndManagedDraftAttachments：同一批草稿里旧 agent 与受管草稿混排。旧 agent 草稿仍按原草稿绑定
// 把附件挂到任务上并把路径注入提示词；受管草稿只授权显式选择的附件，不挪用草稿上未选择的附件，
// 提示词里也不出现附件路径。受管草稿需要回送摘要，旧 agent 草稿不需要。
func TestMixedOldAndManagedDraftAttachments(t *testing.T) {
	e := newContextAPIEnv(t, []string{"application_callbacks", "context_tools"})
	ctx := context.Background()
	managedAtt := e.addAttachment("managed.txt", "受管草稿显式选择的资料")
	oldAgent, err := e.st.CreateAgent(ctx, store.AgentInput{Kind: model.KindClaudeCode, Name: "claude", ExePath: "claude.cmd", Version: "1.0"})
	if err != nil {
		t.Fatal(err)
	}
	oldGroup, err := e.st.CreateGroup(ctx, store.GroupInput{ModelName: "old-model"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.st.EnableAgent(ctx, oldAgent.ID, store.EnableAgentInput{AckUnattended: true, MainGroupID: oldGroup.ID, BaseURL: "http://127.0.0.1:8787"}); err != nil {
		t.Fatal(err)
	}
	oldDraft, err := e.st.CreateDraft(ctx, e.proj.ID, nil, store.DraftInput{
		Title: "旧 agent 草稿", UserPrompt: "旧 agent 草稿任务", NoSpec: true, AgentID: &oldAgent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	rel, size, err := workspace.SaveAttachment(e.layout, e.proj.UUID, "old.txt", strings.NewReader("旧 agent 的附件"))
	if err != nil {
		t.Fatal(err)
	}
	oldAtt, err := e.st.AddAttachment(ctx, store.AttachmentInput{
		ProjectID: &e.proj.ID, DraftID: &oldDraft.ID, FileName: "old.txt", RelPath: rel, MimeType: "text/plain", SizeBytes: size,
	})
	if err != nil {
		t.Fatal(err)
	}
	managedDraft, err := e.st.CreateDraft(ctx, e.proj.ID, nil, store.DraftInput{
		Title: "受管草稿", UserPrompt: "受管草稿任务", NoSpec: true, AgentID: &e.agentID,
		AttachmentIDs: []int64{managedAtt.ID},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 只预览受管草稿：旧 agent 草稿不需要摘要。
	code, out := e.call(e.a.previewTask, http.MethodPost, "/api/tasks/preview", nil, map[string]any{
		"projectId": e.proj.ID, "draftId": managedDraft.ID, "prompt": "受管草稿任务", "noSpec": true,
	})
	if code != http.StatusOK {
		t.Fatalf("受管草稿预览失败：%d %v", code, out)
	}
	digest, _ := out["policyDigest"].(string)
	if digest == "" {
		t.Fatalf("受管草稿预览应返回摘要：%v", out)
	}
	if cp, _ := out["context"].(map[string]any); cp == nil || len(cp["attachments"].([]any)) != 1 {
		t.Fatalf("受管草稿预览应只列显式选择的附件：%v", out["context"])
	}

	pv := map[string]string{"id": fmt.Sprint(e.proj.ID)}
	code, out = e.call(e.a.dispatchProjectDrafts, http.MethodPost, "/api/projects/{id}/drafts/dispatch", pv, map[string]any{
		"draftIds":      []int64{oldDraft.ID, managedDraft.ID},
		"policyDigests": map[string]string{fmt.Sprint(managedDraft.ID): digest},
	})
	if code != http.StatusAccepted {
		t.Fatalf("旧 agent 与受管草稿混批调度应 202：%d %v", code, out)
	}
	items, _ := out["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("混批应转正两份草稿：%v", out)
	}
	tasks, _, err := e.st.ListTasks(ctx, store.TaskFilter{})
	if err != nil || len(tasks) != 2 {
		t.Fatalf("应落库 2 个任务：%d %v", len(tasks), err)
	}
	var oldTask, managedTask *model.Task
	for _, task := range tasks {
		switch {
		case strings.HasPrefix(task.UserPrompt, "旧 agent 草稿任务"):
			oldTask = task
		case strings.HasPrefix(task.UserPrompt, "受管草稿任务"):
			managedTask = task
		}
	}
	if oldTask == nil || managedTask == nil {
		t.Fatalf("任务描述不符：%+v", tasks)
	}
	if !strings.Contains(oldTask.FullPrompt, "old.txt") || strings.Contains(oldTask.FullPrompt, "managed.txt") {
		t.Errorf("旧 agent 任务提示词应只带自己的附件路径：%q", oldTask.FullPrompt)
	}
	if strings.Contains(managedTask.FullPrompt, "managed.txt") || strings.Contains(managedTask.FullPrompt, "old.txt") {
		t.Errorf("受管任务提示词不应出现附件路径：%q", managedTask.FullPrompt)
	}
	if got, _ := e.st.GetAttachment(ctx, oldAtt.ID); got.TaskID == nil || *got.TaskID != oldTask.ID {
		t.Errorf("旧 agent 草稿的附件应改挂到旧任务上：%+v", got)
	}
	if got, _ := e.st.GetAttachment(ctx, managedAtt.ID); got.TaskID == nil || *got.TaskID != managedTask.ID || got.DraftID != nil {
		t.Errorf("受管草稿所选附件应归到受管任务且脱离草稿：%+v", got)
	}
	var count int
	if err := e.st.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM worker_bindings WHERE task_id = ?", managedTask.ID).Scan(&count); err != nil || count != 1 {
		t.Errorf("受管任务应冻结本轮绑定：%d %v", count, err)
	}
	if err := e.st.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM worker_bindings WHERE task_id = ?", oldTask.ID).Scan(&count); err != nil || count != 0 {
		t.Errorf("旧 agent 任务不应有受管绑定：%d %v", count, err)
	}
	if err := e.st.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM worker_context_attachments WHERE task_id = ? AND attachment_id = ?", managedTask.ID, managedAtt.ID).Scan(&count); err != nil || count != 1 {
		t.Errorf("受管任务应逐项授权所选附件：%d %v", count, err)
	}
	if err := e.st.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM worker_context_attachments WHERE task_id = ? AND attachment_id = ?", managedTask.ID, oldAtt.ID).Scan(&count); err != nil || count != 0 {
		t.Errorf("受管任务不应拿到旧草稿的附件授权：%d %v", count, err)
	}
}
