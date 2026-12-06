package gateway

import (
	"context"
	"net"
	"net/http"
	"time"

	"tgw/internal/model"
)

// connectTimeoutKey 在请求上下文里携带本次请求的连接超时。
// 每个上游可以单独覆盖超时（规格 FR-001），而 HTTP 客户端是全局共享的，所以由拨号器按请求读取。
type connectTimeoutKey struct{}

// NewUpstreamClient 创建发往上游的 HTTP 客户端。
//   - 不跟随重定向：上游的重定向对调用方没有意义，按故障处理。
//   - 不转发调用方的 Accept-Encoding，由客户端自己协商并透明解压，
//     这样转发路径上处理的一定是明文的 SSE 或 JSON。
func NewUpstreamClient(snap *model.Holder) *http.Client {
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialWithPerRequestTimeout(snap),
		TLSHandshakeTimeout:   15 * time.Second,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		ExpectContinueTimeout: time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func dialWithPerRequestTimeout(snap *model.Holder) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		timeout := time.Duration(snap.Load().Settings.Health.ConnectTimeoutMS) * time.Millisecond
		if v, ok := ctx.Value(connectTimeoutKey{}).(time.Duration); ok && v > 0 {
			timeout = v
		}
		d := net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
		return d.DialContext(ctx, network, addr)
	}
}
