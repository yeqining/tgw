# 提交前的检查：格式、静态检查、全部测试、看板的 lint 与测试。
#   .\scripts\check.ps1              全部检查（不含端到端演练）
#   .\scripts\check.ps1 -GoOnly      只检查 Go 代码
#   另外核对工作台的上游副本、来源清单与补丁重放（third_party/openworker/app，需要 Python；-GoOnly 时不跑）。
#   .\scripts\check.ps1 -Changed     只检查相对 HEAD 改动涉及的范围：
#                                    Go 包（非测试文件改动会带上依赖它的包）/ 看板有改动时跑看板检查
#   .\scripts\check.ps1 -Short       给 go test 传 -short，跳过依赖真实时钟等待与计时的慢用例
#   .\scripts\check.ps1 -WithDrill   另外运行端到端的演练（约 20 分钟，会构建并启动真实的 TGW 进程；v0.1 时约 4 分钟）。
#                                    演练在所有其他检查之后单独跑，不与其他包争 CPU（并发时 SC-009 等计时用例会误报）
#   .\scripts\check.ps1 -WithDrill -Short  演练只跑不依赖真实时钟等待的用例
#   .\scripts\check.ps1 -DrillOnly -Run '^TestV4DrillManaged'  只跑匹配的演练用例（定向回归用）
#   .\scripts\check.ps1 -WithDrill -DrillParallel 1  演练改成单个进程串行（默认 4 路并行，见 Invoke-DrillParallel）
[CmdletBinding()]
param(
    [switch]$GoOnly,
    [switch]$WithDrill,
    [switch]$Changed,
    [switch]$Short,
    [switch]$DrillOnly,
    [string]$Run = '',
    [int]$DrillParallel = 4
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$total = [Diagnostics.Stopwatch]::StartNew()
$failed = $false
if ($DrillParallel -lt 1 -or $DrillParallel -gt 8) { throw '-DrillParallel 取 1 到 8' }

# 计时敏感的演练用例：断言里有毫秒或秒级的界线，只在没有其他演练进程时跑。
$drillSolo = '^(TestSC009Latency|TestV2DrillCLISubmitLatency|TestS3Recovery|TestS7AllDown|TestSC005WindowReset|TestS5RateLimitAndQuota|TestS2QuotaResetsWithoutTraffic|TestV2DrillCodex)$'
# 已知耗时较长的用例（秒），用于第一次分配；之后用上次实测的耗时（%TEMP%\tgw-drill-parallel\durations.json）。
$drillDefaultSeconds = @{
    'TestV2DrillFR142YieldPersistsAcrossRestart'      = 182
    'TestV2DrillFR142YieldPersistsDuringRetry'        = 156
    'TestV2DrillSC111HighPriorityYieldsLowFiveRounds' = 123
    'TestV2DrillSC113YieldTimeNotCountedAsQuotaWait'  = 121
    'TestSC001FailoverSuccessRate'                    = 96
    'TestV4DrillManagedMixedYield'                    = 68
    'TestV2DrillSC110WaitAndFinishUnattended'         = 61
    'TestV4DrillManagedCrashWindows'                  = 45
    'TestV4DrillManagedExtendBudget'                  = 32
    'TestV4DrillManagedSpecRecoveryAndAcceptance'     = 30
    'TestV4DrillManagedSpecLifecycle'                 = 22
    'TestV4DrillManagedDecisions'                     = 21
    'TestV4DrillManagedRealPackage'                   = 19
}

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

# 演练并行。tests/drill 是一个 Go 包，包内用例只能串行；这里不改用例代码，按用例名单分给多个
# `go test -run` 进程。计时敏感的用例（$drillSolo）先在一个进程里串行跑完，其余按耗时做最长优先分配；
# 并行失败的用例最后串行复跑一次，区分并发干扰与真实失败。返回 Ok 与要打印的行。
function Invoke-DrillParallel([string]$repo, [int]$workers, [string]$skipPattern) {
    $lines = New-Object System.Collections.Generic.List[string]
    Push-Location $repo
    try { $listed = & go test -list '^Test' ./tests/drill 2>$null } finally { Pop-Location }
    if ($LASTEXITCODE -ne 0) { $lines.Add('    列出演练用例失败：tests/drill 编译不过'); return [pscustomobject]@{ Ok = $false; Lines = $lines } }
    $names = @($listed | Where-Object { $_ -match '^Test[A-Za-z0-9_]+$' -and $_ -ne 'TestMain' })
    if ($skipPattern) { $names = @($names | Where-Object { -not [regex]::IsMatch($_, $skipPattern) }) }
    if ($names.Count -eq 0) { $lines.Add('    没有要跑的演练用例'); return [pscustomobject]@{ Ok = $true; Lines = $lines } }

    # 每次运行一个日志子目录（按进程号），多个会话同时跑互不覆盖；耗时表共用，两小时前的旧日志顺手清掉。
    $baseDir = Join-Path ([IO.Path]::GetTempPath()) 'tgw-drill-parallel'
    $logDir = Join-Path $baseDir ('run-' + $PID)
    New-Item -ItemType Directory -Force -Path $logDir | Out-Null
    Get-ChildItem -LiteralPath $baseDir -Directory -Filter 'run-*' -ErrorAction SilentlyContinue |
        Where-Object { $_.LastWriteTime -lt (Get-Date).AddHours(-2) -and $_.FullName -ne $logDir } |
        Remove-Item -Recurse -Force -ErrorAction SilentlyContinue
    $durFile = Join-Path $baseDir 'durations.json'
    $known = @{}
    if (Test-Path -LiteralPath $durFile) {
        try {
            (Get-Content -LiteralPath $durFile -Raw -Encoding UTF8 | ConvertFrom-Json).PSObject.Properties |
                ForEach-Object { $known[$_.Name] = [double]$_.Value }
        } catch { }
    }
    function Get-Weight([string]$n) {
        if ($known.ContainsKey($n)) { return $known[$n] }
        if ($drillDefaultSeconds.ContainsKey($n)) { return [double]$drillDefaultSeconds[$n] }
        return 12.0
    }
    function To-Regex([string[]]$items) { return ('^(' + (($items | ForEach-Object { [regex]::Escape($_) }) -join '|') + ')$') }
    $goExe = (Get-Command go).Source
    $extra = @()
    if ($skipPattern) { $extra = @('-skip', $skipPattern) }

    function Start-DrillJob([string]$name, [string]$runRegex, [string[]]$extraArgs) {
        $argv = @('test', '-timeout', '30m', '-v', '-count=1') + $extraArgs + @('-run', $runRegex, './tests/drill')
        $psi = New-Object System.Diagnostics.ProcessStartInfo
        $psi.FileName = $goExe
        $psi.Arguments = ($argv -join ' ')
        $psi.WorkingDirectory = $repo
        $psi.UseShellExecute = $false
        $psi.RedirectStandardOutput = $true
        $psi.RedirectStandardError = $true
        # 不去按控制台代码页解码：日志里是 Go 测试输出的 UTF-8，误按 GBK 解码会乱码并吃掉换行。
        $psi.StandardOutputEncoding = [Text.Encoding]::UTF8
        $psi.StandardErrorEncoding = [Text.Encoding]::UTF8
        $proc = [Diagnostics.Process]::Start($psi)
        return [pscustomobject]@{
            Name = $name; Regex = $runRegex; Proc = $proc
            Out  = $proc.StandardOutput.ReadToEndAsync(); Err = $proc.StandardError.ReadToEndAsync()
            Sw   = [Diagnostics.Stopwatch]::StartNew()
        }
    }
    function Wait-DrillJob($job) {
        $job.Proc.WaitForExit()
        $job.Sw.Stop()
        $seconds = [int]$job.Sw.Elapsed.TotalSeconds
        try { $seconds = [int](($job.Proc.ExitTime - $job.Proc.StartTime).TotalSeconds) } catch { }
        $text = $job.Out.Result + $job.Err.Result
        $log = Join-Path $logDir ($job.Name + '.log')
        [IO.File]::WriteAllText($log, $text, [Text.UTF8Encoding]::new($false))
        $fails = @([regex]::Matches($text, '(?m)--- FAIL: (Test[A-Za-z0-9_]+) ') | ForEach-Object { $_.Groups[1].Value } | Select-Object -Unique)
        foreach ($m in [regex]::Matches($text, '--- (?:PASS|FAIL): (Test[A-Za-z0-9_]+) \(([0-9.]+)s\)')) {
            $known[$m.Groups[1].Value] = [double]$m.Groups[2].Value
        }
        return [pscustomobject]@{ Name = $job.Name; Code = $job.Proc.ExitCode; Seconds = $seconds; Fails = $fails; Text = $text; Log = $log }
    }
    function Add-Tail($r, [int]$count) {
        $arr = @($r.Text -split "`r?`n")
        if ($arr.Count -eq 0) { return }
        $start = [Math]::Max(0, $arr.Count - $count)
        $lines.Add(("    ----- {0} 的最后 {1} 行（完整日志 {2}）-----" -f $r.Name, ($arr.Count - $start), $r.Log))
        foreach ($l in $arr[$start..($arr.Count - 1)]) { $lines.Add('    ' + $l) }
    }

    $ok = $true
    $bad = @()
    $solo = @(); $rest = @($names)
    if ($names.Count -gt $workers) {
        $solo = @($names | Where-Object { [regex]::IsMatch($_, $drillSolo) })
        $rest = @($names | Where-Object { -not [regex]::IsMatch($_, $drillSolo) })
    }
    $lines.Add(("    共 {0} 项：计时敏感 {1} 项独占串行，其余 {2} 项分给 {3} 路并行；日志目录 {4}" -f $names.Count, $solo.Count, $rest.Count, $workers, $logDir))
    if ($solo.Count -gt 0) {
        $r = Wait-DrillJob (Start-DrillJob 'solo' (To-Regex $solo) $extra)
        $lines.Add(("    独占串行：{0} 项，退出码 {1}，{2} 秒" -f $solo.Count, $r.Code, $r.Seconds))
        if ($r.Code -ne 0) {
            if ($r.Fails.Count -gt 0) { $bad += $r.Fails } else { $ok = $false }
            Add-Tail $r 40
        }
    }
    if ($rest.Count -gt 0) {
        $order = @($rest | ForEach-Object { [pscustomobject]@{ Name = $_; W = (Get-Weight $_) } } | Sort-Object W -Descending | ForEach-Object { $_.Name })
        $bins = @(); $loads = @()
        for ($i = 0; $i -lt $workers; $i++) { $bins += ,(New-Object System.Collections.Generic.List[string]); $loads += 0.0 }
        foreach ($n in $order) {
            $min = 0
            for ($j = 1; $j -lt $workers; $j++) { if ($loads[$j] -lt $loads[$min]) { $min = $j } }
            $bins[$min].Add($n); $loads[$min] += (Get-Weight $n)
        }
        $jobs = @()
        for ($i = 0; $i -lt $workers; $i++) {
            if ($bins[$i].Count -eq 0) { continue }
            $jobs += Start-DrillJob ("worker-" + ($i + 1)) (To-Regex @($bins[$i].ToArray())) $extra
        }
        foreach ($job in $jobs) {
            $r = Wait-DrillJob $job
            $lines.Add(("    {0}：退出码 {1}，{2} 秒" -f $r.Name, $r.Code, $r.Seconds))
            if ($r.Code -ne 0) {
                if ($r.Fails.Count -gt 0) { $bad += $r.Fails } else { $ok = $false }
                Add-Tail $r 40
            }
        }
    }
    if ($bad.Count -gt 0) {
        $bad = @($bad | Select-Object -Unique)
        $lines.Add(("    并行下失败的用例，串行复跑一次：{0}" -f ($bad -join ', ')))
        $r = Wait-DrillJob (Start-DrillJob 'retry' (To-Regex $bad) ($extra + @('-count=1')))
        if ($r.Code -eq 0) {
            $lines.Add(("    注意：这些用例并行时失败、串行复跑通过（{0} 秒），按并发干扰的偶发记录；日志 {1}" -f $r.Seconds, $r.Log))
        } else {
            $ok = $false
            $lines.Add(("    串行复跑仍失败（{0} 秒）：{1}" -f $r.Seconds, ($r.Fails -join ', ')))
            Add-Tail $r 60
        }
    }
    try { [IO.File]::WriteAllText($durFile, ($known | ConvertTo-Json -Compress), [Text.UTF8Encoding]::new($false)) } catch { }
    return [pscustomobject]@{ Ok = $ok; Lines = $lines }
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

        # v0.5：工作台的上游副本、来源清单与补丁重放（specs/008 T702、T708）。几秒钟；
        # 改动了 third_party/openworker/app 或清单脚本时也跑。没有 Python 的机器上跳过并提示。
        $wbChanged = (-not $Changed) -or (@($files | Where-Object {
            $_ -match '^(third_party/openworker/app/|scripts/workbench-manifest\.py$|scripts/workbench-tests\.ps1$)' -and $_ -notmatch '/build/'
        }).Count -gt 0)
        if (-not $GoOnly -and $wbChanged) {
            if (Get-Command python -ErrorAction SilentlyContinue) {
                Step '工作台清单与补丁重放' {
                    python -I scripts/workbench-manifest.py verify
                    if ($LASTEXITCODE -ne 0) { throw '上游副本与来源清单不符（python -I scripts/workbench-manifest.py verify）' }
                    python -I scripts/workbench-manifest.py synthesize
                    if ($LASTEXITCODE -ne 0) { throw '补丁重放后与来源清单不符（python -I scripts/workbench-manifest.py synthesize）' }
                }
                # v0.5（008 T715）：上游侧车 pytest、工作台界面 Vitest 与 Playwright 子集（-Short 跳过浏览器用例）。
                if (-not $failed) {
                    $shellExe = Join-Path $PSHOME 'pwsh.exe'
                    if (-not (Test-Path -LiteralPath $shellExe)) { $shellExe = Join-Path $PSHOME 'powershell.exe' }
                    $wbArgs = @('-NoProfile', '-File', (Join-Path $root 'scripts\workbench-tests.ps1'))
                    if ($Short) { $wbArgs += '-SkipPlaywright' }
                    Step '工作台侧车与界面测试子集' { & $shellExe @wbArgs }
                }
            } else {
                Write-Output '==> 跳过工作台清单检查（找不到 python；构建工作台需要 Python 3.12）'
            }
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
                # 定向（-Run）或用例很少时单进程串行；整包默认多路并行（见 Invoke-DrillParallel）。
                $sw = [Diagnostics.Stopwatch]::StartNew()
                if ($DrillParallel -gt 1 -and -not $Run) {
                    Write-Output ("==> 端到端演练（tests/drill，{0} 路并行）" -f $DrillParallel)
                    $res = Invoke-DrillParallel $root $DrillParallel $(if ($Short) { $shortSkip } else { '' })
                    foreach ($l in $res.Lines) { Write-Output $l }
                    $drillOk = [bool]$res.Ok
                } else {
                    Write-Output '==> 端到端演练（tests/drill）'
                    go test @drillArgs ./tests/drill
                    $drillOk = ($LASTEXITCODE -eq 0)
                }
                $sw.Stop()
                if ($drillOk) { Write-Output ("    通过（{0:N1} 秒）" -f $sw.Elapsed.TotalSeconds) }
                else { $failed = $true; Write-Output ("    失败（{0:N1} 秒）" -f $sw.Elapsed.TotalSeconds) }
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
