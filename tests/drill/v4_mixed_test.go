package drill

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func (w *managedWorld) submitPriority(t *testing.T, agent int64, priority string) int64 {
	t.Helper()
	var task drillTaskView
	body := map[string]any{"cwd": t.TempDir(), "noSpec": true, "agentId": agent, "priority": priority, "prompt": "汇总记录"}
	if r := w.g.api("POST", "/api/tasks", body, &task); r.status != 202 || task.ID == 0 {
		t.Fatalf("提交 %s 任务失败 %d %s", priority, r.status, r.body)
	}
	return task.ID
}

// SC-505：留出空执行位，排除因并发上限未启动的假阳性。
func TestV4DrillManagedMixedYield(t *testing.T) {
	skipLegacyScheduler(t)
	w := newManagedWorld(t, map[int]scriptStep{
		1: {Kind: "status", Code: 429, ECode: "rate_limit_exceeded"},
		2: {Kind: "tool", Calls: []scriptedCall{{ID: "q", Name: "ask_user", Args: map[string]any{"question": "如何汇总？", "options": []any{"表格", "列表"}}}}},
	})
	w.setSchedule(t, 2)
	old, _ := w.g.createFakeAgent(t, "旧适配器", w.group, fr142QuickScript(t))
	w.up.hold(2)
	defer w.up.release(2)
	high := w.submitPriority(t, w.agent, "high")
	if task, ok := w.waitTaskState(t, high, "waiting_quota", 35*time.Second); !ok {
		t.Fatalf("额度等待未建立 %s", task.State)
	}
	low := w.submitPriority(t, old, "low")
	if task, ok := w.waitTaskState(t, low, "yielding", 10*time.Second); !ok {
		t.Fatalf("旧任务没有让路 %s", task.State)
	}
	assertYield := func() {
		t.Helper()
		var v drillTaskView
		if r := w.g.api("GET", fmt.Sprintf("/api/tasks/%d", low), nil, &v); r.status != 200 || v.State != "yielding" || v.YieldingTo == nil || *v.YieldingTo != high || len(v.Runs) != 0 {
			t.Fatalf("让路失效 %d %s %v 执行 %d", r.status, v.State, v.YieldingTo, len(v.Runs))
		}
	}
	assertYield()
	if r := w.g.api("POST", fmt.Sprintf("/api/upstreams/%d/unpin", w.upstream), nil, nil); r.status != 200 {
		t.Fatalf("恢复上游失败 %d %s", r.status, r.body)
	}
	w.up.waitCalls(t, 2, drillInterval+30*time.Second)
	for _, priority := range []string{"medium", "low"} {
		if r := w.g.api("PATCH", fmt.Sprintf("/api/tasks/%d", low), map[string]any{"priority": priority}, nil); r.status != 202 {
			t.Fatalf("重排失败 %d %s", r.status, r.body)
		}
		if w.task(t, high).State != "running" {
			t.Fatal("没有进入额度重试运行窗口")
		}
		assertYield()
	}
	w.up.release(2)
	if task, ok := w.waitTaskState(t, high, "paused", 30*time.Second); !ok || w.snapshot(t, high).WaitReason != "question" {
		t.Fatalf("重试后未等人工 %s", task.State)
	}
	if task, ok := w.waitTaskState(t, low, "done", 15*time.Second); !ok {
		t.Fatalf("转等人工没有释放旧任务 %s", task.State)
	}
	facts := w.workerFacts(t, high)
	if len(facts.runs) != 2 || len(facts.reservations) != 2 || w.snapshot(t, high).Budget.Used.Model != 2 || w.task(t, high).AutoRetry != 0 {
		t.Fatalf("额度重试计费或代次错误 %+v", facts.runs)
	}
	t.Log("额度重试期间旧任务启动 0 次，转等人工后旧任务完成，高优先级模型预扣 2 次")
}

func TestV4DrillManagedStopInFlight(t *testing.T) {
	skipLegacyScheduler(t)
	for _, action := range []string{"pause", "disable", "cancel", "timeout"} {
		t.Run(action, func(t *testing.T) {
			step := scriptStep{Kind: "tool", Calls: []scriptedCall{{ID: "late", Name: "project__create", Args: map[string]any{"path": "out/late", "content": "x"}}}}
			w := newManagedWorld(t, map[int]scriptStep{1: step, 2: step})
			w.singleSlot(t)
			w.up.hold(1)
			defer w.up.release(1)
			if action == "timeout" {
				if r := w.g.api("PATCH", fmt.Sprintf("/api/agents/%d", w.agent), map[string]any{"maxRunMs": 5000}, nil); r.status != 200 {
					t.Fatalf("设时限失败 %d %s", r.status, r.body)
				}
				w.up.hold(2)
				defer w.up.release(2)
			}
			cwd := t.TempDir()
			id := w.submitIn(t, cwd, "生成报告", map[string]any{"readRoots": []string{"out"}, "writeRoots": []string{"out"}, "createRoots": []string{"out"}})
			waitExit := func(n int) func() {
				t.Helper()
				w.up.waitCalls(t, n, 40*time.Second)
				db := w.openDB(t)
				defer db.Close()
				var pid int
				if err := db.QueryRow("SELECT pid FROM worker_runs WHERE task_id=? AND generation=?", id, n).Scan(&pid); err != nil || pid <= 0 {
					t.Fatalf("宿主 PID %d %v", pid, err)
				}
				return watchDrillHost(t, pid)
			}
			exited := waitExit(1)
			want, runs := "paused", 1
			switch action {
			case "disable":
				if r := w.g.api("POST", fmt.Sprintf("/api/agents/%d/disable", w.agent), nil, nil); r.status != 200 {
					t.Fatalf("停用失败 %d %s", r.status, r.body)
				}
			case "timeout":
				want, runs = "failed", 2
				second := waitExit(2)
				exited()
				exited = second
			default:
				if action == "cancel" {
					want = "cancelled"
				}
				if status, msg := w.act(t, id, action); status != 202 {
					t.Fatalf("%s %d %s", action, status, msg)
				}
			}
			task, ok := w.waitTaskState(t, id, want, 35*time.Second)
			if !ok {
				t.Fatalf("停止后 %s，预期 %s 事件 %v", task.State, want, w.workerFacts(t, id).events)
			}
			exited()
			w.up.release(1)
			w.up.release(2)
			old, _ := w.g.createFakeAgent(t, "旧适配器", w.group, fr142QuickScript(t))
			if oldTask, ok := w.waitTaskState(t, w.submitPriority(t, old, "low"), "done", 20*time.Second); !ok {
				t.Fatalf("旧任务没有取得执行位 %s", oldTask.State)
			}
			facts := w.workerFacts(t, id)
			if len(facts.actions) != 0 || len(facts.runs) != runs || len(w.up.calls()) != runs || task.AutoRetry != runs-1 || w.snapshot(t, id).Budget.Used.Model != runs {
				t.Fatalf("出现多余执行、动作或计费 %+v %v 重试 %d", facts.runs, facts.actions, task.AutoRetry)
			}
			if _, err := os.Stat(filepath.Join(cwd, "out", "late")); !os.IsNotExist(err) {
				t.Fatal("停止后发生写入")
			}
			t.Logf("%s 任务=%s 代次=%d 重试=%d 写入=0 宿主已退出", action, task.State, runs, task.AutoRetry)
		})
	}
}
