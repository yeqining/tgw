package protocol

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"tgw/internal/model"
)

// APIError 是 TGW 自己生成的错误，对应 contracts/gateway-api.md 第 4 节。
// 由上游可用性引起的错误由 TGW 按入站协议统一生成，不带上游标识（规格 FR-012）。
type APIError struct {
	Status  int
	OpenAI  [2]string // OpenAI 格式的 type 与 code
	Claude  string    // Anthropic 格式的 error.type
	Message string
	// ResetAt 是可重试时刻（Unix 毫秒），429 与 503 使用。
	ResetAt *int64
	// Reason 写进 X-TGW-Reason 响应头：threshold 或 no_upstream。
	Reason string
}

func (e *APIError) Error() string { return e.Message }

// 错误一览（contracts/gateway-api.md 第 4.2 节）。
func ErrInvalidKey() *APIError {
	return &APIError{Status: http.StatusUnauthorized, OpenAI: [2]string{"invalid_request_error", "invalid_api_key"},
		Claude: "authentication_error", Message: "对外 Key 无效、已停用、已吊销或已过期"}
}

func ErrModelNotAllowed(name string) *APIError {
	return &APIError{Status: http.StatusForbidden, OpenAI: [2]string{"invalid_request_error", "model_not_allowed"},
		Claude: "permission_error", Message: fmt.Sprintf("这个 Key 无权访问模型「%s」", name)}
}

func ErrModelNotFound(name string) *APIError {
	return &APIError{Status: http.StatusNotFound, OpenAI: [2]string{"invalid_request_error", "model_not_found"},
		Claude: "not_found_error", Message: fmt.Sprintf("模型「%s」不存在", name)}
}

func ErrBadRequest(msg string) *APIError {
	return &APIError{Status: http.StatusBadRequest, OpenAI: [2]string{"invalid_request_error", "invalid_request"},
		Claude: "invalid_request_error", Message: "请求无法处理：" + msg}
}

// ErrInternal 表示 TGW 自身出了问题（例如数据库不可写），与上游无关。
func ErrInternal() *APIError {
	return &APIError{Status: http.StatusInternalServerError, OpenAI: [2]string{"server_error", "internal_error"},
		Claude: "api_error", Message: "网关内部错误，请稍后重试"}
}

func ErrNotFound() *APIError {
	return &APIError{Status: http.StatusNotFound, OpenAI: [2]string{"invalid_request_error", "not_found"},
		Claude: "not_found_error", Message: "接口不存在"}
}

func ErrMethodNotAllowed() *APIError {
	return &APIError{Status: http.StatusMethodNotAllowed, OpenAI: [2]string{"invalid_request_error", "method_not_allowed"},
		Claude: "invalid_request_error", Message: "不支持的请求方法"}
}

// ErrThreshold 表示对外 Key 的阈值达到上限（规格 FR-032）。desc 是阈值的名称。
func ErrThreshold(desc string, resetAt *int64) *APIError {
	e := &APIError{Status: http.StatusTooManyRequests, OpenAI: [2]string{"rate_limit_error", "threshold_exceeded"},
		Claude: "rate_limit_error", ResetAt: resetAt, Reason: "threshold",
		Message: fmt.Sprintf("阈值「%s」已达到上限%s", desc, resetSuffix("重置", resetAt))}
	return e
}

// ErrNoUpstream 表示组内没有可承接调用的成员（规格 FR-024）。
func ErrNoUpstream(resetAt *int64) *APIError {
	return &APIError{Status: http.StatusServiceUnavailable, OpenAI: [2]string{"server_error", "no_upstream_available"},
		Claude: "overloaded_error", ResetAt: resetAt, Reason: "no_upstream",
		Message: "暂无可用上游" + resetSuffix("恢复", resetAt)}
}

// ErrUpstreamFailed 表示尝试过的成员全部失败。
func ErrUpstreamFailed() *APIError {
	return &APIError{Status: http.StatusBadGateway, OpenAI: [2]string{"server_error", "upstream_failed"},
		Claude: "api_error", Message: "尝试过的上游都失败了，请稍后重试"}
}

func resetSuffix(verb string, resetAt *int64) string {
	if resetAt == nil {
		return ""
	}
	return "，将于 " + time.UnixMilli(*resetAt).Local().Format("15:04:05") + " " + verb
}

// Code 返回 TGW 的错误码（写入调用记录的 error_code）。
func (e *APIError) Code() string { return e.OpenAI[1] }

// WriteError 按入站协议写出错误响应，并带上可重试提示（contracts/gateway-api.md 第 4.3 节）。
// Responses 入站的错误体与 OpenAI 方向形状相同（contracts/gateway-responses.md 4.1 节）。
func WriteError(w http.ResponseWriter, p model.Protocol, e *APIError, requestID string, now int64) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("X-TGW-Request-Id", requestID)
	if e.ResetAt != nil {
		wait := (*e.ResetAt - now + 999) / 1000
		if wait < 1 {
			wait = 1
		}
		h.Set("Retry-After", fmt.Sprint(wait))
		h.Set("X-TGW-Reset-At", time.UnixMilli(*e.ResetAt).UTC().Format(time.RFC3339))
		h.Set("X-TGW-Reason", e.Reason)
	} else if e.Status < 500 && e.Status != http.StatusTooManyRequests {
		h.Set("x-should-retry", "false")
	}
	w.WriteHeader(e.Status)
	var body []byte
	switch p {
	case model.ProtocolAnthropic:
		body, _ = json.Marshal(map[string]any{"type": "error",
			"error": map[string]string{"type": e.Claude, "message": e.Message}, "request_id": requestID})
	case model.ProtocolResponses:
		// 与 OpenAI 方向同一个形状，走 default；单独列出来是为了让「入站三种协议都考虑到了」一眼可见。
		fallthrough
	default:
		body, _ = json.Marshal(map[string]any{"error": map[string]any{
			"message": e.Message, "type": e.OpenAI[0], "param": nil, "code": e.OpenAI[1]}})
	}
	w.Write(body)
}

// WriteStreamError 在流已经开始之后以协议约定的方式结束响应（contracts/gateway-api.md 第 4.4 节）。
// 此时响应头已经发出，不能再切换上游。
// Responses 入站的帧见 contracts/gateway-responses.md 4.3 节：一帧 event: error，之后不再发 response.completed——
// 发了就等于告诉调用方这次响应正常结束。
func WriteStreamError(w http.ResponseWriter, p model.Protocol, msg string) {
	switch p {
	case model.ProtocolAnthropic:
		body, _ := json.Marshal(map[string]any{"type": "error",
			"error": map[string]string{"type": "api_error", "message": msg}})
		w.Write(FormatEvent("error", body))
		return
	case model.ProtocolResponses:
		body, _ := json.Marshal(map[string]any{"type": "error",
			"code": "server_error", "message": msg, "param": nil})
		w.Write(FormatEvent("error", body))
		return
	}
	body, _ := json.Marshal(map[string]any{"error": map[string]string{
		"message": msg, "type": "server_error", "code": "upstream_disconnected"}})
	w.Write(FormatEvent("", body))
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}
