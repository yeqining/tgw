package protocol

import (
	"net/http"
	"strings"

	"tgw/internal/model"
)

// forwardRequestHeaders 是可以原样转发给上游的请求头（contracts/gateway-api.md 第 5 节）。
// 协议特有的头如 anthropic-version、anthropic-beta 必须原样转发，对取值不做白名单。
var forwardRequestHeaders = map[string]bool{
	"content-type": true, "accept": true, "openai-beta": true, "x-request-id": true,
}

// forwardRequestPrefixes 是按前缀转发给上游的请求头。
var forwardRequestPrefixes = []string{"anthropic-", "x-stainless-", "x-client-"}

// neverForwardHeaders 绝不转发给上游：调用方的凭据、主机信息与逐跳头。
var neverForwardHeaders = map[string]bool{
	"authorization": true, "x-api-key": true, "host": true, "cookie": true, "content-length": true,
	"connection": true, "accept-encoding": true, "transfer-encoding": true, "upgrade": true,
	"te": true, "keep-alive": true, "proxy-authorization": true, "proxy-connection": true,
	"openai-organization": true, "openai-project": true, "x-tgw-session": true,
}

// UpstreamRequestHeaders 构造发往上游的请求头：转发协议特有的头，换上上游自己的凭据。
func UpstreamRequestHeaders(in http.Header, credential string, proto model.Protocol) http.Header {
	out := http.Header{}
	for k, v := range in {
		lk := strings.ToLower(k)
		if neverForwardHeaders[lk] {
			continue
		}
		ok := forwardRequestHeaders[lk]
		for _, p := range forwardRequestPrefixes {
			if strings.HasPrefix(lk, p) {
				ok = true
			}
		}
		if ok {
			out[k] = v
		}
	}
	if out.Get("Content-Type") == "" {
		out.Set("Content-Type", "application/json")
	}
	if out.Get("Accept") == "" {
		out.Set("Accept", "application/json, text/event-stream")
	}
	if proto == model.ProtocolAnthropic {
		out.Set("x-api-key", credential)
		if out.Get("anthropic-version") == "" {
			out.Set("anthropic-version", "2023-06-01")
		}
	} else {
		out.Set("Authorization", "Bearer "+credential)
	}
	return out
}

// passResponseHeaders 是可以透传给调用方的上游响应头。
var passResponseHeaders = map[string]bool{
	"content-type": true, "request-id": true, "x-request-id": true, "retry-after": true,
	"x-should-retry": true, "openai-processing-ms": true, "openai-version": true,
	"x-envoy-upstream-service-time": true,
}

// passResponsePrefixes 是按前缀透传给调用方的上游响应头（限流相关的头）。
var passResponsePrefixes = []string{"x-ratelimit-", "anthropic-ratelimit-"}

// PassthroughResponseHeaders 返回可以透传给调用方的上游响应头。
// 其余响应头不透传，避免带出上游的账户、内部地址或基础设施信息（宪章原则 I）。
func PassthroughResponseHeaders(in http.Header) http.Header {
	out := http.Header{}
	for k, v := range in {
		lk := strings.ToLower(k)
		ok := passResponseHeaders[lk]
		for _, p := range passResponsePrefixes {
			if strings.HasPrefix(lk, p) {
				ok = true
			}
		}
		if ok {
			out[k] = v
		}
	}
	return out
}

// ExtractKey 从请求里取出对外 Key：x-api-key 优先于 Authorization: Bearer（contracts/gateway-api.md 第 1 节）。
func ExtractKey(h http.Header) string {
	if k := strings.TrimSpace(h.Get("x-api-key")); k != "" {
		return k
	}
	a := h.Get("Authorization")
	if len(a) > 7 && strings.EqualFold(a[:7], "Bearer ") {
		return strings.TrimSpace(a[7:])
	}
	return ""
}

// ModelsResponseFormat 报告 GET /v1/models 应该用哪种协议的格式：带 anthropic-version 头时用 Anthropic 格式。
func ModelsResponseFormat(h http.Header) model.Protocol {
	if h.Get("anthropic-version") != "" {
		return model.ProtocolAnthropic
	}
	return model.ProtocolOpenAI
}

// EncodeModels 生成模型列表响应。
func EncodeModels(p model.Protocol, names []string) []byte {
	var b strings.Builder
	if p == model.ProtocolAnthropic {
		b.WriteString(`{"data":[`)
		for i, n := range names {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(`{"type":"model","id":"` + jsonString(n) + `","display_name":"` + jsonString(n) + `"}`)
		}
		b.WriteString(`],"has_more":false}`)
		return []byte(b.String())
	}
	b.WriteString(`{"object":"list","data":[`)
	for i, n := range names {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{"id":"` + jsonString(n) + `","object":"model","owned_by":"tgw"}`)
	}
	b.WriteString(`]}`)
	return []byte(b.String())
}

func jsonString(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		default:
			if r < 0x20 {
				continue
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}
