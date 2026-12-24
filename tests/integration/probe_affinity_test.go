package integration

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/internal/probe"
	"tgw/tools/fakeupstream/fakeupstream"
)

type probeModelResult struct {
	Model string `json:"model"`
	OK    bool   `json:"ok"`
}

type probeResult struct {
	OK         bool               `json:"ok"`
	Status     int                `json:"status"`
	DurationMS int64              `json:"durationMs"`
	ErrorHint  string             `json:"errorHint"`
	Results    []probeModelResult `json:"results"`
}

// probe 对一个上游做立即检测。
func (e *Env) probe(uid int64) probeResult {
	e.t.Helper()
	var r probeResult
	e.decode(e.API(http.MethodPost, idPath("/api/upstreams/", uid, "/probe"), nil), &r)
	return r
}

// TestUS8Probe 对应 User Story 8 场景 1、4 与规格 FR-025：立即检测。
func TestUS8Probe(t *testing.T) {
	e := New(t)
	f, uid, key := e.solo("p")
	_ = key

	// 正常上游：探测成功，返回结果与消耗，并记入调用日志且标记为探测。
	r := e.probe(uid)
	if !r.OK || r.Status != http.StatusOK || r.DurationMS < 0 {
		t.Errorf("探测应当成功：%+v", r)
	}
	call := e.lastDetail()
	if !call.IsProbe || call.Outcome != model.OutcomeSuccess || call.InputTokens == nil || *call.InputTokens == 0 {
		t.Errorf("探测应记入调用日志、标记为探测并带用量：%+v", call)
	}
	if f.Requests() != 1 {
		t.Errorf("探测应向上游发 1 个请求，得到 %d", f.Requests())
	}

	// 上游故障：探测失败并记一次失败信号；连续 3 次后下架。
	f.Set(fakeupstream.ModeStatus500)
	for i := 0; i < 3; i++ {
		if r := e.probe(uid); r.OK || r.Status != http.StatusInternalServerError || r.ErrorHint == "" {
			t.Errorf("第 %d 次探测应失败并带错误摘要：%+v", i+1, r)
		}
	}
	if rt := e.Runtime(uid); rt.AutoState != model.AutoEjected || rt.EjectReason != model.ReasonFailure || rt.ConsecutiveFailures != 3 {
		t.Errorf("3 次失败的探测应让上游下架：%+v", rt)
	}

	// 冷却结束后探测成功：上架并进入恢复期，不需要等真实流量。
	f.Set(fakeupstream.ModeOK)
	e.Advance(36 * time.Second)
	if r := e.probe(uid); !r.OK {
		t.Errorf("冷却结束后的探测应成功：%+v", r)
	}
	if rt := e.Runtime(uid); rt.AutoState != model.AutoServing || !rt.InRecovery || rt.LastRequestOK == nil || !*rt.LastRequestOK {
		t.Errorf("探测成功应使冷却结束的成员上架：%+v", rt)
	}

	// 凭据失效：探测发现 401 → 立即下架并标记需人工处理，结果里带上上游的错误摘要。
	f.Set(fakeupstream.ModeAuth401)
	if r := e.probe(uid); r.OK || r.Status != http.StatusUnauthorized {
		t.Errorf("凭据失效时探测应失败：%+v", r)
	}
	rt := e.Runtime(uid)
	if rt.AutoState != model.AutoEjected || rt.EjectReason != model.ReasonCredential || !rt.NeedsManual || rt.RecoverAt != nil {
		t.Errorf("凭据失效应下架并标记需人工处理：%+v", rt)
	}
	// 看板能看到上游返回的错误文案。
	var ups []struct {
		Runtime struct {
			LastErrorHint string `json:"lastErrorHint"`
			NeedsManual   bool   `json:"needsManual"`
		} `json:"runtime"`
	}
	e.decode(e.API(http.MethodGet, "/api/upstreams", nil), &ups)
	if !ups[0].Runtime.NeedsManual || ups[0].Runtime.LastErrorHint == "" {
		t.Errorf("看板应显示需人工处理与上游错误摘要：%+v", ups[0].Runtime)
	}
	// 人工上架后恢复。
	e.wants(e.API(http.MethodPost, idPath("/api/upstreams/", uid, "/relist"), nil), http.StatusOK, "解除标记")
	f.Set(fakeupstream.ModeOK)
	if rt := e.Runtime(uid); rt.AutoState != model.AutoServing || rt.NeedsManual {
		t.Errorf("解除标记后应上架：%+v", rt)
	}
}

// TestUS8ProbeThresholds 探测计入被探测上游的阈值，不计入任何对外 Key 的阈值。
func TestUS8ProbeThresholds(t *testing.T) {
	e := New(t)
	f, uid, key := e.solo("pt")
	onUp := e.AddThreshold(onUpstream(uid, "每小时 1 次", model.WindowFixed, model.HourMS, 1))
	onK := e.AddThreshold(onKey(keyID(e, key), "Key 的阈值", model.WindowFixed, model.HourMS, 100))

	if r := e.probe(uid); !r.OK {
		t.Fatalf("第一次探测应成功：%+v", r)
	}
	r := e.probe(uid)
	if r.OK || r.Status != http.StatusTooManyRequests || !strings.Contains(r.ErrorHint, "阈值") {
		t.Errorf("上游的阈值已满时不应发起探测：%+v", r)
	}
	if rt := e.Runtime(uid); rt.EjectReason != model.ReasonThreshold {
		t.Errorf("上游应因阈值达到上限而下架：%+v", rt)
	}
	if f.Requests() != 1 {
		t.Errorf("阈值已满后不应再请求上游，得到 %d", f.Requests())
	}
	if got := e.usedOf(onUp.ID); got != 1 {
		t.Errorf("探测应计入上游的阈值，已用量应为 1，得到 %d", got)
	}
	if got := e.usedOf(onK.ID); got != 0 {
		t.Errorf("探测不应计入对外 Key 的阈值，得到 %d", got)
	}
	call := e.lastDetail()
	if !call.IsProbe || call.Outcome != model.OutcomeRejectedThreshold {
		t.Errorf("阈值已满的探测应记为被阈值拒绝：%+v", call)
	}
}

// TestUS8Scheduler 周期巡检：只探测「冷却已结束、等待试探」的成员；关闭时不发任何请求。
func TestUS8Scheduler(t *testing.T) {
	e := New(t)
	f, uid, key := e.solo("ps")
	setProbe := func(enabled bool, intervalMS int64) {
		e.t.Helper()
		ctx := context.Background()
		st, err := e.Store.GetSettings(ctx)
		if err != nil {
			e.t.Fatal(err)
		}
		st.Probe = model.ProbeSettings{Enabled: enabled, IntervalMS: intervalMS}
		if err := e.Store.SetSettings(ctx, st); err != nil {
			e.t.Fatal(err)
		}
		if err := e.Admin.Reload(ctx); err != nil {
			e.t.Fatal(err)
		}
	}
	scheduler := probe.NewScheduler(e.Prober, e.Snap, e.Health, e.Clock)
	t.Cleanup(scheduler.Stop)

	// 让上游因故障下架，然后冷却结束。
	eject := func() {
		e.t.Helper()
		f.Set(fakeupstream.ModeStatus500)
		e.until("上游因故障下架", 10, func() bool {
			e.wants(e.Chat(key, "ps", false), http.StatusBadGateway, "失败的调用")
			return e.Runtime(uid).AutoState == model.AutoEjected
		})
		f.Set(fakeupstream.ModeOK)
		e.Advance(36 * time.Second)
	}

	// 巡检开启：很短的间隔之后，上游被探测并重新上架。
	eject()
	setProbe(true, 20)
	scheduler.Reconfigure(context.Background())
	e.until("巡检探测后上游重新上架", 200, func() bool {
		time.Sleep(20 * time.Millisecond)
		return e.Runtime(uid).AutoState == model.AutoServing
	})
	if rt := e.Runtime(uid); !rt.InRecovery || rt.LastRequestAt == nil {
		t.Errorf("巡检的成功探测应让上游上架并记录最近请求时间：%+v", rt)
	}
	scheduler.Stop()

	// 巡检关闭：没有流量时不会向上游发任何请求。
	eject()
	setProbe(false, 20)
	scheduler.Reconfigure(context.Background())
	before := f.Requests()
	time.Sleep(250 * time.Millisecond)
	if f.Requests() != before {
		t.Errorf("巡检关闭时不应发请求：之前 %d 次，之后 %d 次", before, f.Requests())
	}
	if rt := e.Runtime(uid); rt.AutoState == model.AutoEjected {
		t.Log("上游仍在等待试探（符合预期：巡检关闭）")
	}
}

// TestLastRequestShownOnDashboard 对应规格 FR-062 与 tasks.md T095 的 Checkpoint：
// 真实调用把上游打下架后，看板接口给出的最近请求结果是这次失败，而不是更早的手动检测结果。
func TestLastRequestShownOnDashboard(t *testing.T) {
	e := New(t)
	f, uid, key := e.solo("lr")
	type runtimeView struct {
		LastRequestAt      *int64  `json:"lastRequestAt"`
		LastRequestOk      *bool   `json:"lastRequestOk"`
		LastRequestOutcome *string `json:"lastRequestOutcome"`
	}
	view := func() runtimeView {
		e.t.Helper()
		var ups []struct {
			Runtime runtimeView `json:"runtime"`
		}
		e.decode(e.API(http.MethodGet, "/api/upstreams", nil), &ups)
		if len(ups) != 1 {
			e.t.Fatalf("应恰好列出一个上游，得到 %d", len(ups))
		}
		return ups[0].Runtime
	}
	if v := view(); v.LastRequestAt != nil || v.LastRequestOk != nil || v.LastRequestOutcome != nil {
		t.Fatalf("从未被请求的上游不应有最近请求结果：%+v", v)
	}

	// 真实调用成功。
	e.wants(e.Chat(key, "lr", false), http.StatusOK, "成功的调用")
	if v := view(); v.LastRequestAt == nil || v.LastRequestOk == nil || !*v.LastRequestOk || *v.LastRequestOutcome != "success" {
		t.Errorf("成功的调用应写入最近请求结果：%+v", v)
	}

	// 手动检测是更早的一次记录；随后的真实流量要覆盖它。
	e.Advance(time.Minute)
	if r := e.probe(uid); !r.OK {
		t.Fatalf("检测应成功：%+v", r)
	}
	e.Advance(time.Minute)

	// 真实调用把上游打下架（单成员组，三次失败后下架）。
	f.Set(fakeupstream.ModeStatus500)
	e.until("上游因故障下架", 10, func() bool {
		e.wants(e.Chat(key, "lr", false), http.StatusBadGateway, "失败的调用")
		return e.Runtime(uid).AutoState == model.AutoEjected
	})
	v := view()
	if v.LastRequestAt == nil || v.LastRequestOk == nil || *v.LastRequestOk || *v.LastRequestOutcome != "failure" {
		t.Errorf("真实流量下架后，最近请求结果应是这次失败而不是更早的检测：%+v", v)
	}
	last := e.LastCall()
	if v.LastRequestAt != nil && last.Attempts != nil && len(last.Attempts) > 0 {
		if got, want := *v.LastRequestAt, last.Attempts[len(last.Attempts)-1].FinishedAt; got != want {
			t.Errorf("最近请求时刻应是最后一次尝试的结束时刻：得到 %d，应为 %d", got, want)
		}
	}

	// 调用方请求错误不覆盖上一条记录：换成一个总是返回 400 的上游，再发一次调用。
	bad := e.Custom("bad", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"message":"messages: required","type":"invalid_request_error"}}`)
	})
	ubad := e.AddUpstream("bad", bad.URL(), model.ProtocolOpenAI, modelFake)
	gbad := e.AddGroup("lr-bad", Member{Upstream: ubad, Model: modelFake})
	_, kbad := e.AddKey("key-lr-bad", gbad)
	viewOf := func(name string) runtimeView {
		e.t.Helper()
		var ups []struct {
			Name    string      `json:"name"`
			Runtime runtimeView `json:"runtime"`
		}
		e.decode(e.API(http.MethodGet, "/api/upstreams", nil), &ups)
		for _, u := range ups {
			if u.Name == name {
				return u.Runtime
			}
		}
		e.t.Fatalf("没有列出上游 %s", name)
		return runtimeView{}
	}
	if v := viewOf("bad"); v.LastRequestAt != nil || v.LastRequestOk != nil || v.LastRequestOutcome != nil {
		t.Fatalf("从未被请求的上游不应有最近请求结果：%+v", v)
	}
	e.wants(e.Chat(kbad, "lr-bad", false), http.StatusBadRequest, "被上游拒绝的请求")
	if v := viewOf("bad"); v.LastRequestAt != nil || v.LastRequestOk != nil || v.LastRequestOutcome != nil {
		t.Errorf("调用方请求错误不应写入最近请求结果：%+v", v)
	}
}

// TestUS9SessionAffinity 对应 User Story 9：同一会话的连续调用落在同一个上游，该成员下架时照常切换。
func TestUS9SessionAffinity(t *testing.T) {
	e := New(t)
	a, b, ua, ub, _, key := e.pair("coding-test")
	hdr := map[string]string{"x-session-id": "session-abc"}

	callWith := func(h map[string]string) *model.Call {
		e.t.Helper()
		e.wants(e.Raw(http.MethodPost, "/v1/chat/completions", key, e.json(map[string]any{
			"model": "coding-test", "max_tokens": 8,
			"messages": []map[string]string{{"role": "user", "content": "hi"}}}), h), http.StatusOK, "带会话标识的调用")
		return e.lastDetail()
	}
	chosen := callWith(hdr).Attempts[0].UpstreamID
	for i := 0; i < 15; i++ {
		if got := callWith(hdr).Attempts[0].UpstreamID; got != chosen {
			t.Fatalf("同一会话的第 %d 次调用落在了别的上游上：先 %d，后 %d", i+2, chosen, got)
		}
	}
	other := ua
	if chosen == ua {
		other = ub
	}
	// 没有会话标识时流量在两个成员之间分散。
	for i := 0; i < 30; i++ {
		callWith(nil)
	}
	if a.Requests() == 0 || b.Requests() == 0 {
		t.Errorf("没有会话标识时两个成员都应有流量：A=%d B=%d", a.Requests(), b.Requests())
	}
	// 粘滞的成员被人工下架后，同一会话照常切换到其他成员。
	e.wants(e.API(http.MethodPost, idPath("/api/upstreams/", chosen, "/pin"), nil), http.StatusOK, "人工下架粘滞的成员")
	for i := 0; i < 3; i++ {
		after := callWith(hdr)
		if i == 0 && (after.SwitchReason != "pinned_off" || !after.AffinityChanged) {
			t.Fatalf("人工下架切换记录错误 %+v", after)
		}
		if got := after.Attempts[0].UpstreamID; got != other {
			t.Errorf("粘滞的成员下架后应切换到另一个成员：得到 %d", got)
		}
	}
	// 会话标识也可以放在 Anthropic 请求体的 metadata.user_id 里。
	_, akey := e.anthropicGroup("aff", e.FakeUpstream("A9", fakeupstream.ProtoAnthropic), e.FakeUpstream("B9", fakeupstream.ProtoAnthropic))
	first := 0
	for i := 0; i < 12; i++ {
		e.wants(e.Raw(http.MethodPost, "/v1/messages", akey, e.json(map[string]any{
			"model": "aff", "max_tokens": 8, "metadata": map[string]string{"user_id": "user_42_session_xyz-1"},
			"messages": []map[string]string{{"role": "user", "content": "hi"}}}), nil), http.StatusOK, "metadata 里的会话标识")
		if i == 0 {
			first = int(e.lastDetail().Attempts[0].UpstreamID)
		} else if got := int(e.lastDetail().Attempts[0].UpstreamID); got != first {
			t.Errorf("metadata.user_id 里的会话标识也应粘滞：先 %d，后 %d", first, got)
		}
	}
}
