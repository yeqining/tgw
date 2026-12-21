// Package health 维护每个上游及其每个模型的健康状态，实现 data-model.md 第 3 节的状态迁移。
// 状态分两层：上游级（人工下架、凭据失效、阈值达到上限、最近请求结果）与成员级——「上游 + 模型」的
// 故障、限流退避、配额耗尽、模型不存在与恢复期。2026-12-21 之前只有上游级，同一上游的模型同进同出。
// 状态主要在内存里；每次迁移后落盘快照（upstream_runtime、member_runtime），进程重启时据此恢复。
package health

import (
	"context"
	"sync"

	"tgw/internal/model"
)

// Persistence 保存运行状态快照。
type Persistence interface {
	SaveRuntime(ctx context.Context, r *model.UpstreamRuntime) error
	SaveMemberRuntime(ctx context.Context, r *model.MemberRuntime) error
}

// Change 是一次对外的状态变化：变化后的运行状态（上游级或成员级），或需要落库的事件。
// Runtime 与 Member 可以同时出现，Event 与它们也可以同时出现；三者不会全为空。
type Change struct {
	Runtime *model.UpstreamRuntime
	Member  *model.MemberRuntime
	Event   *model.Event
}

// Manager 管理全部上游的运行状态。所有方法都可并发调用。
type Manager struct {
	mu        sync.Mutex
	clock     model.Clock
	snap      func() *model.Snapshot
	persist   Persistence
	notify    func([]Change)
	states    map[int64]*upstream
	pendingRt []*model.UpstreamRuntime
	pendingMc []*model.MemberRuntime
	pendingEv []*model.Event
	// queue 把状态变化的副作用（落盘、通知）交给单个后台协程按顺序执行，
	// 使转发路径上的状态迁移本身不必等待写库。
	queue  chan batch
	closed bool
}

// batch 是一批待交付的变化；drained 非空时表示这是 Drain 的标记。
type batch struct {
	runtimes []*model.UpstreamRuntime
	members  []*model.MemberRuntime
	events   []*model.Event
	drained  chan struct{}
}

// upstream 是一个上游的运行状态：上游级的一份，加上它的每个模型各一份。
type upstream struct {
	model.UpstreamRuntime
	members map[string]*member
}

// member 是「上游 + 模型」的运行状态，在持久化的快照之外带两个只在内存里的标记。
type member struct {
	model.MemberRuntime
	// probeReady 表示「故障冷却已结束、等待试探」这件事已经通知过，避免每次选路都重复落盘。
	probeReady bool
	// quotaTrialAt 是因配额耗尽下架期间下一次放行试探的时刻（Unix 毫秒）；0 表示可以立即试探。
	// 只在内存里：下架时从下架时刻起算，试探失败后重新计时，进程重启后视为可以立即试探。
	quotaTrialAt int64
}

// New 创建 Manager。snap 返回当前配置快照，用来查上游的模型列表、token group 的成员关系与全局默认值。
func New(clock model.Clock, snap func() *model.Snapshot, persist Persistence) *Manager {
	m := &Manager{clock: clock, snap: snap, persist: persist, states: map[int64]*upstream{},
		queue: make(chan batch, 1024)}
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
	m.queue <- batch{drained: done}
	m.mu.Unlock()
	<-done
}

func (m *Manager) worker() {
	for b := range m.queue {
		m.deliver(b.runtimes, b.members, b.events)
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

// Load 在启动时用数据库里的快照恢复状态：先上游级，再成员级。
func (m *Manager) Load(states map[int64]*model.UpstreamRuntime, members []*model.MemberRuntime) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, r := range states {
		m.states[id] = &upstream{UpstreamRuntime: *r, members: map[string]*member{}}
	}
	for _, r := range members {
		u := m.states[r.UpstreamID]
		if u == nil {
			// 上游级没有快照（从未落盘过）时也要能恢复成员状态。
			u = &upstream{UpstreamRuntime: model.UpstreamRuntime{UpstreamID: r.UpstreamID, AutoState: model.AutoServing},
				members: map[string]*member{}}
			m.states[r.UpstreamID] = u
		}
		u.members[r.Model] = &member{MemberRuntime: *r}
	}
}

// Sync 在配置变化后调用：为新上游建立状态，丢弃已删除上游的状态与模型列表里已经没有的模型的状态。
func (m *Manager) Sync() {
	m.mu.Lock()
	defer m.mu.Unlock()
	snap := m.snap()
	for id, up := range snap.Upstreams {
		u := m.states[id]
		if u == nil {
			m.states[id] = &upstream{UpstreamRuntime: model.UpstreamRuntime{UpstreamID: id, AutoState: model.AutoServing},
				members: map[string]*member{}}
			continue
		}
		for name := range u.members {
			if !up.HasModel(name) {
				delete(u.members, name)
			}
		}
	}
	for id := range m.states {
		if _, ok := snap.Upstreams[id]; !ok {
			delete(m.states, id)
		}
	}
}

// Get 返回某个上游上游级运行状态的副本。它不推进到期的迁移：看板展示用 Status，选路用 Selectable。
func (m *Manager) Get(id int64) *model.UpstreamRuntime {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.states[id]
	if u == nil {
		return nil
	}
	cp := u.UpstreamRuntime
	return &cp
}

// Member 返回某个成员运行状态的副本；该模型还没有任何状态时返回 nil（即在架的默认状态）。不推进到期的迁移。
func (m *Manager) Member(id int64, modelName string) *model.MemberRuntime {
	m.mu.Lock()
	defer m.mu.Unlock()
	mc := m.states[id].memberOrNil(modelName)
	if mc == nil {
		return nil
	}
	cp := mc.MemberRuntime
	return &cp
}

// memberOrNil 返回上游某个模型的状态，没有时返回 nil。调用方持有锁。
func (u *upstream) memberOrNil(modelName string) *member {
	if u == nil {
		return nil
	}
	return u.members[modelName]
}

// memberLocked 返回上游某个模型的状态，没有就建一份在架的默认状态。调用方持有锁。
func (u *upstream) memberLocked(modelName string) *member {
	mc := u.members[modelName]
	if mc == nil {
		mc = &member{MemberRuntime: model.MemberRuntime{UpstreamID: u.UpstreamID, Model: modelName,
			AutoState: model.AutoServing}}
		u.members[modelName] = mc
	}
	return mc
}

// emitLocked 登记一份变化后的快照或一条事件，等待交付。调用方持有锁；参数可以为 nil。
func (m *Manager) emitLocked(u *upstream, mc *member, ev *model.Event) {
	if u != nil {
		cp := u.UpstreamRuntime
		m.pendingRt = append(m.pendingRt, &cp)
	}
	if mc != nil {
		cp := mc.MemberRuntime
		m.pendingMc = append(m.pendingMc, &cp)
	}
	if ev != nil {
		m.pendingEv = append(m.pendingEv, ev)
	}
}

// flush 把积累的变化交给后台协程：同一上游、同一成员各只保留最新的一份。调用方不得持有锁。
func (m *Manager) flush() {
	m.mu.Lock()
	rt, mc, ev := m.pendingRt, m.pendingMc, m.pendingEv
	m.pendingRt, m.pendingMc, m.pendingEv = nil, nil, nil
	closed := m.closed
	m.mu.Unlock()
	if closed || (len(rt) == 0 && len(mc) == 0 && len(ev) == 0) {
		return
	}
	latestRt := map[int64]*model.UpstreamRuntime{}
	for _, r := range rt {
		latestRt[r.UpstreamID] = r
	}
	keptRt := make([]*model.UpstreamRuntime, 0, len(latestRt))
	for _, r := range rt {
		if latestRt[r.UpstreamID] == r {
			keptRt = append(keptRt, r)
		}
	}
	latestMc := map[memberKey]*model.MemberRuntime{}
	for _, r := range mc {
		latestMc[memberKey{r.UpstreamID, r.Model}] = r
	}
	keptMc := make([]*model.MemberRuntime, 0, len(latestMc))
	for _, r := range mc {
		if latestMc[memberKey{r.UpstreamID, r.Model}] == r {
			keptMc = append(keptMc, r)
		}
	}
	m.queue <- batch{runtimes: keptRt, members: keptMc, events: ev}
}

type memberKey struct {
	upstreamID int64
	model      string
}

// deliver 落盘并通知；只在后台协程里执行，所以变化按发生顺序交付。
func (m *Manager) deliver(runtimes []*model.UpstreamRuntime, members []*model.MemberRuntime, events []*model.Event) {
	if len(runtimes) == 0 && len(members) == 0 && len(events) == 0 {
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
			m.persist.SaveRuntime(ctx, cloneRuntime(r))
		}
		for _, r := range members {
			m.persist.SaveMemberRuntime(ctx, cloneMember(r))
		}
	}
	if notify != nil {
		changes := make([]Change, 0, len(runtimes)+len(members)+len(events))
		for _, r := range runtimes {
			changes = append(changes, Change{Runtime: r})
		}
		for _, r := range members {
			changes = append(changes, Change{Member: r})
		}
		for _, e := range events {
			changes = append(changes, Change{Event: e})
		}
		notify(changes)
	}
}
