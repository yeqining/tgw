package agent

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestFakeBuild 核对假 agent 适配器拼出来的参数与环境变量。它模仿 Claude Code，所以续接的参数同名同义；
// 另外两件事是演练与集成测试要用的：子 agent 档的模型名要传到（SC-116 靠它判断这次是父 agent 还是子 agent），
// 会话记录的目录要传到（SC-102 靠它验证「续接同一个会话」）。
func TestFakeBuild(t *testing.T) {
	a := Fake{}
	run := sampleRun()
	run.CmdTemplate = `  [{"call":1},{"exit":0}]  `
	run.SessionID = ""

	args, envList, stdin := a.Build(run)
	env := envMap(envList)
	if stdin != "" {
		t.Errorf("假 agent 不用标准输入，得到 %q", stdin)
	}
	// 脚本来自 CmdTemplate，两端空白去掉
	if i := indexOf(args, "--script"); i < 0 || args[i+1] != `[{"call":1},{"exit":0}]` {
		t.Errorf("--script 应取 CmdTemplate（去两端空白）：%v", args)
	}
	if !contains(args, "--kind") || indexOf(args, "resume") >= 0 {
		t.Errorf("首次执行应带 --kind claude-code、不带 --resume：%v", args)
	}
	if contains(args, "-p") {
		t.Errorf("不应带真实 Claude Code 的 -p：%v", args)
	}
	// Key 只在环境变量里
	if env["ANTHROPIC_AUTH_TOKEN"] != run.KeyPlaintext || env["ANTHROPIC_BASE_URL"] != run.BaseURL {
		t.Errorf("接入地址与 Key 应经环境变量传入：%v", envList)
	}
	for _, arg := range args {
		if strings.Contains(arg, run.KeyPlaintext) {
			t.Errorf("Key 明文不应出现在命令行里：%v", args)
		}
	}
	if env["ANTHROPIC_MODEL"] != run.MainModel || env["CLAUDE_CODE_SUBAGENT_MODEL"] != run.SubagentModel {
		t.Errorf("主配置与子 agent 档的模型名应分别经 ANTHROPIC_MODEL、CLAUDE_CODE_SUBAGENT_MODEL 传入：%v", envList)
	}
	if env["ANTHROPIC_CUSTOM_HEADERS"] != HeaderLine(run.RunID) {
		t.Errorf("执行标识应经 ANTHROPIC_CUSTOM_HEADERS 传入：%q", env["ANTHROPIC_CUSTOM_HEADERS"])
	}
	if want := filepath.Join(run.Cwd, "sessions"); env[fakeSessionEnv] != want {
		t.Errorf("会话记录目录应是 <工作目录>/sessions：%q，应为 %q", env[fakeSessionEnv], want)
	}

	// 续接：带 --resume <会话标识>，与 Claude Code 同名同义
	run.SessionID = "sess-1"
	args, _, _ = a.Build(run)
	if i := indexOf(args, "--resume"); i < 0 || i+1 >= len(args) || args[i+1] != "sess-1" {
		t.Errorf("续接时应带 resume sess-1：%v", args)
	}

	// 没有子 agent 档时不设 CLAUDE_CODE_SUBAGENT_MODEL（否则 agent 会徒劳地尝试派生子 agent）
	run.SubagentModel = ""
	_, envList, _ = a.Build(run)
	if _, ok := envMap(envList)["CLAUDE_CODE_SUBAGENT_MODEL"]; ok {
		t.Errorf("没有子 agent 档时不应设 CLAUDE_CODE_SUBAGENT_MODEL：%v", envList)
	}
	// 没有脚本时给一个默认的：调用一次后以 0 退出
	run.CmdTemplate = ""
	args, _, _ = a.Build(run)
	if i := indexOf(args, "--script"); i < 0 || args[i+1] != `[{"call":1},{"exit":0}]` {
		t.Errorf("CmdTemplate 为空时应用默认脚本：%v", args)
	}
}
