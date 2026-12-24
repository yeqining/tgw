package drill

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"tgw/internal/model"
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

func TestV4DrillManagedRequiredDelivery(t *testing.T) {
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
