package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type listOpts struct {
	States      stringSliceFlag
	Priorities  stringSliceFlag
	Agents      stringSliceFlag
	Cwd         string
	Project     string
	All         bool
	NeedsAction bool
	After       string
	JSON        bool
	URL         string
	DataDir     string
}

var listValueFlags = map[string]bool{
	"state":    true,
	"priority": true,
	"agent":    true,
	"cwd":      true,
	"project":  true,
	"after":    true,
	"url":      true,
	"data-dir": true,
}

func parseListArgs(args []string) (listOpts, error) {
	var o listOpts
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Var(&o.States, "state", "按状态筛选（可重复）")
	fs.Var(&o.Priorities, "priority", "按优先级筛选（可重复）")
	fs.Var(&o.Agents, "agent", "（已退役）v0.5 不再按本机 agent 筛选")
	fs.StringVar(&o.Cwd, "cwd", "", "按工作目录筛选")
	fs.StringVar(&o.Project, "project", "", "按项目筛选（名称、UUID 或编号）")
	fs.BoolVar(&o.All, "all", false, "包含终态任务")
	fs.BoolVar(&o.NeedsAction, "needs-action", false, "只列需要人工处理的任务")
	fs.StringVar(&o.After, "after", "", "分页游标")
	fs.BoolVar(&o.JSON, "json", false, "以 JSON 输出")
	fs.StringVar(&o.URL, "url", "", "TGW 地址")
	fs.StringVar(&o.DataDir, "data-dir", "", "数据目录")
	addApprovalFlags(fs)

	if err := fs.Parse(reorderFlags(args, listValueFlags)); err != nil {
		return o, fmt.Errorf("参数错误：%w", err)
	}
	if err := checkApprovalFlags(fs); err != nil {
		return o, err
	}
	if fs.NArg() > 0 {
		return o, fmt.Errorf("list 不接受多余的位置参数：%s", strings.Join(fs.Args(), " "))
	}
	if len(o.Agents) > 0 {
		return o, fmt.Errorf("v0.5 不再按本机 agent 筛选（--agent 已退役）：执行由 OpenWorker 统一负责")
	}
	for _, st := range o.States {
		cs := canonicalState(st)
		if _, ok := stateLabels[cs]; !ok {
			return o, fmt.Errorf("无效的状态「%s」", st)
		}
	}
	for _, p := range o.Priorities {
		if _, ok := priorityLabels[p]; !ok {
			return o, fmt.Errorf("无效的优先级「%s」：只能是 high、medium 或 low", p)
		}
	}
	o.Project = strings.TrimSpace(o.Project)
	o.After = strings.TrimSpace(o.After)
	return o, nil
}

func runList(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	for _, a := range args {
		if a == "-h" || a == "--help" {
			fmt.Fprint(stdout, listUsage)
			return ExitOK
		}
	}
	o, err := parseListArgs(args)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return ExitUsage
	}

	baseURL := ResolveEndpoint(EndpointOpts{FlagURL: o.URL, FlagDataDir: o.DataDir})
	client := NewClient(baseURL)

	q := url.Values{}
	q.Set("pageSize", "200")
	if len(o.States) == 1 {
		q.Set("state", canonicalState(o.States[0]))
	} else if len(o.States) > 1 {
		for _, st := range o.States {
			q.Add("state", canonicalState(st))
		}
	}
	if len(o.Priorities) > 0 {
		for _, p := range o.Priorities {
			q.Add("priority", p)
		}
	}
	if o.All {
		q.Set("includeFinished", "true")
	}
	if o.NeedsAction {
		q.Set("needsAction", "1")
	}
	if o.After != "" {
		q.Set("after", o.After)
	}
	if strings.TrimSpace(o.Project) != "" {
		pid, err := client.ResolveProjectID(ctx, o.Project)
		if err != nil {
			fmt.Fprintln(stderr, err.Error())
			return ExitUsage
		}
		q.Set("projectId", strconv.FormatInt(pid, 10))
	}
	if strings.TrimSpace(o.Cwd) != "" {
		cwd := o.Cwd
		if abs, err := filepath.Abs(cwd); err == nil {
			cwd = abs
		}
		q.Set("cwd", cwd)
	}

	// 分页：响应里带下一页游标时继续取，最多 20 页。
	var items []wbTask
	var firstRaw []byte
	var raws [][]byte
	seenCursors := map[string]bool{}
	for page := 0; page < 20; page++ {
		raw, err := client.GetWithRetry(ctx, "/api/workbench/tasks?"+q.Encode())
		if err != nil {
			return writeClientError(err, "", stderr)
		}
		if firstRaw == nil {
			firstRaw = raw
		}
		raws = append(raws, raw)
		pageItems, next, err := parseTaskList(raw)
		if err != nil {
			fmt.Fprintln(stderr, err.Error())
			return ExitTaskFailed
		}
		items = append(items, pageItems...)
		if next == "" || next == q.Get("after") || seenCursors[next] {
			break
		}
		seenCursors[next] = true
		q.Set("after", next)
	}

	items = filterWbTasks(items, o)

	if o.JSON {
		if len(raws) == 1 {
			writeJSONLine(stdout, firstRaw)
		} else {
			combined, _ := json.Marshal(map[string]any{"items": items})
			writeJSONLine(stdout, combined)
		}
		return ExitOK
	}
	if len(items) == 0 {
		fmt.Fprintln(stdout, "没有任务。")
		return ExitOK
	}
	renderWorkbenchTable(stdout, items, time.Now().UnixMilli())
	return ExitOK
}

// filterWbTasks 在客户端再做一次筛选，兼容服务端只接受单个 state 或未实现某些筛选的情况。
func filterWbTasks(items []wbTask, o listOpts) []wbTask {
	wantStates := map[string]bool{}
	for _, st := range o.States {
		wantStates[canonicalState(st)] = true
	}
	wantPrios := map[string]bool{}
	for _, p := range o.Priorities {
		wantPrios[strings.ToLower(p)] = true
	}
	wantCwd := cleanPath(o.Cwd)
	out := make([]wbTask, 0, len(items))
	for i := range items {
		t := &items[i]
		st := canonicalState(t.displayState())
		if len(wantStates) > 0 {
			if st != "" && !wantStates[st] {
				continue
			}
		} else if !o.All {
			// contracts/cli.md 4.2：默认只列非终态任务
			if isTerminalState(st) {
				continue
			}
		}
		if len(wantPrios) > 0 && t.displayPriority() != "" && !wantPrios[strings.ToLower(t.displayPriority())] {
			continue
		}
		if wantCwd != "" && t.displayCwd() != "" && cleanPath(t.displayCwd()) != wantCwd {
			continue
		}
		out = append(out, *t)
	}
	return out
}

// renderWorkbenchTable 按 contracts/cli.md 4.2 节打印固定宽度 UTF-8 表格（任务号为 ow-… 字符串）。
func renderWorkbenchTable(w io.Writer, items []wbTask, nowMS int64) {
	idWidth := 4
	for i := range items {
		if n := displayWidth(items[i].taskID()); n > idWidth {
			idWidth = n
		}
	}
	idWidth += 2
	fmt.Fprintf(w, "%s  %s  %s  %s  %s  %s  %s  %s  %s\n",
		padRight("ID", idWidth),
		padRight("状态", 8),
		padRight("验收", 10),
		padRight("优先级", 6),
		padRight("agent", 12),
		padRight("标题", 30),
		padRight("已用时", 8),
		padRight("token", 7),
		"重试",
	)
	for i := range items {
		t := &items[i]
		elapsed := ""
		if ms, ok := taskElapsedMSWb(t, nowMS); ok {
			elapsed = formatDurationMS(ms)
		}
		prio := priorityLabel(t.displayPriority())
		if t.EffectivePriority != "" && t.EffectivePriority != t.Priority {
			prio = fmt.Sprintf("%s↑", prio)
		}
		in, out := t.tokens()
		fmt.Fprintf(w, "%s  %s  %s  %s  %s  %s  %s  %s  %d/%d\n",
			padRight(t.taskID(), idWidth),
			padRight(stateLabel(t.displayState()), 8),
			padRight(acceptanceLabelWb(t), 10),
			padRight(prio, 6),
			padRight(t.displayExecutor(), 12),
			padRight(t.displayTitle(), 30),
			padRight(elapsed, 8),
			padRight(formatTokens(in, out), 7),
			t.AutoRetryCount, t.ManualRetryCount,
		)
	}
}

const listUsage = `用法：tgw task list [选项]

列出工作台的 v0.5 任务（GET /api/workbench/tasks；旧数字编号任务不显示也不查询）。

选项：
  --state <ST>       按状态筛选（可重复）：queued、running、waiting_quota、yielded、paused、
                     waiting_dep、waiting_pending、waiting_review、done、failed、cancelled
  --priority <P>     按优先级筛选（high | medium | low，可重复）
  --project <NAME>   按项目筛选（名称、UUID 或编号）
  --cwd <DIR>        按工作目录筛选
  --all              包含已完成、失败、已取消的终态任务
  --needs-action     只列需要人工处理的任务（批准、回答、核对、验收、预算不足、依赖阻塞）
  --after <CURSOR>   分页游标
  --json             以 JSON 输出
  --url <URL>        指定 TGW 地址
  --data-dir <DIR>   指定数据目录
`
