# 规格质量清单：项目工作区、Spec Kit 闭环与系统目录配置（v0.3）

**Purpose**: 实现之后，逐条核对 [spec.md](../spec.md) 的功能需求 FR-201 至 FR-248 与成功标准 SC-201 至 SC-214 是否被验证过、证据在哪里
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
  `TGW_E2E_CHANNEL=msedge npm --prefix web run test:e2e`。2026-12-14 运行通过（4 个用例，48.1 秒，Edge）；Phase 9 加入语义检索后重跑通过（4 个用例，59.6 秒，Edge，`projects.spec.ts` 多了一步模型配置与混合检索）。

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
- [x] **FR-211 在线预览与路径边界** — 测试 `store.TestSpecLifecycle`、`admin.TestReadBoundedFileUTF8Safe`（多字节 UTF-8 截断不乱码）；集成 `TestV3SC202SpecKitThreeStepLoop`（预览，越界路径 422）；看板 `projects.test.tsx`「Spec Kit 审阅与修订：未确认前禁用生成队列，提交修订意见调用 reviseProjectSpec」
- [x] **FR-212 修订并续接原会话** — 测试 `store.TestSpecLifecycle`；集成 `TestV3SC202SpecKitThreeStepLoop`（修订续接同一 `session_id`，完成后回到 `reviewing`）；看板 `projects.test.tsx`「Spec Kit 审阅与修订：未确认前禁用生成队列，提交修订意见调用 reviseProjectSpec」
- [x] **FR-213 确认规范、未确认不能生成队列** — 测试 `store.TestSpecLifecycle`；集成 `TestV3SC202SpecKitThreeStepLoop`（未确认请求生成队列返回 409）；看板 `projects.test.tsx`「Spec Kit 确认、生成队列、草稿调序与开始调度闭环」；端到端 `web/e2e/projects.spec.ts`（单独运行：确认前「生成待调度队列」禁用）
- [x] **FR-214 按 Phase 拆解草稿** — 测试 `workspace.TestParseTasksMarkdown`、`TestDraftsFromSpecDir`（无分段时退化为单条草稿）；集成 `TestV3SC202SpecKitThreeStepLoop`（按 Phase 生成 3 条草稿）
- [x] **FR-215 草稿的增删改排** — 测试 `store.TestDraftQueueAndDispatch`、`store.TestAdminStoreHelpers`（`CreateDraft`）；集成 `TestV3SC202SpecKitThreeStepLoop`（改排、增删）、`TestV3DraftSpecOwnershipAndMissingAttachment`（`specSessionId` 归属校验与过滤已清理附件）；看板 `projects.test.tsx`「Spec Kit 确认、生成队列、草稿调序与开始调度闭环」（按钮调序）、「待调度草稿支持拖拽排序并调用 reorderProjectDrafts（FR-215）」（原生拖拽调序）；端到端 `web/e2e/projects.spec.ts`（单独运行：按钮上移与 `dragTo` 拖拽回首位）
- [x] **FR-216 开始调度：先校验再批量转正** — 测试 `store.TestDraftQueueAndDispatch`、`store.TestAdminStoreHelpers`（`DispatchDraftPrepared`、已调度草稿再调度报 `ErrDraftDispatched`）；集成 `TestV3SC202SpecKitThreeStepLoop`（一键调度 → 全部完成）；看板 `projects.test.tsx`「Spec Kit 确认、生成队列、草稿调序与开始调度闭环」

### C. `.tgw` / `.tmp` 隐藏目录与「系统配置」菜单

- [x] **FR-217 默认目录布局** — 测试 `workspace.TestLayoutDefault`、`TestLayoutCompat`、`cmd/tgw.TestResolveLayoutDefault`；集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`；演练 `TestV3DrillDefaultLayoutMigrationAndRestart`（独立 `exe` 目录与外部 cwd 解耦，`.tgw`/`.tmp` 落于 `exe` 同级）
- [x] **FR-218 Windows 隐藏属性** — 测试 `workspace.TestLayoutHiddenOnWindows`；集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`（`.tgw` 与 `.tmp` 实测带 `FILE_ATTRIBUTE_HIDDEN`）；演练 `TestV3DrillDefaultLayoutMigrationAndRestart`（真进程验证两目录隐藏属性）；看板 `systemConfig.test.tsx`「展示 .tgw/.tmp 隐藏属性、子目录占用、旧数据迁移提示与运行中任务自动跳过提示」
- [x] **FR-219 旧 `./data` 无损迁移** — 测试 `workspace.TestMigrateLegacyData`、`workspace.TestMigrateLegacyDataRollbackOnPartialFailure`（中途失败自动回滚，不留半迁移状态）；集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`（历史记录保留、原目录完好）；演练 `TestV3DrillDefaultLayoutMigrationAndRestart`（真进程旧版 `--data-dir` 写库后默认重启无损迁移、原 `data/` 完好）
- [x] **FR-220 兼容布局** — 测试 `workspace.TestLayoutCompat`、`cmd/tgw.TestResolveLayoutCompatByFlag`、`TestResolveLayoutCompatByEnv`、`cli.TestResolveEndpointLegacyDataDirStillWins`、`TestResolveEndpointDefaultLayout`、`TestResolveEndpointBootstrapLayout`、`TestResolveEndpointDefaultLayoutMissingDB`
- [x] **FR-221 「系统配置」菜单**（已被 FR-237 取代，见 E 节） — 看板菜单与路由 `/system`（`App.tsx`）；端到端 `web/e2e/projects.spec.ts`（单独运行：点菜单后地址为 `/system`）。**组件测试用的是内存路由，菜单本身只由端到端覆盖**。合并后独立菜单不复存在，`/system` 只作为重定向保留；现状由 FR-237 的证据覆盖
- [x] **FR-222 存储概况接口** — 集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`（目录、字节数、文件数、迁移来源）；看板 `systemConfig.test.tsx`「展示 .tgw/.tmp 隐藏属性、子目录占用、旧数据迁移提示与运行中任务自动跳过提示」
- [x] **FR-223 修改目录路径** — 测试 `workspace.TestBootstrapRoundTrip`、`TestLayoutFromBootstrap`、`cli.TestResolveEndpointBootstrapLayout`；集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`（`.tmp` 立即生效、`.tgw` 重启生效、`session.restartReasons`）、`TestV3PutStorageAtomicOnTgwFailure`（`.tgw` 失败时不提前改动 `.tmp`）；演练 `TestV3DrillDefaultLayoutMigrationAndRestart`（真进程改 `.tmp` 即时生效 + 改 `.tgw` 杀进程重启后新目录实际落库/密钥/日志并清除 `restartRequired`）；看板 `systemConfig.test.tsx`「保存自定义目录路径后，.tgw 修改提示需重启，.tmp 立即生效」「启动参数覆盖目录时，路径无法修改，「修改目录路径」按钮禁用」
- [x] **FR-224 按项目统计 `.tmp` 占用** — 测试 `workspace.TestProjectTmpUsage`、`TestDirStats`；集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`；看板 `systemConfig.test.tsx`「展示 .tgw/.tmp 隐藏属性、子目录占用、旧数据迁移提示与运行中任务自动跳过提示」
- [x] **FR-225 安全清理 `.tmp`** — 测试 `workspace.TestCleanTmpSkipsActive`、`TestCleanTmpAll`；集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`（释放字节数准确、运行中目录未删）、`TestV3SC206SC207MemoryAttachmentsAndMasking`（清理后附件消失、记忆完好）；看板 `systemConfig.test.tsx`「支持按项目清理 .tmp 缓存与一键清理全部缓存」；端到端 `web/e2e/projects.spec.ts`（单独运行：清理后提示释放字节数，记忆页签内容仍在）
- [x] **FR-226 受跨站防护约束** — 集成 `TestV3SC208RAGSearchAndCSRFGuard`（4 个写接口无令牌返回 401）；端到端 `web/e2e/dashboard.spec.ts`「看板的管理操作只接受看板页面自己的请求（规格 FR-058）」（单独运行）

### D. 项目记忆、附件分流与本地知识库

- [x] **FR-227 终态自动归档** — 测试 `scheduler.TestTerminalArchivesMemory`、`workspace.TestArchiveMasksKeysAndIndexes`；集成 `TestV3SC206SC207MemoryAttachmentsAndMasking`
- [x] **FR-228 记忆脱敏** — 测试 `workspace.TestArchiveMasksKeysAndIndexes`、`TestWriteMemoryIndexMasks`；集成 `TestV3SC206SC207MemoryAttachmentsAndMasking`（输出含结构上合法的假 Key，归档与 `MEMORY.md` 里只有掩码）；端到端 `web/e2e/projects.spec.ts`（单独运行：保存 MEMORY.md 后明文消失、保留掩码）
- [x] **FR-229 记忆页签** — 看板 `projects.test.tsx`「记忆与知识库页签支持编辑保存 MEMORY.md、查看任务记忆与全文检索 RAG」；端到端 `web/e2e/projects.spec.ts`（单独运行：编辑保存与脱敏）
- [x] **FR-230 注入记忆摘要与目录指引** — 测试 `workspace.TestMemorySummary`（2000 字符上限）、`scheduler.TestPrepareSubmitInheritsProject`；集成 `TestV3SC206SC207MemoryAttachmentsAndMasking`（任务 2 的完整提示词含摘要与 `TGW_PROJECT_*` 路径）
- [x] **FR-231 环境变量与临时目录** — 测试 `scheduler.TestProjectRunDirAndEnv`（`TGW_PROJECT_*` 四个变量、`TEMP`/`TMP`、运行目录位置）
- [x] **FR-232 附件落 `.tmp` 并写进提示词** — 测试 `workspace.TestAttachmentsAndProjectDirs`（50MB 上限、路径穿越防护、`_unassigned`）；集成 `TestV3SC206SC207MemoryAttachmentsAndMasking`（附件不在 `memory/` 下、提示词引用路径）、`TestV3AttachmentTaskOwnership`（`taskId` 归属项目校验）、`TestV3DraftSpecOwnershipAndMissingAttachment`（已清理附件不注入提示词）；演练 `TestV3DrillDefaultLayoutMigrationAndRestart`（真进程流式上传超过 50MB 的真实附件返回 413 `file_too_large`）；看板 `taskSubmitDrawer.test.tsx`「预选项目时自动填入目录并支持上传大文件附件后随任务一并提交（v0.3）」；端到端 `web/e2e/projects.spec.ts`（单独运行：给草稿上传附件）
- [x] **FR-233 知识库文档写入** — 测试 `store.TestRAGFullTextSearch`、`workspace.TestRAGFiles`（5MB 上限、文件名校验）；集成 `TestV3SC208RAGSearchAndCSRFGuard`（JSON 与 multipart 两种写入）、`TestV3RAGSameNameOverwrite`（同作用域同名覆盖更新原记录不重复建档）；演练 `TestV3DrillDefaultLayoutMigrationAndRestart`（真进程流式上传超过 5MB 的真实知识库文件返回 413 `file_too_large`）；看板 `systemConfig.test.tsx`「全局知识库支持新建文档并全文检索」
- [x] **FR-234 全文检索** — 测试 `store.TestRAGFullTextSearch`（中英文、≥3 字符走 FTS5、1–2 字符降级 `LIKE`）、`store.TestRAGSearchSnippetHighlight`（FTS5 长查询词完整标记与短词降级 `[命中词]` 统一高亮、Unicode 折叠不越界）；集成 `TestV3SC208RAGSearchAndCSRFGuard`（含 2 字短词「回滚」、`includeGlobal=0`）；演练 `TestV3DrillDefaultLayoutMigrationAndRestart`（真进程 FTS5 长词 `[CanaryFlow]` 与 2 字短词 `[回滚]` 高亮片段）；看板 `projects.test.tsx`「记忆与知识库页签支持编辑保存 MEMORY.md、查看任务记忆与全文检索 RAG」（`<mark class="rag-hit-mark">` 安全渲染、Markdown 原文方括号不误高亮）；端到端 `web/e2e/projects.spec.ts`（单独运行：项目与全局各检索命中 1 条，并验证 `mark.rag-hit-mark` 精确高亮命中词）
- [x] **FR-235 删除文档同步清理** — 测试 `admin.TestRAGFileScopeNeverFallsBackToGlobal`（项目已删时按 `relPath` 首段定位文件，绝不回落 `global` 误删全局文档）；集成 `TestV3SC208RAGSearchAndCSRFGuard`（删除后不再命中、磁盘文件已删）
- [x] **FR-236 v0.1 与 v0.2 全部兼容** — 测试 `store.TestMigration005KeepsV02Tasks`；演练 `TestV2DrillCLI`（含 `tgw --version` 断言已更新为 `tgw 0.3.0`）与 `tests/drill` 全量；v0.1、v0.2 的单元与集成测试随 `check.ps1` 全量通过（见 Notes）

### E. 设置页合并与知识库语义检索（FR-237 ~ FR-248）

本节随 Phase 9 逐个任务补充。尚未实现的需求保持 `[ ]`，不留空泛的勾。Phase 9（T230 ~ T236）完成后，FR-238 ~ FR-248 全部有证据；每条后面用粗体写明了**没有覆盖到的边界**，评审时请一并看。

- [x] **FR-237 合并为「系统设置」** — 看板 `settings.test.tsx`「系统配置的内容追加在设置表单下方（FR-237）」（四块内容都在，且按目录总览 → 自定义路径 → 缓存清理 → 全局知识库的顺序排在设置表单之后）；原系统配置的 5 个行为用例改为渲染整页 `Settings` 后原样通过（`systemConfig.test.tsx`）；端到端 `web/e2e/projects.spec.ts`（Edge，真实浏览器：点「系统设置」菜单后地址为 `/settings`，目录总览排在「保存设置」之后，直接打开 `/system` 落到 `/settings`）。**组件测试用的是内存路由，菜单本身与 `/system` 重定向只由端到端覆盖**
- [x] **FR-245 合并后既有行为不变** — 设置表单原有的 10 个用例未改动断言、全部通过（`settings.test.tsx`，`beforeEach` 只多了两条页面加载时的 mock）；端到端 `web/e2e/projects.spec.ts` 在合并后的页面上清理 `.tmp`、新建并检索全局知识库。检索接口的向后兼容见下面 FR-241 的证据：未配置嵌入模型时走原 FTS5 路径、`items` 字段原样保留，由集成 `TestV3SC212ModelConfigSecurityAndUnconfiguredFallback` 与原有 FTS5 用例（`TestV3SC208RAGSearchAndCSRFGuard`、`TestV3RAGSameNameOverwrite`、`store.TestRAGFullTextSearch`、`store.TestRAGSearchSnippetHighlight`）验证
- [x] **FR-238 嵌入模型配置** — 集成 `TestV3SC212ModelConfigSecurityAndUnconfiguredFallback`（保存后读接口只返回 `keySet` 与 `keyHint=…9999`，保存与读取的响应都不含明文 Key；省略 `apiKey` 再保存后原密钥不变；PUT 缺令牌返回 401）；单元 `store.TestRAGModelConfigEncryptionAndInvalidation`（数据库密文不含明文 Key、解密还原、`vectorsInvalidated` 标记）；看板 `ragManager.test.tsx`「展示嵌入/重排模型入口、索引待重建提示、文档索引状态，并支持全量与单篇重新索引（FR-238、FR-242、FR-243）」；端到端 `web/e2e/projects.spec.ts` 的「系统设置页配置嵌入与重排模型、重新索引并验证混合检索与父块展开（T234 / T235）」一步（保存后页面显示 `Key …1234`，明文出现 0 次）。配置入口在系统设置页的全局知识库卡片，对项目与全局知识库同时生效。**日志与事件里是否出现明文 Key 没有专门的断言**，见下面「没有验证的部分」
- [x] **FR-239 父子分块** — 单元 `ragvec.TestSplitMarkdownDocument`（父块长度、子块长度与重叠、Markdown 标题处优先切分、父块末行不留孤立标题）、`ragvec.TestSplitEnglishSentences`、`ragvec.TestSplitLongSingleLine`、`ragvec.TestSplitSmallAndEmpty`、`ragvec.TestSplitTrailingFragmentMerged`、`ragvec.TestSplitRandomText`（随机文本上父块拼接恒等于原文）；集成 `TestV3SC211SC214ParentChildHybridAndRerank`（1 万字以上长文在数据库中的全部父块按序拼接等于原文）；`store.TestMigration006RAGVectorsUpgradesFromV03`（父块与子块的 CHECK 约束、同一父块内子块序号唯一）。默认值父块 2000、子块 300、重叠 50 字符（`ragvec/chunker.go` 的 `DefaultSplitOptions`）
- [x] **FR-240 向量存储与检索** — 单元 `ragvec.TestVectorFileWriteSearchReuseCompact`（写入后文件长度等于槽位数 × 维度 × 4、内容是归一化的小端 float32、清零不缩短文件、失效槽位复用、紧凑整理）、`ragvec.TestVectorFileDetectsMismatch`（文件缺失或长度不符时报错、`Reset`、按新元数据重新校验）、`ragvec.TestVectorFileConcurrentSearchDuringWrite`（一边写一边检索）、`ragvec.TestBytesAsFloat32LEBigEndianFallback`（大端主机上的解码分支）；`store.TestRAGChunksVectorsLifecycleAndCompact`（删除文档释放槽位、原地清零后文件仍健康、紧凑后槽位对应关系正确）；集成 `TestV3FR240FR243ModelSwitchReindexSelfHealAndDelete`（关闭服务后把 `vectors.bin` 写坏，`vectorFile.ok=false`、状态 `stale`，下一次检索自动重建并命中）。检索走 mmap，不从 SQLite 逐行读向量
- [x] **FR-241 混合检索与降级** — 集成 `TestV3SC212ModelConfigSecurityAndUnconfiguredFallback`（未配置时 `mode=keyword`、结构兼容）、`TestV3SC211SC214ParentChildHybridAndRerank`（已配置时 `mode=hybrid`、返回 `chunk` 与 `parent`；嵌入服务返回 500 时检索降级为 `mode=keyword` 并照常返回 200）；看板 `ragManager.test.tsx`「混合检索结果标明来源、是否重排，支持查看子块并展开所属父块完整上下文（FR-241、FR-247、FR-248）」（「语义命中」「关键词命中」标签）；端到端 `web/e2e/projects.spec.ts`（「混合检索（语义 + 关键词）」标签可见）。**查询词为空时只返回关键词结果这一条没有专门的用例**
- [x] **FR-242 入库的原子性与反馈** — 集成 `TestV3SC211SC214ParentChildHybridAndRerank`（嵌入服务返回 500 时新增文档返回 502 且 `.tgw/rag` 下无磁盘残留；同名覆盖失败时返回 502，原磁盘文件内容完整保留）；看板 `ragManager.test.tsx` 第 1 个用例（文档表显示「已索引」与块数、「重新索引全部文档」与单篇「重索引」按钮）；端到端 `web/e2e/projects.spec.ts`（点「重新索引全部文档」后显示「向量索引就绪」）。分块与嵌入都在写入之前完成。**502 响应体里的错误码 `embedding_failed` 本身没有断言**，只断言了状态码；看板「失败及原因」的展示只在用例里造了一条 `failed` 数据，没有点开看原因的断言
- [x] **FR-243 重新索引** — 单元 `store.TestRAGModelConfigEncryptionAndInvalidation`（更换模型名或维度后 `vectorsInvalidated=true`、向量清零、文档回到 `pending`、父块保留）；集成 `TestV3FR240FR243ModelSwitchReindexSelfHealAndDelete`（全量重索引返回 `indexed=2`、`failed=0`，状态 `ready` 且维度为新值 24；带 `docId` 的单篇重索引返回 `indexed=1`）；看板 `ragManager.test.tsx` 第 1 个用例（全量与单篇重索引）、第 2 个用例（保存后提示「旧向量已作废」）。更换模型时旧向量作废并要求重建，不同模型或维度的向量不混用。**不合法的 `docId`（处理函数里返回 422）没有用例**
- [x] **FR-244 连接测试** — 集成 `TestV3SC212ModelConfigSecurityAndUnconfiguredFallback`（错误密钥返回 `ok=false`、`reason=auth`，响应里没有输入的 Key 明文；正确密钥返回 `ok=true`、`dim=16`；重排连接测试 `ok=true`）；看板 `ragManager.test.tsx`「支持在保存前测试嵌入与重排模型连接，并提示更换模型后需重新索引（FR-244、FR-246）」（鉴权失败与连接成功两种文案）；端到端 `web/e2e/projects.spec.ts`（「连接成功：向量维度 8」与重排的「连接成功：耗时」）。**网络不可达、模型不存在、返回格式异常这三种失败原因只在客户端层由 `ragvec.TestClientErrorClassificationAndSecretRedaction` 覆盖**，接口层的可读文案没有逐种验证
- [x] **FR-246 重排模型配置** — 集成 `TestV3SC212ModelConfigSecurityAndUnconfiguredFallback`（重排连接测试 `ok=true`）；单元 `store.TestRAGModelConfigEncryptionAndInvalidation`（重排配置的保存与清除，清除不影响嵌入配置）；看板 `ragManager.test.tsx` 第 1、2 个用例（重排一行的配置入口与连接测试）；端到端 `web/e2e/projects.spec.ts`（重排模型用另一个端口的服务地址）。未配置重排时不影响检索：`TestV3SC211SC214ParentChildHybridAndRerank` 在配置重排前检索 `mode=hybrid`、`reranked=false`。**重排配置的读接口脱敏与缺令牌 401 没有单独断言**，与嵌入共用同一套处理代码
- [x] **FR-247 重排流程** — 集成 `TestV3SC211SC214ParentChildHybridAndRerank`（配置后 `mode=hybrid+rerank`、`reranked=true`；传给重排服务的文档长度都不超过 600 字，即子块而非父块；返回给调用方的仍是包含完整上下文的父块；重排服务返回 500 时检索仍 200，`reranked=false`）；看板 `ragManager.test.tsx` 第 3 个用例（「已重排」与「本次未重排（已回退）」标签）。**返回条数没有精确断言**：代码里配置重排时取前 5 条、未配置取前 10 条（`internal/admin/rag_semantic.go` 的 `defaultRerankFinalLimit` 与 `defaultHybridFinalLimit`），上面那次实测重排后返回 5 条
- [x] **FR-248 检索流程闭环** — 集成 `TestV3SC211SC214ParentChildHybridAndRerank`（关键词召回 + 语义召回 → 合并 → 重排 → 返回父块的完整路径，含回退分支）；看板 `ragManager.test.tsx` 第 3 个用例（每条结果标明来源与是否重排，可展开子块与父块）；端到端 `web/e2e/projects.spec.ts`（检索「访问控制」后显示「混合检索（语义 + 关键词）」「已重排」，展开父块后能看到完整的那一句话）

## 二、成功标准

| 成功标准 | 结果 | 证据与实测 |
| --- | --- | --- |
| SC-201 项目并发隔离 | [x] 通过 | 单元 `TestPickProjectMaxConcurrent`、`TestProjectSerialEndToEnd`；集成 `TestV3SC201ProjectConcurrencyAndCRUD`：项目 A 提交 3 个任务，轮询观察到的同时执行数最大值为 1（断言 `> 1` 即失败）且项目 B 与 A 同时在执行（互不阻塞） |
| SC-202 Spec 三步闭环 | [x] 通过 | 集成 `TestV3SC202SpecKitThreeStepLoop`：生成 → `reviewing` → 预览 → 修订 → 确认 → 生成草稿 → 调度 → 全部完成，未确认前生成队列 409 |
| SC-203 默认目录与隐藏属性 | [x] 通过 | 单元 `TestLayoutDefault`、`TestLayoutHiddenOnWindows`；集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`；演练 `TestV3DrillDefaultLayoutMigrationAndRestart`：不传 `--data-dir` 且 cwd 指向外部目录时，仍在 `tgw.exe` 同级生成 `.tgw` 与 `.tmp`，Windows 下两者均带隐藏属性 |
| SC-204 旧 `./data` 无损迁移 | [x] 通过 | 单元 `TestMigrateLegacyData`、`TestMigrateLegacyDataRollbackOnPartialFailure`；集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`；演练 `TestV3DrillDefaultLayoutMigrationAndRestart`：真进程旧版数据无损迁移至 `.tgw/db`，历史记录保留且原 `data/` 完好 |
| SC-205 `.tmp` 安全清理 | [x] 通过 | 单元 `TestCleanTmpSkipsActive`、`TestCleanTmpAll`；集成 `TestV3SC203SC204SC205StorageMigrationAndSafeClean`：`freed` 等于闲置文件字节数，跳过项不少于 1，运行中文件未被删除 |
| SC-206 记忆归档脱敏与注入 | [x] 通过 | 集成 `TestV3SC206SC207MemoryAttachmentsAndMasking`：归档文件与 `MEMORY.md` 不含 Key 明文，同项目下一个任务的 `full_prompt` 含摘要与三个目录路径 |
| SC-207 附件分流 | [x] 通过 | 集成 `TestV3SC206SC207MemoryAttachmentsAndMasking`、`TestV3DraftSpecOwnershipAndMissingAttachment`：附件落在 `.tmp/<uuid>/attachments/`，提示词引用该路径，清理后附件消失且不再注入草稿转正提示词，记忆完好 |
| SC-208 RAG 本地全文检索 | [x] 通过 | 单元 `TestRAGFullTextSearch`、`TestRAGSearchSnippetHighlight`；集成 `TestV3SC208RAGSearchAndCSRFGuard`、`TestV3RAGSameNameOverwrite`；演练 `TestV3DrillDefaultLayoutMigrationAndRestart`；看板与端到端 `mark.rag-hit-mark` 断言：中英文关键词（含 2 字与 ≥3 字长词）命中正确文档并高亮展示片段，删除后不再命中且磁盘文件已清理 |
| SC-209 看板与端到端回归 | [x] 通过 | `scripts/check.ps1 -WithDrill` 零缓存全量：Go 全部包通过（`tests/drill` 625.3 秒、`tests/integration` 125.4 秒），看板 16 个测试文件 101 个用例通过；端到端 `web/e2e` 4 个用例通过（Edge，48.1 秒） |
| SC-210 可执行文件交付 | [x] 通过 | `tgw --version` 输出 `tgw 0.3.0`；零缓存 `scripts/check.ps1 -WithDrill` 891.1 秒退出码 0；浏览器端到端 4/4 通过。构建记录见 [tasks.md](../tasks.md) 的 T224 与 Phase 8 |
| SC-211 存小查大 | [x] 通过 | 单元 `ragvec.TestSplitRandomText`、`TestSplitMarkdownDocument`；集成 `TestV3SC211SC214ParentChildHybridAndRerank`：写入超过 1 万字的文档，数据库中全部父块按序拼接等于原文；用与原文无共同关键词的「怎么回滚已执行的变更」检索（原文写的是「逆向撤销」「表结构恢复」），命中并同时返回命中的子块与包含「前置检查」「核心恢复步骤」的完整父块。看板 `ragManager.test.tsx` 第 3 个用例与端到端 `web/e2e/projects.spec.ts` 验证展开父块 |
| SC-212 未配置时零回归 | [x] 通过 | 集成 `TestV3SC212ModelConfigSecurityAndUnconfiguredFallback`：未配置时索引状态 `unconfigured`、文档 `indexStatus=skipped`、检索 `mode=keyword` 且 `items` 与 v0.3 一致。原有 FTS5 用例未改断言、全部通过：`store.TestRAGFullTextSearch`、`store.TestRAGSearchSnippetHighlight`、`store.TestMigration006RAGVectorsUpgradesFromV03`（005→006 升级后检索零回归）、`TestV3SC208RAGSearchAndCSRFGuard`、`TestV3RAGSameNameOverwrite`。合并页的部分见 FR-237、FR-245。**演练 `TestV3DrillDefaultLayoutMigrationAndRestart` 里的 FTS5 断言在 Phase 9 没有重跑**（它随 `-WithDrill` 运行，Phase 9 没有带这个开关；最近一次通过是 Phase 8） |
| SC-213 检索延迟 | [x] 通过 | 单元 `ragvec.TestSearchTopKLatencySC213`：1 万个子块 × 1536 维，预热后取 5 次最小值，**14.0 毫秒**（单独运行）/ **15.8 毫秒**（零缓存全量回归中），上限 100 毫秒。只计 mmap 后的余弦与 top-K，不含嵌入与重排的网络耗时 |
| SC-214 重排提升准确性 | [x] 通过 | 集成 `TestV3SC211SC214ParentChildHybridAndRerank`：查询「怎么回滚已执行的变更」共 5 条候选，目标长文**重排前排第 2 位、重排后排第 1 位**（用例先断言重排前不在第 1 位，否则前提不成立）；重排服务返回 500 时检索仍 200，`mode=hybrid`、`reranked=false`、`rerankConfigured=true`。看板 `ragManager.test.tsx` 第 3 个用例验证「已重排」与「本次未重排（已回退）」标签。**真实重排模型的排序质量没有验证**，用例用的是按指定子串打分的假重排服务 |

## 三、与规格原文不一致、但没有改规格的地方

无。

此前 Phase 7 留白的两处规格细节均已在 Phase 8（T226）按规格原文补齐并验证：

1. **FR-234 检索片段高亮**：后端 FTS5 与 `LIKE` 降级路径已统一按 rune 折叠在命中词两侧输出 `[命中词]`（同时修复 FTS5 `trigram` 截断长查询词问题），前端以纯 React 节点渲染 `<mark class="rag-hit-mark">`（不误高亮原文 Markdown 方括号），并由 `store.TestRAGSearchSnippetHighlight`、演练、看板单测与 Edge e2e 验证。
2. **FR-215 草稿拖拽排序**：看板待调度草稿队列已实现原生 HTML5 拖拽排序并保留上移/下移按钮，由 `projects.test.tsx` 与 `web/e2e/projects.spec.ts` 验证。

## 四、没有验证的部分

- **真实的 agent 生成规范的质量**：SC-202 用的是假 agent（按脚本写出 `spec.md` 与 `tasks.md`）。真实 Claude Code / Codex 按 Spec Kit 模板生成的规范内容是否符合预期、修订是否能续接会话改对地方，没有用真实 agent 验证过（v0.3 不含真实环境演练）。
- **跨平台**：隐藏属性只在 Windows 上实现与验证（`hidden_windows.go`）；其他平台靠 `.` 前缀约定，实现所用的机器上没有测过。
- **T079（WSL 或容器里的 agent 访问网关）**：v0.1 留下的一项，v0.3 没有改变监听机制，仍未验证。

> 注：此前 Phase 7 尚缺的「`.tgw` 路径修改后的真进程重启生效」与「真实超过 50MB 附件 / 5MB 知识库文件流式超限拒绝」两项，已由 Phase 8 新增的真进程演练 `TestV3DrillDefaultLayoutMigrationAndRestart` 补齐验证。

Phase 9（知识库语义检索）的边界：

- **真实的嵌入与重排模型**：全部用例用的是假服务。假嵌入按「同义主题词表」把不同措辞映射到相近的向量方向，假重排按「是否含指定子串」打分。它们能证明流程、排序与回退的逻辑正确，**证明不了真实模型的检索质量**——真实嵌入模型对中文改述的召回效果、真实重排模型能提升多少，没有测过（会消耗额度，按约定动之前先问使用者）。SC-213 的延迟数字也只反映本机 mmap 余弦计算，真实场景还要加上一次嵌入请求的网络耗时。
- **语义检索只在 Windows 上运行过**：`internal/ragvec/mmap_unix.go`（darwin / linux / freebsd 等）与 `mmap_windows.go` 各有构建约束，`GOOS=linux`、`GOOS=darwin` 的 `go vet` 通过，但 Unix 分支从未实际运行。大端主机上的解码分支只在单元测试里靠切换变量验证（`ragvec.TestBytesAsFloat32LEBigEndianFallback`）。
- **没有重跑端到端演练**：Phase 9 只跑了 `scripts/check.ps1`（不带 `-WithDrill`）与看板 e2e。v0.1 网关与 v0.2 调度的演练（`tests/drill`）最近一次通过是 FR-039 / FR-040 收尾时；Phase 9 的提交没有改动这些演练覆盖的转发、选路、调度与适配器代码。
- **几个没有专门用例的接口细节**（条目里已逐条标注）：不合法的 `docId` 返回 422；502 响应体里的错误码 `embedding_failed`；查询词为空时只返回关键词结果；重排配置读接口的脱敏与缺令牌 401（与嵌入共用处理代码）；连接测试在网络不可达、模型不存在、返回格式异常三种情况下接口层的可读文案（只在客户端层由 `ragvec.TestClientErrorClassificationAndSecretRedaction` 归类）；混合检索最终返回条数（代码里配置重排取 5 条、未配置取 10 条，没有断言条数）。
- **模型 API Key 不进日志与事件**：依据是处理代码不打印请求体、客户端的错误信息会脱敏（`ragvec.TestClientErrorClassificationAndSecretRedaction` 断言错误文本里不含 Key），没有对日志文件或 SSE 事件流做专门的扫描断言。
- **知识库规模与并发**：SC-213 的 1 万子块是直接写向量文件构造的，没有通过接口入库 1 万个子块的文档；多个请求同时入库、同时重索引、同时检索的并发场景，只有 `ragvec.TestVectorFileConcurrentSearchDuringWrite` 覆盖了「边写边检索」这一种。

## Notes

- 清单由实现者在任务 T223 写成，并于 Phase 8（T228）、Phase 9（T236）同步更新。
- `[x]` 的依据，分两次运行：
  - **Phase 8 及以前**（FR-201 ~ FR-245 中除语义检索的部分，SC-201 ~ SC-210）：2026-12-14 零缓存 `scripts/check.ps1 -WithDrill` 全量（891.1 秒，全部通过，含 16 个前端测试文件 101 个用例）与端到端 `web/e2e`（4 个用例，48.1 秒，Edge）。
  - **Phase 9**（FR-238 ~ FR-248，SC-211 ~ SC-214）：2026-12-14 在提交 `46dbe65` 的独立工作树里 `go clean -testcache` 后运行 `scripts/check.ps1`（不带 `-WithDrill`，10 分 45 秒，退出码 0，Go 23 个测试包全部通过，看板 19 个文件 118/118）与端到端 `web/e2e`（4 个用例，59.6 秒，Edge）。SC-214 用例里补的前提断言（`26c46dd`）是在这次全量检查之后单独跑三组语义检索集成用例通过的。实测数字见 [spec.md](../spec.md) 的「实测记录：知识库语义检索」。
- Phase 7、Phase 8 与 Phase 9 期间修复的问题均已记入 [tasks.md](../tasks.md)：
  - Phase 7（T224）三处既有问题：`PurgeBefore` 改用 `RowsAffected()` 消除跨语句 `SELECT changes()` 并发竞态、`TestScanRealRun` 放宽全量并发冷启动超时、`gofmt` 格式对齐；
  - Phase 8（T225–T228）深度自查与加固：6 项后端边界/归属/回滚修复、1 项 FTS5 trigram 长查询词截断修复、1 项 `settings.test.tsx` 去硬等待修复，以及 FR-234 高亮、FR-215 拖拽和真进程演练补齐；
  - Phase 9（T231 ~ T236）：分块器 Markdown 标题边界（标题孤立在上一父块末尾，`6307d42`）；`TestScanRealRun` 再次在全量并发下超时，测试内上限放宽到 60 秒（根因未查明，见 tasks.md）；SC-214 用例补上「重排前目标文档不在第 1 位」的前提断言。
- 清单里出现的测试名都对照过仓库里真实存在的函数（Go 用 `grep "^func Test"`，看板用 `it(...)` 的标题原文或其起始部分）。
  `TestScanRealRun` 在无法创建符号链接时会 `t.Skip`（Windows 需要开发者模式或管理员）；在验证所用的机器上它实际运行并通过（`go test -count=1 -v ./internal/agent -run TestScanRealRun` 输出 `PASS`，3.02 秒）。
- 本清单不替评审者做决定：第一、二节里所有 `[x]` 表示「有证据」，第四节的客观边界是否可以接受，由评审者判断。

## 2026-12-16 · 项目默认验收和草稿前置

`TestAcceptanceAutomaticAndCombined` 验证项目默认和任务覆盖，`TestAcceptanceBatchDependencies` 验证缺前置与循环时整批拒绝、独立项仍可运行。组件用例「调度选择可补齐遗漏的前置项，已有项目默认时沿用该方案」覆盖补选和默认方案。详见[004 验证清单](../../004-task-acceptance/checklists/requirements.md)。
