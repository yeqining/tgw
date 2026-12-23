package health

import "tgw/internal/model"

// Status 是一个上游此刻对外可见的状态汇总，供看板、统计与选路提示使用（规格 FR-013、FR-042）。
type Status struct {
	// State 是上游的服务状态：在架、部分可用、下架、人工下架。
	State model.EffectiveState
	// Reason 是下架原因：整个上游被下架时是上游级的原因；因模型全部下架而「下架」时，取最早下架的模型的原因。
	Reason               model.EjectReason
	Since                *int64
	RecoverAt            *int64
	BackoffUntil         *int64
	ConsecutiveFailures  int
	ConsecutiveEjections int
	InRecovery           bool
	NeedsManual          bool
	LastErrorHint        string
	// Models 逐个模型给出状态，顺序与上游的模型列表一致。
	Models []MemberStatus
}

// MemberStatus 是上游的一个模型此刻的状态。上游被人工下架或整个上游被下架时，State 与 Reason 跟随上游级。
type MemberStatus struct {
	Model     string
	State     model.EffectiveState
	Reason    model.EjectReason
	Since     *int64
	RecoverAt *int64
	// NextTrialAt 只在因配额耗尽下架时出现，是下一次放行试探的时刻；进程刚重启、可以立即试探时为空。
	NextTrialAt          *int64
	BackoffUntil         *int64
	ConsecutiveFailures  int
	ConsecutiveEjections int
	InRecovery           bool
	NeedsManual          bool
	LastErrorHint        string
}

// Status 返回某个上游此刻的状态汇总，先推进它到期的迁移。上游不存在时返回 nil。
func (m *Manager) Status(id int64) *Status {
	m.mu.Lock()
	u := m.states[id]
	if u == nil {
		m.mu.Unlock()
		return nil
	}
	now := m.clock.Now()
	m.refreshUpstreamLocked(u, now)
	for _, mc := range u.members {
		m.refreshMemberLocked(u, mc, now)
	}
	st := m.statusLocked(u)
	m.mu.Unlock()
	m.flush()
	return st
}

// Statuses 返回全部上游此刻的状态汇总，先推进它们到期的迁移。
func (m *Manager) Statuses() map[int64]*Status {
	m.mu.Lock()
	now := m.clock.Now()
	out := make(map[int64]*Status, len(m.states))
	for id, u := range m.states {
		m.refreshUpstreamLocked(u, now)
		for _, mc := range u.members {
			m.refreshMemberLocked(u, mc, now)
		}
		out[id] = m.statusLocked(u)
	}
	m.mu.Unlock()
	m.flush()
	return out
}

// MemberStatus 返回一个成员此刻的状态，先推进它到期的迁移。上游不存在时返回 nil。
func (m *Manager) MemberStatus(id int64, modelName string) *MemberStatus {
	m.mu.Lock()
	u := m.states[id]
	if u == nil {
		m.mu.Unlock()
		return nil
	}
	now := m.clock.Now()
	m.refreshUpstreamLocked(u, now)
	mc := u.memberLocked(modelName)
	m.refreshMemberLocked(u, mc, now)
	ms := m.memberStatusLocked(u, mc)
	m.mu.Unlock()
	m.flush()
	return &ms
}

// statusLocked 汇总一个上游的状态。调用方持有锁，并已推进过它到期的迁移。
func (m *Manager) statusLocked(u *upstream) *Status {
	st := &Status{Models: []MemberStatus{}}
	down := 0
	for _, name := range m.modelNamesLocked(u) {
		ms := m.memberStatusLocked(u, u.memberLocked(name))
		st.Models = append(st.Models, ms)
		if u.PinnedOff || u.AutoState == model.AutoEjected {
			continue // 上游级的状态在下面统一填写，不与成员级的混在一起
		}
		st.ConsecutiveFailures = max(st.ConsecutiveFailures, ms.ConsecutiveFailures)
		st.ConsecutiveEjections = max(st.ConsecutiveEjections, ms.ConsecutiveEjections)
		st.InRecovery = st.InRecovery || ms.InRecovery
		st.NeedsManual = st.NeedsManual || ms.NeedsManual
		if ms.BackoffUntil != nil && (st.BackoffUntil == nil || *ms.BackoffUntil < *st.BackoffUntil) {
			st.BackoffUntil = ms.BackoffUntil
		}
		// 不可用 = 已下架，或在限流退避中（退避期间不承接调用，规格 FR-013）。
		if ms.State != model.StateEjected && ms.BackoffUntil == nil {
			continue
		}
		down++
		if ms.State != model.StateEjected {
			// 只在限流退避中的模型：没有下架原因与开始时间，预计恢复时间取退避截止时刻。
			if st.RecoverAt == nil || *ms.BackoffUntil < *st.RecoverAt {
				st.RecoverAt = ms.BackoffUntil
			}
			continue
		}
		// 原因与错误摘要取最早下架的模型；各模型自己的原因见 Models。
		if st.Since == nil || *ms.Since < *st.Since {
			st.Since, st.Reason, st.LastErrorHint = ms.Since, ms.Reason, ms.LastErrorHint
		}
		if ms.RecoverAt != nil && (st.RecoverAt == nil || *ms.RecoverAt < *st.RecoverAt) {
			st.RecoverAt = ms.RecoverAt
		}
	}
	switch {
	case u.PinnedOff:
		st.State = model.StatePinnedOff
	case u.AutoState == model.AutoEjected:
		st.State = model.StateEjected
		st.Reason, st.Since, st.RecoverAt = u.EjectReason, u.EjectedAt, u.RecoverAt
		st.NeedsManual, st.LastErrorHint = u.NeedsManual, u.LastErrorHint
	case down > 0 && down == len(st.Models):
		st.State = model.StateEjected
	case down > 0:
		st.State = model.StatePartial
	default:
		st.State = model.StateServing
	}
	return st
}

// memberStatusLocked 返回一个成员的状态；上游被人工下架或整个上游被下架时它跟随上游级。调用方持有锁。
func (m *Manager) memberStatusLocked(u *upstream, mc *member) MemberStatus {
	ms := MemberStatus{Model: mc.Model, State: model.StateServing}
	if mc.AutoState == model.AutoEjected {
		ms.State = model.StateEjected
		ms.Reason, ms.Since, ms.RecoverAt = mc.EjectReason, mc.EjectedAt, mc.RecoverAt
		if mc.EjectReason == model.ReasonQuota && mc.quotaTrialAt != 0 {
			at := mc.quotaTrialAt
			ms.NextTrialAt = &at
		}
	}
	ms.BackoffUntil = mc.BackoffUntil
	ms.ConsecutiveFailures, ms.ConsecutiveEjections = mc.ConsecutiveFailures, mc.ConsecutiveEjections
	ms.InRecovery, ms.NeedsManual = mc.InRecovery, mc.NeedsManual
	ms.LastErrorHint = mc.LastErrorHint
	switch {
	case u.PinnedOff:
		ms.State, ms.Reason, ms.Since, ms.RecoverAt = model.StatePinnedOff, "", nil, nil
		ms.NextTrialAt, ms.BackoffUntil = nil, nil
	case u.AutoState == model.AutoEjected:
		ms.State, ms.Reason = model.StateEjected, u.EjectReason
		ms.Since, ms.RecoverAt, ms.NextTrialAt = u.EjectedAt, u.RecoverAt, nil
		ms.LastErrorHint = u.LastErrorHint
		ms.NeedsManual = ms.NeedsManual || u.NeedsManual
	}
	return ms
}

// modelNamesLocked 返回要逐个展示的模型：上游模型列表里的全部模型（保持列表顺序），再加上不在列表里但已有状态的模型
// （防御：正常情况下存储层会在模型移除时清掉它的状态）。调用方持有锁。
func (m *Manager) modelNamesLocked(u *upstream) []string {
	names := []string{}
	seen := map[string]bool{}
	if up := m.snap().Upstreams[u.UpstreamID]; up != nil {
		for _, name := range up.Models {
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	for name := range u.members {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}
