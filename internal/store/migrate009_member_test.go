package store

import (
	"context"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

// TestMigration009SpreadsRuntimeToMembers 验证从 008 的库升级：迁移 009 新增 member_runtime，
// 把升级前按上游记的下架、退避与恢复期分摊到该上游的每一个模型上，升级后原本下架的上游不会突然回到流量里。
// 文件名里带上 member：v0.4 分支已有同编号迁移的 migrate009_test.go，合并时避免同名。
func TestMigration009SpreadsRuntimeToMembers(t *testing.T) {
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC))
	// 先打开一次让全部迁移跑完，再模拟「升级前」的数据：删掉 009 的登记与新表。
	s, err := Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	db := s.DB()
	// 先在升级后的结构里建好上游（它们的模型列表是迁移分摊状态的依据），再还原到升级前。
	t0 := clock.Now()
	names := map[int64]string{}
	for _, u := range []*model.Upstream{
		mustUpstream(t, s, "配额", "m1", "m2"),
		mustUpstream(t, s, "故障", "m1", "m2", "m3"),
		mustUpstream(t, s, "退避", "m1"),
		mustUpstream(t, s, "凭据", "m1"),
		mustUpstream(t, s, "在架", "m1"),
	} {
		names[u.ID] = u.Name
	}
	for _, stmt := range []string{"DROP TABLE member_runtime", "DELETE FROM schema_migrations WHERE version = '009_member_runtime'"} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("还原到升级前的结构失败（%s）：%v", stmt, err)
		}
	}
	// 升级前的 upstream_runtime：状态按上游记（按模型计的旧列都还在）。
	rows := []struct {
		name, values string
		args         []any
	}{
		{"配额", `'ejected', 'quota_exhausted', ?, ?, 0, 1, 0, 0, NULL, 0, 0`, []any{t0, t0 + 60_000}},
		{"故障", `'ejected', 'failure', ?, ?, 3, 2, 0, 0, NULL, 0, 0`, []any{t0, t0 + 60_000}},
		{"退避", `'serving', NULL, NULL, NULL, 1, 0, 1, 2, ?, 3, 0`, []any{t0 + 30_000}},
		{"凭据", `'ejected', 'credential_invalid', ?, NULL, 0, 0, 0, 0, NULL, 0, 1`, []any{t0}},
		{"在架", `'serving', NULL, NULL, NULL, 0, 0, 0, 0, NULL, 0, 0`, nil},
	}
	for _, row := range rows {
		var id int64
		for u, name := range names {
			if name == row.name {
				id = u
			}
		}
		args := append([]any{id}, row.args...)
		if _, err := db.ExecContext(ctx, `INSERT INTO upstream_runtime
			(upstream_id, pinned_off, auto_state, eject_reason, ejected_at, recover_at, consecutive_failures,
			 consecutive_ejections, in_recovery, recovery_successes, backoff_until, backoff_streak, needs_manual, last_error_hint)
			VALUES (?, 0, `+row.values+`, 'hint')`, args...); err != nil {
			t.Fatalf("写入升级前的运行状态（%s）失败：%v", row.name, err)
		}
	}
	s.Close()

	// 重新打开：执行迁移 009。
	s2, err := Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatalf("升级后重新打开失败：%v", err)
	}
	t.Cleanup(func() { s2.Close() })
	ups, err := s2.LoadRuntimes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byName := func(name string) *model.UpstreamRuntime {
		for id, r := range ups {
			if names[id] == name {
				return r
			}
		}
		return nil
	}
	// 因故障、配额耗尽下架的上游：上游级回到在架，状态分摊到了每个模型上。
	for _, name := range []string{"配额", "故障"} {
		if r := byName(name); r == nil || r.AutoState != model.AutoServing || r.EjectReason != "" || r.EjectedAt != nil ||
			r.RecoverAt != nil || r.NeedsManual || r.LastErrorHint != "hint" {
			t.Errorf("「%s」的上游级状态应清空：%+v", name, r)
		}
	}
	// 凭据失效仍是整个上游的下架，原样保留。
	if r := byName("凭据"); r == nil || r.AutoState != model.AutoEjected || r.EjectReason != model.ReasonCredential ||
		!r.NeedsManual || r.EjectedAt == nil || *r.EjectedAt != t0 {
		t.Errorf("凭据失效的上游级状态应保持不变：%+v", r)
	}
	if r := byName("在架"); r == nil || r.AutoState != model.AutoServing {
		t.Errorf("在架的上游不应被改动：%+v", r)
	}

	members, err := s2.LoadMemberRuntimes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*model.MemberRuntime{}
	for _, mc := range members {
		got[mc.Model+"@"+names[mc.UpstreamID]] = mc
	}
	if len(members) != 2+3+1 {
		t.Fatalf("成员行数不对（配额 2、故障 3、退避 1）：%+v", members)
	}
	if q := got["m2@配额"]; q == nil || q.AutoState != model.AutoEjected || q.EjectReason != model.ReasonQuota ||
		q.EjectedAt == nil || *q.EjectedAt != t0 || q.RecoverAt == nil || *q.RecoverAt != t0+60_000 ||
		q.ConsecutiveEjections != 1 || q.NeedsManual || q.LastErrorHint != "hint" {
		t.Errorf("配额耗尽应分摊到每个模型：%+v", q)
	}
	if f := got["m3@故障"]; f == nil || f.AutoState != model.AutoEjected || f.EjectReason != model.ReasonFailure ||
		f.ConsecutiveFailures != 3 || f.ConsecutiveEjections != 2 || f.RecoverAt == nil || *f.RecoverAt != t0+60_000 {
		t.Errorf("故障下架应分摊到每个模型：%+v", f)
	}
	if b := got["m1@退避"]; b == nil || b.AutoState != model.AutoServing || b.EjectReason != "" || b.EjectedAt != nil ||
		b.BackoffUntil == nil || *b.BackoffUntil != t0+30_000 || b.BackoffStreak != 3 || b.ConsecutiveFailures != 1 ||
		!b.InRecovery || b.RecoverySuccesses != 2 {
		t.Errorf("限流退避、连续失败与恢复期应复制到每个模型：%+v", b)
	}
	var applied int
	if err := s2.DB().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM schema_migrations WHERE version = '009_member_runtime'").Scan(&applied); err != nil || applied != 1 {
		t.Errorf("迁移 009 应被登记：applied=%d err=%v", applied, err)
	}
	// 上游级表里按模型计的旧列被清空，旧列本身还在（只为回溯）。
	var stale, cols int
	if err := s2.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM upstream_runtime
		WHERE consecutive_failures != 0 OR consecutive_ejections != 0 OR in_recovery != 0 OR backoff_until IS NOT NULL`).Scan(&stale); err != nil || stale != 0 {
		t.Errorf("上游级的按模型列应清空：stale=%d err=%v", stale, err)
	}
	if err := s2.DB().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM pragma_table_info('upstream_runtime') WHERE name IN ('consecutive_failures', 'backoff_until')").Scan(&cols); err != nil || cols != 2 {
		t.Errorf("旧列应留在表里：cols=%d err=%v", cols, err)
	}
}
