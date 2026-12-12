package model

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// ScheduleSettings 是调度设置（data-model.md 2.1 节），存放在 settings 表的 schedule 键里。
type ScheduleSettings struct {
	MaxConcurrent    int      `json:"maxConcurrent"`
	RetryIntervalMS  int64    `json:"retryIntervalMs"`
	QuotaWaitMaxMS   int64    `json:"quotaWaitMaxMs"`
	LowMaxWaitMS     int64    `json:"lowMaxWaitMs"`
	WorkdirExclusive bool     `json:"workdirExclusive"`
	PromptTemplate   string   `json:"promptTemplate"`
	ScanPaths        []string `json:"scanPaths"`
	PauseAll         bool     `json:"pauseAll"`
}

// DefaultScheduleSettings 返回 data-model.md 2.1 节的默认值。
func DefaultScheduleSettings() ScheduleSettings {
	return ScheduleSettings{
		MaxConcurrent:    3,
		RetryIntervalMS:  1_800_000,
		QuotaWaitMaxMS:   43_200_000,
		LowMaxWaitMS:     3_600_000,
		WorkdirExclusive: true,
		PromptTemplate:   DefaultPromptTemplate,
		ScanPaths:        DefaultScanPaths(),
		PauseAll:         false,
	}
}

// DefaultScanPaths 返回内置的常见安装位置（FR-103；plan.md 第 8 节）：
// Claude Code 与 Codex 在 Windows 上是 %APPDATA%\npm，在 Unix 上是 ~/.local/bin 与 /usr/local/bin。
// PATH 不在这里——扫描时总是另外查 PATH。
func DefaultScanPaths() []string {
	if runtime.GOOS == "windows" {
		appData := os.Getenv("APPDATA")
		if appData == "" {
			appData = filepath.Join(os.Getenv("USERPROFILE"), "AppData", "Roaming")
		}
		home, _ := os.UserHomeDir()
		return []string{filepath.Join(appData, "npm"), filepath.Join(home, ".local", "bin")}
	}
	home, _ := os.UserHomeDir()
	return []string{filepath.Join(home, ".local", "bin"), "/usr/local/bin", filepath.Join(home, ".npm-global", "bin")}
}

// DefaultPromptTemplate 是发给 agent 的默认无人值守说明（data-model.md 第 9 节）。
// 括号里的编号对应规格 FR-128 的要件；{{subagent}} 占位符的展开规则见 ExpandSubagentPlaceholder。
const DefaultPromptTemplate = `【无人值守说明】
我现在已经休息了，不会再回复你的任何消息（1）。
从现在起，这个任务由你自主决策（2），不要向我提问，也不要等待我的确认（4）。
请严格按照规格文档来完成这个任务（3）。
你做的每一个操作都要仔细小心，先看清楚现状再动手（5）：
- 不使用会丢失已有工作的操作（例如强制重置、强制检出、清理未提交的改动）；
- 修改前先读懂已有的实现，改动要做到可以回归验证；
- 遇到不确定的地方，选择风险更小的做法，并把你的判断和理由写进工作记录。
{{subagent}}这个任务非常重要（6），请把它完整做完。
`

// SubagentPlaceholder 是模板里展开为子 agent 指示的占位符。
const SubagentPlaceholder = "{{subagent}}"

// subagentHint 是配置了子 agent 配置时展开的三行指示（data-model.md 第 9 节；末尾留一个空行与下文隔开）。
const subagentHint = `【关于子 agent】
简单、机械的工作（例如批量修改、跑测试、整理文件）交给子 agent 去做，这样更省额度；需要判断和决策的工作你自己做。
子 agent 做完后，你必须自己检查它的结果再继续：确认它做的正是你要的、没有改坏别的地方。不检查就不要采信它的结论。

`

// ExpandSubagentPlaceholder 展开 {{subagent}}（FR-128；spec US5 场景 5 到 7）：
// 有子 agent 配置时展开为三行指示；没有时展开为空，提示词里不出现任何关于子 agent 的字样
// （否则 agent 会徒劳地尝试派生子 agent）。模板里没有占位符时原样使用。
func ExpandSubagentPlaceholder(template string, hasSubagent bool) string {
	if !strings.Contains(template, SubagentPlaceholder) {
		return template
	}
	hint := ""
	if hasSubagent {
		hint = subagentHint
	}
	return strings.ReplaceAll(template, SubagentPlaceholder, hint)
}

// BuildFullPrompt 组装最终发给 agent 的提示词（data-model.md 第 9 节）：
// <模板>、## 任务 <使用者的任务描述>、## 规格文档 <路径>。noSpec 为真时没有第三段。
// 调用方负责先展开 {{subagent}} 并对 Key 做掩码（MaskKeyInText）。
func BuildFullPrompt(template, userPrompt, specPath string, noSpec bool) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(template))
	b.WriteString("\n\n## 任务\n\n")
	b.WriteString(strings.TrimSpace(userPrompt))
	if !noSpec && specPath != "" {
		b.WriteString("\n\n## 规格文档\n\n请严格按照这个规格文档完成任务：")
		b.WriteString(specPath)
	}
	return b.String()
}

// tgwKeyRe 匹配 TGW 签发的对外 Key（sk-tgw- 加 40 位十六进制）。掩码后保留末 4 位便于核对。
var tgwKeyRe = regexp.MustCompile(`sk-tgw-[0-9a-f]{40}`)

// MaskKeyInText 把文本里 TGW 对外 Key 的明文换成掩码（FR-130、FR-137）：提示词与 agent 输出落库或
// 返回给看板之前都要过一遍，防止 agent 自己把环境变量打印出来。
func MaskKeyInText(s string) string {
	return tgwKeyRe.ReplaceAllStringFunc(s, func(key string) string {
		return key[:7] + "…" + key[len(key)-4:]
	})
}
