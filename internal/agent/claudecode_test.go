package agent

import (
	"strings"
	"testing"
)

func sampleRun() Run {
	return Run{
		ExePath: `C:/npm/claude.cmd`, Prompt: "完整提示词", BaseURL: "http://127.0.0.1:8787",
		KeyPlaintext: "sk-tgw-secret", RunID: "run-abc", MainModel: "claude-opus", SubagentModel: "claude-haiku",
		Cwd: `D:/code/demo`, ConfigDir: `D:/tgw/data/agents/claude-code/config`,
	}
}

func envMap(env []string) map[string]string {
	m := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

// TestClaudeCodeBuild 覆盖 T113：逐项核对 plan.md 第 8 节的表格。
func TestClaudeCodeBuild(t *testing.T) {
	a := ClaudeCode{}
	run := sampleRun()
	args, envList, stdin := a.Build(run)
	env := envMap(envList)

	// 参数
	wantPrefix := []string{"-p", "--output-format", "stream-json", "--verbose", "--dangerously-skip-permissions"}
	if !hasPrefix(args, wantPrefix) {
		t.Errorf("默认参数不对：%v", args)
	}
	// 首次执行不带 --resume；提示词走标准输入，不进命令行参数（避免 Windows cmd.exe 截断多行提示词）
	if contains(args, "--resume") {
		t.Errorf("没有会话标识时不应带 --resume：%v", args)
	}
	if contains(args, run.Prompt) {
		t.Errorf("提示词不应进命令行参数：%v", args)
	}
	// 环境变量
	if env["CLAUDE_CONFIG_DIR"] != run.ConfigDir {
		t.Errorf("CLAUDE_CONFIG_DIR 不对：%q", env["CLAUDE_CONFIG_DIR"])
	}
	if env["ANTHROPIC_BASE_URL"] != run.BaseURL {
		t.Errorf("ANTHROPIC_BASE_URL 不对：%q", env["ANTHROPIC_BASE_URL"])
	}
	if env["ANTHROPIC_AUTH_TOKEN"] != run.KeyPlaintext {
		t.Errorf("ANTHROPIC_AUTH_TOKEN 不对：%q", env["ANTHROPIC_AUTH_TOKEN"])
	}
	if env["ANTHROPIC_CUSTOM_HEADERS"] != "X-TGW-Task-Run: run-abc" {
		t.Errorf("ANTHROPIC_CUSTOM_HEADERS 不对：%q", env["ANTHROPIC_CUSTOM_HEADERS"])
	}
	if env["ANTHROPIC_MODEL"] != "claude-opus" {
		t.Errorf("ANTHROPIC_MODEL 应是主配置组的模型名：%q", env["ANTHROPIC_MODEL"])
	}
	for _, k := range []string{"ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL"} {
		if env[k] != "claude-opus" {
			t.Errorf("%s 应与主配置同名：%q", k, env[k])
		}
	}
	// 父、子两档的模型名
	if env["CLAUDE_CODE_SUBAGENT_MODEL"] != "claude-haiku" {
		t.Errorf("CLAUDE_CODE_SUBAGENT_MODEL 应是子 agent 配置组的模型名：%q", env["CLAUDE_CODE_SUBAGENT_MODEL"])
	}
	if stdin != run.Prompt {
		t.Errorf("标准输入应是完整提示词：got=%q want=%q", stdin, run.Prompt)
	}

	// Key 不出现在命令行参数里，只出现在环境变量里
	for _, arg := range args {
		if strings.Contains(arg, run.KeyPlaintext) {
			t.Errorf("Key 不应出现在命令行参数里：%q", arg)
		}
	}

	// 续接：有会话标识时才带 --resume
	run.SessionID = "sess-1"
	args, _, _ = a.Build(run)
	i := indexOf(args, "--resume")
	if i < 0 || i+1 >= len(args) || args[i+1] != "sess-1" {
		t.Errorf("有会话标识时应带 --resume <id>：%v", args)
	}

	// 没有子 agent 配置时不设 CLAUDE_CODE_SUBAGENT_MODEL（否则 agent 会徒劳地尝试派生）
	run = sampleRun()
	run.SubagentModel = ""
	_, envList, _ = a.Build(run)
	env = envMap(envList)
	if _, ok := env["CLAUDE_CODE_SUBAGENT_MODEL"]; ok {
		t.Error("没有子 agent 配置时不应设 CLAUDE_CODE_SUBAGENT_MODEL")
	}

	// 命令行模板追加在默认参数之后；提示词仍走标准输入
	run = sampleRun()
	run.CmdTemplate = `--add-dir "D:/some dir" --model x`
	args, _, stdin = a.Build(run)
	if !contains(args, "--add-dir") || !contains(args, `D:/some dir`) || !contains(args, "x") {
		t.Errorf("命令行模板应被拆成参数追加：%v", args)
	}
	if stdin != run.Prompt {
		t.Errorf("提示词仍应经标准输入传入：got=%q want=%q", stdin, run.Prompt)
	}
	if !hasPrefix(args, wantPrefix) {
		t.Errorf("模板不应去掉核心参数：%v", args)
	}
}

// TestClaudeCodeOutput 覆盖 T113：从样例输出流取会话标识与完成标志。
// 样例固定为 T101 实测到的形状（research 第 7.1 节）。
func TestClaudeCodeOutput(t *testing.T) {
	lines := []string{
		`{"type":"system","subtype":"init","model":"claude-opus-4-6","session_id":"ed1b8bdb-7a2c-4f3e-9d1a-aaaaaaaaaaaa","cwd":"D://code//demo"}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"好的"}]},"session_id":"ed1b8bdb-7a2c-4f3e-9d1a-aaaaaaaaaaaa"}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"已完成","session_id":"ed1b8bdb-7a2c-4f3e-9d1a-aaaaaaaaaaaa","num_turns":1}`,
	}
	p := ClaudeCode{}.NewOutput()
	// 逐行喂：init 之后就能取到会话标识，不必等结束
	p.Feed(lines[0])
	if p.SessionID() != "ed1b8bdb-7a2c-4f3e-9d1a-aaaaaaaaaaaa" {
		t.Errorf("init 之后应取到会话标识：%q", p.SessionID())
	}
	if p.Outcome() != Unknown {
		t.Errorf("还没到 result 应为 Unknown：%v", p.Outcome())
	}
	p.Feed(lines[1])
	p.Feed(lines[2])
	if p.Outcome() != Completed {
		t.Errorf("is_error=false 的 result 应是 Completed：%v", p.Outcome())
	}
	if p.SessionID() != "ed1b8bdb-7a2c-4f3e-9d1a-aaaaaaaaaaaa" {
		t.Errorf("会话标识取到后不变：%q", p.SessionID())
	}

	// is_error: true → Failed
	p = ClaudeCode{}.NewOutput()
	p.Feed(`{"type":"result","subtype":"success","is_error":true,"result":"Not logged in"}`)
	if p.Outcome() != Failed {
		t.Errorf("is_error=true 应是 Failed：%v", p.Outcome())
	}
	// 被阈值拒绝时 subtype 仍是 success、is_error 为真：按 is_error 走
	p = ClaudeCode{}.NewOutput()
	p.Feed(`{"type":"result","subtype":"success","is_error":true,"result":" credit balance is too low"}`)
	if p.Outcome() != Failed {
		t.Errorf("is_error=true（subtype=success）应是 Failed：%v", p.Outcome())
	}
	// 没有 result 事件 → Unknown（不猜）
	p = ClaudeCode{}.NewOutput()
	p.Feed(lines[0])
	p.Feed(lines[1])
	if p.Outcome() != Unknown {
		t.Errorf("没有 result 应是 Unknown：%v", p.Outcome())
	}
	// 取不到会话标识时不报错；非 JSON 行被忽略
	p = ClaudeCode{}.NewOutput()
	p.Feed("resumed")
	p.Feed("")
	p.Feed(`{not json`)
	p.Feed(`{"type":"assistant","message":{}}`)
	if p.SessionID() != "" || p.Outcome() != Unknown {
		t.Errorf("取不到会话标识时应为空串、Unknown：%q %v", p.SessionID(), p.Outcome())
	}
	// 最后一个 result 决定
	p = ClaudeCode{}.NewOutput()
	p.Feed(`{"type":"result","is_error":true}`)
	p.Feed(`{"type":"result","is_error":false}`)
	if p.Outcome() != Completed {
		t.Errorf("最后一个 result 决定结果：%v", p.Outcome())
	}
}

func hasPrefix(args, prefix []string) bool {
	if len(args) < len(prefix) {
		return false
	}
	for i, p := range prefix {
		if args[i] != p {
			return false
		}
	}
	return true
}

func contains(args []string, s string) bool { return indexOf(args, s) >= 0 }

func indexOf(args []string, s string) int {
	for i, a := range args {
		if a == s {
			return i
		}
	}
	return -1
}

// TestSplitCmdTemplate：空白拆分，引号包裹的保留空格。
func TestSplitCmdTemplate(t *testing.T) {
	got := splitCmdTemplate(`--add-dir "D:/a b" --x='y z'  --z  `)
	want := []string{"--add-dir", `D:/a b`, "--x=y z", "--z"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("得到 %v，应为 %v", got, want)
	}
}
