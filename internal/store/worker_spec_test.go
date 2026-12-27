package store

import (
	"errors"
	"path/filepath"
	"testing"

	"tgw/internal/model"
)

// 旧请求即使在新一轮又进入相同状态之后到达，也不能确认、覆盖或调度其他版本。
func TestSpecVersionGuardsDraftBatch(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := t.Context()
	p := mustProject(t, s, "版本核对")
	sp, err := s.CreateSpec(ctx, SpecInput{ProjectID: p.ID, Title: "报告", Requirement: "生成报告"})
	if err != nil {
		t.Fatal(err)
	}
	specPath := filepath.Join(p.Cwd, "specs", "001-report", "spec.md")
	review := func(id int64) *model.ProjectSpec {
		t.Helper()
		if err := s.SetSpecGenerated(ctx, sp.ID, specPath, "session", &id); err != nil {
			t.Fatal(err)
		}
		got, err := s.GetSpec(ctx, sp.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	v1 := review(11)
	if err := s.ConfirmSpecVersion(ctx, v1, 42); err != nil {
		t.Fatal(err)
	}
	locked, err := s.GetSpec(ctx, sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	items := []DraftInput{{Title: "任务", UserPrompt: "执行", SpecGenTaskID: locked.GenTaskID, Execution: &model.ExecutionPolicy{WriteRoots: []string{}}}}
	drafts, err := s.ReplaceConfirmedDrafts(ctx, locked, items)
	if err != nil {
		t.Fatal(err)
	}
	current, err := s.GetDraft(ctx, drafts[0].ID)
	if err != nil || current.Execution == nil || current.Execution.WriteRoots == nil || len(current.Execution.WriteRoots) != 0 {
		t.Fatalf("显式禁写丢失 %+v %v", current, err)
	}
	v2 := review(12)
	if err := s.ConfirmSpecVersion(ctx, v1, 42); !errors.Is(err, ErrConflict) {
		t.Fatalf("旧确认覆盖新审阅 %v", err)
	}
	if err := s.ConfirmSpecVersion(ctx, v2, 42); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplaceConfirmedDrafts(ctx, locked, items); !errors.Is(err, ErrConflict) {
		t.Fatalf("旧队列覆盖新版本 %v", err)
	}
	independent, err := s.CreateDraft(ctx, p.ID, nil, DraftInput{UserPrompt: "先转正再核对回滚"})
	if err != nil {
		t.Fatal(err)
	}
	in := TaskInput{Cwd: p.Cwd, UserPrompt: "执行", FullPrompt: "执行"}
	if _, err := s.DispatchBatch(ctx, []*model.TaskDraft{independent, current}, []TaskInput{in, in}); !errors.Is(err, ErrConflict) {
		t.Fatalf("旧版本被调度 %v", err)
	}
	for _, id := range []int64{independent.ID, current.ID} {
		d, err := s.GetDraft(ctx, id)
		if err != nil || d.Status != model.DraftStatusDraft || d.TaskID != nil {
			t.Fatalf("转正未整批回滚 %+v %v", d, err)
		}
	}
	current.Execution = nil
	updated, err := s.UpdateDraft(ctx, current.ID, current.Title, current.UserPrompt, current.Priority, nil, current)
	if err != nil || updated.Execution != nil || updated.SpecGenTaskID == nil || *updated.SpecGenTaskID != 11 {
		t.Fatalf("清除策略改动了版本 %+v %v", updated, err)
	}
}
