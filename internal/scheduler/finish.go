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
	rt.exited = true
	delete(s.running, taskID)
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
	// 会话标识：适配器从输出流里取到的优先；取不到时沿用任务上已有的
	if sid := rt.parser.SessionID(); sid != "" {
		_ = s.store.SetSessionTx(ctx, nil, taskID, &sid)
		rt.task.SessionID = &sid
	}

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
	})
	s.busyDone()
	s.maybeFinishShutdown()
}

// finishExtra 是 conclude 需要的、判定之外的事实。
type finishExtra struct {
	tokens store.TokenSum
	exit   *int
	tail   string
	// wasBlocked 表示这次执行启动前任务在阻塞集合里（启动时 quota_blocked 被置 0，所以要事先记下）。
	wasBlocked bool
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
	if v.Failed && reason != "" && ex.tail != "" {
		reason += "；输出末尾：" + tailExcerpt(ex.tail)
	}
	var next model.TaskState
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
		next = model.TaskQueued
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

	// 一次事务：结束执行记录 + 迁移任务 + 累计用量（data-model.md 第 5 节：迁移与字段修改、事件插入同一个事务）
	err := s.store.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.store.FinishRunTx(ctx, tx, run.RunID, &store.RunFinish{
			EndReason:    v.EndReason,
			ExitCode:     ex.exit,
			QuotaKind:    v.QuotaKind,
			InputTokens:  &ex.tokens.In,
			OutputTokens: &ex.tokens.Out,
			OutputTail:   ex.tail,
		}); err != nil && !errors.Is(err, store.ErrRunFinished) {
			return err
		}
		if _, err := s.store.TransitionTx(ctx, tx, t.ID, next, reason, model.SourceAuto); err != nil {
			return fmt.Errorf("迁移 %d 到 %s：%w", t.ID, next, err)
		}
		return s.store.AddTaskTokensTx(ctx, tx, t.ID, ex.tokens)
	})
	if err != nil {
		slogErr("结束执行失败", "task", t.ID, "run", run.RunID, "err", err)
		return
	}
	s.notify(t.ID)

	if next == model.TaskWaitingQuota {
		// 记下进入等待额度的单调读数（时钟回拨的保守判断用）
		s.quotaEntered[t.ID] = s.clock.Mono()
		// 让路的第二步（FR-141）：阻塞任务被启动后再次因额度不足被打断 → 暂停低优先级的执行，至多一次
		if ex.wasBlocked {
			s.pauseForBlocker(t.ID)
		}
	}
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
