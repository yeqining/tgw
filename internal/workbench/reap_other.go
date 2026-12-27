//go:build !windows

package workbench

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// reapProcess 的类 Unix 实现：可执行文件与父进程都从 /proc 读；没有 /proc 的系统上不回收，返回错误。
func reapProcess(pid int, want string) error {
	if !pidAlive(pid) {
		return nil
	}
	proc := filepath.Join("/proc", strconv.Itoa(pid))
	image, err := os.Readlink(filepath.Join(proc, "exe"))
	if err != nil {
		return fmt.Errorf("无法确认进程 %d 的可执行文件：%w", pid, err)
	}
	if !samePath(image, want) {
		return fmt.Errorf("%w（是 %s）", errNotSidecar, image)
	}
	parent, err := parentPID(proc)
	if err != nil {
		return err
	}
	if pidAlive(parent) {
		return errors.New("启动它的进程还在运行")
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		return err
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !pidAlive(pid) {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("结束进程之后它没有退出")
}

// parentPID 从 /proc/<pid>/status 读父进程号（PPid 一行）。
func parentPID(proc string) (int, error) {
	raw, err := os.ReadFile(filepath.Join(proc, "status"))
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "PPid:") {
			n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "PPid:")))
			return n, err
		}
	}
	return 0, errors.New("status 里没有 PPid")
}

func pidAlive(pid int) bool {
	return pid > 0 && syscall.Kill(pid, 0) == nil
}
