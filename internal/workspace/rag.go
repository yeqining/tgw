package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"tgw/internal/model"
)

// 本文件是本地知识库的文件管理（specs/003-project-workspace spec.md FR-233、FR-235）。
// 文档落在 rag/<项目UUID>/ 或 rag/global/；正文与全文索引在数据库里（internal/store/rag.go）。

// MaxRAGFileBytes 是单篇知识库文档的大小上限（5MB，FR-233）。
const MaxRAGFileBytes = 5 << 20

// RAGFile 是一篇知识库文档在磁盘上的信息。
type RAGFile struct {
	// RelPath 是相对知识库根目录（rag/）的路径：项目库是 <uuid>/<文件名>，全局库是 global/<文件名>。
	RelPath   string
	SizeBytes int64
}

// ragDir 返回一个项目（或全局库）的知识库目录。
func ragDir(l *Layout, projectUUID string) (string, error) {
	if projectUUID == "" || projectUUID == GlobalRAG {
		return filepath.Join(l.RAGDir, GlobalRAG), nil
	}
	if err := checkDirName(projectUUID); err != nil {
		return "", err
	}
	return filepath.Join(l.RAGDir, projectUUID), nil
}

// cleanFileName 检查上传的文件名能否安全地当作单段名字落盘。知识库不分子目录：
// 带任何路径分隔符的名字一律拒绝，而不是悄悄截成最后一段（拒绝比改名更明确，也不会与已有文件撞名）。
func cleanFileName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if strings.ContainsAny(name, `/\`) {
		return "", fmt.Errorf("文件名「%s」不能包含路径分隔符", name)
	}
	// Windows 下这些字符不能出现在文件名里
	if strings.ContainsAny(name, "\x00:*?\"<>|") {
		return "", fmt.Errorf("文件名「%s」包含不允许的字符", name)
	}
	name = strings.Trim(name, ". ")
	if name == "" {
		return "", fmt.Errorf("文件名不能为空")
	}
	if len(name) > 200 {
		return "", fmt.Errorf("文件名过长（最多 200 字节）")
	}
	return name, nil
}

// SaveRAGFile 把一篇文档写进项目的知识库目录，同名覆盖。返回绝对路径。
func SaveRAGFile(l *Layout, projectUUID, name, content string) (string, error) {
	clean, err := cleanFileName(name)
	if err != nil {
		return "", model.Invalid("%s", err.Error())
	}
	if int64(len(content)) > MaxRAGFileBytes {
		return "", ErrTooLarge
	}
	dir, err := ragDir(l, projectUUID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("创建知识库目录失败：%w", err)
	}
	p := filepath.Join(dir, clean)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		return "", fmt.Errorf("写入知识库文件失败：%w", err)
	}
	return p, nil
}

// ListRAGFiles 列出一个项目知识库里的文档，按名字升序。
func ListRAGFiles(l *Layout, projectUUID string) ([]RAGFile, error) {
	dir, err := ragDir(l, projectUUID)
	if err != nil {
		return nil, err
	}
	relPrefix := GlobalRAG
	if projectUUID != "" && projectUUID != GlobalRAG {
		relPrefix = projectUUID
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []RAGFile
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, RAGFile{RelPath: filepath.ToSlash(filepath.Join(relPrefix, e.Name())), SizeBytes: info.Size()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RelPath < out[j].RelPath })
	return out, nil
}

// ReadRAGFile 读取一篇文档的正文。
func ReadRAGFile(l *Layout, projectUUID, name string) (string, error) {
	clean, err := cleanFileName(name)
	if err != nil {
		return "", err
	}
	dir, err := ragDir(l, projectUUID)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(filepath.Join(dir, clean))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// DeleteRAGFile 删除一篇文档的磁盘文件；不存在时返回 os.ErrNotExist。
func DeleteRAGFile(l *Layout, projectUUID, name string) error {
	clean, err := cleanFileName(name)
	if err != nil {
		return err
	}
	dir, err := ragDir(l, projectUUID)
	if err != nil {
		return err
	}
	err = os.Remove(filepath.Join(dir, clean))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return os.ErrNotExist
		}
		return err
	}
	return nil
}
