package gateway

import (
	"testing"

	"tgw/internal/model"
)

// TestUpstreamURL 覆盖各家的地址写法：接口地址是 API 根地址，以版本段结尾时只补端点路径。
func TestUpstreamURL(t *testing.T) {
	cases := []struct {
		base  string
		proto model.Protocol
		want  string
	}{
		{"https://api.openai.com", model.ProtocolOpenAI, "https://api.openai.com/v1/chat/completions"},
		{"https://api.openai.com/v1", model.ProtocolOpenAI, "https://api.openai.com/v1/chat/completions"},
		{"https://api.openai.com/v1/", model.ProtocolOpenAI, "https://api.openai.com/v1/chat/completions"},
		{"https://open.bigmodel.cn/api/paas/v4", model.ProtocolOpenAI, "https://open.bigmodel.cn/api/paas/v4/chat/completions"},
		{"https://open.bigmodel.cn/api/coding/paas/v4", model.ProtocolOpenAI, "https://open.bigmodel.cn/api/coding/paas/v4/chat/completions"},
		{"https://dashscope.aliyuncs.com/compatible-mode/v1", model.ProtocolOpenAI, "https://dashscope.aliyuncs.com/compatible-mode/v1/chat/completions"},
		{"https://api.deepseek.com", model.ProtocolOpenAI, "https://api.deepseek.com/v1/chat/completions"},
		{"https://api.anthropic.com", model.ProtocolAnthropic, "https://api.anthropic.com/v1/messages"},
		{"https://api.deepseek.com/anthropic", model.ProtocolAnthropic, "https://api.deepseek.com/anthropic/v1/messages"},
		{"https://api.minimax.io/anthropic", model.ProtocolAnthropic, "https://api.minimax.io/anthropic/v1/messages"},
		{"https://api.anthropic.com/v1", model.ProtocolAnthropic, "https://api.anthropic.com/v1/messages"},
		{"http://127.0.0.1:9000", model.ProtocolOpenAI, "http://127.0.0.1:9000/v1/chat/completions"},
		// 以数字开头的才是版本段；普通单词不算。
		{"https://example.com/v2ray", model.ProtocolOpenAI, "https://example.com/v2ray/v1/chat/completions"},
		{"https://example.com/vault", model.ProtocolOpenAI, "https://example.com/vault/v1/chat/completions"},
	}
	for _, c := range cases {
		if got := upstreamURL(c.base, c.proto); got != c.want {
			t.Errorf("upstreamURL(%q, %s) = %q，想要 %q", c.base, c.proto, got, c.want)
		}
	}
}
