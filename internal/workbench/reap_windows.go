//go:build windows

package workbench

import (
	"errors"
	"fmt"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// reapProcess 的 Windows 实现：可执行文件用 QueryFullProcessImageName 取，父进程用进程快照取。
func reapProcess(pid int, want string) error {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return nil // 没有这个进程
		}
		return err
	}
	defer windows.CloseHandle(h)
	if event, err := windows.WaitForSingleObject(h, 0); err == nil && event == windows.WAIT_OBJECT_0 {
		return nil // 已经退出，只是句柄还被别人开着
	}
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return err
	}
	image := windows.UTF16ToString(buf[:n])
	if !samePath(image, want) {
		return fmt.Errorf("%w（是 %s）", errNotSidecar, image)
	}
	parent, err := parentPID(pid)
	if err != nil {
		return err
	}
	if pidAlive(parent) {
		return errors.New("启动它的进程还在运行")
	}
	if err := windows.TerminateProcess(h, 1); err != nil {
		return err
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		event, err := windows.WaitForSingleObject(h, 250)
		if err == nil && event == windows.WAIT_OBJECT_0 {
			return nil
		}
	}
	return errors.New("结束进程之后它没有退出")
}

// parentPID 用进程快照找出 pid 的父进程号；快照里没有这个进程时返回 0。
func parentPID(pid int) (int, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(snap)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return 0, err
	}
	for {
		if entry.ProcessID == uint32(pid) {
			return int(entry.ParentProcessID), nil
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			return 0, nil
		}
	}
}

// pidAlive 报告进程是否还在运行（已经退出、只是句柄没释放的进程算不在）。
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	event, err := windows.WaitForSingleObject(h, 0)
	return err == nil && uint32(event) == uint32(windows.WAIT_TIMEOUT)
}
