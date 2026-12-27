# 技术计划：项目工作区、Spec Kit 闭环与系统目录配置（v0.3）

**Date**: 2026-12-13 | **Spec**: [spec.md](spec.md) | **Data Model**: [data-model.md](data-model.md)

## 1. 宪章合规检查

| 原则 | v0.3 检查结论 |
| --- | --- |
| I. 密钥不出本机 | 项目记忆归档、记忆手动编辑、知识库写入、草稿与任务提示词均经 `model.MaskKeyInText` 脱敏；`.tgw/db/master.key` 权限 `0600`；引导文件不存任何凭据 |
| II. 故障切换透明 | 网关转发路径零改动；v0.1/v0.2 协议转换与切换行为不受影响 |
| III. 上架下架依据证据 | 不改变健康管理与上游熔断逻辑 |
| IV. 阈值计数精确持久 | 不改变阈值事务与单进程约束；默认数据库移入 `.tgw/db/` 后仍保持单文件 SQLite + WAL + 进程级实例锁 |
| V. 看板唯一操作入口 | 项目管理、Spec Kit 三步闭环、草稿队列编辑与调度、记忆查看编辑、RAG 上传检索、系统配置与 `.tmp` 清理全部在看板可见可操作 |

## 2. 包结构与依赖边界

遵守 `AGENTS.md` 既定边界，新增一个纯文件系统与工作区逻辑包 `internal/workspace`：

| 包 | v0.3 职责变化 | 依赖限制 |
| --- | --- | --- |
| `internal/workspace/`（新增） | ① 目录布局解析（默认同级 `.tgw` / `.tmp` + 引导文件 `.tgw-bootstrap.json` + Windows `FILE_ATTRIBUTE_HIDDEN` + 旧 `./data` 自动复制迁移 + `--data-dir` 兼容）；② 项目目录探测（`AGENTS.md`/`.specify`/`specs`）；③ Spec Kit 规范生成模板与 `tasks.md` 分阶段拆解；④ 脱敏记忆自动归档、索引与精简抽取；⑤ RAG 文件读写安全封装；⑥ `.tgw` / `.tmp` 磁盘统计与跳过运行中目录的安全清理 | 依赖 `model`、标准库、`golang.org/x/sys` 和 goldmark（不依赖 `store`/`scheduler`/`admin`） |
| `internal/model/` | 新增 `project.go`：项目、规范会话、草稿、附件、RAG 文档、存储状态等领域模型与校验 | 无内部依赖 |
| `internal/store/` | 迁移 `005_workspace.sql`；新增 `projects.go`、`specs.go`、`drafts.go`、`attachments.go`、`rag.go`；扩展 `tasks.go` / `tasks_list.go` 读写 `project_id`/`spec_session_id`/`task_kind` | `crypto`、`model` |
| `internal/agent/` | `Run` 新增 `ExtraEnv []string`，三个适配器（Claude Code、Codex、Fake）在默认变量之后追加非敏感项目环境变量 | `model` |
| `internal/scheduler/` | ① `Slot` / `Pick` 增项目并发上限约束（`RunningByProject`、`ProjectMax`）；② `PrepareSubmit` 支持按 `ProjectID`/`Cwd` 继承项目配置、注入精简记忆摘要/RAG 索引/附件路径/目录指引，并支持 `spec_gen`/`spec_revise` 专用提示词；③ `launch` 为每次执行建 `.tmp/<uuid>/runs/<runId>` 并注入 `ExtraEnv`；④ `conclude` 在普通任务终态时归档记忆、在规范任务结束时更新 `project_specs` 状态与 `session_id`；⑤ 暴露 `ActiveRunDirs()` 供 `.tmp` 清理跳过运行中目录 | `agent`、`model`、`store`、`taskexec`、`workspace` |
| `internal/admin/` | 新增 `projects.go`、`specs.go`、`drafts.go`、`attachments.go`、`memory.go`、`rag.go`、`system.go`；新增 SSE 通知 `projects.changed`、`system.changed`；`/api/session` 增加存储路径重启标记 | 不直接改任务状态（任务全部经 `Scheduler` 递交） |
| `internal/cli/` | `tgw task submit` 新增 `--project` 标志，未传时按当前目录自动匹配已登记项目 | `config`、`model`、`scheduler` |
| `cmd/tgw/` | 启动时用 `workspace.Resolve` 初始化布局（含旧 `./data` 迁移），将 `Layout` 传给 `store`、`crypto`、`logging`、`scheduler`、`admin`；`Version = "0.3.0"` | 装配各包 |
| `web/src/` | 新增菜单「项目」（`Projects.tsx`、`ProjectDetail.tsx`）与「系统配置」（`SystemConfig.tsx`）；增强 `Tasks.tsx` 与 `TaskSubmitDrawer.tsx` | 复用既有 `api/client.ts` 与 SSE `useResource` |

### 2.1 语义检索新增的包与依赖边界

| 包 | 职责 | 依赖限制 |
| --- | --- | --- |
| `internal/ragvec/`（新增） | 父子分块器、向量文件的映射读写与槽位分配、余弦相似度计算、嵌入与重排的 HTTP 客户端 | 标准库与 `github.com/blevesearch/mmap-go`（不依赖 `store`/`admin`/`scheduler`） |
| `internal/store/`（扩展） | 迁移 `006_rag_vectors.sql`；`rag.go` 扩展分块与向量的增删查、索引状态 | `crypto`、`model`、`ragvec` |
| `internal/admin/`（扩展） | `rag.go` 增加模型配置、连接测试、重新索引、混合检索；SSE 增加 `rag.changed` | 经 `store` 与 `ragvec`，不直接改任务状态 |
| `web/src/`（扩展） | 合并「设置」与「系统配置」为「系统设置」；`RagManager.tsx` 增加模型配置与检索结果展示 | — |

**通用能力复用**（2026-12-24）。[选型证据](../001-token-gateway/research/2026-12-24-reuse.md)覆盖三处替换。

- `internal/workspace` 用 goldmark v2.2.1 解析 Markdown 块、标题和任务状态，TGW 只选取允许的标记、阶段与标题，保留原始行内格式。仅解析，不渲染或执行。
- `internal/model` 用项目已锁定的 google/uuid v1.6.0 生成项目 UUIDv4，沿用现有文本格式与目录。
- `internal/ragvec` 用 blevesearch/mmap-go v1.2.0 建立和解除只读映射，移除两份平台封装。保留长度校验、读写锁、写前解映、槽位与小端文件格式，不迁移索引。

**向量为什么不放 SQLite**（实测数据见 `research/2026-12-14-vector-storage.md`）：逐行 `Scan` BLOB 每行都要分配一次切片，1 万子块 × 1536 维单次检索 110–270 毫秒、分配 124MB；映射文件后同样的计算约 30 毫秒、零分配。SQLite 仍记录「哪个子块用哪个模型、在哪个槽位」，文件只是可重建的派生数据。

## 3. 关键技术细节

### 3.1 `tgw.exe` 同级目录判定与 `go run` / 测试兼容
- 通过 `os.Executable()` 获取可执行文件目录；若可执行文件位于临时构建目录（如包含 `go-build` 或 `os.TempDir()` 下）则回退到 `os.Getwd()`，避免 `go run ./cmd/tgw` 把 `.tgw` 建在临时缓存里。
- 单元测试通过显式传入 `baseDir`（`workspace.ResolveWithBase(baseDir, dataDirFlag)`）100% 确定性测试，不依赖进程真实路径。

### 3.2 Windows 隐藏目录实现
- `internal/workspace/hidden_windows.go`（`//go:build windows`）：调用 `golang.org/x/sys/windows` 的 `GetFileAttributes` / `SetFileAttributes` 按位或 `FILE_ATTRIBUTE_HIDDEN`，并提供 `IsHidden(path) bool` 供单测与系统配置页展示。
- `internal/workspace/hidden_other.go`（`//go:build !windows`）：按文件名以 `.` 开头判定隐藏。

### 3.3 SQLite FTS5 中英文检索
- `modernc.org/sqlite v1.64.0` 内置 FTS5 与 `trigram` tokenizer。
- 建表：`CREATE VIRTUAL TABLE rag_fts USING fts5(doc_id UNINDEXED, project_id UNINDEXED, title, content, tokenize='trigram');`
- 检索策略：
  - `len([]rune(q)) >= 3`：使用 FTS5 `MATCH`（双引号转义用户输入，防 FTS 语法注入）+ `snippet(rag_fts, 3, '【', '】', '…', 24)` 生成命中片段。
  - `len([]rune(q)) < 3`（如 1–2 个汉字）：降级到 `rag_documents` 的 `LIKE`（转义 `%`/`_`）并在 Go 里提取命中上下文片段。

### 3.4 安全边界（防止路径穿越与误删）
- 所有文件读取/删除接口（规范文件预览、记忆文件读取、附件上传/删除、RAG 文件读写、`.tmp` 清理）统一通过 `workspace.SafeJoin(root, rel)` 校验最终路径严格位于 `root` 之内。
- `.tmp` 清理前从调度器读取 `ActiveRunDirs()`（当前所有 `running` 任务对应的 `.tmp/<uuid>/runs/<runId>` 路径集合），跳过这些目录及其父链路，确保绝不干扰运行中的 agent 进程。

## 4. 验证策略
1. **单元测试**：`internal/workspace`（目录布局、Windows 隐藏属性、旧 `./data` 迁移、记忆归档脱敏、Spec 解析、`tasks.md` 拆解、安全清理）、`internal/store`（迁移 005、项目/规范/草稿/附件/RAG FTS5 中英文检索）、`internal/scheduler`（项目并发上限、记忆注入）。
2. **集成测试**（`tests/integration/v3_workspace_test.go`）：完整覆盖项目 CRUD、Spec Kit 三步闭环（生成 → 修订 → 确认 → 拆解草稿 → 开始调度串行跑完）、记忆自动归档脱敏与跨任务注入、附件上传入 `.tmp` 与清理保护、RAG 上传检索、系统配置路径切换与跨站防护、密钥零泄露扫描。
3. **前端测试**：`projects.test.tsx`、`systemConfig.test.tsx` 及既有 14 个组件测试全绿；`eslint` + `prettier --check` 全绿。
4. **端到端**：全量 `scripts/check.ps1 -WithDrill` 零缓存通过 + 新建 `tgw.exe` 上运行 Playwright Edge e2e（含项目工作台与系统配置页冒烟）。
