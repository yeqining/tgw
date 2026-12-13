package agent

import (
	"strings"
	"testing"
)

// TestCodexBuild 覆盖 T175：翻译规则逐项来自 plan.md 第 8 节的 Codex 表。
func TestCodexBuild(t *testing.T) {
	a := Codex{}
	run := sampleRun()
	run.SubagentModel = "" // Codex 不支持子 agent 配置
	args, envList, stdin := a.Build(run)
	env := envMap(envList)

	joined := strings.Join(args, " ")
	for _, want := range []string{
		`approval_policy="never"`, `sandbox_mode="danger-full-access"`, `model_provider="tgw"`,
		`model="claude-opus"`,
		`model_providers.tgw.name="TGW"`,
		`model_providers.tgw.base_url="http://127.0.0.1:8787/v1"`, // 网关地址后接 /v1，Codex 自己接 /responses
		`model_providers.tgw.wire_api="responses"`,
		`model_providers.tgw.requires_openai_auth=false`,
		`model_providers.tgw.env_key="TGW_AGENT_KEY"`, // 值是环境变量的名字
		`model_providers.tgw.env_http_headers={"X-TGW-Task-Run"="TGW_AGENT_RUN_ID"}`,
		`model_providers.tgw.stream_max_retries=0`,
		`model_providers.tgw.request_max_retries=0`,
		"--skip-git-repo-check", "--json",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("缺少 %q：%v", want, args)
		}
	}
	// 子命令在最前，选项（--skip-git-repo-check、--json、-c）在子命令之后、位置参数（"-" 表示从 stdin 读提示词）之前；首次执行不带 resume
	if len(args) < 4 || args[0] != "exec" || args[1] != "--skip-git-repo-check" || args[2] != "--json" {
		t.Errorf("首次执行应以 exec --skip-git-repo-check --json 开头：%v", args)
	}
	if args[len(args)-1] != "-" {
		t.Errorf("首次执行末尾应是 -（从标准输入读提示词）：%v", args)
	}
	if contains(args, "resume") {
		t.Errorf("没有会话标识时不应带 resume：%v", args)
	}
	// -c 成对出现：每个 -c 后面跟一个 key=value
	for i := 0; i < len(args); i++ {
		if args[i] == "-c" {
			if i+1 >= len(args) || !strings.Contains(args[i+1], "=") {
				t.Errorf("-c 后面应跟 key=value：%v", args)
			}
			i++
		}
	}
	// Key 与执行标识各放在一个环境变量里，不进命令行
	if env["TGW_AGENT_KEY"] != run.KeyPlaintext {
		t.Errorf("TGW_AGENT_KEY 不对：%q", env["TGW_AGENT_KEY"])
	}
	if env["TGW_AGENT_RUN_ID"] != run.RunID {
		t.Errorf("TGW_AGENT_RUN_ID 不对：%q", env["TGW_AGENT_RUN_ID"])
	}
	if env["CODEX_HOME"] != run.ConfigDir {
		t.Errorf("CODEX_HOME 不对：%q", env["CODEX_HOME"])
	}
	for _, arg := range args {
		if strings.Contains(arg, run.KeyPlaintext) || strings.Contains(arg, run.RunID) {
			t.Errorf("Key 与执行标识不应出现在命令行里：%q", arg)
		}
	}
	if stdin != run.Prompt {
		t.Errorf("标准输入应是完整提示词：got=%q want=%q", stdin, run.Prompt)
	}
	// 续接：exec resume --skip-git-repo-check --json -c ... <thread_id> -
	run.SessionID = "01a26807-1111-2222-3333-444444444444"
	args, _, stdin = a.Build(run)
	if len(args) < 6 || args[0] != "exec" || args[1] != "resume" || args[2] != "--skip-git-repo-check" || args[3] != "--json" {
		t.Errorf("续接应以 exec resume --skip-git-repo-check --json 开头：%v", args)
	}
	if args[len(args)-2] != run.SessionID || args[len(args)-1] != "-" {
		t.Errorf("续接末尾应是 <thread_id> -：%v", args)
	}
	if stdin != run.Prompt {
		t.Errorf("续接的标准输入应是完整提示词：got=%q want=%q", stdin, run.Prompt)
	}
}

// TestCodexOutput 覆盖 T175：thread.started 取会话标识；最后一行决定结果；error 条目不算失败。
func TestCodexOutput(t *testing.T) {
	// 样例来自 research 第 8.3 节的实测
	p := Codex{}.NewOutput()
	p.Feed(`{"type":"thread.started","thread_id":"01a26807-aaaa-bbbb-cccc-000000000000"}`)
	if p.SessionID() != "01a26807-aaaa-bbbb-cccc-000000000000" {
		t.Errorf("第一行应取到 thread_id：%q", p.SessionID())
	}
	if p.Outcome() != Unknown {
		t.Errorf("还没到 turn.* 应为 Unknown：%v", p.Outcome())
	}
	p.Feed(`{"type":"item.completed","item":{"type":"agent_message","text":"hi"}}`)
	p.Feed(`{"type":"turn.completed","usage":{"input_tokens":10,"output_tokens":3}}`)
	if p.Outcome() != Completed {
		t.Errorf("turn.completed 应是 Completed：%v", p.Outcome())
	}

	// 失败：error 条目 + turn.failed
	p = Codex{}.NewOutput()
	p.Feed(`{"type":"thread.started","thread_id":"x"}`)
	p.Feed(`{"type":"error","message":"exceeded retry limit, last status: 429 Too Many Requests"}`)
	if p.Outcome() == Failed {
		t.Error("error 条目本身不应判为失败（要等最后一行）")
	}
	p.Feed(`{"type":"turn.failed","error":{"message":"…"}}`)
	if p.Outcome() != Failed {
		t.Errorf("turn.failed 应是 Failed：%v", p.Outcome())
	}

	// 成功运行里也可能有 error 条目：最后一行是 turn.completed 仍算完成
	p = Codex{}.NewOutput()
	p.Feed(`{"type":"error","message":"transient"}`)
	p.Feed(`{"type":"turn.completed"}`)
	if p.Outcome() != Completed {
		t.Errorf("最后一个 turn.completed 应是 Completed：%v", p.Outcome())
	}

	// 配置错误：退出码 0 但没有任何 turn.completed → Unknown
	p = Codex{}.NewOutput()
	p.Feed(`{"type":"thread.started","thread_id":"y"}`)
	p.Feed(`{"type":"error","message":"unsupported wire_api"}`)
	if p.Outcome() != Unknown {
		t.Errorf("没有 turn.* 应是 Unknown：%v", p.Outcome())
	}
	// 非 JSON 行、空行被忽略
	p = Codex{}.NewOutput()
	p.Feed("")
	p.Feed("resumed")
	if p.SessionID() != "" || p.Outcome() != Unknown {
		t.Errorf("取不到时应为空串、Unknown：%q %v", p.SessionID(), p.Outcome())
	}
}

// TestAdaptersShareInterface：三种适配器都实现 Adapter。
func TestAdaptersShareInterface(t *testing.T) {
	var adapters = []Adapter{ClaudeCode{}, Codex{}, Fake{}}
	for _, a := range adapters {
		run := sampleRun()
		args, env, _ := a.Build(run)
		if len(args) == 0 || len(env) == 0 {
			t.Errorf("%v：Build 应产出参数与环境变量", a)
		}
		if a.NewOutput() == nil {
			t.Errorf("%v：NewOutput 不应为 nil", a)
		}
	}
}
