package acceptance

// 交付范围内的文件清单（006 契约 11.2 的调试快照）：范围、排除规则与上限与 Fingerprint 相同，
// 只是逐个文件返回内容摘要而不是合成一个版本号。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// ListEntry 是交付范围内的一个普通文件：规范相对路径（`/` 分隔）与内容的 SHA-256。
type ListEntry struct {
	Path   string
	Digest string
}

// List 按与 Fingerprint 相同的范围与上限列出交付范围内的全部普通文件（不复制），按路径排序。
func List(ctx context.Context, cwd string) ([]ListEntry, error) {
	src, err := os.OpenRoot(cwd)
	if err != nil {
		return nil, errRead
	}
	defer src.Close()
	var out []ListEntry
	buffer := make([]byte, 128<<10)
	remaining := int64(maxBytes)
	entries := 0
	err = fs.WalkDir(src.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return errRead
		}
		if name == "." {
			return nil
		}
		if excluded(entry.Name(), entry.IsDir()) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		entries++
		if entries > maxEntries {
			return errLimit
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return errSpecial
		}
		file, err := src.Open(filepath.FromSlash(name))
		if err != nil {
			return errRead
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return errRead
		}
		if !info.Mode().IsRegular() {
			return errSpecial
		}
		if info.Size() > remaining {
			return errLimit
		}
		remaining -= info.Size()
		sum := sha256.New()
		// 文件增长时最多多读取 1 字节，避免持续追加导致永远读不到尾部。
		n, err := io.CopyBuffer(sum, io.LimitReader(file, info.Size()+1), buffer)
		if err != nil {
			return errRead
		}
		end, err := file.Stat()
		if err != nil {
			return errRead
		}
		if n != info.Size() || end.Size() != info.Size() || !end.ModTime().Equal(info.ModTime()) {
			return errChanged
		}
		out = append(out, ListEntry{Path: name, Digest: hex.EncodeToString(sum.Sum(nil))})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
