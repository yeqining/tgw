// Package ui 嵌入 OpenWorker 工作台界面的静态文件（上游 GUI 的 Vite 构建产物）。
// 构建时由 scripts/workbench-build.ps1 写到 dist/；全新克隆上只有占位文件，此时 Dist 的 ok 为假。
package ui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFS embed.FS

// Dist 返回界面静态文件的根目录（其中有一个占位文件 .keep，不对外提供）。没有构建产物时 ok 为假。
func Dist() (fs.FS, bool) {
	if _, err := fs.Stat(distFS, "dist/index.html"); err != nil {
		return nil, false
	}
	sub, err := fs.Sub(distFS, "dist")
	return sub, err == nil
}
