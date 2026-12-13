package cli

import (
	"path/filepath"
	"strings"
)

// 本文件是命令行侧的项目匹配（规格 FR-204）：`tgw task submit` 不带 --project 时，
// 按任务的工作目录自动找到它所属的已登记项目。

// projectRef 是看板接口 /api/projects 返回的一个项目（只取命令行用得到的字段）。
type projectRef struct {
	ID   int64  `json:"id"`
	UUID string `json:"uuid"`
	Name string `json:"name"`
	Cwd  string `json:"cwd"`
}

// matchProject 在已登记的项目里找出包含 cwd 的那一个：项目的目录是 cwd 的祖先目录（含相等）。
// 多个项目都包含它时（项目可以嵌套登记）取路径最长的那个——最贴近的具体。
// 没有命中返回 0。
//
// 只比较规范化后的路径，不访问文件系统：目录可能通过符号链接进入，比较真实路径会把
// 「使用者眼里的位置」换成别的地方，反而对不上登记时写的路径。
func matchProject(cwd string, projects []projectRef) int64 {
	target := cleanPath(cwd)
	if target == "" {
		return 0
	}
	var best int64
	var bestLen int
	for _, p := range projects {
		if !containsDir(p.Cwd, target) {
			continue
		}
		if n := len(cleanPath(p.Cwd)); best == 0 || n > bestLen {
			best, bestLen = p.ID, n
		}
	}
	return best
}

// containsDir 报告 dir 是否是路径 path 的祖先目录（或就是它本身）。
func containsDir(dir, path string) bool {
	d, p := cleanPath(dir), cleanPath(path)
	if d == "" || p == "" {
		return false
	}
	if d == p {
		return true
	}
	// 必须落在目录分隔符上：/code/repo 是 /code/repo/src 的祖先，但不是 /code/repository 的祖先
	return strings.HasPrefix(p, d+string(filepath.Separator))
}

// cleanPath 把路径规范成适合比较的形式：绝对化、Clean、统一分隔符；Windows 下不区分大小写。
func cleanPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	if filepath.Separator == '\\' {
		p = strings.ToLower(p)
	}
	return p
}
