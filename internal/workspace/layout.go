package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// 本文件是 v0.3 的工作区目录布局（specs/003-project-workspace/data-model.md 第 1 节）。
//
// 默认模式下，tgw.exe 同级生成两个隐藏目录：
//   - .tgw/  持久数据：db（数据库与主密钥）、logs（运行日志）、memory（项目会话记忆）、
//     rag（本地知识库）、agents（agent 的隔离配置目录）
//   - .tmp/  可随时清理的缓存：按项目 UUID 分子目录（attachments 与 runs），无项目的在 _unassigned
//
// 显式指定 --data-dir 或 TGW_DATA_DIR 时保持 v0.1/v0.2 的兼容布局（库在根下），供测试、演练与多实例使用。

const (
	// TgwDirName 是默认数据根目录的名字。
	TgwDirName = ".tgw"
	// TmpDirName 是默认缓存根目录的名字。
	TmpDirName = ".tmp"
	// Unassigned 是无项目任务在 memory 与 tmp 下的目录名。
	Unassigned = "_unassigned"
	// GlobalRAG 是全局知识库的目录名。
	GlobalRAG = "global"
	// LegacyDataDir 是 v0.1/v0.2 的默认数据目录名，首次启动时把它的库复制到 .tgw/db。
	LegacyDataDir = "data"
)

// ErrOutsideRoot 表示相对路径解析后逃出了根目录。
var ErrOutsideRoot = errors.New("路径超出允许的范围")

// ErrTooLarge 表示文件超过大小上限。
var ErrTooLarge = errors.New("文件超过大小上限")

// Bootstrap 是引导文件的内容（specs/003 contracts 第 7 节）。
type Bootstrap struct {
	DataRoot string `json:"dataRoot"`
	TmpRoot  string `json:"tmpRoot"`
}

// BootstrapFile 是引导文件的名字：使用者在「系统配置」里改过目录路径后生成，保存自定义路径。
const BootstrapFile = ".tgw-bootstrap.json"

// Layout 是解析后的工作区布局。字段全部是绝对路径。
type Layout struct {
	// ExeDir 是 tgw.exe 所在目录（默认布局的基准）。
	ExeDir string
	// TgwDir 是数据根目录（默认 <ExeDir>/.tgw）。
	TgwDir string
	// TmpDir 是缓存根目录（默认 <ExeDir>/.tmp）。
	TmpDir string
	// DBDir 存放 tgw.db 与 master.key。
	DBDir string
	// LogsDir 存放 tgw.log。
	LogsDir string
	// MemoryDir 存放按项目分的会话记忆。
	MemoryDir string
	// RAGDir 存放本地知识库文档。
	RAGDir string
	// AgentsDir 存放各 agent 的隔离配置目录。
	AgentsDir string
	// Overridden 表示布局来自显式的 --data-dir / TGW_DATA_DIR（兼容模式）。
	Overridden bool
	// MigratedFrom 非空表示本次启动从该旧数据目录复制迁移过库文件。
	MigratedFrom string

	// mu 保护运行期间可能被系统配置页修改的 TmpDir（FR-223）。
	mu sync.RWMutex
}

// Resolve 解析当前进程的工作区布局（生产入口）。
func Resolve(dataDirFlag string) (*Layout, error) {
	return ResolveWithBase(ResolveExeDir(), dataDirFlag)
}

// ResolveExeDir 返回可执行文件所在目录；拿不到或位于临时构建目录时回退到当前工作目录。
// go run 会把程序构建到 GOTMPDIR 下再执行，此时把 .tgw 建在那里会在缓存被清后丢失。
func ResolveExeDir() string {
	exe, err := os.Executable()
	if err == nil {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		dir := filepath.Dir(exe)
		if !inTempBuildDir(dir) {
			return dir
		}
	}
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return wd
}

// inTempBuildDir 报告 dir 是否位于临时目录或 go-build 缓存里（go run / go test 的产物）。
func inTempBuildDir(dir string) bool {
	clean := strings.ToLower(filepath.ToSlash(dir))
	if strings.Contains(clean, "/go-build") {
		return true
	}
	for _, env := range []string{"TEMP", "TMP", "TMPDIR"} {
		v := os.Getenv(env)
		if v == "" {
			continue
		}
		root := strings.ToLower(filepath.ToSlash(v))
		if strings.HasPrefix(clean+"/", root+"/") {
			return true
		}
	}
	return false
}

// ResolveWithBase 以 base 为基准目录解析布局。dataDirFlag 非空时进入兼容模式。
// 负责创建全部目录、设置隐藏属性、读取引导文件与执行旧数据迁移。
func ResolveWithBase(base, dataDirFlag string) (*Layout, error) {
	base, err := filepath.Abs(base)
	if err != nil {
		return nil, fmt.Errorf("解析工作区基准目录失败：%w", err)
	}
	if dataDirFlag != "" {
		return resolveCompat(dataDirFlag)
	}
	boot, _, err := ReadBootstrap(base)
	if err != nil {
		return nil, err
	}
	l := &Layout{ExeDir: base}
	l.TgwDir = filepath.Join(base, TgwDirName)
	l.TmpDir = filepath.Join(base, TmpDirName)
	if boot.DataRoot != "" {
		l.TgwDir = boot.DataRoot
	}
	if boot.TmpRoot != "" {
		l.TmpDir = boot.TmpRoot
	}
	l.fillSubDirs()
	if err := ensureLayoutDirs(l); err != nil {
		return nil, err
	}
	l.MigratedFrom = migrateLegacyData(base, l.DBDir)
	return l, nil
}

// resolveCompat 是显式 --data-dir 的兼容布局：库与日志在根下，其余为子目录。
func resolveCompat(dataDir string) (*Layout, error) {
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("解析数据目录失败：%w", err)
	}
	l := &Layout{
		ExeDir:     filepath.Dir(abs),
		TgwDir:     abs,
		TmpDir:     filepath.Join(abs, TmpDirName),
		Overridden: true,
	}
	l.fillSubDirs()
	l.DBDir = abs
	l.LogsDir = abs
	if err := ensureLayoutDirs(l); err != nil {
		return nil, err
	}
	return l, nil
}

// fillSubDirs 按默认布局的规则填上各功能子目录。
func (l *Layout) fillSubDirs() {
	l.DBDir = filepath.Join(l.TgwDir, "db")
	l.LogsDir = filepath.Join(l.TgwDir, "logs")
	l.MemoryDir = filepath.Join(l.TgwDir, "memory")
	l.RAGDir = filepath.Join(l.TgwDir, "rag")
	l.AgentsDir = filepath.Join(l.TgwDir, "agents")
}

// ensureLayoutDirs 创建布局里的全部目录，并在默认布局下给 .tgw 与 .tmp 设置隐藏属性。
func ensureLayoutDirs(l *Layout) error {
	dirs := []string{
		l.DBDir, l.LogsDir, l.MemoryDir, l.RAGDir, filepath.Join(l.RAGDir, GlobalRAG),
		l.AgentsDir, l.TmpDir, filepath.Join(l.TmpDir, Unassigned),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("创建目录 %s 失败：%w", d, err)
		}
	}
	if !l.Overridden {
		// 隐藏属性只是观感，设置失败不影响使用（例如目标文件系统不支持）。
		_ = SetHidden(l.TgwDir)
		_ = SetHidden(l.TmpDir)
	}
	return nil
}

// Hidden 返回两个根目录当前是否带隐藏属性。
func (l *Layout) Hidden() map[string]bool {
	return map[string]bool{
		"tgw": IsHidden(l.TgwDir),
		"tmp": IsHidden(l.CurrentTmpDir()),
	}
}

// CurrentTmpDir 并发安全地返回当前生效的 .tmp 根目录。
func (l *Layout) CurrentTmpDir() string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.TmpDir
}

// SetTmpDir 运行时切换 .tmp 根目录并立即生效（FR-223）：确保目录与 _unassigned 存在后更新指针。
func (l *Layout) SetTmpDir(dir string) error {
	abs, err := filepath.Abs(strings.TrimSpace(dir))
	if err != nil {
		return fmt.Errorf("解析临时缓存目录失败：%w", err)
	}
	if err := os.MkdirAll(filepath.Join(abs, Unassigned), 0o700); err != nil {
		return fmt.Errorf("创建临时缓存目录失败：%w", err)
	}
	if !l.Overridden && strings.HasPrefix(filepath.Base(abs), ".") {
		_ = SetHidden(abs)
	}
	l.mu.Lock()
	l.TmpDir = abs
	l.mu.Unlock()
	return nil
}

// InitProjectDirs 初始化一个项目在工作区里的全部子目录：memory/<uuid>/、rag/<uuid>/、.tmp/<uuid>/{attachments,runs}。
func InitProjectDirs(l *Layout, uuid string) error {
	if l == nil {
		return nil
	}
	if err := checkDirName(uuid); err != nil {
		return err
	}
	tmpRoot := l.CurrentTmpDir()
	dirs := []string{
		filepath.Join(l.MemoryDir, uuid),
		filepath.Join(l.RAGDir, uuid),
		filepath.Join(tmpRoot, uuid, "attachments"),
		filepath.Join(tmpRoot, uuid, "runs"),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("创建项目目录 %s 失败：%w", d, err)
		}
	}
	return nil
}

// IsDefaultLayout 报告是否为默认布局（未覆盖）。
func (l *Layout) IsDefaultLayout() bool { return !l.Overridden }

// ReadBootstrap 读取引导文件；文件不存在或内容损坏时 ok 为 false，不阻塞启动。
func ReadBootstrap(base string) (b Bootstrap, ok bool, err error) {
	raw, err := os.ReadFile(filepath.Join(base, BootstrapFile))
	if err != nil {
		if os.IsNotExist(err) {
			return Bootstrap{}, false, nil
		}
		return Bootstrap{}, false, nil
	}
	if err := json.Unmarshal(raw, &b); err != nil {
		// 引导文件坏了不阻塞启动：当作没有，保留原文件供排查。
		return Bootstrap{}, false, nil
	}
	return b, true, nil
}

// WriteBootstrap 写入引导文件。
func WriteBootstrap(base string, b Bootstrap) error {
	raw, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(base, BootstrapFile), append(raw, '\n'), 0o600)
}

// migrateLegacyData 在默认布局首次启动时，把旧的 <base>/data 里的库文件复制到 .tgw/db。
// 只在目标 tgw.db 不存在时执行；原目录保留不删。若中途任一文件复制失败，回滚删除本次已复制的文件，
// 避免留下只有 tgw.db 却缺 master.key 的半迁移状态。返回迁移来源目录（没有迁移时为空串）。
func migrateLegacyData(base, dbDir string) string {
	if fileExists(filepath.Join(dbDir, "tgw.db")) {
		return ""
	}
	legacy := filepath.Join(base, LegacyDataDir)
	if !fileExists(filepath.Join(legacy, "tgw.db")) {
		return ""
	}
	var written []string
	// 把 tgw.db 放在最后复制：即便中途断电，未到最后一步也不会误判为迁移已完成
	for _, name := range []string{"master.key", "tgw.db-wal", "tgw.db-shm", "tgw.db"} {
		src := filepath.Join(legacy, name)
		if !fileExists(src) {
			continue
		}
		dst := filepath.Join(dbDir, name)
		if err := copyFile(src, dst); err != nil {
			for _, p := range written {
				_ = os.Remove(p)
			}
			// 迁移失败不阻塞启动：使用者仍可以用 --data-dir 指向旧目录。
			return ""
		}
		written = append(written, dst)
	}
	if len(written) > 0 {
		return legacy
	}
	return ""
}

// SafeJoin 把 rel 解析到 root 之下；解析结果逃出 root 时返回 ErrOutsideRoot。
// 所有来自请求的文件名、相对路径都必须经过它。
func SafeJoin(root, rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" || filepath.IsAbs(rel) {
		return "", ErrOutsideRoot
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	p := filepath.Clean(filepath.Join(rootAbs, filepath.FromSlash(rel)))
	r := strings.TrimSuffix(strings.ToLower(filepath.ToSlash(rootAbs)), "/") + "/"
	c := strings.ToLower(filepath.ToSlash(p))
	if !strings.HasPrefix(c, r) {
		return "", ErrOutsideRoot
	}
	return p, nil
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// copyFile 复制单个文件（覆盖已存在的目标）。
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
