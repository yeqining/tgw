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
	changes []Change
}

// newFixture 建三个上游：1 与 2 在同一个 token group 里，3 是孤立的。
func newFixture(t *testing.T) *fixture {
	t.Helper()
	clock := model.NewFake(time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC))
	f := &fixture{t: t, clock: clock, saved: map[int64]*model.UpstreamRuntime{}}
	f.snap = model.NewSnapshot(1,
		[]*model.Upstream{{ID: 1, Name: "A"}, {ID: 2, Name: "B"}, {ID: 3, Name: "C"}},
		[]*model.TokenGroup{{ID: 10, ModelName: "g", Members: []model.GroupMember{
			{UpstreamID: 1, UpstreamModel: "m", Weight: 1}, {UpstreamID: 2, UpstreamModel: "m", Weight: 1}}}},
		nil, nil, model.DefaultSettings())
	f.m = New(clock, func() *model.Snapshot { return f.snap }, saverFunc(f.save))
	f.m.SetNotifier(func(cs []Change) { f.changes = append(f.changes, cs...) })
	f.m.Sync()
	t.Cleanup(func() { f.m.Drain(); f.m.Close() })
	return f
}

type saverFunc func(ctx context.Context, r *model.UpstreamRuntime) error

func (fn saverFunc) SaveRuntime(ctx context.Context, r *model.UpstreamRuntime) error {
	return fn(ctx, r)
}

func (f *fixture) save(_ context.Context, r *model.UpstreamRuntime) error {
	f.saved[r.UpstreamID] = r
	return nil
}

func (f *fixture) get(id int64) *model.UpstreamRuntime { return f.m.Get(id) }

func (f *fixture) fail(id int64, n int) {
	for i := 0; i < n; i++ {
		f.m.Observe(id, signals.Result{Kind: signals.KindFailure, Hint: "500"})
	}
}

func (f *fixture) ok(id int64, n int) {
	for i := 0; i < n; i++ {
		f.m.Observe(id, signals.Result{Kind: signals.KindSuccess})
	}
}

func ms(at *int64) int64 {
	if at == nil {
		return -1
	}
	return *at
}

// 每个 <30 秒 + [0,5 秒) 抖动> 的冷却时长都应落在这个区间里。
func (f *fixture) assertCooldown(id int64, wantBase int64) {
	f.t.Helper()
	r := f.get(id)
	if r.RecoverAt == nil {
		f.t.Fatalf("上游 %d 没有恢复时刻：%+v", id, r)
	}
	got := *r.RecoverAt - f.clock.Now()
	if got < wantBase || got >= wantBase+5_000 {
		f.t.Errorf("上游 %d 的冷却时长是 %d 毫秒，想要 [%d, %d)", id, got, wantBase, wantBase+5_000)
	}
}

func TestEjectAfterConsecutiveFailures(t *testing.T) {
	f := newFixture(t)
	f.fail(1, 2)
	if r := f.get(1); r.AutoState != model.AutoServing || r.ConsecutiveFailures != 2 {
		t.Fatalf("两次失败不应下架：%+v", r)
	}
	// 中途成功会清零连续失败。
	f.ok(1, 1)
	f.fail(1, 2)
	if f.get(1).AutoState != model.AutoServing {
		t.Fatalf("成功之后应重新计数：%+v", f.get(1))
	}
	f.fail(1, 1)
	r := f.get(1)
	if r.AutoState != model.AutoEjected || r.EjectReason != model.ReasonFailure || r.ConsecutiveEjections != 1 || r.NeedsManual {
		t.Errorf("三次连续失败后应因故障下架：%+v", r)
	}
	f.assertCooldown(1, 30_000)
	if r.EjectedAt == nil || *r.EjectedAt != f.clock.Now() {
		t.Errorf("应记录下架开始时间：%+v", r)
	}
	f.m.Drain() // 落盘是异步的
	if f.saved[1] == nil || f.saved[1].AutoState != model.AutoEjected {
		t.Errorf("状态迁移后应落盘：%+v", f.saved[1])
	}
	// 冷却期内不可选，已下架时再来的失败不重复计数。
	if ok, _, _ := f.m.Selectable(1); ok {
		t.Error("冷却期内不应可被选中")
	}
	f.fail(1, 2)
	if f.get(1).ConsecutiveEjections != 1 {
		t.Errorf("下架期间迟到的失败不应加码：%+v", f.get(1))
	}
	// 调用方错误不改变状态。
	f.m.Observe(2, signals.Result{Kind: signals.KindCallerError})
	f.m.Observe(2, signals.Result{Kind: signals.KindCancelled})
	if r := f.get(2); r.ConsecutiveFailures != 0 || r.AutoState != model.AutoServing {
		t.Errorf("调用方错误不应计入上游健康：%+v", r)
	}
}

func TestCredentialAndModelNotFoundNeedManual(t *testing.T) {
	f := newFixture(t)
	f.m.Observe(1, signals.Result{Kind: signals.KindCredentialInvalid, Hint: "401"})
	r := f.get(1)
	if r.AutoState != model.AutoEjected || r.EjectReason != model.ReasonCredential || !r.NeedsManual || r.RecoverAt != nil {
		t.Errorf("401 应立即下架并标记需人工处理：%+v", r)
	}
	f.clock.Advance(24 * time.Hour)
	if ok, _, _ := f.m.Selectable(1); ok {
		t.Error("需人工处理的上游不应自动恢复")
	}
	// 需人工处理的状态不被阈值下架改写。
	f.m.EjectForThreshold(1, f.clock.Now()+1000)
	if f.get(1).EjectReason != model.ReasonCredential {
		t.Errorf("需人工处理时不应被其他原因改写：%+v", f.get(1))
	}
	f.m.Relist(1, "测试解除")
	if f.get(1).AutoState != model.AutoServing || f.get(1).NeedsManual {
		t.Errorf("解除标记后应上架：%+v", f.get(1))
	}
	f.m.Observe(2, signals.Result{Kind: signals.KindModelNotFound})
	if r := f.get(2); r.EjectReason != model.ReasonModelMissing || !r.NeedsManual {
		t.Errorf("404 应立即下架并标记需人工处理：%+v", r)
	}
}

func TestQuotaAndThresholdEjectUntilReset(t *testing.T) {
	f := newFixture(t)
	reset := f.clock.Now() + 5*time.Minute.Milliseconds()
	f.m.Observe(1, signals.Result{Kind: signals.KindQuotaExhausted, ResetAt: &reset})
	r := f.get(1)
	if r.AutoState != model.AutoEjected || r.EjectReason != model.ReasonQuota || ms(r.RecoverAt) != reset {
		t.Errorf("配额耗尽应下架到上游给的重置时刻：%+v", r)
	}
	f.clock.Advance(4 * time.Minute)
	if ok, _, _ := f.m.Selectable(1); ok {
		t.Error("重置时刻之前不应可被选中")
	}
	f.clock.Advance(time.Minute)
	if ok, _, trial := f.m.Selectable(1); !ok || trial {
		t.Error("重置时刻到达后应直接上架、不经试探")
	}
	if f.get(1).AutoState != model.AutoServing || f.get(1).EjectReason != "" {
		t.Errorf("到期后应回到在架：%+v", f.get(1))
	}
	// 没有重置时刻的配额耗尽：按故障冷却恢复。
	f.m.Observe(1, signals.Result{Kind: signals.KindQuotaExhausted})
	if f.get(1).EjectReason != model.ReasonQuota || f.get(1).ConsecutiveEjections != 1 {
		t.Errorf("无重置时刻的配额耗尽应按故障冷却：%+v", f.get(1))
	}
	f.assertCooldown(1, 30_000)
	// 自定义规则给出的时长。
	cooldown := int64(7 * time.Minute.Milliseconds())
	f.m.Observe(2, signals.Result{Kind: signals.KindQuotaExhausted, CooldownMS: &cooldown})
	if got := ms(f.get(2).RecoverAt) - f.clock.Now(); got != cooldown {
		t.Errorf("应使用自定义规则的时长：得到 %d", got)
	}
	// 阈值达到上限：下架到窗口重置，不经试探直接上架。
	at := f.clock.Now() + time.Minute.Milliseconds()
	f.m.EjectForThreshold(3, at)
	if r := f.get(3); r.EjectReason != model.ReasonThreshold || ms(r.RecoverAt) != at {
		t.Errorf("阈值下架不对：%+v", r)
	}
	f.clock.Advance(time.Minute)
	if ok, _, _ := f.m.Selectable(3); !ok {
		t.Error("窗口重置后应上架")
	}
	f.m.EjectForThreshold(3, f.clock.Now()+time.Hour.Milliseconds())
	f.m.Relist(3, "人工上架")
	if f.get(3).AutoState != model.AutoServing || f.get(3).EjectReason != "" {
		t.Errorf("手动上架应解除下架：%+v", f.get(3))
	}
}

func TestRateLimitBackoff(t *testing.T) {
	f := newFixture(t)
	f.m.Observe(1, signals.Result{Kind: signals.KindRateLimited, RetryAfter: 20 * time.Second})
	r := f.get(1)
	if r.AutoState != model.AutoServing || r.ConsecutiveFailures != 0 || ms(r.BackoffUntil) != f.clock.Now()+20_000 || r.BackoffStreak != 1 {
		t.Errorf("瞬时限流应退避且不记失败：%+v", r)
	}
	if ok, _, _ := f.m.Selectable(1); ok {
		t.Error("退避期间不应可被选中")
	}
	f.clock.Advance(20 * time.Second)
	if ok, _, _ := f.m.Selectable(1); !ok || f.get(1).BackoffUntil != nil {
		t.Error("退避结束后应恢复可被选中")
	}
	// 没给 retry-after 时用默认 60 秒。
	f.m.Observe(1, signals.Result{Kind: signals.KindRateLimited})
	if got := ms(f.get(1).BackoffUntil) - f.clock.Now(); got != 60_000 {
		t.Errorf("默认退避应为 60 秒，得到 %d", got)
	}
	// 中途成功会清零连续退避。
	f.clock.Advance(time.Minute)
	f.m.Selectable(1)
	f.ok(1, 1)
	if f.get(1).BackoffStreak != 0 {
		t.Errorf("成功后应清零连续退避：%+v", f.get(1))
	}
	// 连续 5 次退避且没有成功：按故障下架。
	for i := 0; i < 5; i++ {
		f.m.Observe(1, signals.Result{Kind: signals.KindRateLimited})
		f.clock.Advance(time.Minute)
		f.m.Selectable(1)
	}
	if r := f.get(1); r.AutoState != model.AutoEjected || r.EjectReason != model.ReasonFailure {
		t.Errorf("连续 5 次限流应按故障下架：%+v", r)
	}
}

func TestRecoveryTrialAndRamp(t *testing.T) {
	f := newFixture(t)
	f.fail(1, 3) // 下架，冷却 30 秒
	f.clock.Advance(20 * time.Second)
	if ok, _, _ := f.m.Selectable(1); ok {
		t.Error("冷却未结束不应可被选中")
	}
	f.clock.Advance(20 * time.Second)
	ok, share, trial := f.m.Selectable(1)
	if !ok || !trial || share != 1 {
		t.Fatalf("冷却结束后应可被试探：ok=%v share=%v trial=%v", ok, share, trial)
	}
	f.ok(1, 1)
	r := f.get(1)
	if r.AutoState != model.AutoServing || !r.InRecovery || r.RecoverySuccesses != 1 || r.ConsecutiveEjections != 1 {
		t.Errorf("试探成功后应上架并进入恢复期：%+v", r)
	}
	if _, share, _ := f.m.Selectable(1); share != 0.2 {
		t.Errorf("恢复期的份额应为 20%%，得到 %v", share)
	}
	// 恢复期内再次失败：直接下架，不需要连续 3 次，且冷却翻倍。
	f.fail(1, 1)
	if r := f.get(1); r.AutoState != model.AutoEjected || r.ConsecutiveEjections != 2 {
		t.Errorf("恢复期内失败应直接下架：%+v", r)
	}
	f.assertCooldown(1, 60_000)
	// 冷却结束后的试探失败：再加一码。
	f.clock.Advance(70 * time.Second)
	if _, _, trial := f.m.Selectable(1); !trial {
		t.Fatal("冷却结束后应是试探")
	}
	f.fail(1, 1)
	if f.get(1).ConsecutiveEjections != 3 {
		t.Errorf("试探失败应继续加码：%+v", f.get(1))
	}
	f.assertCooldown(1, 120_000)
	// 试探成功后连续 5 次成功：恢复常规份额并清零连续下架次数。
	f.clock.Advance(130 * time.Second)
	f.m.Selectable(1)
	f.ok(1, 5)
	if r := f.get(1); r.InRecovery || r.ConsecutiveEjections != 0 {
		t.Errorf("连续 5 次成功后应恢复常规份额并清零计数：%+v", r)
	}
	if _, share, _ := f.m.Selectable(1); share != 1 {
		t.Errorf("恢复后份额应为 1，得到 %v", share)
	}
	// 连续下架的冷却有上限（10 分钟加抖动）。
	f.fail(1, 3)
	for i := 0; i < 8; i++ {
		f.clock.Advance(11 * time.Minute)
		f.m.Selectable(1)
		f.fail(1, 1)
	}
	if got := ms(f.get(1).RecoverAt) - f.clock.Now(); got < 600_000 || got >= 605_000 {
		t.Errorf("连续下架的冷却应封顶在 10 分钟加抖动，得到 %d", got)
	}
}

func TestCooldownIsFixedWhenNoMateServing(t *testing.T) {
	f := newFixture(t)
	// 上游 2 第二次下架：A 仍在架，冷却翻倍。
	f.fail(2, 3)
	f.clock.Advance(40 * time.Second)
	f.m.Selectable(2)
	f.ok(2, 1)
	f.fail(2, 1)
	f.assertCooldown(2, 60_000)
	// 把 A 人工下架后，B 再次下架时组内已无在架成员：冷却固定为 30 秒。
	f.clock.Advance(70 * time.Second)
	f.m.Selectable(2)
	f.ok(2, 1)
	f.m.Pin(1, true)
	f.fail(2, 1)
	if got := ms(f.get(2).RecoverAt) - f.clock.Now(); got != 30_000 {
		t.Errorf("组内没有在架成员时冷却应固定为 30 秒，得到 %d", got)
	}
	// 孤立上游同样固定为基准时长。
	f.fail(3, 3)
	if got := ms(f.get(3).RecoverAt) - f.clock.Now(); got != 30_000 {
		t.Errorf("没有同组成员时冷却应固定为基准时长，得到 %d", got)
	}
}

func TestManualPinIsOrthogonal(t *testing.T) {
	f := newFixture(t)
	f.fail(1, 2)
	f.m.Pin(1, true)
	r := f.get(1)
	if !r.PinnedOff || r.AutoState != model.AutoServing || r.ConsecutiveFailures != 2 {
		t.Errorf("人工下架不应改动自动状态：%+v", r)
	}
	if ok, _, _ := f.m.Selectable(1); ok {
		t.Error("人工下架的成员不应可被选中")
	}
	f.fail(1, 5)
	f.m.EjectForThreshold(1, f.clock.Now()+time.Hour.Milliseconds())
	if f.get(1).AutoState != model.AutoServing {
		t.Errorf("人工下架期间自动判定不应生效：%+v", f.get(1))
	}
	f.m.RecordProbe(1, signals.Result{Kind: signals.KindSuccess})
	if !f.get(1).PinnedOff || f.get(1).LastRequestOK == nil {
		t.Error("探测成功不应解除人工下架，但应记录最近请求结果")
	}
	f.m.Pin(1, false)
	if r := f.get(1); r.PinnedOff || r.AutoState != model.AutoServing || r.ConsecutiveFailures != 0 {
		t.Errorf("人工上架后应重置自动状态：%+v", r)
	}
	if ok, _, _ := f.m.Selectable(1); !ok {
		t.Error("人工上架后应可被选中")
	}
	// 事件里记录了人工操作（通知是异步的，先等它交付）。
	f.m.Drain()
	var sawOff, sawOn bool
	for _, c := range f.changes {
		if c.Event != nil && c.Event.Source == "user" {
			if c.Event.Type == model.EventUpstreamPinnedOff {
				sawOff = true
			}
			if c.Event.Type == model.EventUpstreamPinnedOn {
				sawOn = true
			}
		}
	}
	if !sawOff || !sawOn {
		t.Errorf("应产生人工下架与上架事件：%v %v", sawOff, sawOn)
	}
}

func TestProbeAndReload(t *testing.T) {
	f := newFixture(t)
	f.fail(1, 3)
	f.clock.Advance(40 * time.Second)
	f.m.RecordProbe(1, signals.Result{Kind: signals.KindSuccess})
	if r := f.get(1); r.AutoState != model.AutoServing || !r.InRecovery || r.LastRequestOK == nil || !*r.LastRequestOK || r.LastRequestAt == nil {
		t.Errorf("探测成功应使冷却结束的成员上架：%+v", r)
	}
	f.fail(1, 1)
	f.clock.Advance(40 * time.Second)
	f.m.RecordProbe(1, signals.Result{Kind: signals.KindFailure, Hint: "still down"})
	if r := f.get(1); r.ConsecutiveEjections != 2 || r.LastErrorHint != "still down" {
		t.Errorf("探测失败应记一次失败信号：%+v", r)
	}
	// 状态落盘后可以在新的 Manager 里恢复。
	f.m.Drain()
	g := New(f.clock, func() *model.Snapshot { return f.snap }, nil)
	t.Cleanup(g.Close)
	g.Load(f.saved)
	if got := g.Get(1); got == nil || got.ConsecutiveEjections != 2 || got.AutoState != model.AutoEjected {
		t.Errorf("重启后应恢复运行状态：%+v", got)
	}
	if got := g.Get(1); got == nil || got.LastRequestOutcome != model.AttemptFailure || got.LastRequestOK == nil || *got.LastRequestOK {
		t.Errorf("重启后应恢复最近请求结果：%+v", got)
	}
	// 配置变化后，被删除上游的状态会被丢弃。
	delete(f.snap.Upstreams, 3)
	f.m.Sync()
	if f.m.Get(3) != nil {
		t.Error("已删除的上游不应再有运行状态")
	}
	if f.m.Get(99) != nil {
		t.Error("未知上游不应有运行状态")
	}
}

// TestLastRequestResult 对应规格 FR-062：最近请求结果由真实流量更新，调用方错误与断开不覆盖。
func TestLastRequestResult(t *testing.T) {
	f := newFixture(t)
	if r := f.get(1); r.LastRequestAt != nil || r.LastRequestOK != nil || r.LastRequestOutcome != "" {
		t.Errorf("从未被请求的上游不应有最近请求结果：%+v", r)
	}
	start := f.clock.Now()
	f.fail(1, 1)
	f.clock.Advance(5 * time.Second)
	f.m.Observe(1, signals.Result{Kind: signals.KindRateLimited})
	if r := f.get(1); r.LastRequestOutcome != model.AttemptRateLimited || r.LastRequestOK == nil || *r.LastRequestOK ||
		r.LastRequestAt == nil || *r.LastRequestAt != start+5_000 {
		t.Errorf("瞬时限流应覆盖为最近请求结果：%+v", r)
	}
	// 调用方请求错误与断开不是上游的证据，不覆盖上一条记录。
	f.m.Observe(1, signals.Result{Kind: signals.KindCallerError})
	f.m.Observe(1, signals.Result{Kind: signals.KindCancelled})
	if r := f.get(1); r.LastRequestOutcome != model.AttemptRateLimited || r.LastRequestAt == nil || *r.LastRequestAt != start+5_000 {
		t.Errorf("调用方错误与断开不应覆盖最近请求结果：%+v", r)
	}
	// 成功覆盖失败。
	f.clock.Advance(1 * time.Second)
	f.ok(1, 1)
	if r := f.get(1); r.LastRequestOutcome != model.AttemptSuccess || r.LastRequestOK == nil || !*r.LastRequestOK ||
		r.LastRequestAt == nil || *r.LastRequestAt != start+6_000 {
		t.Errorf("成功应覆盖为最近请求结果：%+v", r)
	}
	// 人工下架期间没有流量，探测仍更新最近请求结果。
	f.m.Pin(1, true)
	f.clock.Advance(1 * time.Second)
	f.m.RecordProbe(1, signals.Result{Kind: signals.KindCredentialInvalid, Hint: "401"})
	if r := f.get(1); !r.PinnedOff || r.AutoState != model.AutoServing ||
		r.LastRequestOutcome != model.AttemptCredentialFail || r.LastRequestOK == nil || *r.LastRequestOK {
		t.Errorf("人工下架期间探测应只更新最近请求结果：%+v", r)
	}
}
