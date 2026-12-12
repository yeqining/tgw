package model

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func validTierAgent() (*AgentProfile, []AgentTier) {
	return &AgentProfile{ID: 1, Kind: KindClaudeCode, Name: "claude-code", ExePath: `C:\npm\claude.cmd`,
			Version: "2.1.325", Enabled: true, UnattendedAck: true, KeyID: int64Ptr(9), BaseURL: "http://127.0.0.1:8787"},
		[]AgentTier{{AgentID: 1, Tier: TierMain, TokenGroupID: 1}}
}

func mainTier() []AgentTier { return []AgentTier{{AgentID: 1, Tier: TierMain, TokenGroupID: 1}} }

// TestValidateAgentProfileEnabled 覆盖 data-model.md 第 6 节：启用 agent 的三个前提（FR-107）。
func TestValidateAgentProfileEnabled(t *testing.T) {
	p, tiers := validTierAgent()
	if err := ValidateAgentProfile(p, tiers); err != nil {
		t.Fatalf("合法的已启用 agent 不应报错：%v", err)
	}
	// 未确认无人值守风险
	p, _ = validTierAgent()
	p.UnattendedAck = false
	if err := ValidateAgentProfile(p, mainTier()); !IsValidation(err) || !strings.Contains(err.Error(), "无人值守") {
		t.Errorf("未确认风险不应能启用，得到 %v", err)
	}
	// 没有 Key
	p, _ = validTierAgent()
	p.KeyID = nil
	if err := ValidateAgentProfile(p, mainTier()); !IsValidation(err) {
		t.Errorf("没有 Key 不应能启用，得到 %v", err)
	}
	// 没有 main 行
	p, _ = validTierAgent()
	if err := ValidateAgentProfile(p, []AgentTier{{AgentID: 1, Tier: TierSubagent, TokenGroupID: 2}}); !IsValidation(err) {
		t.Errorf("没有主配置不应能启用，得到 %v", err)
	}
	// 未启用的 agent 可以没有 Key 与两档
	p, _ = validTierAgent()
	p.Enabled, p.KeyID = false, nil
	if err := ValidateAgentProfile(p, nil); err != nil {
		t.Errorf("未启用的 agent 不要求 Key 与两档：%v", err)
	}
	// 名称与种类
	p, _ = validTierAgent()
	p.Name = " "
	if err := ValidateAgentProfile(p, mainTier()); !IsValidation(err) {
		t.Errorf("名称为空应当是校验错误，得到 %v", err)
	}
	p, _ = validTierAgent()
	p.Kind = "gemini"
	if err := ValidateAgentProfile(p, mainTier()); !IsValidation(err) {
		t.Errorf("未登记的种类应当是校验错误，得到 %v", err)
	}
}

// TestValidateAgentProfileLimits 覆盖 FR-106：并发上限与最长运行时长为空或满足下限。
func TestValidateAgentProfileLimits(t *testing.T) {
	ok := func(maxRun *int64, maxConc *int) {
		t.Helper()
		p, _ := validTierAgent()
		p.MaxRunMS, p.MaxConcurrent = maxRun, maxConc
		if err := ValidateAgentProfile(p, mainTier()); err != nil {
			t.Errorf("不应报错：%v", err)
		}
	}
	ok(nil, nil)
	ok(int64Ptr(1_000), intPtr(1))
	bad := func(what string, maxRun *int64, maxConc *int) {
		t.Helper()
		p, _ := validTierAgent()
		p.MaxRunMS, p.MaxConcurrent = maxRun, maxConc
		if err := ValidateAgentProfile(p, mainTier()); !IsValidation(err) {
			t.Errorf("%s：应当是校验错误，得到 %v", what, err)
		}
	}
	bad("最长运行时长太短", int64Ptr(999), nil)
	bad("并发上限为 0", nil, intPtr(0))
}

// TestValidateAgentTiers 覆盖 FR-146 与 data-model.md 第 6 节：两档各指向存在的 token group，
// Key 绑定的组恰好等于各档 token_group_id 的集合。前五条正是 T108 的五种换组情形。
func TestValidateAgentTiers(t *testing.T) {
	exists := func(id int64) bool { return id >= 1 && id <= 3 }
	cases := []struct {
		name      string
		tiers     []AgentTier
		keyGroups []int64
		ok        bool
	}{
		{"只有主配置（启用）", []AgentTier{{Tier: TierMain, TokenGroupID: 1}}, []int64{1}, true},
		{"设置子 agent 配置：加一个组", []AgentTier{{Tier: TierMain, TokenGroupID: 1}, {Tier: TierSubagent, TokenGroupID: 2}}, []int64{1, 2}, true},
		{"换子 agent 配置的组：一减一加", []AgentTier{{Tier: TierMain, TokenGroupID: 1}, {Tier: TierSubagent, TokenGroupID: 3}}, []int64{1, 3}, true},
		{"清除子 agent 配置：减一个组", []AgentTier{{Tier: TierMain, TokenGroupID: 1}}, []int64{1}, true},
		{"换主配置的组：旧组仍是子 agent 配置的组则保留", []AgentTier{{Tier: TierMain, TokenGroupID: 3}, {Tier: TierSubagent, TokenGroupID: 1}}, []int64{1, 3}, true},
		{"Key 多绑了一个组", []AgentTier{{Tier: TierMain, TokenGroupID: 1}}, []int64{1, 2}, false},
		{"Key 少绑了一个组", []AgentTier{{Tier: TierMain, TokenGroupID: 1}, {Tier: TierSubagent, TokenGroupID: 2}}, []int64{1}, false},
		{"某档的组不存在", []AgentTier{{Tier: TierMain, TokenGroupID: 99}}, []int64{99}, false},
		{"Key 绑定的组不存在", []AgentTier{{Tier: TierMain, TokenGroupID: 1}}, []int64{1, 99}, false},
		{"两档指向同一个组", []AgentTier{{Tier: TierMain, TokenGroupID: 1}, {Tier: TierSubagent, TokenGroupID: 1}}, []int64{1}, false},
		{"tier 取值非法", []AgentTier{{Tier: "sub", TokenGroupID: 1}}, []int64{1}, false},
		{"没有主配置", []AgentTier{{Tier: TierSubagent, TokenGroupID: 2}}, []int64{2}, false},
	}
	for _, c := range cases {
		err := ValidateAgentTiers(c.tiers, c.keyGroups, exists)
		if c.ok && err != nil {
			t.Errorf("%s：不应报错：%v", c.name, err)
		}
		if !c.ok && !IsValidation(err) {
			t.Errorf("%s：应当是校验错误，得到 %v", c.name, err)
		}
	}
	// 未启用的 agent 没有两档也可以
	if err := ValidateAgentTiers(nil, nil, exists); err != nil {
		t.Errorf("没有两档（未启用）不应报错：%v", err)
	}
}

// TestValidateScheduleSettings 覆盖 data-model.md 2.1 节与第 6 节的取值范围。
func TestValidateScheduleSettings(t *testing.T) {
	def := DefaultScheduleSettings()
	if err := ValidateScheduleSettings(&def); err != nil {
		t.Fatalf("默认调度设置应当合法：%v", err)
	}
	bad := func(what string, mutate func(s *ScheduleSettings)) {
		t.Helper()
		s := DefaultScheduleSettings()
		mutate(&s)
		if err := ValidateScheduleSettings(&s); !IsValidation(err) {
			t.Errorf("%s：应当是校验错误，得到 %v", what, err)
		}
	}
	bad("并发数为 0", func(s *ScheduleSettings) { s.MaxConcurrent = 0 })
	bad("重试间隔太短", func(s *ScheduleSettings) { s.RetryIntervalMS = 59_999 })
	bad("等待额度上限不足间隔的两倍", func(s *ScheduleSettings) { s.RetryIntervalMS, s.QuotaWaitMaxMS = 600_000, 1_100_000 })
	bad("低优先级最长等待为负", func(s *ScheduleSettings) { s.LowMaxWaitMS = -1 })
	bad("提示词模板为空", func(s *ScheduleSettings) { s.PromptTemplate = "  " })
	// 等待额度上限恰好是间隔的两倍时合法；lowMaxWaitMs = 0 表示关闭公平性提升
	s := DefaultScheduleSettings()
	s.RetryIntervalMS, s.QuotaWaitMaxMS, s.LowMaxWaitMS = 600_000, 1_200_000, 0
	if err := ValidateScheduleSettings(&s); err != nil {
		t.Errorf("上限恰好两倍、关闭公平性提升时应当合法：%v", err)
	}
}

// TestValidateTaskSubmit 覆盖 data-model.md 第 6 节对任务的要求：优先级、工作目录、任务描述。
func TestValidateTaskSubmit(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		prio   TaskPriority
		cwd    string
		prompt string
	}{
		{"优先级非法", "urgent", dir, "p"},
		{"工作目录不存在", TaskMedium, filepath.Join(dir, "nope"), "p"},
		{"工作目录是文件", TaskMedium, file, "p"},
		{"任务描述为空", TaskMedium, dir, "   "},
	}
	for _, c := range cases {
		if err := ValidateTaskSubmit(c.prio, c.cwd, c.prompt); !IsValidation(err) {
			t.Errorf("%s：应当是校验错误，得到 %v", c.name, err)
		}
	}
	if err := ValidateTaskSubmit(TaskLow, dir, "p"); err != nil {
		t.Errorf("合法输入不应报错：%v", err)
	}
}

func TestNormalizeCwd(t *testing.T) {
	dir := t.TempDir()
	got, err := NormalizeCwd(dir + string(filepath.Separator) + "." + string(filepath.Separator))
	if err != nil || got != filepath.Clean(dir) {
		t.Errorf("应规范化为干净的绝对路径：got=%q err=%v", got, err)
	}
	if _, err := NormalizeCwd("  "); !IsValidation(err) {
		t.Errorf("空目录应当是校验错误，得到 %v", err)
	}
}

func intPtr(v int) *int { return &v }
