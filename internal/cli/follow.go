package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// followTask 默认跟随到执行终态，--wait-acceptance 再等验收决定：
//   - 订阅 GET /api/stream，收到 tasks.changed 且含本任务时重新拉取详情；
//   - 追加打印新出现的输出行，并在状态变化时打印 `[HH:MM:SS] 状态：A → B（原因）`；
//   - 到达终态后按结果码退出：done → 0，failed / cancelled → 1；
//   - ctx 被取消（Ctrl+C）时立即断开跟随、返回退出码 130，不向服务端发取消请求。
func followTask(ctx context.Context, client *Client, o showOpts, stdout, stderr io.Writer) int {
	id, jsonMode := o.ID, o.JSON
	fetch := func() (*taskDetail, []byte, error) {
		raw, err := client.Get(ctx, fmt.Sprintf("/api/tasks/%d?tailLines=2000", id))
		if err != nil {
			return nil, nil, err
		}
		var d taskDetail
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, nil, fmt.Errorf("解析任务详情失败：%w", err)
		}
		return &d, raw, nil
	}

	cur, raw, err := fetch()
	if err != nil {
		return writeClientError(err, id, stderr)
	}

	var lastState = cur.State
	var lastRunID = latestRunID(cur)
	var printedLines = splitLines(cur.OutputTail)
	if !jsonMode {
		renderTaskDetail(stdout, cur, o.Tail, time.Now().UnixMilli())
	}
	// 每次进入待确认时给出直达看板的链接。JSON 模式只向标准输出发送最终详情。
	var reviewShown bool
	// 首次进入待办、等待原因改变或离开后再进入各提示一次（T510 契约第 6 节）；同一等待期间刷新、重连不重复。
	var lastWaitReason string
	// --json 的提示只写 stderr，stdout 只输出原约定的单个结果对象。
	hintW := stdout
	if jsonMode {
		hintW = stderr
	}
	evaluate := func(d *taskDetail, raw []byte) (bool, int) {
		wait := ""
		if d.Execution != nil {
			wait = d.Execution.WaitReason
		}
		if wait != "" && wait != lastWaitReason {
			fmt.Fprintln(hintW, pendingHintText(d, client.BaseURL))
		}
		lastWaitReason = wait
		reviewing := d.Acceptance != nil && d.Acceptance.Status == "reviewing"
		if reviewing && !reviewShown && !jsonMode {
			fmt.Fprintf(stdout, "请在看板确认：%s/tasks/%d\n", client.BaseURL, id)
		}
		reviewShown = reviewing
		done, code := followResult(&d.taskItem, o.WaitAcceptance)
		if done && jsonMode {
			writeJSONLine(stdout, raw)
		}
		return done, code
	}
	if done, code := evaluate(cur, raw); done {
		return code
	}

	// 启动 SSE 订阅协程，把包含本任务的推送转为信号；同时有 2 秒兜底定时器防止极短窗口漏事件
	changed := make(chan struct{}, 4)
	streamErr := make(chan error, 1)
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()

	go watchTaskStream(streamCtx, client, id, changed, streamErr)

	fallback := time.NewTicker(2 * time.Second)
	defer fallback.Stop()

	refresh := func() (done bool, exitCode int) {
		d, rawNext, err := fetch()
		if err != nil {
			return true, writeClientError(err, id, stderr)
		}
		runID := latestRunID(d)
		newLines := splitLines(d.OutputTail)
		if !jsonMode {
			if runID != lastRunID {
				// 进入了新一次执行（重试/续接）：打印这次执行的全部输出
				for _, line := range newLines {
					fmt.Fprintln(stdout, line)
				}
			} else {
				for _, line := range diffNewLines(printedLines, newLines) {
					fmt.Fprintln(stdout, line)
				}
			}
			if d.State != lastState {
				reason := latestTransitionReason(d, d.State)
				ts := formatClockMS(d.StateSince)
				if reason != "" {
					fmt.Fprintf(stdout, "[%s] 状态：%s → %s（%s）\n", ts, stateLabel(lastState), stateLabel(d.State), reason)
				} else {
					fmt.Fprintf(stdout, "[%s] 状态：%s → %s\n", ts, stateLabel(lastState), stateLabel(d.State))
				}
			}
			if acceptanceLabel(&cur.taskItem) != acceptanceLabel(&d.taskItem) || !slices.Equal(cur.BlockedBy, d.BlockedBy) {
				renderAcceptance(stdout, &d.taskItem)
			}
		}
		cur = d
		lastState = d.State
		lastRunID = runID
		printedLines = newLines

		return evaluate(d, rawNext)
	}

	for {
		select {
		case <-ctx.Done():
			if !jsonMode {
				fmt.Fprintf(stderr, "\n已断开跟随（任务 #%d 仍在后台运行，未被取消）。\n", id)
			}
			return ExitInterrupted
		case err := <-streamErr:
			// SSE 断开且无法重连时，先做最后一次拉取看任务是否恰好已结束，否则按连接失败退出
			if done, code := refresh(); done {
				return code
			}
			return writeClientError(err, id, stderr)
		case <-changed:
			if done, code := refresh(); done {
				return code
			}
		case <-fallback.C:
			if done, code := refresh(); done {
				return code
			}
		}
	}
}

func followResult(t *taskItem, waitAcceptance bool) (bool, int) {
	if t.State == "failed" || t.State == "cancelled" {
		return true, ExitTaskFailed
	}
	// 等待人工处理时挂起不退出：不读 stdin 代答，也不发送决定（T510 契约第 6 节）。
	if waitAcceptance && t.Execution != nil && t.Execution.WaitReason != "" {
		return false, ExitOK
	}
	if !waitAcceptance {
		return isTerminalState(t.State), ExitOK
	}
	if t.Acceptance == nil {
		return true, ExitTaskFailed
	}
	switch t.Acceptance.Status {
	case "passed":
		if t.State == "done" {
			return true, ExitOK
		}
	case "pending", "checking", "reviewing":
		return false, ExitOK
	}
	return true, ExitTaskFailed
}

// watchTaskStream 订阅 /api/stream，每收到含 taskID 的 tasks.changed 就发信号到 changed。
// 遇到瞬时断连时短暂重连；ctx 取消则直接退出，彻底连不上时把错误送到 errCh。
func watchTaskStream(ctx context.Context, client *Client, taskID int64, changed chan<- struct{}, errCh chan<- error) {
	consecutiveFails := 0
	for {
		if ctx.Err() != nil {
			return
		}
		resp, err := client.OpenStream(ctx)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				return
			}
			consecutiveFails++
			if consecutiveFails >= 3 {
				errCh <- err
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
			continue
		}
		consecutiveFails = 0
		readSSEEvents(resp.Body, func(name, data string) {
			if name != "tasks.changed" {
				return
			}
			if ssePayloadHasTask(data, taskID) {
				select {
				case changed <- struct{}{}:
				default:
				}
			}
		})
		resp.Body.Close()
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// readSSEEvents 逐事件读取 SSE 流，空行作为一个事件的边界。
func readSSEEvents(r io.Reader, onEvent func(name, data string)) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	var name string
	var data []string
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if name != "" || len(data) > 0 {
				onEvent(name, strings.Join(data, "\n"))
				name = ""
				data = data[:0]
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if v, ok := strings.CutPrefix(line, "event:"); ok {
			name = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimSpace(v))
		}
	}
}

func ssePayloadHasTask(data string, taskID int64) bool {
	var payload struct {
		TaskIDs []int64 `json:"taskIds"`
	}
	if err := json.Unmarshal([]byte(data), &payload); err != nil {
		return false
	}
	return slices.Contains(payload.TaskIDs, taskID)
}

func latestRunID(d *taskDetail) string {
	if len(d.Runs) == 0 {
		return ""
	}
	return d.Runs[len(d.Runs)-1].RunID
}

// waitReasonLabel 是受管执行等待细因的中文名（T510 契约第 6 节）。
func waitReasonLabel(r string) string {
	switch r {
	case "approval":
		return "待批准"
	case "question":
		return "待回答"
	case "budget":
		return "待追加预算"
	case "reconcile":
		return "待核对"
	case "safety":
		return "安全检查"
	}
	return r
}

// pendingHintText 是遇到待办时打印的中文细因与看板链接（链接不带 #、会话凭证或查询正文）。
func pendingHintText(d *taskDetail, baseURL string) string {
	reason := ""
	summary := ""
	if d.Execution != nil {
		reason = d.Execution.WaitReason
		if len(d.Execution.Pending) > 0 {
			summary = d.Execution.Pending[0].Summary
		}
	}
	line := "需要人工处理：" + waitReasonLabel(reason)
	if summary != "" {
		line += "（" + summary + "）"
	}
	return fmt.Sprintf("%s\n请在看板处理：%s/tasks/%d", line, strings.TrimRight(baseURL, "/"), d.ID)
}

func latestTransitionReason(d *taskDetail, state string) string {
	for i := len(d.Events) - 1; i >= 0; i-- {
		if d.Events[i].ToState == state && d.Events[i].Reason != "" {
			return d.Events[i].Reason
		}
	}
	return ""
}

func splitLines(s string) []string {
	trimmed := strings.TrimRight(s, "\r\n")
	if trimmed == "" {
		return nil
	}
	lines := strings.Split(trimmed, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, "\r")
	}
	return lines
}

// diffNewLines 计算从 prev 到 cur 新追加的行，兼容环形缓冲满后头部滑出的场景。
func diffNewLines(prev, cur []string) []string {
	if len(cur) == 0 {
		return nil
	}
	if len(prev) == 0 {
		return cur
	}
	// 最常见：没有滑出，prev 是 cur 的前缀
	if len(cur) >= len(prev) && slices.Equal(prev, cur[:len(prev)]) {
		return cur[len(prev):]
	}
	// 环形缓冲溢出滑出：找最大重叠 k 使 prev 末 k 行 == cur 前 k 行
	maxK := min(len(prev), len(cur))
	for k := maxK; k > 0; k-- {
		if slices.Equal(prev[len(prev)-k:], cur[:k]) {
			return cur[k:]
		}
	}
	return cur
}
