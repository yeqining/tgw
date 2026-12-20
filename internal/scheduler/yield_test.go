package scheduler

import (
	"strconv"
	"strings"
	"testing"

	"tgw/internal/model"
)

// T135：让路判断是纯函数（data-model.md 3.3 节）。每个用例给「一组任务的状态与优先级」并断言输出。
// 涉及进程终止、时长累计、重启的场景（4、5、9、12）在集成测试与 scheduler 的其余单测里覆盖。

func view(id int64, st model.TaskState, p model.TaskPriority, mods ...func(*TaskView)) TaskView {
	v := TaskView{ID: id, State: st, Priority: p}
	for _, m := range mods {
		m(&v)
	}
	return v
}

func blocked(v *TaskView) { v.QuotaBlocked = true }
func yieldingTo(id int64) func(*TaskView) {
	return func(v *TaskView) { v.YieldingTo = &id }
}
func since(at int64) func(*TaskView) { return func(v *TaskView) { v.StateSince = at } }

// want 是对一个任务结论的简写："" 不改，"yield:<to>" 让路给 <to>，"release" 解除。
func assertYield(t *testing.T, got []YieldDecision, want map[int64]string) {
	t.Helper()
	byID := map[int64]YieldDecision{}
	for _, d := range got {
		byID[d.TaskID] = d
	}
	for id, w := range want {
		d, ok := byID[id]
		switch w {
		case "":
			if ok {
				t.Errorf("任务 %d 不应被改动，得到 %+v", id, d)
			}
		case "release":
			if !ok || !d.ToRelease {
				t.Errorf("任务 %d 应解除让路，得到 %+v", id, d)
			}
		default:
			idText, ok := strings.CutPrefix(w, "yield:")
			if !ok {
				t.Fatalf("want 写法不对：%q", w)
			}
			to, err := strconv.ParseInt(idText, 10, 64)
			if err != nil {
				t.Fatalf("want 写法不对：%q", w)
			}
			if !ok || !d.ShouldYield || d.YieldingTo == nil || *d.YieldingTo != to {
				t.Errorf("任务 %d 应让路给 %d，得到 %+v", id, to, d)
			}
		}
	}
	if len(byID) != len(want) {
		t.Errorf("结论数不对：得到 %d（%v），想要 %d", len(byID), byID, len(want))
	}
}

// 场景 1：没有阻塞任务时无人让路。
func TestYieldNoBlocker(t *testing.T) {
	in := []TaskView{
		view(1, model.TaskQueued, model.TaskLow),
		view(2, model.TaskWaitingQuota, model.TaskLow),
		view(3, model.TaskRunning, model.TaskHigh),
	}
	assertYield(t, EvaluateYield(in), map[int64]string{})
}

// 场景 2：阻塞任务出现时 queued 与 waiting_quota 的低优先级任务转 yielding；running 的不动。
func TestYieldLowersYieldRunningUntouched(t *testing.T) {
	in := []TaskView{
		view(10, model.TaskWaitingQuota, model.TaskHigh, blocked, since(100)),
		view(1, model.TaskQueued, model.TaskLow),
		view(2, model.TaskWaitingQuota, model.TaskLow),
		view(3, model.TaskRunning, model.TaskLow),
		view(4, model.TaskQueued, model.TaskMedium), // 中也比高低 → 让路
		view(5, model.TaskQueued, model.TaskHigh),   // 同级 → 不让
	}
	assertYield(t, EvaluateYield(in), map[int64]string{
		1: "yield:10", 2: "yield:10", 4: "yield:10",
	})
}

// 场景 3 的前提：只有不比阻塞任务低的任务可被调度——同级的 queued 不进入 yielding。
func TestYieldSamePriorityNeverYields(t *testing.T) {
	in := []TaskView{
		view(10, model.TaskWaitingQuota, model.TaskHigh, blocked),
		view(1, model.TaskQueued, model.TaskHigh),
	}
	assertYield(t, EvaluateYield(in), map[int64]string{})
}

// 场景 7：多个阻塞任务并存时任一完成不解除；场景 8：yielding_to 取优先级最高、最早进入等待的。
func TestYieldMultipleBlockers(t *testing.T) {
	in := []TaskView{
		view(11, model.TaskWaitingQuota, model.TaskHigh, blocked, since(200)),
		view(10, model.TaskWaitingQuota, model.TaskHigh, blocked, since(100)), // 更早
		view(12, model.TaskWaitingQuota, model.TaskMedium, blocked),
		view(1, model.TaskYielding, model.TaskLow, yieldingTo(11)),
		view(2, model.TaskQueued, model.TaskMedium),
	}
	// 1 保持让路，且对象改为最早进入等待的 10；2（中）与 12（中，自己也在等待额度）
	// 都给高优先级的阻塞任务让路——后者正是场景 15「既在等待额度又让路」
	assertYield(t, EvaluateYield(in), map[int64]string{
		1: "yield:10", 2: "yield:10", 12: "yield:10",
	})
	// 其中一个高优先级阻塞任务完成：仍有 11 → 让路持续
	in = []TaskView{
		view(11, model.TaskWaitingQuota, model.TaskHigh, blocked, since(200)),
		view(1, model.TaskYielding, model.TaskLow, yieldingTo(11)),
	}
	assertYield(t, EvaluateYield(in), map[int64]string{})
	// 全部完成：解除
	in = []TaskView{
		view(1, model.TaskYielding, model.TaskLow, yieldingTo(11)),
	}
	assertYield(t, EvaluateYield(in), map[int64]string{1: "release"})
}

// 阻塞集合（002 data-model 3.3 节）= quota_blocked = 1 且 state ∈ {waiting_quota, queued, running} 且 agent 未停用的任务。
// running 必须在里面：阻塞任务到期排队、重试运行、安全失败自动重排、重启恢复期间都保留标记（FR-142），
// 否则它一启动，低优先级任务就被解除让路，在它拿到成果之前重新抢额度。
// 不在集合里的：yielding、paused、终态、quota_blocked = 0 的 running，以及已停用 agent 的任务。
func TestBlockingSetMembership(t *testing.T) {
	b := blockingSet([]TaskView{
		view(1, model.TaskWaitingQuota, model.TaskHigh, blocked),
		view(2, model.TaskQueued, model.TaskHigh, blocked),  // 到了重试时刻刚转回排队，仍在集合里
		view(3, model.TaskRunning, model.TaskHigh, blocked), // 重试运行期间：仍阻塞（旧实现在此把它排除）
		view(4, model.TaskYielding, model.TaskHigh, blocked),
		view(5, model.TaskPaused, model.TaskHigh, blocked), // 手动暂停：退出有效集合
		view(6, model.TaskWaitingQuota, model.TaskHigh),    // quota_blocked = 0
		view(7, model.TaskRunning, model.TaskHigh),         // 普通 running：没带标记，不阻塞
		view(8, model.TaskRunning, model.TaskHigh, blocked, agentOff),
		view(9, model.TaskQueued, model.TaskHigh, blocked, agentOff),
	})
	ids := make([]int64, len(b))
	for i, v := range b {
		ids[i] = v.ID
	}
	if len(ids) != 3 || ids[0] != 1 || ids[1] != 2 || ids[2] != 3 {
		t.Fatalf("阻塞集合应为 [1 2 3]，得到 %v", ids)
	}
}

func agentOff(v *TaskView) { v.AgentDisabled = true }

// 重试运行期间让路持续：带标记的 high 阻塞任务在 running，低优先级的 queued / waiting_quota 必须转 yielding
// （旧实现把 running 排除在阻塞集合之外，这里会让它们全部不被改动）。
// 任务 6 自己的 agent 已停用：它不能当阻塞者，但作为 x 仍按规则让路（3.3 节第 1 条「无论 x 自己是不是阻塞任务」）。
func TestYieldPersistsWhileBlockerRuns(t *testing.T) {
	in := []TaskView{
		view(10, model.TaskRunning, model.TaskHigh, blocked, since(100)),
		view(1, model.TaskQueued, model.TaskLow),
		view(2, model.TaskWaitingQuota, model.TaskLow),
		view(3, model.TaskRunning, model.TaskLow), // 正在跑的不在这里暂停（FR-141 是事件驱动的）
		view(4, model.TaskQueued, model.TaskMedium),
		view(5, model.TaskQueued, model.TaskHigh), // 同级不互让
		view(6, model.TaskQueued, model.TaskLow, agentOff),
	}
	assertYield(t, EvaluateYield(in), map[int64]string{
		1: "yield:10", 2: "yield:10", 4: "yield:10", 6: "yield:10",
	})
	// 已在让路的任务：阻塞任务仍在运行，保持让路，不解除
	in = []TaskView{
		view(10, model.TaskRunning, model.TaskHigh, blocked, since(100)),
		view(1, model.TaskYielding, model.TaskLow, yieldingTo(10)),
	}
	assertYield(t, EvaluateYield(in), map[int64]string{})
	// 阻塞任务重试后再次受阻、回到等待额度：仍然阻塞
	in = []TaskView{
		view(10, model.TaskWaitingQuota, model.TaskHigh, blocked, since(300)),
		view(1, model.TaskYielding, model.TaskLow, yieldingTo(10)),
	}
	assertYield(t, EvaluateYield(in), map[int64]string{})
	// 阻塞任务手动暂停或 agent 被停用：退出有效集合，让路解除
	for _, mod := range []func(*TaskView){
		func(v *TaskView) { v.State = model.TaskPaused },
		agentOff,
	} {
		b := view(10, model.TaskWaitingQuota, model.TaskHigh, blocked, since(300))
		mod(&b)
		assertYield(t, EvaluateYield([]TaskView{b, view(1, model.TaskYielding, model.TaskLow, yieldingTo(10))}),
			map[int64]string{1: "release"})
	}
}

// 普通 running 的任务（没带阻塞标记）不阻塞任何人。
// 让路中的任务自己也不在集合里：没有更高阻塞者时它被解除，下一轮回到 waiting_quota / queued 后重新成为阻塞者
// （3.3 节末尾说明的两轮行为）。
func TestYieldRunningWithoutFlagNeverBlocks(t *testing.T) {
	assertYield(t, EvaluateYield([]TaskView{
		view(10, model.TaskRunning, model.TaskHigh, since(100)),
		view(1, model.TaskQueued, model.TaskLow),
	}), map[int64]string{})
	assertYield(t, EvaluateYield([]TaskView{
		view(10, model.TaskYielding, model.TaskHigh, blocked, since(100)),
		view(1, model.TaskQueued, model.TaskLow),
	}), map[int64]string{10: "release"})
}

// 场景 11 的前提：paused 的任务不被让路规则改动。
func TestPausedUntouched(t *testing.T) {
	in := []TaskView{
		view(10, model.TaskWaitingQuota, model.TaskHigh, blocked),
		view(1, model.TaskPaused, model.TaskLow),
	}
	assertYield(t, EvaluateYield(in), map[int64]string{})
}

// 场景 13：中优先级给高优先级让路；触发者是中优先级时只暂停低优先级。
func TestYieldMediumBlocksOnlyLow(t *testing.T) {
	in := []TaskView{
		view(10, model.TaskWaitingQuota, model.TaskMedium, blocked),
		view(1, model.TaskQueued, model.TaskLow),
		view(2, model.TaskQueued, model.TaskMedium), // 同级
		view(3, model.TaskQueued, model.TaskHigh),
	}
	assertYield(t, EvaluateYield(in), map[int64]string{1: "yield:10"})
}

// 场景 14、16：改阻塞任务的优先级后重判——阻塞任务降为低后，原本给它让路的任务解除。
func TestYieldReprioritizedBlocker(t *testing.T) {
	in := []TaskView{
		view(10, model.TaskWaitingQuota, model.TaskLow, blocked), // 从高改成低
		view(1, model.TaskYielding, model.TaskLow, yieldingTo(10)),
	}
	assertYield(t, EvaluateYield(in), map[int64]string{1: "release"})
	// 场景 16：从低改成高的任务进入等待额度后按新优先级生效
	in = []TaskView{
		view(10, model.TaskWaitingQuota, model.TaskHigh, blocked),
		view(1, model.TaskQueued, model.TaskMedium),
	}
	assertYield(t, EvaluateYield(in), map[int64]string{1: "yield:10"})
}

// 场景 15：一个任务既在等待额度又给更高优先级让路——它自己不在阻塞集合里，但回到等待额度后仍是阻塞任务。
func TestYieldBlockerItselfYieldsToHigher(t *testing.T) {
	in := []TaskView{
		view(20, model.TaskWaitingQuota, model.TaskHigh, blocked, since(50)),
		view(10, model.TaskWaitingQuota, model.TaskMedium, blocked, since(10)),
		view(1, model.TaskQueued, model.TaskLow),
	}
	// 10 给 20 让路；1 给 20 让路（20 优先级最高；10 此刻不在阻塞集合里，因为它将转为 yielding）
	assertYield(t, EvaluateYield(in), map[int64]string{
		10: "yield:20", 1: "yield:20",
	})
	// 10 已在 yielding（quota_blocked 仍为 1 但状态不是 waiting_quota/queued）：不在阻塞集合里
	// → 若 20 完成，1 不给 10 让路吗？会：10 解除回 waiting_quota 后重新成为阻塞任务。
	// EvaluateYield 对「10 解除」与「1 让路给 10」不能同时得出（输入快照里 10 是 yielding）——
	// 下一轮重算会补上。这里断言 10 先被解除：
	in = []TaskView{
		view(10, model.TaskYielding, model.TaskMedium, blocked, yieldingTo(20)),
		view(1, model.TaskQueued, model.TaskLow),
	}
	assertYield(t, EvaluateYield(in), map[int64]string{10: "release"})
}

// yielding_to 变了要更新（只用于展示）。
func TestYieldUpdatesTarget(t *testing.T) {
	in := []TaskView{
		view(11, model.TaskWaitingQuota, model.TaskHigh, blocked, since(10)),
		view(1, model.TaskYielding, model.TaskLow, yieldingTo(10)), // 10 已不在集合里
	}
	got := EvaluateYield(in)
	assertYield(t, got, map[int64]string{1: "yield:11"})
}
