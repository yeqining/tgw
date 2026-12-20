# 本机环境的模板。复制为仓库根目录的 `.local/`（已被 git 忽略），再按本机情况填写。
#
#   Git Bash：      source .local/env.sh
#   PowerShell 7：  . .\.local\env.ps1          （注意开头的点：要在当前会话里生效，不能另开进程）
#
# 这里只写「本机装了什么、在哪里」。与机器无关的做法写在 AGENTS.md 和 docs/development.md，
# 已跟踪的脚本（scripts/go-env.ps1、scripts/go-env.sh）读这里设置的变量，自己不写死路径。
# 不要把密钥、Token 或对外 Key 写进这里。
#
# 两个 shell 的路径写法不同：这里用 Git Bash 的写法（/盘符/目录），PowerShell 用 Windows 写法（盘符:\目录）。

# ---- Go（可选）----
# scripts/go-env.sh 读取这两个变量；都不设时脚本从 PATH 上的 go 读取。
# export TGW_GOROOT=/path/to/go
# export TGW_GOPATH=/path/to/gopath

# ---- Rust（v0.4 的 OpenWorker 引擎需要）----
# 上游 harness/rust-toolchain.toml 里的 channel 不带三元组。TGW_RUST_TOOLCHAIN 必须写完整的，
# 否则 rustup 会按本机默认 host 去找另一套工具链。
# export CARGO_HOME=/c/tools/rust/cargo
# export RUSTUP_HOME=/c/tools/rust/rustup
# export TGW_RUST_TOOLCHAIN=1.96.0-x86_64-pc-windows-gnu   # 版本以 third_party 里的 rust-toolchain.toml 为准
# export TGW_RUST_LINKER_DIR=/c/tools/mingw64/bin          # 含 gcc.exe 与 dlltool.exe 的目录，放到 PATH 最前面
# export TGW_CARGO_JOBS=1   # 构建并行度；MinGW 的 dlltool 并行时会抢同名临时文件，填 1 可以避开

# ---- 看板端到端测试用的浏览器（可选）----
# 没有下载 Playwright 自带的浏览器时，填系统里已装的浏览器：msedge 或 chrome。
# export TGW_E2E_CHANNEL=msedge

# ---- 生效（不要改）----
# Go 的环境由仓库里的 scripts/go-env.sh 设置；Rust 的环境由同目录的 rust-env.sh 设置。它们读上面取消注释的变量。
# 只有能找到对应工具时才调用：没装 Rust 的机器上不会每次开 shell 都报一遍。
_tgw_local_root="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")/.." && pwd)"
if [ -f "$_tgw_local_root/scripts/go-env.sh" ] && { [ -n "${TGW_GOROOT:-}" ] || command -v go >/dev/null 2>&1; }; then
    . "$_tgw_local_root/scripts/go-env.sh"
fi
unset _tgw_local_root
_tgw_local_dir="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" && pwd)"
if [ -f "$_tgw_local_dir/rust-env.sh" ] && [ -n "${TGW_RUST_TOOLCHAIN:-}" ]; then
    . "$_tgw_local_dir/rust-env.sh"
fi
unset _tgw_local_dir

# ---- 本机说明 ----
# 路径之外的信息（磁盘余量、已知的偶发失败、端口占用）写在同目录的 NOTES.md 里。
