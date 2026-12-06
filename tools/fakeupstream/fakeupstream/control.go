package fakeupstream

import (
	"errors"
	"fmt"
	"time"
)

// Mode 是假上游对推理请求采取的行为。
type Mode string

const (
	// ModeOK 正常响应。
	ModeOK Mode = "ok"
	// ModeStatus500 返回 HTTP 500，响应体是当前协议的服务端错误体。
	ModeStatus500 Mode = "status500"
	// ModeAuth401 返回 HTTP 401，响应体是当前协议的鉴权错误体。
	ModeAuth401 Mode = "auth401"
	// ModeRateLimit 返回 HTTP 429；RetryAfter 大于 0 时带 retry-after 头（单位秒）。
	ModeRateLimit Mode = "rate_limit"
	// ModeQuotaExhausted 返回 HTTP 429 与智谱格式的配额耗尽错误体；
	// ResetIn（分钟）大于 0 时带 retry-after 头（换算成秒）。
	ModeQuotaExhausted Mode = "quota_exhausted"
	// ModeSlow 延迟 DelayMs 毫秒后才发第一个字节，之后正常响应。
	ModeSlow Mode = "slow"
	// ModeMidFail 流式请求在发出两段内容后直接断开连接；非流式请求退化为 ModeOK。
	ModeMidFail Mode = "mid_fail"
)

// DefaultSlowDelayMs 是 slow 模式下 DelayMs 为 0 时采用的延迟。
const DefaultSlowDelayMs = 60000

// Control 是控制端点的完整状态。POST /__control 时只有 Mode 必填，
// 其余字段省略即视为 0；每次请求都整体替换当前状态。
type Control struct {
	Mode Mode `json:"mode"`
	// DelayMs 只在 slow 模式下使用，单位毫秒；为 0 时取 DefaultSlowDelayMs。
	DelayMs int `json:"delayMs"`
	// RetryAfter 只在 rate_limit 模式下使用，单位秒。
	RetryAfter int `json:"retryAfter"`
	// ResetIn 只在 quota_exhausted 模式下使用，单位分钟：重置时刻等于当前时间加这么多元。
	ResetIn int `json:"resetIn"`
}

// validate 检查 mode 是否已知、数值字段是否非负。
func (c Control) validate() error {
	if c.Mode == "" {
		return errors.New("mode 必填")
	}
	switch c.Mode {
	case ModeOK, ModeStatus500, ModeAuth401, ModeRateLimit, ModeQuotaExhausted, ModeSlow, ModeMidFail:
	default:
		return fmt.Errorf("未知的 mode %q", string(c.Mode))
	}
	for _, f := range []struct {
		name string
		v    int
	}{
		{"delayMs", c.DelayMs},
		{"retryAfter", c.RetryAfter},
		{"resetIn", c.ResetIn},
	} {
		if f.v < 0 {
			return fmt.Errorf("%s 不能为负数", f.name)
		}
	}
	return nil
}

// slowDelay 返回 slow 模式实际采用的延迟。
func (c Control) slowDelay() time.Duration {
	ms := c.DelayMs
	if ms <= 0 {
		ms = DefaultSlowDelayMs
	}
	return time.Duration(ms) * time.Millisecond
}

// quotaRetryAfterSeconds 返回 quota_exhausted 模式的 retry-after 头取值：
// ResetIn 以分钟计，换算成秒后与错误文案里的重置时刻一致；0 表示不带该头。
func (c Control) quotaRetryAfterSeconds() int {
	return c.ResetIn * 60
}
