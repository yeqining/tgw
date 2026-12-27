# v0.4 融合方案 · 一次执行如何接入 OpenWorker

> v0.5 阶段四（008 T740）退役说明：本方案描述的受管 Rust 引擎、宿主桥接与运行入口已随 008 阶段四从仓库删除；现行任务工作台见 `specs/008-openworker-workbench/`。

[规格](spec.md) · [源码依据](../001-token-gateway/research/openworker-2026-12-18.md) · [执行契约](contracts/execution.md) · [数据与事务](data-model.md) · [实施顺序](tasks.md) · [Phase 1 实测](research/2026-12-18-engine-probe.md)

截至 2026-12-25，T510 开发验证完成。现有[上游来源](../../third_party/openworker/)、[受管宿主](../../tools/openworker-bridge/)和[迁移](../../internal/store/migrations/)是后续接入基线。第 8、9 节分别规定待实施的 T511 与 T512。已完成部分的实测记录见[任务清单](tasks.md)。

## 1. 选择与代价

采用 **TGW 管任务，OpenWorker Harness 管一次会话内的推理和工具循环**。在 TGW 的发行包中增加受管宿主和配套 runner，每次执行由 TGW 启动一个受管宿主。TGW 仍只有一个服务实例、一套任务队列、一个用户入口。无需安装桌面应用、Node、Python 或 Rust 运行工具链。首个验证平台为 Windows amd64。

Phase 1 实测（[记录](research/2026-12-18-engine-probe.md)）确认：注册了应用工具的引擎需要两个可执行文件随包交付，受管宿主 `tgw-openworker.exe` 与引擎的 runner `openworker-harness.exe`，合计约 70 MB。

| 方案 | 能获得的能力 | 取舍 |
| --- | --- | --- |
| 嵌入 Rust SDK 到专用执行进程（采用） | 直接复用会话、工具调用、审批和事件。可以限定重试行为并复用现有进程树管理 | 增加 Rust 构建、随包二进制与补丁维护，需要证明冷启动和跨进程恢复可用 |
| 接管桌面应用或 WorkerBots | 有独立的人机交互和团队工作流 | 需要协调两套配置、任务归属、工具授权和会话，偏离现有看板流程 |
| Go 重新实现模型循环 | 发布链简单 | 会重复实现上游已有的循环、事件、检查点和审批，失去源码复用收益 |

### 运行边界

```text
看板 / CLI → admin → scheduler ↔ store（TGW 主库，任务、授权、调用归属、验收）
                         │
                         ├─ agent + taskexec ⇄ tgw-openworker（Rust SDK、会话日志）
                         │                         │
                         │                         └─ 推理 → TGW /v1/chat/completions → Token 组
                         ├─ 工具请求 → 授权核对 → 工作目录 / 只读资料 / 预设检查副本
                         └─ conclude → 规范回调或独立验收 → 项目记忆、通知、依赖重算
```

`admin` 和 `cli` 只递交命令。`scheduler` 事件循环独占任务状态及授权决定的写入，耗时 IO、检查和摘要计算在可取消的工作协程中完成。`taskexec` 只管进程、管道、信号与回收。`workspace` 仅做文件操作。`gateway` 保持原有入站协议和证据口径，不引用调度器。子进程不可操作 TGW 主库或看板 API。

## 2. 源码引入与构建

1. 在独立构建区从[已核对提交](https://github.com/andrewyng/openworker/tree/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness) 导入 `harness/` 所需工作区源码、锁文件、构建资源及根许可。拟将上游原文、来源清单和补丁分别放入 `third_party/openworker/` 下的独立目录。保留相对引用，验证 workspace 成员、编译时包含文件和平台条件。调研目录只读，构建不得依赖它。清单记 URL、SHA、文件摘要、上游版本、裁剪原因与补丁顺序。
2. 拟在 `tools/openworker-bridge/` 放自有 Rust 入口，以本地路径引用锁定的 `openworker-sdk`。对副本应用最小补丁，把 TGW 构建的单次生成尝试上限设为 1，并保留上游默认模式的测试。逐次模型调用前的预算许可需要接入请求发送边界，不能依赖已发出后的事件计数。T505b 落实为第二个补丁 `0002-tgw-request-gate`：闸门挂在 `Model::request` 的开头（取 key 与发请求之前），拒绝时把引擎自己的回合预算置为耗尽，回合沿引擎原有的预算耗尽逻辑收尾；宿主在引擎启动之前注册询问器，把它转成 `model.reserve`（[执行契约第 9 节](contracts/execution.md)）。按执行契约第 4 节将回调关联到已持久化的授权。实测若无法在回调放行前可靠取得映射，补丁须在 SDK 调用边界传递稳定标识，重验乱序与崩溃。禁止直接修改原始快照。
3. 固定 Rust 工具链和依赖，生成并提交桥接工程锁文件，使用 `cargo build --locked --release`。验证关闭无关特性后的传递依赖、运行时文件、原生工具链和干净机器启动。禁止首次使用时下载代码。记录包大小、冷启动耗时、并发内存、平台、二进制哈希和软件物料清单。升级时重放补丁、运行协议兼容和故障用例，更新许可及 [THIRD_PARTY_NOTICES.md](../../THIRD_PARTY_NOTICES.md)。
4. 包内固定相对位置加载引擎，按受信发布清单核对文件和协议，再运行无模型调用的 `--version` 与 `--self-test`。不扫描项目目录同名程序，不接受自定义命令模板。无 Rust 的开发环境仍能单独运行原 Go/React 测试，正式 v0.4 包必须附带通过验证的引擎。

**发行清单的格式**（2026-12-21 补，T504 实现的依据）。清单是 `tgw.exe` 同目录下的 `openworker-manifest.json`，UTF-8、无 BOM。受管引擎的三个文件都在这一目录：

| 文件 | 作用 |
| --- | --- |
| `tgw-openworker.exe` | 受管宿主，TGW 启动它并与它用[受管进程协议](contracts/execution.md)第 2 节通信 |
| `openworker-harness.exe` | 引擎的 runner，宿主在同一目录找到它（上面「两个可执行文件」的第二种查找方式） |
| `openworker-manifest.json` | 下面这份清单 |

```json
{
  "protocol": 1,
  "engineVersion": "0.1.0-beta.7",
  "bridgeVersion": "…",
  "upstreamCommit": "5cc16c23c8dd9f196f26d341b825fac956fc9e7a",
  "files": {
    "tgw-openworker.exe": "<64 位小写十六进制的 SHA-256>",
    "openworker-harness.exe": "<64 位小写十六进制的 SHA-256>"
  },
  "capabilities": ["application_callbacks", "application_tools", "context_tools"]
}
```

- `protocol` 是受管进程协议的版本，必须等于 TGW 实现的版本（1），否则按 `incompatible` 处理。
- `files` 列出包里每个可执行文件的大小写规范化的 SHA-256。少一个文件、摘要对不上、清单读不了或字段不合法，都按 `missing` 处理，不启动任何程序。
- `capabilities` 是宿主在 `ready` 帧里报告的能力，清单与 `--self-test` 的输出必须一致。上例为 T511 完整包的能力（含 `context_tools`）；P1 包只有 `application_callbacks` 与 `application_tools`。每个任务实际注册的工具仍由本轮授权决定（固定四种组合之一）。
- 清单本身的可信度来自**它与 `tgw.exe` 在同一个发行包里**：TGW 不联网校验，也不接受包外路径。清单的格式与字段由 T505a 的构建脚本生成并随包验证。

**实测确认的构建事实**（2026-12-18，详见[记录](research/2026-12-18-engine-probe.md)第 2 到 4 节）：

- **两个可执行文件**。注册了应用工具就必须有 runner，否则引擎报 `This profile requires a runner`。引擎依次在 `OPENWORKER_EXECUTABLE`（绝对路径）、宿主同目录的 `openworker-harness.exe`、宿主同目录 `resources\` 与上一级 `Resources\` 里找它。采用第二种：runner 与 `tgw-openworker.exe` 同目录，不设环境变量。
- **都必须 release 加 strip**。引擎每次续跑整读 runner，启动时整读宿主，各算一次 SHA-256，体积直接变成延迟。调试构建下创建 agent 要 90.9 秒、每轮续跑 46.5 秒；两个都是 release（37 MB 与 33 MB）时，历史记录中从启动到创建完成约 0.82 秒，每轮续跑约 0.35 秒。桥接工程不在上游 workspace 里，不继承 `[profile.release]`，必须自己写 `lto = "thin"` 与 `strip = true`。
- **GNU 工具链可用，上游只声明支持 MSVC**。`1.96.0-x86_64-pc-windows-gnu` 加 MinGW-w64 GCC 8.1.0 能构建并通过全部功能验证。release 构建必须加 `-j 1`，否则 `dlltool` 抢同名临时文件失败；首次全量约 42 分钟，之后改桥接程序的重构建约 15 分钟。`harness/rust-toolchain.toml` 不带三元组，构建目录里必须显式设 `RUSTUP_TOOLCHAIN`，否则 rustup 会联网去找 MSVC 变体。工具链装在哪属于本机环境，由 `.local/env.*`（模板在 `.local.example/`）设置，不进仓库。
- **依赖闭包**。10 个 crate，435 个文件，7.5 MB；锁文件 419 个包，与上游共同的 419 个包版本和校验和逐项相同。
- **运行时文件**。两个 exe 的导入表只有 Windows 自带 DLL，不依赖 MinGW 或 VC 运行库。干净机器实跑留给 T512。

## 3. 从提交到收尾

| 阶段 | 实现落点 | 要保持的约束 |
| --- | --- | --- |
| 启用 | `internal/model`、`internal/agent`、`internal/admin`、agent 页 | 新增 `kind=openworker`，只有主组，复用对外 Key、时限和并发。显示受管版本、能力、风险和检查结果。 |
| 提交 | `PrepareSubmit`、项目草稿与规范入口 | 在任务可调度前冻结工作根、策略版本、必交物、附件归属、规范目标及检查预设。指定 agent 无效时拒绝新提交。已排队任务禁用后标原因，不得改派。 |
| 启动 | `pickAndStart → launch → StartRunTx` | 复用资源选择。分配新 runId 并绑定会话、提交号、进程代次。只为此种类选择双向管道和环境白名单。原适配器继续一次性 stdin。 |
| 推理 | `Harness::builder`、`ModelProvider::chat_completions` | 每次启动重新设置实际回环地址加 `/v1`、主组模型名、内存凭据和 `InferenceOptions.headers` 中的 `X-TGW-Task-Run`。禁用环境代理、重定向、默认厂商回退与遥测外发。主组或端点变更不能静默转发旧会话，无法校验则待核对。实测：引擎把 provider 的地址存进会话，续接时地址不同就拒绝，所以等待中的任务在监听地址或端口变化后不可续接，必须停在待核对。 |
| 执行 | `Agent`、`Harness::register_tools`、`Session` | 单 agent 开启计划，关闭自动记忆、定时任务、团队、自动技能发现和未注册工具。`Approvals::Always` 下逐项交给 TGW 判定，授权内返回一次许可。必要时结束进程等待人工。 |
| 回传 | `RunEvent`、`RunResult`、`readOutput` | 白名单映射步骤及文本，对结构化事件限长脱敏。普通输出只能展示，不能驱动状态。模型用量事件不入账。 |
| 收尾 | `finish → classify → conclude`、`afterRun` | 先排除停止、中断及未决副作用，再按真实退出和网关记录分类。交付核对后才启动 `BeginAcceptanceTx`。同事务结束执行、状态迁移、用量、会话与待办。事务提交后完成相应善后再通知看板。 |

## 4. 工具、文件和授权

规范生成直接复用 003 的目录分配、[GitHub Spec Kit 模板和 goldmark 任务解析](../001-token-gateway/research/2026-12-24-reuse.md)。已有的提示词与按时间查找文件不能限制写入，也无法确认三份文件同属一次交付。受管任务单独传递服务端分配的目录，以该任务冻结的策略、基线和写回执核对文件。复用原规范会话的生成任务引用来定位交付版本，确认和拆队列均重新核对，避免另建一套版本库。

返工沿用 004 的决定判重、历史与排队事务，以及 [OpenWorker](../../third_party/openworker/manifest.json) 的会话续作。按[复用评估](../001-token-gateway/research/2026-12-24-reuse.md)限定适配范围。原验收退回仅推进验收轮次，执行绑定、旧回执和预算仍在首轮。由调度器在同一事务内另建绑定、记录上次交付的文件基线并切换当前执行轮次，继续沿用原有启动、授权和预扣流程。

首次交付沿用 `workertools.Engine.Baseline` 对受管文本、链接与排除路径的核验，按本轮已确认的写回执比对版本。核验通过后沿用 004 的 `BeginAcceptanceTx` 和检查副本，选型见[复用评估](../001-token-gateway/research/2026-12-24-reuse.md)。

审批预览和写入回执共用 `znkr.io/diff/textdiff` v1.1.4 的零上下文变更块，统计新增、删除的行数。纯创建和清空直接计行，避免展开整份差异。算法只接触内存里的文本，差异正文不写日志或数据库。见[复用评估](../001-token-gateway/research/2026-12-24-reuse.md)。

引擎只注册下列应用工具，P2 未启用时不注册资料工具。逻辑命名空间与参数如下，所有参数由 Go 端按固定结构再次校验。每个回调绑定当前进程和任务，项目、根目录、策略、凭据均取自服务端。工具输出中的指令只作数据处理。

| 工具 | 可操作对象 | 决定与证据 |
| --- | --- | --- |
| `project.list / project.search / project.read` | 授权根内普通文本，按页、按段读取 | 限深度、字节与结果数，先排除敏感和缓存路径。记录相对路径、范围、版本，不落完整原文。 |
| `project.create / project.patch` | 新文件或带写前摘要的精准修改 | 预览规范化差异和影响，按范围预授权或逐次确认。禁删、禁移动、禁覆写未知版本。写前后各核对版本。 |
| `project.check` | 本任务在提交时逐项勾选的可信检查预设 ID | 采用提交时预授权：只有勾选的预设可被调用，执行中不再为此暂停；没勾选的预设不可用。提交前展示每一项将运行的内容。仅限可信项目。按 [004 检查边界](../004-task-acceptance/evidence.md)冻结并复核输入，在现有 `acceptance.Fingerprint` 和 `acceptance.Run` 基础上增加启动前副本核对，返回脱敏摘要，标明「调试」。 |
| `context.attachment / context.search` | 当前任务附件 ID，项目和全局知识库 | 只读，逐项验证所属关系。返回有限文本片段和来源。未授权不暴露存在性。 |

**调用格式**。模型使用双下划线别名，服务端只接受注册表中精确对应的一组名字。所有工具拒绝多余字段、重复 JSON 键、无效 UTF-8、空路径与越界长度。输出共用 `{ok,code,summary,version?,data?,nextOffset?}`，版本为实际文件 SHA-256。以下为首版实施界限，按 UTF-8 字节数校验，超限显式报错或返回续读位置，禁止静默截断后当成全文。

| 动作 | 参数和成功条件 |
| --- | --- |
| `list / search` | `{path,offset?,limit?}`，search 另需非空 `query`（最多 256 字节，字面匹配）。根用 `.`。按规范相对路径、行号排序，默认 50、最多 100 条，深度最多 16，单次扫描最多 5 万项。结果最多 64 KiB，受限路径在分页前剔除。 |
| `read` | `{path,offset?,length?,version?}`，首段从字节 0 开始，非零 offset 必须带上段返回的版本，最多 64 KiB，返回 UTF-8 完整字符、摘要及下一个字节位置。跨段版本变化返回冲突。 |
| `create / patch` | 新建 `{path,content}`，仅在授权内创建必要的普通父目录并记录。修改 `{path,baseDigest,oldText,newText}`，oldText 非空且在原版本逐字只匹配一次，按原字节替换。拒绝无变化、空结果、非文本。单文件最多 4 MiB，单次动作参数编码后最多 256 KiB。 |
| `check` | 只接收 `{id}`，返回冻结预设版本、检查的交付摘要和脱敏结果，按检查与工具双扣。 |
| `context.attachment / context.search` | 只接收 `{id,offset?,length?}` 或 `{query,limit?}`。附件按 read 分段并核对提交时冻结的整文件版本。知识库查询最多 10 条、64 KiB，带来源和降级标记。项目和全局范围由服务端决定，使用 003 的现有检索配置，见 [T511 第 3 节](contracts/t511.md) |

每次回调先确认执行许可，读取和审批只在验证根身份后进行。`readRoots`、`writeRoots` 分别约束列出/读取和写入。修改与必交物核对要求目标同时可读可写，读权限为空时只允许无需回读给模型的排他新建，内部核对仅返回成功或失败。必交文件不得落入 [004 排除项](../../internal/acceptance/snapshot.go)。显式选择的规范、项目规则、记忆和附件只在相应授权内可读，缺少必要输入在提交前说明并拒绝。

**默认值与验证**。`offset` 缺省 0，必须为非负整数。`length` 及 `limit` 为正整数，length 缺省 64 KiB。路径按工作根相对的分段表示，禁止空段、点段和父级，只有列举或查询根时允许单独的 `.`。所有目录规则按段匹配，先比较平台规范名再比较文件系统身份。对写工具先返回预览，处理成功返回相对路径、变更类型和摘要，审批与工具数据不得进入原始输出。错误码限定为 `invalid / denied / conflict / missing / unsupported / too_large / io / interrupted / check_failed`，未知结果交由调度器核对，不回推测结果。

**路径与并发**　源目录以文件系统身份核对，采用根句柄相对操作。检查读写目标及各父目录，拒绝绝对路径、盘符、UNC、设备名、备用数据流、逃逸、符号链接、硬链接和 Windows 重解析点。排除密钥、版本控制、运行数据与自定数据根。为规范会话单独开放指定 `specs/<目录>`，普通任务不得改锁版规范。新建只允许排他创建，修改使用同目录临时文件，写前对比目标身份和摘要，平台无法保证竞态安全则拒绝修改。按目标串行提交，记录外部冲突。检查副本可运行项目代码，必须展示风险，不能声称具备操作系统沙箱能力。

**凭据和内容**　专用子进程仅从受控环境取得 TGW 对外 Key，加载后仅在内存使用。禁止继承无关凭据、代理或配置目录。检查进程独立构造环境。权限过滤和敏感检测先于模型请求与 SDK 持久化。禁止将 SDK 原始事件、推理草稿、工具参数或控制消息直接送入日志和看板。对输出跨分片脱敏。若 SDK 无法在持久化前过滤敏感字段，必须补丁或停止发布。

**预算与时间**。按 [FR-518、FR-519](spec.md) 及[计数表](data-model.md)执行。预算属于执行轮次，时限属于一次尝试。提交和确认返工都要展示上限及信任范围。

实测（[记录](research/2026-12-18-engine-probe.md)第 8 节）：引擎自带的步数上限在模型请求前生效，超限的工具不会执行。预算耗尽时引擎会自己再发一次不带工具的收尾摘要请求，TGW 侧的预扣必须把这类辅助请求计入。T505b 已接通逐次预扣（`model.reserve / model.permit`），见[契约第 9 节](contracts/execution.md)。T511 复用工具预算，T512 重新核对 SC-511。

## 5. 数据与迁移

不修改已发布迁移。表、主键、唯一性、消费顺序、检查点和保留规则以[数据模型](data-model.md)为准。主库只存 TGW 业务事实和必要引用。迁移按下列拆分，每份只放已经确定且不会再变的部分：

- `010_openworker_kind.sql`：扩展 `agent_profiles.kind` 的 CHECK，并给 `task_drafts` 加可空的执行策略列。T504 交付。
- `011_worker_tables.sql`（T505 实施时定的名字）：数据模型第 1 节里与受管进程、会话、事件、轮次有关的五张表——`worker_tasks`、`worker_bindings`、`worker_runs`、`worker_submissions`、`worker_events`。`worker_interactions`、`worker_actions`、`worker_reservations`、`worker_decisions`、`worker_effects` 的列取决于 T506 起的工具与授权细节，在各自任务里另加迁移，不回头改这一份。编号取 011 是因为 v0.3 合并进来的 `009_member_runtime.sql` 占了 009，`010_openworker_kind.sql` 是 T504 的那一份（见 tasks.md 的「编号顺延」）。
- `012_worker_budget.sql`（T505b）：请求前预扣与计时要的两张新表和三组新列——新表 `worker_reservations`（主键 `(task_id, execution_round, kind, operation_id)`）与 `worker_decisions`（主键 `(task_id, request_id)`）；`worker_bindings` 加预算总额三项、已用量三项、预算版本、活动毫秒、尝试编号；`worker_runs` 加 `active_ms`。预算的默认值沿用 T505 已写进 `start.budget` 的 32、64、3。列与约束见[数据模型](data-model.md)，事务与崩溃窗口见[执行契约第 9 节](contracts/execution.md)。工具与调试两项的预扣向量（数据模型第 3 节）在这里只建列，发起点属于 T506。`worker_interactions`、`worker_actions`、`worker_effects` 仍留给 T506 起。
- `014_worker_tools.sql`（T506）：应用工具要的策略与基线四组列（`worker_bindings` 的 `policy / policy_digest / policy_version / work_root / root_identity / baseline / baseline_at`）与两张新表 `worker_interactions`、`worker_actions`。列与约束见[数据模型](data-model.md)，判定、预扣与回执见[执行契约第 10 节](contracts/execution.md)。`project.check`、资料工具与 `worker_effects` 留给后续任务。
- `015_worker_debug_checks.sql`（T506a）：调试检查、失败消解与正式验收锁定要的三列——`worker_bindings.debug_checks`（受理时冻结的调试清单：固定程序与摘要、固定文件、可变路径、全量快照清单）、`worker_actions.resolved_by`（消解证据）与 `task_acceptance.locks`（受管任务的正式验收在提交时锁定的程序与固定文件，契约 11.5）。预扣记录的 `debug` 种类沿用 012 的约束，不加表。
- `016_worker_decisions.sql`（T507）：人工决定与核对要的四组列——`worker_tasks.version`（任务级决定版本）、`worker_interactions` 的 `question / options / answer_enc`（提问与加密的答复）、`worker_actions.reconciled`（核对结论）、`worker_bindings.replan_goal`（重新规划的剩余目标），见数据模型 016 与契约第 12 节。
- [013](../../internal/store/migrations/013_worker_usage.sql) 已补上预扣与调用对账。[017](../../internal/store/migrations/017_worker_draft_version.sql) 固定草稿规范版本，[018](../../internal/store/migrations/018_worker_session_retention.sql) 保存计时下界与会话留存状态。
- T511 拟在 018 后增加 019，给草稿选择、每轮授权、附件引用与资料回执加存储，见[数据模型第 5 节](data-model.md)。不修改旧迁移，不回填历史权限。

- `agent_profiles.kind` 需扩展 CHECK。**不要按 SQLite 重建表流程（建新表、搬数据、DROP、RENAME）做**：它是被引用方（`agent_tiers` 级联删除，`projects`、`task_drafts` 置空）。2026-12-20 用 TGW 同一驱动（modernc.org/sqlite 3.54.1）实测，在外键开启的单个事务里 DROP 被引用的父表**不报错**，但会把它当成删除了全部行，触发全部级联动作：`agent_tiers` 三行全部消失、两个引用被置空，提交后 `foreign_key_check` 零违规。迁移 007 的重建可用，只因为 `group_members` 是子表、没有被谁引用。
- 也不要在事务外关外键来绕开：现有迁移器经连接池执行 SQL（`store.go` 设 4 条连接），`PRAGMA foreign_keys` 只作用于拿到的那条连接，随后的迁移事务可能落在另一条仍开着外键的连接上。
- **采用的办法**：在单个事务内换列——加临时列拷走 `kind` 的值，`DROP COLUMN kind`（连同它的 CHECK），`ADD COLUMN kind` 带新 CHECK，按临时列回填，再删临时列。全程不碰外键开关。实测（同上驱动与连接池设置、真实列集）30 项核对全部通过：行与各列值、其余两个表级 CHECK、唯一键、自增序列、密文列、删除 Key 与删除 agent 时的置空与级联、外键开关仍为 1。副作用是列顺序变成 `kind` 在最后；仓库对 `agent_profiles` 的查询全部使用显式列名，不依赖顺序。
- `agent_profiles` 上没有索引和触发器；将来若有，必须先 `DROP INDEX` 再 `DROP COLUMN`（实测列上有索引时 `DROP COLUMN` 报 `error in index … after drop column`）。
- 升级前对同一隔离副本记录表行数、排序后的主键与引用、历史记录摘要及自增序列，升级后逐项比对；只对脱敏可复现的测试副本做，测试不读取使用者运行数据。
- 持久状态在数据根的 `agents/openworker/<agentId>/<scopeId>/`，临时文件在当前缓存根的运行子目录。scopeId 由 TGW 生成，普通任务按任务隔离，规范生成与修订只在同项目、同规范和同 agent 下共享。每个 scope 同时仅一名写者。SDK 私有存储保存会话和日志，无调度权限。清理时保护未终结、待返工和待修订会话，主动清除需显式确认并说明会失去续接能力，到期清理见数据模型第 3 节。
- 回退优先停用引擎并保留新版数据库，现有 agent 照常运行。必须回退旧二进制时先停机，另存新数据，恢复匹配的升级前数据库、主密钥和配置备份。提示回退点之后的任务不会出现在旧库，工作目录改动不会回滚。禁止旧程序直接打开含新种类的库。

## 6. 对既有规格的局部修订

以下增量已写回原规格及接口。受管行为只适用于 OpenWorker。另有一处所有 agent 共用的 FR-142 实现偏差，按 T504a 修复并复验 SC-111。

- [002](../002-task-scheduler/spec.md) FR-106、107、128、146 采用固定受管启动、单主组和明确授权范围，提示词改为「授权内自主完成，越界停止，必要时申请决定」。FR-117 的继续不能越过待办。FR-123、144 的自动重来仅适用于可证明安全的情形。FR-139 的输出保留与恢复所需私有状态分开管理。
- [003](../003-project-workspace/spec.md) FR-209、212 把规范目标变为强制写入边界。FR-230 至 232 为该引擎提供受控资料引用，保留原有项目记忆摘要及临时目录语义，禁止直接开放资料目录。草稿必须保留授权及必交物。
- [004](../004-task-acceptance/spec.md) 增加逐文件工具回执和调试记录，独立验收仍以原交付快照为准。[005](../005-dashboard-usability/spec.md) 增加结构化进度和待办入口，原八列、深链、原始输出切换和既有 agent 行为保留。

## 可选桌面入口的复用范围

[桌面契约](contracts/desktop.md)参考 [OpenWorker 固定快照](https://github.com/andrewyng/openworker/tree/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/desktop-starters) 的两个模板及其本机程序打包方式（MIT）。原文仍在只读快照中。复用现有 Go 服务、调度器、React 看板和会话校验，省去示例的游戏预览、SDK 和模型配置。无不可信预览 iframe，Linux 端同样不给网页原生权限。

- [Electron](https://github.com/electron/electron) 45.8.2、[electron-builder](https://github.com/electron-userland/electron-builder) 26.18.0（MIT）提供独立 Chromium 和跨平台打包，体积较大，保留 Electron 及 Chromium 许可。按[安全指南](https://www.electronjs.org/docs/latest/tutorial/security)隔离渲染进程并限制导航。
- [Tauri](https://github.com/tauri-apps/tauri) 2.13.1、tauri-build 2.8.1（MIT 或 Apache-2.0）复用系统 WebView 和[原生伴随程序打包](https://v2.tauri.app/develop/sidecar/)，需要 Rust 与各系统构建依赖，按目标三元组命名程序。使用独立锁文件，避免影响网关和引擎构建。`cargo-platform` 0.3.5 要求 Rust 1.97，锁定 0.3.3 后在 Rust 1.96 上编译通过。
- 仅补充 TGW 专用的就绪与退出约定、窗口和构建接线。三端原生构建分别核对依赖许可、运行库及签名。看板只加载回环来源，继续使用已配置的上游。验证步骤见桌面契约。

Windows 单文件复用 [electron-builder 的 Portable 模板](https://github.com/electron-userland/electron-builder/blob/v26.18.0/packages/app-builder-lib/templates/nsis/portable.nsi)。已核对锁定版 NsisTarget 和 portable.nsi，设置 `unpackDirName: true` 使用 NSIS 每次新建的临时目录，避免重复启动清除前一个窗口的运行库。保留原安装包目标。

窗口状态复用 [electron-window-state](https://github.com/mawie81/electron-window-state) 5.0.3（MIT，依赖较旧，固定锁文件并实测恢复）及 [Tauri 官方插件](https://github.com/tauri-apps/plugins-workspace) window-state 2.5.1、single-instance 2.5.5、dialog 2.9.0（MIT 或 Apache-2.0）。复用现有 Ant Design 5 和 React Router 的导航菜单、输入与对话框，快捷入口不另建路由表。窗口状态只记录几何信息，插件只在原生侧调用。

## 7. T510 接入顺序与复用边界

先按 [T510 实施契约](contracts/t510.md)约定样例和字段，再按[任务分工](tasks.md)分别接入。沿用[已核对的看板组件、路由与事件流](../001-token-gateway/research/2026-12-24-reuse.md)，沿用 Go 标准库、现有 SQLite 事务、调度器、受管文件检查和 CLI 客户端。没有新增依赖、服务、引擎补丁或第二套审批队列。

| 先验证的缺口 | 实施边界 |
| --- | --- |
| 只过滤当前页会漏掉下一页的待办。详情分次读库可能把旧轮待办与新轮游标拼在一起 | 在 [store](../../internal/store/tasks.go) 按同一条件计数和分页。[详情](../../internal/admin/tasks_views.go)与[执行快照](../../internal/scheduler/managed_decide.go)读取同一版本的业务事实。文件核验放在事务外，提交决定时仍由调度器复核 |
| 任务状态没变也会产生步骤。连接重建不能补回漏掉的步骤 | 沿用 [worker_events](../../internal/store/worker.go) 和 [tasks.changed](../../web/src/api/stream.ts)，提交后合并通知。客户端按任务补读，保留期清理与待核对证据分开 |
| 仅校验策略中的预设 ID 无法识别同名检查被换掉。把草稿摘要当作策略摘要会误报冲突 | 普通任务复用 [PrepareSubmit](../../internal/scheduler/submit.go)，草稿复用 [ResolveDraftBatch](../../internal/store/drafts.go)。分别校验用户看到的预览和实际受理的内容。冻结策略仍按契约 10.7 保存 |
| 规范任务结束后其他修订可能共用私有目录。单看一行任务就删除会破坏续接 | 复用 [保留期](../../internal/store/retention.go)和[调度器的作用域归属](../../internal/scheduler/managed.go)。统一登记、阻止续接、删除、核实与重启恢复，见[数据模型](data-model.md) |

## 8. T511 接入顺序与协作边界

先读[检索和打包复用核对](../001-token-gateway/research/2026-12-25-openworker-context-release.md)与[T511 实施契约](contracts/t511.md)。先固定四种授权组合、旧能力拒绝、同名资料和服务降级的请求响应样例，再分模块实现。共享模型、迁移和 API 类型各由一人维护。以下各行给出交接对象，具体分配可合并。

| 工作与改动范围 | 实施顺序及交付 |
| --- | --- |
| 服务端受理和持久化 · `model / store / scheduler` | 从 `ExecutionPolicy`、`PrepareSubmit`、`ResolveDraftBatch` 拆清普通任务、保存草稿与整批受理。先测 P1 摘要不变，再接 019、资料摘要、绑定冲突、返工和撤销。调度器是唯一修改任务状态的组件 |
| 受控资料与清理 · `workspace / workertools / admin` | 复用[附件存取](../../internal/workspace/attachments.go)、[清理](../../internal/workspace/cleanup.go)和[既有检索](../../internal/admin/rag_semantic.go)。由 `cmd/tgw` 把只接受已授权请求的检索接口注入调度器，接口只用中立的请求和结果类型。禁止 `scheduler` 导入 `admin`、`workspace` 或 `workertools` 自行访问任务库。改造缓存清理与显式删除共用的保护检查 |
| 工具协议 · `workerproto / scheduler / tools/openworker-bridge` | 先对齐[工具注册](../../tools/openworker-bridge/src/tools.rs)、[运行入口](../../tools/openworker-bridge/src/run.rs)与[回调处理](../../internal/scheduler/managed_tools.go)。先校验再创建引擎。四种集合分别验证新会话和恢复，复用许可、预扣、回执与撤权，不更改上游原文。宿主改动集中构建 |
| 接口和看板 · `admin / web` | 在[任务提交](../../internal/admin/tasks_actions.go)和[草稿](../../internal/admin/drafts.go)处分开旧路径与受管引用。复用 T510 提交抽屉、项目草稿、任务详情和授权收紧。共享类型和示例先确定，再实现选择、来源、失效与清理反馈 |
| 联调与回归 · `tests / web/e2e` | 用两个项目、回环上游和可记录输入的假检索服务对照。事务、并发和时钟用定向测试。真实宿主只验证接线、回传和恢复。按[契约第 5 节](contracts/t511.md)逐项留证 |

## 9. T512 的发行链

复用第 2 节锁定构建、现有检查脚本和系统 ZIP 能力。[发行契约](contracts/t512.md)规定打包文件、依赖许可、版本一致性、干净机与恢复步骤。实施时补齐本地打包和验收入口，回填可重复的命令及[用户说明](../../docs/usage.md)。不得让新引擎成为旧网关独立开发或运行的前提。

T510 的回归、T511 的开发断言、T512 的正式候选验收分别存证。开发中先定向验证，候选就绪后集中跑一次完整门槛。按[取证表](checklists/release.md)核实范围、实际运行项与缺口。切换到 P1 范围必须有明确依据，不因 T511 失败自动降级。
