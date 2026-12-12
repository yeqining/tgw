//go:build !windows

package taskexec

import (
	"errors"
	"os"
	"syscall"
)

// alive 报告 pid 的进程是否还在运行（Unix：信号 0 探测；ESRCH 表示不存在，EPERM 表示存在但无权限）。
func alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = p.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}
