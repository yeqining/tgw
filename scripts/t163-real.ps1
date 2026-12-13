# T163 运行脚本：从本机 Claude Code 配置读取真实上游接入信息，只放进本次进程的环境变量，
# 不打印、不落盘。运行结束后进程环境随之消失。
$ErrorActionPreference = 'Stop'
$cfg = Get-Content "$env:USERPROFILE\.claude\settings.json" -Raw | ConvertFrom-Json
$env:TGW_T163_BASE_URL = $cfg.env.ANTHROPIC_BASE_URL
$env:TGW_T163_KEY = $cfg.env.ANTHROPIC_AUTH_TOKEN
$env:TGW_T163_MODEL = $cfg.env.ANTHROPIC_MODEL
if (-not $env:TGW_T163_KEY -or -not $env:TGW_T163_BASE_URL) { throw "没有读到真实上游配置" }
. .\scripts\go-env.ps1
$pattern = $args[0]
$extra = @()
if ($args.Count -gt 1) { $extra = $args[1..($args.Count - 1)] }
& go test -count=1 -timeout 40m -v ./tests/drill -run $pattern @extra 2>&1 |
    ForEach-Object { $_ -replace [regex]::Escape($env:TGW_T163_KEY), '<KEY已脱敏>' }
exit $LASTEXITCODE
