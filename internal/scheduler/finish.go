package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"tgw/internal/model"
	"tgw/internal/store"
)

// finish 处理一份进程退出报告：取调用记录 → 判定 → 按状态机迁移 → 累计用量 → 让路重算或自动重试。
// 这是调度器里唯一「结束一次执行」的地方；进程有没有起来都走 conclude。
func (s *Scheduler) finish(taskID int64) {
	rt := s.running[taskID]
	if rt == nil || rt.exited {
		return
	}
	if rt.managed != nil {
		// 受管执行（OpenWorker）：裁决只看终帧、退出码与停止原因，没有输出流解析器（managed_finish.go）
		s.finishManaged(rt)
		return
	}
	rt.exited = true
	delete(s.running, taskID)
	// 进程已退出：它的运行目录不再算「执行中」，.tmp 清理不必再跳过它。
	// 目录本身先留着（里面的文件可能要进归档），收尾时再清（见 afterRun）。
	s.untrackRunDir(rt.runDir)
	ctx := context.Background()

	tail := model.MaskKeyInText(rt.buf.String())
	tokens, _ := s.store.RunTokens(ctx, rt.run.RunID)
	calls, err := s.store.CallsForRun(ctx, rt.run.RunID)
	if err != nil {
		slogErr("读取执行的调用记录失败", "run", rt.run.RunID, "err", err)
	}

	var exit *int
	timedOut := false
	if rt.stop == "" {
		code, _ := rt.proc.Wait()
		exit = &code
	} else if rt.stop == stopTimeout {
		timedOut = true
	}
	// 会话标识由 conclude 在同一个事务里写（见 sessionLost）
	sid := rt.parser.SessionID()
	v := classify(classifyInput{
		Stop:     rt.stop,
		TimedOut: timedOut,
		ExitCode: exit,
		Outcome:  rt.parser.Outcome(),
		Calls:    calls,
	})
	s.conclude(rt.task, rt.run, v, finishExtra{
		tokens:     tokens,
		exit:       exit,
		tail:       tail,
		wasBlocked: rt.wasBlocked,
		sessionID:  sid,
		stopped:    rt.stop != "",
		runDir:     rt.runDir,
	})
	s.busyDone()
	s.maybeFinishShutdown()
}

// recordSession 把执行中进程刚报出的会话标识写进库（data-model.md 第 5 节「会话标识何时写入」）。
// 只在这个进程仍归调度器管时写：它的退出报告若已经处理过（任务已离开 running），这里无事可做——
// 收尾事务里已按解析器最终的值写过。写库的同时更新执行中任务表里的副本：之后的收尾（writeSessionTx）
// 与让路判断读的是它。
// 写完通知看板：会话标识是任务对象的一部分（contracts/dashboard-api.md 的任务对象含 sessionId），
// 从报出到进程退出可能相隔很久，不推送的话看板在这段时间里一直显示「没有会话标识」。
func (s *Scheduler) recordSession(taskID int64, sessionID string) {
	rt := s.running[taskID]
	if rt == nil {
		return
	}
	if err := s.store.SetSessionTx(context.Background(), nil, taskID, &sessionID); err != nil {
		slogErr("记录会话标识失败", "task", taskID, "err", err)
		return
	}
	sid := sessionID
	rt.task.SessionID = &sid
	s.notify(taskID)
}

// finishExtra 是 conclude 需要的、判定之外的事实。
type finishExtra struct {
	pendingAcceptance bool
	tokens            store.TokenSum
	exit              *int
	tail              string
	// wasBlocked 表示这次执行启动前任务在阻塞集合里（启动时 quota_blocked 被置 0，所以要事先记下）。
	wasBlocked bool
	// sessionID 是适配器从这次执行的输出流里取到的会话标识；空串表示没取到。
	sessionID string
	// stopped 为真表示进程是被调度器终止的（暂停、让路、重启、超时），不是自己退出的。
	stopped bool
	// runDir 是这次执行的运行目录；空串表示没有建（兼容模式或创建失败）。
	runDir string
	// managed 非空表示这是受管执行（OpenWorker）的一次收尾：worker_* 的收尾记录与任务迁移在同一个事务里写。
	managed *managedSettle
}

// conclude 按判定结果迁移任务并写完执行记录。无论进程有没有起来都走这里。
// ex.tail 是掩码后的输出末尾；ex.wasBlocked 表示这次执行启动前任务在阻塞集合里（quota_blocked = 1）。
//
//   - success → done
//   - quota   → waiting_quota，next_retry_at = 现在 + 重试间隔；若这次执行是阻塞任务「启动后再次受阻」，
//     触发让路的第二步（暂停低优先级的执行，FR-141，至多一次）
//   - 被调度器终止 → 按终止原因：paused / cancelled / yielding / queued（正常关闭）
//   - 其他失败 → auto_retry_count 为 0 时回排队（存储层置 1），否则转 failed
func (s *Scheduler) conclude(t *model.Task, run *model.TaskRun, v verdict, ex finishExtra) {
	ctx := context.Background()

	reason := v.Reason
	var next model.TaskState
	// source 是这次迁移的来源：默认 auto；进程重启后的回排队标 restart（存储层据此不把它当自动重试）
	source := model.SourceAuto
	switch {
	case v.EndReason == model.RunSuccess:
		next = model.TaskDone
		reason = "agent 报告完成"
	case v.EndReason == model.RunQuota:
		next = model.TaskWaitingQuota
		reason = v.Reason
	case v.EndReason == model.RunPaused:
		next = model.TaskPaused
	case v.EndReason == model.RunCancelled:
		next = model.TaskCancelled
	case v.EndReason == model.RunYielded:
		next = model.TaskYielding
	case v.EndReason == model.RunRestart:
		// 正常关闭：执行中的任务回排队，不是重试，不消耗自动重试机会（FR-126）
		next = model.TaskQueued
		source = model.SourceRestart
	default: // agent_failed、timeout
		// 回排队还是转失败由 auto_retry_count 决定（FR-144）；读不到任务时按「转失败」处理，
		// 执行记录仍然要结束（下面的事务不依赖这次读取）
		cur, err := s.store.GetTask(ctx, t.ID)
		if err != nil {
			slogErr("读取任务失败", "task", t.ID, "err", err)
			next = model.TaskFailed
		} else if cur.AutoRetryCount == 0 {
			next = model.TaskQueued
		} else {
			next = model.TaskFailed
		}
		reason = v.Reason
	}
	// 其他失败的原因附上输出末尾（规格边界情况：原因记录退出码与输出末尾）。
	// 放在 switch 之后：上面各分支会给 reason 重新赋值，先拼会被覆盖掉。
	if v.Failed && reason != "" && ex.tail != "" {
		reason += "；输出末尾：" + tailExcerpt(ex.tail)
	}

	// 执行收尾前检查规格文档是否在本次执行期间被修改过（US5 场景 9，覆盖单次执行就结束的场景）。
	// 放在状态迁移之前，使事件记录在 running 阶段且不打断任务完成。
	if !t.NoSpec && t.SpecPath != nil && *t.SpecPath != "" {
		// 规格变更会独立写事件并通知。迟到的旧收尾不能替当前一代记录变更。
		if stored, err := s.store.GetRun(ctx, run.RunID); err == nil && stored.FinishedAt != nil {
			return
		}
		s.checkSpecModified(ctx, t)
	}

	// 在事务之前记下单调读数：事务提交本身会耗时数毫秒，若在事务提交之后才读 Mono，
	// 就会让 quotaEntered 比事务里写的 state_since 晚几毫秒，定时器到期时墙钟已到但单调时长仍差几毫秒。
	enterMono := s.clock.Mono()

	// 一次事务：结束执行记录 + 迁移任务 + 累计用量 + 会话标识（data-model.md 第 5 节：迁移与字段修改、事件插入同一个事务）
	var evidence *model.Acceptance
	err := s.store.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.store.FinishRunTx(ctx, tx, run.RunID, &store.RunFinish{
			EndReason:    v.EndReason,
			ExitCode:     ex.exit,
			QuotaKind:    v.QuotaKind,
			InputTokens:  &ex.tokens.In,
			OutputTokens: &ex.tokens.Out,
			OutputTail:   ex.tail,
		}); err != nil {
			return err
		}
		if _, err := s.store.TransitionTx(ctx, tx, t.ID, next, reason, source); err != nil {
			return fmt.Errorf("迁移 %d 到 %s：%w", t.ID, next, err)
		}
		if err := s.store.AddTaskTokensTx(ctx, tx, t.ID, ex.tokens); err != nil {
			return err
		}
		if next == model.TaskDone {
			var e error
			var delivery model.Delivery
			if ex.managed != nil {
				delivery = ex.managed.delivery
			}
			if ex.managed != nil && (t.TaskKind == model.TaskKindSpecGen || t.TaskKind == model.TaskKindSpecRevise) {
				if err := s.store.FinishManagedSpecTx(ctx, tx, t, ex.sessionID); err != nil {
					return err
				}
			} else {
				evidence, e = s.store.BeginAcceptanceTx(ctx, tx, t.ID, run.RunID, delivery)
			}
			if e != nil {
				return e
			}
		}
		if ex.managed != nil {
			if err := s.settleWorkerTx(ctx, tx, t.ID, run.RunID, ex.managed); err != nil {
				return err
			}
		}
		return s.writeSessionTx(ctx, tx, t, run, ex)
	})
	// FinishRunTx 的条件更新是整个收尾的判重入口。旧代次重放时事务已回滚，
	// 不能继续结算、归档、启动验收或通知。
	if errors.Is(err, store.ErrRunFinished) {
		return
	}
	if err != nil {
		slogErr("结束执行失败", "task", t.ID, "run", run.RunID, "err", err)
		return
	}
	// 先完成善后（归档记忆、回调规范状态、清理空运行目录）再发通知，保证订阅方收到任务终态通知时
	// 记忆文件与规范会话状态已同步落盘/落库，不会读到短暂的旧状态。
	ex.pendingAcceptance = evidence != nil
	s.afterRun(t, run, next, reason, ex)
	if evidence != nil {
		s.startChecks(t, evidence)
	}
	s.notify(t.ID)

	if next == model.TaskDone || next == model.TaskCancelled {
		s.forgetSpecBaseline(t.ID)
	}
	if next == model.TaskWaitingQuota {
		// 记下进入等待额度的单调读数（时钟回拨的保守判断用）
		s.quotaEntered[t.ID] = enterMono
		// 让路的第二步（FR-141）：阻塞任务被启动后再次因额度不足被打断 → 暂停低优先级的执行，至多一次
		if ex.wasBlocked {
			s.pauseForBlocker(t.ID)
		}
	}
}

// writeSessionTx 记录这次执行后的会话标识（FR-123）：
//
//   - agent 在输出流里报了会话标识 → 以它为准（续接成功时可能已变）。
//   - 没报：这次执行是带着旧会话标识续接的（run.Resumed），且进程是自己退出的 → 续接失败，会话已丢失。
//     清空任务上的会话标识，下一次执行从头开始，并写事件「会话已丢失，重新开始」。
//   - 没报，且进程是被调度器终止的（暂停、让路、重启、超时）→ 不算丢失：输出流可能没来得及报会话标识，
//     旧会话仍然有效，保留它以便之后续接。
//   - 没报，且这次执行本来就不是续接 → 什么都没有，保持为空。
func (s *Scheduler) writeSessionTx(ctx context.Context, tx *sql.Tx, t *model.Task, run *model.TaskRun, ex finishExtra) error {
	if ex.sessionID != "" {
		return s.store.SetSessionTx(ctx, tx, t.ID, &ex.sessionID)
	}
	if !run.Resumed || t.SessionID == nil || ex.stopped {
		return nil
	}
	if err := s.store.SetSessionTx(ctx, tx, t.ID, nil); err != nil {
		return err
	}
	return s.store.AddTaskEventTx(ctx, tx, t.ID, "会话已丢失，重新开始")
}

// tailExcerpt 取输出末尾的最后几行，写进失败原因（规格边界情况：原因记录退出码与输出末尾）。
func tailExcerpt(tail string) string {
	lines := strings.Split(strings.TrimSpace(tail), "\n")
	if len(lines) > 5 {
		lines = lines[len(lines)-5:]
	}
	return strings.Join(lines, " / ")
}

func slogErr(msg string, args ...any) { slog.Error(msg, args...) }
