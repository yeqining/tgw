# 提交前的检查：格式、静态检查、全部测试、看板的 lint 与测试。
#   .\scripts\check.ps1              全部检查（不含端到端演练）
#   .\scripts\check.ps1 -GoOnly      只检查 Go 代码
#   .\scripts\check.ps1 -Changed     只检查相对 HEAD 改动涉及的范围：
#                                    Go 包（非测试文件改动会带上依赖它的包）/ 看板有改动时跑看板检查
#   .\scripts\check.ps1 -Short       给 go test 传 -short，跳过依赖真实时钟等待与计时的慢用例
#   .\scripts\check.ps1 -WithDrill   另外运行端到端的演练（约 20 分钟，会构建并启动真实的 TGW 进程；v0.1 时约 4 分钟）。
#                                    演练在所有其他检查之后单独跑，不与其他包争 CPU（并发时 SC-009 等计时用例会误报）
#   .\scripts\check.ps1 -WithDrill -Short  演练只跑不依赖真实时钟等待的用例
#   .\scripts\check.ps1 -DrillOnly -Run '^TestV4DrillManaged'  只跑匹配的演练用例（定向回归用）
[CmdletBinding()]
param(
    [switch]$GoOnly,
    [switch]$WithDrill,
    [switch]$Changed,
    [switch]$Short,
    [switch]$DrillOnly,
    [string]$Run = ''
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$total = [Diagnostics.Stopwatch]::StartNew()
$failed = $false

function Step([string]$name, [scriptblock]$body) {
    Write-Output "==> $name"
    $sw = [Diagnostics.Stopwatch]::StartNew()
    & $body
    $sw.Stop()
    if ($LASTEXITCODE -ne 0) {
        $script:failed = $true
        Write-Output ("    失败（{0:N1} 秒）" -f $sw.Elapsed.TotalSeconds)
    } else {
        Write-Output ("    通过（{0:N1} 秒）" -f $sw.Elapsed.TotalSeconds)
    }
}

# 相对 HEAD 的改动文件（已暂存、未暂存、未跟踪），路径用 /。
function Get-ChangedFiles([string]$repo) {
    $files = @()
    $diff = & git -C $repo diff --name-only --no-renames HEAD 2>$null
    if ($LASTEXITCODE -eq 0 -and $diff) { $files += @($diff) }
    $untracked = & git -C $repo ls-files --others --exclude-standard 2>$null
    if ($LASTEXITCODE -eq 0 -and $untracked) { $files += @($untracked) }
    return @($files | Where-Object { $_ } | ForEach-Object { $_ -replace '\\', '/' } | Sort-Object -Unique)
}

# 把改动文件映射到要跑的 Go 包；非测试的 .go 文件改动带上反向依赖。
function Get-ChangedGoPackages([string[]]$files) {
    $allPkgs = @('./cmd/...', './internal/...', './tools/...', './tests/integration', './web')
    $listed = & go list @allPkgs 2>$null
    if ($LASTEXITCODE -ne 0) { throw 'go list 失败，无法计算改动影响的 Go 包' }
    $known = @{}   # './dir' -> import path
    foreach ($p in $listed) {
        $known[('./' + ($p -replace '^tgw/', ''))] = [string]$p
    }
    $direct = @{}
    $directImport = @{}
    $needDependents = $false
    $drillChanged = $false
    $e2eChanged = $false
    foreach ($f in $files) {
        if ($f -match '^tests/drill/' -or $f -eq 'tests/drill') { $drillChanged = $true; continue }
        if ($f -match '^web/e2e/' -or $f -match '^web/playwright\.config') { $e2eChanged = $true; continue }
        if ($f -notmatch '^[^/]+/') { continue }
        if ($f -match '\.go$') {
            $dir = (Split-Path -Parent $f) -replace '\\', '/'
            $key = './' + $dir
            if ($known.ContainsKey($key)) {
                $direct[$key] = $true
                $directImport[$known[$key]] = $true
                if ($f -notmatch '_test\.go$') { $needDependents = $true }
            }
            continue
        }
        # 非 Go 文件（testdata、嵌入资源等）：向上找最近的已登记包目录。
        $dir = (Split-Path -Parent $f) -replace '\\', '/'
        while ($dir) {
            $key = './' + $dir
            if ($known.ContainsKey($key)) { $direct[$key] = $true; break }
            $dir = (Split-Path -Parent $dir) -replace '\\', '/'
        }
    }
    if ($needDependents -and $directImport.Count -gt 0) {
        $meta = & go list -f '{{.ImportPath}} {{range .Deps}}{{.}} {{end}}' @allPkgs 2>$null
        if ($LASTEXITCODE -eq 0) {
            foreach ($line in $meta) {
                $parts = @($line -split ' ', 2)
                if ($parts.Count -lt 2) { continue }
                $deps = @($parts[1] -split '\s+' | Where-Object { $_ })
                foreach ($dep in $directImport.Keys) {
                    if ($deps -contains $dep) {
                        $direct['./' + ($parts[0] -replace '^tgw/', '')] = $true
                        break
                    }
                }
            }
        }
    }
    return [pscustomobject]@{
        Packages     = @($direct.Keys | Sort-Object)
        DrillChanged = $drillChanged
        E2eChanged   = $e2eChanged
    }
}

Push-Location $root
try {
    . "$PSScriptRoot/go-env.ps1" | Out-Null

    $allGoPkgs = @('./cmd/...', './internal/...', './tools/...', './tests/integration', './web')
    $files = @()
    $selectedGo = @()
    $runGo = $true
    $runWeb = -not $GoOnly
    $skipAll = $false
    $drillChanged = $false
    $e2eChanged = $false

    if ($Changed) {
        $files = @(Get-ChangedFiles $root)
        if ($files.Count -eq 0) {
            Write-Output '没有相对 HEAD 的改动（含未跟踪文件），跳过检查。'
            $skipAll = $true
        } else {
            $mapped = Get-ChangedGoPackages $files
            $selectedGo = @($mapped.Packages)
            $drillChanged = $mapped.DrillChanged
            $e2eChanged = $mapped.E2eChanged
            $webChanged = @($files | Where-Object { $_ -match '^web/' -and $_ -notmatch '^web/e2e/' -and $_ -notmatch '^web/playwright\.config' }).Count -gt 0
            $runGo = $selectedGo.Count -gt 0
            $runWeb = (-not $GoOnly) -and $webChanged
            Write-Output ("改动文件 {0} 个；受影响的 Go 包：{1}" -f $files.Count, $(if ($selectedGo.Count -gt 0) { $selectedGo -join ' ' } else { '无' }))
            if ($drillChanged -and -not ($WithDrill -or $DrillOnly)) {
                Write-Output '提示：tests/drill 有改动；用 -WithDrill，或 -DrillOnly -Run <正则> 定向验证演练。'
            }
            if ($e2eChanged -and -not $DrillOnly) {
                Write-Output '提示：web/e2e 有改动；需要构建后运行 npm --prefix web run test:e2e。'
            }
        }
    }
    if ($DrillOnly) {
        $runGo = $false
        $runWeb = $false
    }

    $testArgs = @()
    if ($Short) { $testArgs += '-short' }
    # -Short 跳过依赖真实时钟等待或计时（负载敏感）的演练用例，不动原有用例的代码。
    $shortSkip = '^(TestV2DrillSC111HighPriorityYieldsLowFiveRounds|TestV2DrillSC113YieldTimeNotCountedAsQuotaWait|TestV2DrillSC110WaitAndFinishUnattended|TestSC001FailoverSuccessRate|TestS5RateLimitAndQuota|TestS2QuotaResetsWithoutTraffic|TestSC005WindowReset|TestSC009Latency|TestV2DrillCLISubmitLatency)$'
    $drillArgs = @('-timeout', '30m')
    if ($Short) { $drillArgs += @('-short', '-skip', $shortSkip) }
    if ($Run) { $drillArgs += @('-run', $Run, '-count=1') }

    if (-not $skipAll) {
        if ($runGo) {
            $goPkgs = @(if ($Changed) { $selectedGo } else { $allGoPkgs })
            $gofmtTargets = @(if ($Changed) {
                $files | Where-Object { $_ -match '\.go$' } | Where-Object { Test-Path -LiteralPath (Join-Path $root $_) }
            } else {
                'cmd', 'internal', 'web', 'tools', 'tests'
            })
            Step 'gofmt（应无输出）' { if ($gofmtTargets.Count -gt 0) { gofmt -l @gofmtTargets } }
            # gofmt -l 即使列出了文件也返回 0，所以单独检查输出。
            $unformatted = if ($gofmtTargets.Count -gt 0) { gofmt -l @gofmtTargets } else { '' }
            if ($unformatted) { $failed = $true; Write-Output "    这些文件需要格式化：$unformatted" }
            Step 'go vet' { go vet @goPkgs }
            Step 'go test' { go test @testArgs @goPkgs }
        }

        if ($runWeb) {
            if (Test-Path -LiteralPath 'web/node_modules') {
                Step '看板 lint' { npm --prefix web run lint }
                Step '看板格式（Prettier）' { npm --prefix web run format:check }
                Step '看板测试' { npm --prefix web run test }
            } else {
                Write-Output '==> 跳过看板检查（web/node_modules 不存在，先运行 scripts/build.ps1）'
            }
        }

        if ($WithDrill -or $DrillOnly) {
            if ($failed) {
                Write-Output '==> 跳过端到端演练（前面的检查未通过；修复后重跑，或单独用 -DrillOnly 验证）'
            } else {
                # 演练放在最后单独跑：它用真实时钟与延迟断言，与其他重包并发会误报。
                Step '端到端演练（tests/drill）' { go test @drillArgs ./tests/drill }
            }
        }
    }
} finally {
    Pop-Location
    $total.Stop()
}
Write-Output ("总耗时 {0:N1} 秒" -f $total.Elapsed.TotalSeconds)
if ($failed) { Write-Output '检查未通过'; exit 1 }
Write-Output '全部检查通过'
