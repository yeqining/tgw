package store

import (
	"context"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

// TestMigration010AddsAttemptDetail 验证从 009 的库升级：迁移 010 给 call_attempts 增加
// upstream_model 与 error_hint，升级前的历史尝试两列是空串，新写入的尝试能读回这两个值。
func TestMigration010AddsAttemptDetail(t *testing.T) {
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
	ctx := context.Background()
	db := s.DB()
	u := mustUpstream(t, s, "A", "m1")
	status := 400
	call := &model.Call{RequestID: model.NewRequestID(), StartedAt: s.Now(), ModelName: "g", InboundProtocol: model.ProtocolAnthropic}
	call.FinishedAt = s.Now() + 10
	call.Outcome = model.OutcomeCallerError
	call.HTTPStatus = 400
	call.Attempts = []model.Attempt{{Seq: 1, UpstreamID: u.ID, UpstreamName: "A", StartedAt: call.StartedAt,
		FinishedAt: call.FinishedAt, Outcome: model.AttemptCallerError, HTTPStatus: &status}}
	if err := s.RecordCall(ctx, call); err != nil {
		t.Fatal(err)
	}
	// 还原到升级前：去掉迁移 010 新增的两列与它的登记。
	for _, stmt := range []string{
		"ALTER TABLE call_attempts DROP COLUMN upstream_model",
		"ALTER TABLE call_attempts DROP COLUMN error_hint",
		"DELETE FROM schema_migrations WHERE version = '010_call_attempts_detail'",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("还原到升级前的结构失败（%s）：%v", stmt, err)
		}
	}
	s.Close()

	s2, err := Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatalf("升级后重新打开失败：%v", err)
	}
	t.Cleanup(func() { s2.Close() })
	got, err := s2.GetCall(ctx, call.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Attempts) != 1 || got.Attempts[0].UpstreamModel != "" || got.Attempts[0].ErrorHint != "" {
		t.Errorf("升级前的历史尝试两列应为空串：%+v", got.Attempts)
	}

	// 新写入的尝试带上游模型与错误摘要，读回一致。
	u2 := mustUpstream(t, s2, "B", "m2")
	call2 := &model.Call{RequestID: model.NewRequestID(), StartedAt: s2.Now(), ModelName: "g",
		InboundProtocol: model.ProtocolAnthropic, FinishedAt: s2.Now() + 20, Outcome: model.OutcomeCallerError,
		HTTPStatus: 400, ErrorHint: "The reasoning_content must be passed back"}
	call2.Attempts = []model.Attempt{{Seq: 1, UpstreamID: u2.ID, UpstreamModel: "m2", UpstreamName: "B",
		StartedAt: call2.StartedAt, FinishedAt: call2.FinishedAt, Outcome: model.AttemptCallerError,
		HTTPStatus: &status, ErrorHint: "The reasoning_content must be passed back"}}
	if err := s2.RecordCall(ctx, call2); err != nil {
		t.Fatal(err)
	}
	got2, err := s2.GetCall(ctx, call2.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got2.Attempts) != 1 || got2.Attempts[0].UpstreamModel != "m2" ||
		got2.Attempts[0].ErrorHint != "The reasoning_content must be passed back" {
		t.Errorf("新尝试应带上游模型与错误摘要：%+v", got2.Attempts)
	}
	if got2.ErrorHint != "The reasoning_content must be passed back" {
		t.Errorf("调用的错误摘要应保存：%q", got2.ErrorHint)
	}
}
