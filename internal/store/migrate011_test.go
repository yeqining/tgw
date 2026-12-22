package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

// 迁移 011 的逐项断言（specs/006-openworker-execution/data-model.md 第 4 节）：
// 升级到 011 后旧数据完整、worker_* 的约束生效、外键动作正确。

func TestMigration011WorkerTables(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 21, 22, 0, 0, 0, time.UTC))
	s, err := Open(ctx, dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	db := s.DB()

	// 场景：一个 agent、一个任务（queued）、一条执行记录（StartRunTx 之后）。
	_ = mustAgent(t, s, "ow-engine")
	task, err := s.CreateTask(ctx, &TaskInput{Cwd: t.TempDir(), UserPrompt: "p", FullPrompt: "full"})
	if err != nil {
		t.Fatal(err)
	}
	taskID := task.ID
	run, err := s.StartRunTx(ctx, nil, taskID, false, false)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 代次从 1 起、每启动一次加 1；绑定与运行记录随之建立。
	g1, round1, err := s.StartWorkerRunTx(ctx, nil, taskID, model.WorkerModeNew)
	if err != nil || g1 != 1 || round1 != 1 {
		t.Fatalf("首个代次 = %d/%d err=%v，应为 1/1", g1, round1, err)
	}
	wr := &model.WorkerRun{RunID: run.RunID, TaskID: taskID, ExecutionRound: round1, Generation: g1, Mode: model.WorkerModeNew}
	if err := s.CreateWorkerRunTx(ctx, nil, wr); err != nil {
		t.Fatal(err)
	}
	g2, _, err := s.StartWorkerRunTx(ctx, nil, taskID, model.WorkerModeResume)
	if err != nil || g2 != 2 {
		t.Fatalf("第二个代次 = %d，应为 2（跨启动递增）err=%v", g2, err)
	}
	// 2. (task_id, generation) 唯一。
	if _, err := db.ExecContext(ctx,
		`INSERT INTO worker_runs (run_id, task_id, execution_round, generation, mode, started_at, created_at, updated_at)
		 VALUES ('other-run', ?, 1, 1, 'new', ?, ?, ?)`, taskID, clock.Now(), clock.Now(), clock.Now()); err == nil {
		t.Fatal("同任务同代次的第二条记录应被 UNIQUE 拒绝")
	}
	// 3. 绑定按 (task, round) 主键；has_session 只能 0/1（CHECK）。
	if b, err := s.GetWorkerBindingTx(ctx, nil, taskID, round1); err != nil || b == nil || b.ExecutionRound != round1 {
		t.Fatalf("绑定不存在或不对：%+v err=%v", b, err)
	}
	if _, err := db.ExecContext(ctx,
		`UPDATE worker_bindings SET has_session = 2 WHERE task_id = ?`, taskID); err == nil {
		t.Fatal("has_session = 2 应被 CHECK 拒绝")
	}
	// 4. worker_runs 的 end_status 与 settle_state 的 CHECK。
	if _, err := db.ExecContext(ctx, `UPDATE worker_runs SET end_status = 'weird' WHERE run_id = ?`, run.RunID); err == nil {
		t.Fatal("非法的 end_status 应被 CHECK 拒绝")
	}
	if _, err := db.ExecContext(ctx, `UPDATE worker_runs SET settle_state = 'weird' WHERE run_id = ?`, run.RunID); err == nil {
		t.Fatal("非法的 settle_state 应被 CHECK 拒绝")
	}
	// 5. 事件序号由 store 分配且单调；未登记的 kind 被拒。
	ev := &model.WorkerEvent{TaskID: taskID, Kind: model.WorkerEventRunStart, Summary: "启动", Refs: `{"generation":1}`}
	seq1, err := s.AppendWorkerEventTx(ctx, nil, ev)
	if err != nil || seq1 != 1 {
		t.Fatalf("首条事件 seq=%d err=%v，应为 1", seq1, err)
	}
	seq2, err := s.AppendWorkerEventTx(ctx, nil, &model.WorkerEvent{TaskID: taskID, Kind: model.WorkerEventProgress, Summary: "进度"})
	if err != nil || seq2 != 2 {
		t.Fatalf("第二条事件 seq=%d，应为 2（err=%v）", seq2, err)
	}
	if _, err := s.AppendWorkerEventTx(ctx, nil, &model.WorkerEvent{TaskID: taskID, Kind: "bogus"}); err == nil {
		t.Fatal("未登记的事件种类应被拒绝")
	}
	// 6. 提交号的主键 (scope, session, submission) 去重；ON CONFLICT 更新状态。
	sub := &model.WorkerSubmission{ScopeID: "sc", SessionID: "sess", SubmissionID: "sub-1", TaskID: taskID,
		ExecutionRound: 1, State: model.SubmissionBeforeSend}
	if err := s.UpsertWorkerSubmissionTx(ctx, nil, sub); err != nil {
		t.Fatal(err)
	}
	sub.State = model.SubmissionSubmitted
	sub.TurnID = "turn-9"
	if err := s.UpsertWorkerSubmissionTx(ctx, nil, sub); err != nil {
		t.Fatal(err)
	}
	var st, turn string
	if err := db.QueryRowContext(ctx,
		`SELECT state, turn_id FROM worker_submissions WHERE scope_id='sc' AND session_id='sess' AND submission_id='sub-1'`).Scan(&st, &turn); err != nil {
		t.Fatal(err)
	}
	if st != model.SubmissionSubmitted || turn != "turn-9" {
		t.Errorf("提交号 upsert 后 state=%s turn=%s", st, turn)
	}
	// 7. 外键：删除任务时 worker_* 级联删除。
	if _, err := db.ExecContext(ctx, `DELETE FROM tasks WHERE id = ?`, taskID); err != nil {
		t.Fatal(err)
	}
	for _, tbl := range []string{"worker_tasks", "worker_bindings", "worker_runs", "worker_submissions", "worker_events"} {
		var n int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tbl).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("删除任务后 %s 还有 %d 行，应为 0（级联删除）", tbl, n)
		}
	}
	// 8. 外键完整性与开关。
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
	// 9. FinishWorkerRunTx 只在 pending 状态下生效一次（以第一次为准）。
	task2, err := s.CreateTask(ctx, &TaskInput{Cwd: t.TempDir(), UserPrompt: "p2", FullPrompt: "full2"})
	if err != nil {
		t.Fatal(err)
	}
	run2, err := s.StartRunTx(ctx, nil, task2.ID, false, false)
	if err != nil {
		t.Fatal(err)
	}
	runID2 := run2.RunID
	if _, _, err := s.StartWorkerRunTx(ctx, nil, task2.ID, model.WorkerModeNew); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateWorkerRunTx(ctx, nil, &model.WorkerRun{RunID: runID2, TaskID: task2.ID, ExecutionRound: 1, Generation: 1, Mode: model.WorkerModeNew}); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.FinishWorkerRunTx(ctx, nil, runID2, model.WorkerSettleReconcile, "结果不明"); err != nil || !ok {
		t.Fatalf("第一次收尾应命中：%v %v", ok, err)
	}
	if ok, err := s.FinishWorkerRunTx(ctx, nil, runID2, model.WorkerSettleConcluded, ""); err != nil || ok {
		t.Fatalf("第二次收尾不应命中（以第一次为准）：%v %v", ok, err)
	}
	wr2, err := s.GetWorkerRunTx(ctx, nil, runID2)
	if err != nil || wr2 == nil || wr2.SettleState != model.WorkerSettleReconcile || wr2.SettleDetail != "结果不明" {
		t.Fatalf("收尾状态 %+v err=%v", wr2, err)
	}
	// 10. UpdateWorkerRunTx 的合并语义与 ErrWorkerConflict。
	if _, err := s.UpdateWorkerRunTx(ctx, nil, "missing-run", WorkerRunPatch{PID: intPtr(5)}); !errors.Is(err, ErrWorkerConflict) {
		t.Errorf("不存在的 run 应报 ErrWorkerConflict：%v", err)
	}
	if err := s.CreateWorkerRunTx(ctx, nil, &model.WorkerRun{RunID: "no-such-run", TaskID: task2.ID, ExecutionRound: 1, Generation: 9, Mode: model.WorkerModeNew}); err == nil {
		t.Error("run_id 不存在的 worker_runs 行应被外键拒绝")
	}
	pid := 4242
	if wr2, err = s.UpdateWorkerRunTx(ctx, nil, runID2, WorkerRunPatch{PID: &pid, StderrTail: strPtr("diag")}); err != nil {
		t.Fatal(err)
	}
	if wr2.PID != pid || wr2.StderrTail != "diag" || wr2.SettleState != model.WorkerSettleReconcile {
		t.Errorf("合并更新丢了原有字段：%+v", wr2)
	}
}
