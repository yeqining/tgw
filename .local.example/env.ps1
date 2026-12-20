# 本机环境的模板。复制为仓库根目录的 `.local/`（已被 git 忽略），再按本机情况填写。
#
#   PowerShell 7：  . .\.local\env.ps1          （注意开头的点：要在当前会话里生效，不能另开进程）
#   Git Bash：      source .local/env.sh
#
# 这里只写「本机装了什么、在哪里」。与机器无关的做法写在 AGENTS.md 和 docs/development.md，
# 已跟踪的脚本（scripts/go-env.ps1、scripts/go-env.sh）读这里设置的变量，自己不写死路径。
# 不要把密钥、Token 或对外 Key 写进这里。

# ---- 工具在不在 PATH 上 ----
# 在 PATH 上的工具不必填路径。下面的变量只在工具不在 PATH 上、或者想换缓存位置时才需要。

# ---- Go（可选）----
# scripts/go-env.ps1 与 scripts/go-env.sh 读取这两个变量；都不设时脚本从 PATH 上的 go 读取。
# $env:TGW_GOROOT = 'C:\Go'          # 该目录下应有 bin\go.exe
# $env:TGW_GOPATH = 'C:\gopath'      # 模块与缓存的目录

# ---- Rust（v0.4 的 OpenWorker 引擎需要）----
# 上游 harness/rust-toolchain.toml 里的 channel 不带三元组。TGW_RUST_TOOLCHAIN 必须写完整的，
# 否则 rustup 会按本机默认 host 去找另一套工具链。
# $env:CARGO_HOME         = 'C:\tools\rust\cargo'
# $env:RUSTUP_HOME        = 'C:\tools\rust\rustup'
# $env:TGW_RUST_TOOLCHAIN = '1.96.0-x86_64-pc-windows-gnu'   # 版本以 third_party 里的 rust-toolchain.toml 为准
# $env:TGW_RUST_LINKER_DIR = 'C:\tools\mingw64\bin'          # 含 gcc.exe 与 dlltool.exe 的目录，放到 PATH 最前面
# $env:TGW_CARGO_JOBS = '1'   # 构建并行度；MinGW 的 dlltool 并行时会抢同名临时文件，填 1 可以避开

# ---- 看板端到端测试用的浏览器（可选）----
# 没有下载 Playwright 自带的浏览器时，填系统里已装的浏览器：'msedge' 或 'chrome'。
# $env:TGW_E2E_CHANNEL = 'msedge'

# ---- 生效（不要改）----
# Go 的环境由仓库里的 scripts/go-env.ps1 设置；Rust 的环境由同目录的 rust-env.ps1 设置。它们读上面取消注释的变量。
# 这里用 & 调用而不是点号加载那两个脚本：它们找不到工具时会 exit，用 & 调用只结束脚本自己，不会关掉当前 shell。
# 它们设置的都是进程级环境变量，& 调用后在本会话里照样生效。本文件自身必须用点号加载（见文件开头）。
$_tgwScripts = Join-Path (Split-Path -Parent $PSScriptRoot) 'scripts'
if ((Test-Path -LiteralPath "$_tgwScripts\go-env.ps1") -and ($env:TGW_GOROOT -or (Get-Command go -ErrorAction SilentlyContinue))) {
    & "$_tgwScripts\go-env.ps1" | Out-Null
}
Remove-Variable _tgwScripts -ErrorAction SilentlyContinue
if ((Test-Path -LiteralPath "$PSScriptRoot\rust-env.ps1") -and $env:TGW_RUST_TOOLCHAIN) {
    & "$PSScriptRoot\rust-env.ps1" | Out-Null
}

# ---- 本机说明 ----
# 路径之外的信息（磁盘余量、已知的偶发失败、端口占用）写在同目录的 NOTES.md 里。
