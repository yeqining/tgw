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

func newTestStore(t *testing.T) (*Store, *model.Fake, string) {
	t.Helper()
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC))
	s, err := Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, clock, dir
}

func mustUpstream(t *testing.T, s *Store, name string, models ...string) *model.Upstream {
	t.Helper()
	u, err := s.CreateUpstream(context.Background(), UpstreamInput{
		Name: name, BaseURL: "http://127.0.0.1:9901/", Protocol: model.ProtocolOpenAI,
		Credential: "secret-" + name, HasCredential: true, Models: models,
	})
	if err != nil {
		t.Fatalf("创建上游 %s 失败：%v", name, err)
	}
	return u
}

func TestOpenMigratesAndReopens(t *testing.T) {
	s, _, dir := newTestStore(t)
	if _, err := s.ListUpstreams(context.Background()); err != nil {
		t.Fatalf("迁移后无法查询：%v", err)
	}
	key, _ := crypto.LoadOrCreateMasterKey(dir)
	s.Close()
	s2, err := Open(context.Background(), dir, model.NewFake(time.Now()), key)
	if err != nil {
		t.Fatalf("重新打开失败：%v", err)
	}
	s2.Close()
}

func TestSettingsRoundTrip(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	got, err := s.GetSettings(ctx)
	if err != nil || got.Health.FailureThreshold != 3 || got.Listen.Port != 8787 {
		t.Fatalf("默认设置不对：%+v err=%v", got, err)
	}
	want := model.DefaultSettings()
	want.Listen.Port = 9000
	want.Health.CooldownBaseMS = 5000
	want.Timezone = "Asia/Tokyo"
	if err := s.SetSettings(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetSettings(ctx)
	if got.Listen.Port != 9000 || got.Health.CooldownBaseMS != 5000 || got.Timezone != "Asia/Tokyo" ||
		got.Health.FailureThreshold != 3 {
		t.Errorf("保存后的设置不对：%+v", got)
	}
}

// TestScheduleSettingsRoundTrip 覆盖 T107：settings 表新增键 schedule，GetSettings 读出、setSettingsTx 写入。
func TestScheduleSettingsRoundTrip(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	// v0.1 的库里没有 schedule 键：读出的是默认值
	got, err := s.GetSettings(ctx)
	if err != nil || got.Schedule.MaxConcurrent != 3 || got.Schedule.RetryIntervalMS != 1_800_000 ||
		got.Schedule.QuotaWaitMaxMS != 43_200_000 || got.Schedule.LowMaxWaitMS != 3_600_000 ||
		!got.Schedule.WorkdirExclusive || got.Schedule.PauseAll || got.Schedule.PromptTemplate != model.DefaultPromptTemplate {
		t.Fatalf("默认调度设置不对：%+v err=%v", got.Schedule, err)
	}
	// 从库里真的没有这个键（不是从别处读到的）
	var n int
	if err := s.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM settings WHERE key = 'schedule'").Scan(&n); err != nil || n != 0 {
		t.Errorf("新库不应预先写入 schedule 键：n=%d err=%v", n, err)
	}
	want := got
	want.Schedule.MaxConcurrent = 5
	want.Schedule.RetryIntervalMS = 600_000
	want.Schedule.QuotaWaitMaxMS = 7_200_000
	want.Schedule.LowMaxWaitMS = 0
	want.Schedule.WorkdirExclusive = false
	want.Schedule.PauseAll = true
	want.Schedule.PromptTemplate = "只按我的说明做。"
	want.Schedule.ScanPaths = []string{`D:\tools\npm`, `/opt/bin`}
	if err := s.SetSettings(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetSettings(ctx)
	if got.Schedule.MaxConcurrent != 5 || got.Schedule.RetryIntervalMS != 600_000 || got.Schedule.QuotaWaitMaxMS != 7_200_000 ||
		got.Schedule.LowMaxWaitMS != 0 || got.Schedule.WorkdirExclusive || !got.Schedule.PauseAll ||
		got.Schedule.PromptTemplate != "只按我的说明做。" || len(got.Schedule.ScanPaths) != 2 || got.Schedule.ScanPaths[1] != "/opt/bin" {
		t.Errorf("保存后的调度设置不对：%+v", got.Schedule)
	}
	// v0.1 的其他设置不受影响
	if got.Listen.Port != 8787 || got.Health.FailureThreshold != 3 {
		t.Errorf("其他设置不应被改动：%+v", got)
	}
	// 写入的 JSON 字段名与契约一致
	var raw string
	if err := s.DB().QueryRowContext(ctx, "SELECT value FROM settings WHERE key = 'schedule'").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"maxConcurrent", "retryIntervalMs", "quotaWaitMaxMs", "lowMaxWaitMs",
		"workdirExclusive", "promptTemplate", "scanPaths", "pauseAll"} {
		if !strings.Contains(raw, `"`+key+`":`) {
			t.Errorf("schedule 的 JSON 缺少字段 %s：%s", key, raw)
		}
	}
	// 旧库升级：settings 里没有 schedule 键时读出默认值（迁移 004 不写任何行）
	if _, err := s.DB().ExecContext(ctx, "DELETE FROM settings WHERE key = 'schedule'"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetSettings(ctx)
	if got.Schedule.MaxConcurrent != 3 || got.Schedule.PauseAll {
		t.Errorf("没有 schedule 键时应读出默认值：%+v", got.Schedule)
	}
}

func TestUpstreamCredentialLifecycle(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	u := mustUpstream(t, s, "A", "m1", "m2")
	if u.CredentialHint != "…et-A" {
		t.Errorf("凭据掩码不对：%q", u.CredentialHint)
	}
	plain, err := s.UpstreamCredential(ctx, u.ID)
	if err != nil || plain != "secret-A" {
		t.Fatalf("解密出的凭据不对：%q err=%v", plain, err)
	}
	if _, err := s.CreateUpstream(ctx, UpstreamInput{Name: "A", BaseURL: "http://x", Protocol: model.ProtocolOpenAI, Credential: "x", HasCredential: true}); !errors.Is(err, ErrConflict) {
		t.Errorf("重名应当返回 ErrConflict，得到 %v", err)
	}
	if _, err := s.CreateUpstream(ctx, UpstreamInput{Name: "B", BaseURL: "http://x", Protocol: model.ProtocolOpenAI}); !model.IsValidation(err) {
		t.Errorf("缺少凭据应当是校验错误，得到 %v", err)
	}
	if _, err := s.CreateUpstream(ctx, UpstreamInput{Name: "C", BaseURL: "ftp://x", Protocol: model.ProtocolOpenAI, Credential: "x", HasCredential: true}); !model.IsValidation(err) {
		t.Errorf("非法地址应当是校验错误，得到 %v", err)
	}
	// T169：responses 只用于入站，不能建这种协议的上游（否则看板上能建出一个没法调用的上游）。
	if _, err := s.CreateUpstream(ctx, UpstreamInput{Name: "R", BaseURL: "http://x", Protocol: model.ProtocolResponses, Credential: "x", HasCredential: true}); !model.IsValidation(err) {
		t.Errorf("上游协议为 responses 应当是校验错误，得到 %v", err)
	}
	// 不带凭据的修改不改变凭据
	in := UpstreamInput{Name: "A", BaseURL: "http://127.0.0.1:9902", Protocol: model.ProtocolAnthropic, Models: []string{"m1", "m2"}}
	if _, err := s.UpdateUpstream(ctx, u.ID, in); err != nil {
		t.Fatal(err)
	}
	if plain, _ := s.UpstreamCredential(ctx, u.ID); plain != "secret-A" {
		t.Errorf("未提供凭据的修改不应改变凭据：%q", plain)
	}
	in.Credential, in.HasCredential = "rotated", true
	if _, err := s.UpdateUpstream(ctx, u.ID, in); err != nil {
		t.Fatal(err)
	}
	if plain, _ := s.UpstreamCredential(ctx, u.ID); plain != "rotated" {
		t.Errorf("凭据没有被替换：%q", plain)
	}
	if err := s.DeleteUpstream(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUpstream(ctx, u.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("重复删除应当返回 ErrNotFound，得到 %v", err)
	}
}

func TestModelRemovalGuarded(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	u := mustUpstream(t, s, "A", "m1", "m2")
	if _, err := s.CreateGroup(ctx, GroupInput{ModelName: "g", Members: []model.GroupMember{{UpstreamID: u.ID, UpstreamModel: "m1", Weight: 1}}}); err != nil {
		t.Fatal(err)
	}
	in := UpstreamInput{Name: "A", BaseURL: u.BaseURL, Protocol: u.Protocol, Models: []string{"m2"}}
	if _, err := s.UpdateUpstream(ctx, u.ID, in); !model.IsValidation(err) {
		t.Errorf("移除仍被使用的模型应当被拒绝，得到 %v", err)
	}
	in.Models = []string{"m1", "m2"}
	if _, err := s.UpdateUpstream(ctx, u.ID, in); err != nil {
		t.Errorf("保留被使用的模型时应当成功：%v", err)
	}
}

func TestGroupValidation(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	a := mustUpstream(t, s, "A", "m1")
	b := mustUpstream(t, s, "B", "m1")
	cases := map[string]GroupInput{
		"模型不在上游列表":       {ModelName: "g1", Members: []model.GroupMember{{UpstreamID: a.ID, UpstreamModel: "nope", Weight: 1}}},
		"成员重复（上游与模型都相同）": {ModelName: "g2", Members: []model.GroupMember{{UpstreamID: a.ID, UpstreamModel: "m1", Weight: 1}, {UpstreamID: a.ID, UpstreamModel: "m1", Weight: 2}}},
		"权重为零":           {ModelName: "g3", Members: []model.GroupMember{{UpstreamID: a.ID, UpstreamModel: "m1", Weight: 0}}},
		"上游不存在":          {ModelName: "g4", Members: []model.GroupMember{{UpstreamID: 999, UpstreamModel: "m1", Weight: 1}}},
		"模型名非法":          {ModelName: "bad name", Members: nil},
	}
	for name, in := range cases {
		if _, err := s.CreateGroup(ctx, in); !model.IsValidation(err) {
			t.Errorf("%s：应当是校验错误，得到 %v", name, err)
		}
	}
	if _, err := s.CreateGroup(ctx, GroupInput{ModelName: "g", Members: []model.GroupMember{{UpstreamID: a.ID, UpstreamModel: "m1", Weight: 2}, {UpstreamID: b.ID, UpstreamModel: "m1", Weight: 1}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateGroup(ctx, GroupInput{ModelName: "g"}); !errors.Is(err, ErrConflict) {
		t.Errorf("模型名重复应当返回 ErrConflict，得到 %v", err)
	}
	g := s.SnapshotGroupByName(t, "g")
	if len(g.Members) != 2 || g.Members[0].Weight != 2 {
		t.Errorf("成员不对：%+v", g.Members)
	}
}

// TestGroupSameUpstreamMultipleModels 对应规格 FR-002：同一个上游可以在一个 token group 里出现多次，
// 每条成员用它的一个模型；上游与模型都相同的成员被拒绝；读出的成员顺序稳定。
func TestGroupSameUpstreamMultipleModels(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	a := mustUpstream(t, s, "A", "m1", "m2")
	b := mustUpstream(t, s, "B", "m1")

	in := GroupInput{ModelName: "g", Members: []model.GroupMember{
		{UpstreamID: b.ID, UpstreamModel: "m1", Weight: 1},
		{UpstreamID: a.ID, UpstreamModel: "m2", Weight: 500},
		{UpstreamID: a.ID, UpstreamModel: "m1", Weight: 1000},
	}}
	g, err := s.CreateGroup(ctx, in)
	if err != nil {
		t.Fatalf("同一上游配不同模型应当可以保存：%v", err)
	}
	// 列表接口把成员顺序打乱不影响语义，但每次读出必须稳定：按上游、再按模型排序。
	want := []model.GroupMember{
		{UpstreamID: a.ID, UpstreamModel: "m1", Weight: 1000},
		{UpstreamID: a.ID, UpstreamModel: "m2", Weight: 500},
		{UpstreamID: b.ID, UpstreamModel: "m1", Weight: 1},
	}
	for i := 0; i < 3; i++ {
		got, err := s.GetGroup(ctx, g.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Members) != len(want) {
			t.Fatalf("成员数不对：%+v", got.Members)
		}
		for i := range want {
			if got.Members[i] != want[i] {
				t.Errorf("第 %d 次读出的成员[%d] 不对：得到 %+v，想要 %+v", i, i, got.Members[i], want[i])
			}
		}
	}
	// 修改时把其中一条成员换成同上游的另一个模型：仍然可以保存。
	in.Members = []model.GroupMember{
		{UpstreamID: a.ID, UpstreamModel: "m1", Weight: 1000},
		{UpstreamID: a.ID, UpstreamModel: "m2", Weight: 500},
	}
	if _, err := s.UpdateGroup(ctx, g.ID, in); err != nil {
		t.Fatalf("修改为同一上游的两条成员应当可以保存：%v", err)
	}
	got, _ := s.GetGroup(ctx, g.ID)
	if len(got.Members) != 2 || got.Members[0].UpstreamModel != "m1" || got.Members[1].UpstreamModel != "m2" {
		t.Errorf("修改后的成员不对：%+v", got.Members)
	}
	// 上游与模型都相同的两条成员：不论权重是否相同都被拒绝，并且原来的成员不被改动。
	in.Members = append([]model.GroupMember{}, got.Members...)
	in.Members[1] = model.GroupMember{UpstreamID: a.ID, UpstreamModel: "m1", Weight: 7}
	if _, err := s.UpdateGroup(ctx, g.ID, in); !model.IsValidation(err) {
		t.Errorf("上游与模型都相同的成员应当被拒绝，得到 %v", err)
	}
	after, _ := s.GetGroup(ctx, g.ID)
	if len(after.Members) != 2 || after.Members[1].UpstreamModel != "m2" {
		t.Errorf("被拒绝的修改不应改动原有成员：%+v", after.Members)
	}
	// 引用检查：这个上游只被报告一次。
	using, err := s.GroupsUsingUpstream(ctx, a.ID)
	if err != nil || len(using) != 1 || using[0].ID != g.ID {
		t.Errorf("同一个组里有多条成员时，引用它的 token group 只应报告一次：%+v err=%v", using, err)
	}
	// 删除 token group：它的全部成员（含同一上游的多条）随外键级联删除。
	if err := s.DeleteGroup(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM group_members WHERE token_group_id = ?", g.ID).Scan(&n); err != nil || n != 0 {
		t.Errorf("删除 token group 后成员应全部删除：n=%d err=%v", n, err)
	}
}

func TestKeysLifecycle(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	u := mustUpstream(t, s, "A", "m1")
	g, err := s.CreateGroup(ctx, GroupInput{ModelName: "g", Members: []model.GroupMember{{UpstreamID: u.ID, UpstreamModel: "m1", Weight: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	plain := crypto.NewPlaintext()
	k, err := s.CreateKey(ctx, KeyInput{Name: "agent-1", GroupIDs: []int64{g.ID}}, plain)
	if err != nil {
		t.Fatal(err)
	}
	if string(k.KeyHash) != string(crypto.HashKey(plain)) || k.KeyHint != crypto.Hint(plain) || k.Status != model.KeyActive {
		t.Errorf("Key 落库内容不对：%+v", k)
	}
	if _, err := s.CreateKey(ctx, KeyInput{Name: "empty"}, plain); !model.IsValidation(err) {
		t.Errorf("不绑定 token group 应当被拒绝，得到 %v", err)
	}
	if _, err := s.SetKeyStatus(ctx, k.ID, model.KeyDisabled); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetKeyStatus(ctx, k.ID, model.KeyActive); err != nil {
		t.Fatal(err)
	}
	revoked, err := s.SetKeyStatus(ctx, k.ID, model.KeyRevoked)
	if err != nil || revoked.RevokedAt == nil {
		t.Fatalf("吊销失败：%v %+v", err, revoked)
	}
	if _, err := s.SetKeyStatus(ctx, k.ID, model.KeyActive); !model.IsValidation(err) {
		t.Errorf("吊销不可逆，得到 %v", err)
	}
	if _, err := s.UpdateKey(ctx, k.ID, KeyInput{Name: "x", GroupIDs: []int64{g.ID}}); !model.IsValidation(err) {
		t.Errorf("已吊销的 Key 不应能修改，得到 %v", err)
	}
	using, err := s.KeysUsingUpstream(ctx, u.ID)
	if err != nil || len(using) != 1 || using[0].ID != k.ID {
		t.Errorf("KeysUsingUpstream 不对：%v %+v", err, using)
	}
	using, _ = s.KeysUsingGroup(ctx, g.ID)
	if len(using) != 1 {
		t.Errorf("KeysUsingGroup 不对：%+v", using)
	}
}

func TestThresholds(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	u := mustUpstream(t, s, "A", "m1")
	base := ThresholdInput{OwnerType: model.OwnerUpstream, OwnerID: u.ID, Name: "5h", WindowKind: model.WindowFixed, WindowSizeMS: 5 * model.HourMS, LimitCount: 100, Mode: model.ModeEnforce}
	th, err := s.CreateThreshold(ctx, base)
	if err != nil || th.ID == 0 {
		t.Fatalf("创建阈值失败：%v", err)
	}
	if _, err := s.CreateThreshold(ctx, base); !errors.Is(err, ErrConflict) {
		t.Errorf("同一对象下重名应当返回 ErrConflict，得到 %v", err)
	}
	bad := []ThresholdInput{
		{OwnerType: model.OwnerUpstream, OwnerID: u.ID, Name: "7h", WindowKind: model.WindowCalendar, WindowSizeMS: 7 * model.HourMS, Timezone: "Asia/Shanghai", LimitCount: 1, Mode: mode0()},
		{OwnerType: model.OwnerUpstream, OwnerID: u.ID, Name: "25h", WindowKind: model.WindowCalendar, WindowSizeMS: 25 * model.HourMS, Timezone: "Asia/Shanghai", LimitCount: 1, Mode: mode0()},
		{OwnerType: model.OwnerUpstream, OwnerID: u.ID, Name: "90s", WindowKind: model.WindowFixed, WindowSizeMS: 90_000, LimitCount: 1, Mode: mode0()},
		{OwnerType: model.OwnerUpstream, OwnerID: u.ID, Name: "zero", WindowKind: model.WindowFixed, WindowSizeMS: model.MinuteMS, LimitCount: 0, Mode: mode0()},
		{OwnerType: model.OwnerUpstream, OwnerID: 999, Name: "orphan", WindowKind: model.WindowSliding, WindowSizeMS: model.MinuteMS, LimitCount: 1, Mode: mode0()},
	}
	for i, in := range bad {
		if _, err := s.CreateThreshold(ctx, in); !model.IsValidation(err) {
			t.Errorf("用例 %d 应当是校验错误，得到 %v", i, err)
		}
	}
	daily := ThresholdInput{OwnerType: model.OwnerUpstream, OwnerID: u.ID, Name: "daily", WindowKind: model.WindowCalendar, WindowSizeMS: 24 * model.HourMS, Timezone: "Asia/Shanghai", LimitCount: 1000, Mode: mode0()}
	if _, err := s.CreateThreshold(ctx, daily); err != nil {
		t.Errorf("24 小时的日历窗口应当合法：%v", err)
	}
	if err := model.ValidateRetentionDays(1, []*model.Threshold{th}); err != nil {
		t.Errorf("1 天的保留期不短于 5 小时的窗口，应当通过：%v", err)
	}
	if err := model.ValidateRetentionDays(1, []*model.Threshold{{Name: "week", WindowSizeMS: 7 * model.DayMS}}); !model.IsValidation(err) {
		t.Errorf("保留期短于窗口长度应当被拒绝，得到 %v", err)
	}
}

func mode0() model.ThresholdMode { return model.ModeEnforce }

func TestRuntimeAndSnapshot(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	u := mustUpstream(t, s, "A", "m1")
	g, _ := s.CreateGroup(ctx, GroupInput{ModelName: "g", Members: []model.GroupMember{{UpstreamID: u.ID, UpstreamModel: "m1", Weight: 3}}})
	plain := crypto.NewPlaintext()
	k, _ := s.CreateKey(ctx, KeyInput{Name: "k", GroupIDs: []int64{g.ID}}, plain)
	th, _ := s.CreateThreshold(ctx, ThresholdInput{OwnerType: model.OwnerIssuedKey, OwnerID: k.ID, Name: "t", WindowKind: model.WindowSliding, WindowSizeMS: model.HourMS, LimitCount: 5, Mode: mode0()})

	// 上游级：只存整个上游的下架（这里是凭据失效）与最近请求结果。
	rt := &model.UpstreamRuntime{UpstreamID: u.ID, AutoState: model.AutoEjected, EjectReason: model.ReasonCredential,
		NeedsManual: true, LastErrorHint: "401", LastRequestOutcome: model.AttemptCredentialFail}
	at := s.Now()
	rt.EjectedAt, rt.LastRequestAt = &at, &at
	ok := false
	rt.LastRequestOK = &ok
	if err := s.SaveRuntime(ctx, rt); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.LoadRuntimes(ctx)
	if err != nil || loaded[u.ID] == nil || loaded[u.ID].EjectReason != model.ReasonCredential ||
		loaded[u.ID].EjectedAt == nil || loaded[u.ID].RecoverAt != nil || !loaded[u.ID].NeedsManual || loaded[u.ID].LastErrorHint != "401" {
		t.Errorf("运行状态没有正确落盘：%v %+v", err, loaded[u.ID])
	}
	if got := loaded[u.ID]; got.LastRequestAt == nil || *got.LastRequestAt != at || got.LastRequestOK == nil || *got.LastRequestOK ||
		got.LastRequestOutcome != model.AttemptCredentialFail {
		t.Errorf("最近请求结果没有正确落盘：%+v", got)
	}

	// 成员级：按「上游 + 模型」各存一份（data-model.md 2.10 节）。
	u2 := mustUpstream(t, s, "B", "m1", "m2")
	m1 := &model.MemberRuntime{UpstreamID: u2.ID, Model: "m1", AutoState: model.AutoEjected, EjectReason: model.ReasonQuota,
		ConsecutiveFailures: 3, ConsecutiveEjections: 2, InRecovery: true, RecoverySuccesses: 1, BackoffStreak: 4, LastErrorHint: "quota"}
	m1.EjectedAt, m1.RecoverAt, m1.BackoffUntil = &at, &at, &at
	m2 := &model.MemberRuntime{UpstreamID: u2.ID, Model: "m2", AutoState: model.AutoServing, ConsecutiveFailures: 1}
	for _, mc := range []*model.MemberRuntime{m1, m2} {
		if err := s.SaveMemberRuntime(ctx, mc); err != nil {
			t.Fatal(err)
		}
	}
	// 同一个成员再写一次是覆盖，不会多出一行。
	m1.ConsecutiveFailures = 0
	if err := s.SaveMemberRuntime(ctx, m1); err != nil {
		t.Fatal(err)
	}
	members, err := s.LoadMemberRuntimes(ctx)
	if err != nil || len(members) != 2 {
		t.Fatalf("成员运行状态没有正确落盘：%v %+v", err, members)
	}
	var got1, got2 *model.MemberRuntime
	for _, mc := range members {
		if mc.Model == "m1" {
			got1 = mc
		} else {
			got2 = mc
		}
	}
	if got1 == nil || got1.UpstreamID != u2.ID || got1.AutoState != model.AutoEjected || got1.EjectReason != model.ReasonQuota ||
		got1.EjectedAt == nil || got1.RecoverAt == nil || got1.BackoffUntil == nil || got1.ConsecutiveFailures != 0 ||
		got1.ConsecutiveEjections != 2 || !got1.InRecovery || got1.RecoverySuccesses != 1 || got1.BackoffStreak != 4 ||
		got1.NeedsManual || got1.LastErrorHint != "quota" {
		t.Errorf("成员 m1 的状态不对：%+v", got1)
	}
	if got2 == nil || got2.AutoState != model.AutoServing || got2.EjectReason != "" || got2.EjectedAt != nil ||
		got2.ConsecutiveFailures != 1 || got2.InRecovery || got2.BackoffUntil != nil {
		t.Errorf("成员 m2 的状态不对：%+v", got2)
	}
	// 模型从上游的模型列表里移除后，它按模型记的状态随之删除。
	if _, err := s.UpdateUpstream(ctx, u2.ID, UpstreamInput{Name: u2.Name, BaseURL: u2.BaseURL, Protocol: u2.Protocol,
		Models: []string{"m1"}}); err != nil {
		t.Fatal(err)
	}
	if members, err := s.LoadMemberRuntimes(ctx); err != nil || len(members) != 1 || members[0].Model != "m1" {
		t.Errorf("移除模型后应删除它的运行状态：%v %+v", err, members)
	}

	snap, err := s.LoadSnapshot(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Version != 7 || snap.GroupByModel("g") == nil || snap.KeyByHash[crypto.KeyHashHex(plain)] == nil ||
		len(snap.ThresholdsFor(model.OwnerIssuedKey, k.ID)) != 1 || snap.Groups[g.ID].Members[0].Weight != 3 {
		t.Errorf("快照索引不对：%+v", snap)
	}
	_ = th
}

func TestCallsAndEvents(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	u := mustUpstream(t, s, "A", "m1")
	th, _ := s.CreateThreshold(ctx, ThresholdInput{OwnerType: model.OwnerUpstream, OwnerID: u.ID, Name: "t", WindowKind: model.WindowSliding, WindowSizeMS: model.HourMS, LimitCount: 5, Mode: mode0()})

	// 受理：在事务里写入待定记录与扣减
	call := &model.Call{RequestID: model.NewRequestID(), StartedAt: s.Now(), ModelName: "g", InboundProtocol: model.ProtocolOpenAI}
	tx, _ := s.Begin(ctx)
	if err := StartCallTx(ctx, tx, call); err != nil {
		t.Fatal(err)
	}
	if err := insertChargeTx(ctx, tx, call.RequestID, th.ID, s.Now(), 0); err != nil {
		t.Fatal(err)
	}
	tx.Commit()
	if n, _ := FailStaleCount(ctx, s); n != 1 {
		t.Errorf("应当有一条待定记录，得到 %d", n)
	}
	call.FinishedAt = s.Now() + 20
	call.Outcome = model.OutcomeSuccess
	call.HTTPStatus = 200
	status := 200
	call.Attempts = []model.Attempt{{Seq: 1, UpstreamID: u.ID, UpstreamName: "A", StartedAt: call.StartedAt, FinishedAt: call.FinishedAt, Outcome: model.AttemptSuccess, HTTPStatus: &status}}
	if err := s.FinishCall(ctx, call); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetCall(ctx, call.RequestID)
	if err != nil || got.Outcome != model.OutcomeSuccess || len(got.Attempts) != 1 || got.Attempts[0].HTTPStatus == nil || *got.Attempts[0].HTTPStatus != 200 {
		t.Fatalf("读回的调用不对：%+v err=%v", got, err)
	}
	charges, _ := s.ChargesForCall(ctx, call.RequestID)
	if len(charges) != 1 || charges[0].ThresholdName != "t" {
		t.Errorf("扣减记录不对：%+v", charges)
	}
	uid := u.ID
	list, total, err := s.ListCalls(ctx, CallFilter{UpstreamID: &uid, Outcome: string(model.OutcomeSuccess)})
	if err != nil || total != 1 || len(list) != 1 {
		t.Errorf("按上游筛选不对：total=%d len=%d err=%v", total, len(list), err)
	}
	// 调用日志的列表项直接带每次尝试（规格 FR-045），内容与详情一致。
	if len(list) == 1 && (len(list[0].Attempts) != 1 || list[0].Attempts[0].HTTPStatus == nil || *list[0].Attempts[0].HTTPStatus != 200 ||
		list[0].Attempts[0].Outcome != model.AttemptSuccess || list[0].Attempts[0].UpstreamName != "A") {
		t.Errorf("列表里的调用应带每次尝试：%+v", list[0].Attempts)
	}
	// 退还
	tx, _ = s.Begin(ctx)
	if ok, err := refundChargeTx(ctx, tx, call.RequestID, th.ID, s.Now()); err != nil || !ok {
		t.Errorf("退还失败：ok=%v err=%v", ok, err)
	}
	tx.Commit()
	tx, _ = s.Begin(ctx)
	if n, _ := chargedThresholdsTx(ctx, tx, call.RequestID); len(n) != 0 {
		t.Errorf("退还后不应再有未退还的扣减：%v", n)
	}
	tx.Rollback()
	// 待定记录在重启后标记为失败
	tx, _ = s.Begin(ctx)
	pending := &model.Call{RequestID: model.NewRequestID(), StartedAt: s.Now(), InboundProtocol: model.ProtocolAnthropic}
	StartCallTx(ctx, tx, pending)
	tx.Commit()
	if n, err := s.FailStaleCalls(ctx, s.Now()); err != nil || n != 1 {
		t.Errorf("FailStaleCalls 不对：n=%d err=%v", n, err)
	}
	// 事件
	ev := &model.Event{Type: model.EventUpstreamEjected, ObjectType: "upstream", ObjectID: u.ID, ObjectName: "A", Reason: "failure", Source: "auto", Detail: "boom"}
	if err := s.RecordEvent(ctx, ev); err != nil || ev.ID == 0 {
		t.Fatalf("写事件失败：%v", err)
	}
	events, total, err := s.ListEvents(ctx, EventFilter{ObjectType: "upstream"})
	if err != nil || total != 1 || len(events) != 1 || events[0].ObjectName != "A" {
		t.Errorf("事件查询不对：%v %d %+v", err, total, events)
	}
	// 扣减记录的清理要尊重窗口长度
	s.clock.(*model.Fake).Advance(2 * time.Hour)
	now := s.Now()
	// 这条扣减发生在 2 小时前，既超过了 1 小时的保留期，也早于 1 小时的窗口，应当被删除。
	if n, err := s.DeleteChargesBefore(ctx, now, model.HourMS); err != nil || n != 1 {
		t.Errorf("超过保留期且早于窗口的扣减应当被删除：n=%d err=%v", n, err)
	}
	// 反例：刚发生的扣减不能被删除。
	tx, _ = s.Begin(ctx)
	insertChargeTx(ctx, tx, "fresh", th.ID, now, 0)
	tx.Commit()
	if n, _ := s.DeleteChargesBefore(ctx, now, model.HourMS); n != 0 {
		t.Errorf("保留期内的扣减不应被删除：n=%d", n)
	}
}

// FailStaleCount 统计待定记录数（测试辅助）。
func FailStaleCount(ctx context.Context, s *Store) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM calls WHERE outcome = ?", OutcomePending).Scan(&n)
	return n, err
}

func (s *Store) SnapshotGroupByName(t *testing.T, name string) *model.TokenGroup {
	t.Helper()
	g, err := s.LoadSnapshot(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	return g.GroupByModel(name)
}
