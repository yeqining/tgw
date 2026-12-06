package drill

import (
	"net/http"
	"strings"
	"testing"
)

// TestS10ProtocolConversion 对应 S10：用 Anthropic Messages 协议调用只有 OpenAI 协议上游的 token group，
// 调用成功且调用记录里 converted 为 1；组内有同协议成员时不发生转换。
func TestS10ProtocolConversion(t *testing.T) {
	reset(t)

	// 只有 Anthropic 协议上游 C 的 token group。
	conv := newKey(t, "s10-conv", upC)
	same := gw.message(conv.key, conv.model, false)
	if same.status != http.StatusOK || !strings.Contains(string(same.body), `"type":"message"`) {
		t.Fatalf("Anthropic 协议入站、上游同为 Anthropic 协议时应直接透传：status=%d body=%s", same.status, same.body)
	}
	if c := gw.callByID(same.header.Get("X-TGW-Request-Id")); c.Converted || !servedOnlyBy(c, upC) {
		t.Errorf("同协议调用不应经过转换：%+v", c)
	}

	// OpenAI 协议入站：请求转换成 Anthropic 协议发给 C，响应再转换回 OpenAI 格式。
	for _, stream := range []bool{false, true} {
		r := gw.chat(conv.key, conv.model, stream)
		if r.status != http.StatusOK {
			t.Fatalf("跨协议调用应成功（stream=%t）：status=%d body=%s", stream, r.status, r.body)
		}
		body := string(r.body)
		if stream {
			if !strings.Contains(body, "data: ") || !strings.Contains(body, "data: [DONE]") {
				t.Errorf("转换后的流应是 OpenAI 的流式格式：%q", body)
			}
		} else if !strings.Contains(body, `"object":"chat.completion"`) || !strings.Contains(body, `"content":"`) {
			t.Errorf("转换后的响应应是 OpenAI Chat Completions 格式：%s", body)
		}
		c := gw.callByID(r.header.Get("X-TGW-Request-Id"))
		if !c.Converted || !servedOnlyBy(c, upC) || c.Outcome != "success" {
			t.Errorf("调用记录应标明经过协议转换（stream=%t）：%+v", stream, c)
		}
		t.Logf("S10：OpenAI → Anthropic 转换（stream=%t）成功，converted=1", stream)
	}

	// 同协议优先：组内同时有 OpenAI 上游 A 与 Anthropic 上游 C 时，两种入站协议都不发生转换。
	mixed := newKey(t, "s10-mixed", upA, upC)
	for i := 0; i < 30; i++ {
		r := gw.chat(mixed.key, mixed.model, false)
		if r.status != http.StatusOK {
			t.Fatalf("混合组的调用应成功：status=%d body=%s", r.status, r.body)
		}
		if c := gw.callByID(r.header.Get("X-TGW-Request-Id")); c.Converted || !servedOnlyBy(c, upA) {
			t.Fatalf("OpenAI 协议入站时应优先选同协议的成员 A：%+v", c)
		}
		m := gw.message(mixed.key, mixed.model, false)
		if m.status != http.StatusOK {
			t.Fatalf("混合组的调用应成功：status=%d body=%s", m.status, m.body)
		}
		if c := gw.callByID(m.header.Get("X-TGW-Request-Id")); c.Converted || !servedOnlyBy(c, upC) {
			t.Fatalf("Anthropic 协议入站时应优先选同协议的成员 C：%+v", c)
		}
	}
	t.Log("S10：组内有同协议成员时，30 轮调用都没有发生转换")
}
