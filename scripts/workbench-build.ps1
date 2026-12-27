# v0.5：OpenWorker 任务工作台的构建（specs/008-openworker-workbench：T702）。
#
#   pwsh -NoProfile -File scripts/workbench-build.ps1                  # 核对 → 合成 → 界面 → 侧车 → 写产物清单
#   pwsh -NoProfile -File scripts/workbench-build.ps1 -CheckManifest   # 只核对上游副本、重放补丁并比对清单（几秒）
#   pwsh -NoProfile -File scripts/workbench-build.ps1 -SkipGui         # 不构建界面
#   pwsh -NoProfile -File scripts/workbench-build.ps1 -SkipSidecar     # 不冻结侧车
#   pwsh -NoProfile -File scripts/workbench-build.ps1 -SkipCheck       # 已经核对过，跳过逐文件摘要
#   pwsh -NoProfile -File scripts/workbench-build.ps1 -Offline         # 只用本机缓存装依赖（没缓存就失败）
#   pwsh -NoProfile -File scripts/workbench-build.ps1 -WriteLock       # 按上游 pyproject 重新解析依赖并重写 requirements-lock.txt
#   pwsh -NoProfile -File scripts/workbench-build.ps1 -Output <目录>   # 侧车产物目录，默认 dist\workbench
#   pwsh -NoProfile -File scripts/workbench-build.ps1 -Work <目录>     # venv 与 PyInstaller 的中间文件，默认 %TEMP%\tgw-workbench
#
# 仓库里只存上游原文（third_party/openworker/app/upstream/）、补丁（patches/）与来源清单。本脚本把三者合成到
# third_party/openworker/app/build/src/（被 .gitignore 忽略），然后在合成副本上构建：
#   界面   surfaces/gui（上游锁定依赖，npm ci；Vite 产物复制到 internal/workbench/ui/dist/，由 go:embed 嵌进 tgw.exe）
#   侧车   packaging/openworker-server.spec（Python 3.12 + PyInstaller onedir），复制到 -Output 目录
# 运行期不联网。装依赖时要联网，可设环境变量 TGW_BUILD_PROXY（例如 http://127.0.0.1:7897）走代理。
# 依赖按 third_party/openworker/app/requirements-lock.txt 安装（-WriteLock 重新解析并重写它）。
#
# 产物：-Output 目录下的 openworker-server.exe、_internal\ 与 manifest.json（版本、上游提交、补丁、逐文件 SHA-256）。
# 界面的 go:embed 目录不在 -Output 里，摘要记在 manifest.json 的 ui 段。
param(
  [switch]$CheckManifest,
  [switch]$SkipCheck,
  [switch]$SkipGui,
  [switch]$SkipSidecar,
  [switch]$Offline,
  [switch]$WriteLock,
  [string]$Output = '',
  [string]$Work = (Join-Path $env:TEMP 'tgw-workbench'),
  [string]$Python = 'python'
)
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$env:PYTHONIOENCODING = 'utf-8'

$repo = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
$app = Join-Path $repo 'third_party\openworker\app'
$src = Join-Path $app 'build\src'
$gui = Join-Path $src 'surfaces\gui'
$uiDist = Join-Path $repo 'internal\workbench\ui\dist'
$lock = Join-Path $app 'requirements-lock.txt'
if (-not $Output) { $Output = Join-Path $repo 'dist\workbench' }
$proxy = @()
if ($env:TGW_BUILD_PROXY) { $proxy = @($env:TGW_BUILD_PROXY) }

function Invoke-Manifest([string[]]$PyArgs) {
  & $Python -I (Join-Path $repo 'scripts\workbench-manifest.py') @PyArgs
  if ($LASTEXITCODE -ne 0) { throw "workbench-manifest.py $($PyArgs -join ' ') 失败（退出码 $LASTEXITCODE）" }
}
function Get-TreeDigest([string]$Root, [string]$Exclude = '') {
  # 目录树摘要：按相对路径排序的「<文件 SHA-256> *<相对路径>」各行（LF 结尾）再取 SHA-256。
  $entries = [ordered]@{}
  foreach ($f in (Get-ChildItem -LiteralPath $Root -Recurse -File | Sort-Object FullName)) {
    if ($f.Name -eq $Exclude) { continue } # 占位文件不算构建产物
    $rel = $f.FullName.Substring($Root.Length).TrimStart('\', '/') -replace '\\', '/'
    $entries[$rel] = (Get-FileHash -LiteralPath $f.FullName -Algorithm SHA256).Hash.ToLower()
  }
  $text = (($entries.Keys | ForEach-Object { "$($entries[$_]) *$_`n" }) -join '')
  $sha = [Security.Cryptography.SHA256]::Create()
  $digest = ([BitConverter]::ToString($sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($text))) -replace '-', '').ToLower()
  return @{ digest = $digest; files = $entries }
}
function Write-TextFile([string]$Path, [string]$Text) {
  # UTF-8 无 BOM、LF：仓库与产物清单都按 LF 存
  [IO.File]::WriteAllText($Path, ($Text -replace "`r`n", "`n"), (New-Object Text.UTF8Encoding $false))
}
function Get-NpmArgs { $o = @(); if ($Offline) { $o = @('--offline') }; return $o }
function Get-PipArgs { $o = @('--disable-pip-version-check'); if ($proxy) { $o += @('--proxy', $proxy[0]) }; if ($Offline) { $o += '--offline' }; return $o }

# ---- 1. 核对并合成 ----
Write-Host '== 核对上游副本并合成'
if (-not $SkipCheck) { Invoke-Manifest @('verify') }
Invoke-Manifest @('synthesize')
if ($CheckManifest) { Write-Host '== 只核对，完成'; exit 0 }

# ---- 2. 界面 ----
if (-not $SkipGui) {
  Write-Host '== 构建工作台界面'
  $npmProxy = @(); if ($proxy) { $npmProxy = @('--proxy', $proxy[0], '--https-proxy', $proxy[0]) }
  Push-Location $gui
  try {
    $lockHash = (Get-FileHash -LiteralPath 'package-lock.json' -Algorithm SHA256).Hash
    $stampFile = Join-Path $gui 'node_modules\.tgw-lock'
    if (-not ((Test-Path -LiteralPath $stampFile) -and ((Get-Content -LiteralPath $stampFile -Raw).Trim() -eq $lockHash))) {
      & npm ci --no-audit --no-fund @npmProxy @(Get-NpmArgs)
      if ($LASTEXITCODE -ne 0) { throw "npm ci 失败（退出码 $LASTEXITCODE）" }
      Set-Content -LiteralPath $stampFile -Value $lockHash -Encoding ascii
    }
    & npm run build
    if ($LASTEXITCODE -ne 0) { throw "界面构建失败（退出码 $LASTEXITCODE）" }
  } finally { Pop-Location }
  New-Item -ItemType Directory -Force -Path $uiDist | Out-Null
  Get-ChildItem -LiteralPath $uiDist -Exclude '.keep' | Remove-Item -Recurse -Force
  Copy-Item -Path (Join-Path $gui 'dist\*') -Destination $uiDist -Recurse -Force
}

# ---- 3. 侧车 ----
$sidecar = ''
if (-not $SkipSidecar) {
  Write-Host '== 冻结工作台侧车'
  New-Item -ItemType Directory -Force -Path $Work | Out-Null
  $env:PYINSTALLER_CONFIG_DIR = Join-Path $Work 'pyinstaller-cache'
  $venv = Join-Path $Work 'venv'
  $py = Join-Path $venv 'Scripts\python.exe'
  if (-not (Test-Path -LiteralPath $py)) {
    & $Python -m venv $venv
    if ($LASTEXITCODE -ne 0) { throw "建 venv 失败（退出码 $LASTEXITCODE）" }
  }
  $readme = Join-Path $src 'README.md'
  if (-not (Test-Path -LiteralPath $readme)) {
    Set-Content -LiteralPath $readme -Value '# openworker（TGW 工作台构建副本）' -Encoding utf8
  }
  $pipArgs = Get-PipArgs
  $stampFile = Join-Path $venv '.tgw-lock'
  $stamp = ''
  if (Test-Path -LiteralPath $lock) {
    $stamp = '{0}|{1}' -f (Get-FileHash -LiteralPath $lock -Algorithm SHA256).Hash, ((& $Python --version 2>&1) -join '')
  }
  $fresh = -not ((Test-Path -LiteralPath $stampFile) -and ((Get-Content -LiteralPath $stampFile -Raw).Trim() -eq $stamp))
  if ($WriteLock -or $fresh) {
    & $py -m pip install @pipArgs setuptools wheel
    if ($LASTEXITCODE -ne 0) { throw "装 setuptools 失败（退出码 $LASTEXITCODE）" }
    if ($WriteLock -or -not (Test-Path -LiteralPath $lock)) {
      & $py -m pip install @pipArgs --no-build-isolation -e $src pyinstaller tzdata typer
      if ($LASTEXITCODE -ne 0) { throw "装上游依赖失败（退出码 $LASTEXITCODE）" }
      $frozen = @(& $py -m pip freeze | Where-Object { $_ -notmatch '^-e ' })
      Write-TextFile $lock (($frozen -join "`n") + "`n")
      $stamp = '{0}|{1}' -f (Get-FileHash -LiteralPath $lock -Algorithm SHA256).Hash, ((& $Python --version 2>&1) -join '')
    } else {
      & $py -m pip install @pipArgs --no-build-isolation -r $lock -e $src
      if ($LASTEXITCODE -ne 0) { throw "按锁定清单装依赖失败（退出码 $LASTEXITCODE）" }
    }
    Set-Content -LiteralPath $stampFile -Value $stamp -Encoding utf8
  }
  # 可重复构建，两处来源不同、结果相同：两次构建的逐文件摘要一致，manifest 记下的摘要可以复核。
  # (1) PyInstaller 把构建时间写进可执行文件（PE 时间戳与包内时间戳），并按集合遍历顺序写 base_library.zip：
  #     时间固定为上游基线提交的日期（2026-12-22），散列种子固定。
  $env:SOURCE_DATE_EPOCH = [string][DateTimeOffset]::new('2026-12-22T00:00:00Z').ToUnixTimeSeconds()
  $env:PYTHONHASHSEED = '0'
  # (2) pip 每次安装生成的控制台启动器 openworker.exe 带安装时间戳；它不随包分发，摘要却记在
  #     dist-info/RECORD 里被收进包。把这一行换成固定摘要（venv 里的元数据，不是上游原文）。
  $norm = Join-Path $Work 'normalize-record.py'
  Write-TextFile $norm @'
import base64, glob, hashlib, os, sys
fixed = "sha256=" + base64.urlsafe_b64encode(
    hashlib.sha256(b"tgw-workbench: the console-script launcher is not shipped").digest()
).rstrip(b"=").decode("ascii")
site = os.path.join(sys.argv[1], "Lib", "site-packages")
for rec in glob.glob(os.path.join(site, "openworker-*.dist-info", "RECORD")):
    with open(rec, encoding="utf-8", newline="") as fh:
        lines = fh.read().split("\n")
    out = ["../../Scripts/openworker.exe," + fixed + "," + l.split(",", 2)[2]
           if l.startswith("../../Scripts/openworker.exe,") else l for l in lines]
    if out != lines:
        with open(rec, "w", encoding="utf-8", newline="") as fh:
            fh.write("\n".join(out))
        print("RECORD normalized:", rec)
'@
  & $py -I $norm $venv
  $dist = Join-Path $Work 'dist'
  & (Join-Path $venv 'Scripts\pyinstaller.exe') --noconfirm --clean --distpath $dist --workpath (Join-Path $Work 'pyinstaller') (Join-Path $src 'packaging\openworker-server.spec')
  if ($LASTEXITCODE -ne 0) { throw "PyInstaller 失败（退出码 $LASTEXITCODE）" }
  $sidecar = Join-Path $dist 'openworker-server'
}

# ---- 4. 产物与清单 ----
Write-Host '== 写产物清单'
$mainGo = Get-Content -LiteralPath (Join-Path $repo 'cmd\tgw\main.go') -Raw
if ($mainGo -notmatch '(?m)^const Version = "([^"]+)"') { throw '无法从 cmd/tgw/main.go 读取 TGW 版本' }
$tgwVersion = $Matches[1]
$mf = Get-Content -LiteralPath (Join-Path $app 'manifest.json') -Raw -Encoding UTF8 | ConvertFrom-Json
# 侧车构建版本：/internal/ready 报告的 coworker.__version__，就绪握手时与清单核对（补丁 0008，T711）。
$initPy = Get-Content -LiteralPath (Join-Path $src 'coworker\__init__.py') -Raw -Encoding UTF8
if ($initPy -notmatch '(?m)^__version__ = "([^"]+)"') { throw '无法从合成副本的 coworker/__init__.py 读取侧车构建版本' }
$sidecarVersion = $Matches[1]
$outFull = [IO.Path]::GetFullPath($Output)
if ($outFull -eq $repo -or $outFull -eq [IO.Path]::GetPathRoot($outFull) -or (Test-Path -LiteralPath (Join-Path $outFull '.git'))) {
  throw "Output 目录不对，拒绝写入：$Output"
}
$sidecarTree = $null
if ($sidecar) {
  if (Test-Path -LiteralPath $outFull) { Remove-Item -LiteralPath $outFull -Recurse -Force }
  New-Item -ItemType Directory -Force -Path $Output | Out-Null
  Copy-Item -Path (Join-Path $sidecar '*') -Destination $Output -Recurse -Force
  $sidecarTree = Get-TreeDigest $Output
}
$uiTree = $null
if (Test-Path -LiteralPath $uiDist) { $uiTree = Get-TreeDigest $uiDist '.keep' }
$manifest = [ordered]@{
  version = $tgwVersion
  upstreamCommit = $mf.commit
  sidecarVersion = $sidecarVersion
  patches = @($mf.patches | ForEach-Object { [ordered]@{ file = $_.file; sha256 = $_.sha256 } })
  ui = $(if ($uiTree) { [ordered]@{ digest = $uiTree.digest; files = $uiTree.files } } else { $null })
  sidecar = $(if ($sidecarTree) { [ordered]@{ digest = $sidecarTree.digest; files = $sidecarTree.files } } else { $null })
}
$manifestPath = Join-Path $Output 'manifest.json'
$lastPath = Join-Path $Work 'last-manifest.json'
$last = $null
if (Test-Path -LiteralPath $lastPath) { $last = Get-Content -LiteralPath $lastPath -Raw -Encoding UTF8 | ConvertFrom-Json }
New-Item -ItemType Directory -Force -Path $outFull | Out-Null
Write-TextFile $manifestPath ($manifest | ConvertTo-Json -Depth 6)
Copy-Item -LiteralPath $manifestPath -Destination $lastPath -Force
foreach ($part in 'ui', 'sidecar') {
  if ($manifest[$part]) {
    $same = $last -and $last.$part -and ($last.$part.digest -eq $manifest[$part].digest)
    Write-Host ("   {0}：{1} 个文件，摘要 {2}，与上次构建{3}" -f $part, $manifest[$part].files.Count, $manifest[$part].digest.Substring(0, 16), $(if ($same) { '一致' } else { '不同或首次' }))
  }
}
Write-Host "== 完成：$manifestPath"
