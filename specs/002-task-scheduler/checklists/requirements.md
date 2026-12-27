# 规格质量清单：长任务调度平台——把 agent 当作可调度的执行单元

**Purpose**: 实现之后，逐条核对 [spec.md](../spec.md) 的功能需求与成功标准是否被验证过、证据在哪里
**Created**: 2026-12-13（任务 T165）
**Feature**: [spec.md](../spec.md)

本清单回答的是「**实现是否符合规格、有没有证据**」，与 001 的两份清单（回答「规格本身写得对不对」）不同。
标记的含义：

- `[x]` 已验证：有证据，且 2026-12-13 的运行里通过（见下面「证据的来源」）。
- `[~]` 部分：主体已验证，但有一条明确的边界没有覆盖，写在条目里。
- `[ ]` 未验证：没有证据。

证据的来源有四类，条目里分别注明：

- **测试**：`tests/integration`（进程内，假时钟 + 假 agent）、`internal/*`（单元测试）——随 `check.ps1` 运行。
- **演练**：`tests/drill`（真实的 `tgw.exe` 进程 + 假上游 + 假 agent，真实时钟）——随 `check.ps1 -WithDrill` 运行。
- **看板**：`web/src` 下的 vitest 用例——随 `check.ps1` 运行（`npm --prefix web run test`）。
- **端到端**：`web/e2e`（真实浏览器操作真实的 `tgw.exe`）——**不在 `check.ps1` 里，要单独运行**
  `TGW_E2E_CHANNEL=msedge npm --prefix web run test:e2e`。2026-12-13 运行通过（3 个用例，31.3 秒，Edge）。
- **真实环境**：`tests/drill/v2_real_test.go`（真实的 agent 与真实上游）——**不随 `check.ps1` 运行**，需要手动执行并消耗额度。
  2026-12-13 经使用者同意后跑过一遍并通过，记录在 [quickstart.md](../quickstart.md) 第 6 节。

## 一、功能需求

### agent 的发现与配置

- [x] **FR-101 本地扫描** — 测试 `agent.TestMain`、`TestScanRules`、`TestScanOrderAndDedup`；演练 `TestV2DrillRealScan`（真实环境）
- [x] **FR-102 只登记能运行的** — 测试 `agent.TestScanRealRun`；演练 `TestV2DrillRealScan`（真实环境：只有配置目录的 `.gemini`、`.kiro` 不出现）
- [x] **FR-103 识别范围** — 测试 `agent.TestKindsRegistry`、`TestGroupInstalls`；两种 agent 都能启用：`V2AgentsLifecycle`（Claude Code）、`V2AgentsCodexNoSubagent`（Codex）
- [x] **FR-104 启用与停用** — 测试 `V2AgentsLifecycle`；停用时暂停执行中的任务：`V2AgentsDisablePausesRunning`（任务执行中停用 agent → 任务变为「已暂停」、会话标识保留 → 重新启用 → 点继续 → 用原会话完成）；看板 `agents.test.tsx`「已启用的 agent 可以停用；停用后 Key 掩码消失、可以重新启用」
- [x] **FR-105 接入配置** — 测试 `V2AgentsLifecycle`、`V2AgentsNoGroup`；看板 `agents.test.tsx`「启用成功后只在对话框里显示一次 Key 明文，可复制；关闭后明文离开页面（规格 FR-105）」
- [~] **FR-146 子 agent 配置（高低档）** — 演练 `TestV2DrillSC116DualTierRouting`；测试 `V2AgentsCodexNoSubagent`；看板 `agents.test.tsx`「设置子 agent 配置后 key.hint 不变，两档并排显示各自的模型名与用量（规格 FR-146）」。
  **只在 Claude Code 上成立**：Codex 的子 agent 配置不支持（规格 Assumptions 已写明，agent 页标注、提示词不含子 agent 指示）。
- [x] **FR-106 启动参数** — 测试 `scheduler.TestPickAgentMaxConcurrent`、`TestAutoRetryTwiceTimeoutFails`、`agent.TestSplitCmdTemplate`；看板 `agents.test.tsx`「修改启动参数：最长运行时长、并发上限、命令行模板」
- [x] **FR-107 危险提示** — 看板 `agents.test.tsx`「未勾选确认时「确认启用」不可用；未选组时也不可用（规格 FR-107）」；接口层 `unattended_ack` 的校验见 `V2AgentsLifecycle`

### 命令行下发任务

- [x] **FR-108 提交命令** — 测试 `cli.TestParseSubmitArgs`、`scheduler.TestSubmitDefaultPriorityAndAgent`
- [x] **FR-109 即时受理** — 演练 `TestV2DrillCLISubmitLatency`：**P95 108.43 毫秒**（空闲）、**115.57 毫秒**（3 个执行位全满且队列 100+），目标 2 秒
- [x] **FR-110 明确报错** — 测试 `cli.TestExitCodesAllContracts`（退出码 2/3/4/5）、`scheduler.TestSubmitAgentUnavailable`、`TestSubmitNoAgentEnabled`、`TestSubmitCwdInvalid`、`TestSubmitPromptEmpty`
- [x] **FR-111 优先级标签** — 测试 `V2TaskAPIPatchPriority`、`scheduler.TestSubmitDefaultPriorityAndAgent`；演练 `TestV2DrillCLI`
- [x] **FR-112 其他任务命令** — 测试 `cli.TestExitCodesAllContracts`（list / show / cancel）；演练 `TestV2DrillCLI`

### 调度

- [x] **FR-113 全局并发数** — 测试 `scheduler.TestPickGlobalMaxConcurrent`、`TestPickAgentMaxConcurrent`、`TestPickShrunkMaxDoesNotPreempt`；集成 `V2ConcurrencyDefaultIsThree`；演练 `TestV2DrillCLI`
- [x] **FR-114 按优先级调度** — 测试 `scheduler.TestPickOrderByPriorityThenQueuedAt`；集成 `V2ConcurrencyPriorityFirst`
- [x] **FR-115 执行位不抢占** — 测试 `scheduler.TestPickNeverPreempts`、`TestYieldLowersYieldRunningUntouched`
- [x] **FR-116 公平性** — 测试 `scheduler.TestPickLowPromotedAfterMaxWait`、`TestYieldUpdatesTarget`；看板 `tasks.test.tsx`「显示公平性提升后的 effectivePriority」
- [x] **FR-117 暂停与继续** — 测试 `V2TaskAPIPauseRunning`、`V2TaskAPIPauseNotRunning`、`V2TaskAPIYieldPauseResume`、`store.TestTransitionPauseFromNonRunning`。
  2026-12-13 按合同 1.5 对齐过：暂停适用于排队中、执行中、等待额度、让路中四种状态（此前规格只写了执行中，已回写 spec 与 data-model）
- [x] **FR-118 紧急停止** — 测试 `scheduler.TestPickPauseAll`；看板 `tasks.test.tsx`「页面顶部的「全部暂停」开关调用 PUT /api/settings 更新 schedule.pauseAll」
- [x] **FR-140 让路的触发** — 测试 `scheduler.TestYieldLowersYieldRunningUntouched`、`TestYieldMediumBlocksOnlyLow`、`TestBlockingSetMembership`；集成 `V2TaskAPIYieldPauseResume`
- [x] **FR-141 让路的升级** — 演练 `TestV2DrillSC111HighPriorityYieldsLowFiveRounds`（5 轮，全部自动暂停运行中的低优先级任务）；单元 `TestPausedUntouched`
- [x] **FR-142 让路的解除** — 2026-12-20 由 [T504a](../../006-openworker-execution/tasks.md) 修复并复测：阻塞任务重试运行期间持续让路。单元 `scheduler.TestBlockingSetMembership`（改写：带标记的 `running` 纳入阻塞集合）、`TestYieldPersistsWhileBlockerRuns`、`TestYieldRunningWithoutFlagNeverBlocks`；存储 `store.TestQuotaBlockedKeptWhileRetrying`、`TestTransitionQuotaAndRetry`（升级标记终态清零）；演练 `TestV2DrillFR142YieldPersistsDuringRetry`（修复前失败、修复后通过）。既有测试 `scheduler.TestYieldNoBlocker`、`TestYieldReprioritizedBlocker`、`TestCrashReassessesYield`；集成 `V2TaskAPIYieldPauseResume`。记录在 [006 tasks.md](../../006-openworker-execution/tasks.md) 的 T504a 一节。2026-12-24 补测 `TestV4DrillManagedMixedYield`，受管任务因额度重试时旧任务持续让路，转等人工后释放。
- [x] **FR-143 让路的恢复与重启** — 测试 `V2RestartYieldingReassessed`、`V2TaskAPIYieldPauseResume`（手动继续后再次让路）；看板 `tasks.test.tsx`「继续（让路中仍被阻塞时提示）」
- [x] **FR-144 非额度失败自动重试一次** — 测试 `TestAutoRetryOnceAfterCrash`、`TestAutoRetrySecondFailureFails`、`TestAutoRetryExhaustedFailsDirectly`、`TestAutoRetryQuotaDoesNotConsume`、`TestAutoRetryManualRetryResets`、`TestAutoRetrySurvivesRestart`、`TestAutoRetryTwiceTimeoutFails`、`TestAutoRetryStartFailed`、`TestAutoRetryStartFailedWithoutExternalKick`、`TestAutoRetryStartFailedTwice`，共 10 个，`V2TaskAPIRetry`；演练 `TestV2DrillRealClaudeCode`（真实环境：超时两次后转「失败」）

### 额度不足与重试

- [x] **FR-119 识别额度不足** — 测试 `scheduler.TestClassifyTable`、`TestClassifyLastCallWinsAcrossProtocols`、`TestClassifySuccessDespiteQuotaSignal`、`TestClassifyStopTakesPrecedence`；集成 `V2QuotaClassification`、`V2HarnessQuotaRejected`
- [x] **FR-120 等待而不是失败** — 测试 `scheduler.TestRetryEntersWaiting`；集成 `V2HarnessQuotaRejected`
- [x] **FR-121 重试间隔** — 测试 `scheduler.TestRetryNotDueStaysWaiting`、`TestRetryDueResumesSession`、`TestRetryIntervalRejected`
- [x] **FR-122 间隔变更的追溯** — 测试 `scheduler.TestRetryIntervalChanged`
- [x] **FR-123 续接会话** — 测试 `scheduler.TestSessionRecordedAndResumed`、`TestSessionLostStartsOver`、`TestRetryDueResumesSession`；演练 `TestV2DrillCrashRecover`（暗号验证）、`TestV2DrillRealClaudeCode`（真实环境）
- [x] **FR-124 等待上限** — 测试 `scheduler.TestRetryWaitLimitFails`；演练 `TestV2DrillSC113YieldTimeNotCountedAsQuotaWait`（让路 13.02 小时后未被判失败）
- [x] **FR-125 立即重试** — 测试 `scheduler.TestRetryImmediateClearsNextRetry`、`V2TaskAPIRetry`
- [x] **FR-126 重启后保持** — 测试 `V2RestartWaitingQuota`、`V2RestartRunning`、`scheduler.TestRetrySurvivesRestart`；演练 `TestV2DrillCrashRecover`。受管任务另见 `TestManagedRecoverCompletedBeforeSettlement` 和 `TestManagedLateFinishCannotSettleNextGeneration`，完成帧缺交付裁决时先核对，迟到的旧收尾不能结算新一代。
- [x] **FR-145 让路时间不计入** — 演练 `TestV2DrillSC113YieldTimeNotCountedAsQuotaWait`；测试 `V2TaskAPIYieldPauseResume`

### 规格文档与默认提示词

- [x] **FR-127 规格引导** — 测试 `scheduler.TestSubmitSpecRequired`、`TestFindSpec`、`cli.TestFormatSpecMissing`、`cli.TestFormatSpecAmbiguous`；看板 `taskSubmitDrawer.test.tsx`「服务端返回 spec_missing 时显示 spec kit 生成指引」「服务端返回 spec_ambiguous 时列出候选路径，点选后可重新提交」
  看板辅助起草与本地保存见 `TestTaskSpecDraftAndSave`、`TestTaskSpecRejectInvalidResponse`、`TestTaskSpecGroupBackoff`、`TestSaveTaskSpecProtectExistingDirectory`，以及「起草使用所选组和验收条件，修订失败保留编辑，保存回填后单独提交」「无可用组时可手写规范，切换工作目录清除回填路径」。
- [x] **FR-128 无人值守提示词** — 测试 `scheduler.TestBuildPromptOrderAndDefaultPoints`、`TestBuildPromptSubagentExpansion`；演练 `TestV2DrillRealClaudeCode`（真实环境：实际发出的提示词含全部要点与规格文档，且无子 agent 字样）
- [x] **FR-129 模板可配置** — 测试 `scheduler.TestPrepareSubmitSubagentAndTemplateIsolation`、`V2ScheduleSettings`；看板 `settings.test.tsx`「默认提示词模板支持「恢复默认」且不直接提交（T155）」
- [x] **FR-130 提示词可核对** — 测试 `scheduler.TestBuildPromptNoSpecAndKeyMask`、`V2TaskAPINoKeyLeak`；看板 `taskDetail.test.tsx`「展示基本信息、规格修改提示、完整提示词与可刷新的最近输出」

### 看板与可观测性

- [x] **FR-131 任务看板** — 看板 `tasks.test.tsx`（8 个用例：八列与卡片字段、公平性提升、全部暂停、卡片操作、提交后自动打开详情、
  直接打开 `/tasks/<编号>`、点卡片把编号写进地址栏、非法编号忽略）；端到端 `web/e2e/tasks.spec.ts`（单独运行：真实浏览器里提交 → 执行中 → 暂停 → 继续 → 完成，
  并整页重新打开命令行打印的链接直达详情）
- [x] **FR-132 任务详情** — 看板 `taskDetail.test.tsx`「优先呈现 Claude 的 502 错误，原始输出可切换」、`taskOutput.test.ts`「提取 Codex 消息、命令和错误并保留混合日志」，集成 `TestV2TaskAPIDetail`。
- [x] **FR-133 agent 配置页** — 看板 `agents.test.tsx`（15 个用例）
- [x] **FR-134 实时刷新** — 集成 `V2StreamTaskChangedOnEveryChange`、`V2StreamTaskChangedCarriesIDs`、`V2StreamTaskChangedCoalesced`、`scheduler.TestSessionRecordedNotifiesDashboard`；端到端 `web/e2e/tasks.spec.ts`（单独运行：真实浏览器里「执行中」5 秒内可见）
- [x] **FR-135 设置** — 集成 `V2ScheduleSettings`；看板 `settings.test.tsx`（10 个用例，其中 3 个是调度分组）
- [x] **FR-136 调度设置与网关设置在一起** — 看板 `settings.test.tsx`「调度分组：分钟与小时换算成毫秒、扫描范围按行拆分、保留 pauseAll（T155）」

### 安全

- [~] **FR-137 凭据不进任务记录** — 对外 Key：测试 `store.TestCreateTaskMasksKeyOnWrite`、`V2TaskAPINoKeyLeak`（用 agent 的**真实** Key 放进任务描述与标题，
  扫 13 个任务相关接口在排队中、改优先级后、完成后的原始响应体，再直读 `tasks` 表的三个文本列）；
  agent 输出落库前掩码：`V2TaskAPIDetail`（假 agent 打印一行含结构上合法的假 Key，详情的输出末尾里只有掩码）；提示词掩码：`scheduler.TestBuildPromptNoSpecAndKeyMask`；
  看板 `taskDetail.test.tsx`；端到端 `web/e2e/tasks.spec.ts`（单独运行：页面上无明文）。
  **缺口（上游凭据）**：规格这一条还写了「上游凭据的明文」，而它**没有测试覆盖**——`model.MaskKeyInText` 只认对外 Key 的固定形态（`sk-tgw-` 加 40 位十六进制），
  上游 Key 没有固定形态，无法靠格式识别。
  **缓解（靠架构，不靠测试）**：上游凭据只在 TGW 进程内解密使用，agent 子进程拿到的是对外 Key，拿不到上游凭据；数据目录里的上游凭据是密文。
  所以「agent 输出里出现上游凭据」需要有进程去读 TGW 的内存或解密库文件才会发生。
  注意：`TestV2ResponsesNoCredentialLeak` 证明的是另一个方向（上游凭据不经网关响应泄给调用方），不能当作这一条的证据。
- [x] **FR-138 工作目录限制** — 测试 `scheduler.TestSubmitCwdInvalid`、`V2TaskAPICwds`、`store.TestRecentCwds`；看板 `taskSubmitDrawer.test.tsx`「从最近使用目录点选填入工作目录，提交后触发 onCreated」
- [x] **FR-139 agent 输出的保留** — 测试 `scheduler.TestRingKeepsLastN`、`TestRingDefaultIs2000`；看板 `taskDetail.test.tsx`「展示基本信息、规格修改提示、完整提示词与可刷新的最近输出」

### 网关的 Responses 入站端点

- [x] **FR-147 接受 Responses 入站** — 集成 `TestV2ResponsesHappyPath`（两种上游 × 流式纯文本、流式工具调用、非流式）、`TestV2ResponsesFailoverBeforeContent`、
  `TestV2ResponsesSessionAffinity`、`TestV2ResponsesTaskRunHeader`（执行标识请求头）、`TestV2ResponsesStreamOptionsRetry`、`TestV2StreamOptionsRetrySameProtocolKept`、`TestV2ResponsesStreamOptionsRetryGivesUp`；
  演练 `TestV2DrillCodex`（真实 Codex 打假上游，两种上游协议）、`TestV2DrillRealCodex`（真实环境）。
  三个入站端点读同一个执行标识请求头的对照用例：`TestV2TaskRunHeaderRecorded`
- [x] **FR-148 Responses 的响应与错误** — 集成 `TestV2ResponsesGatewayErrors`（401、404、429、502、503 的错误体与调用记录）、`TestV2ResponsesMethodNotAllowed`、
  `TestV2ResponsesMidstreamDisconnect`、`TestV2ResponsesInbandError`、`TestV2SamplesAreWellFormed`；
  凭据不泄露：`TestV2ResponsesNoCredentialLeak`（见 FR-137）；看板 `calls.test.tsx`「Responses 入站的调用显示「OpenAI Responses」，并标明经过了协议转换」

## 二、成功标准

演练输出里以 `SC-` 开头的行是测量结果。下列数字取自 2026-12-13 的运行，记录在 [tasks.md](../tasks.md) 各任务的完成说明与 [quickstart.md](../quickstart.md)。

| 成功标准 | 结果 | 证据与实测 |
| --- | --- | --- |
| SC-101 优先级调度 | [x] 通过 | 集成 `V2ConcurrencyPriorityFirst`：高、中、低各 10 个、执行位 2，高优先级全部开始之前没有中或低优先级任务开始 |
| SC-102 额度不足后自动恢复 | [x] 通过 | 集成 `V2QuotaResumesSameSession`；演练 `TestV2DrillSC110WaitAndFinishUnattended`：重试间隔 1 分钟，到点后重新开始并续接会话 |
| SC-103 重启后保持 | [x] 通过 | 集成 `V2RestartWaitingQuota`；演练 `TestV2DrillCrashRecover`：强杀真实进程后重启，状态、下次重试时刻、重试次数不变 |
| SC-104 分类准确 | [x] 通过 | 单元 `TestClassifyTable`；集成 `V2QuotaClassification`；演练 `TestV2DrillSC110WaitAndFinishUnattended`、`TestV2DrillSC111HighPriorityYieldsLowFiveRounds`、`TestV2DrillCrashRecover`。**没有按规格原文「各跑 10 次」**：分类逻辑是纯函数，用判定表覆盖各种输入组合，再由演练在真实进程上各验证一遍 |
| SC-105 提交即时 | [x] 通过 | 演练 `TestV2DrillCLISubmitLatency`：P95 **108.43 毫秒**（空闲 30 次）、**115.57 毫秒**（执行位全满 10 次），上限 2 秒 |
| SC-106 看板实时 | [x] 通过 | 集成 `V2StreamTaskChangedOnEveryChange`、`V2StreamTaskChangedCarriesIDs`、`V2StreamTaskChangedCoalesced`；端到端 `web/e2e/tasks.spec.ts`（单独运行）：真实浏览器里提交后「执行中」5 秒内可见 |
| SC-107 扫描准确 | [x] 通过 | 演练 `TestV2DrillRealScan`（真实环境）：两个 agent 的版本与直接运行 `--version` 一致，只有配置目录的不出现 |
| SC-108 默认提示词到位 | [x] 通过 | 演练 `TestV2DrillRealClaudeCode`（真实环境）：实际发出的提示词含 FR-128 六个要件与规格文档路径 |
| SC-109 凭据不泄露 | [x] 通过 | 范围按原文是**对外 Key 的明文**（沿用 v0.1 的 SC-010）：集成 `V2TaskAPINoKeyLeak`（13 个任务相关接口的原始响应体与库里三列）、`store.TestCreateTaskMasksKeyOnWrite`；看板 `taskDetail.test.tsx`；端到端 `web/e2e/tasks.spec.ts`（单独运行）：启用 agent 后页面上不出现 Key 明文。上游凭据不在 SC-109 的范围里，它的缺口记在 FR-137 |
| SC-110 睡一觉能跑完 | [x] 通过 | 演练 `TestV2DrillSC110WaitAndFinishUnattended`：1 分钟窗口 + 1 分钟重试间隔，零人工介入，2 次执行后完成（60.46 秒） |
| SC-111 额度不够时高优先级能继续跑 | [x] 通过（2026-12-20 复验） | 演练 `TestV2DrillSC111HighPriorityYieldsLowFiveRounds`：5 轮，全部自动完成「高优先级受阻 → 暂停运行中的低优先级 → 高优先级完成 → 低优先级自动恢复并续接原会话」，共 121.95 秒，零人工介入。这是 T504a 修复 FR-142 之后的复跑，与修复前的历史记录 121.96 秒一致。高优先级重试运行期间的时序另由 `TestV2DrillFR142YieldPersistsDuringRetry` 单独验证：H 运行期间触发 10 次重新调度，低优先级启动增量 0（152.74 秒） |
| SC-112 让路不影响无额度压力时的运行 | [x] 通过 | 演练 `TestV2DrillSC112NoYieldWithoutPressure`：高、中、低各 10 个共 30 个任务，零让路（2.51 秒） |
| SC-113 让路时间不算等待 | [x] 通过 | 演练 `TestV2DrillSC113YieldTimeNotCountedAsQuotaWait`：让路 13.02 小时后 `waitQuotaMs=60001`，未被判为额度不足失败并完成（120.69 秒） |
| SC-114 非额度失败只自动重试一次 | [x] 通过 | 单元 `TestAutoRetryOnceAfterCrash` 等 10 个；演练 `TestV2DrillRealClaudeCode`（真实环境）：两次 `timeout`，第二次标明自动重试且续接会话，之后转「失败」 |
| SC-115 默认并发为 3 | [x] 通过 | 集成 `V2ConcurrencyDefaultIsThree`：恢复默认后最多 3 个执行中，改成 2 后最多 2 个 |
| SC-116 高低档真的分开走 | [~] 通过（仅 Claude Code） | 演练 `TestV2DrillSC116DualTierRouting`：父走组 A、子走组 B，同 Key，用量各归各组（0.65 秒）。**没有按原文「重复 5 次」**：路由由「Key 绑定两个组 + 按模型名选组」决定，是确定性的，重复不增加信息。**Codex 不适用**（规格 Assumptions） |
| SC-117 Codex 经 TGW 可用 | [x] 通过 | 演练 `TestV2DrillCodex`（假上游，两种协议）；`TestV2DrillRealCodex`（真实环境）：两种真实上游各 3 次，全部 `turn.completed`，调用记录 `responses` / 已转换 / `token_group_id` 正确，用量等于各条调用记录之和 |

## 三、与规格原文不一致、但没有改规格的地方

以下是实现与规格字面不同之处。前两条在成功标准里已经说明，这里汇总，供修订规格时参考。

1. **SC-104「各跑 10 次」、SC-111「重复 5 次」、SC-116「重复 5 次」**：SC-111 确实跑了 5 轮；SC-104 与 SC-116 没有。
   理由分别是「分类是纯函数，用判定表覆盖」「路由是确定性的」。这是实现者的判断，**规格原文没有改**，是否接受由评审者决定。
2. **暂停的适用状态**（FR-117）：规格原本只写「正在执行的任务」，而合同 1.5 允许四种状态。2026-12-13 经确认按合同对齐，
   规格 FR-117 与 data-model 的迁移表都已改写。这一条已经闭合，列在这里只是因为它是 v0.2 里唯一一处规格被改动的地方。
3. **列表接口隐藏旧终态任务的例外**：带 `state` 筛选时不隐藏 24 小时前的终态任务（否则查不到昨天完成的任务）。
   实现一直如此，合同 1.3 原本没写，2026-12-13 已补进合同。规格 US4 场景 11 的措辞（「默认隐藏…并可以一键显示」）与它不冲突。

## 四、没有验证的部分

- **T079：WSL 或容器里的 agent 能否访问网关**。实现所用的机器上没有 WSL 与容器运行时。这是 v0.1 留下的一项，v0.2 没有改变监听机制，所以它仍然未验证。
- **真实环境只覆盖一种上游**：内网的 `glm-5.4`（OpenAI Chat Completions 与 Anthropic Messages 两种协议都有）。
  别的厂商的 Anthropic 实现是否在 `message_delta` 里给出输入用量、Codex 在其他版本上的行为，都没有测过。
  T163 的两个网关缺陷（Anthropic 输入 token 记 0、读完结束事件就断开被判 `cancelled`）正是在这一种真实上游上才暴露的；
  别的上游可能还有别的情况。
- **Claude Code 派生真实子 agent 的端到端验证**：SC-116 用的是假 agent（它按环境变量决定模型名，模拟了 Claude Code 的行为）。
  「子 agent 模型变量生效」本身在 T101 用真实 Claude Code 实测过（[research 7.1](../research/2026-12-11-probe.md)），但没有用真实 Claude Code + 真实上游跑完整的 SC-116。
- **上游凭据会不会出现在任务记录里**（FR-137 的后半句）：没有测试，原因与缓解见第一节 FR-137。

## Notes

- 清单由实现者在任务 T165 里写成。`[x]` 的依据是 2026-12-13 的几轮运行：
  `scripts/check.ps1 -WithDrill` 全量（886 秒，全部通过）；同日更早的真实环境运行；端到端 `web/e2e`（3 个用例，31.3 秒，Edge）。
  写清单的过程中又补了三条集成测试（`V2AgentsDisablePausesRunning`、`TestV2ResponsesNoCredentialLeak`、补全的 `TestV2ResponsesTaskRunHeader`）
  并修复了命令行打印的看板链接，**最后一次全量运行的结果记在 [tasks.md](../tasks.md) 的 T166**，以它为准。
- 清单里出现的测试名都对照过仓库里真实存在的函数（2026-12-13 用脚本逐一核对）。看板用例写的是 `it(...)` 的标题原文或其起始部分。
- 本清单不替评审者做决定：第一、二节里所有 `[x]` 表示「有证据」，第三节列出的三处取舍与第一、四节的缺口是否可以接受，由评审者判断。

## 2026-12-16 · 执行成功与验收通过

[004 验证清单](../../004-task-acceptance/checklists/requirements.md)补充原执行标准。`TestAcceptanceFailedCheckRetryThenRework` 区分非零检查、重跑与 agent 返工。`TestAcceptanceRestartAndConcurrentDecision` 覆盖重启与并发决定。`TestWaitAcceptanceFollowsReview` 覆盖等待验收。

### v0.3 对 FR-147 会话选路的补充

`TestResponsesParseMetaSession` 验证 Responses 取原生会话头与 prompt_cache_key，忽略 user。`TestCacheRoutingRebindAndStats` 覆盖显式会话头、同上游多模型改绑、前缀复用和缓存统计。`TestCacheProjectPreference` 验证执行标识兜底。
