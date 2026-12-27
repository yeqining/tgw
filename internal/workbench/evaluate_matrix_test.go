package workbench

// SC-706 与 SC-707 的纯计算部分（008 T726、T727）：
// evaluate 是侧车回调 TGW 的无状态建议服务，这里用固定快照核对挑选、并发、互斥、提权、暂停与让路规则。
// 侧车本地事务里的执行与持久化由补丁 0001 的测试覆盖（tests/test_tgw_durable_claim.py）。

import (
	"fmt"
	"reflect"
	"sort"
	"testing"
)

func queuedTask(id, priority string, queuedAt int64) Task {
	return Task{ID: id, State: TaskQueued, Priority: priority, QueuedAt: queuedAt, Since: queuedAt}
}

// TestEvaluateMatrixSC706 对应 SC-706 的矩阵：高/中/低各 10 项、两个执行位、重复 5 轮；
// 每个执行位每次只启动一项，符合条件者按优先级和排队顺序启动，违规启动 0 次。
func TestEvaluateMatrixSC706(t *testing.T) {
	for round := 0; round < 5; round++ {
		limits := Limits{Global: 2, WorkdirExclusive: true, Executors: map[string]int{"openworker": 2}}
		var tasks []Task
		for i := 0; i < 10; i++ {
			tasks = append(tasks,
				queuedTask(fmt.Sprintf("ow-h%d", i), "high", int64(100+i)),
				queuedTask(fmt.Sprintf("ow-m%d", i), "medium", int64(50+i)),
				queuedTask(fmt.Sprintf("ow-l%d", i), "low", int64(1+i)),
			)
		}
		// 打乱输入顺序：结果只应由优先级与排队时刻决定。
		sort.SliceStable(tasks, func(i, j int) bool { return (i+round)%3 < (j+round)%3 })
		res := Evaluate(&EvaluateRequest{Version: int64(round + 1), Now: 1000, Limits: limits, Tasks: tasks})
		if res.Version != int64(round+1) {
			t.Fatalf("版本应原样带回：%+v", res)
		}
		want := []string{"ow-h0", "ow-h1"}
		if !reflect.DeepEqual(res.Start, want) {
			t.Fatalf("第 %d 轮应先启动高优先级最早两项 %v，实际 %v", round, want, res.Start)
		}
		if len(res.Waiting) != 28 || res.Waiting["ow-h2"] != "no_slot" || res.Waiting["ow-m0"] != "no_slot" {
			t.Fatalf("第 %d 轮其余排队项应等执行位，实际 %v", round, res.Waiting)
		}
	}
}

func TestEvaluateOrderAndLimitsSC706(t *testing.T) {
	// 默认全局并发是 3；改为 2 后只启动两项。同级先到先执行。
	tasks := []Task{
		queuedTask("ow-b", "high", 20),
		queuedTask("ow-a", "high", 10),
		queuedTask("ow-c", "medium", 5),
		queuedTask("ow-d", "low", 1),
	}
	res := Evaluate(&EvaluateRequest{Version: 1, Now: 100, Limits: Limits{}, Tasks: tasks})
	if !reflect.DeepEqual(res.Start, []string{"ow-a", "ow-b", "ow-c"}) {
		t.Fatalf("默认并发 3 应按有效优先级与排队顺序启动，实际 %v", res.Start)
	}
	res = Evaluate(&EvaluateRequest{Version: 2, Now: 100, Limits: Limits{Global: 2}, Tasks: tasks})
	if !reflect.DeepEqual(res.Start, []string{"ow-a", "ow-b"}) || res.Waiting["ow-c"] != "no_slot" {
		t.Fatalf("并发上限 2 应只启动两项，实际 %v / %v", res.Start, res.Waiting)
	}

	// 项目上限、执行器上限、目录互斥与等待项不占执行位。
	tasks = []Task{
		{ID: "ow-run-p", State: TaskRunning, Priority: "medium", Project: "p1", Executor: "openworker", Cwd: "D:/a"},
		{ID: "ow-p2", State: TaskQueued, Priority: "high", Project: "p1", Executor: "openworker", Cwd: "D:/b"},
		{ID: "ow-p3", State: TaskQueued, Priority: "high", Project: "p2", Executor: "openworker", Cwd: "D:/a"},
		{ID: "ow-p4", State: TaskQueued, Priority: "high", Project: "p3", Executor: "other", Cwd: "D:/c"},
		{ID: "ow-p5", State: TaskQueued, Priority: "medium", Project: "p1", Cwd: "D:/d"},
		{ID: "ow-dep", State: TaskWaitingDep, Priority: "high", Project: "p3", Executor: "other", Cwd: "D:/d"},
		{ID: "ow-pending", State: TaskWaitingPending, Priority: "high", Project: "p3", Executor: "other", Cwd: "D:/e"},
		{ID: "ow-quota", State: TaskWaitingQuota, Priority: "high", Project: "p3", Executor: "other", Cwd: "D:/f"},
	}
	res = Evaluate(&EvaluateRequest{Version: 3, Now: 100, Limits: Limits{
		Global: 3, WorkdirExclusive: true,
		Executors: map[string]int{"openworker": 1, "other": 1},
		Projects:  map[string]int{"p1": 1},
	}, Tasks: tasks})
	if !reflect.DeepEqual(res.Start, []string{"ow-p4"}) {
		t.Fatalf("只有一个不受限的执行器有空位，应只启动 ow-p4，实际 %v", res.Start)
	}
	for id, reason := range map[string]string{
		"ow-p2": "executor_limit", // openworker 执行器上限已由运行中的任务占满
		"ow-p3": "workdir_busy",   // 与运行中的任务共用目录：目录互斥先于执行器上限判定
		"ow-p5": "project_limit",  // 未指定执行器，只受项目 p1 上限约束
	} {
		if res.Waiting[id] != reason {
			t.Errorf("%s 应在等 %s，实际 %q", id, reason, res.Waiting[id])
		}
	}
	if _, waited := res.Waiting["ow-dep"]; waited {
		t.Error("待前置不占执行位，也不应出现在等待原因里")
	}
	if _, waited := res.Waiting["ow-quota"]; waited {
		t.Error("等额度不参与启动，也不应出现在等待原因里")
	}

	// 单独验证目录互斥：运行中的任务占了目录，另一个排队任务即使有空位也要等。
	res = Evaluate(&EvaluateRequest{Version: 5, Now: 100, Limits: Limits{Global: 3, WorkdirExclusive: true}, Tasks: []Task{
		{ID: "ow-r", State: TaskRunning, Priority: "low", Cwd: "D:/same"},
		{ID: "ow-q", State: TaskQueued, Priority: "high", Cwd: "D:/same"},
	}})
	if len(res.Start) != 0 || res.Waiting["ow-q"] != "workdir_busy" {
		t.Fatalf("同目录互斥应让排队项等 workdir_busy，实际 %v / %v", res.Start, res.Waiting)
	}

	// 全局暂停：没有任务启动，全部 queued 记为 paused。
	res = Evaluate(&EvaluateRequest{Version: 6, Now: 100, Limits: Limits{Paused: true}, Tasks: []Task{queuedTask("ow-1", "high", 1)}})
	if len(res.Start) != 0 || res.Waiting["ow-1"] != "paused" {
		t.Fatalf("全局暂停时不应启动，实际 %v / %v", res.Start, res.Waiting)
	}

	// 普通高优先级不抢占运行中的低优先级任务。
	res = Evaluate(&EvaluateRequest{Version: 7, Now: 100, Limits: Limits{Global: 1}, Tasks: []Task{
		{ID: "ow-low-run", State: TaskRunning, Priority: "low"},
		queuedTask("ow-high", "high", 1),
	}})
	if len(res.Start) != 0 || res.Waiting["ow-high"] != "no_slot" {
		t.Fatalf("执行位满时高优先级应等待，不抢占运行中的低优先级：%v / %v", res.Start, res.Waiting)
	}
	if len(res.Yield) != 0 {
		t.Fatalf("不在等额度时不应建议让路：%v", res.Yield)
	}
}

func TestEvaluateLowPromotionAndYieldSC706SC707(t *testing.T) {
	// 低档连续排队超过一小时按中档计：可先于排队更早的中档启动，但不越过高档。
	tasks := []Task{
		queuedTask("ow-med", "medium", 1),
		{ID: "ow-low-old", State: TaskQueued, Priority: "low", QueuedAt: 0, WaitMS: 3_600_001},
		queuedTask("ow-high", "high", 2),
	}
	res := Evaluate(&EvaluateRequest{Version: 1, Now: 10_000_000, Limits: Limits{Global: 3, LowMaxWaitMS: 3_600_000}, Tasks: tasks})
	if !reflect.DeepEqual(res.Start, []string{"ow-high", "ow-low-old", "ow-med"}) {
		t.Fatalf("低档排队超时应提为有效中档并按排队顺序，实际 %v", res.Start)
	}
	// 不到一小时仍是低档，排在中档后面。
	tasks[1].WaitMS = 3_599_999
	res = Evaluate(&EvaluateRequest{Version: 2, Now: 10_000_000, Limits: Limits{Global: 3, LowMaxWaitMS: 3_600_000}, Tasks: tasks})
	if !reflect.DeepEqual(res.Start, []string{"ow-high", "ow-med", "ow-low-old"}) {
		t.Fatalf("低档未到一小时应排在中档后，实际 %v", res.Start)
	}

	// SC-707 让路：只有严格更高优先级的阻塞任务存在才让路，同优先级互不让路。
	tasks = []Task{
		{ID: "ow-blocker", State: TaskWaitingQuota, Priority: "high", QuotaBlocked: true, Since: 50},
		{ID: "ow-blocker2", State: TaskQueued, Priority: "high", QuotaBlocked: true, Since: 40},
		{ID: "ow-low", State: TaskQueued, Priority: "low", Since: 1},
		{ID: "ow-med", State: TaskQueued, Priority: "medium", Since: 2},
		{ID: "ow-high-peer", State: TaskQueued, Priority: "high", Since: 3},
		{ID: "ow-yield", State: TaskYielded, Priority: "low", Since: 4},
		{ID: "ow-paused", State: TaskPaused, Priority: "low", Since: 5},
	}
	res = Evaluate(&EvaluateRequest{Version: 3, Now: 1000, Limits: Limits{Global: 3}, Tasks: tasks})
	got := map[string]Yield{}
	for _, y := range res.Yield {
		got[y.ID] = y
	}
	// 两个高档阻塞者里最早进入等额度的是 ow-blocker2（不是同优先级的 ow-high-peer）。
	for _, id := range []string{"ow-low", "ow-med"} {
		if got[id].Action != "yield" || got[id].To != "ow-blocker2" {
			t.Errorf("%s 应让路给最早等额度的高档 ow-blocker2，实际 %+v", id, got[id])
		}
	}
	if _, ok := got["ow-high-peer"]; ok {
		t.Error("同优先级互不让路")
	}
	if _, ok := got["ow-paused"]; ok {
		t.Error("暂停中的任务不参与让路")
	}
	// ow-yield 是 yielded：有更高阻塞者时应保持让路。
	if got["ow-yield"].Action != "keep" || got["ow-yield"].To != "ow-blocker2" {
		t.Errorf("让路中的任务在有更高阻塞者时应保持让路，实际 %+v", got["ow-yield"])
	}
	// 没有任何阻塞者：不再有 yield/keep，只 release 让路中的任务。
	res = Evaluate(&EvaluateRequest{Version: 4, Now: 2000, Limits: Limits{Global: 3}, Tasks: []Task{
		{ID: "ow-y", State: TaskYielded, Priority: "low", Since: 1},
		{ID: "ow-q", State: TaskQueued, Priority: "low", Since: 2},
	}})
	if len(res.Yield) != 1 || res.Yield[0].ID != "ow-y" || res.Yield[0].Action != "release" {
		t.Fatalf("无阻塞者时只应 release 原让路任务，实际 %+v", res.Yield)
	}
}
