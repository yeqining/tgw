package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

// TestMigration016WorkerDecisions：只差迁移 016 的库升级到 016。升级前 015 的待办行保留；升级后旧行在新列上取默认值
// （question 空、options []、answer_enc 空），任务的决定版本是 1。随后是这一层的读写：决定版本、决定记录的判重、
// 收紧策略的版本核对、重新规划的剩余目标、答复正文的加密与清除、动作的核对结论。
func TestMigration016WorkerDecisions(t *testing.T) {
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC))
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

	// ---- 还原成 015 的结构 ----
	for _, stmt := range []string{
		"ALTER TABLE worker_bindings DROP COLUMN replan_goal",
		"ALTER TABLE worker_tasks DROP COLUMN version",
		"ALTER TABLE worker_interactions DROP COLUMN question",
		"ALTER TABLE worker_interactions DROP COLUMN options",
		"ALTER TABLE worker_interactions DROP COLUMN answer_enc",
		"ALTER TABLE worker_actions DROP COLUMN reconciled",
		"DELETE FROM schema_migrations WHERE version = '016_worker_decisions'",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("还原到升级前的结构失败（%s）：%v", stmt, err)
		}
	}
	var col string
	if err := db.QueryRowContext(ctx, `SELECT question FROM worker_interactions`).Scan(&col); err == nil {
		t.Fatal("升级前不应有 question 列，否则没有还原到升级前")
	}
	policy := model.ExecutionPolicy{ReadRoots: []string{"docs"}, WriteRoots: []string{"out"}, CreateRoots: []string{"out"},
		ModifyRoots: []string{}, RequiredFiles: []model.RequiredFile{}, DebugCheckIDs: []string{}}
	task, err := s.CreateTask(ctx, &TaskInput{Cwd: t.TempDir(), UserPrompt: "p", FullPrompt: "full", Execution: &policy})
	if err != nil {
		t.Fatal(err)
	}
	// 015 结构下的一条提问待办（用 SQL 写：Go 函数会写 016 的列）。
	now := clock.Now()
	if _, err := db.ExecContext(ctx, `INSERT INTO worker_interactions (task_id, execution_round, interaction_id, sdk_interaction_id, kind, decision, created_at, updated_at)
		VALUES (?, 1, 'in-1', 'sdk-1', 'question', 'suspend', ?, ?)`, task.ID, now, now); err != nil {
		t.Fatal(err)
	}
	s.Close()
	opened = false

	// ---- 重新打开：触发迁移 016 ----
	s, err = Open(ctx, dir, clock, key)
	if err != nil {
		t.Fatalf("升级到 016 失败：%v", err)
	}
	t.Cleanup(func() { s.Close() })
	db = s.DB()
	var applied int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = '016_worker_decisions'`).Scan(&applied); err != nil || applied != 1 {
		t.Fatalf("016 的登记 = %d err=%v，应为 1", applied, err)
	}
	old, err := s.GetWorkerInteractionTx(ctx, nil, task.ID, 1, "in-1")
	if err != nil || old == nil {
		t.Fatalf("读旧待办失败：%+v %v", old, err)
	}
	if old.Kind != "question" || old.Decision != model.InteractSuspend || old.Question != "" || old.Options != "[]" || old.AnswerEnc != "" {
		t.Errorf("旧待办行应保留并在新列上取默认值：%+v", old)
	}
	if b, _ := s.GetWorkerBindingTx(ctx, nil, task.ID, 1); b == nil || b.ReplanGoal != "" || b.PolicyVersion != 1 {
		t.Errorf("旧绑定行应保留且 replan_goal 为空：%+v", b)
	}

	// ---- 决定版本 ----
	if v, err := s.BumpWorkerVersionTx(ctx, nil, task.ID); err != nil || v != 2 {
		t.Fatalf("第一次加版本应得 2：%d %v", v, err)
	}
	if v, err := s.BumpWorkerVersionTx(ctx, nil, task.ID); err != nil || v != 3 {
		t.Fatalf("第二次加版本应得 3：%d %v", v, err)
	}
	wt, err := s.GetWorkerTaskTx(ctx, nil, task.ID)
	if err != nil || wt == nil || wt.Version != 3 {
		t.Errorf("决定版本应为 3：%+v %v", wt, err)
	}

	// ---- 决定记录：同一请求号只记一次 ----
	if err := s.RecordWorkerDecisionTx(ctx, nil, &model.WorkerDecision{TaskID: task.ID, RequestID: "req-1",
		Action: model.DecisionApproveOnce, RequestHash: "h1", ExecutionRound: 1, Version: wt.Version, Result: `{"interactionId":"in-1"}`}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordWorkerDecisionTx(ctx, nil, &model.WorkerDecision{TaskID: task.ID, RequestID: "req-1",
		Action: model.DecisionApproveOnce, RequestHash: "h1", ExecutionRound: 1}); !errors.Is(err, ErrConflict) {
		t.Errorf("同一个请求号再记应是冲突：%v", err)
	}
	if err := s.RecordWorkerDecisionTx(ctx, nil, &model.WorkerDecision{TaskID: task.ID, RequestID: "req-2",
		Action: model.DecisionDeny, RequestHash: ""}); err == nil {
		t.Error("缺少摘要的决定记录应被拒绝")
	}
	d, err := s.GetWorkerDecisionTx(ctx, nil, task.ID, "req-1")
	if err != nil || d == nil || d.Action != model.DecisionApproveOnce || d.RequestHash != "h1" || d.Version != 3 || d.Status != "applied" {
		t.Errorf("决定记录读回不对：%+v %v", d, err)
	}
	if none, err := s.GetWorkerDecisionTx(ctx, nil, task.ID, "req-none"); none != nil || err != nil {
		t.Errorf("没有记录的请求号应返回 nil：%+v %v", none, err)
	}

	// ---- 收紧策略：版本不符什么都不改 ----
	tighter := model.ExecutionPolicy{ReadRoots: []string{"docs"}, WriteRoots: []string{}, CreateRoots: []string{},
		ModifyRoots: []string{}, RequiredFiles: []model.RequiredFile{}, DebugCheckIDs: []string{}}
	text, digest := tighter.CanonicalJSON()
	if err := s.RestrictWorkerPolicyTx(ctx, nil, task.ID, 1, 5, text, digest); !errors.Is(err, ErrWorkerConflict) {
		t.Errorf("策略版本不符应是冲突：%v", err)
	}
	if b, _ := s.GetWorkerBindingTx(ctx, nil, task.ID, 1); b.Policy == text || b.PolicyVersion != 1 {
		t.Errorf("版本不符时策略不应改变：%+v", b)
	}
	if err := s.RestrictWorkerPolicyTx(ctx, nil, task.ID, 1, 1, text, digest); err != nil {
		t.Fatalf("收紧策略失败：%v", err)
	}
	if b, _ := s.GetWorkerBindingTx(ctx, nil, task.ID, 1); b.Policy != text || b.PolicyDigest != digest || b.PolicyVersion != 2 {
		t.Errorf("收紧后的策略、摘要与版本不对：%+v", b)
	}

	// ---- 重新规划的剩余目标：写入、读回、清空 ----
	if err := s.SetWorkerReplanGoalTx(ctx, nil, task.ID, 1, "只补 README"); err != nil {
		t.Fatal(err)
	}
	if b, _ := s.GetWorkerBindingTx(ctx, nil, task.ID, 1); b.ReplanGoal != "只补 README" {
		t.Errorf("剩余目标应读回：%q", b.ReplanGoal)
	}
	if err := s.SetWorkerReplanGoalTx(ctx, nil, task.ID, 2, "x"); !errors.Is(err, ErrWorkerConflict) {
		t.Errorf("没有的轮次应是冲突：%v", err)
	}
	if err := s.SetWorkerReplanGoalTx(ctx, nil, task.ID, 1, ""); err != nil {
		t.Fatal(err)
	}
	if b, _ := s.GetWorkerBindingTx(ctx, nil, task.ID, 1); b.ReplanGoal != "" {
		t.Errorf("剩余目标应已清空：%q", b.ReplanGoal)
	}

	// ---- 答复正文：加密保存、按任务解密、清除 ----
	q := &model.WorkerInteraction{TaskID: task.ID, ExecutionRound: 1, InteractionID: "in-2", SDKInteractionID: "sdk-2",
		RunID: "run-1", Kind: "question", Decision: model.InteractAnswer, Question: "用哪个端口？", Options: `["8787","8788"]`, Answer: "8788"}
	if err := s.InsertWorkerInteractionTx(ctx, nil, q); err != nil {
		t.Fatal(err)
	}
	if q.AnswerEnc == "" || strings.Contains(q.AnswerEnc, "8788") {
		t.Errorf("答复正文不应以明文落库：%q", q.AnswerEnc)
	}
	got, err := s.GetWorkerInteractionTx(ctx, nil, task.ID, 1, "in-2")
	if err != nil || got == nil || got.Question != "用哪个端口？" || got.Options != `["8787","8788"]` || got.AnswerEnc != q.AnswerEnc {
		t.Fatalf("提问待办读回不对：%+v %v", got, err)
	}
	if plain, err := s.OpenWorkerAnswer(task.ID, got.AnswerEnc); err != nil || plain != "8788" {
		t.Errorf("答复正文应解回：%q %v", plain, err)
	}
	if plain, err := s.OpenWorkerAnswer(task.ID+1, got.AnswerEnc); err == nil || plain != "" {
		t.Errorf("换一个任务解不开答复正文：%q %v", plain, err)
	}
	got.Answer, got.AnswerEnc = "", ""
	if err := s.SaveWorkerInteractionTx(ctx, nil, got); err != nil {
		t.Fatal(err)
	}
	if again, _ := s.GetWorkerInteractionTx(ctx, nil, task.ID, 1, "in-2"); again.AnswerEnc != "" {
		t.Errorf("答复正文应已清除：%q", again.AnswerEnc)
	}

	// ---- 动作的核对结论 ----
	k := ActionKey{ScopeID: "sc", SessionID: "se", TurnID: "tu", CallID: "call-1"}
	act := &model.WorkerAction{TaskID: task.ID, ExecutionRound: 1, ScopeID: k.ScopeID, SessionID: k.SessionID, TurnID: k.TurnID,
		CallID: k.CallID, Generation: 1, Tool: "project__create", Target: "out/a.txt", Change: model.ChangeCreate,
		Status: model.ActionUnknown, BeforeDigest: "absent", ExpectedDigest: "e1"}
	if err := s.InsertWorkerActionTx(ctx, nil, act); err != nil {
		t.Fatal(err)
	}
	a, err := s.GetWorkerActionTx(ctx, nil, task.ID, 1, k)
	if err != nil || a == nil || a.Reconciled != "" {
		t.Fatalf("新动作的核对结论应为空：%+v %v", a, err)
	}
	a.Reconciled = model.ResolutionKeep
	if err := s.SaveWorkerActionTx(ctx, nil, a); err != nil {
		t.Fatal(err)
	}
	if a, _ = s.GetWorkerActionTx(ctx, nil, task.ID, 1, k); a == nil || a.Reconciled != model.ResolutionKeep {
		t.Errorf("核对结论应写回：%+v", a)
	}
}
