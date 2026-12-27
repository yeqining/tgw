package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/taskexec"
	"tgw/internal/workerproto"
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
//
// 会话标识一取到就投递 evSession（不等进程退出）：TGW 可能在进程退出之前被杀，没有收尾流程，
// 只在收尾时才写的话恢复后的执行就续接不上（data-model.md 第 5 节「会话标识何时写入」）。
// 解析器取到标识后不再变，所以每个进程至多投递一次；它一定排在退出报告之前——
// 退出报告要等两个读 goroutine 读到 EOF，而标识是从那些行里取出来的。
func (s *Scheduler) readOutput(rt *runningTask) {
	var readers sync.WaitGroup
	readers.Add(2)
	go func() {
		defer readers.Done()
		var reported string // 已投递过的标识；只在这个 goroutine 里访问
		for line := range taskexec.Lines(rt.proc.Stdout()) {
			// 每一行先掩码再落缓冲（FR-137）：agent 可能把环境变量里的 Key 打印出来
			rt.parser.Feed(line)
			rt.buf.Add(model.MaskKeyInText(line))
			if sid := rt.parser.SessionID(); sid != "" && sid != reported {
				reported = sid
				_ = s.enqueue(event{kind: evSession, taskID: rt.task.ID, arg: sid})
			}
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
// 非受管执行看墙钟的 deadline；受管执行看单调截止（契约 9.6：时限用单调时钟，按当前尝试的累计扣减）。
func (s *Scheduler) checkTimeouts() {
	now := s.clock.Now()
	mono := s.clock.Mono()
	for _, rt := range s.running {
		if rt.stop != "" {
			continue
		}
		if rt.monoDeadline > 0 && mono >= rt.monoDeadline {
			s.requestStop(rt, stopTimeout)
			continue
		}
		if rt.deadline != nil && now >= *rt.deadline {
			s.requestStop(rt, stopTimeout)
		}
	}
}

// beginShutdown 在循环 goroutine 里响应关闭请求：对全部执行中的任务发起「重启」终止。
// 每份退出报告照常经 finish 处理（任务回排队、执行记录写 restart）；s.running 空了之后循环退出。
func (s *Scheduler) beginShutdown() {
	s.shuttingDown = true
	for _, rt := range s.running {
		s.requestStop(rt, stopShutdown)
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
// 受管执行另按契约 9.6 处理还没收尾的那一代（worker_runs.settle_state = 'pending'）：
//   - reaped_at 为空：TGW 在宿主进程还活着时被杀。不把离线时长算进去，保留最后固化的 active_ms 作下界，
//     任务转 paused、等待连接记 reconcile，task_runs 的结束原因记 paused，事件写明下界与未计入的离线区间。
//   - reaped_at 非空：进程已被回收、还没裁决就被杀。用 reaped_at − started_at 补足这一代的活动毫秒，
//     若完成帧尚未裁决、动作不明或用量对账异常则先核对，其他情形按重启回排队。
//
// 必须在 Start 之前调用（循环还没起来，不存在并发）。
func (s *Scheduler) Recover(ctx context.Context) error {
	if err := s.store.InterruptChecks(ctx); err != nil {
		return err
	}
	open, err := s.store.OpenRuns(ctx)
	if err != nil {
		return err
	}
	for _, run := range open {
		err := s.store.InTx(ctx, func(tx *sql.Tx) error {
			wr, err := s.store.GetWorkerRunTx(ctx, tx, run.RunID)
			if err != nil {
				return err
			}
			endReason := model.RunRestart
			reconcileDetail := ""
			var runTokens *store.TokenSum
			if wr != nil && wr.SettleState == model.WorkerSettlePending {
				// 工具动作（契约 10.8 第 5 步）：停在 running 的改成 unknown；有结果不明的写入就不按重启
				// 回排队，停在待核对（不能自动重做，也不能把未知的写入记成没有）。
				tools, toolErr := s.settleToolActionsTx(ctx, tx, run.TaskID, wr.ExecutionRound)
				if toolErr != nil {
					return toolErr
				}
				unknown := tools.unknownWrites + tools.unknownChecks
				unknownNote := ""
				if unknown > 0 {
					unknownNote = fmt.Sprintf("；另有 %d 个工具动作结果不明（写入 %d、调试检查 %d，没有回执），需要核对",
						unknown, tools.unknownWrites, tools.unknownChecks)
				}
				if wr.ReapedAt == nil {
					endReason = model.RunPaused
					reconcileDetail = fmt.Sprintf("TGW 在受管宿主运行期间重启：这一代的活动时长采用最后一次固化的下界 %d 毫秒，离线区间未计入，需要核对", wr.ActiveMs) + unknownNote
				} else {
					// 进程已回收、还没裁决就被杀：回收时刻可信，用它与启动时刻之差补齐尾段（契约 9.6）。
					if gap := *wr.ReapedAt - wr.StartedAt; gap > wr.ActiveMs {
						if _, err := s.store.SetWorkerActiveMsTx(ctx, tx, run.RunID, gap); err != nil {
							return err
						}
					}
					// 这一代没有走收尾：用量与对账在这里补上（契约 9.7）。对账有缺陷时同样先核对，不按重启回排队。
					tok, usage, e := s.recoveredUsage(ctx, tx, run, wr)
					if e != nil {
						return e
					}
					runTokens = &tok
					if usage.defect() {
						endReason = model.RunPaused
						reconcileDetail = "用量对账异常：" + usage.defectText() + unknownNote
					} else if unknown > 0 {
						endReason = model.RunPaused
						reconcileDetail = "TGW 重启时这一代已回收" + unknownNote
					} else if wr.EndReceived && wr.EndStatus == string(workerproto.EndCompleted) {
						endReason = model.RunPaused
						reconcileDetail = "TGW 重启时已收到完成终帧，但交付核对及收尾尚未提交，不能自动重做"
					} else {
						// 这一代不再裁决：进程已退出，任务将按重启回排队并由下一代续接。
						if _, err := s.store.FinishWorkerRunTx(ctx, tx, run.RunID, model.WorkerSettleAborted,
							"TGW 重启：这一代进程已回收但尚未裁决，按重启恢复（计时按回收时刻补齐）"); err != nil {
							return err
						}
					}
					if err := s.writeRecoveredUsageTx(ctx, tx, run, wr, usage, tok); err != nil {
						return err
					}
				}
			}
			rf := &store.RunFinish{EndReason: endReason}
			if runTokens != nil {
				rf.InputTokens, rf.OutputTokens = &runTokens.In, &runTokens.Out
			}
			if err := s.store.FinishRunTx(ctx, tx, run.RunID, rf); err != nil {
				return err
			}
			if runTokens != nil {
				if err := s.store.AddTaskTokensTx(ctx, tx, run.TaskID, *runTokens); err != nil {
					return err
				}
			}
			if reconcileDetail != "" {
				if err := s.parkRecoveredRunTx(ctx, tx, run, wr, reconcileDetail); err != nil {
					return err
				}
				return nil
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
		if errors.Is(err, store.ErrRunFinished) {
			// 另一处已经完成收尾。本事务补写的动作、用量等事实一并回滚。
			continue
		}
		if err != nil {
			return err
		}
		slogInfo("已恢复被打断的执行", "run", run.RunID, "task", run.TaskID)
	}
	return nil
}

// parkRecoveredRunTx 在同一事务内登记核对、提交号和任务迁移。已回收的代次由
// writeRecoveredUsageTx 记账，只有未回收时才需要另记未核实用量和活动时长下界。
func (s *Scheduler) parkRecoveredRunTx(ctx context.Context, tx *sql.Tx, run *model.TaskRun, wr *model.WorkerRun, detail string) error {
	if _, err := s.store.FinishWorkerRunTx(ctx, tx, run.RunID, model.WorkerSettleReconcile, detail); err != nil {
		return err
	}
	refs := fmt.Sprintf(`{"runId":%q,"generation":%d,"waitReason":%q}`, run.RunID, wr.Generation, model.WaitReconcile)
	if wr.ReapedAt == nil {
		refs = fmt.Sprintf(`{"runId":%q,"generation":%d,"waitReason":%q,"activeLowerBoundMs":%d}`,
			run.RunID, wr.Generation, model.WaitReconcile, wr.ActiveMs)
		if err := s.store.AddWorkerUsageTx(ctx, tx, run.TaskID, wr.ExecutionRound, 0, 0, false); err != nil {
			return err
		}
	}
	if _, err := s.store.BumpWorkerVersionTx(ctx, tx, run.TaskID); err != nil {
		return err
	}
	if err := s.store.SetWorkerWaitTx(ctx, tx, run.TaskID, &wr.Generation, model.WaitReconcile); err != nil {
		return err
	}
	// 下界独立于可清理的事件保存（迁移 018）：未回收的进程留下未核实的活动时长下界。
	if wr.ReapedAt == nil {
		ms := wr.ActiveMs
		if err := s.store.SetWorkerActiveLowerBoundTx(ctx, tx, run.TaskID, wr.ExecutionRound, &ms); err != nil {
			return err
		}
	}
	b, err := s.store.GetWorkerBindingTx(ctx, tx, run.TaskID, wr.ExecutionRound)
	if err != nil {
		return err
	}
	if b != nil && b.SubmissionID != "" {
		if err := s.store.UpsertWorkerSubmissionTx(ctx, tx, &model.WorkerSubmission{
			ScopeID: b.ScopeID, SessionID: b.SessionID, SubmissionID: b.SubmissionID,
			TaskID: run.TaskID, ExecutionRound: wr.ExecutionRound, State: model.SubmissionReconcile,
		}); err != nil {
			return err
		}
	}
	if _, err := s.store.AppendWorkerEventTx(ctx, tx, &model.WorkerEvent{
		TaskID: run.TaskID, ExecutionRound: wr.ExecutionRound, RunID: run.RunID, Kind: model.WorkerEventStop,
		Summary: clipBytes(detail, managedEventLimit),
		Refs:    refs,
	}); err != nil {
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
	_, err = s.store.TransitionTx(ctx, tx, run.TaskID, model.TaskPaused, "待核对："+detail, model.SourceRestart)
	return err
}

// recoveredUsage 收齐「进程已回收、还没裁决就被杀」的一代的对账事实与网关记录的用量（契约 9.7）。
func (s *Scheduler) recoveredUsage(ctx context.Context, tx *sql.Tx, run *model.TaskRun, wr *model.WorkerRun) (store.TokenSum, usageReconcile, error) {
	tok, err := s.store.RunTokens(ctx, run.RunID)
	if err != nil {
		return store.TokenSum{}, usageReconcile{}, err
	}
	calls, err := s.store.CallsForRun(ctx, run.RunID)
	if err != nil {
		return store.TokenSum{}, usageReconcile{}, err
	}
	var keyID *int64
	if b, e := s.store.GetWorkerBindingTx(ctx, tx, run.TaskID, wr.ExecutionRound); e == nil && b != nil && b.AgentID != nil {
		if a, e := s.store.GetAgent(ctx, *b.AgentID); e == nil && a != nil {
			keyID = a.KeyID
		}
	}
	to := wr.StartedAt
	if wr.ReapedAt != nil {
		to = *wr.ReapedAt
	}
	return tok, s.reconcileUsage(ctx, run.RunID, keyID, wr.StartedAt, to, calls), nil
}

// writeRecoveredUsageTx 把恢复时补做的对账写进运行记录与轮次用量（契约 9.7）：核实则累加，
// 有缺陷则不累加、只记未核实的代数。任务级用量由调用方累加。
func (s *Scheduler) writeRecoveredUsageTx(ctx context.Context, tx *sql.Tx, run *model.TaskRun, wr *model.WorkerRun, usage usageReconcile, tok store.TokenSum) error {
	reserved, calls, status := usage.Reserved, usage.Calls, usage.status()
	if _, err := s.store.UpdateWorkerRunTx(ctx, tx, run.RunID, store.WorkerRunPatch{
		ReservedCount: &reserved, CallCount: &calls, UsageReconcile: &status,
	}); err != nil {
		return err
	}
	return s.store.AddWorkerUsageTx(ctx, tx, run.TaskID, wr.ExecutionRound, tok.In, tok.Out, !usage.defect())
}
