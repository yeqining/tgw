package workertools

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"tgw/internal/model"

	"znkr.io/diff"
	"znkr.io/diff/textdiff"
)

// 工具引擎：工作根句柄、决定之前的事实（Evaluate）、执行前的核对与写意图（Prepare）。
// 实际的文件操作在 exec.go（Apply）。契约第 10.5、10.8、10.9 节。

// 写后回读与摘要不一致：结果不明（契约 10.8 第 3、5 步）。
var errReadback = errors.New("写后回读到的摘要与预期不一致")

// Engine 是绑定到一个工作根的工具引擎。
type Engine struct {
	root         *os.Root
	rootPath     string
	identity     string
	excludeAbs   []string
	readOnlyDirs func() ([]string, error)
	// debug 是这一次调用（引擎按调用打开）的调试检查上下文；没有调用 SetDebugContext 时为空。
	debug DebugContext
}

// Open 打开工作根并读它的身份。excludeAbs 是落在工作根之内、要按绝对路径排除的目录
// （例如 TGW 的运行数据目录）。
func Open(workRoot string, excludeAbs []string) (*Engine, error) {
	abs, err := filepath.Abs(workRoot)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(abs)
	if err != nil {
		return nil, err
	}
	id, _, reparse, err := statIdentity(abs)
	if err != nil {
		root.Close()
		return nil, err
	}
	if reparse {
		root.Close()
		return nil, errors.New("工作根本身是链接或重解析点")
	}
	return &Engine{root: root, rootPath: abs, identity: id, excludeAbs: excludeAbs}, nil
}

// Close 关闭根句柄。
func (e *Engine) Close() error { return e.root.Close() }

// RootPath 返回工作根的绝对路径。
func (e *Engine) RootPath() string { return e.rootPath }

// Identity 返回打开时读到的工作根身份（`<卷序列号>:<文件索引>`）。
func (e *Engine) Identity() string { return e.identity }

// CheckIdentity 重新读工作根的身份并与冻结时的比对；不同说明工作根被替换或换成了链接。
func (e *Engine) CheckIdentity(frozen string) error {
	id, _, reparse, err := statIdentity(e.rootPath)
	if err != nil {
		return fmt.Errorf("读工作根身份失败：%w", err)
	}
	if reparse {
		return errors.New("工作根现在是链接或重解析点")
	}
	if frozen != "" && id != frozen {
		return fmt.Errorf("工作根身份已变化（%s → %s）", frozen, id)
	}
	return nil
}

// Verdict 是一次调用在决定之前的全部事实（契约 10.2 第 2 步）：规范化参数、策略判定、目标与拟写摘要。
type Verdict struct {
	Tool         string   `json:"tool"`
	Kind         string   `json:"kind"`
	Target       string   `json:"target"`
	Change       string   `json:"change,omitempty"`
	ArgsDigest   string   `json:"argsDigest"`
	Decision     Decision `json:"-"`
	Reason       string   `json:"reason,omitempty"`
	Code         string   `json:"code,omitempty"`
	BeforeDigest string   `json:"beforeDigest,omitempty"`
	AfterDigest  string   `json:"afterDigest,omitempty"`
	Preview      string   `json:"preview,omitempty"`
}

// SetReadOnlyDirs 为受管写入提供动态只读目录。批准与执行可能相隔多代，不能沿用批准时的锁版状态。
func (e *Engine) SetReadOnlyDirs(dirs func() ([]string, error)) { e.readOnlyDirs = dirs }
func (e *Engine) writeBlocked(change, target string) string {
	if change == "" || e.readOnlyDirs == nil {
		return ""
	}
	dirs, err := e.readOnlyDirs()
	if err != nil {
		return "无法核对规范锁版状态"
	}
	if PathExcluded(e.rootPath, target, false, dirs) {
		return "已确认的规范目录只读"
	}
	return ""
}

// Evaluate 核对一次调用并按冻结的策略判定，不执行任何写入（契约 10.2 第 2 步、10.4、10.9）。
// 参数或路径不合规、被排除、含链接或重解析点、越界：硬拒绝。
func (e *Engine) Evaluate(p model.ExecutionPolicy, alias string, args []byte) Verdict {
	v := Verdict{Tool: alias}
	c, f := ParseArgs(alias, args)
	if f != nil {
		v.Decision, v.Code, v.Reason = Hard, f.Code, f.Summary
		return v
	}
	v.Kind, v.Target, v.Change, v.ArgsDigest = c.Kind, c.Target, c.Change, c.Digest
	if c.Kind == "check" {
		v.Decision, v.Reason = Classify(p, c.Kind, c.Target, "")
		if v.Decision == Hard {
			v.Code = CodeDenied
		}
		return v
	}
	isDir := c.Kind == "list" || c.Kind == "search"
	if PathExcluded(e.rootPath, c.Target, isDir, e.excludeAbs) {
		v.Decision, v.Code, v.Reason = Hard, CodeDenied, "目标在排除项里（版本控制、运行数据、缓存、敏感文件或 TGW 自己的数据目录）"
		return v
	}
	if reason := e.linksOnPath(c.Target); reason != "" {
		v.Decision, v.Code, v.Reason = Hard, CodeDenied, reason
		return v
	}
	if why := e.writeBlocked(c.Change, c.Target); why != "" {
		v.Decision, v.Code, v.Reason = Hard, CodeDenied, why
		return v
	}
	v.Decision, v.Reason = Classify(p, c.Kind, c.Target, c.Change)
	if v.Decision == Hard {
		v.Code = CodeDenied
	}
	switch c.Change {
	case model.ChangeCreate:
		v.BeforeDigest = "absent"
		v.AfterDigest = digestBytes([]byte(c.Content))
		v.Preview = diffSummary("create", nil, []byte(c.Content), "", v.AfterDigest)
	case model.ChangeModify:
		v.BeforeDigest = c.Base
		v.AfterDigest, v.Preview = e.previewPatch(c)
	}
	return v
}

// previewPatch 尽力算出修改后的摘要与脱敏差异（决定之前的预览）。目标不存在、摘要不符、oldText 不唯一或
// 目标不是文本时算不出：返回空摘要与一条说明，实际原因在执行时由声明的失败给出。
func (e *Engine) previewPatch(c *Call) (after string, preview string) {
	original, f := e.readText(c.Target)
	if f != nil {
		return "", deferredPreview("目标无法预览：" + f.Summary)
	}
	before := digestBytes(original)
	if before != c.Base {
		return "", deferredPreview("目标已不是 baseDigest 那一版")
	}
	next, f := applyPatch(original, c)
	if f != nil {
		return "", deferredPreview(f.Summary)
	}
	after = digestBytes(next)
	return after, diffSummary("modify", original, next, before, after)
}

func deferredPreview(why string) string {
	b, _ := json.Marshal(map[string]string{"kind": "modify", "check": "deferred", "reason": why})
	return string(b)
}

// linksOnPath 逐段 Lstat：任何一段是符号链接、重解析点或非常规文件时返回原因（契约 10.9）。
// 路径上的段不存在不算问题（新建时会创建；读取时由声明的失败说明）。
func (e *Engine) linksOnPath(rel string) string {
	if rel == rootSelf {
		return ""
	}
	segs := strings.Split(rel, "/")
	for i := range segs {
		part := strings.Join(segs[:i+1], "/")
		info, err := e.root.Lstat(part)
		if errors.Is(err, fs.ErrNotExist) {
			return ""
		}
		if err != nil {
			return "无法检查路径：" + shortErr(err)
		}
		if mode := info.Mode(); mode&os.ModeSymlink != 0 || mode&os.ModeIrregular != 0 {
			return "路径「" + part + "」是链接或重解析点"
		}
		if _, _, reparse, err := statIdentity(filepath.Join(e.rootPath, filepath.FromSlash(part))); err == nil && reparse {
			return "路径「" + part + "」是链接或重解析点"
		}
	}
	return ""
}

// readText 读一个受管的普通文本文件（整读）：存在、是普通文件、不是链接或重解析点、链接数为 1、
// 不超过 4 MiB、是合法 UTF-8 且不含 NUL。失败时是声明的失败。
func (e *Engine) readText(rel string) ([]byte, *Failure) {
	info, err := e.root.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fail(CodeMissing, "目标不存在")
	}
	if err != nil {
		return nil, fail(CodeIO, "无法访问目标："+shortErr(err))
	}
	if !info.Mode().IsRegular() {
		return nil, fail(CodeInvalid, "目标不是普通文件")
	}
	if _, links, reparse, err := statIdentity(filepath.Join(e.rootPath, filepath.FromSlash(rel))); err == nil {
		if reparse {
			return nil, fail(CodeDenied, "目标是链接或重解析点")
		}
		if links > 1 {
			return nil, fail(CodeDenied, "目标有多个硬链接，拒绝读写")
		}
	}
	if info.Size() > MaxFileBytes {
		return nil, fail(CodeTooLarge, "文件超过 4 MiB")
	}
	data, err := e.root.ReadFile(rel)
	if err != nil {
		return nil, fail(CodeIO, "读取失败："+shortErr(err))
	}
	if !isText(data) {
		return nil, fail(CodeUnsupported, "不是 UTF-8 文本文件")
	}
	return data, nil
}

// fileIdentity 读一个存在的文件的身份（经根句柄能找到的绝对路径）。
func (e *Engine) fileIdentity(rel string) string {
	id, _, _, err := statIdentity(filepath.Join(e.rootPath, filepath.FromSlash(rel)))
	if err != nil {
		return ""
	}
	return id
}

// isText 报告 data 是不是普通文本：合法 UTF-8（允许 BOM），不含 NUL。
func isText(data []byte) bool {
	return bytes.IndexByte(data, 0) < 0 && utf8.Valid(data)
}

// applyPatch 在原字节上做一次唯一匹配替换；不满足条件时返回声明的失败。
func applyPatch(original []byte, c *Call) ([]byte, *Failure) {
	old := []byte(c.Old)
	switch n := bytes.Count(original, old); n {
	case 0:
		return nil, fail(CodeConflict, "oldText 在 baseDigest 那一版里没有出现")
	case 1:
	default:
		return nil, fail(CodeConflict, fmt.Sprintf("oldText 在 baseDigest 那一版里出现了 %d 次，必须恰好一次", n))
	}
	next := bytes.Replace(original, old, []byte(c.New), 1)
	if len(next) == 0 {
		return nil, fail(CodeInvalid, "修改后的文件为空")
	}
	if bytes.Equal(next, original) {
		return nil, fail(CodeInvalid, "修改前后没有变化")
	}
	if !isText(next) {
		return nil, fail(CodeUnsupported, "修改后的内容不是 UTF-8 文本")
	}
	return next, nil
}

// diffSummary 是脱敏差异摘要：不含原文，只有变更类型、增删行数、前后字节数与前后摘要（契约 10.8 第 6 步）。
func diffSummary(kind string, before, after []byte, beforeDigest, afterDigest string) string {
	var added, removed int
	if len(before) == 0 || len(after) == 0 {
		added, removed = countLines(after), countLines(before)
	} else {
		// 零上下文的变更块只包含实际增删，不把未变的上下文算进预览。
		for _, h := range textdiff.Hunks(before, after, diff.Context(0)) {
			added += h.EndLineNoY - h.LineNoY
			removed += h.EndLineNoX - h.LineNoX
		}
	}
	b, _ := json.Marshal(map[string]any{
		"kind": kind, "added": added, "removed": removed,
		"beforeBytes": len(before), "afterBytes": len(after),
		"beforeDigest": beforeDigest, "afterDigest": afterDigest,
	})
	return string(b)
}

// countLines 数行数（最后一行没有换行也算一行）。
func countLines(b []byte) int {
	if len(b) == 0 {
		return 0
	}
	n := bytes.Count(b, []byte{'\n'})
	if b[len(b)-1] != '\n' {
		n++
	}
	return n
}

func digestBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func shortErr(err error) string {
	s := err.Error()
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// scanDeadline 是列目录与搜索的扫描时限（契约 10.9）。
const scanDeadline = 15 * time.Second

// scanDeadlineAt 返回扫描的截止时刻（now 为空时取系统时间）。
func scanDeadlineAt(now func() time.Time) time.Time {
	if now == nil {
		now = time.Now
	}
	return now().Add(scanDeadline)
}

// errScanTimeout 是扫描超时。
var errScanTimeout = errors.New("扫描超时")

// isDiskFull 报告错误是不是磁盘空间不足（写入时由调用方转成 io）。
func isDiskFull(err error) bool {
	if errors.Is(err, syscall.ENOSPC) {
		return true
	}
	var errno syscall.Errno
	return errors.As(err, &errno) && errno == 112 // Windows ERROR_DISK_FULL
}
