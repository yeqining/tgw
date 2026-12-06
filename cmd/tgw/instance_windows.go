//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	procCreateMutexW = kernel32.NewProc("CreateMutexW")
	procCloseHandle  = kernel32.NewProc("CloseHandle")
	errAlreadyExists = syscall.Errno(183) // ERROR_ALREADY_EXISTS
)

// acquireInstance 用一个以数据目录命名的命名互斥量保证同一个数据目录只有一个实例。
// 互斥量由操作系统持有，进程退出（包括崩溃）时自动释放，不会留下需要人工清理的锁文件。
func acquireInstance(dataDir string) (release func(), err error) {
	sum := sha256.Sum256([]byte(dataDir))
	name := utf16.Encode([]rune(`Local\TGW-` + hex.EncodeToString(sum[:8])))
	h, _, e := procCreateMutexW.Call(0, 1, uintptr(unsafe.Pointer(&name[0])))
	if h == 0 {
		return nil, fmt.Errorf("创建互斥量失败：%v", e)
	}
	if e == errAlreadyExists {
		procCloseHandle.Call(h)
		return nil, errors.New("已有一个实例在运行")
	}
	return func() { procCloseHandle.Call(h) }, nil
}
