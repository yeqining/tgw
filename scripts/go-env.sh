# TGW 的 Go 环境脚本（Git Bash）。
# 用法：source scripts/go-env.sh
# 本机把 Go 装在 D:\tools\go（便携包，不写注册表），模块与构建缓存放在 D:\gopath。
export GOROOT="/d/tools/go"
export GOPATH="/d/gopath"
export GOCACHE="/d/gopath/cache/go-build"
export GOMODCACHE="/d/gopath/pkg/mod"
# 链接器与测试的二进制在「临时目录」里生成，默认是系统盘的 %TEMP%。系统盘空间紧张时
# （本机的 C 盘只剩几十 MB）链接会报 "There is not enough space on the disk"，把临时目录也放到 D 盘。
export GOTMPDIR="/d/gopath/cache/go-tmp"
mkdir -p "$GOTMPDIR"
export GOPROXY="https://goproxy.cn,direct"
export PATH="/d/tools/go/bin:/d/gopath/bin:$PATH"
