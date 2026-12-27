package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// v0.5（008 T724、T742）：任务控制动作与验收，全部映射到工作台接口：
//   POST /api/workbench/tasks/{taskId}/{cancel|retry|pause|resume|priority|rework|budget/append|acceptance}
// 每个写请求都带 requestId（超时沿用同一号重发）；命令行不代用户批准或回答待办。

type actionOpts struct {
	ID        string
	JSON      bool
	URL       string
	DataDir   string
	RequestID string
	Version   int64
}

var actionValueFlags = map[string]bool{
	"url":        true,
	"data-dir":   true,
	"request-id": true,
	"version":    true,
}

func parseActionArgs(name string, args []string) (actionOpts, error) {
	var o actionOpts
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&o.JSON, "json", false, "以 JSON 输出")
	fs.StringVar(&o.URL, "url", "", "TGW 地址")
	fs.StringVar(&o.DataDir, "data-dir", "", "数据目录")
	fs.StringVar(&o.RequestID, "request-id", "", "幂等请求号；省略时自动生成")
	fs.Int64Var(&o.Version, "version", 0, "当前任务版本（可选）")
	addApprovalFlags(fs)

	if err := fs.Parse(reorderFlags(args, actionValueFlags)); err != nil {
		return o, fmt.Errorf("参数错误：%w", err)
	}
	if err := checkApprovalFlags(fs); err != nil {
		return o, err
	}
	if fs.NArg() != 1 {
		return o, fmt.Errorf("请指定一个任务编号：tgw task %s <ow-id>", name)
	}
	id, err := parseWorkbenchTaskID(fs.Arg(0))
	if err != nil {
		return o, err
	}
	o.ID = id
	o.RequestID = strings.TrimSpace(o.RequestID)
	return o, nil
}

// runAction 处理 cancel / retry / pause / resume 四个任务操作子命令（contracts/cli.md 4.4 节）。
func runAction(ctx context.Context, action, doneLabel string, args []string, stdout, stderr io.Writer) int {
	for _, a := range args {
		if a == "-h" || a == "--help" {
			fmt.Fprintf(stdout, "用法：tgw task %s <ow-id> [--json] [--request-id <ID>] [--url <URL>] [--data-dir <DIR>]\n", action)
			return ExitOK
		}
	}
	o, err := parseActionArgs(action, args)
	if err != nil {
		return writeTaskIDError(err, stderr)
	}

	baseURL := ResolveEndpoint(EndpointOpts{FlagURL: o.URL, FlagDataDir: o.DataDir})
	client := NewClient(baseURL)

	rid := o.RequestID
	if rid == "" {
		rid = newRequestID()
	}
	body := map[string]any{"requestId": rid}
	if o.Version > 0 {
		body["version"] = o.Version
	}
	raw, err := client.PostIdempotent(ctx, taskPath(o.ID)+"/"+action, body, rid)
	if err != nil {
		return writeClientError(err, o.ID, stderr)
	}
	if o.JSON {
		writeJSONLine(stdout, raw)
		return ExitOK
	}
	fmt.Fprintf(stdout, "任务 %s %s。\n", o.ID, doneLabel)
	return ExitOK
}

// runPriority 处理 `tgw task priority <ow-id> <high|medium|low>`（也可用 --priority 选项）。
func runPriority(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	const usage = "用法：tgw task priority <ow-id> <high|medium|low> [--json] [--request-id <ID>] [--url <URL>] [--data-dir <DIR>]\n"
	for _, a := range args {
		if a == "-h" || a == "--help" {
			fmt.Fprint(stdout, usage)
			return ExitOK
		}
	}
	fs := flag.NewFlagSet("priority", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var o actionOpts
	var prioFlag string
	fs.BoolVar(&o.JSON, "json", false, "以 JSON 输出")
	fs.StringVar(&o.URL, "url", "", "TGW 地址")
	fs.StringVar(&o.DataDir, "data-dir", "", "数据目录")
	fs.StringVar(&o.RequestID, "request-id", "", "幂等请求号；省略时自动生成")
	fs.Int64Var(&o.Version, "version", 0, "当前任务版本（可选）")
	fs.StringVar(&prioFlag, "priority", "", "优先级：high | medium | low")
	addApprovalFlags(fs)
	vf := map[string]bool{"url": true, "data-dir": true, "request-id": true, "version": true, "priority": true}
	if err := fs.Parse(reorderFlags(args, vf)); err != nil {
		fmt.Fprintf(stderr, "参数错误：%v\n", err)
		return ExitUsage
	}
	if err := checkApprovalFlags(fs); err != nil {
		fmt.Fprintln(stderr, err.Error())
		return ExitUsage
	}
	pos := fs.Args()
	if len(pos) < 1 || len(pos) > 2 {
		fmt.Fprintln(stderr, "请指定任务编号与优先级：tgw task priority <ow-id> <high|medium|low>")
		return ExitUsage
	}
	id, err := parseWorkbenchTaskID(pos[0])
	if err != nil {
		return writeTaskIDError(err, stderr)
	}
	prio := strings.ToLower(strings.TrimSpace(prioFlag))
	if len(pos) == 2 {
		if prio != "" {
			fmt.Fprintln(stderr, "优先级同时出现在位置参数与 --priority，只能给一个")
			return ExitUsage
		}
		prio = strings.ToLower(strings.TrimSpace(pos[1]))
	}
	if _, ok := priorityLabels[prio]; !ok {
		fmt.Fprintf(stderr, "无效的优先级「%s」：只能是 high、medium 或 low\n", prio)
		return ExitUsage
	}
	baseURL := ResolveEndpoint(EndpointOpts{FlagURL: o.URL, FlagDataDir: o.DataDir})
	client := NewClient(baseURL)
	rid := o.RequestID
	if rid == "" {
		rid = newRequestID()
	}
	body := map[string]any{"priority": prio, "requestId": rid}
	if o.Version > 0 {
		body["version"] = o.Version
	}
	raw, err := client.PostIdempotent(ctx, taskPath(id)+"/priority", body, rid)
	if err != nil {
		return writeClientError(err, id, stderr)
	}
	if o.JSON {
		writeJSONLine(stdout, raw)
		return ExitOK
	}
	fmt.Fprintf(stdout, "任务 %s 优先级已调整为%s。\n", id, priorityLabel(prio))
	return ExitOK
}

// runRework 处理 `tgw task rework <ow-id> --reason <原因> [--round N]`：退回返工，沿原编号开新一轮。
func runRework(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	const usage = "用法：tgw task rework <ow-id> --reason <原因> [--round N] [--json] [--request-id <ID>] [--url <URL>] [--data-dir <DIR>]\n"
	for _, a := range args {
		if a == "-h" || a == "--help" {
			fmt.Fprint(stdout, usage)
			return ExitOK
		}
	}
	fs := flag.NewFlagSet("rework", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var o actionOpts
	var reason string
	var round int
	fs.BoolVar(&o.JSON, "json", false, "以 JSON 输出")
	fs.StringVar(&o.URL, "url", "", "TGW 地址")
	fs.StringVar(&o.DataDir, "data-dir", "", "数据目录")
	fs.StringVar(&o.RequestID, "request-id", "", "幂等请求号；省略时自动生成")
	fs.Int64Var(&o.Version, "version", 0, "当前任务版本（可选）")
	fs.StringVar(&reason, "reason", "", "退回返工的原因（必填）")
	fs.IntVar(&round, "round", 0, "要退回的轮次；省略时取任务当前轮次")
	addApprovalFlags(fs)
	vf := map[string]bool{"url": true, "data-dir": true, "request-id": true, "version": true, "reason": true, "round": true}
	if err := fs.Parse(reorderFlags(args, vf)); err != nil {
		fmt.Fprintf(stderr, "参数错误：%v\n", err)
		return ExitUsage
	}
	if err := checkApprovalFlags(fs); err != nil {
		fmt.Fprintln(stderr, err.Error())
		return ExitUsage
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "请指定一个任务编号：tgw task rework <ow-id> --reason <原因>")
		return ExitUsage
	}
	id, err := parseWorkbenchTaskID(fs.Arg(0))
	if err != nil {
		return writeTaskIDError(err, stderr)
	}
	if strings.TrimSpace(reason) == "" {
		fmt.Fprintln(stderr, "退回返工需要 --reason 说明原因")
		return ExitUsage
	}
	baseURL := ResolveEndpoint(EndpointOpts{FlagURL: o.URL, FlagDataDir: o.DataDir})
	client := NewClient(baseURL)
	if round <= 0 {
		t, _, err := fetchWorkbenchTask(ctx, client, id, false)
		if err != nil {
			return writeClientError(err, id, stderr)
		}
		round = t.currentRound()
	}
	rid := o.RequestID
	if rid == "" {
		rid = newRequestID()
	}
	body := map[string]any{"round": round, "reason": strings.TrimSpace(reason), "requestId": rid}
	if o.Version > 0 {
		body["version"] = o.Version
	}
	raw, err := client.PostIdempotent(ctx, taskPath(id)+"/rework", body, rid)
	if err != nil {
		return writeClientError(err, id, stderr)
	}
	if o.JSON {
		writeJSONLine(stdout, raw)
		return ExitOK
	}
	fmt.Fprintf(stdout, "任务 %s 已退回返工（第 %d 轮）。\n", id, round)
	return ExitOK
}

// runBudget 处理 `tgw task budget <ow-id> [--round N]`：追加一整份预算（重复请求只加一次）。
func runBudget(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	const usage = "用法：tgw task budget <ow-id> [--round N] [--json] [--request-id <ID>] [--url <URL>] [--data-dir <DIR>]\n"
	for _, a := range args {
		if a == "-h" || a == "--help" {
			fmt.Fprint(stdout, usage)
			return ExitOK
		}
	}
	fs := flag.NewFlagSet("budget", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var o actionOpts
	var round int
	fs.BoolVar(&o.JSON, "json", false, "以 JSON 输出")
	fs.StringVar(&o.URL, "url", "", "TGW 地址")
	fs.StringVar(&o.DataDir, "data-dir", "", "数据目录")
	fs.StringVar(&o.RequestID, "request-id", "", "幂等请求号；省略时自动生成")
	fs.Int64Var(&o.Version, "version", 0, "当前任务版本（可选）")
	fs.IntVar(&round, "round", 0, "要追加预算的轮次；省略时取任务当前轮次")
	addApprovalFlags(fs)
	vf := map[string]bool{"url": true, "data-dir": true, "request-id": true, "version": true, "round": true}
	if err := fs.Parse(reorderFlags(args, vf)); err != nil {
		fmt.Fprintf(stderr, "参数错误：%v\n", err)
		return ExitUsage
	}
	if err := checkApprovalFlags(fs); err != nil {
		fmt.Fprintln(stderr, err.Error())
		return ExitUsage
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "请指定一个任务编号：tgw task budget <ow-id>")
		return ExitUsage
	}
	id, err := parseWorkbenchTaskID(fs.Arg(0))
	if err != nil {
		return writeTaskIDError(err, stderr)
	}
	baseURL := ResolveEndpoint(EndpointOpts{FlagURL: o.URL, FlagDataDir: o.DataDir})
	client := NewClient(baseURL)
	if round <= 0 {
		t, _, err := fetchWorkbenchTask(ctx, client, id, false)
		if err != nil {
			return writeClientError(err, id, stderr)
		}
		round = t.currentRound()
	}
	rid := o.RequestID
	if rid == "" {
		rid = newRequestID()
	}
	body := map[string]any{"round": round, "requestId": rid}
	if o.Version > 0 {
		body["version"] = o.Version
	}
	raw, err := client.PostIdempotent(ctx, taskPath(id)+"/budget/append", body, rid)
	if err != nil {
		return writeClientError(err, id, stderr)
	}
	if o.JSON {
		writeJSONLine(stdout, raw)
		return ExitOK
	}
	fmt.Fprintf(stdout, "任务 %s 已追加一轮预算（第 %d 轮）。\n", id, round)
	return ExitOK
}

// runAcceptance 处理 `tgw task acceptance <ow-id> …`：
//   - 不带动作选项：GET /api/workbench/tasks/{taskId}/acceptance 查看验收；
//   - --rerun：仅重检（不启动模型）；
//   - --confirm：确认验收通过；
//   - --reject --reason <原因>：退回。
//
// confirm/reject 只由使用者显式输入命令发起；命令行不会自动确认或退回，更不代批准待办决定。
func runAcceptance(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	const usage = `用法：tgw task acceptance <ow-id> [选项]

查看验收（不带动作选项时 GET /api/workbench/tasks/<ow-id>/acceptance）：
  --rerun              仅重检（不启动模型）
  --confirm            确认验收通过
  --reject             退回（必须同时给 --reason）
  --reason <TEXT>      退回原因（--reject 必填）
  --round <N>          轮次；省略时从当前验收读取
  --version <V>        验收版本；省略时从当前验收读取
  --json               以 JSON 输出
  --request-id <ID>    幂等请求号；省略时自动生成
  --url <URL>          指定 TGW 地址
  --data-dir <DIR>     指定数据目录

说明：命令行不代用户批准待办决定；--confirm/--reject 只按使用者显式命令提交。
`
	for _, a := range args {
		if a == "-h" || a == "--help" {
			fmt.Fprint(stdout, usage)
			return ExitOK
		}
	}
	fs := flag.NewFlagSet("acceptance", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var o actionOpts
	var actionFlag, reason string
	var round int
	var rerun, confirm, reject bool
	fs.BoolVar(&o.JSON, "json", false, "以 JSON 输出")
	fs.StringVar(&o.URL, "url", "", "TGW 地址")
	fs.StringVar(&o.DataDir, "data-dir", "", "数据目录")
	fs.StringVar(&o.RequestID, "request-id", "", "幂等请求号；省略时自动生成")
	fs.Int64Var(&o.Version, "version", 0, "验收版本（可选）")
	fs.StringVar(&actionFlag, "action", "", "验收动作：rerun | confirm | reject")
	fs.StringVar(&reason, "reason", "", "退回原因（--reject 必填）")
	fs.IntVar(&round, "round", 0, "轮次（可选）")
	fs.BoolVar(&rerun, "rerun", false, "仅重检")
	fs.BoolVar(&confirm, "confirm", false, "确认验收通过")
	fs.BoolVar(&reject, "reject", false, "退回")
	addApprovalFlags(fs)
	vf := map[string]bool{"url": true, "data-dir": true, "request-id": true, "version": true, "action": true, "reason": true, "round": true}
	if err := fs.Parse(reorderFlags(args, vf)); err != nil {
		fmt.Fprintf(stderr, "参数错误：%v\n", err)
		return ExitUsage
	}
	if err := checkApprovalFlags(fs); err != nil {
		fmt.Fprintln(stderr, err.Error())
		return ExitUsage
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "请指定一个任务编号：tgw task acceptance <ow-id>")
		return ExitUsage
	}
	id, err := parseWorkbenchTaskID(fs.Arg(0))
	if err != nil {
		return writeTaskIDError(err, stderr)
	}

	chosen := ""
	addChoice := func(a string) error {
		if a == "" {
			return nil
		}
		if chosen != "" {
			return fmt.Errorf("验收动作只能指定一个（--rerun、--confirm、--reject）")
		}
		chosen = a
		return nil
	}
	for _, a := range []struct {
		set  bool
		name string
	}{{rerun, "rerun"}, {confirm, "confirm"}, {reject, "reject"}} {
		if a.set {
			if err := addChoice(a.name); err != nil {
				fmt.Fprintln(stderr, err.Error())
				return ExitUsage
			}
		}
	}
	if af := strings.ToLower(strings.TrimSpace(actionFlag)); af != "" {
		if err := addChoice(af); err != nil {
			fmt.Fprintln(stderr, err.Error())
			return ExitUsage
		}
	}
	switch chosen {
	case "", "rerun", "confirm", "reject":
	default:
		fmt.Fprintf(stderr, "无效的验收动作「%s」：只能是 rerun、confirm 或 reject\n", chosen)
		return ExitUsage
	}
	reason = strings.TrimSpace(reason)
	if chosen == "reject" && reason == "" {
		fmt.Fprintln(stderr, "退回需要 --reason 说明原因")
		return ExitUsage
	}

	baseURL := ResolveEndpoint(EndpointOpts{FlagURL: o.URL, FlagDataDir: o.DataDir})
	client := NewClient(baseURL)

	if chosen == "" {
		raw, acc, sessionID, err := getAcceptanceForCommand(ctx, client, id)
		if err != nil {
			return writeClientError(err, id, stderr)
		}
		if o.JSON {
			writeJSONLine(stdout, raw)
			return ExitOK
		}
		fmt.Fprintf(stdout, "任务 %s 验收：%s\n", id, acceptanceStatusLabel(statusOf(acc)))
		if acc != nil {
			r := acc.Round
			if r <= 0 {
				r = round
			}
			fmt.Fprintf(stdout, "  轮次：第 %d 轮", r)
			if acc.Version > 0 {
				fmt.Fprintf(stdout, "    版本：%d", acc.Version)
			}
			fmt.Fprintln(stdout)
			if acc.Reason != "" {
				fmt.Fprintf(stdout, "  原因：%s\n", acc.Reason)
			}
			for _, res := range acc.Results {
				name := res.Name
				if name == "" {
					name = res.ID
				}
				summary := res.Summary
				status := res.Status
				if res.Passed != nil {
					if *res.Passed {
						status = "passed"
					} else {
						status = "failed"
					}
				}
				if summary == "" {
					summary = acceptanceStatusLabel(status)
				}
				fmt.Fprintf(stdout, "  %s · %s（%d ms）\n", name, summary, res.DurationMS)
			}
		} else {
			fmt.Fprintln(stdout, "  （暂无验收记录）")
		}
		fmt.Fprintf(stdout, "查看详情：%s\n", workbenchTaskURL(client.BaseURL, id))
		if sessionID != "" {
			fmt.Fprintf(stdout, "会话：%s\n", workbenchSessionURL(client.BaseURL, sessionID))
		}
		return ExitOK
	}

	// 动作：轮次与版本没给时先读当前验收；读不到时保留默认，由服务端按 404/409 裁决。
	if round <= 0 || o.Version <= 0 {
		if _, acc, _, err := getAcceptanceForCommand(ctx, client, id); err == nil && acc != nil {
			if round <= 0 && acc.Round > 0 {
				round = acc.Round
			}
			if o.Version <= 0 && acc.Version > 0 {
				o.Version = acc.Version
			}
		} else if err != nil {
			if _, isConnect := isConnectErr(err); isConnect || errors.Is(err, context.Canceled) {
				return writeClientError(err, id, stderr)
			}
			// 其他错误（例如服务端还没有 GET 验收接口）继续由 POST 给出准确结果。
		}
	}
	if round <= 0 {
		round = 1
	}
	rid := o.RequestID
	if rid == "" {
		rid = newRequestID()
	}
	body := map[string]any{
		"round":     round,
		"action":    chosen,
		"version":   o.Version,
		"requestId": rid,
	}
	if reason != "" {
		body["reason"] = reason
	}
	raw, err := client.PostIdempotent(ctx, taskPath(id)+"/acceptance", body, rid)
	if err != nil {
		return writeClientError(err, id, stderr)
	}
	if o.JSON {
		writeJSONLine(stdout, raw)
		return ExitOK
	}
	switch chosen {
	case "rerun":
		fmt.Fprintf(stdout, "任务 %s 已提交仅重检（第 %d 轮）。\n", id, round)
	case "confirm":
		fmt.Fprintf(stdout, "任务 %s 验收已确认通过（第 %d 轮）。\n", id, round)
	case "reject":
		fmt.Fprintf(stdout, "任务 %s 验收已退回（第 %d 轮）：%s\n", id, round, reason)
	}
	return ExitOK
}

func statusOf(acc *wbAcceptance) string {
	if acc == nil {
		return ""
	}
	return acc.Status
}

// getAcceptanceForCommand 先读 GET /api/workbench/tasks/{taskId}/acceptance；
// 服务端还没有这个 GET 路由（404/405）时退回任务详情里的验收摘要。
func getAcceptanceForCommand(ctx context.Context, client *Client, id string) (raw []byte, acc *wbAcceptance, sessionID string, err error) {
	raw, err = client.GetWithRetry(ctx, taskPath(id)+"/acceptance")
	if err == nil {
		acc, _, sid := parseAcceptanceResponse(raw)
		return raw, acc, sid, nil
	}
	if ae, ok := asAPIErr(err); ok && (ae.Status == http.StatusNotFound || ae.Status == http.StatusMethodNotAllowed) {
		draw, derr := client.GetWithRetry(ctx, taskPath(id))
		if derr != nil {
			return nil, nil, "", derr
		}
		t, derr := decodeWbTask(draw)
		if derr != nil {
			return draw, nil, "", nil
		}
		return draw, t.Acceptance, t.displaySessionID(), nil
	}
	return nil, nil, "", err
}
