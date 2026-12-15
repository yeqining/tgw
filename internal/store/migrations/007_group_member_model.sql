-- 007: Token组允许同一个上游出现多次，每条成员用它的一个模型（规格 FR-002）。
-- 主键由 (token_group_id, upstream_id) 改为 (token_group_id, upstream_id, upstream_model)。
-- SQLite 不能直接改主键，只能重建表：数据原样搬过去，旧库升级后成员与权重都不变。
-- 新主键仍然拒绝「上游与模型都相同」的重复成员。外键、级联删除与权重的 CHECK 约束照旧。
-- 外键不关闭：迁移在一个事务里执行，而 PRAGMA foreign_keys 在事务内是空操作；
-- 实测（modernc.org/sqlite，2026-12-15）在事务内重建后外键、级联删除与新主键都正常。
-- 先在新名字上建表，最后再改名，避免 DROP 之后、RENAME 之前留下没有表的空档。

CREATE TABLE group_members_new (
  token_group_id INTEGER NOT NULL REFERENCES token_groups(id) ON DELETE CASCADE,
  upstream_id    INTEGER NOT NULL REFERENCES upstreams(id) ON DELETE CASCADE,
  upstream_model TEXT NOT NULL,
  weight         INTEGER NOT NULL DEFAULT 1 CHECK (weight >= 1),
  PRIMARY KEY (token_group_id, upstream_id, upstream_model)
);

INSERT INTO group_members_new (token_group_id, upstream_id, upstream_model, weight)
  SELECT token_group_id, upstream_id, upstream_model, weight FROM group_members;

DROP TABLE group_members;

ALTER TABLE group_members_new RENAME TO group_members;
