package scheduler

import (
	"context"
	"time"

	"tgw/internal/model"
)

// loop 是调度循环：等到有事可做 → 处理队列里的全部事件 → 跑一轮（重试时刻、等待上限、让路、挑选）→ 空闲信号。
// 它是唯一修改执行中任务表的 goroutine。
func (s *Scheduler) loop() {
	defer s.wg.Done()
	defer close(s.closed) // 循环退出即关闭：等待者（Close、WaitIdle）据此返回
	for {
		select {
		case <-s.done:
			return
		case ev := <-s.events:
			s.handle(ev)
			s.busyDone()
			s.pass()
		case <-s.kick:
			s.pass()
		case <-s.timerCh:
			s.timerCh = nil
			s.pass()
		}
	}
}

// pass 跑一轮：先把队列里已经积压的事件全部处理掉（让状态尽量新），再按固定顺序做四步，
// 最后重设定时器。处理积压事件时每处理一个都要 busyDone，否则空闲信号发不出去。
func (s *Scheduler) pass() {
	for {
		select {
		case ev := <-s.events:
			s.handle(ev)
			s.busyDone()
		default:
			goto drained
		}
	}
drained:
	s.schedule = s.loadSchedule()
	s.computeNextWake()
	s.promoteDue()
	s.expireQuotaWait()
	s.applyYield(nil)
	s.checkTimeouts()
	s.pickAndStart()
	s.pruneQuotaEnter()
	s.armTimer()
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
		if rt.deadline != nil && (next < 0 || *rt.deadline < next) {
			next = *rt.deadline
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
