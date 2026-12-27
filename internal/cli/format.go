package cli

import (
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"
)

// 状态与优先级的中文名（contracts/cli.md 第 4.2 节，与工作台一致）。
var stateLabels = map[string]string{
	"queued":          "排队中",
	"running":         "执行中",
	"waiting_quota":   "等待额度",
	"yielding":        "让路中",
	"yielded":         "让路中",
	"paused":          "已暂停",
	"waiting_dep":     "等待前置",
	"waiting_pending": "待人工",
	"waiting_review":  "待验收",
	"done":            "已完成",
	"failed":          "失败",
	"cancelled":       "已取消",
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

// canonicalState 把旧别名归一为新工作台状态名（yielding → yielded）。
func canonicalState(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "yielding" {
		return "yielded"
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
	switch canonicalState(s) {
	case "done", "failed", "cancelled":
		return true
	}
	return false
}

// normalizeAcceptanceStatus 把验收状态的各种写法归一成内部名。
func normalizeAcceptanceStatus(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "approved", "confirm", "confirmed":
		return "passed"
	case "reviewing_acceptance", "awaiting_confirmation", "waiting_confirm", "waiting_confirmation", "awaiting_review", "pending_confirmation":
		return "reviewing"
	case "running", "verifying":
		return "checking"
	case "reject", "rejected_by_user":
		return "rejected"
	case "rerun":
		return "checking"
	}
	return s
}

// acceptanceStatusLabel 返回验收状态的中文名。
func acceptanceStatusLabel(status string) string {
	switch normalizeAcceptanceStatus(status) {
	case "":
		return "未开始"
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
	return status
}

func acceptanceLabelWb(t *wbTask) string {
	if t == nil {
		return "未验收"
	}
	if len(t.displayDeps()) > 0 && t.Acceptance == nil && t.displayState() == "waiting_dep" {
		return "等待前置"
	}
	if t.Acceptance == nil {
		if t.displayState() == "waiting_dep" {
			return "等待前置"
		}
		if t.displayState() == "waiting_review" {
			return "待确认"
		}
		return "未验收"
	}
	return acceptanceStatusLabel(t.Acceptance.Status)
}

func renderAcceptanceWb(w io.Writer, t *wbTask) {
	fmt.Fprintf(w, "验收：%s", acceptanceLabelWb(t))
	if t != nil && t.Acceptance != nil {
		round := t.Acceptance.Round
		if round <= 0 {
			round = t.currentRound()
		}
		fmt.Fprintf(w, "（第 %d 轮）", round)
		if t.Acceptance.Reason != "" {
			fmt.Fprint(w, "  ", t.Acceptance.Reason)
		}
	}
	if deps := t.displayDeps(); len(deps) > 0 {
		fmt.Fprintf(w, "  前置：%s", strings.Join(deps, "、"))
	}
	fmt.Fprintln(w)
	if t != nil && t.Acceptance != nil {
		for _, result := range t.Acceptance.Results {
			name := result.Name
			if name == "" {
				name = result.ID
			}
			summary := result.Summary
			if summary == "" && result.Passed != nil {
				if *result.Passed {
					summary = "通过"
				} else {
					summary = "未通过"
				}
			}
			if summary == "" && result.Status != "" {
				summary = acceptanceStatusLabel(result.Status)
			}
			fmt.Fprintf(w, "  %s · %s（%d ms）\n", name, summary, result.DurationMS)
		}
	}
}

// budgetText 格式化预算（兼容 model/tool/debug 与 requests/tools/checks 两种字段名）。
func budgetText(b *wbBudget) string {
	if b == nil {
		return ""
	}
	model, tool, debug := b.Model, b.Tool, b.Debug
	if model == 0 && tool == 0 && debug == 0 {
		model, tool, debug = b.Requests, b.Tools, b.Checks
	}
	if model == 0 && tool == 0 && debug == 0 {
		return ""
	}
	return fmt.Sprintf("模型 %d / 工具 %d / 检查 %d", model, tool, debug)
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

// taskElapsedMSWb 计算「已用时」列：running → 本次执行已运行；waiting_quota → 等待额度；
// yielded → 累计让路；queued → 有让路时间时显示；其余为空。
func taskElapsedMSWb(t *wbTask, nowMS int64) (int64, bool) {
	if t == nil {
		return 0, false
	}
	since := t.firstTimeMS()
	switch canonicalState(t.displayState()) {
	case "running":
		start := t.StartedAt
		if start <= 0 {
			start = since
		}
		if start > 0 {
			return maxInt64(0, nowMS-start), true
		}
		return 0, false
	case "waiting_quota":
		return t.WaitQuotaMS + maxInt64(0, nowMS-since), true
	case "yielding", "yielded":
		return t.YieldMS + maxInt64(0, nowMS-since), true
	case "queued":
		if t.YieldMS > 0 {
			return t.YieldMS, true
		}
		return 0, false
	default:
		finished := t.FinishedAt
		if finished != nil && *finished > since && since > 0 {
			return *finished - since, true
		}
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
		return time.Now().Format("15:04:05")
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
