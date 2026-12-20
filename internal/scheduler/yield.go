package scheduler

import (
	"context"
	"database/sql"
	"strconv"

	"tgw/internal/model"
)

// TaskView 是让路判断需要的任务字段（data-model.md 3.3 节）：状态、优先级、quota_blocked、yield_pause_done。
// 单测里直接构造它，不必造整条任务记录。
type TaskView struct {
	ID             int64
	State          model.TaskState
	Priority       model.TaskPriority
	QuotaBlocked   bool
	YieldPauseDone bool
	// AgentDisabled 表示它指定的 agent 已被停用：此时它退出有效阻塞集合（3.3 节），
	// 不能让一个永远不会被调度的任务永久阻塞无关队列。
	AgentDisabled bool
	// YieldingTo 是它当前给谁让路（已在 yielding 时有值）。
	YieldingTo *int64
	// StateSince 用来在多个阻塞任务里挑「最早进入等待额度」的那个。
	StateSince int64
}

// YieldDecision 是让路判断对一个任务的结论。
type YieldDecision struct {
	// TaskID 是这个任务的编号。
	TaskID int64
	// ShouldYield 为真表示它应处于 yielding。
	ShouldYield bool
	// YieldingTo 是它让路的对象（阻塞集合里优先级最高、最早进入等待额度的那个）；只用于展示。
	YieldingTo *int64
	// Changed 为真表示结论与现状不同（需要迁移，或 yielding_to 变了）。
	Changed bool
	// ToYield 为真表示要迁移到 yielding（从 queued 或 waiting_quota）。
	ToYield bool
	// ToRelease 为真表示要解除让路，回到它让路前的状态。
	ToRelease bool
}

// blockingSet 返回阻塞集合 B = { t | t.quota_blocked = 1 且 t.state ∈ {waiting_quota, queued, running} 且 agent 未停用 }
// （data-model.md 3.3 节）。
//
// running 必须在里面（FR-142）：阻塞任务到期排队、重试运行、安全失败自动重排、重启恢复期间都保留标记。
// 旧实现在这里把它排除，阻塞任务一启动，低优先级任务就被解除让路——在它拿到成果之前重新抢额度
// （T504a 修正的偏差）。
func blockingSet(tasks []TaskView) []TaskView {
	var b []TaskView
	for _, t := range tasks {
		if t.QuotaBlocked && !t.AgentDisabled &&
			(t.State == model.TaskWaitingQuota || t.State == model.TaskQueued || t.State == model.TaskRunning) {
			b = append(b, t)
		}
	}
	return b
}

// EvaluateYield 是让路判断的纯函数（data-model.md 3.3 节）：输入全部非终态任务，输出哪些任务应处于
// yielding、各自让路给谁。每次任务状态或优先级变化后整体重算，不做增量修改。
//
// 对每个非终态任务 x，H = { t ∈ B | 优先级(t) > 优先级(x) }（严格大于：优先级相同的任务互不让路）：
//   - H 非空：x 应让路。yielding_to 取 H 中优先级最高、最早进入 waiting_quota 的那个。
//     当前是 queued / waiting_quota → 转 yielding；是 yielding → 保持（yielding_to 变了就更新）；
//     是 running → 这里不直接暂停（让路的「暂停」一步是事件驱动的，见 pauseForBlocker）；
//     是 paused → 不动（不替使用者改变决定）。
//   - H 为空：x 不应让路。当前是 yielding → 解除，回到让路前的状态。
func EvaluateYield(tasks []TaskView) []YieldDecision {
	B := blockingSet(tasks)
	var out []YieldDecision
	for _, x := range tasks {
		if x.State.Terminal() || x.State == model.TaskPaused || x.State == model.TaskRunning {
			continue
		}
		target := topBlocker(B, x.Priority)
		switch {
		case target != nil && (x.State == model.TaskQueued || x.State == model.TaskWaitingQuota):
			out = append(out, YieldDecision{TaskID: x.ID, ShouldYield: true, YieldingTo: &target.ID,
				Changed: true, ToYield: true})
		case target != nil && x.State == model.TaskYielding:
			if x.YieldingTo == nil || *x.YieldingTo != target.ID {
				out = append(out, YieldDecision{TaskID: x.ID, ShouldYield: true, YieldingTo: &target.ID, Changed: true})
			}
		case target == nil && x.State == model.TaskYielding:
			out = append(out, YieldDecision{TaskID: x.ID, Changed: true, ToRelease: true})
		}
	}
	return out
}

// topBlocker 返回 B 中优先级严格高于 p 的任务里，优先级最高、最早进入等待额度（state_since 最小）的那个。
func topBlocker(B []TaskView, p model.TaskPriority) *TaskView {
	var best *TaskView
	for i := range B {
		t := &B[i]
		if !t.Priority.HigherThan(p) {
			continue
		}
		if best == nil || t.Priority.Rank() > best.Priority.Rank() ||
			(t.Priority.Rank() == best.Priority.Rank() && t.StateSince < best.StateSince) {
			best = t
		}
	}
	return best
}

// applyYield 跑一遍让路重算并应用结论。triggerID 非空时表示这次重算由该任务的变化引起（只用于日志）。
func (s *Scheduler) applyYield(triggerID *int64) {
	ctx := context.Background()
	active, err := s.store.ActiveTasks(ctx)
	if err != nil {
		slogErr("读取任务失败", "err", err)
		return
	}
	disabled := s.disabledAgents(ctx)
	views := make([]TaskView, len(active))
	for i, t := range active {
		views[i] = TaskView{ID: t.ID, State: t.State, Priority: t.Priority, QuotaBlocked: t.QuotaBlocked,
			YieldPauseDone: t.YieldPauseDone, YieldingTo: t.YieldingTo, StateSince: t.StateSince,
			AgentDisabled: t.AgentID != nil && disabled[*t.AgentID]}
	}
	for _, d := range EvaluateYield(views) {
		switch {
		case d.ToYield:
			reason := "给更高优先级的任务让路（任务 #" + itoa64(d.YieldingTo) + "）"
			// 迁移与 yielding_to 写在同一个事务里：看板据此显示「在给任务 #N 让路」
			err := s.store.InTx(ctx, func(tx *sql.Tx) error {
				if _, err := s.store.TransitionTx(ctx, tx, d.TaskID, model.TaskYielding, reason, model.SourceAuto); err != nil {
					return err
				}
				return s.store.SetYieldingToTx(ctx, tx, d.TaskID, d.YieldingTo)
			})
			if err != nil {
				slogErr("让路迁移失败", "task", d.TaskID, "err", err)
				continue
			}
			s.notify(d.TaskID)
		case d.ToRelease:
			i := indexOf(active, d.TaskID)
			if i < 0 {
				continue
			}
			t := active[i]
			// 回到让路前的状态：原本 waiting_quota 的回去（next_retry_at 不变），原本 queued 的回排队
			to := model.TaskQueued
			if t.ResumeState == model.TaskWaitingQuota {
				to = model.TaskWaitingQuota
			}
			if _, err := s.store.TransitionTx(ctx, nil, d.TaskID, to, "让路解除", model.SourceAuto); err != nil {
				slogErr("解除让路失败", "task", d.TaskID, "err", err)
				continue
			}
			s.notify(d.TaskID)
		default:
			if d.YieldingTo != nil {
				if err := s.store.SetYieldingToTx(ctx, nil, d.TaskID, d.YieldingTo); err != nil {
					slogErr("更新让路对象失败", "task", d.TaskID, "err", err)
				}
			}
		}
	}
}

// disabledAgents 返回已停用 agent 的编号集合（3.3 节：停用的 agent 上的任务退出有效阻塞集合）。
// 读不到 agent 列表时返回空集合：此时按「都未停用」判断，与旧实现一致，不让一个读取失败卡住全部让路。
func (s *Scheduler) disabledAgents(ctx context.Context) map[int64]bool {
	out := map[int64]bool{}
	profs, err := s.store.ListAgents(ctx)
	if err != nil {
		return out
	}
	for _, p := range profs {
		if !p.Enabled {
			out[p.ID] = true
		}
	}
	return out
}

// pauseForBlocker 是让路的第二步（FR-141）：阻塞任务 blockerID 被启动后再次因额度不足被打断时，
// 暂停全部 running 且优先级低于它的任务（终止进程、保留会话、resume_state = queued）。
// 每个阻塞任务至多做一次（yield_pause_done）；没有可暂停的对象时同样置 1。
func (s *Scheduler) pauseForBlocker(blockerID int64) {
	ctx := context.Background()
	b, err := s.store.GetTask(ctx, blockerID)
	if err != nil || b.YieldPauseDone {
		return
	}
	var targets []*runningTask
	for _, rt := range s.running {
		if b.Priority.HigherThan(rt.task.Priority) {
			targets = append(targets, rt)
		}
	}
	for _, rt := range targets {
		rt.stop = stopYield
		rt.proc.Terminate()
	}
	_ = s.store.SetYieldPauseDoneTx(ctx, nil, blockerID, true)
}

func indexOf(ts []*model.Task, id int64) int {
	for i, t := range ts {
		if t.ID == id {
			return i
		}
	}
	return -1
}

func itoa64(p *int64) string {
	if p == nil {
		return "?"
	}
	return strconv.FormatInt(*p, 10)
}
