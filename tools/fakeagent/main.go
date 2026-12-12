// Command fakeagent 是演练与测试用的假 agent：按脚本行动，模仿 Claude Code 或 Codex 的输出格式，
// 并通过网关发起真实的模型调用。
//
//	fakeagent --script '[{"call":1},{"session":"s-1"},{"exit":0}]' --kind claude-code
//
// 环境变量：ANTHROPIC_BASE_URL、ANTHROPIC_AUTH_TOKEN、ANTHROPIC_MODEL、
// ANTHROPIC_CUSTOM_HEADERS="X-TGW-Task-Run: <runID>"（或 TGW_AGENT_RUN_ID）。
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"tgw/tools/fakeagent/fakeagent"
)

var usageText = `fakeagent 是按脚本行动的假 agent（模仿 Claude Code 或 Codex）。

示例：
  fakeagent --script '[{"call":2},{"session":"abc"},{"exit":0}]' --kind claude-code
  fakeagent --script @script.json --kind codex --resume-check resume.flag

脚本的每一步是 {"call":N,"exit":N,"sleepMs":N,"print":"…","session":"…","report":"done|none|failed","model":"…"} 之一。
`

// parseFlags 解析参数。--script 的值是 JSON 本身，或 @文件路径。
func parseFlags(fs *flag.FlagSet, args []string) (script fakeagent.Script, kind fakeagent.Kind, resumeCheck string, err error) {
	var scriptArg, kindArg string
	fs.StringVar(&scriptArg, "script", "", "脚本：JSON 数组，或 @文件路径")
	fs.StringVar(&kindArg, "kind", string(fakeagent.KindClaudeCode), "模仿的 agent：claude-code 或 codex")
	fs.StringVar(&resumeCheck, "resume-check", "", "文件存在就打印 resumed")
	fs.Usage = func() {
		out := fs.Output()
		_, _ = fmt.Fprint(out, usageText)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return nil, "", "", err
	}
	if scriptArg == "" {
		return nil, "", "", fmt.Errorf("必须用 --script 给出脚本")
	}
	var data []byte
	if scriptArg[0] == '@' {
		data, err = os.ReadFile(scriptArg[1:])
		if err != nil {
			return nil, "", "", fmt.Errorf("读脚本文件失败：%w", err)
		}
	} else {
		data = []byte(scriptArg)
	}
	script, err = fakeagent.ParseScript(data)
	if err != nil {
		return nil, "", "", err
	}
	kind = fakeagent.Kind(kindArg)
	if !kind.Valid() {
		return nil, "", "", fmt.Errorf("--kind 只能是 claude-code 或 codex，得到 %q", kindArg)
	}
	return script, kind, resumeCheck, nil
}

func main() {
	script, kind, resumeCheck, err := parseFlags(flag.CommandLine, os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeagent:", err)
		flag.CommandLine.Usage()
		os.Exit(2)
	}
	if resumeCheck != "" {
		if _, err := os.Stat(resumeCheck); err == nil {
			fmt.Println("resumed")
		}
	}
	r := fakeagent.New(fakeagent.Options{
		Script: script,
		Kind:   kind,
		Env:    fakeagent.ReadEnv(os.Getenv),
	})
	code, err := r.Run(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakeagent:", err)
	}
	// 把脚本原样回显到标准错误，便于集成测试核对（标准输出留给 agent 的输出流）
	_ = json.NewEncoder(os.Stderr).Encode(map[string]any{"fakeagent": true, "kind": kind, "exit": code})
	os.Exit(code)
}
