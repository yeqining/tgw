# 接口契约：项目工作区、Spec 闭环与系统配置（v0.3）

**Date**: 2026-12-13 | 沿用 v0.1/v0.2 既有鉴权与防护约定：全部非只读请求（POST/PUT/PATCH/DELETE）必须带 `X-TGW-Session` 请求头并通过 Host/Origin 校验。

## 1. 项目接口（`/api/projects`）

| 方法与路径 | 说明 |
| --- | --- |
| `POST /api/projects/inspect` | 探测本地目录 `{ "cwd": "..." }` → 返回 `{ "exists", "isDir", "normalizedCwd", "hasAgentsMd", "agentsMdPath", "hasSpecify", "specs": [...] }` |
| `GET /api/projects` | 项目列表（附运行中任务数、任务总数、草稿数、记忆文件数、知识库文档数、`.tmp` 占用字节数、目录探测摘要） |
| `POST /api/projects` | 创建项目 `{ "name", "cwd", "description", "defaultAgentId", "defaultPriority", "maxConcurrent", "defaultPrompt" }` → 201，自动生成 UUID 并初始化 `.tgw/memory/<uuid>/`、`.tgw/rag/<uuid>/`、`.tmp/<uuid>/` |
| `GET /api/projects/{id}` | 项目详情（含目录探测、统计、最新规范列表与默认配置） |
| `PATCH /api/projects/{id}` | 更新项目配置（名称、工作目录、默认 agent、默认优先级、并发上限、默认补充提示词、描述） |
| `DELETE /api/projects/{id}` | 删除项目（若有未终态任务返回 409 `project_has_active_tasks`；可选 `?cleanTmp=1` 一并清理该项目的 `.tmp/<uuid>/`） |

## 2. Spec Kit 三步闭环接口（`/api/projects/{id}/specs`）

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/projects/{id}/specs` | 列出该项目的全部规范会话（最新在前） |
| `POST /api/projects/{id}/specs` | 创建规范会话：`mode: "generate"`（必填 `title`、`requirement`，可选 `agentId`，后台递交 `spec_gen` 任务，202 返回会话与 `genTaskId`）；或 `mode: "import"`（必填 `specPath`，直接导入已有规范进入 `reviewing`，201 返回） |
| `GET /api/projects/{id}/specs/{specId}` | 规范详情，包含实时读取的 `files`（`spec.md`、`plan.md`、`tasks.md` 路径与正文预览）及关联生成任务状态 |
| `POST /api/projects/{id}/specs/{specId}/revise` | 修订规范 `{ "feedback": "...", "agentId": ... }` → 续接原会话递交 `spec_revise` 任务（202），状态切为 `revising` |
| `POST /api/projects/{id}/specs/{specId}/confirm` | 确认规范：校验 `spec.md` 存在，将状态置为 `confirmed` 并记录确认时间与文件 mtime 指纹（200）。OpenWorker 生成或修订的版本另按 [006](../../006-openworker-execution/contracts/execution.md) 核对三文件，确认或拆队列时与交付不符返回 409 `spec_delivery_changed` |
| `POST /api/projects/{id}/specs/{specId}/generate-queue` | 仅 `confirmed` 状态允许（否则 409 `spec_not_confirmed`）；按 `tasks.md` 正文的未勾选列表项拆解，无分段仍逐条保留，跳过代码、引用与注释示例（无可拆条目用 `spec.md` 兜底）生成草稿队列写入 `task_drafts`（201 返回草稿列表） |

## 3. 草稿任务队列接口（`/api/projects/{id}/drafts`）

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/projects/{id}/drafts` | 获取项目草稿列表（可选 `?status=draft` 或 `?specSessionId=...`，按 `sortOrder, id` 升序） |
| `POST /api/projects/{id}/drafts` | 新增单条草稿 `{ "title", "prompt", "priority", "agentId", "specSessionId", "specPath", "noSpec" }` |
| `PATCH /api/projects/{id}/drafts/{draftId}` | 编辑草稿（仅 `draft` 状态允许修改） |
| `DELETE /api/projects/{id}/drafts/{draftId}` | 删除草稿 |
| `POST /api/projects/{id}/drafts/reorder` | 调整顺序 `{ "ids": [3, 1, 2] }` |
| `POST /api/projects/{id}/drafts/dispatch` | **开始调度**：`{ "draftIds": [...] }`（空则调度该项目全部待调度草稿），可带 `X-Request-Id` 幂等；v0.5 起由任务工作台批量受理，返回 `{requestId, projectId, items: [{draftId, status, workbenchTaskRef, version}]}`（202）；未单独指定验收方式的草稿沿用项目默认方案，两者都没有按人工验收。旧调度器的 `PrepareSubmit` 与正式任务列表已退役 |

## 4. 任务附件接口（大图片/大文件入 `.tmp`）

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/projects/{id}/attachments` | 列出项目下附件（支持 `?draftId=`、`?taskId=` 筛选，返回是否存在于磁盘 `existsOnDisk`） |
| `POST /api/projects/{id}/attachments` | `multipart/form-data` 上传文件（字段 `file`，可选 `draftId`/`taskId`），上限 50MB，落盘 `.tmp/<uuid>/attachments/` |
| `DELETE /api/projects/{id}/attachments/{attId}` | 删除附件记录及 `.tmp` 中对应文件 |
| `POST /api/tasks`（扩展） | 请求体新增可选 `projectId`、`attachmentIds`（或自由上传后绑定）；未指定 `cwd`/`agentId`/`priority` 时按项目默认补全 |
| `GET /api/tasks`（扩展） | 新增 `?projectId=` 筛选；任务对象新增 `projectId`、`projectName`、`specSessionId`、`taskKind` |

## 5. 项目记忆接口（`.tgw/memory/<uuid>/`）

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/projects/{id}/memory` | 返回项目 `MEMORY.md` 全文、目录路径，以及 `tasks/` 下全部归档文件清单（文件名、大小、修改时间） |
| `PUT /api/projects/{id}/memory` | 保存编辑后的 `MEMORY.md`（服务端自动脱敏 Key 明文） |
| `GET /api/projects/{id}/memory/files/{name}` | 读取单份任务记忆归档文件正文（仅限 `tasks/` 下的 `.md` 文件） |

## 6. 本地知识库 RAG 接口（`.tgw/rag/` + FTS5）

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/rag/documents` | 列出知识库文档（`?projectId=123` 查项目库，`?scope=global` 查全局库，不传或 `all` 查全部；默认含预览摘要） |
| `POST /api/rag/documents` | 新增文档：支持 JSON `{ "projectId", "title", "fileName", "content" }` 或 `multipart/form-data`（字段 `file`、`projectId`、`title`），上限 5MB UTF-8 文本；落盘并同步 FTS5 |
| `GET /api/rag/documents/{docId}` | 获取文档完整正文与元信息 |
| `DELETE /api/rag/documents/{docId}` | 删除文档磁盘文件、数据库记录与 FTS5 索引 |
| `GET /api/rag/search` | 全文检索 `?q=...&projectId=...&includeGlobal=1`；返回命中文档、高亮片段与归属项目。已配置嵌入模型时同时做语义检索（见 6.1） |

### 6.1 父子分块与语义检索（FR-238 ~ FR-248）

**模型配置**（两组接口形态相同，`{kind}` 取 `embedding` 或 `rerank`）：

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/rag/models/{kind}` | 读取配置：`{ "baseUrl", "model", "keySet": true, "keyHint": "…abcd", "configured": true }`。**不返回明文 Key**；未配置时 `configured` 为假 |
| `PUT /api/rag/models/{kind}` | 保存配置 `{ "baseUrl", "model", "apiKey" }`。`apiKey` 省略或为空字符串表示保持原值；传 `"clear": true` 清除配置 |
| `POST /api/rag/models/{kind}/test` | 连接测试：请求体可带尚未保存的 `{ "baseUrl", "model", "apiKey" }`。**实际发送一次极短请求**，嵌入返回 `{ "ok": true, "dim": 1536, "latencyMs": 210 }`，重排返回 `{ "ok": true, "latencyMs": 180 }`；失败返回 `{ "ok": false, "reason": "auth|not_found|network|bad_response", "message": "可读的原因" }`，请求本身为 200 |

保存嵌入配置后，若与当前索引的模型或维度不同，**已有向量全部作废**（`indexState.state` 变为 `stale`），需要重新索引；接口在响应里带上 `{ "vectorsInvalidated": true }` 提示看板。

**索引状态**（看板在知识库区块顶部展示）：

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/rag/index-state` | `{ "state": "unconfigured|ready|stale|building", "model", "dim", "documents": 12, "indexed": 10, "failed": 1, "pending": 1, "chunks": 340, "vectorFile": { "bytes": 2088960, "ok": true } }`。`vectorFile.ok` 为假表示文件缺失或长度不符，下次检索前会自动重建 |
| `POST /api/rag/reindex` | 重新索引 `{ "docId"?: 123 }`；省略 `docId` 时对全部文档执行。同步执行，返回 `{ "indexed": 12, "failed": 1, "errors": [{ "docId", "message" }] }` |

**文档列表与详情新增字段**（只增不改）：每个文档带 `indexStatus`（`pending` / `indexed` / `failed` / `skipped`）、`indexError`（失败原因）、`chunkCount`（子块数）。未配置嵌入模型时 `indexStatus` 恒为 `skipped`。

**检索接口扩展**（向后兼容，原有字段不变）：

```json
{
  "query": "怎么回滚已经执行的迁移",
  "mode": "hybrid+rerank",
  "reranked": true,
  "rerankConfigured": true,
  "results": [
    {
      "docId": 7, "title": "迁移规范.md", "projectId": 3, "projectName": "TGW",
      "scope": "project", "score": 0.83,
      "sources": ["semantic", "keyword"],
      "chunk": { "content": "……命中的子块原文……", "startRune": 1200, "endRune": 1495 },
      "parent": { "content": "……所属父块的完整原文……", "seq": 1, "startRune": 980, "endRune": 2980 },
      "snippet": "……带 [命中词] 标记的片段（关键词命中时）"
    }
  ]
}
```

`mode` 为 `keyword` 时保留旧调用方使用的 `items` 以及 `results[].docId/title/snippet`，没有命中块时可省略 `chunk` 与 `parent`。`hybrid` 表示混合检索，`hybrid+rerank` 表示已成功重排。`rerankConfigured` 表示配置状态，`reranked` 表示本次是否实际重排。`sources` 列出命中来源。受管工具只返回 [T511 第 3 节](../../006-openworker-execution/contracts/t511.md)限定的字段，不透传原始查询或完整父块。

## 7. 系统配置与 `.tmp` 缓存清理接口（`/api/system/*`）

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/system/storage` | 返回：`tgwDir`、`tmpDir`、各功能子目录列表（`key`/`label`/`path`/`hidden`/`sizeBytes`/`fileCount`）、`projects`（各项目 `.tmp` 占用、名称、UUID、活跃运行数）、`unassignedTmp`、`totalTgwBytes`、`totalTmpBytes`、`migratedFrom`、`dataDirOverridden`、`pendingTgwDir`、`restartRequired` |
| `PUT /api/system/storage` | 修改路径 `{ "tgwDir": "...", "tmpDir": "..." }`：当 `--data-dir` 覆盖时返回 409 说明由启动参数接管；否则 `.tmp` 立即生效并更新引导文件，`.tgw` 写入引导文件并置 `restartRequired = true` |
| `POST /api/system/cache/clean` | 清理 `.tmp` 缓存：`{ "projectId": 123 }` 或 `{ "all": true }` 或 `{ "unassigned": true }`；跳过运行中任务目录，返回 `{ "freedBytes", "deletedFiles", "skippedActive" }` |
| `GET /api/session`（扩展） | `restartRequired` 同时覆盖「监听地址变更」与「`.tgw` 根目录变更」，并新增 `restartReasons: string[]` |

## 8. SSE 推送事件扩展
- `projects.changed`：项目、规范会话、草稿队列、记忆、知识库发生变更时推送。
- `system.changed`：系统路径配置或 `.tmp` 缓存清理后推送。

## 任务验收扩展（2026-12-16）

[004](../../004-task-acceptance/contracts/dashboard-api.md) 扩展项目验收设置、草稿默认与前置依赖。调度请求在同一个事务里按批次转正，校验失败不得部分转正。

## v0.4 的受管执行增量

项目默认、规范生成和修订、草稿新增编辑和批量调度按 [006 第 5 节](../../006-openworker-execution/contracts/execution.md)解析最终 agent 与 `execution`。受管规范生成的草稿用只读 `specGenTaskId` 标明确认版本，重新修订后必须按新版本再拆队列。显式清空草稿覆盖用 `null`，目录数组 `[]` 关闭对应能力。切换 agent 不得静默丢掉授权限制。规范目标由后端生成，提交越界选项返回 422。调度时绑定过期、重复调度或锁版指纹变化返回 409，无权引用和不支持的资料类型返回 422，整批不落部分任务。

资料能力启用后按 [T511 第 1、2、4 节](../../006-openworker-execution/contracts/t511.md)处理普通项目任务及草稿的顶层 `attachmentIds` 与 `execution.allowKnowledge`。草稿更新省略选择表示保留，`[]` 清空。预览返回 `context`，受理核对 `policyDigest` 或每项 `policyDigests`。只绑定本次选择的附件，工具不取得上传路径。`DELETE /api/projects/{id}/attachments/{attId}` 对受保护项返回 409 `attachment_in_use`。`POST /api/system/cache/clean` 另给 `skippedAttachments`，保留原 `skippedActive` 含义。原有知识库检索页面和旧 agent 的接口不变。
