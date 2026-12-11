package store

import (
	"context"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

// TestMigration003BackfillsLastRequest 验证从 002 的库升级：迁移 003 增加 last_request_*，
// 并把已有的探测记录回填进去，升级后看板不丢信息。
func TestMigration003BackfillsLastRequest(t *testing.T) {
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC))
	// 先打开一次让全部迁移跑完，再模拟「升级前」的数据：删掉 003 的登记与新列。
	s, err := Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	db := s.DB()
	for _, stmt := range []string{
		"DELETE FROM schema_migrations WHERE version = '003_last_request'",
		"ALTER TABLE upstream_runtime DROP COLUMN last_request_at",
		"ALTER TABLE upstream_runtime DROP COLUMN last_request_ok",
		"ALTER TABLE upstream_runtime DROP COLUMN last_request_outcome",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("还原到升级前的结构失败（%s）：%v", stmt, err)
		}
	}
	u := mustUpstream(t, s, "A", "m1")
	probeAt := clock.Now()
	if _, err := db.ExecContext(ctx, `INSERT INTO upstream_runtime
		(upstream_id, pinned_off, auto_state, consecutive_failures, consecutive_ejections, in_recovery,
		 recovery_successes, backoff_streak, needs_manual, last_probe_at, last_probe_ok, last_error_hint)
		VALUES (?, 0, 'serving', 0, 0, 0, 0, 0, 0, ?, 1, '')`, u.ID, probeAt); err != nil {
		t.Fatal(err)
	}
	// 升级前的 last_probe_ok 允许为 0（探测失败），也允许从未探测过。
	u2 := mustUpstream(t, s, "B", "m1")
	if _, err := db.ExecContext(ctx, `INSERT INTO upstream_runtime
		(upstream_id, pinned_off, auto_state, consecutive_failures, consecutive_ejections, in_recovery,
		 recovery_successes, backoff_streak, needs_manual, last_probe_at, last_probe_ok, last_error_hint)
		VALUES (?, 0, 'serving', 0, 0, 0, 0, 0, 0, ?, 0, '')`, u2.ID, probeAt+1); err != nil {
		t.Fatal(err)
	}
	u3 := mustUpstream(t, s, "C", "m1")
	if _, err := db.ExecContext(ctx, `INSERT INTO upstream_runtime
		(upstream_id, pinned_off, auto_state, consecutive_failures, consecutive_ejections, in_recovery,
		 recovery_successes, backoff_streak, needs_manual, last_probe_at, last_probe_ok, last_error_hint)
		VALUES (?, 0, 'serving', 0, 0, 0, 0, 0, 0, NULL, NULL, '')`, u3.ID); err != nil {
		t.Fatal(err)
	}
	s.Close()

	// 重新打开：执行迁移 003，回填旧记录。
	s2, err := Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatalf("升级后重新打开失败：%v", err)
	}
	t.Cleanup(func() { s2.Close() })
	loaded, err := s2.LoadRuntimes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	a := loaded[u.ID]
	if a == nil || a.LastRequestAt == nil || *a.LastRequestAt != probeAt || a.LastRequestOK == nil || !*a.LastRequestOK ||
		a.LastRequestOutcome != model.AttemptSuccess {
		t.Errorf("探测成功的旧记录应回填为 success：%+v", a)
	}
	b := loaded[u2.ID]
	if b == nil || b.LastRequestAt == nil || *b.LastRequestAt != probeAt+1 || b.LastRequestOK == nil || *b.LastRequestOK ||
		b.LastRequestOutcome != model.AttemptFailure {
		t.Errorf("探测失败的旧记录应回填为 failure：%+v", b)
	}
	c := loaded[u3.ID]
	if c == nil || c.LastRequestAt != nil || c.LastRequestOK != nil || c.LastRequestOutcome != "" {
		t.Errorf("从未探测过的上游不应有最近请求结果：%+v", c)
	}
	var applied int
	if err := s2.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations WHERE version = '003_last_request'").Scan(&applied); err != nil || applied != 1 {
		t.Errorf("迁移 003 应被登记：applied=%d err=%v", applied, err)
	}
	// 旧列仍在表里，只是不再读写。
	var cols []string
	rows, err := s2.DB().QueryContext(ctx, "SELECT name FROM pragma_table_info('upstream_runtime') ORDER BY cid")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name string
		rows.Scan(&name)
		cols = append(cols, name)
	}
	rows.Close()
	has := func(n string) bool {
		for _, c := range cols {
			if c == n {
				return true
			}
		}
		return false
	}
	if !has("last_probe_at") || !has("last_request_at") || !has("last_request_outcome") {
		t.Errorf("升级后新旧列都应存在：%v", cols)
	}
}
