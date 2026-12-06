package fakeupstream

import (
	"strings"
	"testing"
	"time"
)

func TestSplitChunks(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"hello from A", []string{"hello", " from", " A"}},
		{"", nil},
		{"   ", nil},
		{"a  b ", []string{"a", "  b"}},
		{" tab\tsep", []string{" tab", "\tsep"}},
		{"你好 世界", []string{"你好", " 世界"}},
	}
	for _, c := range cases {
		got := splitChunks(c.in)
		if strings.Join(got, "") != strings.Join(c.want, "") {
			t.Errorf("splitChunks(%q) = %q，期望 %q", c.in, got, c.want)
		}
		for i := 1; i < len(got); i++ {
			if !strings.HasPrefix(got[i], " ") && !strings.HasPrefix(got[i], "\t") {
				t.Errorf("splitChunks(%q)：第 %d 段 %q 应以它前面的空白开头", c.in, i, got[i])
			}
		}
	}
}

func TestParseInferenceRequest(t *testing.T) {
	if got := (inferenceRequest{}); parseInferenceRequest(nil) != got {
		t.Error("空请求体应得到零值")
	}
	if got := parseInferenceRequest([]byte("not json")); got.Stream || got.Model != "" || got.includeUsage() {
		t.Errorf("非 JSON 请求体应得到零值，得到 %+v", got)
	}
	if got := parseInferenceRequest([]byte(`null`)); got.Stream {
		t.Errorf("null 请求体应是非流式，得到 %+v", got)
	}
	if got := parseInferenceRequest([]byte(`[{"stream":true}]`)); got.Stream {
		t.Errorf("数组请求体应是非流式，得到 %+v", got)
	}

	got := parseInferenceRequest([]byte(`{"model":"m","stream":true,"stream_options":{"include_usage":true}}`))
	if got.Model != "m" || !got.Stream || !got.includeUsage() {
		t.Errorf("解析结果 %+v 不对", got)
	}
	got = parseInferenceRequest([]byte(`{"stream":true,"stream_options":{"include_usage":false}}`))
	if got.includeUsage() {
		t.Error("include_usage 为 false 时不应报告要求用量")
	}
	got = parseInferenceRequest([]byte(`{"stream":true}`))
	if got.includeUsage() {
		t.Error("没有 stream_options 时不应报告要求用量")
	}
	if got := (inferenceRequest{}).modelOr("fake-model"); got != "fake-model" {
		t.Errorf("modelOr 的默认值是 %q", got)
	}
}

func TestControlValidate(t *testing.T) {
	for _, m := range []Mode{ModeOK, ModeStatus500, ModeAuth401, ModeRateLimit, ModeQuotaExhausted, ModeSlow, ModeMidFail} {
		if err := (Control{Mode: m}).validate(); err != nil {
			t.Errorf("mode %q 应合法：%v", m, err)
		}
	}
	for _, c := range []Control{
		{},
		{Mode: "OK"},
		{Mode: "mid-fail"},
		{Mode: ModeSlow, DelayMs: -1},
		{Mode: ModeRateLimit, RetryAfter: -1},
		{Mode: ModeQuotaExhausted, ResetIn: -1},
	} {
		if err := c.validate(); err == nil {
			t.Errorf("Control%+v 应被拒绝", c)
		}
	}
}

func TestSlowDelayAndQuotaRetryAfter(t *testing.T) {
	if got := (Control{Mode: ModeSlow}).slowDelay(); got != DefaultSlowDelayMs*time.Millisecond {
		t.Errorf("delayMs 为 0 时的延迟是 %v，期望 %d 毫秒", got, DefaultSlowDelayMs)
	}
	if got := (Control{Mode: ModeSlow, DelayMs: 1500}).slowDelay(); got != 1500*time.Millisecond {
		t.Errorf("延迟是 %v，期望 1.5 秒", got)
	}
	if got := (Control{ResetIn: 5}).quotaRetryAfterSeconds(); got != 300 {
		t.Errorf("resetIn=5 分钟时 retry-after 是 %d，期望 300", got)
	}
	if got := (Control{}).quotaRetryAfterSeconds(); got != 0 {
		t.Errorf("resetIn=0 时 retry-after 是 %d，期望 0（不带该头）", got)
	}
}

func TestProtoPath(t *testing.T) {
	if got := ProtoOpenAI.Path(); got != "/v1/chat/completions" {
		t.Errorf("openai 的路径是 %q", got)
	}
	if got := ProtoAnthropic.Path(); got != "/v1/messages" {
		t.Errorf("anthropic 的路径是 %q", got)
	}
	if got := Proto("grpc").Path(); got != "" {
		t.Errorf("未知协议的路径是 %q，期望空", got)
	}
}
