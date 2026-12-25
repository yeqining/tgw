package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"

	"tgw/internal/model"
)

// 两种桌面壳共用工作区。安装目录可能只读，普通命令行实例的环境变量也不应改变它。
func desktopSettings() (string, *model.ListenSettings, error) {
	base := os.Getenv("TGW_DESKTOP_HOME")
	if base == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return "", nil, err
		}
		base = filepath.Join(dir, "TGW Desktop")
	}
	if !filepath.IsAbs(base) {
		return "", nil, fmt.Errorf("TGW_DESKTOP_HOME 必须是绝对路径")
	}
	port := 8788
	if raw := os.Getenv("TGW_DESKTOP_PORT"); raw != "" {
		n, err := strconv.ParseUint(raw, 10, 16)
		if err != nil || n == 0 {
			return "", nil, fmt.Errorf("TGW_DESKTOP_PORT 应为 1 至 65535 的端口号")
		}
		port = int(n)
	}
	return filepath.Clean(base), &model.ListenSettings{Address: "127.0.0.1", Port: port}, nil
}

// desktopListener 在打开数据库或执行恢复前占用端口。冲突时不接管其他实例。
func desktopListener(settings *model.ListenSettings) (net.Listener, error) {
	return net.Listen("tcp4", net.JoinHostPort(settings.Address, strconv.Itoa(settings.Port)))
}

// 标准输入仅作生命周期信号。窗口退出或意外终止都会关闭管道，走已有的正常停机流程。
func monitorDesktop(parent io.Reader, stop context.CancelFunc) {
	_, _ = io.Copy(io.Discard, parent)
	stop()
}
