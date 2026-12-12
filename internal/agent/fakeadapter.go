package agent

import "strings"

// Fake 是假 agent（tools/fakeagent）的适配器：供集成测试与演练把调度器接到真实进程而不依赖真实 agent。
// 接入条件经环境变量传入（与 Claude Code 相同的变量名，假 agent两种都认）。
type Fake struct{}

// Kind 返回种类标识。假 agent 模仿 claude-code 的输出格式，所以用 claude-code；Kind 只用于日志。
func (Fake) Kind() Kind { return "claude-code" }

// SupportsSubagent 报告假 agent 支持子 agent 档（它用另一个模型名调用网关来模拟）。
func (Fake) SupportsSubagent() bool { return true }

// Build 返回假 agent 的参数：--script <json> --kind claude-code。脚本取自 CmdTemplate（JSON 文本）。
func (Fake) Build(run Run) ([]string, []string, string) {
	script := strings.TrimSpace(run.CmdTemplate)
	if script == "" {
		script = `[{"call":1},{"exit":0}]`
	}
	args := []string{"--script", script, "--kind", "claude-code"}
	env := []string{
		"ANTHROPIC_BASE_URL=" + run.BaseURL,
		"ANTHROPIC_AUTH_TOKEN=" + run.KeyPlaintext,
	}
	if run.MainModel != "" {
		env = append(env, "ANTHROPIC_MODEL="+run.MainModel)
	}
	if run.RunID != "" {
		env = append(env, "ANTHROPIC_CUSTOM_HEADERS="+HeaderLine(run.RunID))
	}
	return args, env, ""
}

// NewOutput 返回与 Claude Code 相同格式的解析器。
func (Fake) NewOutput() OutputParser { return &claudeCodeOutput{} }
