package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRAGFiles 验证知识库文件落盘（FR-233、FR-235）：文件进 rag/<uuid>/ 或 rag/global/，
// 文件名经安全处理，拒绝逃出根目录与超限文件，删除时目录里不留残余。
func TestRAGFiles(t *testing.T) {
	l := testLayout(t)
	p, err := SaveRAGFile(l, "proj-r", "../../evil.md", "# 标题\n\n正文内容")
	if err == nil {
		t.Fatalf("逃出根目录的文件名应被拒绝：%s", p)
	}
	p, err = SaveRAGFile(l, "proj-r", "规范 说明.md", "# 标题\n\n正文内容")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(l.RAGDir, "proj-r", "规范 说明.md")
	if p != want {
		t.Errorf("文件应落在 rag/<uuid>/ 下：got=%q want=%q", p, want)
	}
	if _, err := os.Stat(p); err != nil {
		t.Errorf("文件应已写入：%v", err)
	}
	// 全局库
	gp, err := SaveRAGFile(l, GlobalRAG, "通用.md", "通用规范")
	if err != nil || gp != filepath.Join(l.RAGDir, GlobalRAG, "通用.md") {
		t.Errorf("全局文档应落在 rag/global/：%q err=%v", gp, err)
	}
	// 同名覆盖
	if _, err := SaveRAGFile(l, "proj-r", "规范 说明.md", "新内容"); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(p); string(raw) != "新内容" {
		t.Errorf("同名文件应被覆盖：%s", raw)
	}
	// 文档索引
	docs, err := ListRAGFiles(l, "proj-r")
	if err != nil || len(docs) != 1 || docs[0].RelPath != "proj-r/规范 说明.md" || docs[0].SizeBytes != int64(len("新内容")) {
		t.Errorf("文档索引不符：%+v err=%v", docs, err)
	}
	if docs, _ := ListRAGFiles(l, "no-such"); len(docs) != 0 {
		t.Errorf("没有文档的项目应返回空：%+v", docs)
	}
	// 超限：单文件上限 5MB
	if _, err := SaveRAGFile(l, "proj-r", "大文件.md", strings.Repeat("x", MaxRAGFileBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("超过上限的文件应报 ErrTooLarge，得到 %v", err)
	}
	if _, err := os.Stat(filepath.Join(l.RAGDir, "proj-r", "大文件.md")); !os.IsNotExist(err) {
		t.Errorf("超限文件不应落盘：%v", err)
	}
	// 删除
	if err := DeleteRAGFile(l, "proj-r", "规范 说明.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Errorf("删除后文件不应还在：%v", err)
	}
	if err := DeleteRAGFile(l, "proj-r", "不存在.md"); err == nil {
		t.Errorf("删除不存在的文件应报错")
	}
	if err := DeleteRAGFile(l, "proj-r", "../evil.md"); err == nil {
		t.Errorf("删除时逃出根目录应被拒绝")
	}
}
