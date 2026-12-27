package workbench

import (
	"bytes"
	"encoding/json"
	"html"
	"io/fs"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"time"

	"tgw/internal/workbench/ui"
)

// Handler 返回 /workbench/ 的同源入口：界面静态资源，以及 /workbench/api/ 与 /workbench/ws/ 的反向代理。
// 访问保护（Host、来源、看板会话）由接口层套在外面（internal/admin 的 WorkbenchHandler）。
func (m *Manager) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle(apiPrefix, m.apiProxy())
	mux.Handle(wsPrefix, http.HandlerFunc(m.serveWebSocket))
	mux.Handle(prefix, m.static())
	mux.Handle(prefix+"/", m.static())
	return mux
}

func writeJSONError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": message}})
}

// unavailable 在工作台没有就绪时回答：接口请求得到 503 与原因（不伪装成空结果）；
// 页面导航得到「工作台未启用」的说明页，并链接回看板的工作台入口页。
func (m *Manager) unavailable(w http.ResponseWriter, r *http.Request, reason *Error, page bool) {
	if !page || !strings.Contains(r.Header.Get("Accept"), "text/html") {
		if reason.Code == CodeNotReady {
			w.Header().Set("Retry-After", "2")
		}
		writeJSONError(w, http.StatusServiceUnavailable, reason.Code, reason.Message)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte(unavailablePage(reason.Message)))
}

func unavailablePage(message string) string {
	return `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">` +
		`<title>TGW · 任务工作台</title></head><body style="font-family:system-ui,sans-serif;max-width:40rem;margin:4rem auto;line-height:1.7;padding:0 1rem">` +
		`<h1>任务工作台未启用</h1><p>` + html.EscapeString(message) + `</p>` +
		`<p>网关、配置与调用记录不受影响。<a href="/workbench">打开工作台启用页</a>　<a href="/">返回看板</a></p></body></html>`
}

// static 托管工作台界面（上游 GUI 的构建产物，不含业务数据或凭据）。界面用 hash 路由，
// 找不到的路径回退到入口页面。响应一律不缓存：升级之后不会留着旧的界面（contracts/sidecar.md 第 3 节）。
func (m *Manager) static() http.Handler {
	dist, built := ui.Dist()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if _, _, err := m.endpoint(); err != nil {
			m.unavailable(w, r, err, true)
			return
		}
		if !built {
			writeJSONError(w, http.StatusServiceUnavailable, CodeComponentMissing, "工作台界面没有构建进这个程序")
			return
		}
		name := path.Clean("/" + strings.TrimPrefix(r.URL.Path, prefix))
		if name == "/" || name == "/.keep" {
			name = "/index.html"
		}
		if name != "/index.html" {
			if st, statErr := fs.Stat(dist, name[1:]); statErr != nil || st.IsDir() {
				name = "/index.html"
			}
		}
		data, err := fs.ReadFile(dist, name[1:])
		if err != nil {
			data, err = fs.ReadFile(dist, "index.html")
			name = "/index.html"
		}
		if err != nil {
			writeJSONError(w, http.StatusServiceUnavailable, CodeComponentMissing, "工作台界面文件缺失")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		// 不用 FileServer：它会把 /index.html 重定向到 ./，而 hash 路由的入口就是 /workbench/ 本身。
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
	})
}

// apiProxy 把 /workbench/api/<rest> 转发到侧车的 /v1/<rest>：先过接口闸门（policy.go），再由反向代理覆盖侧车令牌。
// 浏览器带来的 X-OpenWorker-*、看板会话凭证、Cookie、来源与转发头一律不转过去；返回里的 Cookie 与 CORS 头剥掉
// （contracts/sidecar.md 第 3 节）。浏览器与页面脚本不接触侧车令牌。
func (m *Manager) apiProxy() http.Handler {
	gate := newRouteGate()
	transport := &http.Transport{
		Proxy:               nil, // 侧车只在本机回环上，不走环境里的代理
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 32,
		IdleConnTimeout:     65 * time.Second,
		DisableCompression:  true,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base, token, err := m.endpoint()
		if err != nil {
			m.unavailable(w, r, err, false)
			return
		}
		r = r.Clone(r.Context())
		rest := strings.TrimPrefix(r.URL.Path, apiPrefix)
		// 界面以 /workbench/api 为 httpBase 再拼 /v1/...，得到 /workbench/api/v1/...；
		// 契约里的 /workbench/api/<rest> 与界面的 /workbench/api/v1/<rest> 都对应侧车的 /v1/<rest>。
		if rest == "v1" || strings.HasPrefix(rest, "v1/") {
			r.URL.Path = "/" + rest
		} else {
			r.URL.Path = "/v1/" + rest
		}
		r.URL.RawPath = ""
		if reason := gate.check(r); reason != nil {
			writeJSONError(w, http.StatusForbidden, reason.Code, reason.Message)
			return
		}
		target, _ := url.Parse(base) // base 形如 http://127.0.0.1:<端口>
		proxy := &httputil.ReverseProxy{
			Transport: transport,
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(target)
				for name := range pr.Out.Header {
					lower := strings.ToLower(name)
					if strings.HasPrefix(lower, "x-openworker-") || strings.HasPrefix(lower, "x-ocw-") ||
						strings.HasPrefix(lower, "x-forwarded-") || lower == "forwarded" || lower == "cookie" ||
						lower == "x-tgw-session" || lower == "origin" || lower == "referer" {
						pr.Out.Header.Del(name)
					}
				}
				pr.Out.Header.Set("X-OpenWorker-Token", token)
			},
			ModifyResponse: func(res *http.Response) error {
				res.Header.Del("Set-Cookie")
				for name := range res.Header {
					if strings.HasPrefix(strings.ToLower(name), "access-control-") {
						res.Header.Del(name)
					}
				}
				return nil
			},
			ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
				writeJSONError(w, http.StatusServiceUnavailable, CodeUpstream, "工作台进程没有响应")
			},
		}
		proxy.ServeHTTP(w, r)
	})
}
