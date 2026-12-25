//go:build windows

package workertools

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// statIdentity 读一个路径（不跟随重解析点）的身份：卷序列号与文件索引（小写十六进制，`<vol>:<hi><lo>`）、
// 硬链接数与是不是重解析点（契约第 10.7、10.9 节）。
//
// 用 FILE_FLAG_OPEN_REPARSE_POINT 打开：读到的是重解析点本身，不是它指向的目标；于是工作根被换成
// 一个链接、或某个分量被换成链接，都能从身份或这个标志上看出来。
func statIdentity(path string) (id string, links int, reparse bool, err error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", 0, false, err
	}
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return "", 0, false, err
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return "", 0, false, err
	}
	reparse = info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	return fmt.Sprintf("%08x:%08x%08x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow), int(info.NumberOfLinks), reparse, nil
}

// atomicReplace 把同目录的临时文件改名覆盖目标（同卷替换）。经根句柄做，路径出不了工作根。
func atomicReplace(root *os.Root, tmp, target string) error {
	return root.Rename(tmp, target)
}

// IsReparse 报告路径本身是不是链接或 Windows 重解析点（不跟随链接目标）。会话目录核对用（T510）。
func IsReparse(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return true, nil
	}
	_, _, reparse, err := statIdentity(path)
	return reparse, err
}
