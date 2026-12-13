package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"tgw/internal/model"
)

// 本文件是项目会话记忆（specs/003-project-workspace spec.md FR-227 到 FR-230）。
// memory/<uuid>/tasks/task-<id>.md 是单次任务的归档，memory/<uuid>/MEMORY.md 是长期记忆索引。
// 写进这里的全部文本都先经过 model.MaskKeyInText 脱敏（FR-228）。

// MemoryIndexFile 是项目长期记忆索引的文件名。
const MemoryIndexFile = "MEMORY.md"

// DefaultMemorySummaryMax 是注入提示词的记忆摘要上限（字符数，FR-230）。
const DefaultMemorySummaryMax = 2000

// ArchiveInput 是一次任务终态归档要写的内容。
type ArchiveInput struct {
	TaskID        int64
	Title         string
	State         string
	UserPrompt    string
	SpecPath      string
	FailureReason string
	InputTokens   int64
	OutputTokens  int64
	OutputTail    string
	FinishedAt    int64
}

// archiveTailRunes 是输出尾段最多保留的字符数：记忆只要结论，不要整段输出。
const archiveTailRunes = 600

// archivePromptRunes 是用户提示词在归档里最多保留的字符数。
const archivePromptRunes = 800

// projectMemoryDir 返回一个项目在 memory 下的目录；uuid 为空时是 _unassigned。uuid 必须是单段目录名。
func projectMemoryDir(l *Layout, uuid string) (string, error) {
	if uuid == "" {
		uuid = Unassigned
	}
	if err := checkDirName(uuid); err != nil {
		return "", err
	}
	return filepath.Join(l.MemoryDir, uuid), nil
}

// checkDirName 报告 name 是否可以安全地当作单独一层目录名（非空、无分隔符、不是 . 或 ..）。
func checkDirName(name string) error {
	if name == "" || name == "." || name == ".." {
		return ErrOutsideRoot
	}
	if strings.ContainsAny(name, `/\`) || name != filepath.Base(filepath.Clean(name)) {
		return ErrOutsideRoot
	}
	return nil
}

// ArchiveTask 把一个到达终态的任务归档为 Markdown（FR-227），并更新项目的 MEMORY.md 索引。
// 全部文本先脱敏（FR-228）。重复归档同一个任务时覆盖原文件，索引里不重复登记。
func ArchiveTask(l *Layout, projectUUID string, in ArchiveInput) error {
	dir, err := projectMemoryDir(l, projectUUID)
	if err != nil {
		return err
	}
	tasksDir := filepath.Join(dir, "tasks")
	if err := os.MkdirAll(tasksDir, 0o700); err != nil {
		return fmt.Errorf("创建记忆目录失败：%w", err)
	}
	name := fmt.Sprintf("task-%d.md", in.TaskID)
	if err := os.WriteFile(filepath.Join(tasksDir, name), []byte(renderArchive(in)), 0o600); err != nil {
		return fmt.Errorf("写入任务记忆失败：%w", err)
	}
	return appendMemoryIndex(dir, in, name)
}

// renderArchive 生成单次任务的记忆正文。
func renderArchive(in ArchiveInput) string {
	var b strings.Builder
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = firstLineOf(in.UserPrompt)
	}
	fmt.Fprintf(&b, "# 任务 %d：%s\n\n", in.TaskID, title)
	fmt.Fprintf(&b, "- 状态：%s\n", in.State)
	if in.FailureReason != "" {
		fmt.Fprintf(&b, "- 原因：%s\n", in.FailureReason)
	}
	if in.SpecPath != "" {
		fmt.Fprintf(&b, "- 规范：%s\n", in.SpecPath)
	}
	fmt.Fprintf(&b, "- Token：输入 %d / 输出 %d\n\n", in.InputTokens, in.OutputTokens)
	if p := clip(in.UserPrompt, archivePromptRunes); p != "" {
		b.WriteString("## 任务描述\n\n")
		b.WriteString(p)
		b.WriteString("\n\n")
	}
	if tail := clip(in.OutputTail, archiveTailRunes); tail != "" {
		b.WriteString("## 结果摘要（输出尾段）\n\n")
		b.WriteString("```\n")
		b.WriteString(tail)
		b.WriteString("\n```\n")
	}
	// 整篇统一脱敏：标题、原因、提示词、输出都可能带 Key
	return model.MaskKeyInText(b.String())
}

// appendMemoryIndex 在项目的 MEMORY.md 末尾追加一行索引；已有同一条则不重复。
// 使用者手写的长期记忆原样保留——这里只追加，从不改写已有内容。
func appendMemoryIndex(dir string, in ArchiveInput, fileName string) error {
	indexPath := filepath.Join(dir, MemoryIndexFile)
	raw, err := os.ReadFile(indexPath)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("读取记忆索引失败：%w", err)
	}
	text := string(raw)
	link := fmt.Sprintf("- [任务 %d](tasks/%s)", in.TaskID, fileName)
	if strings.Contains(text, link) {
		return nil
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = firstLineOf(in.UserPrompt)
	}
	line := fmt.Sprintf("%s %s（%s）", link, clip(title, 80), in.State)
	if text == "" {
		text = "# 项目记忆\n\n## 历史任务\n\n" + line + "\n"
	} else {
		text = strings.TrimRight(text, "\n") + "\n" + line + "\n"
	}
	return os.WriteFile(indexPath, []byte(model.MaskKeyInText(text)), 0o600)
}

// MemorySummary 返回注入提示词的精简版项目记忆（FR-230）：优先放使用者写在 MEMORY.md 里的长期记忆，
// 再放最近的几条任务标题；总长不超过 maxRunes 个字符。没有任何记忆时返回空串。
func MemorySummary(l *Layout, projectUUID string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = DefaultMemorySummaryMax
	}
	dir, err := projectMemoryDir(l, projectUUID)
	if err != nil {
		return ""
	}
	var b strings.Builder
	if raw, err := os.ReadFile(filepath.Join(dir, MemoryIndexFile)); err == nil {
		b.WriteString(strings.TrimSpace(string(raw)))
	}
	// 任务列表：按任务号倒序，最近的在前（不能按文件名字符串排——task-10 会排在 task-2 前面）
	tasksDir := filepath.Join(dir, "tasks")
	names := taskMemoryNames(tasksDir)
	sort.Slice(names, func(i, j int) bool { return taskNum(names[i]) > taskNum(names[j]) })
	recent := names
	if len(recent) > 8 {
		recent = recent[:8]
	}
	if len(recent) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("最近完成的任务：")
		for i, n := range recent {
			if i > 0 {
				b.WriteString("；")
			}
			b.WriteString(archiveHeading(filepath.Join(tasksDir, n)))
		}
	}
	return clip(b.String(), maxRunes)
}

// taskNum 从 task-<id>.md 里取出任务号；解析不出时返回 0。
func taskNum(name string) int64 {
	s := strings.TrimSuffix(strings.TrimPrefix(name, "task-"), ".md")
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// archiveHeading 取一份任务记忆的标题行（「# 任务 12：标题」），读不到时退回文件名。
func archiveHeading(path string) string {
	if raw, err := os.ReadFile(path); err == nil {
		if h := strings.TrimSpace(firstLineOf(string(raw))); strings.HasPrefix(h, "# ") {
			return strings.TrimSpace(h[2:])
		}
	}
	return strings.TrimSuffix(filepath.Base(path), ".md")
}

// ListTaskMemories 列出一个项目已归档的任务记忆文件名（task-<id>.md），按任务号升序。
func ListTaskMemories(l *Layout, projectUUID string) ([]string, error) {
	dir, err := projectMemoryDir(l, projectUUID)
	if err != nil {
		return nil, err
	}
	return taskMemoryNames(filepath.Join(dir, "tasks")), nil
}

// MemoryFileInfo 是一份已归档任务记忆的文件摘要（供看板记忆页签列表展示）。
type MemoryFileInfo struct {
	Name      string `json:"name"`
	SizeBytes int64  `json:"sizeBytes"`
	UpdatedAt int64  `json:"updatedAt"`
}

// ProjectMemoryDir 返回项目记忆目录的绝对路径。
func ProjectMemoryDir(l *Layout, projectUUID string) (string, error) {
	return projectMemoryDir(l, projectUUID)
}

// ListTaskMemoryInfos 列出一个项目已归档任务记忆的文件信息，按任务号倒序（最近的在前）。
func ListTaskMemoryInfos(l *Layout, projectUUID string) ([]MemoryFileInfo, error) {
	dir, err := projectMemoryDir(l, projectUUID)
	if err != nil {
		return nil, err
	}
	tasksDir := filepath.Join(dir, "tasks")
	names := taskMemoryNames(tasksDir)
	sort.Slice(names, func(i, j int) bool { return taskNum(names[i]) > taskNum(names[j]) })
	out := make([]MemoryFileInfo, 0, len(names))
	for _, n := range names {
		fi, err := os.Stat(filepath.Join(tasksDir, n))
		if err != nil {
			continue
		}
		out = append(out, MemoryFileInfo{
			Name:      n,
			SizeBytes: fi.Size(),
			UpdatedAt: fi.ModTime().UnixMilli(),
		})
	}
	return out, nil
}

// ReadTaskMemory 读取一份任务记忆的正文（已经脱敏过）。
func ReadTaskMemory(l *Layout, projectUUID string, name string) (string, error) {
	if err := checkDirName(name); err != nil {
		return "", err
	}
	if !strings.HasPrefix(name, "task-") || !strings.HasSuffix(name, ".md") {
		return "", ErrOutsideRoot
	}
	dir, err := projectMemoryDir(l, projectUUID)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "tasks", name))
	if err != nil {
		if os.IsNotExist(err) {
			return "", os.ErrNotExist
		}
		return "", err
	}
	return string(raw), nil
}

// ReadMemoryIndex 读取项目的 MEMORY.md；没有时返回空串。
func ReadMemoryIndex(l *Layout, projectUUID string) (string, error) {
	dir, err := projectMemoryDir(l, projectUUID)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(filepath.Join(dir, MemoryIndexFile))
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	return string(raw), nil
}

// WriteMemoryIndex 保存使用者编辑的 MEMORY.md，保存时脱敏（FR-229、FR-228）。
func WriteMemoryIndex(l *Layout, projectUUID, content string) error {
	dir, err := projectMemoryDir(l, projectUUID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, MemoryIndexFile), []byte(model.MaskKeyInText(content)), 0o600)
}

// taskMemoryNames 返回 tasks 目录下的 task-*.md 文件名，升序；目录不存在时返回空。
func taskMemoryNames(tasksDir string) []string {
	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		n := e.Name()
		if !e.IsDir() && strings.HasPrefix(n, "task-") && strings.HasSuffix(n, ".md") {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// clip 把文本截到最多 n 个字符，超长时末尾加省略号。
func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// firstLineOf 取文本的第一行。
func firstLineOf(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(line)
}
