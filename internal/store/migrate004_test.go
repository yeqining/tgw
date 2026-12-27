package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

// TestMigration004UpgradesFromV01 验证从 v0.1（迁移到 003 为止）的库升级：迁移 004 新增五张表，
// 并给 calls 加 task_run_id 列与索引；升级后旧数据完整，calls 旧行的 task_run_id 为 NULL（不回填）。
func TestMigration004UpgradesFromV01(t *testing.T) {
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))
	// 先打开一次让全部迁移跑完，再模拟「升级前」的数据：删掉 004 的登记、新表与新列。
	s, err := Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	db := s.DB()
	// v0.4 的 worker_* 表（迁移 011、012）引用 task_runs 与 tasks：还原到 v0.1 之前先删它们，否则
	// 外键开启时 DROP 被引用的父表会触发级联、留下半残的结构（见 006 plan.md 第 5 节的实测）。
	// 012 的两张表排在最前：worker_reservations 引用 task_runs，必须赶在 011 的表之前处理。
	for _, stmt := range []string{
		// 019 的逐项附件授权引用 tasks 与 worker_bindings：赶在 011 的表之前处理。
		"DROP TABLE worker_context_attachments",
		"DROP TABLE worker_actions",
		"DROP TABLE worker_interactions",
		"DROP TABLE worker_reservations",
		"DROP TABLE worker_decisions",
		"DROP TABLE worker_events",
		"DROP TABLE worker_submissions",
		"DROP TABLE worker_runs",
		"DROP TABLE worker_bindings",
		"DROP TABLE worker_tasks",
		"ALTER TABLE task_acceptance DROP COLUMN locks",
		"DELETE FROM schema_migrations WHERE version = '016_worker_decisions'",
		"DELETE FROM schema_migrations WHERE version = '015_worker_debug_checks'",
		"DELETE FROM schema_migrations WHERE version = '014_worker_tools'",
		"DELETE FROM schema_migrations WHERE version = '013_worker_usage'",
		"DELETE FROM schema_migrations WHERE version = '012_worker_budget'",
		"DELETE FROM schema_migrations WHERE version = '011_worker_tables'",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("还原到升级前的结构失败（%s）：%v", stmt, err)
		}
	}
	for _, stmt := range []string{
		"DROP TABLE task_events",
		"DROP TABLE task_runs",
		"DROP TABLE tasks",
		"DROP TABLE agent_tiers",
		"DROP TABLE agent_profiles",
		"DROP INDEX IF EXISTS idx_calls_task_run",
		"ALTER TABLE calls DROP COLUMN task_run_id",
		"DELETE FROM schema_migrations WHERE version = '004_tasks'",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("还原到升级前的结构失败（%s）：%v", stmt, err)
		}
	}
	// v0.1 的旧数据：一个上游、一个 token group、一条对外 Key、一条调用记录
	u := mustUpstream(t, s, "A", "m1")
	g, err := s.CreateGroup(ctx, GroupInput{ModelName: "g", Members: []model.GroupMember{{UpstreamID: u.ID, UpstreamModel: "m1", Weight: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	k, err := s.CreateKey(ctx, KeyInput{Name: "k", GroupIDs: []int64{g.ID}}, crypto.NewPlaintext())
	if err != nil {
		t.Fatal(err)
	}
	// 用 v0.1 的列清单直接写（v0.1 的程序不知道 task_run_id）
	old := &model.Call{RequestID: model.NewRequestID(), StartedAt: clock.Now(), FinishedAt: clock.Now() + 5,
		KeyID: &k.ID, KeyName: "k", TokenGroupID: &g.ID, ModelName: "g", InboundProtocol: model.ProtocolOpenAI,
		Outcome: model.OutcomeSuccess, HTTPStatus: 200}
	if _, err := db.ExecContext(ctx, `INSERT INTO calls
		(request_id, started_at, finished_at, key_id, key_name, token_group_id, model_name,
		 inbound_protocol, converted, switched, outcome, http_status, attempt_count)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, 0, ?, 200, 0)`,
		old.RequestID, old.StartedAt, old.FinishedAt, k.ID, "k", g.ID, "g", model.ProtocolOpenAI, model.OutcomeSuccess); err != nil {
		t.Fatal(err)
	}
	s.Close()

	// 重新打开：执行迁移 004。
	s2, err := Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatalf("升级后重新打开失败：%v", err)
	}
	t.Cleanup(func() { s2.Close() })

	// 旧数据完整
	ups, err := s2.ListUpstreams(ctx)
	if err != nil || len(ups) != 1 || ups[0].Name != "A" {
		t.Errorf("升级后上游应保留：%v %+v", err, ups)
	}
	got, err := s2.GetCall(ctx, old.RequestID)
	if err != nil || got.Outcome != model.OutcomeSuccess || got.TaskRunID != nil {
		t.Errorf("升级后旧调用应保留且 task_run_id 为 NULL：%+v err=%v", got, err)
	}
	keys, err := s2.ListKeys(ctx)
	if err != nil || len(keys) != 1 {
		t.Errorf("升级后对外 Key 应保留：%v %+v", err, keys)
	}
	var applied int
	if err := s2.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations WHERE version = '004_tasks'").Scan(&applied); err != nil || applied != 1 {
		t.Errorf("迁移 004 应被登记：applied=%d err=%v", applied, err)
	}

	// 五张新表都能读写
	now := clock.Now()
	if _, err := s2.DB().ExecContext(ctx, `INSERT INTO agent_profiles
		(kind, name, exe_path, version, enabled, unattended_ack, cmd_template, base_url, created_at, updated_at)
		VALUES ('codex', 'codex', 'C:/npm/codex.cmd', '0.166.0', 0, 0, '', 'http://127.0.0.1:8787', ?, ?)`, now, now); err != nil {
		t.Errorf("agent_profiles 应可写：%v", err)
	}
	if _, err := s2.DB().ExecContext(ctx, `INSERT INTO agent_tiers (agent_id, tier, token_group_id, created_at, updated_at)
		VALUES (1, 'main', ?, ?, ?)`, g.ID, now, now); err != nil {
		t.Errorf("agent_tiers 应可写：%v", err)
	}
	if _, err := s2.DB().ExecContext(ctx, `INSERT INTO agent_tiers (agent_id, tier, token_group_id, created_at, updated_at)
		VALUES (1, 'other', ?, ?, ?)`, g.ID, now, now); err == nil {
		t.Errorf("tier 只能是 main 或 subagent")
	}
	if _, err := s2.DB().ExecContext(ctx, `INSERT INTO tasks
		(title, cwd, priority, user_prompt, full_prompt, spec_no_spec, state, state_since, wait_quota_ms, yield_ms,
		 yield_pause_done, quota_blocked, yield_ms_since_queue, auto_retry_count, manual_retry_count,
		 input_tokens, output_tokens, created_at)
		VALUES ('t', 'D:/code', 'medium', 'p', 'f', 1, 'queued', ?, 0, 0, 0, 0, 0, 0, 0, 0, 0, ?)`, now, now); err != nil {
		t.Errorf("tasks 应可写：%v", err)
	}
	if _, err := s2.DB().ExecContext(ctx, `INSERT INTO tasks (title, cwd, priority, user_prompt, full_prompt, state, state_since,
		wait_quota_ms, yield_ms, yield_pause_done, quota_blocked, yield_ms_since_queue, auto_retry_count, manual_retry_count,
		input_tokens, output_tokens, created_at)
		VALUES ('bad', 'D:/code', 'urgent', 'p', 'f', 'queued', ?, 0, 0, 0, 0, 0, 0, 0, 0, 0, ?)`, now, now); err == nil {
		t.Errorf("priority 应受 CHECK 约束")
	}
	if _, err := s2.DB().ExecContext(ctx, `INSERT INTO task_runs
		(run_id, task_id, seq, is_auto_retry, resumed, started_at, output_tail)
		VALUES ('abc', 1, 1, 0, 0, ?, '')`, now); err != nil {
		t.Errorf("task_runs 应可写：%v", err)
	}
	if _, err := s2.DB().ExecContext(ctx, `UPDATE task_runs SET end_reason = 'crashed' WHERE run_id = 'abc'`); err == nil {
		t.Errorf("end_reason 应受 CHECK 约束")
	}
	if _, err := s2.DB().ExecContext(ctx, `INSERT INTO task_events (task_id, at, from_state, to_state, reason, source)
		VALUES (1, ?, '', 'queued', '受理', 'user')`, now); err != nil {
		t.Errorf("task_events 应可写：%v", err)
	}
	// calls.task_run_id 可写，且按它查询时用得上索引 idx_calls_task_run
	if _, err := s2.DB().ExecContext(ctx, "UPDATE calls SET task_run_id = 'abc' WHERE request_id = ?", old.RequestID); err != nil {
		t.Errorf("task_run_id 应可写：%v", err)
	}
	rows, err := s2.DB().QueryContext(ctx, "EXPLAIN QUERY PLAN SELECT request_id FROM calls WHERE task_run_id = 'abc'")
	if err != nil {
		t.Fatal(err)
	}
	var detail string
	var id, parent, notused int
	var plan []string
	for rows.Next() {
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	rows.Close()
	if len(plan) == 0 || !containsStr(plan, "idx_calls_task_run") {
		t.Errorf("按 task_run_id 查询应走索引，得到 %v", plan)
	}
	cols := tableColumns(t, s2, "calls")
	if !hasCol(cols, "task_run_id") {
		t.Errorf("升级后 calls 应有 task_run_id：%v", cols)
	}
}

func containsStr(list []string, sub string) bool {
	for _, s := range list {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func tableColumns(t *testing.T, s *Store, table string) []string {
	t.Helper()
	rows, err := s.DB().QueryContext(context.Background(), "SELECT name FROM pragma_table_info('"+table+"') ORDER BY cid")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var name string
		rows.Scan(&name)
		cols = append(cols, name)
	}
	return cols
}

func hasCol(cols []string, name string) bool {
	for _, c := range cols {
		if c == name {
			return true
		}
	}
	return false
}
