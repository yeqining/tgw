package store

import (
	"context"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

// 迁移 013 与按轮次的用量、对账用的查询（specs/006-openworker-execution/data-model.md 第 4 节；
// 实施细则在 contracts/execution.md 9.7）。

// TestMigration013WorkerUsage：只差迁移 013 的库升级到 013。升级前 012 的表里已有数据；升级后旧行在新列上
// 取默认值（用量 0、未核实 0、对账数 0、对账结论空串），约束生效。
func TestMigration013WorkerUsage(t *testing.T) {
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC))
	s, err := Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	opened := true
	t.Cleanup(func() {
		if opened {
			s.Close()
		}
	})
	ctx := context.Background()
	db := s.DB()

	// ---- 还原成 012 的结构 ----
	for _, stmt := range []string{
		"DROP TABLE worker_actions",
		"DROP TABLE worker_interactions",
		"ALTER TABLE worker_runs DROP COLUMN usage_reconcile",
		"ALTER TABLE worker_runs DROP COLUMN call_count",
		"ALTER TABLE worker_runs DROP COLUMN reserved_count",
		"ALTER TABLE worker_bindings DROP COLUMN usage_unverified",
		"ALTER TABLE worker_bindings DROP COLUMN output_tokens",
		"ALTER TABLE worker_bindings DROP COLUMN input_tokens",
		"ALTER TABLE worker_bindings DROP COLUMN baseline_at",
		"ALTER TABLE worker_bindings DROP COLUMN baseline",
		"ALTER TABLE worker_bindings DROP COLUMN root_identity",
		"ALTER TABLE worker_bindings DROP COLUMN work_root",
		"ALTER TABLE worker_bindings DROP COLUMN policy_version",
		"ALTER TABLE worker_bindings DROP COLUMN policy_digest",
		"ALTER TABLE worker_bindings DROP COLUMN policy",
		"ALTER TABLE worker_bindings DROP COLUMN debug_checks",
		"ALTER TABLE worker_bindings DROP COLUMN replan_goal",
		"ALTER TABLE worker_tasks DROP COLUMN version",
		"ALTER TABLE task_acceptance DROP COLUMN locks",
		"DELETE FROM schema_migrations WHERE version = '016_worker_decisions'",
		"DELETE FROM schema_migrations WHERE version = '015_worker_debug_checks'",
		"DELETE FROM schema_migrations WHERE version = '014_worker_tools'",
		"DELETE FROM schema_migrations WHERE version = '013_worker_usage'",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("还原到升级前的结构失败（%s）：%v", stmt, err)
		}
	}
	if _, err := db.ExecContext(ctx, `SELECT input_tokens FROM worker_bindings`); err == nil {
		t.Fatal("升级前不应有 input_tokens 列，否则没有还原到升级前")
	}

	// 012 结构下的一行绑定与一代进程（用 SQL 写，012 之后读绑定的 Go 函数会 SELECT 013 的列）。
	task, err := s.CreateTask(ctx, &TaskInput{Cwd: t.TempDir(), UserPrompt: "p", FullPrompt: "full"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.StartRunTx(ctx, nil, task.ID, false, false)
	if err != nil {
		t.Fatal(err)
	}
	now := clock.Now()
	if _, err := db.ExecContext(ctx, `INSERT INTO worker_bindings (task_id, execution_round, session_id, submission_id, created_at, updated_at)
		VALUES (?, 1, 'sess', 'sub', ?, ?)`, task.ID, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO worker_runs (run_id, task_id, execution_round, generation, mode, started_at, settle_state, created_at, updated_at)
		VALUES (?, ?, 1, 1, 'new', ?, 'concluded', ?, ?)`, run.RunID, task.ID, now, now, now); err != nil {
		t.Fatal(err)
	}
	s.Close()
	opened = false

	// ---- 重新打开：触发迁移 013 ----
	s, err = Open(ctx, dir, clock, key)
	if err != nil {
		t.Fatalf("升级到 013 失败：%v", err)
	}
	t.Cleanup(func() { s.Close() })
	db = s.DB()
	var applied int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = '013_worker_usage'`).Scan(&applied); err != nil || applied != 1 {
		t.Fatalf("013 的登记 = %d err=%v，应为 1", applied, err)
	}
	b, err := s.GetWorkerBindingTx(ctx, nil, task.ID, 1)
	if err != nil || b == nil {
		t.Fatalf("读绑定失败：%+v %v", b, err)
	}
	if b.InputTokens != 0 || b.OutputTokens != 0 || b.UsageUnverified != 0 {
		t.Errorf("旧绑定行的用量列应取默认值 0：%+v", b)
	}
	if b.SessionID != "sess" || b.SubmissionID != "sub" {
		t.Errorf("旧绑定行丢了升级前的列：%+v", b)
	}
	wr, err := s.GetWorkerRunTx(ctx, nil, run.RunID)
	if err != nil || wr == nil {
		t.Fatalf("读运行记录失败：%+v %v", wr, err)
	}
	if wr.ReservedCount != 0 || wr.CallCount != 0 || wr.UsageReconcile != "" {
		t.Errorf("旧运行记录的用量对账列应取默认值：%+v", wr)
	}

	// 约束：用量与对账数拒绝负数；对账结论只取空串、ok、defect。
	for _, c := range []struct{ name, stmt string }{
		{"负数 input_tokens", `UPDATE worker_bindings SET input_tokens = -1 WHERE task_id = ?`},
		{"负数 output_tokens", `UPDATE worker_bindings SET output_tokens = -1 WHERE task_id = ?`},
		{"负数 usage_unverified", `UPDATE worker_bindings SET usage_unverified = -1 WHERE task_id = ?`},
	} {
		if _, err := db.ExecContext(ctx, c.stmt, task.ID); err == nil {
			t.Errorf("%s 应被 CHECK 拒绝", c.name)
		}
	}
	for _, c := range []struct{ name, stmt string }{
		{"负数 reserved_count", `UPDATE worker_runs SET reserved_count = -1 WHERE run_id = ?`},
		{"负数 call_count", `UPDATE worker_runs SET call_count = -1 WHERE run_id = ?`},
		{"非法 usage_reconcile", `UPDATE worker_runs SET usage_reconcile = 'bogus' WHERE run_id = ?`},
	} {
		if _, err := db.ExecContext(ctx, c.stmt, run.RunID); err == nil {
			t.Errorf("%s 应被 CHECK 拒绝", c.name)
		}
	}
	// 合法的取值写得进去。
	if _, err := db.ExecContext(ctx, `UPDATE worker_runs SET reserved_count = 3, call_count = 2, usage_reconcile = 'ok' WHERE run_id = ?`, run.RunID); err != nil {
		t.Errorf("合法的对账值应能写入：%v", err)
	}
	if wr, _ = s.GetWorkerRunTx(ctx, nil, run.RunID); wr.ReservedCount != 3 || wr.CallCount != 2 || wr.UsageReconcile != model.UsageReconcileOK {
		t.Errorf("对账值写回不对：%+v", wr)
	}
}

// TestWorkerUsageAccumulates：轮次用量只累计已核实的代；未核实的代不写进累计、只把未核实的代数加一；
// 新轮次（新的绑定行）从零计，旧轮封存。负数被拒。
func TestWorkerUsageAccumulates(t *testing.T) {
	s, _, _ := budgetTestStore(t)
	ctx := context.Background()
	taskID, _ := budgetTask(t, s)

	// 第一轮：两次核实的用量累加。
	if err := s.AddWorkerUsageTx(ctx, nil, taskID, 1, 120, 30, true); err != nil {
		t.Fatal(err)
	}
	if err := s.AddWorkerUsageTx(ctx, nil, taskID, 1, 80, 20, true); err != nil {
		t.Fatal(err)
	}
	b := bindingOf(t, s, taskID, 1)
	if b.InputTokens != 200 || b.OutputTokens != 50 || b.UsageUnverified != 0 {
		t.Errorf("两次核实之后应为 200 / 50、未核实 0：%+v", b)
	}

	// 未核实的一代：给多大的用量数都不累加，未核实的代数加一。
	if err := s.AddWorkerUsageTx(ctx, nil, taskID, 1, 999, 888, false); err != nil {
		t.Fatal(err)
	}
	b = bindingOf(t, s, taskID, 1)
	if b.InputTokens != 200 || b.OutputTokens != 50 || b.UsageUnverified != 1 {
		t.Errorf("未核实的一代不应写进累计（不把未知记为零），只把未核实加一：%+v", b)
	}

	// 负数被拒，且不改动库里的数。
	if err := s.AddWorkerUsageTx(ctx, nil, taskID, 1, -1, 0, true); err == nil {
		t.Error("负的用量应被拒")
	}
	if err := s.AddWorkerUsageTx(ctx, nil, taskID, 1, 0, -1, true); err == nil {
		t.Error("负的输出用量应被拒")
	}
	if b = bindingOf(t, s, taskID, 1); b.InputTokens != 200 || b.OutputTokens != 50 || b.UsageUnverified != 1 {
		t.Errorf("被拒的调用不应改动轮次用量：%+v", b)
	}

	// 第二轮（确认返工后的新绑定行）从零计，旧轮封存。
	if err := s.AddWorkerUsageTx(ctx, nil, taskID, 2, 10, 5, true); err != nil {
		t.Fatal(err)
	}
	if b2 := bindingOf(t, s, taskID, 2); b2.InputTokens != 10 || b2.OutputTokens != 5 || b2.UsageUnverified != 0 {
		t.Errorf("新一轮从零计：%+v", b2)
	}
	if b = bindingOf(t, s, taskID, 1); b.InputTokens != 200 || b.OutputTokens != 50 || b.UsageUnverified != 1 {
		t.Errorf("旧轮的用量应封存不动：%+v", b)
	}
}

// TestCountUnassociatedCalls：只数这个 Key 在时间窗内、不属于任何执行的调用；其他 Key、窗口外、
// 探活、以及已有执行标识的调用都不算。
func TestCountUnassociatedCalls(t *testing.T) {
	s, _, clock := budgetTestStore(t)
	ctx := context.Background()
	keyA, keyB := int64(11), int64(22)
	run := "run-1"
	_ = clock
	mk := func(id string, keyID int64, started int64, runID *string, probe bool) {
		t.Helper()
		c := &model.Call{RequestID: id, StartedAt: started, FinishedAt: started + 1, KeyID: &keyID, ModelName: "m",
			Outcome: model.OutcomeSuccess, TaskRunID: runID, IsProbe: probe}
		if err := s.RecordCall(ctx, c); err != nil {
			t.Fatalf("写调用记录 %s 失败：%v", id, err)
		}
	}
	// 窗口是 [1000, 2000]。
	mk("in-unassoc", keyA, 1500, nil, false)     // 算：窗口内、没有执行标识
	mk("in-associated", keyA, 1500, &run, false) // 不算：有执行标识
	mk("before", keyA, 999, nil, false)          // 不算：窗口外
	mk("after", keyA, 2001, nil, false)          // 不算：窗口外
	mk("edge-start", keyA, 1000, nil, false)     // 算：含端点
	mk("edge-end", keyA, 2000, nil, false)       // 算：含端点
	mk("other-key", keyB, 1500, nil, false)      // 不算：别的 Key
	mk("probe", keyA, 1500, nil, true)           // 不算：探活
	if n, err := s.CountUnassociatedCalls(ctx, keyA, 1000, 2000); err != nil || n != 3 {
		t.Errorf("关联不明的调用应为 3 次，实际 %d err=%v", n, err)
	}
	if n, err := s.CountUnassociatedCalls(ctx, 999, 1000, 2000); err != nil || n != 0 {
		t.Errorf("没有调用的 Key 应为 0，实际 %d err=%v", n, err)
	}
}
