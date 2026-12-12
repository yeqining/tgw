package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// ScanTimeout 是每个候选取版本号的最长等待（规格 FR-101、contracts 2.1）。
const ScanTimeout = 5 * time.Second

// Found 是一个通过了最小调用验证的候选。
type Found struct {
	Kind    Kind   `json:"kind"`
	Name    string `json:"name"`
	ExePath string `json:"exePath"`
	Version string `json:"version"`
}

// ScanOptions 是扫描的参数。
type ScanOptions struct {
	// Paths 是扫描目录（contracts 2.1：请求带 paths 时覆盖默认范围）。非空时**不**再扫登记表里的候选位置，
	// 也不扫 PATH——调用方把想扫的都放进这里（接口层默认放 PATH + scanPaths + 候选位置）。
	// 为空时扫 PATH 与登记表的候选位置。
	Paths []string
	// IncludePATH 为真时同时按 PATH 顺序查找（默认为真）。
	IncludePATH bool
	// Timeout 覆盖每个候选的超时；为 0 用 ScanTimeout。
	Timeout time.Duration
	// Runner 覆盖「运行一次取版本」的实现（测试用）。为 nil 时用 runVersion。
	Runner func(ctx context.Context, exe string, args []string) (string, error)
	// OnlyKinds 限制只扫描这些种类；为 nil 时扫描全部登记的种类。
	OnlyKinds []Kind
}

// Scan 按登记表逐种查找本机的 agent：先按 PATH 顺序，再看候选安装位置与额外目录；
// 对每个候选做最小调用取版本号（超时 5 秒）；同一安装只取第一个能运行的。
// 使用标准库 os/exec，不依赖 shell。
func Scan(ctx context.Context, opt ScanOptions) []Found {
	if opt.Timeout <= 0 {
		opt.Timeout = ScanTimeout
	}
	run := opt.Runner
	if run == nil {
		run = func(ctx context.Context, exe string, args []string) (string, error) {
			cctx, cancel := context.WithTimeout(ctx, opt.Timeout)
			defer cancel()
			return runVersion(cctx, exe, args)
		}
	}
	dirs := scanDirs(opt)
	var out []Found
	for _, ki := range Kinds() {
		if len(opt.OnlyKinds) > 0 && !containsKind(opt.OnlyKinds, ki.Kind) {
			continue
		}
		for _, inst := range findInstalls(ki, dirs) {
			vctx, cancel := context.WithTimeout(ctx, opt.Timeout)
			ver, err := run(vctx, inst.ExePath, ki.VersionArgs)
			cancel()
			if err != nil || strings.TrimSpace(ver) == "" {
				continue // 运行失败或超时的不列出
			}
			out = append(out, Found{Kind: ki.Kind, Name: string(ki.Kind), ExePath: inst.ExePath, Version: strings.TrimSpace(ver)})
			break // 同一种类只列 PATH 顺序里第一个能运行的
		}
	}
	return out
}

// scanDirs 汇总扫描目录：PATH（按顺序）、登记表的候选位置、额外目录；去重并转成绝对路径。
func scanDirs(opt ScanOptions) []string {
	var dirs []string
	seen := map[string]bool{}
	add := func(d string) {
		d = ExpandPath(d)
		if d == "" {
			return
		}
		if abs, err := filepath.Abs(d); err == nil {
			d = abs
		}
		key := d
		if runtime.GOOS == "windows" {
			key = strings.ToLower(d)
		}
		if !seen[key] {
			seen[key] = true
			dirs = append(dirs, d)
		}
	}
	if len(opt.Paths) > 0 {
		for _, p := range opt.Paths {
			add(p)
		}
		return dirs
	}
	if opt.IncludePATH {
		for _, d := range filepath.SplitList(os.Getenv("PATH")) {
			add(d)
		}
	}
	for _, ki := range Kinds() {
		for _, d := range ki.Candidates() {
			add(d)
		}
	}
	return dirs
}

// findInstalls 按目录顺序找出某种 agent 的全部安装（存在的候选文件，按「同一安装」去重）。
func findInstalls(ki KindInfo, dirs []string) []Install {
	var existing []string
	for _, dir := range dirs {
		for _, name := range ki.ExeNames {
			for _, c := range exeCandidates(dir, name) {
				if isExecutable(c) {
					existing = append(existing, c)
				}
			}
		}
	}
	return groupInstalls(existing)
}

// runVersion 运行一次可执行文件取版本号。Windows 上的 .cmd/.bat 要经 cmd.exe；
// 输出取标准输出与标准错误合并后的第一行（claude --version 写标准输出，codex 写标准错误）。
func runVersion(ctx context.Context, exe string, args []string) (string, error) {
	exe, args = WrapScript(exe, args)
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Stdin = nil
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", err
	}
	return firstLine(string(out)), nil
}

// wrapScript 在 Windows 上把 .cmd/.bat 包进 cmd.exe /c（CreateProcess 不能直接运行它们）。
func WrapScript(exe string, args []string) (string, []string) {
	if runtime.GOOS != "windows" {
		return exe, args
	}
	switch strings.ToLower(filepath.Ext(exe)) {
	case ".cmd", ".bat":
		return "cmd.exe", append([]string{"/c", exe}, args...)
	case ".ps1":
		return "powershell.exe", append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", exe}, args...)
	}
	return exe, args
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(line)
}

func containsKind(kinds []Kind, k Kind) bool {
	for _, x := range kinds {
		if x == k {
			return true
		}
	}
	return false
}
