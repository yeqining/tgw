// Package admin 实现看板后端接口（contracts/dashboard-api.md）：访问保护、实时推送、
// 配置的读写与热更新、调用记录与统计。
package admin

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"

	"tgw/internal/model"
	"tgw/internal/store"
)

// guard 实现看板的访问保护（contracts/dashboard-api.md 第 2 节）。
//
// 本机的其他网页可以通过浏览器向 localhost 发请求，所以要同时防三件事：
//   - 跨站请求：写操作必须带会话令牌，令牌只能由同源页面读到；
//   - 跨站的 Origin 与 Sec-Fetch-Site：直接拒绝；
//   - DNS 重绑定：Host 必须是 localhost 或 IP 字面量，域名一律拒绝。
//
// 任何响应都不带 CORS 头，其他网页无法读取响应内容。
type guard struct{ token string }

func newGuard() *guard {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		panic("crypto/rand 不可用：" + err.Error())
	}
	return &guard{token: hex.EncodeToString(buf)}
}

func (g *guard) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hostAllowed(r.Host) {
			writeError(w, http.StatusForbidden, "forbidden_host", "Host 头不是本机地址或 IP，请求被拒绝")
			return
		}
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			writeError(w, http.StatusForbidden, "cross_site", "不接受跨站请求")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && !sameOrigin(origin, r) {
			writeError(w, http.StatusForbidden, "cross_origin", "请求来源与看板不同源")
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-TGW-Session")), []byte(g.token)) != 1 {
			writeError(w, http.StatusUnauthorized, "missing_session", "缺少或错误的会话凭证，请刷新看板页面后重试")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// hostAllowed 报告 Host 头是否是 localhost 或 IP 字面量（可带端口）。
func hostAllowed(host string) bool {
	name := host
	if i := strings.LastIndex(host, "]"); i >= 0 { // [::1]:8787
		name = host[1:i]
	} else if i := strings.LastIndex(host, ":"); i >= 0 {
		name = host[:i]
	}
	if strings.EqualFold(name, "localhost") {
		return true
	}
	return net.ParseIP(name) != nil
}

func sameOrigin(origin string, r *http.Request) bool {
	return origin == "http://"+r.Host || origin == "https://"+r.Host
}

// writeJSON 输出一个 JSON 响应。
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// writeError 按契约的格式输出错误：{"error":{"code":"...","message":"..."}}。
func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

// writeErrorExtra 同 writeError，并在 error 对象里附加字段。
func writeErrorExtra(w http.ResponseWriter, status int, code, msg string, extra map[string]any) {
	e := map[string]any{"code": code, "message": msg}
	for k, v := range extra {
		e[k] = v
	}
	writeJSON(w, status, map[string]any{"error": e})
}

// codedErr 是带接口错误码的错误（v0.2 的语义错误：unattended_ack_required、agent_in_use、group_unchanged 等）。
type codedErr struct {
	status int
	code   string
	msg    string
	// extra 是附加在 error 对象里的字段（如 group_invalid 的可用 token group 列表）。
	extra map[string]any
}

func (e *codedErr) Error() string { return e.msg }

// coded 构造一个带错误码的错误。
func coded(status int, code, msg string) error {
	return &codedErr{status: status, code: code, msg: msg}
}

// fail 把内部错误翻译成接口错误。
func fail(w http.ResponseWriter, err error) {
	var ce *codedErr
	if errors.As(err, &ce) {
		writeErrorExtra(w, ce.status, ce.code, ce.msg, ce.extra)
		return
	}
	// 任务接口的语义错误（受理被拒、状态不允许、任务不存在）：映射成合同里的错误码
	if mapped := taskErr(err); mapped != err {
		fail(w, mapped)
		return
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "记录不存在")
	case errors.Is(err, store.ErrAcceptanceConflict):
		writeError(w, http.StatusConflict, "acceptance_conflict", err.Error())
	case errors.Is(err, store.ErrDraftDispatched):
		writeError(w, http.StatusConflict, "draft_dispatched", "这条草稿已经转正入队，不能再修改或重复调度")
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "conflict", "名称或路径已存在")
	case model.IsValidation(err):
		writeError(w, http.StatusUnprocessableEntity, "invalid", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "internal", "服务内部错误："+err.Error())
	}
}

// decode 解析 JSON 请求体；body 为空时返回 false 且不报错。
func decode[T any](w http.ResponseWriter, r *http.Request) (T, bool) {
	var v T
	if r.Body == nil || r.ContentLength == 0 {
		return v, true
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20))
	if err := dec.Decode(&v); err != nil {
		writeError(w, http.StatusBadRequest, "bad_json", "请求体不是合法的 JSON")
		return v, false
	}
	return v, true
}

// parseID 从路径参数里读出 id。
func parseID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	var id int64
	if _, err := fmt.Sscan(r.PathValue(name), &id); err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "bad_id", "路径里的 id 无效")
		return 0, false
	}
	return id, true
}
