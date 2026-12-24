package workertools

import (
	"errors"
	"io/fs"
)

// Baseline 读一个必交文件在冻结时的状态（契约第 10.7 节）。
//
// 不存在 → (false, "", nil)；存在且是受管的普通文本文件 → (true, 摘要, nil)；存在但不是普通文件、
// 读不了、或路径上有链接 → 错误：基线冻结失败，任务不启动。
func (e *Engine) Baseline(rel string) (bool, string, error) {
	if reason := e.linksOnPath(rel); reason != "" {
		return false, "", errors.New(reason)
	}
	if _, err := e.root.Lstat(rel); errors.Is(err, fs.ErrNotExist) {
		return false, "", nil
	} else if err != nil {
		return false, "", err
	}
	data, f := e.readText(rel)
	if f != nil {
		return false, "", errors.New(f.Summary)
	}
	return true, digestBytes(data), nil
}
