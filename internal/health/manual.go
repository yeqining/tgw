package health

import (
	"context"
	"time"

	"tgw/internal/model"
)

// EjectForThreshold 由阈值引擎调用：上游的阈值达到上限，整个上游下架到窗口重置时刻（规格 FR-033）。
func (m *Manager) EjectForThreshold(id int64, resetAt int64) {
	m.apply(id, func(u *upstream, now int64) {
		m.ejectUpstreamLocked(u, now, model.ReasonThreshold, &resetAt, "阈值达到上限")
	})
}

// RelistIfReason 在上游级的下架原因匹配时解除下架；阈值被删除或窗口被重置时调用。成员级的状态不受影响。
func (m *Manager) RelistIfReason(id int64, reason model.EjectReason) {
	m.apply(id, func(u *upstream, now int64) {
		if u.AutoState != model.AutoEjected || u.EjectReason != reason {
			return
		}
		clearUpstreamLocked(u)
		m.emitLocked(nil, nil, m.eventLocked(model.EventUpstreamRelisted, u, "", "下架原因已解除", "auto"))
	})
}

// Pin 人工下架或上架。人工下架与健康状态正交，并作用于整个上游；人工上架时重置上游级与全部成员的自动状态（规格 FR-022）。
func (m *Manager) Pin(id int64, pinned bool) {
	m.apply(id, func(u *upstream, now int64) {
		u.PinnedOff = pinned
		typ, reason := model.EventUpstreamPinnedOn, "人工上架"
		if pinned {
			typ, reason = model.EventUpstreamPinnedOff, "人工下架"
		} else {
			m.resetUpstreamLocked(u)
		}
		m.emitLocked(nil, nil, m.eventLocked(typ, u, "", reason, "user"))
	})
}

// Relist 解除上游级与成员级的「需人工处理」并全部上架；使用者更新凭据或模型列表后也调用它。
func (m *Manager) Relist(id int64, reason string) {
	m.apply(id, func(u *upstream, now int64) {
		if u.PinnedOff {
			return
		}
		wasDown := u.AutoState == model.AutoEjected
		for _, mc := range u.members {
			wasDown = wasDown || mc.AutoState == model.AutoEjected
		}
		m.resetUpstreamLocked(u)
		if wasDown {
			m.emitLocked(nil, nil, m.eventLocked(model.EventUpstreamRelisted, u, "", reason, "user"))
		}
	})
}

// apply 在锁内对某个上游执行一次变更，随后在锁外交付变化。
func (m *Manager) apply(id int64, fn func(u *upstream, now int64)) {
	m.mu.Lock()
	u := m.states[id]
	if u == nil {
		m.mu.Unlock()
		return
	}
	now := m.clock.Now()
	m.refreshUpstreamLocked(u, now)
	fn(u, now)
	m.emitLocked(u, nil, nil)
	m.mu.Unlock()
	m.flush()
}

// RefreshAll 推进全部上游与成员到期的迁移。由定时循环调用，使「时间到了」的变化不依赖新请求（规格 FR-049）。
func (m *Manager) RefreshAll() {
	m.mu.Lock()
	now := m.clock.Now()
	for _, u := range m.states {
		m.refreshUpstreamLocked(u, now)
		for _, mc := range u.members {
			m.refreshMemberLocked(u, mc, now)
		}
	}
	m.mu.Unlock()
	m.flush()
}

// RunRefreshLoop 每隔 interval 调用一次 RefreshAll，直到 ctx 结束。
func (m *Manager) RunRefreshLoop(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.RefreshAll()
		}
	}
}

// eventLocked 构造一条关于某个上游的事件；modelName 非空表示它针对单个模型，写进 detail
// （contracts/dashboard-api.md 第 9 节）。调用方持有锁。
func (m *Manager) eventLocked(typ model.EventType, u *upstream, modelName, reason, source string) *model.Event {
	name := ""
	if up := m.snap().Upstreams[u.UpstreamID]; up != nil {
		name = up.Name
	}
	ev := &model.Event{At: m.clock.Now(), Type: typ, ObjectType: "upstream", ObjectID: u.UpstreamID,
		ObjectName: name, Reason: reason, Source: source}
	if modelName != "" {
		ev.Detail = model.ToJSON(map[string]string{"model": modelName})
	}
	return ev
}

// cloneRuntime 与 cloneMember 复制一份运行状态；指针字段一并复制，避免存储层改到内部状态。
func cloneRuntime(src *model.UpstreamRuntime) *model.UpstreamRuntime {
	cp := *src
	for _, p := range []**int64{&cp.EjectedAt, &cp.RecoverAt, &cp.LastRequestAt} {
		if *p != nil {
			v := **p
			*p = &v
		}
	}
	if cp.LastRequestOK != nil {
		v := *cp.LastRequestOK
		cp.LastRequestOK = &v
	}
	return &cp
}

func cloneMember(src *model.MemberRuntime) *model.MemberRuntime {
	cp := *src
	for _, p := range []**int64{&cp.EjectedAt, &cp.RecoverAt, &cp.BackoffUntil} {
		if *p != nil {
			v := **p
			*p = &v
		}
	}
	return &cp
}
