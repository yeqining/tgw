//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// acquireInstance 在非 Windows 系统上用一个带进程号的锁文件保证单实例；
// 文件里记录的进程已经不存在时，认为锁是上次崩溃留下的，可以接管。
func acquireInstance(dataDir string) (release func(), err error) {
	path := filepath.Join(dataDir, "tgw.lock")
	raw, err := os.ReadFile(path)
	if err == nil {
		pid, convErr := strconv.Atoi(string(raw))
		if convErr == nil && pid != os.Getpid() {
			if p, _ := os.FindProcess(pid); p != nil && p.Signal(syscall.Signal(0)) == nil {
				return nil, errors.New("已有一个实例在运行（pid " + strconv.Itoa(pid) + "）")
			}
		}
	}
	if err := os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return nil, fmt.Errorf("写入锁文件失败：%w", err)
	}
	return func() { os.Remove(path) }, nil
}
