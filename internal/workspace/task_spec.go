package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"tgw/internal/model"
)

// SaveTaskSpec 仅新建规范。目录名由工作区计算，任何一层都不接受客户端传入的相对路径。
func SaveTaskSpec(cwd, title, content string) (string, error) {
	dir, err := model.NormalizeCwd(cwd)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", model.Invalid("工作目录不存在或无法打开")
	}
	defer root.Close()
	if err = root.Mkdir("specs", 0755); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	info, err := root.Lstat("specs")
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", model.Invalid("specs 必须是工作目录内的真实目录")
	}
	if strings.TrimSpace(slugify(title)) == "" {
		title = "task"
	}
	sub := NextSpecDirName(dir, title)
	if err = root.Mkdir(sub, 0755); err != nil {
		return "", err
	}
	path := filepath.Join(sub, "spec.md")
	f, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		root.Remove(sub)
		return "", err
	}
	_, writeErr := f.WriteString(content)
	if err = errors.Join(writeErr, f.Close()); err != nil {
		root.Remove(path)
		root.Remove(sub)
		return "", err
	}
	return filepath.ToSlash(path), nil
}
