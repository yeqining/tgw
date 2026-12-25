-- 绑定拆队列时核实的受管规范版本。保留旧编号，以便识别已经失效的草稿。
ALTER TABLE task_drafts ADD COLUMN spec_gen_task_id INTEGER;
