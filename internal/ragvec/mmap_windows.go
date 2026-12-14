//go:build windows

package ragvec

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 本文件是 Windows 下的只读内存映射封装（plan.md 2.1 节）。
// 映射视图指向操作系统页缓存；取消映射前不允许截断或删除底层文件（data-model.md 2.5.1 节）。

type platformMapping struct {
	file    *os.File
	mapping windows.Handle
	addr    uintptr
	data    []byte
}

// sliceHeader 是运行时的切片头表示，仅用于把 MapViewOfFile 返回的地址包成 []byte。
type sliceHeader struct {
	Data uintptr
	Len  int
	Cap  int
}

func mapFileReadOnly(path string, expectedSize int64) (*platformMapping, error) {
	if expectedSize <= 0 {
		return nil, fmt.Errorf("映射长度必须大于 0，得到 %d", expectedSize)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if fi.Size() != expectedSize {
		f.Close()
		return nil, fmt.Errorf("向量文件长度不符：实际 %d 字节，期望 %d 字节", fi.Size(), expectedSize)
	}
	maxHigh := uint32(uint64(expectedSize) >> 32)
	maxLow := uint32(uint64(expectedSize) & 0xffffffff)
	h, err := windows.CreateFileMapping(windows.Handle(f.Fd()), nil, windows.PAGE_READONLY, maxHigh, maxLow, nil)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("CreateFileMapping 失败：%w", err)
	}
	addr, err := windows.MapViewOfFile(h, windows.FILE_MAP_READ, 0, 0, uintptr(expectedSize))
	if err != nil {
		windows.CloseHandle(h)
		f.Close()
		return nil, fmt.Errorf("MapViewOfFile 失败：%w", err)
	}
	hdr := sliceHeader{Data: addr, Len: int(expectedSize), Cap: int(expectedSize)}
	data := *(*[]byte)(unsafe.Pointer(&hdr))
	return &platformMapping{file: f, mapping: h, addr: addr, data: data}, nil
}

func (m *platformMapping) close() error {
	if m == nil {
		return nil
	}
	var firstErr error
	if m.addr != 0 {
		if err := windows.UnmapViewOfFile(m.addr); err != nil && firstErr == nil {
			firstErr = err
		}
		m.addr = 0
		m.data = nil
	}
	if m.mapping != 0 {
		if err := windows.CloseHandle(m.mapping); err != nil && firstErr == nil {
			firstErr = err
		}
		m.mapping = 0
	}
	if m.file != nil {
		if err := m.file.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		m.file = nil
	}
	return firstErr
}
