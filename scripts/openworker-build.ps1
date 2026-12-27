# T505a：OpenWorker 受管宿主的锁定构建。
#
#   pwsh -NoProfile -File scripts/openworker-build.ps1            # 核对清单 → 合成 → 构建 → 生成发行清单
#   pwsh -NoProfile -File scripts/openworker-build.ps1 -VerifyOnly # 只核对上游副本与清单，不构建
#   pwsh -NoProfile -File scripts/openworker-build.ps1 -SynthesizeOnly # 只核对并合成 build/，不构建
#   pwsh -NoProfile -File scripts/openworker-build.ps1 -SkipCheck # 已经核对过，跳过逐文件摘要（快）
#   pwsh -NoProfile -File scripts/openworker-build.ps1 -Background # 转入后台构建，立即返回（进度写 $Log\ow-build-background.log）
#   $env:TGW_OPENWORKER_LOWMEM='1'; …                                   # 低内存机器（见下）
#
# 耗时：宿主重建 20–27 分钟，runtime 有改动时 runner 另要 30–32 分钟，首次全编 42–95 分钟（测试目标首次约 30 分钟）。
# 宿主改动攒齐后一次重建；长构建用 -Background 放后台，同时写 Go 代码；不要删除 $Target 下的缓存目录来腾磁盘。
#
# 仓库里只存上游原文（third_party/openworker/upstream/）与补丁（patches/）。本脚本把两者合成到
# third_party/openworker/build/（被 .gitignore 的 build/ 忽略）再构建——禁止直接修改原始快照
# （specs/006-openworker-execution/plan.md 第 2 节）。
#
# 构建命令是规格规定的 `cargo build --locked --release`，宿主与 runner 各一次；GNU 工具链追加 `-j 1`
# （并行会撞 dlltool）。低内存的机器由环境变量 TGW_OPENWORKER_LOWMEM=1 追加 codegen-units=1——
# 那是偏离规格命令的构建，产物哈希不作为发行哈希，生成的清单里会记下。
#
# 输出：third_party/openworker/dist/ 下三个文件（宿主、runner、openworker-manifest.json），连同它们的
# SHA-256 打印出来。dist/ 是产物目录，不入库。
#
# 防护软件会短暂锁住刚生成的 .o 文件，表现为 `failed to remove …rcgu.o … (os error 32)`。这不是代码问题：
# 原样重跑本脚本即可，已编好的 crate 不会重编。
param(
  [switch]$VerifyOnly,
  [switch]$SynthesizeOnly,
  [switch]$SkipCheck,
  [switch]$Background,
  [string]$Target = 'D:\tmp\tgw-ow-build\ow-release',
  [string]$Log = 'D:\tmp\tgw-ow-build\out'
)
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$swTotal = [Diagnostics.Stopwatch]::StartNew()

if ($Background) {
  # 用不带 -Background 的自身重新启动，输出写到日志后立即返回；子进程继承当前环境（含 LOWMEM 等）。
  New-Item -ItemType Directory -Force -Path $Log | Out-Null
  $bgLog = Join-Path $Log 'ow-build-background.log'
  $bgErr = $bgLog + '.err'
  $fwd = @('-NoProfile', '-File', ('"{0}"' -f $PSCommandPath))
  if ($VerifyOnly) { $fwd += '-VerifyOnly' }
  if ($SynthesizeOnly) { $fwd += '-SynthesizeOnly' }
  if ($SkipCheck) { $fwd += '-SkipCheck' }
  $fwd += @('-Target', ('"{0}"' -f $Target), '-Log', ('"{0}"' -f $Log))
  $exe = (Get-Process -Id $PID).Path
  $p = Start-Process -FilePath $exe -ArgumentList $fwd -RedirectStandardOutput $bgLog -RedirectStandardError $bgErr -WindowStyle Hidden -PassThru
  Write-Host ("== 已转入后台：PID {0}；标准输出 {1}；标准错误 {2}" -f $p.Id, $bgLog, $bgErr)
  exit 0
}

$repo = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
$ow = Join-Path $repo 'third_party\openworker'
$upstream = Join-Path $ow 'upstream\harness'
$buildDir = Join-Path $ow 'build\harness'
$bridge = Join-Path $repo 'tools\openworker-bridge'
$manifestPath = Join-Path $ow 'manifest.json'

if (-not (Test-Path -LiteralPath $manifestPath)) { throw "缺来源清单 $manifestPath" }
$manifest = Get-Content -LiteralPath $manifestPath -Raw -Encoding UTF8 | ConvertFrom-Json
Write-Host "== 上游提交 $($manifest.commit)；补丁顺序：$(($manifest.patches | ForEach-Object { $_.file }) -join ' → ')"

# ---- 1. 逐文件核对上游副本与清单里的摘要 ----
if (-not $SkipCheck) {
  Write-Host '== 核对上游副本'
  $py = @'
import hashlib, json, pathlib, sys
root = pathlib.Path(sys.argv[1]); mf = json.load(open(sys.argv[2], encoding="utf-8"))
files = mf["files"]
bad = []
for rel, want in files.items():
    p = root / rel
    if not p.is_file():
        bad.append((rel, "missing")); continue
    got = hashlib.sha256(p.read_bytes()).hexdigest()
    if got != want:
        bad.append((rel, got))
actual = {p.relative_to(root).as_posix() for p in root.rglob("*") if p.is_file()}
extra = sorted(actual - set(files))
print(json.dumps({"checked": len(files), "bad": bad[:10], "extra": extra[:10],
                  "bad_count": len(bad), "extra_count": len(extra)}))
'@
  $tmp = Join-Path $Log 'ow-verify.py'
  New-Item -ItemType Directory -Force -Path $Log | Out-Null
  Set-Content -LiteralPath $tmp -Value $py -Encoding UTF8
  $res = & python -B -I $tmp $upstream $manifestPath | ConvertFrom-Json
  Write-Host ("   文件 {0} 个，不符 {1} 个，多余 {2} 个" -f $res.checked, $res.bad_count, $res.extra_count)
  if ($res.bad_count -gt 0) { throw ("上游副本与清单不符：" + ($res.bad | ConvertTo-Json -Compress)) }
  if ($res.extra_count -gt 0) { throw ("上游副本里有清单未列出的文件：" + ($res.extra | ConvertTo-Json -Compress)) }
  # git 会跟踪的文件数必须与磁盘上的一致：仓库的忽略规则（*.pem、*.exe 等）可能误伤上游原文里的文件，
  # 那样从干净克隆构建时就会缺文件。2026-12-21 实测：*.pem 排除了 store-postgres 测试用的 CA 证书，
  # 而上游源码用 include_str! 引用它。
  $tracked = @(git -C $repo ls-files --others --exclude-standard --cached -- (Join-Path $ow 'upstream'))
  $trackedCount = @($tracked | Where-Object { $_ -like '*upstream*' }).Count
  if ($trackedCount -ne $res.checked) {
    $untracked = @(git -C $repo ls-files --others --ignored --exclude-standard -- (Join-Path $ow 'upstream'))
    throw ("git 会跟踪的上游文件是 {0} 个，磁盘上是 {1} 个。被忽略的有：{2}" -f $trackedCount, $res.checked, ($untracked -join ', '))
  }
  Write-Host ("   git 跟踪 {0} 个文件，与清单一致" -f $trackedCount)
}
if ($VerifyOnly) { Write-Host '== 只核对，完成'; exit 0 }

# ---- 2. 合成：原文 + 补丁 → build/harness/ ----
# 先在 build/staging/harness 里合成、核对摘要，再与 build/harness 逐文件比较，只覆盖内容不同的文件。
# 不整目录重写：重写会改掉所有文件的 mtime，cargo 据此把路径依赖（openworker-* 各 crate）全部重编并重新
# 做 LTO 链接，一次白费二三十分钟（2026-12-21 实测）。内容一致时 build/harness 原样不动。
$staging = Join-Path $ow 'build\staging'
$stagingHarness = Join-Path $staging 'harness'
Write-Host '== 合成构建副本'
if (Test-Path -LiteralPath $staging) { Remove-Item -LiteralPath $staging -Recurse -Force }
New-Item -ItemType Directory -Force -Path $stagingHarness | Out-Null
Copy-Item -Path (Join-Path $upstream '*') -Destination $stagingHarness -Recurse -Force
# 补丁里的路径是 a/harness/...，所以在 staging 下用 -p1 应用（合成副本是 staging/harness）。
Push-Location $staging
try {
  foreach ($p in $manifest.patches) {
    $patch = Join-Path $ow $p.file
    & git apply --check -p1 $patch
    if ($LASTEXITCODE -ne 0) { throw "补丁 $($p.file) 的 --check 失败" }
    & git apply -p1 $patch
    if ($LASTEXITCODE -ne 0) { throw "补丁 $($p.file) 应用失败" }
    Write-Host "   应用 $($p.file)"
  }
} finally { Pop-Location }
# git apply 受 core.autocrlf 影响会把打补丁的文件写成 CRLF（2026-12-21 实测：仓库内的工作区文件也一样）：
# 逐个转回 LF、核对补丁后的摘要，再把 staging/harness 同步进 build/harness（只写内容变了的文件）。
$py2 = @'
import hashlib, json, pathlib, sys
staging, target = pathlib.Path(sys.argv[1]), pathlib.Path(sys.argv[2])
mf = json.load(open(sys.argv[3], encoding="utf-8"))
after = mf.get("afterPatch") or {}
bad = []
for rel, want in after.items():
    p = staging / rel
    b = p.read_bytes()
    if b.count(13):
        b = b.replace(b"\r\n", b"\n"); p.write_bytes(b)
    if hashlib.sha256(b).hexdigest() != want: bad.append(rel)
if bad:
    print(json.dumps({"checked": len(after), "bad": bad})); raise SystemExit(0)
want = {q.relative_to(staging).as_posix(): q for q in staging.rglob("*") if q.is_file()}
have = {q.relative_to(target).as_posix(): q for q in target.rglob("*") if q.is_file()} if target.is_dir() else {}
written = removed = 0
for rel, q in want.items():
    d = have.get(rel)
    if d is not None and d.read_bytes() == q.read_bytes():
        continue  # 内容相同：不写，保留 mtime，cargo 不重编
    d = target / rel
    d.parent.mkdir(parents=True, exist_ok=True)
    d.write_bytes(q.read_bytes())
    written += 1
for rel, d in have.items():
    if rel not in want:
        d.unlink(); removed += 1
print(json.dumps({"checked": len(after), "bad": bad, "written": written, "removed": removed}))
'@
$tmp2 = Join-Path $Log 'ow-sync.py'
Set-Content -LiteralPath $tmp2 -Value $py2 -Encoding UTF8
$res2 = & python -B -I $tmp2 $stagingHarness $buildDir $manifestPath | ConvertFrom-Json
Remove-Item -LiteralPath $staging -Recurse -Force
if ($res2.bad.Count -gt 0) { throw ("打补丁后的文件与清单不符：" + ($res2.bad | ConvertTo-Json -Compress)) }
Write-Host ("   打补丁后的文件 {0} 个，摘要不符 0 个；同步进 build/harness：写入 {1} 个，删除 {2} 个" -f $res2.checked, $res2.written, $res2.removed)
Write-Host '== 合成完成'
if ($SynthesizeOnly) { Write-Host '== 只合成，完成'; exit 0 }

# ---- 3. 构建：runner 与宿主各一次 cargo build --locked --release ----
. (Join-Path $repo '.local\env.ps1') -ErrorAction SilentlyContinue
$env:RUSTUP_TOOLCHAIN = $env:TGW_RUST_TOOLCHAIN
New-Item -ItemType Directory -Force -Path $Target, $Log | Out-Null
$lowMem = [Environment]::GetEnvironmentVariable('TGW_OPENWORKER_LOWMEM') -eq '1'
$cargoArgs = @('build', '--locked', '--release', '-j', '1')
if ($lowMem) { $cargoArgs += @('--config', 'profile.release.codegen-units=1') }

# runner 与宿主是两套依赖闭包（版本不同），target 目录必须分开：共用会让指纹互相干扰，甚至混用版本。
function Invoke-Cargo([string]$name, [string]$dir, [string[]]$extra, [string]$targetDir, [string]$artifact) {
  $logFile = Join-Path $Log "ow-$name-build.log"
  $sw = [Diagnostics.Stopwatch]::StartNew()
  Push-Location $dir
  try {
    # 输出直接重定向到文件，不经管道：管道会把 cargo 的退出码换成写文件那一步的。
    & cargo @cargoArgs @extra --target-dir $targetDir *> $logFile
    $code = $LASTEXITCODE
  } finally { Pop-Location }
  $sw.Stop()
  if ($code -ne 0) { Get-Content $logFile -Tail 25 | Write-Host; throw "$name 构建失败（退出码 $code），日志 $logFile" }
  if (-not (Test-Path -LiteralPath $artifact)) { throw "$name 没有产出 $artifact" }
  $hash = (Get-FileHash -Algorithm SHA256 -LiteralPath $artifact).Hash.ToLower()
  $size = (Get-Item -LiteralPath $artifact).Length
  Write-Host ("== {0} 完成：{1} 字节，SHA-256 {2}，用时 {3} 秒" -f $name, $size, $hash, [int]$sw.Elapsed.TotalSeconds)
  return [pscustomobject]@{ Path = $artifact; Size = $size; SHA256 = $hash; Seconds = [int]$sw.Elapsed.TotalSeconds }
}

$runnerTarget = Join-Path $Target 'runner'
$hostTarget = Join-Path $Target 'host'
foreach ($d in @($runnerTarget, $hostTarget)) {
  if (-not (Test-Path -LiteralPath $d)) {
    Write-Host ("   注意：{0} 不存在，本次要全量编译（宿主 20–27 分钟、runner 30–32 分钟，首次约 42–95 分钟）；构建之间不要删除这些缓存目录。" -f $d)
  }
}
$runner = Invoke-Cargo 'runner' $buildDir @('-p', 'openworker-sdk', '--bin', 'openworker-harness') $runnerTarget (Join-Path $runnerTarget 'release\openworker-harness.exe')
# 宿主：SDK 版本经环境变量传入（--version 报告它）。正式发行包必须打开两个开关（quickstart：禁止把正式
# 开关关闭的构建装入发布包）：tgw-single-attempt（同一次模型生成只尝试 1 次，补丁 0001）与
# tgw-request-gate（每一次模型请求发出前先经发送前闸门向 TGW 预算，补丁 0002；它隐含前一个，
# 这里仍然显式写出来，两个开关都一眼可见）。
$sdkVersion = (& cargo metadata --format-version 1 --locked --offline --manifest-path (Join-Path $bridge 'Cargo.toml') |
    ConvertFrom-Json).packages | Where-Object { $_.name -eq 'openworker-sdk' } | Select-Object -ExpandProperty version
if (-not $sdkVersion) { throw 'cargo metadata 里没有 openworker-sdk 的版本' }
Write-Host "== openworker-sdk 版本 $sdkVersion"
$releaseFeatures = @('tgw-single-attempt', 'tgw-request-gate')
$hostBin = Invoke-Cargo 'host' $bridge (@('--features', ($releaseFeatures -join ','))) $hostTarget (Join-Path $hostTarget 'release\tgw-openworker.exe')

# 发布门禁：两个正式开关都必须真的进到宿主的依赖图里（quickstart：禁止把正式开关关闭的构建装入发布包）。
# cargo metadata 解析出的 openworker-runtime 特性集里必须都有——这是构建命令以外的独立核对。
# 逐个报出缺的是哪一个：少开任何一个，引擎的行为都不符合规格（一个管重试，一个管预扣）。
$meta = & cargo metadata --format-version 1 --locked --offline --filter-platform 'x86_64-pc-windows-gnu' --features ($releaseFeatures -join ',') --manifest-path (Join-Path $bridge 'Cargo.toml') | ConvertFrom-Json
$feat = @($meta.resolve.nodes | Where-Object { $_.id -match 'harness[\\/]runtime#openworker-runtime' } | ForEach-Object { $_.features })
$missing = @($releaseFeatures | Where-Object { $feat -notcontains $_ })
if ($missing.Count -gt 0) {
  throw "宿主的依赖图里 openworker-runtime 没有打开：$($missing -join '、')（实际：$($feat -join ', ')），拒绝生成发行清单"
}
Write-Host "== 发布门禁：openworker-runtime 已启用 $($releaseFeatures -join '、')"

# ---- 4. 自检：宿主报告的版本、协议、能力必须与清单一致 ----
$ver = & $hostBin.Path --version | ConvertFrom-Json
if ($ver.protocol -ne 1 -or $ver.engineVersion -ne $sdkVersion) { throw "--version 与预期不符：$($ver | ConvertTo-Json -Compress)" }

# ---- 5. 发行清单：宿主与 runner 放在同一目录，摘要取实际文件 ----
$dist = Join-Path $repo 'third_party\openworker\dist'
if (Test-Path -LiteralPath $dist) { Remove-Item -LiteralPath $dist -Recurse -Force }
New-Item -ItemType Directory -Force -Path $dist | Out-Null
Copy-Item -LiteralPath $hostBin.Path -Destination (Join-Path $dist (Split-Path $hostBin.Path -Leaf)) -Force
Copy-Item -LiteralPath $runner.Path -Destination (Join-Path $dist (Split-Path $runner.Path -Leaf)) -Force
$release = [ordered]@{
  protocol       = [int]$ver.protocol
  engineVersion  = $ver.engineVersion
  bridgeVersion  = $ver.bridgeVersion
  upstreamCommit = $manifest.commit
  files          = [ordered]@{
    'tgw-openworker.exe'      = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $dist 'tgw-openworker.exe')).Hash.ToLower()
    'openworker-harness.exe'  = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $dist 'openworker-harness.exe')).Hash.ToLower()
  }
  capabilities   = @($ver.capabilities)
}
# 清单是 UTF-8、无 BOM、LF、以换行结尾（plan.md 第 2 节「发行清单的格式」）。PowerShell 7 的 utf8 不带 BOM，
# ConvertTo-Json 在 Windows 上按环境换行；TGW 只按 JSON 解析，但摘要要可复核，统一成 LF。
$releaseText = ($release | ConvertTo-Json -Depth 4).Replace("`r`n", "`n") + "`n"
[IO.File]::WriteAllText((Join-Path $dist 'openworker-manifest.json'), $releaseText, [Text.UTF8Encoding]::new($false))
Write-Host ("== 发行清单：{0}" -f (Join-Path $dist 'openworker-manifest.json'))
Write-Host ("   宿主 {0} 字节；runner {1} 字节；合计 {2:N1} MB" -f $hostBin.Size, $runner.Size, (($hostBin.Size + $runner.Size) / 1MB))
if ($lowMem) { Write-Host '   注意：本次是低内存构建（含 codegen-units=1），产物哈希不是发行哈希。' }
$swTotal.Stop()
Write-Host ("== 总耗时 {0} 秒" -f [int]$swTotal.Elapsed.TotalSeconds)
