//go:build windows

package agent

import (
	"os"
	"path/filepath"
	"strings"
)

// exeExt 是 Windows 上算作可执行的扩展名，按 PATHEXT 的常见顺序；空串表示无扩展名的文件也算。
var exeExt = []string{".exe", ".cmd", ".bat", ".ps1", ""}

// exeCandidates 返回目录 dir 下名为 name 的全部候选文件。
func exeCandidates(dir, name string) []string {
	out := make([]string, 0, len(exeExt))
	for _, ext := range exeExt {
		out = append(out, filepath.Join(dir, name+ext))
	}
	return out
}

// isExecutable 报告路径是否存在且是普通文件（Windows 不看权限位）。
func isExecutable(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

// sameInstall 报告两个候选路径是否属于同一个安装：Windows 上 npm 会在同一目录放下
// claude.cmd、claude.ps1、claude（无扩展名的 shell 脚本）三个文件，算同一个安装。
// 判定：目录相同且主名（去扩展名）相同。
func sameInstall(a, b string) bool {
	return strings.EqualFold(filepath.Dir(a), filepath.Dir(b)) &&
		strings.EqualFold(strings.TrimSuffix(filepath.Base(a), filepath.Ext(a)), strings.TrimSuffix(filepath.Base(b), filepath.Ext(b)))
}
