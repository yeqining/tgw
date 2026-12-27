package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

// 迁移 012 与预算存储的逐项断言（specs/006-openworker-execution/data-model.md 第 4 节；
// 实施细则在 contracts/execution.md 第 9 节）。两种计数在这里分开验证：预算是预扣记录与已用量（次数），
// token 用量在网关调用记录里，不由这些函数碰。

func budgetTestStore(t *testing.T) (*Store, *sql.DB, model.Clock) {
	t.Helper()
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC))
	s, err := Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() }) // 中途 Fatal 也要关库：Windows 下库文件被占着，临时目录删不掉
	return s, s.DB(), clock
}

// budgetTask 建一个任务并登记第一代受管进程，返回任务、轮次与运行编号。
func budgetTask(t *testing.T, s *Store) (taskID int64, runID string) {
	t.Helper()
	ctx := context.Background()
	task, err := s.CreateTask(ctx, &TaskInput{Cwd: t.TempDir(), UserPrompt: "p", FullPrompt: "full"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.StartRunTx(ctx, nil, task.ID, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartWorkerRunTx(ctx, nil, task.ID, model.WorkerModeNew); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateWorkerRunTx(ctx, nil, &model.WorkerRun{RunID: run.RunID, TaskID: task.ID, ExecutionRound: 1, Generation: 1, Mode: model.WorkerModeNew}); err != nil {
		t.Fatal(err)
	}
	return task.ID, run.RunID
}

func modelReserve(taskID int64, runID, op string) ReserveInput {
	return ReserveInput{TaskID: taskID, ExecutionRound: 1, Kind: model.ReserveModel, OperationID: op, RunID: runID,
		Fingerprint: "fp-" + op, CostModel: 1}
}

func bindingOf(t *testing.T, s *Store, taskID int64, round int) *model.WorkerBinding {
	t.Helper()
	b, err := s.GetWorkerBindingTx(context.Background(), nil, taskID, round)
	if err != nil || b == nil {
		t.Fatalf("读绑定失败：%+v %v", b, err)
	}
	return b
}

// TestMigration012WorkerBudget：只差迁移 012 的库升级到 012。升级前 011 的五张表里已有数据；
// 升级后它们的行数、主键与引用不变，旧行在新列上取默认值；两张新表与各列的约束生效。
//
// 做法与迁移 010 的测试相同（store.TestMigration010WidensAgentKind）：先让全部迁移跑完，再把库还原成
// 「升级前」的结构并灌入数据，关闭后重新打开触发迁移 012。
func TestMigration012WorkerBudget(t *testing.T) {
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC))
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

	// ---- 还原成升级前的结构 ----
	for _, stmt := range []string{
		"DROP TABLE worker_actions",
		"DROP TABLE worker_interactions",
		"DROP TABLE worker_reservations",
		"DROP TABLE worker_decisions",
		"ALTER TABLE worker_runs DROP COLUMN usage_reconcile",
		"ALTER TABLE worker_runs DROP COLUMN call_count",
		"ALTER TABLE worker_runs DROP COLUMN reserved_count",
		"ALTER TABLE worker_runs DROP COLUMN active_ms",
		"ALTER TABLE worker_bindings DROP COLUMN usage_unverified",
		"ALTER TABLE worker_bindings DROP COLUMN output_tokens",
		"ALTER TABLE worker_bindings DROP COLUMN input_tokens",
		"ALTER TABLE worker_bindings DROP COLUMN attempt",
		"ALTER TABLE worker_bindings DROP COLUMN active_ms",
		"ALTER TABLE worker_bindings DROP COLUMN budget_version",
		"ALTER TABLE worker_bindings DROP COLUMN used_debug",
		"ALTER TABLE worker_bindings DROP COLUMN used_tool",
		"ALTER TABLE worker_bindings DROP COLUMN used_model",
		"ALTER TABLE worker_bindings DROP COLUMN budget_debug",
		"ALTER TABLE worker_bindings DROP COLUMN budget_tool",
		"ALTER TABLE worker_bindings DROP COLUMN budget_model",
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
		"DELETE FROM schema_migrations WHERE version = '012_worker_budget'",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("还原到升级前的结构失败（%s）：%v", stmt, err)
		}
	}
	// 前置：升级前的结构下这些列与表不存在，否则这个用例没有还原到升级前。
	if _, err := db.ExecContext(ctx, `SELECT budget_model FROM worker_bindings`); err == nil {
		t.Fatal("升级前不应有 budget_model 列，否则没有还原到升级前")
	}

	// ---- 升级前的数据：两个任务，各一轮绑定、一代进程；事件与提交号 ----
	// 每张表一行：「表名 = 行数」，再按主键顺序列出每行的关键列。
	snapshot := func() []string {
		t.Helper()
		var out []string
		for _, q := range []struct{ name, sql string }{
			{"worker_tasks", `SELECT task_id || ':' || execution_round || ':' || next_generation || ':' || last_seq FROM worker_tasks ORDER BY task_id`},
			{"worker_bindings", `SELECT task_id || ':' || execution_round || ':' || session_id || ':' || submission_id || ':' || has_session || ':' || base_url FROM worker_bindings ORDER BY task_id, execution_round`},
			{"worker_runs", `SELECT run_id || ':' || task_id || ':' || execution_round || ':' || generation || ':' || attempt || ':' || settle_state FROM worker_runs ORDER BY run_id`},
			{"worker_submissions", `SELECT scope_id || '/' || session_id || '/' || submission_id || ':' || state FROM worker_submissions ORDER BY scope_id, session_id, submission_id`},
			{"worker_events", `SELECT task_id || ':' || seq || ':' || kind || ':' || summary FROM worker_events ORDER BY task_id, seq`},
		} {
			rows, err := db.QueryContext(ctx, q.sql)
			if err != nil {
				t.Fatalf("读升级前的快照失败（%s）：%v", q.name, err)
			}
			n := 0
			for rows.Next() {
				var val string
				if err := rows.Scan(&val); err != nil {
					t.Fatal(err)
				}
				out = append(out, q.name+" "+val)
				n++
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			rows.Close()
			out = append(out, q.name+" count="+strconv.Itoa(n))
		}
		return out
	}
	type legacy struct {
		taskID int64
		runID  string
	}
	var old []legacy
	for i := 0; i < 2; i++ {
		task, err := s.CreateTask(ctx, &TaskInput{Cwd: t.TempDir(), UserPrompt: "p", FullPrompt: "full"})
		if err != nil {
			t.Fatal(err)
		}
		run, err := s.StartRunTx(ctx, nil, task.ID, false, false)
		if err != nil {
			t.Fatal(err)
		}
		// 结构已经是 011 的：读绑定的 Go 函数是 012 之后的（它 SELECT 新列），这里用不了。
		// 绑定行用 SQL 建；其余几张表不涉及新列，照常用 store 的函数。
		now := clock.Now()
		if _, err := db.ExecContext(ctx, `INSERT INTO worker_tasks (task_id, execution_round, next_generation, last_seq, min_after, pending, created_at, updated_at)
			VALUES (?, 1, 2, 0, 0, 0, ?, ?)`, task.ID, now, now); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO worker_bindings (task_id, execution_round, session_id, submission_id, has_session, base_url, created_at, updated_at)
			VALUES (?, 1, ?, ?, 1, 'http://127.0.0.1:1/v1', ?, ?)`, task.ID, "sess-"+strconv.FormatInt(task.ID, 10), "sub-"+strconv.FormatInt(task.ID, 10), now, now); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO worker_runs (run_id, task_id, execution_round, generation, attempt, mode, started_at, settle_state, created_at, updated_at)
			VALUES (?, ?, 1, 1, 1, 'new', ?, 'pending', ?, ?)`, run.RunID, task.ID, now, now, now); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertWorkerSubmissionTx(ctx, nil, &model.WorkerSubmission{ScopeID: "sc", SessionID: "sess-" + strconv.FormatInt(task.ID, 10),
			SubmissionID: "sub-" + strconv.FormatInt(task.ID, 10), TaskID: task.ID, ExecutionRound: 1, State: model.SubmissionSubmitted}); err != nil {
			t.Fatal(err)
		}
		// 016 给 worker_tasks 加了 version 列：追加事件的 Go 函数要读 worker_tasks，在这里也用不了，事件用 SQL 写。
		if _, err := db.ExecContext(ctx, `INSERT INTO worker_events (task_id, seq, execution_round, run_id, at, kind, summary, refs, source_cursor)
			VALUES (?, 1, 1, NULL, ?, ?, '新会话已建立', '', NULL)`, task.ID, now, model.WorkerEventSession); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE worker_tasks SET last_seq = 1 WHERE task_id = ?`, task.ID); err != nil {
			t.Fatal(err)
		}
		old = append(old, legacy{taskID: task.ID, runID: run.RunID})
	}
	before := snapshot()
	// 五张表各「每行一条 + 一条计数」：两个任务 → 5 张表各 2 行，加 5 条计数，共 15 条。
	if len(before) != 15 {
		t.Fatalf("升级前的快照条目 %d，太少：%v", len(before), before)
	}
	s.Close()
	opened = false

	// ---- 重新打开：触发迁移 012 ----
	s, err = Open(ctx, dir, clock, key)
	if err != nil {
		t.Fatalf("升级到 012 失败：%v", err)
	}
	t.Cleanup(func() { s.Close() })
	db = s.DB()

	// 1. 011 的五张表：行数、主键与引用不变。
	var applied int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = '012_worker_budget'`).Scan(&applied); err != nil || applied != 1 {
		t.Fatalf("012 的登记 = %d err=%v，应为 1", applied, err)
	}
	after := snapshot()
	if len(after) != len(before) {
		t.Fatalf("升级前后快照行数不同：%d → %d\n升级前 %v\n升级后 %v", len(before), len(after), before, after)
	}
	for i := range before {
		if before[i] != after[i] {
			t.Errorf("第 %d 行变了：\n  前 %s\n  后 %s", i, before[i], after[i])
		}
	}
	// 旧行在新列上取默认值：预算 0、已用量 0、预算版本 0、active_ms 0、尝试编号 1。
	for _, o := range old {
		b := bindingOf(t, s, o.taskID, 1)
		want := model.WorkerBinding{BudgetModel: 0, BudgetTool: 0, BudgetDebug: 0, UsedModel: 0, UsedTool: 0, UsedDebug: 0, BudgetVersion: 0, ActiveMs: 0, Attempt: 1}
		got := *b
		if got.BudgetModel != want.BudgetModel || got.BudgetTool != want.BudgetTool || got.BudgetDebug != want.BudgetDebug ||
			got.UsedModel != want.UsedModel || got.UsedTool != want.UsedTool || got.UsedDebug != want.UsedDebug ||
			got.BudgetVersion != want.BudgetVersion || got.ActiveMs != want.ActiveMs || got.Attempt != want.Attempt {
			t.Errorf("任务 %d 的旧绑定行在新列上应为默认值 %+v，实际 %+v", o.taskID, want, got)
		}
		// 升级前的会话引用、提交号、地址都还在（它们是续接要用的，FR-512）。
		if b.SessionID == "" || b.SubmissionID == "" || !b.HasSession || b.BaseURL == "" {
			t.Errorf("任务 %d 的绑定丢了升级前的列：%+v", o.taskID, b)
		}
		wr, err := s.GetWorkerRunTx(ctx, nil, o.runID)
		if err != nil || wr == nil || wr.ActiveMs != 0 || wr.Attempt != 1 {
			t.Errorf("任务 %d 的旧运行记录应为 active_ms=0 attempt=1：%+v err=%v", o.taskID, wr, err)
		}
	}

	// 2. worker_reservations 的主键：同一业务键的第二条插入被拒绝。
	taskID, runID := old[0].taskID, old[0].runID
	if _, err := db.ExecContext(ctx, `INSERT INTO worker_reservations (task_id, execution_round, kind, operation_id, run_id, fingerprint, budget_version, created_at)
		VALUES (?, 1, 'model', 'attempt-1', ?, 'fp', 0, 1)`, taskID, runID); err != nil {
		t.Fatalf("首条预扣记录应能写入：%v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO worker_reservations (task_id, execution_round, kind, operation_id, run_id, fingerprint, budget_version, created_at)
		VALUES (?, 1, 'model', 'attempt-1', ?, 'fp', 0, 1)`, taskID, runID); err == nil {
		t.Fatal("同一业务键的第二条预扣记录应被主键拒绝")
	}
	// 种类与操作号不同的另一条可以写入（键是四元组）。
	if _, err := db.ExecContext(ctx, `INSERT INTO worker_reservations (task_id, execution_round, kind, operation_id, run_id, fingerprint, budget_version, created_at)
		VALUES (?, 1, 'tool', 'attempt-1', ?, 'fp', 0, 1)`, taskID, runID); err != nil {
		t.Errorf("种类不同应是另一条预扣记录：%v", err)
	}
	// 3. run_id 引用 task_runs，task_id 引用 tasks。
	if _, err := db.ExecContext(ctx, `INSERT INTO worker_reservations (task_id, execution_round, kind, operation_id, run_id, fingerprint, budget_version, created_at)
		VALUES (?, 1, 'model', 'attempt-x', 'no-such-run', 'fp', 0, 1)`, taskID); err == nil {
		t.Error("run_id 不存在的预扣记录应被外键拒绝")
	}
	// 4. 三项扣减、已用量、总额拒绝负数；kind 与 allowed 受 CHECK 约束。
	//    kind 与 allowed 的取值受 CHECK 约束；绑定的总额、已用量、活动毫秒、尝试编号与运行的活动毫秒拒绝负数
	//    （尝试编号还要 >= 1）。每条语句都必须失败。
	const insRes = `INSERT INTO worker_reservations (task_id, execution_round, kind, operation_id, run_id, fingerprint, %s, budget_version, created_at)
		VALUES (?, 1, '%s', 'neg-%d', ?, 'fp', %s, 0, 1)`
	for i, c := range []struct{ column, kind, value string }{
		{"cost_model", "model", "-1"}, {"cost_tool", "model", "-1"}, {"cost_debug", "model", "-1"},
	} {
		stmt := fmt.Sprintf(insRes, c.column, c.kind, i, c.value)
		if _, err := db.ExecContext(ctx, stmt, taskID, runID); err == nil {
			t.Errorf("负数的 %s 应被 CHECK 拒绝：%s", c.column, stmt)
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO worker_reservations (task_id, execution_round, kind, operation_id, run_id, fingerprint, budget_version, created_at)
		VALUES (?, 1, 'bogus', 'neg-kind', ?, 'fp', 0, 1)`, taskID, runID); err == nil {
		t.Error("kind 的非法取值应被 CHECK 拒绝")
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO worker_reservations (task_id, execution_round, kind, operation_id, run_id, fingerprint, allowed, budget_version, created_at)
		VALUES (?, 1, 'model', 'neg-allowed', ?, 'fp', 2, 0, 1)`, taskID, runID); err == nil {
		t.Error("allowed = 2 应被 CHECK 拒绝")
	}
	for _, stmt := range []string{
		`UPDATE worker_bindings SET budget_model = -1 WHERE task_id = ?`,
		`UPDATE worker_bindings SET budget_tool = -1 WHERE task_id = ?`,
		`UPDATE worker_bindings SET budget_debug = -1 WHERE task_id = ?`,
		`UPDATE worker_bindings SET used_model = -1 WHERE task_id = ?`,
		`UPDATE worker_bindings SET used_tool = -1 WHERE task_id = ?`,
		`UPDATE worker_bindings SET used_debug = -1 WHERE task_id = ?`,
		`UPDATE worker_bindings SET active_ms = -1 WHERE task_id = ?`,
		`UPDATE worker_bindings SET attempt = 0 WHERE task_id = ?`,
	} {
		if _, err := db.ExecContext(ctx, stmt, taskID); err == nil {
			t.Errorf("应被 CHECK 拒绝：%s", stmt)
		}
	}
	if _, err := db.ExecContext(ctx, `UPDATE worker_runs SET active_ms = -1 WHERE run_id = ?`, runID); err == nil {
		t.Error("worker_runs.active_ms = -1 应被 CHECK 拒绝")
	}

	// 5. worker_decisions 的主键：同一请求号跨轮次也只允许一行。
	if _, err := db.ExecContext(ctx, `INSERT INTO worker_decisions (task_id, request_id, action, request_hash, execution_round, version, status, created_at)
		VALUES (?, 'req-1', 'extend_budget', 'h1', 1, 1, 'applied', 1)`, taskID); err != nil {
		t.Fatalf("首条决定应能写入：%v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO worker_decisions (task_id, request_id, action, request_hash, execution_round, version, status, created_at)
		VALUES (?, 'req-1', 'extend_budget', 'h1', 2, 2, 'applied', 1)`, taskID); err == nil {
		t.Error("同一请求号换了轮次也只应有一行（跨轮次唯一）")
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO worker_decisions (task_id, request_id, action, request_hash, execution_round, version, status, created_at)
		VALUES (?, 'req-2', 'extend_budget', 'h2', 1, 1, 'weird', 1)`, taskID); err == nil {
		t.Error("status 的非法取值应被 CHECK 拒绝")
	}
	// 另一个任务可以用同一个请求号（判重域是每个任务自己的）。
	if _, err := db.ExecContext(ctx, `INSERT INTO worker_decisions (task_id, request_id, action, request_hash, execution_round, version, status, created_at)
		VALUES (?, 'req-1', 'extend_budget', 'h1', 1, 1, 'applied', 1)`, old[1].taskID); err != nil {
		t.Errorf("另一个任务应能使用同一个请求号：%v", err)
	}

	// 6. 删除任务时两张新表级联删除（连同 011 的五张表）。
	if _, err := db.ExecContext(ctx, `DELETE FROM tasks WHERE id = ?`, taskID); err != nil {
		t.Fatalf("删除任务失败（外键阻塞？）：%v", err)
	}
	for _, tbl := range []string{"worker_tasks", "worker_bindings", "worker_runs", "worker_submissions", "worker_events", "worker_reservations", "worker_decisions"} {
		// 七张表的主键首列都是 task_id。
		if n := countRows(t, db, `SELECT COUNT(*) FROM `+tbl+` WHERE task_id = ?`, taskID); n != 0 {
			t.Errorf("删除任务后 %s 里它的行还有 %d，应为 0（级联删除）", tbl, n)
		}
	}
	var kept int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM worker_decisions WHERE task_id = ?`, old[1].taskID).Scan(&kept); err != nil || kept != 1 {
		t.Errorf("另一个任务的决定应保留：%d err=%v", kept, err)
	}

	// 7. 外键开关与完整性。
	var fkOn int
	if err := db.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fkOn); err != nil || fkOn != 1 {
		t.Fatalf("foreign_keys=%d err=%v，应为 1", fkOn, err)
	}
	if rows, err := db.QueryContext(ctx, `PRAGMA foreign_key_check`); err != nil {
		t.Fatal(err)
	} else if rows.Next() {
		t.Error("foreign_key_check 应为空")
		rows.Close()
	}
}

// TestWorkerBudgetAllocateAndReserve：分配第一份预算，然后逐次预扣；余额用完时拒绝且不扣、不写记录。
func TestWorkerBudgetAllocateAndReserve(t *testing.T) {
	s, db, _ := budgetTestStore(t)
	ctx := context.Background()
	taskID, runID := budgetTask(t, s)

	// 还没有分配预算：任何预扣都不许可，也不写预扣记录。
	r, err := s.ReserveWorkerBudgetTx(ctx, nil, modelReserve(taskID, runID, "attempt-0"))
	if err != nil || r == nil || r.Allowed || r.Reason == "" {
		t.Fatalf("未分配预算时不应许可：%+v err=%v", r, err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM worker_reservations`); n != 0 {
		t.Errorf("被拒的预扣不应写预扣记录，实际 %d 行", n)
	}

	// 分配第一份：32 / 64 / 3，版本 0。重复分配不叠加（幂等）。
	b, err := s.AllocateWorkerBudgetTx(ctx, nil, taskID, 1, DefaultBudgetShare)
	if err != nil || b.BudgetModel != 32 || b.BudgetTool != 64 || b.BudgetDebug != 3 || b.BudgetVersion != 0 {
		t.Fatalf("分配第一份预算：%+v err=%v", b, err)
	}
	if b2, err := s.AllocateWorkerBudgetTx(ctx, nil, taskID, 1, DefaultBudgetShare); err != nil || b2.BudgetModel != 32 {
		t.Errorf("重复分配不应叠加：%+v err=%v", b2, err)
	}

	// 前面的拒绝留了一条事件，但没有预扣记录：同一个操作号现在带着足够的预算再来，走首次预扣的路径。
	r, err = s.ReserveWorkerBudgetTx(ctx, nil, modelReserve(taskID, runID, "attempt-0"))
	if err != nil || r == nil || !r.Allowed || r.Replayed {
		t.Fatalf("分配预算后应许可：%+v err=%v", r, err)
	}

	// 模型请求的向量是 (1,0,0)：用满 32 次。
	for i := 1; i < 32; i++ {
		r, err = s.ReserveWorkerBudgetTx(ctx, nil, modelReserve(taskID, runID, "attempt-"+strconv.Itoa(i)))
		if err != nil || r == nil || !r.Allowed {
			t.Fatalf("第 %d 次模型预扣应许可：%+v err=%v", i+1, r, err)
		}
	}
	b = bindingOf(t, s, taskID, 1)
	if b.UsedModel != 32 || b.UsedTool != 0 || b.UsedDebug != 0 {
		t.Fatalf("用满之后已用量应为 32/0/0：%+v", b)
	}
	if left := b.BudgetLeft(); left != (model.BudgetVec{Model: 0, Tool: 64, Debug: 3}) {
		t.Errorf("用满之后只有模型预算是 0，工具与调试不动（三种计数分开）： %+v", left)
	}

	// 第 33 次模型请求：拒绝，Reason 说明是模型预算；不扣、不写预扣记录。
	r, err = s.ReserveWorkerBudgetTx(ctx, nil, modelReserve(taskID, runID, "attempt-33"))
	if err != nil || r == nil || r.Allowed || r.Reason != "model budget exhausted" || r.Replayed {
		t.Fatalf("第 33 次应被拒并说明是模型预算：%+v err=%v", r, err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM worker_reservations WHERE task_id = ?`, taskID); n != 32 {
		t.Errorf("被拒不写预扣记录，应有 32 行，实际 %d", n)
	}
	if b = bindingOf(t, s, taskID, 1); b.UsedModel != 32 {
		t.Errorf("被拒不扣，已用量应仍是 32：%+v", b)
	}
	// 工具与调试的预算不受影响（三种计数分开）。
	tr, err := s.ReserveWorkerBudgetTx(ctx, nil, ReserveInput{TaskID: taskID, ExecutionRound: 1, Kind: model.ReserveTool,
		OperationID: "tool-1", RunID: runID, Fingerprint: "fp-tool-1", CostTool: 1})
	if err != nil || tr == nil || !tr.Allowed {
		t.Fatalf("工具预扣应许可：%+v err=%v", tr, err)
	}
	dr, err := s.ReserveWorkerBudgetTx(ctx, nil, ReserveInput{TaskID: taskID, ExecutionRound: 1, Kind: model.ReserveDebug,
		OperationID: "check-1", RunID: runID, Fingerprint: "fp-check-1", CostTool: 1, CostDebug: 1})
	if err != nil || dr == nil || !dr.Allowed {
		t.Fatalf("调试预扣应许可：%+v err=%v", dr, err)
	}
	if b = bindingOf(t, s, taskID, 1); b.UsedTool != 2 || b.UsedDebug != 1 {
		t.Errorf("工具 (0,1,0) 与调试 (0,1,1) 之后的已用量应为 32/2/1：%+v", b)
	}

	// 调试预算只有 3 份：再用 2 次之后第 4 次被拒，说明是调试预算。
	for i := 2; i <= 3; i++ {
		if dr, err = s.ReserveWorkerBudgetTx(ctx, nil, ReserveInput{TaskID: taskID, ExecutionRound: 1, Kind: model.ReserveDebug,
			OperationID: "check-" + strconv.Itoa(i), RunID: runID, Fingerprint: "fp-check-" + strconv.Itoa(i), CostTool: 1, CostDebug: 1}); err != nil || dr == nil || !dr.Allowed {
			t.Fatalf("第 %d 次调试预扣应许可：%+v err=%v", i, dr, err)
		}
	}
	if dr, err = s.ReserveWorkerBudgetTx(ctx, nil, ReserveInput{TaskID: taskID, ExecutionRound: 1, Kind: model.ReserveDebug,
		OperationID: "check-4", RunID: runID, Fingerprint: "fp-check-4", CostTool: 1, CostDebug: 1}); err != nil || dr == nil || dr.Allowed || dr.Reason != "debug budget exhausted" {
		t.Errorf("第 4 次调试预扣应被拒并说明是调试预算：%+v err=%v", dr, err)
	}
}

// TestWorkerBudgetReserveReplay：重放同一条预扣请求读回原来的允许，不重新扣减；指纹或运行不同是冲突。
func TestWorkerBudgetReserveReplay(t *testing.T) {
	s, _, _ := budgetTestStore(t)
	ctx := context.Background()
	taskID, runID := budgetTask(t, s)
	if _, err := s.AllocateWorkerBudgetTx(ctx, nil, taskID, 1, DefaultBudgetShare); err != nil {
		t.Fatal(err)
	}
	in := modelReserve(taskID, runID, "attempt-a")
	if r, err := s.ReserveWorkerBudgetTx(ctx, nil, in); err != nil || r == nil || !r.Allowed || r.Replayed {
		t.Fatalf("首次预扣：%+v err=%v", r, err)
	}
	// 重放：同操作号、同指纹、同运行 → 允许、Replayed、不扣。读回的余额与首次预扣之后相同：
	// 调度器用它回 model.permit.remaining，重放时宿主看到的余额不能变。
	for i := 0; i < 3; i++ {
		r, err := s.ReserveWorkerBudgetTx(ctx, nil, in)
		if err != nil || r == nil || !r.Allowed || !r.Replayed {
			t.Fatalf("第 %d 次重放应为允许且标记重放：%+v err=%v", i+1, r, err)
		}
		if r.Binding == nil {
			t.Fatalf("第 %d 次重放的结果应带绑定：%+v", i+1, r)
		}
		if left := r.Binding.BudgetLeft(); left != (model.BudgetVec{Model: 31, Tool: 64, Debug: 3}) {
			t.Errorf("第 %d 次重放读回的余额应为 31/64/3（一次预扣之后），实际 %v：已用量 %d/%d/%d",
				i+1, left, r.Binding.UsedModel, r.Binding.UsedTool, r.Binding.UsedDebug)
		}
	}
	if b := bindingOf(t, s, taskID, 1); b.UsedModel != 1 {
		t.Errorf("重放不应重新扣减，已用量应为 1：%+v", b)
	}
	if n := countRows(t, s.DB(), `SELECT COUNT(*) FROM worker_reservations WHERE task_id = ?`, taskID); n != 1 {
		t.Errorf("重放不应新建记录，应有 1 行，实际 %d", n)
	}
	// 同操作号、不同指纹 → 冲突（ErrBudgetVersion），不是重放，也不扣。
	other := in
	other.Fingerprint = "fp-other"
	if _, err := s.ReserveWorkerBudgetTx(ctx, nil, other); !errors.Is(err, ErrBudgetVersion) {
		t.Errorf("同操作号不同指纹应报 ErrBudgetVersion：%v", err)
	}
	// 同操作号、不同运行 → 冲突。
	other = in
	other.RunID = "another-run"
	if _, err := s.ReserveWorkerBudgetTx(ctx, nil, other); !errors.Is(err, ErrBudgetVersion) {
		t.Errorf("同操作号不同运行应报 ErrBudgetVersion：%v", err)
	}
	// 零向量与负数在入口被拒。
	zero := modelReserve(taskID, runID, "attempt-zero")
	zero.CostModel = 0
	if _, err := s.ReserveWorkerBudgetTx(ctx, nil, zero); err == nil {
		t.Error("零向量的预扣应在入口被拒")
	}
	neg := modelReserve(taskID, runID, "attempt-neg")
	neg.CostModel = -1
	if _, err := s.ReserveWorkerBudgetTx(ctx, nil, neg); err == nil {
		t.Error("负数的预扣应在入口被拒")
	}
	// 重放读回的记录是原样。
	got, err := s.GetWorkerReservationTx(ctx, nil, taskID, 1, model.ReserveModel, "attempt-a")
	if err != nil || got == nil || got.RunID != runID || got.Fingerprint != "fp-attempt-a" || got.CostModel != 1 || got.BudgetVersion != 0 || !got.Allowed {
		t.Errorf("预扣记录：%+v err=%v", got, err)
	}
	// 一次运行里的预扣记录可以列出来（对账用）。
	list, err := s.ListWorkerReservationsTx(ctx, nil, runID)
	if err != nil || len(list) != 1 || list[0].OperationID != "attempt-a" {
		t.Errorf("按运行列出预扣记录：%+v err=%v", list, err)
	}
}

// TestWorkerBudgetExtend：追加预算只接受当前版本；同请求号同请求返回原结果，异参或过期是冲突；已用量不变。
func TestWorkerBudgetExtend(t *testing.T) {
	s, _, _ := budgetTestStore(t)
	ctx := context.Background()
	taskID, runID := budgetTask(t, s)
	if _, err := s.AllocateWorkerBudgetTx(ctx, nil, taskID, 1, DefaultBudgetShare); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 32; i++ {
		if r, err := s.ReserveWorkerBudgetTx(ctx, nil, modelReserve(taskID, runID, "attempt-"+strconv.Itoa(i))); err != nil || r == nil || !r.Allowed {
			t.Fatalf("用满模型预算的第 %d 次：%+v err=%v", i, r, err)
		}
	}

	// 还没有分配预算的轮次无从追加。
	if _, err := s.ExtendWorkerBudgetTx(ctx, nil, taskID, 7, "req-x", "h", 0, DefaultBudgetShare); !errors.Is(err, ErrBudgetVersion) {
		t.Errorf("没有预算的轮次追加应报 ErrBudgetVersion：%v", err)
	}
	// 版本不对（声明 1，当前 0）→ 冲突，不写决定、不加预算。
	if _, err := s.ExtendWorkerBudgetTx(ctx, nil, taskID, 1, "req-stale", "h-stale", 1, DefaultBudgetShare); !errors.Is(err, ErrBudgetVersion) {
		t.Errorf("版本过期应报 ErrBudgetVersion：%v", err)
	}
	if b := bindingOf(t, s, taskID, 1); b.BudgetModel != 32 || b.BudgetVersion != 0 {
		t.Errorf("过期的追加不应改动预算：%+v", b)
	}
	if n := countRows(t, s.DB(), `SELECT COUNT(*) FROM worker_decisions WHERE task_id = ?`, taskID); n != 0 {
		t.Errorf("过期的追加不应写决定，实际 %d 行", n)
	}

	// 首次追加：三项总额各加一份，版本 1，已用量不变（仍是 32/0/0）。
	r, err := s.ExtendWorkerBudgetTx(ctx, nil, taskID, 1, "req-1", "hash-1", 0, DefaultBudgetShare)
	if err != nil || r == nil || !r.Applied || r.Version != 1 {
		t.Fatalf("首次追加：%+v err=%v", r, err)
	}
	b := bindingOf(t, s, taskID, 1)
	if b.BudgetModel != 64 || b.BudgetTool != 128 || b.BudgetDebug != 6 || b.BudgetVersion != 1 {
		t.Errorf("追加后的总额与版本应为 64/128/6、版本 1：%+v", b)
	}
	if b.UsedModel != 32 || b.UsedTool != 0 || b.UsedDebug != 0 {
		t.Errorf("追加不应改变已用量，应为 32/0/0：%+v", b)
	}

	// 同请求号、同内容再来：返回原结果，不重复加（SC-511「重复追加只生效一次」）。
	for i := 0; i < 3; i++ {
		r, err = s.ExtendWorkerBudgetTx(ctx, nil, taskID, 1, "req-1", "hash-1", 0, DefaultBudgetShare)
		if err != nil || r == nil || r.Applied || r.Version != 1 {
			t.Errorf("重放追加应为未生效、版本 1：%+v err=%v", r, err)
		}
	}
	if b = bindingOf(t, s, taskID, 1); b.BudgetModel != 64 || b.BudgetVersion != 1 {
		t.Errorf("重放的追加不应叠加：%+v", b)
	}
	// 同请求号、不同内容 → 冲突。
	if _, err := s.ExtendWorkerBudgetTx(ctx, nil, taskID, 1, "req-1", "hash-OTHER", 0, DefaultBudgetShare); !errors.Is(err, ErrBudgetVersion) {
		t.Errorf("同请求号不同内容应报 ErrBudgetVersion：%v", err)
	}
	// 新请求号、当前版本 → 再加一份，版本 2。
	if r, err = s.ExtendWorkerBudgetTx(ctx, nil, taskID, 1, "req-2", "hash-2", 1, DefaultBudgetShare); err != nil || r == nil || !r.Applied || r.Version != 2 {
		t.Fatalf("第二次追加：%+v err=%v", r, err)
	}
	if b = bindingOf(t, s, taskID, 1); b.BudgetModel != 96 || b.BudgetVersion != 2 || b.UsedModel != 32 {
		t.Errorf("第二次追加后应为 96、版本 2、已用量仍 32：%+v", b)
	}
	// 决定各一行。
	if n := countRows(t, s.DB(), `SELECT COUNT(*) FROM worker_decisions WHERE task_id = ?`, taskID); n != 2 {
		t.Errorf("应有 2 行决定，实际 %d", n)
	}
	// 追加之后，被拒过的操作号可以重新预扣（追加后须重新请求被拒的动作，不能使用过期许可）。
	rr, err := s.ReserveWorkerBudgetTx(ctx, nil, modelReserve(taskID, runID, "attempt-33"))
	if err != nil || rr == nil || !rr.Allowed {
		t.Errorf("追加后被拒的操作号重新预扣应许可：%+v err=%v", rr, err)
	}
}

// TestWorkerActiveMsIsMonotonic：活动毫秒每秒固化一次的语义——只增不减，这一代的值与这一轮的累计都正确。
func TestWorkerActiveMsIsMonotonic(t *testing.T) {
	s, _, _ := budgetTestStore(t)
	ctx := context.Background()
	taskID, runID := budgetTask(t, s)
	// 第二代进程：一代受管进程对应一次 task_run。这里是存储层的测试，不经过任务状态机，
	// 直接给 task_runs 加第二行，再登记第二代。
	run2 := "0123456789abcdef0123456789abcdef"
	if _, err := s.DB().ExecContext(ctx, `INSERT INTO task_runs (run_id, task_id, seq, is_auto_retry, resumed, started_at)
		VALUES (?, ?, 2, 0, 1, 1)`, run2, taskID); err != nil {
		t.Fatal(err)
	}
	if gen, _, err := s.StartWorkerRunTx(ctx, nil, taskID, model.WorkerModeResume); err != nil || gen != 2 {
		t.Fatalf("第二代：%d %v", gen, err)
	}
	if err := s.CreateWorkerRunTx(ctx, nil, &model.WorkerRun{RunID: run2, TaskID: taskID, ExecutionRound: 1, Generation: 2, Mode: model.WorkerModeResume}); err != nil {
		t.Fatal(err)
	}

	set := func(run string, ms int64) int64 {
		t.Helper()
		round, err := s.SetWorkerActiveMsTx(ctx, nil, run, ms)
		if err != nil {
			t.Fatalf("固化 %s 到 %d 毫秒：%v", run, ms, err)
		}
		return round
	}
	if got := set(runID, 1000); got != 1000 {
		t.Errorf("第一次固化后轮次累计应为 1000，实际 %d", got)
	}
	if got := set(runID, 2000); got != 2000 {
		t.Errorf("第二次固化后轮次累计应为 2000，实际 %d", got)
	}
	// 迟到的旧值：不回退、不重复计。
	if got := set(runID, 1500); got != 2000 {
		t.Errorf("迟到的旧值不应改变轮次累计，应为 2000，实际 %d", got)
	}
	if wr, _ := s.GetWorkerRunTx(ctx, nil, runID); wr.ActiveMs != 2000 {
		t.Errorf("这一代的值不应回退：%+v", wr)
	}
	// 第二代从 0 起算；轮次的累计是两代之和（跨进程累计，不重置）。
	if got := set(run2, 500); got != 2500 {
		t.Errorf("第二代 500 毫秒后轮次累计应为 2500，实际 %d", got)
	}
	if wr, _ := s.GetWorkerRunTx(ctx, nil, run2); wr.ActiveMs != 500 {
		t.Errorf("第二代的活动毫秒应为 500：%+v", wr)
	}
	if b := bindingOf(t, s, taskID, 1); b.ActiveMs != 2500 {
		t.Errorf("绑定的 active_ms 应为 2500：%+v", b)
	}
	// 负数与不存在的运行被拒。
	if _, err := s.SetWorkerActiveMsTx(ctx, nil, runID, -1); err == nil {
		t.Error("负的活动时长应被拒")
	}
	if _, err := s.SetWorkerActiveMsTx(ctx, nil, "no-such-run", 1); !errors.Is(err, ErrWorkerConflict) {
		t.Errorf("不存在的运行应报 ErrWorkerConflict：%v", err)
	}
}

// TestWorkerBudgetReserveRace：两个事务抢最后一份预算，只有一个成功（SC-511「并发抢最后一份」）。
// SQLite 的写事务是串行的：第二个事务在第一个提交之后才读到已用量，于是被拒。
func TestWorkerBudgetReserveRace(t *testing.T) {
	s, _, _ := budgetTestStore(t)
	ctx := context.Background()
	taskID, runID := budgetTask(t, s)
	if _, err := s.AllocateWorkerBudgetTx(ctx, nil, taskID, 1, BudgetShare{Model: 1, Tool: 0, Debug: 0}); err != nil {
		t.Fatal(err)
	}
	// 两个各自带事务的调用，同时抢仅有的 1 份。
	type outcome struct {
		res *ReserveResult
		err error
	}
	ch := make(chan outcome, 2)
	for _, op := range []string{"attempt-p", "attempt-q"} {
		go func(op string) {
			tx, err := s.Begin(ctx)
			if err != nil {
				ch <- outcome{err: err}
				return
			}
			res, err := s.ReserveWorkerBudgetTx(ctx, tx, modelReserve(taskID, runID, op))
			if err != nil {
				tx.Rollback()
				ch <- outcome{err: err}
				return
			}
			ch <- outcome{res: res, err: tx.Commit()}
		}(op)
	}
	var allowed, denied int
	for i := 0; i < 2; i++ {
		o := <-ch
		if o.err != nil {
			t.Fatalf("抢预算的事务出错：%v", o.err)
		}
		if o.res.Allowed {
			allowed++
		} else {
			denied++
		}
	}
	if allowed != 1 || denied != 1 {
		t.Errorf("抢最后一份：应是一个许可、一个被拒，实际许可 %d、被拒 %d", allowed, denied)
	}
	if b := bindingOf(t, s, taskID, 1); b.UsedModel != 1 {
		t.Errorf("已用量应为 1：%+v", b)
	}
}

func countRows(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatalf("%s：%v", q, err)
	}
	return n
}
