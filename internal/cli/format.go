package cli

import (
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"
)

// 状态与优先级的中文名（contracts/cli.md 第 4.2 节，与看板一致）。
var stateLabels = map[string]string{
	"queued":        "排队中",
	"running":       "执行中",
	"waiting_quota": "等待额度",
	"yielding":      "让路中",
	"paused":        "已暂停",
	"done":          "已完成",
	"failed":        "失败",
	"cancelled":     "已取消",
}

var priorityLabels = map[string]string{
	"high":   "高",
	"medium": "中",
	"low":    "低",
}

func stateLabel(s string) string {
	if v, ok := stateLabels[s]; ok {
		return v
	}
	return s
}

func priorityLabel(p string) string {
	if v, ok := priorityLabels[p]; ok {
		return v
	}
	return p
}

func isTerminalState(s string) bool {
	return s == "done" || s == "failed" || s == "cancelled"
}

func acceptanceLabel(t *taskItem) string {
	if len(t.BlockedBy) > 0 {
		return "等待前置"
	}
	if t.Acceptance == nil {
		return "未验收"
	}
	switch t.Acceptance.Status {
	case "pending":
		return "未开始"
	case "checking":
		return "检查中"
	case "reviewing":
		return "待确认"
	case "passed":
		return "已通过"
	case "failed":
		return "检查未通过"
	case "rejected":
		return "已退回"
	case "error":
		return "检查异常"
	}
	return "未知"
}

func renderAcceptance(w io.Writer, t *taskItem) {
	fmt.Fprintf(w, "验收：%s", acceptanceLabel(t))
	if t.Acceptance != nil {
		fmt.Fprintf(w, "（第 %d 轮）", t.Acceptance.Round)
		if t.Acceptance.Reason != "" {
			fmt.Fprint(w, "  ", t.Acceptance.Reason)
		}
	}
	for _, id := range t.BlockedBy {
		fmt.Fprintf(w, "  #%d", id)
	}
	fmt.Fprintln(w)
	if t.Acceptance != nil {
		for _, result := range t.Acceptance.Results {
			fmt.Fprintf(w, "  %s · %s（%d ms）\n", result.Name, result.Summary, result.DurationMS)
		}
	}
}

func agentDisplayName(t *taskItem) string {
	if t.Agent != nil && t.Agent.Name != "" {
		return t.Agent.Name
	}
	if t.AgentID != nil {
		return fmt.Sprintf("#%d", *t.AgentID)
	}
	return "—"
}

// formatDurationMS 把毫秒时长格式化为 HH:MM:SS。
func formatDurationMS(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	sec := ms / 1000
	h := sec / 3600
	m := (sec % 3600) / 60
	s := sec % 60
	return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
}

// formatTokens 格式化累计 token 数（contracts/cli.md 4.2：12.3k、0）。
func formatTokens(in, out int64) string {
	total := in + out
	if total < 1000 {
		return fmt.Sprintf("%d", total)
	}
	if total < 1_000_000 {
		return fmt.Sprintf("%.1fk", float64(total)/1000)
	}
	return fmt.Sprintf("%.1fM", float64(total)/1_000_000)
}

// taskElapsedMS 按 contracts/cli.md 4.2 节计算「已用时」列（返回毫秒与是否有值）：
// running → 本次执行已运行；waiting_quota → 累计等待额度（含当前段）；
// yielding → 累计让路（含当前段）；queued → 累计让路（有值时）；其余为空。
func taskElapsedMS(t *taskItem, nowMS int64) (int64, bool) {
	switch t.State {
	case "running":
		if t.CurrentRun != nil && t.CurrentRun.StartedAt > 0 {
			return maxInt64(0, nowMS-t.CurrentRun.StartedAt), true
		}
		return maxInt64(0, nowMS-t.StateSince), true
	case "waiting_quota":
		return t.WaitQuotaMS + maxInt64(0, nowMS-t.StateSince), true
	case "yielding":
		since := t.StateSince
		if t.YieldSince != nil && *t.YieldSince > 0 {
			since = *t.YieldSince
		}
		return t.YieldMS + maxInt64(0, nowMS-since), true
	case "queued":
		if t.YieldMS > 0 {
			return t.YieldMS, true
		}
		return 0, false
	default:
		return 0, false
	}
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// formatClockMS 把 Unix 毫秒格式化成 HH:MM:SS（本地时区）。
func formatClockMS(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	return time.UnixMilli(ms).Format("15:04:05")
}

// formatDateTimeMS 把 Unix 毫秒格式化成 YYYY-MM-DD HH:MM:SS（本地时区）。
func formatDateTimeMS(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	return time.UnixMilli(ms).Format("2006-01-02 15:04:05")
}

// displayWidth 估算字符串在等宽终端中的显示列数（CJK 与全角标点按 2 列算，其余按 1 列）。
func displayWidth(s string) int {
	w := 0
	for _, r := range s {
		w += runeWidth(r)
	}
	return w
}

func runeWidth(r rune) int {
	if unicode.In(r, unicode.Han, unicode.Hangul, unicode.Hiragana, unicode.Katakana) ||
		(r >= 0x3000 && r <= 0x303F) || (r >= 0xFF00 && r <= 0xFFEF) {
		return 2
	}
	return 1
}

// padRight 按显示宽度右补空格，超过 maxWidth 时截断并加省略号。
func padRight(s string, width int) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " ")
	w := displayWidth(s)
	if w == width {
		return s
	}
	if w < width {
		return s + strings.Repeat(" ", width-w)
	}
	// 截断保留 width-1 列 + "…"（1 列）
	var b strings.Builder
	cur := 0
	limit := width - 1
	if limit < 0 {
		limit = 0
	}
	for _, r := range s {
		rw := runeWidth(r)
		if cur+rw > limit {
			break
		}
		b.WriteRune(r)
		cur += rw
	}
	b.WriteRune('…')
	cur++
	if cur < width {
		b.WriteString(strings.Repeat(" ", width-cur))
	}
	return b.String()
}
