package signals

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
)

var now = time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC).UnixMilli() // 北京时间 10:00

func classify(status int, body string, hdr map[string]string, rules ...Rule) Result {
	h := http.Header{}
	for k, v := range hdr {
		h.Set(k, v)
	}
	return ClassifyResponse(status, h, []byte(body), rules, now)
}

// TestClassifyTable 覆盖 research.md D-5 分类表的每一行。
func TestClassifyTable(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		hdr    map[string]string
		kind   Kind
	}{
		{"2xx 成功", 200, `{}`, nil, KindSuccess},
		{"500 服务端错误", 500, `{"error":{"message":"boom"}}`, nil, KindFailure},
		{"502", 502, `bad gateway`, nil, KindFailure},
		{"504", 504, ``, nil, KindFailure},
		{"529 过载（Anthropic）", 529, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, nil, KindFailure},
		{"408", 408, ``, nil, KindFailure},
		{"429 无响应头", 429, `{"error":{"type":"rate_limit_error"}}`, nil, KindRateLimited},
		{"401", 401, `{"error":{"message":"invalid x-api-key"}}`, nil, KindCredentialInvalid},
		{"403", 403, `forbidden`, nil, KindCredentialInvalid},
		{"404", 404, `{"error":{"message":"model not found"}}`, nil, KindModelNotFound},
		{"400 调用方错误", 400, `{"error":{"message":"max_tokens: Field required"}}`, nil, KindCallerError},
		{"413", 413, `too large`, nil, KindCallerError},
		{"422", 422, ``, nil, KindCallerError},
		{"内容拦截", 400, `{"error":{"code":"1301","message":"内容安全"}}`, nil, KindCallerError},
	}
	for _, c := range cases {
		got := classify(c.status, c.body, c.hdr)
		if got.Kind != c.kind {
			t.Errorf("%s：得到 %v，想要 %v", c.name, got.Kind, c.kind)
		}
		if c.kind == KindCallerError && string(got.Body) != c.body {
			t.Errorf("%s：调用方错误的响应体应原样保留", c.name)
		}
	}
}

func TestRateLimitRetryAfter(t *testing.T) {
	got := classify(429, ``, map[string]string{"Retry-After": "7"})
	if got.Kind != KindRateLimited || got.RetryAfter != 7*time.Second {
		t.Errorf("秒数形式的 retry-after 解析不对：%+v", got)
	}
	at := time.UnixMilli(now).Add(30 * time.Second).UTC().Format(http.TimeFormat)
	got = classify(429, ``, map[string]string{"Retry-After": at})
	if got.Kind != KindRateLimited || got.RetryAfter != 30*time.Second {
		t.Errorf("HTTP 日期形式的 retry-after 解析不对：%+v", got)
	}
	got = classify(429, ``, map[string]string{"X-Ratelimit-Reset-Requests": "1s", "X-Ratelimit-Reset-Tokens": "6m0s"})
	if got.RetryAfter != 6*time.Minute {
		t.Errorf("x-ratelimit-reset-* 应取较长的那个：%+v", got)
	}
	// MiniMax 的 2062 是套餐速率限制，属于瞬时限流而不是配额耗尽。
	got = classify(429, `{"base_resp":{"status_code":2062,"status_msg":"超出 M Plan 速率限制"}}`, nil)
	if got.Kind != KindRateLimited {
		t.Errorf("MiniMax 2062 应归为瞬时限流，得到 %v", got.Kind)
	}
}

func TestBuiltinQuotaRules(t *testing.T) {
	mm := classify(429, `{"base_resp":{"status_code":2056,"status_msg":"超出M Plan资源限制"}}`, nil)
	if mm.Kind != KindQuotaExhausted || mm.ResetAt != nil {
		t.Errorf("MiniMax 2056 应归为配额耗尽且没有重置时刻：%+v", mm)
	}
	// 2026-12-23 实测 api.minimax.cn/v1：业务码只写在文案末尾的括号里，没有 status_code 字段。
	mmText := classify(429, `{"error":{"message":"已达到 Token Plan 用量上限：请升级 Token Plan 套餐或购买积分补充用量。 (2056)","type":"rate_limit_error"}}`, nil)
	if mmText.Kind != KindQuotaExhausted || mmText.ResetAt != nil {
		t.Errorf("文案末尾带 (2056) 的 MiniMax 429 应归为配额耗尽：%+v", mmText)
	}
	mmText2 := classify(429, `{"error":{"message":"套餐额度已用完 (2067)"}}`, nil)
	if mmText2.Kind != KindQuotaExhausted {
		t.Errorf("文案末尾带 (2067) 的 MiniMax 429 应归为配额耗尽：%+v", mmText2)
	}
	// 2062 是套餐速率限制，仍按瞬时限流处理。
	mmRate := classify(429, `{"error":{"message":"超出 M Plan 速率限制 (2062)"}}`, nil)
	if mmRate.Kind != KindRateLimited {
		t.Errorf("文案末尾带 (2062) 的 MiniMax 429 应归为瞬时限流：%+v", mmRate)
	}
	glm := classify(429, `{"error":{"code":"1316","message":"已达到 5 小时使用上限。您的限额将在 2026-12-05 15:00:00 重置"}}`, nil)
	want := time.Date(2026, 12, 5, 15, 0, 0, 0, tzShanghai).UnixMilli()
	if glm.Kind != KindQuotaExhausted || glm.ResetAt == nil || *glm.ResetAt != want {
		t.Errorf("智谱 1316 应解析出重置时刻：得到 %+v，想要 %d", glm, want)
	}
	ali := classify(429, `{"error":{"message":"hour allocated quota exceeded","type":"user_error"}}`, nil)
	if ali.Kind != KindQuotaExhausted {
		t.Errorf("阿里云配额耗尽应被识别，得到 %v", ali.Kind)
	}
	oa := classify(429, `{"error":{"message":"You exceeded your current quota","type":"insufficient_quota","code":"insufficient_quota"}}`, nil)
	if oa.Kind != KindQuotaExhausted {
		t.Errorf("OpenAI insufficient_quota 应被识别，得到 %v", oa.Kind)
	}
	// 带 retry-after 的配额耗尽：重置时刻取响应头。
	q := classify(429, `hour allocated quota exceeded`, map[string]string{"Retry-After": "120"})
	if q.ResetAt == nil || *q.ResetAt != now+120_000 {
		t.Errorf("重置时刻应来自 retry-after：%+v", q)
	}
}

func TestCustomRule(t *testing.T) {
	status := 403
	cooldown := int64(10 * model.MinuteMS)
	rules := []Rule{
		{MatchStatus: &status, MatchBodyKeyword: "plan exhausted", CooldownMS: &cooldown, Enabled: true},
		{MatchBodyKeyword: "disabled-rule", Enabled: false},
	}
	got := classify(403, `{"error":{"message":"plan exhausted"}}`, nil, rules...)
	if got.Kind != KindQuotaExhausted || got.CooldownMS == nil || *got.CooldownMS != cooldown {
		t.Errorf("自定义规则应生效：%+v", got)
	}
	if got := classify(403, `{"error":{"message":"forbidden"}}`, nil, rules...); got.Kind != KindCredentialInvalid {
		t.Errorf("不匹配自定义规则时按状态码归类，得到 %v", got.Kind)
	}
	if got := classify(500, `disabled-rule`, nil, rules...); got.Kind != KindFailure {
		t.Errorf("停用的规则不应生效，得到 %v", got.Kind)
	}
}

func TestClassifyError(t *testing.T) {
	if got := ClassifyError(context.DeadlineExceeded, nil); got.Kind != KindFailure || got.Hint == "" {
		t.Errorf("超时应归为故障并带摘要：%+v", got)
	}
	if got := ClassifyError(errors.New("x"), context.Canceled); got.Kind != KindCancelled {
		t.Errorf("调用方断开应归为取消：%+v", got)
	}
	if got := ClassifyError(&net.OpError{Op: "dial", Err: errors.New("connection refused")}, nil); got.Kind != KindFailure {
		t.Errorf("连接失败应归为故障：%+v", got)
	}
	if got := ClassifyError(nil, nil); got.Kind != KindSuccess {
		t.Errorf("没有错误应是成功：%+v", got)
	}
}

func TestErrorKind(t *testing.T) {
	cases := map[[2]string]Kind{
		{"rate_limit_error", ""}:                  KindRateLimited,
		{"overloaded_error", ""}:                  KindFailure,
		{"api_error", ""}:                         KindFailure,
		{"invalid_request_error", ""}:             KindCallerError,
		{"authentication_error", ""}:              KindCredentialInvalid,
		{"not_found_error", ""}:                   KindModelNotFound,
		{"", "insufficient_quota"}:                KindQuotaExhausted,
		{"messages.error", "rate_limit_exceeded"}: KindRateLimited,
	}
	for in, want := range cases {
		if got := ErrorKind(in[0], in[1]); got != want {
			t.Errorf("ErrorKind(%q, %q) = %v，想要 %v", in[0], in[1], got, want)
		}
	}
}

func TestHintClipped(t *testing.T) {
	long := fmt.Sprintf(`{"error":{"message":"%s"}}`, strings.Repeat("x", 500))
	got := classify(500, long, nil)
	if len([]rune(got.Hint)) > 200 {
		t.Errorf("摘要应被裁到 200 个字符以内，得到 %d", len([]rune(got.Hint)))
	}
	if got := classify(400, `{"error":{"message":"a\nb  c"}}`, nil); got.Hint != "a b c" {
		t.Errorf("摘要里的换行与多余空格应被折叠：%q", got.Hint)
	}
}
