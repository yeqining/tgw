//go:build windows

package acceptance

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// statIdentity 读一个路径（不跟随重解析点）的身份：硬链接数与是不是重解析点（006 契约 10.7、10.9）。
// 自 internal/workertools/identity_windows.go 复制（T735 冻结检查锁定用，避免 acceptance 依赖 workertools）。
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
