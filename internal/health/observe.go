package health

import (
	"tgw/internal/model"
	"tgw/internal/signals"
)

// refreshUpstreamLocked 推进上游级「时间到了」的迁移：阈值下架到期。调用方持有锁。
func (m *Manager) refreshUpstreamLocked(u *upstream, now int64) {
	if u.AutoState != model.AutoEjected || u.NeedsManual || u.RecoverAt == nil || now < *u.RecoverAt {
		return
	}
	// 窗口已重置：直接上架，成员级的状态原样恢复生效（规格 FR-033）。凭据失效需人工处理，不会走到这里。
	clearUpstreamLocked(u)
	m.emitLocked(u, nil, m.eventLocked(model.EventUpstreamRelisted, u, "", "窗口已重置", "auto"))
}

// refreshMemberLocked 推进成员级「时间到了」的迁移：限流退避结束、配额下架到期、故障冷却结束。调用方持有锁。
func (m *Manager) refreshMemberLocked(u *upstream, mc *member, now int64) {
	if mc.BackoffUntil != nil && now >= *mc.BackoffUntil {
		mc.BackoffUntil = nil
		m.emitLocked(nil, mc, nil)
	}
	if mc.AutoState != model.AutoEjected || mc.NeedsManual || mc.RecoverAt == nil || now < *mc.RecoverAt {
		return
	}
	switch mc.EjectReason {
	case model.ReasonQuota:
		// 上游给出的重置时间已到：直接上架，不经试探（规格 FR-020）。
		clearMemberLocked(mc)
		m.emitLocked(nil, mc, m.eventLocked(model.EventUpstreamRelisted, u, mc.Model, "窗口已重置", "auto"))
	case model.ReasonFailure:
		// 冷却结束：保持下架，等待一次试探（规格 FR-018）。只通知一次。
		if mc.probeReady {
			return
		}
		mc.probeReady = true
		m.emitLocked(nil, mc, nil)
	}
}

// Selectable 报告某个成员此刻能否承接新调用，以及它的流量份额（恢复期为降低的份额）。
// trial 为真表示这次调用是对已下架成员的试探：故障冷却已结束，或配额耗尽的成员到了试探时刻（规格 FR-018、FR-020）。
func (m *Manager) Selectable(id int64, modelName string) (ok bool, share float64, trial bool) {
	m.mu.Lock()
	u := m.states[id]
	if u == nil {
		m.mu.Unlock()
		return false, 0, false
	}
	now := m.clock.Now()
	m.refreshUpstreamLocked(u, now)
	mc := u.memberLocked(modelName)
	m.refreshMemberLocked(u, mc, now)
	switch {
	case u.PinnedOff || u.AutoState == model.AutoEjected, mc.BackoffUntil != nil:
		// 人工下架、整个上游被下架，或该模型在限流退避中。
	case mc.AutoState != model.AutoEjected:
		ok, share = true, 1
		if mc.InRecovery {
			share = float64(m.snap().Settings.Health.RecoverySharePercent) / 100
		}
	case mc.NeedsManual || mc.RecoverAt == nil:
		// 需人工处理的成员不自动恢复。
	case mc.EjectReason == model.ReasonFailure && now >= *mc.RecoverAt:
		// 故障成员的冷却已结束：保持下架，放行一次试探（规格 FR-018）。
		ok, share, trial = true, 1, true
	case mc.EjectReason == model.ReasonQuota && (mc.quotaTrialAt == 0 || now >= mc.quotaTrialAt):
		// 重置时间之前，到了试探时刻也放行一次试探（规格 FR-020）。到了重置时间的成员已在上面直接上架。
		ok, share, trial = true, 1, true
	}
	m.mu.Unlock()
	m.flush()
	return ok, share, trial
}

// Observe 记录一次真实调用的结果并迁移状态。结果记在该次调用所用模型的成员上。
func (m *Manager) Observe(id int64, modelName string, res signals.Result) {
	m.record(id, modelName, res, false)
}

// RecordProbe 记录一次主动探测的结果。探测与真实流量走同一套归类，记在被探测的那个模型上（规格 FR-022、FR-025、FR-062）。
func (m *Manager) RecordProbe(id int64, modelName string, res signals.Result) {
	m.record(id, modelName, res, true)
}

// record 是 Observe 与 RecordProbe 的共同部分；probe 为真时成功上架的事件原因写成「检测成功」。
func (m *Manager) record(id int64, modelName string, res signals.Result, probe bool) {
	m.mu.Lock()
	u := m.states[id]
	if u == nil {
		m.mu.Unlock()
		return
	}
	now := m.clock.Now()
	m.refreshUpstreamLocked(u, now)
	mc := u.memberLocked(modelName)
	m.refreshMemberLocked(u, mc, now)
	beforeU, beforeMc := u.UpstreamRuntime, mc.MemberRuntime
	recordRequestLocked(u, now, res)
	// 人工下架的成员只更新最近请求结果，健康状态不变（规格 FR-022）。
	if !u.PinnedOff {
		switch res.Kind {
		case signals.KindSuccess:
			m.onSuccessLocked(u, mc, now, probe)
		case signals.KindFailure:
			m.onFailureLocked(u, mc, now, res.Hint)
		case signals.KindRateLimited:
			m.onRateLimitedLocked(u, mc, now, res)
		case signals.KindQuotaExhausted:
			m.ejectQuotaLocked(u, mc, now, res.ResetAt, res.CooldownMS, res.Hint)
		case signals.KindCredentialInvalid:
			m.ejectUpstreamLocked(u, now, model.ReasonCredential, nil, res.Hint)
		case signals.KindModelNotFound:
			m.ejectModelMissingLocked(u, mc, now, res.Hint)
		default:
			// 调用方请求错误与调用方断开不改变健康状态。
		}
	}
	// 只有确实变了才落盘：调用方错误不产生写入，成员级的状态变化远少于调用量。
	if beforeU != u.UpstreamRuntime {
		m.emitLocked(u, nil, nil)
	}
	if beforeMc != mc.MemberRuntime {
		m.emitLocked(nil, mc, nil)
	}
	m.mu.Unlock()
	m.flush()
}

// recordRequestLocked 记录「最近请求结果」（规格 FR-062）：真实调用与主动探测共用，范围是该上游的全部模型。
// 调用方请求错误与调用方断开不是上游的证据，不覆盖上一条记录。调用方持有锁。
func recordRequestLocked(u *upstream, now int64, res signals.Result) {
	switch res.Kind {
	case signals.KindCallerError, signals.KindCancelled:
		return
	}
	at, ok := now, res.Kind == signals.KindSuccess
	u.LastRequestAt, u.LastRequestOK, u.LastRequestOutcome = &at, &ok, res.Kind.AttemptOutcome()
}

// onSuccessLocked 处理某个模型的一次成功：清零它的失败计数，完成或推进恢复期；
// 已下架的成员（需人工处理的除外）借此上架并进入恢复期——试探成功或检测成功（规格 FR-016、FR-018、FR-020、FR-025）。
func (m *Manager) onSuccessLocked(u *upstream, mc *member, now int64, probe bool) {
	mc.ConsecutiveFailures = 0
	mc.BackoffUntil, mc.BackoffStreak = nil, 0
	mc.LastErrorHint = ""
	mc.quotaTrialAt = 0
	if u.AutoState != model.AutoEjected {
		u.LastErrorHint = ""
	}
	switch {
	case mc.NeedsManual:
		// 模型不存在：标记需人工解除，成功一次不改变它。
	case mc.AutoState == model.AutoEjected:
		reason := "试探成功"
		if probe {
			reason = "检测成功"
		}
		mc.AutoState = model.AutoServing
		mc.InRecovery = true
		mc.RecoverySuccesses = 1
		mc.EjectedAt, mc.RecoverAt, mc.probeReady = nil, nil, false
		mc.EjectReason = ""
		m.emitLocked(nil, nil, m.eventLocked(model.EventUpstreamRelisted, u, mc.Model, reason, "auto"))
	case mc.InRecovery:
		mc.RecoverySuccesses++
		if mc.RecoverySuccesses >= m.snap().Settings.Health.RecoverySuccessesRequired {
			mc.InRecovery = false
			mc.ConsecutiveEjections = 0
		}
	}
}

// onFailureLocked 处理某个模型的一次失败信号。调用方持有锁。
func (m *Manager) onFailureLocked(u *upstream, mc *member, now int64, hint string) {
	if hint != "" {
		mc.LastErrorHint, u.LastErrorHint = hint, hint
	}
	if mc.AutoState == model.AutoEjected {
		// 已经下架：只有「冷却结束后的试探失败」才继续加码，迟到的失败不重复计数。
		if mc.EjectReason == model.ReasonFailure && mc.RecoverAt != nil && now >= *mc.RecoverAt {
			m.ejectFailureLocked(u, mc, now, hint)
		} else {
			m.deferQuotaTrialLocked(mc, now)
		}
		return
	}
	mc.ConsecutiveFailures++
	// 恢复期内再次失败直接下架，不需要连续 3 次（规格 FR-018）。
	if mc.InRecovery || mc.ConsecutiveFailures >= m.snap().Settings.Health.FailureThreshold {
		m.ejectFailureLocked(u, mc, now, hint)
	}
}

// onRateLimitedLocked 处理某个模型的瞬时限流：退避、不计失败；连续多次才按故障下架（规格 FR-019）。调用方持有锁。
func (m *Manager) onRateLimitedLocked(u *upstream, mc *member, now int64, res signals.Result) {
	if res.Hint != "" {
		mc.LastErrorHint, u.LastErrorHint = res.Hint, res.Hint
	}
	if mc.AutoState == model.AutoEjected {
		m.deferQuotaTrialLocked(mc, now)
		return
	}
	ms := res.RetryAfter.Milliseconds()
	if ms <= 0 {
		ms = m.snap().Settings.Health.BackoffDefaultMS
	}
	until := now + ms
	mc.BackoffUntil = &until
	mc.BackoffStreak++
	if mc.BackoffStreak >= m.snap().Settings.Health.BackoffStreakToEject {
		mc.BackoffStreak = 0
		mc.BackoffUntil = nil
		m.ejectFailureLocked(u, mc, now, "连续多次被限流")
	}
}
