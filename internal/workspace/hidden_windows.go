//go:build windows

package workspace

import (
	"golang.org/x/sys/windows"
)

// SetHidden 给目录设置 FILE_ATTRIBUTE_HIDDEN（规格 FR-218）。
// 保留原有的其他属性位，只在它们之上加隐藏位。
func SetHidden(path string) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return err
	}
	if attrs&windows.FILE_ATTRIBUTE_HIDDEN != 0 {
		return nil
	}
	return windows.SetFileAttributes(p, attrs|windows.FILE_ATTRIBUTE_HIDDEN)
}

// IsHidden 报告目录当前是否带隐藏属性。
func IsHidden(path string) bool {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return false
	}
	return attrs&windows.FILE_ATTRIBUTE_HIDDEN != 0
}
