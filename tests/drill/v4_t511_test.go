package drill

// T511 的真实演练：真实 TGW 进程 + 发行包里的真实宿主与 runner，经 TGW 的网关打到脚本化假上游。
// 用隔离的项目甲、乙（同标题、同查询词、不同的合成标记）与一篇全局文档，甲有两个同名文本附件、只选其中一个
// （contracts/t511.md 第 5 节「真实宿主与看板」）。假上游在给出下一步之前核对已经收到的工具结果：
// 必须有所选附件片段与甲、全局的实际结果，没有乙与未选中附件的标记。
//
// 每个用例独立的数据目录、端口与状态目录，不碰使用者正在运行的实例，也不改 dist/ 本身。发行包不在时跳过。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
)

// 合成标记：只用于测试，不是真实资料。
const (
	t511AttSelected   = "MARK-ATT-SELECTED-JIA"
	t511AttUnselected = "MARK-ATT-UNSELECTED"
	t511DocJia        = "MARK-DOC-JIA"
	t511DocYi         = "MARK-DOC-YI"
	t511DocGlobal     = "MARK-DOC-GLOBAL"
)

var t511Markers = []string{t511AttSelected, t511AttUnselected, t511DocJia, t511DocYi, t511DocGlobal}

var t511ContextTools = []string{"context__attachment", "context__search"}

func (w *managedWorld) createProject(t *testing.T, name string) int64 {
	t.Helper()
	var v struct {
		ID int64 `json:"id"`
	}
	r := w.g.api(http.MethodPost, "/api/projects", map[string]any{"name": name, "cwd": t.TempDir()}, &v)
	if r.status >= 300 || v.ID == 0 {
		t.Fatalf("建项目失败：status=%d body=%s", r.status, r.body)
	}
	return v.ID
}

// upload 走真实的多部分表单上传接口（字段 file）。
func (w *managedWorld) upload(t *testing.T, project int64, name, content string) int64 {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/projects/%d/attachments", w.g.base, project), &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-TGW-Session", w.g.token)
	res, err := w.g.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var buf2 bytes.Buffer
	_, _ = buf2.ReadFrom(res.Body)
	var v struct {
		ID int64 `json:"id"`
	}
	if res.StatusCode >= 300 || json.Unmarshal(buf2.Bytes(), &v) != nil || v.ID == 0 {
		t.Fatalf("上传附件失败：status=%d body=%s", res.StatusCode, buf2.String())
	}
	return v.ID
}

// addDoc 写一篇知识库文档；project 为 0 时是全局文档。
func (w *managedWorld) addDoc(t *testing.T, project int64, title, content string) int64 {
	t.Helper()
	body := map[string]any{"title": title, "content": content}
	if project != 0 {
		body["projectId"] = project
	}
	var v struct {
		ID int64 `json:"id"`
	}
	r := w.g.api(http.MethodPost, "/api/rag/documents", body, &v)
	if r.status >= 300 || v.ID == 0 {
		t.Fatalf("写知识库文档失败：status=%d body=%s", r.status, r.body)
	}
	return v.ID
}

// submitContext 提交带资料授权的受管任务：先预览拿到摘要（在原摘要之外绑定资料摘要），再回送摘要。
func (w *managedWorld) submitContext(t *testing.T, cwd string, project int64, prompt string, execution map[string]any, atts []int64) int64 {
	t.Helper()
	body := map[string]any{"agentId": w.agent, "cwd": cwd, "prompt": prompt, "noSpec": true, "projectId": project,
		"attachmentIds": atts, "execution": execution}
	var preview struct {
		Context      json.RawMessage `json:"context"`
		PolicyDigest string          `json:"policyDigest"`
	}
	if r := w.g.api(http.MethodPost, "/api/tasks/preview", body, &preview); r.status != http.StatusOK || preview.PolicyDigest == "" {
		t.Fatalf("预览带资料的任务失败：status=%d body=%s", r.status, r.body)
	}
	for _, leak := range t511Markers {
		if strings.Contains(string(preview.Context), leak) {
			t.Fatalf("预览的资料范围不应带正文：%s", preview.Context)
		}
	}
	body["policyDigest"] = preview.PolicyDigest
	var created struct {
		ID int64 `json:"id"`
	}
	r := w.g.api(http.MethodPost, "/api/tasks", body, &created)
	if r.status >= 300 || created.ID == 0 {
		t.Fatalf("提交带资料的任务失败：status=%d body=%s", r.status, r.body)
	}
	return created.ID
}

func (w *managedWorld) restrict(t *testing.T, id int64, req model.ExecutionRestrict) (int, []byte, *model.ExecutionSnapshot) {
	t.Helper()
	var snap model.ExecutionSnapshot
	r := w.g.api(http.MethodPost, fmt.Sprintf("/api/tasks/%d/execution/restrict", id), req, &snap)
	return r.status, r.body, &snap
}

func (w *managedWorld) reconcile(t *testing.T, id int64, req model.ExecutionDecision) (int, []byte, *model.ExecutionSnapshot) {
	t.Helper()
	var snap model.ExecutionSnapshot
	r := w.g.api(http.MethodPost, fmt.Sprintf("/api/tasks/%d/execution/interactions/reconcile", id), req, &snap)
	return r.status, r.body, &snap
}

// stderrTail 取任务最近一代宿主的标准错误末尾（启动失败时看原因）。
func (w *managedWorld) stderrTail(t *testing.T, id int64) string {
	t.Helper()
	var tail string
	_ = w.openDB(t).QueryRow("SELECT stderr_tail FROM worker_runs WHERE task_id=? ORDER BY generation DESC LIMIT 1", id).Scan(&tail)
	return tail
}

func (w *managedWorld) cleanCache(t *testing.T) (skipped float64) {
	t.Helper()
	var out map[string]any
	r := w.g.api(http.MethodPost, "/api/system/cache/clean", map[string]any{"all": true}, &out)
	if r.status != http.StatusOK {
		t.Fatalf("清理缓存失败：status=%d body=%s", r.status, r.body)
	}
	v, _ := out["skippedAttachments"].(float64)
	return v
}

func hasAll(have []string, want ...string) bool {
	for _, w := range want {
		found := false
		for _, h := range have {
			if h == w {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func hasNone(have []string, ban ...string) bool {
	for _, b := range ban {
		for _, h := range have {
			if h == b {
				return false
			}
		}
	}
	return true
}

func t511ReportExecution() map[string]any {
	return map[string]any{"readRoots": []string{"."}, "writeRoots": []string{"reports"}, "createRoots": []string{"reports"},
		"requiredFiles": []model.RequiredFile{{Path: "reports/summary.md", Change: model.ChangeCreate}}, "allowKnowledge": true}
}

// TestV4DrillManagedT511ContextDelivery：完整包上「附件 + 知识库」的组合。模型先读选中的附件、再检索；
// 假上游核对已收到真实的资料结果（有所选附件片段与甲、全局文档，没有乙与未选中附件），才给出写请求。
// 交付的独立检查：报告正文含三处合成标记，回执与可用性、工具组合、附件占用逐项核对。
func TestV4DrillManagedT511ContextDelivery(t *testing.T) {
	skipLegacyScheduler(t)
	const report = "reports/summary.md"
	gate := []string{t511AttSelected, t511DocJia, t511DocGlobal}
	ban := []string{t511AttUnselected, t511DocYi}
	steps := map[int]scriptStep{}
	w := newManagedWorldMarks(t, steps, t511Markers, tgwBin)
	jia := w.createProject(t, "甲")
	yi := w.createProject(t, "乙")
	sel := w.upload(t, jia, "notes.txt", "甲的附件正文 "+t511AttSelected+"：交付要求见知识库。")
	un := w.upload(t, jia, "notes.txt", "未选中的同名附件 "+t511AttUnselected)
	w.addDoc(t, jia, "交付要求", "甲的交付要求 "+t511DocJia+"：报告须列出输入版本。")
	w.addDoc(t, yi, "交付要求", "交付要求 交付要求 交付要求 "+t511DocYi+"：乙的内容。")
	w.addDoc(t, 0, "交付要求", "全局的交付要求 "+t511DocGlobal+"：通用报告须列出来源。")
	steps[1] = scriptStep{Kind: "tool", Calls: []scriptedCall{{ID: "read-att", Name: "context__attachment", Args: map[string]any{"id": sel}}}}
	steps[2] = scriptStep{Kind: "tool", Calls: []scriptedCall{{ID: "search", Name: "context__search", Args: map[string]any{"query": "交付要求", "limit": 5}}}}
	steps[3] = scriptStep{Kind: "tool", Require: gate, Forbid: ban, Calls: []scriptedCall{{ID: "write", Name: "project__create",
		Args: map[string]any{"path": report, "content": "报告：" + t511AttSelected + " / " + t511DocJia + " / " + t511DocGlobal}}}}
	steps[4] = scriptStep{Kind: "text", Require: gate, Forbid: ban, Text: "报告已交付。"}

	cwd := t.TempDir()
	id := w.submitContext(t, cwd, jia, "依据资料写报告", t511ReportExecution(), []int64{sel})
	if task, ok := w.waitTaskState(t, id, "done", 60*time.Second); !ok {
		t.Fatalf("任务未完成：%s %v\n上游请求 %+v\n宿主事件 %+v\n宿主 stderr：%s", task.State, task.FailureReason, w.up.calls(), w.workerFacts(t, id).events, w.stderrTail(t, id))
	}
	calls := w.up.waitCalls(t, 4, 5*time.Second)
	for i, c := range calls {
		if c.Violation != "" {
			t.Errorf("第 %d 次请求没有通过前置核对：%s", i+1, c.Violation)
		}
	}
	// 工具组合：六个 project 别名加两个资料别名；系统指令里只有编号与显示名，没有任何正文标记。
	if !hasAll(calls[0].Tools, t511ContextTools...) || !hasAll(calls[0].Tools, "project__read", "project__create") {
		t.Errorf("模型看到的工具应包含资料工具：%v", calls[0].Tools)
	}
	for i, c := range calls {
		if len(c.PromptMarks) != 0 {
			t.Errorf("第 %d 次请求的系统指令或用户输入里不应有资料正文：%v", i+1, c.PromptMarks)
		}
		if !hasNone(c.Marks, ban...) {
			t.Errorf("第 %d 次请求的工具结果里不应有乙或未选中附件的标记：%v", i+1, c.Marks)
		}
	}
	if !hasAll(calls[2].Marks, gate...) {
		t.Errorf("写出报告之前应先收到所选附件片段与甲、全局的检索结果：%+v", calls[2].Marks)
	}
	// 交付的独立检查：报告正文引用了三处来源，没有未授权的内容。
	body, err := os.ReadFile(filepath.Join(cwd, filepath.FromSlash(report)))
	if err != nil {
		t.Fatalf("读报告失败：%v", err)
	}
	text := string(body)
	if !strings.Contains(text, t511AttSelected) || !strings.Contains(text, t511DocJia) || !strings.Contains(text, t511DocGlobal) ||
		strings.Contains(text, t511AttUnselected) || strings.Contains(text, t511DocYi) {
		t.Errorf("报告正文应引用三处授权来源：%q", text)
	}
	snap := w.snapshot(t, id)
	if snap.Context == nil || len(snap.Context.Attachments) != 1 || snap.Context.Attachments[0].ID != sel || !snap.Context.Knowledge.Enabled {
		t.Fatalf("快照的资料范围不符：%+v", snap.Context)
	}
	if len(snap.ContextReceipts) != 2 {
		t.Fatalf("应有附件读取与检索两条回执：%+v", snap.ContextReceipts)
	}
	att, search := snap.ContextReceipts[0], snap.ContextReceipts[1]
	if att.Tool != "context__attachment" || att.Status != "confirmed" || len(att.Sources) != 1 || att.Sources[0].ID != sel ||
		att.Sources[0].Availability != model.SourceAvailable || att.Sources[0].Bytes == 0 {
		t.Errorf("附件回执不符：%+v", att)
	}
	if search.Tool != "context__search" || search.Mode != "keyword" || !search.Degraded || search.Reason != "unconfigured" || search.Reranked {
		t.Errorf("未配置嵌入时检索回执应是关键词降级：%+v", search)
	}
	if len(search.Sources) == 0 || !hasAll([]string{search.Sources[0].Scope}, "project") {
		t.Errorf("检索回执应带来源：%+v", search.Sources)
	}
	scopes := map[string]bool{}
	for _, s := range search.Sources {
		scopes[s.Scope] = true
		if s.Availability != model.SourceAvailable {
			t.Errorf("文档仍在库里的来源应可用：%+v", s)
		}
	}
	if !scopes["project"] || !scopes["global"] || len(search.Sources) > 2 {
		t.Errorf("关键词应命中甲与全局各一份：%+v", search.Sources)
	}
	// 附件占用：选中的归到任务上，未选中的留在项目里。
	var listed struct {
		Items []struct {
			ID     int64  `json:"id"`
			TaskID *int64 `json:"taskId"`
		} `json:"items"`
	}
	if r := w.g.api(http.MethodGet, fmt.Sprintf("/api/projects/%d/attachments", jia), nil, &listed); r.status != http.StatusOK {
		t.Fatalf("读附件列表失败：%d %s", r.status, r.body)
	}
	for _, a := range listed.Items {
		switch a.ID {
		case sel:
			if a.TaskID == nil || *a.TaskID != id {
				t.Errorf("所选附件应归到任务上：%+v", a)
			}
		case un:
			if a.TaskID != nil {
				t.Errorf("未选中的附件不应被占用：%+v", a)
			}
		}
	}
}

// TestV4DrillManagedT511RestrictDuringRun：模型读过资料、正在等下一次回答时收紧资料授权——旧进程被停掉、
// 任务停在待核对，之前的来源变成 revoked，缓存清理不再保护已撤销的附件；只能重新规划，新一代不再带资料工具。
// 待核对期间重启 TGW，快照与「不能 keep」的约束不变。
func TestV4DrillManagedT511RestrictDuringRun(t *testing.T) {
	skipLegacyScheduler(t)
	steps := map[int]scriptStep{}
	w := newManagedWorldMarks(t, steps, t511Markers, tgwBin)
	jia := w.createProject(t, "甲")
	sel := w.upload(t, jia, "notes.txt", "甲的附件正文 "+t511AttSelected)
	w.addDoc(t, jia, "交付要求", "甲的交付要求 "+t511DocJia)
	steps[1] = scriptStep{Kind: "tool", Calls: []scriptedCall{{ID: "read-att", Name: "context__attachment", Args: map[string]any{"id": sel}}}}
	steps[2] = scriptStep{Kind: "tool", Calls: []scriptedCall{{ID: "search", Name: "context__search", Args: map[string]any{"query": "交付要求"}}}}
	steps[3] = scriptStep{Kind: "text", Text: "依据资料完成了。"}
	steps[4] = scriptStep{Kind: "text", Text: "不带资料继续完成。"}
	w.up.hold(3)
	cwd := t.TempDir()
	execution := map[string]any{"readRoots": []string{"."}, "writeRoots": []string{"."}, "createRoots": []string{}, "allowKnowledge": true}
	id := w.submitContext(t, cwd, jia, "读资料后总结", execution, []int64{sel})
	w.up.waitCalls(t, 3, 40*time.Second)

	// 任务在用附件：清理缓存会跳过它，文件还在。
	if skipped := w.cleanCache(t); skipped != 1 {
		t.Errorf("受管理任务使用的附件应被清理跳过 1 个：%v", skipped)
	}
	before := w.snapshot(t, id)
	if len(before.ContextReceipts) != 2 || before.ContextReceipts[1].Sources[0].Availability != model.SourceAvailable {
		t.Fatalf("收紧前的回执不符：%+v", before.ContextReceipts)
	}
	// 显式 allowKnowledge:false 必须出现在线上 JSON 里（Go 结构体的 omitempty 不会写出 false）。
	var out model.ExecutionSnapshot
	r := w.g.api(http.MethodPost, fmt.Sprintf("/api/tasks/%d/execution/restrict", id), map[string]any{
		"round": before.Round, "version": before.Version, "requestId": "t511-restrict",
		"attachmentIds": []int64{}, "execution": map[string]any{"allowKnowledge": false},
	}, &out)
	if r.status != http.StatusAccepted || out.PolicyVersion != before.PolicyVersion+1 {
		t.Fatalf("收紧资料授权失败：%d %s", r.status, r.body)
	}
	if task, ok := w.waitTaskState(t, id, "paused", 30*time.Second); !ok {
		t.Fatalf("收紧后任务应暂停：%s %v", task.State, w.workerFacts(t, id).events)
	}
	w.up.release(3)
	paused := w.snapshot(t, id)
	if paused.WaitReason != model.WaitReconcile || len(paused.Pending) != 1 {
		t.Fatalf("收紧后应停在待核对：%+v", paused)
	}
	if paused.Context == nil || len(paused.Context.Attachments) != 0 || paused.Context.Knowledge.Enabled {
		t.Errorf("收紧后快照不应再有资料范围：%+v", paused.Context)
	}
	for i, cr := range paused.ContextReceipts {
		if cr.Status != "confirmed" || len(cr.Sources) == 0 {
			t.Errorf("回执 %d 应保留：%+v", i, cr)
		}
		for _, s := range cr.Sources {
			if s.Availability != model.SourceRevoked {
				t.Errorf("收紧后原来源应报 revoked：%+v", s)
			}
		}
	}
	// 逐项授权已撤销：在途运行收尾后不再保护，清理可以回收文件。
	if skipped := w.cleanCache(t); skipped != 0 {
		t.Errorf("已撤销的附件不应再被保护：%v", skipped)
	}

	// 待核对期间重启：快照不变，仍不能 keep。
	port, dir := w.g.port, w.g.dataDir
	stopProcess(w.g.cmd)
	waitPortFreeDrill(port)
	ng, err := startGatewayExe(w.exe, dir, "127.0.0.1", port)
	if err != nil {
		t.Fatalf("重启 TGW 失败：%v", err)
	}
	t.Cleanup(func() { stopProcess(ng.cmd) })
	w.g = ng
	restarted := w.snapshot(t, id)
	if restarted.Version != paused.Version || restarted.LastSeq != paused.LastSeq || restarted.WaitReason != model.WaitReconcile ||
		len(restarted.ContextReceipts) != 2 || restarted.ContextReceipts[0].Sources[0].Availability != model.SourceRevoked {
		t.Fatalf("重启后快照变化：前 %+v 后 %+v", paused, restarted)
	}
	p := restarted.Pending[0]
	req := model.ExecutionDecision{Round: restarted.Round, Version: restarted.Version, RequestID: "t511-keep",
		Action: model.DecisionReconcile, ExpectedDigest: p.ExpectedDigest, Resolution: model.ResolutionKeep}
	if status, raw, _ := w.reconcile(t, id, req); status != http.StatusUnprocessableEntity {
		t.Fatalf("资料授权收紧后不能 keep：%d %s", status, raw)
	}
	req.RequestID, req.Resolution, req.RemainingGoal = "t511-replan", model.ResolutionReplan, "不带资料，按原要求总结"
	if status, raw, _ := w.reconcile(t, id, req); status != http.StatusAccepted {
		t.Fatalf("重新规划失败：%d %s", status, raw)
	}
	if task, ok := w.waitTaskState(t, id, "done", 40*time.Second); !ok {
		t.Fatalf("重新规划后任务未完成：%s %v %+v", task.State, task.FailureReason, w.up.calls())
	}
	calls := w.up.calls()
	if len(calls) < 4 {
		t.Fatalf("应有不少于 4 次请求：%d", len(calls))
	}
	last := calls[len(calls)-1]
	if hasAll(last.Tools, t511ContextTools...) || !hasAll(last.Tools, "project__read") {
		t.Errorf("重新规划后的新一代不应再带资料工具：%v", last.Tools)
	}
	if len(last.Marks) != 0 || len(last.PromptMarks) != 0 {
		t.Errorf("重新规划后的干净会话不应带旧资料：%v %v", last.Marks, last.PromptMarks)
	}
}
