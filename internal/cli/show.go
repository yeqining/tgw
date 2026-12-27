package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
)

type showOpts struct {
	ID             string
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
	addApprovalFlags(fs)

	if err := fs.Parse(reorderFlags(args, showValueFlags)); err != nil {
		return o, fmt.Errorf("参数错误：%w", err)
	}
	if err := checkApprovalFlags(fs); err != nil {
		return o, err
	}
	if fs.NArg() != 1 {
		return o, fmt.Errorf("请指定一个任务编号：tgw task show <ow-id>")
	}
	if o.Follow && o.WaitAcceptance {
		return o, fmt.Errorf("--follow 与 --wait-acceptance 不能同时使用")
	}
	rawID := fs.Arg(0)
	if o.Tail < 1 || o.Tail > 2000 {
		return o, fmt.Errorf("--tail 必须在 1 到 2000 之间，得到 %d", o.Tail)
	}
	id, err := parseWorkbenchTaskID(rawID)
	if err != nil {
		return o, err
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
		return writeTaskIDError(err, stderr)
	}

	baseURL := ResolveEndpoint(EndpointOpts{FlagURL: o.URL, FlagDataDir: o.DataDir})
	client := NewClient(baseURL)

	if o.Follow || o.WaitAcceptance {
		return followTask(ctx, client, o, stdout, stderr)
	}

	t, raw, err := fetchWorkbenchTask(ctx, client, o.ID, false)
	if err != nil {
		return writeClientError(err, o.ID, stderr)
	}
	if t.Acceptance == nil && (isTerminalState(t.displayState()) || t.displayState() == "waiting_review") {
		tryFillAcceptance(ctx, client, o.ID, t)
	}

	if o.JSON {
		if hint := pendingHintIfAny(t, client.BaseURL); hint != "" {
			fmt.Fprintln(stderr, hint)
		}
		writeJSONLine(stdout, raw)
		return ExitOK
	}
	renderWorkbenchDetail(stdout, client.BaseURL, t, o.Tail, time.Now().UnixMilli())
	if hint := pendingHintIfAny(t, client.BaseURL); hint != "" {
		fmt.Fprintln(stdout, hint)
	}
	return ExitOK
}

// fetchWorkbenchTask 读取 GET /api/workbench/tasks/{taskId}。
func fetchWorkbenchTask(ctx context.Context, client *Client, id string, needAcceptance bool) (*wbTask, []byte, error) {
	raw, err := client.GetWithRetry(ctx, taskPath(id))
	if err != nil {
		return nil, nil, err
	}
	t, err := decodeWbTask(raw)
	if err != nil {
		return nil, nil, err
	}
	if needAcceptance && t.Acceptance == nil {
		tryFillAcceptance(ctx, client, id, t)
	}
	return t, raw, nil
}

// tryFillAcceptance 在任务详情没有验收摘要时补读验收接口（失败忽略，不影响详情展示）。
func tryFillAcceptance(ctx context.Context, client *Client, id string, t *wbTask) {
	raw, err := client.Get(ctx, taskPath(id)+"/acceptance")
	if err != nil {
		return
	}
	acc, _, _ := parseAcceptanceResponse(raw)
	if acc != nil {
		t.Acceptance = acc
	}
}

// renderWorkbenchDetail 按 contracts/cli.md 4.3 节输出任务概况与最近输出，并给出工作台深链。
func renderWorkbenchDetail(w io.Writer, baseURL string, t *wbTask, tailLines int, nowMS int64) {
	fmt.Fprintf(w, "任务 %s  %s\n", t.taskID(), t.displayTitle())
	stateText := stateLabel(t.displayState())
	if reason := failureOrWaitReason(t); reason != "" && (t.displayState() == "failed" || t.displayState() == "waiting_pending" || t.displayState() == "paused") {
		stateText += "（" + reason + "）"
	}
	prioText := priorityLabel(t.displayPriority())
	if t.EffectivePriority != "" && t.EffectivePriority != t.Priority {
		prioText += "（有效：" + priorityLabel(t.EffectivePriority) + "）"
	}
	fmt.Fprintf(w, "状态：%s    优先级：%s    执行器：%s\n", stateText, prioText, t.displayExecutor())
	renderAcceptanceWb(w, t)

	budget := budgetText(t.Budget)
	if budget != "" {
		fmt.Fprintf(w, "轮次：第 %d 轮    预算：%s\n", t.currentRound(), budget)
	} else {
		fmt.Fprintf(w, "轮次：第 %d 轮\n", t.currentRound())
	}
	fmt.Fprintf(w, "工作目录：%s\n", orDash(t.displayCwd()))
	if t.NoSpec {
		fmt.Fprintln(w, "规格文档：无（--no-spec）")
	} else if strings.TrimSpace(t.SpecPath) != "" {
		fmt.Fprintf(w, "规格文档：%s\n", t.SpecPath)
	}

	elapsedLabel, elapsedVal := "已用时", "—"
	if ms, ok := taskElapsedMSWb(t, nowMS); ok {
		elapsedVal = formatDurationMS(ms)
		switch canonicalState(t.displayState()) {
		case "running":
			elapsedLabel = "已运行"
		case "waiting_quota":
			elapsedLabel = "已等待"
		case "yielding", "yielded":
			elapsedLabel = "已让路"
		}
	}
	in, out := t.tokens()
	fmt.Fprintf(w, "%s：%s    token：%s    重试：自动 %d / 手动 %d\n",
		elapsedLabel, elapsedVal, formatTokens(in, out), t.AutoRetryCount, t.ManualRetryCount)

	if t.EventCursor > 0 || t.LastSeq > 0 {
		cursor := t.EventCursor
		if cursor <= 0 {
			cursor = t.LastSeq
		}
		fmt.Fprintf(w, "事件游标：%d\n", cursor)
	}
	if wkey := t.waitReasonKey(); wkey != "" {
		line := "待办：" + waitReasonLabel(wkey)
		if summary := t.pendingSummary(); summary != "" {
			line += "（" + summary + "）"
		}
		fmt.Fprintln(w, line)
	}

	fmt.Fprintf(w, "──────────────────────── agent 输出（最后 %d 行） ────────────────────────\n", tailLines)
	if strings.TrimSpace(t.displayOutput()) == "" {
		fmt.Fprintln(w, "（暂无输出）")
	} else {
		fmt.Fprintln(w, strings.TrimRight(t.displayOutput(), "\r\n"))
	}
	// 工作台深链：任务扩展面板，以及有会话时的会话深链（#/task/<taskId>、#/s/<sessionId>）。
	fmt.Fprintf(w, "查看详情：%s\n", workbenchTaskURL(baseURL, t.taskID()))
	if sid := t.displaySessionID(); sid != "" {
		fmt.Fprintf(w, "会话：%s\n", workbenchSessionURL(baseURL, sid))
	}
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}

func failureOrWaitReason(t *wbTask) string {
	if t == nil {
		return ""
	}
	if strings.TrimSpace(t.FailureReason) != "" {
		return strings.TrimSpace(t.FailureReason)
	}
	if strings.TrimSpace(t.LastError) != "" {
		return strings.TrimSpace(t.LastError)
	}
	if strings.TrimSpace(t.WaitReason) != "" {
		return waitReasonLabel(t.WaitReason)
	}
	if k := t.pendingKind(); k != "" {
		return waitReasonLabel(k)
	}
	return ""
}

// waitReasonLabel 是等待/待办细因的中文名。
func waitReasonLabel(r string) string {
	switch strings.ToLower(strings.TrimSpace(r)) {
	case "approval", "approve", "permission":
		return "待批准"
	case "question", "answer":
		return "待回答"
	case "budget":
		return "待追加预算"
	case "reconcile", "reconciliation":
		return "待核对"
	case "safety":
		return "安全检查"
	case "review", "acceptance":
		return "待验收"
	case "dependency", "dep", "waiting_dep":
		return "等待前置"
	case "quota", "waiting_quota":
		return "等待额度"
	case "pending", "waiting_pending":
		return "待人工处理"
	}
	if strings.TrimSpace(r) == "" {
		return "待人工处理"
	}
	return r
}

// pendingHintText 生成待办提示与工作台深链（有会话用会话深链，否则用任务扩展面板深链）。
func pendingHintText(t *wbTask, baseURL string) string {
	reason := waitReasonLabel(t.waitReasonKey())
	line := "需要人工处理：" + reason
	if summary := t.pendingSummary(); summary != "" {
		line += "（" + summary + "）"
	}
	return fmt.Sprintf("%s\n请在工作台处理：%s", line, workbenchLink(baseURL, t))
}

// pendingHintIfAny 在任务需要人工处理时返回提示；否则为空。
func pendingHintIfAny(t *wbTask, baseURL string) string {
	if t == nil {
		return ""
	}
	state := canonicalState(t.displayState())
	if len(t.Pending) == 0 && t.WaitReason == "" && state != "waiting_pending" && state != "waiting_review" && state != "waiting_dep" {
		return ""
	}
	if isTerminalState(state) {
		return ""
	}
	if state == "waiting_review" {
		return fmt.Sprintf("待验收确认\n请在工作台确认：%s", workbenchLink(baseURL, t))
	}
	if state == "waiting_dep" {
		deps := "等待前置任务通过"
		if d := t.displayDeps(); len(d) > 0 {
			deps += "（" + strings.Join(d, "、") + "）"
		}
		return fmt.Sprintf("需要人工处理：%s\n请在工作台处理：%s", deps, workbenchLink(baseURL, t))
	}
	return pendingHintText(t, baseURL)
}

// latestWbTransitionReason 从事件里找进入该状态的原因。
func latestWbTransitionReason(t *wbTask, state string) string {
	for i := len(t.Events) - 1; i >= 0; i-- {
		ev := t.Events[i]
		to := ev.ToState
		if to == "" {
			to = ev.State
		}
		if to == state && ev.Reason != "" {
			return ev.Reason
		}
	}
	if t.FailureReason != "" {
		return t.FailureReason
	}
	if t.WaitReason != "" {
		return waitReasonLabel(t.WaitReason)
	}
	return ""
}

const showUsage = `用法：tgw task show <ow-id> [选项]

选项：
  --tail <N>         显示最近 N 行输出（默认 40，上限 2000）
  --follow           持续跟随，直到任务到达终态（Ctrl+C 断开但不取消任务）
  --wait-acceptance  等待验收，仅验收通过返回 0。不能与 --follow 同用
  --json             以 JSON 输出
  --url <URL>        指定 TGW 地址
  --data-dir <DIR>   指定数据目录

旧数字编号与 /tasks/<id> 链接已退役：命令行直接拒绝（退出码 4），不访问旧接口。
`
