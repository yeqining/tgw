# v0.5 验证指引

**状态**　0.5.0 发行候选版，2026-12-27，尚未正式验收　｜　[规格](spec.md) · [计划](plan.md) · [验收矩阵](checklists/requirements.md)

本页是仓库内的验证入口；各任务做到哪、已有证据与缺口见 [tasks.md](tasks.md) 与[验收矩阵](checklists/requirements.md)。测试一律使用临时数据目录、临时端口（`TGW_LISTEN`）、回环假上游与合成凭据，不消耗真实额度、不触碰正在使用的数据目录。本机路径与临时脚本不入库，见 `.local/`。

## 准备

1. 工具：Go 1.26.11+、Node 22.12+、Python 3.12（构建期需要，含 PyInstaller）。先 `source .local/env.sh`（或 `.local\env.ps1`）设置 `TEMP`/`TMP` 为完整路径（不要用 8.3 短路径；`cmd/tgw` 的 `TestDesktopSettings` 在短路径下会因路径解析失败），并设置 `TGW_E2E_CHANNEL`（如 `msedge`）供浏览器测试使用。
2. 上游快照、补丁与构建：
   ```sh
   python -I scripts/workbench-manifest.py verify          # 1348 个上游文件与 manifest 摘要一致
   python -I scripts/workbench-manifest.py synthesize --full  # 从原文重放 16 条补丁并核对 afterPatch
   pwsh -NoProfile -File scripts/workbench-build.ps1 -CheckManifest   # 几秒，复核清单与补丁
   pwsh -NoProfile -File scripts/workbench-build.ps1       # 合成 → 界面 Vite → 侧车 PyInstaller onedir → 写清单
   scripts/build.ps1                                       # 构建 tgw.exe（嵌入看板与工作台界面）
   ```
   - 默认 `-Output` 是仓库 `dist/workbench/`（`openworker-server.exe`、`_internal/`、`manifest.json`）；界面输出 `internal/workbench/ui/dist/` 供 `go:embed`。`-Work <目录>` 指定 venv 与 PyInstaller 中间文件（默认 `%TEMP%\tgw-workbench`）；装依赖需要网络时可设 `TGW_BUILD_PROXY`；`-Offline` 只用本机缓存。
   - 独立目录布局把 `workbench/` 放在 `tgw.exe` 旁；Electron 便携版由 `npm --prefix desktop-starters run prepare:desktop` 中的 `desktop-starters/scripts/prepare.mjs` 与 `desktop-starters/scripts/workbench-package.mjs` 复制并核对到 `resources/gateway/workbench`，许可随包到 `licenses/workbench`（`desktop-starters/electron-builder.json`）。独立 ZIP 由 `scripts/package.ps1` 生成，打包前逐项核对清单、内嵌资源与许可。
   - 核对产物摘要：`node --test desktop-starters/tests/workbench-package.test.mjs` 与 `dist/workbench/manifest.json`。
3. 测试与审计入口（在仓库根目录）：
   ```sh
   pwsh -NoProfile -File scripts/workbench-tests.ps1                 # 侧车 pytest 13 文件、界面 Vitest、Playwright 子集
   pwsh -NoProfile -File scripts/workbench-tests.ps1 -SkipPlaywright # 跳过浏览器子集
   pwsh -NoProfile -File scripts/workbench-audit.ps1 -SourceSidecar -Python <侧车 venv 的 python>
   pwsh -NoProfile -File scripts/workbench-audit.ps1 -SidecarExe dist/workbench/openworker-server.exe
   go test ./internal/admin ./internal/workbench ./internal/acceptance ./internal/store ./internal/cli ./internal/gateway
   go test ./tests/drill -run '^TestV5Drill' -count=1
   scripts/check.ps1                                                  # Go + 看板；工作台清单与测试子集随 check.ps1 执行
   scripts/check.ps1 -WithDrill
   npm --prefix web run test:e2e                                      # 需先 scripts/build.ps1
   ```
   `scripts/workbench-tests.ps1` 的侧车 pytest 优先用 `%TEMP%\tgw-workbench\venv` 与 `testenv` 里的 pytest（由 `scripts/workbench-build.ps1` 生成），可用 `-Python`、`-Work`、`-SkipSidecar`、`-SkipGui`、`-SkipPlaywright` 调整；界面 Playwright 用 `TGW_E2E_CHANNEL` 指定的系统浏览器。`scripts/check.ps1 -Changed` 只跑改动包与看板，`-Short` 跳过真实时钟用例与工作台 Playwright，`-DrillOnly -Run '^TestV5Drill'` 只跑匹配演练。
4. 启动（临时工作区）：
   ```sh
   TGW_LISTEN=127.0.0.1:18787 TGW_DATA_DIR=D:/tmp/tgw-v05/isolated-data D:/tmp/tgw-v05/tgw.exe
   ```
   普通服务使用 `TGW_DATA_DIR`。桌面壳另设 `TGW_DESKTOP_HOME` 和 `TGW_DESKTOP_PORT`。各场景核对数据根在独立测试目录后再继续。浏览器打开看板，确认导航出现「任务工作台」，未启用时进入显示启用页而不是报错。

## 复核发行候选版

在仓库根目录用 PowerShell 执行。先完成工具准备与依赖安装。已有构建缓存可在工作台构建时加 `-Offline`。每次验证都创建空数据根，以临时端口连接合成上游。不要指向使用中的工作区。输出目录不应被运行中的进程占用。

```powershell
python -I scripts/workbench-release.py --check-source
./scripts/workbench-build.ps1 -Output (Join-Path $PWD 'dist/v0.5/workbench')
./scripts/build.ps1 -Output dist/v0.5/tgw.exe
./scripts/package.ps1 -BinDir dist/v0.5 -OutDir dist
$env:TGW_BIN = (Resolve-Path 'dist/v0.5/tgw.exe').Path
node desktop-starters/tests/workbench.mjs --all
node desktop-starters/tests/workbench.mjs --measure
node desktop-starters/tests/workbench.mjs --browser --switch
```

`--all` 验证即时与定时任务、CLI、规范、批次和三种验收。用 `--projects` 或 `--presets` 可单独定位项目与预设问题。测量时独占机器。浏览器运行需要 `web` 的 Playwright 依赖和 `TGW_E2E_CHANNEL` 指定的浏览器。分别执行各条命令，逐条检查退出码和 SC 输出。

验证中断时只允许使用本机刚构建的可执行文件。`--interrupt` 在 Windows 的 PowerShell 7 下先验证本次脚本、网关与侧车的父子进程关系及可执行文件路径，然后只中断这个临时侧车。`--questions` 分别向即时任务和定时任务发送合成的提问请求，核对收件箱答复与拒绝。

```powershell
node desktop-starters/tests/workbench.mjs --interrupt
node desktop-starters/tests/workbench.mjs --questions
```

桌面版按 [desktop-starters 说明](../../desktop-starters/README.md) 构建。指定 `TGW_WORKBENCH_DIST` 为上述工作台目录。以下示例以本次独立输出目录为准，若使用默认目录，请相应调整路径。

```powershell
$dir = (Resolve-Path 'desktop-starters/dist/v0.5/win-unpacked').Path
$env:TGW_SMOKE_APP = Join-Path $dir 'TGW Desktop.exe'
$env:TGW_BIN = Join-Path $dir 'resources/gateway/tgw.exe'
python -I scripts/workbench-release.py --bin-dir "$dir/resources/gateway" --licenses "$dir/resources/licenses/workbench"
npm --prefix desktop-starters run smoke
node desktop-starters/tests/workbench.mjs --desktop
```

## 阶段一 · 完整引入（SC-701、SC-702 对话部分、SC-703、SC-717）

1. 配好回环假上游、Token 组与模型（沿用既有看板流程、`tools/fakeupstream`）。
2. 启用工作台：调用 `POST /api/workbench/enable`（选择主组并 `confirm:true`）；核对 `GET /api/workbench` 的组件与掩码 Key、`GET /api/workbench/models`；确认侧车只监听回环、浏览器里看不到 `X-OpenWorker-Token`。
3. 打开 `/workbench/`：界面为中文，窗口标题与导航显示 TGW；发一句提问、停止、追问、回看、返回网关。核对调用记录：全部经网关、归属到工作台专属 Key 与组（`X-TGW-Workbench-*`），启用前额外推理为 0。
4. 注入：首个上游不可用（输出前切换）、输出后断流（不重放）、全部不可用。核对 SC-703。
5. 执行 `scripts/workbench-tests.ps1`（侧车 pytest、界面 Vitest、Playwright 子集）与 `scripts/workbench-audit.ps1`（合成凭据标记 0、九项外联默认关闭）；扫描默认配置下除网关外无外部请求；界面中文键集与英文一致（SC-716、SC-717）。
6. 发行候选版在浏览器与桌面均已验证启用、提问、停止、追问、回看和返回。停用后分别调用三协议。仍需在干净且断网的 Windows x64 快照上重做便携交付。

## 阶段二 · 替换任务工作台（SC-704 部分、SC-705）

1. 重复提交同一请求 10 次（工作台、计划立即运行、CLI），每组仅一份结果；测提交 P95 与状态可见延迟。
2. 创建一次性与周期计划（假时钟或短周期）：到期入队、错过 3 次重启只补 1 次、重叠跳过、编辑/暂停/恢复、夏令时、无效时区与过期一次性时间被拒（SC-705）。
3. 到期领取后与写完回执后强停进程，重启核对遗留「运行中」进入待核对、不重复领取（SC-709 部分）。
4. `go test ./internal/cli` 验证命令行参数与退出码。侧车用 `test_due_claim_creates_task_and_advances_in_one_tx` 和 `test_recover_unconfirmed_running_goes_pending_and_is_not_reclaimed` 核对领取事务与恢复。按上面的 `--all` 和 `--measure` 实测到期时间、重复提交和延迟。另验领取后和写完回执后直接中断进程。

## 阶段三 · 迁移差异化能力（SC-706 至 SC-711）

补验 SC-702 的任务、计划、摘要和子 agent 归属，以及 SC-704 的批次和规范请求各重发 10 次。

1. 优先级/并发/互斥/暂停矩阵（SC-706；`TestEvaluateMatrixSC706`、`TestEvaluateOrderAndLimitsSC706`、侧车 `test_tgw_scheduler.py`）；额度让路与恢复（SC-707：两阶段、重启、13 小时、无压力对照、自动重试；`TestEvaluateLowPromotionAndYieldSC706SC707`、`test_tgw_scheduler.py`）。
2. 审批与收件箱：定时运行写既有文件停顿等人工；撤权/过期/目标变化无效（SC-708；`tests/test_tgw_approval.py`）。`test_opposite_windows_child_pending_and_parent_cancel` 覆盖相反决定、子请求与父任务取消。真实双窗口仍需核对待办同步。
3. 预算与时限：恰好用完可交付、越界停在待核对、追加整份只加一次、重复追加无效（SC-709；`test_tgw_budget.py`、`test_tgw_scheduler.py`）。
4. 项目与验收：规范生成/修订/确认/拆分、四任务依赖场景、三种验收与返工、仅重检不启动模型（SC-710、SC-711；`internal/admin` 的 `TestWorkbenchSpecGenerateReviseConfirm`、`TestWorkbenchDraftsDispatch`，侧车 `test_tgw_draft_dispatch.py`、`test_tgw_result_truth.py`；TGW `internal/workbench` 的 `TestEvidenceCheck`、`TestEvidenceProject`）。
5. `--all` 经过真实网关、冻结侧车与临时项目。三份规范文件由夹具提供，未覆盖模型实际写入。对 SC-706 至 SC-709 另需真实父子调用、双窗口与中途强停记录，见[验收矩阵](checklists/requirements.md)。

## 阶段四 · 退役旧任务系统（SC-712 至 SC-716）

1. 核对旧组件零残留：
   ```sh
   git ls-files | grep -E 'internal/(scheduler|agent|workerproto|workertools)/|tools/openworker-bridge|tools/fakeagent|third_party/openworker/(dist|build)|scripts/openworker-build' | wc -l   # 期望 0
   git ls-files | grep -Ei 'web/src/(pages/(Tasks|Agents)|components/(Execution|Task))' | wc -l   # 期望 0
   ```
   停止工作台后三协议仍可用，新任务受理被拒；重新启用后 v0.5 任务可查、未重复执行；核对网关库没有任务镜像、旧任务表未变（SC-714）。
2. 用合成旧工作区保留配套加密材料、上游、组、已有 Key、未结束窗口、历史调用与不同状态的旧任务。先比对配置、计数与日志，再用原 Key 调用并验证已耗尽 Key 仍受限。工作台首次为空，旧编号和链接无法操作新任务。提交一项后经 CLI、UI 和重启核对一致（SC-712）。自动检查：`go test ./tests/drill -run '^TestV5Drill' -count=1`（5 项：入口停用、升级对等、旧编号 CLI、假侧车启用/停用/重启留存、升级只保留网关数据）。
3. 在断网的干净 Windows x64 上将单个 EXE 放到含中文和空格的目录，指定临时工作区和端口，使用回环假上游完成一次交付。另验组件损坏、端口冲突、重复启动、执行中断、退出重开与停用恢复。开发机最小 PATH 复测只覆盖其中一部分。
4. 补丁重放与许可：重复「准备」第 2 步的 `verify`、`synthesize --full`、`-CheckManifest`，并核对 `third_party/openworker/app/licenses/`（Python 82、NPM 355、OpenWorker MIT）与根目录 `THIRD_PARTY_NOTICES.md` 的 v0.5 小节；模拟上游新提交验证冲突时停止升级（SC-715）。
5. 外联与凭据审计：`scripts/workbench-audit.ps1 -SourceSidecar` 与 `-SidecarExe dist/workbench/openworker-server.exe`，核对九项外联默认全关、开关拦截与三个合成标记 0 命中；默认配置全流程整机出站与逐项开启只发起该项待补测（SC-716）。
6. 最后运行 `scripts/check.ps1 -WithDrill`、全量看板 e2e 和 `git diff --check`。若集中检查在演练前失败，串行复现并修复失败项后，以 `scripts/check.ps1 -DrillOnly` 补跑独占演练。
