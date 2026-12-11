package model

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// ValidationError 表示输入不符合规格里的校验规则；接口层把它映射成 422。
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return e.Msg }

// Invalid 构造一条校验错误。
func Invalid(format string, args ...any) error {
	return &ValidationError{Msg: fmt.Sprintf(format, args...)}
}

// IsValidation 报告 err 是否是校验错误。
func IsValidation(err error) bool {
	var ve *ValidationError
	return errors.As(err, &ve)
}

// 时间常量（毫秒）。
const (
	MinuteMS int64 = 60_000
	HourMS   int64 = 3_600_000
	DayMS    int64 = 86_400_000
)

var modelNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)

// ValidateModelName 检查 token group 的模型名（data-model.md 2.5）。
func ValidateModelName(name string) error {
	if !modelNameRe.MatchString(name) || strings.Contains(name, "..") || strings.Contains(name, "//") {
		return Invalid("模型名「%s」无效：只允许字母、数字、点、下划线、连字符、斜杠，以字母或数字开头，最长 128 个字符", name)
	}
	return nil
}

// ValidateName 检查通用名称字段：非空，最长 64 个字符。
func ValidateName(field, name string) error {
	if strings.TrimSpace(name) == "" {
		return Invalid("%s 不能为空", field)
	}
	if len([]rune(name)) > 64 {
		return Invalid("%s 最长 64 个字符", field)
	}
	return nil
}

// NormalizeBaseURL 规范化上游的接口地址：http 或 https 的绝对地址，不带查询串、片段与末尾斜杠。
func NormalizeBaseURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", Invalid("接口地址「%s」无效：必须是 http 或 https 的绝对地址", raw)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", Invalid("接口地址「%s」无效：不能带查询串或片段", raw)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// ValidateThreshold 检查阈字的字段（data-model.md 第 5 节）。
func ValidateThreshold(t *Threshold) error {
	if err := ValidateName("阈值名称", t.Name); err != nil {
		return err
	}
	switch t.Unit {
	case UnitRequests, UnitTokens:
	default:
		return Invalid("阈值的计量单位「%s」无效：只支持 requests（次数）与 tokens（流量）", t.Unit)
	}
	switch t.WindowKind {
	case WindowFixed, WindowSliding, WindowCalendar:
	default:
		return Invalid("窗口语义「%s」无效", t.WindowKind)
	}
	if t.WindowSizeMS <= 0 || t.WindowSizeMS%MinuteMS != 0 {
		return Invalid("窗口长度必须是正的整分钟数")
	}
	if t.WindowKind == WindowCalendar {
		if t.WindowSizeMS > DayMS || DayMS%t.WindowSizeMS != 0 {
			return Invalid("日历对齐的窗口长度不能超过 24 小时，且必须能整除 24 小时")
		}
		if _, err := time.LoadLocation(t.Timezone); err != nil {
			return Invalid("日历对齐需要有效的时区名")
		}
	}
	if t.LimitCount <= 0 {
		return Invalid("阈值上限必须大于 0")
	}
	if t.Mode != ModeEnforce && t.Mode != ModeObserve {
		return Invalid("阈值模式「%s」无效", t.Mode)
	}
	return nil
}

// ValidateRetentionDays 检查保留期不短于任何一条在用阈值的窗口长度（规格 FR-060）。
func ValidateRetentionDays(days int, thresholds []*Threshold) error {
	if days < 1 {
		return Invalid("保留期必须至少 1 天")
	}
	for _, t := range thresholds {
		if int64(days)*DayMS < t.WindowSizeMS {
			return Invalid("保留期 %d 天短于阈值「%s」的窗口长度", days, t.Name)
		}
	}
	return nil
}

// CalendarWindow 返回包含 now 的、按时区对齐的窗口的起点与终点（Unix 毫秒）。
// 窗口从当地零点开始按窗口长度依次排列；跨夏令时的日子按当地时刻计算。
func CalendarWindow(tz string, sizeMS int64, now int64) (start, end int64, err error) {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return 0, 0, Invalid("时区「%s」无效", tz)
	}
	t := time.UnixMilli(now).In(loc)
	y, m, d := t.Date()
	midnight := time.Date(y, m, d, 0, 0, 0, 0, loc)
	k := int64(t.Sub(midnight) / (time.Duration(sizeMS) * time.Millisecond))
	if k < 0 {
		k = 0
	}
	startT := midnight.Add(time.Duration(k*sizeMS) * time.Millisecond)
	endT := midnight.Add(time.Duration((k+1)*sizeMS) * time.Millisecond)
	return startT.UnixMilli(), endT.UnixMilli(), nil
}

// CalendarWindowAfter 返回日历对齐窗口结束之后、包含 now 的新窗口；与 CalendarWindow 相同，只是为了命名清晰。
func CalendarWindowAfter(tz string, sizeMS int64, now int64) (int64, int64, error) {
	return CalendarWindow(tz, sizeMS, now)
}

// ValidateQuotaRule 检查自定义配额耗尽规则：状态码与关键字至少填一个。
func ValidateQuotaRule(r *QuotaRule) error {
	if r.MatchStatus == nil && strings.TrimSpace(r.MatchBodyKeyword) == "" {
		return Invalid("配额耗尽规则「%s」至少要填匹配状态码或响应内容关键字", r.Name)
	}
	if r.MatchStatus != nil && (*r.MatchStatus < 100 || *r.MatchStatus > 599) {
		return Invalid("匹配状态码必须在 100 到 599 之间")
	}
	if r.CooldownMS != nil && (*r.CooldownMS < 1_000 || *r.CooldownMS > 30*DayMS) {
		return Invalid("自定义下架时长必须在 1 秒到 30 天之间")
	}
	return nil
}
