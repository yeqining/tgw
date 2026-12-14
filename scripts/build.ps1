# 构建 TGW：先构建看板的静态文件，再编译出单个可执行文件。
#   .\scripts\build.ps1              完整构建（看板 + 网关）
#   .\scripts\build.ps1 -SkipWeb     跳过看板构建（例如只改了 Go 代码）
[CmdletBinding()]
param(
    [switch]$SkipWeb,
    [string]$Output = 'tgw.exe'
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
    if (-not $SkipWeb) {
        if (-not (Test-Path -LiteralPath 'web/node_modules')) {
            Write-Output '==> npm ci（首次构建需要安装看板依赖）'
            npm --prefix web ci
            if ($LASTEXITCODE -ne 0) { throw 'npm ci 失败' }
        }
        Write-Output '==> 构建看板（web/dist）'
        npm --prefix web run build
        if ($LASTEXITCODE -ne 0) { throw '看板构建失败' }
    }
    Write-Output '==> 编译网关'
    # 加载 Go 环境（若 Go 未在 PATH 上，可先设置 TGW_GOROOT / TGW_GOPATH）。
    . "$PSScriptRoot/go-env.ps1" | Out-Null
    go build -ldflags '-s -w' -o $Output ./cmd/tgw
    if ($LASTEXITCODE -ne 0) { throw '编译失败' }
    $size = [math]::Round((Get-Item -LiteralPath $Output).Length / 1MB, 1)
    Write-Output "==> 完成：$Output（$size MB）。默认运行：.\$Output（自动在同级生成隐藏目录 .tgw 与 .tmp；兼容旧目录可加 --data-dir .\data）"
} finally {
    Pop-Location
}
