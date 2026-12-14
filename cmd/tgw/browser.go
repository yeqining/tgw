package main

import (
	"fmt"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
)

// envNoBrowser 为真值（1 / true / yes / on）时，启动后不自动打开浏览器。
const envNoBrowser = "TGW_NO_BROWSER"

// shouldOpenBrowser 判断本次启动是否应当自动打开默认浏览器（规格 FR-039）。
func shouldOpenBrowser(noBrowserFlag bool, envVal string) bool {
	if noBrowserFlag {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(envVal)) {
	case "1", "true", "yes", "on":
		return false
	default:
		return true
	}
}

// openBrowserCommand 构造在指定平台上用默认浏览器打开 targetURL 的命令。
// 只允许 http / https 地址，避免把非预期的协议或参数交给系统启动器。
func openBrowserCommand(goos, targetURL string) (*exec.Cmd, error) {
	u, err := url.Parse(strings.TrimSpace(targetURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("无效的看板地址：%q", targetURL)
	}
	clean := u.String()
	switch goos {
	case "windows":
		// rundll32 url.dll,FileProtocolHandler 不弹黑框，也不经 cmd.exe 解析元字符。
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", clean), nil
	case "darwin":
		return exec.Command("open", clean), nil
	default:
		return exec.Command("xdg-open", clean), nil
	}
}

// openBrowser 异步拉起系统默认浏览器访问看板；拉起成功后后台回收子进程句柄。
func openBrowser(targetURL string) error {
	cmd, err := openBrowserCommand(runtime.GOOS, targetURL)
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
