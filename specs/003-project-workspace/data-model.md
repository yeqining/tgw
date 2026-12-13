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

### 2.6 `tasks` 表新增列（向后兼容，全可空或带默认值）

- `project_id INTEGER REFERENCES projects(id) ON DELETE SET NULL`
- `spec_session_id INTEGER REFERENCES project_specs(id) ON DELETE SET NULL`
- `task_kind TEXT NOT NULL DEFAULT 'normal' CHECK (task_kind IN ('normal', 'spec_gen', 'spec_revise'))`

旧 v0.2 任务迁移后：`project_id = NULL`、`spec_session_id = NULL`、`task_kind = 'normal'`，行为完全不变。
