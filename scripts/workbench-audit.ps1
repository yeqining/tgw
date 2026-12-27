# v0.5 T746（008 FR-723、SC-716）：工作台外联与合成凭据验收的可重复审计。
#
# 运行（在仓库根目录）：
#   pwsh -NoProfile -File scripts/workbench-audit.ps1
#       只跑合成副本上的侧车测试（test_tgw_outbound.py、test_tgw_model.py、test_shell_env_isolation.py），
#       并在测试临时目录里扫描合成凭据标记（专属 Key、侧车令牌、内部令牌）。
#   pwsh -NoProfile -File scripts/workbench-audit.ps1 -SourceSidecar -Python <侧车 venv 的 python>
#       加跑一次由源码启动的侧车：核对 /internal/ready 握手、九项外联默认全关、默认关闭时固定动作 403
#       outbound_disabled，并扫描状态目录、日志与应答里的合成凭据标记。
#   pwsh -NoProfile -File scripts/workbench-audit.ps1 -SidecarExe <冻结的 openworker-server.exe>
#       加跑构建产物侧车的同一项审计。
#
# 参数只来自命令行或环境变量（本机路径不进仓库）：
#   -Python     跑 pytest / 源码侧车的解释器，默认 $env:TGW_WORKBENCH_PYTHON 或 PATH 上的 python。
#               venv 里没有 pytest 时用 -ExtraPath 指向有 pytest 的 site-packages。
#   -ExtraPath  追加到 PYTHONPATH 的目录（例如只用 pytest 的测试环境 site-packages）。
#   -OutputDir  证据与临时目录的位置，默认 $env:TEMP\tgw-workbench-audit-<时间>。
#   -SkipSynthetic / -SkipSidecar 跳过对应步骤；没有任何一步运行时失败退出。
#   -KeepTemp   保留临时目录（默认保留，输出目录本身就是证据）。
#
# 退出码 0 表示本脚本跑过的步骤全部通过；任何一项不符、缺少所需测试文件或侧车未就绪都非零退出。
# 脚本只做本机回环与本地文件操作，不访问外网；不启动 TGW 主进程，不触碰正在使用的数据目录。
param(
  [string]$Python = $env:TGW_WORKBENCH_PYTHON,
  [string]$ExtraPath = $env:TGW_WORKBENCH_PYTEST_PATH,
  [string]$SidecarExe = '',
  [string]$OutputDir = '',
  [switch]$SourceSidecar,
  [switch]$SkipSynthetic,
  [switch]$SkipSidecar
)
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$root = Split-Path -Parent $PSScriptRoot
$src = Join-Path $root 'third_party\openworker\app\build\src'
if (-not $OutputDir) {
  $OutputDir = Join-Path $env:TEMP ('tgw-workbench-audit-' + (Get-Date -Format 'yyyyMMdd-HHmmss'))
}
New-Item -ItemType Directory -Force -Path $OutputDir | Out-Null
$script:failed = $false
$summary = [ordered]@{ startedAt = (Get-Date).ToString('o'); synthetic = $null; sidecar = $null; ok = $false }

function Step([string]$name, [scriptblock]$body) {
  Write-Host "==> $name"
  $sw = [Diagnostics.Stopwatch]::StartNew()
  try { & $body } catch {
    $script:failed = $true
    Write-Host "    失败：$($_.Exception.Message)"
  }
  $sw.Stop()
  Write-Host ("    （{0:N1} 秒）" -f $sw.Elapsed.TotalSeconds)
}
function Note-Fail([string]$msg) {
  $script:failed = $true
  Write-Host "    FAIL：$msg"
}
function Note-Ok([string]$msg) { Write-Host "    ok：$msg" }

# 在文件里找合成标记（按 UTF-8 文本读；二进制文件也扫，标记是 ASCII）。返回命中的「文件 [标记]」列表。
function Find-Markers([string]$path, [string[]]$markers) {
  $hits = @()
  if (-not (Test-Path -LiteralPath $path)) { return $hits }
  Get-ChildItem -LiteralPath $path -Recurse -File -Force -ErrorAction SilentlyContinue | ForEach-Object {
    try {
      $text = [Text.Encoding]::UTF8.GetString([IO.File]::ReadAllBytes($_.FullName))
    } catch { return }
    foreach ($m in $markers) {
      if ($text.Contains($m)) { $hits += "$($_.FullName) [$m]"; break }
    }
  }
  return $hits
}

function Invoke-Curl([string]$Method, [string]$Url, [hashtable]$Headers, [string]$Body, [string]$OutFile) {
  $a = @('-s', '-o', $OutFile, '-w', '%{http_code}', '-X', $Method, '--max-time', '10')
  foreach ($k in $Headers.Keys) { $a += @('-H', ($k + ': ' + $Headers[$k])) }
  if ($Body) { $a += @('-H', 'Content-Type: application/json', '-d', $Body) }
  $a += $Url
  $code = & curl.exe @a 2>$null
  $n = 0
  if ($code -and [int]::TryParse(("" + $code).Trim(), [ref]$n)) { return $n }
  return 0
}

$py = if ($Python) { $Python } else { 'python' }
$sidecarRun = (-not $SkipSidecar) -and ($SourceSidecar -or $SidecarExe)

# ---- 1. 合成副本上的侧车测试：默认全关、逐项开关、子进程环境与凭据不落盘 ----
if (-not $SkipSynthetic) {
  $failedBefore = $script:failed
  $synth = [ordered]@{ ok = $false; tests = @(); passed = 0; failed = 0; markerHits = @(); log = '' }
  Step '合成凭据与外联开关测试（build/src 的 tests/test_tgw_*.py）' {
    if (-not (Test-Path -LiteralPath $src)) { throw "找不到合成副本 $src：先运行 python -I scripts/workbench-manifest.py synthesize --full" }
    $files = @('tests/test_tgw_outbound.py', 'tests/test_tgw_model.py', 'tests/test_shell_env_isolation.py')
    foreach ($f in $files) {
      if (-not (Test-Path -LiteralPath (Join-Path $src $f))) { throw "缺少测试文件 $f" }
    }
    $basetemp = Join-Path $OutputDir 'pytest-tmp'
    if (Test-Path -LiteralPath $basetemp) { Remove-Item -LiteralPath $basetemp -Recurse -Force }
    $log = Join-Path $OutputDir 'synthetic-pytest.log'
    $oldPyPath = $env:PYTHONPATH
    if ($ExtraPath) { $env:PYTHONPATH = if ($oldPyPath) { "$ExtraPath;$oldPyPath" } else { $ExtraPath } }
    Push-Location $src
    try {
      . (Join-Path $PSScriptRoot 'workbench-test-env.ps1')
      $out = Invoke-WorkbenchPytest $py ($files + @('--basetemp', $basetemp)) 2>&1
      $code = $LASTEXITCODE
    } finally {
      Pop-Location
      if ($null -eq $oldPyPath) { Remove-Item Env:PYTHONPATH -ErrorAction SilentlyContinue } else { $env:PYTHONPATH = $oldPyPath }
    }
    $out | Set-Content -LiteralPath $log -Encoding utf8
    $text = ($out | Out-String)
    $out | Select-Object -Last 4 | ForEach-Object { Write-Host "    $_" }
    $mPass = [regex]::Match($text, '(\d+) passed')
    $mFail = [regex]::Match($text, '(\d+) failed')
    $synth.passed = if ($mPass.Success) { [int]$mPass.Groups[1].Value } else { 0 }
    $synth.failed = if ($mFail.Success) { [int]$mFail.Groups[1].Value } else { 0 }
    $synth.tests = $files
    $synth.log = $log
    if ($code -ne 0) { Note-Fail "pytest 退出码 $code（passed=$($synth.passed) failed=$($synth.failed)）" }
    else { Note-Ok "pytest 全部通过（$($synth.passed) passed）" }
    # 合成凭据标记：测试里使用的专属 Key、侧车令牌与内部令牌不应出现在运行时临时文件与日志里。
    $markers = @('tgw-dedicated-key', 'sidecar-launch-token', 'tgw-internal-token')
    $hits = @(Find-Markers $basetemp $markers)
    $hits += @(Find-Markers $log $markers)
    $synth.markerHits = @($hits)
    if ($hits.Count -gt 0) { Note-Fail ("合成凭据标记命中 " + $hits.Count + " 处：" + (($hits | Select-Object -First 5) -join '; ')) }
    else { Note-Ok '合成凭据标记在测试临时文件与日志中 0 次' }
  }
  $synth.ok = ($script:failed -eq $failedBefore)
  $summary.synthetic = $synth
}

# ---- 2. 真实/源码侧车：握手、默认全关、固定动作被拦、标记扫描 ----
if ($sidecarRun) {
  $failedBefore = $script:failed
  $audit = [ordered]@{ ok = $false; mode = ''; ready = $null; settings = $null; checks = @(); markerHits = @(); workDir = '' }
  Step '侧车外联与合成凭据审计（回环临时端口与临时状态目录）' {
    if ($SourceSidecar) {
      $exe = $py
      $argList = @('-m', 'coworker.server.run', '--host', '127.0.0.1', '--port', 'PORT', '--mode', 'discuss')
      $wd = $src
      $audit.mode = 'source:' + $py
    } else {
      if (-not (Test-Path -LiteralPath $SidecarExe)) { throw "找不到侧车可执行文件 $SidecarExe" }
      $exe = (Resolve-Path -LiteralPath $SidecarExe).Path
      $argList = @('--host', '127.0.0.1', '--port', 'PORT', '--mode', 'discuss')
      $wd = Split-Path -Parent $exe
      $audit.mode = 'exe:' + $exe
    }
    $work = Join-Path $OutputDir 'sidecar'
    $state = Join-Path $work 'state'
    $http = Join-Path $work 'http'
    if (Test-Path -LiteralPath $work) { Remove-Item -LiteralPath $work -Recurse -Force }
    New-Item -ItemType Directory -Force -Path $state, $http | Out-Null
    $audit.workDir = $work
    $listener = New-Object System.Net.Sockets.TcpListener([System.Net.IPAddress]::Loopback, 0)
    $listener.Start()
    $port = $listener.LocalEndpoint.Port
    $listener.Stop()
    $id = [guid]::NewGuid().ToString('N').Substring(0, 12)
    $sidecarToken = "audit-sidecar-token-$id"
    $internalToken = "audit-internal-token-$id"
    $key = "audit-dedicated-key-$id"
    $markers = @($sidecarToken, $internalToken, $key)
    $stdoutLog = Join-Path $work 'stdout.log'
    $stderrLog = Join-Path $work 'stderr.log'
    $saved = @{}
    $setEnv = @{
      COWORKER_STATE_DIR = $state
      COWORKER_API_TOKEN = $sidecarToken
      COWORKER_STATE_LOCK = 'strict'
      TGW_GATEWAY_BASE_URL = 'http://127.0.0.1:1/v1'
      TGW_WORKBENCH_KEY = $key
      TGW_WORKBENCH_INTERNAL_TOKEN = $internalToken
      TGW_WORKBENCH_MODELS = 'audit-model'
      TGW_WORKBENCH_MODEL = 'audit-model'
      HOME = $work
      USERPROFILE = $work
    }
    $removeEnv = @('OPENAI_API_KEY', 'ANTHROPIC_API_KEY', 'COWORKER_DATA_DIR')
    $proc = $null
    try {
      foreach ($k in @($setEnv.Keys) + $removeEnv) { $saved[$k] = [Environment]::GetEnvironmentVariable($k) }
      foreach ($k in $setEnv.Keys) { Set-Item -Path "Env:$k" -Value $setEnv[$k] }
      foreach ($k in $removeEnv) { Remove-Item -Path "Env:$k" -ErrorAction SilentlyContinue }
      $realArgs = @($argList | ForEach-Object { if ($_ -eq 'PORT') { "$port" } else { $_ } })
      $proc = Start-Process -FilePath $exe -ArgumentList $realArgs -WorkingDirectory $wd `
        -RedirectStandardOutput $stdoutLog -RedirectStandardError $stderrLog -PassThru -WindowStyle Hidden
      $readyFile = Join-Path $http 'ready.json'
      $readyCode = 0
      for ($i = 0; $i -lt 80; $i++) {
        $readyCode = Invoke-Curl 'GET' "http://127.0.0.1:$port/internal/ready" @{ 'X-OpenWorker-Token' = $sidecarToken } '' $readyFile
        if ($readyCode -eq 200) { break }
        if ($proc.HasExited) { break }
        Start-Sleep -Milliseconds 500
      }
      if ($readyCode -ne 200) {
        $err = if (Test-Path -LiteralPath $stderrLog) { (Get-Content -LiteralPath $stderrLog -ErrorAction SilentlyContinue | Select-Object -Last 5) -join ' | ' } else { '' }
        throw "侧车 40 秒内未就绪（/internal/ready 返回 $readyCode；stderr：$err）"
      }
      $ready = Get-Content -LiteralPath $readyFile -Raw -Encoding utf8 | ConvertFrom-Json
      $audit.ready = $ready
      $checks = @()
      if ($ready.protocol -eq 1 -and "$($ready.version)" -and $ready.pid) {
        $checks += @{ name = 'ready'; ok = $true; detail = "version=$($ready.version) protocol=$($ready.protocol)" }
        Note-Ok "/internal/ready 受保护握手成功（version=$($ready.version) protocol=$($ready.protocol)）"
      } else {
        $checks += @{ name = 'ready'; ok = $false; detail = "$($readyFile)" }
        Note-Fail "/internal/ready 应答不完整：$($ready | ConvertTo-Json -Compress)"
      }
      # 没有令牌的握手与设置接口必须 401。
      $noAuth = Invoke-Curl 'GET' "http://127.0.0.1:$port/internal/tgw/settings" @{} '' (Join-Path $http 'settings-noauth.json')
      if ($noAuth -eq 401) { $checks += @{ name = 'settings-requires-token'; ok = $true; detail = '401' }; Note-Ok '不带侧车令牌读设置被拒（401）' }
      else { $checks += @{ name = 'settings-requires-token'; ok = $false; detail = "$noAuth" }; Note-Fail "不带令牌读设置应 401，得到 $noAuth" }

      $settingsFile = Join-Path $http 'settings.json'
      $sc = Invoke-Curl 'GET' "http://127.0.0.1:$port/internal/tgw/settings" @{ 'X-OpenWorker-Token' = $sidecarToken } '' $settingsFile
      if ($sc -ne 200) { throw "/internal/tgw/settings 返回 $sc" }
      $settings = Get-Content -LiteralPath $settingsFile -Raw -Encoding utf8 | ConvertFrom-Json
      $audit.settings = $settings
      $wantKeys = @('auto_update', 'telemetry', 'cloud_account', 'connectors', 'remote_machines', 'cloud_machines', 'downloads', 'web_search', 'voice')
      $featKeys = @($settings.features | ForEach-Object { $_.key })
      $anyOn = @($settings.features | Where-Object { $_.enabled -ne $false })
      if ($settings.version -eq 0 -and (($featKeys -join ',') -eq ($wantKeys -join ',')) -and $anyOn.Count -eq 0) {
        $checks += @{ name = 'default-all-off'; ok = $true; detail = "version=0 features=$($featKeys.Count) all disabled" }
        Note-Ok "九项外联默认全关（version=0，$($featKeys.Count) 项 enabled=false）"
      } else {
        $checks += @{ name = 'default-all-off'; ok = $false; detail = ($settings | ConvertTo-Json -Compress -Depth 4) }
        Note-Fail "默认开关不是九项全关：keys=$($featKeys -join ',') 开启=$($anyOn.key -join ',')"
      }

      # 关闭时直接调固定外联动作：403 outbound_disabled。
      foreach ($act in @(
          @{ name = 'web_search/search'; body = '{"query":"audit"}' },
          @{ name = 'cloud_account/sign_in'; body = '{}' })) {
        $f = Join-Path $http ("action-" + ($act.name -replace '/', '-') + '.json')
        $code = Invoke-Curl 'POST' "http://127.0.0.1:$port/internal/tgw/features/$($act.name)" @{ 'X-OpenWorker-Token' = $sidecarToken } $act.body $f
        $bodyText = if (Test-Path -LiteralPath $f) { Get-Content -LiteralPath $f -Raw -Encoding utf8 } else { '' }
        if ($code -eq 403 -and $bodyText -match 'outbound_disabled') {
          $checks += @{ name = "action-off:$($act.name)"; ok = $true; detail = '403 outbound_disabled' }
          Note-Ok "外联关闭时 $($act.name) 被拦（403 outbound_disabled）"
        } else {
          $checks += @{ name = "action-off:$($act.name)"; ok = $false; detail = "$code $bodyText" }
          Note-Fail "$($act.name) 应返回 403 outbound_disabled，得到 $code：$bodyText"
        }
      }
      $audit.checks = $checks
    } finally {
      if ($proc -and -not $proc.HasExited) {
        try { & taskkill.exe /PID $proc.Id /T /F 2>$null | Out-Null } catch { }
        Start-Sleep -Milliseconds 500
        if (-not $proc.HasExited) { try { Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue } catch { } }
        try { $proc.WaitForExit(5000) | Out-Null } catch { }
      }
      foreach ($k in $saved.Keys) {
        if ($null -eq $saved[$k] -or $saved[$k] -eq '') { Remove-Item -Path "Env:$k" -ErrorAction SilentlyContinue }
        else { Set-Item -Path "Env:$k" -Value $saved[$k] }
      }
    }
    # 合成凭据标记扫描：状态目录（含 SQLite 库）、stdout/stderr、HTTP 应答文件。
    $hits = @(Find-Markers $work $markers)
    $audit.markerHits = @($hits)
    if ($hits.Count -gt 0) { Note-Fail ("合成凭据标记命中 " + $hits.Count + " 处：" + (($hits | Select-Object -First 5) -join '; ')) }
    else { Note-Ok '合成凭据标记在状态目录、日志与应答文件中 0 次' }
  }
  $audit.ok = ($script:failed -eq $failedBefore)
  $summary.sidecar = $audit
} elseif (-not $SkipSidecar) {
  Write-Host '==> 真实/源码侧车审计：跳过（未给 -SourceSidecar 或 -SidecarExe）'
  Write-Host '    仍需真实侧车运行的项：整机抓包下默认出站 0 次与逐项开启只发起该项、对话/任务/计划全流程的会话/导出/错误脱敏扫描。'
  Write-Host '    现有合成测试只证明开关、入口拦截与子进程环境过滤；本地有当前补丁的侧车构建或 venv 时加 -SourceSidecar / -SidecarExe 重跑。'
}
if ($SkipSynthetic -and -not $sidecarRun) { Note-Fail '没有任何审计步骤运行（-SkipSynthetic 且未运行侧车）' }

$summary.ok = (-not $script:failed)
$summary.finishedAt = (Get-Date).ToString('o')
$summaryFile = Join-Path $OutputDir 'audit-summary.json'
$summary | ConvertTo-Json -Depth 8 | Set-Content -LiteralPath $summaryFile -Encoding utf8
Write-Host ''
Write-Host ("结果：" + $(if ($script:failed) { '未通过' } else { '通过' }) + "；证据与日志在 $OutputDir")
if ($script:failed) { exit 1 }
exit 0
