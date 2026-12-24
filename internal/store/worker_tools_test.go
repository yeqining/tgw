package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

// 应用工具的迁移与存储层测试（契约第 10.7 节；data-model.md 的 014 一节）。

// TestMigration014WorkerTools：只差迁移 014 的库升级到 014。升级前 013 的绑定行保留；升级后旧行在新列上
// 取默认值；两张新表与各列的约束生效；删除任务时级联删除。
func TestMigration014WorkerTools(t *testing.T) {
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC))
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

	// ---- 还原成 013 的结构 ----
	for _, stmt := range []string{
		"DROP TABLE worker_actions",
		"DROP TABLE worker_interactions",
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
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("还原到升级前的结构失败（%s）：%v", stmt, err)
		}
	}
	if _, err := db.ExecContext(ctx, `SELECT policy FROM worker_bindings`); err == nil {
		t.Fatal("升级前不应有 policy 列，否则没有还原到升级前")
	}

	// 013 结构下的一行绑定（用 SQL 写：013 之后读绑定的 Go 函数会 SELECT 014 的列）。
	task, err := s.CreateTask(ctx, &TaskInput{Cwd: t.TempDir(), UserPrompt: "p", FullPrompt: "full"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.StartRunTx(ctx, nil, task.ID, false, false)
	if err != nil {
		t.Fatal(err)
	}
	now := clock.Now()
	if _, err := db.ExecContext(ctx, `INSERT INTO worker_bindings (task_id, execution_round, session_id, submission_id, input_tokens, created_at, updated_at)
		VALUES (?, 1, 'sess', 'sub', 77, ?, ?)`, task.ID, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO worker_runs (run_id, task_id, execution_round, generation, mode, started_at, settle_state, created_at, updated_at)
		VALUES (?, ?, 1, 1, 'new', ?, 'concluded', ?, ?)`, run.RunID, task.ID, now, now, now); err != nil {
		t.Fatal(err)
	}
	s.Close()
	opened = false

	// ---- 重新打开：触发迁移 014 ----
	s, err = Open(ctx, dir, clock, key)
	if err != nil {
		t.Fatalf("升级到 014 失败：%v", err)
	}
	t.Cleanup(func() { s.Close() })
	db = s.DB()
	var applied int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = '014_worker_tools'`).Scan(&applied); err != nil || applied != 1 {
		t.Fatalf("014 的登记 = %d err=%v，应为 1", applied, err)
	}
	b, err := s.GetWorkerBindingTx(ctx, nil, task.ID, 1)
	if err != nil || b == nil {
		t.Fatalf("读绑定失败：%+v %v", b, err)
	}
	if b.Policy != "" || b.PolicyDigest != "" || b.WorkRoot != "" || b.RootIdentity != "" || b.Baseline != "" || b.BaselineAt != 0 {
		t.Errorf("旧绑定行的策略与基线列应取默认值（空串 / 0）：%+v", b)
	}
	if b.PolicyVersion != 1 {
		t.Errorf("旧绑定行的策略版本应为 1：%+v", b)
	}
	if b.SessionID != "sess" || b.SubmissionID != "sub" || b.InputTokens != 77 {
		t.Errorf("旧绑定行丢了升级前的列：%+v", b)
	}

	// 约束：策略版本不能为 0。
	if _, err := db.ExecContext(ctx, `UPDATE worker_bindings SET policy_version = 0 WHERE task_id = ?`, task.ID); err == nil {
		t.Error("policy_version = 0 应被 CHECK 拒绝")
	}
	// 约束：待办的 kind、decision；动作的 status、change 只取规定的值。
	const insIx = `INSERT INTO worker_interactions (task_id, execution_round, interaction_id, kind, created_at, updated_at) VALUES (?, 1, ?, ?, ?, ?)`
	for _, kind := range []string{"approval", "question", "safety"} {
		if _, err := db.ExecContext(ctx, insIx, task.ID, "ix-"+kind, kind, now, now); err != nil {
			t.Fatalf("合法的 kind %s 应能写入：%v", kind, err)
		}
	}
	if _, err := db.ExecContext(ctx, insIx, task.ID, "ix-other", "other", now, now); err == nil {
		t.Error("非法的 kind 应被 CHECK 拒绝")
	}
	// 没有 SDK 号的待办（预算、核对）不参与按 SDK 号去重；同一个 SDK 交互号在同一轮只有一行。
	if _, err := db.ExecContext(ctx, insIx, task.ID, "ix-no-sdk", "safety", now, now); err != nil {
		t.Errorf("没有 SDK 号的待办应能写入：%v", err)
	}
	const insSdk = `INSERT INTO worker_interactions (task_id, execution_round, interaction_id, sdk_interaction_id, kind, created_at, updated_at) VALUES (?, 1, ?, 'i-7', 'approval', ?, ?)`
	if _, err := db.ExecContext(ctx, insSdk, task.ID, "ix-sdk-1", now, now); err != nil {
		t.Fatalf("带 SDK 交互号的第一条应能写入：%v", err)
	}
	if _, err := db.ExecContext(ctx, insSdk, task.ID, "ix-sdk-2", now, now); err == nil {
		t.Error("同一个 SDK 交互号的第二条应被唯一索引拒绝")
	}
	if _, err := db.ExecContext(ctx, `UPDATE worker_interactions SET decision = 'maybe' WHERE interaction_id = 'ix-approval'`); err == nil {
		t.Error("非法的 decision 应被 CHECK 拒绝")
	}
	if _, err := db.ExecContext(ctx, `UPDATE worker_interactions SET decision = 'approve_once', delivered = 2 WHERE interaction_id = 'ix-approval'`); err == nil {
		t.Error("delivered = 2 应被 CHECK 拒绝")
	}
	const insAct = `INSERT INTO worker_actions (task_id, execution_round, call_id, tool, status, change, created_at, updated_at)
		VALUES (?, 1, ?, 'project__read', ?, ?, ?, ?)`
	for _, st := range []string{"denied", "running", "confirmed", "failed", "unknown"} {
		if _, err := db.ExecContext(ctx, insAct, task.ID, "call-"+st, st, "", now, now); err != nil {
			t.Errorf("合法的 status %s 应能写入：%v", st, err)
		}
	}
	if _, err := db.ExecContext(ctx, insAct, task.ID, "call-bogus", "done", "", now, now); err == nil {
		t.Error("非法的 status 应被 CHECK 拒绝")
	}
	if _, err := db.ExecContext(ctx, insAct, task.ID, "call-change", "running", "delete", now, now); err == nil {
		t.Error("非法的 change 应被 CHECK 拒绝")
	}
	// 一份授权至多一条意图：授权号相同的第二条被部分唯一索引拒绝；没有授权号的不受限制。
	const insAuth = `INSERT INTO worker_actions (task_id, execution_round, call_id, authorization_id, tool, status, created_at, updated_at)
		VALUES (?, 1, ?, ?, 'project__create', 'confirmed', ?, ?)`
	if _, err := db.ExecContext(ctx, insAuth, task.ID, "auth-a", "auth-1", now, now); err != nil {
		t.Fatalf("带授权号的第一条应能写入：%v", err)
	}
	if _, err := db.ExecContext(ctx, insAuth, task.ID, "auth-b", "auth-1", now, now); err == nil {
		t.Error("同一份授权的第二条意图应被唯一索引拒绝")
	}
	if _, err := db.ExecContext(ctx, insAuth, task.ID, "auth-c", "auth-2", now, now); err != nil {
		t.Errorf("另一份授权可以写入：%v", err)
	}
	for _, call := range []string{"deny-a", "deny-b"} {
		if _, err := db.ExecContext(ctx, insAuth, task.ID, call, "", now, now); err != nil {
			t.Errorf("没有授权号的动作 %s 应能写入：%v", call, err)
		}
	}

	// 外键完整；删除任务时两张新表级联删除。
	if rows, err := db.QueryContext(ctx, `PRAGMA foreign_key_check`); err != nil {
		t.Fatal(err)
	} else if rows.Next() {
		t.Error("foreign_key_check 应为空")
		rows.Close()
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM tasks WHERE id = ?`, task.ID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"worker_interactions", "worker_actions"} {
		var n int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil || n != 0 {
			t.Errorf("删除任务后 %s 应为空，实际 %d（err=%v）", table, n, err)
		}
	}
}

// TestWorkerPolicyFreezeAndBaseline：策略在受理事务里冻结一次，再冻结是冲突；基线在首次启动之前冻结一次。
func TestWorkerPolicyFreezeAndBaseline(t *testing.T) {
	s, _, clock := budgetTestStore(t)
	ctx := context.Background()
	task, err := s.CreateTask(ctx, &TaskInput{Cwd: t.TempDir(), UserPrompt: "p", FullPrompt: "full"})
	if err != nil {
		t.Fatal(err)
	}
	root := `C:\work\root`
	if err := s.FreezeWorkerPolicyTx(ctx, nil, task.ID, `{"v":1}`, "sha256:abc", root); err != nil {
		t.Fatalf("冻结策略失败：%v", err)
	}
	b := bindingOf(t, s, task.ID, 1)
	if b.Policy != `{"v":1}` || b.PolicyDigest != "sha256:abc" || b.PolicyVersion != 1 || b.WorkRoot != root {
		t.Errorf("冻结后的绑定不对：%+v", b)
	}
	if b.BaselineAt != 0 || b.Baseline != "" || b.RootIdentity != "" {
		t.Errorf("策略冻结时不应有基线：%+v", b)
	}
	// 再冻结一次：冲突，原策略不变（放宽只影响新提交）。
	if err := s.FreezeWorkerPolicyTx(ctx, nil, task.ID, `{"v":2}`, "sha256:def", root); !errors.Is(err, ErrWorkerConflict) {
		t.Errorf("第二次冻结应报 ErrWorkerConflict，实际 %v", err)
	}
	if b = bindingOf(t, s, task.ID, 1); b.Policy != `{"v":1}` || b.PolicyDigest != "sha256:abc" {
		t.Errorf("被拒的冻结不应改动策略：%+v", b)
	}
	// 基线：冻结一次之后不再改写。
	at := clock.Now()
	if err := s.SetWorkerBaselineTx(ctx, nil, task.ID, 1, "abcd:1f", `{"files":[]}`, at); err != nil {
		t.Fatalf("冻结基线失败：%v", err)
	}
	if b = bindingOf(t, s, task.ID, 1); b.RootIdentity != "abcd:1f" || b.Baseline != `{"files":[]}` || b.BaselineAt != at {
		t.Errorf("基线不对：%+v", b)
	}
	if err := s.SetWorkerBaselineTx(ctx, nil, task.ID, 1, "ffff:2", `{"files":[1]}`, at+1); !errors.Is(err, ErrWorkerConflict) {
		t.Errorf("第二次冻结基线应报 ErrWorkerConflict，实际 %v", err)
	}
	if b = bindingOf(t, s, task.ID, 1); b.RootIdentity != "abcd:1f" || b.BaselineAt != at {
		t.Errorf("被拒的基线不应改动原值：%+v", b)
	}
	// 冻结与创建任务在同一事务里：事务回滚时不留下半个绑定（批量调度失败不得留下部分授权）。
	other, err := s.CreateTask(ctx, &TaskInput{Cwd: t.TempDir(), UserPrompt: "p2", FullPrompt: "full2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.FreezeWorkerPolicyTx(ctx, tx, other.ID, `{}`, "d", root); err != nil {
			return err
		}
		return errors.New("故意回滚")
	}); err == nil {
		t.Fatal("事务应失败")
	}
	if got, _ := s.GetWorkerBindingTx(ctx, nil, other.ID, 1); got != nil {
		t.Errorf("回滚后不应有绑定行：%+v", got)
	}
}

// TestDispatchBatchFreezesPolicyInOneTransaction：草稿整批转正时，受管任务的策略与摘要在同一个事务里冻结
// （契约 10.7）：每条任务各有一条第 1 轮绑定；批里有一条失败时整批回滚，不留任务也不留授权。
func TestDispatchBatchFreezesPolicyInOneTransaction(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	p := mustProject(t, s, "受管草稿项目")
	sp, err := s.CreateSpec(ctx, SpecInput{ProjectID: p.ID, Title: "报告", Requirement: "写报告"})
	if err != nil {
		t.Fatal(err)
	}
	specPath := filepath.Join(p.Cwd, "specs", "001-report", "spec.md")
	if err := s.SetSpecGenerated(ctx, sp.ID, specPath, "s", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplaceDrafts(ctx, sp.ID, []DraftInput{{Title: "A", UserPrompt: "a"}, {Title: "B", UserPrompt: "b"}}); err != nil {
		t.Fatalf("生成草稿失败：%v", err)
	}
	drafts, err := s.ListDrafts(ctx, p.ID)
	if err != nil || len(drafts) != 2 {
		t.Fatalf("应有两条草稿：%+v %v", drafts, err)
	}
	policy := model.ExecutionPolicy{ReadRoots: []string{"."}, WriteRoots: []string{"out"}, CreateRoots: []string{"out"},
		ModifyRoots: []string{}, RequiredFiles: []model.RequiredFile{}, DebugCheckIDs: []string{}}
	text, digest := policy.CanonicalJSON()
	inputs := []TaskInput{
		{Cwd: p.Cwd, UserPrompt: "a", FullPrompt: "full a", Execution: &policy},
		{Cwd: p.Cwd, UserPrompt: "b", FullPrompt: "full b", Execution: &policy},
	}
	// 批里有一条缺验收方案 → 整批回滚：不留任务，也不留策略授权。
	bad := append([]TaskInput(nil), inputs...)
	bad[1].RequireAcceptance = true
	if _, err := s.DispatchBatch(ctx, drafts, bad); err == nil {
		t.Fatal("第二条缺验收方案时整批应失败")
	}
	var n int
	if err := s.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("回滚后不应留下任务：%d（%v）", n, err)
	}
	if err := s.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM worker_bindings`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("回滚后不应留下绑定：%d（%v）", n, err)
	}
	tasks, err := s.DispatchBatch(ctx, drafts, inputs)
	if err != nil || len(tasks) != 2 {
		t.Fatalf("整批转正应成功：%v", err)
	}
	cwdAbs, _ := model.NormalizeCwd(p.Cwd)
	for _, task := range tasks {
		b, err := s.GetWorkerBindingTx(ctx, nil, task.ID, 1)
		if err != nil || b == nil {
			t.Fatalf("任务 %d 应有第 1 轮绑定：%v", task.ID, err)
		}
		if b.Policy != text || b.PolicyDigest != digest || b.PolicyVersion != 1 || b.WorkRoot != cwdAbs {
			t.Errorf("任务 %d 的绑定应冻结策略与摘要：%+v", task.ID, b)
		}
	}
}

// TestMigration015WorkerDebugChecks：只差迁移 015 的库升级到 015。升级前 014 的绑定行与动作行保留；升级后旧行在
// 新列上取默认值（空串）；调试清单只在受理时写一次（再写是冲突）；动作的 resolved_by 能写回。
func TestMigration015WorkerDebugChecks(t *testing.T) {
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC))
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

	// ---- 还原成 014 的结构 ----
	for _, stmt := range []string{
		"ALTER TABLE worker_bindings DROP COLUMN debug_checks",
		"ALTER TABLE worker_bindings DROP COLUMN replan_goal",
		"ALTER TABLE worker_tasks DROP COLUMN version",
		"ALTER TABLE worker_interactions DROP COLUMN question",
		"ALTER TABLE worker_interactions DROP COLUMN options",
		"ALTER TABLE worker_interactions DROP COLUMN answer_enc",
		"ALTER TABLE worker_actions DROP COLUMN reconciled",
		"ALTER TABLE worker_actions DROP COLUMN resolved_by",
		"ALTER TABLE task_acceptance DROP COLUMN locks",
		"DELETE FROM schema_migrations WHERE version = '016_worker_decisions'",
		"DELETE FROM schema_migrations WHERE version = '015_worker_debug_checks'",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("还原到升级前的结构失败（%s）：%v", stmt, err)
		}
	}
	var col string
	if err := db.QueryRowContext(ctx, `SELECT debug_checks FROM worker_bindings`).Scan(&col); err == nil {
		t.Fatal("升级前不应有 debug_checks 列，否则没有还原到升级前")
	}
	// 014 结构下的绑定与一条动作（动作用 SQL 写：读动作的 Go 函数会 SELECT 015 的列）。
	policy := model.ExecutionPolicy{ReadRoots: []string{"docs"}, WriteRoots: []string{"out"}, CreateRoots: []string{"out"},
		ModifyRoots: []string{}, RequiredFiles: []model.RequiredFile{}, DebugCheckIDs: []string{}}
	text, digest := policy.CanonicalJSON()
	task, err := s.CreateTask(ctx, &TaskInput{Cwd: t.TempDir(), UserPrompt: "p", FullPrompt: "full", Execution: &policy})
	if err != nil {
		t.Fatal(err)
	}
	// 014 结构下的一条验收记录（用 SQL 写：Go 函数会写 015 的列）：升级后在 locks 上取默认值。
	legacy, err := s.CreateTask(ctx, &TaskInput{Cwd: t.TempDir(), UserPrompt: "p", FullPrompt: "full"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO task_acceptance(task_id,status,version,snapshot,checks)
		VALUES (?, 'reviewing', 1, '{"plan":{"mode":"manual","criteria":["看一遍"]},"source":"task","round":1,"status":"reviewing","version":1}', '[]')`,
		legacy.ID); err != nil {
		t.Fatal(err)
	}
	now := clock.Now()
	if _, err := db.ExecContext(ctx, `INSERT INTO worker_actions (task_id, execution_round, call_id, tool, status, created_at, updated_at)
		VALUES (?, 1, 'call-1', 'project__read', 'failed', ?, ?)`, task.ID, now, now); err != nil {
		t.Fatal(err)
	}
	s.Close()
	opened = false

	// ---- 重新打开：触发迁移 015 ----
	s, err = Open(ctx, dir, clock, key)
	if err != nil {
		t.Fatalf("升级到 015 失败：%v", err)
	}
	t.Cleanup(func() { s.Close() })
	db = s.DB()
	var applied int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = '015_worker_debug_checks'`).Scan(&applied); err != nil || applied != 1 {
		t.Fatalf("015 的登记 = %d err=%v，应为 1", applied, err)
	}
	b, err := s.GetWorkerBindingTx(ctx, nil, task.ID, 1)
	if err != nil || b == nil {
		t.Fatalf("读绑定失败：%+v %v", b, err)
	}
	if b.DebugChecks != "" || b.Policy != text || b.PolicyDigest != digest {
		t.Errorf("旧绑定行应在调试清单上取默认值、保留策略：%+v", b)
	}
	key1 := ActionKey{CallID: "call-1"}
	a, err := s.GetWorkerActionTx(ctx, nil, task.ID, 1, key1)
	if err != nil || a == nil || a.ResolvedBy != "" || a.Status != model.ActionFailed {
		t.Fatalf("旧动作行应保留且 resolved_by 为空：%+v %v", a, err)
	}
	// 调试清单只在受理时写一次。
	if err := s.InTx(ctx, func(tx *sql.Tx) error {
		return s.SetWorkerDebugChecksTx(ctx, tx, task.ID, `{"v":1,"checks":[],"snapshot":[]}`)
	}); err != nil {
		t.Fatalf("写调试清单失败：%v", err)
	}
	if err := s.InTx(ctx, func(tx *sql.Tx) error { return s.SetWorkerDebugChecksTx(ctx, tx, task.ID, `{"v":1}`) }); !errors.Is(err, ErrWorkerConflict) {
		t.Errorf("已有调试清单时再写应是冲突：%v", err)
	}
	if b, _ = s.GetWorkerBindingTx(ctx, nil, task.ID, 1); b.DebugChecks != `{"v":1,"checks":[],"snapshot":[]}` {
		t.Errorf("调试清单不对：%q", b.DebugChecks)
	}
	// resolved_by 写回。
	a.ResolvedBy = "sess/turn/call-2"
	if err := s.InTx(ctx, func(tx *sql.Tx) error { return s.SaveWorkerActionTx(ctx, tx, a) }); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetWorkerActionTx(ctx, nil, task.ID, 1, key1); got == nil || got.ResolvedBy != "sess/turn/call-2" {
		t.Errorf("resolved_by 应写回：%+v", got)
	}
	// 正式验收的锁定事实：旧记录没有锁定；新受理的受管任务带着锁定的程序与固定文件读回。
	if locks, err := s.AcceptanceLocks(ctx, legacy.ID); err != nil || len(locks) != 0 {
		t.Errorf("旧验收记录应没有锁定事实：%+v %v", locks, err)
	}
	locked, err := s.CreateTask(ctx, &TaskInput{Cwd: t.TempDir(), UserPrompt: "p", FullPrompt: "full",
		Acceptance: &model.AcceptancePlan{Mode: "auto", CheckIDs: []string{"unit"}}, AcceptanceSource: "task",
		Checks: []model.CheckPreset{{ID: "unit", Name: "单元", Program: "go"}},
		CheckLocks: []model.CheckLock{{ID: "unit", Program: `C:\go\bin\go.exe`, ProgramDigest: "abc",
			Protected: []model.LockedFile{{Path: "scripts/check.cmd", Digest: "def"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	locks, err := s.AcceptanceLocks(ctx, locked.ID)
	if err != nil || len(locks) != 1 || locks[0].ID != "unit" || locks[0].Program != `C:\go\bin\go.exe` ||
		locks[0].ProgramDigest != "abc" || len(locks[0].Protected) != 1 || locks[0].Protected[0].Path != "scripts/check.cmd" ||
		locks[0].Protected[0].Digest != "def" {
		t.Errorf("锁定事实应原样读回：%+v %v", locks, err)
	}
	if _, err := s.AcceptanceLocks(ctx, task.ID); err == nil {
		t.Error("没有验收记录的任务读锁定事实应报不到行")
	}
}
