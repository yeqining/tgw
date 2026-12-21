package health

import (
	"context"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/internal/signals"
)

type fixture struct {
	t       *testing.T
	clock   *model.Fake
	snap    *model.Snapshot
	m       *Manager
	saved   map[int64]*model.UpstreamRuntime
	members map[memberKey]*model.MemberRuntime
	changes []Change
}

// newFixture 建四个上游：A、B 各有两个模型 m1、m2，在 token group 里互为同组成员；C 的两个模型同在一个组里；
// D 只有一个模型 m1，是孤立的。
func newFixture(t *testing.T) *fixture {
	t.Helper()
	clock := model.NewFake(time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC))
	f := &fixture{t: t, clock: clock, saved: map[int64]*model.UpstreamRuntime{}, members: map[memberKey]*model.MemberRuntime{}}
	f.snap = model.NewSnapshot(1,
		[]*model.Upstream{{ID: 1, Name: "A", Models: []string{"m1", "m2"}}, {ID: 2, Name: "B", Models: []string{"m1", "m2"}},
			{ID: 3, Name: "C", Models: []string{"m1", "m2"}}, {ID: 4, Name: "D", Models: []string{"m1"}}},
		[]*model.TokenGroup{
			{ID: 10, ModelName: "g", Members: []model.GroupMember{
				{UpstreamID: 1, UpstreamModel: "m1", Weight: 1}, {UpstreamID: 2, UpstreamModel: "m1", Weight: 1}}},
			{ID: 11, ModelName: "h", Members: []model.GroupMember{
				{UpstreamID: 1, UpstreamModel: "m2", Weight: 1}, {UpstreamID: 2, UpstreamModel: "m2", Weight: 1}}},
			{ID: 12, ModelName: "i", Members: []model.GroupMember{
				{UpstreamID: 3, UpstreamModel: "m1", Weight: 1}, {UpstreamID: 3, UpstreamModel: "m2", Weight: 1}}}},
		nil, nil, model.DefaultSettings())
	f.m = New(clock, func() *model.Snapshot { return f.snap }, saverFunc(f.save))
	f.m.SetNotifier(func(cs []Change) { f.changes = append(f.changes, cs...) })
	f.m.Sync()
	t.Cleanup(func() { f.m.Drain(); f.m.Close() })
	return f
}

// saverFunc 把两类快照交给同一个函数：mc 为 nil 表示这是上游级的快照。
type saverFunc func(ctx context.Context, r *model.UpstreamRuntime, mc *model.MemberRuntime) error

func (fn saverFunc) SaveRuntime(ctx context.Context, r *model.UpstreamRuntime) error {
	return fn(ctx, r, nil)
}

func (fn saverFunc) SaveMemberRuntime(ctx context.Context, r *model.MemberRuntime) error {
	return fn(ctx, nil, r)
}

func (f *fixture) save(_ context.Context, r *model.UpstreamRuntime, mc *model.MemberRuntime) error {
	if r != nil {
		f.saved[r.UpstreamID] = r
	}
	if mc != nil {
		f.members[memberKey{mc.UpstreamID, mc.Model}] = mc
	}
	return nil
}

// mem 返回某个成员的状态；该模型还没有任何状态时是一份在架的默认状态。
func (f *fixture) mem(id int64, name string) *model.MemberRuntime {
	r := f.m.Member(id, name)
	if r == nil {
		r = &model.MemberRuntime{UpstreamID: id, Model: name, AutoState: model.AutoServing}
	}
	return r
}

func (f *fixture) fail(id int64, name string, n int) {
	for i := 0; i < n; i++ {
		f.m.Observe(id, name, signals.Result{Kind: signals.KindFailure, Hint: "500"})
	}
}

func (f *fixture) ok(id int64, name string, n int) {
	for i := 0; i < n; i++ {
		f.m.Observe(id, name, signals.Result{Kind: signals.KindSuccess})
	}
}

func (f *fixture) selectable(id int64, name string) bool {
	ok, _, _ := f.m.Selectable(id, name)
	return ok
}

// events 等待异步交付后返回某一类型的事件。
func (f *fixture) events(typ model.EventType) []*model.Event {
	f.t.Helper()
	f.m.Drain()
	var out []*model.Event
	for _, c := range f.changes {
		if c.Event != nil && c.Event.Type == typ {
			out = append(out, c.Event)
		}
	}
	return out
}

func ms(at *int64) int64 {
	if at == nil {
		return -1
	}
	return *at
}

// 每个 <30 秒 + [0,5 秒) 抖动> 的冷却时长都应落在这个区间里。
func (f *fixture) assertCooldown(id int64, name string, wantBase int64) {
	f.t.Helper()
	r := f.mem(id, name)
	if r.RecoverAt == nil {
		f.t.Fatalf("成员 %d/%s 没有恢复时刻：%+v", id, name, r)
	}
	got := *r.RecoverAt - f.clock.Now()
	if got < wantBase || got >= wantBase+5_000 {
		f.t.Errorf("成员 %d/%s 的冷却时长是 %d 毫秒，想要 [%d, %d)", id, name, got, wantBase, wantBase+5_000)
	}
}

func TestEjectAfterConsecutiveFailures(t *testing.T) {
	f := newFixture(t)
	f.fail(1, "m1", 2)
	if r := f.mem(1, "m1"); r.AutoState != model.AutoServing || r.ConsecutiveFailures != 2 {
		t.Fatalf("两次失败不应下架：%+v", r)
	}
	// 中途成功会清零连续失败。
	f.ok(1, "m1", 1)
	f.fail(1, "m1", 2)
	if f.mem(1, "m1").AutoState != model.AutoServing {
		t.Fatalf("成功之后应重新计数：%+v", f.mem(1, "m1"))
	}
	f.fail(1, "m1", 1)
	r := f.mem(1, "m1")
	if r.AutoState != model.AutoEjected || r.EjectReason != model.ReasonFailure || r.ConsecutiveEjections != 1 || r.NeedsManual {
		t.Errorf("三次连续失败后应因故障下架：%+v", r)
	}
	f.assertCooldown(1, "m1", 30_000)
	if r.EjectedAt == nil || *r.EjectedAt != f.clock.Now() {
		t.Errorf("应记录下架开始时间：%+v", r)
	}
	f.m.Drain() // 落盘是异步的
	if got := f.members[memberKey{1, "m1"}]; got == nil || got.AutoState != model.AutoEjected {
		t.Errorf("状态迁移后应落盘：%+v", got)
	}
	// 冷却期内不可选，已下架时再来的失败不重复计数。
	if f.selectable(1, "m1") {
		t.Error("冷却期内不应可被选中")
	}
	f.fail(1, "m1", 2)
	if f.mem(1, "m1").ConsecutiveEjections != 1 {
		t.Errorf("下架期间迟到的失败不应加码：%+v", f.mem(1, "m1"))
	}
	// 调用方错误不改变状态。
	f.m.Observe(1, "m2", signals.Result{Kind: signals.KindCallerError})
	f.m.Observe(1, "m2", signals.Result{Kind: signals.KindCancelled})
	if r := f.mem(1, "m2"); r.ConsecutiveFailures != 0 || r.AutoState != model.AutoServing {
		t.Errorf("调用方错误不应计入上游健康：%+v", r)
	}
}

// TestCredentialEjectsWholeUpstreamAndModelNotFoundOneModel 对应规格 FR-016：凭据失效作用于整个上游，模型不存在只影响那一个模型。
func TestCredentialEjectsWholeUpstreamAndModelNotFoundOneModel(t *testing.T) {
	f := newFixture(t)
	f.m.Observe(1, "m1", signals.Result{Kind: signals.KindCredentialInvalid, Hint: "401"})
	r := f.m.Get(1)
	if r.AutoState != model.AutoEjected || r.EjectReason != model.ReasonCredential || !r.NeedsManual || r.RecoverAt != nil {
		t.Errorf("401 应立即下架并标记需人工处理：%+v", r)
	}
	if f.selectable(1, "m2") {
		t.Error("凭据失效时同一上游的其他模型也不可选")
	}
	f.clock.Advance(24 * time.Hour)
	if f.selectable(1, "m1") {
		t.Error("需人工处理的上游不应自动恢复")
	}
	// 需人工处理的状态不被阈值下架改写。
	f.m.EjectForThreshold(1, f.clock.Now()+1000)
	if f.m.Get(1).EjectReason != model.ReasonCredential {
		t.Errorf("需人工处理时不应被其他原因改写：%+v", f.m.Get(1))
	}
	f.m.Relist(1, "测试解除")
	if r := f.m.Get(1); r.AutoState != model.AutoServing || r.NeedsManual {
		t.Errorf("解除标记后应上架：%+v", r)
	}
	// 404 只把那一个模型下架。
	f.m.Observe(2, "m2", signals.Result{Kind: signals.KindModelNotFound})
	if r := f.mem(2, "m2"); r.EjectReason != model.ReasonModelMissing || !r.NeedsManual {
		t.Errorf("404 应立即下架并标记需人工处理：%+v", r)
	}
	if !f.selectable(2, "m1") {
		t.Error("同一上游的另一个模型应照常可选")
	}
	if f.selectable(2, "m2") {
		t.Error("模型不存在期间不应可选")
	}
	if f.m.Get(2).AutoState != model.AutoServing {
		t.Errorf("404 不应把整个上游下架：%+v", f.m.Get(2))
	}
}

func TestQuotaAndThresholdEjectUntilReset(t *testing.T) {
	f := newFixture(t)
	reset := f.clock.Now() + 5*time.Minute.Milliseconds()
	f.m.Observe(1, "m1", signals.Result{Kind: signals.KindQuotaExhausted, ResetAt: &reset})
	r := f.mem(1, "m1")
	if r.AutoState != model.AutoEjected || r.EjectReason != model.ReasonQuota || ms(r.RecoverAt) != reset {
		t.Errorf("配额耗尽应下架到上游给的重置时刻：%+v", r)
	}
	// 同一上游的另一个模型不受影响。
	if ok, share, _ := f.m.Selectable(1, "m2"); !ok || share != 1 {
		t.Errorf("配额耗尽只影响出问题的模型：ok=%v share=%v", ok, share)
	}
	// 重置时间（5 分钟）早于第一个试探时刻（10 分钟）：之前不分配调用，到点直接上架。
	f.clock.Advance(4 * time.Minute)
	if f.selectable(1, "m1") {
		t.Error("重置时刻之前不应可被选中")
	}
	f.clock.Advance(time.Minute)
	if ok, _, trial := f.m.Selectable(1, "m1"); !ok || trial {
		t.Error("重置时刻到达后应直接上架、不经试探")
	}
	if f.mem(1, "m1").AutoState != model.AutoServing {
		t.Errorf("到期后应回到在架：%+v", f.mem(1, "m1"))
	}
	// 没有重置时刻的配额耗尽：按故障冷却恢复。
	f.m.Observe(1, "m1", signals.Result{Kind: signals.KindQuotaExhausted})
	if r := f.mem(1, "m1"); r.EjectReason != model.ReasonQuota || r.ConsecutiveEjections != 1 {
		t.Errorf("无重置时刻的配额耗尽应按故障冷却：%+v", r)
	}
	f.assertCooldown(1, "m1", 30_000)
	// 自定义规则给出的时长。
	cooldown := int64(7 * time.Minute.Milliseconds())
	f.m.Observe(2, "m2", signals.Result{Kind: signals.KindQuotaExhausted, CooldownMS: &cooldown})
	if got := ms(f.mem(2, "m2").RecoverAt) - f.clock.Now(); got != cooldown {
		t.Errorf("应使用自定义规则的时长：得到 %d", got)
	}
	// 阈值达到上限：整个上游下架到窗口重置，不经试探直接上架。
	at := f.clock.Now() + time.Minute.Milliseconds()
	f.m.EjectForThreshold(3, at)
	if r := f.m.Get(3); r.EjectReason != model.ReasonThreshold || ms(r.RecoverAt) != at {
		t.Errorf("阈值下架不对：%+v", r)
	}
	if f.selectable(3, "m1") || f.selectable(3, "m2") {
		t.Error("阈值下架期间整个上游的模型都不可选")
	}
	f.clock.Advance(time.Minute)
	if !f.selectable(3, "m1") || !f.selectable(3, "m2") {
		t.Error("窗口重置后应上架")
	}
	f.m.EjectForThreshold(3, f.clock.Now()+time.Hour.Milliseconds())
	f.m.Relist(3, "人工上架")
	if f.m.Get(3).AutoState != model.AutoServing || f.m.Get(3).EjectReason != "" {
		t.Errorf("手动上架应解除下架：%+v", f.m.Get(3))
	}
}

func TestRateLimitBackoff(t *testing.T) {
	f := newFixture(t)
	f.m.Observe(1, "m1", signals.Result{Kind: signals.KindRateLimited, RetryAfter: 20 * time.Second})
	r := f.mem(1, "m1")
	if r.AutoState != model.AutoServing || r.ConsecutiveFailures != 0 || ms(r.BackoffUntil) != f.clock.Now()+20_000 || r.BackoffStreak != 1 {
		t.Errorf("瞬时限流应退避且不记失败：%+v", r)
	}
	if f.selectable(1, "m1") {
		t.Error("退避期间不应可被选中")
	}
	if !f.selectable(1, "m2") {
		t.Error("退避只影响被限流的那个模型")
	}
	f.clock.Advance(20 * time.Second)
	if !f.selectable(1, "m1") || f.mem(1, "m1").BackoffUntil != nil {
		t.Error("退避结束后应恢复可被选中")
	}
	// 没给 retry-after 时用默认 60 秒。
	f.m.Observe(1, "m1", signals.Result{Kind: signals.KindRateLimited})
	if got := ms(f.mem(1, "m1").BackoffUntil) - f.clock.Now(); got != 60_000 {
		t.Errorf("默认退避应为 60 秒，得到 %d", got)
	}
	// 中途成功会清零连续退避。
	f.clock.Advance(time.Minute)
	f.m.Selectable(1, "m1")
	f.ok(1, "m1", 1)
	if f.mem(1, "m1").BackoffStreak != 0 {
		t.Errorf("成功后应清零连续退避：%+v", f.mem(1, "m1"))
	}
	// 连续 5 次退避且没有成功：按故障下架。
	for i := 0; i < 5; i++ {
		f.m.Observe(1, "m1", signals.Result{Kind: signals.KindRateLimited})
		f.clock.Advance(time.Minute)
		f.m.Selectable(1, "m1")
	}
	if r := f.mem(1, "m1"); r.AutoState != model.AutoEjected || r.EjectReason != model.ReasonFailure {
		t.Errorf("连续 5 次限流应按故障下架：%+v", r)
	}
}

func TestRecoveryTrialAndRamp(t *testing.T) {
	f := newFixture(t)
	f.fail(1, "m1", 3) // 下架，冷却 30 秒
	f.clock.Advance(20 * time.Second)
	if f.selectable(1, "m1") {
		t.Error("冷却未结束不应可被选中")
	}
	f.clock.Advance(20 * time.Second)
	ok, share, trial := f.m.Selectable(1, "m1")
	if !ok || !trial || share != 1 {
		t.Fatalf("冷却结束后应可被试探：ok=%v share=%v trial=%v", ok, share, trial)
	}
	f.ok(1, "m1", 1)
	r := f.mem(1, "m1")
	if r.AutoState != model.AutoServing || !r.InRecovery || r.RecoverySuccesses != 1 || r.ConsecutiveEjections != 1 {
		t.Errorf("试探成功后应上架并进入恢复期：%+v", r)
	}
	if _, share, _ := f.m.Selectable(1, "m1"); share != 0.2 {
		t.Errorf("恢复期的份额应为 20%%，得到 %v", share)
	}
	// 恢复期内再次失败：直接下架，不需要连续 3 次，且冷却翻倍。
	f.fail(1, "m1", 1)
	if r := f.mem(1, "m1"); r.AutoState != model.AutoEjected || r.ConsecutiveEjections != 2 {
		t.Errorf("恢复期内失败应直接下架：%+v", r)
	}
	f.assertCooldown(1, "m1", 60_000)
	// 冷却结束后的试探失败：再加一码。
	f.clock.Advance(70 * time.Second)
	if _, _, trial := f.m.Selectable(1, "m1"); !trial {
		t.Fatal("冷却结束后应是试探")
	}
	f.fail(1, "m1", 1)
	if f.mem(1, "m1").ConsecutiveEjections != 3 {
		t.Errorf("试探失败应继续加码：%+v", f.mem(1, "m1"))
	}
	f.assertCooldown(1, "m1", 120_000)
	// 试探成功后连续 5 次成功：恢复常规份额并清零连续下架次数。
	f.clock.Advance(130 * time.Second)
	f.m.Selectable(1, "m1")
	f.ok(1, "m1", 5)
	if r := f.mem(1, "m1"); r.InRecovery || r.ConsecutiveEjections != 0 {
		t.Errorf("连续 5 次成功后应恢复常规份额并清零计数：%+v", r)
	}
	if _, share, _ := f.m.Selectable(1, "m1"); share != 1 {
		t.Errorf("恢复后份额应为 1，得到 %v", share)
	}
	// 连续下架的冷却有上限（10 分钟加抖动）。
	f.fail(1, "m1", 3)
	for i := 0; i < 8; i++ {
		f.clock.Advance(11 * time.Minute)
		f.m.Selectable(1, "m1")
		f.fail(1, "m1", 1)
	}
	if got := ms(f.mem(1, "m1").RecoverAt) - f.clock.Now(); got < 600_000 || got >= 605_000 {
		t.Errorf("连续下架的冷却应封顶在 10 分钟加抖动，得到 %d", got)
	}
}
