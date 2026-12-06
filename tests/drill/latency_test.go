package drill

import (
	"fmt"
	"testing"
	"time"
)

// TestSC009Latency 对应 SC-009：同一个请求分别直连假上游与经 TGW 各 500 次，
// 比较首字节时间的 P95，增加不超过 100 毫秒。
//
// 两种请求交替发出并共用保持连接的 HTTP 客户端，避免连接建立与时段差异掩盖网关自身的开销。
func TestSC009Latency(t *testing.T) {
	reset(t)
	b := newKey(t, "sc009", upB)
	const n = 500

	body := fmt.Sprintf(`{"model":%q,"max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`, modelFake)
	direct := func() resp {
		return send(gw.client, "POST", fakeB.base+"/v1/chat/completions", []byte(body), nil)
	}
	via := func() resp { return b.chat(false) }

	// 预热：建立连接、预热代码路径。
	for i := 0; i < 50; i++ {
		if r := direct(); r.status != 200 {
			t.Fatalf("直连假上游失败：status=%d body=%s", r.status, r.body)
		}
		if r := via(); r.status != 200 {
			t.Fatalf("经 TGW 的调用失败：status=%d body=%s", r.status, r.body)
		}
	}

	directSamples := make([]time.Duration, 0, n)
	viaSamples := make([]time.Duration, 0, n)
	for i := 0; i < n; i++ {
		d := direct()
		v := via()
		if d.status != 200 || v.status != 200 {
			t.Fatalf("第 %d 次请求失败：直连 %d，经 TGW %d", i+1, d.status, v.status)
		}
		directSamples = append(directSamples, d.firstByte)
		viaSamples = append(viaSamples, v.firstByte)
	}

	p50Direct, p95Direct := percentile(directSamples, 50), percentile(directSamples, 95)
	p50Via, p95Via := percentile(viaSamples, 50), percentile(viaSamples, 95)
	delta := p95Via - p95Direct
	t.Logf("SC-009（各 %d 次）：直连首字节 P50 %v、P95 %v；经 TGW P50 %v、P95 %v；P95 增加 %v（上限 100 毫秒）",
		n, p50Direct, p95Direct, p50Via, p95Via, delta)
	if delta > 100*time.Millisecond {
		t.Errorf("SC-009：经 TGW 的首字节时间 P95 比直连多 %v，超过 100 毫秒", delta)
	}
}
