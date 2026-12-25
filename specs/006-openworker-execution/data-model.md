# v0.4 数据模型与事务

[规格](spec.md) · [执行契约](contracts/execution.md) · [迁移与回退](plan.md) · [验收矩阵](checklists/requirements.md)

本页定义 v0.4 新增表及其存储行为。已有迁移从 [010](../../internal/store/migrations/010_openworker_kind.sql) 到 [018](../../internal/store/migrations/018_worker_session_retention.sql)，后续增量见[迁移与回退](plan.md)第 5 节和本页第 5 节。统一使用现有 SQLite、任务 ID、Unix 毫秒时间和外键。下列英文名为逻辑字段，SQL 列按仓库惯例用 snake_case。除专用迁移外，只有调度器通过 store 事务写任务、执行、决定和预算。文件 IO、SDK 调用和运行检查不得持有数据库写事务。

## 1. 身份和唯一性

| 记录 | 唯一约束和引用 | 保存内容与不变量 |
| --- | --- | --- |
| `worker_bindings` | 主键 `(task_id,execution_round)`，引用 tasks，首轮为 1 | agent、项目、规范、scope、会话引用、工作根身份、提交快照、只减不增的有效权限及版本、必交物及基线、检查清单、当前 submission、SDK 游标、等待原因、策略快照版本、尝试编号、活动毫秒、预算总额和已用量。每任务只允许一个当前绑定。 |
| `worker_runs` | `run_id` 主键引用 task_runs，唯一 `(task_id,generation)`，引用绑定 | 每次启动分配新一代，跨轮递增。保存 attempt、活动段起止、协议版本、引擎摘要、最后确认帧号、活动时长、停止意图、已确认的退出码、终帧摘要与收尾状态。启动失败也留记录。 |
| `worker_submissions` | `(scope_id,session_id,submission_id)`，引用绑定 | 记录发送前、已提交、已结束、待核对及 turnId。新会话未交付引用前，稳定提交号先存绑定，不允许向 SDK 发输入。禁止重用已经结束的提交号开启新工作。 |
| `worker_interactions` | `(task_id,execution_round,interaction_id)`，引擎来源另按绑定、会话、turn、SDK 交互号去重 | TGW 对外生成待办号，另存 SDK 号。类型、策略版本、根身份、工具、规范化参数和目标前后摘要、预览、决定、过期原因、投递状态。预算和核对待办可没有 SDK 号。回答正文加密，确认投递或作废后清除。 |
| `worker_actions` | `(scope_id,session_id,turn_id,call_id)`，引用绑定和授权交互；每份一次性授权至多一条意图 | 工具、参数摘要、策略版本、目标、写前身份及摘要、预期写后摘要、状态、结果摘要、脱敏差异、消解证据的动作引用。非写工具同样记执行结果。写入状态只从意图推进到已确认、确证未提交或未知。 |
| `worker_reservations` | `(task_id,execution_round,kind,operation_id)`，引用绑定与发起运行 | 模型按一次发送的稳定 ID，工具按动作键，检查与工具共一行。记录参数指纹、扣减向量、预算版本和批准结果。禁止负数及超额，重放不得重新发放可用许可。 |
| `worker_decisions` | `(task_id,request_id)`，跨轮次唯一 | 记录动作、规范化请求摘要、版本、响应状态及脱敏结果。交互、追加、撤权和清除请求共用判重域，首次成功与业务变更同事务。004 的验收决定仍走原表。 |
| `worker_events` | 主键 `(task_id,seq)`，关联执行轮次和可空 runId | 任务级单调序号，类型、时间、脱敏摘要及业务引用。SDK 事件按 scope、会话和来源游标去重；原生事件按任务与业务键去重。进度可清理，动作、决定和验收证据独立保留。 |
| `worker_tasks` | `task_id` 主键引用 tasks | 当前执行轮次、下个 generation、lastSeq、minAfter、快照版本、待处理标志。任务清单按待处理及任务 ID 建索引。事件清理后保留高水位和已消费的 SDK 来源游标。 |
| `worker_effects` | `(task_id,execution_round,effect_kind,effect_key)` | 需补做的归档、规范回调、验收登记与通知，保存待处理、已确认或失败及错误摘要。可重放的是幂等登记，不重跑结果未知的外部检查。 |

补充 `task_drafts` 的可空执行策略，`agent_profiles.kind` 增加 `openworker`。原有预设配置扩展见 [004 契约](../004-task-acceptance/contracts/dashboard-api.md)。验收当前项、历史项都要能定位来源执行轮次及外部交付来源。在 `task_acceptance` 和 `acceptance_history` 的 JSON 快照内保存 `executionRound`、`deliverySource` 与核实过的 `artifacts`。成功收尾和首次验收登记在同一事务内完成。正式验收计算整体指纹时用同一份字节流复核每个必交摘要，缺项或不符记异常。外部重交在受理时核对必交文本和整体指纹，缺失、为空或无法核实则拒绝，不生成新轮次。旧记录保持空值，不凭任务时间推造绑定。主外键、当前记录条件唯一索引、待办查询和按任务分页索引在迁移测试中逐项断言。

## 2. 三种计数分开存放

| 操作 | executionRound / acceptance.round | attempt / generation | 预算 |
| --- | --- | --- | --- |
| 首次提交 | 1 / 有验收时为 1 | 首次启动为 1 / 1 | 32、64、3 |
| 审批、问题、让路、额度恢复、手动暂停、重启、同轮续作 | 都不变 | attempt 不变，启动才增 generation | 继承 |
| 失败自动或手动重试 | 都不变 | 新尝试，活动时长从零计；新进程增 generation | 继承，002 的重试次数另算 |
| 用户明确追加 | 都不变 | 不变，后续启动增 generation | 三项总额同时加 32、64、3，已用量不变 |
| 仅重跑、重新复核 | 都不变，仅验收版本递增 | 不变 | 不动 |
| 重新登记外部版本 | 不变 / 加 1 | 不变 | 不动 |
| 确认返工 | 都在各自原值上加 1 | 新绑定首个 attempt 为 1，generation 延续 | 新分配一份，旧账封存 |

`worker_bindings.active_ms` 记的是**当前尝试**的累计活动毫秒（与同行的 `attempt` 配对）；每一代进程自己的 `worker_runs.active_ms` 各自保留，整轮总量按代求和。新尝试开始时它归零，同一尝试内的各代相加；判定与重启恢复见[契约 9.6](contracts/execution.md)。

例如首轮执行后外部重交，再返工，两个轮次分别为 `1/1 → 1/2 → 2/3`。执行待办的 `round` 指 executionRound。验收接口的 `round` 只指验收轮次。重交后返工以最新登记的交付为基线，不能把外部内容记为模型写入。验收版本判重、返工排队、切换当前执行轮次及决定版本、复制绑定和记录基线事件共用事务。新绑定继承会话、游标、工作根身份、冻结策略和调试限制，清空前轮等待、提交号、计时与用量。基线逐项保留前次验收轮次、来源和文件摘要。首次启动前再比对必交文件。兼容提交、内部规范任务可以没有验收行。

## 3. 原子操作和崩溃恢复

1. **受理**。先解析最终 agent、项目和规范版本，完成策略交叉校验、预设指纹和附件归属核对。事务中再查版本，写入整批任务、依赖、绑定、草稿状态、附件、验收及初始事件，全部成功才可调度。取到执行位后、任何工具之前登记文件基线，失败不得放行工具。规范修订用独立任务和预算，同一 scope 只有一个活跃写者。
2. **启动**。在 `StartRunTx` 同一事务分配代次、绑定 runId 和 attempt，持久化稳定提交号、预算和时限。先验证前代进程树已收回。新进程必须通过握手后才能领取许可。SDK 新会话引用落库后再 ack。以 runId、代次、绑定和停止标志作为运行写入前提，旧运行只允许补齐自身未决证据。
3. **预扣**。调度器事务按业务键查重，核对动作指纹、授权、当前版本及余额，原子写预扣记录、累计计数、事件和工具意图，随后才回许可。模型向量 `(1,0,0)`，实际执行的工具 `(0,1,0)`，调试 `(0,1,1)`。未批准、硬拒绝、仅登记问题、重复帧不扣。预扣后崩溃保守保留计数，不退款，不发第二次许可；能证明未执行才可在新代次重新核权并接管原意图且不再扣。额度不足的已发请求仍计数。历史 token 仅按网关中唯一调用累计，不能用预扣数代替。
4. **审批和执行**。决定先查 requestId，再校验待办版本与目标，写入决定、失效标志、待办计数与任务迁移。批量待办全部已决才可排队。一次许可在登记工具意图时消费，重放只读已存结果。预算不足的拒绝仅记录待办与事件，不占成功预扣唯一键。相同请求号重放仍返回原拒绝，追加后用新请求号和原动作键再核权。预扣被拒时保留未执行事实和待处理动作，不消费写许可，恢复必须重新核权。文件提交前再次验证停止、根与目标，提交后回读持久化结果，再回工具响应。文件系统不与 SQLite 共享事务，按[五个窗口](contracts/execution.md)处理。
5. **计时**。按单调时钟计算每个活动段，进程启动至回收与在途工具结束取并集，防止并行重复计时。在运行中至少每秒固化一次累计值，正常停止补齐尾段。每次启动按最新 agent 时限扣除已用量，非正余额直接裁决超时。异常退出有可信退出时间则补齐，缺失时保留最后可信下界并停在待核对，不把离线时长算入。核对时用户确认采用展示的下界或取消，记录可能遗漏的区间。超时不得借审批恢复绕过。
6. **收尾**。以 `run_id` 条件更新尚未结束的运行，原子保存 token、任务迁移、绑定与交付证据、验收登记或待办、善后记录。计费关联尚未核实时先核对，禁止把未知记为零。后续按业务键先执行归档及规范回调，再发布状态通知并重算依赖。重启先恢复未决意图和待办，再补未确认的善后。已开始且无法确认结果的验收按 004 标为中断，由用户决定重跑。
7. **事件**。变更与事件在同一事务把任务 lastSeq 加 1，首条为 1。回滚不占号。快照与 lastSeq 同一读事务。清理只删连续前缀，同事务把 minAfter 设为最后删除的序号。保留原始来源去重水位，不因新轮次、换进程或清理而归零。
8. **留存**。脱敏进度沿用日志保留期。未终结、等待验收、可返工或仍可修订的共享会话不自动清除。最后引用结束后默认按日志保留期清理私有会话，界面显示截止日或保护原因。显式清除仅对无活跃引用的终态 scope 开放，先登记待清除、停止新续接、删除指定 scope 内容、核对后留墓碑；失败可重试。保留脱敏事实和必要决策，禁止清理工作目录、其他 scope 或当前核对所需状态。

### 3.1 T510 · 事件和待办的读取与清理（迁移 018）

- [T510 查询契约](contracts/t510.md)复用 011 的 `worker_tasks`、`worker_bindings` 和 `worker_events`。按当前轮次关联，`pending=1`、任务已暂停、当前绑定有等待原因三者一致。待办产生、解除、取消、换轮与恢复须在状态事务内同步该标记。计数与分页使用同一筛选，禁止按待办行数重复计算任务。
- `min_after` 是最后删除的序号，初值 0。首条可读事件的序号为 `min_after + 1`。以此解释 011 中「第一个仍保留的序号」的旧注释，不改已发迁移。始终满足 `0 ≤ min_after ≤ last_seq`。清空后两者相等，下一条仍按 `last_seq + 1` 追加。分页边界与事件行同一读事务取得。清理只删除超过日志保留期的连续前缀，遇到未过期事件即止。
- 清理事件前，必须保证恢复、去重、待办与核对不依赖将删除的事件。特别核对 [activeLowerBound](../../internal/scheduler/managed_decide.go) 读取活动时长下界的路径。下界应随当前待核对事实独立保存和解除，旧库未转存前保护相应事件。超过 2000 条、清理前缀或重启后仍需给出同一下界，不得从其他轮次补值。动作、审批、预算、验收与已处理来源游标均独立保留。

### 3.2 T510 · 私有会话的留存与清除（迁移 018）

1. 以 TGW 分配的 `(agent_id,scope_id)` 归并所有轮次和共享规范任务。持久化最后引用结束时刻、清除状态、失败原因及完成时刻。所需新表或列用 T509 后的增量迁移。历史无绑定或未建立会话不补造引用。无法核实归属时只显示保护原因，不猜路径删除。
2. 任一引用未终结、有在途进程或工具、等待决定或核对、验收未结或可返工，均受保护。规范生成和修订共用的目录还要核对项目、规范与 agent，仍能从该会话发起修订时保留。只看当前任务完成或规范已确认不足以解除保护。最后一项保护解除后，以解除时间加当前 `logRetentionDays` 计算截止时间。自动清理沿用日志清理周期，每次重新检查引用，手动确认可提前清除符合条件的终态会话。
3. 手动请求先按 `worker_decisions(task_id,request_id)` 判重，动作名为 `clear_session`。首次受理在同一事务核对轮次、决定版本和全部引用，登记清除中、决定和脱敏事件，更新受影响任务的可用动作与版本。自动清理共用同一归属核验与状态转换。重试、修订、返工及启动也须在取得引用时检查该状态，并发时只允许一方取得使用或清除资格。
4. 提交后才在事务外操作文件。只处理经核实的数据根下该 agent 的指定 scope，拒绝链接、重解析点、根替换和目录越界。禁止信任客户端路径或直接按库内绝对路径递归删除。确认目标已清除后再提交墓碑，使旧引用不可续接，通知所有受影响任务。禁止删除工作区、规范、其他 scope、项目记忆、验收和必要的脱敏证据。
5. 删除失败保留失败状态和脱敏原因，禁止续接可能残缺的会话。显式重试用新请求号并重新核对归属。重启先恢复已登记的清除，覆盖「登记后未删」与「已删未记完成」两种窗口。重复请求不得删除后续会话。清除后若旧任务再请求恢复，按 FR-512 核对已有副作用，禁止静默重做。

## 4. 迁移验证

升级前对同一隔离副本记录表行数、排序后的主键与引用、历史记录摘要及自增序列。按[方案第 5 节](plan.md)实施并核对。分别在复制、换列、索引重建、提交前中断，旧库可复开或从一致备份恢复，不能降级使用半份数据。对真实旧库只使用脱敏可复现的测试副本，测试不得读取使用者运行数据。

`010_openworker_kind.sql` 额外逐项断言（[方案第 5 节](plan.md)记录了实测依据）：

- `agent_profiles` 的行数、每行的 `id / kind / name` 及其余各列值（含密文列）与升级前相同；自增序列接续，新行编号从原最大值加 1 起。
- `agent_tiers`、`projects.default_agent_id`、`task_drafts.agent_id` 的行数与引用与升级前相同。
- `kind` 接受 `openworker`，仍拒绝未知取值；`max_run_ms`、`max_concurrent` 的 CHECK 与 `name` 唯一约束仍生效。
- 删除对外 Key 时 `key_id` 置空；删除 agent 时 `agent_tiers` 级联删除、`projects` 与 `task_drafts` 的引用置空。
- 升级后 `PRAGMA foreign_keys` 为 1，`foreign_key_check` 零违规。

`worker_*` 表的迁移在 T505 起的各自任务里按同一格式补充断言。

`011_worker_tables.sql`（T505，2026-12-21）的逐项断言，由 [store.TestMigration011WorkerTables](../../internal/store/migrate011_test.go) 承担，升级路径（先迁移到 010 再到 011）由 [store.TestMigration010WidensAgentKind](../../internal/store/migrate010_test.go) 与 `TestMigration004UpgradesFromV01` 覆盖：

| 断言 | 结果 |
| --- | --- |
| 代次跨启动递增：`StartWorkerRunTx` 首次返回 `1/1`，第二次返回 2；绑定与运行记录随之建立 | 通过 |
| `worker_runs` 的 `(task_id, generation)` 唯一、`run_id` 引用 `task_runs` | 通过（同代第二条被 UNIQUE 拒绝；`run_id` 不存在被外键拒绝） |
| `worker_bindings` 的主键 `(task_id, execution_round)`；`has_session` 只能 0/1 | 通过 |
| `worker_runs` 的 `end_status` 与 `settle_state` 的 CHECK | 通过（非法取值被拒） |
| 事件序号由 store 分配且单调（首条为 1）；未登记的 `kind` 被拒 | 通过 |
| 提交号的主键 `(scope_id, session_id, submission_id)`；`ON CONFLICT` 更新状态与 turnId | 通过 |
| 删除任务时五张表级联删除 | 通过 |
| `PRAGMA foreign_keys` 为 1，`foreign_key_check` 零违规 | 通过 |
| `FinishWorkerRunTx` 只在 `pending` 状态下生效一次（以第一次为准） | 通过 |
| `UpdateWorkerRunTx` 的合并语义；记录不存在报 `ErrWorkerConflict` | 通过 |

`012_worker_budget.sql`（T505b，2026-12-23 定稿）增加预扣与计时需要的表和列。第 3 节第 3 条（预扣）与第 5 条（计时）的持久状态都在这里；契约[第 9 节](contracts/execution.md)是它的实施细则。

| 对象 | 内容 |
| --- | --- |
| `worker_reservations`（新表） | 主键 `(task_id, execution_round, kind, operation_id)`，引用绑定与发起运行（`run_id` 引用 `task_runs`）。`kind` 取 `model / tool / debug`；`operation_id` 是业务键（模型请求是引擎一次发送的稳定 ID，工具是动作键）。参数指纹、扣减向量 `model / tool / debug`、预算版本、`allowed`、`reason`、创建时间。没有负数：三项都 `CHECK (>= 0)` |
| `worker_decisions`（新表） | 主键 `(task_id, request_id)`，跨轮次唯一：交互、追加、撤权和清除请求共用判重域。动作、规范化请求摘要、轮次与版本、响应状态、脱敏结果、创建时间。T505b 只写入 `extend_budget` |
| `worker_bindings`（加列） | 预算总额 `budget_model / budget_tool / budget_debug`、已用量 `used_model / used_tool / used_debug`、预算版本 `budget_version`、活动毫秒 `active_ms`、尝试编号 `attempt` |
| `worker_runs`（加列） | `active_ms`：这一代进程的活动时长（运行中每秒固化，回收时补齐尾段） |

`013_worker_usage.sql`（T505b，2026-12-23 定稿）增加按轮次的用量与逐条对账要的列（第 3 节第 6 条收尾；实施细则在契约[9.7](contracts/execution.md)）。

| 对象 | 内容 |
| --- | --- |
| `worker_bindings`（加列） | 当前轮的用量 `input_tokens / output_tokens`（只累计已核实的代）与 `usage_unverified`（这一轮里有几代的用量未核实；大于 0 表示轮次用量不完整，要核对）。三列默认 0、`CHECK (>= 0)` |
| `worker_runs`（加列） | 这一代的对账事实：`reserved_count`（这一代的允许预扣数）、`call_count`（这一代的网关调用数）、`usage_reconcile`（`''` 未对账 / `ok` / `defect`） |

`014_worker_tools.sql`（T506，2026-12-24 定稿）增加应用工具要的策略、基线、待办与动作（第 1 节的 `worker_interactions` 与 `worker_actions`）。实施细则在契约[第 10 节](contracts/execution.md)，列的语义在那里逐项说明。

| 对象 | 内容 |
| --- | --- |
| `worker_bindings`（加列） | 冻结的策略 `policy`（规范 JSON 文本，`''` 表示 T506 之前提交、按默认策略执行）、`policy_digest`、`policy_version`（≥1，T506 恒为 1）、`work_root`、首次启动时的工作根身份 `root_identity`、必交物基线 `baseline`（JSON 文本，`''` 未冻结）与 `baseline_at`（0 未冻结） |
| `worker_interactions`（新表） | 主键 `(task_id, execution_round, interaction_id)`；部分唯一索引 `(task_id, execution_round, sdk_interaction_id) WHERE sdk_interaction_id <> ''`（没有 SDK 号的待办不参与）。待办号、SDK 交互号、会话、回合、提出待办的那一代 `run_id`；`kind` 取 `approval / question / safety`；工具、规范化参数摘要、策略版本、工作根身份、规范目标 `target`、写前与拟写摘要、脱敏预览；`decision` 取 `'' / approve_once / deny / suspend / answer`；`authorization_id`、`decision_at`、`delivered`、`consumed` 只能是 0/1；`expire_reason` |
| `worker_actions`（新表） | 主键 `(task_id, execution_round, scope_id, session_id, turn_id, call_id)`；部分唯一索引 `(task_id, authorization_id) WHERE authorization_id <> ''`（一份授权至多一条意图；没有授权号的动作不参与；非应用工具的动作不写这张表）。引用待办（`interaction_id`）、执行它的运行与代次；工具、规范化参数摘要、策略版本、规范目标 `target`、变更类型 `change`（`'' / create / modify`）；`status` 取 `denied / running / confirmed / failed / unknown`；写前身份与摘要、预期写后摘要 `expected_digest`、实际写后摘要 `after_digest`、`result_code`、`result_summary`、脱敏差异 `diff` |

下面是迁移测试逐项断言的内容与结果（2026-12-23），由 [store.TestMigration012WorkerBudget](../../internal/store/worker_budget_test.go) 承担。升级路径的做法与 010 的测试相同：先让全部迁移跑完，再把库还原成 011 的结构（删 012 与 013 的新表与新列、删登记），用 011 的列灌入两个任务的数据，关闭后重新打开触发 012 与 013。

| 断言 | 结果 |
| --- | --- |
| 升级到 012 后，011 建立的五张表的行数、主键与引用不变；`worker_bindings` 与 `worker_runs` 的旧行在新列上取默认值（预算 0、已用量 0、预算版本 0、`active_ms` 0） | 通过（五张表共 15 条快照逐条相同；旧绑定行的九个新列是 0/0/0、0/0/0、0、0，尝试编号 1；旧运行记录 `active_ms` 0） |
| `worker_reservations` 的主键 `(task_id, execution_round, kind, operation_id)`：同一业务键的第二条插入被拒绝 | 通过（第二条被拒；种类不同的另一条可以写入） |
| `worker_reservations.run_id` 引用 `task_runs`，`task_id` 引用 `tasks`；删除任务时级联删除 | 通过（`run_id` 不存在被外键拒绝；级联见下） |
| `worker_reservations` 的三项扣减与 `worker_bindings` 的三项已用量、总额都拒绝负数 | 通过（另外核对了 `active_ms`、`worker_runs.active_ms` 拒绝负数，尝试编号不能为 0，`kind` 与 `allowed` 只能取规定值） |
| `worker_decisions` 的主键 `(task_id, request_id)`：同一请求号跨轮次也只允许一行 | 通过（换了轮次仍被拒；另一个任务可以用同一个请求号） |
| 删除任务时 `worker_reservations` 与 `worker_decisions` 级联删除 | 通过（七张 `worker_*` 表里该任务的行都是 0；另一个任务的决定保留） |
| `PRAGMA foreign_keys` 为 1，`foreign_key_check` 零违规 | 通过 |

存储层的行为（[契约第 9 节](contracts/execution.md)的 9.5 到 9.7），同一个测试文件里逐条断言：

| 行为 | 测试 | 结果 |
| --- | --- | --- |
| 这一轮还没有分配预算时预扣不许可、不写预扣记录；分配第一份 32 / 64 / 3 后重复分配不叠加 | `TestWorkerBudgetAllocateAndReserve` | 通过 |
| 模型请求 `(1,0,0)`：32 次用满后第 33 次被拒，原因写明是模型预算，不扣、不写预扣记录；工具 `(0,1,0)` 与调试 `(0,1,1)` 各用自己的余额（调试 3 份，第 4 次被拒） | `TestWorkerBudgetAllocateAndReserve` | 通过 |
| 重放同一个业务键读回原来的允许，不重新扣减、不新建记录；同操作号带着不同参数或不同运行是冲突，不是重放 | `TestWorkerBudgetReserveReplay` | 通过 |
| 扣减向量全为 0 或为负在入口被拒（零向量会是一次不计数的许可） | `TestWorkerBudgetReserveReplay` | 通过 |
| 追加预算：版本过期是冲突且不写决定；首次追加三项总额各加一份、版本加 1、已用量不变；同请求号同内容返回原结果不叠加；同请求号不同内容是冲突；追加后被拒过的操作号可以重新预扣 | `TestWorkerBudgetExtend` | 通过 |
| 活动毫秒只增不减：迟到的旧值不回退、不重复计；这一代的值与这一轮的累计（跨代相加）都对 | `TestWorkerActiveMsIsMonotonic` | 通过 |
| 两个事务抢最后一份预算，只有一个许可，已用量是 1 | `TestWorkerBudgetReserveRace` | 通过 |
| 迁移 013：旧绑定与旧运行记录的新列取默认值（用量 0、未核实 0、对账数 0、对账结论空串），升级前的列不变；用量与对账数拒绝负数，`usage_reconcile` 只取空串、`ok`、`defect` | `TestMigration013WorkerUsage` | 通过 |
| 轮次用量只累计已核实的代；未核实的一代不写进累计（不把未知记为零）、只把未核实的代数加一；负数被拒且不改动库里的数；新一轮的绑定行从零计、旧轮封存 | `TestWorkerUsageAccumulates` | 通过 |
| 关联不明的调用只数这个 Key 在时间窗内、没有执行标识、非探活的调用（窗口含端点）；别的 Key、窗口外、探活与已有执行标识的不算 | `TestCountUnassociatedCalls` | 通过 |

调度器一侧（[internal/scheduler/managed_usage_test.go](../../internal/scheduler/managed_usage_test.go)、`managed_timing_test.go`）对计时（9.6）与对账（9.7）的断言，2026-12-23 全部通过：

| 行为 | 测试 | 结果 |
| --- | --- | --- |
| 运行中每秒固化活动毫秒（这一代与当前尝试的累计），回收时补齐尾段 | `TestManagedActiveMsPersistedWhileRunning` | 通过 |
| 受管超时看单调截止；超时的自动重试是新尝试（`attempt` 加一、活动毫秒归零、预算继承）；第二次超时转失败 | `TestManagedTimeoutUsesMonoDeadlineAndNewAttemptResetsActive` | 通过 |
| 暂停再继续沿用同一尝试与剩余时限（已用 4000、剩余 6000）；超时后的自动重试才归零 | `TestManagedResumeKeepsActiveMsAndRemainingTime` | 通过 |
| 启动时剩余时限非正（上限被调到低于已用）：不启动进程、直接按超时裁决；重试是新尝试 | `TestManagedRemainingTimeExhaustedDoesNotLaunch` | 通过 |
| SC-511 的计时断言——假时钟设置 60 秒，运行 20 秒、等待 10 分钟、再运行 40 秒后超时：等待不计时，继续后沿用剩余时限，超时后的自动重试是新尝试 | `TestManagedTimingMatchesSC511Timeline` | 通过 |
| 重启恢复：`reaped_at` 为空 → 保留下界、停在待核对（等待连接 reconcile、事件写下界与未计入的离线区间、不重启宿主） | `TestManagedRecoverWithoutReapedParksAtReconcile` | 通过 |
| 重启恢复：`reaped_at` 非空，无终帧、无不明动作且用量正常，补齐尾段并按重启回排队（同一尝试） | `TestManagedRecoverReapedRunRefillsTailAndRequeues` | 通过 |
| 重启恢复：已回收并收到完成帧但未裁决，收尾 reconcile，增加决定版本，已核实的用量或未核实的代数只记一次，不附计时下界 | `TestManagedRecoverCompletedBeforeSettlement`、`TestV4DrillManagedCrashWindows` | 通过 |
| 对账计数：两次预扣没有网关记录 → ok（unsent 2，预扣保留）；结论写进运行记录与 run_end 事件 | `TestManagedUsageReconcileCountsReservationsAndCalls` | 通过 |
| 网关有记录没有预扣（泄漏）→ 进核对、轮次用量不累计（未核实加一）、任务级 tokens 照旧按调用记录汇总 | `TestManagedUsageLeakGoesToReconcile` | 通过 |
| 执行期间这个 Key 有调用没有归属到任何执行 → 计费关联尚未核实，进核对 | `TestManagedUsageUnassociatedCallGoesToReconcile` | 通过 |
| 有停止原因时按停止原因迁移（取消），对账缺陷写进这一代的说明、运行记录与事件 | `TestManagedUsageLeakWithStopKeepsStopVerdict` | 通过 |
| 同一轮两代核实的用量累加到轮次用量（任务级与轮次一致） | `TestManagedUsageAccumulatesAcrossGenerations` | 通过 |

### 015_worker_debug_checks.sql（T506a，契约第 11 节）

在 013、014 之上加两列：

| 表（加列） | 变化 |
| --- | --- |
| `worker_bindings` | `debug_checks TEXT NOT NULL DEFAULT ''`：受理时冻结的调试清单（规范 JSON：固定程序与摘要、固定文件、可变路径、全量快照清单，契约 11.2）。`''` 表示没有调试授权 |
| `worker_actions` | `resolved_by TEXT NOT NULL DEFAULT ''`：消解这条失败回执的后续成功动作的键 `session/turn/call`（契约 11.4）；`''` 未消解 |
| `task_acceptance` | `locks TEXT NOT NULL DEFAULT ''`：受管任务的正式验收在提交时锁定的检查事实（JSON 数组 `[{id, program, programDigest, protected:[{path, digest}]}]`，契约 11.5）；`''` 表示没有锁定（既有 agent 的任务） |

- 新列有测试：`TestMigration015WorkerDebugChecks`（升级前的绑定、动作与验收行不变、默认值、回退清单，调试清单与锁定事实的读写）。
- 调试清单只存摘要与路径，不存检查进程的输出与报告正文。
- 消解证据的写入与判定有测试：`TestManagedCheckFailureIsResolvedByPassingRetestOnFinalVersion`、`TestManagedCheckRetestNotOnFinalVersionStaysUnresolved`、`TestManagedToolFailedWriteBlocksSuccessUntilResolved`。
- 正式验收的锁定与调试授权互相独立：`locks` 覆盖验收计划里的每一项自动检查，与 `debug_checks` 是否勾选无关；两个字段都不存检查进程的输出与报告正文。
- 预扣记录 `kind = 'debug'`（向量 `(0,1,1)`）沿用 `worker_reservations` 与 012 的约束，不加表。

### 016_worker_decisions.sql（T507，契约第 12 节）

在 015 之上加列，不加表：

| 表（加列） | 变化 |
| --- | --- |
| `worker_tasks` | `version INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1)`：任务级决定版本（契约 12.1），只在策略、待办或可用动作变化时加 1 |
| `worker_interactions` | `question TEXT NOT NULL DEFAULT ''`、`options TEXT NOT NULL DEFAULT '[]'`：提问的脱敏问题与选项（JSON 数组）；`answer_enc TEXT NOT NULL DEFAULT ''`：答复正文（加密），确认投递或作废后清除（契约 12.4） |
| `worker_actions` | `reconciled TEXT NOT NULL DEFAULT '' CHECK (reconciled IN ('', 'keep', 'replan'))`：核对结论（契约 12.7） |
| `worker_bindings` | `replan_goal TEXT NOT NULL DEFAULT ''`：重新规划时使用者写的剩余目标（契约 12.7），下一次启动取走后清空 |

- `worker_decisions` 的 `action` 在 `extend_budget` 之外增加 `approve_once / deny / answer / reconcile / restrict`，判重域不变（`(task_id, request_id)`）。
- `worker_actions.result_code = 'user_denied'` 标记使用者的拒绝（契约 12.3 的等价判定按工具、规范目标与预期写后摘要查这一行）。
- `worker_tasks.pending` 在任务已暂停且绑定有等待连接时置 1，否则置 0（契约 12.1）。
- 新列只存脱敏内容：问题摘要与选项按既有脱敏规则处理，答复正文加密，其余列都不含原文。

### 017_worker_draft_version.sql（T509）

沿用 010 的 `task_drafts.execution` 记录草稿策略，SQL 列中的 JSON `null` 表示未覆盖。新增可空的 `spec_gen_task_id`，从受管规范拆出的草稿记录本次确认的生成或修订任务号，旧草稿与普通来源保持 NULL。它是版本标识，不能因旧任务删除而自动置空。确认、拆队列和整批提交分别在写入时复核规范状态与生成任务号。已经修订或脱离规范的旧版本草稿需重新生成，不能自动改绑。

### 018_worker_session_retention.sql（T510，数据模型 3.1、3.2）

在 017 之上加一列、一张表：

| 表 | 变化 |
| --- | --- |
| `worker_bindings` | `active_lower_bound_ms INTEGER`（可空）：当前待核对里未核实的活动时长下界（契约 9.6、12.7）。重启时进程未回收的记录写入，核对结清（keep 确认或 replan）后清空。旧库没有这一列值时，清理前把相应 `stop` 事件里的 `activeLowerBoundMs` 转存到这里；未转存前保护该事件不被清理 |
| `worker_sessions` | 主键 `(agent_id, scope_id)`。`state`：`active`（受保护）、`retained`（最后引用已结束，等保留期）、`clearing`（已登记清除，文件操作中）、`failed`（清除失败，可重试）、`cleared`（已清除的墓碑）。`released_at` 是最后一次保护解除的时刻（未结束为 0），`fail_reason` 是脱敏失败原因，`clear_requested_at`、`cleared_at`、`request_id` 记录清除请求与完成时刻。`updated_at` 为最后更新时间 |

- 引用按 `(agent_id, scope_id)` 归并该 agent 下同一 scope 的全部轮次与共享规范任务，只算已建立会话的绑定（`has_session = 1` 且 `session_id <> ''`）；未建立会话的绑定不补造引用。任务未终结、有在途运行（`worker_runs.settle_state = 'pending'`）、验收存在且状态不是 `passed`、规范会话仍可修订（同一项目、规范与已启用 agent 仍在）都算保护。共享规范 scope 的 `spec-<项目>-<规范>-<agent>` 由项目、规范与 agent 三项核对。
- 保护解除后在 `worker_sessions` 记下 `released_at` 与 `retained`；到期时刻 = `released_at` + 当前 `logRetentionDays`。显式清除请求与自动清理共用同一归属核验与状态转换：先登记 `clearing`，事务外删除 `<数据根>/agents/openworker/<agent_id>/<scope_id>`，成功后提交 `cleared` 墓碑，失败记 `failed` 与原因。`clearing`、`cleared` 与 `failed` 的 scope 禁止续接。
- 自动清理沿用日志清理周期（`cmd/tgw` 的保留期循环），每次重新检查引用；显式清除走 `worker_decisions` 的 `clear_session` 判重域（与决定共用 `(task_id, request_id)`）。

## 5. T511 · 资料授权和回执（迁移 019）

以下是[资料契约](contracts/t511.md)所需的持久化增量，已由 `019_worker_context.sql` 建表并在 `internal/store/worker_context.go` 读写（T511，2026-12-25）。保留 003 的 `task_attachments` 和知识库作为原始数据来源。禁止用 `task_attachments.task_id` 代替授权，禁止从已有附件关系或项目默认值补授权。旧任务与无资料任务保持原始规范策略 v1 和原摘要。

| 载体 | 约束和内容 |
| --- | --- |
| `task_drafts` | 增加 `attachment_ids`，JSON `null` 表示尚未选择，`[]` 表示显式无附件，其他值为排序后的唯一正整数数组。草稿 `execution` 保存显式知识库选择。修订、清空和预览遵守草稿版本约束 |
| `worker_bindings` | 每一 `(task_id,execution_round)` 新增 `context_policy` 和 `context_digest`。未授权时初始为空。有授权时保存格式版本、项目 ID 与 UUID、附件编号及内容版本、知识库开关、范围及已确认的服务配置指纹。服务指纹覆盖规范化目标地址和模型，不含凭据。撤成空集也保留已收紧的版本 |
| `worker_context_attachments` | 主键 `(task_id,execution_round,attachment_id)`，关联本轮绑定，按 `attachment_id` 建查保护引用的索引。保存脱敏显示名、大小、整文件摘要、冻结时的缓存根和文件身份摘要、撤销时间。历史引用不随原始附件删除而级联丢失，已删编号不能重新指向另一份资料 |
| `worker_actions` | 沿用 `(task_id,execution_round,scope_id,session_id,turn_id,call_id)`。新增 `context_receipt`，无资料时为空。保存来源标识、内容版本、分段位置或检索模式、降级原因、截断、结果摘要和生效的资料授权摘要。状态、失败码、运行归属和核销仍用原列。无正文、查询词、绝对路径、原始服务响应或访问凭据 |

### 5.1 摘要、并发与事务

1. `context_digest` 对带版本的规范 JSON 求 SHA-256，按稳定字段顺序、附件编号升序、固定范围顺序编码。授权元数据与逐项记录必须相符。单独计算，不改变 T506 的 `policy_digest`。有资料的预览摘要在 T510 原输入之外绑定资料摘要、展示文件名与大小。决定、许可与工具执行使用同一 `policy_version`，不得只比不含资料的策略摘要。
2. 将附件归属变更、受管提交和缓存清理按同一项目协调。按稳定顺序取得资源使用或清理资格，事务外安全核实文件。任务受理事务内重新检查最终执行者、草稿、附件所属与可绑定状态、预览和配置版本，按原归属条件更新且影响行数必须一致。任务、依赖、所选附件归属、本轮绑定和逐项授权一起提交。冲突则整批回滚，未选附件不得自动转正。事务外部替换由首次使用和每段读取时的再次校验拦截。
3. 首次调用在许可消费、动作意图、预算及事件提交后才可以读取或检索。外部调用使用受限的上下文和取消信号，不能阻塞调度循环。送回结果前由调度器核对当前轮次、代次、授权及动作身份，确认回执和来源同事务提交后再回包。过期或撤销只记脱敏结论，不能把旧数据交给宿主。
4. 第 10.5 节的已确认重放对资料工具另有限制。相同调用只有身份、授权和来源版本均仍有效，且能证明返回的是原结果时，才可复用本次进程内的结果。不能用当前搜索结果替代旧结果。进程丢失、原结果不可证或在途外发结果未知时停下核对，保留预扣，禁止重发、补造正文或把空串当作成功。另一次合法新调用使用新动作键和新预扣。事件清理不删除来源证据。
5. 撤权同一事务写入判重记录、逐项撤销、当前资料策略及摘要，递增 `policy_version` 和 `worker_tasks.version`，作废未消费许可，登记停止或核对及事件。重放同一决定不重复递增。不能再次使用已撤权的历史上下文。干净续作保留本轮预算、时钟和旧会话清除依据。返工新轮只继承尚有效的原授权和版本，失效时须提示处理，不能继承项目新默认。外部重交与仅重跑不建资料授权。

### 5.2 保护、清理和迁移用例

- 按任务当前有效引用和在途使用保护附件，包括排队、等待、暂停、恢复、待核对、验收未结和可返工阶段。历史轮次只读的来源回执不永久占用文件。撤权后须等旧进程与读取结束才解除相应保护。清理和获取使用资格互斥，按文件跳过，不能为了清理未保护项递归删除受保护项的父目录。重启先恢复引用再开放清理。
- 受保护文件显式删除返回冲突。缓存清理后按 003 保留缺失状态或记录已删除事实。知识库文档可照常更新或删除，旧回执继续指向旧版本，当前可用性另算。SDK 可留存经授权的回传片段，按第 3.2 节清除。禁止复制至长期记忆、检查副本或事件。失败、重启和二次清理都不得误删其他项目。
- 分别构造 003 旧库、018 有历史任务的库和空库。升级两次核对旧策略摘要、历史动作、会话引用、显式空选择、跨轮计数、外键与索引。模拟事务失败后重开，已应用迁移不得重跑，未完成迁移不得留下半份授权。用两个并发提交争用一个编号，再将清理与提交、撤销与回包交错，每次只能得到一种一致结果。T512 另做[整库升级和旧版本恢复](contracts/t512.md)。

### 5.3 实现事实（T511，2026-12-25）

- 迁移 `019_worker_context.sql` 增设：`task_drafts.attachment_ids`（`null`=尚未显式选择，`[]`=显式无附件）、`worker_bindings.context_policy/context_digest`、`worker_context_attachments`（冻结显示名、大小、整文件摘要、冻结缓存根与文件身份、撤销时间；历史回执不随附件删除级联）与 `worker_actions.context_receipt`（无正文、查询词与绝对路径）。
- 附件读取与保护都按**当前**缓存根（`Layout.CurrentTmpDir()` 的绝对路径）解析登记的相对路径；冻结时记录的缓存根只作审计与回退。每次读取先校验归属、冻结编号与版本，再用同一次安全打开核对文件身份、摘要、敏感内容与切片，不先按路径取摘要再另开文件。
- 保护 SQL 取任务当前轮（排队任务还没有 `worker_tasks` 行时按第 1 轮）：非终态、验收未通过、有在途运行或本轮存在 pending 运行的资料动作都保护附件；撤销后仍保护到在途运行收尾。清理按文件跳过受保护项，不递归删除其父目录；显式删除返回 409 `attachment_in_use`。
- 收紧权限：`ExecutionRestrict` 新增顶层 `attachmentIds`（省略保持、`[]` 撤掉、只接受子集）与显式 `execution.allowKnowledge:false`（Go 结构体的 `omitempty` 不写 false，线上请求须显式携带）；`RestrictHash` 在无 T511 字段时保持原编码，带字段时改用 `"context\x00"` 前缀的新编码，旧策略摘要不变。没有会话、未在运行且本轮没有任何资料动作时只更新授权，不必重新规划；否则停在待核对，只能重新规划到干净会话或取消。
- 旧草稿（`task_drafts.attachment_ids` 为 `NULL`）若已有草稿绑定的附件，受管调度前必须显式保存选择（或空数组），不补授权；草稿保存的 `execution` 保留显式 `allowKnowledge`。返工只继承新轮次仍有效的原授权与版本；原授权失效或附件已被移除时提示处理，不继承项目新默认。
