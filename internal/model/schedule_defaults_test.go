package model

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestDefaultScheduleSettings 覆盖 data-model.md 2.1 节的默认值。
func TestDefaultScheduleSettings(t *testing.T) {
	s := DefaultScheduleSettings()
	if s.MaxConcurrent != 3 {
		t.Errorf("maxConcurrent 默认应为 3，得到 %d", s.MaxConcurrent)
	}
	if s.RetryIntervalMS != 1_800_000 {
		t.Errorf("retryIntervalMs 默认应为 30 分钟，得到 %d", s.RetryIntervalMS)
	}
	if s.QuotaWaitMaxMS != 43_200_000 {
		t.Errorf("quotaWaitMaxMs 默认应为 12 小时，得到 %d", s.QuotaWaitMaxMS)
	}
	if s.LowMaxWaitMS != 3_600_000 {
		t.Errorf("lowMaxWaitMs 默认应为 1 小时，得到 %d", s.LowMaxWaitMS)
	}
	if !s.WorkdirExclusive {
		t.Errorf("workdirExclusive 默认应为 true")
	}
	if s.PauseAll {
		t.Errorf("pauseAll 默认应为 false")
	}
	if s.PromptTemplate != DefaultPromptTemplate {
		t.Errorf("默认模板应等于 DefaultPromptTemplate")
	}
	if len(s.ScanPaths) == 0 {
		t.Fatalf("scanPaths 默认不应为空")
	}
}

// TestDefaultPromptTemplateHasAllPoints 覆盖 spec FR-128 的六个要件（括号里是规格的措辞）：
// 使用者已休息、不会再回复；自主决策；严格按规格文档；不提问不等待确认；操作仔细小心；任务非常重要。
// 另有 {{subagent}} 占位符，展开规则见 data-model.md 第 9 节。
func TestDefaultPromptTemplateHasAllPoints(t *testing.T) {
	tpl := DefaultPromptTemplate
	for _, want := range []string{
		"我现在已经休息了", "不会再回复你的任何消息", // (1)
		"由你自主决策",              // (2)
		"请严格按照规格文档",           // (3)
		"不要向我提问", "也不要等待我的确认", // (4)
		"先看清楚现状再动手", // (5)
		"这个任务非常重要",  // (6)
		"{{subagent}}",
	} {
		if !strings.Contains(tpl, want) {
			t.Errorf("默认模板缺少要件：%q", want)
		}
	}
	// 占位符只出现一次，且不在行首（后面紧跟「这个任务非常重要」）
	if n := strings.Count(tpl, "{{subagent}}"); n != 1 {
		t.Errorf("{{subagent}} 应恰好出现一次，得到 %d", n)
	}
}

// TestExpandSubagentPlaceholder 覆盖 data-model.md 第 9 节与 spec US5 的场景 5 到 7：
// 配置了子 agent 配置时展开为三行指示；没有配置时展开为空，提示词里不出现任何关于子 agent 的字样。
func TestExpandSubagentPlaceholder(t *testing.T) {
	withSub := ExpandSubagentPlaceholder(DefaultPromptTemplate, true)
	for _, want := range []string{"【关于子 agent】", "交给子 agent 去做", "你必须自己检查它的结果", "不检查就不要采信"} {
		if !strings.Contains(withSub, want) {
			t.Errorf("有子 agent 配置时缺少：%q", want)
		}
	}
	if strings.Contains(withSub, "{{subagent}}") {
		t.Errorf("占位符应被展开")
	}
	// 末尾留一个空行，与下文隔开
	if !strings.Contains(withSub, "不检查就不要采信它的结论。\n\n这个任务非常重要") {
		t.Errorf("子 agent 指示之后应留一个空行：\n%s", withSub)
	}
	noSub := ExpandSubagentPlaceholder(DefaultPromptTemplate, false)
	if strings.Contains(noSub, "{{subagent}}") || strings.Contains(noSub, "子 agent") {
		t.Errorf("没有子 agent 配置时不应出现子 agent 字样：\n%s", noSub)
	}
	if noSub != strings.ReplaceAll(DefaultPromptTemplate, "{{subagent}}", "") {
		t.Errorf("没有子 agent 配置时应原样去掉占位符")
	}
	// 模板里没有占位符时原样使用、不强行插入（场景 7）
	custom := "只按我的说明做。"
	if got := ExpandSubagentPlaceholder(custom, true); got != custom {
		t.Errorf("模板里没有占位符时应原样使用，得到 %q", got)
	}
}

// TestBuildFullPrompt 覆盖 data-model.md 第 9 节：最终提示词由三段按序组成；--no-spec 时没有第三段。
func TestBuildFullPrompt(t *testing.T) {
	got := BuildFullPrompt("模板\n", "实现 FR-101", `D:\code\demo\specs\001-demo\spec.md`, false)
	want := "模板\n\n## 任务\n\n实现 FR-101\n\n## 规格文档\n\n请严格按照这个规格文档完成任务：D:\\code\\demo\\specs\\001-demo\\spec.md"
	if got != want {
		t.Errorf("完整提示词不对：\n得到 %q\n应为 %q", got, want)
	}
	// --no-spec：没有第三段
	got = BuildFullPrompt("模板", "任务", "", true)
	if got != "模板\n\n## 任务\n\n任务" || strings.Contains(got, "规格文档") {
		t.Errorf("--no-spec 时不应有规格文档一段：%q", got)
	}
}

// TestDefaultScanPaths 覆盖 FR-103：扫描范围含 PATH 与至少一个该 agent 的常见安装目录（Windows 与 Unix 各一）。
func TestDefaultScanPaths(t *testing.T) {
	paths := DefaultScanPaths()
	if len(paths) < 2 {
		t.Fatalf("默认扫描范围应至少有两个条目（常见安装位置），得到 %v", paths)
	}
	// Windows 上 npm 的目录分隔符是反斜杠，所以按目录名而不是完整路径来核对
	joined := strings.Join(paths, ";")
	if !strings.Contains(joined, "npm") || !strings.Contains(joined, ".local") {
		t.Errorf("默认扫描范围应包含 npm 目录与 ~/.local/bin：%v", paths)
	}
	// 路径应当是当前平台上的绝对路径
	for _, p := range paths {
		if p == "" || !filepath.IsAbs(p) {
			t.Errorf("扫描范围应为非空的绝对路径：%q", p)
		}
	}
}

// TestMaskKeyInText 覆盖 FR-130/FR-137：提示词与 agent 输出里 sk-tgw- 开头的串被掩码。
func TestMaskKeyInText(t *testing.T) {
	key := NewKeyPlaintext()
	got := MaskKeyInText("token=" + key + " end")
	if strings.Contains(got, key) || !strings.Contains(got, "sk-tgw-…") {
		t.Errorf("Key 没有被掩码：%s", got)
	}
	if got := MaskKeyInText("没有 Key"); got != "没有 Key" {
		t.Errorf("没有 Key 时原样返回：%s", got)
	}
	// 非 TGW Key 格式的串不动它
	keep := "sk-proj-abc123"
	if got := MaskKeyInText(keep); got != keep {
		t.Errorf("非 TGW Key 不应改动：%s", got)
	}
}
