package store

// T511 的存储层用例：迁移 019、资料授权与逐项记录的约束、认领冲突、保护与删除、返工继承。

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"tgw/internal/model"
)

func workerContextPolicy(proj *model.Project, atts []model.ContextAttachment, knowledge bool) model.ContextPolicy {
	p := model.ContextPolicy{ProjectID: proj.ID, ProjectUUID: proj.UUID, Attachments: atts,
		Knowledge: model.ContextKnowledge{Enabled: knowledge}}
	return p.Normalize()
}

func TestMigration019WorkerContext(t *testing.T) {
	s, _, _ := budgetTestStore(t)
	ctx := context.Background()
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = '019_worker_context'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("迁移 019 应已登记：%d %v", n, err)
	}
	// 再跑一次迁移是空操作。
	if err := s.migrate(ctx); err != nil {
		t.Fatalf("重复迁移不应失败：%v", err)
	}
	// 旧行（没有资料授权）取默认值：空串、0 与隐式授权 0。
	id, _ := budgetTask(t, s)
	b, err := s.GetWorkerBindingTx(ctx, nil, id, 1)
	if err != nil || b == nil || b.ContextPolicy != "" || b.ContextDigest != "" || b.ContextReplanRequired {
		t.Fatalf("旧绑定的资料列应为空：%+v %v", b, err)
	}
	proj, err := s.CreateProject(ctx, ProjectInput{Name: "旧", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	oldDraft, err := s.CreateDraft(ctx, proj.ID, nil, DraftInput{UserPrompt: "旧草稿"})
	if err != nil {
		t.Fatal(err)
	}
	if oldDraft.AttachmentIDs != nil {
		t.Errorf("没显式选择的草稿应为 null（尚未选择）：%+v", oldDraft.AttachmentIDs)
	}
	var raw string
	if err := s.db.QueryRowContext(ctx, "SELECT attachment_ids FROM task_drafts WHERE id = ?", oldDraft.ID).Scan(&raw); err != nil || raw != "null" {
		t.Errorf("草稿的 attachment_ids 默认应为 null：%q %v", raw, err)
	}
	// 约束：版本必须是 64 位，行必须关联本轮绑定，同类编号不重复。
	bad := model.ContextAttachmentBinding{ID: 1, Name: "a", Size: 1, Version: "short"}
	if err := s.InsertWorkerContextAttachmentTx(ctx, nil, id, 1, bad, 0); err == nil {
		t.Error("版本长度不是 64 应被约束拒绝")
	}
	good := model.ContextAttachmentBinding{ID: 1, Name: "a", Size: 1, Version: strings.Repeat("a", 64), CacheRoot: "C:/tmp", RelPath: "p/attachments/a"}
	if err := s.InsertWorkerContextAttachmentTx(ctx, nil, 9999, 1, good, 0); err == nil {
		t.Error("没有本轮绑定的授权应被外键拒绝")
	}
	if err := s.InsertWorkerContextAttachmentTx(ctx, nil, id, 1, good, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertWorkerContextAttachmentTx(ctx, nil, id, 1, good, 0); !errors.Is(err, ErrContextConflict) {
		t.Errorf("同一轮同一附件重复授权应冲突：%v", err)
	}
	// 事务回滚不留半份授权。
	rollback := errors.New("回滚")
	text, digest := workerContextPolicy(proj, []model.ContextAttachment{{ID: 1, Name: "a", Size: 1, Version: strings.Repeat("a", 64)}}, false).CanonicalJSON()
	if err := s.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.SetWorkerContextPolicyTx(ctx, tx, id, 1, text, digest, false); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("应由测试回滚结束：%v", err)
	}
	if b, _ := s.GetWorkerBindingTx(ctx, nil, id, 1); b == nil || b.ContextPolicy != "" || b.ContextDigest != "" {
		t.Errorf("回滚后不应留下资料授权：%+v", b)
	}
}

func TestWorkerContextPolicyRestrictAndRevoke(t *testing.T) {
	s, _, _ := budgetTestStore(t)
	ctx := context.Background()
	id, _ := budgetTask(t, s)
	task, _ := s.GetTask(ctx, id)
	proj, err := s.CreateProject(ctx, ProjectInput{Name: "甲", Cwd: task.Cwd})
	if err != nil {
		t.Fatal(err)
	}
	atts := []model.ContextAttachment{
		{ID: 41, Name: "a.txt", Size: 5, Version: strings.Repeat("1", 64)},
		{ID: 42, Name: "b.txt", Size: 6, Version: strings.Repeat("2", 64)},
	}
	text, digest := workerContextPolicy(proj, atts, true).CanonicalJSON()
	if err := s.SetWorkerContextPolicyTx(ctx, nil, id, 1, text, digest, false); err != nil {
		t.Fatal(err)
	}
	if err := s.SetWorkerContextPolicyTx(ctx, nil, id, 1, text, digest, false); !errors.Is(err, ErrWorkerConflict) {
		t.Errorf("已有资料授权时不能再设一次：%v", err)
	}
	for i, a := range atts {
		b := model.ContextAttachmentBinding{ID: a.ID, Name: a.Name, Size: a.Size, Version: a.Version, CacheRoot: "C:/tmp", RelPath: "p/" + a.Name}
		if err := s.InsertWorkerContextAttachmentTx(ctx, nil, id, 1, b, 0); err != nil {
			t.Fatal(err)
		}
		_ = i
	}
	b := bindingOf(t, s, id, 1)
	if b.ContextPolicy != text || b.ContextDigest != digest || b.PolicyVersion != 1 {
		t.Fatalf("写入的资料授权不符：%+v", b)
	}
	// 收紧：只留 41、关掉知识库；标记只能重新规划，策略版本加一。
	tight := model.ContextPolicy{ProjectID: proj.ID, ProjectUUID: proj.UUID, Attachments: atts[:1]}
	tightText, tightDigest := tight.StoredJSON()
	if err := s.RestrictWorkerPolicyAndContextTx(ctx, nil, id, 1, 1, text, digest, tightText, tightDigest, true); err != nil {
		t.Fatal(err)
	}
	revoked, err := s.RevokeWorkerContextAttachmentsTx(ctx, nil, id, 1, []int64{41}, s.Now())
	if err != nil || revoked != 1 {
		t.Fatalf("应只撤销 42：%d %v", revoked, err)
	}
	b = bindingOf(t, s, id, 1)
	if b.ContextPolicy != tightText || b.ContextDigest != tightDigest || !b.ContextReplanRequired || b.PolicyVersion != 2 {
		t.Fatalf("收紧后的绑定不符：%+v", b)
	}
	rows, err := s.GetWorkerContextAttachmentsTx(ctx, nil, id, 1, false)
	if err != nil || len(rows) != 1 || rows[0].AttachmentID != 41 {
		t.Fatalf("未撤销的只剩 41：%+v %v", rows, err)
	}
	all, _ := s.GetWorkerContextAttachmentsTx(ctx, nil, id, 1, true)
	if len(all) != 2 || all[1].RevokedAt == 0 {
		t.Errorf("撤销的记录应保留撤销时刻：%+v", all)
	}
	// 用过期版本收紧会冲突。
	if err := s.RestrictWorkerPolicyAndContextTx(ctx, nil, id, 1, 1, text, digest, tightText, tightDigest, false); !errors.Is(err, ErrWorkerConflict) {
		t.Errorf("过期策略版本应收敛为冲突：%v", err)
	}
	// 重新规划后清掉标记。
	if err := s.ClearWorkerContextReplanTx(ctx, nil, id, 1); err != nil {
		t.Fatal(err)
	}
	if b = bindingOf(t, s, id, 1); b.ContextReplanRequired {
		t.Errorf("清掉后不应再带标记：%+v", b)
	}
}

func TestWorkerContextClaimConflictAndRollback(t *testing.T) {
	s, _, _ := budgetTestStore(t)
	ctx := context.Background()
	proj, err := s.CreateProject(ctx, ProjectInput{Name: "甲", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	add := func(name string) *model.TaskAttachment {
		a, err := s.AddAttachment(ctx, AttachmentInput{ProjectID: &proj.ID, FileName: name, RelPath: proj.UUID + "/attachments/" + name, MimeType: "text/plain", SizeBytes: 3})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	att := add("a.txt")
	other := add("b.txt")
	mkTask := func(prompt string) int64 {
		task, err := s.CreateTask(ctx, &TaskInput{Cwd: proj.Cwd, ProjectID: &proj.ID, UserPrompt: prompt, FullPrompt: prompt, NoSpec: true})
		if err != nil {
			t.Fatal(err)
		}
		return task.ID
	}
	task1, task2 := mkTask("一"), mkTask("二")
	if err := s.ClaimAttachmentForTaskTx(ctx, nil, att.ID, task1, proj.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.ClaimAttachmentForTaskTx(ctx, nil, att.ID, task2, proj.ID, nil); !errors.Is(err, ErrContextConflict) {
		t.Errorf("同一附件分给第二个任务应冲突：%v", err)
	}
	if got, _ := s.GetAttachment(ctx, att.ID); got.TaskID == nil || *got.TaskID != task1 {
		t.Errorf("归属不应被第二次认领改动：%+v", got)
	}
	// 草稿只能再选自己的附件：别的草稿的不能认领。
	draftA, err := s.CreateDraft(ctx, proj.ID, nil, DraftInput{UserPrompt: "草稿一", AttachmentIDs: []int64{}})
	if err != nil {
		t.Fatal(err)
	}
	draftB, err := s.CreateDraft(ctx, proj.ID, nil, DraftInput{UserPrompt: "草稿二", AttachmentIDs: []int64{}})
	if err != nil {
		t.Fatal(err)
	}
	// 草稿自己的附件可以被它的任务认领；别的草稿不能。
	if _, err := s.db.ExecContext(ctx, "UPDATE task_attachments SET draft_id = ? WHERE id = ?", draftA.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.ClaimAttachmentForTaskTx(ctx, nil, other.ID, task2, proj.ID, &draftB.ID); !errors.Is(err, ErrContextConflict) {
		t.Errorf("不能夺取另一草稿绑定的附件：%v", err)
	}
	// 草稿保存时挡住跨项目与已归属的编号。
	otherProj, err := s.CreateProject(ctx, ProjectInput{Name: "乙", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDraft(ctx, otherProj.ID, nil, DraftInput{UserPrompt: "跨项目", AttachmentIDs: []int64{att.ID}}); err == nil {
		t.Error("跨项目选附件应被拒绝")
	}
	if _, err := s.CreateDraft(ctx, proj.ID, nil, DraftInput{UserPrompt: "夺他人", AttachmentIDs: []int64{att.ID}}); err == nil {
		t.Error("已分给任务的附件不能再给草稿")
	}
	// 原子更新：附件选择不合法时草稿的其它字段也不改。
	before, _ := s.GetDraft(ctx, draftB.ID)
	ids := []int64{att.ID}
	if _, err := s.UpdateDraftWithAttachments(ctx, draftB.ID, "新标题", "草稿二", model.TaskMedium, nil, &ids); err == nil {
		t.Fatal("选了已归属的附件应被拒绝")
	}
	after, _ := s.GetDraft(ctx, draftB.ID)
	if after.Title != before.Title || after.UserPrompt != before.UserPrompt || after.UpdatedAt != before.UpdatedAt {
		t.Errorf("失败的更新不应改动其它字段：%+v / %+v", before, after)
	}
	// 自己的附件可以选；显式空数组与 null 分开保存。
	if _, err := s.db.ExecContext(ctx, "UPDATE task_attachments SET draft_id = NULL, task_id = NULL WHERE id = ?", other.ID); err != nil {
		t.Fatal(err)
	}
	sel := []int64{other.ID}
	if _, err := s.UpdateDraftWithAttachments(ctx, draftB.ID, "新标题", "草稿二", model.TaskMedium, nil, &sel); err != nil {
		t.Fatalf("选择本项目可用的附件应成功：%v", err)
	}
	got, _ := s.GetDraft(ctx, draftB.ID)
	if len(got.AttachmentIDs) != 1 || got.AttachmentIDs[0] != other.ID {
		t.Errorf("保存的选择不符：%+v", got.AttachmentIDs)
	}
	empty := []int64{}
	if got, err = s.UpdateDraftWithAttachments(ctx, draftB.ID, "新标题", "草稿二", model.TaskMedium, nil, &empty); err != nil {
		t.Fatal(err)
	}
	if got.AttachmentIDs == nil || len(got.AttachmentIDs) != 0 {
		t.Errorf("显式空数组应保存为空切片：%#v", got.AttachmentIDs)
	}
	// 省略选择：保留原值（空数组）。
	if got, err = s.UpdateDraftWithAttachments(ctx, draftB.ID, "再改", "草稿二", model.TaskMedium, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got.AttachmentIDs == nil || len(got.AttachmentIDs) != 0 {
		t.Errorf("省略选择应保留原来的空数组：%#v", got.AttachmentIDs)
	}
	// 显式 null：回到尚未选择。
	var back []int64
	if got, err = s.UpdateDraftWithAttachments(ctx, draftB.ID, "再改", "草稿二", model.TaskMedium, nil, &back); err != nil {
		t.Fatal(err)
	}
	if got.AttachmentIDs != nil {
		t.Errorf("null 应表示尚未显式选择：%#v", got.AttachmentIDs)
	}
	if d, _ := s.GetDraft(ctx, draftB.ID); d.AttachmentIDs != nil {
		t.Errorf("落库后再读也应是 null：%#v", d.AttachmentIDs)
	}
	_ = task1
}

func TestWorkerContextProtectionDeleteAndNoReuse(t *testing.T) {
	s, _, _ := budgetTestStore(t)
	ctx := context.Background()
	proj, err := s.CreateProject(ctx, ProjectInput{Name: "甲", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	att, err := s.AddAttachment(ctx, AttachmentInput{ProjectID: &proj.ID, FileName: "a.txt", RelPath: proj.UUID + "/attachments/a.txt", MimeType: "text/plain", SizeBytes: 3})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(ctx, &TaskInput{Cwd: proj.Cwd, ProjectID: &proj.ID, UserPrompt: "保护", FullPrompt: "保护", NoSpec: true})
	if err != nil {
		t.Fatal(err)
	}
	policy := workerContextPolicy(proj, []model.ContextAttachment{{ID: att.ID, Name: "a.txt", Size: 3, Version: strings.Repeat("a", 64)}}, false)
	text, digest := policy.CanonicalJSON()
	if err := s.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.FreezeWorkerPolicyTx(ctx, tx, task.ID, `{"v":1}`, "sha256:"+strings.Repeat("0", 64), proj.Cwd); err != nil {
			return err
		}
		if err := s.SetWorkerContextPolicyTx(ctx, tx, task.ID, 1, text, digest, false); err != nil {
			return err
		}
		if err := s.InsertWorkerContextAttachmentTx(ctx, tx, task.ID, 1,
			model.ContextAttachmentBinding{ID: att.ID, Name: "a.txt", Size: 3, Version: strings.Repeat("a", 64), CacheRoot: "C:/tmp", RelPath: "p/a.txt"}, 0); err != nil {
			return err
		}
		return s.ClaimAttachmentForTaskTx(ctx, tx, att.ID, task.ID, proj.ID, nil)
	}); err != nil {
		t.Fatal(err)
	}
	protected := func() bool {
		rows, err := s.ListProtectedContextAttachments(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.AttachmentID == att.ID {
				return true
			}
		}
		return false
	}
	// 排队中：受保护，显式删除 409。
	if !protected() {
		t.Error("排队的任务应保护附件")
	}
	if err := s.DeleteAttachmentIfUnused(ctx, att.ID); !errors.Is(err, ErrAttachmentInUse) {
		t.Errorf("受保护时删除应冲突：%v", err)
	}
	setState := func(st string) {
		if _, err := s.db.ExecContext(ctx, "UPDATE tasks SET state = ? WHERE id = ?", st, task.ID); err != nil {
			t.Fatal(err)
		}
	}
	// 已完成但没有验收记录：不保护。
	setState("done")
	if protected() {
		t.Error("已结束且没有验收的任务不应保护附件")
	}
	// 验收未结：保护。
	if _, err := s.db.ExecContext(ctx, "INSERT INTO task_acceptance (task_id, status, version, snapshot, checks) VALUES (?, 'reviewing', 1, '{}', '[]')", task.ID); err != nil {
		t.Fatal(err)
	}
	if !protected() {
		t.Error("验收未结时应保护附件")
	}
	// 验收通过：不保护。
	if _, err := s.db.ExecContext(ctx, "UPDATE task_acceptance SET status = 'passed' WHERE task_id = ?", task.ID); err != nil {
		t.Fatal(err)
	}
	if protected() {
		t.Error("验收通过后不应再保护附件")
	}
	// 撤权后仍有在途（收尾未结）的运行：保护到它结束（即使任务已结束、验收已通过）。
	setState("queued")
	run, err := s.StartRunTx(ctx, nil, task.ID, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartWorkerRunTx(ctx, nil, task.ID, model.WorkerModeNew); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateWorkerRunTx(ctx, nil, &model.WorkerRun{RunID: run.RunID, TaskID: task.ID, ExecutionRound: 1, Generation: 1, Mode: model.WorkerModeNew}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RevokeWorkerContextAttachmentsTx(ctx, nil, task.ID, 1, nil, s.Now()); err != nil {
		t.Fatal(err)
	}
	setState("done")
	if !protected() {
		t.Error("在途运行未收尾时撤权仍应保护附件")
	}
	if _, err := s.FinishWorkerRunTx(ctx, nil, run.RunID, model.WorkerSettleConcluded, ""); err != nil {
		t.Fatal(err)
	}
	if protected() {
		t.Error("运行收尾且验收通过、已撤权后应解除保护")
	}
	if err := s.DeleteAttachmentIfUnused(ctx, att.ID); err != nil {
		t.Fatalf("解除保护后应能删除：%v", err)
	}
	// 已删编号不复用：新附件的编号大于历史授权里出现过的最大编号。
	next, err := s.AddAttachment(ctx, AttachmentInput{ProjectID: &proj.ID, FileName: "b.txt", RelPath: proj.UUID + "/attachments/b.txt", MimeType: "text/plain", SizeBytes: 3})
	if err != nil {
		t.Fatal(err)
	}
	if next.ID <= att.ID {
		t.Errorf("新附件编号不应复用已删编号：旧 %d 新 %d", att.ID, next.ID)
	}
}

func TestWorkerReworkInheritsOnlyValidContext(t *testing.T) {
	s, _, _ := budgetTestStore(t)
	ctx := context.Background()
	proj, err := s.CreateProject(ctx, ProjectInput{Name: "甲", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(ctx, &TaskInput{Cwd: proj.Cwd, ProjectID: &proj.ID, UserPrompt: "返工", FullPrompt: "返工", NoSpec: true})
	if err != nil {
		t.Fatal(err)
	}
	atts := []model.ContextAttachment{
		{ID: 7, Name: "a.txt", Size: 3, Version: strings.Repeat("a", 64)},
		{ID: 8, Name: "b.txt", Size: 4, Version: strings.Repeat("b", 64)},
	}
	policy := workerContextPolicy(proj, atts, false)
	text, digest := policy.CanonicalJSON()
	if err := s.InTx(ctx, func(tx *sql.Tx) error {
		return s.FreezeWorkerPolicyTx(ctx, tx, task.ID, `{"v":1}`, "sha256:"+strings.Repeat("0", 64), proj.Cwd)
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetWorkerBaselineTx(ctx, nil, task.ID, 1, "root", "baseline", s.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.SetWorkerContextPolicyTx(ctx, nil, task.ID, 1, text, digest, false); err != nil {
		t.Fatal(err)
	}
	for _, a := range atts {
		b := model.ContextAttachmentBinding{ID: a.ID, Name: a.Name, Size: a.Size, Version: a.Version, CacheRoot: "C:/old", RelPath: "p/" + a.Name, FileIdentity: "id-" + a.Name}
		if err := s.InsertWorkerContextAttachmentTx(ctx, nil, task.ID, 1, b, 0); err != nil {
			t.Fatal(err)
		}
	}
	// 第 1 轮里撤掉 8（策略也收紧到只剩 7）。
	tight := workerContextPolicy(proj, atts[:1], false)
	tightText, tightDigest := tight.StoredJSON()
	if err := s.RestrictWorkerPolicyAndContextTx(ctx, nil, task.ID, 1, 1, text, digest, tightText, tightDigest, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RevokeWorkerContextAttachmentsTx(ctx, nil, task.ID, 1, []int64{7}, s.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartWorkerRunTx(ctx, nil, task.ID, model.WorkerModeNew); err != nil {
		t.Fatal(err)
	}
	if err := s.StartWorkerReworkTx(ctx, nil, task.ID, 1, "next"); err != nil {
		t.Fatalf("返工应继承有效授权：%v", err)
	}
	next := bindingOf(t, s, task.ID, 2)
	if next.ContextPolicy != tightText || next.ContextDigest != tightDigest || next.ContextReplanRequired {
		t.Errorf("返工新轮应继承收紧后的原授权与版本：%+v", next)
	}
	rows, err := s.GetWorkerContextAttachmentsTx(ctx, nil, task.ID, 2, false)
	if err != nil || len(rows) != 1 || rows[0].AttachmentID != 7 || rows[0].Version != atts[0].Version || rows[0].CacheRoot != "C:/old" || rows[0].FileIdentity != "id-a.txt" {
		t.Fatalf("返工只继承尚有效、冻结版本不变的原授权：%+v %v", rows, err)
	}
	// 策略与逐项记录对不上（历史数据损坏）：拒绝返工。
	if _, err := s.db.ExecContext(ctx, "UPDATE worker_bindings SET context_policy = ? WHERE task_id = ? AND execution_round = 2", text, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartWorkerRunTx(ctx, nil, task.ID, model.WorkerModeNew); err != nil {
		t.Fatal(err)
	}
	if err := s.StartWorkerReworkTx(ctx, nil, task.ID, 2, "next2"); !errors.Is(err, ErrAcceptanceConflict) {
		t.Errorf("原授权与逐项记录不符时应拒绝返工：%v", err)
	}
	if rows, _ := s.GetWorkerContextAttachmentsTx(ctx, nil, task.ID, 3, true); len(rows) != 0 {
		t.Errorf("拒绝的返工不应留下逐项记录：%+v", rows)
	}
}
