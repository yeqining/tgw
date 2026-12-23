// Package signals 把上游的一次响应归类（research.md D-5 的分类表）。
// 归类是熔断与切换的统一依据：可用性类问题才触发切换，调用方自己的错误原样返回。
package signals

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"tgw/internal/model"
)

// Kind 是对一次上游响应的归类。
type Kind int

const (
	// KindSuccess 表示上游正常响应。
	KindSuccess Kind = iota
	// KindFailure 是服务故障：连接失败、超时、5xx、流中途断开。
	KindFailure
	// KindRateLimited 是瞬时限流，不是配额窗口。
	KindRateLimited
	// KindQuotaExhausted 是配额窗口耗尽。
	KindQuotaExhausted
	// KindCredentialInvalid 表示凭据失效或无权限（401、403）。
	KindCredentialInvalid
	// KindModelNotFound 表示上游没有这个模型（404）。
	KindModelNotFound
	// KindCallerError 是调用方请求引起的错误，不计入上游健康。
	KindCallerError
	// KindCancelled 表示调用方主动断开。
	KindCancelled
)

// String 返回归类的名称，用于日志与调用记录。
func (k Kind) String() string {
	switch k {
	case KindSuccess:
		return "success"
	case KindFailure:
		return "failure"
	case KindRateLimited:
		return "rate_limited"
	case KindQuotaExhausted:
		return "quota_exhausted"
	case KindCredentialInvalid:
		return "credential_invalid"
	case KindModelNotFound:
		return "model_not_found"
	case KindCallerError:
		return "caller_error"
	case KindCancelled:
		return "cancelled"
	}
	return "unknown"
}

// AttemptOutcome 把归类映射为调用记录里的尝试结果。
func (k Kind) AttemptOutcome() model.AttemptOutcome {
	switch k {
	case KindSuccess:
		return model.AttemptSuccess
	case KindFailure:
		return model.AttemptFailure
	case KindRateLimited:
		return model.AttemptRateLimited
	case KindQuotaExhausted:
		return model.AttemptQuotaExhausted
	case KindCredentialInvalid:
		return model.AttemptCredentialFail
	case KindModelNotFound:
		return model.AttemptModelNotFound
	case KindCallerError:
		return model.AttemptCallerError
	case KindCancelled:
		return model.AttemptCancelled
	}
	return model.AttemptFailure
}

// Rule 是使用者为某个上游配置的自定义配额耗尽识别规则。
type Rule struct {
	MatchStatus      *int
	MatchBodyKeyword string
	CooldownMS       *int64
	Enabled          bool
}

// Result 是一次归类的结果。
type Result struct {
	Kind       Kind
	HTTPStatus int
	// ResetAt 是配额耗尽时的恢复时刻（Unix 毫秒），上游给出了才有。
	ResetAt *int64
	// RetryAfter 是瞬时限流的建议退避时长，上游给出了才有。
	RetryAfter time.Duration
	// CooldownMS 是自定义规则给出的下架时长，上游没给重置时间时使用。
	CooldownMS *int64
	// Hint 是给看板看的一句话摘要，已裁短。
	Hint string
	// Body 是调用方请求错误时需要原样返回的响应体。
	Body []byte
	// Header 是调用方请求错误时需要透传的响应头（已剔除凭据与账户信息）。
	Header http.Header
}

// Success 返回成功结果。
func Success() Result { return Result{Kind: KindSuccess, HTTPStatus: http.StatusOK} }

// Cancelled 返回调用方断开的结果。
func Cancelled() Result { return Result{Kind: KindCancelled} }

// ClassifyError 归类传输层的错误：调用方断开、超时、连接失败。
// ctxErr 是请求上下文的错误，用来区分「调用方断开」与「上游失败」。
func ClassifyError(err error, ctxErr error) Result {
	if err == nil {
		return Success()
	}
	if ctxErr != nil && errors.Is(ctxErr, context.Canceled) {
		return Cancelled()
	}
	var ne net.Error
	hint := "连接上游失败"
	kind := KindFailure
	switch {
	case errors.Is(err, context.Canceled) && ctxErr == nil:
		// 没有上下文取消却收到 Canceled，多半是上游断开，按故障处理。
		hint = "上游中断了连接"
	case errors.Is(err, context.DeadlineExceeded):
		hint = "等待上游响应超时"
	case errors.As(err, &ne) && ne.Timeout():
		hint = "等待上游响应超时"
	case isConnectionRefused(err):
		hint = "无法连接到上游"
	}
	return Result{Kind: kind, Hint: hint}
}

func isConnectionRefused(err error) bool {
	var se *net.OpError
	return errors.As(err, &se) || strings.Contains(err.Error(), "connection refused") ||
		strings.Contains(err.Error(), "no such host") || strings.Contains(err.Error(), "tls:")
}

// builtinQuota 列出已核实的厂商配额耗尽特征（research.md 第 7 节、research/sweep-09）。
// 正则按响应体匹配；厂商响应体的精确结构未逐一抓包核实，所以模式写得较宽。
// MiniMax 的业务码不一定在 status_code 字段里：2026-12-23 实测 api.minimax.cn/v1 的 429 把它写在文案末尾，
// 形如「已达到 Token Plan 用量上限：请升级 Token Plan 套餐或购买积分补充用量。 (2056)」，所以也匹配括号里的业务码。
var builtinQuota = []struct {
	name    string
	pattern *regexp.Regexp
}{
	{"MiniMax 套餐资源限制或额度用完（2056 / 2067）", regexp.MustCompile(`"status_code"\s*:\s*"?(?:2056|2067)\b|[（(]\s*(?:2056|2067)\s*[）)]`)},
	{"智谱 5 小时 / 7 天 / 每周每月上限（1316 / 1317 / 1310）", regexp.MustCompile(`"code"\s*:\s*"?(1316|1317|1310)"?\b`)},
	{"阿里云百炼套餐额度用尽", regexp.MustCompile(`(hour|week|month)\s+allocated quota exceeded`)},
	{"OpenAI 额度用尽（insufficient_quota）", regexp.MustCompile(`"code"\s*:\s*"insufficient_quota"`)},
}

var codeInMessage = regexp.MustCompile(`"(?:status_code|code)"\s*:\s*"?(2056|2067|1316|1317|1310)"?`)

// ClassifyResponse 按上游的状态码、响应头与响应体归类。规则顺序：先看自定义规则，再看内置的配额特征，
// 最后按状态码归类。
func ClassifyResponse(status int, header http.Header, body []byte, rules []Rule, now int64) Result {
	res := Result{HTTPStatus: status, Hint: hint(body)}
	if status >= 200 && status < 300 {
		res.Kind = KindSuccess
		return res
	}
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		if r.MatchStatus != nil && *r.MatchStatus != status {
			continue
		}
		if r.MatchBodyKeyword != "" && !bytes.Contains(body, []byte(r.MatchBodyKeyword)) {
			continue
		}
		if r.MatchStatus == nil && r.MatchBodyKeyword == "" {
			continue
		}
		res.Kind = KindQuotaExhausted
		res.CooldownMS = r.CooldownMS
		res.ResetAt = resetFromHeader(header, now)
		return res
	}
	for _, q := range builtinQuota {
		if q.pattern.Match(body) || (status == http.StatusTooManyRequests && codeInMessage.Match(body)) {
			res.Kind = KindQuotaExhausted
			res.ResetAt = resetFromHeader(header, now)
			if res.ResetAt == nil {
				res.ResetAt = resetFromBody(body)
			}
			res.Hint = q.name
			return res
		}
	}
	switch {
	case status == http.StatusTooManyRequests:
		res.Kind = KindRateLimited
		res.RetryAfter = retryAfterFromHeader(header, now)
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		res.Kind = KindCredentialInvalid
	case status == http.StatusNotFound:
		res.Kind = KindModelNotFound
	case status >= 500 || status == http.StatusRequestTimeout || (status >= 300 && status < 400):
		// 3xx 是没有跟随的重定向，对调用方没有意义，按故障处理。
		res.Kind = KindFailure
	default:
		res.Kind = KindCallerError
		res.Body = bytes.Clone(body)
		res.Header = passthroughHeader(header)
	}
	return res
}

// ErrorKind 归类流式响应里出现的错误事件（上游已返回 200 之后才出错）。status 是未知的，按错误类型判断。
func ErrorKind(errType, errCode string) Kind {
	t := strings.ToLower(errType + " " + errCode)
	switch {
	case strings.Contains(t, "insufficient_quota"), strings.Contains(t, "credit_balance"), strings.Contains(t, "billing"):
		return KindQuotaExhausted
	case strings.Contains(t, "rate_limit"):
		return KindRateLimited
	case strings.Contains(t, "overloaded"), strings.Contains(t, "api_error"), strings.Contains(t, "server_error"):
		return KindFailure
	case strings.Contains(t, "authentication"), strings.Contains(t, "permission"):
		return KindCredentialInvalid
	case strings.Contains(t, "not_found"):
		return KindModelNotFound
	case strings.Contains(t, "invalid_request"):
		return KindCallerError
	}
	return KindFailure
}

// passthroughHeader 只保留可以安全返回给调用方的响应头，剔除可能含凭据或账户信息的头。
func passthroughHeader(h http.Header) http.Header {
	out := http.Header{}
	for k, v := range h {
		switch strings.ToLower(k) {
		case "content-type", "request-id", "retry-after", "x-should-retry", "openai-organization",
			"x-request-id", "trace-id", "x-trace-id":
			out[k] = v
		}
	}
	return out
}

// hint 从响应体里提取一句话摘要：优先取 error.message，没有就取前 200 个字符。
func hint(body []byte) string {
	var env struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message  string `json:"message"`
		BaseResp struct {
			StatusMsg string `json:"status_msg"`
		} `json:"base_resp"`
	}
	if json.Unmarshal(body, &env) == nil {
		for _, m := range []string{env.Error.Message, env.Message, env.BaseResp.StatusMsg} {
			if m != "" {
				return clip(m)
			}
		}
	}
	return clip(string(body))
}

func clip(s string) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > 200 {
		r = r[:200]
	}
	if !utf8.ValidString(string(r)) {
		return ""
	}
	return string(r)
}

// retryAfterFromHeader 解析瞬时限流的退避时长：retry-after（秒数或 HTTP 日期），
// 以及 OpenAI 的 x-ratelimit-reset-requests / x-ratelimit-reset-tokens（时长），取其中最长的。
func retryAfterFromHeader(h http.Header, now int64) time.Duration {
	var best time.Duration
	if ra := h.Get("Retry-After"); ra != "" {
		if d, ok := parseRetryAfter(ra, now); ok && d > best {
			best = d
		}
	}
	for _, name := range []string{"X-Ratelimit-Reset-Requests", "X-Ratelimit-Reset-Tokens"} {
		if d, err := time.ParseDuration(h.Get(name)); err == nil && d > best {
			best = d
		}
	}
	return best
}

func parseRetryAfter(v string, now int64) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if secs, err := strconv.Atoi(v); err == nil {
		if secs < 0 {
			secs = 0
		}
		return time.Duration(secs) * time.Second, true
	}
	if t, err := http.ParseTime(v); err == nil {
		d := t.Sub(time.UnixMilli(now))
		if d < 0 {
			d = 0
		}
		return d, true
	}
	return 0, false
}

// resetFromHeader 把 retry-after 换算成绝对时刻；没有该头时返回 nil。
func resetFromHeader(h http.Header, now int64) *int64 {
	ra := strings.TrimSpace(h.Get("Retry-After"))
	if ra == "" {
		return nil
	}
	if d, ok := parseRetryAfter(ra, now); ok {
		at := now + d.Milliseconds()
		return &at
	}
	return nil
}

// 预编译的「时刻」特征：智谱的错误文案形如「限额将在 2026-12-05 15:00:00 重置」。
var (
	timePlain   = regexp.MustCompile(`\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}`)
	timeRFC3339 = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})`)
)

// tzShanghai 是国内厂商文案里时刻所用的时区；加载失败时退回本地时区。
var tzShanghai = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Shanghai"); err == nil {
		return l
	}
	return time.Local
}()

// resetFromBody 尝试从响应体文案里解析重置时刻（智谱的 next_flush_time）；解析不出返回 nil。
// 该时刻的格式未经官方文档核实，这里兼容「YYYY-MM-DD HH:MM:SS」与 RFC 3339 两种。
func resetFromBody(body []byte) *int64 {
	raw := string(body)
	for _, m := range timePlain.FindAllString(raw, -1) {
		if t, err := time.ParseInLocation("2006-01-02 15:04:05", m, tzShanghai); err == nil {
			at := t.UnixMilli()
			return &at
		}
	}
	for _, m := range timeRFC3339.FindAllString(raw, -1) {
		if t, err := time.Parse(time.RFC3339, m); err == nil {
			at := t.UnixMilli()
			return &at
		}
	}
	return nil
}

// ResetFromRetryAfter 把退避时长换算为绝对时刻。
func ResetFromRetryAfter(d time.Duration, now int64) *int64 {
	at := now + d.Milliseconds()
	return &at
}
