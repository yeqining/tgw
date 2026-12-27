package drill

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
)

// TestS1BasicRelay 对应 quickstart.md 的 S1：经真实的 TGW 进程完成非流式与流式调用。
func TestS1BasicRelay(t *testing.T) {
	reset(t)
	b := newKey(t, "s1", upA, upB)

	plain := b.chat(false)
	if plain.status != http.StatusOK || !strings.Contains(string(plain.body), `"model":"s1"`) ||
		!strings.Contains(string(plain.body), `"object":"chat.completion"`) {
		t.Fatalf("非流式调用不对：status=%d body=%s", plain.status, plain.body)
	}
	stream := b.chat(true)
	if stream.status != http.StatusOK || !strings.Contains(string(stream.body), "data: ") ||
		!strings.Contains(string(stream.body), "data: [DONE]") {
		t.Fatalf("流式调用不对：status=%d body=%s", stream.status, stream.body)
	}
	assertOpaque(t, plain)
	assertOpaque(t, stream)
	t.Logf("S1：非流式首字节 %v，流式首字节 %v，响应头 X-TGW-Request-Id=%s",
		plain.firstByte, stream.firstByte, plain.header.Get("X-TGW-Request-Id"))
}

// TestS2SwitchAndFailover 对应 S2 与 SC-002：上游在返回任何内容之前失败时无感切换；达到下架条件后不再被选中。
func TestS2SwitchAndFailover(t *testing.T) {
	reset(t)
	fakeA.set("status500", nil)
	b := newKey(t, "s2", upA, upB)

	switched := 0
	for i := 0; i < 200 && switched == 0; i++ {
		r := b.chat(false)
		if r.status != http.StatusOK {
			t.Fatalf("第 %d 次调用应成功（A 失败后改投 B）：status=%d body=%s", i+1, r.status, r.body)
		}
		assertOpaque(t, r)
		c := gw.callByID(r.header.Get("X-TGW-Request-Id"))
		if c.Switched {
			switched++
			if len(c.Attempts) != 2 || c.Attempts[0].UpstreamID != upA ||
				c.Attempts[0].Outcome != model.AttemptFailure || c.Attempts[1].Outcome != model.AttemptSuccess {
				t.Errorf("切换的调用应记录「A 失败后改投 B」：%+v", c.Attempts)
			}
		}
	}
	if switched == 0 {
		t.Error("200 次调用里应出现过「A 失败后改投 B」")
	}

	// A 在第 3 次失败后下架；之后的调用不再选中它（SC-002）。
	if ok, _, _ := drive(b, 80, func(_ resp, _ *model.Call) bool {
		return gw.upstream(upA).Runtime.EffectiveState == "ejected"
	}); !ok {
		t.Fatal("A 应在连续 3 次失败后下架")
	}
	u := gw.upstream(upA)
	if u.Runtime.Reason != "failure" || u.Runtime.Since == nil || u.Runtime.RecoverAt == nil {
		t.Errorf("看板应显示 A 下架的原因、开始时间与预计恢复时间：%+v", u.Runtime)
	}
	hits := fakeA.requests()
	for i := 0; i < 20; i++ {
		r := b.chat(false)
		if r.status != http.StatusOK {
			t.Fatalf("A 下架期间的调用应成功：status=%d body=%s", r.status, r.body)
		}
	}
	if got := fakeA.requests(); got != hits {
		t.Errorf("SC-002：A 下架期间不应再被请求：之前 %d 次，之后 %d 次", hits, got)
	} else {
		t.Logf("SC-002：A 下架后 20 次调用全部成功，A 的请求数保持 %d", hits)
	}
}

// TestS3Recovery 对应 S3 与 SC-003：冷却结束后重新承接调用，恢复期不增加失败，连续下架时冷却翻倍。
func TestS3Recovery(t *testing.T) {
	reset(t)
	b := newKey(t, "s3", upA, upB)
	fakeA.set("status500", nil)
	if ok, _, _ := drive(b, 80, func(_ resp, _ *model.Call) bool {
		return gw.upstream(upA).Runtime.EffectiveState == "ejected"
	}); !ok {
		t.Fatal("A 应因连续失败下架")
	}
	u := gw.upstream(upA)
	recoverAt := time.UnixMilli(*u.Runtime.RecoverAt)
	cooldown := recoverAt.Sub(time.UnixMilli(*u.Runtime.Since))
	if cooldown < 1900*time.Millisecond || cooldown > 2500*time.Millisecond {
		t.Errorf("第一次下架的冷却应等于起步时长 2 秒，得到 %v", cooldown)
	}
	fakeA.set("ok", nil)

	// 从冷却结束起持续调用，直到 A 第一次成功承接。
	var servedAt time.Time
	failures, total := 0, 0
	call := func() {
		r := b.chat(false)
		total++
		if r.status != http.StatusOK {
			failures++
			t.Errorf("恢复期的调用不应失败：status=%d body=%s", r.status, r.body)
		}
		if servedAt.IsZero() && hasAttempt(gw.callByID(r.header.Get("X-TGW-Request-Id")), upA, model.AttemptSuccess) {
			servedAt = time.Now()
		}
	}
	deadline := time.Now().Add(65 * time.Second)
	for time.Now().Before(deadline) && servedAt.IsZero() {
		if time.Now().Before(recoverAt) {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		call()
	}
	if servedAt.IsZero() {
		t.Fatal("冷却结束 60 秒内 A 没有重新承接调用")
	}
	gap := servedAt.Sub(recoverAt)
	if u := gw.upstream(upA); !u.Runtime.InRecovery {
		t.Errorf("A 重新上架后应处于恢复期：%+v", u.Runtime)
	}
	t.Logf("SC-003：冷却结束到 A 第一次成功承接 %v（要求不超过 60 秒）", gap)
	if gap > 60*time.Second {
		t.Errorf("冷却结束后 60 秒内应重新开始承接调用，得到 %v", gap)
	}

	// 冷却翻倍：恢复期内紧接着再次故障下架，冷却时长是起步时长的 2 倍。
	fakeA.set("status500", nil)
	if ok, _, _ := drive(b, 80, func(_ resp, _ *model.Call) bool {
		return gw.upstream(upA).Runtime.EffectiveState == "ejected"
	}); !ok {
		t.Fatal("A 应再次下架")
	}
	u = gw.upstream(upA)
	cooldown = time.UnixMilli(*u.Runtime.RecoverAt).Sub(time.UnixMilli(*u.Runtime.Since))
	if cooldown < 3900*time.Millisecond || cooldown > 4500*time.Millisecond {
		t.Errorf("连续第二次下架的冷却应翻倍到 4 秒，得到 %v", cooldown)
	} else {
		t.Logf("S3：连续第二次下架的冷却为 %v（起步 2 秒的 2 倍）", cooldown)
	}

	// 再次冷却结束后继续调用到恢复期结束，统计恢复期的失败数（与正常水平相比）。
	fakeA.set("ok", nil)
	if d := time.Until(time.UnixMilli(*u.Runtime.RecoverAt).Add(300 * time.Millisecond)); d > 0 {
		time.Sleep(d)
	}
	deadline = time.Now().Add(65 * time.Second)
	for time.Now().Before(deadline) && gw.upstream(upA).Runtime.EffectiveState != "serving" {
		call()
	}
	deadline = time.Now().Add(65 * time.Second)
	for time.Now().Before(deadline) && gw.upstream(upA).Runtime.InRecovery {
		call()
	}
	if gw.upstream(upA).Runtime.InRecovery {
		t.Fatal("连续 5 次成功后恢复期应结束")
	}
	if total < 10 || failures*200 > total {
		t.Errorf("SC-003：恢复期的失败率应不高于 0.5%%：失败 %d 次 / 共 %d 次", failures, total)
	}
	t.Logf("SC-003：恢复期间共调用 %d 次，失败 %d 次", total, failures)
}

// TestS4ManualPin 对应 S4：人工下架优先于自动恢复，点击「上架」后才恢复。
func TestS4ManualPin(t *testing.T) {
	reset(t)
	b := newKey(t, "s4", upA, upB)
	fakeA.set("status500", nil)
	if ok, _, _ := drive(b, 80, func(_ resp, _ *model.Call) bool {
		return gw.upstream(upA).Runtime.EffectiveState == "ejected"
	}); !ok {
		t.Fatal("A 应因连续失败下架")
	}
	if r := gw.api("POST", fmt.Sprintf("/api/upstreams/%d/pin", upA), nil, nil); r.status != http.StatusOK {
		t.Fatalf("手动下架失败：status=%d body=%s", r.status, r.body)
	}
	if !waitState(upA, "pinned_off", 5*time.Second) {
		t.Fatal("A 应处于人工下架")
	}

	// 上游恢复后立即检测成功，但 A 保持人工下架。
	fakeA.set("ok", nil)
	var probe struct {
		OK bool `json:"ok"`
	}
	if r := gw.api("POST", fmt.Sprintf("/api/upstreams/%d/probe", upA), nil, &probe); r.status != http.StatusOK || !probe.OK {
		t.Fatalf("立即检测应成功：status=%d ok=%v body=%s", r.status, probe.OK, r.body)
	}
	if u := gw.upstream(upA); u.Runtime.EffectiveState != "pinned_off" {
		t.Errorf("检测成功后 A 仍应保持人工下架：%+v", u.Runtime)
	}
	hits := fakeA.requests()
	for i := 0; i < 10; i++ {
		if r := b.chat(false); r.status != http.StatusOK {
			t.Fatalf("人工下架期间的调用应成功：status=%d", r.status)
		}
	}
	if got := fakeA.requests(); got != hits {
		t.Errorf("人工下架期间 A 不应被请求：之前 %d 次，之后 %d 次", hits, got)
	}

	// 点击「上架」后才恢复参与选择。
	if r := gw.api("POST", fmt.Sprintf("/api/upstreams/%d/unpin", upA), nil, nil); r.status != http.StatusOK {
		t.Fatalf("手动上架失败：status=%d body=%s", r.status, r.body)
	}
	if ok, _, _ := drive(b, 120, func(_ resp, c *model.Call) bool {
		return hasAttempt(c, upA, model.AttemptSuccess)
	}); !ok {
		t.Error("解除人工下架后 A 应重新承接调用")
	}
}

// TestS5RateLimitAndQuota 对应 S5：瞬时限流只退避不下架，配额耗尽按上游给出的重置时间下架。
func TestS5RateLimitAndQuota(t *testing.T) {
	reset(t)
	b := newKey(t, "s5", upA, upB)

	// 瞬时限流：调用改投 B，A 不记失败，处于限流退避。
	fakeA.set("rate_limit", map[string]any{"retryAfter": 2})
	ok, last, _ := drive(b, 80, func(_ resp, c *model.Call) bool {
		return hasAttempt(c, upA, model.AttemptRateLimited)
	})
	if !ok || last.status != http.StatusOK {
		t.Fatalf("限流时应改投 B 并成功：ok=%v status=%d", ok, last.status)
	}
	assertOpaque(t, last)
	u := gw.upstream(upA)
	// 没有可承接调用的模型（唯一的模型在退避中）时上游显示下架（规格 FR-013）。
	if u.Runtime.EffectiveState != "ejected" || u.Runtime.ConsecutiveFailures != 0 || u.Runtime.BackoffUntil == nil {
		t.Errorf("瞬时限流不应记失败；没有可承接调用的模型时上游显示下架并处于限流退避：%+v", u.Runtime)
	}
	hits := fakeA.requests()
	for i := 0; i < 8; i++ {
		if r := b.chat(false); r.status != http.StatusOK {
			t.Fatalf("退避期间的调用应成功：status=%d", r.status)
		}
	}
	if got := fakeA.requests(); got != hits {
		t.Errorf("退避期间 A 不应被请求：之前 %d 次，之后 %d 次", hits, got)
	}
	// 退避结束后自动恢复参与选择。
	time.Sleep(time.Until(time.UnixMilli(*u.Runtime.BackoffUntil).Add(300 * time.Millisecond)))
	fakeA.set("ok", nil)
	if ok, _, _ := drive(b, 80, func(_ resp, c *model.Call) bool {
		return hasAttempt(c, upA, model.AttemptSuccess)
	}); !ok {
		t.Error("退避结束后 A 应重新参与选择")
	}

	// 配额耗尽：按上游给出的重置时间下架。
	fakeA.set("quota_exhausted", map[string]any{"resetIn": 1})
	if ok, last, _ = drive(b, 80, func(_ resp, _ *model.Call) bool {
		return gw.upstream(upA).Runtime.EffectiveState == "ejected"
	}); !ok || last.status != http.StatusOK {
		t.Fatalf("配额耗尽时应改投 B 并成功：ok=%v status=%d", ok, last.status)
	}
	assertOpaque(t, last)
	u = gw.upstream(upA)
	if u.Runtime.Reason != "quota_exhausted" || u.Runtime.RecoverAt == nil || u.Runtime.Since == nil {
		t.Fatalf("A 应因配额耗尽下架并给出预计恢复时间：%+v", u.Runtime)
	}
	wait := time.UnixMilli(*u.Runtime.RecoverAt).Sub(time.UnixMilli(*u.Runtime.Since))
	if wait < 59*time.Second || wait > 62*time.Second {
		t.Errorf("预计恢复时间应等于假上游给出的重置时间（1 分钟后），得到 %v", wait)
	}
	// 到期后自动上架：等待重置时刻（最长 62 秒）。
	if d := time.Until(time.UnixMilli(*u.Runtime.RecoverAt).Add(400 * time.Millisecond)); d > 0 {
		t.Logf("S5：等待配额窗口重置，约 %.0f 秒", d.Seconds())
		time.Sleep(d)
	}
	fakeA.set("ok", nil)
	if ok, _, _ := drive(b, 80, func(_ resp, c *model.Call) bool {
		return hasAttempt(c, upA, model.AttemptSuccess)
	}); !ok {
		t.Error("重置时间过后 A 应自动上架")
	}
	if u := gw.upstream(upA); u.Runtime.EffectiveState != "serving" || u.Runtime.Reason != "" {
		t.Errorf("A 上架后不应再带着下架原因：%+v", u.Runtime)
	}
}

// TestS6MidstreamFailure 对应 S6：流式响应输出到一半后上游中断，以协议约定的错误结束，不重放。
func TestS6MidstreamFailure(t *testing.T) {
	reset(t)
	b := newKey(t, "s6", upA)
	fakeA.set("mid_fail", nil)

	before := fakeA.requests()
	r := b.chat(true)
	body := string(r.body)
	if r.status != http.StatusOK {
		t.Fatalf("流中途失败时响应头已经发出，状态码仍是 200：status=%d", r.status)
	}
	if strings.Count(body, "upstream_disconnected") != 1 || strings.Contains(body, "[DONE]") {
		t.Errorf("应以流内错误数据段结束且不发 [DONE]：%q", body)
	}
	if strings.Count(body, "data: ") < 3 {
		t.Errorf("错误之前调用方应先收到两段内容：%q", body)
	}
	if got := fakeA.requests() - before; got != 1 {
		t.Errorf("已经开始输出的流不应重放，上游只应收到 1 个请求，得到 %d", got)
	}
	if c := gw.callByID(r.header.Get("X-TGW-Request-Id")); c.Outcome != model.OutcomeMidstreamFailure {
		t.Errorf("应记为流中途失败：%+v", c)
	}
}

// TestS7AllDown 对应 S7、S14 与 SC-011：全部成员下架时立即返回明确的错误与预计恢复时间。
func TestS7AllDown(t *testing.T) {
	reset(t)
	b := newKey(t, "s7", upA, upB)
	fakeA.set("status500", nil)
	fakeB.set("status500", nil)
	if ok, last, _ := drive(b, 80, func(_ resp, _ *model.Call) bool {
		return gw.upstream(upA).Runtime.EffectiveState == "ejected" && gw.upstream(upB).Runtime.EffectiveState == "ejected"
	}); !ok {
		t.Fatalf("A 与 B 都应下架：status=%d body=%s", last.status, last.body)
	}

	// 冷却期内的一次调用：1 秒内收到 503，带最早恢复时间，不产生上游请求。
	hits := fakeA.requests() + fakeB.requests()
	start := time.Now()
	r := b.chat(false)
	elapsed := time.Since(start)
	if r.status != http.StatusServiceUnavailable {
		t.Fatalf("全部成员下架时应返回 503：status=%d body=%s", r.status, r.body)
	}
	if elapsed > time.Second {
		t.Errorf("SC-011：应在 1 秒内收到错误，得到 %v", elapsed)
	}
	if r.header.Get("Retry-After") == "" || r.header.Get("X-TGW-Reset-At") == "" || r.header.Get("X-TGW-Reason") != "no_upstream" {
		t.Errorf("503 应带可重试提示与预计恢复时间：%v", r.header)
	}
	if !strings.Contains(string(r.body), "暂无可用上游") || !strings.Contains(string(r.body), "恢复") {
		t.Errorf("错误响应应说明原因与预计恢复时间：%s", r.body)
	}
	assertOpaque(t, r)
	if got := fakeA.requests() + fakeB.requests(); got != hits {
		t.Errorf("没有可承接调用的成员时不应请求上游：之前 %d 次，之后 %d 次", hits, got)
	}
	t.Logf("SC-011：全部成员下架时 %.1f 毫秒内收到 503，Retry-After=%s", float64(elapsed.Microseconds())/1000, r.header.Get("Retry-After"))

	// 组内没有在架成员时，冷却固定为起步时长，不逐次翻倍。
	var latest int64
	for _, id := range []int64{upA, upB} {
		rt := gw.upstream(id).Runtime
		if rt.Since == nil || rt.RecoverAt == nil {
			t.Fatalf("上游 %d 应有下架时间与预计恢复时间：%+v", id, rt)
		}
		if d := *rt.RecoverAt - *rt.Since; d < 1900 || d > 2500 {
			t.Errorf("全部成员下架时冷却应固定为 2 秒，上游 %d 得到 %d 毫秒", id, d)
		}
		latest = max(latest, *rt.RecoverAt)
	}

	// 冷却结束后，到达的调用是一次试探；上游已恢复则上架并进入恢复期。
	fakeA.set("ok", nil)
	fakeB.set("ok", nil)
	if d := time.Until(time.UnixMilli(latest).Add(300 * time.Millisecond)); d > 0 {
		time.Sleep(d)
	}
	r = b.chat(false)
	if r.status != http.StatusOK {
		t.Fatalf("冷却结束后的试探应成功：status=%d body=%s", r.status, r.body)
	}
	serving := 0
	for _, id := range []int64{upA, upB} {
		if gw.upstream(id).Runtime.EffectiveState == "serving" {
			serving++
		}
	}
	if serving == 0 {
		t.Error("试探成功后至少有一个成员重新上架")
	}
}

// TestSC001FailoverSuccessRate 对应 SC-001：被选中的上游在返回任何内容之前失败，
// 覆盖连接失败、首字节超时、服务端错误、凭据失效四类，各取 50 个样本，调用方不重试时不少于 99% 得到正常结果。
func TestSC001FailoverSuccessRate(t *testing.T) {
	// 首字节超时与连接失败要真的超时才触发切换。超时的下限是 1 秒，所以这两类每个样本要等 1 秒。
	withTimeouts(t, func(h map[string]any) {
		h["connectTimeoutMs"] = 1000
		h["streamFirstByteTimeoutMs"] = 1000
		h["nonStreamTotalTimeoutMs"] = 1000
	})

	classes := []struct {
		name    string
		target  int64
		arrange func()
		restore func()
	}{
		{name: "连接失败", target: upDead, arrange: func() {}, restore: func() {}},
		{name: "首字节超时", target: upA,
			arrange: func() { fakeA.set("slow", map[string]any{"delayMs": 5000}) },
			restore: func() { fakeA.set("ok", nil) }},
		{name: "服务端错误", target: upA,
			arrange: func() { fakeA.set("status500", nil) },
			restore: func() { fakeA.set("ok", nil) }},
		{name: "凭据失效", target: upA,
			arrange: func() { fakeA.set("auth401", nil) },
			restore: func() { fakeA.set("ok", nil) }},
	}

	totalSamples, totalOK := 0, 0
	for i, class := range classes {
		reset(t)
		class.arrange()
		b := newKey(t, "sc001-"+strconv.Itoa(i), class.target, upB)

		samples, okCalls := 0, 0
		for calls := 0; samples < 50 && calls < 1500; calls++ {
			// 失败的上游下架后重新上架，才能再次被选中。
			if gw.upstream(class.target).Runtime.EffectiveState == "ejected" {
				gw.relist(class.target)
			}
			r := b.chat(false)
			assertOpaque(t, r)
			c := gw.callByID(r.header.Get("X-TGW-Request-Id"))
			// 只统计「先选中了出问题的上游」的调用；直接选中 B 的调用不算样本。
			if len(c.Attempts) == 0 || c.Attempts[0].UpstreamID != class.target {
				continue
			}
			samples++
			if r.status == http.StatusOK && len(c.Attempts) == 2 &&
				c.Attempts[1].UpstreamID == upB && c.Attempts[1].Outcome == model.AttemptSuccess {
				okCalls++
			} else {
				t.Errorf("%s：先选中问题上游的调用应改投 B 并成功：status=%d attempts=%+v", class.name, r.status, c.Attempts)
			}
		}
		if samples < 50 {
			t.Fatalf("%s：取不到 50 个样本（只有 %d 个）", class.name, samples)
		}
		class.restore()
		totalSamples += samples
		totalOK += okCalls
		t.Logf("SC-001 %s：%d 个样本，调用方不重试时 %d 次得到正常结果（%.0f%%）",
			class.name, samples, okCalls, 100*float64(okCalls)/float64(samples))
	}
	if totalOK*100 < totalSamples*99 {
		t.Errorf("SC-001：四类失败合计 %d 个样本，成功率 %.2f%%，低于 99%%", totalSamples, 100*float64(totalOK)/float64(totalSamples))
	} else {
		t.Logf("SC-001：四类失败合计 %d 个样本，成功率 %.2f%%（目标不低于 99%%）",
			totalSamples, 100*float64(totalOK)/float64(totalSamples))
	}
}
