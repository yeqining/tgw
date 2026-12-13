package scheduler

import (
	"context"
	"strconv"
	"time"

	"tgw/internal/model"
)

// computeNextWake 算出下一次需要「因为时间到了」而醒来的墙钟时刻：等待额度任务里最早的
// next_retry_at（若墙钟已到但单调时长未满则取单调到期时刻）、以及最早一个会达到等待上限的时刻，
// 取小者。没有等待额度的任务时为 -1。在每轮迁移全部完成之后、armTimer 之前调用。
func (s *Scheduler) computeNextWake() {
	s.nextWake = -1
	active, err := s.store.ActiveTasks(context.Background())
	if err != nil {
		return
	}
	now := s.clock.Now()
	mono := s.clock.Mono()
	interval := time.Duration(s.schedule.RetryIntervalMS) * time.Millisecond
	for _, t := range active {
		if t.State != model.TaskWaitingQuota {
			continue
		}
		if t.NextRetryAt != nil {
			wake := *t.NextRetryAt
			// 墙钟到达 next_retry_at 但单调时长尚未满重试间隔时（例如系统时间微前跳），
			// 下次唤醒按单调剩余时长向上取整到毫秒，避免错过重试直到等待上限。
			if entered, ok := s.quotaEntered[t.ID]; ok {
				if left := interval - (mono - entered); left > 0 {
					monoWake := now + int64((left+time.Millisecond-1)/time.Millisecond)
					if monoWake > wake {
						wake = monoWake
					}
				}
			}
			if wake <= now {
				wake = now + 1
			}
			s.nextWake = minWake(s.nextWake, wake)
		}
		// 达到等待上限的时刻：再等 (上限 − 已累计) 这么久
		remain := s.schedule.QuotaWaitMaxMS - t.WaitQuotaMS - (now - t.StateSince)
		s.nextWake = minWake(s.nextWake, now+remain)
	}
}

func minWake(cur, v int64) int64 {
	if cur < 0 || v < cur {
		return v
	}
	return cur
}

// applyIntervalChange 落实 FR-122（间隔变更的追溯）：重试间隔变了之后，已在等待额度的任务按下式重算
// 下次重试时刻：进入等待的时刻 + 新间隔。进入等待的时刻 = state_since − 此前各段等待的累计（wait_quota_ms）。
// 按新间隔已经过了时刻的，立刻转回排队（随后由挑选按优先级处理）；没过的只改 next_retry_at。
//
// 每轮调度都调用，用 lastInterval 记住上一轮的间隔，只在变化时重算（重启后第一次按「没变」处理：
// 库里存的 next_retry_at 本来就是按当时的间隔算的）。只属于循环 goroutine。
func (s *Scheduler) applyIntervalChange() {
	interval := s.schedule.RetryIntervalMS
	if s.lastInterval == interval {
		return
	}
	first := s.lastInterval == 0
	s.lastInterval = interval
	if first {
		return
	}
	ctx := context.Background()
	now := s.clock.Now()
	waiting, err := s.store.ActiveTasks(ctx)
	if err != nil {
		slogErr("读取等待额度的任务失败", "err", err)
		return
	}
	for _, t := range waiting {
		if t.State != model.TaskWaitingQuota {
			continue
		}
		entered := t.StateSince - t.WaitQuotaMS
		next := entered + interval
		if next <= now {
			if _, err := s.store.TransitionTx(ctx, nil, t.ID, model.TaskQueued, "重试间隔已修改，重试时刻已到", model.SourceAuto); err != nil {
				slogErr("间隔修改后的迁移失败", "task", t.ID, "err", err)
				continue
			}
		} else if err := s.store.SetNextRetryTx(ctx, nil, t.ID, &next); err != nil {
			slogErr("重算重试时刻失败", "task", t.ID, "err", err)
			continue
		}
		s.notify(t.ID)
	}
}

// promoteDue 把「重试时刻已到」的等待额度任务转回排队（data-model 3.1 节：waiting_quota → queued）。
// 到了时刻先转 queued，再在 queued 里按优先级与其他任务一起排序——不因到了时间而插队（US3 场景 4）。
// 让路不会提前解除：转回 queued 后它仍在阻塞集合里（quota_blocked 不变），随后由 applyYield 处理。
//
// 时钟回拨的保守处理（spec Edge Cases 最后一条）：同时看墙钟与单调时钟。「到时刻」要求墙钟已到
// next_retry_at，**且**自进入等待额度起单调时钟经过的时长不短于重试间隔。
// 系统时间被回拨 → 墙钟未到，不重试；被前跳 → 单调时长不够，也不重试。
// 进入等待额度的单调读数只存在于内存（quotaEntered），重启后退回只看墙钟。
func (s *Scheduler) promoteDue() {
	ctx := context.Background()
	now := s.clock.Now()
	due, err := s.store.WaitingQuotaDue(ctx, now)
	if err != nil {
		slogErr("读取到期的等待额度任务失败", "err", err)
		return
	}
	mono := s.clock.Mono()
	interval := time.Duration(s.schedule.RetryIntervalMS) * time.Millisecond
	for _, t := range due {
		if entered, ok := s.quotaEntered[t.ID]; ok && mono-entered < interval {
			continue // 墙钟到了但单调时长不够（系统时间被前跳）：不动它
		}
		if _, err := s.store.TransitionTx(ctx, nil, t.ID, model.TaskQueued, "重试时刻已到", model.SourceAuto); err != nil {
			slogErr("重试时刻已到的迁移失败", "task", t.ID, "err", err)
			continue
		}
		s.notify(t.ID)
	}
}

// expireQuotaWait 把累计等待额度达到上限的任务转为失败（FR-124），原因写「额度不足，已等待 N 小时」。
// 让路的时间不在 wait_quota_ms 里（data-model 3.1 节「时长累加的规则」），所以不会因为让路被判失败（US3b 场景 9）。
func (s *Scheduler) expireQuotaWait() {
	ctx := context.Background()
	now := s.clock.Now()
	expired, err := s.store.QuotaWaitExpired(ctx, s.schedule.QuotaWaitMaxMS, now)
	if err != nil {
		slogErr("读取等待额度超时的任务失败", "err", err)
		return
	}
	for _, t := range expired {
		waited := t.WaitQuotaMS
		if now > t.StateSince {
			waited += now - t.StateSince
		}
		reason := "额度不足，已等待 " + formatDuration(waited)
		if _, err := s.store.TransitionTx(ctx, nil, t.ID, model.TaskFailed, reason, model.SourceAuto); err != nil {
			slogErr("等待额度超时的迁移失败", "task", t.ID, "err", err)
			continue
		}
		s.notify(t.ID)
	}
}

// pruneQuotaEnter 删掉已不在等待额度的任务的进入时刻（每轮调度末尾调用，不必在每个迁移点记得删）。
func (s *Scheduler) pruneQuotaEnter() {
	for id, rt := range s.activeStates() {
		if rt != model.TaskWaitingQuota {
			delete(s.quotaEntered, id)
		}
	}
}

// activeStates 返回全部非终态任务的状态（只属于循环 goroutine）。
func (s *Scheduler) activeStates() map[int64]model.TaskState {
	active, err := s.store.ActiveTasks(context.Background())
	if err != nil {
		return nil
	}
	out := make(map[int64]model.TaskState, len(active))
	for _, t := range active {
		out[t.ID] = t.State
	}
	return out
}

// formatDuration 把毫秒格式化成「N 小时」「N 分钟」或「N 秒」。
func formatDuration(ms int64) string {
	switch {
	case ms >= 3_600_000:
		return strconv.FormatInt(ms/3_600_000, 10) + " 小时"
	case ms >= 60_000:
		return strconv.FormatInt(ms/60_000, 10) + " 分钟"
	}
	return strconv.FormatInt(ms/1000, 10) + " 秒"
}
