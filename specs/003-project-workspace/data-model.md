# 数据模型：项目工作区与本地知识库（v0.3）

**Date**: 2026-12-13 | **Migration**: `internal/store/migrations/005_workspace.sql`

## 1. 目录结构模型（文件系统）

### 默认模式（未传 `--data-dir` 与 `TGW_DATA_DIR`）

位于 `tgw.exe` 同级目录（可通过 `<exeDir>/.tgw-bootstrap.json` 覆盖 `tgwDir` / `tmpDir`）：

```text
<exeDir>/
├── tgw.exe
├── .tgw-bootstrap.json              # 可选；仅用户在「系统配置」改过路径时生成
├── .tgw/                            # Windows 下设置 FILE_ATTRIBUTE_HIDDEN
│   ├── db/
│   │   ├── tgw.db                   # SQLite 主库（WAL）
│   │   └── master.key               # AES-256-GCM 主密钥
│   ├── memory/
│   │   ├── <project-uuid>/
│   │   │   ├── MEMORY.md            # 项目长期记忆索引（可编辑、自动追加）
│   │   │   └── tasks/
│   │   │       └── task-<id>.md     # 单次任务会话归档（脱敏）
│   │   └── _unassigned/             # 未归属项目的任务记忆
│   ├── rag/
│   │   ├── global/                  # 全局知识库文档
│   │   └── <project-uuid>/          # 项目知识库文档
│   ├── logs/
│   │   └── tgw.log                  # JSON 结构化运行日志
│   └── agents/
│       └── <agent-name>/config/     # CLAUDE_CONFIG_DIR / CODEX_HOME（持久会话）
└── .tmp/                            # Windows 下设置 FILE_ATTRIBUTE_HIDDEN
    ├── <project-uuid>/
    │   ├── attachments/             # 任务上传的图片与大文件附件
    │   └── runs/<run-id>/           # 本次执行的 TEMP/TMP 与运行缓存
    └── _unassigned/
        ├── attachments/
        └── runs/<run-id>/
```

### 显式 `--data-dir` / `TGW_DATA_DIR` 兼容模式

保持 v0.1/v0.2 既有测试与演练 100% 兼容：
- `DBDir = dataDir`（`tgw.db`、`master.key` 仍在 `dataDir/` 根下）
- `LogsDir = dataDir`（`tgw.log`）
- `AgentsDir = dataDir/agents`
- `MemoryDir = dataDir/memory`
- `RAGDir = dataDir/rag`
- `TmpDir = dataDir/.tmp`

---

## 2. 数据库表结构（迁移 `005_workspace.sql`）

### 2.1 `projects`（项目实体）

| 列 | 类型 | 约束与说明 |
| --- | --- | --- |
| `id` | INTEGER | PRIMARY KEY AUTOINCREMENT |
| `uuid` | TEXT | NOT NULL UNIQUE（RFC 4122 UUIDv4，永久目录标识） |
| `name` | TEXT | NOT NULL UNIQUE |
| `cwd` | TEXT | NOT NULL UNIQUE（规范化绝对路径） |
| `description` | TEXT | NOT NULL DEFAULT '' |
| `default_agent_id` | INTEGER | REFERENCES `agent_profiles(id)` ON DELETE SET NULL |
| `default_priority` | TEXT | NOT NULL DEFAULT 'medium' CHECK (`high`/`medium`/`low`) |
| `max_concurrent` | INTEGER | NOT NULL DEFAULT 1 CHECK (`max_concurrent >= 1`) |
| `default_prompt` | TEXT | NOT NULL DEFAULT ''（项目级默认补充提示词，如规范要求） |
| `created_at` | INTEGER | NOT NULL（Unix ms） |
| `updated_at` | INTEGER | NOT NULL |

### 2.2 `project_specs`（Spec Kit 规范工作流会话）

| 列 | 类型 | 约束与说明 |
| --- | --- | --- |
| `id` | INTEGER | PRIMARY KEY AUTOINCREMENT |
| `project_id` | INTEGER | NOT NULL REFERENCES `projects(id)` ON DELETE CASCADE |
| `title` | TEXT | NOT NULL（功能标题） |
| `requirement` | TEXT | NOT NULL DEFAULT ''（用户输入的需求描述） |
| `spec_dir` | TEXT | NOT NULL DEFAULT ''（相对项目或绝对规范目录，如 `specs/001-xxx`） |
| `spec_path` | TEXT | NOT NULL DEFAULT ''（`spec.md` 绝对路径） |
| `status` | TEXT | NOT NULL CHECK (`generating`/`reviewing`/`revising`/`confirmed`/`failed`) |
| `session_id` | TEXT | 可空（生成规范 agent 的会话 ID，供修订续接） |
| `gen_task_id` | INTEGER | 可空（最近一次生成/修订任务 ID） |
| `confirmed_at` | INTEGER | 可空（用户确认时刻） |
| `spec_mtime_ns` | INTEGER | 可空（确认时 `spec.md` 修改时间纳秒指纹） |
| `failure_reason` | TEXT | 可空 |
| `created_at` | INTEGER | NOT NULL |
| `updated_at` | INTEGER | NOT NULL |

状态迁移：
- 新建（`generate`）→ `generating` → 任务完成且定位到规范文件 → `reviewing`（否则 `failed`）
- 新建（`import`）→ `reviewing`
- `reviewing` + 用户提修订意见 → `revising` → 任务完成 → `reviewing`（或 `failed`）
- `reviewing` + 用户点「确认规范」→ `confirmed`
- `failed` + 重新生成/修订 → `generating` / `revising`

### 2.3 `task_drafts`（规范确认后的待调度草稿队列）

| 列 | 类型 | 约束与说明 |
| --- | --- | --- |
| `id` | INTEGER | PRIMARY KEY AUTOINCREMENT |
| `project_id` | INTEGER | NOT NULL REFERENCES `projects(id)` ON DELETE CASCADE |
| `spec_session_id` | INTEGER | REFERENCES `project_specs(id)` ON DELETE SET NULL |
| `sort_order` | INTEGER | NOT NULL DEFAULT 0（升序排布） |
| `title` | TEXT | NOT NULL |
| `user_prompt` | TEXT | NOT NULL |
| `priority` | TEXT | NOT NULL DEFAULT 'medium' CHECK (`high`/`medium`/`low`) |
| `agent_id` | INTEGER | REFERENCES `agent_profiles(id)` ON DELETE SET NULL |
| `spec_path` | TEXT | 可空 |
| `no_spec` | INTEGER | NOT NULL DEFAULT 0 |
| `status` | TEXT | NOT NULL DEFAULT 'draft' CHECK (`draft`/`dispatched`) |
| `task_id` | INTEGER | REFERENCES `tasks(id)` ON DELETE SET NULL（调度转正后记录） |
| `created_at` | INTEGER | NOT NULL |
| `updated_at` | INTEGER | NOT NULL |

### 2.4 `task_attachments`（大图片/大文件附件，文件本体在 `.tmp/<uuid>/attachments/`）

| 列 | 类型 | 约束与说明 |
| --- | --- | --- |
| `id` | INTEGER | PRIMARY KEY AUTOINCREMENT |
| `project_id` | INTEGER | REFERENCES `projects(id)` ON DELETE CASCADE（NULL 表示 `_unassigned`） |
| `draft_id` | INTEGER | REFERENCES `task_drafts(id)` ON DELETE SET NULL |
| `task_id` | INTEGER | REFERENCES `tasks(id)` ON DELETE SET NULL |
| `file_name` | TEXT | NOT NULL（原始文件名，展示用） |
| `rel_path` | TEXT | NOT NULL（相对 `.tmp` 根路径的安全路径） |
| `mime_type` | TEXT | NOT NULL DEFAULT '' |
| `size_bytes` | INTEGER | NOT NULL DEFAULT 0 |
| `created_at` | INTEGER | NOT NULL |

### 2.5 `rag_documents` 与 `rag_fts`（本地文件型知识库 + FTS5）

| 表 / 列 | 说明 |
| --- | --- |
| `rag_documents` | `id` PK、`project_id`（NULL 为全局库，FK `projects(id)` ON DELETE CASCADE）、`title`、`file_name`、`rel_path`（相对 `.tgw/rag`）、`content`（文本正文，用于摘要与短词降级匹配）、`size_bytes`、`created_at`、`updated_at` |
| `rag_fts` | `CREATE VIRTUAL TABLE rag_fts USING fts5(doc_id UNINDEXED, project_id UNINDEXED, title, content, tokenize='trigram')` —— 由存储层在增删改事务内同步维护，支持中英文子串全文检索 |

### 2.5.1 `rag_chunks`、`rag_vectors` 与向量文件（父子分块 + 语义检索，FR-239 / FR-240）

迁移 `006_rag_vectors.sql`。父子分块遵循「存小查大」：父块是原样存储的连续原文，子块是父块内被嵌入与检索的片段。

| 表 / 列 | 说明 |
| --- | --- |
| `rag_documents`（新增列） | `index_status`（`pending`/`indexed`/`failed`，默认 `pending`；未配置嵌入模型时读接口对外展示为 `skipped`）、`index_error`（最近一次嵌入失败的可读原因，默认空串） |
| `rag_chunks` | `id` PK、`doc_id`（FK `rag_documents(id)` ON DELETE CASCADE）、`kind`（`parent` 或 `child`，CHECK 约束）、`parent_id`（子块指向父块；父块为 NULL，FK `rag_chunks(id)` ON DELETE CASCADE，并 CHECK 父块必须为空、子块必须非空）、`seq`（父块在同一文档内从 0 起，子块在所属父块内从 0 起）、`start_rune` / `end_rune`（相对文档正文的 rune 偏移，左闭右开且 `end_rune >= start_rune`）、`content`（父块与子块都存原文，便于重排与高亮，不再回读文档）、`created_at` |
| `rag_vectors` | `chunk_id` PK（FK `rag_chunks(id)` ON DELETE CASCADE，只有子块有向量行）、`model`（产生它的嵌入模型名）、`dim`（向量维度，> 0）、`slot`（在向量文件中的下标，从 0 起且唯一）、`valid`（0 表示已失效、槽位可复用，1 表示有效） |
| 唯一约束 | 父块部分唯一索引 `UNIQUE (doc_id, seq) WHERE kind = 'parent'`、子块部分唯一索引 `UNIQUE (parent_id, seq) WHERE kind = 'child'`；`rag_vectors.slot` 唯一 |
| `rag_index_state` | 一行：`id = 1`、`model`（当前嵌入模型名，NULL 为未配置）、`dim`、`parent_size`（默认 2000）、`chunk_size`（默认 300）、`overlap`（默认 50）、`slot_count`（向量文件已分配的总槽位数）、`built_at`；与 `rag_vectors` 里实际存在的模型不一致时视为索引作废，需要重建 |

**向量文件 `.tgw/rag/vectors.bin`**：连续的小端 `float32`，第 `slot` 个向量占 `[slot × dim × 4, (slot + 1) × dim × 4)` 字节。它**不是**真源：

- SQLite 里的 `rag_vectors` 决定「哪个子块、用哪个模型、在哪个槽位」，文件只是这些向量的连续存放处。
- 启动与每次检索前校验：文件长度必须等于 `rag_index_state.slot_count × dim × 4`（`slot_count = 0` 时文件可不存在或为 0 字节），`rag_vectors` 中全部有效行的 `slot < slot_count`，且 `rag_index_state.model` 与 `rag_vectors.model` 一致；任何一项不符 MUST 丢弃文件并从 `rag_chunks` 重新嵌入重建。
- 文件**只追加**：新向量写到末尾或复用 `valid = 0` 的槽位，已写入的位置不再改动。
- **Windows 约束**：文件被映射进内存期间不能截断或删除。删除文档只把槽位标记为失效（`valid = 0`）并在文件里原地清零，不缩短文件；真正回收空间在进程重启、解除映射后进行（见 `rag_compact` 流程）。
- 嵌入模型或维度变更后，旧向量全部作废（`rag_vectors` 清空、`rag_index_state` 更新），`rag_chunks` 保留（分块与模型无关），等待重新索引。

**为什么向量不直接存 SQLite**：逐行读 BLOB 时每一行都要分配一次切片，实测 1 万子块（1536 维）单次检索 110–270 毫秒、10 万子块接近 2 秒；映射文件后同样的计算约 30 毫秒且零分配。元数据留在 SQLite 是为了沿用已有的事务与迁移，向量本体放进文件是为了读取路径上没有逐行开销。

**加密的模型配置**：嵌入与重排两组配置存在 `settings` 表里，键为 `rag.embedding.*` 与 `rag.rerank.*`（`baseUrl`、`model` 明文；`apiKeyCt` / `apiKeyNonce` 用已有的 AES-256-GCM，附加认证数据分别为 `rag:embedding` 与 `rag:rerank`）。读接口不返回明文。

### 2.6 `tasks` 表新增列（向后兼容，全可空或带默认值）

- `project_id INTEGER REFERENCES projects(id) ON DELETE SET NULL`
- `spec_session_id INTEGER REFERENCES project_specs(id) ON DELETE SET NULL`
- `task_kind TEXT NOT NULL DEFAULT 'normal' CHECK (task_kind IN ('normal', 'spec_gen', 'spec_revise'))`

旧 v0.2 任务迁移后：`project_id = NULL`、`spec_session_id = NULL`、`task_kind = 'normal'`，行为完全不变。

## 任务验收扩展（2026-12-16）

迁移 008 为 task_drafts 新增验收方案与依赖的 JSON 字段，项目验收默认值与预设以项目为主键单独版本化存放。正式任务依赖在批量转正时统一生成，参见 [004](../004-task-acceptance/plan.md)。
