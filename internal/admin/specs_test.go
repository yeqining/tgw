package admin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestReadBoundedFileUTF8Safe(t *testing.T) {
	dir := t.TempDir()

	// 空文件
	emptyPath := filepath.Join(dir, "empty.md")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readBoundedFile(emptyPath, 16)
	if err != nil || got != "" {
		t.Fatalf("空文件应返回空串：got=%q err=%v", got, err)
	}

	// 中文每个字 3 字节：5 个汉字共 15 字节，截断上限设为 10 字节（恰好落在第 4 个汉字内部）
	cnPath := filepath.Join(dir, "cn.md")
	if err := os.WriteFile(cnPath, []byte("规格文档内容"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = readBoundedFile(cnPath, 10)
	if err != nil {
		t.Fatalf("读取中文文件失败：%v", err)
	}
	if !utf8.ValidString(got) {
		t.Errorf("截断后的预览文本不应包含损坏的 UTF-8 字节：%q", got)
	}
	if !strings.HasPrefix(got, "规格文") {
		t.Errorf("截断后应保留完整汉字前缀「规格文」：%q", got)
	}
	if !strings.Contains(got, "预览已截断") {
		t.Errorf("超限时应附带截断提示：%q", got)
	}
}
