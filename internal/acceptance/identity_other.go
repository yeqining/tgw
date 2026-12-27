//go:build !windows

package acceptance

import (
	"fmt"
	"os"
	"syscall"
)

// statIdentity 是非 Windows 下的同一件事（自 internal/workertools/identity_other.go 复制，T735）：
// 重解析点在别的系统上对应符号链接，由调用方的 Lstat 模式判断，这里恒为假。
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
