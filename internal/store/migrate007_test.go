package store

import (
	"context"
	"strconv"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

// TestMigration007RebuildsGroupMembers 验证从 006 的库升级：迁移 007 把 group_members 的主键
// 从 (token_group_id, upstream_id) 改为 (token_group_id, upstream_id, upstream_model)，
// 已有的成员与权重原样保留，新主键生效，外键与级联删除照旧。
func TestMigration007RebuildsGroupMembers(t *testing.T) {
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
	// 先打开一次让全部迁移跑完，再还原成「升级前」的结构：旧主键只有两列。
	s, err := Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	db := s.DB()
	const rebuildOld = `
CREATE TABLE group_members_old (
  token_group_id INTEGER NOT NULL REFERENCES token_groups(id) ON DELETE CASCADE,
  upstream_id    INTEGER NOT NULL REFERENCES upstreams(id) ON DELETE CASCADE,
  upstream_model TEXT NOT NULL,
  weight         INTEGER NOT NULL DEFAULT 1 CHECK (weight >= 1),
  PRIMARY KEY (token_group_id, upstream_id)
);
INSERT INTO group_members_old (token_group_id, upstream_id, upstream_model, weight)
  SELECT token_group_id, upstream_id, upstream_model, weight FROM group_members;
DROP TABLE group_members;
ALTER TABLE group_members_old RENAME TO group_members;
`
	for _, stmt := range []string{"DELETE FROM schema_migrations WHERE version = '007_group_member_model'", rebuildOld} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("还原到升级前的结构失败（%s）：%v", stmt, err)
		}
	}
	a := mustUpstream(t, s, "A", "m1", "m2")
	b := mustUpstream(t, s, "B", "m1")
	g, err := s.CreateGroup(ctx, GroupInput{ModelName: "g", Members: []model.GroupMember{
		{UpstreamID: a.ID, UpstreamModel: "m1", Weight: 1000},
		{UpstreamID: b.ID, UpstreamModel: "m1", Weight: 500},
	}})
	if err != nil {
		t.Fatal(err)
	}
	// 绑定一个对外 Key：升级不应破坏 token group 与对外 Key 的关系。
	if _, err := s.CreateKey(ctx, KeyInput{Name: "k", GroupIDs: []int64{g.ID}}, "sk-tgw-0123456789abcdef0123456789abcdef01234567"); err != nil {
		t.Fatal(err)
	}
	// 升级前的结构下，同一上游的第二个模型存不进去（旧主键拒绝）。
	if _, err := db.ExecContext(ctx,
		"INSERT INTO group_members (token_group_id, upstream_id, upstream_model, weight) VALUES (?, ?, 'm2', 1)",
		g.ID, a.ID); err == nil {
		t.Fatal("旧主键下同一上游的第二个模型应当被拒绝，否则这个用例没有还原到升级前")
	}
	s.Close()

	// 重新打开：执行迁移 007。
	s2, err := Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatalf("升级后重新打开失败：%v", err)
	}
	t.Cleanup(func() { s2.Close() })

	var applied int
	if err := s2.DB().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM schema_migrations WHERE version = '007_group_member_model'").Scan(&applied); err != nil || applied != 1 {
		t.Errorf("迁移 007 应被登记：applied=%d err=%v", applied, err)
	}
	// 原有成员与权重原样保留。
	got, err := s2.GetGroup(ctx, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Members) != 2 || got.Members[0].Weight != 1000 || got.Members[0].UpstreamModel != "m1" ||
		got.Members[1].UpstreamID != b.ID || got.Members[1].Weight != 500 {
		t.Errorf("升级后原有成员应原样保留：%+v", got.Members)
	}
	// 新主键：同一上游的第二个模型现在可以加入；上游与模型都相同的仍被拒绝。
	in := GroupInput{ModelName: "g", Members: append([]model.GroupMember{}, got.Members...)}
	in.Members = append(in.Members, model.GroupMember{UpstreamID: a.ID, UpstreamModel: "m2", Weight: 1})
	if _, err := s2.UpdateGroup(ctx, g.ID, in); err != nil {
		t.Fatalf("升级后同一上游应可以配第二个模型：%v", err)
	}
	if _, err := s2.DB().ExecContext(ctx,
		"INSERT INTO group_members (token_group_id, upstream_id, upstream_model, weight) VALUES (?, ?, 'm2', 9)",
		g.ID, a.ID); err == nil {
		t.Error("新主键下上游与模型都相同的成员应当被拒绝")
	}
	// 外键与级联删除照旧：删除上游，它的成员一起消失；删除 token group，成员与绑定一起消失。
	if err := s2.DeleteUpstream(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s2.DB().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM group_members WHERE upstream_id = ?", a.ID).Scan(&n); err != nil || n != 0 {
		t.Errorf("删除上游后它的成员应级联删除：n=%d err=%v", n, err)
	}
	var fk int
	if err := s2.DB().QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
		t.Errorf("升级后外键应保持开启：fk=%d err=%v", fk, err)
	}
	if err := s2.DeleteGroup(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"SELECT COUNT(*) FROM group_members WHERE token_group_id = " + strconv.FormatInt(g.ID, 10),
		"SELECT COUNT(*) FROM key_groups WHERE token_group_id = " + strconv.FormatInt(g.ID, 10),
	} {
		if err := s2.DB().QueryRowContext(ctx, q).Scan(&n); err != nil || n != 0 {
			t.Errorf("删除 token group 后应级联删除：%s n=%d err=%v", q, n, err)
		}
	}
	keys, err := s2.ListKeys(ctx)
	if err != nil || len(keys) != 1 {
		t.Errorf("对外 Key 本身不应被删除：len=%d err=%v", len(keys), err)
	}
	// 表结构：新主键由三列组成。
	rows, err := s2.DB().QueryContext(ctx, "SELECT name FROM pragma_table_info('group_members') ORDER BY pk DESC, cid LIMIT 3")
	if err != nil {
		t.Fatal(err)
	}
	var pkCols []string
	for rows.Next() {
		var name string
		rows.Scan(&name)
		pkCols = append(pkCols, name)
	}
	rows.Close()
	if len(pkCols) != 3 {
		t.Errorf("主键应有三列：%v", pkCols)
	}
}
