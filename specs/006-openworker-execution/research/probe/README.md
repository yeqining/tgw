# Phase 1 探针复现与证据边界

[历史记录](../2026-12-18-engine-probe.md) · [任务及通过条件](../../tasks.md) · [正式协议](../../contracts/execution.md)

这里保存历史验证程序、脚本和核对方法。参考程序关闭 SDK 沙箱、会自动批准测试动作、直接拼接路径，并在 stdout 输出测试参数。仅允许用已审阅的固定假上游脚本、临时空目录、合成输入和一次性测试凭据。禁止连接真实上游、装入发行包、使用真实项目或执行 `.research-scratch` 下的文件。历史结果不能证明正式授权、隔离和恢复成立。

## 1. 还原验证程序

以下是 T501 至 T503 的复现步骤。仅整理规格时无需引入上游或构建 Rust。当前仓库不含 OpenWorker 上游原文。

1. 按[方案第 2 节](../../plan.md)从批准的上游固定提交准备原始快照，记录来源、SHA、根许可和文件摘要。复现用另一份可写副本，根下保留 `harness/` 及相对引用。上游原始完整工作区使用自带锁文件。历史探针曾裁为 10 个成员，若复核裁剪结果，按[实测第 2 节](../2026-12-18-engine-probe.md)另做裁剪，核对共同包版本、来源和校验和，不能把全量与裁剪构建数字混记。
2. 在副本根创建与 `harness/` 同级的 `loop/`、`bridge/`。把下面对应的历史入口、清单、锁文件分别恢复到每个目录的 `src/main.rs`、`Cargo.toml`、`Cargo.lock`。文本为 LF，SHA-256 记录于下表。改动源码只在独立副本进行并保留补丁。还原后核对摘要；**只拷贝，不要用 `git apply` 之外的 `git` 命令碰这些文件**——在 `core.autocrlf=true` 的机器上，`git apply` 对仓库之外的裸文件会写出 CRLF（2026-12-20 实测：LF 的 271 字节文件应用补丁后变成 475 字节、全 CRLF）。
3. 在副本根按顺序对[单次尝试补丁](patches/0001-tgw-single-attempt.patch)执行 `git apply --check -p1` 与 `git apply -p1`，路径参数用该补丁的绝对路径。开关默认关闭。核对完成前不得构建。原版对照使用补丁已应用但特性关闭的桥接，实验组显式打开。不要在 TGW 根对该补丁执行 apply。
4. 对[loop 的 release profile 补丁](patches/0002-loop-release-profile.patch)做同样的 `--check` 与 apply。归档的 [loop 清单](reference/loop/Cargo.toml.txt)缺 `[profile.release]`，而 `loop` 是独立 workspace、不继承上游 profile，照原样构建出来的是无 LTO、无 strip 的默认 release（2026-12-20 实测 48,861,696 字节、符号表 77,752 条；加了 profile 后见下表）。`ow-loop` 不注册应用工具，引擎启动时不整读宿主，所以这不影响启动耗时，只影响体积与「release 加 strip」的一致性。归档原件保持不动，摘要表不变；应用后的清单摘要记在 [T501 的完成记录](../../tasks.md)里。应用后若文件是 CRLF，说明上一步的 autocrlf 坑又踩到了，重来。
5. 加载本机工具链，确认当前路径为刚准备的副本根。每条命令检查退出码和新产物，失败停止依赖步骤。以下示例针对 Windows GNU，若自定义了 Cargo target 目录，按 cargo 输出定位产物。

```powershell
cargo build --manifest-path harness/Cargo.toml --locked --release -j 1 -p openworker-sdk --bin openworker-harness
cargo build --manifest-path loop/Cargo.toml --locked --release -j 1
cargo build --manifest-path bridge/Cargo.toml --locked --release -j 1
# 先保存对照组产物与哈希并完成三种注入，再构建实验组。
cargo build --manifest-path bridge/Cargo.toml --locked --release -j 1 --features tgw-single-attempt
```

| 归档 | SHA-256 |
| --- | --- |
| [loop 入口](reference/loop/main.rs.txt) | `82811913DA74D8D30569DA253464629E21F123A894BEDBEA913A3280E82961F5` |
| [loop 清单](reference/loop/Cargo.toml.txt) | `A8B8F00D5E0D8F27638F4F3F7EFDD2AD1FAF0E22A2C85AFAE4FE01F6F882A502` |
| [loop 锁文件](reference/loop/Cargo.lock.txt) | `DB414C61E90C1D0E086665416C20BEDFDEDEDF930B70069C0E8246F907A51027` |
| [bridge 入口](reference/bridge/main.rs.txt) | `A353D64F20CE09341A153784198AA20153CB43E3ADD755401102158EF956F205` |
| [bridge 清单](reference/bridge/Cargo.toml.txt) | `4527F5EDA1C5BC3AB921C767C7BE0EDDFC08455AF657116163AF56A9EAADB3DB` |
| [bridge 锁文件](reference/bridge/Cargo.lock.txt) | `1CAA2798FE0A51AE82FC2CA0FA44A8F00B7CD4F8DB2CEBA659DDB130315FA37E` |

## 2. 场景与记录

从 TGW 仓库根用 `python -B specs/006-openworker-execution/research/probe/fake/server.py <空闲端口> <脚本路径>` 启动[回环假上游](fake/server.py)。每个场景独立进程和临时目录，只有同一续接场景的前后两段共享。按 [001 看板接口](../../../001-token-gateway/contracts/dashboard-api.md)在独立 TGW 实例配置一个 OpenAI 协议的假上游、`fake-model` 组和只绑定该组的临时对外 Key。TGW 设置独立 `--data-dir`、非 8787 的 `TGW_LISTEN` 和 `TGW_NO_BROWSER=1`。只向探针子进程传递对应临时 Key，原始响应不得写进日志。

- 无工具使用 `ow-loop.exe`，设置 `LOOP_BASE_URL` 为回环服务的 `/v1`、`LOOP_MODEL=fake-model`、`LOOP_STATE` 为独立目录，`LOOP_KEY` 仅由测试进程在内存中提供。核对退出 0、Completed、最终文本及关闭标志。
- 工具场景使用 `ow-bridge.exe`。以 `BRIDGE_` 前缀设置相同四项，再设 `BRIDGE_WORKDIR`、`BRIDGE_MODE`、唯一 `BRIDGE_RUN_ID`。两端口和状态根在同一次恢复前后不变。runner 放在宿主同目录。初始 `a.txt`、`b.txt` 用合成文本，创建前没有 summary.md，覆盖前放入一个已知的旧版本。
- 三种故障用独立假上游直连探针以隔离 SDK 重发数。正式接入后另测网关内切换。假上游一次调用按脚本编号前进。只对合成数据读取 `GET /__calls`，保留调用次数、消息角色、工具结果和运行头是否存在，禁止把原始请求、会话库或未过滤的 stderr 提交到仓库。

| 脚本 | 模式和额外参数 | 目标 |
| --- | --- | --- |
| [loop](fake/script-loop.json) | 无工具 | 文本 ping-42 和 SHUTDOWN_OK |
| [run](fake/script-run.json) | run，经 TGW | 两读、一写、一回读、总结，五次调用。记录中间工具结果。脚本输出固定 3/3，只检查链路。 |
| [429](fake/script-429.json)、[503](fake/script-503.json)、[断流](fake/script-abort.json) | run，分别关闭和打开补丁特性 | 比较同体重复数、model_retrying 和最终状态。开启后每组实际请求 1 次。 |
| [预算](fake/script-budget.json) | run，`BRIDGE_MAX_CALLS=1` | 工作请求一次，原生收尾请求一次，受限工具未执行。 |
| [覆盖](fake/script-overwrite.json) | crash，`BRIDGE_CRASH_TOOL=app__overwrite`，再用新运行号 resume | 首段 exit 23、旧文件不变，后段同一 turn、仅一次覆盖。保持假上游不重启。单独恢复假上游才用[后半段](fake/script-overwrite-resume.json)。 |
| [取消](fake/script-cancel.json)、[拒绝](fake/script-deny.json)、[提问](fake/script-question.json) | cancel、deny、question | 分别验证取消后待办消失、被拒调用执行 0 次、选择原选项后继续。 |

历史桥接程序忽略 ToolContext，不能直接证明执行前关联。T503 在可写副本以独立补丁接入[双向关联](../../contracts/execution.md)，刻意推迟事件消费、复用不同 turn 的 callId，校验缺映射时零写入，保存脱敏后的动作键和决定次数。正式桥接另行实现。

## 3. 本地核对

使用仓库根为当前目录。`TGW_PROBE_ROOT` 指向独立的运行输出根，控制通道按 `out/bridge-<标签>.stdout.ndjson` 保存，调用记录为 `out/bridge-<标签>.calls.json`，默认状态与工作目录为 `state-<标签>`、`workdir-<标签>`。同一组两段续接使用 tgwres-A/B 的控制输出和 tgwres 的合并调用记录。

```powershell
python -B -m unittest discover -s specs/006-openworker-execution/research/probe -p 'test_*.py'
python -B specs/006-openworker-execution/research/probe/check-secrets.py tgw-tgw2 tgwres-A tgwres-B
python -B specs/006-openworker-execution/research/probe/evidence.py tgw-tgw2
```

[检查器](check-secrets.py)不传标签时按源码列出的 17 个历史输出核对。它只检查 stdout 的基本 JSON 帧、已知疑似凭据和嵌套原始报文字段，不能验证协议时序、推理正文语义或其他存储。[汇总器](evidence.py)只读本地证据，支持在标签后传入实际状态和工作目录，输出计数与文件摘要，不给出验收结论。缺项或退出非零时记录缺口。完整 SC-508 仍须用受管进程做跨通道合成标记验证。
