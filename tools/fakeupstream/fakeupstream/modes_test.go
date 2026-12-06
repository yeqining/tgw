package fakeupstream

import (
	"context"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// errorCase 是一个返回错误状态的模式用例。
type errorCase struct {
	name           string
	ctl            Control
	stream         bool
	wantStatus     int
	wantRetry      string // 期望的 retry-after 头；空表示不应带
	wantXRetry     string // 期望的 x-should-retry 头
	checkOpenAI    func(t *testing.T, body string)
	checkAnthropic func(t *testing.T, body string)
}

func TestErrorModes(t *testing.T) {
	cases := []errorCase{
		{
			name: "status500", ctl: Control{Mode: ModeStatus500}, wantStatus: 500, wantXRetry: "true",
			checkOpenAI:    checkOpenAIError("server_error", nil),
			checkAnthropic: checkAnthropicError("api_error"),
		},
		{
			name: "status500-stream", ctl: Control{Mode: ModeStatus500}, stream: true, wantStatus: 500, wantXRetry: "true",
			checkOpenAI:    checkOpenAIError("server_error", nil),
			checkAnthropic: checkAnthropicError("api_error"),
		},
		{
			name: "auth401", ctl: Control{Mode: ModeAuth401}, wantStatus: 401, wantXRetry: "false",
			checkOpenAI:    checkOpenAIError("invalid_request_error", "invalid_api_key"),
			checkAnthropic: checkAnthropicError("authentication_error"),
		},
		{
			name: "rate_limit-no-header", ctl: Control{Mode: ModeRateLimit}, wantStatus: 429, wantXRetry: "true",
			checkOpenAI:    checkOpenAIError("rate_limit_error", "rate_limit_exceeded"),
			checkAnthropic: checkAnthropicError("rate_limit_error"),
		},
		{
			name: "rate_limit-retry-after-7", ctl: Control{Mode: ModeRateLimit, RetryAfter: 7}, wantStatus: 429, wantRetry: "7", wantXRetry: "true",
			checkOpenAI:    checkOpenAIError("rate_limit_error", "rate_limit_exceeded"),
			checkAnthropic: checkAnthropicError("rate_limit_error"),
		},
		{
			name: "quota_exhausted-no-header", ctl: Control{Mode: ModeQuotaExhausted}, wantStatus: 429, wantXRetry: "true",
			checkOpenAI: checkZhipuQuota(0), checkAnthropic: checkZhipuQuota(0),
		},
		{
			name: "quota_exhausted-reset-in-5", ctl: Control{Mode: ModeQuotaExhausted, ResetIn: 5}, wantStatus: 429, wantRetry: "300", wantXRetry: "true",
			checkOpenAI: checkZhipuQuota(5), checkAnthropic: checkZhipuQuota(5),
		},
	}
	for _, tc := range bothProtos {
		for _, c := range cases {
			t.Run(string(tc.proto)+"/"+c.name, func(t *testing.T) {
				_, srv := newTestServer(t, tc.proto)
				setControl(t, srv.URL, c.ctl)

				body := `{"model":"m"}`
				if c.stream {
					body = `{"model":"m","stream":true}`
				}
				resp, raw := post(t, srv.URL, tc.path, body)
				if resp.StatusCode != c.wantStatus {
					t.Fatalf("返回 %d，期望 %d：%s", resp.StatusCode, c.wantStatus, raw)
				}
				if got := resp.Header.Get("Retry-After"); got != c.wantRetry {
					t.Errorf("retry-after 头是 %q，期望 %q", got, c.wantRetry)
				}
				if got := resp.Header.Get("x-should-retry"); got != c.wantXRetry {
					t.Errorf("x-should-retry 头是 %q，期望 %q", got, c.wantXRetry)
				}
				if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
					t.Errorf("Content-Type 是 %q，期望 application/json", ct)
				}
				switch tc.proto {
				case ProtoOpenAI:
					c.checkOpenAI(t, raw)
				case ProtoAnthropic:
					c.checkAnthropic(t, raw)
				}
			})
		}
	}
}

func checkOpenAIError(wantType string, wantCode any) func(t *testing.T, body string) {
	return func(t *testing.T, body string) {
		var got openaiErrorEnvelope
		decodeJSON(t, body, &got)
		if got.Error.Type != wantType {
			t.Errorf("error.type 是 %q，期望 %q", got.Error.Type, wantType)
		}
		if got.Error.Code != wantCode {
			t.Errorf("error.code 是 %v，期望 %v", got.Error.Code, wantCode)
		}
		if got.Error.Message == "" {
			t.Error("error.message 为空")
		}
		if strings.Contains(body, `"param":`) && !strings.Contains(body, `"param":null`) {
			t.Errorf("param 应为 null：%s", body)
		}
	}
}

func checkAnthropicError(wantType string) func(t *testing.T, body string) {
	return func(t *testing.T, body string) {
		var got anthropicEvent
		decodeJSON(t, body, &got)
		if got.Type != "error" {
			t.Errorf("type 是 %q，期望 error", got.Type)
		}
		if got.Error == nil || got.Error.Type != wantType {
			t.Errorf("error 是 %+v，期望 type %q", got.Error, wantType)
		}
		if !strings.HasPrefix(got.RequestID, "req_") {
			t.Errorf("request_id 是 %q，期望 req_ 前缀", got.RequestID)
		}
	}
}

var quotaMessageRe = regexp.MustCompile(`^已达到 5 小时使用上限。您的限额将在 (\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}) 重置$`)

// checkZhipuQuota 核对智谱格式的配额耗尽错误体：两种协议下都用它。
func checkZhipuQuota(resetIn int) func(t *testing.T, body string) {
	return func(t *testing.T, body string) {
		var got zhipuError
		decodeJSON(t, body, &got)
		if got.Error.Code != "1316" {
			t.Errorf("error.code 是 %q，期望 1316", got.Error.Code)
		}
		m := quotaMessageRe.FindStringSubmatch(got.Error.Message)
		if m == nil {
			t.Fatalf("error.message 是 %q，不符合智谱 1316 的文案格式", got.Error.Message)
		}
		resetAt, err := time.ParseInLocation("2006-01-02 15:04:05", m[1], time.Local)
		if err != nil {
			t.Fatalf("文案里的重置时刻 %q 解析失败：%v", m[1], err)
		}
		now := time.Now()
		want := now.Add(time.Duration(resetIn) * time.Minute)
		if resetAt.Before(want.Add(-time.Minute)) || resetAt.After(want.Add(time.Minute)) {
			t.Errorf("文案里的重置时刻是 %s，期望约为 %s", m[1], want.Format("2006-01-02 15:04:05"))
		}
		// 两种协议都是同一个响应体，不该混入 OpenAI 或 Anthropic 的字段。
		for _, k := range []string{`"type"`, `"request_id"`} {
			if strings.Contains(body, k) {
				t.Errorf("配额耗尽错误体里出现 %s：%s", k, body)
			}
		}
	}
}

func TestSlowDelaysFirstByte(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, tc := range bothProtos {
			name := string(tc.proto) + "/non-stream"
			body := `{"model":"m"}`
			if stream {
				name = string(tc.proto) + "/stream"
				body = `{"model":"m","stream":true}`
			}
			t.Run(name, func(t *testing.T) {
				_, srv := newTestServer(t, tc.proto)
				setControl(t, srv.URL, Control{Mode: ModeSlow, DelayMs: 300})

				start := time.Now()
				resp, raw := post(t, srv.URL, tc.path, body)
				elapsed := time.Since(start)
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("返回 %d，期望 200：%s", resp.StatusCode, raw)
				}
				if elapsed < 300*time.Millisecond {
					t.Errorf("延迟 %v 后才响应，期望至少 300ms", elapsed)
				}
				// 延迟之后走的是正常路径：文本完整；流式要完整走到结束事件。
				if stream {
					if n, text := contentFrames(t, tc.proto, parseSSE(t, raw)); n < 2 || text != "hello from A" {
						t.Errorf("流式内容 %d 段、文本 %q，期望至少 2 段且拼出 hello from A", n, text)
					}
				} else if !strings.Contains(raw, "hello from A") {
					t.Errorf("非流式响应里没有完整文本：%s", raw)
				}
				// 延迟之后走的是正常路径：流式要完整走到结束事件。
				var streamEnd string
				switch tc.proto {
				case ProtoOpenAI:
					streamEnd = "data: [DONE]"
				case ProtoAnthropic:
					streamEnd = "event: message_stop"
				}
				if stream != strings.Contains(raw, streamEnd) {
					t.Errorf("stream=%t 时流结束标记 %q 的出现情况不对：%s", stream, streamEnd, raw)
				}
			})
		}
	}
}

func TestSlowDefaultDelayAndControlStaysResponsive(t *testing.T) {
	_, srv := newTestServer(t, ProtoOpenAI)
	setControl(t, srv.URL, Control{Mode: ModeSlow}) // delayMs 为 0：取默认 60 秒

	// 请求在 300 毫秒后超时：说明假上游确实在等，而不是立刻响应。
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/chat/completions", strings.NewReader(`{"model":"m"}`))
	_, err := http.DefaultClient.Do(req)
	if err == nil {
		t.Fatal("slow 模式下请求在 300ms 内就得到了响应，期望仍在等待")
	}

	// 等待期间控制端点仍然可用，并且计入了这个推理请求。
	start := time.Now()
	setControl(t, srv.URL, Control{Mode: ModeOK})
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("控制端点响应用了 %v，不应受 slow 影响", elapsed)
	}
	if got := getStats(t, srv.URL); got.Requests != 1 {
		t.Errorf("计数是 %+v，期望 requests=1", got)
	}

	// 改回 ok 后立刻恢复。
	resp, _ := post(t, srv.URL, "/v1/chat/completions", `{"model":"m"}`)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("恢复 ok 后返回 %d，期望 200", resp.StatusCode)
	}
}

func TestMidFailStreamAbortsAfterTwoContentFrames(t *testing.T) {
	for _, tc := range bothProtos {
		t.Run(string(tc.proto), func(t *testing.T) {
			_, srv := newTestServer(t, tc.proto)
			setControl(t, srv.URL, Control{Mode: ModeMidFail})

			resp, raw, readErr := postRaw(t, srv.URL, tc.path, `{"model":"m","stream":true}`)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("返回 %d，期望先给出 200", resp.StatusCode)
			}
			if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
				t.Errorf("Content-Type 是 %q，期望 text/event-stream", ct)
			}
			if readErr == nil {
				t.Fatalf("连接被正常关闭了，期望读到错误；收到的流：\n%s", raw)
			}
			if !errors.Is(readErr, io.ErrUnexpectedEOF) {
				t.Errorf("读错误是 %v，期望 unexpected EOF", readErr)
			}

			events := parseSSE(t, string(raw))
			count, text := contentFrames(t, tc.proto, events)
			if count != 2 || text != "hello from" {
				t.Errorf("断开前收到 %d 段内容、文本 %q，期望 2 段且为 hello from", count, text)
			}
			for _, e := range events {
				switch {
				case e.data == "[DONE]":
					t.Error("不应发送 [DONE]")
				case strings.Contains(e.data, `"finish_reason":"stop"`):
					t.Error("不应发送 finish_reason: stop")
				case e.event == "content_block_stop" || e.event == "message_delta" || e.event == "message_stop":
					t.Errorf("不应发送结束事件 %s", e.event)
				}
			}
			if tc.proto == ProtoAnthropic {
				want := []string{"message_start", "content_block_start", "ping", "content_block_delta", "content_block_delta"}
				if got := eventTypes(events); strings.Join(got, ",") != strings.Join(want, ",") {
					t.Errorf("收到的事件是 %v，期望 %v", got, want)
				}
			}
		})
	}
}

func TestMidFailNonStreamBehavesAsOK(t *testing.T) {
	for _, tc := range bothProtos {
		t.Run(string(tc.proto), func(t *testing.T) {
			_, srv := newTestServer(t, tc.proto)
			setControl(t, srv.URL, Control{Mode: ModeMidFail})
			resp, raw := post(t, srv.URL, tc.path, `{"model":"m"}`)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("返回 %d，期望 200：%s", resp.StatusCode, raw)
			}
			if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type 是 %q，期望非流式的 application/json", ct)
			}
			if !strings.Contains(raw, "hello from A") {
				t.Errorf("响应里没有完整文本：%s", raw)
			}
		})
	}
}

func TestModesApplyPerRequestNotPerConnection(t *testing.T) {
	// 模式在请求之间切换，复用同一条 keep-alive 连接也要即时生效。
	_, srv := newTestServer(t, ProtoOpenAI)
	client := &http.Client{}
	post := func(body string) int {
		resp, err := client.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := post(`{"model":"m"}`); got != 200 {
		t.Fatalf("ok 模式返回 %d", got)
	}
	setControl(t, srv.URL, Control{Mode: ModeAuth401})
	if got := post(`{"model":"m"}`); got != 401 {
		t.Errorf("auth401 模式返回 %d，期望 401", got)
	}
	setControl(t, srv.URL, Control{Mode: ModeRateLimit, RetryAfter: 3})
	if got := post(`{"model":"m"}`); got != 429 {
		t.Errorf("rate_limit 模式返回 %d，期望 429", got)
	}
	setControl(t, srv.URL, Control{Mode: ModeOK})
	if got := post(`{"model":"m"}`); got != 200 {
		t.Errorf("恢复 ok 后返回 %d，期望 200", got)
	}
	if got := getStats(t, srv.URL); got != (Stats{Requests: 4, ControlRequests: 3}) {
		t.Errorf("计数是 %+v", got)
	}
}

func TestRetryAfterHeaderMatchesControlValue(t *testing.T) {
	_, srv := newTestServer(t, ProtoAnthropic)
	for _, secs := range []int{1, 60, 7200} {
		setControl(t, srv.URL, Control{Mode: ModeRateLimit, RetryAfter: secs})
		resp, _ := post(t, srv.URL, "/v1/messages", `{"model":"m"}`)
		if got := resp.Header.Get("Retry-After"); got != strconv.Itoa(secs) {
			t.Errorf("retryAfter=%d 时 retry-after 头是 %q", secs, got)
		}
	}
	for _, mins := range []int{1, 5, 1440} {
		setControl(t, srv.URL, Control{Mode: ModeQuotaExhausted, ResetIn: mins})
		resp, _ := post(t, srv.URL, "/v1/messages", `{"model":"m"}`)
		if got := resp.Header.Get("Retry-After"); got != strconv.Itoa(mins*60) {
			t.Errorf("resetIn=%d 分钟时 retry-after 头是 %q，期望 %d 秒", mins, got, mins*60)
		}
	}
}
