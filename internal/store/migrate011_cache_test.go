package store

import (
	"context"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

func TestMigration011LegacyGroups(t *testing.T) {
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	clock := model.NewFake(time.Now())
	s, err := Open(ctx, dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	g, err := s.CreateGroup(ctx, GroupInput{ModelName: "existing"})
	if err != nil {
		t.Fatal(err)
	}
	if g.RoutingStrategy != "session" {
		t.Fatal("默认策略错误")
	}
	c := model.Call{RequestID: "history", StartedAt: 1, FinishedAt: 2, ModelName: g.ModelName, TokenGroupID: &g.ID, InboundProtocol: model.ProtocolOpenAI, Outcome: model.OutcomeSuccess, HTTPStatus: 200}
	if err := s.RecordCall(ctx, &c); err != nil {
		t.Fatal(err)
	}
	for table, cols := range map[string][]string{
		"token_groups":  {"routing_strategy"},
		"calls":         {"cache_read_tokens", "cache_write_tokens", "routing_reason", "session_source", "session_hash", "switch_reason", "routing_strategy", "affinity_hit", "affinity_changed"},
		"call_attempts": {"cache_read_tokens", "cache_write_tokens", "routing_reason"},
	} {
		for _, col := range cols {
			if _, err := s.DB().Exec("ALTER TABLE " + table + " DROP COLUMN " + col); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := s.DB().Exec("DELETE FROM schema_migrations WHERE version='011_cache_routing'"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := Open(ctx, dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	saved, err := upgraded.UpdateGroup(ctx, g.ID, GroupInput{ModelName: "edited"})
	if err != nil || saved.RoutingStrategy != "legacy" {
		t.Fatalf("旧组升级或修改错误 %+v %v", saved, err)
	}
	old, err := upgraded.GetCall(ctx, c.RequestID)
	if err != nil || old.CacheReadTokens != nil || old.CacheWriteTokens != nil || old.RoutingStrategy != "" {
		t.Fatalf("历史用量应为未知 %+v %v", old, err)
	}
}
