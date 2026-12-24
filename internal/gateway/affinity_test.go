package gateway

import (
	"net/http"
	"testing"

	"tgw/internal/model"
)

func TestSessionSourcesAndIndexOrdering(t *testing.T) {
	for _, tc := range []struct{ body, source, want string }{
		{`{"model":"m","metadata":{"user_id":"{\"session_id\":\"abc\"}"}}`, "metadata", "abc"},
		{`{"model":"m","metadata":{"user_id":"user_x_session_123"}}`, "metadata", "123"},
		{`{"model":"m","user":"weak","prompt_cache_key":"strong"}`, "prompt_cache_key", "strong"},
	} {
		m, err := parseMeta(model.ProtocolAnthropic, []byte(tc.body), http.Header{})
		if err != nil || m.Session != tc.want || m.Source != tc.source {
			t.Fatalf("会话来源 %+v %v", m, err)
		}
	}
	x := newRouteIndex()
	x.save(routeEntry{key: "s", member: "fallback", seq: 2, expires: 20})
	x.save(routeEntry{key: "s", member: "old", seq: 1, expires: 40})
	if x.get("s", 19).member != "fallback" || x.get("s", 20).member != "" {
		t.Fatal("旧响应覆盖新绑定或空闲期限失效")
	}
	if x.digest("1/2/openai", []byte("same")) == x.digest("1/3/openai", []byte("same")) {
		t.Fatal("不同组共用了会话摘要")
	}
}
