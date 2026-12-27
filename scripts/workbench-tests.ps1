# v0.5：工作台的上游/补丁测试子集（specs/008-openworker-workbench T715）。
# 在 scripts\workbench-build.ps1 合成好的 third_party\openworker\app\build\src 上运行：
#   - 侧车 pytest：全部 tests\test_tgw_*.py、子进程环境隔离与自动化核心用例
#   - 工作台界面 Vitest：品牌外壳新增用例 + 上游关键组件/接口/i18n 用例
#   - 工作台界面 Playwright：tgw-shell 与上游 8 个冒烟用例（用 TGW_E2E_CHANNEL 指定的系统浏览器）
#   pwsh -NoProfile -File scripts\workbench-tests.ps1 [-SkipSidecar] [-SkipGui] [-SkipPlaywright] [-Work <目录>]
param(
  [switch]$SkipSidecar,
  [switch]$SkipGui,
  [switch]$SkipPlaywright,
  [string]$Work = (Join-Path $env:TEMP 'tgw-workbench'),
  [string]$Python = ''
)
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$env:PYTHONIOENCODING = 'utf-8'
$root = Split-Path -Parent $PSScriptRoot
$src = Join-Path $root 'third_party\openworker\app\build\src'
$gui = Join-Path $src 'surfaces\gui'
if (-not (Test-Path -LiteralPath $src)) { throw "找不到合成副本 $src：先运行 scripts/workbench-build.ps1 或 python -I scripts/workbench-manifest.py synthesize" }
$script:failed = $false
function Run-Step([string]$name, [scriptblock]$body) {
  Write-Host "==> $name"
  $sw = [Diagnostics.Stopwatch]::StartNew()
  & $body
  $sw.Stop()
  if ($LASTEXITCODE -ne 0) { $script:failed = $true; Write-Host ("    失败（{0:N1} 秒）" -f $sw.Elapsed.TotalSeconds) }
  else { Write-Host ("    通过（{0:N1} 秒）" -f $sw.Elapsed.TotalSeconds) }
}

if (-not $SkipSidecar) {
  if (-not $Python) {
    $venvPy = Join-Path $Work 'venv\Scripts\python.exe'
    if (Test-Path -LiteralPath $venvPy) { $Python = $venvPy } else { $Python = 'python' }
  }
  # 侧车 venv 只装运行依赖；pytest 等测试依赖在 <Work>\testenv（scripts/workbench-build.ps1 建），
  # 通过 PYTHONPATH 叠加，不混进随包环境。
  $testEnv = Join-Path $Work 'testenv\Lib\site-packages'
  if (Test-Path -LiteralPath $testEnv) {
    $env:PYTHONPATH = if ($env:PYTHONPATH) { $testEnv + ';' + $env:PYTHONPATH } else { $testEnv }
  }
  $hasPytest = $false
  & $Python -c 'import pytest' 2>$null
  if ($LASTEXITCODE -eq 0) { $hasPytest = $true }
  if (-not $hasPytest) {
    Write-Host "==> 跳过工作台侧车测试（$Python 没有 pytest；先运行 scripts/workbench-build.ps1 建好 $Work\venv）"
  } else {
    $files = @(Get-ChildItem -LiteralPath (Join-Path $src 'tests') -Filter 'test_tgw_*.py' -ErrorAction SilentlyContinue | ForEach-Object { 'tests/' + $_.Name })
    foreach ($name in 'test_shell_env_isolation.py', 'test_automation.py', 'test_automation_create.py') {
      if (Test-Path -LiteralPath (Join-Path $src ('tests\' + $name))) { $files += ('tests/' + $name) }
    }
    if ($files.Count -eq 0) { Write-Host '==> 跳过工作台侧车测试（没有匹配的 pytest 文件）' }
    else {
      Push-Location $src
      try {
        Run-Step ('工作台侧车 pytest（' + $files.Count + ' 个文件）') {
          . (Join-Path $PSScriptRoot 'workbench-test-env.ps1')
          Invoke-WorkbenchPytest $Python $files
        }
      } finally { Pop-Location }
    }
  }
}

if (-not $SkipGui) {
  if (-not (Test-Path -LiteralPath (Join-Path $gui 'node_modules\vitest\vitest.mjs'))) {
    Write-Host '==> 跳过工作台界面测试（合成副本没有 node_modules；先运行 scripts/workbench-build.ps1）'
  } else {
    $vitestFiles = @('src/tgwShell.test.tsx', 'src/tgwProjectStart.test.tsx')
    foreach ($rel in 'src/api.auth.test.ts', 'src/i18n.test.ts', 'src/components/Composer.model.test.tsx',
      'src/components/Composer.draft.test.tsx', 'src/components/Sidebar.test.tsx',
      'src/components/SettingsView.worktrees.test.tsx', 'src/components/SettingsView.sandbox.test.tsx', 'src/locales.test.ts',
      'src/tgwExtensions.test.tsx') {
      if (Test-Path -LiteralPath (Join-Path $gui ($rel -replace '/', '\'))) { $vitestFiles += $rel }
    }
    Push-Location $gui
    try {
      Run-Step ('工作台界面 Vitest（' + $vitestFiles.Count + ' 个文件）') {
        & node 'node_modules\vitest\vitest.mjs' run --testTimeout=20000 @vitestFiles
      }
      if (-not $SkipPlaywright) {
        $e2eFiles = @()
        foreach ($rel in 'e2e/tgw-shell.spec.ts', 'e2e/boot.spec.ts', 'e2e/chat.spec.ts', 'e2e/composer.spec.ts',
          'e2e/smoke.spec.ts', 'e2e/skills-settings.spec.ts', 'e2e/toolreq.spec.ts', 'e2e/settings-routes.spec.ts',
          'e2e/nav-collapse.spec.ts') {
          if (Test-Path -LiteralPath (Join-Path $gui ($rel -replace '/', '\'))) { $e2eFiles += $rel }
        }
        if ($e2eFiles.Count -eq 0) { Write-Host '==> 跳过工作台界面 Playwright（没有匹配的用例）' }
        else {
          # 上游配置用 Playwright 自带 chromium（本机未下载）；按 TGW_E2E_CHANNEL（如 msedge）生成临时配置。
          $cfg = Join-Path $gui ('tgw-pw-' + $PID + '.cjs')
          $configText = @'
const { defineConfig, devices } = require("@playwright/test");
const channel = process.env.TGW_E2E_CHANNEL || "";
module.exports = defineConfig({
  testDir: "./e2e",
  fullyParallel: true,
  retries: 0,
  reporter: [["list"]],
  use: { baseURL: "http://localhost:5199", trace: "off" },
  projects: [{ name: "tgw", use: { ...devices["Desktop Chrome"], ...(channel ? { channel } : {}) } }],
  webServer: {
    command: "npm run dev -- --port 5199 --strictPort",
    url: "http://localhost:5199",
    reuseExistingServer: true,
    timeout: 120000,
  },
});
'@
          [IO.File]::WriteAllText($cfg, ($configText -replace "`r`n", "`n"), (New-Object Text.UTF8Encoding $false))
          try {
            Run-Step ('工作台界面 Playwright（' + $e2eFiles.Count + ' 个文件，浏览器 ' + $(if ($env:TGW_E2E_CHANNEL) { $env:TGW_E2E_CHANNEL } else { 'chromium' }) + '）') {
              & node 'node_modules\@playwright\test\cli.js' test --config $cfg @e2eFiles
            }
          } finally { Remove-Item -LiteralPath $cfg -Force -ErrorAction SilentlyContinue }
        }
      }
    } finally { Pop-Location }
  }
}

if ($script:failed) { Write-Host '工作台测试子集未通过'; exit 1 }
Write-Host '工作台测试子集通过'
