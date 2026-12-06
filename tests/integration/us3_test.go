package integration

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
	"tgw/tools/fakeupstream/fakeupstream"
)

// thresholdView 对应 contracts/dashboard-api.md 第 8 节的阈值对象（只列出测试用到的字段）。
type thresholdView struct {
	ID         int64            `json:"id"`
	OwnerType  model.OwnerType  `json:"ownerType"`
	OwnerID    int64            `json:"ownerId"`
	Name       string           `json:"name"`
	WindowKind model.WindowKind `json:"windowKind"`
	LimitCount int64            `json:"limitCount"`
	Usage      struct {
		Used      int64  `json:"used"`
		Remaining int64  `json:"remaining"`
		ResetAt   *int64 `json:"resetAt"`
	} `json:"usage"`
}

// AddThreshold 通过看板接口新增一条阈值。
func (e *Env) AddThreshold(body map[string]any) thresholdView {
	e.t.Helper()
	r := e.API(http.MethodPost, "/api/thresholds", body)
	if r.Status != http.StatusCreated {
		e.t.Fatalf("新增阈值失败：status=%d body=%s", r.Status, r.Body)
	}
	var v thresholdView
	e.decode(r, &v)
	return v
}

// thresholds 返回全部阈值及其用量。
func (e *Env) thresholds() []thresholdView {
	e.t.Helper()
	var out []thresholdView
	e.decode(e.API(http.MethodGet, "/api/thresholds", nil), &out)
	return out
}

// usedOf 返回某条阈值的当前已用量。
func (e *Env) usedOf(id int64) int64 {
	e.t.Helper()
	for _, t := range e.thresholds() {
		if t.ID == id {
			return t.Usage.Used
		}
	}
	e.t.Fatalf("找不到阈值 %d", id)
	return 0
}

// keyID 按明文找到对外 Key 的 id。
func keyID(e *Env, plaintext string) int64 {
	e.t.Helper()
	hint := crypto.Hint(plaintext)
	for id, k := range e.Snap.Load().Keys {
		if k.KeyHint == hint {
			return id
		}
	}
	e.t.Fatal("找不到这个 Key")
	return 0
}

func onKey(kid int64, name string, kind model.WindowKind, sizeMS, limit int64) map[string]any {
	return map[string]any{"ownerType": "issued_key", "ownerId": kid, "name": name,
		"windowKind": kind, "windowSizeMs": sizeMS, "limitCount": limit}
}

func onUpstream(uid int64, name string, kind model.WindowKind, sizeMS, limit int64) map[string]any {
	return map[string]any{"ownerType": "upstream", "ownerId": uid, "name": name,
		"windowKind": kind, "windowSizeMs": sizeMS, "limitCount": limit}
}

// solo 建一个只有一个成员的 token group，返回假上游、上游 id、Key 明文。单成员组的行为是确定的。
func (e *Env) solo(modelName string) (*Fake, int64, string) {
	e.t.Helper()
	f := e.FakeUpstream(modelName, fakeupstream.ProtoOpenAI)
	uid := e.AddUpstream(modelName, f.URL(), model.ProtocolOpenAI, modelFake)
	g := e.AddGroup(modelName, Member{Upstream: uid, Model: modelFake})
	_, key := e.AddKey("key-"+modelName, g)
	return f, uid, key
}

// tryChat 发起一次调用并返回状态码；出错时返回 0。可以在并发协程里调用。
func (e *Env) tryChat(key, modelName string) int {
	req, err := http.NewRequest(http.MethodPost, e.Server.URL+"/v1/chat/completions",
		strings.NewReader(string(e.json(map[string]any{"model": modelName, "max_tokens": 8,
			"messages": []map[string]string{{"role": "user", "content": "hi"}}}))))
	if err != nil {
		return 0
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := e.Client.Do(req)
	if err != nil {
		return 0
	}
	resp.Body.Close()
	return resp.StatusCode
}

// retrySeconds 返回 429 / 503 响应头 Retry-After 的秒数。
func retrySeconds(r Resp) int64 {
	n, _ := strconv.ParseInt(retryAfter(r), 10, 64)
	return n
}

// TestUS3ThresholdOnKey 对应 User Story 3 场景 1、2、7、9、10：对外 Key 上的阈值。
func TestUS3ThresholdOnKey(t *testing.T) {
	e := New(t)
	f, _, key := e.solo("quota")
	th := e.AddThreshold(onKey(keyID(e, key), "5 小时 3 次", model.WindowFixed, 5*model.HourMS, 3))

	// 场景 1：前 3 次成功，之后被拒绝：429、说明命中的阈值与可重试时间，并且不产生上游请求（场景 9）。
	for i := 0; i < 3; i++ {
		e.wants(e.Chat(key, "quota", false), http.StatusOK, "额度内的调用")
	}
	hits := f.Requests()
	r := e.Chat(key, "quota", false)
	body := e.wants(r, http.StatusTooManyRequests, "超过上限的调用")
	if code := errorCode(body); code != "threshold_exceeded" || !strings.Contains(body, "5 小时 3 次") {
		t.Errorf("拒绝响应应说明命中的阈值：%s", body)
	}
	if retrySeconds(r) <= 0 || retrySeconds(r) > 5*3600 {
		t.Errorf("应带合适的 Retry-After（秒）：%v", r.Header)
	}
	if r.Header.Get("X-Tgw-Reason") != "threshold" || r.Header.Get("X-Tgw-Reset-At") == "" {
		t.Errorf("阈值拒绝应带 X-Tgw-Reason 与 X-Tgw-Reset-At：%v", r.Header)
	}
	if r.Header.Get("x-should-retry") != "" {
		t.Error("达到阈值是可重试的，不应带 x-should-retry: false")
	}
	if f.Requests() != hits {
		t.Error("被阈值拒绝的调用不应产生上游请求")
	}
	if call := e.lastDetail(); call.Outcome != model.OutcomeRejectedThreshold || call.HTTPStatus != 429 || len(call.Attempts) != 0 {
		t.Errorf("应记为被阈值拒绝：%+v", call)
	}
	for i := 0; i < 5; i++ {
		e.wants(e.Chat(key, "quota", false), http.StatusTooManyRequests, "超过上限的调用")
	}
	if got := e.usedOf(th.ID); got != 3 {
		t.Errorf("被拒绝的调用不应计入，已用量应为 3，得到 %d", got)
	}

	// 场景 10：修改阈值后立即生效，已用量保留；上限改到已用量之下时立即视为达到上限。
	e.wants(e.API(http.MethodPatch, idPath("/api/thresholds/", th.ID, ""), map[string]any{"limitCount": 10}),
		http.StatusOK, "把上限改到 10")
	for i := 0; i < 7; i++ {
		e.wants(e.Chat(key, "quota", false), http.StatusOK, "新上限内的调用")
	}
	if got := e.usedOf(th.ID); got != 10 {
		t.Errorf("已用量应保留并累加到 10，得到 %d", got)
	}
	e.wants(e.API(http.MethodPatch, idPath("/api/thresholds/", th.ID, ""), map[string]any{"limitCount": 20}),
		http.StatusOK, "上限改到 20")
	e.wants(e.Chat(key, "quota", false), http.StatusOK, "上限 20 内的调用")
	e.wants(e.API(http.MethodPatch, idPath("/api/thresholds/", th.ID, ""), map[string]any{"limitCount": 5}),
		http.StatusOK, "把上限改到已用量之下")
	e.wants(e.Chat(key, "quota", false), http.StatusTooManyRequests, "上限低于已用量")
	e.wants(e.API(http.MethodDelete, idPath("/api/thresholds/", th.ID, ""), nil), http.StatusOK, "删除阈值")
	e.wants(e.Chat(key, "quota", false), http.StatusOK, "删除阈值后恢复")
}

// TestUS3ConcurrentNoOvershoot 对应场景 2：100 个并发请求争抢最后 1 个额度，恰好 1 个成功（规格 FR-030）。
func TestUS3ConcurrentNoOvershoot(t *testing.T) {
	e := New(t)
	_, _, key := e.solo("concurrent")
	th := e.AddThreshold(onKey(keyID(e, key), "100 次", model.WindowSliding, model.HourMS, 100))
	for i := 0; i < 99; i++ {
		if code := e.tryChat(key, "concurrent"); code != http.StatusOK {
			t.Fatalf("第 %d 次调用应成功，得到 %d", i, code)
		}
	}
	var wg sync.WaitGroup
	statuses := make([]int, 100)
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			statuses[i] = e.tryChat(key, "concurrent")
		}(i)
	}
	wg.Wait()
	ok, rejected, other := 0, 0, 0
	for _, s := range statuses {
		switch s {
		case http.StatusOK:
			ok++
		case http.StatusTooManyRequests:
			rejected++
		default:
			other++
		}
	}
	if ok != 1 || rejected != 99 || other != 0 {
		t.Errorf("100 个并发争抢 1 个额度：成功 %d、拒绝 %d、其他 %d，想要 1 / 99 / 0", ok, rejected, other)
	}
	if got := e.usedOf(th.ID); got != 100 {
		t.Errorf("已用量应恰好为 100，得到 %d", got)
	}
}

// TestUS3CountedOncePerCall 对应场景 7：一次调用内部的切换不重复计数。
func TestUS3CountedOncePerCall(t *testing.T) {
	e := New(t)
	a, _, ua, _, _, key := e.pair("coding-test")
	th := e.AddThreshold(onKey(keyID(e, key), "50 次", model.WindowFixed, model.HourMS, 50))
	a.Set(fakeupstream.ModeStatus500)
	for i := 0; i < 20; i++ {
		e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "带切换的调用")
	}
	switched := 0
	for _, c := range e.Calls() {
		if d := e.detail(c); d.Switched {
			switched++
		}
	}
	if switched == 0 {
		t.Fatal("测试前提不成立：应当出现过切换")
	}
	if got := e.usedOf(th.ID); got != 20 {
		t.Errorf("每次调用只应计 1 次（其中 %d 次发生过切换），已用量应为 20，得到 %d", switched, got)
	}
	_ = ua
}

// TestUS3RefundWhenUnavailable 对应场景 14：调用因组内全部成员下架而失败时，不占用对外 Key 的额度。
func TestUS3RefundWhenUnavailable(t *testing.T) {
	e := New(t)
	_, _, ua, ub, _, key := e.pair("coding-test")
	th := e.AddThreshold(onKey(keyID(e, key), "1 次", model.WindowFixed, model.HourMS, 1))
	e.wants(e.API(http.MethodPost, idPath("/api/upstreams/", ua, "/pin"), nil), http.StatusOK, "人工下架 A")
	e.wants(e.API(http.MethodPost, idPath("/api/upstreams/", ub, "/pin"), nil), http.StatusOK, "人工下架 B")
	e.wants(e.Chat(key, "coding-test", false), http.StatusServiceUnavailable, "没有可用成员")
	if got := e.usedOf(th.ID); got != 0 {
		t.Errorf("无成员可用而失败的调用不应占用额度，已用量应为 0，得到 %d", got)
	}
	e.wants(e.API(http.MethodPost, idPath("/api/upstreams/", ua, "/unpin"), nil), http.StatusOK, "人工上架 A")
	e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "额度内的调用")
	e.wants(e.Chat(key, "coding-test", false), http.StatusTooManyRequests, "额度已用完")
}

// TestUS3UpstreamThreshold 对应场景 6：上游的阈值达到上限 → 下架，流量由组内其他成员承接，窗口重置后自动上架。
func TestUS3UpstreamThreshold(t *testing.T) {
	e := New(t)
	a, _, ua, ub, _, key := e.pair("coding-test")
	th := e.AddThreshold(onUpstream(ua, "A 每天 2 次", model.WindowFixed, 24*model.HourMS, 2))

	// 先让 A 用掉它的额度：把 B 人工下架，组内只剩 A。
	e.wants(e.API(http.MethodPost, idPath("/api/upstreams/", ub, "/pin"), nil), http.StatusOK, "人工下架 B")
	start := e.Clock.Now()
	for i := 0; i < 2; i++ {
		e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "A 额度内的调用")
	}
	if a.Requests() != 2 {
		t.Fatalf("A 应收到 2 个请求，得到 %d", a.Requests())
	}
	// 第 3 次：A 的阈值已满，被下架；此时组内没有其他在架成员 → 503。
	r := e.Chat(key, "coding-test", false)
	e.wants(r, http.StatusServiceUnavailable, "A 额度用完且没有其他成员")
	if retrySeconds(r) <= 0 {
		t.Errorf("503 应带可重试提示：%v", r.Header)
	}
	rt := e.Runtime(ua)
	if rt.AutoState != model.AutoEjected || rt.EjectReason != model.ReasonThreshold || rt.RecoverAt == nil ||
		*rt.RecoverAt != start+24*model.HourMS {
		t.Errorf("A 应因阈值达到上限而下架到窗口重置时刻：%+v", rt)
	}
	if a.Requests() != 2 {
		t.Error("被阈值拒绝的调用不应到达上游 A")
	}
	// B 重新上架后由 B 承接，A 不再被请求。
	e.wants(e.API(http.MethodPost, idPath("/api/upstreams/", ub, "/unpin"), nil), http.StatusOK, "人工上架 B")
	for i := 0; i < 6; i++ {
		e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "B 承接的调用")
	}
	if a.Requests() != 2 {
		t.Error("A 的阈值未重置前不应被请求")
	}
	// 窗口重置后 A 自动上架（不经试探），并在新窗口里重新获得额度。
	e.Advance(24*time.Hour + time.Second)
	e.until("窗口重置后 A 重新承接调用", 40, func() bool {
		e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "窗口重置后的调用")
		return a.Requests() > 2
	})
	if rt := e.Runtime(ua); rt.AutoState != model.AutoServing || rt.InRecovery || rt.EjectReason != "" {
		t.Errorf("窗口重置后 A 应直接上架：%+v", rt)
	}
	if got := e.usedOf(th.ID); got != 1 {
		t.Errorf("新窗口里 A 的已用量应重新计数，得到 %d", got)
	}
	// 删除阈值：若上游因此下架，则解除下架。
	e.Advance(24 * time.Hour)
	e.wants(e.API(http.MethodDelete, idPath("/api/thresholds/", th.ID, ""), nil), http.StatusOK, "删除阈值")
}

// TestUS3WindowSemantics 对应场景 3、4、5：三种窗口语义在真实调用上的表现。
func TestUS3WindowSemantics(t *testing.T) {
	e := New(t)

	// 固定窗口（首次调用起算）：窗口结束后清零，与期间是否有调用无关。
	_, _, fkey := e.solo("fixed")
	e.AddThreshold(onKey(keyID(e, fkey), "固定窗口", model.WindowFixed, 5*model.HourMS, 1))
	e.wants(e.Chat(fkey, "fixed", false), http.StatusOK, "首次调用")
	e.wants(e.Chat(fkey, "fixed", false), http.StatusTooManyRequests, "窗口内超过上限")
	e.Advance(4 * time.Hour)
	r := e.Chat(fkey, "fixed", false)
	e.wants(r, http.StatusTooManyRequests, "窗口结束前")
	if retrySeconds(r) != 3600 {
		t.Errorf("可重试时间应是窗口结束时刻（还有 1 小时），得到 %d 秒", retrySeconds(r))
	}
	e.Advance(time.Hour + time.Second)
	e.wants(e.Chat(fkey, "fixed", false), http.StatusOK, "窗口结束后清零")

	// 滑动窗口：额度随时间逐步释放。
	_, _, skey := e.solo("sliding")
	e.AddThreshold(onKey(keyID(e, skey), "滑动窗口", model.WindowSliding, 5*model.HourMS, 3))
	t0 := e.Clock.Now()
	e.wants(e.Chat(skey, "sliding", false), http.StatusOK, "10:00")
	e.Advance(30 * time.Minute)
	e.wants(e.Chat(skey, "sliding", false), http.StatusOK, "10:30")
	e.Advance(30 * time.Minute)
	e.wants(e.Chat(skey, "sliding", false), http.StatusOK, "11:00")
	e.Advance(time.Minute)
	r = e.Chat(skey, "sliding", false)
	e.wants(r, http.StatusTooManyRequests, "最近 5 小时内已有 3 次")
	// 可重试时刻是最早一条在窗记录加窗口长度：11:01 距 15:00 还有 3 小时 59 分，向上取整。
	if want := int64(3*3600 + 59*60); retrySeconds(r) != want && retrySeconds(r) != want+1 {
		t.Errorf("可重试时间应为最早记录滑出窗口的时刻，得到 %d 秒", retrySeconds(r))
	}
	e.Clock.SetWall(time.UnixMilli(t0).Add(time.Duration(5*model.HourMS) * time.Millisecond).Add(time.Second))
	e.wants(e.Chat(skey, "sliding", false), http.StatusOK, "15:00 之后释放了一个额度")
	e.wants(e.Chat(skey, "sliding", false), http.StatusTooManyRequests, "释放的额度已用掉")
	e.Clock.SetWall(time.UnixMilli(t0).Add(330 * time.Minute).Add(time.Second))
	e.wants(e.Chat(skey, "sliding", false), http.StatusOK, "15:30 之后又释放一个额度")

	// 日历对齐：按指定时区的整点对齐。
	_, _, ckey := e.solo("calendar")
	e.AddThreshold(map[string]any{"ownerType": "issued_key", "ownerId": keyID(e, ckey), "name": "每小时 2 次",
		"windowKind": "calendar", "windowSizeMs": model.HourMS, "timezone": "Asia/Shanghai", "limitCount": 2})
	// 把时钟设到北京时间 10:30:00。
	shanghai := time.FixedZone("CST", 8*3600)
	e.Clock.SetWall(time.Date(2026, 12, 5, 10, 30, 0, 0, shanghai))
	e.wants(e.Chat(ckey, "calendar", false), http.StatusOK, "10:30")
	e.wants(e.Chat(ckey, "calendar", false), http.StatusOK, "10:31")
	r = e.Chat(ckey, "calendar", false)
	e.wants(r, http.StatusTooManyRequests, "本小时内已用完")
	if retrySeconds(r) != 1800 {
		t.Errorf("可重试时间应是下一个整点（还有 30 分钟），得到 %d 秒", retrySeconds(r))
	}
	e.Advance(29*time.Minute + 59*time.Second)
	r = e.Chat(ckey, "calendar", false)
	e.wants(r, http.StatusTooManyRequests, "10:59:59")
	if retrySeconds(r) != 1 {
		t.Errorf("距整点 1 秒时应提示 1 秒后重试，得到 %d", retrySeconds(r))
	}
	e.Advance(time.Second)
	e.wants(e.Chat(ckey, "calendar", false), http.StatusOK, "11:00:00 新的对齐窗口")

	// 每天：23:59 用完，次日 00:00 恢复。
	_, _, dkey := e.solo("daily")
	shanghai = time.FixedZone("CST", 8*3600)
	e.AddThreshold(map[string]any{"ownerType": "issued_key", "ownerId": keyID(e, dkey), "name": "每天 1 次",
		"windowKind": "calendar", "windowSizeMs": model.DayMS, "timezone": "Asia/Shanghai", "limitCount": 1})
	e.Clock.SetWall(time.Date(2026, 12, 5, 23, 59, 0, 0, shanghai))
	e.wants(e.Chat(dkey, "daily", false), http.StatusOK, "23:59")
	e.wants(e.Chat(dkey, "daily", false), http.StatusTooManyRequests, "当天已用完")
	e.Clock.SetWall(time.Date(2026, 12, 6, 0, 0, 0, 0, shanghai))
	e.wants(e.Chat(dkey, "daily", false), http.StatusOK, "次日 00:00")
}

// TestUS3ValidationObserveAndMultiple 覆盖校验、仅观察模式、多条阈值并存。
func TestUS3ValidationObserveAndMultiple(t *testing.T) {
	e := New(t)
	_, _, key := e.solo("vm")
	kid := keyID(e, key)

	// 校验：日历对齐的窗口长度必须能整除 24 小时且不超过一天；窗口长度是整分钟；上限大于 0。
	for name, body := range map[string]map[string]any{
		"7 小时的日历窗口": onKey(kid, "a", model.WindowCalendar, 7*model.HourMS, 1),
		"25 小时的日历窗口": {"ownerType": "issued_key", "ownerId": kid, "name": "b", "windowKind": "calendar",
			"windowSizeMs": 25 * model.HourMS, "limitCount": 1},
		"90 秒的窗口": onKey(kid, "c", model.WindowFixed, 90_000, 1),
		"上限为 0":   onKey(kid, "d", model.WindowFixed, model.MinuteMS, 0),
		"挂靠对象不存在": onKey(9999, "e", model.WindowFixed, model.MinuteMS, 1),
		"缺少必填字段":  {"ownerType": "issued_key", "ownerId": kid, "name": "f"},
	} {
		if r := e.API(http.MethodPost, "/api/thresholds", body); r.Status != http.StatusUnprocessableEntity && r.Status != http.StatusBadRequest {
			t.Errorf("%s：应被拒绝，得到 status=%d body=%s", name, r.Status, r.Body)
		}
	}

	// 仅观察模式：照常放行，并记录「本应拒绝」。
	observe := e.AddThreshold(map[string]any{"ownerType": "issued_key", "ownerId": kid, "name": "只观察",
		"windowKind": "fixed", "windowSizeMs": model.HourMS, "limitCount": 1, "mode": "observe"})
	for i := 0; i < 4; i++ {
		e.wants(e.Chat(key, "vm", false), http.StatusOK, "仅观察模式下的调用")
	}
	// 与拦截模式一样：达到上限之后的调用不再计数，只是不会被拒绝。
	if got := e.usedOf(observe.ID); got != 1 {
		t.Errorf("仅观察模式的已用量应为 1，得到 %d", got)
	}
	if !strings.Contains(e.Events(), "threshold_would_enforce") {
		t.Error("仅观察模式应记录「本应拒绝」事件")
	}
	e.wants(e.API(http.MethodDelete, idPath("/api/thresholds/", observe.ID, ""), nil), http.StatusOK, "删除观察阈值")

	// 多条阈值并存：任一条达到上限即拒绝，可重试时间取最早重置的那条。
	e.AddThreshold(onKey(kid, "宽松", model.WindowFixed, model.HourMS, 5))
	e.AddThreshold(onKey(kid, "紧凑", model.WindowFixed, 30*model.MinuteMS, 2))
	start := e.Clock.Now()
	for i := 0; i < 2; i++ {
		e.wants(e.Chat(key, "vm", false), http.StatusOK, "两条阈值内的调用")
	}
	r := e.Chat(key, "vm", false)
	body := e.wants(r, http.StatusTooManyRequests, "紧凑的阈值先达到上限")
	if !strings.Contains(body, "紧凑") || strings.Contains(body, "宽松") {
		t.Errorf("只应列出达到上限的那条阈值：%s", body)
	}
	if reset := r.Header.Get("X-Tgw-Reset-At"); reset != time.UnixMilli(start+30*model.MinuteMS).UTC().Format(time.RFC3339) {
		t.Errorf("可重试时间应取最早重置的阈值：得到 %s", reset)
	}

	// 保留期不得短于在用阈值的窗口长度（规格 FR-060）。
	var cur model.Settings
	e.decode(e.API(http.MethodGet, "/api/settings", nil), &cur)
	e.AddThreshold(onKey(kid, "一周", model.WindowSliding, 7*model.DayMS, 100))
	r = e.API(http.MethodPut, "/api/settings", map[string]any{"logRetentionDays": 3})
	if r.Status != http.StatusUnprocessableEntity {
		t.Errorf("保留期短于阈值窗口时应返回 422，得到 %d %s", r.Status, r.Body)
	}
	e.wants(e.API(http.MethodPut, "/api/settings", map[string]any{"logRetentionDays": 30}), http.StatusOK, "保留期足够长")
}
