package web

import (
	"bytes"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
)

// StaticHandler 托管看板的单页应用。静态文件已经编进可执行文件，运行时不需要 Node。
func StaticHandler() http.Handler {
	return staticHandler(false)
}

// DesktopHandler 只改变看板入口的界面标识。不授予额外权限，不改变 API 会话校验。
func DesktopHandler() http.Handler {
	return staticHandler(true)
}

func staticHandler(desktop bool) http.Handler {
	dist, ok := Dist()
	if !ok {
		return http.HandlerFunc(notBuilt)
	}
	fileServer := http.FileServer(http.FS(dist))
	index, _ := fs.ReadFile(dist, "index.html")
	if desktop {
		index = bytes.Replace(index, []byte("<head>"), []byte(`<head><meta name="tgw-desktop" content="1">`), 1)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "" {
			p = "index.html"
		}
		if _, err := fs.Stat(dist, p); err != nil || (desktop && p == "index.html") {
			// 单页应用：找不到的路径回退到入口页面，由前端路由处理。
			if desktop {
				w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; object-src 'none'; frame-src 'none'; base-uri 'none'; frame-ancestors 'none'")
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			w.Write(index)
			return
		}
		if p == "index.html" {
			w.Header().Set("Cache-Control", "no-cache")
		} else if strings.HasPrefix(p, "assets/") {
			// 构建产物带内容哈希，可以长期缓存。
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		fileServer.ServeHTTP(w, r)
	})
}

// notBuilt 是看板尚未构建时显示的页面。
func notBuilt(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusServiceUnavailable)
	fmt.Fprint(w, `<!doctype html><meta charset="utf-8"><title>TGW</title>
<body style="font-family:system-ui,sans-serif;max-width:40rem;margin:4rem auto;line-height:1.7">
<h1>TGW 看板尚未构建</h1>
<p>网关接口已经在运行，但看板页面的静态文件还没有构建。</p>
<p>在项目根目录执行 <code>scripts/build.ps1</code>（它会先运行 <code>npm --prefix web run build</code>，再编译），
或在开发时运行 <code>scripts/dev.ps1</code> 使用 Vite 开发服务器。</p>
</body>`)
}
