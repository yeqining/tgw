package workertools

import (
	"path/filepath"
	"strings"
)

// 路径规则（契约第 10.9 节）：参数里的相对路径怎么算合规、哪些名字排除、根怎么覆盖目标。
// 这里不碰文件系统；链接、重解析点与硬链接由 Engine 经根句柄逐段 Lstat 检查（engine.go）。

// rootSelf 是表示工作根自己的写法（只有 list / search 的 path 可以是它）。
const rootSelf = "."

// 排除的目录名（任何一段命中就整条路径不可用）。
var excludedDirNames = map[string]bool{
	".git": true, ".hg": true, ".svn": true, ".tgw": true, ".tmp": true, "node_modules": true,
}

// 排除的敏感文件名（小写比较）。.env.*、credentials*、id_rsa* 按前缀；*.pem / *.key 按后缀。
var excludedFileNames = map[string]bool{".env": true, ".npmrc": true, ".netrc": true}

// Windows 保留设备名（带扩展名也算：CON.txt 同样是设备）。
var deviceNames = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true, "com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true, "lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

// maxRelPath 是路径参数的字节上限。
const maxRelPath = 1024

// ValidateRelPath 校验一个相对工作根的路径；合规时返回它本身与空串，不合规时返回原因。
// allowRoot 为真时单独的 `.` 合法（列举与查询的根）。
func ValidateRelPath(p string, allowRoot bool) (string, string) {
	if p == "" {
		return "", "路径不能为空"
	}
	if len(p) > maxRelPath {
		return "", "路径太长"
	}
	if p != strings.TrimSpace(p) {
		return "", "路径首尾不能有空白"
	}
	if strings.ContainsAny(p, "\\\x00") {
		return "", "路径只能用以 / 分段的相对写法"
	}
	if p == rootSelf {
		if allowRoot {
			return p, ""
		}
		return "", "这里需要文件路径，不能是工作根"
	}
	if strings.HasPrefix(p, "/") {
		return "", "不接受绝对路径"
	}
	if strings.HasSuffix(p, "/") {
		return "", "路径不能以 / 结尾"
	}
	for _, seg := range strings.Split(p, "/") {
		if reason := segmentProblem(seg); reason != "" {
			return "", reason
		}
	}
	return p, ""
}

// segmentProblem 报告一个分段哪里不合规（合规返回空串）。
func segmentProblem(seg string) string {
	if seg == "" {
		return "路径里有空段"
	}
	if seg == "." || seg == ".." {
		return "路径里不能有 . 或 .. 段"
	}
	if strings.ContainsAny(seg, `:*?"<>|`) {
		return "路径里有非法字符"
	}
	for _, r := range seg {
		if r < 0x20 {
			return "路径里有控制字符"
		}
	}
	if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
		return "路径分段不能以点或空格结尾"
	}
	if deviceNames[deviceStem(seg)] {
		return "路径里有 Windows 设备名"
	}
	return ""
}

// deviceStem 取设备名比较用的词干：小写、第一个点之前（CON.txt 也是设备 CON）。
func deviceStem(seg string) string {
	s := strings.ToLower(seg)
	if i := strings.IndexByte(s, '.'); i >= 0 {
		return s[:i]
	}
	return s
}

// ExcludedName 报告一个名字是不是排除项（契约 10.9：版本控制、运行数据、缓存与敏感文件）。
func ExcludedName(name string, isDir bool) bool {
	n := strings.ToLower(strings.TrimSuffix(name, "."))
	if excludedDirNames[n] {
		return true
	}
	if isDir {
		return false
	}
	// 别的受管任务改文件时留下的临时文件（.tgw-<随机>.tmp）：不列举、不读写。
	if strings.HasPrefix(n, ".tgw-") && strings.HasSuffix(n, ".tmp") {
		return true
	}
	if excludedFileNames[n] || strings.HasPrefix(n, ".env.") || strings.HasPrefix(n, "credentials") || strings.HasPrefix(n, "id_rsa") {
		return true
	}
	return strings.HasSuffix(n, ".pem") || strings.HasSuffix(n, ".key")
}

// PathExcluded 报告一条已校验的相对路径里有没有排除项（任何目录段是排除名，或目标本身是敏感文件）。
// excludeAbs 是落在工作根之内、要按绝对路径排除的目录（例如 TGW 的运行数据目录）。
func PathExcluded(rootPath, rel string, isDir bool, excludeAbs []string) bool {
	if rel == rootSelf {
		return false
	}
	segs := strings.Split(rel, "/")
	for i, seg := range segs {
		last := i == len(segs)-1
		if ExcludedName(seg, !last || isDir) {
			return true
		}
	}
	if len(excludeAbs) == 0 {
		return false
	}
	abs := filepath.Clean(filepath.Join(rootPath, filepath.FromSlash(rel)))
	for _, ex := range excludeAbs {
		if ex == "" {
			continue
		}
		ex = filepath.Clean(ex)
		if samePathFold(abs, ex) || strings.HasPrefix(strings.ToLower(abs), strings.ToLower(ex)+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// CoversRoot 报告目录 root 是否覆盖路径 target（两者都是 ValidateRelPath 校验过的写法）。
// 根 `.` 覆盖一切；别的根按分段前缀、大小写不敏感（Windows 文件系统不区分大小写）；`. `（根自己）
// 只被根 `.` 覆盖。
func CoversRoot(root, target string) bool {
	if root == rootSelf {
		return true
	}
	if target == rootSelf {
		return false
	}
	r, t := strings.ToLower(root), strings.ToLower(target)
	return t == r || strings.HasPrefix(t, r+"/")
}

// InRoots 报告目标是否在某个根之内（按分段匹配，见 CoversRoot）。
func InRoots(roots []string, target string) bool {
	for _, r := range roots {
		if CoversRoot(r, target) {
			return true
		}
	}
	return false
}

// IsSubRoot 报告 child 是不是 parent 之下的真子目录（用于免批目录：它们不能是工作根本身，
// 且必须被写根覆盖，契约 10.7）。
func IsSubRoot(child, parent string) bool {
	if child == rootSelf || child == "" {
		return false
	}
	if parent == rootSelf {
		return true
	}
	return strings.HasPrefix(strings.ToLower(child), strings.ToLower(parent)+"/")
}

func samePathFold(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}
