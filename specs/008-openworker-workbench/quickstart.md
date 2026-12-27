# v0.5 验证指引

**状态**　实施中，2026-12-27 按实际脚本与已跑命令修订；尚未验收　｜　[规格](spec.md) · [计划](plan.md) · [验收矩阵](checklists/requirements.md)

本页是仓库内的验证入口；各任务做到哪、已有证据与缺口见 [tasks.md](tasks.md) 与[验收矩阵](checklists/requirements.md)。测试一律使用临时数据目录、临时端口（`TGW_LISTEN`）、回环假上游与合成凭据，不消耗真实额度、不触碰正在使用的数据目录。本机路径与临时脚本不入库，见 `.local/`。

## 准备

1. 工具：Go 1.26.11+、Node 22.12+、Python 3.12（构建期需要，含 PyInstaller）。先 `source .local/env.sh`（或 `.local\env.ps1`）设置 `TEMP`/`TMP` 为完整路径（不要用 8.3 短路径；`cmd/tgw` 的 `TestDesktopSettings` 在短路径下会因路径解析失败），并设置 `TGW_E2E_CHANNEL`（如 `msedge`）供浏览器测试使用。
2. 上游快照、补丁与构建：
   ```sh
   python -I scripts/workbench-manifest.py verify          # 1348 个上游文件与 manifest 摘要一致
   python -I scripts/workbench-manifest.py synthesize --full  # 从原文重放 12 条补丁并核对 afterPatch
   pwsh -NoProfile -File scripts/workbench-build.ps1 -CheckManifest   # 几秒，复核清单与补丁
   pwsh -NoProfile -File scripts/workbench-build.ps1       # 合成 → 界面 Vite → 侧车 PyInstaller onedir → 写清单
   scripts/build.ps1                                       # 构建 tgw.exe（嵌入看板与工作台界面）
   ```
   - 默认 `-Output` 是仓库 `dist/workbench/`（`openworker-server.exe`、`_internal/`、`manifest.json`）；界面输出 `internal/workbench/ui/dist/` 供 `go:embed`。`-Work <目录>` 指定 venv 与 PyInstaller 中间文件（默认 `%TEMP%\tgw-workbench`）；装依赖需要网络时可设 `TGW_BUILD_PROXY`；`-Offline` 只用本机缓存。
   - 独立目录布局把 `workbench/` 放在 `tgw.exe` 旁；Electron 便携版由 `npm --prefix desktop-starters run prepare:desktop` 中的 `prepare.mjs` / `workbench-package.mjs` 复制并核对到 `resources/gateway/workbench`，许可随包到 `licenses/workbench`（`desktop-starters/electron-builder.json`）。旧 `scripts/package.ps1` 是已退役的 v0.4 发行脚本，勿用于 v0.5。
   - 核对产物摘要：`node --test desktop-starters/tests/workbench-package.test.mjs` 与 `dist/workbench/manifest.json`。
3. 测试与审计入口（在仓库根目录）：
   ```sh
   pwsh -NoProfile -File scripts/workbench-tests.ps1                 # 侧车 pytest 12 文件、界面 Vitest、Playwright 子集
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

## 阶段一 · 完整引入（SC-701、SC-702 对话部分、SC-703、SC-717）

1. 配好回环假上游、Token 组与模型（沿用既有看板流程、`tools/fakeupstream`）。
2. 启用工作台：调用 `POST /api/workbench/enable`（选择主组并 `confirm:true`）；核对 `GET /api/workbench` 的组件与掩码 Key、`GET /api/workbench/models`；确认侧车只监听回环、浏览器里看不到 `X-OpenWorker-Token`。
3. 打开 `/workbench/`：界面为中文，窗口标题与导航显示 TGW；发一句提问、停止、追问、回看、返回网关。核对调用记录：全部经网关、归属到工作台专属 Key 与组（`X-TGW-Workbench-*`），启用前额外推理为 0。
4. 注入：首个上游不可用（输出前切换）、输出后断流（不重放）、全部不可用。核对 SC-703。
5. 执行 `scripts/workbench-tests.ps1`（侧车 pytest、界面 Vitest、Playwright 子集）与 `scripts/workbench-audit.ps1`（合成凭据标记 0、九项外联默认关闭）；扫描默认配置下除网关外无外部请求；界面中文键集与英文一致（SC-716、SC-717）。
6. 当前状态（2026-12-27）：以上第 1–4 步的真实启用对话、三协议独立调用与离线启动/中文空格路径冒烟尚未收尾（T715、T717、T744 未勾选）；已有证据为侧车 pytest 12 文件 182 通过、1 跳过，界面 Vitest 8 文件 55 项（未含后加的 `tgwExtensions`），以及源码侧车审计通过。

## 阶段二 · 替换任务工作台（SC-704 部分、SC-705）

1. 重复提交同一请求 10 次（工作台、计划立即运行、CLI），每组仅一份结果；测提交 P95 与状态可见延迟。
2. 创建一次性与周期计划（假时钟或短周期）：到期入队、错过 3 次重启只补 1 次、重叠跳过、编辑/暂停/恢复、夏令时、无效时区与过期一次性时间被拒（SC-705）。
3. 到期领取后与写完回执后强停进程，重启核对遗留「运行中」进入待核对、不重复领取（SC-709 部分）。
4. 定向自动检查：`go test ./internal/cli`、侧车 `tests/test_tgw_durable_claim.py`、`tests/test_tgw_manual_run.py`、`tests/test_tgw_scheduler.py`（经 `scripts/workbench-tests.ps1`）；当前这些测试已通过，但第 1–3 步的 10 次重复、P95、状态可见延迟与到期 35 秒未实测（T725 未勾选）。

## 阶段三 · 迁移差异化能力（SC-706 至 SC-711）

补验 SC-702 的任务、计划、摘要和子 agent 归属，以及 SC-704 的批次和规范请求各重发 10 次。

1. 优先级/并发/互斥/暂停矩阵（SC-706；`TestEvaluateMatrixSC706`、`TestEvaluateOrderAndLimitsSC706`、侧车 `test_tgw_scheduler.py`）；额度让路与恢复（SC-707：两阶段、重启、13 小时、无压力对照、自动重试；`TestEvaluateLowPromotionAndYieldSC706SC707`、`test_tgw_scheduler.py`）。
2. 审批与收件箱：定时运行写既有文件停顿等人工；撤权/过期/目标变化无效（SC-708；`test_tgw_approval.py`）。双窗口相反决定冲突与父任务取消尚无对应测试/演练（T729 保留未勾选）。
3. 预算与时限：恰好用完可交付、越界停在待核对、追加整份只加一次、重复追加无效（SC-709；`test_tgw_budget.py`、`test_tgw_scheduler.py`）。
4. 项目与验收：规范生成/修订/确认/拆分、四任务依赖场景、三种验收与返工、仅重检不启动模型（SC-710、SC-711；`internal/admin` 的 `TestWorkbenchSpecGenerateReviseConfirm`、`TestWorkbenchDraftsDispatch`，侧车 `test_tgw_draft_dispatch.py`、`test_tgw_result_truth.py`；TGW `internal/workbench` 的 `TestEvidenceCheck`、`TestEvidenceProject`）。
5. 当前状态（2026-12-27）：第 1–4 步有 Go 定向测试与侧车 pytest 证据；真实进程 + 假上游 + 临时项目的 SC-706 至 SC-711 全链路演练未做（T735、T735a、T736、T737 部分完成/待办）。

## 阶段四 · 退役旧任务系统（SC-712 至 SC-716）

1. 核对旧组件零残留：
   ```sh
   git ls-files | grep -E 'internal/(scheduler|agent|workerproto|workertools)/|tools/openworker-bridge|tools/fakeagent|third_party/openworker/(dist|build)|scripts/openworker-build' | wc -l   # 期望 0
   git ls-files | grep -E 'web/src/(pages/(Tasks|Agents)|components/(Execution|Task))' | wc -l   # 期望 0
   ```
   停止工作台后三协议仍可用，新任务受理被拒；重新启用后 v0.5 任务可查、未重复执行；核对网关库没有任务镜像、旧任务表未变（SC-714）。
2. 用合成旧工作区保留配套加密材料、上游、组、已有 Key、未结束窗口、历史调用与不同状态的旧任务。先比对配置、计数与日志，再用原 Key 调用并验证已耗尽 Key 仍受限。工作台首次为空，旧编号和链接无法操作新任务。提交一项后经 CLI、UI 和重启核对一致（SC-712）。自动检查：`go test ./tests/drill -run '^TestV5Drill' -count=1`（5 项：入口停用、升级对等、旧编号 CLI、假侧车启用/停用/重启留存、升级只保留网关数据）。
3. 干净 Windows x64 离线启动并完成一次交付；中文字符与空格路径、组件损坏、端口冲突、重复启动、退出重开与停用恢复（SC-713）。当前尚未执行（T744 未勾选），需在干净机器或快照上按本节实测并记录证据。
4. 补丁重放与许可：重复「准备」第 2 步的 `verify`、`synthesize --full`、`-CheckManifest`，并核对 `third_party/openworker/app/licenses/`（Python 82、NPM 355、OpenWorker MIT）与根目录 `THIRD_PARTY_NOTICES.md` 的 v0.5 小节；模拟上游新提交验证冲突时停止升级（SC-715）。
5. 外联与凭据审计：`scripts/workbench-audit.ps1 -SourceSidecar` 与 `-SidecarExe dist/workbench/openworker-server.exe`，核对九项外联默认全关、开关拦截与三个合成标记 0 命中；默认配置全流程整机出站与逐项开启只发起该项待补测（SC-716）。
6. 集中验证：`scripts/check.ps1 -WithDrill`、全量看板与工作台 e2e、侧车 pytest、`git diff --check`（T747 未勾选，尚未收尾）。
