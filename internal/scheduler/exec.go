package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/taskexec"
)

func slogInfo(msg string, args ...any) { slog.Info(msg, args...) }

// busyAdd 把忙碌计数加一（启动一次执行时）。与 busyDone 配对：进程退出报告处理完时减一。
func (s *Scheduler) busyAdd() {
	s.busyMu.Lock()
	s.busy++
	s.busyMu.Unlock()
}

// readOutput 起三个 goroutine 盯一个进程：读标准输出（每行喂适配器的解析器）、读标准错误、等进程退出。
// 退出报告要等两个读 goroutine 都读到 EOF 之后再发：输出末尾与完成标志必须已经收齐，判定才准。
func (s *Scheduler) readOutput(rt *runningTask) {
	var readers sync.WaitGroup
	readers.Add(2)
	go func() {
		defer readers.Done()
		for line := range taskexec.Lines(rt.proc.Stdout()) {
			// 每一行先掩码再落缓冲（FR-137）：agent 可能把环境变量里的 Key 打印出来
			rt.parser.Feed(line)
			rt.buf.Add(model.MaskKeyInText(line))
		}
	}()
	go func() {
		defer readers.Done()
		for line := range taskexec.Lines(rt.proc.Stderr()) {
			rt.buf.Add(model.MaskKeyInText(line))
		}
	}()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		readers.Wait()
		_ = s.enqueue(event{kind: evExited, taskID: rt.task.ID})
	}()
}

// checkTimeouts 对超过 max_run_ms 的执行发起终止（stop = timeout）。进程退出的报告随后按超时处理。
// 超时必须真正起作用：实测 agent 在上游不终止响应体时不报错也不结束（plan.md 第 5 节）。
func (s *Scheduler) checkTimeouts() {
	now := s.clock.Now()
	for _, rt := range s.running {
		if rt.deadline != nil && now >= *rt.deadline && rt.stop == "" {
			rt.stop = stopTimeout
			rt.proc.Terminate()
		}
	}
}

// beginShutdown 在循环 goroutine 里响应关闭请求：对全部执行中的任务发起「重启」终止。
// 每份退出报告照常经 finish 处理（任务回排队、执行记录写 restart）；s.running 空了之后循环退出。
func (s *Scheduler) beginShutdown() {
	s.shuttingDown = true
	for _, rt := range s.running {
		rt.stop = stopShutdown
		rt.proc.Terminate()
	}
	s.maybeFinishShutdown()
}

// maybeFinishShutdown 在关闭过程中 s.running 清空后结束循环。
func (s *Scheduler) maybeFinishShutdown() {
	if s.shuttingDown && len(s.running) == 0 {
		close(s.done)
	}
}

// Recover 是启动恢复（data-model.md 第 5 节，T144）：上次非正常退出后启动时调用。
//
//  1. task_runs 里 finished_at IS NULL 的记录视为被打断的执行：补写 finished_at、end_reason = restart。
//  2. 这些执行所属的任务若 state = running，置为 queued（queued_at 不变）；quota_blocked 为 1 的保持。
//  3. 让路重算由随后的一轮调度执行（applyYield）：yielding 的任务若已没有更高优先级的阻塞任务则解除。
//  4. next_retry_at、wait_quota_ms、yield_ms、auto_retry_count 都保持（FR-126：重启不消耗自动重试机会）。
//
// 必须在 Start 之前调用（循环还没起来，不存在并发）。
func (s *Scheduler) Recover(ctx context.Context) error {
	open, err := s.store.OpenRuns(ctx)
	if err != nil {
		return err
	}
	for _, run := range open {
		err := s.store.InTx(ctx, func(tx *sql.Tx) error {
			if err := s.store.FinishRunTx(ctx, tx, run.RunID, &store.RunFinish{EndReason: model.RunRestart}); err != nil &&
				!errors.Is(err, store.ErrRunFinished) {
				return err
			}
			t, err := s.store.GetTask(ctx, run.TaskID)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return nil
				}
				return err
			}
			if t.State != model.TaskRunning {
				return nil
			}
			// 回排队不是重试：不消耗自动重试机会（FR-126），所以来源标 restart
			_, err = s.store.TransitionTx(ctx, tx, run.TaskID, model.TaskQueued, "进程重启", model.SourceRestart)
			return err
		})
		if err != nil {
			return err
		}
		slogInfo("已恢复被打断的执行", "run", run.RunID, "task", run.TaskID)
	}
	return nil
}
