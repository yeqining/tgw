package scheduler

// 受管执行的计时（契约 9.6）：活动毫秒的固化、启动时剩余时限用完时的裁决。
//
// 计时的事实分两处：worker_runs.active_ms 是这一代进程到此刻的活动毫秒；worker_bindings.active_ms 是
// 当前尝试的累计（同一尝试内的各代相加，新尝试开始时归零）。固化经 store.SetWorkerActiveMsTx 只增不减。

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"tgw/internal/model"
)

// managedActiveTick 是运行中固化活动毫秒的间隔（契约 9.6：至少每秒一次）。测试里可以调短。
var managedActiveTick = time.Second

// persistActive 把这一代到此刻的活动毫秒固化进库：截到当前单调读数，失败只记日志。
// serve 的帧循环与收尾等待里由 ticker 调用；persistRun 在进程回收时再补最后一段。
func (m *managedRun) persistActive(s *Scheduler, rt *runningTask) {
	if rt == nil {
		return // 没有运行态（测试直接调 persistRun）：这一代没有计时的事实可写
	}
	ms := int64((s.clock.Mono() - rt.monoAtStart) / time.Millisecond)
	if ms < 0 {
		ms = 0
	}
	ctx := context.Background()
	if err := s.store.InTx(ctx, func(tx *sql.Tx) error {
		_, err := s.store.SetWorkerActiveMsTx(ctx, tx, m.runID, ms)
		return err
	}); err != nil {
		slogErr("固化受管执行的活动时长失败", "task", m.taskID, "run", m.runID, "err", err)
	}
}

// timeoutBeforeLaunch 在启动时剩余时限已用完（maxRunMs − 当前尝试的累计活动毫秒 <= 0）时收尾：
// 不启动进程，这一代记为按超时结束（model.RunTimeout，失败），运行记录 concluded（契约 9.6）。
// 启动事务已经记下了这一代（代次、task_runs、worker_runs 行）。
func (s *Scheduler) timeoutBeforeLaunch(t *model.Task, run *model.TaskRun, generation, round int, scopeID, sessionID string, usedMs, maxMs int64) {
	detail := fmt.Sprintf("时限已用完：当前尝试已用活动时长 %d 毫秒，达到上限 %d 毫秒，未启动进程", usedMs, maxMs)
	gen := generation
	s.conclude(t, run, verdict{EndReason: model.RunTimeout, Failed: true, Reason: "超过最长运行时长（" + detail + "）"}, finishExtra{
		managed: &managedSettle{
			round: round, generation: generation, scopeID: scopeID, sessionID: sessionID,
			submissionID: "sub-" + run.RunID, settle: model.WorkerSettleConcluded, detail: detail,
			waitGeneration: &gen, submissionState: model.SubmissionEnded,
		},
	})
	s.kickNow()
}
