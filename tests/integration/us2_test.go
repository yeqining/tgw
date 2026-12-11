package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/tools/fakeupstream/fakeupstream"
)

// 选路是加权随机的。测试不依赖具体选中了谁，而是用 until 等待「出现了想要的那种排列」，
// 再对结果做确定性的断言。

// until 反复执行直到条件满足；超过 max 次仍未满足则判定失败。
func (e *Env) until(what string, max int, cond func() bool) {
	e.t.Helper()
	for i := 0; i < max; i++ {
		if cond() {
			return
		}
	}
	e.t.Fatalf("等待「%s」出现，但 %d 次之后仍未出现", what, max)
}

// SetHealth 修改健康判定的全局默认值。
func (e *Env) SetHealth(fn func(h *model.HealthSettings)) {
	e.t.Helper()
	var cur model.Settings
	e.decode(e.API(http.MethodGet, "/api/settings", nil), &cur)
	fn(&cur.Health)
	if r := e.API(http.MethodPut, "/api/settings", map[string]any{"health": cur.Health}); r.Status != http.StatusOK {
		e.t.Fatalf("保存设置失败：status=%d body=%s", r.Status, r.Body)
	}
}

// errorCode 从 TGW 生成的错误响应里取出错误码。
func errorCode(body string) string {
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	json.Unmarshal([]byte(body), &env)
	return env.Error.Code
}

// retryAfter 返回 429 / 503 响应头里的可重试秒数。
func retryAfter(r Resp) string { return r.Header.Get("Retry-After") }

func idPath(prefix string, id int64, suffix string) string {
	return prefix + strconv.FormatInt(id, 10) + suffix
}

// distinctUpstreams 报告一次调用的各次尝试是否落在了不同的上游上（规格 User Story 2 场景 9）。
func distinctUpstreams(c *model.Call) bool {
	seen := map[int64]bool{}
	for _, a := range c.Attempts {
		if seen[a.UpstreamID] {
			return false
		}
		seen[a.UpstreamID] = true
	}
	return true
}

// detail 取一条调用记录及其尝试。
func (e *Env) detail(c *model.Call) *model.Call {
	e.t.Helper()
	d, err := e.Store.GetCall(context.Background(), c.RequestID)
	if err != nil {
		e.t.Fatal(err)
	}
	return d
}

// Events 返回事件视图的 JSON 文本。健康状态的落盘是异步的，先等它完成。
func (e *Env) Events() string {
	e.t.Helper()
	e.Health.Drain()
	return e.wants(e.API(http.MethodGet, "/api/events", nil), http.StatusOK, "事件")
}

// lastDetail 取最后一次调用及其尝试。
func (e *Env) lastDetail() *model.Call { return e.detail(e.LastCall()) }

// TestUS2FailoverBeforeContent 对应场景 1、2、9：上游在返回任何内容之前失败时无感切换，连续失败后下架。
func TestUS2FailoverBeforeContent(t *testing.T) {
	e := New(t)
	a, _, ua, ub, _, key := e.pair("coding-test")
	a.Set(fakeupstream.ModeStatus500)

	// 场景 1：选中 A、A 失败 → 改投 B 并成功，调用方看到的是一次正常响应。
	var call *model.Call
	e.until("一次先选 A 后切到 B 的调用", 40, func() bool {
		e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "切换后的调用")
		call = e.lastDetail()
		return call.Switched
	})
	if len(call.Attempts) != 2 || call.Attempts[0].UpstreamID != ua || call.Attempts[1].UpstreamID != ub ||
		call.Attempts[0].Outcome != model.AttemptFailure || call.Attempts[1].Outcome != model.AttemptSuccess {
		t.Errorf("调用日志应记录 A 失败后改投 B：%+v", call.Attempts)
	}
	if call.Attempts[0].HTTPStatus == nil || *call.Attempts[0].HTTPStatus != 500 {
		t.Errorf("应记录上游返回的状态码：%+v", call.Attempts[0])
	}
	if !distinctUpstreams(call) {
		t.Error("同一次调用里失败过的成员不应再被选中（场景 9）")
	}

	// 场景 2：A 连续 3 次被记为失败后下架，之后的调用不再选中它。
	e.until("A 因连续失败被下架", 80, func() bool {
		e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "A 下架之前的调用")
		return e.Runtime(ua).AutoState == model.AutoEjected
	})
	rt := e.Runtime(ua)
	if rt.EjectReason != model.ReasonFailure || rt.ConsecutiveFailures != 3 || rt.EjectedAt == nil || rt.NeedsManual {
		t.Errorf("A 应因故障下架并记录开始时间：%+v", rt)
	}
	hits := a.Requests()
	for i := 0; i < 12; i++ {
		e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "A 下架期间的调用")
	}
	if a.Requests() != hits {
		t.Errorf("A 下架期间不应再被请求：之前 %d 次，之后 %d 次", hits, a.Requests())
	}
	for _, c := range e.Calls() {
		if d := e.detail(c); !distinctUpstreams(d) {
			t.Errorf("同一次调用不应重复尝试同一个上游：%+v", d.Attempts)
		}
	}

	// 看板接口能看到 A 的状态、原因、开始时间与预计恢复时间。
	var ups []struct {
		Runtime struct {
			EffectiveState string `json:"effectiveState"`
			Reason         string `json:"reason"`
			Since          *int64 `json:"since"`
			RecoverAt      *int64 `json:"recoverAt"`
		} `json:"runtime"`
	}
	e.decode(e.API(http.MethodGet, "/api/upstreams", nil), &ups)
	if ups[0].Runtime.EffectiveState != "ejected" || ups[0].Runtime.Reason != "failure" ||
		ups[0].Runtime.Since == nil || ups[0].Runtime.RecoverAt == nil {
		t.Errorf("看板应显示 A 已下架及原因、时间：%+v", ups[0].Runtime)
	}
}

// TestUS2AttemptCap 对应场景 10：一次调用最多尝试 3 个不同成员。
func TestUS2AttemptCap(t *testing.T) {
	e := New(t)
	ms := []Member{}
	for _, name := range []string{"A", "B", "C", "D"} {
		f := e.FakeUpstream(name, fakeupstream.ProtoOpenAI)
		f.Set(fakeupstream.ModeStatus500)
		ms = append(ms, Member{Upstream: e.AddUpstream(name, f.URL(), model.ProtocolOpenAI, modelFake), Model: modelFake})
	}
	g := e.AddGroup("four", ms...)
	_, key := e.AddKey("k", g)
	body := e.wants(e.Chat(key, "four", false), http.StatusBadGateway, "全部失败")
	if code := errorCode(body); code != "upstream_failed" {
		t.Errorf("全部尝试失败应返回 upstream_failed，得到 %q", code)
	}
	call := e.lastDetail()
	if len(call.Attempts) != 3 || call.Outcome != model.OutcomeFailed || call.Switched || !distinctUpstreams(call) {
		t.Errorf("应恰好尝试 3 个不同的成员：%+v", call)
	}
}

// TestUS2CallerErrorAndMidstream 对应场景 5、6：调用方请求错误原样返回、流中途失败不重放。
func TestUS2CallerErrorAndMidstream(t *testing.T) {
	e := New(t)
	const badBody = `{"error":{"message":"max_tokens: Field required","type":"invalid_request_error","param":"max_tokens","code":null}}`
	x := e.Custom("bad", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, badBody)
	})
	ux := e.AddUpstream("bad", x.URL(), model.ProtocolOpenAI, modelFake)
	b := e.FakeUpstream("B", fakeupstream.ProtoOpenAI)
	ub := e.AddUpstream("B", b.URL(), model.ProtocolOpenAI, modelFake)
	g := e.AddGroup("caller-err", Member{Upstream: ux, Model: modelFake}, Member{Upstream: ub, Model: modelFake})
	_, key := e.AddKey("k", g)

	// 场景 5：请求本身不合法 → 错误原样返回，不切换到其他成员，上游不记失败。
	var got Resp
	var call *model.Call
	e.until("一次由 bad 上游返回 400 的调用", 40, func() bool {
		got = e.Chat(key, "caller-err", false)
		if got.Status != http.StatusBadRequest {
			return false
		}
		call = e.lastDetail()
		return true
	})
	if strings.TrimSpace(string(got.Body)) != badBody {
		t.Errorf("调用方错误应原样返回：%s", got.Body)
	}
	if call.Outcome != model.OutcomeCallerError || call.HTTPStatus != 400 || len(call.Attempts) != 1 || call.Switched {
		t.Errorf("调用方请求错误不应切换到其他成员：%+v", call)
	}
	if rt := e.Runtime(ux); rt.ConsecutiveFailures != 0 || rt.AutoState != model.AutoServing {
		t.Errorf("调用方错误不应计入上游健康：%+v", rt)
	}

	// 场景 6：流式响应输出到一半后上游中断 → 以协议约定的错误结束，不重放。
	m := e.FakeUpstream("mid", fakeupstream.ProtoOpenAI)
	m.Set(fakeupstream.ModeMidFail)
	um := e.AddUpstream("mid", m.URL(), model.ProtocolOpenAI, modelFake)
	gm := e.AddGroup("mid-fail", Member{Upstream: um, Model: modelFake})
	_, mkey := e.AddKey("mkey", gm)
	r := e.Chat(mkey, "mid-fail", true)
	body := e.wants(r, http.StatusOK, "流中途失败")
	if !strings.Contains(body, "upstream_disconnected") || strings.Contains(body, "[DONE]") {
		t.Errorf("应以流内错误数据段结束且不发 [DONE]：%q", body)
	}
	if n := count(body, "upstream_disconnected"); n != 1 {
		t.Errorf("错误数据段只应出现一次：%q", body)
	}
	if m.Requests() != 1 {
		t.Errorf("已经开始输出的流不应重放，上游只应收到 1 个请求，得到 %d", m.Requests())
	}
	if call := e.lastDetail(); call.Outcome != model.OutcomeMidstreamFailure || call.HTTPStatus != 200 ||
		call.Attempts[0].Outcome != model.AttemptMidstreamFailure {
		t.Errorf("应记为流中途失败：%+v", call)
	}
	if rt := e.Runtime(um); rt.ConsecutiveFailures != 1 {
		t.Errorf("流中途失败应记一次失败信号：%+v", rt)
	}
}

// TestUS2TransportFailures 覆盖连接失败、响应超时、200 之后紧跟错误事件：都发生在输出之前，可以切换。
func TestUS2TransportFailures(t *testing.T) {
	e := New(t)
	dead := e.AddUpstream("dead", e.DeadPort(), model.ProtocolOpenAI, modelFake) // 连不上
	e.SetHealth(func(h *model.HealthSettings) { h.StreamFirstByteTimeoutMS = 1000; h.NonStreamTotalTimeoutMS = 1000 })
	slow := e.Custom("slow", func(w http.ResponseWriter, r *http.Request) { // 迟迟不返回响应头
		io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	})
	us := e.AddUpstream("slow", slow.URL(), model.ProtocolOpenAI, modelFake)
	inband := e.Custom("inband", func(w http.ResponseWriter, _ *http.Request) { // 200 之后、内容之前就是错误事件
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, "data: {\"error\":{\"message\":\"boom\",\"type\":\"server_error\",\"code\":\"server_error\"}}\n\n")
	})
	ui := e.AddUpstream("inband", inband.URL(), model.ProtocolOpenAI, modelFake)
	b := e.FakeUpstream("B", fakeupstream.ProtoOpenAI)
	ub := e.AddUpstream("B", b.URL(), model.ProtocolOpenAI, modelFake)
	g := e.AddGroup("transport", Member{Upstream: dead, Model: modelFake}, Member{Upstream: us, Model: modelFake},
		Member{Upstream: ui, Model: modelFake}, Member{Upstream: ub, Model: modelFake})
	_, key := e.AddKey("k", g)

	for i := 0; i < 12; i++ {
		r := e.Chat(key, "transport", false)
		if r.Status != http.StatusOK && r.Status != http.StatusBadGateway {
			t.Fatalf("意外的状态码 %d：%s", r.Status, r.Body)
		}
	}
	for _, c := range e.Calls() {
		d := e.detail(c)
		if !distinctUpstreams(d) {
			t.Errorf("同一次调用不应重复尝试同一个上游：%+v", d.Attempts)
		}
	}
	for _, id := range []int64{dead, us, ui} {
		if rt := e.Runtime(id); rt.ConsecutiveFailures == 0 && rt.AutoState == model.AutoServing {
			t.Errorf("有问题的上游 %d 应当积累失败或被下架：%+v", id, rt)
		}
	}
	if rt := e.Runtime(ub); rt.ConsecutiveFailures != 0 || rt.AutoState != model.AutoServing {
		t.Errorf("B 不应有失败记录：%+v", rt)
	}
}

// TestUS2AllDownAndTrial 对应场景 7、14：全部不可用时的 503 与可重试提示；冷却结束后的试探。
func TestUS2AllDownAndTrial(t *testing.T) {
	e := New(t)
	a, b, ua, ub, _, key := e.pair("coding-test")
	a.Set(fakeupstream.ModeStatus500)
	b.Set(fakeupstream.ModeStatus500)

	e.until("A 与 B 都因故障下架", 12, func() bool {
		e.wants(e.Chat(key, "coding-test", false), http.StatusBadGateway, "两个成员都失败")
		return e.Runtime(ua).AutoState == model.AutoEjected && e.Runtime(ub).AutoState == model.AutoEjected
	})
	// 场景 7：没有可承接调用的成员 → 明确的 503 与最早预计恢复时间，不产生上游请求。
	hits := a.Requests() + b.Requests()
	r := e.Chat(key, "coding-test", false)
	e.wants(r, http.StatusServiceUnavailable, "全部成员下架")
	if code := errorCode(string(r.Body)); code != "no_upstream_available" || !strings.Contains(string(r.Body), "暂无可用上游") {
		t.Errorf("错误响应不对：%s", r.Body)
	}
	if retryAfter(r) == "" || r.Header.Get("X-Tgw-Reason") != "no_upstream" || r.Header.Get("X-Tgw-Reset-At") == "" {
		t.Errorf("503 应带可重试提示：%v", r.Header)
	}
	if a.Requests()+b.Requests() != hits {
		t.Error("没有可承接调用的成员时不应请求上游")
	}
	if call := e.lastDetail(); call.Outcome != model.OutcomeUnavailable || len(call.Attempts) != 0 {
		t.Errorf("应记为无可用成员：%+v", call)
	}
	// 冷却不超过 35 秒（30 秒加抖动，或组内无在架成员时固定 30 秒），不是逐次翻倍的长时间等待。
	now := e.Clock.Now()
	for _, id := range []int64{ua, ub} {
		if rt := e.Runtime(id); rt.RecoverAt == nil || *rt.RecoverAt-now > 35_000 {
			t.Errorf("上游 %d 的冷却应不超过 35 秒：%+v", id, rt)
		}
	}

	// 场景 14：冷却结束后，到达的调用是一次试探；上游已恢复则上架并进入恢复期。
	a.Set(fakeupstream.ModeOK)
	e.Advance(36 * time.Second)
	e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "冷却结束后的试探")
	if rt := e.Runtime(ua); rt.AutoState != model.AutoServing || !rt.InRecovery {
		t.Errorf("A 试探成功后应上架并进入恢复期：%+v", rt)
	}
	// 事件里记录了下架与上架。
	events := e.Events()
	if !strings.Contains(events, "upstream_ejected") || !strings.Contains(events, "upstream_relisted") {
		t.Errorf("事件里应有下架与上架记录：%s", events)
	}
}

// TestUS2CooldownDoublesAndRecovers 对应场景 3、13：同组还有在架成员时，连续下架的冷却逐次翻倍并封顶；
// 恢复期先试探、份额降低、再失败立即下架、连续成功后恢复常规份额。
func TestUS2CooldownDoublesAndRecovers(t *testing.T) {
	e := New(t)
	a, _, ua, _, _, key := e.pair("coding-test")
	a.Set(fakeupstream.ModeStatus500)

	cooldown := func() int64 {
		e.t.Helper()
		rt := e.Runtime(ua)
		if rt.AutoState != model.AutoEjected || rt.RecoverAt == nil {
			e.t.Fatalf("A 应处于下架状态：%+v", rt)
		}
		return *rt.RecoverAt - e.Clock.Now()
	}
	// 等当前冷却结束，然后等到 A 得到一次试探（选中 A 的那次调用会触发状态变化）。
	waitTrial := func(ejections int) {
		e.Advance(time.Duration(cooldown())*time.Millisecond + 2*time.Second)
		e.until("冷却结束后的试探", 120, func() bool {
			e.Chat(key, "coding-test", false)
			return e.Runtime(ua).ConsecutiveEjections != ejections
		})
	}

	// A 因故障下架，此时 B 仍在架。
	e.until("A 因连续失败被下架", 80, func() bool {
		e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "A 下架之前的调用")
		return e.Runtime(ua).AutoState == model.AutoEjected
	})
	if got := cooldown(); got < 30_000 || got >= 35_000 {
		t.Errorf("首次下架的冷却应为 30 秒加抖动，得到 %d 毫秒", got)
	}
	for i, want := range []int64{60_000, 120_000, 240_000} {
		waitTrial(e.Runtime(ua).ConsecutiveEjections)
		if got := cooldown(); got < want || got >= want+5_000 {
			t.Errorf("第 %d 次连续下架的冷却应约为 %d 毫秒，得到 %d", i+2, want, got)
		}
	}
	for i := 0; i < 8; i++ {
		waitTrial(e.Runtime(ua).ConsecutiveEjections)
	}
	if got := cooldown(); got < 600_000 || got >= 605_000 {
		t.Errorf("冷却应封顶在 10 分钟（加抖动），得到 %d 毫秒", got)
	}

	// 上游恢复：试探成功 → 上架并进入恢复期。
	a.Set(fakeupstream.ModeOK)
	e.Advance(time.Duration(cooldown())*time.Millisecond + 2*time.Second)
	e.until("A 的试探成功", 120, func() bool {
		e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "A 恢复期间的调用")
		return e.Runtime(ua).AutoState == model.AutoServing
	})
	if rt := e.Runtime(ua); !rt.InRecovery || rt.ConsecutiveEjections == 0 {
		t.Errorf("试探成功后应进入恢复期：%+v", rt)
	}
	// 恢复期内再次失败：直接下架，不需要连续 3 次（规格 FR-018）。
	a.Set(fakeupstream.ModeStatus500)
	e.until("恢复期内失败后再次下架", 120, func() bool {
		e.Chat(key, "coding-test", false)
		return e.Runtime(ua).AutoState == model.AutoEjected
	})
	if rt := e.Runtime(ua); rt.ConsecutiveFailures != 1 {
		t.Errorf("恢复期内一次失败就应下架：%+v", rt)
	}
	// 再次恢复：连续 5 次成功后回到常规份额并清零计数。
	a.Set(fakeupstream.ModeOK)
	e.Advance(time.Duration(cooldown())*time.Millisecond + 2*time.Second)
	e.until("A 完成恢复期", 600, func() bool {
		e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "恢复期内的调用")
		return e.Runtime(ua).AutoState == model.AutoServing && !e.Runtime(ua).InRecovery
	})
	if rt := e.Runtime(ua); rt.ConsecutiveEjections != 0 || rt.ConsecutiveFailures != 0 {
		t.Errorf("完成恢复期后应清零计数：%+v", rt)
	}
}

// TestUS2RateLimitAndQuota 对应场景 8、11、12、15：瞬时限流、配额耗尽、自定义规则。
func TestUS2RateLimitAndQuota(t *testing.T) {
	e := New(t)
	a, _, ua, ub, _, key := e.pair("coding-test")

	// 场景 8：瞬时限流 → 改投其他成员；退避期间不分配新调用；不记失败。
	a.Set(fakeupstream.ModeRateLimit, func(c *fakeupstream.Control) { c.RetryAfter = 120 })
	e.until("一次遇到 A 限流并切到 B 的调用", 40, func() bool {
		e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "A 限流期间的调用")
		call := e.lastDetail()
		return call.Switched && call.Attempts[0].Outcome == model.AttemptRateLimited
	})
	rt := e.Runtime(ua)
	if rt.AutoState != model.AutoServing || rt.ConsecutiveFailures != 0 || rt.BackoffUntil == nil {
		t.Errorf("瞬时限流应退避且不记失败：%+v", rt)
	}
	if until := *rt.BackoffUntil - e.Clock.Now(); until != 120_000 {
		t.Errorf("退避截止时间应遵循上游的 retry-after：得到 %d 毫秒", until)
	}
	hits := a.Requests()
	for i := 0; i < 10; i++ {
		e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "A 退避期间的调用")
	}
	if a.Requests() != hits {
		t.Error("退避期间不应向上游 A 发请求")
	}
	e.Advance(2 * time.Minute)
	e.until("退避结束后 A 重新参与选择", 40, func() bool {
		e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "退避结束后的调用")
		return a.Requests() > hits
	})

	// 场景 15：连续 5 次进入退避且期间没有成功调用 → 按故障下架。
	// 先让 A 成功一次，清掉场景 8 留下的退避与连续退避计数。
	a.Set(fakeupstream.ModeOK)
	e.Advance(2 * time.Minute)
	before := a.Requests()
	e.until("A 成功一次", 60, func() bool {
		e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "A 恢复正常后的调用")
		return a.Requests() > before
	})
	if rt := e.Runtime(ua); rt.BackoffStreak != 0 || rt.BackoffUntil != nil {
		t.Fatalf("测试前提不成立，A 应已清零退避：%+v", rt)
	}
	e.wants(e.API(http.MethodPost, idPath("/api/upstreams/", ub, "/pin"), nil), http.StatusOK, "人工下架 B")
	a.Set(fakeupstream.ModeRateLimit, func(c *fakeupstream.Control) { c.RetryAfter = 1 })
	for i := 0; i < 5; i++ {
		e.wants(e.Chat(key, "coding-test", false), http.StatusBadGateway, "只有 A 且被限流")
		e.Advance(1500 * time.Millisecond)
	}
	if rt := e.Runtime(ua); rt.AutoState != model.AutoEjected || rt.EjectReason != model.ReasonFailure {
		t.Errorf("连续 5 次限流应按故障下架：%+v", rt)
	}

	// 场景 11：配额耗尽并给出重置时间 → 下架到该时刻，之后自动上架。
	x := e.Custom("plan", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "300")
		w.WriteHeader(http.StatusTooManyRequests)
		io.WriteString(w, `{"error":{"code":"1316","message":"已达到 5 小时使用上限"}}`)
	})
	ux := e.AddUpstream("plan", x.URL(), model.ProtocolOpenAI, modelFake)
	gx := e.AddGroup("plan", Member{Upstream: ux, Model: modelFake})
	_, xkey := e.AddKey("xkey", gx)
	e.wants(e.Chat(xkey, "plan", false), http.StatusBadGateway, "配额耗尽")
	if rt := e.Runtime(ux); rt.AutoState != model.AutoEjected || rt.EjectReason != model.ReasonQuota ||
		rt.RecoverAt == nil || *rt.RecoverAt-e.Clock.Now() != 300_000 {
		t.Errorf("配额耗尽应下架到上游给出的重置时刻：%+v", rt)
	}
	e.Advance(4 * time.Minute)
	r := e.Chat(xkey, "plan", false)
	e.wants(r, http.StatusServiceUnavailable, "重置时刻之前仍然下架")
	if retryAfter(r) == "" {
		t.Error("重置时刻之前的 503 也应带可重试提示")
	}
	e.Advance(time.Minute)
	e.wants(e.Chat(xkey, "plan", false), http.StatusBadGateway, "到期后自动上架；上游仍然配额耗尽所以再次下架")
	if rt := e.Runtime(ux); rt.RecoverAt == nil || *rt.RecoverAt <= e.Clock.Now() {
		t.Errorf("到期上架后再次收到配额耗尽应重新下架到新的重置时刻：%+v", rt)
	}

	// 场景 12：自定义的配额耗尽规则。
	y := e.Custom("vendor", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `{"error":{"message":"plan exhausted, top up"}}`)
	})
	uy := e.AddUpstream("vendor", y.URL(), model.ProtocolOpenAI, modelFake)
	r = e.API(http.MethodPatch, idPath("/api/upstreams/", uy, ""), map[string]any{"quotaRules": []map[string]any{{
		"name": "套餐用尽", "matchStatus": 403, "matchBodyKeyword": "plan exhausted", "cooldownMs": 60000, "enabled": true}}})
	if r.Status != http.StatusOK {
		t.Fatalf("保存自定义规则失败：%d %s", r.Status, r.Body)
	}
	gy := e.AddGroup("vendor", Member{Upstream: uy, Model: modelFake})
	_, ykey := e.AddKey("ykey", gy)
	e.wants(e.Chat(ykey, "vendor", false), http.StatusBadGateway, "命中自定义规则")
	if rt := e.Runtime(uy); rt.EjectReason != model.ReasonQuota || rt.NeedsManual ||
		rt.RecoverAt == nil || *rt.RecoverAt-e.Clock.Now() != 60_000 {
		t.Errorf("命中自定义规则应按配额耗尽下架，并使用规则给出的时长：%+v", rt)
	}
}

// TestUS2ManualPin 对应场景 4：人工下架优先于自动恢复。
func TestUS2ManualPin(t *testing.T) {
	e := New(t)
	a, _, ua, _, _, key := e.pair("coding-test")
	a.Set(fakeupstream.ModeStatus500)
	e.until("A 因故障下架", 80, func() bool {
		e.Chat(key, "coding-test", false)
		return e.Runtime(ua).AutoState == model.AutoEjected
	})
	e.wants(e.API(http.MethodPost, idPath("/api/upstreams/", ua, "/pin"), nil), http.StatusOK, "人工下架")
	if rt := e.Runtime(ua); !rt.PinnedOff || rt.AutoState != model.AutoEjected {
		t.Errorf("人工下架不应改动自动状态：%+v", rt)
	}
	a.Set(fakeupstream.ModeOK)
	e.Advance(time.Hour)
	var probe struct {
		OK       bool  `json:"ok"`
		Status   int   `json:"status"`
		Duration int64 `json:"durationMs"`
	}
	e.decode(e.API(http.MethodPost, idPath("/api/upstreams/", ua, "/probe"), nil), &probe)
	if !probe.OK || probe.Status != 200 {
		t.Errorf("探测应当成功：%+v", probe)
	}
	if rt := e.Runtime(ua); !rt.PinnedOff || rt.AutoState != model.AutoEjected || rt.LastRequestOK == nil || !*rt.LastRequestOK {
		t.Errorf("探测成功不应解除人工下架，也不应改动自动状态，但应记录最近请求结果：%+v", rt)
	}
	hits := a.Requests()
	for i := 0; i < 10; i++ {
		e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "人工下架期间的调用")
	}
	if a.Requests() != hits {
		t.Error("人工下架期间不应向上游发请求")
	}
	e.wants(e.API(http.MethodPost, idPath("/api/upstreams/", ua, "/unpin"), nil), http.StatusOK, "人工上架")
	if rt := e.Runtime(ua); rt.PinnedOff || rt.AutoState != model.AutoServing || rt.ConsecutiveFailures != 0 {
		t.Errorf("人工上架后应回到在架：%+v", rt)
	}
	e.until("人工上架后 A 重新承接调用", 40, func() bool {
		e.Chat(key, "coding-test", false)
		return a.Requests() > hits+1 // 其中一次是探测
	})
	events := e.Events()
	for _, want := range []string{"upstream_ejected", "upstream_pinned_off", "upstream_pinned_on", "probe_finished"} {
		if !strings.Contains(events, want) {
			t.Errorf("事件里应有 %s：%s", want, events)
		}
	}
}
