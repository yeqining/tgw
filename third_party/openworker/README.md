# OpenWorker 上游副本

TGW v0.4 的受管执行引擎来自 [OpenWorker](https://github.com/andrewyng/openworker) 的 `harness/`。
本页说明目录结构、来源、补丁顺序、构建与许可。规则见 [specs/006-openworker-execution/plan.md 第 2 节](../../specs/006-openworker-execution/plan.md)。

## 目录

| 路径 | 内容 | 入库 |
| --- | --- | --- |
| `LICENSE` | 上游仓库根的许可（MIT，Copyright (c) 2024 Andrew Ng） | 是 |
| `manifest.json` | 来源清单：URL、固定提交、许可、补丁顺序、1123 个文件的 SHA-256，以及打补丁后受影响的那六个文件的摘要 | 是 |
| `upstream/harness/` | 上游原文，与固定提交逐字节相同（LF） | 是 |
| `patches/` | 对原文的补丁，按文件名顺序应用 | 是 |
| `licenses-supplement/` | 11 个发布包里没有附许可文件的依赖的许可全文，来源见其中的 [SOURCES.md](licenses-supplement/SOURCES.md) | 是 |
| `build/` | 「原文 + 补丁」的合成副本 `harness/` 与构建中间文件 | 否（`.gitignore` 的 `build/`） |
| `dist/` | 构建产物：宿主、runner 与发行清单 | 否（`.gitignore` 的 `dist/`） |

## 来源

- 仓库：`https://github.com/andrewyng/openworker`
- 固定提交：`5cc16c23c8dd9f196f26d341b825fac956fc9e7a`
- 导入范围：提交里的整个 `harness/`（1123 个文件），未裁剪
- 原文是提交里的原始字节：`git -c core.autocrlf=false archive <提交> harness`，逐文件与 `git ls-tree` 的 blob 相同。
  **不要用带 `core.autocrlf=true` 的检出导出**——那会把 1116 个文本文件换成 CRLF，`include_str!` 嵌进二进制的资源
  （`schema.sql`、`compaction.json` 等）随之改变，产物哈希就不再是仓库能复现的值（2026-12-21 犯过这个错，已改正）。
- 许可：MIT；`harness/` 下另有 12 个许可文件（各 crate 的 `LICENSE`，内容与根许可相同）和示例素材的许可，随原文一起保留
- `manifest.json` 的 `files` 逐文件记 SHA-256（按 LF 原文），`treeDigest` 是这些行的 SHA-256：`<摘要> *<相对路径>`，
  按路径排序、每行以 LF 结尾。`scripts/openworker-build.ps1` 在合成前逐个核对，多一个文件或少一个文件都拒绝构建

## 补丁

| 补丁 | 作用 |
| --- | --- |
| `patches/0001-tgw-single-attempt.patch` | 新增 TGW 构建专用特性 `tgw-single-attempt`：同一次模型生成只尝试 1 次（上游默认 3 次，压缩摘要 2 次）。引擎不得另行重试同一次请求（FR-504、SC-502）。默认关闭，保留上游默认模式的测试 |
| `patches/0002-tgw-request-gate.patch` | 新增 TGW 构建专用特性 `tgw-request-gate`（隐含前一个）：引擎在每一次模型请求发出之前先经过发送前闸门——`Model::request` 的开头，取 key 与发请求之前。宿主注册的询问器被拒时，闸门把该会话的回合预算置为耗尽（`stop_reason = "tgw_budget"`），回合沿引擎自己的预算耗尽逻辑收尾，不是失败（FR-518、FR-504；[契约第 9 节](../../specs/006-openworker-execution/contracts/execution.md)）。默认关闭，原版行为不变。补丁里带两个测试（`runtime_tgw_gate_tests.rs`），只在打开这个特性的测试构建里编译 |
| `patches/0003-tgw-tool-start-id.patch` | SDK 的 `RunEvent::ToolStarted` 带上批准这次调用的 SDK 交互号（`interaction_id`）和日志里记下的参数（`journal_arguments`）。上游的类型化事件不带交互号，宿主无法把应用工具回调关联到它已交付的决定；T503 的关联门（[契约第 10.2 节](../../specs/006-openworker-execution/contracts/execution.md)）需要它。只加两个字段，不改任何已有行为 |

补丁顺序由 `manifest.json` 的 `patches` 数组固定，每个补丁记 SHA-256。`afterPatch` 记下**全部补丁打完之后**受影响的六个文件的摘要
（`runtime/Cargo.toml`、`harness-sdk/Cargo.toml`、`runtime/src/runtime.rs`、`runtime/src/model.rs`、`runtime/src/runtime_tgw_gate_tests.rs`、`harness-sdk/src/agents/session.rs`），
合成后逐个核对。三个补丁按顺序应用：0002 改的 `runtime/Cargo.toml`、`harness-sdk/Cargo.toml`、`runtime/src/runtime.rs` 是打过 0001 之后的版本，
所以它不能单独应用到原文上；0003 改的 `harness-sdk/src/agents/session.rs` 前两个补丁都不碰。

注意 `git apply` 在 `core.autocrlf=true` 的机器上会把打补丁的文件写成 CRLF（仓库内的工作区文件也一样）。
合成脚本把这些文件转回 LF 再核对摘要。

## 构建

```powershell
pwsh -NoProfile -File scripts/openworker-build.ps1             # 核对清单 → 合成 → 构建 runner 与宿主 → 生成发行清单
pwsh -NoProfile -File scripts/openworker-build.ps1 -VerifyOnly # 只核对上游副本与清单
```

构建命令是 `cargo build --locked --release -j 1`，宿主打开 `tgw-single-attempt` 与 `tgw-request-gate`。两个可执行文件放在 `dist/`，
`dist/openworker-manifest.json` 记录它们的 SHA-256、协议版本与引擎版本。产物大小、哈希与用时记在
[tasks.md 的 T505a 记录](../../specs/006-openworker-execution/tasks.md)里。

## 依赖与许可

宿主与 runner 是两个独立的 cargo workspace，各有各的锁文件，依赖版本不完全相同（`tools/openworker-bridge/Cargo.lock`
是宿主工程的锁文件，`upstream/harness/Cargo.lock` 是 runner 的）。两者的 `target` 目录必须分开。

`pwsh -NoProfile -File scripts/openworker-licenses.ps1` 按两棵依赖树（`cargo tree --locked --target x86_64-pc-windows-gnu`）
列出真正链接进两个可执行文件的依赖，把许可全文写进 `licenses/openworker/`，并生成 `build/notices-fragment.md`
供并入 [THIRD_PARTY_NOTICES.md](../../THIRD_PARTY_NOTICES.md)。

## 禁止事项

- **不要修改 `upstream/` 下的任何文件。** 改动一律写成 `patches/` 下的补丁，并在 `manifest.json` 里登记。
- 不要在仓库里构建。构建用 `scripts/openworker-build.ps1`，它在 `build/` 下合成副本后构建。
- 不要让构建依赖 `.research-scratch/`（调研用的只读副本）。
- 升级上游提交时：重新导出原文、重新生成 `manifest.json`、重放补丁、跑协议兼容与故障用例，运行许可脚本并更新
  [THIRD_PARTY_NOTICES.md](../../THIRD_PARTY_NOTICES.md) 与 `licenses/openworker/`。
