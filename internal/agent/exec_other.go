//go:build !windows

package agent

import (
	"os"
	"path/filepath"
)

// exeCandidates 返回目录 dir 下名为 name 的候选文件（Unix 只有裸名）。
func exeCandidates(dir, name string) []string {
	return []string{filepath.Join(dir, name)}
}

// isExecutable 报告路径是否存在、是普通文件且有执行位。
func isExecutable(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0o111 != 0
}

// sameInstall 报告两个候选路径是否属于同一个安装：Unix 上同名同目录即同一个。
func sameInstall(a, b string) bool {
	return filepath.Clean(a) == filepath.Clean(b)
}
