# 规格质量清单：项目工作区、Spec Kit 闭环与系统目录配置（v0.3）

**Purpose**: 实现之后，逐条核对 [spec.md](../spec.md) 的功能需求 FR-201 至 FR-236 与成功标准 SC-201 至 SC-210 是否被验证过、证据在哪里
**Created**: 2026-12-14（任务 T223）
**Feature**: [spec.md](../spec.md)

本清单回答的是「**实现是否符合规格、有没有证据**」。标记的含义：

- `[x]` 已验证：有证据，且 2026-12-14 的运行里通过（见下面「证据的来源」）。
- `[~]` 部分：主体已验证，但有一条明确的边界没有覆盖，写在条目里。
- `[ ]` 未验证：没有证据。

证据的来源有四类，条目里分别注明：

- **测试**：`tests/integration`（进程内，假时钟 + 假 agent）、`internal/*`（单元测试）——随 `check.ps1` 运行。
- **演练**：`tests/drill`（真实的 `tgw.exe` 进程 + 假上游 + 假 agent，真实时钟）——随 `check.ps1 -WithDrill` 运行。
- **看板**：`web/src` 下的 vitest 用例——随 `check.ps1` 运行（`npm --prefix web run test`）。
- **端到端**：`web/e2e`（真实浏览器操作真实的 `tgw.exe`）——**不在 `check.ps1` 里，要单独运行**
  `TGW_E2E_CHANNEL=msedge npm --prefix web run test:e2e`。2026-12-14 运行通过（4 个用例，47.1 秒，Edge）。

本功能没有「真实环境」类的证据（v0.3 的全部测试与演练都用假 agent 与假上游，不消耗额度）。

## 一、功能需求

### A. 项目实体与配置

- [x] **FR-201 项目的增删改查、UUID 不可修改** — 测试 `store.TestProjectCRUD`；集成 `TestV3SC201ProjectConcurrencyAndCRUD`；看板 `projects.test.tsx`「展示项目卡片的目录、探测徽标、并发上限与统计信息」「新建项目时可先探测本地目录并自动填入建议名后提交」「删除项目支持勾选清理 .tmp 缓存；有活跃任务返回 409 时展示原因」；端到端 `web/e2e/projects.spec.ts`（单独运行：新建项目 → 进入详情）
- [x] **FR-202 字段与校验** — 测试 `store.TestProjectCRUD`（名称与目录的唯一性、`maxConcurrent` 默认 1）；集成 `TestV3SC201ProjectConcurrencyAndCRUD`（创建与继承配置）
- [x] **FR-203 目录探测** — 测试 `workspace.TestInspectProjectDir`；集成 `TestV3SC201ProjectConcurrencyAndCRUD`（探测接口）；看板 `projects.test.tsx`「新建项目时可先探测本地目录并自动填入建议名后提交」；端到端 `web/e2e/projects.spec.ts`（单独运行：真实浏览器里显示 AGENTS.md、`.specify` 与已有规范数量）。规则文件按 `AGENTS.md`、`agent.md`、`AGENT.md`、`agents.md` 的顺序找第一个存在的
- [x] **FR-204 按项目提交并自动继承配置、命令行 `--project`** — 测试 `scheduler.TestPrepareSubmitInheritsProject`、`cli.TestParseSubmitProjectFlag`、`cli.TestMatchProject`、`cli.TestResolveProjectID`、`cli.TestSubmitProject`；集成 `TestV3SC201ProjectConcurrencyAndCRUD`
- [x] **FR-205 项目并发上限** — 测试 `scheduler.TestPickProjectMaxConcurrent`、`TestProjectSerialEndToEnd`；集成 `TestV3SC201ProjectConcurrencyAndCRUD`（3 个任务，任意时刻至多 1 个执行中）
- [x] **FR-206 有未终态任务的项目不能删除** — 测试 `store.TestProjectCRUD`；集成 `TestV3SC201ProjectConcurrencyAndCRUD`（409 与 `cleanTmp` 删除）；看板 `projects.test.tsx`「删除项目支持勾选清理 .tmp 缓存；有活跃任务返回 409 时展示原因」
- [x] **FR-207 按项目筛选与项目标签** — 测试 `store.TestAdminStoreHelpers`（`TaskFilter.ProjectID`）；看板 `tasks.test.tsx`「支持 URL 按 projectId 筛选任务并在卡片上展示所属项目标签（v0.3）」

### B. Spec Kit 三步闭环与草稿队列

- [x] **FR-208 规范会话的两种来源** — 测试 `store.TestSpecLifecycle`、`store.TestAdminStoreHelpers`（`ImportSpec`）；集成 `TestV3SC202SpecKitThreeStepLoop`（生成与导入两条路径）；端到端 `web/e2e/projects.spec.ts`（单独运行：导入已有规范）
- [x] **FR-209 生成任务与提示词约束** — 测试 `workspace.TestSpecGenPrompt`（先读 `AGENTS.md`、禁止修改业务代码）；集成 `TestV3SC202SpecKitThreeStepLoop`（`task_kind = spec_gen` 的受管任务）
- [x] **FR-210 生成完成后的回调** — 测试 `scheduler.TestSpecGenCallback`；集成 `TestV3SC202SpecKitThreeStepLoop`（任务完成后自动进入 `reviewing`）
- [x] **FR-211 在线预览与路径边界** — 测试 `store.TestSpecLifecycle`；集成 `TestV3SC202SpecKitThreeStepLoop`（预览，越界路径 422）；看板 `projects.test.tsx`「Spec Kit 审阅与修订：未确认前禁用生成队列，提交修订意见调用 reviseProjectSpec」
- [x] **FR-212 修订并续接原会话** — 测试 `store.TestSpecLifecycle`；集成 `TestV3SC202SpecKitThreeStepLoop`（修订续接同一 `session_id`，完成后回到 `reviewing`）；看板 `projects.test.tsx`「Spec Kit 审阅与修订：未确认前禁用生成队列，提交修订意见调用 reviseProjectSpec」
- [x] **FR-213 确认规范、未确认不能生成队列** — 测试 `store.TestSpecLifecycle`；集成 `TestV3SC202SpecKitThreeStepLoop`（未确认请求生成队列返回 409）；看板 `projects.test.tsx`「Spec Kit 确认、生成队列、草稿调序与开始调度闭环」；端到端 `web/e2e/projects.spec.ts`（单独运行：确认前「生成待调度队列」禁用）
- [x] **FR-214 按 Phase 拆解草稿** — 测试 `workspace.TestParseTasksMarkdown`、`TestDraftsFromSpecDir`（无分段时退化为单条草稿）；集成 `TestV3SC202SpecKitThreeStepLoop`（按 Phase 生成 3 条草稿）
- [x] **FR-215 草稿的增删改排** — 测试 `store.TestDraftQueueAndDispatch`、`store.TestAdminStoreHelpers`（`CreateDraft`）；集成 `TestV3SC202SpecKitThreeStepLoop`（改排、增删）；看板 `projects.test.tsx`「Spec Kit 确认、生成队列、草稿调序与开始调度闭环」（调序）；端到端 `web/e2e/projects.spec.ts`（单独运行：第二条草稿上移）
- [x] **FR-216 开始调度：先校验再批量转正** — 测试 `store.TestDraftQueueAndDispatch`、`store.TestAdminStoreHelpers`（`DispatchDraftPrepared`、已调度草稿再调度报 `ErrDraftDispatched`）；集成 `TestV3SC202SpecKitThreeStepLoop`（一键调度 → 全部完成）；看板 `projects.test.tsx`「Spec Kit 确认、生成队列、草稿调序与开始调度闭环」

### C. `.tgw` / `.tmp` 隐藏目录与「系统配置」菜单

- [x] **FR-217 默认目录布局** — 测试 `workspace.TestLayoutDefault`、`TestLayoutCompat`、`cmd/tgw.TestResolveLayoutDefault`；集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`
- [x] **FR-218 Windows 隐藏属性** — 测试 `workspace.TestLayoutHiddenOnWindows`；集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`（`.tgw` 与 `.tmp` 实测带 `FILE_ATTRIBUTE_HIDDEN`）；看板 `systemConfig.test.tsx`「展示 .tgw/.tmp 隐藏属性、子目录占用、旧数据迁移提示与运行中任务自动跳过提示」
- [x] **FR-219 旧 `./data` 无损迁移** — 测试 `workspace.TestMigrateLegacyData`；集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`（历史记录保留、原目录完好）
- [x] **FR-220 兼容布局** — 测试 `workspace.TestLayoutCompat`、`cmd/tgw.TestResolveLayoutCompatByFlag`、`TestResolveLayoutCompatByEnv`、`cli.TestResolveEndpointLegacyDataDirStillWins`、`TestResolveEndpointDefaultLayout`、`TestResolveEndpointBootstrapLayout`、`TestResolveEndpointDefaultLayoutMissingDB`
- [x] **FR-221 「系统配置」菜单** — 看板菜单与路由 `/system`（`App.tsx`）；端到端 `web/e2e/projects.spec.ts`（单独运行：点菜单后地址为 `/system`）。**组件测试用的是内存路由，菜单本身只由端到端覆盖**
- [x] **FR-222 存储概况接口** — 集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`（目录、字节数、文件数、迁移来源）；看板 `systemConfig.test.tsx`「展示 .tgw/.tmp 隐藏属性、子目录占用、旧数据迁移提示与运行中任务自动跳过提示」
- [x] **FR-223 修改目录路径** — 测试 `workspace.TestBootstrapRoundTrip`、`TestLayoutFromBootstrap`、`cli.TestResolveEndpointBootstrapLayout`；集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`（`.tmp` 立即生效、`.tgw` 重启生效、`session.restartReasons`）；看板 `systemConfig.test.tsx`「保存自定义目录路径后，.tgw 修改提示需重启，.tmp 立即生效」「启动参数覆盖目录时，路径输入框与保存按钮处于禁用状态」
- [x] **FR-224 按项目统计 `.tmp` 占用** — 测试 `workspace.TestProjectTmpUsage`、`TestDirStats`；集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`；看板 `systemConfig.test.tsx`「展示 .tgw/.tmp 隐藏属性、子目录占用、旧数据迁移提示与运行中任务自动跳过提示」
- [x] **FR-225 安全清理 `.tmp`** — 测试 `workspace.TestCleanTmpSkipsActive`、`TestCleanTmpAll`；集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`（释放字节数准确、运行中目录未删）、`TestV3SC206SC207MemoryAttachmentsAndMasking`（清理后附件消失、记忆完好）；看板 `systemConfig.test.tsx`「支持按项目清理 .tmp 缓存与一键清理全部缓存」；端到端 `web/e2e/projects.spec.ts`（单独运行：清理后提示释放字节数，记忆页签内容仍在）
- [x] **FR-226 受跨站防护约束** — 集成 `TestV3SC208RAGSearchAndCSRFGuard`（4 个写接口无令牌返回 401）；端到端 `web/e2e/dashboard.spec.ts`「看板的管理操作只接受看板页面自己的请求（规格 FR-058）」（单独运行）

### D. 项目记忆、附件分流与本地知识库

- [x] **FR-227 终态自动归档** — 测试 `scheduler.TestTerminalArchivesMemory`、`workspace.TestArchiveMasksKeysAndIndexes`；集成 `TestV3SC206SC207MemoryAttachmentsAndMasking`
- [x] **FR-228 记忆脱敏** — 测试 `workspace.TestArchiveMasksKeysAndIndexes`、`TestWriteMemoryIndexMasks`；集成 `TestV3SC206SC207MemoryAttachmentsAndMasking`（输出含结构上合法的假 Key，归档与 `MEMORY.md` 里只有掩码）；端到端 `web/e2e/projects.spec.ts`（单独运行：保存 MEMORY.md 后明文消失、保留掩码）
- [x] **FR-229 记忆页签** — 看板 `projects.test.tsx`「记忆与知识库页签支持编辑保存 MEMORY.md、查看任务记忆与全文检索 RAG」；端到端 `web/e2e/projects.spec.ts`（单独运行：编辑保存与脱敏）
- [x] **FR-230 注入记忆摘要与目录指引** — 测试 `workspace.TestMemorySummary`（2000 字符上限）、`scheduler.TestPrepareSubmitInheritsProject`；集成 `TestV3SC206SC207MemoryAttachmentsAndMasking`（任务 2 的完整提示词含摘要与 `TGW_PROJECT_*` 路径）
- [x] **FR-231 环境变量与临时目录** — 测试 `scheduler.TestProjectRunDirAndEnv`（`TGW_PROJECT_*` 四个变量、`TEMP`/`TMP`、运行目录位置）
- [x] **FR-232 附件落 `.tmp` 并写进提示词** — 测试 `workspace.TestAttachmentsAndProjectDirs`（50MB 上限、路径穿越防护、`_unassigned`）；集成 `TestV3SC206SC207MemoryAttachmentsAndMasking`（附件不在 `memory/` 下、提示词引用路径）；看板 `taskSubmitDrawer.test.tsx`「预选项目时自动填入目录并支持上传大文件附件后随任务一并提交（v0.3）」；端到端 `web/e2e/projects.spec.ts`（单独运行：给草稿上传附件）
- [x] **FR-233 知识库文档写入** — 测试 `store.TestRAGFullTextSearch`、`workspace.TestRAGFiles`（5MB 上限、文件名校验）；集成 `TestV3SC208RAGSearchAndCSRFGuard`（JSON 与 multipart 两种写入）；看板 `systemConfig.test.tsx`「全局知识库支持新建文档并全文检索」
- [x] **FR-234 全文检索** — 测试 `store.TestRAGFullTextSearch`（中英文、≥3 字符走 FTS5、1–2 字符降级 `LIKE`）；集成 `TestV3SC208RAGSearchAndCSRFGuard`（含 2 字短词「回滚」、`includeGlobal=0`）；端到端 `web/e2e/projects.spec.ts`（单独运行：项目与全局各检索命中 1 条）。片段的高亮见第三节第 1 条
- [x] **FR-235 删除文档同步清理** — 集成 `TestV3SC208RAGSearchAndCSRFGuard`（删除后不再命中、磁盘文件已删）
- [x] **FR-236 v0.1 与 v0.2 全部兼容** — 测试 `store.TestMigration005KeepsV02Tasks`；演练 `TestV2DrillCLI`（含 `tgw --version` 断言已更新为 `tgw 0.3.0`）与 `tests/drill` 全量；v0.1、v0.2 的单元与集成测试随 `check.ps1` 全量通过（见 Notes）

## 二、成功标准

| 成功标准 | 结果 | 证据与实测 |
| --- | --- | --- |
| SC-201 项目并发隔离 | [x] 通过 | 单元 `TestPickProjectMaxConcurrent`、`TestProjectSerialEndToEnd`；集成 `TestV3SC201ProjectConcurrencyAndCRUD`：项目 A 提交 3 个任务，轮询观察到的同时执行数最大值为 1（断言 `> 1` 即失败）且项目 B 与 A 同时在执行（互不阻塞） |
| SC-202 Spec 三步闭环 | [x] 通过 | 集成 `TestV3SC202SpecKitThreeStepLoop`：生成 → `reviewing` → 预览 → 修订 → 确认 → 生成草稿 → 调度 → 全部完成，未确认前生成队列 409 |
| SC-203 默认目录与隐藏属性 | [x] 通过 | 单元 `TestLayoutDefault`、`TestLayoutHiddenOnWindows`；集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`：不传 `--data-dir` 时在目标同级生成 `.tgw` 与 `.tmp`，Windows 下两者均带隐藏属性 |
| SC-204 旧 `./data` 无损迁移 | [x] 通过 | 单元 `TestMigrateLegacyData`；集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`：历史记录保留、原 `./data` 完好 |
| SC-205 `.tmp` 安全清理 | [x] 通过 | 单元 `TestCleanTmpSkipsActive`、`TestCleanTmpAll`；集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`：`freed` 等于闲置文件字节数，跳过项不少于 1，运行中文件未被删除 |
| SC-206 记忆归档脱敏与注入 | [x] 通过 | 集成 `TestV3SC206SC207MemoryAttachmentsAndMasking`：归档文件与 `MEMORY.md` 不含 Key 明文，同项目下一个任务的 `full_prompt` 含摘要与三个目录路径 |
| SC-207 附件分流 | [x] 通过 | 集成 `TestV3SC206SC207MemoryAttachmentsAndMasking`：附件落在 `.tmp/<uuid>/attachments/`，提示词引用该路径，清理后附件消失而记忆完好 |
| SC-208 RAG 本地全文检索 | [x] 通过 | 单元 `TestRAGFullTextSearch`；集成 `TestV3SC208RAGSearchAndCSRFGuard`：中英文关键词（含 2 字与 ≥3 字）命中正确文档并返回片段，删除后不再命中且磁盘文件已清理 |
| SC-209 看板与端到端回归 | [x] 通过 | `scripts/check.ps1 -WithDrill` 零缓存全量：Go 全部包通过（`tests/drill` 621.3 秒、`tests/integration` 106.9 秒），看板 16 个测试文件 100 个用例通过；端到端 `web/e2e` 4 个用例通过（Edge，47.1 秒） |
| SC-210 可执行文件交付 | [x] 通过 | `tgw --version` 输出 `tgw 0.3.0`；零缓存 `scripts/check.ps1 -WithDrill` 880.6 秒退出码 0；浏览器端到端 4/4 通过。构建记录见 [tasks.md](../tasks.md) 的 T224 |

## 三、与规格原文不一致、但没有改规格的地方

1. **FR-234 的高亮**：规格与接口契约写「高亮片段」。FTS5 路径（查询词 ≥ 3 字符）返回的片段里命中词两侧确有 `[`、`]` 标记，
   但**看板按纯文本显示，没有渲染成高亮**；`LIKE` 降级路径（1–2 字符）截出的片段本身也没有标记。
2. **FR-215 的拖拽排序**：规格写「拖拽/按钮调整排序」。实现是**上移/下移按钮**，没有做拖拽。

以上两条是实现者的判断，是否接受由评审者决定；如需按原文补齐，先修订 `tasks.md` 再实现。

## 四、没有验证的部分

- **真实的 agent 生成规范的质量**：SC-202 用的是假 agent（按脚本写出 `spec.md` 与 `tasks.md`）。真实 Claude Code / Codex 按 Spec Kit 模板生成的规范内容是否符合预期、修订是否能续接会话改对地方，没有用真实 agent 验证过（v0.3 不含真实环境演练）。
- **`.tgw` 路径修改后的重启生效**：集成测试验证了引导文件的写入与 `restartReasons`，以及 `cli` 从引导文件解析地址；**没有在真实进程上改完 `.tgw` 路径后重启**，验证新目录里建出完整的库与密钥。
- **超过 50MB 的附件与 5MB 的知识库文件**：只测了用缩小上限的方式触发超限（单元测试把上限设为 1KB），没有真的上传 50MB / 5MB 的文件。
- **跨平台**：隐藏属性只在 Windows 上实现与验证（`hidden_windows.go`）；其他平台靠 `.` 前缀约定，实现所用的机器上没有测过。
- **T079（WSL 或容器里的 agent 访问网关）**：v0.1 留下的一项，v0.3 没有改变监听机制，仍未验证。

## Notes

- 清单由实现者在任务 T223 里写成。`[x]` 的依据是 2026-12-14 的运行：零缓存 `scripts/check.ps1 -WithDrill` 全量（880.6 秒，全部通过）与端到端 `web/e2e`（4 个用例，47.1 秒，Edge）。
- 为了让全量回归稳定通过，这一轮修了三处与 v0.3 功能无关的既有问题，都记在 [tasks.md](../tasks.md) 的 T224：
  `PurgeBefore` 用跨语句的 `SELECT changes()` 统计删除行数（并发下会读到别的语句的计数）、`TestScanRealRun` 在全量并发下冷启动超过 5 秒默认超时、两个文件没有过 `gofmt`。
- 清单里出现的测试名都对照过仓库里真实存在的函数（Go 用 `grep "^func Test"`，看板用 `it(...)` 的标题原文或其起始部分）。
  `TestScanRealRun` 在无法创建符号链接时会 `t.Skip`（Windows 需要开发者模式或管理员）；在这台机器上它实际运行并通过（`go test -count=1 -v ./internal/agent -run TestScanRealRun` 输出 `PASS`，2.18 秒）。
- 本清单不替评审者做决定：第一、二节里所有 `[x]` 表示「有证据」，第三节的两处取舍与第四节的缺口是否可以接受，由评审者判断。
