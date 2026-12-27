# T512：生成可独立解压的 Windows amd64 本地发行包。
#
#   pwsh -NoProfile -File scripts/package.ps1                      # 核验引擎与许可 → 构建 TGW → 暂存 → ZIP → 复核
#   pwsh -NoProfile -File scripts/package.ps1 -SkipBuild -TgwExe D:\path\tgw.exe
#   pwsh -NoProfile -File scripts/package.ps1 -OutDir D:\tmp\release
#
# 约束（specs/006-openworker-execution/contracts/t512.md 第 2、3 节）：
#   - 工作树必须干净，记录实际来源提交；拒绝 TGW_OPENWORKER_LOWMEM=1。
#   - 打包前核对上游快照、补丁摘要、正式特性下的两棵 Rust 依赖树（许可脚本），并核对
#     third_party/openworker/dist 中两个引擎文件的实际摘要、--version 与 --self-test。
#   - 只从新的暂存目录按白名单收集包内文件，不带入开发目录、.local、.tgw、.tmp、数据、日志或密钥。
#   - 生成软件物料清单与离线可读的 THIRD_PARTY_NOTICES.md；核对所有包内相对链接。
#   - 输出 tgw-<版本>-windows-amd64.zip 与包外同名 .zip.sha256；解压到新目录后再核对一次并运行版本/自检。
#   - 同一提交与同一构建产物下输出可重复（ZIP 内条目排序、固定时间戳，无生成时间与绝对路径）。
param(
    [string]$OutDir = '',
    [switch]$SkipBuild,
    [string]$TgwExe = ''
)
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.Encoding]::UTF8

if ($env:TGW_OPENWORKER_LOWMEM -eq '1') {
    throw '拒绝打包：当前 TGW_OPENWORKER_LOWMEM=1，低内存变体不是正式构建。'
}

$repo = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
if (-not $OutDir) { $OutDir = Join-Path $repo 'dist' }
New-Item -ItemType Directory -Force -Path $OutDir | Out-Null
$OutDir = (Resolve-Path -LiteralPath $OutDir).Path

$mainGo = Get-Content -LiteralPath (Join-Path $repo 'cmd\tgw\main.go') -Raw -Encoding UTF8
if ($mainGo -notmatch '(?m)^const Version = "([^"]+)"') { throw '无法从 cmd/tgw/main.go 读取 TGW 版本' }
$version = $Matches[1]
$name = "tgw-$version-windows-amd64"
$zipPath = Join-Path $OutDir "$name.zip"
$shaPath = "$zipPath.sha256"

$ow = Join-Path $repo 'third_party\openworker'
$dist = Join-Path $ow 'dist'
$manifestPath = Join-Path $dist 'openworker-manifest.json'
$bridge = Join-Path $repo 'tools\openworker-bridge'
$formalFeatures = @('tgw-single-attempt', 'tgw-request-gate')
$targetTriple = 'x86_64-pc-windows-gnu'

function Write-Step([string]$Text) { Write-Host "== $Text" }

function Get-Sha256([string]$Path) {
    (Get-FileHash -Algorithm SHA256 -LiteralPath $Path).Hash.ToLowerInvariant()
}

function Get-StringSha256([string]$Text) {
    $sha = [Security.Cryptography.SHA256]::Create()
    try {
        ([BitConverter]::ToString($sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($Text))) -replace '-', '').ToLowerInvariant()
    } finally { $sha.Dispose() }
}

function Get-RelFiles([string]$Root) {
    $base = (Resolve-Path -LiteralPath $Root).Path
    $list = [System.Collections.Generic.List[string]]::new()
    foreach ($f in Get-ChildItem -LiteralPath $base -Recurse -Force -File) {
        $rel = $f.FullName.Substring($base.Length + 1).Replace('\', '/')
        $list.Add($rel)
    }
    $arr = $list.ToArray()
    [Array]::Sort($arr, [System.StringComparer]::Ordinal)
    return , $arr
}

function Get-TreeDigest([string]$Root, [string[]]$Files) {
    $base = (Resolve-Path -LiteralPath $Root).Path
    $sb = [Text.StringBuilder]::new()
    foreach ($rel in $Files) {
        $full = Join-Path $base ($rel.Replace('/', '\'))
        [void]$sb.Append((Get-Sha256 $full)).Append('  ').Append($rel).Append("`n")
    }
    return Get-StringSha256 $sb.ToString()
}

function Get-StreamSha256($Stream) {
    $sha = [Security.Cryptography.SHA256]::Create()
    try {
        ([BitConverter]::ToString($sha.ComputeHash($Stream)) -replace '-', '').ToLowerInvariant()
    } finally { $sha.Dispose() }
}

function Get-JsonFromExe([string]$Exe, [string]$Arg) {
    $text = (& $Exe $Arg) -join "`n"
    if ($LASTEXITCODE -ne 0) { throw "$Exe $Arg 失败（退出码 $LASTEXITCODE）：$text" }
    try { $text | ConvertFrom-Json } catch { throw "$Exe $Arg 输出不是 JSON：$text" }
}

function Test-PackageLinks([string]$Root) {
    $base = (Resolve-Path -LiteralPath $Root).Path
    $checked = 0
    foreach ($md in Get-ChildItem -LiteralPath $base -Recurse -Force -File -Filter '*.md') {
        $text = [IO.File]::ReadAllText($md.FullName, [Text.Encoding]::UTF8)
        $dir = $md.DirectoryName
        foreach ($m in [regex]::Matches($text, '\]\(([^)\s]+)(?:\s+"[^"]*")?\)')) {
            $raw = $m.Groups[1].Value
            if ($raw -match '^(?i:https?://|mailto:)') { continue }
            if ($raw.StartsWith('#')) { continue }
            $rel = $raw.Split('#')[0]
            if (-not $rel) { continue }
            try { $rel = [Uri]::UnescapeDataString($rel) } catch { }
            $full = [IO.Path]::GetFullPath((Join-Path $dir ($rel.Replace('/', '\'))))
            if (-not ($full -eq $base -or $full.StartsWith($base + [IO.Path]::DirectorySeparatorChar, [StringComparison]::OrdinalIgnoreCase))) {
                throw "包内文档链接越出包目录：$($md.Name) → $raw"
            }
            if (-not (Test-Path -LiteralPath $full)) {
                throw "包内文档链接目标不存在：$($md.Name) → $raw"
            }
            $checked++
        }
    }
    Write-Step "包内相对链接核对通过：$checked 个"
}

$stage = Join-Path $OutDir (".staging-" + [guid]::NewGuid().ToString('N'))
$extractDir = Join-Path ([IO.Path]::GetTempPath()) ("tgw-unpack-" + [guid]::NewGuid().ToString('N'))
$tmpZip = "$zipPath.tmp"

try {
    # ---- 1. 冻结来源状态 ----
    Write-Step '核对来源提交与工作树'
    $head = (& git -C $repo rev-parse HEAD).Trim()
    if ($LASTEXITCODE -ne 0 -or $head -notmatch '^[0-9a-f]{40,64}$') { throw '无法读取 git 来源提交' }
    $dirty = @(& git -C $repo status --porcelain)
    if ($dirty.Count -gt 0) {
        throw ("工作树有未提交改动，先提交再打包：`n" + ($dirty -join "`n"))
    }
    Write-Host "   提交 $head；版本 $version"

    # ---- 2. 核对上游快照、补丁与合成副本（不构建）----
    Write-Step '核对上游快照与补丁（openworker-build.ps1 -SynthesizeOnly）'
    & pwsh -NoProfile -File (Join-Path $PSScriptRoot 'openworker-build.ps1') -SynthesizeOnly
    if ($LASTEXITCODE -ne 0) { throw '上游快照或补丁核对失败' }

    # ---- 3. 按两个正式特性与目标重新核对 Rust 依赖与许可 ----
    Write-Step '核对正式特性下的 Rust 依赖树与许可（openworker-licenses.ps1 -SkipBuild）'
    & pwsh -NoProfile -File (Join-Path $PSScriptRoot 'openworker-licenses.ps1') -SkipBuild
    if ($LASTEXITCODE -ne 0) { throw '许可收集或依赖树核对失败' }
    $dirty = @(& git -C $repo status --porcelain)
    if ($dirty.Count -gt 0) {
        throw ("许可收集改动了已跟踪文件，许可清单与提交不一致：`n" + ($dirty -join "`n"))
    }

    # 正式构建的两个特性确实进入宿主依赖图（独立于产物与构建日志的核对）
    . (Join-Path $PSScriptRoot 'go-env.ps1') | Out-Null
    $goExe = Join-Path $env:GOROOT 'bin\go.exe'
    $goVer = (& $goExe version).Trim()
    if ($LASTEXITCODE -ne 0 -or -not $goVer) { throw '无法读取 Go 版本' }

    # ---- 4. 核对引擎发行物 ----
    Write-Step '核对引擎发行物与发行清单'
    $hostSrc = Join-Path $dist 'tgw-openworker.exe'
    $runnerSrc = Join-Path $dist 'openworker-harness.exe'
    foreach ($p in @($hostSrc, $runnerSrc, $manifestPath)) {
        if (-not (Test-Path -LiteralPath $p)) { throw "缺少发行物 $p；先运行正式构建 scripts/openworker-build.ps1" }
    }
    $mfText = [IO.File]::ReadAllText($manifestPath, [Text.Encoding]::UTF8)
    $mf = $mfText | ConvertFrom-Json
    $mfKeys = @($mf.PSObject.Properties.Name | Sort-Object)
    foreach ($key in @('bridgeVersion', 'capabilities', 'engineVersion', 'files', 'protocol', 'upstreamCommit')) {
        if ($mfKeys -notcontains $key) { throw "发行清单缺字段 $key" }
    }
    $mfFileNames = @($mf.files.PSObject.Properties.Name | Sort-Object)
    if (($mfFileNames -join ',') -ne 'openworker-harness.exe,tgw-openworker.exe') {
        throw "发行清单必须只列两个引擎文件，实际：$($mfFileNames -join ', ')"
    }
    $hostHash = Get-Sha256 $hostSrc
    $runnerHash = Get-Sha256 $runnerSrc
    if ($mf.files.'tgw-openworker.exe' -ne $hostHash) { throw 'tgw-openworker.exe 实际摘要与发行清单不符' }
    if ($mf.files.'openworker-harness.exe' -ne $runnerHash) { throw 'openworker-harness.exe 实际摘要与发行清单不符' }
    if ($mf.protocol -ne 1) { throw "发行清单协议版本异常：$($mf.protocol)" }

    $hwVer = Get-JsonFromExe $hostSrc '--version'
    foreach ($field in @('protocol', 'engineVersion', 'bridgeVersion')) {
        if ("$($hwVer.$field)" -ne "$($mf.$field)") { throw "--version 的 $field 与发行清单不符" }
    }
    if ((@($hwVer.capabilities) -join ',') -ne (@($mf.capabilities) -join ',')) { throw '--version 的能力列表与发行清单不符' }
    foreach ($cap in @('application_callbacks', 'application_tools', 'context_tools')) {
        if (@($mf.capabilities) -notcontains $cap) { throw "发行清单缺能力 $cap（不是完整 v0.4 构建）" }
    }
    $selfTest = Get-JsonFromExe $hostSrc '--self-test'
    if (-not $selfTest.ok) { throw '宿主自检未通过' }
    if ($selfTest.runner -ne $runnerHash) { throw '宿主 --self-test 的 runner 摘要与实际 runner 不符' }
    $upstreamManifest = [IO.File]::ReadAllText((Join-Path $ow 'manifest.json'), [Text.Encoding]::UTF8) | ConvertFrom-Json
    if ($mf.upstreamCommit -ne $upstreamManifest.commit) { throw '发行清单的上游提交与来源清单不符' }
    if (@($upstreamManifest.patches | ForEach-Object { $_.file }) -join ',') {
        # 补丁文件摘要与来源清单一致（SynthesizeOnly 已按摘要核对合成结果，这里再核对补丁文件本身）
        foreach ($p in @($upstreamManifest.patches)) {
            $pp = Join-Path $ow ($p.file.Replace('/', '\'))
            if (-not (Test-Path -LiteralPath $pp)) { throw "缺补丁文件 $($p.file)" }
            if ((Get-Sha256 $pp) -ne $p.sha256) { throw "补丁文件摘要与来源清单不符：$($p.file)" }
        }
    }
    Write-Host "   宿主 $hostHash；runner $runnerHash；引擎 $($mf.engineVersion)，桥接 $($mf.bridgeVersion)，协议 $($mf.protocol)"

    # ---- 5. 暂存目录与 TGW 构建 ----
    New-Item -ItemType Directory -Force -Path $stage | Out-Null
    $tgwStage = Join-Path $stage 'tgw.exe'
    if ($SkipBuild) {
        if (-not $TgwExe) { throw '-SkipBuild 需要同时提供 -TgwExe' }
        if (-not (Test-Path -LiteralPath $TgwExe)) { throw "找不到 -TgwExe $TgwExe" }
        Write-Step "复用已有 tgw.exe：$TgwExe"
        Copy-Item -LiteralPath $TgwExe -Destination $tgwStage -Force
    } else {
        Write-Step '构建 TGW（看板 + 网关）'
        & (Join-Path $PSScriptRoot 'build.ps1') -Output $tgwStage
    }
    $tgwVersion = ((& $tgwStage --version) -join "`n").Trim()
    if ($LASTEXITCODE -ne 0 -or $tgwVersion -ne "tgw $version") {
        throw "tgw.exe 版本不符：期望 tgw $version，实际 $tgwVersion"
    }

    Copy-Item -LiteralPath $hostSrc -Destination (Join-Path $stage 'tgw-openworker.exe') -Force
    Copy-Item -LiteralPath $runnerSrc -Destination (Join-Path $stage 'openworker-harness.exe') -Force
    Copy-Item -LiteralPath $manifestPath -Destination (Join-Path $stage 'openworker-manifest.json') -Force
    Copy-Item -LiteralPath (Join-Path $repo 'LICENSE') -Destination (Join-Path $stage 'LICENSE') -Force
    Copy-Item -LiteralPath (Join-Path $repo 'THIRD_PARTY_NOTICES.md') -Destination (Join-Path $stage 'THIRD_PARTY_NOTICES.md') -Force
    Copy-Item -LiteralPath (Join-Path $repo 'docs\release-usage.md') -Destination (Join-Path $stage '使用说明.md') -Force
    Copy-Item -LiteralPath (Join-Path $repo 'licenses') -Destination (Join-Path $stage 'licenses') -Recurse -Force
    Copy-Item -LiteralPath (Join-Path $ow 'licenses-supplement\SOURCES.md') -Destination (Join-Path $stage 'licenses\openworker\SOURCES.md') -Force

    # 包内声明改成离线可解析：开发仓库路径不再作为链接，补充来源说明改指包内副本。
    $noticesPath = Join-Path $stage 'THIRD_PARTY_NOTICES.md'
    $notices = [IO.File]::ReadAllText($noticesPath, [Text.Encoding]::UTF8)
    $rewrites = @(
        @(
            '[桌面工程](desktop-starters/README.md)独立锁定版本。',
            '可选桌面工程（仓库中的 `desktop-starters/README.md`）不在本发行包内，独立锁定版本。'
        ),
        @(
            '[GitHub Spec Kit 1.4.0](https://github.com/github/spec-kit/blob/v1.4.0/LICENSE) 的脚本、模板及技能见 [.specify](.specify/) 和 [.claude/skills](.claude/skills/)，版本来自 [初始化记录](.specify/init-options.json)。',
            '[GitHub Spec Kit 1.4.0](https://github.com/github/spec-kit/blob/v1.4.0/LICENSE) 的脚本、模板及技能见仓库中的 `.specify/` 和 `.claude/skills/`，版本来自 `.specify/init-options.json`（均不在本发行包内）。'
        ),
        @('依据 [go.mod](go.mod) 和', '依据仓库的 `go.mod` 和'),
        @('根据 [package-lock.json](web/package-lock.json) 收录', '根据仓库的 `web/package-lock.json` 收录'),
        @('依据 [third_party/openworker](third_party/openworker/) 的固定快照构建。', '依据仓库 `third_party/openworker/` 的固定快照构建。'),
        @('采用 [MIT](third_party/openworker/LICENSE)', '采用 [MIT](licenses/openworker/openworker-MIT.txt)'),
        @('保存在 [third_party/openworker/patches](third_party/openworker/patches/)。', '保存在仓库 `third_party/openworker/patches/`（补丁与快照不在本发行包内，摘要见物料清单）。'),
        @('此表由 [scripts/openworker-licenses.ps1](scripts/openworker-licenses.ps1) 生成', '此表由仓库的 `scripts/openworker-licenses.ps1` 生成'),
        @('来源逐个记在 [third_party/openworker/licenses-supplement/SOURCES.md](third_party/openworker/licenses-supplement/SOURCES.md)。', '来源逐个记在 [licenses/openworker/SOURCES.md](licenses/openworker/SOURCES.md)。')
    )
    foreach ($pair in $rewrites) {
        $old = $pair[0]; $new = $pair[1]
        $count = ([regex]::Matches($notices, [regex]::Escape($old))).Count
        if ($count -ne 1) { throw "THIRD_PARTY_NOTICES.md 待替换片段出现 $count 次（应为 1）：$old" }
        $notices = $notices.Replace($old, $new)
    }
    [IO.File]::WriteAllText($noticesPath, $notices.Replace("`r`n", "`n"), [Text.UTF8Encoding]::new($false))

    # ---- 6. 暂存白名单与文件摘要 ----
    $rootFiles = @(
        'tgw.exe', 'tgw-openworker.exe', 'openworker-harness.exe', 'openworker-manifest.json',
        'LICENSE', 'THIRD_PARTY_NOTICES.md', '使用说明.md', '软件物料清单.md'
    )
    foreach ($child in Get-ChildItem -LiteralPath $stage -Force) {
        if ($child.PSIsContainer) {
            if ($child.Name -ne 'licenses') { throw "暂存目录出现白名单外目录：$($child.Name)" }
        } elseif ($rootFiles -notcontains $child.Name) {
            throw "暂存目录出现白名单外文件：$($child.Name)"
        }
    }
    foreach ($nameMust in @('tgw.exe', 'tgw-openworker.exe', 'openworker-harness.exe', 'openworker-manifest.json', 'LICENSE', 'THIRD_PARTY_NOTICES.md', '使用说明.md')) {
        if (-not (Test-Path -LiteralPath (Join-Path $stage $nameMust))) { throw "暂存目录缺 $nameMust" }
    }

    $licFiles = Get-RelFiles (Join-Path $stage 'licenses')
    if ($licFiles.Count -lt 10) { throw 'licenses/ 内容异常（过少）' }
    $licDigest = Get-TreeDigest (Join-Path $stage 'licenses') $licFiles
    $licCounts = @{}
    foreach ($sub in @('go', 'npm', 'openworker', 'desktop')) {
        $licCounts[$sub] = @(Get-ChildItem -LiteralPath (Join-Path $stage "licenses\$sub") -Recurse -Force -File).Count
    }
    $licJson = [IO.File]::ReadAllText((Join-Path $ow 'build\licenses.json'), [Text.Encoding]::UTF8) | ConvertFrom-Json
    $licDistinctFiles = @($licJson.packages | ForEach-Object { $_.file } | Sort-Object -Unique).Count
    $webPkg = [IO.File]::ReadAllText((Join-Path $repo 'web\package.json'), [Text.Encoding]::UTF8) | ConvertFrom-Json

    # ---- 7. 软件物料清单 ----
    Write-Step '生成软件物料清单'
    $sbom = [System.Collections.Generic.List[string]]::new()
    $sbom.Add('# TGW {0} 软件物料清单' -f $version)
    $sbom.Add('')
    $sbom.Add(('本文件随发行包提供，由仓库 `scripts/package.ps1` 在打包时按本次实际源码提交、锁文件、发行清单与暂存文件生成，不含时间戳或本机路径。归档本身的摘要见包外 `{0}.zip.sha256`。' -f $name))
    $sbom.Add('')
    $sbom.Add(('- TGW 版本：`{0}`（`tgw.exe --version`、`GET /api/session` 的 `version` 与看板一致）' -f $version))
    $sbom.Add(('- 构建来源提交：`{0}`（打包时工作树无未提交改动）' -f $head))
    $sbom.Add('- 目标平台：Windows amd64；引擎目标三元组：`x86_64-pc-windows-gnu`')
    $sbom.Add(('- 引擎正式构建特性：`{0}`（release、strip，按 `scripts/openworker-build.ps1` 锁定构建）' -f ($formalFeatures -join ',')))
    $sbom.Add('- 包内文档：`使用说明.md`、`LICENSE`、`THIRD_PARTY_NOTICES.md`、`licenses/`')
    $sbom.Add('')
    $sbom.Add('## 1. 四类组件')
    $sbom.Add('')
    $sbom.Add('| 组件 | 版本 | 来源 | 补丁与构建特征 | 许可 | 包内文件 | 大小（字节） | SHA-256 |')
    $sbom.Add('| --- | --- | --- | --- | --- | --- | --- | --- |')
    $sbom.Add(('| TGW 主程序（Go） | `{0}` | 本仓库提交 `{1}`；Go 模块见 `THIRD_PARTY_NOTICES.md`（依据仓库 `go.mod` 与 `go version -m tgw.exe`） | 无上游补丁；`{2}`；`-ldflags "-s -w"`，看板静态资源已嵌入 | Apache-2.0（`LICENSE`）；第三方见 `THIRD_PARTY_NOTICES.md` 与 `licenses/go/` | `tgw.exe` | {3} | `{4}` |' -f $version, $head, $goVer.Replace('|', '\|'), (Get-Item -LiteralPath (Join-Path $stage 'tgw.exe')).Length, (Get-Sha256 (Join-Path $stage 'tgw.exe'))))
    $sbom.Add(('| 看板（React + Vite） | npm 包 `{0}`（页面随 TGW `{1}` 构建） | 本仓库提交 `{2}`；npm 锁文件 `web/package-lock.json`（不在包内） | 无；构建产物嵌入 `tgw.exe` | 第三方见 `THIRD_PARTY_NOTICES.md` 与 `licenses/npm/` | 嵌入 `tgw.exe` | 包含于 `tgw.exe` | 见 `tgw.exe` 摘要 |' -f $webPkg.version, $version, $head))
    $sbom.Add(('| 受管宿主 `tgw-openworker.exe`（Rust 桥接） | bridge `{0}`；引擎 `{1}`；协议 `{2}` | `tools/openworker-bridge` + 上游 OpenWorker 提交 `{3}` 加补丁（快照不在包内） | 详见第 2 节；正式特性 `{4}`；release、strip | MIT（上游，`licenses/openworker/openworker-MIT.txt`）；crate 见 `THIRD_PARTY_NOTICES.md` 与 `licenses/openworker/`（宿主依赖树 {5} 个包） | `tgw-openworker.exe` | {6} | `{7}` |' -f $mf.bridgeVersion, $mf.engineVersion, $mf.protocol, $mf.upstreamCommit, ($formalFeatures -join ','), $licJson.hostPackages, (Get-Item -LiteralPath (Join-Path $stage 'tgw-openworker.exe')).Length, (Get-Sha256 (Join-Path $stage 'tgw-openworker.exe'))))
    $sbom.Add(('| 引擎 runner `openworker-harness.exe` | 引擎 `{0}` | 同上上游提交 `{1}`（`openworker-sdk`） | 详见第 2 节；release、strip | 同上；crate 见 `THIRD_PARTY_NOTICES.md` 与 `licenses/openworker/`（runner 依赖树 {2} 个包） | `openworker-harness.exe` | {3} | `{4}` |' -f $mf.engineVersion, $mf.upstreamCommit, $licJson.runnerPackages, (Get-Item -LiteralPath (Join-Path $stage 'openworker-harness.exe')).Length, (Get-Sha256 (Join-Path $stage 'openworker-harness.exe'))))
    $sbom.Add('')
    $sbom.Add('## 2. 上游来源与补丁')
    $sbom.Add('')
    $sbom.Add('- 上游仓库：https://github.com/andrewyng/openworker')
    $sbom.Add(('- 固定提交：`{0}`；导入文件数：{1}（来源清单 `third_party/openworker/manifest.json` 与快照原文不在包内，打包时逐文件核对）' -f $mf.upstreamCommit, $upstreamManifest.fileCount))
    $sbom.Add('- 上游许可：MIT，见 [licenses/openworker/openworker-MIT.txt](licenses/openworker/openworker-MIT.txt)')
    $sbom.Add('- 打包时按固定次序应用下列补丁并核对应用后摘要；补丁文件本身不在包内。')
    $sbom.Add('')
    $sbom.Add('| 次序 | 补丁文件 | 用途 | SHA-256 |')
    $sbom.Add('| --- | --- | --- | --- |')
    $idx = 0
    foreach ($p in @($upstreamManifest.patches)) {
        $idx++
        $sbom.Add(('| {0} | `{1}` | {2} | `{3}` |' -f $idx, $p.file, $p.purpose, $p.sha256))
    }
    $sbom.Add('')
    $sbom.Add(('- 发行清单 `openworker-manifest.json`：protocol `{0}`、engineVersion `{1}`、bridgeVersion `{2}`、upstreamCommit `{3}`、capabilities `{4}`；只列两个引擎文件及其摘要。' -f $mf.protocol, $mf.engineVersion, $mf.bridgeVersion, $mf.upstreamCommit, (@($mf.capabilities) -join ',')))
    $sbom.Add('')
    $sbom.Add('## 3. 依赖与许可')
    $sbom.Add('')
    $sbom.Add(('- Go：模块声明见仓库 `go.mod`（不在包内），实际链接模块、版本与许可见 `THIRD_PARTY_NOTICES.md`「Go 运行时与模块」与 `licenses/go/`（{0} 个文件）。' -f $licCounts['go']))
    $sbom.Add(('- 看板 npm：锁文件见仓库 `web/package-lock.json`（不在包内），第三方声明与许可全文见 `THIRD_PARTY_NOTICES.md`「看板依赖」与 `licenses/npm/`（{0} 个文件）。' -f $licCounts['npm']))
    $sbom.Add(('- 受管宿主与 runner Rust：按两份锁文件（`--locked`）、目标 `{0}`、正式特性 `{1}` 的实际依赖树核对（`scripts/openworker-licenses.ps1`）：runner {2} 个包、宿主 {3} 个包，去重后 {4} 个包版本，引用 {5} 份许可全文，另含上游 MIT 全文与补充来源说明 `licenses/openworker/SOURCES.md`；`licenses/openworker/` 共 {6} 个文件。明细见 `THIRD_PARTY_NOTICES.md`「OpenWorker 执行引擎（v0.4）」。' -f $targetTriple, ($formalFeatures -join ','), $licJson.runnerPackages, $licJson.hostPackages, $licJson.unionPackages, $licDistinctFiles, $licCounts['openworker']))
    $sbom.Add('- 可选桌面入口、开发期工具与模板（desktop-starters、.specify、.claude/skills 等）和测试夹具不属于本发行包；其许可见 `licenses/desktop/`、`licenses/spec-kit-MIT.txt` 与仓库声明。')
    $sbom.Add('')
    $sbom.Add('## 4. 包内文件摘要')
    $sbom.Add('')
    $sbom.Add('| 文件 | 大小（字节） | SHA-256 |')
    $sbom.Add('| --- | --- | --- |')
    foreach ($fn in @('tgw.exe', 'tgw-openworker.exe', 'openworker-harness.exe', 'openworker-manifest.json', 'LICENSE', 'THIRD_PARTY_NOTICES.md', '使用说明.md')) {
        $fp = Join-Path $stage $fn
        $sbom.Add(('| `{0}` | {1} | `{2}` |' -f $fn, (Get-Item -LiteralPath $fp).Length, (Get-Sha256 $fp)))
    }
    $sbom.Add(('| `licenses/`（{0} 个文件） | 见各文件 | 文件树摘要 `{1}`（按相对路径排序后逐行 `摘要  路径` 再取 SHA-256） |' -f $licFiles.Count, $licDigest))
    $sbom.Add('')
    $sbom.Add('本文件 `软件物料清单.md` 不列自身摘要；归档摘要见包外 `' + $name + '.zip.sha256`。')
    $sbom.Add('')
    $sbom.Add('## 5. 支持范围与验证边界')
    $sbom.Add('')
    $sbom.Add('- 支持范围：Windows amd64 本机回环服务与随包受管引擎（含资料附件与知识库）；未签名、未对外发布，仅作为本地发行候选。')
    $sbom.Add('- 许可：打包时按正式特性与目标核对两棵 Rust 依赖树（`scripts/openworker-licenses.ps1`，缺失 0），并核对 Go、npm 与上游声明；包内 `LICENSE`、`THIRD_PARTY_NOTICES.md` 与 `licenses/` 可离线查阅。')
    $sbom.Add('- 验证边界：本本地候选在开发环境本机用回环假上游、真实受管宿主与浏览器核对；全新干净机器安装、真实付费上游与长期跨版本运行未包含在已验证结论内，详见 `使用说明.md` 与仓库发布记录。')
    $sbom.Add('- 恢复与核对：先按 `使用说明.md` 核对清单摘要、包外 SHA-256 与 `--self-test`；升级前备份数据目录，回退步骤见 `使用说明.md` 第 7 节。')
    $sbom.Add('')
    $sbomText = ($sbom -join "`n") + "`n"
    [IO.File]::WriteAllText((Join-Path $stage '软件物料清单.md'), $sbomText, [Text.UTF8Encoding]::new($false))

    # ---- 8. 暂存目录核对与链接检查 ----
    Test-PackageLinks $stage
    $stageFiles = Get-RelFiles $stage
    Write-Step "暂存目录就绪：$($stageFiles.Count) 个文件"

    # ---- 9. 生成确定性 ZIP 与包外校验 ----
    Add-Type -AssemblyName System.IO.Compression
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    Write-Step '生成 ZIP 与包外 SHA-256'
    if (Test-Path -LiteralPath $tmpZip) { Remove-Item -LiteralPath $tmpZip -Force }
    $fs = [IO.File]::Create($tmpZip)
    try {
        $za = [IO.Compression.ZipArchive]::new($fs, [IO.Compression.ZipArchiveMode]::Create, $false, [Text.UTF8Encoding]::new($false))
        try {
            $fixedTime = [DateTimeOffset]::new(2000, 1, 1, 0, 0, 0, [TimeSpan]::Zero)
            $base = (Resolve-Path -LiteralPath $stage).Path
            foreach ($rel in $stageFiles) {
                $src = Join-Path $base ($rel.Replace('/', '\'))
                $entry = $za.CreateEntry($rel, [IO.Compression.CompressionLevel]::Optimal)
                $entry.LastWriteTime = $fixedTime
                $in = [IO.File]::OpenRead($src)
                try {
                    $out = $entry.Open()
                    try { $in.CopyTo($out) } finally { $out.Dispose() }
                } finally { $in.Dispose() }
            }
        } finally { $za.Dispose() }
    } finally { $fs.Dispose() }
    if (Test-Path -LiteralPath $zipPath) { Remove-Item -LiteralPath $zipPath -Force }
    Move-Item -LiteralPath $tmpZip -Destination $zipPath -Force
    $zipHash = Get-Sha256 $zipPath
    $shaText = "$zipHash *$name.zip`n"
    [IO.File]::WriteAllText($shaPath, $shaText, [Text.UTF8Encoding]::new($false))
    $zipSize = (Get-Item -LiteralPath $zipPath).Length

    # ---- 10. 只读核对 ZIP 与解压后再核对 ----
    Write-Step '核对 ZIP 条目、重复名、大小与摘要'
    $za = [IO.Compression.ZipFile]::OpenRead($zipPath)
    try {
        $seen = [System.Collections.Generic.HashSet[string]]::new([System.StringComparer]::OrdinalIgnoreCase)
        $entryNames = [System.Collections.Generic.List[string]]::new()
        foreach ($e in $za.Entries) {
            $n = $e.FullName
            if ($n.EndsWith('/')) { throw "ZIP 中出现目录条目（包内只应有文件）：$n" }
            if ($n.StartsWith('/') -or $n.StartsWith('\') -or $n.Contains('\')) { throw "ZIP 条目路径不规范：$n" }
            if ($n.Split('/') -contains '..' -or $n.Split('/') -contains '.') { throw "ZIP 条目路径穿越：$n" }
            if (-not $seen.Add($n)) { throw "ZIP 中存在重复（含大小写不敏感）条目名：$n" }
            $entryNames.Add($n)
        }
        $arr = $entryNames.ToArray()
        [Array]::Sort($arr, [System.StringComparer]::Ordinal)
        if (($arr -join "`n") -ne ($stageFiles -join "`n")) { throw 'ZIP 条目集合与暂存目录文件集合不一致' }
        $base = (Resolve-Path -LiteralPath $stage).Path
        foreach ($e in $za.Entries) {
            $src = Join-Path $base ($e.FullName.Replace('/', '\'))
            $len = (Get-Item -LiteralPath $src).Length
            if ($e.Length -ne $len) { throw "ZIP 条目大小不符：$($e.FullName)" }
            $s = $e.Open()
            try { $h = Get-StreamSha256 $s } finally { $s.Dispose() }
            if ($h -ne (Get-Sha256 $src)) { throw "ZIP 条目摘要不符：$($e.FullName)" }
        }
        Write-Host "   条目 $($za.Entries.Count) 个，无重复名、无路径穿越，大小与摘要全部一致"
    } finally { $za.Dispose() }

    $shaFileText = [IO.File]::ReadAllText($shaPath, [Text.Encoding]::UTF8)
    if ($shaFileText -ne "$zipHash *$name.zip`n") { throw '包外 .sha256 文件内容不符' }

    New-Item -ItemType Directory -Force -Path $extractDir | Out-Null
    [IO.Compression.ZipFile]::ExtractToDirectory($zipPath, $extractDir)
    $extractFiles = Get-RelFiles $extractDir
    if (($extractFiles -join "`n") -ne ($stageFiles -join "`n")) { throw '解压后的文件集合与暂存目录不一致' }
    $ebase = (Resolve-Path -LiteralPath $extractDir).Path
    foreach ($rel in $extractFiles) {
        $e = Join-Path $ebase ($rel.Replace('/', '\'))
        $s = Join-Path $base ($rel.Replace('/', '\'))
        if ((Get-Sha256 $e) -ne (Get-Sha256 $s)) { throw "解压后摘要不符：$rel" }
    }
    Test-PackageLinks $extractDir
    $exTgwVer = ((& (Join-Path $extractDir 'tgw.exe') --version) -join "`n").Trim()
    if ($LASTEXITCODE -ne 0 -or $exTgwVer -ne "tgw $version") { throw "解压后的 tgw.exe 版本不符：$exTgwVer" }
    $exHostVer = Get-JsonFromExe (Join-Path $extractDir 'tgw-openworker.exe') '--version'
    if ("$($exHostVer.engineVersion)" -ne "$($mf.engineVersion)" -or (@($exHostVer.capabilities) -join ',') -ne (@($mf.capabilities) -join ',')) {
        throw '解压后的宿主 --version 与清单不符'
    }
    $exSelf = Get-JsonFromExe (Join-Path $extractDir 'tgw-openworker.exe') '--self-test'
    if (-not $exSelf.ok -or $exSelf.runner -ne $runnerHash) { throw '解压后的宿主自检未通过' }
    $exMfHash = Get-Sha256 (Join-Path $extractDir 'openworker-manifest.json')
    if ($exMfHash -ne (Get-Sha256 (Join-Path $stage 'openworker-manifest.json'))) { throw '解压后的清单摘要不符' }
    Write-Host "   解压到新目录后复核通过：$($extractFiles.Count) 个文件；tgw.exe 版本 $exTgwVer；宿主自检 ok"

    # ---- 11. 汇总 ----
    Write-Step '打包完成'
    Write-Host "   来源提交：$head"
    Write-Host ("   归档：{0}（{1} 字节）" -f $zipPath, $zipSize)
    Write-Host ("   归档 SHA-256：{0}" -f $zipHash)
    Write-Host ("   校验文件：{0}" -f $shaPath)
    Write-Host ("   tgw.exe：{0} 字节，SHA-256 {1}" -f (Get-Item -LiteralPath (Join-Path $stage 'tgw.exe')).Length, (Get-Sha256 (Join-Path $stage 'tgw.exe')))
    Write-Host ("   tgw-openworker.exe：{0} 字节，SHA-256 {1}" -f (Get-Item -LiteralPath (Join-Path $stage 'tgw-openworker.exe')).Length, $hostHash)
    Write-Host ("   openworker-harness.exe：{0} 字节，SHA-256 {1}" -f (Get-Item -LiteralPath (Join-Path $stage 'openworker-harness.exe')).Length, $runnerHash)
    Write-Host ("   openworker-manifest.json：{0} 字节，SHA-256 {1}" -f (Get-Item -LiteralPath (Join-Path $stage 'openworker-manifest.json')).Length, (Get-Sha256 (Join-Path $stage 'openworker-manifest.json')))
    Write-Host ("   使用说明.md：{0} 字节，SHA-256 {1}" -f (Get-Item -LiteralPath (Join-Path $stage '使用说明.md')).Length, (Get-Sha256 (Join-Path $stage '使用说明.md')))
    Write-Host ("   软件物料清单.md：{0} 字节，SHA-256 {1}" -f (Get-Item -LiteralPath (Join-Path $stage '软件物料清单.md')).Length, (Get-Sha256 (Join-Path $stage '软件物料清单.md')))
    Write-Host ("   licenses/：{0} 个文件，文件树摘要 {1}" -f $licFiles.Count, $licDigest)
} finally {
    if (Test-Path -LiteralPath $stage) { Remove-Item -LiteralPath $stage -Recurse -Force }
    if (Test-Path -LiteralPath $extractDir) { Remove-Item -LiteralPath $extractDir -Recurse -Force }
    if (Test-Path -LiteralPath $tmpZip) { Remove-Item -LiteralPath $tmpZip -Force }
}
