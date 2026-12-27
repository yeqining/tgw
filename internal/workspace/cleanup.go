package workspace

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// 本文件是 .tmp 的磁盘占用统计与安全清理（规格 FR-224、FR-225；SC-205）。
//
// 清理严格限定在当前 .tmp 根目录内，并且跳过执行中任务的运行目录：那些目录正被 agent 进程占用，
// 误删会让运行中的任务出错。要跳过的目录由调度器提供（它知道哪些任务在执行）。

// Usage 是一个目录的磁盘占用。
type Usage struct {
	Bytes int64
	Files int64
}

// Add 累加另一个占用。
func (u Usage) Add(o Usage) Usage {
	return Usage{Bytes: u.Bytes + o.Bytes, Files: u.Files + o.Files}
}

// DirStats 递归统计一个目录的字节数与文件数。目录不存在时返回错误。
func DirStats(dir string) (Usage, error) {
	var u Usage
	st, err := os.Stat(dir)
	if err != nil {
		return u, err
	}
	if !st.IsDir() {
		return u, fmt.Errorf("%s 不是目录", dir)
	}
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			// 单个条目读不了（例如正被别的进程独占）不影响其余统计
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		u.Files++
		u.Bytes += info.Size()
		return nil
	})
	return u, err
}

// ProjectUsage 是一个项目在 .tmp 下的占用。
type ProjectUsage struct {
	UUID  string
	Usage Usage
}

// ProjectTmpUsage 按子目录统计 .tmp 的占用，按字节数降序。没有文件的目录不出现。
func ProjectTmpUsage(l *Layout) ([]ProjectUsage, error) {
	tmpDir := l.CurrentTmpDir()
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []ProjectUsage
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		u, err := DirStats(filepath.Join(tmpDir, e.Name()))
		if err != nil {
			continue
		}
		if u.Files == 0 {
			continue
		}
		out = append(out, ProjectUsage{UUID: e.Name(), Usage: u})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Usage.Bytes != out[j].Usage.Bytes {
			return out[i].Usage.Bytes > out[j].Usage.Bytes
		}
		return out[i].UUID < out[j].UUID
	})
	return out, nil
}

// CleanOptions 是一次清理的范围。
type CleanOptions struct {
	// ProjectUUIDs 限定只清理这些项目的子目录。
	ProjectUUIDs []string
	// All 为真时清理整个 .tmp（含 _unassigned）。
	All bool
	// SkipDirs 是绝对路径的目录清单：这些目录及其中的全部内容都不动。
	SkipDirs []string
	// SkipFiles 是受保护文件的绝对路径清单（T511：仍被受管任务使用的附件）：单个文件跳过、不删除。
	SkipFiles []string
}

// CleanResult 是一次清理的结果。
type CleanResult struct {
	FreedBytes    int64
	DeletedFiles  int64
	SkippedActive int64
	// SkippedProtected 是因仍被受管任务使用而跳过的附件文件数（不重复计数，T511）。
	SkippedProtected int64
}

// CleanTmp 按范围清理 .tmp 下的文件，保留目录骨架（项目的 attachments/、runs/ 等空目录留着，
// 后续任务直接复用），跳过 SkipDirs 里的目录。
func CleanTmp(l *Layout, opt CleanOptions) (*CleanResult, error) {
	skip := make(map[string]bool, len(opt.SkipDirs))
	for _, d := range opt.SkipDirs {
		if d == "" {
			continue
		}
		if abs, err := filepath.Abs(d); err == nil {
			skip[strings.ToLower(filepath.ToSlash(abs))] = true
		}
	}
	skipFile := make(map[string]bool, len(opt.SkipFiles))
	for _, f := range opt.SkipFiles {
		if f == "" {
			continue
		}
		if abs, err := filepath.Abs(f); err == nil {
			skipFile[strings.ToLower(filepath.ToSlash(abs))] = true
		}
	}
	tmpDir := l.CurrentTmpDir()
	if opt.All {
		return cleanDir(tmpDir, skip, skipFile)
	}
	var total CleanResult
	for _, uuid := range opt.ProjectUUIDs {
		p, err := SafeJoin(tmpDir, uuid)
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(p); os.IsNotExist(err) {
			continue
		}
		r, err := cleanDir(p, skip, skipFile)
		if err != nil {
			return nil, err
		}
		total.FreedBytes += r.FreedBytes
		total.DeletedFiles += r.DeletedFiles
		total.SkippedActive += r.SkippedActive
		total.SkippedProtected += r.SkippedProtected
	}
	return &total, nil
}

// cleanDir 删除 dir 下的全部文件，保留目录本身。命中 skip 的目录整棵跳过并计一次「跳过」。
func cleanDir(dir string, skip, skipFile map[string]bool) (*CleanResult, error) {
	res := &CleanResult{}
	key := strings.ToLower(filepath.ToSlash(dir))
	if skip[key] {
		res.SkippedActive++
		return res, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return res, nil
		}
		return nil, err
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if e.IsDir() {
			r, err := cleanDir(p, skip, skipFile)
			if err != nil {
				return nil, err
			}
			res.FreedBytes += r.FreedBytes
			res.DeletedFiles += r.DeletedFiles
			res.SkippedActive += r.SkippedActive
			res.SkippedProtected += r.SkippedProtected
			continue
		}
		if skipFile[strings.ToLower(filepath.ToSlash(p))] {
			res.SkippedProtected++
			continue
		}
		info, err := e.Info()
		if err != nil {
			// 读不到信息的条目跳过，不中断整次清理
			continue
		}
		if err := os.Remove(p); err != nil {
			// 正被占用的文件删不掉（例如运行中的 agent 在写）：当作跳过
			res.SkippedActive++
			continue
		}
		res.DeletedFiles++
		res.FreedBytes += info.Size()
	}
	return res, nil
}
