// Command fakeagent 是演练与测试用的假 agent：按脚本行动，模仿 Claude Code 或 Codex 的输出格式，
// 并通过网关发起真实的模型调用。
//
//	fakeagent --version
//	fakeagent --script '[{"call":1},{"session":"s-1"},{"exit":0}]' --kind claude-code
//
// 环境变量：ANTHROPIC_BASE_URL、ANTHROPIC_AUTH_TOKEN、ANTHROPIC_MODEL、
// ANTHROPIC_CUSTOM_HEADERS="X-TGW-Task-Run: <runID>"（或 TGW_AGENT_RUN_ID）、
// TGW_FAKE_SESSION_DIR（会话记录的目录，remember / recall 用）。
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"tgw/tools/fakeagent/fakeagent"
)

var usageText = `fakeagent 是按脚本行动的假 agent（模仿 Claude Code 或 Codex）。

示例：
  fakeagent --script '[{"call":2},{"session":"abc"},{"exit":0}]' --kind claude-code
  fakeagent --script @script.json --kind codex --resume-check resume.flag

脚本的每一步是 {"call":N,"exit":N,"sleepMs":N,"print":"…","session":"…","remember":"…","recall":true,
"report":"done|none|failed","model":"…"} 之一。
`

// parseFlags 解析参数。--script 的值是 JSON 本身，或 @文件路径。
// 每次调用新建 FlagSet（不在包级复用 flag.CommandLine：同一进程里多次解析会报 flag 重复定义）。
func parseFlags(args []string) (script fakeagent.Script, kind fakeagent.Kind, resumeCheck, resume string, err error) {
	fs := flag.NewFlagSet("fakeagent", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var scriptArg, kindArg string
	fs.StringVar(&scriptArg, "script", "", "脚本：JSON 数组，或 @文件路径")
	fs.StringVar(&kindArg, "kind", string(fakeagent.KindClaudeCode), "模仿的 agent：claude-code 或 codex")
	fs.StringVar(&resumeCheck, "resume-check", "", "文件存在就打印 resumed")
	// --resume 与 Claude Code 的参数同名同义：续接指定的会话。假 agent 据此决定 remember / recall 作用于哪个会话
	fs.StringVar(&resume, "resume", "", "续接的会话标识")
	// 接受并忽略 Claude Code 适配器默认传来的标志，使真实 TGW 进程可直接通过 ClaudeCode 适配器驱动假 agent
	// （cmdTemplate 放 --script … 即可，生产代码无需测试后门）。
	fs.Bool("p", false, "兼容 Claude Code 的非交互标志（忽略）")
	fs.String("output-format", "", "兼容 Claude Code 的输出格式标志（忽略）")
	fs.Bool("verbose", false, "兼容 Claude Code 的详细输出标志（忽略）")
	fs.Bool("dangerously-skip-permissions", false, "兼容 Claude Code 的无人值守标志（忽略）")
	if err := fs.Parse(args); err != nil {
		return nil, "", "", "", err
	}
	if scriptArg == "" {
		return nil, "", "", "", fmt.Errorf("必须用 --script 给出脚本")
	}
	var data []byte
	if scriptArg[0] == '@' {
		data, err = os.ReadFile(scriptArg[1:])
		if err != nil {
			return nil, "", "", "", fmt.Errorf("读脚本文件失败：%w", err)
		}
	} else {
		data = []byte(scriptArg)
	}
	script, err = fakeagent.ParseScript(data)
	if err != nil {
		return nil, "", "", "", err
	}
	kind = fakeagent.Kind(kindArg)
	if !kind.Valid() {
		return nil, "", "", "", fmt.Errorf("--kind 只能是 claude-code 或 codex，得到 %q", kindArg)
	}
	return script, kind, resumeCheck, resume, nil
}

// Version 是假 agent 报告的版本号。本机扫描靠 `--version` 这一次最小调用判断候选能不能运行
// （规格 FR-102），所以假 agent 与真实 agent 一样支持它，不需要 --script。
const Version = "0.0.0-fake"

func main() {
	code, err := run(os.Stdout, os.Stderr, os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeagent:", err)
		fmt.Fprint(os.Stderr, usageText)
	}
	os.Exit(code)
}

// run 是 main 的主体：返回退出码。参数出错时返回 2 与错误，由调用方打印。
func run(stdout, stderr io.Writer, args []string) (int, error) {
	// --version：与 Claude Code、Codex 一致，打印一行版本后退出（不读脚本）。
	// 扫描就是靠这一次最小调用判断候选能不能运行（规格 FR-102）。
	if hasFlag(args, "version") {
		kind := fakeagent.KindClaudeCode
		for i, a := range args {
			if (a == "-kind" || a == "--kind") && i+1 < len(args) {
				kind = fakeagent.Kind(args[i+1])
			}
		}
		if !kind.Valid() {
			return 2, fmt.Errorf("--kind 只能是 claude-code 或 codex，得到 %q", kind)
		}
		fmt.Fprintf(stdout, "fakeagent %s %s\n", kind, Version)
		return 0, nil
	}
	script, kind, resumeCheck, resume, err := parseFlags(args)
	if err != nil {
		return 2, err
	}
	if resumeCheck != "" {
		if _, err := os.Stat(resumeCheck); err == nil {
			fmt.Fprintln(stdout, "resumed")
		}
	}
	r := fakeagent.New(fakeagent.Options{
		Script: script,
		Kind:   kind,
		Env:    fakeagent.ReadEnv(os.Getenv),
		Resume: resume,
	})
	code, err := r.Run(context.Background())
	if err != nil {
		fmt.Fprintln(stderr, "fakeagent:", err)
	}
	// 把脚本原样回显到标准错误，便于集成测试核对（标准输出留给 agent 的输出流）
	_ = json.NewEncoder(stderr).Encode(map[string]any{"fakeagent": true, "kind": kind, "exit": code})
	return code, nil
}

// hasFlag 报告参数里是否出现了 -<name> 或 --<name>。
func hasFlag(args []string, name string) bool {
	for _, a := range args {
		if a == "-"+name || a == "--"+name {
			return true
		}
	}
	return false
}
