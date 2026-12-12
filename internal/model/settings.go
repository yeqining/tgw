package model

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ListenSettings 是监听地址与端口；修改后需要重启进程才生效。
type ListenSettings struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
}

// HealthSettings 是健康判定的全局默认值。默认值来自 spec.md 的 Assumptions。
type HealthSettings struct {
	FailureThreshold          int   `json:"failureThreshold"`
	CooldownBaseMS            int64 `json:"cooldownBaseMs"`
	CooldownMaxMS             int64 `json:"cooldownMaxMs"`
	CooldownJitterMS          int64 `json:"cooldownJitterMs"`
	BackoffDefaultMS          int64 `json:"backoffDefaultMs"`
	BackoffStreakToEject      int   `json:"backoffStreakToEject"`
	MaxAttemptsPerCall        int   `json:"maxAttemptsPerCall"`
	TimeBudgetMS              int64 `json:"timeBudgetMs"`
	ConnectTimeoutMS          int64 `json:"connectTimeoutMs"`
	StreamFirstByteTimeoutMS  int64 `json:"streamFirstByteTimeoutMs"`
	StreamIdleTimeoutMS       int64 `json:"streamIdleTimeoutMs"`
	NonStreamTotalTimeoutMS   int64 `json:"nonStreamTotalTimeoutMs"`
	RecoverySuccessesRequired int   `json:"recoverySuccessesRequired"`
	RecoverySharePercent      int   `json:"recoverySharePercent"`
}

// ProbeSettings 是周期巡检的开关与间隔。
type ProbeSettings struct {
	Enabled    bool  `json:"enabled"`
	IntervalMS int64 `json:"intervalMs"`
}

// Settings 是全局设置，按组存储在 settings 表里。
type Settings struct {
	Listen           ListenSettings `json:"listen"`
	Health           HealthSettings `json:"health"`
	Probe            ProbeSettings  `json:"probe"`
	Timezone         string         `json:"timezone"`
	LogRetentionDays int            `json:"logRetentionDays"`
	// Schedule 是 v0.2 的调度设置（data-model.md 2.1 节），存放在同一个表的 schedule 键里。
	Schedule ScheduleSettings `json:"schedule"`
}

// DefaultSettings 返回规格里的初始默认值（spec.md Assumptions 的默认值表）。
func DefaultSettings() Settings {
	return Settings{
		Listen: ListenSettings{Address: "127.0.0.1", Port: 8787},
		Health: HealthSettings{
			FailureThreshold:          3,
			CooldownBaseMS:            30_000,
			CooldownMaxMS:             600_000,
			CooldownJitterMS:          5_000,
			BackoffDefaultMS:          60_000,
			BackoffStreakToEject:      5,
			MaxAttemptsPerCall:        3,
			TimeBudgetMS:              180_000,
			ConnectTimeoutMS:          10_000,
			StreamFirstByteTimeoutMS:  60_000,
			StreamIdleTimeoutMS:       300_000,
			NonStreamTotalTimeoutMS:   300_000,
			RecoverySuccessesRequired: 5,
			RecoverySharePercent:      20,
		},
		Probe:            ProbeSettings{Enabled: false, IntervalMS: 300_000},
		Timezone:         "Asia/Shanghai",
		LogRetentionDays: 30,
		Schedule:         DefaultScheduleSettings(),
	}
}

// Validate 检查设置的取值范围。
func (s Settings) Validate() error {
	var errs []string
	if s.Listen.Port < 1 || s.Listen.Port > 65535 {
		errs = append(errs, "listen.port 必须在 1 到 65535 之间")
	}
	if strings.TrimSpace(s.Listen.Address) == "" {
		errs = append(errs, "listen.address 不能为空")
	}
	h := s.Health
	if h.FailureThreshold < 1 {
		errs = append(errs, "health.failureThreshold 必须 ≥ 1")
	}
	if h.CooldownBaseMS < 1_000 || h.CooldownMaxMS < h.CooldownBaseMS {
		errs = append(errs, "health.cooldownBaseMs 必须 ≥ 1000，且 cooldownMaxMs 不能小于它")
	}
	if h.CooldownJitterMS < 0 {
		errs = append(errs, "health.cooldownJitterMs 不能为负")
	}
	if h.BackoffDefaultMS < 1_000 {
		errs = append(errs, "health.backoffDefaultMs 必须 ≥ 1000")
	}
	if h.BackoffStreakToEject < 1 {
		errs = append(errs, "health.backoffStreakToEject 必须 ≥ 1")
	}
	if h.MaxAttemptsPerCall < 1 || h.MaxAttemptsPerCall > 10 {
		errs = append(errs, "health.maxAttemptsPerCall 必须在 1 到 10 之间")
	}
	if h.TimeBudgetMS < 1_000 {
		errs = append(errs, "health.timeBudgetMs 必须 ≥ 1000")
	}
	if h.ConnectTimeoutMS < 1_000 || h.StreamFirstByteTimeoutMS < 1_000 ||
		h.StreamIdleTimeoutMS < 1_000 || h.NonStreamTotalTimeoutMS < 1_000 {
		errs = append(errs, "各类超时都必须 ≥ 1000 毫秒")
	}
	if h.RecoverySuccessesRequired < 1 || h.RecoverySharePercent < 1 || h.RecoverySharePercent > 100 {
		errs = append(errs, "health.recoverySuccessesRequired 必须 ≥ 1，recoverySharePercent 必须在 1 到 100 之间")
	}
	if s.Probe.IntervalMS < 10_000 {
		errs = append(errs, "probe.intervalMs 必须 ≥ 10000")
	}
	if s.LogRetentionDays < 1 || s.LogRetentionDays > 3650 {
		errs = append(errs, "logRetentionDays 必须在 1 到 3650 之间")
	}
	if _, err := time.LoadLocation(s.Timezone); err != nil {
		errs = append(errs, fmt.Sprintf("timezone 不是有效的时区名：%s", s.Timezone))
	}
	if err := ValidateScheduleSettings(&s.Schedule); err != nil {
		errs = append(errs, err.Error())
	}
	if len(errs) > 0 {
		return Invalid("设置无效：%s", strings.Join(errs, "；"))
	}
	return nil
}

// IsLoopbackAddress 报告地址是否是本机回环地址。
func IsLoopbackAddress(addr string) bool {
	return addr == "127.0.0.1" || addr == "::1" || addr == "localhost" || addr == "0:0:0:0:0:0:0:1"
}

// ToJSON 把任意值编码成设置表里的 JSON 文本。
func ToJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "null"
	}
	return string(b)
}
