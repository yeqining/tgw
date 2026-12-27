package store

import (
	"context"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

func openWorkbenchStore(t *testing.T) (*Store, string, model.Clock) {
	t.Helper()
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC))
	s, err := Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir, clock
}

func recordTestCall(t *testing.T, s *Store, at int64, wbSession, wbTask, wbRound, taskRunID string) *model.Call {
	t.Helper()
	c := &model.Call{
		RequestID: model.NewRequestID(), StartedAt: at, FinishedAt: at + 5,
		ModelName: "m", InboundProtocol: model.ProtocolOpenAI,
		Outcome: model.OutcomeSuccess, HTTPStatus: 200,
	}
	if wbSession != "" {
		c.WorkbenchSession = strPtr(wbSession)
	}
	if wbTask != "" {
		c.WorkbenchTask = strPtr(wbTask)
	}
	if wbRound != "" {
		c.WorkbenchRound = strPtr(wbRound)
	}
	if taskRunID != "" {
		c.TaskRunID = strPtr(taskRunID)
	}
	if err := s.RecordCall(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	return c
}

func callIDs(calls []*model.Call) map[string]bool {
	out := make(map[string]bool, len(calls))
	for _, c := range calls {
		out[c.RequestID] = true
	}
	return out
}

// TestWorkbenchCallFilters（T714）：按工作台会话、任务、轮次及其组合筛选调用记录；
// 旧行三列为 NULL 不会被工作台筛选命中，旧 task_run_id 的含义保持不变。
func TestWorkbenchCallFilters(t *testing.T) {
	ctx := context.Background()
	s, _, _ := openWorkbenchStore(t)
	t.Cleanup(func() { _ = s.Close() })
	base := s.Now()
	a := recordTestCall(t, s, base+1, "sess-1", "ow-7", "2", "")
	b := recordTestCall(t, s, base+2, "sess-2", "ow-7", "3", "")
	c := recordTestCall(t, s, base+3, "sess-1", "ow-8", "1", "")
	legacy := recordTestCall(t, s, base+4, "", "", "", "ow-7")
	plain := recordTestCall(t, s, base+5, "", "", "", "")

	cases := []struct {
		name   string
		filter CallFilter
		want   []*model.Call
	}{
		{"按工作台任务", CallFilter{WorkbenchTask: "ow-7"}, []*model.Call{b, a}},
		{"按工作台任务与轮次", CallFilter{WorkbenchTask: "ow-7", WorkbenchRound: "2"}, []*model.Call{a}},
		{"按工作台会话", CallFilter{WorkbenchSession: "sess-1"}, []*model.Call{c, a}},
		{"会话与任务组合", CallFilter{WorkbenchSession: "sess-1", WorkbenchTask: "ow-7"}, []*model.Call{a}},
		{"任务、轮次与会话组合不匹配", CallFilter{WorkbenchSession: "sess-2", WorkbenchTask: "ow-7", WorkbenchRound: "2"}, nil},
		{"按轮次", CallFilter{WorkbenchRound: "3"}, []*model.Call{b}},
		{"旧 taskRunId 仍按旧列筛选", CallFilter{TaskRunID: "ow-7"}, []*model.Call{legacy}},
		{"工作台任务不命中旧 task_run_id", CallFilter{WorkbenchTask: "run-none"}, nil},
		{"不筛选返回全部", CallFilter{}, []*model.Call{plain, legacy, c, b, a}},
	}
	for _, tc := range cases {
		calls, total, err := s.ListCalls(ctx, tc.filter)
		if err != nil {
			t.Fatalf("%s：%v", tc.name, err)
		}
		if total != len(tc.want) {
			t.Errorf("%s：total=%d，想要 %d", tc.name, total, len(tc.want))
		}
		if len(calls) != len(tc.want) {
			t.Fatalf("%s：返回 %d 条，想要 %d 条", tc.name, len(calls), len(tc.want))
		}
		got := callIDs(calls)
		for _, w := range tc.want {
			if !got[w.RequestID] {
				t.Errorf("%s：缺少调用 %s", tc.name, w.RequestID)
			}
		}
	}
	// 旧行（工作台三列为 NULL）与普通行一起读回时字段为 nil；记录值是写入时的值。
	all, _, err := s.ListCalls(ctx, CallFilter{PageSize: 50})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]*model.Call{}
	for _, c := range all {
		byID[c.RequestID] = c
	}
	if got := byID[a.RequestID]; got.WorkbenchSession == nil || *got.WorkbenchSession != "sess-1" ||
		got.WorkbenchTask == nil || *got.WorkbenchTask != "ow-7" || got.WorkbenchRound == nil || *got.WorkbenchRound != "2" {
		t.Errorf("a 的工作台归属读回不对：%+v", got)
	}
	if got := byID[legacy.RequestID]; got.WorkbenchSession != nil || got.WorkbenchTask != nil || got.WorkbenchRound != nil ||
		got.TaskRunID == nil || *got.TaskRunID != "ow-7" {
		t.Errorf("旧行的工作台三列应为 NULL、task_run_id 保留：%+v", got)
	}
	if got := byID[plain.RequestID]; got.WorkbenchSession != nil || got.WorkbenchTask != nil || got.WorkbenchRound != nil {
		t.Errorf("普通调用的工作台三列应为 NULL：%+v", got)
	}

	// CallsForWorkbenchExecution：ow-<任务号>[/<轮次>] 映射到工作台列；非 ow- 前缀不查询。
	byExec := []struct {
		exec string
		want []*model.Call
	}{
		{"ow-7/2", []*model.Call{a}},
		{"ow-7", []*model.Call{a, b}},
		{"ow-8/1", []*model.Call{c}},
		{"ow-7/9", nil},
		{"run-7", nil},
		{"ow-", nil},
		{"", nil},
	}
	for _, tc := range byExec {
		got, err := s.CallsForWorkbenchExecution(ctx, tc.exec)
		if err != nil {
			t.Fatalf("CallsForWorkbenchExecution(%q)：%v", tc.exec, err)
		}
		if len(got) != len(tc.want) {
			t.Errorf("CallsForWorkbenchExecution(%q) 返回 %d 条，想要 %d 条", tc.exec, len(got), len(tc.want))
			continue
		}
		for i := range tc.want {
			if got[i].RequestID != tc.want[i].RequestID {
				t.Errorf("CallsForWorkbenchExecution(%q) 第 %d 条=%s，想要 %s", tc.exec, i, got[i].RequestID, tc.want[i].RequestID)
			}
		}
	}
}

// TestMigration021WorkbenchColumns（T714）：从 020 之前的库升级，旧调用保留、三列为 NULL，
// 迁移 021 的列与索引建立后新调用能写入并读回工作台归属。
func TestMigration021WorkbenchColumns(t *testing.T) {
	ctx := context.Background()
	s, dir, clock := openWorkbenchStore(t)
	old := recordTestCall(t, s, s.Now(), "sess-old", "ow-1", "1", "")
	for _, stmt := range []string{
		"DROP INDEX idx_calls_workbench_task_round",
		"DROP INDEX idx_calls_workbench_session",
		"ALTER TABLE calls DROP COLUMN workbench_session",
		"ALTER TABLE calls DROP COLUMN workbench_task",
		"ALTER TABLE calls DROP COLUMN workbench_round",
		"DELETE FROM schema_migrations WHERE version = '021_calls_workbench'",
	} {
		if _, err := s.DB().ExecContext(ctx, stmt); err != nil {
			t.Fatalf("还原到升级前的结构失败（%s）：%v", stmt, err)
		}
	}
	oldID := old.RequestID
	_ = s.Close()

	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := Open(ctx, dir, clock, key)
	if err != nil {
		t.Fatalf("升级后重新打开失败：%v", err)
	}
	t.Cleanup(func() { _ = s2.Close() })

	var applied int
	if err := s2.DB().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM schema_migrations WHERE version = '021_calls_workbench'").Scan(&applied); err != nil || applied != 1 {
		t.Fatalf("迁移 021 应被登记一次：applied=%d err=%v", applied, err)
	}
	got, err := s2.GetCall(ctx, oldID)
	if err != nil {
		t.Fatal(err)
	}
	if got.WorkbenchSession != nil || got.WorkbenchTask != nil || got.WorkbenchRound != nil {
		t.Errorf("升级前的旧调用工作台三列应为 NULL：%v %v %v", got.WorkbenchSession, got.WorkbenchTask, got.WorkbenchRound)
	}
	if got.ModelName != "m" || got.Outcome != model.OutcomeSuccess {
		t.Errorf("升级前的旧调用其他字段应保留：%+v", got)
	}
	// 索引存在。
	for _, idx := range []string{"idx_calls_workbench_task_round", "idx_calls_workbench_session"} {
		var n int
		if err := s2.DB().QueryRowContext(ctx,
			"SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?", idx).Scan(&n); err != nil || n != 1 {
			t.Errorf("索引 %s 应存在：n=%d err=%v", idx, n, err)
		}
	}
	// 新调用写入并读回。
	fresh := recordTestCall(t, s2, s2.Now()+10, "sess-new", "ow-2", "4", "")
	got2, err := s2.GetCall(ctx, fresh.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	if got2.WorkbenchSession == nil || *got2.WorkbenchSession != "sess-new" ||
		got2.WorkbenchTask == nil || *got2.WorkbenchTask != "ow-2" ||
		got2.WorkbenchRound == nil || *got2.WorkbenchRound != "4" {
		t.Errorf("升级后的新调用工作台归属读回不对：%+v", got2)
	}
	calls, total, err := s2.ListCalls(ctx, CallFilter{WorkbenchTask: "ow-2", WorkbenchRound: "4"})
	if err != nil || total != 1 || len(calls) != 1 || calls[0].RequestID != fresh.RequestID {
		t.Errorf("升级后按任务与轮次筛选失败：total=%d len=%d err=%v", total, len(calls), err)
	}
}
