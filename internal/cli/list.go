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
	States     stringSliceFlag
	Priorities stringSliceFlag
	Agents     stringSliceFlag
	Cwd        string
	All        bool
	JSON       bool
	URL        string
	DataDir    string
}

var listValueFlags = map[string]bool{
	"state":    true,
	"priority": true,
	"agent":    true,
	"cwd":      true,
	"url":      true,
	"data-dir": true,
}

var nonTerminalStates = []string{"queued", "running", "waiting_quota", "yielding", "paused"}

func parseListArgs(args []string) (listOpts, error) {
	var o listOpts
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Var(&o.States, "state", "按状态筛选（可重复）")
	fs.Var(&o.Priorities, "priority", "按优先级筛选（可重复）")
	fs.Var(&o.Agents, "agent", "按 agent 筛选（可重复）")
	fs.StringVar(&o.Cwd, "cwd", "", "按工作目录筛选")
	fs.BoolVar(&o.All, "all", false, "包含终态任务")
	fs.BoolVar(&o.JSON, "json", false, "以 JSON 输出")
	fs.StringVar(&o.URL, "url", "", "TGW 地址")
	fs.StringVar(&o.DataDir, "data-dir", "", "数据目录")

	if err := fs.Parse(reorderFlags(args, listValueFlags)); err != nil {
		return o, fmt.Errorf("参数错误：%w", err)
	}
	if fs.NArg() > 0 {
		return o, fmt.Errorf("list 不接受多余的位置参数：%s", strings.Join(fs.Args(), " "))
	}
	for _, st := range o.States {
		if _, ok := stateLabels[st]; !ok {
			return o, fmt.Errorf("无效的状态「%s」", st)
		}
	}
	for _, p := range o.Priorities {
		if _, ok := priorityLabels[p]; !ok {
			return o, fmt.Errorf("无效的优先级「%s」：只能是 high、medium 或 low", p)
		}
	}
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
	if len(o.States) > 0 {
		for _, st := range o.States {
			q.Add("state", st)
		}
	} else if o.All {
		q.Set("includeFinished", "true")
	} else {
		// contracts/cli.md 4.2：默认只列非终态任务
		for _, st := range nonTerminalStates {
			q.Add("state", st)
		}
	}
	for _, p := range o.Priorities {
		q.Add("priority", p)
	}
	for _, a := range o.Agents {
		aid, err := client.ResolveAgentID(ctx, a)
		if err != nil {
			return writeClientError(err, 0, stderr)
		}
		q.Add("agentId", strconv.FormatInt(aid, 10))
	}
	if strings.TrimSpace(o.Cwd) != "" {
		cwd := o.Cwd
		if abs, err := filepath.Abs(cwd); err == nil {
			cwd = abs
		}
		q.Set("cwd", cwd)
	}

	raw, err := client.Get(ctx, "/api/tasks?"+q.Encode())
	if err != nil {
		return writeClientError(err, 0, stderr)
	}
	if o.JSON {
		writeJSONLine(stdout, raw)
		return ExitOK
	}

	var page struct {
		Items []taskItem `json:"items"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		fmt.Fprintf(stderr, "解析任务列表失败：%v\n", err)
		return ExitTaskFailed
	}
	if len(page.Items) == 0 {
		fmt.Fprintln(stdout, "没有任务。")
		return ExitOK
	}

	nowMS := time.Now().UnixMilli()
	renderTaskTable(stdout, page.Items, nowMS)
	return ExitOK
}

// renderTaskTable 按 contracts/cli.md 4.2 节打印固定宽度 UTF-8 表格。
func renderTaskTable(w io.Writer, items []taskItem, nowMS int64) {
	fmt.Fprintf(w, "%s  %s  %s  %s  %s  %s  %s  %s  %s\n",
		padRight("ID", 4),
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
		if ms, ok := taskElapsedMS(t, nowMS); ok {
			elapsed = formatDurationMS(ms)
		}
		prio := priorityLabel(t.Priority)
		if t.Effective != "" && t.Effective != t.Priority {
			prio = fmt.Sprintf("%s↑", prio)
		}
		fmt.Fprintf(w, "%s  %s  %s  %s  %s  %s  %s  %s  %d/%d\n",
			padRight(strconv.FormatInt(t.ID, 10), 4),
			padRight(stateLabel(t.State), 8),
			padRight(acceptanceLabel(t), 10),
			padRight(prio, 6),
			padRight(agentDisplayName(t), 12),
			padRight(t.Title, 30),
			padRight(elapsed, 8),
			padRight(formatTokens(t.InputTokens, t.OutputTokens), 7),
			t.AutoRetryCount, t.ManualRetryCount,
		)
	}
}

const listUsage = `用法：tgw task list [选项]

选项：
  --state <ST>       按状态筛选（可重复）
  --priority <P>     按优先级筛选（high | medium | low，可重复）
  --agent <NAME>     按 agent 筛选（可重复）
  --cwd <DIR>        按工作目录筛选
  --all              包含已完成、失败、已取消的终态任务
  --json             以 JSON 输出
  --url <URL>        指定 TGW 地址
  --data-dir <DIR>   指定数据目录
`
