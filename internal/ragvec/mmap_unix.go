//go:build darwin || linux || freebsd || netbsd || openbsd

package ragvec

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// 本文件是 Unix 类系统下的只读内存映射封装（plan.md 2.1 节）。

type platformMapping struct {
	data []byte
}

func mapFileReadOnly(path string, expectedSize int64) (*platformMapping, error) {
	if expectedSize <= 0 {
		return nil, fmt.Errorf("映射长度必须大于 0，得到 %d", expectedSize)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if fi.Size() != expectedSize {
		return nil, fmt.Errorf("向量文件长度不符：实际 %d 字节，期望 %d 字节", fi.Size(), expectedSize)
	}
	data, err := unix.Mmap(int(f.Fd()), 0, int(expectedSize), unix.PROT_READ, unix.MAP_SHARED)
	if err != nil {
		return nil, fmt.Errorf("mmap 失败：%w", err)
	}
	return &platformMapping{data: data}, nil
}

func (m *platformMapping) close() error {
	if m == nil || m.data == nil {
		return nil
	}
	err := unix.Munmap(m.data)
	m.data = nil
	return err
}
