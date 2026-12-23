package scheduler

import (
	"context"
	"time"

	"tgw/internal/model"
)

// loop 是调度循环：等到有事可做 → 处理队列里的全部事件 → 跑一轮（重试时刻、等待上限、让路、挑选）→ 空闲信号。
// 它是唯一修改执行中任务表的 goroutine。
//
// 回执时机：普通事件（提交、取消…）处理完即回执；evTick 的回执要等到这一轮调度跑完之后
// （见 pass 末尾），这样 Tick() 返回时挑选与启动已经做过。
func (s *Scheduler) loop() {
	defer s.wg.Done()
	defer close(s.closed) // 循环退出即关闭：等待者（Close、WaitIdle）据此返回
	for {
		select {
		case <-s.done:
			return
		case ev := <-s.events:
			s.handle(ev)
			s.noteTick(ev)
			s.busyDone()
			s.pass()
			s.replyTicks()
		case <-s.kick:
			s.pass()
			s.replyTicks()
		case <-s.timerCh:
			s.timerCh = nil
			s.pass()
			s.replyTicks()
		}
	}
}

// replyTicks 给等待中的 Tick 回执：一轮调度跑完后调用。pendingTicks 只属于循环 goroutine。
func (s *Scheduler) replyTicks() {
	for _, ch := range s.pendingTicks {
		ch <- reply{}
	}
	s.pendingTicks = nil
}

// pass 跑一轮：先把队列里已经积压的事件全部处理掉（让状态尽量新），再按固定顺序做四步，
// 最后重设定时器。处理积压事件时每处理一个都要 busyDone，否则空闲信号发不出去。
// 积压里若有 evTick，它的回执由循环在 pass 返回之后发（见 replyTicks）。
func (s *Scheduler) pass() {
	for {
		select {
		case ev := <-s.events:
			s.handle(ev)
			s.noteTick(ev)
			s.busyDone()
		default:
			goto drained
		}
	}
drained:
	s.schedule = s.loadSchedule()
	s.applyIntervalChange()
	s.promoteDue()
	s.expireQuotaWait()
	s.applyYield(nil)
	s.checkTimeouts()
	s.pickAndStart()
	s.pruneQuotaEnter()
	// 在本轮所有状态迁移（到期推进、让路解除回 waiting_quota 等）全部落库之后再算下次唤醒时刻，
	// 既避免为已离开的任务设定时器，也确保刚回 waiting_quota 或被单调时钟保守留下的任务都能按时醒来。
	s.computeNextWake()
	s.armTimer()
}

// noteTick 记下一个要回执的 Tick：它的回执要等到这一轮调度跑完之后才发（见 replyTicks）。
// 只有循环 goroutine 调用它。
func (s *Scheduler) noteTick(ev event) {
	if ev.kind == evTick {
		s.pendingTicks = append(s.pendingTicks, ev.reply)
	}
}

// loadSchedule 读调度设置；读不到时用默认值。
func (s *Scheduler) loadSchedule() model.ScheduleSettings {
	st, err := s.store.GetSettings(context.Background())
	if err != nil {
		return model.DefaultScheduleSettings()
	}
	return st.Schedule
}

// armTimer 按最早需要醒来的时刻重设定时器：最近的超时时刻与最早的「下一次让路/重试」时刻取小者。
// 都没有时不设定时器（下一次唤醒靠事件或 kick）。
// 定时器只是让真时钟下的调度器自己醒来；测试用假时钟时由 Tick() 主动推进，定时器到点也无害。
func (s *Scheduler) armTimer() {
	now := s.clock.Now()
	next := int64(-1)
	for _, rt := range s.running {
		at := int64(-1)
		if rt.monoDeadline > 0 {
			// 受管执行：按离单调截止还剩多少真实时长定时；到点时 checkTimeouts 以单调读数为准。
			left := rt.monoDeadline - s.clock.Mono()
			if left < 0 {
				left = 0
			}
			at = now + int64((left+time.Millisecond-1)/time.Millisecond)
		} else if rt.deadline != nil {
			at = *rt.deadline
		}
		if at >= 0 && (next < 0 || at < next) {
			next = at
		}
	}
	if s.nextWake > 0 && (next < 0 || s.nextWake < next) {
		next = s.nextWake
	}
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
		s.timerCh = nil
	}
	if next < 0 {
		return
	}
	d := time.Duration(next-now) * time.Millisecond
	if d < time.Millisecond {
		d = time.Millisecond
	}
	s.timer = time.NewTimer(d)
	s.timerCh = s.timer.C
}
