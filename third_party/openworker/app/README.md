# OpenWorker 桌面应用上游副本（v0.5）

TGW v0.5 的任务工作台来自 [OpenWorker](https://github.com/andrewyng/openworker) 的桌面应用：Python 引擎与服务 `coworker/`、React 界面 `surfaces/gui/`。
引入范围与取舍见 [008 计划](../../../specs/008-openworker-workbench/plan.md)「上游与开源复用决策」，补丁清单见 [contracts/patches.md](../../../specs/008-openworker-workbench/contracts/patches.md)。
上一级目录的 `upstream/harness/` 是 v0.4 受管引擎的快照，与本目录互不依赖，在 008 阶段四退役。

## 目录

| 路径 | 内容 | 入库 |
| --- | --- | --- |
| `upstream/` | 上游原文的最小集，1348 个文件，与固定提交逐字节相同（LF） | 是 |
| `manifest.json` | 来源清单：URL、固定提交、归档摘要、导入范围、许可、补丁顺序与逐文件 SHA-256 | 是 |
| `patches/` | 对原文的补丁，按文件名顺序应用 | 是 |
| `licenses/` | 随包许可的补充件与来源说明；MIT 原文在 `upstream/LICENSE` | 是 |
| `build/` | 「原文 + 补丁」的合成副本与构建中间文件 | 否（`.gitignore` 的 `build/`） |

## 来源

- 仓库：`https://github.com/andrewyng/openworker`，固定提交 `388767af406ce95e714aff6b99e2c2ff0a481066`（2026-12-22 的 main，未发行）。
- 归档 SHA-256：`891102b8113d73be35720ed520073a9ff5180cf5b01775fda9a801afe0dc2c4f`。
- 导入范围：`coworker/`、`surfaces/gui/`、`tests/`、`LICENSE`、`pyproject.toml`、`packaging/openworker-server.spec`、`packaging/server_entry.py`。
  不含 `harness/`、`workerbots/`、`stt/`、`deploy/`、`docs/`。
- 原文是提交里的原始字节：逐文件与 GitHub 目录树（`git/trees`，未截断）的 blob SHA 相同，文本全部为 LF。
- 许可：MIT，版权方 Andrew Ng，原文在 `upstream/LICENSE`。

## 核对与导入

```sh
python -I scripts/workbench-manifest.py verify   # 文件不多不少、摘要一致、文本为 LF、没有未引入的目录、git 会跟踪的文件数相同
python -I scripts/workbench-manifest.py import --archive <归档.tar.gz> --tree <目录树.json> --commit <提交>
```

`manifest.json` 的 `files` 逐文件记 SHA-256，`treeDigest` 是这些行的 SHA-256：`<摘要> *<相对路径>`，按路径排序、每行以 LF 结尾。

## 规则

- **不要改 `upstream/` 里的任何文件。** 要改上游行为，先看能否用配置或环境变量；不能才写补丁到 `patches/`，并登记进 `manifest.json`（AGENTS.md「约定」）。
- **不要在 `upstream/` 里运行 Python、npm 或测试**：会生成 `__pycache__`、`node_modules` 等多余文件，`verify` 随即失败。构建、测试一律在 `build/` 的合成副本上做。
- 更换基线（FR-722）：取新提交的归档与目录树，在新副本上重放补丁并跑完核对后才整体替换；冲突时保留原基线。
