package integration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/internal/store"
)

type acceptanceEnv struct {
	*v3Env
	dir, path string
	project   int64
}

func newAcceptanceEnv(t *testing.T) *acceptanceEnv {
	t.Helper()
	v := newV3Env(t)
	agent := v.AddFakeAgent(v.addBasicGroup(), FakeAgentOptions{Name: "验收测试", Script: script(map[string]any{"session": "new"}, map[string]any{"exit": 0})})
	e := &acceptanceEnv{v3Env: v, dir: makeProjectDir(t, true, false, "001-test")}
	var p struct{ ID int64 }
	e.expect("POST", "/api/projects", map[string]any{"name": "验收项目", "cwd": e.dir, "defaultAgentId": agent}, 201, &p)
	e.project = p.ID
	e.path = fmt.Sprintf("/api/projects/%d", p.ID)
	return e
}
func (e *acceptanceEnv) expect(method, path string, body any, status int, dst any) {
	e.t.Helper()
	r := e.API(method, path, body)
	if r.Status != status {
		e.t.Fatalf("%s %s 期望 %d，得到 %d：%s", method, path, status, r.Status, r.Body)
	}
	if dst != nil {
		e.decode(r, dst)
	}
}
func (e *acceptanceEnv) waitAcceptance(id int64, status string) *model.Acceptance {
	e.t.Helper()
	var a *model.Acceptance
	e.WaitTask(id, func(_ *model.Task) bool {
		var err error
		a, err = e.Store.Acceptance(context.Background(), id)
		if err != nil {
			e.t.Fatal(err)
		}
		if a == nil {
			e.t.Fatal("缺少验收记录")
		}
		if a.Status == "error" && status != "error" {
			e.t.Fatalf("验收异常：%+v", a)
		}
		return a.Status == status
	}, "验收 "+status)
	return a
}
func (e *acceptanceEnv) act(id int64, action string, a *model.Acceptance, key string, status int) {
	e.t.Helper()
	e.expect("POST", fmt.Sprintf("/api/tasks/%d/acceptance/%s", id, action), model.AcceptanceAction{Version: a.Version, RequestID: key, Checked: []int{0}, Reason: "需修订"}, status, nil)
}
func manualPlan() *model.AcceptancePlan {
	return &model.AcceptancePlan{Mode: "manual", Criteria: []string{"核对界面"}}
}

// 确认前检查版本，重复请求不重复返工，超过 24 小时仍能定位待办。
func TestAcceptanceReviewReworkAndStaleEvidence(t *testing.T) {
	e := newAcceptanceEnv(t)
	body := map[string]any{"projectId": e.project, "prompt": "核对列表", "requireAcceptance": true}
	e.expect("POST", "/api/tasks", body, 422, nil)
	body["acceptance"] = manualPlan()
	var task model.Task
	e.expect("POST", "/api/tasks", body, 202, &task)
	id := task.ID
	a := e.waitAcceptance(id, "reviewing")
	e.Clock.Advance(25 * time.Hour)
	var list struct{ Total int }
	e.expect("GET", "/api/tasks", nil, 200, &list)
	if list.Total != 1 {
		t.Fatal("待办不应按执行终态隐藏")
	}
	e.expect("POST", fmt.Sprintf("/api/tasks/%d/acceptance/approve", id), model.AcceptanceAction{Version: a.Version, RequestID: "empty"}, 422, nil)
	e.act(id, "reject", a, "no", 200)
	e.act(id, "approve", a, "old", 409)
	a = e.waitAcceptance(id, "rejected")
	e.act(id, "rework", a, "again", 200)
	e.act(id, "rework", a, "again", 200)
	a = e.waitAcceptance(id, "reviewing")
	if a.Round != 2 {
		t.Fatalf("错误轮次 %+v", a)
	}
	if err := os.WriteFile(filepath.Join(e.dir, "edited.md"), []byte("变更"), 0600); err != nil {
		t.Fatal(err)
	}
	e.act(id, "approve", a, "stale", 409)
	e.act(id, "redeliver", a, "updated", 200)
	a = e.waitAcceptance(id, "reviewing")
	e.act(id, "approve", a, "ok", 200)
	e.act(id, "approve", a, "ok", 200)
	e.waitAcceptance(id, "passed")
	runs, err := e.Store.ListRuns(context.Background(), id)
	if err != nil || len(runs) != 2 {
		t.Fatalf("应只启动两次，得到 %d, %v", len(runs), err)
	}
	t.Logf("SC-302 / SC-304 agent 执行 %d 次，重新交付后第 %d 轮确认", len(runs), a.Round)
}

// 测试进程自身作为检查预设。只有命令行末项带约定标志时才生成报告。
func TestAcceptanceReportHelper(t *testing.T) {
	if os.Args[len(os.Args)-1] == "acceptance-dependency" {
		// 模拟外部工具未就绪。修复环境不改变工作目录内的交付物。
		if _, err := os.Stat(os.Args[len(os.Args)-2]); err != nil {
			t.Fatal("测试依赖未就绪")
		}
		return
	}
	if os.Args[len(os.Args)-1] == "acceptance-interrupt" {
		time.Sleep(30 * time.Second)
		return
	}
	if os.Args[len(os.Args)-1] != "acceptance-helper" {
		return
	}
	if err := os.WriteFile("report.txt", []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestAcceptanceAutomaticAndCombined(t *testing.T) {
	e := newAcceptanceEnv(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	check := model.CheckPreset{ID: "test", Name: "报告校验", Program: exe, Args: []string{"-test.run=^TestAcceptanceReportHelper$", "--", "acceptance-helper"}, Report: "report.txt"}
	fail := check
	fail.ID = "missing"
	fail.Report = "missing.txt"
	cfg := model.AcceptanceConfig{Presets: []model.CheckPreset{check, fail}, DefaultPlan: &model.AcceptancePlan{Mode: "auto", CheckIDs: []string{"test"}}}
	e.expect("PUT", e.path+"/acceptance", cfg, 200, nil)
	e.expect("PUT", e.path+"/acceptance", cfg, 409, nil)
	var task model.Task
	body := map[string]any{"projectId": e.project, "requireAcceptance": true, "prompt": "运行检查"}
	e.expect("POST", "/api/tasks", body, 202, &task)
	a := e.waitAcceptance(task.ID, "passed")
	if len(a.Results) != 1 || a.Source != "project" || a.Results[0].Status != "passed" {
		t.Fatalf("自动证据错误 %+v", a)
	}
	body["acceptance"] = model.AcceptancePlan{Mode: "both", CheckIDs: []string{"test"}, Criteria: []string{"可用"}}
	e.expect("POST", "/api/tasks", body, 202, &task)
	a = e.waitAcceptance(task.ID, "reviewing")
	e.act(task.ID, "reject", a, "reject", 200)
	a = e.waitAcceptance(task.ID, "rejected")
	e.act(task.ID, "rerun", a, "again", 200)
	a = e.waitAcceptance(task.ID, "reviewing")
	e.act(task.ID, "approve", a, "accept", 200)
	runs, err := e.Store.ListRuns(context.Background(), task.ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("仅重跑检查不应启动 agent: %v %v", runs, err)
	}
	body["acceptance"] = model.AcceptancePlan{Mode: "auto", CheckIDs: []string{"missing"}}
	e.expect("POST", "/api/tasks", body, 202, &task)
	a = e.waitAcceptance(task.ID, "error")
	e.act(task.ID, "approve", a, "invalid", 409)
	t.Log("SC-301 自动与双重验收均通过，缺报告不能确认，重跑未启动 agent")
}

func TestAcceptanceBatchDependencies(t *testing.T) {
	e := newAcceptanceEnv(t)
	path := e.path + "/drafts"
	add := func(name string, dep ...int64) int64 {
		var d model.TaskDraft
		e.expect("POST", path, map[string]any{"title": name, "prompt": name, "acceptance": manualPlan(), "dependsOn": dep}, 201, &d)
		return d.ID
	}
	a := add("接口")
	b := add("列表", a)
	c := add("文档")
	d := add("交付", b, c)
	e.expect("POST", path+"/dispatch", map[string]any{"draftIds": []int64{c, d}, "requireAcceptance": true}, 422, nil)
	e.expect("PATCH", fmt.Sprintf("%s/%d", path, a), map[string]any{"dependsOn": []int64{b}}, 200, nil)
	e.expect("POST", path+"/dispatch", map[string]any{"requireAcceptance": true}, 422, nil)
	e.expect("PATCH", fmt.Sprintf("%s/%d", path, a), map[string]any{"dependsOn": []int64{}}, 200, nil)
	var batch struct{ Items []model.Task }
	e.expect("POST", path+"/dispatch", map[string]any{"requireAcceptance": true}, 202, &batch)
	if len(batch.Items) != 4 {
		t.Fatalf("批次未完整递交 %+v", batch)
	}
	a, b, c, d = batch.Items[0].ID, batch.Items[1].ID, batch.Items[2].ID, batch.Items[3].ID
	aa := e.waitAcceptance(a, "reviewing")
	cc := e.waitAcceptance(c, "reviewing")
	var list struct{ Total int }
	e.expect("GET", "/api/tasks?acceptance=blocked", nil, 200, &list)
	if list.Total != 2 {
		t.Fatalf("预期两项受阻，得到 %d", list.Total)
	}
	e.act(c, "approve", cc, "c", 200)
	if e.Task(b).State != model.TaskQueued || e.Task(d).State != model.TaskQueued {
		t.Fatal("依赖提前放行")
	}
	e.act(a, "reject", aa, "needs-work", 200)
	aa = e.waitAcceptance(a, "rejected")
	e.act(a, "rework", aa, "fix", 200)
	aa = e.waitAcceptance(a, "reviewing")
	if runs, err := e.Store.ListRuns(context.Background(), b); err != nil || len(runs) != 0 {
		t.Fatal("前置返工中不应放行")
	}
	e.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = true })
	e.act(a, "approve", aa, "a", 200)
	e.Restart()
	if e.Task(b).State != model.TaskQueued {
		t.Fatal("全局暂停时不应启动已经解锁的任务")
	}
	e.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = false })
	bb := e.waitAcceptance(b, "reviewing")
	if e.Task(d).State != model.TaskQueued {
		t.Fatal("多前置条件只通过一项时不可启动")
	}
	e.act(b, "approve", bb, "b", 200)
	e.waitAcceptance(d, "reviewing")
	t.Log("SC-303 4 项任务，2 项受阻，独立项先完成，最后一项等两个前置均通过后启动")
}

// 检查中重启不能让缺证据的任务通过，也不能静默重放项目程序。
func TestAcceptanceRestartAndConcurrentDecision(t *testing.T) {
	e := newAcceptanceEnv(t)
	ctx := context.Background()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	check := model.CheckPreset{ID: "slow", Name: "长检查", Program: exe, Args: []string{"-test.run=^TestAcceptanceReportHelper$", "--", "acceptance-interrupt"}}
	cfg := model.AcceptanceConfig{Presets: []model.CheckPreset{check}, DefaultPlan: &model.AcceptancePlan{Mode: "auto", CheckIDs: []string{"slow"}}}
	e.expect("PUT", e.path+"/acceptance", cfg, 200, nil)
	var first, second model.Task
	body := map[string]any{"projectId": e.project, "requireAcceptance": true, "prompt": "复核交付", "acceptance": manualPlan()}
	e.expect("POST", "/api/tasks", body, 202, &first)
	review := e.waitAcceptance(first.ID, "reviewing")
	delete(body, "acceptance")
	e.expect("POST", "/api/tasks", body, 202, &second)
	before := e.waitAcceptance(second.ID, "checking")
	e.Restart()
	after := e.waitAcceptance(second.ID, "error")
	if after.Version != before.Version+1 {
		t.Fatalf("中断记录不唯一 %+v", after)
	}
	e.Restart()
	if e.waitAcceptance(second.ID, "error").Version != after.Version || e.waitAcceptance(first.ID, "reviewing").Version != review.Version {
		t.Fatal("不应重放已中断的检查或丢失待确认的交付")
	}
	results := make(chan error, 2)
	for _, action := range []string{"approve", "reject"} {
		go func(action string) {
			_, err := e.Sched.Decide(ctx, first.ID, action, model.AcceptanceAction{Version: review.Version, RequestID: action, Reason: "待修订", Checked: []int{0}})
			results <- err
		}(action)
	}
	var won, conflicts int
	for i := 0; i < 2; i++ {
		err := <-results
		if err == nil {
			won++
		} else if errors.Is(err, store.ErrAcceptanceConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	current, err := e.Store.Acceptance(ctx, first.ID)
	if err != nil || current.Version != review.Version+1 || won != 1 || conflicts != 1 {
		t.Fatalf("并发决定异常 %+v %v", current, err)
	}
	t.Logf("SC-304 重启 2 次，中断的检查未重放，并发确认与退回生效 %d 次、冲突 %d 次", won, conflicts)
}

func TestAcceptanceFailedCheckRetryThenRework(t *testing.T) {
	e := newAcceptanceEnv(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "ready")
	preset := model.CheckPreset{ID: "dependency", Name: "依赖检查", Program: exe, Args: []string{"-test.run=^TestAcceptanceReportHelper$", "--", marker, "acceptance-dependency"}}
	cfg := model.AcceptanceConfig{Presets: []model.CheckPreset{preset}, DefaultPlan: &model.AcceptancePlan{Mode: "both", CheckIDs: []string{"dependency"}, Criteria: []string{"覆盖异常路径"}}}
	e.expect("PUT", e.path+"/acceptance", cfg, 200, nil)
	var task model.Task
	e.expect("POST", "/api/tasks", map[string]any{"projectId": e.project, "requireAcceptance": true, "prompt": "验证异常路径"}, 202, &task)
	a := e.waitAcceptance(task.ID, "failed")
	if len(a.Results) != 1 || a.Results[0].Status != "failed" {
		t.Fatalf("应记录非零退出结果 %+v", a)
	}
	if err := os.WriteFile(marker, []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	e.act(task.ID, "rerun", a, "retry", 200)
	again := e.waitAcceptance(task.ID, "reviewing")
	runs, err := e.Store.ListRuns(context.Background(), task.ID)
	if err != nil || len(runs) != 1 || again.Round != a.Round || again.Digest != a.Digest {
		t.Fatal("重跑检查不得更换交付或启动 agent")
	}
	e.act(task.ID, "reject", again, "reject", 200)
	e.act(task.ID, "rework", e.waitAcceptance(task.ID, "rejected"), "fix", 200)
	latest := e.waitAcceptance(task.ID, "reviewing")
	runs, err = e.Store.ListRuns(context.Background(), task.ID)
	if err != nil || len(runs) != 2 || latest.Round != 2 || latest.RunID == again.RunID {
		t.Fatal("返工应产生独立的执行与交付轮次")
	}
	history, err := e.Store.AcceptanceHistory(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	var failed, rejected bool
	for _, h := range history {
		failed = failed || h.Status == "failed"
		rejected = rejected || h.Status == "rejected"
	}
	if !failed || !rejected {
		t.Fatal("检查失败或人工意见被覆盖")
	}
	e.act(task.ID, "approve", latest, "approve", 200)
	t.Logf("SC-302 检查失败后仅重跑，agent 执行 1 次，退回返工后累计 %d 次，旧证据保留", len(runs))
}

func TestAcceptanceCancelledPrerequisite(t *testing.T) {
	e := newAcceptanceEnv(t)
	e.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = true })
	path := e.path + "/drafts"
	var parent model.TaskDraft
	e.expect("POST", path, map[string]any{"title": "前置", "prompt": "前置", "acceptance": manualPlan()}, 201, &parent)
	e.expect("POST", path, map[string]any{"title": "后续", "prompt": "后续", "acceptance": manualPlan(), "dependsOn": []int64{parent.ID}}, 201, nil)
	var batch struct{ Items []model.Task }
	e.expect("POST", path+"/dispatch", map[string]any{"requireAcceptance": true}, 202, &batch)
	if _, err := e.Sched.Cancel(context.Background(), batch.Items[0].ID); err != nil {
		t.Fatal(err)
	}
	e.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = false })
	e.Restart()
	var list struct {
		Items []struct {
			ID        int64
			BlockedBy []int64
			State     model.TaskState
		}
	}
	e.expect("GET", "/api/tasks?acceptance=blocked", nil, 200, &list)
	if len(list.Items) != 1 || list.Items[0].ID != batch.Items[1].ID || list.Items[0].State != model.TaskQueued ||
		len(list.Items[0].BlockedBy) != 1 || list.Items[0].BlockedBy[0] != batch.Items[0].ID {
		t.Fatalf("取消前置不应自动放行或取消下游 %+v", list)
	}
	t.Log("SC-303 取消前置并重启后，1 项后续任务保持阻塞")
}
