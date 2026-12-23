-- 010_call_attempts_detail.sql：调用日志记下每次尝试的上游模型与错误摘要（规格 FR-045、FR-052，
-- data-model.md 2.11 节）。升级前的历史记录两列都是空串。
ALTER TABLE call_attempts ADD COLUMN upstream_model TEXT NOT NULL DEFAULT '';
ALTER TABLE call_attempts ADD COLUMN error_hint TEXT NOT NULL DEFAULT '';
