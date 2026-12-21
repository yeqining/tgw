package health

import (
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/internal/signals"
)

func TestCooldownIsFixedWhenNoMateServing(t *testing.T) {
	f := newFixture(t)
	// 成员 B/m1 第二次下架：同组的 A/m1 仍在架，冷却翻倍。
	f.fail(2, "m1", 3)
	f.clock.Advance(40 * time.Second)
	f.m.Selectable(2, "m1")
	f.ok(2, "m1", 1)
	f.fail(2, "m1", 1)
	f.assertCooldown(2, "m1", 60_000)
	// 把上游 A 人工下架后，B/m1 再次下架时组内已无其他在架成员：冷却固定为 30 秒。
	f.clock.Advance(70 * time.Second)
	f.m.Selectable(2, "m1")
	f.ok(2, "m1", 1)
	f.m.Pin(1, true)
	f.fail(2, "m1", 1)
	if got := ms(f.mem(2, "m1").RecoverAt) - f.clock.Now(); got != 30_000 {
		t.Errorf("组内没有在架成员时冷却应固定为 30 秒，得到 %d", got)
	}
	// 同一上游的另一个模型在架也算有在架的成员：C/m1 与 C/m2 同组。
	f.fail(3, "m1", 3)
	f.clock.Advance(40 * time.Second)
	f.m.Selectable(3, "m1")
	f.fail(3, "m1", 1)
	f.assertCooldown(3, "m1", 60_000)
	// 孤立上游固定为基准时长。
	f.fail(4, "m1", 3)
	if got := ms(f.mem(4, "m1").RecoverAt) - f.clock.Now(); got != 30_000 {
		t.Errorf("没有同组成员时冷却应固定为基准时长，得到 %d", got)
	}
}

func TestManualPinIsOrthogonal(t *testing.T) {
	f := newFixture(t)
	f.fail(1, "m1", 2)
	f.m.Pin(1, true)
	r := f.m.Get(1)
	if !r.PinnedOff || r.AutoState != model.AutoServing || f.mem(1, "m1").ConsecutiveFailures != 2 {
		t.Errorf("人工下架不应改动自动状态：%+v %+v", r, f.mem(1, "m1"))
	}
	// 人工下架作用于整个上游：它的每个模型都不可选。
	if f.selectable(1, "m1") || f.selectable(1, "m2") {
		t.Error("人工下架的上游不应可被选中")
	}
	f.fail(1, "m1", 5)
	f.m.EjectForThreshold(1, f.clock.Now()+time.Hour.Milliseconds())
	if f.m.Get(1).AutoState != model.AutoServing || f.mem(1, "m1").AutoState != model.AutoServing {
		t.Errorf("人工下架期间自动判定不应生效：%+v %+v", f.m.Get(1), f.mem(1, "m1"))
	}
	f.m.RecordProbe(1, "m2", signals.Result{Kind: signals.KindSuccess})
	if !f.m.Get(1).PinnedOff || f.m.Get(1).LastRequestOK == nil {
		t.Error("探测成功不应解除人工下架，但应记录最近请求结果")
	}
	f.m.Pin(1, false)
	if r := f.m.Get(1); r.PinnedOff || r.AutoState != model.AutoServing || f.mem(1, "m1").ConsecutiveFailures != 0 {
		t.Errorf("人工上架后应重置自动状态：%+v %+v", r, f.mem(1, "m1"))
	}
	if !f.selectable(1, "m1") || !f.selectable(1, "m2") {
		t.Error("人工上架后每个模型都应可被选中")
	}
	// 事件里记录了人工操作（通知是异步的，先等它交付）。
	off, on := f.events(model.EventUpstreamPinnedOff), f.events(model.EventUpstreamPinnedOn)
	if len(off) != 1 || len(on) != 1 {
		t.Errorf("应产生人工下架与上架事件：%d %d", len(off), len(on))
	}
}

func TestProbeAndReload(t *testing.T) {
	f := newFixture(t)
	f.fail(1, "m1", 3)
	f.clock.Advance(40 * time.Second)
	f.m.RecordProbe(1, "m1", signals.Result{Kind: signals.KindSuccess})
	r := f.mem(1, "m1")
	up := f.m.Get(1)
	if r.AutoState != model.AutoServing || !r.InRecovery || up.LastRequestOK == nil || !*up.LastRequestOK || up.LastRequestAt == nil {
		t.Errorf("探测成功应使冷却结束的成员上架：%+v %+v", r, up)
	}
	f.fail(1, "m1", 1)
	f.clock.Advance(40 * time.Second)
	f.m.RecordProbe(1, "m1", signals.Result{Kind: signals.KindFailure, Hint: "still down"})
	if r := f.mem(1, "m1"); r.ConsecutiveEjections != 2 || r.LastErrorHint != "still down" {
		t.Errorf("探测失败应记一次失败信号：%+v", r)
	}
	// 状态落盘后可以在新的 Manager 里恢复：上游级与成员级都要回来。
	f.m.Drain()
	var members []*model.MemberRuntime
	for _, mc := range f.members {
		members = append(members, mc)
	}
	g := New(f.clock, func() *model.Snapshot { return f.snap }, nil)
	t.Cleanup(g.Close)
	g.Load(f.saved, members)
	if got := g.Member(1, "m1"); got == nil || got.ConsecutiveEjections != 2 || got.AutoState != model.AutoEjected {
		t.Errorf("重启后应恢复成员的运行状态：%+v", got)
	}
	if got := g.Get(1); got == nil || got.LastRequestOutcome != model.AttemptFailure || got.LastRequestOK == nil || *got.LastRequestOK {
		t.Errorf("重启后应恢复最近请求结果：%+v", got)
	}
	// 配置变化后，被删除上游的状态与模型列表里已经没有的模型的状态会被丢弃。
	f.m.Observe(3, "m1", signals.Result{Kind: signals.KindFailure})
	f.snap.Upstreams[3].Models = []string{"m2"}
	delete(f.snap.Upstreams, 4)
	f.m.Sync()
	if f.m.Get(4) != nil {
		t.Error("已删除的上游不应再有运行状态")
	}
	if f.m.Member(3, "m1") != nil {
		t.Error("模型列表里已经没有的模型不应再有运行状态")
	}
	if f.m.Member(3, "m2") != nil {
		t.Error("未被改动过的模型不应有状态")
	}
	if f.m.Get(99) != nil || f.m.Status(99) != nil {
		t.Error("未知上游不应有运行状态")
	}
}

// TestLastRequestResult 对应规格 FR-062：最近请求结果按上游记录，由任一模型的真实流量更新，调用方错误与断开不覆盖。
func TestLastRequestResult(t *testing.T) {
	f := newFixture(t)
	if r := f.m.Get(1); r.LastRequestAt != nil || r.LastRequestOK != nil || r.LastRequestOutcome != "" {
		t.Errorf("从未被请求的上游不应有最近请求结果：%+v", r)
	}
	start := f.clock.Now()
	f.fail(1, "m1", 1)
	f.clock.Advance(5 * time.Second)
	f.m.Observe(1, "m2", signals.Result{Kind: signals.KindRateLimited})
	if r := f.m.Get(1); r.LastRequestOutcome != model.AttemptRateLimited || r.LastRequestOK == nil || *r.LastRequestOK ||
		r.LastRequestAt == nil || *r.LastRequestAt != start+5_000 {
		t.Errorf("另一个模型的瞬时限流也应更新上游的最近请求结果：%+v", r)
	}
	// 调用方请求错误与断开不是上游的证据，不覆盖上一条记录。
	f.m.Observe(1, "m1", signals.Result{Kind: signals.KindCallerError})
	f.m.Observe(1, "m1", signals.Result{Kind: signals.KindCancelled})
	if r := f.m.Get(1); r.LastRequestOutcome != model.AttemptRateLimited || r.LastRequestAt == nil || *r.LastRequestAt != start+5_000 {
		t.Errorf("调用方错误与断开不应覆盖最近请求结果：%+v", r)
	}
	// 成功覆盖失败。
	f.clock.Advance(1 * time.Second)
	f.ok(1, "m2", 1)
	if r := f.m.Get(1); r.LastRequestOutcome != model.AttemptSuccess || r.LastRequestOK == nil || !*r.LastRequestOK ||
		r.LastRequestAt == nil || *r.LastRequestAt != start+6_000 {
		t.Errorf("成功应覆盖为最近请求结果：%+v", r)
	}
	// 人工下架期间没有流量，探测仍更新最近请求结果，但不改变健康状态。
	f.m.Pin(1, true)
	f.clock.Advance(1 * time.Second)
	f.m.RecordProbe(1, "m1", signals.Result{Kind: signals.KindCredentialInvalid, Hint: "401"})
	if up, r := f.m.Get(1), f.mem(1, "m1"); !up.PinnedOff || up.AutoState != model.AutoServing || r.AutoState != model.AutoServing ||
		up.LastRequestOutcome != model.AttemptCredentialFail || up.LastRequestOK == nil || *up.LastRequestOK {
		t.Errorf("人工下架期间探测应只更新最近请求结果：%+v %+v", up, r)
	}
}
