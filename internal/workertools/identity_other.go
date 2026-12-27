//go:build !windows

package workertools

import (
	"fmt"
	"os"
	"syscall"
)

// statIdentity 是非 Windows 下的同一件事（只在别的系统上编译；本机是 Windows，测试都在 Windows 上跑）。
// 重解析点在别的系统上对应符号链接，由 Lstat 的模式判断，这里恒为假。
func statIdentity(path string) (id string, links int, reparse bool, err error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return "", 0, false, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return "", 0, false, fmt.Errorf("取不到文件身份：%s", path)
	}
	return fmt.Sprintf("%x:%x", uint64(st.Dev), uint64(st.Ino)), int(st.Nlink), false, nil
}

// atomicReplace 把同目录的临时文件改名覆盖目标（同卷替换）。
func atomicReplace(root *os.Root, tmp, target string) error {
	return root.Rename(tmp, target)
}

// IsReparse 报告路径本身是不是链接或重解析点（不跟随链接目标）。会话目录核对用（T510）。
func IsReparse(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	return fi.Mode()&os.ModeSymlink != 0, nil
}
