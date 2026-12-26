package drill

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"tgw/internal/model"
)

// 复用任务自身的等待状态和唯一执行位卡住两处窗口。只结束本演练创建的 TGW。
func TestV4DrillManagedPendingRestart(t *testing.T) {
	skipLegacyScheduler(t)
	for _, decided := range []bool{false, true} {
		window := "pending"
		if decided {
			window = "decided"
		}
		t.Run(window, func(t *testing.T) {
			steps := map[int]scriptStep{
				1: {Kind: "tool", Calls: []scriptedCall{{ID: "one-write", Name: "project__create", Args: map[string]any{"path": "reports/a.txt", "content": "A"}}}},
				2: {Kind: "text", Text: "执行完成。"},
				3: {Kind: "text", Text: "续接完成。"},
			}
			w := newManagedWorld(t, steps)
			w.singleSlot(t)
			cwd := t.TempDir()
			id := w.submitPlan(t, cwd, 0, "写报告", map[string]any{
				"readRoots": []string{"reports"}, "writeRoots": []string{"reports"},
				"requiredFiles": []model.RequiredFile{{Path: "reports/a.txt", Change: model.ChangeCreate}},
			}, reportReview())
			if task, ok := w.waitTaskState(t, id, "paused", 40*time.Second); !ok {
				t.Fatalf("未挂起 %s", task.State)
			}
			snap := w.snapshot(t, id)
			if snap.WaitReason != "approval" || len(snap.Pending) != 1 {
				t.Fatalf("不是审批等待 %+v", snap)
			}
			p := snap.Pending[0]
			path := fmt.Sprintf("/api/tasks/%d/execution/interactions/%s", id, p.InteractionID)
			req := model.ExecutionDecision{Round: snap.Round, Version: snap.Version, RequestID: "once", ExpectedDigest: p.ExpectedDigest, Action: model.DecisionApproveOnce}
			approve := func() {
				t.Helper()
				if r := w.g.api("POST", path, req, nil); r.status != 202 {
					t.Fatalf("批准失败 %d %s", r.status, r.body)
				}
			}
			file := filepath.Join(cwd, "reports", "a.txt")
			before := w.workerFacts(t, id)
			if len(before.runs) != 1 || len(before.actions) != 0 || len(before.reservations) != 1 {
				t.Fatalf("初始执行次数错误 %+v", before.runs)
			}
			if decided {
				w.up.hold(2)
				blocker := w.submit(t, "占用唯一执行位")
				w.up.waitCalls(t, 2, 30*time.Second)
				if w.task(t, blocker).State != "running" {
					t.Fatal("没有占住执行位")
				}
				approve()
				facts := w.workerFacts(t, id)
				if w.task(t, id).State != "queued" || len(facts.runs) != 1 || len(facts.actions) != 0 {
					t.Fatalf("未停在决定已存、尚未投递 %+v", facts.runs)
				}
				db := w.openDB(t)
				var count int
				if err := db.QueryRow("SELECT count(*) FROM worker_interactions WHERE task_id=? AND decision='approve_once' AND delivered=0 AND consumed=0 AND authorization_id<>''", id).Scan(&count); err != nil || count != 1 {
					t.Fatalf("批准没有落库 %d %v", count, err)
				}
				db.Close()
			}
			if _, err := os.Stat(file); !os.IsNotExist(err) {
				t.Fatal("恢复前不应写入")
			}
			port, dir := w.g.port, w.g.dataDir
			stopProcess(w.g.cmd)
			waitPortFreeDrill(port)
			if decided {
				w.up.release(2)
			}
			g, err := startGatewayExe(w.exe, dir, "127.0.0.1", port)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { stopProcess(g.cmd) })
			w.g = g
			if !decided {
				next := w.snapshot(t, id)
				if next.Version != snap.Version || next.Round != snap.Round || len(next.Pending) != 1 || next.Pending[0].InteractionID != p.InteractionID || next.Pending[0].ExpectedDigest != p.ExpectedDigest || next.Budget.Used != snap.Budget.Used {
					t.Fatalf("重启改变了待办 %+v", next)
				}
				if _, err := os.Stat(file); !os.IsNotExist(err) || len(w.up.calls()) != 1 {
					t.Fatal("未经决定发生写入或模型请求")
				}
				if status, _ := w.act(t, id, "resume"); status != 409 {
					t.Fatal("普通继续绕过审批")
				}
				approve()
			}
			if task, ok := w.waitTaskState(t, id, "done", 35*time.Second); !ok {
				t.Fatalf("重启后任务 %s %+v", task.State, w.workerFacts(t, id).events)
			}
			approve() // 同号重放不产生第三代
			facts := w.workerFacts(t, id)
			w.checkCrashSettlement(t, id, 1, 1)
			result := w.snapshot(t, id)
			data, err := os.ReadFile(file)
			if err != nil || string(data) != "A" || len(facts.actions) != 1 || facts.actions[0] != "project__create:confirmed:create" || len(facts.runs) != 2 || facts.runs[1].Mode != "resume" || facts.runs[0].RunID == facts.runs[1].RunID || facts.sessionID != before.sessionID || result.Budget.Used != (model.BudgetVec{Model: 2, Tool: 1}) || len(facts.reservations) != 3 {
				t.Fatalf("恢复结果不符 %v %+v %+v %+v", err, facts.actions, facts.runs, result.Budget)
			}
			t.Logf("窗口=%s 任务=%d 轮次=%d 执行=%s→%s 写入回执=%d 模型=%d 工具=%d", window, id, result.Round, facts.runs[0].RunID, facts.runs[1].RunID, len(facts.actions), result.Budget.Used.Model, result.Budget.Used.Tool)
		})
	}
}
