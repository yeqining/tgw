package drill

import (
	"fmt"
	"testing"

	"tgw/internal/model"
)

// TestSC013CacheRouting 通过真实网关和看板接口核对改绑前后的每一条日志。
func TestSC013CacheRouting(t *testing.T) {
	reset(t)
	b := newKey(t, "s13", upA, upB)
	call := func() *model.Call {
		t.Helper()
		body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}]}`, b.model)
		r := send(gw.client, "POST", gw.base+"/v1/chat/completions", []byte(body), map[string]string{"Authorization": "Bearer " + b.key, "X-TGW-Session-ID": "drill-session"})
		if r.status != 200 {
			t.Fatalf("调用失败 %d", r.status)
		}
		c := gw.callByID(r.header.Get("X-TGW-Request-Id"))
		if c.RoutingStrategy != model.RouteSession || c.SessionSource != "explicit" || len(c.Attempts) != 1 {
			t.Fatalf("会话记录异常 %+v", c)
		}
		return c
	}
	verify := func(member model.Attempt) int {
		t.Helper()
		reused := 0
		for range 20 {
			c := call()
			if !c.AffinityHit || c.Attempts[0].UpstreamID != member.UpstreamID || c.Attempts[0].UpstreamModel != member.UpstreamModel {
				t.Fatalf("没有复用原成员 %+v", c)
			}
			reused++
		}
		return reused
	}
	first := call().Attempts[0]
	before := verify(first)
	change := func(action string) {
		t.Helper()
		if r := gw.api("POST", fmt.Sprintf("/api/upstreams/%d/%s", first.UpstreamID, action), nil, nil); r.status != 200 {
			t.Fatalf("人工操作失败 %s %d", action, r.status)
		}
	}
	change("pin")
	next := call()
	change("unpin")
	if !next.AffinityChanged || next.SwitchReason != "pinned_off" || next.Attempts[0].UpstreamID == first.UpstreamID {
		t.Fatalf("改绑异常 %+v", next)
	}
	after := verify(next.Attempts[0])
	t.Logf("SC-013：下架前连续复用 %d 次，切换原因 %s，重新上架后连续复用新成员 %d 次", before, next.SwitchReason, after)
}
