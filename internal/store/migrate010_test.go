package store

import (
	"context"
	"database/sql"
	"strconv"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

// TestMigration010WidensAgentKind 验证只差迁移 010 的库升级到 010（specs/006-openworker-execution
// data-model.md 第 4 节的逐项断言）：agent_profiles.kind 的 CHECK 增加 openworker，task_drafts 加可空的
// 执行策略。重点是 agent_profiles 是被引用的父表——升级不能触发级联删除或置空。
//
// 做法与迁移 004、007 的测试相同：先让全部迁移跑完，再把库还原成「升级前」的结构并灌入带引用的数据，
// 关闭后重新打开触发迁移 010。009_member_runtime（v0.3 的健康判定）留在原位：它与这一份互不相干。
func TestMigration010WidensAgentKind(t *testing.T) {
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC))
	s, err := Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	// 中途 Fatal 时也要关库：Windows 下库文件被占着，临时目录删不掉。
	t.Cleanup(func() { s.Close() })
	ctx := context.Background()
	db := s.DB()

	// ---- 还原成升级前的结构 ----
	// kind 换回旧的 CHECK（同样只能换列，理由见迁移文件）；task_drafts 去掉 execution 列；删掉 010 的登记。
	const revertKind = `
ALTER TABLE agent_profiles ADD COLUMN kind_old TEXT;
UPDATE agent_profiles SET kind_old = kind;
ALTER TABLE agent_profiles DROP COLUMN kind;
ALTER TABLE agent_profiles ADD COLUMN kind TEXT NOT NULL DEFAULT 'claude-code'
  CHECK (kind IN ('claude-code', 'codex'));
UPDATE agent_profiles SET kind = kind_old WHERE kind_old IS NOT NULL AND kind_old <> kind;
ALTER TABLE agent_profiles DROP COLUMN kind_old;`
	for _, stmt := range []string{
		"ALTER TABLE task_drafts DROP COLUMN execution",
		revertKind,
		"DELETE FROM schema_migrations WHERE version = '010_openworker_kind'",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("还原到升级前的结构失败（%s）：%v", stmt, err)
		}
	}
	// 前置：升级前的结构下 openworker 存不进去，否则这个用例没有还原到升级前。
	if _, err := db.ExecContext(ctx,
		`INSERT INTO agent_profiles (kind, name, created_at, updated_at) VALUES ('openworker', 'pre', 1, 1)`); err == nil {
		t.Fatal("旧 CHECK 下 openworker 应当被拒绝，否则没有还原到升级前")
	}

	// 两个 agent 都走真实的启用路径（发对外 Key、写密文、绑定 key_id、建 main 档）。
	// cc 再手动换一条已知明文的密文并加一个 subagent 档，让快照里有三行档、且密文可核对。
	// subagent 档必须用另一个组（两档不能相同），且只有 Claude Code 支持。
	u := mustUpstream(t, s, "A", "m1")
	g, err := s.CreateGroup(ctx, GroupInput{ModelName: "g", Members: []model.GroupMember{{UpstreamID: u.ID, UpstreamModel: "m1", Weight: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	g2, err := s.CreateGroup(ctx, GroupInput{ModelName: "g2", Members: []model.GroupMember{{UpstreamID: u.ID, UpstreamModel: "m1", Weight: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	agent := func(name string, k model.AgentKind, maxRun *int64, maxConc *int) *model.AgentProfile {
		t.Helper()
		a, err := s.CreateAgent(ctx, AgentInput{Kind: k, Name: name, ExePath: `C:\agents\` + name + `.exe`, Version: "1.0.0",
			CmdTemplate: "--flag", MaxRunMS: maxRun, MaxConcurrent: maxConc})
		if err != nil {
			t.Fatalf("创建 agent %s 失败：%v", name, err)
		}
		return a
	}
	cc := agent("cc", model.KindClaudeCode, int64Ptr(3_600_000), intPtr(2))
	cx := agent("cx", model.KindCodex, nil, nil)
	for _, id := range []int64{cc.ID, cx.ID} {
		if _, _, err := s.EnableAgent(ctx, id, EnableAgentInput{AckUnattended: true, MainGroupID: g.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetKeySecret(ctx, cc.ID, "sk-test-plaintext-must-not-change"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetTierTx(ctx, nil, cc.ID, model.TierSubagent, g2.ID); err != nil {
		t.Fatal(err)
	}
	proj, err := s.CreateProject(ctx, ProjectInput{Name: "p", Cwd: t.TempDir(), DefaultAgentID: &cc.ID})
	if err != nil {
		t.Fatal(err)
	}
	// 旧表尚无 execution 列，用升级前的列集准备数据。
	d1 := &model.TaskDraft{}
	res, err := db.ExecContext(ctx, `INSERT INTO task_drafts(project_id,title,user_prompt,agent_id,created_at,updated_at) VALUES (?, 'd1', 'u', ?, 1,1)`, proj.ID, cx.ID)
	if err != nil {
		t.Fatal(err)
	}
	d1.ID, err = res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO task_drafts(project_id,title,user_prompt,sort_order,created_at,updated_at) VALUES (?, 'd2', 'u',1,1,1)`, proj.ID); err != nil {
		t.Fatal(err)
	}

	// ---- 升级前的快照：行数、排序后的主键与引用、每行全部列的值、自增序列 ----
	// agent_profiles 的列顺序升级后会变（kind 排到最后），所以按「列名=值」比较，不按位置。
	snapshot := func(q *sql.DB) (map[string]string, error) {
		out := map[string]string{}
		for _, c := range [][2]string{
			{"agent", "SELECT * FROM agent_profiles ORDER BY id"},
			{"tiers", "SELECT * FROM agent_tiers ORDER BY agent_id, tier"},
			{"project_agent", "SELECT id, default_agent_id FROM projects ORDER BY id"},
			{"draft_agent", "SELECT id, agent_id FROM task_drafts ORDER BY id"},
			{"seq", "SELECT * FROM sqlite_sequence WHERE name = 'agent_profiles'"},
		} {
			rs, err := q.QueryContext(ctx, c[1])
			if err != nil {
				return nil, err
			}
			cols, err := rs.Columns()
			if err != nil {
				rs.Close()
				return nil, err
			}
			for rs.Next() {
				vals := make([]any, len(cols))
				ptrs := make([]any, len(cols))
				for i := range vals {
					ptrs[i] = &vals[i]
				}
				if err := rs.Scan(ptrs...); err != nil {
					rs.Close()
					return nil, err
				}
				line := ""
				for i, v := range vals {
					if b, ok := v.([]byte); ok {
						v = string(b)
					}
					line += cols[i] + "=" + fmtValue(v) + " "
				}
				out[c[0]+"|"+line] = line
			}
			if err := rs.Err(); err != nil {
				rs.Close()
				return nil, err
			}
			rs.Close()
		}
		return out, nil
	}
	// 再插一行再删掉，把自增序列推到比最大 id 大的位置：升级后新行的编号要接在它后面，而不是复用。
	extra := agent("extra", model.KindClaudeCode, nil, nil)
	if err := s.DeleteAgent(ctx, extra.ID); err != nil {
		t.Fatal(err)
	}
	var maxID, seq int64
	if err := db.QueryRowContext(ctx, "SELECT MAX(id) FROM agent_profiles").Scan(&maxID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "SELECT seq FROM sqlite_sequence WHERE name = 'agent_profiles'").Scan(&seq); err != nil {
		t.Fatal(err)
	}
	before, err := snapshot(db)
	if err != nil {
		t.Fatal(err)
	}
	if maxID != 2 || seq != 3 {
		t.Fatalf("前置：最大 id 应为 2、自增序列应为 3，得到 %d / %d", maxID, seq)
	}
	s.Close()

	// ---- 重新打开：执行迁移 010 ----
	s2, err := Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatalf("升级后重新打开失败：%v", err)
	}
	t.Cleanup(func() { s2.Close() })
	db2 := s2.DB()
	var applied int
	if err := db2.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM schema_migrations WHERE version = '010_openworker_kind'").Scan(&applied); err != nil || applied != 1 {
		t.Errorf("迁移 010 应被登记：applied=%d err=%v", applied, err)
	}

	// 1. 行数、每行的全部列值（含密文列）、引用、自增序列与升级前逐项相同。
	after, err := snapshot(db2)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Errorf("升级前后行数不同：前 %d 后 %d", len(before), len(after))
	}
	for k, v := range before {
		got, ok := after[k]
		if !ok {
			t.Errorf("升级后丢失一行：%s", kindOf(k))
			continue
		}
		if got != v {
			t.Errorf("升级后一行的值变了：%s", kindOf(k))
		}
	}
	// 密文列没被动过：升级后仍能用主密钥解出原来的 Key。
	if secret, err := s2.AgentKeySecret(ctx, cc.ID); err != nil || secret != "sk-test-plaintext-must-not-change" {
		t.Errorf("升级后 agent 的 Key 密文应仍能解出原值：err=%v", err)
	}

	// 2. kind 接受 openworker；其余 CHECK 与唯一约束仍生效。
	ow, err := s2.CreateAgent(ctx, AgentInput{Kind: model.KindOpenWorker, Name: "ow", Version: "0.1.0-beta.7"})
	if err != nil {
		t.Fatalf("升级后应能登记 openworker：%v", err)
	}
	if ow.ID != seq+1 {
		t.Errorf("自增序列应接续：新行 id 应为 %d（原序列 3），得到 %d", seq+1, ow.ID)
	}
	for name, stmt := range map[string]string{
		"未知 kind":             `INSERT INTO agent_profiles (kind, name, created_at, updated_at) VALUES ('bogus', 'x1', 1, 1)`,
		"max_run_ms 小于 1000":  `INSERT INTO agent_profiles (kind, name, max_run_ms, created_at, updated_at) VALUES ('openworker', 'x2', 999, 1, 1)`,
		"max_concurrent 小于 1": `INSERT INTO agent_profiles (kind, name, max_concurrent, created_at, updated_at) VALUES ('openworker', 'x3', 0, 1, 1)`,
		"重复 name":             `INSERT INTO agent_profiles (kind, name, created_at, updated_at) VALUES ('openworker', 'cc', 1, 1)`,
		"key_id 指向不存在的对外 Key": `INSERT INTO agent_profiles (kind, name, key_id, created_at, updated_at) VALUES ('openworker', 'x5', 999999, 1, 1)`,
	} {
		if _, err := db2.ExecContext(ctx, stmt); err == nil {
			t.Errorf("升级后「%s」仍应被拒绝", name)
		}
	}
	// 旧 agent 读出来种类不变。
	if got, _ := s2.GetAgent(ctx, cc.ID); got == nil || got.Kind != model.KindClaudeCode {
		t.Errorf("升级后旧 agent 的 kind 应保持 claude-code：%+v", got)
	}

	// 3. 外键行为照旧：删除对外 Key 置空 key_id；删除 agent 级联删档、置空项目与草稿的引用。
	var fk int
	if err := db2.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
		t.Errorf("升级后外键应保持开启：fk=%d err=%v", fk, err)
	}
	cxKeyID := sql.NullInt64{}
	if err := db2.QueryRowContext(ctx, "SELECT key_id FROM agent_profiles WHERE id = ?", cx.ID).Scan(&cxKeyID); err != nil || !cxKeyID.Valid {
		t.Fatalf("前置：升级后 cx 应仍绑定对外 Key：valid=%v err=%v", cxKeyID.Valid, err)
	}
	if err := s2.DeleteKey(ctx, cxKeyID.Int64); err != nil {
		t.Fatal(err)
	}
	var nullKey sql.NullInt64
	if err := db2.QueryRowContext(ctx, "SELECT key_id FROM agent_profiles WHERE id = ?", cx.ID).Scan(&nullKey); err != nil || nullKey.Valid {
		t.Errorf("升级后删除对外 Key 应置空 agent 的 key_id：valid=%v err=%v", nullKey.Valid, err)
	}
	// 外键的级联删除与置空：直接删 agent 那一行。不能走 DeleteAgent——它先显式删档再删 agent，
	// 那样「档被级联删除」是代码做的，验证不到外键。
	// 先停用（DeleteAgent 的规则；停用本身保留两档的行，见 disableAgentTx），再确认档还在，然后裸删。
	if err := s2.DisableAgent(ctx, cx.ID); err != nil {
		t.Fatal(err)
	}
	var tiersBefore int
	if err := db2.QueryRowContext(ctx, "SELECT COUNT(*) FROM agent_tiers WHERE agent_id = ?", cx.ID).Scan(&tiersBefore); err != nil || tiersBefore != 1 {
		t.Fatalf("前置：停用后 cx 的 main 档应还在（tiers=%d err=%v）", tiersBefore, err)
	}
	if _, err := db2.ExecContext(ctx, "DELETE FROM agent_profiles WHERE id = ?", cx.ID); err != nil {
		t.Fatal(err)
	}
	for name, q := range map[string]string{
		"agent 的档（级联删除）": "SELECT COUNT(*) FROM agent_tiers WHERE agent_id = " + strconv.FormatInt(cx.ID, 10),
		"草稿的 agent（置空）":  "SELECT COUNT(*) FROM task_drafts WHERE id = " + strconv.FormatInt(d1.ID, 10) + " AND agent_id IS NOT NULL",
	} {
		var n int
		if err := db2.QueryRowContext(ctx, q).Scan(&n); err != nil || n != 0 {
			t.Errorf("删除 agent 后「%s」：%d 行残留（应为 0）err=%v", name, n, err)
		}
	}
	// 项目的默认 agent 指向 cc（它还在）：删 cc 时才置空。同样先停用再裸删。
	if err := s2.DisableAgent(ctx, cc.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db2.ExecContext(ctx, "DELETE FROM agent_profiles WHERE id = ?", cc.ID); err != nil {
		t.Fatal(err)
	}
	var projAgent sql.NullInt64
	if err := db2.QueryRowContext(ctx, "SELECT default_agent_id FROM projects WHERE id = ?", proj.ID).Scan(&projAgent); err != nil || projAgent.Valid {
		t.Errorf("删除 agent 后项目的 default_agent_id 应被置空：valid=%v err=%v", projAgent.Valid, err)
	}
	var ccTiers int
	if err := db2.QueryRowContext(ctx, "SELECT COUNT(*) FROM agent_tiers WHERE agent_id = ?", cc.ID).Scan(&ccTiers); err != nil || ccTiers != 0 {
		t.Errorf("删除 agent 后它的两档应被级联删除：rows=%d err=%v", ccTiers, err)
	}
	rows, err := db2.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	violations := 0
	for rows.Next() {
		violations++
	}
	rows.Close()
	if violations != 0 {
		t.Errorf("升级后 foreign_key_check 违规数应为 0，得到 %d", violations)
	}

	// 4. 草稿的执行策略列：升级前已有的草稿读出来是没有策略。
	for _, id := range []int64{d1.ID, d1.ID + 1} {
		var raw string
		if err := db2.QueryRowContext(ctx, "SELECT execution FROM task_drafts WHERE id = ?", id).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		if raw != "null" {
			t.Errorf("升级前已有的草稿 #%d 的 execution 应为 null，得到 %q", id, raw)
		}
	}
}

// kindOf 取快照键里的类别名（竖线之前），报错时只说明是哪一类的行，不泄露内容（agent 行里有密文）。
func kindOf(k string) string {
	for i := 0; i < len(k); i++ {
		if k[i] == '|' {
			return k[:i]
		}
	}
	return k
}

// fmtValue 把 SQL 值转成可比对的文本（nil 记作 "<NULL>"）。
func fmtValue(v any) string {
	switch x := v.(type) {
	case nil:
		return "<NULL>"
	case []byte:
		return string(x)
	case string:
		return x
	case int64:
		return strconv.FormatInt(x, 10)
	}
	return ""
}
