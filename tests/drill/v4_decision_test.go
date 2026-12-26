package drill

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"tgw/internal/model"
)

func (w *managedWorld) snapshot(t *testing.T, id int64) *model.ExecutionSnapshot {
	t.Helper()
	var view struct{ Execution *model.ExecutionSnapshot }
	r := w.g.api(http.MethodGet, fmt.Sprintf("/api/tasks/%d", id), nil, &view)
	if r.status != 200 || view.Execution == nil {
		t.Fatalf("读取执行快照失败 %d %s", r.status, r.body)
	}
	return view.Execution
}

// 模型预算用尽后只追加一份，旧请求重放不能重置用量或重复启动。
func TestV4DrillManagedExtendBudget(t *testing.T) {
	skipLegacyScheduler(t)
	steps := map[int]scriptStep{}
	cwd := t.TempDir()
	for i := 1; i <= 32; i++ {
		name := fmt.Sprintf("input-%02d.txt", i)
		if err := os.WriteFile(filepath.Join(cwd, name), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		steps[i] = scriptStep{Kind: "tool", Calls: []scriptedCall{{ID: fmt.Sprintf("read-%d", i), Name: "project__read", Args: map[string]any{"path": name}}}}
	}
	steps[33] = scriptStep{Kind: "text", Text: "已汇总。"}
	w := newManagedWorld(t, steps)
	id := w.submitIn(t, cwd, "依次读取目录里的文件", nil)
	if task, ok := w.waitTaskState(t, id, "paused", 90*time.Second); !ok {
		t.Fatalf("未暂停 %s 请求 %d %+v", task.State, len(w.up.calls()), w.workerFacts(t, id).runs)
	}
	snap := w.snapshot(t, id)
	if snap.WaitReason != model.WaitBudget || len(snap.Pending) != 1 || len(w.up.calls()) != 32 {
		var tail string
		var code int
		if err := w.openDB(t).QueryRow("SELECT stderr_tail,exit_code FROM worker_runs WHERE task_id=? ORDER BY generation DESC LIMIT 1", id).Scan(&tail, &code); err != nil {
			t.Log(err)
		}
		t.Fatalf("等待 %s 实测请求 %d %+v 退出 %d %s", snap.WaitReason, len(w.up.calls()), w.workerFacts(t, id).runs, code, tail)
	}
	path := fmt.Sprintf("/api/tasks/%d/execution/interactions/budget", id)
	req := model.ExecutionDecision{Round: snap.Round, Version: snap.Version, Action: model.DecisionExtendBudget, RequestID: "plus"}
	for i := 0; i < 2; i++ {
		var result model.ExecutionSnapshot
		r := w.g.api("POST", path, req, &result)
		if r.status != 202 || result.Budget.Limit != (model.BudgetVec{Model: 64, Tool: 128, Debug: 6}) || (i == 0 && result.Budget.Used != snap.Budget.Used) {
			t.Fatalf("追加错误 %d %s", r.status, r.body)
		}
	}
	if task, ok := w.waitTaskState(t, id, "done", 30*time.Second); !ok || len(w.up.calls()) != 33 || len(w.workerFacts(t, id).runs) != 2 {
		t.Fatalf("追加后 %s 请求 %d %+v", task.State, len(w.up.calls()), w.workerFacts(t, id).runs)
	}
}

func (w *managedWorld) singleSlot(t *testing.T) {
	t.Helper()
	w.setSchedule(t, 1)
}

func (w *managedWorld) setSchedule(t *testing.T, slots int) {
	t.Helper()
	var config struct {
		Schedule map[string]any `json:"schedule"`
	}
	if r := w.g.api("GET", "/api/settings", nil, &config); r.status != 200 || config.Schedule == nil {
		t.Fatalf("读取调度配置 %d", r.status)
	}
	config.Schedule["maxConcurrent"] = slots
	config.Schedule["retryIntervalMs"] = drillIntervalMS
	if r := w.g.api("PUT", "/api/settings", config, nil); r.status != 200 {
		t.Fatalf("设置调度参数失败 %d %s", r.status, r.body)
	}
}

func TestV4DrillManagedRestrictPending(t *testing.T) {
	skipLegacyScheduler(t)
	w := newManagedWorld(t, map[int]scriptStep{
		1: {Kind: "tool", Calls: []scriptedCall{{ID: "create", Name: "project__create", Args: map[string]any{"path": "out/x", "content": "x"}}}},
		2: {Kind: "text", Text: "第二项任务已完成。"},
	})
	w.singleSlot(t)
	id := w.submit(t, "待批准")
	if task, ok := w.waitTaskState(t, id, "paused", 40*time.Second); !ok {
		t.Fatalf("未挂起 %s", task.State)
	}
	snap := w.snapshot(t, id)
	other := w.submit(t, "另一项任务")
	if task, ok := w.waitTaskState(t, other, "done", 40*time.Second); !ok {
		t.Fatalf("等待期间无法调度另一项任务 %s", task.State)
	}
	path := fmt.Sprintf("/api/tasks/%d/execution/restrict", id)
	req := map[string]any{"round": snap.Round, "version": snap.Version, "requestId": "restrict", "execution": map[string]any{"writeRoots": []string{}}}
	var after model.ExecutionSnapshot
	for i := 0; i < 2; i++ {
		if r := w.g.api("POST", path, req, &after); r.status != 202 || after.PolicyVersion != 2 || after.Version != snap.Version+1 || len(after.Pending) != 1 || len(after.Pending[0].Actions) != 1 || after.Pending[0].Actions[0] != "deny" {
			t.Fatalf("撤权失败 %d %s", r.status, r.body)
		}
	}
	req["execution"] = map[string]any{"writeRoots": []string{"."}}
	if r := w.g.api("POST", path, req, nil); r.status != 409 || drillErrCode(r.body) != "decision_conflict" {
		t.Fatalf("同号冲突 %d %s", r.status, r.body)
	}
	req["requestId"] = "widen"
	req["version"] = after.Version
	if r := w.g.api("POST", path, req, nil); r.status != 422 {
		t.Fatalf("越权未拒绝 %d %s", r.status, r.body)
	}
	p := after.Pending[0]
	approve := model.ExecutionDecision{RequestID: "late", Round: after.Round, Version: after.Version, Action: model.DecisionApproveOnce, ExpectedDigest: p.ExpectedDigest}
	if r := w.g.api("POST", fmt.Sprintf("/api/tasks/%d/execution/interactions/%s", id, p.InteractionID), approve, nil); r.status != 422 {
		t.Fatalf("撤权后仍可批准 %d %s", r.status, r.body)
	}
	if len(w.workerFacts(t, id).actions) != 0 {
		t.Fatal("撤权后工具不应执行")
	}
}

// 通过公开接口解除挂起，真实宿主必须恢复旧中断，不能靠重发任务指令生成另一次写入。
func TestV4DrillManagedDecisions(t *testing.T) {
	skipLegacyScheduler(t)
	for _, action := range []string{model.DecisionApproveOnce, model.DecisionDeny, model.DecisionAnswer} {
		t.Run(action, func(t *testing.T) {
			call := scriptedCall{ID: "call-create", Name: "project__create", Args: map[string]any{"path": "out/x.txt", "content": "x"}}
			if action == model.DecisionAnswer {
				call = scriptedCall{ID: "call-question", Name: "ask_user", Args: map[string]any{"question": "汇总方式？", "options": []any{"表格", "列表"}}}
			}
			w := newManagedWorld(t, map[int]scriptStep{1: {Kind: "tool", Calls: []scriptedCall{call}}, 2: {Kind: "text", Text: "已按答复处理。"}})
			cwd := t.TempDir()
			id := w.submitIn(t, cwd, "按要求执行", nil)
			if task, ok := w.waitTaskState(t, id, "paused", 40*time.Second); !ok {
				t.Fatalf("未挂起 %s", task.State)
			}
			snap := w.snapshot(t, id)
			if len(snap.Pending) != 1 {
				t.Fatalf("待办数 %d，原因 %s", len(snap.Pending), snap.WaitReason)
			}
			p := snap.Pending[0]
			path := fmt.Sprintf("/api/tasks/%d/execution/interactions/%s", id, p.InteractionID)
			req := model.ExecutionDecision{RequestID: "decide-1", Round: snap.Round, Version: snap.Version, Action: action, ExpectedDigest: p.ExpectedDigest}
			if action == model.DecisionAnswer {
				if p.Question != "汇总方式？" || len(p.Options) != 2 {
					t.Fatalf("问题或选项不符 %+v", p)
				}
				req.Answer = "其他"
				if r := w.g.api("POST", path, req, nil); r.status != 422 {
					t.Fatalf("非法选项应拒绝 %d %s", r.status, r.body)
				}
				req.Answer = "列表"
			}
			var after model.ExecutionSnapshot
			if r := w.g.api("POST", path, req, &after); r.status != 202 || after.Version != snap.Version+1 || len(after.Pending) != 0 {
				t.Fatalf("决定失败 %d %s", r.status, r.body)
			}
			if r := w.g.api("POST", path, req, nil); r.status != 202 {
				t.Fatalf("重放失败 %d %s", r.status, r.body)
			}
			req.RequestID = "decide-2"
			if r := w.g.api("POST", path, req, nil); r.status != 409 || drillErrCode(r.body) != "version_conflict" {
				t.Fatalf("旧版本未被拒绝 %d %s", r.status, r.body)
			}
			if task, ok := w.waitTaskState(t, id, "done", 25*time.Second); !ok {
				t.Fatalf("没有完成 %s %v %+v", task.State, w.workerFacts(t, id).events, w.workerFacts(t, id).runs)
			}
			facts := w.workerFacts(t, id)
			if len(facts.runs) != 2 || len(w.up.calls()) != 2 || facts.runs[1].Mode != "resume" {
				t.Fatalf("恢复未沿用原回合 %+v %v", facts.runs, facts.events)
			}
			data, err := os.ReadFile(filepath.Join(cwd, "out", "x.txt"))
			if action == model.DecisionApproveOnce {
				if err != nil || string(data) != "x" || len(facts.actions) != 1 {
					t.Fatalf("写入不符 %v %v", err, facts.actions)
				}
			} else if !os.IsNotExist(err) {
				t.Errorf("未批准却写入 %v", err)
			}
			if action == model.DecisionAnswer {
				db := w.openDB(t)
				var n int
				if err := db.QueryRow("SELECT count(*) FROM worker_interactions WHERE task_id=? AND delivered=1 AND decision='answer' AND answer_enc=''", id).Scan(&n); err != nil || n != 1 {
					t.Fatalf("回答未投递或密文未清除 %d %v", n, err)
				}
			}
		})
	}
}
