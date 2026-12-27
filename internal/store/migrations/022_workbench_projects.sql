-- 022_workbench_projects.sql：v0.5 工作台项目空间与草稿派发（008 T733、T734）。
-- 旧项目、旧规范、旧草稿与旧附件保持原样，只是默认 space = 'legacy'；v0.5 首次启用后
-- 只展示与操作 space = 'workbench' 的新项目，零导入旧数据。

-- 项目空间：legacy 为旧项目（不展示、不导入），workbench 为 v0.5 工作台专用项目。
ALTER TABLE projects ADD COLUMN space TEXT NOT NULL DEFAULT 'legacy' CHECK (space IN ('legacy', 'workbench'));
CREATE INDEX idx_projects_space ON projects (space, id);

-- 规范的侧车任务引用与版本（修订时递增，用于幂等请求号与确认前核对）。
ALTER TABLE project_specs ADD COLUMN workbench_task_ref TEXT;
ALTER TABLE project_specs ADD COLUMN version INTEGER NOT NULL DEFAULT 1;

-- 草稿：侧车任务引用、版本（每次内容修改递增）、冻结的预算。旧 task_id 列不用于工作台任务。
ALTER TABLE task_drafts ADD COLUMN workbench_task_ref TEXT;
ALTER TABLE task_drafts ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE task_drafts ADD COLUMN budget_json TEXT NOT NULL DEFAULT 'null';
CREATE INDEX idx_task_drafts_workbench_ref ON task_drafts (workbench_task_ref);

-- 附件：工作台任务引用。旧 task_id 列保持 NULL，不写工作台任务号。
ALTER TABLE task_attachments ADD COLUMN workbench_task_ref TEXT;

-- 工作台草稿批量派发的幂等记录：同一 requestId + 同内容返回原结果，异内容 409。
CREATE TABLE workbench_dispatch_requests (
  request_id   TEXT PRIMARY KEY,
  request_hash TEXT NOT NULL,
  response     TEXT NOT NULL,
  created_at   INTEGER NOT NULL
);
