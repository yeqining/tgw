# TGW 的 Go 环境脚本。
#   不带参数：只设置当前 PowerShell 会话的环境变量（每次新开终端后执行一次）。
#   -Persist ：另外写入当前用户的持久环境变量（GOPATH、GOCACHE、GOPROXY 与用户 PATH）。
# 本机把 Go 装在 D:\tools\go（便携包，不写注册表），模块与构建缓存放在 D:\gopath。
[CmdletBinding()]
param([switch]$Persist)

$ErrorActionPreference = 'Stop'

$goRoot = 'D:\tools\go'
$goPath = 'D:\gopath'

if (-not (Test-Path -LiteralPath (Join-Path $goRoot 'bin\go.exe'))) {
    [Console]::Error.WriteLine("ERROR: go.exe not found under $goRoot. Edit `$goRoot in this script.")
    exit 1
}

$env:GOPATH = $goPath
$env:GOCACHE = Join-Path $goPath 'cache\go-build'
$env:GOMODCACHE = Join-Path $goPath 'pkg\mod'
$env:GOPROXY = 'https://goproxy.cn,direct'
$env:GOROOT = $goRoot

function Add-ToPath([string]$pathValue, [string[]]$entries) {
    $parts = @($pathValue -split ';' | Where-Object { $_ -ne '' })
    foreach ($entry in $entries) {
        if ($parts -notcontains $entry) { $parts += $entry }
    }
    return ($parts -join ';')
}

$env:Path = Add-ToPath $env:Path @((Join-Path $goRoot 'bin'), (Join-Path $goPath 'bin'))

if ($Persist) {
    foreach ($kv in @(
        @{ Name = 'GOPATH'; Value = $goPath },
        @{ Name = 'GOCACHE'; Value = $env:GOCACHE },
        @{ Name = 'GOMODCACHE'; Value = $env:GOMODCACHE },
        @{ Name = 'GOPROXY'; Value = $env:GOPROXY }
    )) {
        [Environment]::SetEnvironmentVariable($kv.Name, $kv.Value, 'User')
        Write-Output "set user env $($kv.Name)=$($kv.Value)"
    }
    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    Write-Output "user PATH before: $userPath"
    $newPath = Add-ToPath $userPath @((Join-Path $goRoot 'bin'), (Join-Path $goPath 'bin'))
    if ($newPath -ne $userPath) {
        [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
        Write-Output "user PATH after:  $newPath"
    } else {
        Write-Output 'user PATH unchanged'
    }
}

& (Join-Path $goRoot 'bin\go.exe') version
