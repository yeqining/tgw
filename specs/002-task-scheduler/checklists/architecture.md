# 架构质量清单：长任务调度平台——把 agent 当作可调度的执行单元

**Purpose**: 实现之后，逐条复核 [plan.md](../plan.md) 的 Constitution Check——宪章的每一条在 v0.2 里是否仍然成立、证据在哪里
**Created**: 2026-12-13（任务 T165）
**Feature**: [spec.md](../spec.md)

本清单回答的是「**实现是否守住了宪章与技术计划的结构决定**」。功能需求与成功标准的证据在 [requirements.md](requirements.md)，
这里不重复，只引用测试名。

标记的含义：

- `[x]` 成立：有证据。
- `[~]` 基本成立：主体成立，但有一条明确的边界没有守住或没有证据，写在条目里。
- `[ ]` 不成立。

宪章原文在 [`.specify/memory/constitution.md`](../../../.specify/memory/constitution.md)。

## 一、宪章五原则

### I. 密钥不出本机 — `[~]` 基本成立

计划里的承诺：agent 用的对外 Key 只在创建时展示一次；启动 agent 进程时 Key 经环境变量传入子进程，不进任务、执行记录、agent 输出与日志；
提示词里的 Key 以掩码替代；监听地址沿用 v0.1 的默认回环。

实现之后的证据：

- **Key 只进环境变量，不进命令行**：`agent` 包的两个适配器把 Key 放进环境变量
  （Claude Code 用 `ANTHROPIC_AUTH_TOKEN`，Codex 用 `TGW_AGENT_KEY`），启动命令行里没有它。
- **Key 只展示一次**：看板 `agents.test.tsx`「启用成功后只在对话框里显示一次 Key 明文，可复制；关闭后明文离开页面（规格 FR-105）」；
  接口层 `V2AgentsLifecycle`。
- **落库前掩码**：`store.TestCreateTaskMasksKeyOnWrite`（标题、任务描述、完整提示词三列）；
  agent 输出 `V2TaskAPIDetail`；提示词 `scheduler.TestBuildPromptNoSpecAndKeyMask`。
- **13 个任务相关接口的原始响应体**：`V2TaskAPINoKeyLeak`，用的是 agent 的真实 Key。
- **网关响应方向**：v0.1 的 `TestNoCredentialLeak`（`/v1/chat/completions`）与 v0.2 新增的 `TestV2ResponsesNoCredentialLeak`
  （`/v1/responses`，OpenAI 与 Anthropic 两种上游）。后者还核对发往上游的凭据头正是上游自己的凭据、从不是对外 Key。
- **可用性类错误由网关统一生成、不带上游信息**：`TestV2ResponsesGatewayErrors`（502、503 的错误体是 TGW 自己的文案）；
  上面的两个凭据不泄露用例还断言响应里没有上游地址与上游自己的错误文案。
- **调用方请求引起的错误保留上游的错误类型与文案**（宪章 I 第四句）：`TestV2ResponsesStreamOptionsRetryGivesUp`——
  跨协议重发后上游仍以 400 拒绝，响应里保留**最后一次**上游的错误文案（`max_tokens is too large`），以 Responses 错误体返回，
  调用记录记为调用方错误。
- **默认只监听回环**：沿用 v0.1，v0.2 没有改监听代码。

**没有守住或没有证据的部分**：

1. **上游凭据会不会出现在任务记录里——没有测试**（规格 FR-137 的后半句）。
   `model.MaskKeyInText` 只认对外 Key 的固定形态，上游 Key 没有固定形态，无法靠格式识别，所以没有做掩码。
   目前靠架构保证：上游凭据只在 TGW 进程内解密使用，agent 子进程拿不到它，数据目录里是密文。
   这是「靠设计避免」而不是「靠测试守住」——将来若有人让 agent 进程能读到上游凭据，不会有测试变红。
2. **`/v1/messages` 与 `/v1/chat/completions` 入站到 Responses 上游的组合不存在**（v0.2 只加了 Responses 入站，没有 Responses 上游），所以没有对应的泄露面。

### II. 故障切换对调用方透明 — `[x]` 成立

计划里的承诺：agent 的调用仍走 v0.1 的转发路径，本计划不改转发逻辑；调度器只读取切换后的最终调用结果。

实现之后的证据：

- **转发路径未改**：v0.1 的故障演练（`tests/drill` 的 `TestS2SwitchAndFailover`、`TestS6MidstreamFailure`、`TestS7AllDown`、
  `TestSC001FailoverSuccessRate`）在 2026-12-13 的 `-WithDrill` 全量运行里仍然通过。
- **新端点上的透明性**：`TestV2ResponsesFailoverBeforeContent`（首个内容事件之前失败，切换到另一个成员，调用方收到的响应完整）、
  `TestV2ResponsesMidstreamDisconnect`（已经输出内容后失败，以 Responses 约定的错误形式结束，不重放）、
  `TestV2ResponsesInbandError`（上游在流里报错：还没输出时切换到另一个成员，已经输出时同上）、
  `TestV2ResponsesStreamOptionsRetry`（上游拒绝 `stream_options` 时去掉它重发成功）、
  `TestV2ResponsesSessionAffinity`（带会话标识的连续请求落到同一个成员）。
- **切换可追溯**：调用记录带每次尝试的成员、结果与耗时（看板 `calls.test.tsx`「每条记录直接显示入站协议、是否转换、是否切换与每次尝试的成员、结果与耗时」）。
- **调度器只读调用结果**：`scheduler` 包不 import `gateway`；它通过 `store.CallsForRun` 读一次执行的全部调用记录（`TestV2TaskRunCallsForRun`）。
- **agent 看不到切换**：真实 Codex 经 TGW 打假上游的演练 `TestV2DrillCodex`，两种上游协议下都正常完成。

### III. 上架与下架只依据证据 — `[x]` 成立

计划里的承诺：不改健康状态机；调度器通过网关调用记录的 `outcome` 得知「组内无可用成员」，不自行判断上游健康。

实现之后的证据：

- **健康状态机未改**：v0.1 的上架下架演练（`TestS3Recovery`、`TestS4ManualPin`、`TestS5RateLimitAndQuota`）在全量运行里仍然通过。
- **调度器不判断上游健康，只分类调用结果**：`scheduler.TestClassifyTable`、`TestClassifyLastCallWinsAcrossProtocols`、
  `TestClassifySuccessDespiteQuotaSignal`、`TestClassifyStopTakesPrecedence`、`TestClassifyFakeSuccess`、`TestClassifyStartFailed`；
  集成 `V2QuotaClassification`。
- **调度器不读写阈值、不直接下架上游**：它对额度不足的反应是「把任务置为等待额度，到点重试」（`TestRetryEntersWaiting`、`V2HarnessQuotaRejected`），
  上游的下架与恢复仍完全由 v0.1 的健康判定负责。

### IV. 阈值计数精确且持久 — `[~]` 基本成立（有一处已知限制）

计划里的承诺：不改阈值引擎；每个 agent 一个对外 Key，父、子两档共用它；某一档的用量按调用记录的 `token_group_id` 归集；
调度器只读调用记录，不读写阈值。阈值按 Key 生效、无法只限一档，是已知限制。

实现之后的证据：

- **阈值引擎未改**：v0.1 的阈值演练（`TestS8Threshold`、`TestSC004ConcurrentLastQuota`、`TestSC005WindowReset`）在全量运行里仍然通过。
- **调度器不读写阈值**：`scheduler` 包里没有对阈值接口的调用；它只从调用记录里读 `OutcomeRejectedThreshold`。
- **阈值拒绝不发往上游**：`TestV2ResponsesGatewayErrors` 断言被阈值拒绝后上游收到的请求数没有增加、调用记录的尝试列表为空。
- **父、子两档用量各归各组**：演练 `TestV2DrillSC116DualTierRouting`（仅 Claude Code）。

**已知限制（规格 Assumptions 已写明，不是缺陷）**：

- 阈值按 Key 生效，不分档。父、子两档共用一把 Key，所以不能只限其中一档。
- 额度不足时整个任务进入「等待额度」，不让 agent 降级到另一档继续跑。

### V. 看板是唯一的查看与操作入口 — `[x]` 成立（命令行是同一套接口的另一个客户端）

计划里的承诺：全部任务、agent、调度设置都在看板上查看和操作；命令行只是多一个提交入口，走与看板相同的 `/api` 接口，
受同一套访问保护，不另开后门。

实现之后的证据：

- **看板覆盖**：任务看板 `tasks.test.tsx`、任务详情 `taskDetail.test.tsx`、agent 配置页 `agents.test.tsx`、
  调度设置 `settings.test.tsx`、调用记录 `calls.test.tsx`、提交弹窗 `taskSubmitDrawer.test.tsx`。
  `TestTaskSpecDraftAndSave` 验证辅助起草和保存需要看板会话，组调用不借用 agent 的 Key，看板请求头不传到上游。调用来源见「无对外 Key 的 SPEC 调用显示看板来源」。输出解析仅用于显示，保留原始脱敏事件，见「优先呈现 Claude 的 502 错误，原始输出可切换」。
- **配置变更不重启即生效**：调度设置经看板接口读写（`V2ScheduleSettings`），改完立即被调度器采用——
  `V2ConcurrencyDefaultIsThree` 把并发数改为 2 之后，新提交的任务按 2 个执行位运行；
  看板 `settings.test.tsx`「保存时把界面上的秒换算成毫秒，时区与保留期原样提交」。
- **近实时反映**：`V2StreamTaskChangedOnEveryChange`、`V2StreamTaskChangedCarriesIDs`、`V2StreamTaskChangedCoalesced`；
  端到端 `web/e2e/tasks.spec.ts`（单独运行，真实浏览器里 5 秒内可见）。
- **每个状态带原因**：任务详情显示让路对象、暂停原因、重试来源（看板 `tasks.test.tsx`「显示公平性提升后的 effectivePriority，以及让路中卡片的『在给任务 #N 让路』」、
  `taskDetail.test.tsx`「事件来源为 restart 显示『重启』而非『自动重试』」「让路中的任务显示正在给哪个任务让路」）。
- **命令行不开后门**：`internal/cli/client.go` 对写操作先 `GET /api/session` 取会话凭证，再带 `X-TGW-Session` 请求头，
  与浏览器里的页面走同一套访问保护（[contracts/cli.md](../contracts/cli.md) 第 3 节与第 6 节）。
  `TestDashboardAccessProtection` 断言看板接口拒绝缺少或错误的会话凭证、跨站与跨源请求、非法 Host。
- **命令行能做的每件事看板上都能做**：命令行只有提交、列出、查看摘要、取消、跟随；改优先级、暂停、继续、重试、改并发数只在看板上。

**这一轮修掉的一处缺陷**：命令行提交后打印的「查看详情」链接原本写的是 `<地址>/#/tasks/<编号>`，而看板用的是路径路由，
`#` 之后是页内片段，浏览器打开后落在总览页，打不开那个任务——等于看板入口给了一个到不了的地址。
2026-12-13 改为路径路由 `/tasks/<编号>`，并以三处测试守住：看板 `tasks.test.tsx` 的三个路由用例、
命令行 `TestExitCodesAllContracts`（断言输出含 `/tasks/7` 且不含 `#/tasks`）、端到端 `web/e2e/tasks.spec.ts`（整页重新打开该地址直达详情）。

## 二、开发与验证流程

| 流程要求 | 结果 | 证据 |
| --- | --- | --- |
| 功能变更先更新规格，再同步计划和任务 | `[x]` | T102 的探测发现 Codex 只讲 Responses API，网关没有这个端点。处理顺序是：先在 spec.md 新增 FR-147、FR-148 → 改 plan.md 第 12 节与项目结构 → 在 tasks.md 补任务 → 再实现。没有「先写代码后补规格」的情况 |
| 用户决定变化须保留原因 | `[x]` | 暂停的适用状态（FR-117）：规格原本只写「正在执行的任务」，合同 1.5 允许四种状态。2026-12-13 请使用者裁定，按合同对齐，规格与 data-model 的迁移表都已改写并写明原因 |
| 设计依据可追溯到一手来源 | `[x]` | agent 无人值守参数、会话续接、额度不足表现、执行标识如何进入网关，依据都来自 [research/2026-12-11-probe.md](../research/2026-12-11-probe.md) 的实测（Codex 0.166.0、Claude Code 的真实命令行）。Responses 的请求体整理自 Codex 0.166.0 的真实请求 |
| 未经核实的结论明确标注 | `[x]` | research 第 6 节「尚未验证的部分」；[quickstart.md](../quickstart.md) 第 6 节逐项写明哪一项没有按规格原文重复次数；[requirements.md](requirements.md) 第四节 |
| 故障切换、上下架、阈值计数通过可重复的故障演练验证 | `[x]` | `tests/drill` 在 2026-12-13 的 `scripts/check.ps1 -WithDrill` 全量运行里通过（886 秒）。v0.1 的 13 个演练场景 + v0.2 新增的 CLI、崩溃恢复、让路、双档路由、Codex |
| 文档默认中文，保留英文术语与配置项原名 | `[x]` | spec、plan、data-model、contracts、quickstart、两份清单均为中文；`X-TGW-Task-Run`、`stream_options`、`prompt_cache_key` 等保持原名 |

## 三、技术计划里的结构决定，实现之后的核对

| plan.md 里的决定 | 实现是否遵守 | 证据 |
| --- | --- | --- |
| 调度器是唯一修改任务状态的组件；`admin` 与 `cli` 只通过 `scheduler` 暴露的方法递交变更 | 是 | `internal/admin` 与 `internal/cli` 没有直接写 `tasks` 表的状态列；变更先进调度器的事件队列再返回（`V2TaskAPISubmitAccepted` 断言 202 受理而非完成） |
| 接口响应时间不依赖调度器的忙碌程度（FR-109） | 是 | 演练 `TestV2DrillCLISubmitLatency`：执行位全满且队列 100+ 时 P95 115.57 毫秒 |
| `taskexec` 不知道任务状态机，只把进程事件报告给 `scheduler` | 是 | `internal/taskexec` 不 import `scheduler` 与 `store` |
| `gateway` 对执行标识的处理只有「读请求头、写进调用记录」，不依赖调度器 | 是 | `internal/gateway` 不 import `scheduler`；`TestV2TaskRunHeaderRecorded`、`TestV2ResponsesTaskRunHeader` |
| 任务的读写放在现有的 `store` 包里，不另拆包（五张新表与 `calls`、`issued_keys`、`settings` 同库） | 是 | `internal/store/migrations/004_tasks.sql`；`TestMigration004UpgradesFromV01` 验证从 v0.1 的库升级后旧数据保留 |
| 状态迁移与事件插入在同一个事务里完成 | 是（由签名强制） | `store` 里任务的写操作都要求调用方传入事务：`TransitionTx`、`AddTaskEventTx`、`StartRunTx`、`FinishRunTx`、`SetNextRetryTx` 等，没有可以绕开事务的单条写入口。崩溃后的状态与事件一致由 `V2RestartRunning`、`V2RestartWaitingQuota`、`V2RestartYieldingReassessed` 与演练 `TestV2DrillCrashRecover` 验证 |
| agent 的 Key 留存复用 `store.keys` 的创建逻辑 | 是 | 一个 agent 一把对外 Key，密文存在 `agent_profiles.key_secret_ct`（data-model 2.2 节） |
| `tools/fakeupstream` 不改，Responses 入站的演练里它仍扮演上游 | 是 | `TestV2DrillCodex` 用它扮演 OpenAI 与 Anthropic 两种上游 |
| v0.1 的契约文档不改，v0.2 的接口写在 `specs/002-task-scheduler/contracts/` | 是 | `git log -- specs/001-token-gateway/contracts/` 在 v0.2 的提交里没有内容改动 |

**这一轮发现并回写的一处文档不一致**：plan.md 第 122 行写「四张新表」，而同一文件第 33 行与迁移 004 实际是五张
（后来加入的 `agent_tiers`——agent 的两档配置——没有同步到这一句）。2026-12-13 已改为五张。

## 四、结构上的已知取舍（不是偏离，但评审者应知道）

1. **`store` 包同时承载 v0.1 的调用记录与 v0.2 的任务读写**，包会随功能增长变大。计划里明确选择了不拆包，理由是同库同事务与复用 Key 的创建逻辑。
2. **调度器是单 goroutine 的事件循环**。所有任务状态变更串行处理，简单且不需要锁；代价是调度器处理一个事件时其他变更要排队。
   FR-109 的实测（P95 115.57 毫秒）说明目前的规模下这不是问题。
3. **命令行「查看」只输出摘要**，完整信息仍只在看板上——这是为了不削弱「看板是唯一的查看入口」。
4. **父任务对子任务的复查靠提示词约束**（规格 Assumptions），没有程序层面的强制。

## Notes

- 本清单由实现者在任务 T165 里写成，依据是 2026-12-13 的实现状态。
- 清单里出现的测试名都对照过仓库里真实存在的函数；文档链接都核对过目标存在。
- 第一节的两个 `[~]` 不是新发现的问题：上游凭据无测试是规格 FR-137 写了而实现选择「靠架构保证」的结果；
  阈值不分档是规格 Assumptions 里写明的限制。是否接受由评审者判断。

## 2026-12-16 · 验收写入边界

[调度器](../../../internal/scheduler/acceptance.go)串行处理验收决定与检查回报。检查协程生成证据，任务写入、版本比较和放行使用同库事务。`TestAcceptanceBatchDependencies` 验证全局暂停下的放行，`TestAcceptanceCancelledPrerequisite` 验证重启后的阻塞。见[004 方案](../../004-task-acceptance/plan.md)。

## v0.4 复核补充

2026-12-18 复核时，原有让路证据只覆盖历史测试的断言：`TestBlockingSetMembership` 明确排除带标记的运行任务，与 FR-142 的重试期间保持让路要求冲突。

2026-12-20 由 [T504a](../../006-openworker-execution/tasks.md) 修复。调度器与存储层有四处与 `data-model.md` 3.1、3.3 及第 5 节不符：`queued → running` 时清零 `quota_blocked`；[阻塞集合](../../../internal/scheduler/yield.go)不收 `running`；`yield_pause_done` 从不清零；已停用 agent 的任务没有退出有效集合。后果是阻塞任务一启动，低优先级任务就被解除让路并启动，等它再次受阻时又回到让路中，最终状态看起来正常。

修复后：阻塞集合为 `quota_blocked = 1` 且状态属于 `{waiting_quota, queued, running}` 且 agent 未停用；标记只在执行终态清零，与升级标记一起由[状态迁移](../../../internal/store/tasks.go)写回。验证分三层：单元（修复前先确认旧断言失败）；演练 `TestV2DrillFR142YieldPersistsDuringRetry` 在修复前的 `78ef15b` 上失败、修复后通过；`TestV2DrillSC111HighPriorityYieldsLowFiveRounds` 复跑通过（121.95 秒）。两份清单的 FR-142 与 SC-111 已同步。

2026-12-24 [T508 混合队列演练](../../../tests/drill/v4_mixed_test.go)补测 `TestV4DrillManagedMixedYield`。高优先级 OpenWorker 收到 429，额度重试进入运行后仍有空闲执行位。两次调整低优先级旧任务的优先级，均保持让路且执行记录为零。高优先级转为等人回答后，旧任务自动完成。`TestV4DrillManagedStopInFlight` 验证暂停、停用、取消和超时后旧适配器均可取得唯一执行位。

[收尾判重](../../../internal/scheduler/managed_replay_test.go)的 `TestManagedLateFinishCannotSettleNextGeneration` 复现过旧代次的完成消息把正在运行的下一代标为完成、重复累计用量并通知。共用收尾与启动恢复现在遇到 `ErrRunFinished` 均回滚整个收尾事务，不再继续后续步骤。

### v0.3 会话与项目选路补充

网关不依赖调度器。缓存优先模式下由存储层按活动执行和当前 Key 查询项目，查询不到时继续普通选路。`TestCacheProjectPreference` 核对 Key 和项目隔离，`TestSessionSourcesAndIndexOrdering` 核对会话来源和过期。
