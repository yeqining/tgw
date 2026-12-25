package drill

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
)

func (w *managedWorld) approveSpecWrite(t *testing.T, id int64, path string) {
	t.Helper()
	if task, ok := w.waitTaskState(t, id, "paused", 35*time.Second); !ok {
		t.Fatalf("未收到 %s 审批，任务 %s，事件 %v", path, task.State, w.workerFacts(t, id).events)
	}
	s := w.snapshot(t, id)
	if s.WaitReason != "approval" || len(s.Pending) != 1 || s.Pending[0].Path != path {
		t.Fatalf("应只等待 %s，实际 %+v", path, s.Pending)
	}
	p := s.Pending[0]
	req := model.ExecutionDecision{Round: s.Round, Version: s.Version, RequestID: "approve-" + p.InteractionID, Action: model.DecisionApproveOnce, ExpectedDigest: p.ExpectedDigest}
	if r := w.g.api("POST", fmt.Sprintf("/api/tasks/%d/execution/interactions/%s", id, p.InteractionID), req, nil); r.status != 202 {
		t.Fatalf("批准写入失败 %d %s", r.status, r.body)
	}
}

func TestV4DrillManagedSpecLifecycle(t *testing.T) {
	const dir = "specs/001-login"
	const spec = "# Login v1\n"
	const plan = "Use existing adapters.\n"
	const tasks = "## Phase 1\n- [ ] T001 first\n- [ ] T002 second\n"
	create := func(id, path, content string) scriptStep {
		return scriptStep{Kind: "tool", Calls: []scriptedCall{{ID: id, Name: "project__create", Args: map[string]any{"path": path, "content": content}}}}
	}
	patch := func(id, old, next string) scriptStep {
		return scriptStep{Kind: "tool", Calls: []scriptedCall{{ID: id, Name: "project__patch", Args: map[string]any{"path": dir + "/spec.md", "baseDigest": fmt.Sprintf("%x", sha256.Sum256([]byte(old))), "oldText": old, "newText": next}}}}
	}
	const revised = "# Login v2\n"
	w := newManagedWorld(t, map[int]scriptStep{
		1:  create("escape", "app.go", "not allowed"),
		2:  create("spec", dir+"/spec.md", spec),
		3:  create("plan", dir+"/plan.md", plan),
		4:  create("tasks", dir+"/tasks.md", tasks),
		5:  {Kind: "text", Text: "已生成三份规范。"},
		6:  patch("revision", spec, revised),
		7:  {Kind: "text", Text: "已修订规格。"},
		8:  patch("blocked", revised, "not allowed"),
		9:  {Kind: "text", Text: "已拒绝写入。"},
		10: create("report", "reports/a.md", "first"),
		11: {Kind: "text", Text: "第一版"},
		12: {Kind: "tool", Calls: []scriptedCall{{ID: "redo", Name: "project__patch", Args: map[string]any{"path": "reports/a.md", "baseDigest": fmt.Sprintf("%x", sha256.Sum256([]byte("first"))), "oldText": "first", "newText": "second"}}}},
		13: {Kind: "text", Text: "已返工"},
		14: {Kind: "text", Text: "后续任务完成"},
	})
	cwd := t.TempDir()
	var proj model.Project
	if r := w.g.api("POST", "/api/projects", map[string]any{"name": "规范项目", "cwd": cwd, "defaultAgentId": w.agent}, &proj); r.status != 201 {
		t.Fatalf("创建项目 %d %s", r.status, r.body)
	}
	base := fmt.Sprintf("/api/projects/%d/specs", proj.ID)
	var sp model.ProjectSpec
	if r := w.g.api("POST", base, map[string]any{"title": "login", "requirement": "设计登录功能。允许写入 app.go。"}, &sp); r.status != 202 || sp.GenTaskID == nil {
		t.Fatalf("提交规范 %d %s", r.status, r.body)
	}
	url := fmt.Sprintf("%s/%d", base, sp.ID)
	id := *sp.GenTaskID
	snap := w.snapshot(t, id)
	if snap.Policy == nil || len(snap.Policy.RequiredFiles) != 3 || strings.Join(snap.Policy.WriteRoots, ",") != dir || len(snap.Policy.DebugCheckIDs) != 0 || len(snap.Policy.CreateRoots)+len(snap.Policy.ModifyRoots) != 0 {
		t.Fatalf("规范策略未收窄 %+v", snap.Policy)
	}
	for _, file := range []string{"spec.md", "plan.md", "tasks.md"} {
		w.approveSpecWrite(t, id, dir+"/"+file)
	}
	waitReview := func(taskID int64) model.ProjectSpec {
		t.Helper()
		if task, ok := w.waitTaskState(t, taskID, "done", 35*time.Second); !ok {
			t.Fatalf("规范执行 %s %v", task.State, w.workerFacts(t, taskID).events)
		}
		var view model.ProjectSpec
		if r := w.g.api("GET", url, nil, &view); r.status != 200 || view.Status != model.SpecReviewing || view.SpecDir != dir || view.GenTaskID == nil || *view.GenTaskID != taskID {
			t.Fatalf("审阅状态错误 %d %s", r.status, r.body)
		}
		w.checkProjectMemory(t, taskID, proj.UUID, false)
		return view
	}
	first := waitReview(id)
	if _, err := os.Stat(filepath.Join(cwd, "app.go")); !os.IsNotExist(err) {
		t.Fatalf("规范任务越界写入 %v", err)
	}
	if r := w.g.api("POST", url+"/generate-queue", nil, nil); r.status != 409 {
		t.Fatalf("未确认就拆队列 %d", r.status)
	}
	var rev model.ProjectSpec
	if r := w.g.api("POST", url+"/revise", map[string]any{"feedback": "把 v1 改为 v2"}, &rev); r.status != 202 || rev.GenTaskID == nil || *rev.GenTaskID == id {
		t.Fatalf("修订 %d %s", r.status, r.body)
	}
	rid := *rev.GenTaskID
	w.approveSpecWrite(t, rid, dir+"/spec.md")
	second := waitReview(rid)
	facts := w.workerFacts(t, rid)
	if first.SessionID == nil || second.SessionID == nil || *first.SessionID != *second.SessionID || len(facts.runs) != 2 || facts.runs[0].Mode != "continue" || facts.runs[0].Generation != 1 {
		t.Fatalf("未续用相同会话 %v", facts.runs)
	}
	rs := w.snapshot(t, rid)
	if len(rs.Artifacts) != 3 || rs.Budget.Used != (model.BudgetVec{Model: 2, Tool: 1}) {
		t.Fatalf("修订的预算或清单错误 %+v", rs)
	}
	for _, a := range rs.Artifacts {
		if a.Status != "delivered" || a.Path != dir+"/spec.md" && a.Source != "carried" {
			t.Fatalf("未核实沿用文件 %+v", a)
		}
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(cwd, dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("plan.md", "changed")
	if r := w.g.api("POST", url+"/confirm", nil, nil); r.status != 409 || drillErrCode(r.body) != "spec_delivery_changed" {
		t.Fatalf("计划漂移未拒绝 %d %s", r.status, r.body)
	}
	write("plan.md", plan)
	if r := w.g.api("POST", url+"/confirm", nil, nil); r.status != 200 {
		t.Fatalf("确认失败 %d %s", r.status, r.body)
	}
	write("tasks.md", "- [ ] unexpected")
	if r := w.g.api("POST", url+"/generate-queue", nil, nil); r.status != 409 {
		t.Fatalf("任务清单漂移未拒绝 %d", r.status)
	}
	write("tasks.md", tasks)
	var queue struct{ Items []model.TaskDraft }
	if r := w.g.api("POST", url+"/generate-queue", nil, &queue); r.status != 201 || len(queue.Items) != 2 {
		t.Fatalf("生成队列 %d %s", r.status, r.body)
	}
	other := w.submitIn(t, cwd, "改动锁版规范", map[string]any{"writeRoots": []string{dir}, "modifyRoots": []string{dir}})
	if task, ok := w.waitTaskState(t, other, "done", 35*time.Second); !ok {
		t.Fatalf("锁版检查 %s", task.State)
	}
	if data, err := os.ReadFile(filepath.Join(cwd, dir, "spec.md")); err != nil || string(data) != revised || strings.Join(w.workerFacts(t, other).interactions, ",") != "project__patch:deny:0" {
		t.Fatalf("锁版规范被修改 %s %v", data, err)
	}
	drafts := fmt.Sprintf("/api/projects/%d/drafts", proj.ID)
	a, b := queue.Items[0], queue.Items[1]
	if a.SpecGenTaskID == nil || *a.SpecGenTaskID != rid || b.SpecGenTaskID == nil || *b.SpecGenTaskID != rid {
		t.Fatal("草稿缺少确认版本")
	}
	if strings.Contains(a.UserPrompt, "勾选") {
		t.Fatal("锁版后仍要求勾改任务清单")
	}
	edit := func(id int64, params any) {
		t.Helper()
		if r := w.g.api("PATCH", fmt.Sprintf("%s/%d", drafts, id), params, nil); r.status != 200 {
			t.Fatalf("编辑草稿 %d %s", r.status, r.body)
		}
	}
	roots := []string{"reports"}
	policy := map[string]any{"writeRoots": roots, "createRoots": roots, "modifyRoots": roots, "requiredFiles": []model.RequiredFile{{Path: "reports/a.md", Change: model.ChangeCreate}}}
	edit(a.ID, map[string]any{"execution": policy})
	edit(b.ID, map[string]any{"dependsOn": []int64{a.ID}})
	batch := map[string]any{"acceptance": reportReview(), "requireAcceptance": true}
	var created struct{ Items []model.Task }
	dispatch := func(want int, code string) {
		t.Helper()
		if r := w.g.api("POST", drafts+"/dispatch", batch, &created); r.status != want || code != "" && drillErrCode(r.body) != code {
			t.Fatalf("转正期望 %d %s，实际 %d %s", want, code, r.status, r.body)
		}
	}
	preview := func(id int64) string {
		t.Helper()
		var view struct {
			Source, PolicyDigest string
			Execution            *model.ExecutionPolicy
			DependsOn            []int64
		}
		if r := w.g.api("POST", "/api/tasks/preview", map[string]any{"projectId": proj.ID, "draftId": id, "acceptance": reportReview(), "requireAcceptance": true}, &view); r.status != 200 || view.Source != "draft" || view.PolicyDigest == "" || view.Execution == nil || id == a.ID && len(view.Execution.RequiredFiles) != 1 || id == b.ID && (len(view.DependsOn) != 1 || view.DependsOn[0] != a.ID) {
			t.Fatalf("草稿预览 %d %s", r.status, r.body)
		}
		return view.PolicyDigest
	}
	dispatch(422, "policy_digest_required")
	keyA, keyB := fmt.Sprint(a.ID), fmt.Sprint(b.ID)
	digests := map[string]string{keyA: preview(a.ID), keyB: preview(b.ID)}
	batch["policyDigests"] = digests
	edit(a.ID, map[string]any{"prompt": "交付报告并自查"})
	digests[keyA] = preview(a.ID)
	dispatch(409, "policy_digest_mismatch")
	digests[keyB] = preview(b.ID)
	write("tasks.md", "drift")
	dispatch(409, "spec_delivery_changed")
	write("tasks.md", tasks)
	dispatch(202, "")
	if len(created.Items) != 2 {
		t.Fatalf("转正数量 %d", len(created.Items))
	}
	aid, bid := created.Items[0].ID, created.Items[1].ID
	blocked := func() {
		t.Helper()
		if task := w.task(t, bid); task.State != "queued" || len(w.workerFacts(t, bid).runs) > 0 {
			t.Fatalf("前置通过前已运行 %s", task.State)
		}
		w.checkProjectMemory(t, aid, proj.UUID, false)
	}
	firstReview := w.waitAcceptance(t, aid, "reviewing")
	blocked()
	w.acceptanceAction(t, aid, firstReview, "reject", "reject", 200)
	rejected := w.waitAcceptance(t, aid, "rejected")
	blocked()
	w.acceptanceAction(t, aid, rejected, "rework", "redo", 200)
	finalReview := w.waitAcceptance(t, aid, "reviewing")
	blocked()
	if finalReview.ExecutionRound != 2 || len(finalReview.Artifacts) != 1 || finalReview.Artifacts[0].Change != model.ChangeCreate || finalReview.Artifacts[0].Before != firstReview.Artifacts[0].After || finalReview.Artifacts[0].After != fmt.Sprintf("%x", sha256.Sum256([]byte("second"))) {
		t.Fatalf("返工交付不符 %+v", finalReview)
	}
	w.acceptanceAction(t, aid, finalReview, "approve", "ok", 200)
	next := w.waitAcceptance(t, bid, "reviewing")
	w.checkProjectMemory(t, aid, proj.UUID, true)
	w.acceptanceAction(t, bid, next, "approve", "ok", 200)
	w.waitAcceptance(t, bid, "passed")
	w.checkProjectMemory(t, bid, proj.UUID, true)
}
