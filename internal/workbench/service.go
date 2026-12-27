package workbench

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"tgw/internal/model"
)

// Service 是侧车回调 TGW 的无状态服务要用到的外部读取（contracts/workbench-api.md 第 3 节）。
// 两个服务都不写库、不排队、不回调，也不保存请求里的任务快照。
type Service struct {
	// Calls 按执行标识读网关的调用记录（含每次尝试），按开始时间升序。只读。
	Calls func(ctx context.Context, execution string) ([]*model.Call, error)
	// Check 是冻结检查证据（kind:"check"）的只读依赖（T735）；为 nil 时回答 501 not_wired。
	Check *CheckService
	// Project 是项目资料证据（kind:"project"）的只读依赖（T736）；为 nil 时回答 501 not_wired。
	Project *ProjectService
}

const (
	internalTokenHeader = "X-TGW-Workbench-Token"
	internalBodyLimit   = 1 << 20
)

// InternalHandler 返回侧车回调 TGW 的入口：POST /internal/workbench/evaluate 与 /internal/workbench/evidence。
// 与看板接口分开挂载，不套看板守卫：它只认本机回环地址上带本次启动令牌的非浏览器请求。
// 令牌每次启动随机生成，只放进侧车进程的环境（env.go），工作台没有运行时没有有效令牌。
func (m *Manager) InternalHandler(svc Service) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/internal/workbench/evaluate", func(w http.ResponseWriter, r *http.Request) {
		var req EvaluateRequest
		if reason := m.readInternal(r, &req); reason != nil {
			writeInternalError(w, reason)
			return
		}
		if reason := req.validate(); reason != nil {
			writeInternalError(w, reason)
			return
		}
		started := time.Now()
		res := Evaluate(&req)
		slog.Debug("工作台内部服务：evaluate", "tasks", len(req.Tasks), "start", len(res.Start), "yield", len(res.Yield),
			"ms", time.Since(started).Milliseconds())
		writeInternalJSON(w, http.StatusOK, res)
	})
	mux.HandleFunc("/internal/workbench/evidence", func(w http.ResponseWriter, r *http.Request) {
		var req EvidenceRequest
		if reason := m.readInternal(r, &req); reason != nil {
			writeInternalError(w, reason)
			return
		}
		started := time.Now()
		res, reason := evidence(r.Context(), svc, &req)
		if reason != nil {
			writeInternalError(w, reason)
			return
		}
		// 日志只记操作名、类型、动作号与耗时，不记正文。
		slog.Debug("工作台内部服务：evidence", "kind", req.Kind, "action", req.Action,
			"ms", time.Since(started).Milliseconds())
		writeInternalJSON(w, http.StatusOK, res)
	})
	return mux
}

// readInternal 核对一个内部请求并把正文读进 body。通过返回 nil；否则返回原因，调用方直接回答。
//
// 四道关：对端地址是回环；不像浏览器发出的请求（没有 Origin 与 Sec-Fetch-*）；方法是 POST；令牌与本次启动的一致，
// 且工作台正在运行。之后要求 JSON 正文，不超过上限，字段都是已知的。
func (m *Manager) readInternal(r *http.Request, body any) *Error {
	if ip := remoteIP(r.RemoteAddr); ip == nil || !ip.IsLoopback() {
		return coded(CodeForbidden, "内部服务只接受本机回环地址的请求")
	}
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" || r.Header.Get("Sec-Fetch-Mode") != "" {
		return coded(CodeForbidden, "内部服务不接受浏览器发出的请求")
	}
	if r.Method != http.MethodPost {
		return coded(CodeMethodNotAllowed, "内部服务只接受 POST")
	}
	m.mu.Lock()
	token, running := m.internalToken, m.state == StateReady && m.proc != nil
	m.mu.Unlock()
	provided := r.Header.Get(internalTokenHeader)
	if !running || provided == "" || subtle.ConstantTimeCompare([]byte(provided), []byte(token)) != 1 {
		return coded(CodeUnauthorized, "缺少或错误的内部令牌")
	}
	if ct := strings.ToLower(r.Header.Get("Content-Type")); !strings.HasPrefix(ct, "application/json") {
		return coded(CodeInvalidRequest, "正文必须是 JSON")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, internalBodyLimit+1))
	if err != nil || len(raw) > internalBodyLimit {
		return coded(CodeInvalidRequest, "读取正文失败或正文过大")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields() // 侧车与 TGW 随同一个包交付，出现未知字段就是两边版本不一致
	if err := dec.Decode(body); err != nil {
		return coded(CodeInvalidRequest, "正文不是合法的 JSON 或有未知字段")
	}
	if dec.More() {
		return coded(CodeInvalidRequest, "正文之后还有多余的内容")
	}
	return nil
}

// remoteIP 取出地址里的 IP；解析不了时返回 nil。
func remoteIP(addr string) net.IP {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	return net.ParseIP(host)
}

func writeInternalJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeInternalError(w http.ResponseWriter, reason *Error) {
	status := http.StatusInternalServerError
	switch reason.Code {
	case CodeInvalidRequest:
		status = http.StatusBadRequest
	case CodeUnauthorized:
		status = http.StatusUnauthorized
	case CodeForbidden:
		status = http.StatusForbidden
	case CodeMethodNotAllowed:
		status = http.StatusMethodNotAllowed
	case CodeNotFound:
		status = http.StatusNotFound
	case CodeDigestMismatch:
		status = http.StatusConflict
	case CodeNotWired:
		status = http.StatusNotImplemented
	}
	writeInternalJSON(w, status, map[string]any{"error": map[string]string{"code": reason.Code, "message": reason.Message}})
}
