# TGW 的 Rust 环境（可选：只在构建 v0.4 的 OpenWorker 引擎时需要）。
# 本脚本属于本机环境，不进仓库：放在 .local/，由 .local/env.ps1 加载。
#   不带参数：设置当前 PowerShell 会话的环境变量。
#   -Check   ：设置后报告各工具的版本，缺哪个就报哪个，不构建任何东西。
#
# 本脚本不写死任何路径。工具链不在 PATH 上时，由这些变量告诉它在哪里（写在 .local/env.ps1，
# 模板见 .local.example/env.ps1）：
#   TGW_RUST_TOOLCHAIN  完整的工具链名，如 1.96.0-x86_64-pc-windows-gnu
#   TGW_RUST_LINKER_DIR 含链接器的目录（Windows 的 GNU 工具链还需要 dlltool.exe），会放到 PATH 最前面
#   TGW_CARGO_JOBS      构建并行度
#   CARGO_HOME、RUSTUP_HOME  由 rustup 自己读取，这里只透传
#
# 为什么 TGW_RUST_TOOLCHAIN 必须是完整的名字：上游 harness/rust-toolchain.toml 里的 channel 不带三元组，
# 在那个目录下 rustup 会按本机默认 host 去找另一套工具链，找不到就联网下载。
[CmdletBinding()]
param([switch]$Check)

$ErrorActionPreference = 'Stop'

if (-not $env:CARGO_HOME) {
    $cargoHome = Join-Path $env:USERPROFILE '.cargo'
    if (Test-Path -LiteralPath $cargoHome) { $env:CARGO_HOME = $cargoHome }
}

function Find-Rustup {
    if ($env:CARGO_HOME) {
        $candidate = Join-Path $env:CARGO_HOME 'bin\rustup.exe'
        if (Test-Path -LiteralPath $candidate) { return $candidate }
    }
    $found = Get-Command rustup.exe -ErrorAction SilentlyContinue
    if ($found) { return $found.Source }
    return $null
}

$rustup = Find-Rustup
if (-not $rustup) {
    [Console]::Error.WriteLine('ERROR: rustup.exe not found. Install Rust or set $env:CARGO_HOME (see .local.example/env.ps1).')
    exit 1
}
$cargoBin = Split-Path -Parent $rustup

if ($env:TGW_RUST_TOOLCHAIN) {
    # 显式指定时不改系统或用户级的默认工具链，只对当前会话生效。
    $env:RUSTUP_TOOLCHAIN = $env:TGW_RUST_TOOLCHAIN
}
if ($env:TGW_CARGO_JOBS) {
    $env:CARGO_BUILD_JOBS = $env:TGW_CARGO_JOBS
}

$pathEntries = @($cargoBin)
if ($env:TGW_RUST_LINKER_DIR) {
    if (-not (Test-Path -LiteralPath $env:TGW_RUST_LINKER_DIR)) {
        [Console]::Error.WriteLine("ERROR: TGW_RUST_LINKER_DIR does not exist: $env:TGW_RUST_LINKER_DIR")
        exit 1
    }
    # 链接器目录必须排在 PATH 最前面（同一台机器上可能有另一个版本或位数的 MinGW）。
    $pathEntries = @($env:TGW_RUST_LINKER_DIR) + $pathEntries
}
# 每次都前置、不去重：PATH 里的重复条目无害。
$prepend = ($pathEntries -join ';')
if ($env:Path) { $env:Path = "$prepend;$env:Path" } else { $env:Path = $prepend }

if ($Check) {
    foreach ($tool in @('rustup', 'cargo', 'rustc')) {
        $cmd = Get-Command $tool -ErrorAction SilentlyContinue
        if ($cmd) { Write-Output ("{0,-8} {1}" -f $tool, (& $cmd.Source --version 2>$null | Select-Object -First 1)) }
        else { Write-Output ("{0,-8} 找不到" -f $tool) }
    }
    if ($env:TGW_RUST_LINKER_DIR) {
        foreach ($name in @('gcc.exe', 'dlltool.exe')) {
            $p = Join-Path $env:TGW_RUST_LINKER_DIR $name
            if (Test-Path -LiteralPath $p) { Write-Output ("{0,-8} {1}" -f $name, ((& $p --version 2>$null | Select-Object -First 1))) }
            else { Write-Output ("{0,-8} 不在 {1}" -f $name, $env:TGW_RUST_LINKER_DIR) }
        }
    }
    Write-Output ("RUSTUP_TOOLCHAIN={0}" -f $(if ($env:RUSTUP_TOOLCHAIN) { $env:RUSTUP_TOOLCHAIN } else { '(未设，按目录里的 rust-toolchain.toml 与默认工具链)' }))
    Write-Output ("CARGO_BUILD_JOBS={0}" -f $(if ($env:CARGO_BUILD_JOBS) { $env:CARGO_BUILD_JOBS } else { '(未设)' }))
}
