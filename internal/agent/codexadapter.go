package agent

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Codex 是 Codex 的适配器。翻译规则逐项来自 plan.md 第 8 节的 Codex 表（依据 research 第 2.1、8.3 节的实测，codex-cli 0.166.0）。
// 全部配置经 -c key=value 传入，不写 config.toml、不落盘；Key 只出现在环境变量里。
type Codex struct{}

// Kind 返回种类标识。
func (Codex) Kind() Kind { return "codex" }

// SupportsSubagent 报告 Codex 不支持子 agent 配置（multi_agent_v1 不在 v0.2 能控制的范围）。
func (Codex) SupportsSubagent() bool { return false }

// Build 把一次执行翻译成 Codex 的参数与环境变量。
//
// 提示词用 `-` 经标准输入传入（而非命令行位置参数）：Windows 上 npm 包装的 codex.cmd 经 cmd.exe /c 启动，
// 多行提示词作为命令行参数会在首个换行符处被截断；走标准输入可完整保留多行无人值守提示词与规格文档路径，
// 且执行器写完后立即关闭标准输入 EOF，不会挂起。
// env_key 与 env_http_headers 的值是环境变量的**名字**：TGW_AGENT_KEY 放 Key，TGW_AGENT_RUN_ID 放执行标识。
// 不让 Codex 自己重试（stream_max_retries / request_max_retries = 0）：重试由调度器按重试间隔统一掌握。
func (Codex) Build(run Run) ([]string, []string, string) {
	cfg := []string{
		"-c", `approval_policy="never"`,
		"-c", `sandbox_mode="danger-full-access"`,
		"-c", `model_provider="tgw"`,
		"-c", fmt.Sprintf("model=%q", run.MainModel),
		"-c", `model_providers.tgw.name="TGW"`,
		"-c", fmt.Sprintf("model_providers.tgw.base_url=%q", strings.TrimRight(run.BaseURL, "/")+"/v1"),
		"-c", `model_providers.tgw.wire_api="responses"`,
		"-c", `model_providers.tgw.requires_openai_auth=false`,
		"-c", `model_providers.tgw.env_key="TGW_AGENT_KEY"`,
		"-c", `model_providers.tgw.env_http_headers={"X-TGW-Task-Run"="TGW_AGENT_RUN_ID"}`,
		"-c", `model_providers.tgw.stream_max_retries=0`,
		"-c", `model_providers.tgw.request_max_retries=0`,
	}
	// --skip-git-repo-check、--json 与 -c 都是 exec / exec resume 子命令的选项，
	// 必须跟在子命令之后、位置参数（sessionId / "-"）之前。
	var args []string
	if run.SessionID != "" {
		args = append(args, "exec", "resume")
	} else {
		args = append(args, "exec")
	}
	args = append(args, "--skip-git-repo-check", "--json")
	args = append(args, cfg...)
	if run.CmdTemplate != "" {
		args = append(args, splitCmdTemplate(run.CmdTemplate)...)
	}
	if run.SessionID != "" {
		args = append(args, run.SessionID, "-")
	} else {
		args = append(args, "-")
	}
	env := []string{
		"CODEX_HOME=" + run.ConfigDir,
		"TGW_AGENT_KEY=" + run.KeyPlaintext,
	}
	if run.RunID != "" {
		env = append(env, "TGW_AGENT_RUN_ID="+run.RunID)
	}
	env = append(env, run.ExtraEnv...)
	return args, env, run.Prompt
}

// NewOutput 返回 Codex 的输出流解析器。
func (Codex) NewOutput() OutputParser { return &codexOutput{} }

// codexOutput 逐行解析 --json 事件：第一行 thread.started 的 thread_id 是会话标识；
// 最后一行的类型决定结果（turn.completed → Completed，turn.failed → Failed，其他 → Unknown）。
// type: "error" 的条目留在输出里供人查看，不当成失败信号（实测：成功运行里也可能出现 error 条目）。
type codexOutput struct {
	session string
	outcome Outcome
}

// Feed 喂一行输出。
func (o *codexOutput) Feed(line string) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] != '{' {
		return
	}
	var ev struct {
		Type     string `json:"type"`
		ThreadID string `json:"thread_id"`
	}
	if err := json.Unmarshal([]byte(line), &ev); err != nil {
		return
	}
	switch ev.Type {
	case "thread.started":
		if o.session == "" {
			o.session = ev.ThreadID
		}
	case "turn.completed":
		o.outcome = Completed
	case "turn.failed":
		o.outcome = Failed
	default:
		// 其他条目（item.*、error 等）不改变结果
	}
}

// SessionID 返回取到的会话标识；取不到为空串。
func (o *codexOutput) SessionID() string { return o.session }

// Outcome 返回由最后一个 turn.* 事件决定的结果。
func (o *codexOutput) Outcome() Outcome { return o.outcome }
