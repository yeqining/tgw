# 任务清单：项目工作区、Spec Kit 闭环与系统目录配置（v0.3）

**Feature**: `specs/003-project-workspace/` | **Branch**: `v0.3` | **Created**: 2026-12-13

## Phase 1: 规格与基础设施（目录布局 + 隐藏属性 + 旧数据迁移）

- [x] T201 撰写 `specs/003-project-workspace/` 完整规格文档（`spec.md`、`data-model.md`、`plan.md`、`contracts/dashboard-api.md`、`tasks.md`）
- [x] T202 [Test] `internal/workspace/layout_test.go`：先写测试覆盖默认 `.tgw` / `.tmp` 目录生成、Windows `FILE_ATTRIBUTE_HIDDEN` 属性、引导文件 `.tgw-bootstrap.json` 读写、旧 `./data/tgw.db` 自动复制迁移（保留原目录）、`--data-dir` 兼容模式与路径穿越防护
- [x] T203 [Impl] 实现 `internal/workspace/layout.go`、`hidden_windows.go`、`hidden_other.go`、`migrate.go`、`safepath.go`
- [x] T204 [Test] `internal/workspace/cleanup_test.go`：先写测试覆盖目录磁盘占用统计、按项目清理 `.tmp`、全量清理 `.tmp`、以及跳过运行中任务目录的保护
- [x] T205 [Impl] 实现 `internal/workspace/cleanup.go`（`DirStats`、`ProjectTmpUsage`、`CleanTmp`）
- [x] T206 [Impl] 接入 `cmd/tgw/main.go` 与 `cmd/tgw/logging.go`：启动时初始化 `workspace.Layout`（默认 `.tgw` / `.tmp`，`--data-dir` 保持兼容），将日志放 `.tgw/logs/`、库与主密钥放 `.tgw/db/`

## Phase 2: 数据模型与存储层（迁移 `005_workspace.sql` + FTS5）

- [x] T207 [Impl] 新增 `internal/model/project.go`（`Project`、`ProjectSpec`、`TaskDraft`、`TaskAttachment`、`RAGDocument`、`RAGSearchHit`、`StorageStatus` 及校验逻辑），并在 `internal/model/task.go` 扩展 `ProjectID`/`SpecSessionID`/`TaskKind`
- [x] T208 [Impl] 新增 `internal/store/migrations/005_workspace.sql`（5 张新表 + `rag_fts` FTS5 `trigram` 虚拟表 + `tasks` 新增 3 列）
- [x] T209 [Test] `internal/store/workspace_test.go`：先写测试覆盖 004→005 无损迁移、项目 CRUD 与唯一性约束、规范会话状态流转、草稿排序与转正、附件记录、以及 FTS5 中英文全文检索（长词与 1–2 字短词降级）
- [x] T210 [Impl] 实现 `internal/store/projects.go`、`specs.go`、`drafts.go`、`attachments.go`、`rag.go`，并更新 `internal/store/tasks.go` 与 `tasks_list.go` 支持 `project_id`/`spec_session_id`/`task_kind`

## Phase 3: 记忆归档、RAG 文件管理与 Spec Kit 解析引擎

- [x] T211 [Test] `internal/workspace/memory_test.go` & `specparse_test.go`：先写测试覆盖脱敏记忆归档（`sk-tgw-...` 掩码）、`MEMORY.md` 索引更新与精简抽取、项目目录探测（`AGENTS.md`/`.specify`/`specs`）、Spec Kit 提示词模板、以及 `tasks.md` 按 Phase/User Story 自动拆解草稿
- [x] T212 [Impl] 实现 `internal/workspace/memory.go`、`rag.go`、`specparse.go`

## Phase 4: 调度器、agent 适配器与 CLI 扩展

- [x] T213 [Test] `internal/scheduler/project_test.go`：先写测试覆盖项目并发上限（默认 1 串行、不同项目并行）、按项目继承配置与自动注入记忆/RAG/附件路径、运行临时目录与环境变量注入、`ActiveRunDirs` 追踪、以及任务终态记忆归档与规范生成/修订回调
- [x] T214 [Impl] 扩展 `internal/agent`（`Run.ExtraEnv` 透传）与 `internal/scheduler`（`pick.go`、`submit.go`、`prompt.go`、`finish.go`、`scheduler.go`）
- [x] T215 [Test & Impl] 扩展 `internal/cli`：`tgw task submit` 支持 `--project` 并自动按当前目录匹配已登记项目，补充单元测试

## Phase 5: 看板后端接口与全链路集成测试

- [x] T216 [Impl] `internal/admin` 实现项目与目录探测接口（`projects.go`）、Spec Kit 三步闭环接口（`specs.go`）、草稿队列与一键调度接口（`drafts.go`）
- [x] T217 [Impl] `internal/admin` 实现附件上传/删除（`attachments.go`）、项目记忆读写（`memory.go`）、本地知识库 RAG 与 FTS5 搜索（`rag.go`）、系统配置与 `.tmp` 清理（`system.go`），扩展 `api.go`、`stream.go`、`tasks_actions.go`、`tasks_views.go`
- [x] T218 [Test] `tests/integration/v3_workspace_test.go`：端到端集成测试覆盖 SC-201 到 SC-208（项目并发、Spec 三步闭环、记忆脱敏与跨任务注入、附件入 `.tmp` 与清理保护、RAG 检索、系统配置路径切换、跨站防护、密钥零泄露）

## Phase 6: 前端看板（项目工作台 + 系统配置 + 测试）

- [x] T219 [Impl] 新增前端 API 层 `web/src/api/projects.ts`、`web/src/api/system.ts` 及类型定义，在 `App.tsx` 增加左侧「项目」与「系统配置」菜单与路由及重启提示横幅
- [x] T220 [Impl] 实现「项目」列表页 `web/src/pages/Projects.tsx` 与项目详情工作台 `web/src/pages/ProjectDetail.tsx`（规范与队列三步闭环、任务、记忆、知识库、项目设置 5 个页签）
- [x] T221 [Impl] 实现「系统配置」页 `web/src/pages/SystemConfig.tsx`（目录总览、隐藏属性、路径自定义、全局知识库、按项目 `.tmp` 占用与清理），增强 `Tasks.tsx` 与 `TaskSubmitDrawer.tsx`（按项目筛选/创建、附件上传）
- [x] T222 [Test] 新增前端组件测试 `projects.test.tsx`、`systemConfig.test.tsx`，扩展 Playwright e2e 覆盖项目工作台与系统配置页

## Phase 7: 收尾、文档、全量验证与打包交付

- [x] T223 版本号升级为 `0.3.0`（`cmd/tgw/main.go`），更新 `README.md`、`AGENTS.md` 与 `specs/003-project-workspace/checklists/requirements.md`
- [x] T224 零缓存运行全量 `scripts/check.ps1 -WithDrill`、构建 `tgw.exe`、运行 Edge Playwright e2e，确认全部通过并勾选全部任务后交付 `tgw.exe`

## Phase 8: 深度自查加固、规格细节补齐与真进程演练

- [x] T225 全仓深度自查与 6 项后端边界修复（TDD）：附件 `taskId` 归属项目校验、草稿 `specSessionId` 归属校验并过滤已清理附件、知识库同作用域同名覆盖更新与防误删全局文档、旧 `./data` 迁移中途失败回滚（`tgw.db` 置末位）、规范预览多字节 UTF-8 安全截断、修改存储路径时目标 `.tgw` 失败不提前改动 `.tmp`
- [x] T226 补齐规格细节：统一 RAG 检索片段 `[命中词]` 标记（改按 rune 折叠查找并修复 FTS5 trigram `snippet` 截断长查询词问题）、看板 `<mark class="rag-hit-mark">` 安全高亮渲染、草稿队列原生 HTML5 拖拽排序并保留上移/下移按钮
- [x] T227 新增真进程演练 `tests/drill/v3_workspace_test.go`（`TestV3DrillDefaultLayoutMigrationAndRestart`）：覆盖独立 `exe` 同级默认隐藏目录（与外部 cwd 解耦）、旧 `./data` 无损迁移、改 `.tmp` 即时生效与改 `.tgw` 杀进程重启生效、真实 5MB+/50MB+ 流式超限 413 拒绝、以及 FTS5 长词/短词高亮片段
- [x] T228 增强 `web/e2e/projects.spec.ts` 覆盖草稿拖拽排序与知识库高亮断言、消除 `settings.test.tsx` 高并发硬等待 1.5s 抖动，同步更新 `checklists/requirements.md`、`spec.md` 与 `tasks.md`，完成零缓存全量回归、重新打包 `tgw.exe` 并复验 Edge e2e

## Phase 9: 系统设置合并与知识库语义检索（FR-237 ~ FR-248）

规格依据：`spec.md` E 节、`data-model.md` 2.5.1、`contracts/dashboard-api.md` 6.1、`plan.md` 2.1、选型实测见 `research/2026-12-14-vector-storage.md`。

- [x] T229 看板合并：导航「设置」与「系统配置」合并为「系统设置」；`SystemConfig.tsx` 的目录总览、自定义目录路径、`.tmp` 清理、全局知识库追加到 `Settings.tsx` 下方；`/system` 重定向到 `/settings`；更新 `App.tsx`、组件测试与 `web/e2e/projects.spec.ts` 的菜单名与路由
- [x] T230 迁移 `006_rag_vectors.sql`：`rag_chunks`、`rag_vectors`、`rag_index_state` 三张表与唯一约束；`model` 新增分块与索引状态类型及校验
- [x] T231 新增 `internal/ragvec`：父子分块器（父块拼回等于原文）、向量文件的 mmap 封装（unix / windows 两个文件）、槽位分配、余弦相似度、嵌入与重排 HTTP 客户端（超时、错误归类、Key 不入日志）
- [x] T232 存储层扩展 `rag.go`：文档增删改时同步维护分块与向量、索引状态、向量文件校验与重建、槽位失效与复用
- [x] T233 管理接口：模型配置读写（不返回明文 Key）、连接测试、索引状态、重新索引、混合检索（关键词 + 语义 + 可选重排，结果映射回父块）；SSE 增加 `rag.changed`
- [x] T234 看板：全局知识库区块的嵌入与重排模型配置、连接测试、索引状态与重新索引入口；检索结果标明来源、是否重排，并展示命中的子块与父块
- [x] T235 测试：分块器与余弦相似度单测、mmap 读写往返、混合检索合并排序、重排回退、配置脱敏；集成测试用假嵌入与假重排服务覆盖入库、存小查大、未配置降级、重新索引、删除连带；看板组件测试与 e2e
- [x] T236 全量验证与回写：`scripts/check.ps1`、Edge `npm run test:e2e`，把结果记入 `spec.md` 的实测记录与 `checklists/requirements.md`

**Checkpoint**：未配置模型时检索行为与 v0.3 完全一致；配置后用改述的说法能命中正确文档并拿到完整父块，重排让正确结果排到前面，重排服务挂掉时检索照常返回

## 完成说明

### 2026-12-24 · T211、T212、T231、T235 复用修订

[复用复核](../001-token-gateway/research/2026-12-24-reuse.md)记录依赖与适配范围。以下修订替代早期两套平台映射的实现描述，历史提交记录保留。

- `TestSpecPromptsRequireReuseEvidence` 检查生成与修订的 GitHub 选型要求和离线限制。`TestParseMarkdownSkipsExamples`、`TestParseTasksMarkdown`、`TestDraftsFromSpecDir` 验证 Markdown 解析、无分段与兜底，集成 `TestV3SC202SpecKitThreeStepLoop` 通过。
- `TestNewProjectUUIDFormat` 核对 UUIDv4 格式。向量文件的读写、紧凑、并发和不匹配回归通过。Windows amd64，`go test ./internal/ragvec -run '^Test(VectorFile|SearchTopKLatencySC213)' -count=1 -v` 退出 0。

```text
SC-213 检索延迟：10000 个子块 × 1536 维，单次语义检索最小耗时 15.7 毫秒（上限 100 毫秒）
```

- **Phase 1（T201–T206）**：`internal/workspace` 提供布局解析（默认 `.tgw`+`.tmp`，兼容布局保住 v0.1/v0.2 的全部测试与演练）、Windows 隐藏属性、引导文件、`SafeJoin`、旧 `./data` 复制迁移、`.tmp` 统计与安全清理（跳过运行中目录）。CLI 地址解析按「--data-dir → TGW_DATA_DIR → 引导文件 → .tgw/db → 旧 ./data」只读探测。启动入口已接线：日志进 `logs/`、库与主密钥进 `db/`。提交：`0a12751`、`9c6af1f`、`8486459`。
- **Phase 2（T207–T210）**：`internal/model/project.go`（项目、规范会话、草稿、附件、知识库文档与校验）；迁移 `005_workspace.sql`（5 张新表、`rag_fts` FTS5 trigram 虚拟表、3 个自动同步触发器、`tasks` 加 3 列）；存储层 `projects.go`/`specs.go`/`drafts.go`/`attachments.go`/`rag.go`。旧库升级后旧任务的三个新列为 NULL/NULL/normal，行为不变。全文检索：关键字 ≥ 3 字符走 FTS5（中英文子串），1–2 字符降级 LIKE。
- **Phase 3（T211–T212）**：`internal/workspace/memory.go`（任务终态归档到 `memory/<uuid>/tasks/task-<id>.md`、`MEMORY.md` 索引只追加不改写、全文脱敏、2000 字符精简摘要按任务号倒序取最近 8 条）；`specparse.go`（目录探测 `AGENTS.md`/`.specify`/`specs`、规范生成与修订提示词内置 Spec Kit 模板并禁止改业务代码、`tasks.md` 按 Phase/功能块拆解、无 `tasks.md` 时退化为单条草稿、新规范目录接着最大编号命名）；`rag.go`（知识库文件落盘 `rag/<uuid>/` 与 `rag/global/`、单文件 5MB 上限、拒绝带路径分隔符的文件名）。
- **Phase 4（T213–T215）**：调度器按项目扩展。`Pick` 增加项目并发约束（`Slot.RunningByProject`/`MaxOfProject`，读不到项目列表时不限流，宁可多跑也不卡住全部任务）；`PrepareSubmit` 按项目继承未显式给出的 cwd/agent/优先级，提示词附加项目补充要求、精简记忆摘要（上限 2000 字符）与 `TGW_PROJECT_*` 目录指引；启动时建运行目录 `.tmp/<uuid>/runs/<runId>/` 并经 `agent.Run.ExtraEnv` 注入 `TEMP`/`TMP` 与四个 `TGW_PROJECT_*`（三种适配器在默认变量之后透传，不挤掉 Key 与接入地址）；`ActiveRunDirs()` 带锁报告执行中的运行目录供 `.tmp` 清理跳过；收尾事务提交后普通任务归档项目记忆（`workspace.ArchiveTask` 负责脱敏）、规范生成/修订任务回调规范会话（成功进 reviewing 并定位 spec.md、失败或取消标记 failed）。`buildRun` 保持在写库之前跑完，v0.2 既有的「状态变 running 时配置目录已就绪」时序不变。CLI `--project <名称|UUID|编号>`；省略时按工作目录自动匹配（项目目录是任务目录的祖先，嵌套取路径最长），匹配不到或服务端无项目接口时照常提交为普通任务；显式指定却找不到按用法错误（退出码 2）。`POST /api/tasks` 契约未变。提交：`7fcf82d`、`27b5806`、`9ac2a0d`、`b58beb3`、`b9ddb47`。
- **Phase 5（T216–T218）**：看板后端全量接口与主入口接线。补齐 `workspace` 附件落盘（50MB 限流、路径穿越防护）、运行时并发安全切换 `.tmp`（`SetTmpDir`）、记忆文件清单与 `store` 计数/草稿单条新增/导入规范/`TaskInput.SessionID` 续接；`internal/admin` 实现项目 CRUD 与目录探测（`projects.go`）、Spec Kit 生成/导入/预览/修订/确认/生成草稿闭环（`specs.go`）、草稿增改排删与两阶段校验一键调度（`drafts.go`）、附件上传/删除（`attachments.go`）、记忆读写与脱敏（`memory.go`）、本地知识库 JSON/multipart 与 FTS5/LIKE 检索（`rag.go`）、系统目录总览/自定义路径/`.tmp` 安全清理（`system.go`），扩展 `/api/session`（`restartReasons`）、`/api/tasks`（`projectId`/`attachmentIds`/`projectName`）与 SSE（`projects.changed`/`system.changed`）；`cmd/tgw/main.go` 注入 `workspace.Layout`。端到端集成测试 `tests/integration/v3_workspace_test.go` 真进程跑通 SC-201 至 SC-208 全部验收项（并借集成测试发现并修复了调度器 `afterRun` 先于通知完成与规范回调透传新 `sessionID` 两处时序缺陷）。提交：`ca5bd2c`、`86e56b8`、`cf87e6d`、`d7f8369`、`5242878`、`add0540`。
- **Phase 6（T219–T222）**：前端看板全量实现。`client.ts` 支持 `FormData` 上传并沿用会话令牌与 401 重试；新增 `api/projects.ts`、`api/system.ts`、`types.ts` v0.3 类型、`stream.ts` 两个新 SSE 事件（`projects.changed`/`system.changed`）与 `fmtBytes`/状态标签；`App.tsx` 新增左侧「项目」与「系统配置」菜单及路由，重启横幅展示 `restartReasons`；实现 `Projects.tsx`、`ProjectFormDrawer.tsx`（带目录探测）、`ProjectDetail.tsx`（规范与队列三步闭环、任务、记忆、知识库、项目设置 5 页签）、`RagManager.tsx`（项目与全局知识库复用）与 `SystemConfig.tsx`（目录总览、隐藏属性、路径自定义、按项目与全量 `.tmp` 安全清理、全局知识库）；增强 `Tasks.tsx`（按项目筛选与卡片项目/任务种类标签）与 `TaskSubmitDrawer.tsx`（选项目自动填默认配置并上传大文件附件入 `.tmp`）；补齐 `projects.test.tsx`、`systemConfig.test.tsx` 与 Playwright `web/e2e/projects.spec.ts`（并借组件测试修复了 `ProjectFormDrawer` 的 `Form.Item` 与 `Space.Compact` 嵌套绑定缺陷）。提交：`9a159cd`、`d39a3d7`、`2ef053e`、`5d8ff1a`、`d5a5c02`、`20ce97f`、`8c16e27`。
- **Phase 7（T223–T224）**：版本号升至 `0.3.0`（同步 `tests/drill/v2_cli_test.go` 版本断言与 `scripts/build.ps1` 运行提示），更新 `README.md`、`AGENTS.md`、`spec.md` 实测记录与 `checklists/requirements.md` 逐条核对清单；回归中发现并修复三处既有问题（`internal/store/retention.go` 的 `PurgeBefore` 改用 `res.RowsAffected()` 修复跨语句 `SELECT changes()` 并发竞态、`TestScanRealRun` 在全量并发测试时放宽子进程冷启动探测超时至 15s、`gofmt` 两处格式）。最终验收（2026-12-14）：
  - 零缓存 `.\scripts\check.ps1 -WithDrill` 全部通过（**880.6 秒**，退出码 0；Go 全包通过含 `tests/drill` 621.3s 与 `tests/integration` 106.9s，看板 `eslint`/`prettier` 通过，`vitest` 16 个文件 100/100 通过）；
  - `.\scripts\build.ps1` 构建产出 `tgw.exe`（`tgw 0.3.0`，大小 **28,608,512 字节 / 27.28 MB**，SHA256 `A73FADCB848CE2C9CD431C7DA6C85AB2D5EB3AE93E8971A3BA8A0845E90B0EA1`）；
  - 本机 Edge Playwright 端到端测试对着最终 `tgw.exe` 运行 **4/4 通过（47.1 秒）**。提交：`56792f6`、`9486448`、`8c6eadd`、`2f4f857`、`cfa2a0f`、`5996b27`。
- **Phase 8（T225–T228）**：按规格清单复查意见执行全仓深度自查、补齐遗留细节并新增真进程演练：
  - **6 项后端边界修复（TDD）**：附件上传校验 `taskId` 归属本项目（`7c37367`、`TestV3AttachmentTaskOwnership`）；草稿创建校验 `specSessionId` 归属且转正前跳过已被 `.tmp` 清理的附件（`fc12006`、`TestV3DraftSpecOwnershipAndMissingAttachment`）；知识库同作用域同名文件覆盖更新原记录、删除时按 `relPath` 首段定位绝不回落 `global`（`ac82be9`、`TestV3RAGSameNameOverwrite`、`admin.TestRAGFileScopeNeverFallsBackToGlobal`）；旧 `./data` 迁移调整 `tgw.db` 为末位复制并在中途失败时回滚已写文件（`d1d1805`、`workspace.TestMigrateLegacyDataRollbackOnPartialFailure`）；规范预览 `readBoundedFile` 按 UTF-8 rune 边界回退避免多字节截断乱码（`969cddf`、`admin.TestReadBoundedFileUTF8Safe`）；修改存储路径先验证目标 `.tgw` 可创建并在写引导文件失败时回滚 `.tmp`（`f4068c9`、`TestV3PutStorageAtomicOnTgwFailure`）。
  - **规格细节补齐（FR-234 与 FR-215）**：`store.SearchRAG` 统一由 Go 侧 `around()` 按 rune 折叠生成 `[命中词]` 片段，消除 Unicode 变长大小写索引错位并修复 SQLite FTS5 trigram `snippet()` 截断长查询词的问题（`88218ad`、`9a3b6d4`、`store.TestRAGSearchSnippetHighlight`）；`RagManager.tsx` 安全渲染 `<mark class="rag-hit-mark">`（不误高亮原文 Markdown 方括号，不用 `dangerouslySetInnerHTML`，`8f11b50`）；`ProjectSpecTab.tsx` 为待调度草稿队列补齐原生 HTML5 拖拽排序并保留上移/下移按钮（`8d06722`）。
  - **真进程演练与回归稳定性**：新增 `tests/drill/v3_workspace_test.go`（`TestV3DrillDefaultLayoutMigrationAndRestart`），真进程覆盖独立 `exe` 同级 `.tgw`/`.tmp` 隐藏目录、旧 `./data` 无损迁移、改 `.tmp` 即时生效与改 `.tgw` 杀进程重启生效、流式上传超过 5MB/50MB 返回 413 `file_too_large`、以及 FTS5 长词与短词高亮（`6c3a546`）；扩展 `web/e2e/projects.spec.ts` 覆盖 `dragTo` 拖拽排序与项目/全局知识库 `mark.rag-hit-mark` 断言（`b549b8a`）；`settings.test.tsx` 用 `waitFor` 替代 1.5s 硬等待消除高并发下偶发超时（`a97d0a9`）。
  - **最终复验（2026-12-14）**：
    - `.\scripts\build.ps1` 重新构建 `tgw.exe`（`tgw 0.3.0`，大小 **28,618,752 字节 / 27.29 MB**，SHA256 `CF80B2482E9CBFA3C54173754612F9035C2C9E63798CB64988FC5435DF96990B`）；
    - 本机 Edge Playwright 端到端测试对着最新 `tgw.exe` 运行 **4/4 通过（48.1 秒）**；
    - 零缓存 `.\scripts\check.ps1 -WithDrill` 全量通过（**891.1 秒**，退出码 0；Go 全包通过含 `tests/drill` 625.3s 与 `tests/integration` 125.4s，看板 `eslint`/`prettier` 通过，`vitest` 16 个文件 101/101 通过）。
- **Phase 9（T229）**：看板把「设置」与「系统配置」合并为「系统设置」（FR-237、FR-245）。
  - **页面**：`App.tsx` 的菜单合并为一项「系统设置」，`/system` 用 `Navigate` 重定向到 `/settings`（收藏夹与旧链接不失效）；`Settings.tsx` 在设置表单下方渲染 `SystemConfig`，四块内容（目录总览、自定义路径、`.tmp` 清理、全局知识库）的组件、校验与提示原样保留。`SystemConfig` 用 `memo` 隔离——它与设置表单没有数据依赖，不隔离的话表单每次校验都会让三张表格与知识库跟着重算。
  - **路径表单改为按需挂载**：合并后页面里有两个 antd `Form`，路径表单常驻时 `useForm` 实例在整页校验期间会被反复连接，且把带表单校验的用例拖慢 4 到 5 倍。改为点「修改目录路径」才挂载，值经 `initialValues` 在挂载那一刻灌入（antd 的 `useForm` 实例未连接到 `Form` 时调用 `setFieldsValue` 会一直等待），保存或取消后卸载。启动参数接管目录时按钮禁用、表单不挂载。
  - **测试环境的一处真实缺陷（`web/src/test/setup.ts`）**：排查「清理缓存」用例超时时发现，jsdom 的 `getComputedStyle` 对每个元素都要把文档里全部样式规则逐条匹配（看板页面有 46 张样式表、2872 条规则），结果缓存还会被任何节点挂载整体作废；testing-library 的按角色查询要给页面上每个带该角色的元素各算一次无障碍名称，一次查询实测 **33~37 秒**。Popconfirm 的关闭延时只有 0.1 秒，确认框等不到被点击就自己关掉了——这才是用例超时的原因，之前靠加长超时只是在绕开它。现在 `getComputedStyle` 在计算时暂时清空文档的样式表列表（内联样式与 jsdom 的解析值照旧，组件测试从不依赖样式表算出的布局值），同一查询降到 **0.24 秒**；原先为对抗慢查询加的 110~120 秒超时全部撤回默认值。
  - **用例本身的一处竞态**：清理进行中「一键清理」按钮带加载图标，按原名称查不到。原用例在第一次清理的请求刚返回、界面还没恢复时就同步取按钮，慢环境下被查询耗时掩盖。改为等行内「清理缓存」按钮重新可用后再做全量清理，并补一条对完成提示的断言。
  - **验证（2026-12-14）**：`scripts/check.ps1` 全量通过（**292 秒**，退出码 0）：gofmt 无输出、`go vet` 通过、Go 23 个测试包全部 `ok`（`tests/integration` 113.5 秒），看板 `eslint` 与 `prettier` 通过、`vitest` **17 个文件 112/112 通过（63.9 秒）**；`.\scripts\build.ps1` 产出 `tgw.exe`（**28,626,944 字节 / 27.3 MB**，其中嵌入的看板产物已不含独立「系统配置」菜单）；本机 Edge Playwright 端到端 **4/4 通过（50.8 秒）**，`projects.spec.ts` 改为验证：点「系统设置」后地址为 `/settings`、目录总览排在「保存设置」之后、直接打开 `/system` 落到 `/settings`。提交：`64a01e4`（测试环境）、`a63360c`（页面合并与组件测试）、`4329a9c`（端到端）。
- **Phase 9（T230–T236）**：知识库语义检索（FR-238 ~ FR-248）。规格与选型依据见 `spec.md` E 节、`data-model.md` 2.5.1、`contracts/dashboard-api.md` 6.1 与 `research/2026-12-14-vector-storage.md`。
  - **T230 迁移（`8294417`）**：`006_rag_vectors.sql` 新增 `rag_chunks`（父块/子块各一条部分唯一索引）、`rag_vectors`（slot 唯一）与单行 `rag_index_state`，`rag_documents` 增加 `index_status` 与 `index_error`；`store.TestMigration006RAGVectorsUpgradesFromV03` 验证 005→006 升级后旧文档保留、默认 `pending`、FTS5 检索零回归、父子块与槽位的约束确实生效。
  - **T231 `internal/ragvec`（`4ae3e6c`）**：父子分块器（父块约 2000 字符、子块约 300 字符带 50 字符重叠，全部父块按序拼接恒等于原文）、`vectors.bin` 的 mmap 封装（unix / windows 两个文件）、槽位分配与复用、余弦相似度、嵌入与重排 HTTP 客户端（超时、错误归类、Key 不入日志）。
  - **T232 存储层（`0f7d080`）**：文档增删改同步维护分块与向量槽位、索引状态、向量文件校验与紧凑整理、槽位失效与复用；模型配置以 AES-256-GCM 加密存取（`store.TestRAGModelConfigEncryptionAndInvalidation`、`store.TestRAGChunksVectorsLifecycleAndCompact`）。
  - **T233 管理接口（`f66f520`）**：`/api/rag/models/{kind}` 读写（只返回 `keySet` 与掩码）、连接测试、`/api/rag/index-state`、`/api/rag/reindex`、混合检索（关键词召回 + 语义召回 → 合并去重 → 可选重排 → 映射回父块）、SSE 新增 `rag.changed`；嵌入服务失败时写入返回 502 `embedding_failed` 且不留任何分块、向量与磁盘文件。
  - **分块器缺陷修复（`6307d42`）**：集成测试断言「父块应包含完整上下文」失败，实际父块以「## 第 4 节 …」这样的孤立标题结尾——标题被留在上一父块末尾、与正文割裂。`parentRanges` 改为 Markdown 标题段优先开启新父块（`isHeadingParagraph`），并在 `TestSplitMarkdownDocument` 加了回归断言。
  - **T234 看板（`65e8476`）**：`RagModelSettings.tsx` 提供嵌入与重排两行配置入口（保存前可「测试连接」，保存后显示索引状态与「重新索引全部文档」）；`RagManager.tsx` 的文档表增加「索引状态」列与单篇「重索引」，检索结果标明来源与是否重排，并可展开命中子块所属的父块全文。
  - **T235 测试（`46dbe65`）**：`internal/ragvec` 17 项单测（含 mmap 读写往返、槽位复用与紧凑、并发检索、SC-213 延迟）；`tests/integration/v3_rag_semantic_test.go` 三组用例用假嵌入与假重排服务覆盖未配置降级、存小查大、重排与回退、换模型作废、重新索引、向量文件自愈与删除连带；看板 `ragManager.test.tsx` 3 个用例；`web/e2e/projects.spec.ts` 在真实 `tgw.exe` 上配置模型、重新索引并验证混合检索与父块展开。
  - **T236 验证（2026-12-14）**：
    - `.\scripts\build.ps1` 产出 `tgw.exe`（`tgw 0.3.0`，**28,898,816 字节 / 27.56 MB**，SHA256 `1CA1751C52331F728FCAE828A747FB580E3BD208028252C2031EFE913D118101`）；
    - 本机 Edge Playwright 端到端对着该 `tgw.exe` **4/4 通过（59.6 秒）**，含新增的语义检索步骤；
    - 零缓存 `scripts/check.ps1` 在 `46dbe65` 的独立工作树里全量通过（**10 分 45 秒**，其中 `npm ci` 约 2 分钟，退出码 0）：gofmt 无输出、`go vet` 通过、Go 23 个测试包全部 `ok`（`tests/integration` 137.5 秒、`internal/ragvec` 27.0 秒、`internal/agent` 20.6 秒），看板 `eslint` 与 `prettier` 通过、`vitest` 19 个文件 118/118 通过。
      - **这次全量检查跑的具体内容**：`46dbe65`，加上当时尚未提交的 `internal/agent/scan_test.go`（即 `a5b69f6`）与 `.gitignore`（即 `d5a1e7f`）。之所以另开工作树，是因为主仓库里另一个会话有改到一半的前端文件，主仓库当时的两次全量检查分别因 `TestScanRealRun` 超时和那些半成品失败，不能当作证据。
      - **不在这次全量检查里的后续改动**：`26c46dd`（SC-214 的前提断言）是在全量检查之后单独跑 `tests/integration` 的三组语义检索用例通过的，之后没有再跑一次全量；它只给一个测试文件加了 6 行断言与日志，不影响产品代码。
    - **核对清单时补强的一处证据（`26c46dd`）**：SC-214 的用例原先只断言「重排后目标长文排第 1 位」。若它重排前就在第 1 位，这条断言同样成立，却只能说明重排没有让结果变差。补上「重排前不在第 1 位」的前提断言并输出带 `SC-` 前缀的实测数字，实跑结果：5 条候选，目标长文**重排前排第 2 位、重排后排第 1 位**。
    - **过程中的一处回归（`a5b69f6`）**：`internal/agent` 的 `TestScanRealRun` 在主仓库的全量检查里因超时失败（18.9 秒后拿不到版本号），与本 Phase 的改动无关（Phase 9 未碰 `internal/agent`）。它此前已因同样的并发冷启动问题从 5 秒放宽到 15 秒，这次把测试内的上限放宽到 60 秒并打印实际耗时；超时的正确性由 `TestScanRules` 单独覆盖，生产 `ScanTimeout`（5 秒）未改。**根因没有查明**——只在高并发下出现，单包运行 3 秒内通过，不排除是杀毒软件扫描刚链接出的测试二进制。
    - 顺带补了一条忽略规则（`d5a1e7f`）：`tgw.exe` 运行中执行 `go build` 会把旧文件改名为 `tgw.exe~`，原来的 `*.exe` 规则不匹配这个后缀。
    - 这次验证期间工作区里有另一个会话未完成的改动（表单弹窗统一、读取上游模型列表的接口 `b178b0e`），它们没有进入上述任何一次验证，也没有被本 Phase 的提交带上。**本 Phase 的提交清单**：`8294417`、`4ae3e6c`、`0f7d080`、`6307d42`、`f66f520`、`65e8476`、`46dbe65`、`26c46dd`、`a5b69f6`、`d5a1e7f`。
