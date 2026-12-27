package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/extension"
	"github.com/yuin/goldmark/v2/parser"
)

// 本文件是 Spec Kit 规范引擎（specs/003-project-workspace spec.md FR-203、FR-209、FR-214）：
// 项目目录探测、规范生成/修订提示词、tasks.md 拆解。

// SpecFileInfo 是项目里一份已有的规范。
type SpecFileInfo struct {
	// Dir 是规范目录相对项目根的路径（正斜杠），如 specs/001-login。
	Dir      string
	SpecPath string
	HasPlan  bool
	HasTasks bool
}

// ProjectDirInfo 是 InspectProjectDir 的结论（FR-203）。
type ProjectDirInfo struct {
	HasAgentsFile bool
	// AgentsFile 是找到的规则文件名：AGENTS.md 优先于 agent.md。
	AgentsFile string
	HasSpecKit bool
	Specs      []SpecFileInfo
}

// InspectProjectDir 探测一个项目目录：有没有 agent 规则文件、有没有 .specify、specs 下已有哪些规范。
func InspectProjectDir(dir string) (*ProjectDirInfo, error) {
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return nil, fmt.Errorf("项目目录「%s」不存在或不是目录", dir)
	}
	info := &ProjectDirInfo{}
	for _, name := range []string{"AGENTS.md", "agent.md", "AGENT.md", "agents.md"} {
		if fileExists(filepath.Join(dir, name)) {
			info.HasAgentsFile = true
			info.AgentsFile = name
			break
		}
	}
	if st, err := os.Stat(filepath.Join(dir, ".specify")); err == nil && st.IsDir() {
		info.HasSpecKit = true
	}
	info.Specs, err = findSpecFiles(dir)
	if err != nil {
		return nil, err
	}
	return info, nil
}

// findSpecFiles 找出 specs/ 下的全部规范目录（含 spec.md 的那一级），跳过隐藏目录与依赖目录。
func findSpecFiles(dir string) ([]SpecFileInfo, error) {
	root := filepath.Join(dir, "specs")
	if _, err := os.Stat(root); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []SpecFileInfo
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			if d != nil && d.IsDir() {
				return nil
			}
			return nil
		}
		if d.IsDir() {
			if p != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != "spec.md" {
			return nil
		}
		specDir := filepath.Dir(p)
		rel, err := filepath.Rel(dir, specDir)
		if err != nil {
			return nil
		}
		out = append(out, SpecFileInfo{
			Dir:      filepath.ToSlash(rel),
			SpecPath: filepath.Clean(p),
			HasPlan:  fileExists(filepath.Join(specDir, "plan.md")),
			HasTasks: fileExists(filepath.Join(specDir, "tasks.md")),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dir < out[j].Dir })
	return out, nil
}

// specNoCodeRule 是「不得修改业务代码」的硬约束，生成与修订提示词都带上。
const specNoCodeRule = `严格限制：你这次只写规格文档，禁止修改项目里的任何业务代码、配置或依赖（不要新建或改动 src、源码文件、package 清单等）。
如果为了理解现状需要读代码，可以读，但不要改。`

// 生成和修订使用同一条选型要求，不给执行者新增联网或写入权限。
const specReuseRule = "在 plan.md 中说明如何复用项目已有实现、标准库与依赖。按项目规则和现有权限优先查找 GitHub 成熟开源方案，记录仓库链接、版本、许可、维护情况、适配验证和未覆盖的需求。仅为明确的缺口安排自研任务。搜索只用通用技术描述，不得上传项目内容、用户数据或凭据。无法联网时标注待核实，不得编造调研结果。"

// SpecGenPrompt 生成「生成规范」任务的提示词（FR-209）。
// specDir 是要写入的规范目录（相对项目根，如 specs/003-billing）；hasSpecKit 为真时要求遵循 .specify 的模板。
func SpecGenPrompt(specDir, requirement string, hasSpecKit bool) string {
	var b strings.Builder
	b.WriteString("请在当前项目目录里，基于 Spec Kit 方法论为下面这个需求撰写规范文档。\n\n")
	b.WriteString("## 准备工作\n\n")
	b.WriteString("1. 先阅读项目根目录的 AGENTS.md（没有则读 agent.md），遵守里面的工程约定；如果它引用了其他规则文件，也一并读。\n")
	b.WriteString("2. 浏览项目现有结构与相关代码，弄清楚现状，再动笔。\n")
	if hasSpecKit {
		b.WriteString("3. 项目里有 .specify/ 目录：请遵循 .specify 里的模板与记忆（尤其是 memory/constitution.md 的原则），按它的目录约定产出。\n")
	} else {
		b.WriteString("3. 项目里没有 .specify/：按下面「内置 Spec Kit 模板」的结构产出。\n")
	}
	b.WriteString("\n## 产出\n\n")
	fmt.Fprintf(&b, "在 `%s/` 下生成三份文件：\n", specDir)
	b.WriteString("- `spec.md`：功能规格。包含背景与目标、用户故事（User Stories）、功能需求（Functional Requirements，逐条编号）、成功标准（Success Criteria，可验证）。\n")
	b.WriteString("- `plan.md`：技术计划。包含涉及的文件与模块、依赖、关键的技术取舍与风险。\n")
	b.WriteString("- `tasks.md`：任务清单。按阶段（`## Phase N: 名称`）分组，每个阶段下用 `- [ ] T### 任务描述` 列出可独立执行的任务，需要时用 `### 功能块` 再分组。\n")
	b.WriteString("\n## 内置 Spec Kit 模板\n\n")
	b.WriteString("```\n# 功能规格：<名称>\n\n## 背景与目标\n## 用户故事（User Stories）\n## 功能需求（Functional Requirements）\n   - FR-001 …\n## 成功标准（Success Criteria）\n   - SC-001 …\n```\n")
	b.WriteString("\n## 约束\n\n")
	b.WriteString(specNoCodeRule + "\n" + specReuseRule + "\n")
	b.WriteString("文档用简体中文书写；需求要写成可以直接验收的句子。\n")
	b.WriteString("\n## 需求\n\n")
	b.WriteString(strings.TrimSpace(requirement) + "\n")
	return b.String()
}

// SpecRevisePrompt 生成「修订规范」任务的提示词（FR-212）：只改规范文档，续接上一次的会话。
func SpecRevisePrompt(specDir, feedback string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "请按下面的修订意见修改 `%s/` 下的规范文档（spec.md、plan.md、tasks.md）。\n\n", specDir)
	b.WriteString(specNoCodeRule + "\n" + specReuseRule + "\n\n")
	b.WriteString("保持原有的章节结构；修订意见与现有内容冲突时以修订意见为准，并把受影响的其他文件同步改好。\n")
	b.WriteString("\n## 修订意见\n\n")
	b.WriteString(strings.TrimSpace(feedback) + "\n")
	return b.String()
}

// DraftItem 是从 tasks.md 拆出的一条待调度草稿。
type DraftItem struct {
	Title      string
	UserPrompt string
	Phase      string
	Group      string
	SpecPath   *string
	NoSpec     bool
}

var specDirNumRe = regexp.MustCompile(`^(\d+)-`)

// ParseTasksMarkdown 只取正文里的任务项。列表、复选框、代码与注释边界由 Markdown 解析器识别。
func ParseTasksMarkdown(text string) []DraftItem {
	source := []byte(text)
	doc := parser.New(parser.WithExtensions(extension.NewTaskListItemParser())).Parse(source)
	var out []DraftItem
	phase, group := "", ""
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch node := n.(type) {
		case *ast.Blockquote:
			return ast.WalkSkipChildren, nil
		case *ast.Heading:
			if node.Parent() == doc && node.HeadingKind == ast.HeadingKindATX {
				switch node.Level {
				case 2:
					phase, group = firstLine(node, source), ""
				case 3:
					group = firstLine(node, source)
				}
			}
		case *ast.ListItem:
			list, ok := node.Parent().(*ast.List)
			status, task := extension.TaskStatusOf(node)
			if !ok || (list.Marker != '-' && list.Marker != '*') || !task || status != extension.TaskStatusActive {
				break
			}
			// 用源行保留链接、代码和强调标记，避免把渲染结果交给 agent。
			_, raw, _ := strings.Cut(firstLine(node.FirstChild(), source), "]")
			if title := strings.TrimSpace(raw); title != "" {
				out = append(out, DraftItem{Title: title, UserPrompt: title, Phase: phase, Group: group})
			}
		}
		return ast.WalkContinue, nil
	})
	return out
}

func firstLine(n ast.Node, source []byte) string {
	block, ok := n.(ast.BlockNode)
	if !ok || len(block.Source()) == 0 {
		return ""
	}
	return strings.TrimSpace(block.Source()[0].Str(source))
}

// DraftsFromSpecDir 从规范目录生成草稿（FR-214）：有 tasks.md 就按它拆，全部引用同目录的 spec.md；
// 没有 tasks.md（或拆不出任务）时，退化为基于 spec.md 生成单条实施草稿。
func DraftsFromSpecDir(specDir string) ([]DraftItem, error) {
	specPath := filepath.Join(specDir, "spec.md")
	if !fileExists(specPath) {
		return nil, fmt.Errorf("规范目录 %s 下没有 spec.md", specDir)
	}
	tasks := osRead(filepath.Join(specDir, "tasks.md"))
	return specDrafts(specPath, tasks, func() string { return osRead(specPath) }, false), nil
}

// DraftsFromLockedSpec 只解析调用方已核对的文本，已锁版的任务清单不可由普通任务勾改。
func DraftsFromLockedSpec(specPath, spec, tasks string) []DraftItem {
	return specDrafts(specPath, tasks, func() string { return spec }, true)
}

func specDrafts(specPath, tasks string, readSpec func() string, locked bool) []DraftItem {
	items := ParseTasksMarkdown(tasks)
	if len(items) == 0 {
		title := "按 spec.md 实施"
		if head := firstHeading(readSpec()); head != "" {
			title = "实施：" + head
		}
		items = []DraftItem{{Title: title, UserPrompt: "请严格按照 spec.md 实施（需要时参考同目录的 plan.md），完成后自查成功标准。", Phase: "", Group: ""}}
	}
	for i := range items {
		p := specPath
		items[i].SpecPath = &p
		items[i].UserPrompt = enrichDraftPrompt(items[i], locked)
	}
	return items
}

// enrichDraftPrompt 在任务行之外补上阶段与规范引用，让 agent 不看 tasks.md 也知道上下文。
func enrichDraftPrompt(it DraftItem, locked bool) string {
	var b strings.Builder
	b.WriteString(it.Title)
	b.WriteString("。")
	if it.Phase != "" {
		fmt.Fprintf(&b, "（所属阶段：%s", it.Phase)
		if it.Group != "" {
			fmt.Fprintf(&b, " / %s", it.Group)
		}
		b.WriteString("）")
	}
	if locked {
		b.WriteString(" 实施前先阅读同目录的 spec.md 与 plan.md。规范已锁版，请在交付说明中报告完成情况。")
	} else {
		b.WriteString(" 实施前先阅读同目录的 spec.md 与 plan.md；完成后在 tasks.md 里把这一项勾选。")
	}
	return b.String()
}

func osRead(p string) string {
	raw, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return string(raw)
}

// firstHeading 取 Markdown 的第一个一级标题文字。
func firstHeading(text string) string {
	source := []byte(text)
	for n := range parser.New().Parse(source).Children() {
		if h, ok := n.(*ast.Heading); ok && h.Level == 1 && h.HeadingKind == ast.HeadingKindATX {
			return firstLine(h, source)
		}
	}
	return ""
}

// NextSpecDirName 返回新规范目录的相对路径（specs/<NNN-slug>）：编号接着已有最大编号往后排，
// 名称转成小写字母、数字与连字符的 slug；非 ASCII 的名称（如中文）原样保留。
func NextSpecDirName(projectDir, title string) string {
	max := 0
	if infos, err := findSpecFiles(projectDir); err == nil {
		for _, it := range infos {
			base := filepath.Base(filepath.FromSlash(it.Dir))
			if m := specDirNumRe.FindStringSubmatch(base); m != nil {
				if n, err := strconv.Atoi(m[1]); err == nil && n > max {
					max = n
				}
			}
		}
	}
	return filepath.Join("specs", fmt.Sprintf("%03d-%s", max+1, slugify(title)))
}

// slugify 把标题转成目录名安全的 slug。保留中文字符与字母数字，其余连续符号压成一个连字符。
func slugify(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	var b strings.Builder
	dash := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case r > 127:
			b.WriteRune(r)
			dash = false
		default:
			if !dash && b.Len() > 0 {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}
