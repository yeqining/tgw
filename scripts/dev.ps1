# 开发模式：启动网关（go run）与看板的 Vite 开发服务器。
# Vite 把 /api 与 /v1 代理到网关，看板代码改动后浏览器自动刷新，不需要重新构建。
# 按 Ctrl+C 同时结束两个进程。
[CmdletBinding()]
param([int]$Port = 8787)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
$gateway = $null
try {
    . "$PSScriptRoot/go-env.ps1" | Out-Null
    Write-Output "==> 启动网关（http://127.0.0.1:$Port），数据目录 .\data"
    $gateway = Start-Process -FilePath 'go' -ArgumentList @('run', './cmd/tgw', '--no-browser') -WorkingDirectory $root `
        -PassThru -NoNewWindow
    Write-Output '==> 启动看板开发服务器（Vite）。按 Ctrl+C 结束。'
    npm --prefix web run dev
} finally {
    if ($gateway -and -not $gateway.HasExited) {
        Write-Output '==> 停止网关'
        Stop-Process -Id $gateway.Id -Force -ErrorAction SilentlyContinue
    }
    Pop-Location
}
