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
	"tgw/internal/workspace"
)

func reportReview() *model.AcceptancePlan {
	return &model.AcceptancePlan{Mode: "manual", Criteria: []string{"核对报告内容"}}
}

func (w *managedWorld) waitAcceptance(t *testing.T, id int64, status string) *model.Acceptance {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		var view struct{ Acceptance *model.Acceptance }
		if r := w.g.api("GET", fmt.Sprintf("/api/tasks/%d", id), nil, &view); r.status != 200 || view.Acceptance == nil {
			t.Fatalf("读取验收 %d %s", r.status, r.body)
		}
		a := view.Acceptance
		if a.Status == status {
			return a
		}
		if a.Status == "error" || time.Now().After(deadline) {
			t.Fatalf("期望验收 %s，实际 %+v", status, a)
		}
	}
}

func (w *managedWorld) acceptanceAction(t *testing.T, id int64, a *model.Acceptance, action, key string, want int) {
	t.Helper()
	req := model.AcceptanceAction{Version: a.Version, RequestID: key, Reason: "请核对报告", Checked: []int{0}}
	if r := w.g.api("POST", fmt.Sprintf("/api/tasks/%d/acceptance/%s", id, action), req, nil); r.status != want {
		t.Fatalf("验收 %s 期望 %d，实际 %d %s", action, want, r.status, r.body)
	}
}

// 真实进程的兼容布局同样会归档。核对指定任务，不把占位任务的记忆算进来。
func (w *managedWorld) checkReviewMemory(t *testing.T, id int64, passed bool) {
	t.Helper()
	w.checkProjectMemory(t, id, workspace.Unassigned, passed)
}

func (w *managedWorld) checkProjectMemory(t *testing.T, id int64, project string, passed bool) {
	t.Helper()
	dir := filepath.Join(w.g.dataDir, "memory", project)
	name := fmt.Sprintf("task-%d.md", id)
	body, fileErr := os.ReadFile(filepath.Join(dir, "tasks", name))
	index, indexErr := os.ReadFile(filepath.Join(dir, workspace.MemoryIndexFile))
	links := strings.Count(string(index), "(tasks/"+name+")")
	if !passed {
		if !os.IsNotExist(fileErr) || indexErr != nil && !os.IsNotExist(indexErr) || links != 0 {
			t.Fatalf("验收通过前提前归档：%v %v，索引 %d", fileErr, indexErr, links)
		}
		return
	}
	task := w.task(t, id)
	usage := fmt.Sprintf("输入 %d / 输出 %d", task.InputTokens, task.OutputTokens)
	if fileErr != nil || indexErr != nil || links != 1 || !strings.Contains(string(body), "状态：done") || !strings.Contains(string(body), usage) {
		t.Fatalf("归档或累计用量错误：%v %v，索引 %d，预期 %s", fileErr, indexErr, links, usage)
	}
}

func TestV4DrillManagedRework(t *testing.T) {
	skipLegacyScheduler(t)
	const path = "reports/a.txt"
	const keep = "reports/k.txt"
	hash := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
	w := newManagedWorld(t, map[int]scriptStep{
		1: {Kind: "tool", Calls: []scriptedCall{{ID: "create-report", Name: "project__create", Args: map[string]any{"path": path, "content": "A"}}}},
		2: {Kind: "tool", Calls: []scriptedCall{{ID: "create-keep", Name: "project__create", Args: map[string]any{"path": keep, "content": "K"}}}},
		3: {Kind: "text", Text: "报告已交付。"},
		4: {Kind: "tool", Calls: []scriptedCall{{ID: "rework", Name: "project__patch", Args: map[string]any{"path": path, "baseDigest": hash("B"), "oldText": "B", "newText": "C"}}}},
		5: {Kind: "text", Text: "报告已修订。"},
	})
	cwd := t.TempDir()
	roots := []string{"reports"}
	execution := map[string]any{"readRoots": roots, "writeRoots": roots, "createRoots": roots, "requiredFiles": []model.RequiredFile{{Path: path, Change: model.ChangeCreate}, {Path: keep, Change: model.ChangeCreate}}}
	id := w.submitPlan(t, cwd, 0, "写两份报告", execution, reportReview())
	a := w.waitAcceptance(t, id, "reviewing")
	old := w.snapshot(t, id)
	// T510：待验收（1/1）会感受到保护，之后外部重交、返工都不丢交付来源与跨轮事件。
	if old.Session == nil || old.Session.State != model.SessionStateProtected || old.Session.CanClear {
		t.Fatalf("首轮待验收会感应受保护：%+v", old.Session)
	}
	w.checkReviewMemory(t, id, false)
	file := filepath.Join(cwd, path)
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("B")
	w.acceptanceAction(t, id, a, "redeliver", "external", 200)
	b := w.waitAcceptance(t, id, "reviewing")
	if len(b.Artifacts) != 2 || b.Artifacts[0].Source != "external" || b.Round != 2 || b.ExecutionRound != 1 {
		t.Fatalf("外部重交（1/2）的交付来源或轮次不对：%+v", b)
	}
	if bs := w.snapshot(t, id); bs.Round != 1 || bs.Session == nil || bs.Session.State != model.SessionStateProtected {
		t.Fatalf("外部重交待验收时会感应受保护：%+v", bs)
	}
	// T510：1/2 待验收期间重启 TGW，轮次、交付来源、受保护会话与事件序号逐项不变，重启后的新事件接着递增。
	beforeRestart := w.snapshot(t, id)
	_, restartRawBefore, evBefore := w.eventsPage(t, id, "?after=0&limit=500")
	checkEventShape(t, restartRawBefore, evBefore.Items)
	port, dir := w.g.port, w.g.dataDir
	stopProcess(w.g.cmd)
	waitPortFreeDrill(port)
	ng, err := startGatewayExe(w.exe, dir, "127.0.0.1", port)
	if err != nil {
		t.Fatalf("1/2 重启 TGW 失败：%v", err)
	}
	t.Cleanup(func() { stopProcess(ng.cmd) })
	w.g = ng
	restarted := w.snapshot(t, id)
	if restarted.Round != beforeRestart.Round || restarted.PolicyDigest != beforeRestart.PolicyDigest ||
		restarted.Budget.Used != beforeRestart.Budget.Used ||
		restarted.LastSeq != beforeRestart.LastSeq || restarted.Version != beforeRestart.Version ||
		restarted.Session == nil || restarted.Session.State != model.SessionStateProtected ||
		len(restarted.Artifacts) != len(beforeRestart.Artifacts) {
		t.Fatalf("1/2 重启后快照变化：前 %+v 后 %+v", beforeRestart, restarted)
	}
	for i, art := range restarted.Artifacts {
		prev := beforeRestart.Artifacts[i]
		if art.Source != prev.Source || art.DeliverySource != prev.DeliverySource || art.FromAcceptanceRound != prev.FromAcceptanceRound || art.FromSource != prev.FromSource || art.After != prev.After {
			t.Fatalf("1/2 重启后交付来源变化：前 %+v 后 %+v", prev, art)
		}
	}
	_, restartRawAfter, evAfter := w.eventsPage(t, id, "?after=0&limit=500")
	checkEventShape(t, restartRawAfter, evAfter.Items)
	if string(restartRawAfter) != string(restartRawBefore) || evAfter.NextAfter != restarted.LastSeq {
		t.Fatalf("1/2 重启后事件序号或内容变化：前 %s 后 %s", restartRawBefore, restartRawAfter)
	}
	w.acceptanceAction(t, id, b, "reject", "reject", 200)
	rejected := w.waitAcceptance(t, id, "rejected")
	write("drift")
	w.acceptanceAction(t, id, rejected, "rework", "stale", 409)
	write("B")
	w.acceptanceAction(t, id, rejected, "rework", "again", 200)
	w.acceptanceAction(t, id, rejected, "rework", "again", 200)
	if task, ok := w.waitTaskState(t, id, "paused", 35*time.Second); !ok {
		t.Fatalf("返工未等待修改审批 %s %v", task.State, w.workerFacts(t, id).events)
	}
	snap := w.snapshot(t, id)
	if snap.Round != 2 || snap.WaitReason != "approval" || len(snap.Pending) != 1 || snap.PolicyDigest != old.PolicyDigest || snap.Budget.Used != (model.BudgetVec{Model: 1}) || snap.Budget.Attempt != 1 || snap.LastSeq <= old.LastSeq {
		t.Fatalf("返工审批或新轮预算不符 %+v", snap)
	}
	if snap.Session == nil || snap.Session.State != model.SessionStateProtected || snap.Session.CanClear {
		t.Fatalf("返工审批期间会话应受保护：%+v", snap.Session)
	}
	pending := snap.Pending[0]
	if data, err := os.ReadFile(file); err != nil || string(data) != "B" || pending.Before != hash("B") || pending.After != hash("C") {
		t.Fatalf("审批前内容或版本不符 %v %+v", err, pending)
	}
	req := model.ExecutionDecision{Round: snap.Round, Version: snap.Version, RequestID: "modify", Action: model.DecisionApproveOnce, ExpectedDigest: pending.ExpectedDigest}
	if r := w.g.api("POST", fmt.Sprintf("/api/tasks/%d/execution/interactions/%s", id, pending.InteractionID), req, nil); r.status != 202 {
		t.Fatalf("返工批准失败 %d %s", r.status, r.body)
	}
	c := w.waitAcceptance(t, id, "reviewing")
	if c.Round != 3 || c.ExecutionRound != 2 || c.RunID == "" || c.RunID == a.RunID || c.DeliverySource != "engine" || len(c.Artifacts) != 2 || c.Artifacts[0].Before != hash("B") || c.Artifacts[0].After != hash("C") || c.Artifacts[1].Source != "carried" || c.Artifacts[1].FromSource != "external" || c.Artifacts[1].FromAcceptanceRound != 2 || c.Artifacts[1].After != hash("K") {
		t.Fatalf("返工验收不符 %+v", c)
	}
	// T510：2/3 快照的交付来源、跨轮回执、事件序号与基线连续，会话仍受保护。
	cSnap := w.snapshot(t, id)
	if cSnap.LastSeq <= restarted.LastSeq {
		t.Fatalf("1/2 重启后的新事件应接着原序号递增：重启前 %d，2/3 时 %d", restarted.LastSeq, cSnap.LastSeq)
	}
	if cSnap.Round != 2 || cSnap.Session == nil || cSnap.Session.State != model.SessionStateProtected || cSnap.Session.CanClear {
		t.Fatalf("返工待验收（2/3）快照不对：%+v", cSnap)
	}
	if len(cSnap.Artifacts) != 2 || cSnap.Artifacts[0].Source != "engine" || cSnap.Artifacts[0].DeliverySource != "engine" ||
		cSnap.Artifacts[1].Source != "carried" || cSnap.Artifacts[1].DeliverySource != "external" {
		t.Fatalf("快照的交付来源不对：%+v", cSnap.Artifacts)
	}
	receiptRounds := map[int]bool{}
	for _, r := range cSnap.Receipts {
		receiptRounds[r.Round] = true
	}
	if !receiptRounds[1] || !receiptRounds[2] {
		t.Fatalf("跨轮写回执应覆盖两轮：%+v", cSnap.Receipts)
	}
	status, raw, evPage := w.eventsPage(t, id, "?after=0&limit=500")
	if status != 200 || len(evPage.Items) == 0 {
		t.Fatalf("读取跨轮事件失败：%d %s", status, raw)
	}
	checkEventShape(t, raw, evPage.Items)
	sawBase2 := false
	for i, it := range evPage.Items {
		if it.Seq != int64(i+1) {
			t.Fatalf("跨轮事件序号应连续：第 %d 条是 #%d", i+1, it.Seq)
		}
		if it.Round == 2 && it.Kind == model.WorkerEventBaseline && it.RunID == nil {
			sawBase2 = true
		}
	}
	if !sawBase2 || evPage.Items[len(evPage.Items)-1].Seq != cSnap.LastSeq {
		t.Fatalf("返工基线或高水位不对：base=%v last=%d snap=%d", sawBase2, evPage.Items[len(evPage.Items)-1].Seq, cSnap.LastSeq)
	}
	t.Logf("外部重交（1/2）→ 返工（2/3）：交付来源与跨轮事件 %d 条、回执 %d 条核对通过", len(evPage.Items), len(cSnap.Receipts))
	w.checkReviewMemory(t, id, false)
	w.acceptanceAction(t, id, c, "approve", "done", 200)
	w.acceptanceAction(t, id, c, "approve", "done", 200)
	w.checkReviewMemory(t, id, true)
	w.waitAcceptance(t, id, "passed")
	facts := w.workerFacts(t, id)
	final := w.snapshot(t, id)
	if final.Session == nil || final.Session.State != model.SessionStateRetained || !final.Session.CanClear || final.Session.ExpiresAt == nil {
		t.Fatalf("验收通过后会话应为可清除的 retained：%+v", final.Session)
	}
	if len(facts.runs) != 3 || facts.runs[1].Mode != "continue" || facts.runs[2].Mode != "resume" || facts.runs[2].Generation != 3 || len(facts.actions) != 3 || len(w.up.calls()) != 5 || final.Budget.Used != (model.BudgetVec{Model: 2, Tool: 1}) {
		t.Fatalf("代次、用量或回执错误 %+v %+v %v", facts.runs, final.Budget, facts.actions)
	}
	db := w.openDB(t)
	var history int
	if err := db.QueryRow(`SELECT count(*) FROM acceptance_history WHERE task_id=? AND
 ((version=? AND json_extract(snapshot,'$.runId')=? AND json_extract(snapshot,'$.digest')=?) OR
 (version=? AND json_extract(snapshot,'$.deliverySource')='external' AND json_extract(snapshot,'$.digest')=?))`, id, a.Version, a.RunID, a.Digest, b.Version, b.Digest).Scan(&history); err != nil || history != 2 {
		t.Fatalf("返工后首轮或重交证据丢失 %d %v", history, err)
	}
	var models, tools, oldEvents int
	if err := db.QueryRow("SELECT used_model,used_tool,(SELECT count(*) FROM worker_events WHERE task_id=? AND execution_round=1 AND seq>?) FROM worker_bindings WHERE task_id=? AND execution_round=1", id, old.LastSeq, id).Scan(&models, &tools, &oldEvents); err != nil || models != 3 || tools != 2 || oldEvents != 0 {
		t.Fatalf("上轮证据变化 %d/%d，越轮事件 %d，%v", models, tools, oldEvents, err)
	}
}

// 返工重用会话，撤权时仍须检查首轮的读取记录。
func TestV4DrillManagedReworkRestrict(t *testing.T) {
	skipLegacyScheduler(t)
	w := newManagedWorld(t, map[int]scriptStep{
		1: {Kind: "tool", Calls: []scriptedCall{{ID: "read", Name: "project__read", Args: map[string]any{"path": "seed.txt"}}}},
		2: {Kind: "text", Text: "已读取。"},
		3: {Kind: "text", Text: "释放执行位。"},
	})
	w.singleSlot(t)
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "seed.txt"), []byte("input"), 0600); err != nil {
		t.Fatal(err)
	}
	id := w.submitPlan(t, cwd, 0, "读取输入", nil, reportReview())
	first := w.waitAcceptance(t, id, "reviewing")
	w.acceptanceAction(t, id, first, "reject", "no", 200)
	rejected := w.waitAcceptance(t, id, "rejected")
	w.up.hold(3)
	defer w.up.release(3)
	w.submit(t, "占住执行位")
	w.up.waitCalls(t, 3, 20*time.Second)
	w.acceptanceAction(t, id, rejected, "rework", "revise", 200)
	s := w.snapshot(t, id)
	var after model.ExecutionSnapshot
	req := model.ExecutionRestrict{Round: s.Round, Version: s.Version, RequestID: "restrict", Execution: &model.ExecutionPolicy{ReadRoots: []string{"reports"}}}
	if r := w.g.api("POST", fmt.Sprintf("/api/tasks/%d/execution/restrict", id), req, &after); r.status != 202 || after.WaitReason != "reconcile" || len(after.Pending) != 1 || len(after.Pending[0].Resolutions) != 1 || after.Pending[0].Resolutions[0] != model.ResolutionReplan {
		t.Fatalf("撤掉前轮读取权限后仍允许旧会话 %d %s", r.status, r.body)
	}
	p := after.Pending[0]
	keep := model.ExecutionDecision{Round: after.Round, Version: after.Version, RequestID: "keep", Action: model.DecisionReconcile, Resolution: model.ResolutionKeep, ExpectedDigest: p.ExpectedDigest}
	if r := w.g.api("POST", fmt.Sprintf("/api/tasks/%d/execution/interactions/%s", id, p.InteractionID), keep, nil); r.status != 422 {
		t.Fatalf("旧会话仍可续接 %d %s", r.status, r.body)
	}
	if w.task(t, id).State != "paused" || len(w.workerFacts(t, id).runs) != 1 {
		t.Fatal("撤权后启动了旧会话")
	}
}

func TestV4DrillManagedReworkGuard(t *testing.T) {
	skipLegacyScheduler(t)
	const path = "reports/a.txt"
	for _, drift := range []bool{false, true} {
		name := "未实质修改"
		if drift {
			name = "排队期间漂移"
		}
		t.Run(name, func(t *testing.T) {
			w := newManagedWorld(t, map[int]scriptStep{
				1: {Kind: "tool", Calls: []scriptedCall{{ID: "first", Name: "project__create", Args: map[string]any{"path": path, "content": "A"}}}},
				2: {Kind: "text", Text: "首次完成。"},
				3: {Kind: "text", Text: "已完成。"},
				4: {Kind: "text", Text: "已完成。"},
			})
			w.singleSlot(t)
			cwd := t.TempDir()
			roots := []string{"reports"}
			id := w.submitPlan(t, cwd, 0, "写报告", map[string]any{"readRoots": roots, "writeRoots": roots, "createRoots": roots, "requiredFiles": []model.RequiredFile{{Path: path, Change: model.ChangeCreate}}}, reportReview())
			first := w.waitAcceptance(t, id, "reviewing")
			w.acceptanceAction(t, id, first, "reject", "no", 200)
			rejected := w.waitAcceptance(t, id, "rejected")
			if drift {
				w.up.hold(3)
				defer w.up.release(3)
				w.submit(t, "暂占执行位")
				w.up.waitCalls(t, 3, 20*time.Second)
			}
			w.acceptanceAction(t, id, rejected, "rework", "revise", 200)
			state := "failed"
			if drift {
				if task := w.task(t, id); task.State != "queued" {
					t.Fatalf("返工没有排队：%s", task.State)
				}
				if err := os.WriteFile(filepath.Join(cwd, path), []byte("other"), 0600); err != nil {
					t.Fatal(err)
				}
				w.up.release(3)
				state = "paused"
			}
			if task, ok := w.waitTaskState(t, id, state, 40*time.Second); !ok {
				t.Fatalf("预期 %s，实测 %s，事件 %v", state, task.State, w.workerFacts(t, id).events)
			}
			s := w.snapshot(t, id)
			facts := w.workerFacts(t, id)
			if s.Round != 2 || len(s.Artifacts) != 1 {
				t.Fatalf("返工快照 %+v", s)
			}
			if drift {
				if s.WaitReason != "reconcile" || s.Artifacts[0].Status != "changed" || len(facts.runs) != 1 || len(w.up.calls()) != 3 || s.Budget.Used != (model.BudgetVec{}) {
					t.Fatalf("漂移后仍执行 %+v %+v", s, facts.runs)
				}
			} else if s.Artifacts[0].Status != "unfulfilled" || len(facts.runs) != 3 || len(w.up.calls()) != 4 || s.Budget.Attempt != 2 || s.Budget.Used != (model.BudgetVec{Model: 2}) {
				t.Fatalf("无变更不应完成 %+v %+v", s, facts.runs)
			}
			if a := w.waitAcceptance(t, id, "pending"); a.ExecutionRound != 2 || a.Round != 2 || a.RunID != "" || a.Digest != "" || len(a.Artifacts) != 0 {
				t.Fatalf("误用上轮证据 %+v", a)
			}
		})
	}
}

func TestV4DrillManagedRequiredDelivery(t *testing.T) {
	skipLegacyScheduler(t)
	const path = "reports/a.txt"
	execution := map[string]any{"readRoots": []string{"reports"}, "writeRoots": []string{"reports"}, "createRoots": []string{"reports"}, "requiredFiles": []model.RequiredFile{{Path: path, Change: model.ChangeCreate}}}
	t.Run("缺交不启动验收", func(t *testing.T) {
		w := newManagedWorld(t, map[int]scriptStep{1: {Kind: "text", Text: "已完成。"}, 2: {Kind: "text", Text: "已完成。"}})
		id := w.submitPlan(t, t.TempDir(), 0, "写报告", execution, reportReview())
		task, ok := w.waitTaskState(t, id, "failed", 60*time.Second)
		if !ok || task.AutoRetry != 1 || len(w.up.calls()) != 2 {
			t.Fatalf("任务 %+v 事件 %v", task, w.workerFacts(t, id).events)
		}
		a := w.waitAcceptance(t, id, "pending")
		if a.Version != 1 || a.Digest != "" || a.RunID != "" {
			t.Fatalf("缺交竟启动了验收 %+v", a)
		}
	})
	t.Run("外部重交", func(t *testing.T) {
		w := newManagedWorld(t, map[int]scriptStep{
			1: {Kind: "tool", Calls: []scriptedCall{{ID: "create-report", Name: "project__create", Args: map[string]any{"path": path, "content": "A"}}}},
			2: {Kind: "text", Text: "已完成。"},
		})
		cwd := t.TempDir()
		id := w.submitPlan(t, cwd, 0, "写报告", execution, reportReview())
		a := w.waitAcceptance(t, id, "reviewing")
		if a.DeliverySource != "engine" || a.ExecutionRound != 1 || a.Round != 1 || a.RunID == "" || a.Digest == "" || len(a.Artifacts) != 1 || a.Artifacts[0].Status != "delivered" {
			t.Fatalf("首次验收 %+v", a)
		}
		file := filepath.Join(cwd, path)
		if err := os.WriteFile(file, nil, 0600); err != nil {
			t.Fatal(err)
		}
		w.acceptanceAction(t, id, a, "redeliver", "empty", 409)
		if err := os.WriteFile(file, []byte("B"), 0600); err != nil {
			t.Fatal(err)
		}
		w.acceptanceAction(t, id, a, "approve", "stale", 409)
		w.acceptanceAction(t, id, a, "redeliver", "new", 200)
		w.acceptanceAction(t, id, a, "redeliver", "new", 200)
		b := w.waitAcceptance(t, id, "reviewing")
		if b.DeliverySource != "external" || b.ExecutionRound != 1 || b.Round != 2 || b.RunID != "" || b.Digest == "" || b.Digest == a.Digest || len(b.Artifacts) != 1 || b.Artifacts[0].Source != "external" || b.Artifacts[0].After == a.Artifacts[0].After {
			t.Fatalf("外部重交 %+v", b)
		}
		w.acceptanceAction(t, id, b, "approve", "ok", 200)
		w.acceptanceAction(t, id, b, "approve", "ok", 200)
		w.waitAcceptance(t, id, "passed")
		facts := w.workerFacts(t, id)
		if len(facts.runs) != 1 || len(facts.actions) != 1 || len(w.up.calls()) != 2 || facts.runs[0].RunID != a.RunID {
			t.Fatalf("重交多做了工作 %+v", facts.runs)
		}
	})
}
