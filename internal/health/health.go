// Package health 维护每个上游的健康状态，实现 data-model.md 第 3 节的状态迁移。
// 状态主要在内存里；每次迁移后落盘一份快照（upstream_runtime），进程重启时据此恢复。
package health

import (
	"context"
	"math/rand/v2"
	"sync"

	"tgw/internal/model"
	"tgw/internal/signals"
)

// Persistence 保存运行状态快照。
type Persistence interface {
	SaveRuntime(ctx context.Context, r *model.UpstreamRuntime) error
}

// Change 是一次对外的状态变化：变化后的运行状态，或需要落库的事件（两者必有一个为 nil）。
type Change struct {
	Runtime *model.UpstreamRuntime
	Event   *model.Event
}

// Manager 管理全部上游的运行状态。所有方法都可并发调用。
type Manager struct {
	mu        sync.Mutex
	clock     model.Clock
	snap      func() *model.Snapshot
	persist   Persistence
	notify    func([]Change)
	states    map[int64]*runtime
	pendingRt []*model.UpstreamRuntime
	pendingEv []*model.Event
	// queue 把状态变化的副作用（落盘、通知）交给单个后台协程按顺序执行，
	// 使转发路径上的状态迁移本身不必等待写库。
	queue  chan batch
	closed bool
}

// batch 是一批待交付的变化；drained 非空时表示这是 Drain 的标记。
type batch struct {
	runtimes []*model.UpstreamRuntime
	events   []*model.Event
	drained  chan struct{}
}

// runtime 在持久化的运行状态之外，带一个只在内存里的标记：
// probeReady 表示「冷却已结束、等待试探」这件事已经通知过，避免每次选路都重复落盘。
type runtime struct {
	model.UpstreamRuntime
	probeReady bool
}

// New 创建 Manager。snap 返回当前配置快照，用来查 token group 的成员关系与全局默认值。
func New(clock model.Clock, snap func() *model.Snapshot, persist Persistence) *Manager {
	m := &Manager{clock: clock, snap: snap, persist: persist, states: map[int64]*runtime{}, queue: make(chan batch, 1024)}
	go m.worker()
	return m
}

// Close 停止后台协程；调用前应先 Drain。
func (m *Manager) Close() {
	m.mu.Lock()
	if !m.closed {
		m.closed = true
		close(m.queue)
	}
	m.mu.Unlock()
}

// Drain 等待已积累的变化全部落盘并通知完毕。
func (m *Manager) Drain() {
	done := make(chan struct{})
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		close(done)
		<-done
		return
	}
	m.queue <- batch{runtimes: nil, events: nil, drained: done}
	m.mu.Unlock()
	<-done
}

func (m *Manager) worker() {
	for b := range m.queue {
		m.deliver(b.runtimes, b.events)
		if b.drained != nil {
			close(b.drained)
		}
	}
}

// SetNotifier 设置状态变化回调；回调在锁外执行，不阻塞转发路径。
func (m *Manager) SetNotifier(fn func([]Change)) {
	m.mu.Lock()
	m.notify = fn
	m.mu.Unlock()
}

// Load 在启动时用数据库里的快照恢复状态。
func (m *Manager) Load(states map[int64]*model.UpstreamRuntime) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, r := range states {
		m.states[id] = &runtime{UpstreamRuntime: *r}
	}
}

// Sync 在配置变化后调用：为新上游建立状态，丢弃已删除上游的状态。
func (m *Manager) Sync() {
	m.mu.Lock()
	defer m.mu.Unlock()
	snap := m.snap()
	for id := range snap.Upstreams {
		if _, ok := m.states[id]; !ok {
			m.states[id] = &runtime{UpstreamRuntime: model.UpstreamRuntime{UpstreamID: id, AutoState: model.AutoServing}}
		}
	}
	for id := range m.states {
		if _, ok := snap.Upstreams[id]; !ok {
			delete(m.states, id)
		}
	}
}

// Get 返回某个上游运行状态的副本。
func (m *Manager) Get(id int64) *model.UpstreamRuntime {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.states[id]
	if r == nil {
		return nil
	}
	cp := r.UpstreamRuntime
	return &cp
}

// All 返回全部运行状态的副本。
func (m *Manager) All() map[int64]*model.UpstreamRuntime {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[int64]*model.UpstreamRuntime, len(m.states))
	for id, r := range m.states {
		cp := r.UpstreamRuntime
		out[id] = &cp
	}
	return out
}

// refreshLocked 处理「时间到了」的迁移：限流退避结束、配额或阈值下架到期、故障冷却结束。
// 调用方持有锁。发生变化时返回变化后的副本，以及需要落库的事件。
func (m *Manager) refreshLocked(r *runtime, now int64) (*model.UpstreamRuntime, *model.Event) {
	if r.BackoffUntil != nil && now >= *r.BackoffUntil {
		r.BackoffUntil = nil
		cp := r.UpstreamRuntime
		return &cp, nil
	}
	if r.AutoState != model.AutoEjected || r.NeedsManual || r.RecoverAt == nil || now < *r.RecoverAt {
		return nil, nil
	}
	switch r.EjectReason {
	case model.ReasonQuota, model.ReasonThreshold:
		// 到期直接上架，不经试探（规格 FR-020、FR-033）。
		m.clearEjectLocked(r)
		cp := r.UpstreamRuntime
		return &cp, m.eventLocked(model.EventUpstreamRelisted, r, "窗口已重置", "auto")
	case model.ReasonFailure:
		// 冷却结束：保持下架，等待一次试探（规格 FR-018）。只通知一次。
		if r.probeReady {
			return nil, nil
		}
		r.probeReady = true
		cp := r.UpstreamRuntime
		return &cp, nil
	}
	return nil, nil
}

// Selectable 报告某上游此刻能否承接新调用，以及它的流量份额（恢复期为降低的份额）。
// trial 为真表示这次调用是对「冷却结束的成员」的试探。
func (m *Manager) Selectable(id int64) (ok bool, share float64, trial bool) {
	m.mu.Lock()
	r := m.states[id]
	if r == nil {
		m.mu.Unlock()
		return false, 0, false
	}
	now := m.clock.Now()
	dirty, ev := m.refreshLocked(r, now)
	m.emitLocked(dirty, ev)
	pending := len(m.pendingRt)+len(m.pendingEv) > 0
	if r.PinnedOff || r.BackoffUntil != nil {
		m.mu.Unlock()
		if pending {
			m.flush()
		}
		return false, 0, false
	}
	switch r.AutoState {
	case model.AutoEjected:
		// 需人工处理的不自动恢复；冷却未结束的不可选。冷却结束时 refreshLocked 已为故障原因
		// 打好「等待试探」的标记，这里走到下面就是一次试探。
		if r.NeedsManual || r.RecoverAt == nil || now < *r.RecoverAt {
			m.mu.Unlock()
			if pending {
				m.flush()
			}
			return false, 0, false
		}
		m.mu.Unlock()
		if pending {
			m.flush()
		}
		return true, 1, true
	default:
		share := 1.0
		if r.InRecovery {
			share = float64(m.snap().Settings.Health.RecoverySharePercent) / 100
		}
		m.mu.Unlock()
		if pending {
			m.flush()
		}
		return true, share, false
	}
}

// Observe 记录一次尝试的结果并迁移状态。
func (m *Manager) Observe(id int64, res signals.Result) {
	m.mu.Lock()
	r := m.states[id]
	if r == nil {
		m.mu.Unlock()
		return
	}
	now := m.clock.Now()
	dirty, ev := m.refreshLocked(r, now)
	m.emitLocked(dirty, ev)
	switch res.Kind {
	case signals.KindSuccess:
		m.onSuccessLocked(r, now)
	case signals.KindFailure:
		m.onFailureLocked(r, now, res.Hint)
	case signals.KindRateLimited:
		m.onRateLimitedLocked(r, now, res)
	case signals.KindQuotaExhausted:
		m.ejectLocked(r, now, model.ReasonQuota, res.ResetAt, res.CooldownMS, res.Hint)
	case signals.KindCredentialInvalid:
		m.ejectLocked(r, now, model.ReasonCredential, nil, nil, res.Hint)
	case signals.KindModelNotFound:
		m.ejectLocked(r, now, model.ReasonModelMissing, nil, nil, res.Hint)
	default:
		// 调用方请求错误与调用方断开不改变上游状态。
	}
	m.recordRequestLocked(r, now, res)
	cp := r.UpstreamRuntime
	m.emitLocked(&cp, nil)
	m.mu.Unlock()
	m.flush()
}

// recordRequestLocked 记录「最近请求结果」（规格 FR-062）：真实调用与主动探测共用。
// 调用方请求错误与调用方断开不是上游的证据，不覆盖上一条记录。
func (m *Manager) recordRequestLocked(r *runtime, now int64, res signals.Result) {
	switch res.Kind {
	case signals.KindCallerError, signals.KindCancelled:
		return
	}
	at, ok := now, res.Kind == signals.KindSuccess
	r.LastRequestAt, r.LastRequestOK, r.LastRequestOutcome = &at, &ok, res.Kind.AttemptOutcome()
}

// onSuccessLocked 处理一次成功：清零失败计数，完成或推进恢复期（规格 FR-016、FR-018、FR-019）。
func (m *Manager) onSuccessLocked(r *runtime, now int64) {
	r.ConsecutiveFailures = 0
	r.BackoffUntil, r.BackoffStreak = nil, 0
	r.LastErrorHint = ""
	if r.PinnedOff {
		return
	}
	if r.AutoState == model.AutoEjected && r.EjectReason == model.ReasonFailure && !r.NeedsManual {
		// 冷却结束后的试探成功：上架并进入恢复期。
		r.AutoState = model.AutoServing
		r.InRecovery = true
		r.RecoverySuccesses = 1
		r.EjectedAt, r.RecoverAt, r.probeReady = nil, nil, false
		r.EjectReason = ""
		m.emitLocked(nil, m.eventLocked(model.EventUpstreamRelisted, r, "试探成功", "auto"))
		return
	}
	if r.InRecovery {
		r.RecoverySuccesses++
		if r.RecoverySuccesses >= m.snap().Settings.Health.RecoverySuccessesRequired {
			r.InRecovery = false
			r.ConsecutiveEjections = 0
		}
	}
}

// onFailureLocked 处理一次失败信号。
func (m *Manager) onFailureLocked(r *runtime, now int64, hint string) {
	if hint != "" {
		r.LastErrorHint = hint
	}
	if r.PinnedOff {
		return
	}
	if r.AutoState == model.AutoEjected {
		// 已经下架：只有「冷却结束后的试探失败」才继续加码，迟到的失败不重复计数。
		if r.EjectReason == model.ReasonFailure && r.RecoverAt != nil && now >= *r.RecoverAt {
			m.ejectLocked(r, now, model.ReasonFailure, nil, nil, hint)
		}
		return
	}
	r.ConsecutiveFailures++
	// 恢复期内再次失败直接下架，不需要连续 3 次（规格 FR-018）。
	if r.InRecovery || r.ConsecutiveFailures >= m.snap().Settings.Health.FailureThreshold {
		m.ejectLocked(r, now, model.ReasonFailure, nil, nil, hint)
	}
}

// onRateLimitedLocked 处理瞬时限流：退避、不计失败；连续多次才按故障下架（规格 FR-019）。
func (m *Manager) onRateLimitedLocked(r *runtime, now int64, res signals.Result) {
	if r.PinnedOff || r.AutoState == model.AutoEjected {
		return
	}
	ms := res.RetryAfter.Milliseconds()
	if ms <= 0 {
		ms = m.snap().Settings.Health.BackoffDefaultMS
	}
	until := now + ms
	r.BackoffUntil = &until
	r.BackoffStreak++
	if res.Hint != "" {
		r.LastErrorHint = res.Hint
	}
	if r.BackoffStreak >= m.snap().Settings.Health.BackoffStreakToEject {
		r.BackoffStreak = 0
		r.BackoffUntil = nil
		m.ejectLocked(r, now, model.ReasonFailure, nil, nil, "连续多次被限流")
	}
}

// EjectForThreshold 由阈值引擎调用：上游的阈值达到上限，下架到窗口重置时刻（规格 FR-033）。
func (m *Manager) EjectForThreshold(id int64, resetAt int64) {
	m.apply(id, func(r *runtime, now int64) {
		m.ejectLocked(r, now, model.ReasonThreshold, &resetAt, nil, "阈值达到上限")
	})
}

// RelistIfReason 在下架原因匹配时解除下架；阈值被删除或窗口被重置时调用。
func (m *Manager) RelistIfReason(id int64, reason model.EjectReason) {
	m.apply(id, func(r *runtime, now int64) {
		if r.AutoState != model.AutoEjected || r.EjectReason != reason {
			return
		}
		m.clearEjectLocked(r)
		m.emitLocked(nil, m.eventLocked(model.EventUpstreamRelisted, r, "下架原因已解除", "auto"))
	})
}

// Pin 人工下架或上架。人工下架与健康状态正交；人工上架时重置自动状态（规格 FR-022）。
func (m *Manager) Pin(id int64, pinned bool) {
	m.apply(id, func(r *runtime, now int64) {
		r.PinnedOff = pinned
		typ, reason := model.EventUpstreamPinnedOn, "人工上架"
		if pinned {
			typ, reason = model.EventUpstreamPinnedOff, "人工下架"
		} else {
			m.clearEjectLocked(r)
		}
		m.emitLocked(nil, m.eventLocked(typ, r, reason, "user"))
	})
}

// Relist 解除「需人工处理」并上架；使用者更新凭据或模型列表后也调用它。
func (m *Manager) Relist(id int64, reason string) {
	m.apply(id, func(r *runtime, now int64) {
		if r.PinnedOff {
			return
		}
		wasDown := r.AutoState == model.AutoEjected
		m.clearEjectLocked(r)
		if wasDown {
			m.emitLocked(nil, m.eventLocked(model.EventUpstreamRelisted, r, reason, "user"))
		}
	})
}

// RecordProbe 记录一次探测的结果。探测与真实流量走同一套归类：
// 成功可以让冷却结束的成员上架；故障、瞬时限流、配额耗尽、凭据失效各自按对应规则处理；
// 人工下架的成员只更新最近请求结果，状态不变（规格 FR-022、FR-025、FR-062）。
func (m *Manager) RecordProbe(id int64, res signals.Result) {
	m.apply(id, func(r *runtime, now int64) {
		m.recordRequestLocked(r, now, res)
		if r.PinnedOff {
			return
		}
		switch res.Kind {
		case signals.KindSuccess:
			m.onSuccessLocked(r, now)
		case signals.KindRateLimited:
			m.onRateLimitedLocked(r, now, res)
		case signals.KindQuotaExhausted:
			m.ejectLocked(r, now, model.ReasonQuota, res.ResetAt, res.CooldownMS, res.Hint)
		case signals.KindCredentialInvalid:
			m.ejectLocked(r, now, model.ReasonCredential, nil, nil, res.Hint)
		case signals.KindModelNotFound:
			m.ejectLocked(r, now, model.ReasonModelMissing, nil, nil, res.Hint)
		case signals.KindCallerError, signals.KindCancelled:
			// 调用方请求错误与取消不改变上游状态。
		default:
			m.onFailureLocked(r, now, res.Hint)
		}
	})
}

// apply 在锁内对某个上游执行一次变更，随后在锁外交付变化。
func (m *Manager) apply(id int64, fn func(r *runtime, now int64)) {
	m.mu.Lock()
	r := m.states[id]
	if r == nil {
		m.mu.Unlock()
		return
	}
	now := m.clock.Now()
	if dirty, ev := m.refreshLocked(r, now); dirty != nil {
		m.emitLocked(dirty, ev)
	}
	fn(r, now)
	cp := r.UpstreamRuntime
	m.emitLocked(&cp, nil)
	m.mu.Unlock()
	m.flush()
}

// ejectLocked 是统一的下架入口。resetAt 是上游或阈值给出的恢复时刻，cooldownMS 是自定义规则的时长。
func (m *Manager) ejectLocked(r *runtime, now int64, reason model.EjectReason,
	resetAt, cooldownMS *int64, hint string) {
	if r.PinnedOff {
		return
	}
	if r.NeedsManual && reason != model.ReasonCredential && reason != model.ReasonModelMissing {
		// 需人工处理的成员不被其他原因改写下架原因。
		return
	}
	r.AutoState = model.AutoEjected
	r.EjectReason = reason
	r.EjectedAt = &now
	r.InRecovery, r.RecoverySuccesses, r.probeReady = false, 0, false
	r.BackoffUntil, r.BackoffStreak = nil, 0
	if hint != "" {
		r.LastErrorHint = hint
	}
	r.NeedsManual = reason == model.ReasonCredential || reason == model.ReasonModelMissing
	switch {
	case r.NeedsManual:
		r.RecoverAt = nil
	case resetAt != nil && (reason == model.ReasonThreshold || reason == model.ReasonQuota):
		r.RecoverAt = resetAt
	case cooldownMS != nil && reason == model.ReasonQuota:
		at := now + *cooldownMS
		r.RecoverAt = &at
	default:
		// 故障，或上游没有给出重置时间的配额耗尽：按冷却规则恢复。
		r.ConsecutiveEjections++
		if r.ConsecutiveEjections > 30 {
			r.ConsecutiveEjections = 30
		}
		at := now + m.cooldownMSLocked(r)
		r.RecoverAt = &at
	}
	m.emitLocked(nil, m.eventLocked(model.EventUpstreamEjected, r, string(reason), "auto"))
}

// cooldownMSLocked 计算故障下架的冷却时长：基准 × 2^(连续下架次数-1)，上限 cooldownMax，再加随机抖动。
// 例外：该上游所属的 token group 中已没有任何在架成员时固定为基准时长（规格 FR-017）。
func (m *Manager) cooldownMSLocked(r *runtime) int64 {
	h := m.snap().Settings.Health
	if !m.hasServingMateLocked(r.UpstreamID) {
		return h.CooldownBaseMS
	}
	cd := h.CooldownBaseMS
	for i := 1; i < r.ConsecutiveEjections && cd < h.CooldownMaxMS; i++ {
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

// hasServingMateLocked 报告与某上游同组的其他成员里是否还有在架的。
func (m *Manager) hasServingMateLocked(upstreamID int64) bool {
	now := m.clock.Now()
	for _, g := range m.snap().Groups {
		contains := false
		for _, mem := range g.Members {
			if mem.UpstreamID == upstreamID {
				contains = true
				break
			}
		}
		if !contains {
			continue
		}
		for _, mem := range g.Members {
			o := m.states[mem.UpstreamID]
			if mem.UpstreamID == upstreamID || o == nil {
				continue
			}
			m.refreshLocked(o, now)
			if o.PinnedOff || o.AutoState == model.AutoEjected || o.BackoffUntil != nil {
				continue
			}
			return true
		}
	}
	return false
}

// clearEjectLocked 回到在架状态并清零各计数。
func (m *Manager) clearEjectLocked(r *runtime) {
	r.AutoState = model.AutoServing
	r.EjectReason = ""
	r.EjectedAt, r.RecoverAt = nil, nil
	r.InRecovery, r.RecoverySuccesses, r.probeReady = false, 0, false
	r.NeedsManual = false
	r.ConsecutiveFailures, r.ConsecutiveEjections = 0, 0
	r.BackoffUntil, r.BackoffStreak = nil, 0
}

// eventLocked 构造一条关于某个上游的事件。
func (m *Manager) eventLocked(typ model.EventType, r *runtime, reason, source string) *model.Event {
	name := ""
	if u := m.snap().Upstreams[r.UpstreamID]; u != nil {
		name = u.Name
	}
	return &model.Event{At: m.clock.Now(), Type: typ, ObjectType: "upstream", ObjectID: r.UpstreamID,
		ObjectName: name, Reason: reason, Source: source}
}

func (m *Manager) emitLocked(dirty *model.UpstreamRuntime, ev *model.Event) {
	if dirty != nil {
		m.pendingRt = append(m.pendingRt, dirty)
	}
	if ev != nil {
		m.pendingEv = append(m.pendingEv, ev)
	}
}

// flush 把积累的变化交给后台协程：同一上游只保留最新的一份。调用方不得持有锁。
func (m *Manager) flush() {
	m.mu.Lock()
	rt, ev := m.pendingRt, m.pendingEv
	m.pendingRt, m.pendingEv = nil, nil
	closed := m.closed
	m.mu.Unlock()
	if closed || (len(rt) == 0 && len(ev) == 0) {
		return
	}
	latest := map[int64]*model.UpstreamRuntime{}
	for _, r := range rt {
		latest[r.UpstreamID] = r
	}
	kept := make([]*model.UpstreamRuntime, 0, len(latest))
	for _, r := range rt {
		if latest[r.UpstreamID] == r {
			kept = append(kept, r)
		}
	}
	m.queue <- batch{runtimes: kept, events: ev}
}

// deliver 落盘并通知；只在后台协程里执行，所以变化按发生顺序交付。
func (m *Manager) deliver(runtimes []*model.UpstreamRuntime, events []*model.Event) {
	if len(runtimes) == 0 && len(events) == 0 {
		return
	}
	notify := func() func([]Change) {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.notify
	}()
	if m.persist != nil {
		ctx := context.Background()
		for _, r := range runtimes {
			m.persist.SaveRuntime(ctx, cloneRuntime(r, r.UpstreamID))
		}
	}
	if notify != nil {
		changes := make([]Change, 0, len(runtimes)+len(events))
		for _, r := range runtimes {
			changes = append(changes, Change{Runtime: r})
		}
		for _, e := range events {
			changes = append(changes, Change{Event: e})
		}
		notify(changes)
	}
}

// cloneRuntime 复制一份运行状态；指针字段一并复制，避免回调方改到内部状态。
func cloneRuntime(src *model.UpstreamRuntime, id int64) *model.UpstreamRuntime {
	cp := *src
	cp.UpstreamID = id
	for _, p := range []**int64{&cp.EjectedAt, &cp.RecoverAt, &cp.BackoffUntil, &cp.LastRequestAt} {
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
