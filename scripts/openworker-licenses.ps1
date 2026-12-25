# T505a：收集受管宿主与 runner 实际链接的依赖许可，生成 licenses/openworker/ 与 notices-fragment.md。
#
#   pwsh -NoProfile -File scripts/openworker-licenses.ps1            # 先核对上游并合成 build/，再收集
#   pwsh -NoProfile -File scripts/openworker-licenses.ps1 -SkipBuild # build/ 已合成时跳过核对与合成
#
# 范围是「真正链接进两个可执行文件的 crate」，不是整份锁文件：
#   runner = cargo tree -p openworker-sdk（build/harness，Windows 目标，normal + build 依赖边）
#   host   = cargo tree（tools/openworker-bridge，Windows 目标，打开正式构建的两个特性
#            tgw-single-attempt,tgw-request-gate，normal + build 依赖边；与 openworker-build.ps1 一致）
# 锁文件里的其余包属于上游 workspace 的别的成员（桌面端、参考服务、示例），不进发行包，不列。
# 版本以两份锁文件为准（--locked），许可字段与许可全文取自本机 cargo 缓存里已解包的源码，不联网。
#
# 11 个 crate 发布时没有带许可文件（见 licenses-supplement/SOURCES.md）。它们的全文由
# third_party/openworker/licenses-supplement/ 下预先存好的副本补入，每个副本的版本记在对应目录的 VERSION 里。
#
# 不带 -SkipBuild 时会先核对并同步 third_party/openworker/build/harness/（只写内容变了的文件，见
# openworker-build.ps1）；正在用该目录构建时加 -SkipBuild。
param(
  [switch]$SkipBuild
)
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.Encoding]::UTF8

$repo = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
$ow = Join-Path $repo 'third_party\openworker'
$buildDir = Join-Path $ow 'build\harness'
$bridge = Join-Path $repo 'tools\openworker-bridge'
$manifestPath = Join-Path $ow 'manifest.json'
$supplement = Join-Path $ow 'licenses-supplement'
$outDir = Join-Path $repo 'licenses\openworker'
$fragDir = Join-Path $ow 'build'

if (-not (Test-Path -LiteralPath $manifestPath)) { throw "缺来源清单 $manifestPath" }
$manifest = Get-Content -LiteralPath $manifestPath -Raw -Encoding UTF8 | ConvertFrom-Json

if (-not $SkipBuild) {
  # ---- 1. 核对上游副本并合成 build/harness/（与 openworker-build.ps1 共用一个实现）----
  & (Join-Path $PSScriptRoot 'openworker-build.ps1') -SynthesizeOnly
  if ($LASTEXITCODE -ne 0) { throw '上游核对或合成失败' }
}
foreach ($p in @($buildDir, $bridge)) { if (-not (Test-Path -LiteralPath $p)) { throw "缺目录 $p（先运行 scripts/openworker-build.ps1）" } }

# ---- 2. 两棵依赖树（--locked，Windows 目标，normal + build 依赖边）----
. (Join-Path $repo '.local\env.ps1') -ErrorAction SilentlyContinue
$env:RUSTUP_TOOLCHAIN = $env:TGW_RUST_TOOLCHAIN
$treeRunner = Join-Path $fragDir 'tree-runner.txt'
$treeHost = Join-Path $fragDir 'tree-host.txt'
$target = 'x86_64-pc-windows-gnu'
Push-Location $buildDir
try {
  & cargo tree --locked --offline -p openworker-sdk --edges normal,build --target $target --prefix none --format '{p}' > $treeRunner
  if ($LASTEXITCODE -ne 0) { throw 'cargo tree（runner）失败' }
} finally { Pop-Location }
Push-Location $bridge
try {
  & cargo tree --locked --offline --features 'tgw-single-attempt,tgw-request-gate' --edges normal,build --target $target --prefix none --format '{p}' > $treeHost
  if ($LASTEXITCODE -ne 0) { throw 'cargo tree（宿主）失败' }
} finally { Pop-Location }

# ---- 3. 收集许可全文 ----
$script = @'
import hashlib, json, os, pathlib, re, sys

tree_runner, tree_host, supplement, out_dir, index_path = (pathlib.Path(a) for a in sys.argv[1:6])
cargo_home = pathlib.Path(os.environ["CARGO_HOME"])
src_roots = sorted((cargo_home / "registry" / "src").glob("*"))
LINE = re.compile(r"^(\S+) v(\S+)(?: \((.+)\))?$")
# 我们自己的 crate（路径依赖）与上游 workspace 成员，不属第三方库
OWN = {"openworker-artifacts", "openworker-compliance", "openworker-guardrails", "openworker-observability",
       "openworker-runtime", "openworker-sdk", "openworker-store-postgres", "openworker-telemetry",
       "openworker-tools", "tgw-openworker"}

def packages(path):
    """依赖树里的 (name, version) 集合。cargo tree 的行是 `name vX[ (来源)]`，来源是路径、proc-macro 或 `*`。"""
    found = set()
    for line in path.read_text(encoding="utf-8").splitlines():
        m = LINE.match(line.strip())
        if not m:
            raise SystemExit(f"无法解析依赖树的行：{line!r}")
        name, version, source = m.group(1), m.group(2), m.group(3) or ""
        if "\\" in source or source.startswith("/"):
            if name not in OWN:
                raise SystemExit(f"未预料的路径依赖：{line!r}")
            if name != "tgw-openworker":
                found.add((name, version))   # 上游 workspace 成员：同样是第三方组件，许可随包分发
            continue
        found.add((name, version))
    return found

runner = packages(tree_runner)
host = packages(tree_host)
union = runner | host
if not union:
    raise SystemExit("依赖树为空")
if len(union) < 100:
    raise SystemExit(f"依赖树只有 {len(union)} 个包，不像真实构建的依赖树")

LICENSE_FILE = re.compile(r"^(LICENSE|COPYING|NOTICE|UNLICENSE|LICENCE)[-_A-Za-z0-9.]*$", re.I)

def crate_dir(name, version):
    for root in src_roots:
        d = root / f"{name}-{version}"
        if (d / "Cargo.toml").is_file():
            return d
    return None

def license_of(crate):
    text = (crate / "Cargo.toml").read_text(encoding="utf-8", errors="replace")
    m = re.search(r'^license = "(.+)"$', text, re.M)
    if m:
        return m.group(1)
    m = re.search(r'^license-file = "(.+)"$', text, re.M)
    if m:
        return "自定义（见许可文件）"
    return "未声明"

def text_of(path):
    b = path.read_bytes()
    if b.count(13):
        b = b.replace(b"\r\n", b"\n")
    return b.rstrip(b"\n") + b"\n"

out_dir.mkdir(parents=True, exist_ok=True)
for old in out_dir.iterdir():
    if old.is_file():
        old.unlink()

# 上游根许可（MIT），并入许可目录：发行包只带 licenses/，不带 third_party/
upstream_license = pathlib.Path(sys.argv[6]).read_bytes().replace(b"\r\n", b"\n")

rows, missing = [], []
for name, version in sorted(union):
    if name.startswith("openworker-"):
        # 上游 workspace 成员：许可取根许可（各成员的 LICENSE 与根许可逐字节相同）
        body = upstream_license
        digest = hashlib.sha256(body).hexdigest()
        fname = "openworker-MIT.txt"
        if not (out_dir / fname).is_file():
            (out_dir / fname).write_bytes(body)
        rows.append({"name": name, "version": version, "license": "MIT", "origin": "upstream",
                     "files": ["LICENSE"], "file": f"licenses/openworker/{fname}",
                     "sha256": digest, "runner": (name, version) in runner, "host": (name, version) in host})
        continue
    crate = crate_dir(name, version)
    if crate is None:
        missing.append(f"{name} {version}")
        continue
    lic = license_of(crate)
    files = sorted(p for p in crate.iterdir() if p.is_file() and LICENSE_FILE.match(p.name))
    origin = "crate"
    if not files:
        # 发布的包里没有许可文件：用 licenses-supplement/<name>/ 下预先存好的副本
        sup = supplement / name
        vf = sup / "VERSION"
        if not vf.is_file():
            raise SystemExit(f"{name} {version} 在 crate 里没有许可文件，licenses-supplement 里也没有")
        if vf.read_text(encoding="utf-8").strip() != version:
            raise SystemExit(f"补充许可版本不符：{name} {version}，VERSION 写的是 {vf.read_text(encoding='utf-8').strip()}")
        files = sorted(p for p in sup.iterdir() if p.is_file() and p.name != "VERSION" and LICENSE_FILE.match(p.name))
        if not files:
            raise SystemExit(f"补充目录里没有许可文件：{sup}")
        origin = "supplement"
    parts = []
    for f in files:
        title = f.name if origin == "crate" else f.stem
        parts.append(f"===== {title} =====\n\n".encode("utf-8") + text_of(f))
    body = b"\n".join(parts)
    digest = hashlib.sha256(body).hexdigest()
    fname = f"{name}-{version}.txt"
    (out_dir / fname).write_bytes(body)
    rows.append({"name": name, "version": version, "license": lic, "origin": origin,
                 "files": [f.name for f in files], "file": f"licenses/openworker/{fname}",
                 "sha256": digest, "runner": (name, version) in runner, "host": (name, version) in host})

index = {"generator": "scripts/openworker-licenses.ps1", "target": "x86_64-pc-windows-gnu",
         "runnerPackages": len(runner), "hostPackages": len(host), "unionPackages": len(union),
         "licenseFiles": len(rows), "missing": missing, "packages": rows}
index_path.write_text(json.dumps(index, ensure_ascii=False, indent=1) + "\n", encoding="utf-8", newline="\n")
print(json.dumps({k: index[k] for k in ("runnerPackages", "hostPackages", "unionPackages", "licenseFiles", "missing")}))
'@
New-Item -ItemType Directory -Force -Path $outDir, $fragDir | Out-Null
$tmp = Join-Path $fragDir 'ow-licenses.py'
Set-Content -LiteralPath $tmp -Value $script -Encoding UTF8
$index = Join-Path $fragDir 'licenses.json'
$json = & python -B -I $tmp $treeRunner $treeHost $supplement $outDir $index (Join-Path $ow 'LICENSE')
$code = $LASTEXITCODE
Remove-Item -LiteralPath $tmp -Force
if ($code -ne 0) { throw '许可收集失败' }
$summary = $json | ConvertFrom-Json
Write-Host ("== runner {0} 个包，宿主 {1} 个，合计 {2} 个（去重）；许可文件 {3} 份；缓存里找不到 {4} 个" -f `
  $summary.runnerPackages, $summary.hostPackages, $summary.unionPackages, $summary.licenseFiles, $summary.missing.Count)
if ($summary.missing.Count -gt 0) { throw ("缓存里找不到：" + ($summary.missing -join ', ')) }

# ---- 4. THIRD_PARTY_NOTICES.md 的 OpenWorker 一节（写到 build/notices-fragment.md，由维护者并入）----
$pkg = Get-Content -LiteralPath $index -Raw -Encoding UTF8 | ConvertFrom-Json
Write-Host '许可分布：'
foreach ($g in ($pkg.packages | Group-Object license | Sort-Object Count -Descending)) {
  Write-Host ("  {0,-44} {1}" -f $g.Name, $g.Count)
}
$lines = [System.Collections.Generic.List[string]]::new()
$lines.Add('## OpenWorker 执行引擎（v0.4）')
$lines.Add('')
$lines.Add('受管宿主 `tgw-openworker.exe` 与引擎的 runner `openworker-harness.exe` 依据 [third_party/openworker](third_party/openworker/) 的固定快照构建。上游 [OpenWorker](https://github.com/andrewyng/openworker)（提交 `5cc16c23c8dd9f196f26d341b825fac956fc9e7a`）采用 [MIT](third_party/openworker/LICENSE)，Copyright (c) 2024 Andrew Ng；TGW 对上游的改动以补丁形式保存在 [third_party/openworker/patches](third_party/openworker/patches/)。')
$lines.Add('')
$lines.Add(("根据两份锁文件与两个构建目标的依赖树（`cargo tree --locked --target x86_64-pc-windows-gnu`）收录真正链接进 runner（{0} 个包）与宿主（{1} 个包）的 crate，去重后 {2} 个版本。锁文件里其余包属于上游 workspace 的其他成员，不进发行包。此表由 [scripts/openworker-licenses.ps1](scripts/openworker-licenses.ps1) 生成。表中列出主许可，组件内部的其他许可见相应全文。" -f $pkg.runnerPackages, $pkg.hostPackages, $pkg.unionPackages))
$lines.Add('')
$up = @($pkg.packages | Where-Object { $_.origin -eq 'upstream' })
if ($up.Count -gt 0) {
  $lines.Add(("上游 workspace 的 {0} 个成员（{1}）随两个可执行文件一起分发，采用 [MIT](licenses/openworker/openworker-MIT.txt)。" -f $up.Count, (($up | ForEach-Object { "``$($_.name)``" }) -join '、')))
  $lines.Add('')
}
$sup = @($pkg.packages | Where-Object { $_.origin -eq 'supplement' })
if ($sup.Count -gt 0) {
  $names = @($sup | ForEach-Object { $_.name } | Select-Object -Unique)
  $lines.Add(("其中 {0} 个依赖的发布包里没有附许可文件（{1}），按各自声明的许可补入上游仓库的全文，来源逐个记在 [third_party/openworker/licenses-supplement/SOURCES.md](third_party/openworker/licenses-supplement/SOURCES.md)。" -f $names.Count, (($names | ForEach-Object { "``$_``" }) -join '、')))
  $lines.Add('')
}
$lines.Add('| 组件 | 版本 | 用于 | 许可与版权声明 |')
$lines.Add('| --- | --- | --- | --- |')
foreach ($r in $pkg.packages) {
  $used = if ($r.runner -and $r.host) { '两者' } elseif ($r.runner) { 'runner' } else { '宿主' }
  $lic = $r.license.Replace('|', '\|')
  $lines.Add(('| {0} | {1} | {2} | [{3}]({4}) |' -f $r.name, $r.version, $used, $lic, $r.file))
}
$fragment = Join-Path $fragDir 'notices-fragment.md'
Set-Content -LiteralPath $fragment -Value $lines -Encoding UTF8
Write-Host ("== 许可文件 {0} 份写入 {1}；声明片段 {2}" -f $pkg.licenseFiles, $outDir, $fragment)
