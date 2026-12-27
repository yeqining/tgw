package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"tgw/internal/model"
)

// submitOpts 是 parseSubmitArgs 的解析结果。
type submitOpts struct {
	Acceptance   *model.AcceptancePlan
	Prompt       string
	PromptFile   string
	Cwd          string
	Priority     string
	Agent        string
	Project      string
	Spec         string
	NoSpec       bool
	Title        string
	Kind         string
	OnceAt       any
	OnceAtRaw    string
	Cron         string
	TZ           string
	Budget       *wbBudget
	Follow       bool
	JSON         bool
	URL          string
	DataDir      string
	RequestID    string
	RequireFiles []string
	// RequiredFiles 是校验与规范化后的必交文件。
	RequiredFiles []model.RequiredFile
}

var submitValueFlags = map[string]bool{
	"acceptance":   true,
	"criteria":     true,
	"checks":       true,
	"cwd":          true,
	"priority":     true,
	"agent":        true,
	"project":      true,
	"spec":         true,
	"prompt-file":  true,
	"title":        true,
	"kind":         true,
	"once-at":      true,
	"cron":         true,
	"tz":           true,
	"budget-model": true,
	"budget-tool":  true,
	"budget-debug": true,
	"request-id":   true,
	"url":          true,
	"data-dir":     true,
	"require-file": true,
}

// requireFileFlag 收集可重复的 --require-file 原样值：不按逗号切分，也不吞掉空值（空值由校验拒绝）。
type requireFileFlag []string

func (f *requireFileFlag) String() string { return strings.Join(*f, ",") }
func (f *requireFileFlag) Set(v string) error {
	*f = append(*f, v)
	return nil
}

// normalizeRequireFiles 校验并规范化 --require-file：以工作根为基准的相对路径，
// 空值、绝对路径、父级穿越或规范化后重复都是用法错误（退出码 2）。
func normalizeRequireFiles(raw []string) ([]model.RequiredFile, error) {
	seen := map[string]bool{}
	out := make([]model.RequiredFile, 0, len(raw))
	for _, item := range raw {
		s := strings.TrimSpace(item)
		if s == "" {
			return nil, fmt.Errorf("--require-file 不能为空")
		}
		if filepath.IsAbs(s) || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "\\") || (len(s) >= 2 && s[1] == ':') {
			return nil, fmt.Errorf("--require-file 必须是工作根下的相对路径：%q", item)
		}
		s = strings.ReplaceAll(s, "\\", "/")
		for _, seg := range strings.Split(s, "/") {
			if seg == ".." {
				return nil, fmt.Errorf("--require-file 不能包含父级目录穿越（..）：%q", item)
			}
		}
		clean := path.Clean(s)
		if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, ":") {
			return nil, fmt.Errorf("--require-file 不是有效的相对路径：%q", item)
		}
		key := strings.ToLower(clean)
		if seen[key] {
			return nil, fmt.Errorf("--require-file 规范化后重复：%q", clean)
		}
		seen[key] = true
		out = append(out, model.RequiredFile{Path: clean, Change: model.ChangeEither})
	}
	return out, nil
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
	fs.StringVar(&o.Agent, "agent", "", "（已退役）v0.5 不再选择本机 agent")
	fs.StringVar(&o.Project, "project", "", "指定项目（名称、UUID 或编号）；省略时按工作目录自动匹配已登记项目")
	fs.StringVar(&o.Spec, "spec", "", "指定规格文档路径")
	fs.BoolVar(&o.NoSpec, "no-spec", false, "跳过规格文档引导")
	fs.StringVar(&o.PromptFile, "prompt-file", "", "从文件读任务描述")
	fs.StringVar(&o.Title, "title", "", "任务标题")
	fs.StringVar(&o.Kind, "kind", "", "任务类型：instant | once | cron（默认 instant）")
	fs.StringVar(&o.OnceAtRaw, "once-at", "", "一次性计划的执行时间（RFC3339、YYYY-MM-DD HH:MM 或 Unix 毫秒）")
	fs.StringVar(&o.Cron, "cron", "", "周期计划的 cron 表达式")
	fs.StringVar(&o.TZ, "tz", "", "周期计划的 IANA 时区")
	budgetModel := fs.Int("budget-model", 0, "单次预算：模型请求数")
	budgetTool := fs.Int("budget-tool", 0, "单次预算：工具调用数")
	budgetDebug := fs.Int("budget-debug", 0, "单次预算：调试检查数")
	fs.StringVar(&o.RequestID, "request-id", "", "幂等请求号；省略时自动生成，重试会沿用同一个")
	fs.BoolVar(&o.Follow, "follow", false, "提交后跟随直到终态")
	fs.BoolVar(&o.JSON, "json", false, "以 JSON 输出")
	fs.StringVar(&o.URL, "url", "", "TGW 地址")
	fs.StringVar(&o.DataDir, "data-dir", "", "数据目录")
	fs.Var((*requireFileFlag)(&o.RequireFiles), "require-file", "必交文件（工作根相对路径），可重复指定")
	addApprovalFlags(fs)

	if err := fs.Parse(reorderFlags(args, submitValueFlags)); err != nil {
		return o, fmt.Errorf("参数错误：%w", err)
	}
	if err := checkApprovalFlags(fs); err != nil {
		return o, err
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

	if strings.TrimSpace(o.Agent) != "" {
		// FR-718：v0.5 不提供 Claude Code、Codex 等本机 agent 执行器，不隐式改派。
		return o, fmt.Errorf("v0.5 的工作台任务不再选择本机 agent（--agent %s 已退役）：执行由 OpenWorker 统一负责", strings.TrimSpace(o.Agent))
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
	if len(o.RequireFiles) > 0 {
		files, err := normalizeRequireFiles(o.RequireFiles)
		if err != nil {
			return o, err
		}
		o.RequiredFiles = files
	}

	// 计划类型与参数：--once-at/--cron 可省略 --kind 自动推断。
	o.Kind = strings.ToLower(strings.TrimSpace(o.Kind))
	o.OnceAtRaw = strings.TrimSpace(o.OnceAtRaw)
	o.Cron = strings.TrimSpace(o.Cron)
	o.TZ = strings.TrimSpace(o.TZ)
	if o.Kind == "" {
		switch {
		case o.OnceAtRaw != "":
			o.Kind = "once"
		case o.Cron != "":
			o.Kind = "cron"
		default:
			o.Kind = "instant"
		}
	}
	switch o.Kind {
	case "instant":
		if o.OnceAtRaw != "" || o.Cron != "" {
			return o, fmt.Errorf("instant 任务不能同时指定 --once-at 或 --cron")
		}
	case "once":
		if o.OnceAtRaw == "" {
			return o, fmt.Errorf("一次性计划需要 --once-at 指定执行时间")
		}
		if o.Cron != "" {
			return o, fmt.Errorf("一次性计划不能指定 --cron")
		}
		v, err := normalizeOnceAt(o.OnceAtRaw)
		if err != nil {
			return o, err
		}
		o.OnceAt = v
	case "cron":
		if o.Cron == "" {
			return o, fmt.Errorf("周期计划需要 --cron 表达式")
		}
		if o.OnceAtRaw != "" {
			return o, fmt.Errorf("周期计划不能指定 --once-at")
		}
	default:
		return o, fmt.Errorf("无效的 --kind「%s」：只能是 instant、once 或 cron", o.Kind)
	}
	if o.TZ != "" && o.Kind != "cron" {
		return o, fmt.Errorf("--tz 只用于周期计划（--kind cron 或 --cron）")
	}
	if *budgetModel < 0 || *budgetTool < 0 || *budgetDebug < 0 {
		return o, fmt.Errorf("预算不能为负数")
	}
	if *budgetModel > 0 || *budgetTool > 0 || *budgetDebug > 0 {
		o.Budget = &wbBudget{Model: *budgetModel, Tool: *budgetTool, Debug: *budgetDebug}
	}
	o.RequestID = strings.TrimSpace(o.RequestID)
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

	requestID := o.RequestID
	if requestID == "" {
		requestID = newRequestID()
	}
	req := map[string]any{
		"kind":        o.Kind,
		"instruction": o.Prompt,
		"priority":    o.Priority,
		"confirm":     true,
		"requestId":   requestID,
		"cwd":         o.Cwd,
	}
	if o.Acceptance != nil {
		req["acceptance"] = o.Acceptance
	}
	if o.Budget != nil {
		// 命令行未指定的维度留给工作台默认值，不能把结构体零值传成限额 0。
		b := make(map[string]int)
		if o.Budget.Model > 0 {
			b["requests"] = o.Budget.Model
		}
		if o.Budget.Tool > 0 {
			b["tools"] = o.Budget.Tool
		}
		if o.Budget.Debug > 0 {
			b["checks"] = o.Budget.Debug
		}
		req["budget"] = b
	}
	if strings.TrimSpace(o.Spec) != "" {
		req["specPath"] = o.Spec
	}
	if o.NoSpec {
		req["noSpec"] = true
	}
	if strings.TrimSpace(o.Title) != "" {
		req["title"] = o.Title
	}
	if len(o.RequiredFiles) > 0 {
		req["requiredFiles"] = o.RequiredFiles
	}
	switch o.Kind {
	case "once":
		req["onceAt"] = o.OnceAt
	case "cron":
		req["cron"] = o.Cron
		if o.TZ != "" {
			req["tz"] = o.TZ
		}
	}

	// 项目（规格 FR-204）：显式 --project 时必须找到，找不到是用法错误；
	// 省略时按工作目录自动匹配，匹配不到就是普通的自由任务。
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

	// 008 契约第 2 节：创建计划（instant 在同一事务生成任务）。不再调用旧 POST /api/tasks。
	raw, err := client.PostIdempotent(ctx, "/api/workbench/plans", req, requestID)
	if err != nil {
		return handleSubmitError(err, o, requestID, stderr)
	}

	var result wbPlanResult
	if err := json.Unmarshal(raw, &result); err != nil {
		fmt.Fprintf(stderr, "解析提交响应失败：%v\n", err)
		return ExitTaskFailed
	}
	taskID := result.taskID()

	if o.JSON && !o.Follow {
		writeJSONLine(stdout, raw)
		return ExitOK
	}

	if taskID != "" {
		state := result.State
		if result.Task != nil && result.Task.displayState() != "" {
			state = result.Task.displayState()
		}
		if state == "" {
			state = "queued"
		}
		prio := result.Priority
		if result.Task != nil && result.Task.displayPriority() != "" {
			prio = result.Task.displayPriority()
		}
		if prio == "" {
			prio = o.Priority
		}
		executor := "openworker"
		if result.Task != nil && strings.TrimSpace(result.Task.Executor) != "" {
			executor = result.Task.Executor
		}
		sessionID := result.SessionID
		if result.Task != nil && result.Task.displaySessionID() != "" {
			sessionID = result.Task.displaySessionID()
		}
		if !o.JSON {
			fmt.Fprintf(stdout, "任务 %s 已提交（%s，优先级：%s，执行器：%s）\n",
				taskID, stateLabel(state), priorityLabel(prio), executor)
			fmt.Fprintf(stdout, "  跟随进度：tgw task show %s --follow      查看详情：%s\n",
				taskID, workbenchTaskURL(client.BaseURL, taskID))
			if sessionID != "" {
				fmt.Fprintf(stdout, "  会话：%s\n", workbenchSessionURL(client.BaseURL, sessionID))
			}
		}
		if !o.Follow {
			return ExitOK
		}
		return followTask(ctx, client, showOpts{ID: taskID, JSON: o.JSON, Tail: 40}, stdout, stderr)
	}

	// 计划（一次性/周期）：只有 planId，没有立即生成的任务。
	planID := result.planID()
	if planID == "" {
		fmt.Fprintln(stderr, "提交响应缺少任务号或计划号。")
		return ExitTaskFailed
	}
	if !o.JSON {
		kindText := "计划"
		switch o.Kind {
		case "once":
			kindText = "一次性计划"
		case "cron":
			kindText = "周期计划"
		}
		extra := ""
		if o.Kind == "once" && o.OnceAtRaw != "" {
			extra = "，执行时间：" + o.OnceAtRaw
		}
		if o.Kind == "cron" {
			extra = "，表达式：" + o.Cron
			if o.TZ != "" {
				extra += "（时区：" + o.TZ + "）"
			}
		}
		fmt.Fprintf(stdout, "计划 %s 已创建（%s%s）\n", planID, kindText, extra)
		fmt.Fprintf(stdout, "  工作台：%s/workbench/\n", strings.TrimRight(client.BaseURL, "/"))
	}
	return ExitOK
}

// handleSubmitError 按 contracts/cli.md 第 5 节把提交的错误写到 stderr 并返回退出码。
func handleSubmitError(err error, o submitOpts, requestID string, stderr io.Writer) int {
	if ae, ok := asAPIErr(err); ok && ae.Status == http.StatusUnprocessableEntity {
		switch ae.Code {
		case "spec_missing":
			// 显式传了 --spec 但文件不存在时只打印具体消息；未传 --spec 时打印完整 spec kit 引导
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
	if ae, ok := asAPIErr(err); ok && ae.Status == http.StatusConflict {
		fmt.Fprintln(stderr, ae.Error())
		fmt.Fprintf(stderr, "请求号 %s 的提交发生冲突（%s）：同一请求号只能提交相同内容；如内容已变化，请重新提交以生成新的请求号。\n", requestID, ae.Code)
		return ExitRejected
	}
	return writeClientError(err, "", stderr)
}

const submitUsage = `用法：tgw task submit [任务描述] [选项]

提交即时任务或创建计划（008 v0.5：经任务工作台的 POST /api/workbench/plans）。

选项：
  --cwd <DIR>            工作目录，默认当前目录
  --priority <P>         high | medium | low，默认 medium
  --project <NAME>       指定项目（名称、UUID 或编号）；省略时按工作目录自动匹配已登记项目（含子目录）
  --spec <PATH>          指定规格文档
  --no-spec              跳过规格文档引导
  --prompt-file <PATH>   从文件读任务描述；与位置参数互斥
  --title <TEXT>         标题；默认取任务描述的第一行
  --acceptance <MODE>    manual 人工确认 | auto 自动检查 | both 两者都要，省略则使用项目默认
  --criteria <TEXT>      人工标准，逐行填写或重复指定
  --checks <ID,...>      项目检查预设 ID，逗号分隔
  --require-file <PATH>  必交文件（工作根相对路径），可重复指定
  --kind <KIND>          instant（默认）| once | cron
  --once-at <TIME>       一次性计划的执行时间（RFC3339、YYYY-MM-DD HH:MM 或 Unix 毫秒）
  --cron <EXPR>          周期计划的 cron 表达式
  --tz <ZONE>            周期计划的 IANA 时区
  --budget-model <N>     单次预算：模型请求数
  --budget-tool <N>      单次预算：工具调用数
  --budget-debug <N>     单次预算：调试检查数
  --request-id <ID>      幂等请求号；省略时自动生成，网络重试沿用同一个
  --follow               提交后跟随执行直到终态
  --json                 以 JSON 输出
  --url <URL>            指定 TGW 地址
  --data-dir <DIR>       指定数据目录

说明：--agent 已退役（v0.5 不再选择本机 agent，执行由 OpenWorker 统一负责）；
命令行不代用户批准：--approve 一类的选项一律拒绝。
`
