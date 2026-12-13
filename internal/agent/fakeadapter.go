package agent

import (
	"path/filepath"
	"strings"
)

// Fake 是假 agent（tools/fakeagent）的适配器：供集成测试与演练把调度器接到真实进程而不依赖真实 agent。
// 接入条件经环境变量传入（与 Claude Code 相同的变量名，假 agent 两种都认）。
//
// 它模仿的是 Claude Code，所以续接的参数也与 Claude Code 同名同义：run.SessionID 非空时加 --resume <id>。
type Fake struct{}

// Kind 返回种类标识。假 agent 模仿 claude-code 的输出格式，所以用 claude-code；Kind 只用于日志。
func (Fake) Kind() Kind { return "claude-code" }

// SupportsSubagent 报告假 agent 支持子 agent 档（它用另一个模型名调用网关来模拟）。
func (Fake) SupportsSubagent() bool { return true }

// fakeSessionEnv 是假 agent 存放会话记录的目录的环境变量名（见 fakeagent.Env.SessionDir）。
const fakeSessionEnv = "TGW_FAKE_SESSION_DIR"

// Build 返回假 agent 的参数：--script <json> --kind claude-code [--resume <会话标识>]。
// 脚本取自 CmdTemplate（JSON 文本）。
//
// 环境变量与 ClaudeCode.Build 一致：ANTHROPIC_MODEL 是主配置组的模型名，只有配置了子 agent 档时才设
// CLAUDE_CODE_SUBAGENT_MODEL（演练 SC-116 靠它是否设置来判断这次是父 agent 还是子 agent）。
//
// 会话记录放在任务工作目录下的 sessions/ 里：真实 agent 的上下文由它自己保存在配置目录下、以会话标识
// 命名的文件里（research 第 4 节），假 agent 用这个目录模拟同一件事——脚本里的 remember / recall 作用于
// 「本次执行的会话」，所以「带着同一个标识续接、能答出之前记下的话」可以被真实地验证。
func (Fake) Build(run Run) ([]string, []string, string) {
	script := strings.TrimSpace(run.CmdTemplate)
	if script == "" {
		script = `[{"call":1},{"exit":0}]`
	}
	args := []string{"--script", script, "--kind", "claude-code"}
	if run.SessionID != "" {
		args = append(args, "--resume", run.SessionID)
	}
	env := []string{
		"ANTHROPIC_BASE_URL=" + run.BaseURL,
		"ANTHROPIC_AUTH_TOKEN=" + run.KeyPlaintext,
	}
	if run.MainModel != "" {
		env = append(env, "ANTHROPIC_MODEL="+run.MainModel)
	}
	if run.SubagentModel != "" {
		env = append(env, "CLAUDE_CODE_SUBAGENT_MODEL="+run.SubagentModel)
	}
	if run.RunID != "" {
		env = append(env, "ANTHROPIC_CUSTOM_HEADERS="+HeaderLine(run.RunID))
	}
	if run.Cwd != "" {
		env = append(env, fakeSessionEnv+"="+filepath.Join(run.Cwd, "sessions"))
	}
	env = append(env, run.ExtraEnv...)
	return args, env, ""
}

// NewOutput 返回与 Claude Code 相同格式的解析器。
func (Fake) NewOutput() OutputParser { return &claudeCodeOutput{} }
