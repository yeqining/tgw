package store

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"testing"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

func mustGroup(t *testing.T, s *Store, name string) *model.TokenGroup {
	t.Helper()
	us, err := s.ListUpstreams(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var upstreamID int64
	if len(us) == 0 {
		upstreamID = mustUpstream(t, s, "A", "m1").ID
	} else {
		upstreamID = us[0].ID
	}
	g, err := s.CreateGroup(context.Background(), GroupInput{ModelName: name,
		Members: []model.GroupMember{{UpstreamID: upstreamID, UpstreamModel: "m1", Weight: 1}}})
	if err != nil {
		t.Fatalf("创建 token group %s 失败：%v", name, err)
	}
	return g
}

// keyGroupIDs 直接查数据库，取一个 Key 绑定的 token group 集合（不变式的权威来源）。
func keyGroupIDs(t *testing.T, s *Store, keyID int64) []int64 {
	t.Helper()
	rows, err := s.DB().QueryContext(context.Background(),
		"SELECT token_group_id FROM key_groups WHERE key_id = ? ORDER BY token_group_id", keyID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, id)
	}
	return out
}

func sameInts(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func assertKeyBinding(t *testing.T, s *Store, agent *model.AgentProfile, want ...int64) {
	t.Helper()
	if agent.KeyID == nil {
		t.Fatalf("已启用的 agent 应有 Key")
	}
	got := keyGroupIDs(t, s, *agent.KeyID)
	if !sameInts(got, want) {
		t.Errorf("Key 绑定的组不对：得到 %v，应为 %v", got, want)
	}
	// 两档配置也要与之一致（data-model.md 第 6 节的不变式）
	tiers, err := s.TiersOf(context.Background(), agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	var tierGroups []int64
	for _, tr := range tiers {
		tierGroups = append(tierGroups, tr.TokenGroupID)
	}
	// 两个序列都按 id 排序后比较（TiersOf 按 tier 排序，main 在前）
	sort.Slice(tierGroups, func(i, j int) bool { return tierGroups[i] < tierGroups[j] })
	if !sameInts(got, tierGroups) {
		t.Errorf("Key 绑定的组应恰好等于各档 token_group_id 的集合：绑定 %v，各档 %v", got, tierGroups)
	}
}

// TestAgentEnableDisableLifecycle 覆盖 FR-104、FR-105、FR-107 与 data-model 第 7 节：
// 启用时签发 Key 并加密留存明文；停用时清除密文、吊销 Key；再次启用得到新 Key。
func TestAgentEnableDisableLifecycle(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	g := mustGroup(t, s, "main")
	// 登记一个未启用的 agent
	a, err := s.CreateAgent(ctx, AgentInput{Kind: model.KindClaudeCode, Name: "claude-code", ExePath: `C:\npm\claude.cmd`, Version: "2.1.325"})
	if err != nil {
		t.Fatal(err)
	}
	// 未确认风险时不能启用
	if _, _, err := s.EnableAgent(ctx, a.ID, EnableAgentInput{MainGroupID: g.ID, BaseURL: "http://127.0.0.1:8787"}); !model.IsValidation(err) {
		t.Fatalf("未确认无人值守风险时启用应是校验错误，得到 %v", err)
	}
	a, plain, err := s.EnableAgent(ctx, a.ID, EnableAgentInput{MainGroupID: g.ID, AckUnattended: true, BaseURL: "http://127.0.0.1:8787"})
	if err != nil {
		t.Fatal(err)
	}
	if plain == "" || len(plain) < 20 {
		t.Fatalf("启用应返回 Key 明文")
	}
	if !a.Enabled || !a.UnattendedAck || a.KeyID == nil || a.BaseURL != "http://127.0.0.1:8787" {
		t.Errorf("启用后的 agent 不对：%+v", a)
	}
	assertKeyBinding(t, s, a, g.ID)
	// 明文能用：它就是那把 Key
	k, err := s.GetKey(ctx, *a.KeyID)
	if err != nil || string(k.KeyHash) != string(crypto.HashKey(plain)) || k.Name != "agent:claude-code" {
		t.Errorf("Key 不对：%+v err=%v", k, err)
	}
	// 留存的密文能解回明文
	stored, err := s.AgentKeySecret(ctx, a.ID)
	if err != nil || stored != plain {
		t.Errorf("留存的 Key 明文不对：%q err=%v", stored, err)
	}
	// 停用：吊销 Key、清除密文，两档的行保留
	if err := s.DisableAgent(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	k, _ = s.GetKey(ctx, *a.KeyID)
	if k.Status != model.KeyRevoked {
		t.Errorf("停用应吊销 Key，得到 %s", k.Status)
	}
	if _, err := s.AgentKeySecret(ctx, a.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("停用后密文应被清除，得到 %v", err)
	}
	tiers, _ := s.TiersOf(ctx, a.ID)
	if len(tiers) != 1 || tiers[0].Tier != model.TierMain || tiers[0].TokenGroupID != g.ID {
		t.Errorf("停用后两档的行应保留：%+v", tiers)
	}
	// 再次启用：新 Key（旧的已吊销），沿用保留的两档
	oldKey := *a.KeyID
	a2, plain2, err := s.EnableAgent(ctx, a.ID, EnableAgentInput{MainGroupID: g.ID, AckUnattended: true, BaseURL: "http://127.0.0.1:8787"})
	if err != nil {
		t.Fatal(err)
	}
	if *a2.KeyID == oldKey || plain2 == plain {
		t.Errorf("再次启用应签发新 Key")
	}
	if old, err := s.GetKey(ctx, oldKey); err != nil || old.Status != model.KeyRevoked {
		t.Errorf("旧 Key 应仍是已吊销：%+v err=%v", old, err)
	} else if old.Name != "agent:claude-code#"+strconv.FormatInt(oldKey, 10) {
		t.Errorf("旧 Key 应已让出名字，得到 %q", old.Name)
	}
	assertKeyBinding(t, s, a2, g.ID)
}

// TestAgentKeySecretAADBound 覆盖「密文不能被挪到另一个 agent 上解密」（data-model 第 7 节）。
func TestAgentKeySecretAADBound(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	g := mustGroup(t, s, "main")
	a, _, err := s.EnableAgent(ctx, mustAgent(t, s, "one"), EnableAgentInput{MainGroupID: g.ID, AckUnattended: true})
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := s.EnableAgent(ctx, mustAgent(t, s, "two"), EnableAgentInput{MainGroupID: g.ID, AckUnattended: true})
	if err != nil {
		t.Fatal(err)
	}
	// 把 one 的密文原样抄到 two 上：AAD 里带 id，解不开
	if _, err := s.DB().ExecContext(ctx, `UPDATE agent_profiles SET key_secret_ct = ?, key_secret_nonce = ? WHERE id = ?`,
		a.KeySecretCT, a.KeySecretNonce, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AgentKeySecret(ctx, b.ID); err == nil {
		t.Errorf("挪过来的密文不应当被解开")
	}
}

// TestAgentChangeGroupsKeepKey 覆盖 FR-146「换组不换 Key」：T108 的五种情形。
func TestAgentChangeGroupsKeepKey(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	g1 := mustGroup(t, s, "g1")
	g2 := mustGroup(t, s, "g2")
	g3 := mustGroup(t, s, "g3")
	a, _, err := s.EnableAgent(ctx, mustAgent(t, s, "cc"), EnableAgentInput{MainGroupID: g1.ID, AckUnattended: true})
	if err != nil {
		t.Fatal(err)
	}
	keyID := *a.KeyID
	before, _ := s.GetKey(ctx, keyID)

	// 情形 1：启用只绑主配置
	assertKeyBinding(t, s, a, g1.ID)
	// 情形 2：设置子 agent 配置，加一个组
	if _, err := s.SetTierTx(ctx, nil, a.ID, model.TierSubagent, g2.ID); err != nil {
		t.Fatal(err)
	}
	a, _ = s.GetAgent(ctx, a.ID)
	assertKeyBinding(t, s, a, g1.ID, g2.ID)
	// 情形 3：换子 agent 配置的组（一减一加）
	if _, err := s.SetTierTx(ctx, nil, a.ID, model.TierSubagent, g3.ID); err != nil {
		t.Fatal(err)
	}
	a, _ = s.GetAgent(ctx, a.ID)
	assertKeyBinding(t, s, a, g1.ID, g3.ID)
	// 情形 4：清除子 agent 配置，减一个组
	if err := s.DeleteTierTx(ctx, nil, a.ID, model.TierSubagent); err != nil {
		t.Fatal(err)
	}
	a, _ = s.GetAgent(ctx, a.ID)
	assertKeyBinding(t, s, a, g1.ID)
	// 情形 5：换主配置的组，旧组若仍是子 agent 配置的组则保留。到达这个状态要绕一下——
	// 两档不能相同，所以不能直接把子 agent 配置设成当前的主配置组 g1：
	//   子 agent 设为 g2 → 主配置 g1 换到 g3（g1 移除）→ 子 agent 设回 g1 → 主配置 g3 换到 g2。
	// 最后一步 g3 移除，而 g1 因仍是子 agent 配置的组被保留。
	if _, err := s.SetTierTx(ctx, nil, a.ID, model.TierSubagent, g2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetTierTx(ctx, nil, a.ID, model.TierMain, g3.ID); err != nil {
		t.Fatal(err)
	}
	a, _ = s.GetAgent(ctx, a.ID)
	assertKeyBinding(t, s, a, g2.ID, g3.ID)
	if _, err := s.SetTierTx(ctx, nil, a.ID, model.TierSubagent, g1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetTierTx(ctx, nil, a.ID, model.TierMain, g2.ID); err != nil {
		t.Fatal(err)
	}
	a, _ = s.GetAgent(ctx, a.ID)
	assertKeyBinding(t, s, a, g1.ID, g2.ID)

	// 整个过程 issued_keys 的行不变
	after, _ := s.GetKey(ctx, keyID)
	if *a.KeyID != keyID || after.Status != before.Status || after.CreatedAt != before.CreatedAt ||
		string(after.KeyHash) != string(before.KeyHash) || after.Name != before.Name {
		t.Errorf("换组不应换 Key：之前 %+v，之后 %+v", before, after)
	}
	// 留存的明文也还能用（密文没动）
	if _, err := s.AgentKeySecret(ctx, a.ID); err != nil {
		t.Errorf("换组不应影响留存的明文：%v", err)
	}
}

// TestSetTierTxRules 覆盖 contracts/dashboard-api.md 2.4 节：组不存在、两档相同、Codex 不支持子 agent 配置。
func TestSetTierTxRules(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	g1, g2 := mustGroup(t, s, "g1"), mustGroup(t, s, "g2")
	a, _, err := s.EnableAgent(ctx, mustAgent(t, s, "cc"), EnableAgentInput{MainGroupID: g1.ID, AckUnattended: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetTierTx(ctx, nil, a.ID, model.TierSubagent, 999); !model.IsValidation(err) {
		t.Errorf("组不存在应是校验错误，得到 %v", err)
	}
	if _, err := s.SetTierTx(ctx, nil, a.ID, model.TierSubagent, g1.ID); !errors.Is(err, ErrTierConflict) {
		t.Errorf("与主配置相同应是 ErrTierConflict，得到 %v", err)
	}
	if _, err := s.SetTierTx(ctx, nil, a.ID, model.TierMain, g1.ID); !errors.Is(err, ErrUnchanged) {
		t.Errorf("主配置换成相同的组应是 ErrUnchanged，得到 %v", err)
	}
	// Codex 不支持子 agent 配置
	c, err := s.CreateAgent(ctx, AgentInput{Kind: model.KindCodex, Name: "codex", ExePath: `C:\npm\codex.cmd`})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err = s.EnableAgent(ctx, c.ID, EnableAgentInput{MainGroupID: g1.ID, AckUnattended: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetTierTx(ctx, nil, c.ID, model.TierSubagent, g2.ID); !errors.Is(err, ErrSubagentUnsupported) {
		t.Errorf("Codex 设子 agent 配置应是 ErrSubagentUnsupported，得到 %v", err)
	}
	// 没有子 agent 配置时清除 → ErrNotFound
	if err := s.DeleteTierTx(ctx, nil, a.ID, model.TierSubagent); !errors.Is(err, ErrNotFound) {
		t.Errorf("没有子 agent 配置时清除应是 ErrNotFound，得到 %v", err)
	}
	// 未启用的 agent 不能设置子 agent 配置
	if err := s.DisableAgentTx(ctx, nil, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetTierTx(ctx, nil, a.ID, model.TierSubagent, g2.ID); !errors.Is(err, ErrAgentDisabled) {
		t.Errorf("未启用的 agent 设子 agent 配置应是 ErrAgentDisabled，得到 %v", err)
	}
}

func mustAgent(t *testing.T, s *Store, name string) int64 {
	t.Helper()
	a, err := s.CreateAgent(context.Background(), AgentInput{Kind: model.KindClaudeCode, Name: name, ExePath: `C:\npm\claude.cmd`})
	if err != nil {
		t.Fatal(err)
	}
	return a.ID
}
