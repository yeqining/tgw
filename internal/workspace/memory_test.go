package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 本文件验证 v0.3 的项目记忆归档与精简注入（specs/003-project-workspace spec.md FR-227 到 FR-230）。

// TestArchiveMasksKeysAndIndexes 验证任务终态归档：记忆文件落在 memory/<uuid>/tasks/task-<id>.md，
// 全文经过脱敏（不含 sk-tgw- 明文），并自动更新同目录的 MEMORY.md 索引。
func TestArchiveMasksKeysAndIndexes(t *testing.T) {
	l := testLayout(t)
	rec := ArchiveInput{
		TaskID: 12, Title: "接入登录", State: "done",
		UserPrompt:  "用这个 Key 调接口：sk-tgw-0123456789abcdef0123456789abcdef01234567",
		OutputTail:  "调用成功，返回 200。凭据 sk-tgw-fedcba9876543210fedcba9876543210fedcba98 已使用",
		SpecPath:    "D:/code/demo/specs/001-login/spec.md",
		InputTokens: 1200, OutputTokens: 3400,
	}
	if err := ArchiveTask(l, "proj-a", rec); err != nil {
		t.Fatalf("归档失败：%v", err)
	}
	path := filepath.Join(l.MemoryDir, "proj-a", "tasks", "task-12.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("记忆文件应存在：%v", err)
	}
	text := string(raw)
	if strings.Contains(text, "sk-tgw-0123456789abcdef0123456789abcdef01234567") || strings.Contains(text, "sk-tgw-fedcba9876543210fedcba9876543210fedcba98") {
		t.Fatalf("记忆文件不得含 Key 明文：\n%s", text)
	}
	for _, want := range []string{"# 任务 12", "接入登录", "done", "1200", "3400", "001-login"} {
		if !strings.Contains(text, want) {
			t.Errorf("记忆文件应包含 %q：\n%s", want, text)
		}
	}
	// 索引
	idx, err := os.ReadFile(filepath.Join(l.MemoryDir, "proj-a", "MEMORY.md"))
	if err != nil {
		t.Fatalf("MEMORY.md 应存在：%v", err)
	}
	if !strings.Contains(string(idx), "task-12.md") || !strings.Contains(string(idx), "接入登录") {
		t.Errorf("MEMORY.md 应索引到这条任务：\n%s", idx)
	}

	// 无项目的任务归到 _unassigned
	if err := ArchiveTask(l, "", ArchiveInput{TaskID: 13, Title: "独立任务", State: "failed", UserPrompt: "p", FailureReason: "退出码 1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(l.MemoryDir, Unassigned, "tasks", "task-13.md")); err != nil {
		t.Errorf("无项目的记忆应落在 _unassigned：%v", err)
	}
	// 非法 uuid 被拒（路径穿越）
	if err := ArchiveTask(l, "../evil", ArchiveInput{TaskID: 1, Title: "x", State: "done"}); err == nil {
		t.Errorf("逃出 memory 根的 uuid 应被拒绝")
	}
}

// TestMemorySummary 验证精简注入：摘要来自 MEMORY.md 与近期任务记忆，限制在 2000 字符内。
func TestMemorySummary(t *testing.T) {
	l := testLayout(t)
	// 没有任何记忆时返回空（不往提示词里塞空段落）
	if sum := MemorySummary(l, "proj-b", 2000); sum != "" {
		t.Errorf("没有记忆时摘要应为空，得到 %q", sum)
	}
	// 写一条很长的任务记忆与一条使用者手写的长期记忆
	long := strings.Repeat("这是一段很长的结论。", 400)
	if err := ArchiveTask(l, "proj-b", ArchiveInput{TaskID: 1, Title: "第一次", State: "done", UserPrompt: "p", OutputTail: long}); err != nil {
		t.Fatal(err)
	}
	memDir := filepath.Join(l.MemoryDir, "proj-b")
	if err := os.WriteFile(filepath.Join(memDir, "MEMORY.md"), []byte("# 项目记忆\n\n- 数据库用 SQLite\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := MemorySummary(l, "proj-b", 2000)
	if !strings.Contains(sum, "数据库用 SQLite") {
		t.Errorf("摘要应包含 MEMORY.md 的内容：\n%s", sum)
	}
	if !strings.Contains(sum, "第一次") {
		t.Errorf("摘要应包含近期任务：\n%s", sum)
	}
	if len([]rune(sum)) > 2000 {
		t.Errorf("摘要不得超过上限：%d", len([]rune(sum)))
	}
	if sum2 := MemorySummary(l, "proj-b", 200); len([]rune(sum2)) > 200 {
		t.Errorf("自定义上限也应生效：%d", len([]rune(sum2)))
	}
}

// TestWriteMemoryIndexMasks 验证看板编辑 MEMORY.md 保存时也脱敏。
func TestWriteMemoryIndexMasks(t *testing.T) {
	l := testLayout(t)
	if err := WriteMemoryIndex(l, "proj-c", "记住 Key：sk-tgw-0123456789abcdef0123456789abcdef01234567"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(l.MemoryDir, "proj-c", "MEMORY.md"))
	if strings.Contains(string(raw), "sk-tgw-0123456789abcdef0123456789abcdef01234567") {
		t.Errorf("保存的 MEMORY.md 不得含 Key 明文：%s", raw)
	}
	// 再读回来：应看到掩码后的形态（保留前 7 位与末 4 位），而不是明文
	got, err := ReadMemoryIndex(l, "proj-c")
	if err != nil || !strings.Contains(got, "sk-tgw-…4567") {
		t.Errorf("读回的 MEMORY.md 应是掩码后的内容：%q err=%v", got, err)
	}
	if _, err := ReadMemoryIndex(l, "no-such"); err != nil {
		t.Errorf("没有记忆的项目读取应返回空且不报错：%v", err)
	}
}

func testLayout(t *testing.T) *Layout {
	t.Helper()
	l, err := ResolveWithBase(filepath.Clean(t.TempDir()), "")
	if err != nil {
		t.Fatal(err)
	}
	return l
}
