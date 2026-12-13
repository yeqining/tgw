-- 005_workspace.sql：项目工作区与本地知识库的表结构。实体与约束见 specs/003-project-workspace/data-model.md 第 2 节。
-- 对 v0.2 的改动只有 tasks 加三列（2.6 节，全部可空或带默认值）；旧任务迁移后行为完全不变。

-- 项目：一个本地工程目录（2.1 节）。uuid 是 .tmp 与 memory 下子目录的名字，创建后不再变。
CREATE TABLE projects (
  id                INTEGER PRIMARY KEY AUTOINCREMENT,
  uuid              TEXT NOT NULL UNIQUE,
  name              TEXT NOT NULL UNIQUE,
  cwd               TEXT NOT NULL UNIQUE,
  description       TEXT NOT NULL DEFAULT '',
  default_agent_id  INTEGER REFERENCES agent_profiles(id) ON DELETE SET NULL,
  default_priority  TEXT NOT NULL DEFAULT 'medium' CHECK (default_priority IN ('high', 'medium', 'low')),
  max_concurrent    INTEGER NOT NULL DEFAULT 1 CHECK (max_concurrent >= 1),
  default_prompt    TEXT NOT NULL DEFAULT '',
  created_at        INTEGER NOT NULL,
  updated_at        INTEGER NOT NULL
);

-- 规范工作流会话（2.2 节）。状态流转见 data-model.md 的状态迁移一节。
CREATE TABLE project_specs (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  project_id      INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  title           TEXT NOT NULL,
  requirement     TEXT NOT NULL DEFAULT '',
  spec_dir        TEXT NOT NULL DEFAULT '',
  spec_path       TEXT NOT NULL DEFAULT '',
  status          TEXT NOT NULL CHECK (status IN ('generating', 'reviewing', 'revising', 'confirmed', 'failed')),
  session_id      TEXT,
  gen_task_id     INTEGER,
  confirmed_at    INTEGER,
  spec_mtime_ns   INTEGER,
  failure_reason  TEXT,
  created_at      INTEGER NOT NULL,
  updated_at      INTEGER NOT NULL
);
CREATE INDEX idx_project_specs_project ON project_specs (project_id, updated_at);

-- 待调度草稿队列（2.3 节）。sort_order 升序即调度顺序；status 由 draft 变为 dispatched 后不再修改内容。
CREATE TABLE task_drafts (
  id               INTEGER PRIMARY KEY AUTOINCREMENT,
  project_id       INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  spec_session_id  INTEGER REFERENCES project_specs(id) ON DELETE SET NULL,
  sort_order       INTEGER NOT NULL DEFAULT 0,
  title            TEXT NOT NULL,
  user_prompt      TEXT NOT NULL,
  priority         TEXT NOT NULL DEFAULT 'medium' CHECK (priority IN ('high', 'medium', 'low')),
  agent_id         INTEGER REFERENCES agent_profiles(id) ON DELETE SET NULL,
  spec_path        TEXT,
  no_spec          INTEGER NOT NULL DEFAULT 0,
  status           TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'dispatched')),
  task_id          INTEGER REFERENCES tasks(id) ON DELETE SET NULL,
  created_at       INTEGER NOT NULL,
  updated_at       INTEGER NOT NULL
);
CREATE INDEX idx_task_drafts_project ON task_drafts (project_id, sort_order);

-- 附件元数据（2.4 节）。文件本体在 .tmp/<uuid>/attachments/ 下，rel_path 相对 .tmp 根。
CREATE TABLE task_attachments (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  project_id  INTEGER REFERENCES projects(id) ON DELETE CASCADE,
  draft_id    INTEGER REFERENCES task_drafts(id) ON DELETE SET NULL,
  task_id     INTEGER REFERENCES tasks(id) ON DELETE SET NULL,
  file_name   TEXT NOT NULL,
  rel_path    TEXT NOT NULL,
  mime_type   TEXT NOT NULL DEFAULT '',
  size_bytes  INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL
);
CREATE INDEX idx_task_attachments_draft ON task_attachments (draft_id);
CREATE INDEX idx_task_attachments_task ON task_attachments (task_id);

-- 本地知识库文档（2.5 节）。project_id 为 NULL 表示全局库。
CREATE TABLE rag_documents (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  project_id  INTEGER REFERENCES projects(id) ON DELETE CASCADE,
  title       TEXT NOT NULL,
  file_name   TEXT NOT NULL,
  rel_path    TEXT NOT NULL,
  content     TEXT NOT NULL DEFAULT '',
  size_bytes  INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL
);
CREATE INDEX idx_rag_documents_project ON rag_documents (project_id);

-- 全文索引（2.5 节）。trigram 分词支持中英文子串；由存储层在增删改的同一事务里维护。
-- 外键约束对 FTS 虚拟表没有意义，所以打开库时沿用 PRAGMA foreign_keys，不在这里声明。
CREATE VIRTUAL TABLE rag_fts USING fts5(
  doc_id UNINDEXED,
  project_id UNINDEXED,
  title,
  content,
  tokenize='trigram'
);

-- 触发器：rag_documents 增、改、删时同步全文索引，任何写入路径都不会漏。
CREATE TRIGGER rag_documents_ai AFTER INSERT ON rag_documents BEGIN
  INSERT INTO rag_fts (doc_id, project_id, title, content) VALUES (new.id, new.project_id, new.title, new.content);
END;
CREATE TRIGGER rag_documents_ad AFTER DELETE ON rag_documents BEGIN
  DELETE FROM rag_fts WHERE doc_id = old.id;
END;
CREATE TRIGGER rag_documents_au AFTER UPDATE ON rag_documents BEGIN
  DELETE FROM rag_fts WHERE doc_id = old.id;
  INSERT INTO rag_fts (doc_id, project_id, title, content) VALUES (new.id, new.project_id, new.title, new.content);
END;

-- tasks 加三列（2.6 节）。全部可空或带默认值：旧任务读出来 project_id 为 NULL、task_kind 为 normal。
ALTER TABLE tasks ADD COLUMN project_id INTEGER REFERENCES projects(id) ON DELETE SET NULL;
ALTER TABLE tasks ADD COLUMN spec_session_id INTEGER REFERENCES project_specs(id) ON DELETE SET NULL;
ALTER TABLE tasks ADD COLUMN task_kind TEXT NOT NULL DEFAULT 'normal' CHECK (task_kind IN ('normal', 'spec_gen', 'spec_revise'));
CREATE INDEX idx_tasks_project ON tasks (project_id, state);
