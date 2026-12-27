# 008 阶段四（T740）：v0.4 受管 OpenWorker Rust 引擎（宿主、runner、Rust 桥接、上游 harness 快照与补丁）
# 已退役并从仓库删除；原本的 Windows amd64 发行脚本只服务于那套引擎与许可清单，因此一并移除。
#
# v0.5 的 OpenWorker 任务工作台由 Python 侧车与上游界面构成，构建与清单核对见 scripts/workbench-build.ps1；
# 工作台发行包（侧车 onedir、界面静态资源与许可）的打包脚本待按 specs/008-openworker-workbench 补齐。
param(
    [string]$OutDir = ''
)
$ErrorActionPreference = 'Stop'
throw 'scripts/package.ps1 是已退役的 v0.4 受管引擎发行脚本；v0.5 请使用 scripts/workbench-build.ps1，发行打包脚本待补充。'
