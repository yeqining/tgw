# TGW 的 Go 环境脚本（Git Bash，可选）。
# 用法：source scripts/go-env.sh
# 若 Go 未加入 PATH，可通过环境变量指定便携包位置：
#   export TGW_GOROOT=/path/to/go
#   export TGW_GOPATH=/path/to/gopath
_tgw_to_posix() {
  if command -v cygpath >/dev/null 2>&1; then
    cygpath -u "$1"
  else
    printf '%s' "$1"
  fi
}

if [ -n "${TGW_GOROOT:-}" ]; then
  export GOROOT="$(_tgw_to_posix "$TGW_GOROOT")"
elif [ -z "${GOROOT:-}" ] && command -v go >/dev/null 2>&1; then
  export GOROOT="$(_tgw_to_posix "$(go env GOROOT)")"
fi

if [ -n "${TGW_GOPATH:-}" ]; then
  export GOPATH="$(_tgw_to_posix "$TGW_GOPATH")"
elif [ -z "${GOPATH:-}" ] && command -v go >/dev/null 2>&1; then
  export GOPATH="$(_tgw_to_posix "$(go env GOPATH)")"
fi

if [ -n "${GOROOT:-}" ]; then
  export PATH="$GOROOT/bin:$PATH"
fi
if [ -n "${GOPATH:-}" ]; then
  export GOCACHE="${GOCACHE:-$GOPATH/cache/go-build}"
  export GOMODCACHE="${GOMODCACHE:-$GOPATH/pkg/mod}"
  export GOTMPDIR="${GOTMPDIR:-$GOPATH/cache/go-tmp}"
  mkdir -p "$GOTMPDIR"
  export PATH="$GOPATH/bin:$PATH"
fi
export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"
unset -f _tgw_to_posix
