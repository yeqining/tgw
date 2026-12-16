package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"tgw/internal/model"
)

// submitOpts 是 parseSubmitArgs 的解析结果（拆出来便于 T121 单测参数校验）。
type submitOpts struct {
	Acceptance *model.AcceptancePlan
	Prompt     string
	PromptFile string
	Cwd        string
	Priority   string
	Agent      string
	Project    string
	Spec       string
	NoSpec     bool
	Title      string
	Follow     bool
	JSON       bool
	URL        string
	DataDir    string
}

var submitValueFlags = map[string]bool{
	"acceptance":  true,
	"criteria":    true,
	"checks":      true,
	"cwd":         true,
	"priority":    true,
	"agent":       true,
	"project":     true,
	"spec":        true,
	"prompt-file": true,
	"title":       true,
	"url":         true,
	"data-dir":    true,
}

// parseSubmitArgs 解析并校验 `tgw task submit` 的参数。用法错误返回非空 err（对应退出码 2）。
func parseSubmitArgs(args []string, getwd func() (string, error)) (submitOpts, error) {
	var o submitOpts
	fs := flag.NewFlagSet("submit", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var plan model.AcceptancePlan
	fs.StringVar(&plan.Mode, "acceptance", "", "验收方式")
	fs.Var((*stringSliceFlag)(&plan.CheckIDs), "checks", "检查预设 ID，按逗号分隔")
	fs.Func("criteria", "逐行人工标准，可重复指定", func(value string) error {
		for line := range strings.SplitSeq(value, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				plan.Criteria = append(plan.Criteria, line)
			}
		}
		return nil
	})
	fs.StringVar(&o.Cwd, "cwd", "", "工作目录，默认当前目录")
	fs.StringVar(&o.Priority, "priority", "medium", "优先级：high | medium | low")
	fs.StringVar(&o.Agent, "agent", "", "指定 agent")
	fs.StringVar(&o.Project, "project", "", "指定项目（名称、UUID 或编号）；省略时按工作目录自动匹配已登记项目")
	fs.StringVar(&o.Spec, "spec", "", "指定规格文档路径")
	fs.BoolVar(&o.NoSpec, "no-spec", false, "跳过规格文档引导")
	fs.StringVar(&o.PromptFile, "prompt-file", "", "从文件读任务描述")
	fs.StringVar(&o.Title, "title", "", "任务标题")
	fs.BoolVar(&o.Follow, "follow", false, "提交后跟随直到终态")
	fs.BoolVar(&o.JSON, "json", false, "以 JSON 输出")
	fs.StringVar(&o.URL, "url", "", "TGW 地址")
	fs.StringVar(&o.DataDir, "data-dir", "", "数据目录")

	if err := fs.Parse(reorderFlags(args, submitValueFlags)); err != nil {
		return o, fmt.Errorf("参数错误：%w", err)
	}
	pos := fs.Args()
	if len(pos) > 1 {
		return o, fmt.Errorf("参数过多：任务描述应作为一个参数传入（多词请用引号包裹）")
	}
	posPrompt := ""
	if len(pos) == 1 {
		posPrompt = strings.TrimSpace(pos[0])
	}
	hasPos := posPrompt != ""
	hasFile := strings.TrimSpace(o.PromptFile) != ""
	// contracts/cli.md 4.1：位置参数与 --prompt-file 必须给且只给一个
	if hasPos == hasFile {
		return o, fmt.Errorf("任务描述只能用位置参数或 --prompt-file 之一提供")
	}
	if hasFile {
		data, err := os.ReadFile(o.PromptFile)
		if err != nil {
			return o, fmt.Errorf("读取 --prompt-file 失败：%w", err)
		}
		o.Prompt = strings.TrimSpace(string(data))
		if o.Prompt == "" {
			return o, fmt.Errorf("提示词文件「%s」为空", o.PromptFile)
		}
	} else {
		o.Prompt = posPrompt
	}

	o.Priority = strings.ToLower(strings.TrimSpace(o.Priority))
	o.Project = strings.TrimSpace(o.Project)
	switch o.Priority {
	case "high", "medium", "low":
	default:
		return o, fmt.Errorf("无效的优先级「%s」：只能是 high、medium 或 low", o.Priority)
	}

	if o.NoSpec && strings.TrimSpace(o.Spec) != "" {
		return o, fmt.Errorf("--spec 与 --no-spec 不能同时使用")
	}
	explicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "acceptance" || f.Name == "criteria" || f.Name == "checks" {
			explicit = true
		}
	})
	if explicit {
		plan.Mode = strings.ToLower(strings.TrimSpace(plan.Mode))
		switch plan.Mode {
		case "manual", "auto", "both":
		default:
			return o, fmt.Errorf("请用 --acceptance 指定 manual、auto 或 both")
		}
		if plan.Mode != "auto" && len(plan.Criteria) == 0 {
			return o, fmt.Errorf("人工验收需要至少一条 --criteria 标准")
		}
		if plan.Mode != "manual" && len(plan.CheckIDs) == 0 {
			return o, fmt.Errorf("自动检查需要至少一个 --checks 预设 ID")
		}
		if plan.Mode == "auto" && len(plan.Criteria) > 0 || plan.Mode == "manual" && len(plan.CheckIDs) > 0 {
			return o, fmt.Errorf("同时指定 --criteria 与 --checks 时请选择 --acceptance both")
		}
		o.Acceptance = &plan
	}

	if strings.TrimSpace(o.Cwd) == "" {
		if getwd == nil {
			getwd = os.Getwd
		}
		wd, err := getwd()
		if err != nil {
			return o, fmt.Errorf("获取当前目录失败：%w", err)
		}
		o.Cwd = wd
	} else if abs, err := filepath.Abs(o.Cwd); err == nil {
		o.Cwd = abs
	}
	return o, nil
}

func runSubmit(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	for _, a := range args {
		if a == "-h" || a == "--help" {
			fmt.Fprint(stdout, submitUsage)
			return ExitOK
		}
	}
	o, err := parseSubmitArgs(args, os.Getwd)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return ExitUsage
	}

	baseURL := ResolveEndpoint(EndpointOpts{FlagURL: o.URL, FlagDataDir: o.DataDir})
	client := NewClient(baseURL)

	req := map[string]any{
		"requireAcceptance": true,
		"cwd":               o.Cwd,
		"prompt":            o.Prompt,
		"priority":          o.Priority,
		"noSpec":            o.NoSpec,
	}
	if o.Acceptance != nil {
		req["acceptance"] = o.Acceptance
	}
	if strings.TrimSpace(o.Spec) != "" {
		req["specPath"] = o.Spec
	}
	if strings.TrimSpace(o.Title) != "" {
		req["title"] = o.Title
	}
	if strings.TrimSpace(o.Agent) != "" {
		aid, err := client.ResolveAgentID(ctx, o.Agent)
		if err != nil {
			return writeClientError(err, 0, stderr)
		}
		req["agentId"] = aid
	}
	// 项目（规格 FR-204）：显式 --project 时必须找到，找不到是用法错误；
	// 省略时按工作目录自动匹配，匹配不到就是普通的自由任务（兼容 v0.2）
	if strings.TrimSpace(o.Project) != "" {
		pid, err := client.ResolveProjectID(ctx, o.Project)
		if err != nil {
			// 找不到项目是参数写错了（退出码 2），不是服务端拒绝受理（退出码 5）
			fmt.Fprintln(stderr, err.Error())
			return ExitUsage
		}
		req["projectId"] = pid
	} else if pid, err := client.AutoProjectID(ctx, o.Cwd); err == nil && pid > 0 {
		req["projectId"] = pid
	}

	raw, err := client.Post(ctx, "/api/tasks", req)
	if err != nil {
		if ae, ok := asAPIErr(err); ok && ae.Status == http.StatusUnprocessableEntity {
			switch ae.Code {
			case "spec_missing":
				// 显式传了 --spec 但文件不存在时只打印具体消息；未传 --spec 时打印完整 spec kit 引导（4.1.1）
				if strings.TrimSpace(o.Spec) != "" {
					fmt.Fprintln(stderr, ae.Error())
				} else {
					fmt.Fprint(stderr, FormatSpecMissing(o.Cwd, ae.Guide))
				}
				return ExitUsage
			case "spec_ambiguous":
				fmt.Fprint(stderr, FormatSpecAmbiguous(o.Cwd, ae.Candidates))
				return ExitUsage
			case "prompt_empty":
				fmt.Fprintln(stderr, ae.Error())
				return ExitUsage
			}
		}
		return writeClientError(err, 0, stderr)
	}

	var created taskItem
	if err := json.Unmarshal(raw, &created); err != nil {
		fmt.Fprintf(stderr, "解析提交响应失败：%v\n", err)
		return ExitTaskFailed
	}

	if o.JSON && !o.Follow {
		writeJSONLine(stdout, raw)
		return ExitOK
	}

	// contracts/cli.md 4.1 节标准两行输出：编号在第一行 # 之后
	if !o.JSON {
		fmt.Fprintf(stdout, "任务 #%d 已提交（%s，优先级：%s，agent：%s）\n",
			created.ID, stateLabel(created.State), priorityLabel(created.Priority), agentDisplayName(&created))
		// 看板链接是页面地址 /tasks/<编号>（看板是 BrowserRouter，页面打开时弹出该任务的详情抽屉）。
		// 不能写 #/tasks/<编号>：# 之后是 fragment，浏览器请求的是首页，到不了这个任务。
		fmt.Fprintf(stdout, "  跟随进度：tgw task show %d --follow      查看详情：%s/tasks/%d\n",
			created.ID, client.BaseURL, created.ID)
	}

	if !o.Follow {
		return ExitOK
	}
	return followTask(ctx, client, showOpts{ID: created.ID, JSON: o.JSON, Tail: 40}, stdout, stderr)
}

const submitUsage = `用法：tgw task submit [任务描述] [选项]

选项：
  --cwd <DIR>            工作目录，默认当前目录
  --priority <P>         high | medium | low，默认 medium
  --agent <NAME>         指定 agent；省略为默认 agent
  --project <NAME>       指定项目（名称、UUID 或编号）；省略时按工作目录自动匹配已登记项目（含子目录）
  --spec <PATH>          指定规格文档
  --no-spec              跳过规格文档引导
  --prompt-file <PATH>   从文件读任务描述；与位置参数互斥
  --title <TEXT>         标题；默认取任务描述的第一行
  --acceptance <MODE>    manual 人工确认 | auto 自动检查 | both 两者都要，省略则使用项目默认
  --criteria <TEXT>      人工标准，逐行填写或重复指定
  --checks <ID,...>      项目检查预设 ID，逗号分隔
  --follow               提交后跟随执行直到终态
  --json                 以 JSON 输出
  --url <URL>            指定 TGW 地址
  --data-dir <DIR>       指定数据目录
`
