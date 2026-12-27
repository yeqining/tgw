# 随包许可（OpenWorker 任务工作台，v0.5）

本目录是 v0.5 工作台随包组件（`openworker-server` 侧车与内嵌的界面资源）的许可清单与补充件。v0.4 引擎的 Rust 依赖许可与 v0.4 说明仍在根目录 [THIRD_PARTY_NOTICES.md](../../../../THIRD_PARTY_NOTICES.md) 的「OpenWorker 执行引擎（v0.4）」小节，不在这里。

## 上游 MIT 原文

上游 [OpenWorker](https://github.com/andrewyng/openworker)（固定提交 `388767af406ce95e714aff6b99e2c2ff0a481066`）采用 MIT 许可，Copyright (c) 2024 Andrew Ng：

- 原始快照原文：[`../upstream/LICENSE`](../upstream/LICENSE)
- 随包副本：[`OpenWorker-MIT.txt`](OpenWorker-MIT.txt)（与原文逐字节相同，SHA-256 `b874c49d0408b72b87638e9cab1349c12d9525e924d2e625525095430b88f449`）

分发时两份都随工作台目录提供；窗口标题、导航与关于对话框显示 TGW（SC-717），上游版权与 MIT 声明保留在本清单与副本里。

## Python 依赖（侧车）

- 清单：[`python.md`](python.md)，82 个包，与 [`../requirements-lock.txt`](../requirements-lock.txt) 的 82 行锁定条目一一对应。
- 每个包自带的 LICENSE / COPYING / NOTICE 全文复制在 [`python/<包名>@<版本>/`](python/)（82 个目录）；个别包未随二进制分发附全文，目录为空，以清单里的元数据声明为准。
- 来源：上游 [`pyproject.toml`](../upstream/pyproject.toml) 与 `requirements-lock.txt` 锁定后安装的 venv，由 [`scripts/workbench-licenses.py`](../../../../scripts/workbench-licenses.py) 生成；只读本地文件，不联网。

## NPM 依赖（界面，构建期与随包产物）

- 清单：[`npm.md`](npm.md)，355 个包（直接与传递依赖；上游 `surfaces/gui/package-lock.json` 的 packages 表含根条目与链接条目共 430 项）。
- 每个包自带的 license / LICENSE / NOTICE 文件复制在 [`npm/<包名>@<版本>/`](npm/)（355 个目录）。
- 来源：上游 [`surfaces/gui/package.json`](../upstream/surfaces/gui/package.json) 与 [`package-lock.json`](../upstream/surfaces/gui/package-lock.json)，从锁定的 `node_modules` 生成；界面资源经 Vite 构建后嵌入 `tgw.exe`。

## 依赖许可声明与取舍

- 两份清单由同一个脚本生成，本目录里的文本文件均为 LF 行尾，没有 CRLF。
- PDF 附件：沿用上游在 `pyproject.toml` 里已做的取舍——使用 BSD 许可的 pdfium（`pypdfium2`，元数据声明 BSD-3-Clause、Apache-2.0、dependency licenses；该包所在 venv 未附带全文文件，以 `python.md` 的声明为准），不使用 AGPL 许可的 PyMuPDF。
- 需求与验收记录见 [`specs/008-openworker-workbench/plan.md`](../../../../specs/008-openworker-workbench/plan.md) 与 [`tasks.md`](../../../../specs/008-openworker-workbench/tasks.md)（T745、FR-722、SC-715；SC-717 的许可声明位置）。
