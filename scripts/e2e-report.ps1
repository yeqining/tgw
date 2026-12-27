# 端到端测试的辅助脚本：用 JSON 报告器重跑一遍，再把失败原因按 UTF-8 打印出来。
# 直接在控制台里跑 npm run test:e2e 时中文输出会乱码，且失败信息被长日志淹没。
#   .\scripts\e2e-report.ps1            跑全部用例
#   .\scripts\e2e-report.ps1 -List      只列出上一次的失败原因，不重跑
#
# 本脚本不负责构建：跑之前先执行 scripts/build.ps1，否则测的是旧程序。
# 仓库根有 tgw-e2e.exe 时优先用它（TGW_BIN），这样构建到别的文件名就不会覆盖可能正在
# 运行的 tgw.exe。例如只改了 Go 代码时：.\scripts\build.ps1 -SkipWeb -Output tgw-e2e.exe
param(
    [switch]$List
)
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$root = Split-Path -Parent $PSScriptRoot
$report = Join-Path $root '.e2e-last.json'

if (-not $List) {
    Push-Location (Join-Path $root 'web')
    try {
        # 不覆盖仓库根的 tgw.exe：使用者可能正运行着它。有 tgw-e2e.exe 时用它。
        $e2eBin = Join-Path $root 'tgw-e2e.exe'
        if (Test-Path -LiteralPath $e2eBin) { $env:TGW_BIN = $e2eBin }
        # 没有下载 Playwright 自带的浏览器时，默认用系统里已装的 Edge；要换浏览器设 TGW_E2E_CHANNEL（可写在 .local/env.ps1）。
        if (-not $env:TGW_E2E_CHANNEL) { $env:TGW_E2E_CHANNEL = 'msedge' }
        $env:PLAYWRIGHT_JSON_OUTPUT_NAME = $report
        & npx playwright test --reporter=json 2>&1 | Out-Null
    } finally {
        Pop-Location
    }
}

$json = Get-Content -LiteralPath $report -Raw -Encoding UTF8 | ConvertFrom-Json
foreach ($suite in $json.suites) {
    foreach ($spec in $suite.specs) {
        foreach ($test in $spec.tests) {
            foreach ($result in $test.results) {
                if ($result.status -eq 'passed') { continue }
                $where = $result.error.location
                $rel = if ($where) { $where.url -replace [regex]::Escape($root), '' } else { '?' }
                $line = if ($where) { $where.line } else { '?' }
                Write-Output ('=== FAIL: ' + $spec.title)
                Write-Output ('    at: ' + $rel + ':' + $line)
                $head = ($result.error.message -split "`n") | Select-Object -First 24
                foreach ($l in $head) { Write-Output ('    ' + $l) }
            }
        }
    }
}
Write-Output ('SUMMARY: ' + $json.stats.expected + ' passed, ' + $json.stats.unexpected + ' failed, ' + $json.stats.skipped + ' skipped')
