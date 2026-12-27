package workertools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"tgw/internal/model"
)

// 列目录与搜索（契约 10.3、10.9）：经根句柄递归扫描，排除项与链接在分页前剔除，
// 按规范相对路径（与行号）排序，结果收到 64 KiB 以内，扫描有 15 秒与 5 万项的界限。

// entry 是 list 的一项（path / kind / size）或 search 的一条匹配（path / line / text）。
type entry struct {
	Path string `json:"path"`
	Kind string `json:"kind,omitempty"`
	Size int64  `json:"size,omitempty"`
	Line int    `json:"line,omitempty"`
	Text string `json:"text,omitempty"`
}

// errTooMany 是扫描超过 5 万项。
var errTooMany = errors.New("超过 5 万项")

// walk 从 dir 起递归：每遇到一个普通文件或目录就调用 visit（目录先递归、后登记自己）。
// depth 是 dir 里各项的深度（dir 的子项是 1）。超过 16 层不再往下。
func (e *Engine) walk(ctx context.Context, dir string, depth int, deadline time.Time, count *int, visit func(rel string, info fs.FileInfo) error) error {
	if depth > MaxDepth {
		return nil
	}
	f, err := e.root.Open(dir)
	if err != nil {
		return err
	}
	items, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return err
	}
	for _, it := range items {
		if ctx.Err() != nil || time.Now().After(deadline) {
			return errScanTimeout
		}
		rel := it.Name()
		if dir != rootSelf {
			rel = dir + "/" + it.Name()
		}
		info, err := it.Info()
		if err != nil {
			return err
		}
		if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			continue // 链接与重解析点不列举、不跟随
		}
		if ExcludedName(it.Name(), info.IsDir()) || e.absExcluded(rel) {
			continue
		}
		if info.IsDir() {
			if err := e.walk(ctx, rel, depth+1, deadline, count, visit); err != nil {
				return err
			}
		}
		*count++
		if *count > MaxScanEntries {
			return errTooMany
		}
		if err := visit(rel, info); err != nil {
			return err
		}
	}
	return nil
}

// absExcluded 报告一条相对路径是否落在按绝对路径排除的目录里。
func (e *Engine) absExcluded(rel string) bool {
	if len(e.excludeAbs) == 0 {
		return false
	}
	return PathExcluded(e.rootPath, rel, true, e.excludeAbs)
}

// applyList 列出目录：文件与子目录一起按相对路径排序后分页。
func (e *Engine) applyList(ctx context.Context, plan *Plan) Outcome {
	c := plan.Call
	var all []entry
	count := 0
	err := e.walk(ctx, c.Target, 1, time.Now().Add(scanDeadline), &count, func(rel string, info fs.FileInfo) error {
		it := entry{Path: rel, Kind: "file", Size: info.Size()}
		if info.IsDir() {
			it = entry{Path: rel, Kind: "dir"}
		}
		all = append(all, it)
		return nil
	})
	if err != nil {
		return scanFailure(err)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Path < all[j].Path })
	r, f := pageResult("entries", all, c.Offset, c.Limit)
	if f != nil {
		return failedOutcome(f.Code, f.Summary)
	}
	return Outcome{Result: r, Status: model.ActionConfirmed}
}

// applySearch 在目录的文本文件里按字面查找：结果按相对路径与行号排序后分页。
func (e *Engine) applySearch(ctx context.Context, plan *Plan) Outcome {
	c := plan.Call
	var all []entry
	count := 0
	err := e.walk(ctx, c.Target, 1, time.Now().Add(scanDeadline), &count, func(rel string, info fs.FileInfo) error {
		if info.IsDir() || info.Size() > MaxFileBytes {
			return nil // 目录、超过 4 MiB 的文件不查
		}
		data, f := e.readText(rel)
		if f != nil {
			return nil // 不是文本或读不了：跳过
		}
		for i, line := range strings.Split(string(data), "\n") {
			if strings.Contains(line, c.Query) {
				all = append(all, entry{Path: rel, Line: i + 1, Text: clipLine(line)})
			}
		}
		return nil
	})
	if err != nil {
		return scanFailure(err)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Path != all[j].Path {
			return all[i].Path < all[j].Path
		}
		return all[i].Line < all[j].Line
	})
	r, f := pageResult("matches", all, c.Offset, c.Limit)
	if f != nil {
		return failedOutcome(f.Code, f.Summary)
	}
	return Outcome{Result: r, Status: model.ActionConfirmed}
}

// pageResult 取 [offset, offset+limit) 的一页，并保证 data 编码后不超过 64 KiB：放不下就少放几条，
// nextOffset 指向第一条没放进去的位置（契约 10.3）。
func pageResult[T any](key string, all []T, offset, limit int) (Result, *Failure) {
	if offset > len(all) {
		return Result{}, fail(CodeInvalid, fmt.Sprintf("offset %d 超出结果条数 %d", offset, len(all)))
	}
	end := min(offset+limit, len(all))
	kept := make([]T, 0, end-offset)
	for i := offset; i < end; i++ {
		cand := append(kept, all[i])
		if b, err := json.Marshal(map[string]any{key: cand}); err != nil || len(b) > MaxResultBytes {
			if len(kept) == 0 {
				return Result{}, fail(CodeTooLarge, "单条结果就超过 64 KiB")
			}
			break
		}
		kept = cand
	}
	r := Result{OK: true, Code: CodeOK, Summary: fmt.Sprintf("共 %d 条，本页 %d 条", len(all), len(kept)),
		Data: map[string]any{key: kept}}
	if next := offset + len(kept); next < len(all) {
		r.NextOffset = &next
	}
	return r, nil
}

// clipLine 是搜索结果里的那一行：去掉行尾回车，按完整字符截到至多 240 字节。
func clipLine(line string) string {
	line = strings.TrimSuffix(line, "\r")
	if len(line) <= MaxPreviewBytes {
		return line
	}
	cut := MaxPreviewBytes
	for cut > 0 && !utf8RuneStart(line[cut]) {
		cut--
	}
	return line[:cut]
}

// utf8RuneStart 报告 b 是否是一个 UTF-8 字符的起始字节（截断时退到完整字符的边界）。
func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }

// scanFailure 把扫描中的错误翻成声明的失败：超时与超量是 too_large（不把半截结果当成全部）。
func scanFailure(err error) Outcome {
	switch {
	case scanTimeout(err):
		return failedOutcome(CodeTooLarge, "扫描超过 15 秒，请指定更小的目录")
	case errors.Is(err, errTooMany):
		return failedOutcome(CodeTooLarge, "目录超过 5 万项，请指定更小的目录")
	default:
		return failedOutcome(CodeIO, "扫描失败："+shortErr(err))
	}
}

// relAbs 把相对路径拼成工作根下的绝对路径（只用于身份查询）。
func (e *Engine) relAbs(rel string) string {
	return filepath.Join(e.rootPath, filepath.FromSlash(rel))
}
