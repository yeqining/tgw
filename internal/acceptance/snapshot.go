// Package acceptance 核对交付版本并运行冻结的检查预设。只返回证据，不写任务状态。
package acceptance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	maxEntries = 50000
	maxBytes   = 512 << 20
)

var (
	errRead    = errors.New("无法完整读取交付文件，请检查目录权限和文件状态")
	errChanged = errors.New("交付文件已变化，请重新交付后再验收")
	errCopy    = errors.New("无法创建检查副本，请检查临时目录及剩余空间")
	errLimit   = errors.New("交付目录超过 5 万项或 512 MiB，请缩小工作目录")
	errSpecial = errors.New("交付目录含链接或特殊文件，无法固定交付版本")
)

// 过滤按文件名生效，版本计算和副本复制共用同一条路径。
func excluded(name string, dir bool) bool {
	name = strings.ToLower(name)
	switch name {
	case ".git", ".svn", ".hg", ".tgw", ".tmp", ".tgw-bootstrap.json",
		".codex", ".claude", ".workbuddy", ".research-scratch", ".e2e-data",
		".ssh", ".aws", ".gnupg", ".netrc", ".npmrc", ".pypirc", "credentials.json",
		".env", "id_rsa", "id_ed25519", "id_ecdsa", "id_dsa", "secrets.json":
		return true
	}
	if dir {
		switch name {
		case "node_modules", ".venv", "venv", "__pycache__", ".cache", ".pytest_cache",
			".mypy_cache", ".next", ".turbo", ".idea", "build", "dist", "target",
			"coverage", "test-results", "playwright-report":
			return true
		}
		return strings.HasPrefix(name, ".git-backup-")
	}
	switch filepath.Ext(name) {
	case ".key", ".pem", ".p12", ".pfx", ".jks", ".log", ".exe", ".exe~", ".pyc", ".tsbuildinfo":
		return true
	}
	return strings.HasPrefix(name, ".env.") || strings.HasPrefix(name, "tgw.db")
}

// Excluded 报告一个名字是否属于交付范围里的排除项（excluded 的导出入口）：受管任务的必交文件
// 不得落入这些名字（契约第 10.7 节）。
func Excluded(name string, dir bool) bool {
	return excluded(name, dir)
}

// Fingerprint 为交付范围内的相对路径、执行位、长度和内容生成稳定摘要。
func Fingerprint(ctx context.Context, cwd string) (string, error) {
	return snapshot(ctx, cwd, nil, "")
}

// FingerprintWithFiles 在计算整体摘要的同一次读取中比对必交文件，防止把收尾后替换的内容登记为引擎交付。
func FingerprintWithFiles(ctx context.Context, cwd string, files []ListEntry) (string, error) {
	if len(files) == 0 {
		return Fingerprint(ctx, cwd)
	}
	required := make(map[string]string, len(files))
	for _, f := range files {
		required[fileKey(f.Path)] = f.Digest
	}
	return checkedSnapshot(ctx, cwd, nil, "", required)
}

func fileKey(name string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(name)
	}
	return name
}

// snapshot 顺序读取源文件，可选地将同一份字节流复制到新目录。
// output 只供检查结束后的副本复核使用，本轮新生成的报告不属于输入。
func snapshot(ctx context.Context, cwd string, dst *os.Root, output string) (string, error) {
	return checkedSnapshot(ctx, cwd, dst, output, nil)
}

func checkedSnapshot(ctx context.Context, cwd string, dst *os.Root, output string, required map[string]string) (string, error) {
	src, err := os.OpenRoot(cwd)
	if err != nil {
		return "", errRead
	}
	defer src.Close()
	digest := sha256.New()
	buffer := make([]byte, 128<<10)
	remaining := int64(maxBytes)
	entries := 0
	err = fs.WalkDir(src.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) (result error) {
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
		rel := filepath.FromSlash(name)
		if entry.IsDir() {
			if dst != nil && dst.Mkdir(rel, 0700) != nil {
				return errCopy
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return errSpecial
		}
		if rel == output {
			return nil
		}
		file, err := src.Open(rel)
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
		executable := info.Mode().Perm() & 0111
		fmt.Fprintf(digest, "%d:%s:%d:%d:", len(name), name, executable, info.Size())
		var writer io.Writer = digest
		if dst != nil {
			copyFile, err := dst.OpenFile(rel, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600|executable)
			if err != nil {
				return errCopy
			}
			writer = io.MultiWriter(digest, copyFile)
			defer func() {
				if copyFile.Close() != nil && result == nil {
					result = errCopy
				}
			}()
		}
		var content hash.Hash
		var key string
		if len(required) > 0 {
			key = fileKey(name)
			if _, ok := required[key]; ok {
				content = sha256.New()
				writer = io.MultiWriter(writer, content)
			}
		}
		// 文件增长时最多多读取 1 字节，避免持续追加导致永远读不到尾部。
		n, err := io.CopyBuffer(writer, io.LimitReader(file, info.Size()+1), buffer)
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
		if content != nil {
			if hex.EncodeToString(content.Sum(nil)) != required[key] {
				return errChanged
			}
			delete(required, key)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if len(required) != 0 {
		return "", errChanged
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}
