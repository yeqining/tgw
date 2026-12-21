package health

import (
	"math/rand/v2"

	"tgw/internal/model"
)

// maxConsecutiveEjections 是连续下架次数的记录上限；冷却时长封顶后它只用于展示。
const maxConsecutiveEjections = 30

// ejectFailureLocked 把一个成员按故障下架，冷却时长随它的连续下架次数翻倍（规格 FR-016、FR-017）。
// 只影响这一个模型，同一上游的其他模型不变。调用方持有锁。
func (m *Manager) ejectFailureLocked(u *upstream, mc *member, now int64, hint string) {
	if mc.NeedsManual {
		return // 模型不存在：需人工处理，不被故障改写下架原因
	}
	if hint != "" {
		mc.LastErrorHint = hint
	}
	mc.AutoState = model.AutoEjected
	mc.EjectReason = model.ReasonFailure
	mc.EjectedAt = &now
	mc.InRecovery, mc.RecoverySuccesses, mc.probeReady = false, 0, false
	mc.BackoffUntil, mc.BackoffStreak = nil, 0
	mc.quotaTrialAt = 0
	mc.ConsecutiveEjections = min(mc.ConsecutiveEjections+1, maxConsecutiveEjections)
	at := now + m.cooldownMSLocked(u.UpstreamID, mc.Model, mc.ConsecutiveEjections)
	mc.RecoverAt = &at
	m.emitLocked(nil, nil, m.eventLocked(model.EventUpstreamEjected, u, mc.Model, string(model.ReasonFailure), "auto"))
}

// ejectQuotaLocked 把一个成员按配额耗尽下架（规格 FR-020）。resetAt 是上游给出的重置时刻，cooldownMS 是自定义规则的时长。
// 已经因配额耗尽下架时再次收到信号（例如试探失败）只更新重置时间与下一次试探时刻：
// 不改写下架开始时间，也不重复记事件。调用方持有锁。
func (m *Manager) ejectQuotaLocked(u *upstream, mc *member, now int64, resetAt, cooldownMS *int64, hint string) {
	if mc.NeedsManual {
		return
	}
	repeat := mc.AutoState == model.AutoEjected && mc.EjectReason == model.ReasonQuota
	if hint != "" {
		mc.LastErrorHint, u.LastErrorHint = hint, hint
	}
	mc.AutoState = model.AutoEjected
	mc.EjectReason = model.ReasonQuota
	if !repeat {
		mc.EjectedAt = &now
	}
	mc.InRecovery, mc.RecoverySuccesses, mc.probeReady = false, 0, false
	mc.BackoffUntil, mc.BackoffStreak = nil, 0
	switch {
	case resetAt != nil:
		mc.RecoverAt = resetAt
	case cooldownMS != nil:
		at := now + *cooldownMS
		mc.RecoverAt = &at
	default:
		// 上游没有给出重置时间的配额耗尽：按冷却规则恢复。
		mc.ConsecutiveEjections = min(mc.ConsecutiveEjections+1, maxConsecutiveEjections)
		at := now + m.cooldownMSLocked(u.UpstreamID, mc.Model, mc.ConsecutiveEjections)
		mc.RecoverAt = &at
	}
	// 重置时间之前每满一个配额试探间隔放行一次试探，不等到重置时间才核实。
	mc.quotaTrialAt = now + m.snap().Settings.Health.CooldownMaxMS
	if !repeat {
		m.emitLocked(nil, nil, m.eventLocked(model.EventUpstreamEjected, u, mc.Model, string(model.ReasonQuota), "auto"))
	}
}

// deferQuotaTrialLocked 把因配额耗尽下架的成员的下一次试探推后一个间隔：
// 这次的试探失败了，但返回的不是配额耗尽。调用方持有锁。
func (m *Manager) deferQuotaTrialLocked(mc *member, now int64) {
	if mc.AutoState != model.AutoEjected || mc.EjectReason != model.ReasonQuota {
		return
	}
	if mc.quotaTrialAt == 0 || mc.quotaTrialAt <= now {
		mc.quotaTrialAt = now + m.snap().Settings.Health.CooldownMaxMS
	}
}

// ejectModelMissingLocked 把一个成员按「模型不存在」下架并标记需人工处理（规格 FR-016）。
// 重复的 404（例如逐个模型的检测）只更新错误摘要，不重复记事件。调用方持有锁。
func (m *Manager) ejectModelMissingLocked(u *upstream, mc *member, now int64, hint string) {
	if hint != "" {
		mc.LastErrorHint, u.LastErrorHint = hint, hint
	}
	if mc.AutoState == model.AutoEjected && mc.EjectReason == model.ReasonModelMissing {
		return
	}
	mc.AutoState = model.AutoEjected
	mc.EjectReason = model.ReasonModelMissing
	mc.EjectedAt = &now
	mc.RecoverAt = nil
	mc.NeedsManual = true
	mc.InRecovery, mc.RecoverySuccesses, mc.probeReady = false, 0, false
	mc.BackoffUntil, mc.BackoffStreak = nil, 0
	mc.quotaTrialAt = 0
	m.emitLocked(nil, nil, m.eventLocked(model.EventUpstreamEjected, u, mc.Model, string(model.ReasonModelMissing), "auto"))
}

// ejectUpstreamLocked 把整个上游下架：凭据失效需人工处理，阈值达到上限则下架到窗口重置（规格 FR-016、FR-033）。
// 它作用于该上游的全部模型，成员级的状态原样保留。重复的信号不重复记事件。调用方持有锁。
func (m *Manager) ejectUpstreamLocked(u *upstream, now int64, reason model.EjectReason, resetAt *int64, hint string) {
	if u.PinnedOff {
		return
	}
	if u.NeedsManual && reason != model.ReasonCredential {
		return // 需人工处理的上游不被其他原因改写下架原因
	}
	if hint != "" {
		u.LastErrorHint = hint
	}
	if u.AutoState == model.AutoEjected && u.EjectReason == reason {
		return
	}
	u.AutoState = model.AutoEjected
	u.EjectReason = reason
	u.EjectedAt = &now
	u.NeedsManual = reason == model.ReasonCredential
	u.RecoverAt = nil
	if reason == model.ReasonThreshold {
		u.RecoverAt = resetAt
	}
	m.emitLocked(nil, nil, m.eventLocked(model.EventUpstreamEjected, u, "", string(reason), "auto"))
}

// clearUpstreamLocked 清除上游级的下架（人工上架、窗口重置、下架原因已解除），不动成员级的状态。调用方持有锁。
func clearUpstreamLocked(u *upstream) {
	u.AutoState = model.AutoServing
	u.EjectReason = ""
	u.EjectedAt, u.RecoverAt = nil, nil
	u.NeedsManual = false
}

// resetUpstreamLocked 把上游级与全部成员重置为在架并清零各计数（人工上架、配置更新）。调用方持有锁。
func (m *Manager) resetUpstreamLocked(u *upstream) {
	clearUpstreamLocked(u)
	u.LastErrorHint = ""
	for _, mc := range u.members {
		clearMemberLocked(mc)
		mc.ConsecutiveFailures, mc.ConsecutiveEjections, mc.BackoffStreak = 0, 0, 0
		mc.LastErrorHint = ""
		m.emitLocked(nil, mc, nil)
	}
}

// clearMemberLocked 让一个成员回到在架状态：结束下架、恢复期与退避，清零需人工处理的标记。调用方持有锁。
func clearMemberLocked(mc *member) {
	mc.AutoState = model.AutoServing
	mc.EjectReason = ""
	mc.EjectedAt, mc.RecoverAt, mc.BackoffUntil = nil, nil, nil
	mc.InRecovery, mc.RecoverySuccesses, mc.probeReady = false, 0, false
	mc.NeedsManual = false
	mc.quotaTrialAt = 0
}

// cooldownMSLocked 计算成员因故障下架的冷却时长：基准 × 2^(连续下架次数-1)，上限 cooldownMax，再加随机抖动。
// 例外：该成员所属的 token group 中已没有任何其他在架成员时固定为基准时长（规格 FR-017）。调用方持有锁。
func (m *Manager) cooldownMSLocked(upstreamID int64, modelName string, ejections int) int64 {
	h := m.snap().Settings.Health
	if !m.hasServingMateLocked(upstreamID, modelName) {
		return h.CooldownBaseMS
	}
	cd := h.CooldownBaseMS
	for i := 1; i < ejections && cd < h.CooldownMaxMS; i++ {
		cd *= 2
	}
	if cd > h.CooldownMaxMS {
		cd = h.CooldownMaxMS
	}
	if h.CooldownJitterMS > 0 {
		cd += rand.Int64N(h.CooldownJitterMS)
	}
	return cd
}

// hasServingMateLocked 报告与某个成员同组的其他成员里是否还有在架的（同一上游的另一个模型在架也算）。调用方持有锁。
func (m *Manager) hasServingMateLocked(upstreamID int64, modelName string) bool {
	now := m.clock.Now()
	for _, g := range m.snap().Groups {
		contains := false
		for _, mem := range g.Members {
			if mem.UpstreamID == upstreamID && mem.UpstreamModel == modelName {
				contains = true
				break
			}
		}
		if !contains {
			continue
		}
		for _, mem := range g.Members {
			if mem.UpstreamID == upstreamID && mem.UpstreamModel == modelName {
				continue
			}
			if m.memberServingLocked(mem.UpstreamID, mem.UpstreamModel, now) {
				return true
			}
		}
	}
	return false
}

// memberServingLocked 报告某个成员此刻是否在架、可以承接调用，顺带推进它到期的迁移。调用方持有锁。
func (m *Manager) memberServingLocked(upstreamID int64, modelName string, now int64) bool {
	u := m.states[upstreamID]
	if u == nil {
		return false
	}
	m.refreshUpstreamLocked(u, now)
	if u.PinnedOff || u.AutoState == model.AutoEjected {
		return false
	}
	mc := u.memberLocked(modelName)
	m.refreshMemberLocked(u, mc, now)
	return mc.AutoState != model.AutoEjected && mc.BackoffUntil == nil
}
