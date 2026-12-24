package store

import (
	"database/sql"
	"errors"
	"testing"
)

func TestWorkerReworkAtomicRound(t *testing.T) {
	s, _, _ := budgetTestStore(t)
	id, runID := budgetTask(t, s)
	ctx := t.Context()
	if err := s.SetWorkerBaselineTx(ctx, nil, id, 1, "root", "first", s.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AllocateWorkerBudgetTx(ctx, nil, id, 1, DefaultBudgetShare); err != nil {
		t.Fatal(err)
	}
	if r, err := s.ReserveWorkerBudgetTx(ctx, nil, modelReserve(id, runID, "first")); err != nil || !r.Allowed {
		t.Fatalf("首轮预扣失败 %+v %v", r, err)
	}
	session, sub := "session", "old"
	attempt, active, cursor := 3, int64(4200), int64(56)
	if _, err := s.UpdateWorkerBindingTx(ctx, nil, id, 1, WorkerBindingPatch{SessionID: &session, SubmissionID: &sub, Attempt: &attempt, ActiveMs: &active, Cursor: &cursor}); err != nil {
		t.Fatal(err)
	}
	prev, err := s.GetWorkerTaskTx(ctx, nil, id)
	if err != nil {
		t.Fatal(err)
	}
	// 返工入队或保存验收版本失败时，不应留下新绑定、决定版本或基线事件。
	stop := errors.New("模拟后续验收写入失败")
	err = s.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.StartWorkerReworkTx(ctx, tx, id, 1, "next"); err != nil {
			return err
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if next, err := s.GetWorkerBindingTx(ctx, nil, id, 2); err != nil || next != nil {
		t.Fatalf("返工没有回滚 %+v %v", next, err)
	}
	if now, err := s.GetWorkerTaskTx(ctx, nil, id); err != nil || *now != *prev {
		t.Fatalf("回滚改变了任务头 %+v %v", now, err)
	}
	if err := s.StartWorkerReworkTx(ctx, nil, id, 1, "next"); err != nil {
		t.Fatal(err)
	}
	if err := s.StartWorkerReworkTx(ctx, nil, id, 1, "duplicate"); !errors.Is(err, ErrAcceptanceConflict) {
		t.Fatalf("旧轮重复发起 %v", err)
	}
	now, err := s.GetWorkerTaskTx(ctx, nil, id)
	if err != nil || now.ExecutionRound != 2 || now.NextGeneration != prev.NextGeneration || now.Version != prev.Version+1 || now.LastSeq != prev.LastSeq+1 {
		t.Fatalf("轮次、代次或版本错误 %+v %v", now, err)
	}
	if last, err := s.LatestWorkerRunTx(ctx, nil, id); err != nil || last != nil {
		t.Fatalf("新轮误继承旧一代 %+v %v", last, err)
	}
	old, b := bindingOf(t, s, id, 1), bindingOf(t, s, id, 2)
	if old.UsedModel != 1 || old.ActiveMs != active || old.Attempt != attempt || old.Baseline != "first" || old.SubmissionID != sub {
		t.Fatalf("原轮被改写 %+v", old)
	}
	if b.UsedModel != 0 || b.BudgetModel != 0 || b.ActiveMs != 0 || b.Attempt != 1 || b.Baseline != "next" || b.SubmissionID != "" || b.SessionID != session || b.Cursor != cursor {
		t.Fatalf("新轮绑定不正确 %+v", b)
	}
}
