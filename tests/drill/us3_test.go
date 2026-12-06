package drill

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestS8Threshold 对应 S8：对外 Key 的阈值达到上限后拒绝调用，响应写明阈值名称与重置时间，上游不再收到请求。
func TestS8Threshold(t *testing.T) {
	reset(t)
	b := newKey(t, "s8", upA, upB)
	addThreshold(t, "issued_key", b.keyID, "每 5 小时 3 次", "fixed", 5*3600*1000, 3)

	before := fakeA.requests() + fakeB.requests()
	for i := 0; i < 10; i++ {
		r := b.chat(false)
		switch {
		case i < 3 && r.status != http.StatusOK:
			t.Fatalf("第 %d 次调用在额度内，应成功：status=%d body=%s", i+1, r.status, r.body)
		case i >= 3 && r.status != http.StatusTooManyRequests:
			t.Fatalf("第 %d 次调用超过上限，应返回 429：status=%d body=%s", i+1, r.status, r.body)
		}
		assertOpaque(t, r)
		if i >= 3 {
			body := string(r.body)
			if !strings.Contains(body, "每 5 小时 3 次") || !strings.Contains(body, "重置") {
				t.Errorf("阈值拒绝的响应应写明阈值名称与重置时间：%s", body)
			}
			if r.header.Get("X-TGW-Reason") != "threshold" || r.header.Get("Retry-After") == "" || r.header.Get("X-TGW-Reset-At") == "" {
				t.Errorf("429 应带可重试提示与重置时间：%v", r.header)
			}
		}
	}
	if got := fakeA.requests() + fakeB.requests() - before; got != 3 {
		t.Errorf("被阈值拒绝的调用不应请求上游：上游应只收到 3 个请求，得到 %d", got)
	}
	if th := gw.thresholdsOf("issued_key", b.keyID); len(th) != 1 || th[0].Usage.Used != 3 {
		t.Errorf("看板上的已用量应为 3：%+v", th)
	}
	t.Log("S8：前 3 次成功，之后 7 次都被阈值拒绝，上游只收到 3 个请求")
}

// TestSC004ConcurrentLastQuota 对应 SC-004：100 个并发请求争抢最后 1 个额度时恰好 1 个成功，重复 20 次结果一致。
func TestSC004ConcurrentLastQuota(t *testing.T) {
	reset(t)
	const n = 100
	for round := 1; round <= 20; round++ {
		b := newKey(t, fmt.Sprintf("sc004-%d", round), upA, upB)
		addThreshold(t, "issued_key", b.keyID, "最后 1 个额度", "fixed", 3600*1000, 1)

		// 用屏障让 100 个请求尽量同时发出。
		results := make(chan int, n)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				results <- b.chat(false).status
			}()
		}
		close(start)
		wg.Wait()
		close(results)

		okCalls, rejected := 0, 0
		for status := range results {
			switch status {
			case http.StatusOK:
				okCalls++
			case http.StatusTooManyRequests:
				rejected++
			default:
				t.Errorf("第 %d 轮出现意外的状态码 %d", round, status)
			}
		}
		if okCalls != 1 || rejected != n-1 {
			t.Fatalf("SC-004：第 %d 轮应恰好 1 个成功、%d 个被拒绝，得到成功 %d 个、拒绝 %d 个", round, n-1, okCalls, rejected)
		}
		if used := gw.thresholdsOf("issued_key", b.keyID)[0].Usage.Used; used != 1 {
			t.Fatalf("SC-004：第 %d 轮之后已用量应为 1，得到 %d", round, used)
		}
	}
	t.Logf("SC-004：20 轮，每轮 %d 个并发请求争抢最后 1 个额度，恰好 1 个成功", n)
}

// TestSC005WindowReset 对应 SC-005：三种窗口语义下，窗口结束后的第一次调用都在 1 秒内被放行。
//
// 用真实时钟和规格允许的最短窗口（1 分钟；窗口长度必须是整分钟数），从窗口结束前 1.2 秒起每 50 毫秒调用一次，
// 记录第一次被放行的时刻与窗口结束时刻的差。三种窗口同时开始，整段等待不超过 2 分钟。
func TestSC005WindowReset(t *testing.T) {
	reset(t)
	cases := []struct {
		name, kind string
		sizeMS     int64
	}{
		{"首次调用起算 1 分钟", "fixed", 60_000},
		{"滑动窗口 1 分钟", "sliding", 60_000},
		{"日历对齐 1 分钟", "calendar", 60_000},
	}
	type window struct {
		bundle
		name     string
		resetAt  time.Time
		firstOK  time.Time
		rejected int
	}
	windows := make([]*window, len(cases))
	for i, c := range cases {
		b := newKey(t, fmt.Sprintf("sc005-%d", i), upA, upB)
		addThreshold(t, "issued_key", b.keyID, "1 次", c.kind, c.sizeMS, 1)
		// 第一次调用开启窗口并占用唯一的额度；紧接着的调用被拒绝。
		if r := b.chat(false); r.status != http.StatusOK {
			t.Fatalf("%s：窗口内的第一次调用应成功：status=%d body=%s", c.name, r.status, r.body)
		}
		if r := b.chat(false); r.status != http.StatusTooManyRequests {
			t.Fatalf("%s：额度用尽后应被拒绝：status=%d", c.name, r.status)
		}
		ths := gw.thresholdsOf("issued_key", b.keyID)
		if len(ths) != 1 || ths[0].Usage.ResetAt == 0 {
			t.Fatalf("%s：看板上应给出下次重置时间：%+v", c.name, ths)
		}
		windows[i] = &window{bundle: b, name: c.name, resetAt: time.UnixMilli(ths[0].Usage.ResetAt)}
		t.Logf("%s：窗口在 %s 结束", c.name, windows[i].resetAt.Format("15:04:05.000"))
	}

	// 等到最早的窗口结束前 1.2 秒，开始轮询；三种窗口共用同一个轮询。
	var earliest time.Time
	for _, w := range windows {
		if earliest.IsZero() || w.resetAt.Before(earliest) {
			earliest = w.resetAt
		}
	}
	if d := time.Until(earliest.Add(-1200 * time.Millisecond)); d > 0 {
		t.Logf("SC-005：等待窗口结束，约 %.0f 秒", d.Seconds())
		time.Sleep(d)
	}
	deadline := time.Now().Add(70 * time.Second)
	for time.Now().Before(deadline) {
		pending := false
		for _, w := range windows {
			if !w.firstOK.IsZero() {
				continue
			}
			r := w.chat(false)
			switch r.status {
			case http.StatusOK:
				w.firstOK = time.Now()
			case http.StatusTooManyRequests:
				w.rejected++
				pending = true
			default:
				t.Errorf("%s：意外的状态码 %d", w.name, r.status)
				pending = true
			}
		}
		if !pending {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, w := range windows {
		if w.firstOK.IsZero() {
			t.Fatalf("%s：窗口结束后 1 秒内应放行第一次调用", w.name)
		}
		skew := w.firstOK.Sub(w.resetAt)
		if skew < -time.Second || skew > time.Second {
			t.Errorf("SC-005：%s：窗口结束后的第一次放行偏离窗口结束时刻 %v（允许 -1 秒到 +1 秒）", w.name, skew)
		}
		t.Logf("SC-005 %s：窗口结束前被拒绝 %d 次；窗口结束后 %v 第一次被放行（轮询间隔 50 毫秒）", w.name, w.rejected, skew)
	}
}

// TestS8RestartPersistence 对应 S8 的「重启后保持」：已用量与重置时间在进程重启后不变。
func TestS8RestartPersistence(t *testing.T) {
	reset(t)
	b := newKey(t, "s8-restart", upA, upB)
	addThreshold(t, "issued_key", b.keyID, "重启前", "fixed", 3600*1000, 2)
	for i := 0; i < 2; i++ {
		if r := b.chat(false); r.status != http.StatusOK {
			t.Fatalf("额度内的调用应成功：status=%d", r.status)
		}
	}
	if r := b.chat(false); r.status != http.StatusTooManyRequests {
		t.Fatalf("超过上限应被拒绝：status=%d", r.status)
	}
	before := gw.thresholdsOf("issued_key", b.keyID)[0]
	modelsBefore := len(gw.calls("keyId=" + strconv.FormatInt(b.keyID, 10)))

	if err := restart(); err != nil {
		t.Fatalf("重启网关失败：%v", err)
	}
	r := b.chat(false)
	if r.status != http.StatusTooManyRequests {
		t.Errorf("重启后已用量应保持，调用仍应被拒绝：status=%d body=%s", r.status, r.body)
	}
	after := gw.thresholdsOf("issued_key", b.keyID)[0]
	if after.ID != before.ID || after.Usage.Used != 2 || after.Usage.Used != before.Usage.Used ||
		after.Usage.ResetAt != before.Usage.ResetAt || after.LimitCount != before.LimitCount {
		t.Errorf("重启前后阈值的状态应一致：之前 %+v，之后 %+v", before, after)
	}
	if got := len(gw.calls("keyId=" + strconv.FormatInt(b.keyID, 10))); got != modelsBefore+1 {
		t.Errorf("重启不应丢失调用记录：之前 %d 条，重启后新增一次调用应为 %d 条，得到 %d 条", modelsBefore, modelsBefore+1, got)
	}
	t.Logf("S8：进程重启后已用量仍为 %d，重置时间仍为 %s", after.Usage.Used,
		time.UnixMilli(after.Usage.ResetAt).Format("15:04:05"))
}
