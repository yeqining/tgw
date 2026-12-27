package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 本文件验证 Spec Kit 解析引擎（specs/003-project-workspace spec.md FR-203、FR-209、FR-214）。

// TestInspectProjectDir 验证项目目录探测（FR-203）：AGENTS.md、.specify、已有的 spec.md 列表。
func TestInspectProjectDir(t *testing.T) {
	dir := t.TempDir()
	if _, err := InspectProjectDir(filepath.Join(dir, "nope")); err == nil {
		t.Fatalf("不存在的目录应报错")
	}
	info, err := InspectProjectDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.HasAgentsFile || info.HasSpecKit || len(info.Specs) != 0 {
		t.Errorf("空项目不应探测到东西：%+v", info)
	}
	write(t, dir, "agent.md", "# 规则")
	write(t, dir, ".specify/memory/constitution.md", "x")
	write(t, dir, "specs/001-login/spec.md", "# 登录")
	write(t, dir, "specs/001-login/plan.md", "p")
	write(t, dir, "specs/002-search/spec.md", "# 搜索")
	write(t, dir, "specs/node_modules/pkg/spec.md", "不该出现")
	write(t, dir, "specs/.hidden/spec.md", "不该出现")
	info, err = InspectProjectDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !info.HasAgentsFile || info.AgentsFile != "agent.md" {
		t.Errorf("应探测到 agent.md：%+v", info)
	}
	if !info.HasSpecKit {
		t.Errorf("应探测到 .specify：%+v", info)
	}
	if len(info.Specs) != 2 || info.Specs[0].Dir != "specs/001-login" || !info.Specs[0].HasPlan || info.Specs[0].HasTasks {
		t.Errorf("spec 列表不符：%+v", info.Specs)
	}
	// AGENTS.md 优先于 agent.md
	write(t, dir, "AGENTS.md", "# 规则")
	info, _ = InspectProjectDir(dir)
	if info.AgentsFile != "AGENTS.md" {
		t.Errorf("AGENTS.md 应优先：%+v", info)
	}
}

// TestSpecGenPrompt 验证规范生成提示词（FR-209）：要求先读 agent 规则文件、按 Spec Kit 产出三份文件、禁止改业务代码。
func TestSpecGenPrompt(t *testing.T) {
	p := SpecGenPrompt("specs/003-billing", "做按量计费", true)
	for _, want := range []string{"AGENTS.md", ".specify", "specs/003-billing", "spec.md", "plan.md", "tasks.md",
		"禁止", "业务代码", "做按量计费"} {
		if !strings.Contains(p, want) {
			t.Errorf("提示词应包含 %q：\n%s", want, p)
		}
	}
	// 没有 .specify 时走内置模板，且不提 .specify 的遵循要求
	p2 := SpecGenPrompt("specs/004-x", "需求", false)
	if strings.Contains(p2, "遵循 .specify") {
		t.Errorf("没有 .specify 时不应要求遵循它：\n%s", p2)
	}
	if !strings.Contains(p2, "User Stories") || !strings.Contains(p2, "Success Criteria") {
		t.Errorf("内置模板应包含 Spec Kit 的核心章节：%s", p2)
	}
	rp := SpecRevisePrompt("specs/003-billing", "补充边界情况")
	for _, want := range []string{"specs/003-billing", "补充边界情况", "禁止", "业务代码"} {
		if !strings.Contains(rp, want) {
			t.Errorf("修订提示词应包含 %q：%s", want, rp)
		}
	}
}

func TestSpecPromptsRequireReuseEvidence(t *testing.T) {
	for _, prompt := range []string{SpecGenPrompt("specs/001-x", "需求", false), SpecGenPrompt("specs/001-x", "需求", true), SpecRevisePrompt("specs/001-x", "修订")} {
		for _, want := range []string{"GitHub", "plan.md", "许可", "待核实", "不得上传", "禁止修改"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("规范提示词缺少 %q", want)
			}
		}
	}
}

func TestParseMarkdownSkipsExamples(t *testing.T) {
	input := strings.Join([]string{
		"## 第一阶段", "### 实施", "- [ ] T001 **保留格式** 与 `code`",
		"", "~~~md", "## 示例阶段", "- [ ] 围栏代码", "~~~", "",
		"    - [ ] 缩进代码", "", "> ## 引用标题", "> - [ ] 引用", "",
		"<!--", "### 注释标题", "- [ ] 注释任务", "-->", "",
		"* [X] 完成", "* [ ] T002 中文", "  - [ ] 子任务", "  - [x] 已完成",
		"", "## 下一阶段 ##", "- [ ] T003 [说明](doc.md)", "  仅取首行", "- [ ] ",
	}, "\r\n")
	got := ParseTasksMarkdown(input)
	want := []string{"T001 **保留格式** 与 `code`", "T002 中文", "子任务", "T003 [说明](doc.md)"}
	if len(got) != len(want) {
		t.Fatalf("示例混进队列或任务缺失 %+v", got)
	}
	for i, title := range want {
		phase, group := "第一阶段", "实施"
		if i == 3 {
			phase, group = "下一阶段", ""
		}
		if got[i].Title != title || got[i].UserPrompt != title || got[i].Phase != phase || got[i].Group != group {
			t.Errorf("第 %d 项 %+v", i, got[i])
		}
	}
	if got := firstHeading("~~~\n# 示例\n~~~\n\n# 正式标题\n"); got != "正式标题" {
		t.Errorf("兜底标题 %q", got)
	}
}

const sampleTasks = `# 任务清单：登录功能

**Feature**: 登录 | **Branch**: v1

## Phase 1: 准备

- [ ] T001 写迁移
- [ ] T002 [Test] 写测试

## Phase 2: 实现

### 登录页（US1）

- [ ] T003 实现登录页
- [ ] T004 接入接口

### 注册页（US2）

- [x] T005 已完成的旧任务
- [ ] T006 实现注册页

## Phase 3: 收尾

- [ ] T224 打包交付
`

// TestParseTasksMarkdown 验证 tasks.md 按阶段拆解草稿（FR-214）：一级标题是阶段，二级标题是功能块；
// 已勾选的任务不进队列；每个任务带阶段与功能块标签。
func TestParseTasksMarkdown(t *testing.T) {
	items := ParseTasksMarkdown(sampleTasks)
	if len(items) != 6 {
		t.Fatalf("应拆出 6 条未完成任务（T005 已勾选），得到 %d：%+v", len(items), items)
	}
	if items[0].Title != "T001 写迁移" || items[0].Phase != "Phase 1: 准备" || items[0].Group != "" {
		t.Errorf("第一条不符：%+v", items[0])
	}
	if items[2].Title != "T003 实现登录页" || items[2].Phase != "Phase 2: 实现" || items[2].Group != "登录页（US1）" {
		t.Errorf("带功能块的任务不符：%+v", items[2])
	}
	if items[5].Phase != "Phase 3: 收尾" {
		t.Errorf("最后一条的阶段不符：%+v", items[5])
	}
	// 没有分段：退化为整体
	one := ParseTasksMarkdown("- [ ] 做一件事\n- [ ] 做另一件事")
	if len(one) != 2 || one[0].Phase != "" {
		t.Errorf("无分段时应保留全部未完成任务：%+v", one)
	}
	if empty := ParseTasksMarkdown("只有说明文字"); len(empty) != 0 {
		t.Errorf("没有任务行时应返回空：%+v", empty)
	}
}

// TestDraftsFromSpecDir 验证从规范目录生成草稿：有 tasks.md 按它拆；没有则基于 spec.md 生成单条实施草稿。
func TestDraftsFromSpecDir(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "spec.md", "# 登录\n\n做一个登录页。")
	// 没有 tasks.md：单条草稿
	d, err := DraftsFromSpecDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(d) != 1 || !strings.Contains(d[0].UserPrompt, "登录") || d[0].SpecPath == nil || *d[0].SpecPath != filepath.Join(dir, "spec.md") {
		t.Errorf("没有 tasks.md 时应生成单条实施草稿：%+v", d)
	}
	if d[0].NoSpec {
		t.Errorf("草稿应引用 spec.md")
	}
	// 有 tasks.md：按它拆，全部引用同一份 spec.md
	write(t, dir, "tasks.md", sampleTasks)
	d, err = DraftsFromSpecDir(dir)
	if err != nil || len(d) != 6 {
		t.Fatalf("有 tasks.md 时应拆出 6 条：got=%+v err=%v", d, err)
	}
	for _, it := range d {
		if it.SpecPath == nil || *it.SpecPath != filepath.Join(dir, "spec.md") {
			t.Errorf("每条草稿都应引用 spec.md：%+v", it)
		}
		if !strings.Contains(it.UserPrompt, it.Title) {
			t.Errorf("提示词应带上原任务行：%+v", it)
		}
	}
	if _, err := DraftsFromSpecDir(filepath.Join(dir, "nope")); err == nil {
		t.Errorf("不存在的目录应报错")
	}
	// 目录里既没有 spec.md 也没有 tasks.md
	empty := t.TempDir()
	write(t, empty, "plan.md", "只有计划")
	if _, err := DraftsFromSpecDir(empty); err == nil {
		t.Errorf("没有 spec.md 与 tasks.md 时应报错")
	}
}

// TestNextSpecDirName 验证新规范目录的编号：接着已有最大编号往后排，名称转成小写连字符的 slug。
func TestNextSpecDirName(t *testing.T) {
	dir := t.TempDir()
	if got := NextSpecDirName(dir, "用户登录"); got != "specs/001-用户登录" && got != filepath.Join("specs", "001-用户登录") {
		t.Errorf("首个规范应为 001：%s", got)
	}
	write(t, dir, "specs/003-login/spec.md", "x")
	write(t, dir, "specs/010-old/spec.md", "x")
	got := NextSpecDirName(dir, "Billing & Invoices!")
	want := filepath.Join("specs", "011-billing-invoices")
	if got != want {
		t.Errorf("应接着最大编号：got=%q want=%q", got, want)
	}
}

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
