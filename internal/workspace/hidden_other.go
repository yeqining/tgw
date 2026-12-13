//go:build !windows

package workspace

import (
	"path/filepath"
	"strings"
)

// SetHidden 在非 Windows 平台是空操作：那里以「.」前缀作为隐藏约定。
func SetHidden(string) error { return nil }

// IsHidden 按文件名是否以「.」开头判定隐藏。
func IsHidden(path string) bool {
	return strings.HasPrefix(filepath.Base(path), ".")
}
