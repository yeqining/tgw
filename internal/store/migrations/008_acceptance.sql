-- 执行终态与验收状态独立，历史任务无验收行，不补造通过证据。
CREATE TABLE project_acceptance (
 project_id INTEGER PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
 version INTEGER NOT NULL, config TEXT NOT NULL
);
ALTER TABLE task_drafts ADD COLUMN acceptance TEXT NOT NULL DEFAULT 'null';
ALTER TABLE task_drafts ADD COLUMN depends_on TEXT NOT NULL DEFAULT '[]';

CREATE TABLE task_acceptance (
 task_id INTEGER PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
 status TEXT NOT NULL CHECK (status IN ('pending','checking','reviewing','passed','failed','error','rejected')),
 version INTEGER NOT NULL, snapshot TEXT NOT NULL, checks TEXT NOT NULL
);
CREATE INDEX idx_acceptance_status ON task_acceptance(status,task_id);
CREATE TABLE acceptance_history (
 task_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
 version INTEGER NOT NULL, snapshot TEXT NOT NULL,
 request_id TEXT, request_hash TEXT,
 PRIMARY KEY(task_id,version), UNIQUE(task_id,request_id)
);
CREATE TABLE task_dependencies (
 task_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
 prerequisite INTEGER NOT NULL REFERENCES tasks(id) ON DELETE RESTRICT,
 PRIMARY KEY(task_id,prerequisite), CHECK(task_id <> prerequisite)
);
CREATE INDEX idx_task_prerequisite ON task_dependencies(prerequisite);
