// Package web 嵌入看板的静态文件。运行时不依赖 Node：构建时先执行 npm run build，再编译本包。
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFS embed.FS

// Dist 返回看板静态文件的根目录。没有构建产物时 ok 为假。
func Dist() (fs.FS, bool) {
	if _, err := fs.Stat(distFS, "dist/index.html"); err != nil {
		return nil, false
	}
	sub, err := fs.Sub(distFS, "dist")
	return sub, err == nil
}
