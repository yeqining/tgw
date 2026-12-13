# 功能规格：项目工作区、Spec Kit 闭环与系统目录配置（v0.3）

**Feature Branch**: `v0.3` | **Created**: 2026-12-13 | **Status**: Approved（2026-12-13 用户确认）
**Builds on**: `specs/001-token-gateway/`（v0.1 网关）、`specs/002-task-scheduler/`（v0.2 长任务调度）

## 背景与目标

v0.2 实现了基于工作目录 `cwd` 的单任务长任务调度，但在日常多工程并行使用时存在两个核心痛点：

1. **缺少「项目」维度与规范前置闭环**：用户的工程散落在本地不同目录（多数包含 `AGENTS.md` / `agent.md`）。直接提交无人值守任务缺乏统一的项目默认配置与同目录防并发保护，也缺少「先基于 Spec Kit 方法论在项目目录生成规范 → 用户审阅确认 → 再生成待调度任务队列」的完整闭环。
2. **数据、记忆、知识库与大文件缓存混在一起**：v0.1/v0.2 默认使用 `./data` 存放数据库与运行配置，缺少结构化的工作目录划分（数据库、会话记忆、本地知识库、大图片/缓存文件），既不方便按项目沉淀长期会话记忆与知识资料，也不方便清理运行过程中产生的大体积临时文件。

v0.3 在完整保留 v0.1 网关能力与 v0.2 调度能力的前提下，引入：
- **项目工作区（Project Workspace）**与 **Spec Kit 三步闭环**（生成规范 → 审阅确认 → 生成草稿任务队列 → 开始调度）；
- **独立「系统配置」菜单**与默认的 `.tgw` / `.tmp` 隐藏目录布局（含旧 `./data` 自动复制迁移、路径自定义、按项目清理 `.tmp` 缓存）；
- **项目会话记忆（`memory`）自动沉淀与精简注入**、**任务附件大文件入 `.tmp`** 与 **文件型本地知识库（`rag` + SQLite FTS5 全文检索）**。

---

## 用户故事（User Stories）

### US6（P1）：按项目配置与管理任务
使用者把本地的各个工程目录登记为「项目」，每个项目有唯一且永久的 UUID、名称、本地路径（自动探测 `AGENTS.md` / `agent.md` / `.specify/` / `specs/`）、默认 agent、默认优先级、**项目并发上限（默认 1，防同目录并发改文件冲突）**以及默认补充提示词。提交任务时可选择项目自动套用这些配置；命令行 `tgw task submit` 在已登记项目的目录下自动匹配对应项目；已有无项目任务与自由指定 `cwd` 的方式保持兼容。

### US7（P1）：基于 Spec Kit 的项目规范三步闭环
在项目详情页，使用者发起一个新需求：
1. **生成规范**：TGW 调度项目所选 agent 在项目目录执行规范生成任务（先读 `AGENTS.md`/`agent.md`，有 `.specify/` 则遵循其模板，否则用 TGW 内置 Spec Kit 方法论模板生成 `specs/<编号-名称>/spec.md`、`plan.md`、`tasks.md`；此阶段**禁止修改业务代码**）。也支持直接导入项目里已有的规范目录。
2. **审阅与确认**：看板在线预览生成的规范文件，支持填写修订意见让 agent 续接原会话修改，或本地编辑后刷新；使用者确认无误后点击「确认规范」锁版。
3. **草稿队列与调度**：确认规范后，按 `tasks.md` 的 Phase / 功能块自动拆出草稿任务队列；使用者可在看板增删、排序、编辑提示词/优先级或上传图片/大文件附件，最后点「开始调度」批量转正入队，按项目并发上限（默认串行）无人值守执行。

### US8（P1）：新增「系统配置」菜单与 `.tgw` / `.tmp` 隐藏目录管理
默认启动 `tgw.exe`（未指定 `--data-dir` / `TGW_DATA_DIR`）时，在 `tgw.exe` 同级目录自动创建隐藏目录 `.tgw` 与 `.tmp`（Windows 下设置 `FILE_ATTRIBUTE_HIDDEN` 属性）：
- `.tgw/` 下包含 `db/`（SQLite 数据库与主密钥）、`memory/`（按项目 UUID 存放会话记忆文本）、`rag/`（按项目 UUID 及 `global/` 存放本地知识库文档）、`logs/`（运行日志）、`agents/`（agent 持久会话配置目录）。
- `.tmp/` 下按项目 UUID 建子目录，存放任务上传的大图片/大文件附件（`attachments/`）与每次执行的运行缓存（`runs/<runId>/`）。
首次启动若检测到旧 `./data/tgw.db` 存在而 `.tgw/db/tgw.db` 不存在，自动复制迁移过来并保留旧 `./data` 不删。看板新增独立「系统配置」菜单，展示各目录路径、隐藏状态与磁盘占用，支持自定义 `.tmp`（即时生效）与 `.tgw`（重启生效）路径，并支持按项目清理或一键清理全部闲置 `.tmp` 缓存。

### US9（P1）：项目记忆自动沉淀、附件分流与本地知识库（RAG）
- **会话记忆**：每次任务到达终态时，TGW 自动将脱敏后的提示词、结果摘要与输出尾段归档到 `.tgw/memory/<项目UUID>/tasks/task-<id>.md`，并更新该项目的 `MEMORY.md` 索引。后续同项目任务自动注入精简版 `MEMORY.md` 摘要，并通过环境变量与提示词指引 agent 将会话结论放 `memory`、大图片/临时产物放 `.tmp`。看板支持直接浏览与编辑项目记忆。
- **附件分流**：提交任务或编辑草稿队列时上传的图片/大文件存到 `.tmp/<项目UUID>/attachments/`，并在提示词中提供路径供 agent 读取；后续清理 `.tmp` 即可腾出磁盘空间而不影响 `memory` 文本记忆。
- **本地知识库（RAG）**：看板支持按项目和全局上传/新建/预览/删除文本与 Markdown 资料存入 `.tgw/rag/`，基于 SQLite FTS5 提供中英文关键词全文检索并高亮命中片段；任务执行时向 agent 提供知识库路径与文档索引清单。

---

## 功能需求（Functional Requirements）

### A. 项目实体与配置（FR-201 ~ FR-207）
- **FR-201**：支持在看板创建、查看、编辑、删除项目；每个项目创建时生成永久 UUIDv4，不可修改。
- **FR-202**：项目包含字段：名称（全局唯一）、本地工作目录 `cwd`（规范化绝对路径，全局唯一且必须存在）、默认 agent（可选）、默认优先级（默认 `medium`）、项目并发上限 `maxConcurrent`（正整数，默认 `1`）、默认补充提示词 `defaultPrompt`（可选）。
- **FR-203**：创建/查看项目时自动探测工作目录状态：是否包含 `AGENTS.md` 或 `agent.md`、是否包含 `.specify/` 目录、以及已有 `specs/**/spec.md` 列表。
- **FR-204**：任务新增可选关联 `project_id`；按项目提交任务时，未显式传入的 `cwd`、`agentId`、`priority` 自动继承项目配置。CLI `tgw task submit` 支持 `--project <名称|UUID>`，不传时按当前工作目录自动匹配已登记项目（包含子目录匹配）。
- **FR-205**：调度器挑选任务时强制执行**项目并发上限**（同一项目正在运行的任务数达到 `project.maxConcurrent` 时，该项目的其余排队任务暂不启动）。
- **FR-206**：存在未终态任务的项目 MUST NOT 被删除（返回 409 并说明原因）；允许不归属任何项目的自由任务提交以兼容 v0.2。
- **FR-207**：任务列表接口与任务看板支持按项目筛选，并展示任务所属项目标签。

### B. Spec Kit 三步闭环与草稿队列（FR-208 ~ FR-216）
- **FR-208**：在项目下可创建规范会话（`ProjectSpec`），支持两种来源：① 由 TGW 调度 agent 基于需求描述自动生成（模式 `generate`）；② 直接导入项目目录中已存在的 `specs/<dir>/` 规范目录（模式 `import`）。
- **FR-209**：`generate` 模式下，TGW 创建一条 `task_kind = 'spec_gen'` 的受管任务交由调度器运行：提示词要求 agent 先阅读项目 `AGENTS.md`/`agent.md`（若存在），遵循 `.specify/` 或 TGW 内置 Spec Kit 方法论在 `specs/<NNN-slug>/` 生成 `spec.md`、`plan.md`、`tasks.md`，并**明确禁止修改项目业务代码**。
- **FR-210**：规范生成/修订任务执行完成后，调度器自动回调将对应 `ProjectSpec` 状态更新为 `reviewing`，记录规范目录与 `session_id`（供后续修订续接）。若任务失败则标记为 `failed` 并展示失败原因，允许重新发起。
- **FR-211**：看板可实时读取并展示 `ProjectSpec` 目录下的 `spec.md`、`plan.md`、`tasks.md` 原文（只读预览，严格限定在该项目 `specs/` 子路径内，防止路径穿越）。
- **FR-212**：使用者可在 `reviewing` 阶段提交修订意见，TGW 发起 `task_kind = 'spec_revise'` 任务（优先续接同一 `session_id`）让 agent 修改规范，完成后回到 `reviewing`。
- **FR-213**：使用者确认规范无误后调用「确认规范」，系统将 `ProjectSpec` 状态置为 `confirmed`，记录确认时间与 `spec.md` 修改时间指纹；规范确认前 MUST NOT 生成待调度任务队列。
- **FR-214**：规范处于 `confirmed` 后，可触发「生成待调度任务队列」：系统解析该规范目录的 `tasks.md`（按 `## Phase` / `### User Story` 等一级/二级分段提取阶段任务；若无 `tasks.md` 或无分段，退化为基于 `spec.md` 生成单条实施草稿），写入项目草稿队列 `task_drafts`。
- **FR-215**：草稿队列支持在看板新增、编辑（标题、提示词、优先级、agent、附件）、删除与拖拽/按钮调整排序；草稿未调度前不进入调度器。
- **FR-216**：使用者点击「开始调度」后，系统把选中或全部待调度草稿按排序依次经 `PrepareSubmit` 校验并批量递交调度器转为正式 `queued` 任务（关联 `project_id` 与 `spec_session_id`），同时将草稿标记为 `dispatched`（记录关联 `task_id`）。

### C. `.tgw` / `.tmp` 隐藏目录与「系统配置」菜单（FR-217 ~ FR-226）
- **FR-217**：未指定 `--data-dir` 与 `TGW_DATA_DIR` 时，默认数据根目录为 `tgw.exe` 同级的 `.tgw`，默认临时缓存根目录为 `tgw.exe` 同级的 `.tmp`；启动时自动创建全部子目录：`.tgw/db`、`.tgw/memory`、`.tgw/rag`（含 `global`）、`.tgw/logs`、`.tgw/agents` 与 `.tmp`（含 `_unassigned`）。
- **FR-218**：在 Windows 平台上，对默认生成的 `.tgw` 与 `.tmp` 目录自动设置 `FILE_ATTRIBUTE_HIDDEN` 隐藏属性；其他平台使用 `.` 前缀隐藏约定。
- **FR-219**：旧数据自动迁移：默认模式下，若 `.tgw/db/tgw.db` 尚不存在且旧 `<exeDir>/data/tgw.db`（或当前目录 `./data/tgw.db`）存在，启动时自动将 `tgw.db`（含 `-wal`/`-shm` 若存在）与 `master.key` 复制到 `.tgw/db/`，**保留原 `./data` 目录不删除**，并记录日志及迁移提示。
- **FR-220**：显式指定 `--data-dir` 或 `TGW_DATA_DIR` 时保持 v0.1/v0.2 兼容性：`tgw.db`、`master.key`、`tgw.log` 直接位于该目录下，并在同目录下自动创建 `memory/`、`rag/`、`.tmp/` 供隔离运行与自动化演练使用。
- **FR-221**：看板左侧导航新增独立「系统配置」菜单（`/system`），与现有「设置」菜单（`/settings`）并列。
- **FR-222**：系统配置接口返回 `.tgw` 根目录、`.tmp` 根目录、各功能子目录（`db`、`memory`、`rag`、`logs`、`agents`）的实际绝对路径、是否已设隐藏属性、文件数与磁盘占用字节数，以及是否来自旧数据迁移、是否有待重启生效的路径修改。
- **FR-223**：支持在「系统配置」页面修改目录路径：`.tmp` 根路径修改写入引导配置并**立即对新任务与新附件生效**；`.tgw` 根路径修改写入 `tgw.exe` 同级引导文件（`.tgw-bootstrap.json`），标记 `restartRequired` 并明确提示重启 TGW 后生效（不覆写目标目录已有库）。
- **FR-224**：按项目统计并展示 `.tmp/<项目UUID>/`（以及 `_unassigned/`）的文件数与字节占用。
- **FR-225**：支持**单项目清理 `.tmp`** 与**一键清理全部闲置 `.tmp`**；清理严格限定在当前 `.tmp` 根目录内部（防路径穿越），且**必须跳过正在执行中任务的 `runs/<runId>/` 目录**，返回实际释放的字节数、删除文件数与跳过项数。
- **FR-226**：路径配置与清理操作均受既有跨站防护（`X-TGW-Session` + Host 校验）约束。

### D. 项目记忆、附件分流与本地知识库 RAG（FR-227 ~ FR-236）
- **FR-227**：普通任务到达终态（`done`/`failed`/`cancelled`）时，自动将任务标题、用户提示词、规范引用、执行状态/原因、Token 用量与输出关键尾段归档为 Markdown 文件写入 `.tgw/memory/<项目UUID>/tasks/task-<id>.md`（无项目任务写入 `_unassigned/`），并更新同目录 `MEMORY.md` 索引。
- **FR-228**：写入 `memory` 的全部文本 MUST 经过 `model.MaskKeyInText` 脱敏，绝不含对外 Key 或上游凭据明文（遵守宪章原则 I）。
- **FR-229**：看板项目详情提供「记忆」页签：可查看和在线编辑 `MEMORY.md`（保存时同样脱敏），并列表查看各历史任务记忆文件。
- **FR-230**：为项目执行普通任务时，提示词组装器自动附加两段上下文：① 精简版项目 `MEMORY.md` 摘要（限制上限 2000 字符，避免撑爆上下文）；② 项目工作区目录指引（告知 `TGW_PROJECT_MEMORY_DIR` 放文本会话记忆、`TGW_PROJECT_RAG_DIR` 为本地只读知识库并附当前文档清单、`TGW_PROJECT_TMP_DIR` 放大图片/临时缓存/中间大文件）。
- **FR-231**：启动项目任务进程时，向 agent 注入环境变量：`TGW_PROJECT_ID`、`TGW_PROJECT_MEMORY_DIR`、`TGW_PROJECT_RAG_DIR`、`TGW_PROJECT_TMP_DIR`，并把本次执行的临时子目录 `.tmp/<项目UUID>/runs/<runId>/` 注入 `TEMP`/`TMP`。
- **FR-232**：支持为项目任务或草稿队列上传附件（图片、PDF、日志等大文件，单文件上限 50MB），落盘到 `.tmp/<项目UUID>/attachments/`；提交任务时把附件绝对路径与说明写入提示词供 agent 读取。清理该项目 `.tmp` 后，附件文件被删除腾出空间，已完成的记忆文本不受影响。
- **FR-233**：支持在看板（项目知识库页签与系统配置全局知识库）上传或新建本地知识库文档（Markdown、TXT、JSON、YAML、代码文本等 UTF-8 文本文件，单文件上限 5MB），落盘到 `.tgw/rag/<项目UUID>/` 或 `.tgw/rag/global/`，并同步写入 SQLite `rag_documents` 与 FTS5 全文索引 `rag_fts`。
- **FR-234**：提供本地全文检索接口 `GET /api/rag/search?q=...&projectId=...`：对长度 ≥ 3 的查询词使用 SQLite FTS5 `trigram` 索引高速检索并输出高亮片段；对 1–2 字符短查询自动降级到 `LIKE` 精确匹配；支持同时检索当前项目知识库与全局知识库。
- **FR-235**：删除知识库文档时同时删除磁盘文件与数据库/FTS5 索引记录；写操作记录脱敏与路径边界检查。
- **FR-236**：v0.1 与 v0.2 全部既有网关接口、调度行为、命令行接口与自动化测试保持 100% 兼容。

---

## 成功标准（Success Criteria）

- **SC-201（项目并发隔离）**：同一项目 `maxConcurrent = 1` 下同时提交 3 个任务，任意时刻该项目至多 1 个任务处于 `running`，且前一个完成后下一个自动启动；不同项目互不阻塞。
- **SC-202（Spec 三步闭环）**：在测试项目目录通过接口走完「创建规范生成 → 假 agent 写出 `spec.md`/`tasks.md` → 自动进入 `reviewing` → 在线预览 → 提交修订 → 确认规范 → 按 Phase 生成草稿队列 → 一键开始调度 → 全部执行完成」全链路；未确认前请求生成队列返回 409。
- **SC-203（默认目录与隐藏属性）**：不传 `--data-dir` 启动时，在目标同级自动生成 `.tgw/{db,memory,rag,logs,agents}` 与 `.tmp`，Windows 下实测两者均带 `FILE_ATTRIBUTE_HIDDEN` 属性。
- **SC-204（旧 `./data` 无损迁移）**：存在旧 `./data/tgw.db`（含历史数据）与 `master.key` 时，首次默认启动后 `.tgw/db/tgw.db` 保留全部历史记录且原 `./data` 完好无损。
- **SC-205（`.tmp` 安全清理）**：存在运行中任务的 `.tmp/<uuid>/runs/<activeRunId>/` 与历史附件/旧运行缓存时，执行清理仅释放闲置文件、不删除运行中目录，返回准确的释放字节数。
- **SC-206（记忆归档脱敏与注入）**：任务完成且输出包含 `sk-tgw-...` 假明文时，`.tgw/memory/<uuid>/tasks/task-<id>.md` 与 `MEMORY.md` 自动生成且不含任何 Key 明文；同一项目下一个任务的 `full_prompt` 自动包含项目记忆摘要与 `.tgw/memory` / `.tgw/rag` / `.tmp` 路径。
- **SC-207（附件分流）**：上传图片/大文件附件后落盘于 `.tmp/<uuid>/attachments/`（不在 `memory/` 下），任务提示词引用该路径；清理项目 `.tmp` 后磁盘占用归零而 `memory/` 内容完好。
- **SC-208（RAG 本地全文检索）**：向项目与全局知识库写入中英文 Markdown 文档后，中英文关键词（含 2 字短词与 ≥3 字词）检索均命中正确文档并返回片段；删除文档后不再命中且磁盘文件已清理。
- **SC-209（看板与端到端回归）**：原有 21 个 Go 测试包、14 个前端测试文件、Playwright e2e 以及新增项目/系统配置单测、集成测试、组件测试与 e2e 全部通过。
- **SC-210（可执行文件交付）**：`tgw --version` 输出 `tgw 0.3.0`，零缓存 `scripts/check.ps1 -WithDrill` 与浏览器 e2e 全部通过。

### 实测记录（2026-12-14）

- **环境**：Windows（本机），Go 1.26.11（`-ldflags '-s -w'`），Node.js / Vite 7.3.8 / Vitest 3.2.7 / Playwright + 本机 Microsoft Edge。
- **零缓存全量回归**：`go clean -testcache` 后运行 `.\scripts\check.ps1 -WithDrill`，耗时 **891.1 秒**，退出码 `0`：
  - `gofmt`、`go vet` 通过；
  - Go 全部测试包通过（含 `tgw/internal/workspace`、`tgw/internal/admin`、`tgw/internal/store`、`tgw/internal/scheduler`、`tgw/internal/cli`、`tgw/tests/integration` 125.4 秒、`tgw/tests/drill` 625.3 秒）；
  - 看板 `eslint`、`prettier --check` 通过，`vitest run` 16 个测试文件 101/101 通过（216.9 秒）。
- **构建产物与版本**：`.\scripts\build.ps1` 产出 `tgw.exe`：
  - `.\tgw.exe --version` 输出 `tgw 0.3.0`；
  - 文件大小 **28,618,752 字节（27.29 MB）**，SHA256 `CF80B2482E9CBFA3C54173754612F9035C2C9E63798CB64988FC5435DF96990B`（对比 v0.2 的 28,060,160 字节增加 558,592 字节 / 约 545.5 KB）。
- **浏览器端到端冒烟**：`$env:TGW_E2E_CHANNEL = 'msedge'; npm --prefix web run test:e2e` 对着最终构建的 `tgw.exe` 运行，**4/4 通过（48.1 秒）**（含 `dashboard.spec.ts` 2 项、`tasks.spec.ts` 1 项与 `projects.spec.ts` 1 项，后者覆盖草稿拖拽排序及项目/全局知识库命中词高亮）。
- 逐条 FR-201 至 FR-236 与 SC-201 至 SC-210 证据核对见 [规格质量清单](checklists/requirements.md)。
