package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
)

type showOpts struct {
	ID             int64
	Tail           int
	Follow         bool
	WaitAcceptance bool
	JSON           bool
	URL            string
	DataDir        string
}

var showValueFlags = map[string]bool{
	"tail":     true,
	"url":      true,
	"data-dir": true,
}

func parseShowArgs(args []string) (showOpts, error) {
	var o showOpts
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.IntVar(&o.Tail, "tail", 40, "显示最近 N 行输出（1 到 2000）")
	fs.BoolVar(&o.Follow, "follow", false, "持续跟随直到任务到达终态")
	fs.BoolVar(&o.WaitAcceptance, "wait-acceptance", false, "等待任务验收")
	fs.BoolVar(&o.JSON, "json", false, "以 JSON 输出")
	fs.StringVar(&o.URL, "url", "", "TGW 地址")
	fs.StringVar(&o.DataDir, "data-dir", "", "数据目录")

	if err := fs.Parse(reorderFlags(args, showValueFlags)); err != nil {
		return o, fmt.Errorf("参数错误：%w", err)
	}
	if fs.NArg() != 1 {
		return o, fmt.Errorf("请指定一个任务编号：tgw task show <id>")
	}
	if o.Follow && o.WaitAcceptance {
		return o, fmt.Errorf("--follow 与 --wait-acceptance 不能同时使用")
	}
	rawID := fs.Arg(0)
	if o.Tail < 1 || o.Tail > 2000 {
		return o, fmt.Errorf("--tail 必须在 1 到 2000 之间，得到 %d", o.Tail)
	}
	id, ok := parseTaskID(rawID, io.Discard)
	if !ok {
		return o, fmt.Errorf("无效的任务编号「%s」：请提供正整数编号", rawID)
	}
	o.ID = id
	return o, nil
}

func runShow(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	for _, a := range args {
		if a == "-h" || a == "--help" {
			fmt.Fprint(stdout, showUsage)
			return ExitOK
		}
	}
	o, err := parseShowArgs(args)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return ExitUsage
	}

	baseURL := ResolveEndpoint(EndpointOpts{FlagURL: o.URL, FlagDataDir: o.DataDir})
	client := NewClient(baseURL)

	if o.Follow || o.WaitAcceptance {
		return followTask(ctx, client, o, stdout, stderr)
	}

	raw, err := client.Get(ctx, fmt.Sprintf("/api/tasks/%d?tailLines=%d", o.ID, o.Tail))
	if err != nil {
		return writeClientError(err, o.ID, stderr)
	}
	if o.JSON {
		var d taskDetail
		if json.Unmarshal(raw, &d) == nil && d.Execution != nil && d.Execution.WaitReason != "" {
			fmt.Fprintln(stderr, pendingHintText(&d, client.BaseURL))
		}
		writeJSONLine(stdout, raw)
		return ExitOK
	}
	var d taskDetail
	if err := json.Unmarshal(raw, &d); err != nil {
		fmt.Fprintf(stderr, "解析任务详情失败：%v\n", err)
		return ExitTaskFailed
	}
	renderTaskDetail(stdout, &d, o.Tail, time.Now().UnixMilli())
	if d.Execution != nil && d.Execution.WaitReason != "" {
		fmt.Fprintln(stdout, pendingHintText(&d, client.BaseURL))
	}
	return ExitOK
}

// renderTaskDetail 按 contracts/cli.md 4.3 节输出任务概况与最近输出。
func renderTaskDetail(w io.Writer, d *taskDetail, tailLines int, nowMS int64) {
	fmt.Fprintf(w, "任务 #%d  %s\n", d.ID, d.Title)
	stateText := stateLabel(d.State)
	if d.State == "running" && d.CurrentRun != nil && d.CurrentRun.IsAutoRetry {
		stateText += "（自动重试第 1 次之后）"
	} else if d.FailureReason != nil && *d.FailureReason != "" && d.State == "failed" {
		stateText += "（" + *d.FailureReason + "）"
	}
	prioText := priorityLabel(d.Priority)
	if d.Effective != "" && d.Effective != d.Priority {
		prioText += "（有效：" + priorityLabel(d.Effective) + "）"
	}
	fmt.Fprintf(w, "状态：%s    优先级：%s    agent：%s\n", stateText, prioText, agentDisplayName(&d.taskItem))
	renderAcceptance(w, &d.taskItem)
	fmt.Fprintf(w, "工作目录：%s\n", d.Cwd)
	if d.NoSpec {
		fmt.Fprintln(w, "规格文档：无（--no-spec）")
	} else if d.SpecPath != nil && *d.SpecPath != "" {
		specLine := *d.SpecPath
		if d.SpecModifiedAt != nil {
			specLine += fmt.Sprintf("（执行期间于 %s 被修改）", formatDateTimeMS(*d.SpecModifiedAt))
		}
		fmt.Fprintf(w, "规格文档：%s\n", specLine)
	}

	elapsedLabel, elapsedVal := "已用时", "—"
	if ms, ok := taskElapsedMS(&d.taskItem, nowMS); ok {
		elapsedVal = formatDurationMS(ms)
		switch d.State {
		case "running":
			elapsedLabel = "已运行"
		case "waiting_quota":
			elapsedLabel = "已等待"
		case "yielding":
			elapsedLabel = "已让路"
		}
	}
	fmt.Fprintf(w, "%s：%s    token：%s    重试：自动 %d / 手动 %d\n",
		elapsedLabel, elapsedVal, formatTokens(d.InputTokens, d.OutputTokens), d.AutoRetryCount, d.ManualRetryCount)

	nextRetry := "—"
	if d.NextRetryAt != nil && *d.NextRetryAt > 0 {
		nextRetry = formatDateTimeMS(*d.NextRetryAt)
	}
	yieldTo := "—"
	if d.YieldingTo != nil {
		yieldTo = fmt.Sprintf("任务 #%d", *d.YieldingTo)
	}
	fmt.Fprintf(w, "下次重试：%s    在给谁让路：%s\n", nextRetry, yieldTo)

	fmt.Fprintf(w, "──────────────────────── agent 输出（最后 %d 行） ────────────────────────\n", tailLines)
	if strings.TrimSpace(d.OutputTail) == "" {
		fmt.Fprintln(w, "（暂无输出）")
	} else {
		fmt.Fprintln(w, strings.TrimRight(d.OutputTail, "\r\n"))
	}
}

const showUsage = `用法：tgw task show <id> [选项]

选项：
  --tail <N>         显示最近 N 行输出（默认 40，上限 2000）
  --follow           持续跟随，直到任务到达终态（Ctrl+C 断开但不取消任务）
  --wait-acceptance  等待验收，仅验收通过返回 0。不能与 --follow 同用
  --json             以 JSON 输出
  --url <URL>        指定 TGW 地址
  --data-dir <DIR>   指定数据目录
`
