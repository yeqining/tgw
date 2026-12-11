package threshold

import (
	"context"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
	"tgw/internal/store"
)

var start = time.Date(2026, 12, 5, 2, 30, 0, 0, time.UTC) // 北京时间 2026-12-05 10:30

type env struct {
	t     *testing.T
	dir   string
	key   []byte
	clock *model.Fake
	st    *store.Store
	e     *Engine
	owner int64
	seq   int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, key: key, clock: model.NewFake(start)}
	t.Cleanup(func() {
		if e.st != nil {
			e.st.Close()
		}
	})
	e.open()
	u, err := e.st.CreateUpstream(context.Background(), store.UpstreamInput{
		Name: "A", BaseURL: "http://127.0.0.1:1", Protocol: model.ProtocolOpenAI,
		Credential: "x", HasCredential: true, Models: []string{"m"},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.owner = u.ID
	return e
}

func (e *env) open() {
	s, err := store.Open(context.Background(), e.dir, e.clock, e.key)
	if err != nil {
		e.t.Fatal(err)
	}
	e.st = s
	e.e = New(s, e.clock)
}

func (e *env) reopen() {
	e.st.Close()
	e.open()
}

func (e *env) threshold(kind model.WindowKind, size int64, limit int64, mode model.ThresholdMode, tz string) *model.Threshold {
	e.t.Helper()
	e.seq++
	th, err := e.st.CreateThreshold(context.Background(), store.ThresholdInput{
		OwnerType: model.OwnerUpstream, OwnerID: e.owner, Name: string(kind) + "-" + string(mode) + "-" + strconv.Itoa(e.seq),
		WindowKind: kind, WindowSizeMS: size, Timezone: tz, LimitCount: limit, Mode: mode,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return th
}

// tokensThreshold 建一条计量单位为 tokens 的阈值（FR-061）。
func (e *env) tokensThreshold(kind model.WindowKind, size int64, limit int64, mode model.ThresholdMode, tz string) *model.Threshold {
	e.t.Helper()
	e.seq++
	th, err := e.st.CreateThreshold(context.Background(), store.ThresholdInput{
		OwnerType: model.OwnerUpstream, OwnerID: e.owner, Name: "tok-" + string(kind) + "-" + string(mode) + "-" + strconv.Itoa(e.seq),
		Unit: model.UnitTokens, WindowKind: kind, WindowSizeMS: size, Timezone: tz, LimitCount: limit, Mode: mode,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	if th.Unit != model.UnitTokens {
		e.t.Fatalf("阈值的计量单位应是 tokens，得到 %s", th.Unit)
	}
	return th
}

// charge 按响应完成后记账的方式把用量记入一条 tokens 阈值（FR-061）。
func (e *env) charge(reqID string, th *model.Threshold, input, output *int64) {
	e.t.Helper()
	if err := e.e.ChargeTokens(context.Background(), reqID, []*model.Threshold{th}, input, output, e.clock.Now()); err != nil {
		e.t.Fatalf("记账失败：%v", err)
	}
}

func (e *env) mustUsage(th *model.Threshold) model.ThresholdUsage {
	e.t.Helper()
	u, err := e.e.Usage(context.Background(), th, e.clock.Now())
	if err != nil {
		e.t.Fatalf("读取用量失败：%v", err)
	}
	return u
}

// admit 以 reqID 的名义做一次带扣减的检查，返回结论与错误。
func (e *env) admit(reqID string, list ...*model.Threshold) (Decision, error) {
	ctx := context.Background()
	tx, err := e.st.Begin(ctx)
	if err != nil {
		return Decision{}, err
	}
	defer tx.Rollback()
	d, err := e.e.CheckAndCharge(ctx, tx, reqID, list, e.clock.Now())
	if err != nil {
		return Decision{}, err
	}
	return d, tx.Commit()
}

func (e *env) mustAdmit(reqID string, want bool, list ...*model.Threshold) Decision {
	e.t.Helper()
	d, err := e.admit(reqID, list...)
	if err != nil {
		e.t.Fatalf("检查失败：%v", err)
	}
	if d.Allowed != want {
		e.t.Errorf("%s：Allowed=%v，想要 %v（命中 %+v）", reqID, d.Allowed, want, d.Blocked)
	}
	return d
}

func ms(t time.Time) int64 { return t.UnixMilli() }

func sh(h, min int) time.Time {
	return time.Date(2026, 12, 5, h, min, 0, 0, time.FixedZone("CST", 8*3600))
}

func at(v int64) *int64 { return &v }

func TestFixedWindowFromFirstUse(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	th := e.threshold(model.WindowFixed, 5*model.HourMS, 3, model.ModeEnforce, "")
	t0 := e.clock.Now()
	for i := 0; i < 3; i++ {
		e.mustAdmit(string(rune('a'+i)), true, th)
	}
	d := e.mustAdmit("d", false, th)
	if r := d.EarliestReset(); r == nil || *r != t0+5*model.HourMS {
		t.Errorf("可重试时间应是窗口结束时刻 t0+5h，得到 %v", r)
	}
	u, _ := e.e.Usage(ctx, th, e.clock.Now())
	if u.Used != 3 || u.Remaining != 0 || u.WindowStart == nil || *u.WindowStart != t0 {
		t.Errorf("用量不对：%+v", u)
	}
	// 15:00 之后：新窗口从这一次调用开始，之前的不占额度（规格 User Story 3 场景 3）。
	e.clock.Advance(5 * time.Hour)
	d = e.mustAdmit("e", true, th)
	if len(d.Blocked) != 0 {
		t.Errorf("新窗口不应再有命中：%+v", d)
	}
	u, _ = e.e.Usage(ctx, th, e.clock.Now())
	if u.Used != 1 || u.WindowStart == nil || *u.WindowStart != t0+5*model.HourMS {
		t.Errorf("新窗口应从本次调用开始：%+v", u)
	}
}

func TestSlidingWindow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	th := e.threshold(model.WindowSliding, 5*model.HourMS, 3, model.ModeEnforce, "")
	t0 := e.clock.Now()
	e.mustAdmit("a", true, th)
	e.clock.Advance(30 * time.Minute)
	e.mustAdmit("b", true, th)
	e.clock.Advance(30 * time.Minute)
	e.mustAdmit("c", true, th)
	e.clock.Advance(time.Minute)
	d := e.mustAdmit("d", false, th)
	if r := d.EarliestReset(); r == nil || *r != t0+5*model.HourMS {
		t.Errorf("可重试时间应是最早一条在窗记录加窗口长度，得到 %v", r)
	}
	// 被拒绝的调用不计入。
	u, _ := e.e.Usage(ctx, th, e.clock.Now())
	if u.Used != 3 {
		t.Errorf("被拒绝的调用不应计入，得到 used=%d", u.Used)
	}
	e.clock.SetWall(start.Add(5 * time.Hour).Add(time.Millisecond))
	e.mustAdmit("e", true, th) // 10:00 的记录滑出窗口
	e.mustAdmit("f", false, th)
	e.clock.SetWall(start.Add(5 * time.Hour).Add(30 * time.Minute).Add(time.Millisecond))
	e.mustAdmit("g", true, th) // 10:30 的记录滑出窗口
}

func TestCalendarWindow(t *testing.T) {
	e := newEnv(t)
	hourly := e.threshold(model.WindowCalendar, model.HourMS, 2, model.ModeEnforce, "Asia/Shanghai")
	e.mustAdmit("a", true, hourly)
	e.mustAdmit("b", true, hourly)
	d := e.mustAdmit("c", false, hourly)
	if r := d.EarliestReset(); r == nil || *r != ms(sh(11, 0)) {
		t.Errorf("日历对齐的可重试时间应是下一个整点，得到 %v", time.UnixMilli(ptrOr(r)).Format(time.RFC3339))
	}
	e.clock.SetWall(sh(11, 0))
	e.mustAdmit("d", true, hourly)

	// 每天：23:59 用完，次日 00:00 恢复（规格 User Story 3 场景 5）。
	daily := e.threshold(model.WindowCalendar, model.DayMS, 1, model.ModeEnforce, "Asia/Shanghai")
	e.clock.SetWall(sh(23, 59))
	e.mustAdmit("x", true, daily)
	e.mustAdmit("y", false, daily)
	e.clock.SetWall(time.Date(2026, 12, 6, 0, 0, 0, 0, sh(0, 0).Location()))
	e.mustAdmit("z", true, daily)
}

func ptrOr(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// TestConcurrentNoOvershoot 对应规格 FR-030 与成功标准 SC-004：100 个并发请求争抢最后 1 个额度，恰好 1 个成功。
func TestConcurrentNoOvershoot(t *testing.T) {
	e := newEnv(t)
	for round := 0; round < 20; round++ {
		th := e.threshold(model.WindowSliding, model.HourMS, 100, model.ModeEnforce, "")
		for i := 0; i < 99; i++ {
			e.mustAdmit(string(rune('a'+i%26))+itoa(i), true, th)
		}
		var ok, fail atomic.Int64
		var wg sync.WaitGroup
		for i := 0; i < 100; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				d, err := e.admit("race-"+itoa(i), th)
				if err != nil {
					t.Error(err)
					return
				}
				if d.Allowed {
					ok.Add(1)
				} else {
					fail.Add(1)
				}
			}(i)
		}
		wg.Wait()
		if ok.Load() != 1 || fail.Load() != 99 {
			t.Errorf("第 %d 轮：放行 %d 个、拒绝 %d 个，想要 1 / 99", round, ok.Load(), fail.Load())
		}
		e.clock.Advance(2 * time.Hour)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

func TestRefund(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for _, kind := range []model.WindowKind{model.WindowFixed, model.WindowSliding} {
		th := e.threshold(kind, model.HourMS, 2, model.ModeEnforce, "")
		e.mustAdmit(string(kind)+"-1", true, th)
		e.mustAdmit(string(kind)+"-2", true, th)
		e.mustAdmit(string(kind)+"-3", false, th)
		// 调用因无成员可用而失败：退还这一次的计数。
		if err := e.e.Refund(ctx, string(kind)+"-3"); err != nil {
			t.Fatal(err)
		}
		e.mustAdmit(string(kind)+"-3", false, th) // 被拒绝的调用本来就没扣减，退还不改变用量
		if err := e.e.Refund(ctx, string(kind)+"-2"); err != nil {
			t.Fatal(err)
		}
		e.mustAdmit(string(kind)+"-4", true, th)
		if err := e.e.Refund(ctx, string(kind)+"-4"); err != nil {
			t.Fatal(err)
		}
		if err := e.e.Refund(ctx, string(kind)+"-4"); err != nil {
			t.Fatal(err)
		}
		u, _ := e.e.Usage(ctx, th, e.clock.Now())
		if u.Used != 1 {
			t.Errorf("%s：退还后已用量应为 1，得到 %d", kind, u.Used)
		}
	}
}

func TestObserveMode(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	th := e.threshold(model.WindowFixed, model.HourMS, 1, model.ModeObserve, "")
	e.mustAdmit("a", true, th)
	d := e.mustAdmit("b", true, th)
	if len(d.WouldBlock) != 1 || len(d.Blocked) != 0 {
		t.Errorf("仅观察模式应照常放行并记录本应拒绝：%+v", d)
	}
	e.mustAdmit("c", true, th)
	events, total, err := e.st.ListEvents(ctx, store.EventFilter{Type: string(model.EventThresholdWouldEnf)})
	if err != nil || total != 1 || len(events) != 1 {
		t.Errorf("「本应拒绝」事件只应记录一次：total=%d err=%v", total, err)
	}
}

func TestEventsEnforceAndRecover(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	th := e.threshold(model.WindowFixed, model.HourMS, 1, model.ModeEnforce, "")
	e.mustAdmit("a", true, th)
	if events, total, _ := e.st.ListEvents(ctx, store.EventFilter{Type: string(model.EventThresholdEnforced)}); total != 0 {
		t.Errorf("未达到上限不应有事件：%d %+v", total, events)
	}
	e.mustAdmit("b", false, th)
	e.mustAdmit("c", false, th)
	if events, total, _ := e.st.ListEvents(ctx, store.EventFilter{Type: string(model.EventThresholdEnforced)}); total != 1 || len(events) != 1 || events[0].ObjectName != th.Name {
		t.Errorf("达到上限事件只应记录一次：%d %+v", total, events)
	}
	e.clock.Advance(time.Hour)
	e.mustAdmit("d", true, th)
	if _, total, _ := e.st.ListEvents(ctx, store.EventFilter{Type: string(model.EventThresholdRecovered)}); total != 1 {
		t.Errorf("窗口重置后应有一条恢复事件：%d", total)
	}
}

// TestClockRollback 对应规格 FR-038：系统时钟被回拨时不提前重置窗口或释放额度。
func TestClockRollback(t *testing.T) {
	e := newEnv(t)
	fixed := e.threshold(model.WindowFixed, model.HourMS, 1, model.ModeEnforce, "")
	sliding := e.threshold(model.WindowSliding, model.HourMS, 1, model.ModeEnforce, "")
	calendar := e.threshold(model.WindowCalendar, model.HourMS, 1, model.ModeEnforce, "Asia/Shanghai")
	e.mustAdmit("a", true, fixed)
	e.mustAdmit("b", true, sliding)
	e.mustAdmit("c", true, calendar)
	e.clock.SetWall(start.Add(-30 * time.Minute)) // 回拨 30 分钟，回到上一个整点的窗口
	for _, th := range []*model.Threshold{fixed, sliding, calendar} {
		if d := e.mustAdmit("x-"+th.Name, false, th); d.EarliestReset() == nil {
			t.Errorf("%s：被回拨后仍应达到上限并给出重置时刻", th.Name)
		}
	}
	// 时钟回到正常位置并越过窗口后恢复。
	e.clock.SetWall(start.Add(time.Hour).Add(time.Millisecond))
	e.mustAdmit("y-fixed", true, fixed)
	e.mustAdmit("y-sliding", true, sliding)
	e.clock.SetWall(sh(11, 30).Add(time.Millisecond))
	e.mustAdmit("y-calendar", true, calendar)
}

func TestPersistAcrossReopen(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	th := e.threshold(model.WindowFixed, 5*model.HourMS, 3, model.ModeEnforce, "")
	e.mustAdmit("a", true, th)
	e.mustAdmit("b", true, th)
	e.reopen() // 进程重启
	e.e = New(e.st, e.clock)
	list, err := e.st.ListThresholds(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("阈值应持久化：%v %+v", err, list)
	}
	th2 := list[0]
	u, _ := e.e.Usage(ctx, th2, e.clock.Now())
	if u.Used != 2 || u.ResetAt == nil {
		t.Errorf("重启后已用量与重置时间应保持：%+v", u)
	}
	e.mustAdmit("c", true, th2)
	e.mustAdmit("d", false, th2)
}

// TestTokensFixedWindow 对应 FR-061：tokens 阈值调用前只检查，记账在响应完成后；已用量达到上限才拒绝。
func TestTokensFixedWindow(t *testing.T) {
	e := newEnv(t)
	th := e.tokensThreshold(model.WindowFixed, model.HourMS, 1000, model.ModeEnforce, "")
	t0 := e.clock.Now()
	e.mustAdmit("a", true, th) // 没有已用量：放行
	e.charge("a", th, at(600), at(100))
	e.mustAdmit("b", true, th) // 700 < 1000：仍放行（软上限，调用前不预测本次用量）
	e.charge("b", th, at(200), at(100))
	e.mustAdmit("c", false, th)
	u := e.mustUsage(th)
	if u.Used != 1000 || u.Remaining != 0 || u.ResetAt == nil || *u.ResetAt != t0+model.HourMS {
		t.Errorf("用量应是 1000/1000，重置时刻为窗口结束：%+v", u)
	}
	// 上游没有报告用量：不记账（FR-061）。
	e.clock.Advance(time.Hour)
	e.charge("d", th, nil, nil)
	e.mustAdmit("d", true, th)
	if u := e.mustUsage(th); u.Used != 0 {
		t.Errorf("没有用量时不应记账，得到 used=%d", u.Used)
	}
}

func TestTokensSlidingWindow(t *testing.T) {
	e := newEnv(t)
	th := e.tokensThreshold(model.WindowSliding, model.HourMS, 1000, model.ModeEnforce, "")
	t0 := e.clock.Now()
	e.charge("a", th, at(600), nil)
	e.clock.Advance(30 * time.Minute)
	e.charge("b", th, at(400), nil)
	e.mustAdmit("c", false, th) // 1000 ≥ 1000
	d := e.mustAdmit("d", false, th)
	if r := d.EarliestReset(); r == nil || *r != t0+model.HourMS {
		t.Errorf("可重试时间应是最早在窗记账滑出窗口的时刻，得到 %v", r)
	}
	e.clock.SetWall(start.Add(time.Hour).Add(time.Millisecond))
	e.mustAdmit("e", true, th) // a 滑出窗口
	if u := e.mustUsage(th); u.Used != 400 {
		t.Errorf("滑出后已用量应是 400，得到 %d", u.Used)
	}
}

func TestTokensCalendarWindowAndObserve(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	// 日历对齐：当天用完，次日 00:00 重置（FR-061 复用 FR-029）。
	daily := e.tokensThreshold(model.WindowCalendar, model.DayMS, 1000, model.ModeEnforce, "Asia/Shanghai")
	e.charge("a", daily, at(900), at(100))
	e.mustAdmit("b", false, daily)
	e.clock.SetWall(time.Date(2026, 12, 6, 0, 0, 0, 0, sh(0, 0).Location()))
	e.mustAdmit("c", true, daily)
	e.charge("c", daily, at(10), nil)
	if _, total, _ := e.st.ListEvents(ctx, store.EventFilter{Type: string(model.EventThresholdRecovered)}); total != 1 {
		t.Errorf("跨过日历边界重新记账后应有一条恢复事件：%d", total)
	}
	// 仅观察：跨过上限只记录「本应拒绝」，照常放行（FR-037）。
	obs := e.tokensThreshold(model.WindowFixed, model.HourMS, 500, model.ModeObserve, "")
	e.charge("x", obs, at(600), nil)
	e.mustAdmit("y", true, obs)
	if events, total, _ := e.st.ListEvents(ctx, store.EventFilter{Type: string(model.EventThresholdWouldEnf)}); total != 1 || len(events) != 1 {
		t.Errorf("tokens 阈值的「本应拒绝」事件只应记录一次：%d %v", total, events)
	}
}

func TestTokensMixedWithRequests(t *testing.T) {
	e := newEnv(t)
	counts := e.threshold(model.WindowFixed, model.HourMS, 1, model.ModeEnforce, "")
	tokens := e.tokensThreshold(model.WindowFixed, model.HourMS, 1000, model.ModeEnforce, "")
	e.mustAdmit("a", true, counts, tokens) // requests 扣 1 次，tokens 未记账
	e.charge("a", tokens, at(1000), nil)
	e.mustAdmit("b", false, counts, tokens) // 两条都达到上限
	e.mustAdmit("c", false, counts)         // 单独检查也达到上限
	// tokens 阈值不参与退还：退还 requests 的计数不影响 tokens 的记账。
	if err := e.e.Refund(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	e.mustAdmit("a2", true, counts)
	if u := e.mustUsage(tokens); u.Used != 1000 {
		t.Errorf("退还不应影响 tokens 记账，得到 used=%d", u.Used)
	}
}

func TestMultipleThresholdsAndLoweredLimit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	loose := e.threshold(model.WindowFixed, model.HourMS, 5, model.ModeEnforce, "")
	tight, err := e.st.CreateThreshold(ctx, store.ThresholdInput{
		OwnerType: model.OwnerUpstream, OwnerID: e.owner, Name: "tight",
		WindowKind: model.WindowFixed, WindowSizeMS: 30 * model.MinuteMS, LimitCount: 2, Mode: model.ModeEnforce,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.mustAdmit("a", true, loose, tight)
	e.mustAdmit("b", true, loose, tight)
	d := e.mustAdmit("c", false, loose, tight)
	if len(d.Blocked) != 1 || d.Blocked[0].Name != "tight" {
		t.Errorf("任一条阈值达到上限即拒绝，且只列出达到的那条：%+v", d)
	}
	if r := d.EarliestReset(); r == nil || *r != start.UnixMilli()+30*model.MinuteMS {
		t.Errorf("可重试时间应取最早重置的那条：%v", r)
	}
	// 把宽松阈值的上限改到已用量之下：立即视为达到上限（规格 FR-036）。
	in := store.ThresholdInput{OwnerType: model.OwnerUpstream, OwnerID: e.owner, Name: loose.Name,
		WindowKind: model.WindowFixed, WindowSizeMS: model.HourMS, LimitCount: 1, Mode: model.ModeEnforce}
	if _, err := e.st.UpdateThreshold(ctx, loose.ID, in); err != nil {
		t.Fatal(err)
	}
	d = e.mustAdmit("d", false, &model.Threshold{ID: loose.ID, Name: loose.Name, WindowKind: model.WindowFixed,
		WindowSizeMS: model.HourMS, LimitCount: 1, Mode: model.ModeEnforce})
	if len(d.Blocked) != 1 || d.Blocked[0].ThresholdID != loose.ID {
		t.Errorf("降低上限后应立即达到上限：%+v", d)
	}
}
