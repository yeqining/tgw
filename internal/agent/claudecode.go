package agent

import (
	"encoding/json"
	"path/filepath"
	"strings"
)

// ClaudeCode 是 Claude Code 的适配器。翻译规则逐项来自 plan.md 第 8 节的表格（依据 research 第 7.1 节的实测）。
type ClaudeCode struct{}

// Kind 返回种类标识。
func (ClaudeCode) Kind() Kind { return "claude-code" }

// SupportsSubagent 报告 Claude Code 支持子 agent 配置（CLAUDE_CODE_SUBAGENT_MODEL，已实测）。
func (ClaudeCode) SupportsSubagent() bool { return true }

// Build 把一次执行翻译成 Claude Code 的参数与环境变量。
//
// Key 只出现在环境变量里（ANTHROPIC_AUTH_TOKEN），不进命令行——命令行可能被其他进程看到。
// 父、子两档靠模型名分流：ANTHROPIC_MODEL 为主配置组的模型名；只有配置了子 agent 档时才设
// CLAUDE_CODE_SUBAGENT_MODEL（没有配置时不设，否则 agent 会徒劳地尝试派生）。
// CmdTemplate 非空时追加在默认参数之后：核心参数（-p、--output-format、--resume）不能被去掉，否则输出解析失效。
func (ClaudeCode) Build(run Run) ([]string, []string, string) {
	args := []string{"-p", "--output-format", "stream-json", "--verbose", "--dangerously-skip-permissions"}
	if run.SessionID != "" {
		args = append(args, "--resume", run.SessionID)
	}
	if run.CmdTemplate != "" {
		args = append(args, splitCmdTemplate(run.CmdTemplate)...)
	}

	env := []string{
		"CLAUDE_CONFIG_DIR=" + run.ConfigDir,
		"ANTHROPIC_BASE_URL=" + run.BaseURL,
		"ANTHROPIC_AUTH_TOKEN=" + run.KeyPlaintext,
	}
	// 同时设 DEFAULT_* 变量，避免 agent 按档位（opus/sonnet/haiku）回落到别的模型名
	if run.MainModel != "" {
		env = append(env,
			"ANTHROPIC_MODEL="+run.MainModel,
			"ANTHROPIC_DEFAULT_OPUS_MODEL="+run.MainModel,
			"ANTHROPIC_DEFAULT_SONNET_MODEL="+run.MainModel,
			"ANTHROPIC_DEFAULT_HAIKU_MODEL="+run.MainModel,
		)
	}
	if run.SubagentModel != "" {
		env = append(env, "CLAUDE_CODE_SUBAGENT_MODEL="+run.SubagentModel)
	}
	if run.RunID != "" {
		env = append(env, "ANTHROPIC_CUSTOM_HEADERS=X-TGW-Task-Run: "+run.RunID)
	}
	env = append(env, run.ExtraEnv...)
	// 提示词经标准输入传入：Windows 上 npm 包装的 claude.cmd 经 cmd.exe /c 启动，
	// 多行提示词作为命令行参数会在首个换行符处被截断；claude -p 完整支持从标准输入读取多行提示词。
	return args, env, run.Prompt
}

// splitCmdTemplate 把命令行模板按空白拆成参数（支持双引号包裹）。
func splitCmdTemplate(s string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote = r
		case r == ' ' || r == '\t':
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// NewOutput 返回 Claude Code 的输出流解析器。
func (ClaudeCode) NewOutput() OutputParser { return &claudeCodeOutput{} }

// claudeCodeOutput 逐行解析 stream-json 事件。首个事件是 system/init（顶层 session_id）；
// result 事件的 is_error 决定完成或失败。解析失败不报错。
type claudeCodeOutput struct {
	session string
	outcome Outcome
	seen    int
}

// Feed 喂一行输出。非 JSON 行（例如假 agent 的 resumed、Claude Code 的调试输出）被忽略。
func (o *claudeCodeOutput) Feed(line string) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] != '{' {
		return
	}
	var ev struct {
		Type      string `json:"type"`
		Subtype   string `json:"subtype"`
		SessionID string `json:"session_id"`
		IsError   *bool  `json:"is_error"`
	}
	if err := json.Unmarshal([]byte(line), &ev); err != nil {
		return
	}
	o.seen++
	if ev.Type == "system" && ev.Subtype == "init" && o.session == "" {
		o.session = ev.SessionID
		return
	}
	if ev.Type == "result" && ev.IsError != nil {
		if *ev.IsError {
			o.outcome = Failed
		} else {
			o.outcome = Completed
		}
	}
}

// SessionID 返回取到的会话标识；取不到为空串。
func (o *claudeCodeOutput) SessionID() string { return o.session }

// Outcome 返回 agent 报告的结果；没有 result 事件时为 Unknown（不猜）。
func (o *claudeCodeOutput) Outcome() Outcome { return o.outcome }

// ConfigDirFor 返回某个 agent 隔离的配置目录路径：data/agents/<agent名>/config。
func ConfigDirFor(dataDir, agentName string) string {
	return filepath.Join(dataDir, "agents", agentName, "config")
}

// RunIDHeader 是执行标识的请求头名。
const RunIDHeader = "X-TGW-Task-Run"

// HeaderLine 返回把执行标识放进请求头的写法（ANTHROPIC_CUSTOM_HEADERS 的值）。
func HeaderLine(runID string) string { return RunIDHeader + ": " + runID }
