-- 019_worker_context.sql：T511 受管任务的资料授权与回执（specs/006-openworker-execution/data-model.md 第 5 节、
-- contracts/t511.md）。只加列与一张新表，不修改旧迁移，不回填历史授权：
--   task_drafts.attachment_ids                 草稿的资料附件选择（JSON null 未选择 / [] 显式无 / 正整数数组）
--   worker_bindings.context_policy/digest      每一轮冻结的资料授权与摘要（未授权为空串）
--   worker_bindings.context_replan_required    收紧资料授权后旧会话不可 keep，只能重新规划
--   worker_actions.context_receipt             资料工具回执（JSON；无正文、查询词、绝对路径与凭据）
--   worker_context_attachments                 本轮附件授权的冻结版本、缓存根与文件身份；按附件编号查保护引用
ALTER TABLE task_drafts ADD COLUMN attachment_ids TEXT NOT NULL DEFAULT 'null';
ALTER TABLE worker_bindings ADD COLUMN context_policy TEXT NOT NULL DEFAULT '';
ALTER TABLE worker_bindings ADD COLUMN context_digest TEXT NOT NULL DEFAULT '';
ALTER TABLE worker_bindings ADD COLUMN context_replan_required INTEGER NOT NULL DEFAULT 0 CHECK (context_replan_required IN (0, 1));
ALTER TABLE worker_actions ADD COLUMN context_receipt TEXT NOT NULL DEFAULT '';

CREATE TABLE worker_context_attachments (
  task_id          INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  execution_round  INTEGER NOT NULL CHECK (execution_round >= 1),
  attachment_id    INTEGER NOT NULL,
  name             TEXT NOT NULL DEFAULT '',
  size_bytes       INTEGER NOT NULL DEFAULT 0 CHECK (size_bytes >= 0),
  version          TEXT NOT NULL CHECK (length(version) = 64),
  cache_root       TEXT NOT NULL DEFAULT '',
  rel_path         TEXT NOT NULL DEFAULT '',
  file_identity    TEXT NOT NULL DEFAULT '',
  revoked_at       INTEGER NOT NULL DEFAULT 0 CHECK (revoked_at >= 0),
  created_at       INTEGER NOT NULL,
  updated_at       INTEGER NOT NULL,
  PRIMARY KEY (task_id, execution_round, attachment_id),
  -- 关联本轮绑定：绑定行随任务删除，逐项授权随之删除。attachment_id 不设外键（历史引用不随原始附件删除而丢失）。
  FOREIGN KEY (task_id, execution_round) REFERENCES worker_bindings(task_id, execution_round) ON DELETE CASCADE
);
-- 按附件编号查保护引用（清理、显式删除与项目删除联动清理共用）。
CREATE INDEX idx_worker_context_attachments_attachment ON worker_context_attachments (attachment_id);
