package cli

// v0.5（008 T724、T742）：跟随工作台任务。
// 旧 SSE /api/stream 属于网关事件，工作台任务改用轮询 GET /api/workbench/tasks/{taskId}
// （契约要求状态变化 5 秒内可见）。命令行只读，不发送任何决定或批准。

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// followPollInterval 是跟随时的轮询间隔；测试里可以调小。
var followPollInterval = time.Second

// followTask 默认跟随到执行终态，--wait-acceptance 再等验收决定：
//   - 轮询 GET /api/workbench/tasks/{taskId}；
//   - 追加打印新出现的输出行，状态变化时打印 `[HH:MM:SS] 状态：A → B（原因）`；
//   - 进入待办/待验收时打印中文细因与工作台深链，由使用者本人在工作台处理（不代批准）；
//   - 到达终态后按结果码退出：done → 0，failed / cancelled → 1；
//   - ctx 被取消（Ctrl+C）时立即断开跟随、返回退出码 130，不向服务端发取消请求。
func followTask(ctx context.Context, client *Client, o showOpts, stdout, stderr io.Writer) int {
	id, jsonMode := o.ID, o.JSON
	hintW := stdout
	if jsonMode {
		hintW = stderr
	}
	fetch := func() (*wbTask, []byte, error) {
		return fetchWorkbenchTask(ctx, client, id, o.WaitAcceptance)
	}

	cur, raw, err := fetch()
	if err != nil {
		return writeClientError(err, id, stderr)
	}

	lastState := canonicalState(cur.displayState())
	printedLines := splitLines(cur.displayOutput())
	var lastWaitKey string
	reviewShown := false

	if !jsonMode {
		renderWorkbenchDetail(stdout, client.BaseURL, cur, o.Tail, time.Now().UnixMilli())
	}

	evaluate := func(t *wbTask, raw []byte) (bool, int) {
		state := canonicalState(t.displayState())
		// 待办提示：首次进入、细因改变或离开后再进入各提示一次；不代答、不自动批准。
		waitKey := t.waitReasonKey()
		if state == "waiting_review" {
			waitKey = "review"
		}
		if waitKey != "" && waitKey != lastWaitKey {
			if waitKey == "review" {
				fmt.Fprintf(hintW, "待验收确认\n请在工作台确认：%s\n", workbenchLink(client.BaseURL, t))
				reviewShown = true
			} else {
				fmt.Fprintln(hintW, pendingHintForState(t, client.BaseURL))
			}
		}
		lastWaitKey = waitKey

		reviewing := t.acceptanceStatus() == "reviewing"
		if reviewing && !reviewShown {
			fmt.Fprintf(hintW, "请在工作台确认：%s\n", workbenchLink(client.BaseURL, t))
		}
		reviewShown = reviewing

		done, code := followResultWb(t, o.WaitAcceptance)
		if done && jsonMode {
			writeJSONLine(stdout, raw)
		}
		return done, code
	}

	if done, code := evaluate(cur, raw); done {
		return code
	}

	ticker := time.NewTicker(followPollInterval)
	defer ticker.Stop()
	consecutiveFails := 0

	for {
		select {
		case <-ctx.Done():
			if !jsonMode {
				fmt.Fprintf(stderr, "\n已断开跟随（任务 %s 仍在后台运行，未被取消）。\n", id)
			}
			return ExitInterrupted
		case <-ticker.C:
			next, rawNext, err := fetch()
			if err != nil {
				if ctx.Err() != nil || errors.Is(err, context.Canceled) {
					continue
				}
				if _, isConnect := isConnectErr(err); isConnect && consecutiveFails < 2 {
					consecutiveFails++
					continue
				}
				return writeClientError(err, id, stderr)
			}
			consecutiveFails = 0

			prev := cur
			newLines := splitLines(next.displayOutput())
			if !jsonMode {
				if next.taskID() != prev.taskID() {
					for _, line := range newLines {
						fmt.Fprintln(stdout, line)
					}
				} else {
					for _, line := range diffNewLines(printedLines, newLines) {
						fmt.Fprintln(stdout, line)
					}
				}
				if canonicalState(next.displayState()) != lastState {
					reason := latestWbTransitionReason(next, next.displayState())
					ts := formatClockMS(next.firstTimeMS())
					if reason != "" {
						fmt.Fprintf(stdout, "[%s] 状态：%s → %s（%s）\n", ts, stateLabel(lastState), stateLabel(next.displayState()), reason)
					} else {
						fmt.Fprintf(stdout, "[%s] 状态：%s → %s\n", ts, stateLabel(lastState), stateLabel(next.displayState()))
					}
				}
				if acceptanceLabelWb(prev) != acceptanceLabelWb(next) || !slices.Equal(prev.displayDeps(), next.displayDeps()) {
					renderAcceptanceWb(stdout, next)
				}
			}
			cur = next
			lastState = canonicalState(next.displayState())
			printedLines = newLines
			if done, code := evaluate(next, rawNext); done {
				return code
			}
		}
	}
}

// pendingHintForState 在等待前置、待验收时给出更具体的说明，其余沿用待办提示。
func pendingHintForState(t *wbTask, baseURL string) string {
	if canonicalState(t.displayState()) == "waiting_dep" {
		deps := "等待前置任务通过"
		if d := t.displayDeps(); len(d) > 0 {
			deps += "（" + strings.Join(d, "、") + "）"
		}
		return fmt.Sprintf("需要人工处理：%s\n请在工作台处理：%s", deps, workbenchLink(baseURL, t))
	}
	return pendingHintText(t, baseURL)
}

// followResultWb 判定跟随是否结束以及退出码。
// 等待验收时：执行成功且验收 passed → 0；执行失败/取消、验收失败/异常/退回、缺少验收方案 → 1；
// 检查中、待确认、待人工、等额度等非终态继续等待。挂起不退出，不读 stdin 代答。
func followResultWb(t *wbTask, waitAcceptance bool) (bool, int) {
	if t == nil {
		return true, ExitTaskFailed
	}
	state := canonicalState(t.displayState())
	if state == "failed" || state == "cancelled" {
		return true, ExitTaskFailed
	}
	if !waitAcceptance {
		if state == "done" {
			return true, ExitOK
		}
		if isTerminalState(state) {
			return true, ExitTaskFailed
		}
		return false, ExitOK
	}
	// 等待人工处理（批准、回答、核对）时挂起不退出：命令行不代用户批准。
	acc := t.Acceptance
	if acc == nil {
		if isTerminalState(state) {
			return true, ExitTaskFailed
		}
		return false, ExitOK
	}
	switch normalizeAcceptanceStatus(acc.Status) {
	case "passed":
		if isTerminalState(state) {
			if state == "done" {
				return true, ExitOK
			}
			return true, ExitTaskFailed
		}
		return false, ExitOK
	case "", "pending", "checking", "reviewing":
		return false, ExitOK
	default:
		// failed、error、rejected 等：验收已有否定结论
		return true, ExitTaskFailed
	}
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
