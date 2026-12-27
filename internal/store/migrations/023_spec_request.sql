-- 项目内生成规范可用同一请求号安全重发，旧记录与未指定请求号的记录不去重。
ALTER TABLE project_specs ADD COLUMN generate_request_id TEXT;
CREATE UNIQUE INDEX idx_project_spec_generate_request ON project_specs(project_id, generate_request_id);
