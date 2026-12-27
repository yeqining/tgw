package acceptance

// 本文件是 006（受管执行）冻结检查的锁定与证据解析，自 internal/workertools/check.go 迁来（008 T735）：
// LockCheck、VerifyCheckLock、DefinitionDigest、ParseCheckEvidence。行为与原实现保持一致
// （004 检查边界第 5 点、006 契约 11.3 与 11.5）：程序固定成唯一的绝对路径并记摘要，声明的固定文件逐个记摘要，
// 验收前逐项复核。只返回锁定事实与解析结果，不写任务状态，也不保存检查进程的输出与报告正文。
// workertools 的同名函数保留为薄封装，旧调度器与看板调试路径不受影响。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"tgw/internal/model"
)

// DefaultCheckTimeoutSec 是预设不写超时时实际生效的秒数，与 execute 一致。
const DefaultCheckTimeoutSec = 300

// maxLockedFileBytes 是被锁定固定文件的单文件上限，与 006 受管文件读取上限一致（4 MiB）。
const maxLockedFileBytes = 4 << 20

const lockRootSelf = "."

// lockedDeviceNames 是 Windows 保留设备名（带扩展名也算：CON.txt 同样是设备）。
var lockedDeviceNames = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true, "com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true, "lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

// DefinitionDigest 是预设定义的摘要：与 Run 记的版本同一算法（定义 JSON 的 SHA-256）。
func DefinitionDigest(p model.CheckPreset) string {
	definition, _ := json.Marshal(p)
	sum := sha256.Sum256(definition)
	return hex.EncodeToString(sum[:])
}

// CheckEvidence 是检查动作行 `diff` 里的证据（006 契约 11.3）：只有结论与耗时，不含进程输出与报告正文。
type CheckEvidence struct {
	Kind       string `json:"kind"`
	Preset     string `json:"preset"`
	Status     string `json:"status"`
	ExitCode   int    `json:"exitCode"`
	DurationMS int64  `json:"durationMs"`
}

// ParseCheckEvidence 解析检查证据；不是检查的 diff 时返回 nil。
func ParseCheckEvidence(diff string) *CheckEvidence {
	var ev CheckEvidence
	if err := json.Unmarshal([]byte(diff), &ev); err != nil || ev.Kind != "check" {
		return nil
	}
	return &ev
}

// IsDigestMismatch 报告 Run 的错误是不是交付摘要漂移（检查前后目录内容被改动）：调用方据此返回 digest_mismatch。
func IsDigestMismatch(err error) bool {
	return errors.Is(err, errChanged)
}

// normalizeLockPaths 校验并规范化一项预设的调试/锁定路径字段（004 检查边界、006 契约 11.1）。返回排序去重后的固定文件路径。
func normalizeLockPaths(p model.CheckPreset) (protected []string, err error) {
	fix := func(name string, in []string) ([]string, error) {
		out := make([]string, 0, len(in))
		for _, raw := range in {
			if strings.ContainsAny(raw, "*?[") {
				return nil, fmt.Errorf("%s 不能用通配符：%q", name, raw)
			}
			path, reason := validateLockRelPath(raw, false)
			if reason != "" {
				return nil, fmt.Errorf("%s 里的 %q 不合法：%s", name, raw, reason)
			}
			for _, seg := range strings.Split(path, "/") {
				if Excluded(seg, true) || Excluded(seg, false) {
					return nil, fmt.Errorf("%s 里的 %q 落在交付快照的排除项里", name, raw)
				}
			}
			out = append(out, path)
		}
		sort.Strings(out)
		return uniqLockStrings(out), nil
	}
	if protected, err = fix("protectedPaths", p.ProtectedPaths); err != nil {
		return nil, err
	}
	var mutable []string
	if mutable, err = fix("mutablePaths", p.MutablePaths); err != nil {
		return nil, err
	}
	all := append(append([]string{}, protected...), mutable...)
	for i := range all {
		for j := range all {
			if i != j && isLockSubRoot(all[i], all[j]) {
				return nil, fmt.Errorf("protectedPaths 与 mutablePaths 不得重叠：%q 与 %q", all[i], all[j])
			}
		}
	}
	return protected, nil
}

func uniqLockStrings(v []string) []string {
	out := v[:0]
	for i, s := range v {
		if i == 0 || s != v[i-1] {
			out = append(out, s)
		}
	}
	return out
}

func isLockSubRoot(child, parent string) bool {
	if child == lockRootSelf || child == "" {
		return false
	}
	if parent == lockRootSelf {
		return true
	}
	return strings.HasPrefix(strings.ToLower(child), strings.ToLower(parent)+"/")
}

// validateLockRelPath 校验一个相对工作根的路径；与 006 契约 10.9 的路径规则一致。
func validateLockRelPath(p string, allowRoot bool) (string, string) {
	if p == "" {
		return "", "路径不能为空"
	}
	if len(p) > 1024 {
		return "", "路径太长"
	}
	if p != strings.TrimSpace(p) {
		return "", "路径首尾不能有空白"
	}
	if strings.ContainsAny(p, "\\\x00") {
		return "", "路径只能用以 / 分段的相对写法"
	}
	if p == lockRootSelf {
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
		if reason := lockSegmentProblem(seg); reason != "" {
			return "", reason
		}
	}
	return p, ""
}

func lockSegmentProblem(seg string) string {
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
	stem := strings.ToLower(seg)
	if i := strings.IndexByte(stem, '.'); i >= 0 {
		stem = stem[:i]
	}
	if lockedDeviceNames[stem] {
		return "路径里有 Windows 设备名"
	}
	return ""
}

// programCandidates 在受控 PATH 下列出一个程序名的全部候选（不看当前目录）。
func programCandidates(program string) []string {
	if filepath.IsAbs(program) {
		return []string{filepath.Clean(program)}
	}
	if strings.ContainsAny(program, `/\:`) || program == "." {
		return nil
	}
	exts := []string{""}
	if runtime.GOOS == "windows" {
		if filepath.Ext(program) != "" {
			exts = []string{""}
		} else {
			exts = []string{}
			for _, ext := range filepath.SplitList(os.Getenv("PATHEXT")) {
				if ext != "" {
					exts = append(exts, ext)
				}
			}
			if len(exts) == 0 {
				exts = []string{".com", ".exe", ".bat", ".cmd"}
			}
		}
	}
	var out []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		for _, ext := range exts {
			cand := filepath.Join(dir, program+ext)
			if info, err := os.Stat(cand); err == nil && info.Mode().IsRegular() {
				out = append(out, filepath.Clean(cand))
			}
		}
	}
	return out
}

// resolveLockProgram 把预设的程序固定成唯一的绝对路径并记下它的摘要。
func resolveLockProgram(program string) (abs, digest string, err error) {
	candidates := programCandidates(program)
	seen := map[string]bool{}
	uniq := make([]string, 0, len(candidates))
	for _, c := range candidates {
		key := strings.ToLower(c)
		if !seen[key] {
			seen[key] = true
			uniq = append(uniq, c)
		}
	}
	switch len(uniq) {
	case 0:
		return "", "", fmt.Errorf("无法把检查程序 %q 固定成唯一的绝对路径", program)
	case 1:
	default:
		return "", "", fmt.Errorf("检查程序 %q 在 PATH 里有 %d 个候选，无法唯一确定", program, len(uniq))
	}
	if err := verifyLockProgram(uniq[0]); err != nil {
		return "", "", err
	}
	sum, err := digestLockFile(uniq[0])
	if err != nil {
		return "", "", err
	}
	return uniq[0], sum, nil
}

// verifyLockProgram 核对一个路径是普通文件、不是链接或重解析点。
func verifyLockProgram(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("检查程序不可用：%v", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("检查程序不是普通文件")
	}
	if _, _, reparse, err := statIdentity(path); err != nil || reparse {
		return errors.New("检查程序是链接或重解析点")
	}
	return nil
}

func digestLockFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// digestLockedFile 读工作根里的一个普通文件并算内容摘要（链接、非常规文件、多个硬链接、超过单文件上限都是失败）。
func digestLockedFile(root, rel string) (string, error) {
	full := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Lstat(full)
	if errors.Is(err, os.ErrNotExist) {
		return "", errors.New("文件不存在")
	}
	if err != nil {
		return "", fmt.Errorf("无法访问文件：%v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("目标是符号链接")
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("目标不是普通文件")
	}
	if _, links, reparse, err := statIdentity(full); err != nil || reparse || links > 1 {
		return "", errors.New("目标是链接、重解析点或有多个硬链接")
	}
	if info.Size() > maxLockedFileBytes {
		return "", errors.New("文件超过 4 MiB")
	}
	sum, err := digestLockFile(full)
	if err != nil {
		return "", fmt.Errorf("读取失败：%v", err)
	}
	return sum, nil
}

// LockCheck 锁定一项正式检查预设（004 检查边界第 5 点、006 契约 11.5）：程序固定成唯一的绝对路径并记摘要，
// 声明的固定文件逐个记摘要；没有声明固定文件时只锁程序。锁定的程序路径就是正式验收要运行的那个。
func LockCheck(root string, p model.CheckPreset) (*model.CheckLock, error) {
	protected, err := normalizeLockPaths(p)
	if err != nil {
		return nil, err
	}
	program, digest, err := resolveLockProgram(p.Program)
	if err != nil {
		return nil, err
	}
	lock := &model.CheckLock{ID: p.ID, Program: program, ProgramDigest: digest}
	for _, path := range protected {
		sum, err := digestLockedFile(root, path)
		if err != nil {
			return nil, fmt.Errorf("固定文件 %s：%s", path, err.Error())
		}
		lock.Protected = append(lock.Protected, model.LockedFile{Path: path, Digest: sum})
	}
	return lock, nil
}

// VerifyCheckLock 核对提交时锁定的事实是否仍然成立；返回空串表示成立，否则是给使用者看的原因。
func VerifyCheckLock(root string, lock model.CheckLock) string {
	if err := verifyLockProgram(lock.Program); err != nil {
		return "检查程序已替换或不可用：" + err.Error()
	}
	if sum, err := digestLockFile(lock.Program); err != nil || sum != lock.ProgramDigest {
		return "检查程序已被替换"
	}
	if len(lock.Protected) == 0 {
		return ""
	}
	for _, p := range lock.Protected {
		cur, err := digestLockedFile(root, p.Path)
		if err != nil {
			return "固定文件缺失或不可读：" + p.Path + "（" + err.Error() + "）"
		}
		if cur != p.Digest {
			return "固定文件已变化：" + p.Path
		}
	}
	return ""
}
