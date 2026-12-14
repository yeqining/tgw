# TGW 的 Go 环境脚本（可选：Go 已在 PATH 上时直接复用，否则按 TGW_GOROOT / GOROOT 查找）。
#   不带参数：设置当前 PowerShell 会话的环境变量。
#   -Persist ：另外写入当前用户的持久环境变量（GOPATH、GOCACHE、GOPROXY 与用户 PATH）。
[CmdletBinding()]
param([switch]$Persist)

$ErrorActionPreference = 'Stop'

$goRoot = if ($env:TGW_GOROOT) { $env:TGW_GOROOT } elseif ($env:GOROOT) { $env:GOROOT } else { '' }
if (-not $goRoot) {
    $cmd = Get-Command go -ErrorAction SilentlyContinue
    if ($cmd) {
        $goRoot = (& $cmd.Source env GOROOT).Trim()
    }
}
if (-not $goRoot -or -not (Test-Path -LiteralPath (Join-Path $goRoot 'bin\go.exe'))) {
    [Console]::Error.WriteLine('ERROR: go.exe not found. Add Go to PATH or set $env:TGW_GOROOT (e.g. C:\Go).')
    exit 1
}

$goPath = if ($env:TGW_GOPATH) { $env:TGW_GOPATH } elseif ($env:GOPATH) { $env:GOPATH } else { (& (Join-Path $goRoot 'bin\go.exe') env GOPATH).Trim() }

$env:GOPATH = $goPath
$env:GOCACHE = if ($env:GOCACHE) { $env:GOCACHE } else { Join-Path $goPath 'cache\go-build' }
$env:GOMODCACHE = if ($env:GOMODCACHE) { $env:GOMODCACHE } else { Join-Path $goPath 'pkg\mod' }
$goTmp = if ($env:GOTMPDIR) { $env:GOTMPDIR } else { Join-Path $goPath 'cache\go-tmp' }
if (-not (Test-Path -LiteralPath $goTmp)) { New-Item -ItemType Directory -Path $goTmp | Out-Null }
$env:GOTMPDIR = $goTmp
if (-not $env:GOPROXY) { $env:GOPROXY = 'https://goproxy.cn,direct' }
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
        @{ Name = 'GOTMPDIR'; Value = $env:GOTMPDIR },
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
