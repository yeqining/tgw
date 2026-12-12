package model

import (
	"os"
	"path/filepath"
	"strings"
)

// 本文件是校验规则，逐条来自 specs/002-task-scheduler/data-model.md 第 6 节。

// ValidateAgentProfile 检查 agent 定义（data-model.md 第 6 节）。tiers 是该 agent 的两档配置。
// 启用时必须同时满足：已确认无人值守风险、有 Key、agent_tiers 里有 main 行（FR-107）。
func ValidateAgentProfile(a *AgentProfile, tiers []AgentTier) error {
	if !a.Kind.Valid() {
		return Invalid("agent 种类「%s」无效：只支持 claude-code 与 codex", a.Kind)
	}
	if err := ValidateName("agent 名称", a.Name); err != nil {
		return err
	}
	if a.MaxConcurrent != nil && *a.MaxConcurrent < 1 {
		return Invalid("agent 的并发上限必须 ≥ 1（留空表示不限）")
	}
	if a.MaxRunMS != nil && *a.MaxRunMS < 1_000 {
		return Invalid("agent 的最长运行时长必须 ≥ 1000 毫秒（留空表示不限）")
	}
	if !a.Enabled {
		return nil
	}
	if !a.UnattendedAck {
		return Invalid("启用 agent 前必须确认无人值守的风险（unattended_ack）")
	}
	if a.KeyID == nil {
		return Invalid("已启用的 agent 必须有对外 Key")
	}
	if !hasTier(tiers, TierMain) {
		return Invalid("已启用的 agent 必须有主配置（agent_tiers 里 tier = main 的一行）")
	}
	return nil
}

func hasTier(tiers []AgentTier, name AgentTierName) bool {
	for _, t := range tiers {
		if t.Tier == name {
			return true
		}
	}
	return false
}

// ValidateAgentTiers 检查两档配置与 Key 绑定（FR-146；data-model.md 第 6 节）。groupExists 报告某个
// token group 是否存在。启用后必须满足不变式：Key 绑定的组恰好等于各档 token_group_id 的集合（不多不少）。
func ValidateAgentTiers(tiers []AgentTier, keyGroups []int64, groupExists func(int64) bool) error {
	if len(tiers) == 0 {
		return nil
	}
	want := map[int64]bool{}
	for _, t := range tiers {
		if !t.Tier.Valid() {
			return Invalid("agent_tiers.tier 只能是 main 或 subagent，得到「%s」", t.Tier)
		}
		if !groupExists(t.TokenGroupID) {
			return Invalid("这一档使用的 token group 不存在（id=%d）", t.TokenGroupID)
		}
		if want[t.TokenGroupID] {
			return Invalid("两档不能指向同一个 token group（id=%d）", t.TokenGroupID)
		}
		want[t.TokenGroupID] = true
	}
	// 两档最多两行；main 必须有（未启用时可以没有两档，上面已经放行）
	if len(tiers) > 2 {
		return Invalid("一个 agent 至多两档配置（main 与 subagent）")
	}
	if !hasTier(tiers, TierMain) {
		return Invalid("agent 必须有主配置（tier = main）")
	}
	bound := map[int64]bool{}
	for _, g := range keyGroups {
		if !groupExists(g) {
			return Invalid("Key 绑定的 token group 不存在（id=%d）", g)
		}
		if bound[g] {
			return Invalid("Key 重复绑定了 token group（id=%d）", g)
		}
		bound[g] = true
	}
	for g := range want {
		if !bound[g] {
			return Invalid("Key 没有绑定这一档使用的 token group（id=%d）", g)
		}
	}
	for g := range bound {
		if !want[g] {
			return Invalid("Key 绑定了没有任何一档使用的 token group（id=%d）", g)
		}
	}
	return nil
}

// ValidateScheduleSettings 检查调度设置的取值范围（data-model.md 2.1 节与第 6 节）。
func ValidateScheduleSettings(s *ScheduleSettings) error {
	if s.MaxConcurrent < 1 {
		return Invalid("schedule.maxConcurrent 必须 ≥ 1")
	}
	if s.RetryIntervalMS < 60_000 {
		return Invalid("schedule.retryIntervalMs 必须 ≥ 60000（1 分钟）")
	}
	if s.QuotaWaitMaxMS < s.RetryIntervalMS*2 {
		return Invalid("schedule.quotaWaitMaxMs 必须 ≥ retryIntervalMs 的 2 倍（重试间隔 %d 毫秒时至少 %d 毫秒）",
			s.RetryIntervalMS, s.RetryIntervalMS*2)
	}
	if s.LowMaxWaitMS < 0 {
		return Invalid("schedule.lowMaxWaitMs 不能为负（0 表示关闭公平性提升）")
	}
	if strings.TrimSpace(s.PromptTemplate) == "" {
		return Invalid("schedule.promptTemplate 不能为空")
	}
	return nil
}

// ValidateTaskSubmit 检查提交任务时的三项输入（data-model.md 第 6 节）：优先级、工作目录、任务描述。
// 规格文档的认定在 internal/scheduler/submit.go 里（T120）。
func ValidateTaskSubmit(priority TaskPriority, cwd, prompt string) error {
	if !priority.Valid() {
		return Invalid("优先级「%s」无效：只支持 high、medium、low", priority)
	}
	if strings.TrimSpace(prompt) == "" {
		return Invalid("任务描述不能为空")
	}
	// 工作目录必须是本机存在的目录（FR-110、FR-138）
	fi, err := os.Stat(strings.TrimSpace(cwd))
	if err != nil || !fi.IsDir() {
		return Invalid("工作目录「%s」不存在或不是目录", cwd)
	}
	return nil
}

// NormalizeCwd 把工作目录规范化为绝对路径（data-model.md 第 6 节：保存为规范化的绝对路径）。
func NormalizeCwd(cwd string) (string, error) {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return "", Invalid("工作目录不能为空")
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return "", Invalid("工作目录「%s」无效：%v", cwd, err)
	}
	return filepath.Clean(abs), nil
}
