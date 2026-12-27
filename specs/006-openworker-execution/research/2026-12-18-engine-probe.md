# OpenWorker 引擎接入实测 · 2026-12-18

服务于 [006 执行引擎](../spec.md)，是 [T501–T503](../tasks.md) 的实测记录，供 Phase 1 复验作对照。现行通过条件见[任务清单](../tasks.md)，本页历史数字不作正式通过结论。
本页区分了可核对的磁盘产物和只剩工作日志的数值。与工作日志不一致之处单列在[第 9 节](#9-与工作日志不一致之处)。

## 1. 实测范围与身份

| 项 | 值 |
| --- | --- |
| 机器 | Windows Server 2022 Standard 10.0.20348，amd64（8 个逻辑处理器，32 GB 内存） |
| OpenWorker | `andrewyng/openworker@5cc16c23c8dd9f196f26d341b825fac956fc9e7a`（浅克隆，`0.1.0-beta.7`，MIT） |
| Rust | `1.96.0-x86_64-pc-windows-gnu`（`ac68faa20`，2026-05-25），`rustup 1.29.4` |
| 链接器 | MinGW-w64 GCC 8.1.0（`x86_64-posix-seh-rev0`），同时提供 `dlltool` |
| MSVC | 没有安装，也没有 Windows SDK |
| TGW | `tgw.exe` 0.3.0，29,210,624 字节，SHA-256 `36F83CCE97D348D816778625D28D346A33A90BA6F683DC51005AB4F3C5B78F5D`，12-16 17:44 构建。这个哈希与 005 规格「任务配置与输出复测」记录的交付文件相同。它是否已包含当天 17:47、17:48 的最后两个提交，没有另行核实 |
| Python | 3.12.10（假上游与核对脚本） |
| 产物 | `ow-bridge.exe` 33,049,600 字节，SHA-256 `4DBE85CB6810A95C33A6A90ED3864220F90B5816F64443CCF70A45D7C39C97D9`；`openworker-harness.exe` 37,417,984 字节，SHA-256 `2D18CA22EA327B8BE7D06ABB1E2DBADF7CCF105E33B475167CC8C5A451AFCA12` |

原始探针的构建和输出位于 `.research-scratch/ow-probe/`（不入库，可随时删除），运行时没有修改 TGW 产品代码。

保留[单次尝试补丁](probe/patches/0001-tgw-single-attempt.patch)、[假上游](probe/fake/server.py)、11 份脚本、[汇总器](probe/evidence.py)与[检查器](probe/check-secrets.py)。本次整理补充两套探针的入口、清单和锁文件文本，摘要及还原步骤见[复现说明](probe/README.md)。运行输出、状态库与二进制不入库。

两个核对脚本从环境变量 `TGW_PROBE_ROOT` 指向的目录读 `out/` 下的运行输出，不设时取脚本所在目录。历史检查器曾报告 14 组通过，未拒绝空文件、非 JSON 行和深层禁用字段。不能据此推断控制通道或其他存储无泄露。修订后汇总器不输出认证头、报文正文或原始事件，当前版本复核结果见第 11 节。

本页引用的源码行号都指固定提交，链接与[源码核对](../../001-token-gateway/research/openworker-2026-12-18.md)一致。

## 2. 构建事实

**依赖闭包**。`harness/` 从固定提交抽出 10 个 crate（`security-adapters`、`compliance`、`guardrails`、`runtime`、`artifacts`、`telemetry`、`observability`、`tools-sdk`、`harness-sdk`、`store-postgres`），另带 `examples/assistant` 与 `evals-conformance`。workspace members 从 17 个收窄到 10 个，共 435 个文件、7.5 MB。收窄后的 `Cargo.lock` 有 419 个包，上游是 438 个；**共同的 419 个包版本、来源与校验和逐项相同，没有版本漂移**，少的 19 个只是不再需要的包。

**GNU 工具链可用，但上游没有声明支持**。上游 `WINDOWS.md` 只写了 MSVC。实测 GNU 路线能构建并通过下面全部功能验证，有三条限制。

- release 构建必须加 `-j 1`。并行时多个 job 抢同名临时文件，报 `dlltool could not create import library ... Permission denied`。单线程下这个错误仍偶发一次（构建 v2），直接重跑即可。
- 首次全量构建 41 分 54 秒；之后只改桥接程序的重构建 14 到 16 分钟（v4 到 v7）。
- 两个 exe 的导入表只有 Windows 自带的 DLL（`kernel32`、`advapi32`、`bcrypt`、`bcryptprimitives`、`crypt32`、`secur32`、`ws2_32`、`msvcrt`、`ntdll`、`userenv`、`api-ms-win-core-synch-l1-2-0`），**不依赖 MinGW 运行库或 VC 运行库**。这是用 `objdump -p` 读导入表确认的，干净机器上实跑留给 T512。

**构建环境变量**。`harness/rust-toolchain.toml` 写的是 `channel = "1.96.0"`，不带三元组。GNU 工具链所在的机器默认 host 是 `x86_64-pc-windows-msvc`，在该目录下跑任何 rustup 命令都会联网去找 MSVC 变体。所以必须显式指定完整的工具链名，并把链接器目录放到 PATH 最前面：

```text
RUSTUP_HOME、CARGO_HOME             工具链装在哪里
RUSTUP_TOOLCHAIN=1.96.0-x86_64-pc-windows-gnu
PATH 前置链接器目录与 cargo 的 bin 目录
```

这四项由 `.local/rust-env.ps1` / `.local/rust-env.sh` 按环境变量 `TGW_RUST_TOOLCHAIN`、`TGW_RUST_LINKER_DIR` 设置（本机环境，不入库；模板是 `.local.example/`）。实测时这两个脚本还不存在，探针是在 shell 里手工设的。

`CARGO_HOME` 下的 `config.toml` 把 crates 源换成了国内镜像 `sparse+https://rsproxy.cn/index/`，链接器指向 64 位 MinGW-w64 的 `gcc.exe`。同一台机器上另有 32 位版的 MinGW，它的 `dlltool` 会在 `windows-sys` 报 `invalid bfd target`，不能用。实测的机器没装 `rustfmt` 组件，格式检查不可用。

## 3. 必须以 release 构建交付

引擎在两处整读可执行文件并计算 SHA-256：

- [runtime.rs:3543](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/runtime/src/runtime.rs#L3543)：每次续跑整读 runner，核对它没有被替换。
- [runtime.rs:493-495](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/runtime/src/runtime.rs#L493-L495)：带工具注册时，整读宿主程序自己。

调试构建的这两个文件各有 600 MB 以上，体积直接变成启动和每轮续跑的延迟：

| 指标 | 全 debug | runner 为 release | 两个都是 release |
| --- | --- | --- | --- |
| runner 体积 | 661 MB | 37 MB | 37 MB |
| 宿主体积 | 637 MB | 637 MB | 33 MB |
| 创建 agent | 90.9 秒 | 48.8 秒 | 0.53 秒 |
| 每轮续跑 | 46.5 秒 | 2.8 秒 | 0.35 秒 |
| 全流程（4 个审批） | 323 秒 | 63.8 秒 | 2.72 秒 |

前两列来自工作日志的汇总。调试构建的可执行文件已经不在了（`bridge/target/debug` 只剩 305 MB 中间产物，没有 exe），这两列本会话无法复核。第三列中启动阶段与全流程的原始耗时和日志汇总有差别。`out/bridge-run.stderr.log` 记录启动 0.00 秒、创建 agent 完成 0.82 秒、四次续跑各约 0.35 秒、引擎关闭 2.69 秒；`out/bridge-tgw-tgw2.stderr.log` 是 0.79 秒和 2.93 秒。

**对方案的影响**：发行包里两个可执行文件都必须是 `lto = "thin"` 加 `strip = true` 的 release 构建。桥接工程不在上游 workspace 里，不会继承 `[profile.release]`，必须自己写。

## 4. 引擎需要两个可执行文件

早期方案只写了 `tgw-openworker.exe`，现已补齐两个程序。实测只要注册了应用工具，就**必须另有一个 runner 可执行文件**，否则在 [runtime.rs:486](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/runtime/src/runtime.rs#L486) 报 `This profile requires a runner; restart the embedded harness with executable set to the matching openworker-harness helper`。引擎按下面的顺序找它（[desktop.rs:176-200](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/harness-sdk/src/desktop.rs#L176-L200)）：

1. 环境变量 `OPENWORKER_EXECUTABLE`，必须是绝对路径。
2. 宿主程序同目录的 `openworker-harness.exe`。
3. 宿主程序同目录的 `resources\openworker-harness.exe`，再上一级的 `Resources\`。

方案要求「包内固定相对位置加载引擎，不扫描项目目录，不接受自定义命令模板」。第 2 种查找方式满足这个要求，正式接入时不必设置环境变量。

## 5. 单次尝试补丁与故障注入

上游默认对 `RateLimit | Transient | Transport | IncompleteStream` 自动重试，主循环最多 3 次（[runtime.rs:844](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/runtime/src/runtime.rs#L844)），上下文压缩摘要 2 次。这与 FR-504「引擎无权另行重试同一次请求」和 SC-502「额外重发 0 次」冲突。

[补丁](probe/patches/0001-tgw-single-attempt.patch)新增 cargo feature `tgw-single-attempt`，默认关闭，开启后两处上限都是 1。改 3 个文件：`runtime/Cargo.toml`、`harness-sdk/Cargo.toml`、`runtime/src/runtime.rs`。以仓库根为基准 `git apply -p1`，在固定提交的快照上对索引和工作区各做一次 `--check`，都能干净应用。构建产物带这个特性的证据是 `bridge/target/release/.fingerprint` 里 `openworker-runtime` 与 `openworker-sdk` 各有一份 `features=["tgw-single-attempt"]` 的记录。

| 注入 | 构建 | `model_retrying` | 假上游请求数 | 内容相同的重复请求 | attempts 表 | 任务终态 |
| --- | --- | --- | --- | --- | --- | --- |
| 429 | 上游默认 | 1 | 6 | 1 | 5 completed，1 failed | Completed，文件交付 |
| 503 | 上游默认 | 1 | 6 | 1 | 5 completed，1 failed | Completed，文件交付 |
| 流中断 | 上游默认 | 1 | 6 | 1 | 5 completed，1 failed | Completed，文件交付 |
| 429 | 打补丁 | 0 | 1 | 0 | 1 failed | `Failed("failed")` |
| 503 | 打补丁 | 0 | 1 | 0 | 1 failed | `Failed("failed")` |
| 流中断 | 打补丁 | 0 | 1 | 0 | 1 failed | `Failed("failed")` |

状态库：补丁前 `state-429`、`state-503`、`state-abort`，补丁后 `state-p429`、`state-p503`、`state-pabort`。`provider_error` 的分类依次是 `rate_limit`（HTTP 429，`rate_limit_exceeded`）、`transient`（HTTP 503，`server_error`）、`transport`，三者的 `retryable` 都是 true，是补丁让引擎不再据此重发。

打补丁后三组注入都发生在第 1 步，引擎停在第一次失败，脚本里后面的 4 步没有被消费，也没有「换一种方式再试」。**额外重发 0 次成立**。

引擎的 `turn_completed` 事件带着结构化的 `provider_error`：429 是 `{category:"rate_limit", retryable:true, http_status:429, code:"rate_limit_exceeded"}`，503 是 `{category:"transient", retryable:true, http_status:503, code:"server_error"}`，流中断是 `{category:"transport", retryable:true}`。三种情况分类不同，**引擎事件是分得出限流、服务故障和断流的**。

但验证用的桥接程序只把 `RunResult.status` 写进终帧，三次都是 `Failed("failed")`，分类没有带出来。正式协议必须把 `provider_error` 放进终帧，否则 TGW 只能靠网关调用记录来定性。额度判定仍只看网关调用记录，这与[执行契约第 3 节](../contracts/execution.md)的要求一致。

## 6. 主链路、审批关联与交付

链路：`ow-bridge.exe`（内嵌引擎）→ `http://127.0.0.1:<端口>/v1`（TGW 测试实例）→ 假上游。测试实例用独立数据目录、`TGW_LISTEN` 和 `TGW_NO_BROWSER=1` 启动，没有碰 8787 上的使用者实例。

脚本让模型依次请求：读 a.txt、读 b.txt、新建 summary.md、回读 summary.md、输出一句总结。假上游按调用顺序返回，桥接层不硬编码任何结果。

共三次运行走完了这条链路，结果相同，下表以经 TGW 的 `tgw-tgw2` 为准：

| 运行 | 是否经 TGW | 是否打了补丁 | 工具结果 |
| --- | --- | --- | --- |
| `run`（15:38） | 否，直连假上游 | 否 | 4 个全部 `isError=false` |
| `tgw-tgw2`（17:37） | 是 | 是 | 4 个全部 `isError=false` |
| `tgwres` 的两个阶段（18:39） | 是，覆盖已有文件 | 是 | 4 个全部 `isError=false` |

另有一次 `prun`（17:22）也报 `Completed`，但它的两个读文件工具返回了 `isError: true`，因为那次的工作目录里没有放 a.txt、b.txt。写入和回读正常，摘要文件照常生成。见下方「工具失败时引擎仍报 Completed」。

| 核对项 | 结果 | 证据 |
| --- | --- | --- |
| 模型调用次数 | 5 次，messages 数依次为 2、4、6、8、10，工具返回确实喂回了模型 | `out/bridge-tgw-tgw2.calls.json` |
| 每次调用的尝试号 | `model_request` 5 次全是 `attempt=1`，`budget_summary=false` | `state-tgw-tgw2/runtime.sqlite3` 的 `events` 表 |
| 审批与工具事件可事后对账 | 4 个 `interaction_required`，4 个 `tool_started` 各带其中一个的编号，4 个 `interaction_resolved` 的编号与之相同，决定都是 `once` | 同上 |
| 工具真实执行 | 4 个 `tool_finished` 的 `isError` 都是 false | 同上 |
| 文件交付 | 终帧 `filesAfter` 里 a.txt、b.txt 摘要不变，summary.md 新增；磁盘上 45 字节 | `out/bridge-tgw-tgw2.stdout.ndjson`、`workdir-tgw-tgw2` |
| 网关调用归属 | 5 条调用全部 `task_run_id=run-tgw2-e2e-001`，`outcome=success`、`http_status=200`、`attempt_count=1`、`switched=0` | `tgw-data-tgw2/tgw.db` 的 `calls` 表 |
| 网关与假上游对账 | 网关 5 条，假上游 5 次 | `out/bridge-tgw-tgw2.gateway-calls.json` |
| 用量对账 | 引擎 `model_usage` 合计输入 500、输出 100；网关记录合计输入 500、输出 100 | 同上 |
| 控制通道已知模式扫描 | 当时未命中，检查范围见第 11 节 | `check-secrets.py` |

**两个必须记住的行为**：

- 发给模型的工具名是双下划线。注册时是 `register_tools("app", …)` 加 `.tools(["app.read"])`，模型看到的是 `app__read`。假上游脚本写 `app.read` 会让工具绑定失败。
- **工具失败时引擎照样报 Completed**。`prun` 那次两个读文件工具返回 `isError: true`，任务照样 `Completed`，终帧的 `finalOutput` 是一句「已读取 a.txt 和 b.txt…」的总结。工作日志还记录了更早的一次：工具名写错导致全部绑定失败，引擎仍返回 `Completed` 和一句编造的总结，那次的会话目录是空的，已无法复核。能复核的这一次已经足够说明问题：只看 `status` 会把失败当成成功，FR-507 的交付核对和 FR-506 的工具回执是必须的。

## 7. 续接、取消、拒绝、提问

**经真实 TGW 的完整记录**（标签 `tgwres`，两个阶段共用同一个 TGW 实例与假上游）：

| 项 | 阶段 A（`run-A-crash-…`） | 阶段 B（`run-B-resume-…`，新进程） |
| --- | --- | --- |
| 过程 | 读 a、读 b 各批准一次；轮到覆盖 summary.md 的审批时不答复，保存引用后 `exit(23)`，不走正常关闭 | 打开同一会话，状态 `recovering`；保存的中断原样在待办里；批准一次；后续回读的审批照常处理 |
| 网关调用 | 3 条，全部 `task_run_id=run-A-crash-…` | 2 条，全部 `task_run_id=run-B-resume-…` |
| turnId | `t_3433bd2f…` | 与阶段 A 相同 |
| summary.md | 未被改动 | `ab4ee3861b46c2e2` → `22f383a47c75e5b8`，45 字节 |

证据：`out/bridge-tgwres-A.stdout.ndjson`、`out/bridge-tgwres-B.stdout.ndjson`、`state-tgwres/runtime.sqlite3`、`state-tgwres/pending-interruption.json`、`tgw-data-tgwres/tgw.db`。

逐项核对：

- **旧运行头不复用**：网关 5 条调用按 `task_run_id` 分成 3 条和 2 条，没有交叉。
- **保存的中断只被答复一次**：`interaction_resolved` 里覆盖那一步的编号只出现 1 次，`response=once`、`origin=human`。
- **恢复不重发模型请求**：`resume()` 直接返回那个待办；`turn_recovered` 记录 `recoverable`、`outcome_unknown_count=0`、`automatic_replay=false`。
- **只批准一次的许可不会沿用**：`ApprovedOnce` 授权在崩溃前没有消费，恢复后批准的那一次就是它唯一的一次执行，`tool_started` 里覆盖只有 1 条。
- **会话保护**：`turnId` 前后相同，`submissions` 表只有 1 行。

不经 TGW 的同一组验证（标签 `crash` 与 `resume`）结果相同，另有一处要注意：那次的工作目录里事先放了 23 字节的旧文件，覆盖工具回执带了 `previous_bytes: 23`，写前版本核对所需的信息拿得到。

| 场景 | 结果 | 证据 |
| --- | --- | --- |
| 取消 | 待办不答复直接取消。`turn_stops` 记下取消者；事件顺序是 `interaction_required → turn_cancelling → turn_completed{cancelled}`，没有 `interaction_resolved`，`tool_started` 0 条。再 `resume()` 返回 `Cancelled`，待办 0 个，会话 `idle`、`can_accept_message=true` | `state-cancel`、`out/bridge-cancel.stdout.ndjson` |
| 拒绝 | 拒绝读 a.txt 一次。`interaction_resolved` 记 `decision=denied`、`response=deny`、`origin=human`；`tool_finished` 记 `executed=false, denied=true`，`tool_started` 0 条；summary.md 不存在。回给模型的工具消息原文带 `Do not retry this action or attempt a variation to evade the decision.`。之后模型调用照常发出 1 次（拒绝结果要回传） | `state-deny`、`out/bridge-deny.calls.json` |
| 提问 | `ask_user` 的问题与两个选项（`可以`、`用 README.md`）正确带出；答复 `可以` 后引擎继续，后面 4 个审批逐个批准，`Completed`，summary.md 45 字节。假上游 6 次 = 1 次提问 + 5 次正常流程 | `state-question2`、`out/bridge-question.stdout.ndjson` |

提问那次运行（`question2`）的两个读文件工具也返回了 `isError: true`（同一个没放输入文件的工作目录），写入和回读正常。它验证的是提问与续跑，不是完整的文件流程。

**一条硬限制**：引擎把 provider 的 `(api, base_url)` 存在 `endpoints` 表里，续接时地址不同就拒绝，报 `Provider API and endpoint are immutable; use a new provider name`（[connections.rs:535](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/runtime/src/connections.rs#L535)）。**续接必须用创建会话时的同一个网关地址。** 这是会话保护的正面证据，也意味着 TGW 的监听地址或端口变了以后，等待中的旧会话无法续接。已写入规格与方案。

## 8. 预算

标签 `budget`，把引擎的 `maxModelCalls` 设为 1：事件顺序是 `model_request` → `turn_budget_exceeded{model_call_limit}` → 一次 `budget_summary=true` 的收尾请求（预留 512 token、不带工具）→ `turn_completed{limited:true}`。工具记为 `executed:false, code:turn_limit_exceeded`。假上游 2 次 = 1 次工作请求 + 1 次收尾摘要，**第 2 次工作请求没有发出**。

这证明引擎自带的步数上限在请求前生效。它**不等于**方案第 4 节要求的「逐次模型调用前向 TGW 预扣预算」：那需要在请求发送边界接入 TGW 的 `model.reserve / model.permit`，这次没有做。另外要记下，预算耗尽时引擎会自己多发一次摘要请求，TGW 侧的预算必须把这类辅助请求也算进去。该未完成项已移至 [T505b](../tasks.md)，T502 只复核原生上限。

## 9. 与工作日志不一致之处

工作日志是当天另一个工具留下的 `.workbuddy/memory/2026-12-18.md`。以下几处与磁盘产物不符，本页按磁盘写：

| 工作日志的说法 | 磁盘上的事实 |
| --- | --- |
| 补丁后 503 那组 `model_retrying` 是 503 | 0 条。三组补丁后注入都是 0 条 |
| T501 的直接输出 `FINAL=ping-42`、`SHUTDOWN_OK`，exit 0 | 循环程序 `loop/` 只有源码（101 KB），构建目录和运行输出都没有留存，只剩 `state-loop` 的连接库与 agent 库各 1 行。T501 目前只有日志为证 |
| 正常路径回归 `prun`「与补丁前 `state-run` 逐条一致」「4 个真实工具调用」 | 请求数、审批数、补丁行为一致，但 `prun` 的两个读文件工具 `isError: true`，`state-run` 的 4 个都是 false。两次不能算逐条一致 |
| 「T502 主链路实测通过（debug 构建）」 | `state-run` 是 15:38 的运行，用的已是两个 release 构建（harness 14:45、bridge 15:28）。更早的调试构建运行没有留下状态库 |
| 续接时「`turnId` 与 crash 时相同」「只批准一次」 | 属实。`crash/resume` 与 `tgwres-A/B` 两组独立运行都核对到 |
| 桥接程序的提问模式「尚未实跑」 | 后来跑了（`state-question2`，18:39），通过 |
| 磁盘检查里「三个 Rust debug 构建目录占 14G」 | 现已清理。探针目录当前 2.5G：`bridge/target` 1.6G，`harness/target` 1.0G |

## 10. 尚未验证

- T501 的直接输出没有留档，建议正式实施时在可复现的脚本里重跑一次并落盘。
- TGW 侧的请求前预算预扣（`model.reserve / model.permit`）没有实现，见第 8 节。
- 强杀（不是正常退出）后未完成工具的行为没有测。崩溃是 `std::process::exit(23)`，引擎来不及收尾，但进程是自己退出的。
- 五个崩溃窗口里只验证了「等批准」一处。写入前、写入后未回执等窗口属于 T508。
- 网关不把 `X-TGW-Task-Run` 透传给上游，假上游收到的请求头里没有它。这符合网关现有设计，运行归属以网关调用记录为准。
- 干净机器、macOS、并发多任务、取消时管道阻塞都没有测。
- 桥接程序是验证用的，不是正式的受管进程协议。`execution.md` 里的 NDJSON 帧、序号核对、`model.reserve` 等都还没有实现。

## 11. 规范复核时补充的证据

- 重新检查了 [SDK 的回调定义和事件来源](../../001-token-gateway/research/openworker-2026-12-18.md)。历史桥接的三个 handler 都忽略 ToolContext。第 6 节可证明事件之间有关联，无法证明每次回调在写入前拿到了唯一授权。乱序、缺事件和冲突需要 T503 专门验证。
- 修订后的 [check-secrets.py](probe/check-secrets.py) 对已有的 17 份 stdout 做规则扫描，共 134 帧，未命中。范围仅限这批 NDJSON，未检查其他存储。命令为在仓库根设置 `TGW_PROBE_ROOT` 指向原有输出根后运行 `python -B specs/006-openworker-execution/research/probe/check-secrets.py`。标签清单在检查器的 TAGS 中。
- [核对器自测](probe/test_probe.py)使用临时合成数据验证无效帧、嵌套字段、凭据回显、协议封装、汇总输出及假上游请求头。未重跑历史引擎及网关，原状态库读取受限，历史事件和费用数值沿用原记录。以上不构成 SC-508 或其他发布项通过。
