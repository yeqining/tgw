-- 010_openworker_kind.sql：v0.4 的 OpenWorker 执行引擎接入任务链路（specs/006-openworker-execution，
-- plan.md 第 5 节、data-model.md 第 1 与第 4 节）。本文件只放已经确定的部分：
--   1. agent_profiles.kind 的 CHECK 增加 'openworker'
--   2. task_drafts 增加执行策略列（TEXT NOT NULL DEFAULT 'null'，与 008 的惯例相同）
-- 编号说明：v0.3 线的 009_member_runtime（健康判定按「上游 + 模型」）先入主线，这一份顺延为 010。
-- 数据模型里的 worker_* 表由随后的一份迁移创建：它们的列取决于受管进程协议的细节，那时才定。

-- ---------------------------------------------------------------------------
-- 1. agent_profiles.kind：CHECK (kind IN ('claude-code', 'codex'))
--                          → CHECK (kind IN ('claude-code', 'codex', 'openworker'))
--
-- 做法是换列，不是重建表。原因见 plan.md 第 5 节的实测：agent_profiles 是被引用的一方
-- （agent_tiers 级联删除，projects 与 task_drafts 置空），在外键开启的事务里 DROP 它不报错，
-- 却会触发全部级联动作，把 agent_tiers 清空、把两个引用置空。迁移 007 的重建能用，是因为
-- group_members 没有被谁引用。
--
-- 也不能靠事务外关外键来重建：迁移经连接池执行，PRAGMA foreign_keys 只作用于拿到的那条连接，
-- 随后的迁移事务可能落在另一条仍开着外键的连接上。所以这里全程不碰外键开关。
--
-- SQLite 不能直接改列上的 CHECK，只能删掉这一列再加回来；删列会丢掉原来的值，所以先拷到临时列。
-- 自增序列（AUTOINCREMENT）由表自己保存，删列不影响它。
ALTER TABLE agent_profiles ADD COLUMN kind_old TEXT;
UPDATE agent_profiles SET kind_old = kind;
ALTER TABLE agent_profiles DROP COLUMN kind;
ALTER TABLE agent_profiles ADD COLUMN kind TEXT NOT NULL DEFAULT 'claude-code'
  CHECK (kind IN ('claude-code', 'codex', 'openworker'));
UPDATE agent_profiles SET kind = kind_old WHERE kind_old IS NOT NULL AND kind_old <> kind;
ALTER TABLE agent_profiles DROP COLUMN kind_old;
-- 副作用：kind 排到了列的最后。仓库对 agent_profiles 的查询都用显式列名，不依赖列的顺序。
-- agent_profiles 上目前没有索引和触发器；将来加的话，删列前要先 DROP INDEX，否则 DROP COLUMN 会报
-- 「error in index … after drop column」。

-- ---------------------------------------------------------------------------
-- 2. task_drafts 的可空执行策略（contracts/execution.md 第 5 节：草稿新增可选 execution）。
-- 与 008 的 acceptance、depends_on 同一惯例：TEXT NOT NULL DEFAULT，没有策略时存 JSON 的 null。
-- 内容是提交时冻结的读写范围、必交物与预授权的调试检查预设，调度成任务时原样带过去。
ALTER TABLE task_drafts ADD COLUMN execution TEXT NOT NULL DEFAULT 'null';
