# TGW 的 Go 环境脚本（Git Bash）。
# 用法：source scripts/go-env.sh
# 本机把 Go 装在 D:\tools\go（便携包，不写注册表），模块与构建缓存放在 D:\gopath。
export GOROOT="/d/tools/go"
export GOPATH="/d/gopath"
export GOCACHE="/d/gopath/cache/go-build"
export GOMODCACHE="/d/gopath/pkg/mod"
export GOPROXY="https://goproxy.cn,direct"
export PATH="/d/tools/go/bin:/d/gopath/bin:$PATH"
