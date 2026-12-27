package store

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"tgw/internal/model"
)

// TestWorkerInteractionsAndActions：待办与动作的行级行为（契约 10.5、10.7、10.8）。
func TestWorkerInteractionsAndActions(t *testing.T) {
	s, _, _ := budgetTestStore(t)
	ctx := context.Background()
	taskID, runID := budgetTask(t, s)
	key := ActionKey{ScopeID: "scope-1", SessionID: "sess-1", TurnID: "turn-1", CallID: "call-1"}

	// ---- 待办 ----
	id, err := s.NextWorkerInteractionIDTx(ctx, nil, taskID)
	if err != nil || id != "in-"+strconv.FormatInt(taskID, 10)+"-1" {
		t.Fatalf("第一个待办号应为 in-<任务号>-1，实际 %q err=%v", id, err)
	}
	ix := &model.WorkerInteraction{
		TaskID: taskID, ExecutionRound: 1, InteractionID: id, SDKInteractionID: "i-7",
		SessionID: "sess-1", TurnID: "turn-1", RunID: runID, Kind: "approval", Tool: "project__create",
		ArgsDigest: "d1", PolicyVersion: 1, RootIdentity: "v:f", Target: "out/a.txt",
		BeforeDigest: "absent", AfterDigest: "e1",
	}
	if err := s.InsertWorkerInteractionTx(ctx, nil, ix); err != nil {
		t.Fatalf("写入待办失败：%v", err)
	}
	if ix.CreatedAt == 0 || ix.UpdatedAt == 0 {
		t.Errorf("写入时应有时间戳：%+v", ix)
	}
	// 同一个待办号、同一个 SDK 交互号（同轮）都不能重复。
	if err := s.InsertWorkerInteractionTx(ctx, nil, ix); !errors.Is(err, ErrConflict) {
		t.Errorf("重复的待办号应报 ErrConflict，实际 %v", err)
	}
	dup := *ix
	dup.InteractionID = "in-x"
	if err := s.InsertWorkerInteractionTx(ctx, nil, &dup); !errors.Is(err, ErrConflict) {
		t.Errorf("重复的 SDK 交互号（同轮）应报 ErrConflict，实际 %v", err)
	}
	// 按待办号与按 SDK 号都能读到同一行。
	got, err := s.GetWorkerInteractionTx(ctx, nil, taskID, 1, id)
	if err != nil || got == nil || got.SDKInteractionID != "i-7" || got.Tool != "project__create" || got.Decision != model.InteractPending {
		t.Fatalf("按待办号读：%+v %v", got, err)
	}
	got, err = s.GetWorkerInteractionBySDKTx(ctx, nil, taskID, 1, "i-7")
	if err != nil || got == nil || got.InteractionID != id {
		t.Fatalf("按 SDK 交互号读：%+v %v", got, err)
	}
	if other, _ := s.GetWorkerInteractionBySDKTx(ctx, nil, taskID, 1, "i-8"); other != nil {
		t.Errorf("不存在的 SDK 交互号应返回 nil：%+v", other)
	}
	// 决定与投递状态写回；待办的对象不变。
	got.Decision = model.InteractApproveOnce
	got.AuthorizationID = "auth-" + id
	got.DecisionAt = 100
	got.Delivered = true
	if err := s.SaveWorkerInteractionTx(ctx, nil, got); err != nil {
		t.Fatalf("写回决定失败：%v", err)
	}
	got2, _ := s.GetWorkerInteractionTx(ctx, nil, taskID, 1, id)
	if got2.Decision != model.InteractApproveOnce || got2.AuthorizationID != "auth-"+id || !got2.Delivered || got2.Consumed {
		t.Errorf("决定写回不对：%+v", got2)
	}
	if got2.Tool != "project__create" || got2.ArgsDigest != "d1" || got2.BeforeDigest != "absent" {
		t.Errorf("写回决定不应改动待办的对象：%+v", got2)
	}
	missing := *got2
	missing.InteractionID = "in-none"
	if err := s.SaveWorkerInteractionTx(ctx, nil, &missing); !errors.Is(err, ErrWorkerConflict) {
		t.Errorf("写回不存在的待办应报 ErrWorkerConflict，实际 %v", err)
	}
	next, _ := s.NextWorkerInteractionIDTx(ctx, nil, taskID)
	if next != "in-"+strconv.FormatInt(taskID, 10)+"-2" {
		t.Errorf("第二个待办号应为 in-<任务号>-2，实际 %q", next)
	}

	// ---- 动作 ----
	act := &model.WorkerAction{
		TaskID: taskID, ExecutionRound: 1, ScopeID: key.ScopeID, SessionID: key.SessionID, TurnID: key.TurnID,
		CallID: key.CallID, InteractionID: id, AuthorizationID: "auth-" + id, RunID: runID, Generation: 1,
		Tool: "project__create", ArgsDigest: "d1", PolicyVersion: 1, Target: "out/a.txt", Change: model.ChangeCreate,
		Status: model.ActionRunning, BeforeIdentity: "absent", BeforeDigest: "absent", ExpectedDigest: "e1",
	}
	if err := s.InsertWorkerActionTx(ctx, nil, act); err != nil {
		t.Fatalf("登记意图失败：%v", err)
	}
	if err := s.InsertWorkerActionTx(ctx, nil, act); !errors.Is(err, ErrConflict) {
		t.Errorf("重复的调用键应报 ErrConflict，实际 %v", err)
	}
	gotAct, err := s.GetWorkerActionTx(ctx, nil, taskID, 1, key)
	if err != nil || gotAct == nil || gotAct.Status != model.ActionRunning || !gotAct.WriteAction() || gotAct.ExpectedDigest != "e1" {
		t.Fatalf("读动作：%+v %v", gotAct, err)
	}
	// 回执：状态、实际摘要、结果码与脱敏差异。
	gotAct.Status = model.ActionConfirmed
	gotAct.AfterDigest = "e1"
	gotAct.ResultCode = "ok"
	gotAct.ResultSummary = "已创建"
	gotAct.Diff = `{"kind":"create"}`
	if err := s.SaveWorkerActionTx(ctx, nil, gotAct); err != nil {
		t.Fatalf("写回执失败：%v", err)
	}
	gotAct2, _ := s.GetWorkerActionTx(ctx, nil, taskID, 1, key)
	if gotAct2.Status != model.ActionConfirmed || gotAct2.AfterDigest != "e1" || gotAct2.ResultCode != "ok" || gotAct2.Diff == "" {
		t.Errorf("回执写回不对：%+v", gotAct2)
	}
	if gotAct2.BeforeIdentity != "absent" || gotAct2.ExpectedDigest != "e1" || gotAct2.RunID != runID {
		t.Errorf("回执不应改动意图：%+v", gotAct2)
	}
	// 另一条读动作（没有授权号）；不存在于另一回合或另一会话。
	read := &model.WorkerAction{
		TaskID: taskID, ExecutionRound: 1, ScopeID: key.ScopeID, SessionID: key.SessionID, TurnID: key.TurnID,
		CallID: "call-2", InteractionID: id, RunID: runID, Generation: 1, Tool: "project__read",
		ArgsDigest: "d2", Target: "docs/a.md", Status: model.ActionFailed, ResultCode: "missing",
	}
	if err := s.InsertWorkerActionTx(ctx, nil, read); err != nil {
		t.Fatalf("登记读动作失败：%v", err)
	}
	other := key
	other.CallID = "call-3"
	if none, _ := s.GetWorkerActionTx(ctx, nil, taskID, 1, other); none != nil {
		t.Errorf("不存在的调用键应返回 nil：%+v", none)
	}
	// 同一份授权的第二条意图被部分唯一索引拒绝。
	second := *act
	second.CallID = "call-9"
	if err := s.InsertWorkerActionTx(ctx, nil, &second); !errors.Is(err, ErrConflict) {
		t.Errorf("同一份授权的第二条意图应报 ErrConflict，实际 %v", err)
	}
	// 按状态列出来。
	list, err := s.ListWorkerActionsTx(ctx, nil, taskID, 1, model.ActionRunning, model.ActionFailed)
	if err != nil || len(list) != 1 || list[0].CallID != "call-2" {
		t.Fatalf("按状态列动作：%+v %v", list, err)
	}
	if list, _ = s.ListWorkerActionsTx(ctx, nil, taskID, 1, model.ActionUnknown); len(list) != 0 {
		t.Errorf("没有 unknown 的动作：%+v", list)
	}
	if list, _ = s.ListWorkerActionsTx(ctx, nil, taskID, 2, model.ActionFailed); len(list) != 0 {
		t.Errorf("另一轮的动作不应混进来：%+v", list)
	}
}
