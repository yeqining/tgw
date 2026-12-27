# TGW 的 Rust 环境（Git Bash，可选：只在构建 v0.4 的 OpenWorker 引擎时需要）。
# 本脚本属于本机环境，不进仓库：放在 .local/，由 .local/env.sh 加载。
# 用法：source .local/rust-env.sh
#   source .local/rust-env.sh check    设置后报告各工具的版本，不构建任何东西
#
# 本脚本不写死任何路径。工具链不在 PATH 上时，由这些变量告诉它在哪里（写在 .local/env.sh，
# 模板见 .local.example/env.sh）：
#   TGW_RUST_TOOLCHAIN  完整的工具链名，如 1.96.0-x86_64-pc-windows-gnu
#   TGW_RUST_LINKER_DIR 含链接器的目录（Windows 的 GNU 工具链还需要 dlltool.exe），会放到 PATH 最前面
#   TGW_CARGO_JOBS      构建并行度
#   CARGO_HOME、RUSTUP_HOME  由 rustup 自己读取，这里只透传
#
# 为什么 TGW_RUST_TOOLCHAIN 必须是完整的名字：上游 harness/rust-toolchain.toml 里的 channel 不带三元组，
# 在那个目录下 rustup 会按本机默认 host 去找另一套工具链，找不到就联网下载。
_tgw_rust_to_posix() {
  if command -v cygpath >/dev/null 2>&1; then
    cygpath -u "$1"
  else
    printf '%s' "$1"
  fi
}

_tgw_rust_found=0
if [ -n "${CARGO_HOME:-}" ]; then
  _tgw_rust_cargo_bin="$(_tgw_rust_to_posix "$CARGO_HOME")/bin"
elif [ -f "${HOME:-}/.cargo/bin/rustup" ] || [ -f "${HOME:-}/.cargo/bin/rustup.exe" ]; then
  _tgw_rust_cargo_bin="${HOME:-}/.cargo/bin"
  export CARGO_HOME="${CARGO_HOME:-${HOME:-}/.cargo}"
elif command -v rustup >/dev/null 2>&1; then
  _tgw_rust_cargo_bin="$(dirname "$(command -v rustup)")"
else
  echo 'ERROR: rustup not found. Install Rust or set CARGO_HOME (see .local.example/env.sh).' >&2
fi
if [ -n "${_tgw_rust_cargo_bin:-}" ]; then
  if [ -x "$_tgw_rust_cargo_bin/rustup" ] || [ -f "$_tgw_rust_cargo_bin/rustup.exe" ]; then
    _tgw_rust_found=1
  fi
fi
if [ "$_tgw_rust_found" -ne 1 ]; then
  echo 'ERROR: rustup not found. Install Rust or set CARGO_HOME (see .local.example/env.sh).' >&2
else
  if [ -n "${TGW_RUST_TOOLCHAIN:-}" ]; then
    # 显式指定时不改系统或用户级的默认工具链，只对当前会话生效。
    export RUSTUP_TOOLCHAIN="$TGW_RUST_TOOLCHAIN"
  fi
  if [ -n "${TGW_CARGO_JOBS:-}" ]; then
    export CARGO_BUILD_JOBS="$TGW_CARGO_JOBS"
  fi

  # 链接器目录必须排在 PATH 最前面（同一台机器上可能有另一个版本或位数的 MinGW），
  # 所以每次都前置、不去重：PATH 里的重复条目无害。这里不重建整个 PATH，
  # 因为按 ':' 切分会切坏 Windows 写法的条目。
  _tgw_rust_prepend="$_tgw_rust_cargo_bin"
  if [ -n "${TGW_RUST_LINKER_DIR:-}" ]; then
    _tgw_rust_linker="$(_tgw_rust_to_posix "$TGW_RUST_LINKER_DIR")"
    if [ ! -d "$_tgw_rust_linker" ]; then
      echo "ERROR: TGW_RUST_LINKER_DIR does not exist: $TGW_RUST_LINKER_DIR" >&2
    else
      _tgw_rust_prepend="$_tgw_rust_linker:$_tgw_rust_prepend"
    fi
  fi
  export PATH="$_tgw_rust_prepend:$PATH"

  if [ "${1:-}" = "check" ]; then
    for _tgw_rust_tool in rustup cargo rustc; do
      if command -v "$_tgw_rust_tool" >/dev/null 2>&1; then
        printf '%-8s %s\n' "$_tgw_rust_tool" "$("$_tgw_rust_tool" --version 2>&1 | head -n 1)"
      else
        printf '%-8s 找不到\n' "$_tgw_rust_tool"
      fi
    done
    if [ -n "${TGW_RUST_LINKER_DIR:-}" ] && [ -d "${_tgw_rust_linker:-}" ]; then
      for _tgw_rust_name in gcc dlltool; do
        _tgw_rust_bin="$(command -v "$_tgw_rust_name" 2>/dev/null)"
        if [ -n "$_tgw_rust_bin" ]; then
          printf '%-8s %s\n' "$_tgw_rust_name" "$("$_tgw_rust_bin" --version 2>&1 | head -n 1)"
        else
          printf '%-8s 不在 %s\n' "$_tgw_rust_name" "$TGW_RUST_LINKER_DIR"
        fi
      done
    fi
    printf 'RUSTUP_TOOLCHAIN=%s\n' "${RUSTUP_TOOLCHAIN:-(未设，按目录里的 rust-toolchain.toml 与默认工具链)}"
    printf 'CARGO_BUILD_JOBS=%s\n' "${CARGO_BUILD_JOBS:-(未设)}"
  fi
fi
unset -f _tgw_rust_to_posix
unset _tgw_rust_found _tgw_rust_cargo_bin _tgw_rust_prepend _tgw_rust_linker _tgw_rust_tool _tgw_rust_name _tgw_rust_bin
