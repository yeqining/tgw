package health

import (
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/internal/signals"
)

func byModel(st *Status, name string) MemberStatus {
	for _, ms := range st.Models {
		if ms.Model == name {
			return ms
		}
	}
	return MemberStatus{}
}

// TestFailuresAndStatesArePerModel 对应规格 FR-013、FR-016：一个模型出问题只下架它自己，上游显示「部分可用」。
func TestFailuresAndStatesArePerModel(t *testing.T) {
	f := newFixture(t)
	f.fail(1, "m1", 3)
	if r := f.mem(1, "m1"); r.AutoState != model.AutoEjected {
		t.Fatalf("连续失败应下架出问题的模型：%+v", r)
	}
	if ok, share, _ := f.m.Selectable(1, "m2"); !ok || share != 1 {
		t.Errorf("同一上游的另一个模型应照常可选：ok=%v share=%v", ok, share)
	}
	if f.m.Get(1).AutoState != model.AutoServing {
		t.Errorf("一个模型下架不应把整个上游下架：%+v", f.m.Get(1))
	}
	st := f.m.Status(1)
	if st.State != model.StatePartial || len(st.Models) != 2 {
		t.Fatalf("上游应显示为部分可用：%+v", st)
	}
	if st.Models[0].Model != "m1" || st.Models[1].Model != "m2" {
		t.Errorf("模型明细应按模型列表的顺序：%+v", st.Models)
	}
	if m1 := byModel(st, "m1"); m1.State != model.StateEjected || m1.Reason != model.ReasonFailure || m1.Since == nil {
		t.Errorf("m1 应是已下架：%+v", m1)
	}
	if m2 := byModel(st, "m2"); m2.State != model.StateServing || m2.Reason != "" {
		t.Errorf("m2 应是在架：%+v", m2)
	}
	if st.ConsecutiveFailures != 3 || st.Since == nil || st.Reason != model.ReasonFailure {
		t.Errorf("部分可用的汇总结构不对：%+v", st)
	}
	// 事件指向具体的模型。
	evs := f.events(model.EventUpstreamEjected)
	if len(evs) != 1 || evs[0].Detail != `{"model":"m1"}` || evs[0].ObjectName != "A" {
		t.Errorf("下架事件应带上是哪个模型：%+v", evs)
	}
	// 另一个模型也下架后，上游显示「下架」，但上游级并没有被下架。
	f.fail(1, "m2", 3)
	st = f.m.Status(1)
	if st.State != model.StateEjected || st.Reason != model.ReasonFailure {
		t.Errorf("模型全部下架时上游应显示为下架：%+v", st)
	}
	if f.m.Get(1).AutoState == model.AutoEjected || !f.selectable(2, "m1") {
		t.Errorf("模型全部下架不等于上游级被下架，其他上游不受影响：%+v", f.m.Get(1))
	}
}

// TestQuotaTrialBeforeReset 对应规格 FR-020：配额耗尽下架后，每满一个试探间隔放行一次调用作为试探。
func TestQuotaTrialBeforeReset(t *testing.T) {
	f := newFixture(t)
	start := f.clock.Now()
	reset := start + 2*time.Hour.Milliseconds()
	f.m.Observe(1, "m1", signals.Result{Kind: signals.KindQuotaExhausted, ResetAt: &reset})
	// 下架后 10 分钟内不分配调用。
	f.clock.Advance(10*time.Minute - time.Second)
	if f.selectable(1, "m1") {
		t.Fatal("下架后未满一个试探间隔不应可被选中")
	}
	f.clock.Advance(time.Second)
	if ok, _, trial := f.m.Selectable(1, "m1"); !ok || !trial {
		t.Fatalf("满一个试探间隔后应放行试探：ok=%v trial=%v", ok, trial)
	}
	// 试探仍返回配额耗尽：保持下架，下一次试探推后一个间隔；不改写下架开始时间，不重复记事件。
	newReset := f.clock.Now() + 3*time.Hour.Milliseconds()
	f.m.Observe(1, "m1", signals.Result{Kind: signals.KindQuotaExhausted, ResetAt: &newReset})
	r := f.mem(1, "m1")
	if r.AutoState != model.AutoEjected || ms(r.EjectedAt) != start || ms(r.RecoverAt) != newReset {
		t.Errorf("试探失败后应保持下架，开始时间不变，重置时间更新：%+v", r)
	}
	if f.selectable(1, "m1") {
		t.Error("试探失败后应再等一个间隔")
	}
	if got := f.events(model.EventUpstreamEjected); len(got) != 1 {
		t.Errorf("重复的配额耗尽信号不应再记下架事件：%+v", got)
	}
	f.clock.Advance(10 * time.Minute)
	if ok, _, trial := f.m.Selectable(1, "m1"); !ok || !trial {
		t.Fatalf("再满一个间隔后应再次放行试探：ok=%v trial=%v", ok, trial)
	}
	// 试探返回其他失败（例如 5xx）：同样推后下一次试探，下架原因不变。
	f.m.Observe(1, "m1", signals.Result{Kind: signals.KindFailure, Hint: "503"})
	if r := f.mem(1, "m1"); r.AutoState != model.AutoEjected || r.EjectReason != model.ReasonQuota {
		t.Errorf("试探遇到其他失败不应改写下架原因：%+v", r)
	}
	if f.selectable(1, "m1") {
		t.Error("试探遇到其他失败后也应再等一个间隔")
	}
	if got := f.events(model.EventUpstreamEjected); len(got) != 1 {
		t.Errorf("不应因试探失败再记下架事件：%+v", got)
	}
	// 试探成功：上架并进入恢复期。
	f.clock.Advance(10 * time.Minute)
	if !f.selectable(1, "m1") {
		t.Fatal("再满一个间隔后应可被试探")
	}
	f.ok(1, "m1", 1)
	if r := f.mem(1, "m1"); r.AutoState != model.AutoServing || !r.InRecovery {
		t.Errorf("试探成功后应上架并进入恢复期：%+v", r)
	}
	if _, share, _ := f.m.Selectable(1, "m1"); share != 0.2 {
		t.Errorf("恢复期的份额应为 20%%，得到 %v", share)
	}
	if got := f.events(model.EventUpstreamRelisted); len(got) != 1 || got[0].Reason != "试探成功" || got[0].Detail != `{"model":"m1"}` {
		t.Errorf("试探成功应记一条上架事件：%+v", got)
	}
	// 进程重启后没有「下一次试探时刻」，可以立即试探。
	f.m.Observe(1, "m2", signals.Result{Kind: signals.KindQuotaExhausted, ResetAt: &reset})
	f.m.Drain()
	var members []*model.MemberRuntime
	for _, mc := range f.members {
		members = append(members, mc)
	}
	h := New(f.clock, func() *model.Snapshot { return f.snap }, nil)
	t.Cleanup(h.Close)
	h.Load(f.saved, members)
	if ok, _, trial := h.Selectable(1, "m2"); !ok || !trial {
		t.Errorf("重启后配额耗尽的成员应可以立即试探：ok=%v trial=%v", ok, trial)
	}
}

// TestProbeSuccessRelistsImmediately 对应规格 FR-025：检测成功的模型立即上架，不必等到预计恢复时间。
func TestProbeSuccessRelistsImmediately(t *testing.T) {
	f := newFixture(t)
	reset := f.clock.Now() + 2*time.Hour.Milliseconds()
	f.m.Observe(1, "m1", signals.Result{Kind: signals.KindQuotaExhausted, ResetAt: &reset})
	f.m.RecordProbe(1, "m1", signals.Result{Kind: signals.KindSuccess})
	if r := f.mem(1, "m1"); r.AutoState != model.AutoServing || !r.InRecovery {
		t.Errorf("检测成功应使配额耗尽下架的模型立即上架：%+v", r)
	}
	if got := f.events(model.EventUpstreamRelisted); len(got) != 1 || got[0].Reason != "检测成功" {
		t.Errorf("检测成功应记一条上架事件：%+v", got)
	}
	// 需人工处理的成员不因检测成功而解除。
	f.m.Observe(1, "m2", signals.Result{Kind: signals.KindModelNotFound})
	f.m.RecordProbe(1, "m2", signals.Result{Kind: signals.KindSuccess})
	if r := f.mem(1, "m2"); !r.NeedsManual || r.AutoState != model.AutoEjected {
		t.Errorf("需人工处理的成员不应被检测成功解除：%+v", r)
	}
	// 重复的检测不重复记事件：仍是 m1 配额耗尽、m2 模型不存在这两条。
	if got := f.events(model.EventUpstreamEjected); len(got) != 2 {
		t.Errorf("事件数不对：%+v", got)
	}
}

// TestRefreshAllAdvancesWithoutTraffic 对应规格 FR-049：到期的迁移由系统主动推进，不依赖选路或检测。
func TestRefreshAllAdvancesWithoutTraffic(t *testing.T) {
	f := newFixture(t)
	now := f.clock.Now()
	f.m.Observe(1, "m1", signals.Result{Kind: signals.KindRateLimited, RetryAfter: 20 * time.Second})
	f.fail(2, "m1", 3)
	quotaReset := now + 5*time.Minute.Milliseconds()
	f.m.Observe(3, "m1", signals.Result{Kind: signals.KindQuotaExhausted, ResetAt: &quotaReset})
	f.m.EjectForThreshold(4, now+7*time.Minute.Milliseconds())
	f.m.Drain()

	f.clock.Advance(7 * time.Minute)
	f.m.RefreshAll() // 中间没有任何选路、检测或配置变更
	if st := f.m.Status(1); st.State != model.StateServing || byModel(st, "m1").BackoffUntil != nil {
		t.Errorf("退避结束后应清掉退避标记：%+v", st)
	}
	if ok, _, trial := f.m.Selectable(2, "m1"); !ok || !trial {
		t.Errorf("冷却结束后应可被试探：ok=%v trial=%v", ok, trial)
	}
	// 冷却结束但尚未试探成功时仍是下架；上游 2 的另一个模型在架，所以上游显示部分可用。
	if st := f.m.Status(2); st.State != model.StatePartial || byModel(st, "m1").Reason != model.ReasonFailure {
		t.Errorf("冷却结束但尚未试探成功时应仍是下架：%+v", st)
	}
	if st := f.m.Status(3); st.State != model.StateServing {
		t.Errorf("配额下架到期后应自动上架：%+v", st)
	}
	if st := f.m.Status(4); st.State != model.StateServing || !f.selectable(4, "m1") {
		t.Errorf("阈值窗口重置后应自动上架：%+v", st)
	}
	// 推进产生的变化同样交付：两条「窗口已重置」的上架事件与落盘。
	var relisted int
	for _, e := range f.events(model.EventUpstreamRelisted) {
		if e.Reason == "窗口已重置" {
			relisted++
		}
	}
	if relisted != 2 {
		t.Errorf("应有两条「窗口已重置」的上架事件，得到 %d", relisted)
	}
	if got := f.members[memberKey{3, "m1"}]; got == nil || got.AutoState != model.AutoServing {
		t.Errorf("推进后的状态应落盘：%+v", got)
	}
	if got := f.saved[4]; got == nil || got.AutoState != model.AutoServing || got.EjectReason != "" {
		t.Errorf("推进后的上游级状态应落盘：%+v", got)
	}
}

// TestStatusFollowsUpstreamLevel 对应规格 FR-013：人工下架与整个上游被下架时，各模型的状态跟随上游级。
func TestStatusFollowsUpstreamLevel(t *testing.T) {
	f := newFixture(t)
	f.m.Pin(1, true)
	st := f.m.Status(1)
	if st.State != model.StatePinnedOff {
		t.Fatalf("人工下架：%+v", st)
	}
	for _, ms := range st.Models {
		if ms.State != model.StatePinnedOff || ms.Reason != "" {
			t.Errorf("人工下架时每个模型都应是人工下架：%+v", ms)
		}
	}
	f.m.Pin(1, false)
	// 阈值下架覆盖成员级的状态，各成员自己的状态保留。
	f.fail(1, "m1", 3)
	f.m.EjectForThreshold(1, f.clock.Now()+time.Hour.Milliseconds())
	st = f.m.Status(1)
	if st.State != model.StateEjected || st.Reason != model.ReasonThreshold || st.RecoverAt == nil {
		t.Errorf("阈值下架：%+v", st)
	}
	for _, ms := range st.Models {
		if ms.State != model.StateEjected || ms.Reason != model.ReasonThreshold {
			t.Errorf("整个上游被下架时每个模型都跟随上游级：%+v", ms)
		}
	}
	// 阈值解除后，m1 自己的下架还在，上游是部分可用。
	f.m.RelistIfReason(1, model.ReasonThreshold)
	st = f.m.Status(1)
	if st.State != model.StatePartial || byModel(st, "m1").Reason != model.ReasonFailure || byModel(st, "m2").State != model.StateServing {
		t.Errorf("上游级下架解除后应回到部分可用：%+v", st)
	}
}

// TestBackoffCountsAsUnavailable 对应规格 FR-013（2026-12-23 修订）：限流退避中的模型不可承接调用；
// 上游没有可承接调用的模型（全部下架、全部退避中或二者并存）时显示「下架」，退避到期后自动恢复。
func TestBackoffCountsAsUnavailable(t *testing.T) {
	f := newFixture(t)
	// 4 号上游只有一个模型：进入限流退避后没有模型可承接调用，上游显示下架、原因留空、恢复时间取退避截止时刻。
	f.m.Observe(4, "m1", signals.Result{Kind: signals.KindRateLimited, RetryAfter: 20 * time.Second})
	st := f.m.Status(4)
	if st.State != model.StateEjected || st.Reason != "" || st.RecoverAt == nil || *st.RecoverAt != f.clock.Now()+20_000 {
		t.Fatalf("单模型限流退避时上游应显示下架并给出退避截止时刻：%+v", st)
	}
	if ms := byModel(st, "m1"); ms.State != model.StateServing || ms.BackoffUntil == nil {
		t.Errorf("模型自己的状态仍是在架（带限流退避中标记）：%+v", ms)
	}
	f.clock.Advance(20 * time.Second)
	if st := f.m.Status(4); st.State != model.StateServing || st.RecoverAt != nil {
		t.Errorf("退避结束后应回到在架：%+v", st)
	}

	// 1 号上游：m1 下架（故障），m2 在限流退避中 → 没有可承接调用的模型，显示下架而不是部分可用。
	f.fail(1, "m1", 3)
	f.m.Observe(1, "m2", signals.Result{Kind: signals.KindRateLimited, RetryAfter: 30 * time.Second})
	st = f.m.Status(1)
	if st.State != model.StateEjected || st.Reason != model.ReasonFailure {
		t.Errorf("下架与退避并存时上游应显示下架：%+v", st)
	}
	if byModel(st, "m1").State != model.StateEjected || byModel(st, "m2").BackoffUntil == nil {
		t.Errorf("各模型自己的状态应分别保留：%+v", st.Models)
	}
	// 退避结束、m2 恢复承接 → 回到部分可用（m1 仍在下架）。
	f.clock.Advance(30 * time.Second)
	if st := f.m.Status(1); st.State != model.StatePartial || byModel(st, "m1").Reason != model.ReasonFailure {
		t.Errorf("退避结束后 m2 照常承接，上游回到部分可用：%+v", st)
	}
}
