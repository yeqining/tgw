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
	// RequireFiles 是 --require-file 的原样输入（每个映射为 {path, change:"either"}，T510 契约第 6 节）。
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

// normalizeRequireFiles 校验并规范化 --require-file（T510 契约第 6 节）：以工作根为基准的相对路径，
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
	fs.Var((*requireFileFlag)(&o.RequireFiles), "require-file", "必交文件（工作根相对路径），可重复指定")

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
	if len(o.RequireFiles) > 0 {
		files, err := normalizeRequireFiles(o.RequireFiles)
		if err != nil {
			return o, err
		}
		o.RequiredFiles = files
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
	if len(o.RequiredFiles) > 0 {
		req["execution"] = map[string]any{"requiredFiles": o.RequiredFiles}
	}

	// 受管任务先预览再提交（T510 契约第 6 节）：显式 --agent、项目继承与系统默认都由服务端解析后的
	// 结果判断；预览只读，不建任务、不产生许可。旧服务没有预览接口时按不支持处理。
	if info, ok, err := previewSubmit(ctx, client, req); err != nil {
		return handleSubmitError(err, o, stderr)
	} else if ok && info.Execution != nil {
		printManagedPreview(stderr, info)
		if info.PolicyDigest != "" {
			req["policyDigest"] = info.PolicyDigest
		}
	}

	raw, err := client.Post(ctx, "/api/tasks", req)
	if err != nil {
		return handleSubmitError(err, o, stderr)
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

// previewSubmit 调用 POST /api/tasks/preview（T510 契约第 2 节）。旧服务没有这个接口时返回 supported=false；
// 200 但不是预览 JSON（例如测试桩对未知路径回空 200）同样按不支持处理。
func previewSubmit(ctx context.Context, client *Client, req map[string]any) (*previewInfo, bool, error) {
	raw, err := client.Post(ctx, "/api/tasks/preview", req)
	if err != nil {
		if ae, ok := asAPIErr(err); ok && (ae.Status == http.StatusNotFound || ae.Status == http.StatusMethodNotAllowed) {
			return nil, false, nil
		}
		return nil, false, err
	}
	var probe map[string]json.RawMessage
	if json.Unmarshal(raw, &probe) != nil {
		return nil, false, nil
	}
	if _, has := probe["policyDigest"]; !has {
		if _, hasAgent := probe["agentId"]; !hasAgent {
			return nil, false, nil
		}
	}
	var info previewInfo
	if json.Unmarshal(raw, &info) != nil {
		return nil, false, nil
	}
	return &info, true, nil
}

// handleSubmitError 按 contracts/cli.md 第 5 节把提交（或预览）的错误写到 stderr 并返回退出码。
func handleSubmitError(err error, o submitOpts, stderr io.Writer) int {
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

// printManagedPreview 把受管任务的最终范围、预算、验收与等待风险写到 stderr（T510 契约第 6 节）。
func printManagedPreview(w io.Writer, info *previewInfo) {
	list := func(items []string) string {
		if len(items) == 0 {
			return "无"
		}
		return strings.Join(items, "、")
	}
	fmt.Fprintln(w, "受管执行预览（提交前核对）：")
	fmt.Fprintf(w, "  最终 agent：#%d\n", info.AgentID)
	if ex := info.Execution; ex != nil {
		fmt.Fprintf(w, "  读取范围：%s；写入范围：%s\n", list(ex.ReadRoots), list(ex.WriteRoots))
		fmt.Fprintf(w, "  免批新建：%s；免批修改：%s\n", list(ex.CreateRoots), list(ex.ModifyRoots))
		if len(ex.RequiredFiles) > 0 {
			items := make([]string, 0, len(ex.RequiredFiles))
			for _, rf := range ex.RequiredFiles {
				items = append(items, rf.Path+"（"+rf.Change+"）")
			}
			fmt.Fprintf(w, "  必交文件：%s\n", strings.Join(items, "、"))
		} else {
			fmt.Fprintln(w, "  必交文件：无")
		}
		if len(ex.DebugCheckIDs) == 0 {
			fmt.Fprintln(w, "  调试检查：未授权（默认未选）")
		} else {
			items := make([]string, 0, len(ex.DebugCheckIDs))
			for _, id := range ex.DebugCheckIDs {
				name := id
				for _, c := range info.DebugChecks {
					if c.ID == id && c.Name != "" {
						name = c.Name + "（" + id + "）"
					}
				}
				items = append(items, name)
			}
			fmt.Fprintf(w, "  调试检查：%s\n", strings.Join(items, "、"))
		}
	}
	if info.Budget != nil {
		fmt.Fprintf(w, "  预算：模型 %d / 工具 %d / 调试 %d\n", info.Budget.Model, info.Budget.Tool, info.Budget.Debug)
	}
	if info.Acceptance == nil {
		fmt.Fprintln(w, "  验收：未设置验收方案")
	} else {
		fmt.Fprintf(w, "  验收：方式 %s", info.Acceptance.Mode)
		if len(info.Acceptance.CheckIDs) > 0 {
			fmt.Fprintf(w, "；检查 %s", strings.Join(info.Acceptance.CheckIDs, "、"))
		}
		if len(info.Acceptance.Criteria) > 0 {
			fmt.Fprintf(w, "；人工标准 %d 条", len(info.Acceptance.Criteria))
		}
		fmt.Fprintln(w)
	}
	for _, warning := range info.Warnings {
		fmt.Fprintf(w, "  提示：%s\n", warning)
	}
	fmt.Fprintln(w, "  等待风险：未预授权的写入会逐次暂停等待人工批准；已批准的调用才执行")
	if info.PolicyDigest != "" {
		fmt.Fprintf(w, "  预览摘要：%s\n", info.PolicyDigest)
	}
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
  --require-file <PATH>  受管任务的必交文件（工作根相对路径，change 按 either），可重复指定
  --follow               提交后跟随执行直到终态
  --json                 以 JSON 输出
  --url <URL>            指定 TGW 地址
  --data-dir <DIR>       指定数据目录
`
