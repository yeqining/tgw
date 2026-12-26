package drill

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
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
	skipLegacyScheduler(t)
	runSpecLifecycle(t, false)
}

// 从规范提交事务后的中断恢复，一直走到同一批草稿的调试、仅重跑、返工和放行。
func TestV4DrillManagedSpecRecoveryAndAcceptance(t *testing.T) {
	skipLegacyScheduler(t)
	if runtime.GOOS != "windows" {
		t.Skip("调试预设使用 Windows 的 cmd.exe")
	}
	requireManagedDist(t)
	runSpecLifecycle(t, true)
}

// 断点在收尾事务之后。直接读取已提交记录，重启后与 API 对照，避免第二次回调掩盖第一次遗漏。
func (w *managedWorld) checkSpecRecovery(t *testing.T, marker string, id int64, waitReview func(int64) model.ProjectSpec) {
	waitDrillCheckpoint(t, marker, "spec_committed")
	db := w.openDB(t)
	var session, path string
	var updated int64
	err := db.QueryRow(`SELECT session_id,spec_path,updated_at FROM project_specs
        WHERE gen_task_id=? AND status='reviewing'`, id).Scan(&session, &path, &updated)
	db.Close()
	if err != nil || session == "" || path == "" {
		t.Fatalf("中断前规范尚未随成功事务提交 %v", err)
	}
	normal := w.standardBinary(t)
	for restart := 1; restart <= 2; restart++ {
		w.restartStandard(t, normal, nil)
		current := waitReview(id)
		if current.UpdatedAt != updated || current.SessionID == nil || *current.SessionID != session || current.SpecPath != path {
			t.Fatalf("第 %d 次重启重复回调或改绑了规范", restart)
		}
		db := w.openDB(t)
		var successes, history int
		err := db.QueryRow(`SELECT count(*),(SELECT count(*) FROM acceptance_history WHERE task_id=?)
            FROM task_runs WHERE task_id=? AND end_reason='success'`, id, id).Scan(&successes, &history)
		db.Close()
		if err != nil || successes != 1 || history != 0 {
			t.Fatalf("成功记录 %d，普通验收 %d，%v", successes, history, err)
		}
		facts := w.workerFacts(t, id)
		used := w.snapshot(t, id).Budget.Used
		if len(facts.runs) != 4 || len(w.up.calls()) != 5 || used != (model.BudgetVec{Model: 5, Tool: 3}) {
			t.Fatalf("第 %d 次恢复后出现重复执行或扣费，代次 %d，调用 %d，预算 %+v", restart, len(facts.runs), len(w.up.calls()), used)
		}
		// 越界请求也会留下拒绝回执，但不消耗工具额度。
		if len(facts.actions) != 4 || facts.actions[0] != "project__create:denied:create" {
			t.Fatalf("拒绝记录异常 %v", facts.actions)
		}
		for _, action := range facts.actions[1:] {
			if action != "project__create:confirmed:create" {
				t.Fatalf("三文件写回执异常 %v", facts.actions)
			}
		}
		t.Logf("规范恢复 %d 次，成功记录 %d，普通验收 %d，模型 %d，写入 %d", restart, successes, history, len(w.up.calls()), used.Tool)
	}
}

func runSpecLifecycle(t *testing.T, withChecks bool) {
	const dir = "specs/001-login"
	const spec = "# Login v1\n"
	const plan = "Use existing adapters.\n"
	const tasks = "## Phase 1\n- [ ] T001 first\n- [ ] T002 second\n"
	create := func(id, path, content string) scriptStep {
		return scriptStep{Kind: "tool", Calls: []scriptedCall{{ID: id, Name: "project__create", Args: map[string]any{"path": path, "content": content}}}}
	}
	patch := func(id, path, old, next string) scriptStep {
		return scriptStep{Kind: "tool", Calls: []scriptedCall{{ID: id, Name: "project__patch", Args: map[string]any{"path": path, "baseDigest": fmt.Sprintf("%x", sha256.Sum256([]byte(old))), "oldText": old, "newText": next}}}}
	}
	const revised = "# Login v2\n"
	steps := map[int]scriptStep{
		1: create("escape", "app.go", "not allowed"),
		2: create("spec", dir+"/spec.md", spec),
		3: create("plan", dir+"/plan.md", plan),
		4: create("tasks", dir+"/tasks.md", tasks),
		5: {Kind: "text", Text: "已生成三份规范。"},
		6: patch("revision", dir+"/spec.md", spec, revised),
		7: {Kind: "text", Text: "已修订规格。"},
		8: patch("blocked", dir+"/spec.md", revised, "not allowed"),
		9: {Kind: "text", Text: "已拒绝写入。"},
	}
	bin := tgwBin
	var marker string
	firstText, nextText, path := "first", "second", "reports/a.md"
	redo := 12
	if withChecks {
		marker = filepath.Join(t.TempDir(), "stage")
		t.Setenv("TGW_DRILL_WINDOW", "spec_committed")
		t.Setenv("TGW_DRILL_MARKER", marker)
		bin = buildCrashGateway(t)
		firstText, nextText, path = "value=ok\n", "value=ok\nsecond\n", "inputs/value.txt"
		for i, step := range debugRepairSteps() {
			steps[9+i] = step
		}
		redo = 15
	} else {
		steps[10] = create("report", path, firstText)
		steps[11] = scriptStep{Kind: "text", Text: "第一版"}
	}
	steps[redo] = patch("redo", path, firstText, nextText)
	steps[redo+1] = scriptStep{Kind: "text", Text: "已返工"}
	steps[redo+2] = scriptStep{Kind: "text", Text: "后续任务完成"}
	w := newManagedWorldWithBinary(t, steps, bin)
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
	if withChecks {
		w.checkSpecRecovery(t, marker, id, waitReview)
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
	// T510：规范仍可由该会话修订，同规范共享的会话受保护，不能清除。
	if rs.Session == nil || rs.Session.State != model.SessionStateProtected || rs.Session.CanClear || !strings.Contains(rs.Session.Reason, "可由该会话修订") {
		t.Fatalf("规范共享会话应受保护：%+v", rs.Session)
	}
	if r := w.g.api(http.MethodDelete, fmt.Sprintf("/api/tasks/%d/execution/session", rid),
		model.ExecutionSessionClear{Round: rs.Round, Version: rs.Version, RequestID: "spec-shared-clear", Confirm: true}, nil); r.status != http.StatusConflict || drillErrCode(r.body) != "session_protected" {
		t.Fatalf("共享规范会话不能清除：%d %s", r.status, r.body)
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
	var ready string
	options := map[string]any{"execution": policy}
	if withChecks {
		_, ready, policy = w.configureManagedChecks(t, cwd, proj.ID)
		options["execution"] = policy
		options["acceptance"] = &model.AcceptancePlan{Mode: "both", CheckIDs: []string{"formal"}, Criteria: []string{"核对输入内容"}}
	}
	edit(a.ID, options)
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
	var failed *model.Acceptance
	if withChecks {
		failed = w.waitAcceptance(t, aid, "failed")
		blocked()
		calls := w.up.calls()
		if len(calls) != 14 || !strings.Contains(calls[11].LastContent, "check_failed") || !strings.Contains(calls[13].LastContent, "调试检查通过") ||
			len(failed.Results) != 1 || failed.Results[0].ID != "formal" || failed.Results[0].ExitCode == nil || *failed.Results[0].ExitCode != 5 || len(w.workerFacts(t, aid).runs) != 1 {
			t.Fatalf("调试复测或独立验收结果不符，调用 %d，验收 %+v", len(calls), failed)
		}
		if err := os.WriteFile(ready, []byte("ok"), 0600); err != nil {
			t.Fatal(err)
		}
		w.acceptanceAction(t, aid, failed, "rerun", "ready", 200)
	}
	firstReview := w.waitAcceptance(t, aid, "reviewing")
	if failed != nil {
		if firstReview.RunID != failed.RunID || firstReview.Digest != failed.Digest || firstReview.Round != failed.Round || firstReview.Version != failed.Version+2 || len(firstReview.Results) != 1 || firstReview.Results[0].Status != "passed" || len(w.up.calls()) != 14 || len(w.workerFacts(t, aid).runs) != 1 {
			t.Fatalf("仅重跑未复用同次交付 %+v", firstReview)
		}
		t.Log("A 调试失败后修复并复测通过，独立验收退出 5，依赖恢复后仅重跑通过，新增宿主 0，新增模型调用 0")
	}
	blocked()
	w.acceptanceAction(t, aid, firstReview, "reject", "reject", 200)
	rejected := w.waitAcceptance(t, aid, "rejected")
	blocked()
	w.acceptanceAction(t, aid, rejected, "rework", "redo", 200)
	finalReview := w.waitAcceptance(t, aid, "reviewing")
	blocked()
	if finalReview.ExecutionRound != 2 || len(firstReview.Artifacts) != 1 || len(finalReview.Artifacts) != 1 ||
		finalReview.Artifacts[0].Change != model.ChangeCreate || finalReview.Artifacts[0].Before != firstReview.Artifacts[0].After ||
		finalReview.Artifacts[0].After != fmt.Sprintf("%x", sha256.Sum256([]byte(nextText))) {
		t.Fatalf("返工交付不符 %+v", finalReview)
	}
	if withChecks {
		if finalReview.Round != 2 || finalReview.RunID == firstReview.RunID || len(finalReview.Results) != 1 || finalReview.Results[0].Status != "passed" {
			t.Fatalf("返工缺独立验收 %+v", finalReview)
		}
		var detail struct{ AcceptanceHistory []model.Acceptance }
		if r := w.g.api("GET", fmt.Sprintf("/api/tasks/%d", aid), nil, &detail); r.status != 200 {
			t.Fatalf("读取验收历史 %d", r.status)
		}
		found := false
		for _, a := range detail.AcceptanceHistory {
			if a.Version == firstReview.Version && a.RunID == firstReview.RunID && a.Digest == firstReview.Digest {
				found = true
			}
		}
		if !found {
			t.Fatal("返工后首轮验收证据丢失")
		}
	}
	w.acceptanceAction(t, aid, finalReview, "approve", "ok", 200)
	next := w.waitAcceptance(t, bid, "reviewing")
	w.checkProjectMemory(t, aid, proj.UUID, true)
	w.acceptanceAction(t, bid, next, "approve", "ok", 200)
	w.waitAcceptance(t, bid, "passed")
	w.checkProjectMemory(t, bid, proj.UUID, true)
	if len(w.workerFacts(t, bid).runs) != 1 || len(w.up.calls()) != redo+2 {
		t.Fatalf("后续任务重复执行，累计调用 %d", len(w.up.calls()))
	}
	t.Logf("A 第 %d 轮验收通过前 B 启动 0 次，通过后 1 次，累计模型调用 %d", finalReview.Round, len(w.up.calls()))
}
