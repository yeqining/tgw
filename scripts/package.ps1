# Windows x64 独立版。BinDir 内为本次构建的 tgw.exe 和 workbench/，不会复制任何用户数据目录。
# 例：.\scripts\package.ps1 -BinDir .\dist\v0.5 -OutDir .\dist
param(
    [string]$BinDir = 'dist',
    [string]$OutDir = 'dist'
)
$ErrorActionPreference = 'Stop'
$env:PYTHONIOENCODING = 'utf-8'
python -I (Join-Path $PSScriptRoot 'workbench-release.py') --bin-dir $BinDir --out-dir $OutDir
if ($LASTEXITCODE -ne 0) { throw '独立版核对或打包失败' }
