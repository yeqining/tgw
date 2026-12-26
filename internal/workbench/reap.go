package workbench

import (
	"path/filepath"
	"runtime"
	"strings"
)

// samePath 比较两个路径是否指向同一个文件；Windows 的路径不区分大小写。
func samePath(a, b string) bool {
	norm := func(p string) string {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}
		p = filepath.Clean(p)
		if runtime.GOOS == "windows" {
			p = strings.ToLower(p)
		}
		return p
	}
	return norm(a) == norm(b)
}

// reapProcess 处理状态目录的锁文件里记着的进程（上次异常退出留下的侧车）。三种情况：
//   - 进程已经不在：无事可做；
//   - 是随包的 openworker-server，而且启动它的 TGW 进程已经不在：结束它（遗留侧车）；
//   - 其他：不碰，返回错误——它可能是另一个还在运行的 TGW 实例的工作台，或者根本是别的程序。
//
// 返回 nil 表示可以继续启动。reap_windows.go 与 reap_other.go 各给出实现。
