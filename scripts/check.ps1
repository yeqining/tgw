# 提交前的检查：格式、静态检查、全部测试、看板的 lint 与测试。
#   .\scripts\check.ps1              全部检查（不含端到端演练）
#   .\scripts\check.ps1 -GoOnly      只检查 Go 代码
#   .\scripts\check.ps1 -WithDrill   另外运行端到端的演练（约 15 分钟，会构建并启动真实的 TGW 进程；v0.1 时约 4 分钟）
[CmdletBinding()]
param(
    [switch]$GoOnly,
    [switch]$WithDrill
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
$failed = $false
# web/node_modules 里也有 Go 源码（某个前端依赖自带的），所以不能写 ./...，要显式列出包。
# tests/drill 是验收用的演练，默认不跑，用 -WithDrill 打开。
$pkgs = @('./cmd/...', './internal/...', './tools/...', './tests/integration', './web')
$testArgs = @()
if ($WithDrill) {
    $pkgs = @('./cmd/...', './internal/...', './tools/...', './tests/...', './web')
    # tests/drill 含 v0.1 与 v0.2 全量演练，实测已达 608 秒，超过 go test 默认的 10 分钟单包上限风险很大。
    $testArgs = @('-timeout', '20m')
}

function Step([string]$name, [scriptblock]$body) {
    Write-Output "==> $name"
    & $body
    if ($LASTEXITCODE -ne 0) { $script:failed = $true; Write-Output "    失败" } else { Write-Output '    通过' }
}

try {
    . "$PSScriptRoot/go-env.ps1" | Out-Null

    Step 'gofmt（应无输出）' { gofmt -l cmd internal web tools tests }
    # gofmt -l 即使列出了文件也返回 0，所以单独检查输出。
    $unformatted = gofmt -l cmd internal web tools tests
    if ($unformatted) { $failed = $true; Write-Output "    这些文件需要格式化：$unformatted" }

    Step 'go vet' { go vet @pkgs }
    Step 'go test' { go test @testArgs @pkgs }

    if (-not $GoOnly) {
        if (Test-Path -LiteralPath 'web/node_modules') {
            Step '看板 lint' { npm --prefix web run lint }
            Step '看板格式（Prettier）' { npm --prefix web run format:check }
            Step '看板测试' { npm --prefix web run test }
        } else {
            Write-Output '==> 跳过看板检查（web/node_modules 不存在，先运行 scripts/build.ps1）'
        }
    }
} finally {
    Pop-Location
}
if ($failed) { Write-Output '检查未通过'; exit 1 }
Write-Output '全部检查通过'
