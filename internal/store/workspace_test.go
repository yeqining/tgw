package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

// 本文件验证 v0.3 项目工作区的存储层（specs/003-project-workspace tasks.md T209）：
// 004→005 无损迁移、项目与规范、草稿队列、附件、以及 FTS5 中英文全文检索。

// TestMigration005KeepsV02Tasks 验证从 v0.2（迁移到 004 为止）的库升级：迁移 005 新增五张表与全文索引，
// tasks 加三列；升级后旧任务完整，project_id 为 NULL、task_kind 为 normal。
func TestMigration005KeepsV02Tasks(t *testing.T) {
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC))
	s, err := Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	db := s.DB()
	// 还原到 v0.2 的结构：删掉 005 新增的对象与登记。
	for _, stmt := range []string{
		"DROP TRIGGER IF EXISTS rag_documents_au",
		"DROP TRIGGER IF EXISTS rag_documents_ad",
		"DROP TRIGGER IF EXISTS rag_documents_ai",
		"DROP TABLE IF EXISTS rag_fts",
		"DROP TABLE IF EXISTS rag_documents",
		"DROP TABLE IF EXISTS task_attachments",
		"DROP TABLE IF EXISTS task_drafts",
		"DROP TABLE IF EXISTS project_specs",
		"DROP TABLE IF EXISTS projects",
		"DROP INDEX IF EXISTS idx_tasks_project",
		"ALTER TABLE tasks DROP COLUMN task_kind",
		"ALTER TABLE tasks DROP COLUMN spec_session_id",
		"ALTER TABLE tasks DROP COLUMN project_id",
		"DELETE FROM schema_migrations WHERE version = '017_worker_draft_version'",
		"DELETE FROM schema_migrations WHERE version = '005_workspace'",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("还原到升级前的结构失败（%s）：%v", stmt, err)
		}
	}
	// v0.2 的旧数据：一条已完成的任务
	if _, err := db.ExecContext(ctx, `INSERT INTO tasks
		(title, cwd, priority, user_prompt, full_prompt, spec_no_spec, state, queued_at, state_since, wait_quota_ms, yield_ms,
		 yield_pause_done, quota_blocked, yield_ms_since_queue, auto_retry_count, manual_retry_count,
		 input_tokens, output_tokens, created_at)
		VALUES ('旧任务', 'D:/code/old', 'medium', 'p', 'f', 1, 'done', 900, 1000, 0, 0, 0, 0, 0, 0, 0, 120, 340, 900)`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s2, err := Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatalf("升级后重新打开失败：%v", err)
	}
	t.Cleanup(func() { s2.Close() })

	tasks, total, err := s2.ListTasks(ctx, TaskFilter{IncludeOld: true})
	if err != nil || total != 1 || len(tasks) != 1 {
		t.Fatalf("升级后旧任务应保留：total=%d err=%v", total, err)
	}
	old := tasks[0]
	if old.Title != "旧任务" || old.InputTokens != 120 || old.OutputTokens != 340 {
		t.Errorf("升级后旧任务内容被改动：%+v", old)
	}
	if old.ProjectID != nil || old.SpecSessionID != nil || old.TaskKind != model.TaskKindNormal {
		t.Errorf("旧任务的 v0.3 列应为 NULL/NULL/normal，得到 project=%v spec=%v kind=%q", old.ProjectID, old.SpecSessionID, old.TaskKind)
	}
	var applied int
	if err := s2.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations WHERE version = '005_workspace'").Scan(&applied); err != nil || applied != 1 {
		t.Errorf("迁移 005 应被登记：applied=%d err=%v", applied, err)
	}
	for _, table := range []string{"projects", "project_specs", "task_drafts", "task_attachments", "rag_documents", "rag_fts"} {
		cols := tableColumns(t, s2, table)
		if len(cols) == 0 {
			t.Errorf("升级后应有表 %s", table)
		}
	}
}

// TestProjectCRUD 覆盖项目的创建、读取、更新、列表与唯一性约束（FR-201 到 FR-204）。
func TestWorkbenchEvidenceProjectSpace(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := t.Context()
	for _, space := range []string{ProjectSpaceLegacy, ProjectSpaceWorkbench} {
		p, err := s.CreateProject(ctx, ProjectInput{Name: space, Cwd: t.TempDir(), Space: space})
		if err != nil {
			t.Fatal(err)
		}
		check := func(got *model.Project, err error) {
			t.Helper()
			if space == ProjectSpaceLegacy {
				if !errors.Is(err, ErrNotFound) || got != nil {
					t.Fatalf("不应读取旧项目：%v %v", got, err)
				}
			} else if err != nil || got == nil || got.ID != p.ID {
				t.Fatalf("查找工作台项目：%v %v", got, err)
			}
		}
		check(s.WorkbenchProject(ctx, p.ID))
		check(s.WorkbenchProjectByUUID(ctx, p.UUID))
		check(s.WorkbenchProjectByCwd(ctx, p.Cwd))
	}
}

func TestProjectCRUD(t *testing.T) {
	s, clock, _ := newTestStore(t)
	ctx := context.Background()
	dirA := t.TempDir()
	dirB := t.TempDir()
	p, err := s.CreateProject(ctx, ProjectInput{Name: "网关", Cwd: dirA, Description: "TGW 本体", MaxConcurrent: 2, Priority: model.TaskHigh})
	if err != nil {
		t.Fatalf("创建项目失败：%v", err)
	}
	if p.ID == 0 || !strings.Contains(p.UUID, "-") || p.UUID == "" {
		t.Fatalf("新建项目应有 id 与 uuid：%+v", p)
	}
	if p.MaxConcurrent != 2 || p.DefaultPriority != model.TaskHigh || p.CreatedAt != clock.Now() {
		t.Errorf("项目字段不对：%+v", p)
	}
	if _, err := s.CreateProject(ctx, ProjectInput{Name: "网关", Cwd: dirB}); !errors.Is(err, ErrConflict) {
		t.Errorf("同名项目应报 ErrConflict，得到 %v", err)
	}
	if _, err := s.CreateProject(ctx, ProjectInput{Name: "另一个", Cwd: dirA}); !errors.Is(err, ErrConflict) {
		t.Errorf("同目录项目应报 ErrConflict，得到 %v", err)
	}
	q, err := s.CreateProject(ctx, ProjectInput{Name: "站点", Cwd: dirB})
	if err != nil {
		t.Fatal(err)
	}
	if q.MaxConcurrent != 1 || q.DefaultPriority != model.TaskMedium {
		t.Errorf("未指定时并发上限应为 1、优先级为 medium：%+v", q)
	}
	wantCwd, err := model.NormalizeCwd(dirA)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetProject(ctx, p.ID)
	if err != nil || got.UUID != p.UUID || got.Cwd != wantCwd {
		t.Errorf("读取项目不符：got=%+v err=%v", got, err)
	}
	list, err := s.ListProjects(ctx)
	if err != nil || len(list) != 2 || list[0].ID != p.ID || list[1].ID != q.ID {
		t.Errorf("列表应按创建顺序返回两个项目：got=%+v err=%v", list, err)
	}
	byUUID, err := s.ProjectByUUID(ctx, p.UUID)
	if err != nil || byUUID.ID != p.ID {
		t.Errorf("按 UUID 读取不符：got=%+v err=%v", byUUID, err)
	}
	byCwd, err := s.ProjectByCwd(ctx, dirA)
	if err != nil || byCwd.ID != p.ID {
		t.Errorf("按目录读取不符：got=%+v err=%v", byCwd, err)
	}
	if _, err := s.ProjectByCwd(ctx, t.TempDir()); !errors.Is(err, ErrNotFound) {
		t.Errorf("不存在的目录应报 ErrNotFound，得到 %v", err)
	}

	clock.Advance(time.Minute)
	up, err := s.UpdateProject(ctx, p.ID, ProjectPatch{Name: strPtr("网关v2"), MaxConcurrent: intPtr(4), Priority: model.TaskLow, DefaultPrompt: strPtr("遵守 AGENTS.md")})
	if err != nil {
		t.Fatalf("更新项目失败：%v", err)
	}
	if up.Name != "网关v2" || up.MaxConcurrent != 4 || up.DefaultPriority != model.TaskLow || up.DefaultPrompt != "遵守 AGENTS.md" {
		t.Errorf("更新后的字段不对：%+v", up)
	}
	if up.UpdatedAt <= up.CreatedAt {
		t.Errorf("更新时间应晚于创建时间：%+v", up)
	}
	if _, err := s.UpdateProject(ctx, q.ID, ProjectPatch{Name: strPtr("网关v2")}); !errors.Is(err, ErrConflict) {
		t.Errorf("改成已存在的名称应报 ErrConflict，得到 %v", err)
	}

	// 删除项目：其规范会话级联删除
	if _, err := s.CreateSpec(ctx, SpecInput{ProjectID: p.ID, Title: "登录", Requirement: "做登录"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProject(ctx, p.ID); err != nil {
		t.Fatalf("删除项目失败：%v", err)
	}
	if _, err := s.GetProject(ctx, p.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("删除后读取应报 ErrNotFound，得到 %v", err)
	}
	var n int
	if err := s.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM project_specs WHERE project_id = ?", p.ID).Scan(&n); err != nil || n != 0 {
		t.Errorf("删除项目后规范会话应级联删除：n=%d err=%v", n, err)
	}
}

// TestSpecLifecycle 覆盖规范会话的状态流转（data-model.md 2.2 节）：generating → reviewing → revising → reviewing
// → confirmed，以及失败的会话可以重新生成。
func TestSpecLifecycle(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	p := mustProject(t, s, "规范项目")
	if _, err := s.CreateSpec(ctx, SpecInput{ProjectID: p.ID, Title: "", Requirement: "x"}); !model.IsValidation(err) {
		t.Fatalf("空标题应报校验错误，得到 %v", err)
	}
	sp, err := s.CreateSpec(ctx, SpecInput{ProjectID: p.ID, Title: "登录页", Requirement: "支持手机号登录"})
	if err != nil {
		t.Fatalf("创建规范会话失败：%v", err)
	}
	if sp.Status != model.SpecGenerating {
		t.Fatalf("新建的规范会话应为 generating：%+v", sp)
	}
	if _, err := s.CreateSpec(ctx, SpecInput{ProjectID: 9999, Title: "x", Requirement: "y"}); err == nil {
		t.Errorf("不存在的项目不应创建规范会话")
	}

	// 生成完成：定位到规范文件，进入 reviewing
	taskID := int64(7)
	specPath := filepath.Join(p.Cwd, "specs", "001-login", "spec.md")
	if err := s.SetSpecGenerated(ctx, sp.ID, specPath, "session-abc", &taskID); err != nil {
		t.Fatalf("标记生成完成失败：%v", err)
	}
	got, _ := s.GetSpec(ctx, sp.ID)
	if got.Status != model.SpecReviewing || got.SpecPath != specPath || got.SpecDir != "specs/001-login" || *got.SessionID != "session-abc" || *got.GenTaskID != taskID {
		t.Errorf("生成完成后的字段不对：%+v", got)
	}

	// 生成失败
	sp2, _ := s.CreateSpec(ctx, SpecInput{ProjectID: p.ID, Title: "注册页", Requirement: "支持邮箱注册"})
	if err := s.SetSpecFailed(ctx, sp2.ID, "没有找到生成的规范文件"); err != nil {
		t.Fatal(err)
	}
	got2, _ := s.GetSpec(ctx, sp2.ID)
	if got2.Status != model.SpecFailed || *got2.FailureReason != "没有找到生成的规范文件" {
		t.Errorf("失败后的字段不对：%+v", got2)
	}
	// 失败后重新生成：回到 generating，失败原因清空
	if err := s.SetSpecGenerating(ctx, sp2.ID, "session-2", nil); err != nil {
		t.Fatal(err)
	}
	got2, _ = s.GetSpec(ctx, sp2.ID)
	if got2.Status != model.SpecGenerating || got2.FailureReason != nil {
		t.Errorf("重新生成后应为 generating 且清空失败原因：%+v", got2)
	}

	// 提修订意见：reviewing → revising
	if err := s.SetSpecRevising(ctx, sp.ID, "session-abc", &taskID); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetSpec(ctx, sp.ID)
	if got.Status != model.SpecRevising {
		t.Errorf("提修订意见后应为 revising：%+v", got)
	}
	// 修订完成回 reviewing
	if err := s.SetSpecGenerated(ctx, sp.ID, specPath, "session-abc", &taskID); err != nil {
		t.Fatal(err)
	}
	// 确认
	mtime := int64(1734123456789)
	if err := s.SetSpecConfirmed(ctx, sp.ID, mtime); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetSpec(ctx, sp.ID)
	if got.Status != model.SpecConfirmed || got.ConfirmedAt == nil || *got.SpecMtimeNS != mtime {
		t.Errorf("确认后的字段不对：%+v", got)
	}
	list, err := s.ListSpecs(ctx, p.ID)
	if err != nil || len(list) != 2 {
		t.Errorf("项目下应有两条规范会话：got=%+v err=%v", list, err)
	}
}

// TestDraftQueueAndDispatch 覆盖草稿的排序与转正（FR-213 到 FR-216）：草稿按 sort_order 排列，
// 转正后生成正式任务、带上项目与规范会话，草稿状态变为 dispatched。
func TestDraftQueueAndDispatch(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	p := mustProject(t, s, "草稿项目")
	sp, err := s.CreateSpec(ctx, SpecInput{ProjectID: p.ID, Title: "详情页", Requirement: "做详情页"})
	if err != nil {
		t.Fatal(err)
	}
	specPath := filepath.Join(p.Cwd, "specs", "002-detail", "spec.md")
	if err := s.SetSpecGenerated(ctx, sp.ID, specPath, "s", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplaceDrafts(ctx, sp.ID, []DraftInput{
		{Title: "接口", UserPrompt: "写接口", Phase: "Phase 1"},
		{Title: "页面", UserPrompt: "写页面", Phase: "Phase 1"},
	}); err != nil {
		t.Fatalf("生成草稿失败：%v", err)
	}
	drafts, err := s.ListDrafts(ctx, p.ID)
	if err != nil || len(drafts) != 2 {
		t.Fatalf("应有两条草稿：got=%+v err=%v", drafts, err)
	}
	if drafts[0].SortOrder != 0 || drafts[1].SortOrder != 1 || drafts[0].ProjectID != p.ID || *drafts[0].SpecSessionID != sp.ID {
		t.Errorf("草稿的顺序与归属不对：%+v", drafts)
	}
	if drafts[0].Status != model.DraftStatusDraft || drafts[0].TaskID != nil {
		t.Errorf("新草稿应为 draft 且没有任务：%+v", drafts[0])
	}
	// 用一批新草稿替换：旧草稿全部删除，重新从 0 编号
	if _, err := s.ReplaceDrafts(ctx, sp.ID, []DraftInput{
		{Title: "A", UserPrompt: "a"},
		{Title: "B", UserPrompt: "b"},
		{Title: "C", UserPrompt: "c"},
	}); err != nil {
		t.Fatal(err)
	}
	drafts, _ = s.ListDrafts(ctx, p.ID)
	if len(drafts) != 3 || drafts[0].Title != "A" || drafts[2].SortOrder != 2 {
		t.Fatalf("替换后应为三条新草稿：%+v", drafts)
	}

	// 转正第一条
	task, err := s.DispatchDraft(ctx, drafts[1].ID, t.TempDir(), "完整提示词")
	if err != nil {
		t.Fatalf("转正草稿失败：%v", err)
	}
	if task.ProjectID == nil || *task.ProjectID != p.ID || task.SpecSessionID == nil || *task.SpecSessionID != sp.ID {
		t.Errorf("转正的任务应带上项目与规范会话：%+v", task)
	}
	if task.TaskKind != model.TaskKindNormal || task.Title != "B" || task.UserPrompt != "b" || task.State != model.TaskQueued {
		t.Errorf("转正的任务字段不对：%+v", task)
	}
	d, _ := s.GetDraft(ctx, drafts[1].ID)
	if d.Status != model.DraftStatusDispatched || d.TaskID == nil || *d.TaskID != task.ID {
		t.Errorf("转正后的草稿应为 dispatched 并记下任务：%+v", d)
	}
	// 同一条草稿不能转正两次
	if _, err := s.DispatchDraft(ctx, drafts[1].ID, t.TempDir(), "完整提示词"); err == nil {
		t.Errorf("已转正的草稿不应再次转正")
	}
	// 只转正一条后，其余仍是 draft
	d0, _ := s.GetDraft(ctx, drafts[0].ID)
	if d0.Status != model.DraftStatusDraft {
		t.Errorf("未转正的草稿状态不应变：%+v", d0)
	}
}

// TestAttachments 覆盖附件元数据（FR-227）：登记、按草稿或任务列出、转正时改挂到任务、删除。
func TestAttachments(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	p := mustProject(t, s, "附件项目")
	a, err := s.AddAttachment(ctx, AttachmentInput{ProjectID: &p.ID, FileName: "截图.png", RelPath: p.UUID + "/attachments/截图.png", MimeType: "image/png", SizeBytes: 2048})
	if err != nil {
		t.Fatalf("登记附件失败：%v", err)
	}
	if a.ID == 0 || a.ProjectID == nil || *a.ProjectID != p.ID {
		t.Errorf("附件字段不对：%+v", a)
	}
	if _, err := s.AddAttachment(ctx, AttachmentInput{ProjectID: &p.ID, FileName: "../evil", RelPath: "../evil"}); !model.IsValidation(err) {
		t.Errorf("逃出 .tmp 根的路径应报校验错误，得到 %v", err)
	}
	// 没有项目的附件
	b, err := s.AddAttachment(ctx, AttachmentInput{FileName: "日志.txt", RelPath: UnassignedDir + "/attachments/日志.txt", SizeBytes: 10})
	if err != nil || b.ProjectID != nil {
		t.Errorf("无项目附件应允许创建：%+v err=%v", b, err)
	}
	task, err := s.CreateTask(ctx, &TaskInput{Cwd: p.Cwd, UserPrompt: "看截图", FullPrompt: "完整提示词", NoSpec: true, ProjectID: &p.ID})
	if err != nil {
		t.Fatal(err)
	}
	taskID := task.ID
	if err := s.AttachToTask(ctx, a.ID, taskID); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListAttachments(ctx, AttachmentFilter{TaskID: &taskID})
	if err != nil || len(list) != 1 || list[0].ID != a.ID || *list[0].TaskID != taskID {
		t.Errorf("按任务列附件不符：got=%+v err=%v", list, err)
	}
	if err := s.DeleteAttachment(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListAttachments(ctx, AttachmentFilter{ProjectID: &p.ID}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.ListAttachments(ctx, AttachmentFilter{ProjectID: &p.ID})
	if len(got) != 1 {
		t.Errorf("删除后只剩一个附件：%+v", got)
	}
}

func mustProject(t *testing.T, s *Store, name string) *model.Project {
	t.Helper()
	p, err := s.CreateProject(context.Background(), ProjectInput{Name: name, Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("创建项目 %s 失败：%v", name, err)
	}
	return p
}

// TestRAGFullTextSearch 覆盖本地知识库（FR-229 到 FR-231）：长词走 FTS5 trigram 全文检索（中英文子串都能命中），
// 1–2 个字符的短词降级为 LIKE；按项目隔离，全局库对全部项目可见。
func TestRAGFullTextSearch(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	p := mustProject(t, s, "知识库项目")
	other := mustProject(t, s, "别的项目")
	gid, err := s.AddRAGDocument(ctx, RAGInput{Title: "通用规范", FileName: "general.md", RelPath: "global/general.md",
		Content: "所有服务的接口统一返回 HTTP 200，错误放在 body 的 code 字段里。"})
	if err != nil {
		t.Fatalf("写入全局文档失败：%v", err)
	}
	d1, err := s.AddRAGDocument(ctx, RAGInput{ProjectID: &p.ID, Title: "网关设计", FileName: "gateway.md", RelPath: p.UUID + "/gateway.md",
		Content: "The gateway proxies multiple upstream providers and fails over automatically. 网关代理多家大模型上游。"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddRAGDocument(ctx, RAGInput{ProjectID: &other.ID, Title: "别的项目文档", FileName: "other.md", RelPath: other.UUID + "/other.md",
		Content: "网关这个词在别的项目里也出现了"}); err != nil {
		t.Fatal(err)
	}

	// 英文子串：trigram 分词能命中 proxy 的词形变化
	hits, err := s.SearchRAG(ctx, RAGQuery{ProjectID: &p.ID, Q: "providers"})
	if err != nil {
		t.Fatalf("检索失败：%v", err)
	}
	if len(hits) != 1 || hits[0].Doc.ID != d1.ID {
		t.Fatalf("英文检索应只命中网关设计：got=%+v", hits)
	}
	// 中文子串
	hits, err = s.SearchRAG(ctx, RAGQuery{ProjectID: &p.ID, Q: "大模型上游"})
	if err != nil || len(hits) != 1 || hits[0].Doc.ID != d1.ID {
		t.Fatalf("中文检索应命中网关设计：got=%+v err=%v", hits, err)
	}
	// 全局库对项目可见，别的项目的文档不可见
	hits, err = s.SearchRAG(ctx, RAGQuery{ProjectID: &p.ID, Q: "统一返回"})
	if err != nil || len(hits) != 1 || hits[0].Doc.ID != gid.ID {
		t.Fatalf("应命中全局文档且不含别的项目文档：got=%+v err=%v", hits, err)
	}
	hits, err = s.SearchRAG(ctx, RAGQuery{ProjectID: &p.ID, Q: "别的项目里"})
	if err != nil || len(hits) != 0 {
		t.Fatalf("不应检索到别的项目的文档：got=%+v err=%v", hits, err)
	}
	// 不带项目：只检索全局库
	hits, err = s.SearchRAG(ctx, RAGQuery{Q: "错误放在"})
	if err != nil || len(hits) != 1 || hits[0].Doc.ID != gid.ID {
		t.Fatalf("无项目时只检索全局库：got=%+v err=%v", hits, err)
	}

	// 短词降级 LIKE：1–2 个字符
	hits, err = s.SearchRAG(ctx, RAGQuery{ProjectID: &p.ID, Q: "上游"})
	if err != nil || len(hits) != 1 || hits[0].Doc.ID != d1.ID {
		t.Fatalf("两字短词应降级命中：got=%+v err=%v", hits, err)
	}
	hits, err = s.SearchRAG(ctx, RAGQuery{Q: "码"})
	if err != nil || len(hits) != 0 {
		t.Fatalf("单字短词不应命中全局文档：got=%+v err=%v", hits, err)
	}
	// 空查询
	hits, err = s.SearchRAG(ctx, RAGQuery{Q: "   "})
	if err != nil || len(hits) != 0 {
		t.Fatalf("空查询不应有结果：got=%+v err=%v", hits, err)
	}

	// 改内容后索引同步
	d1.Content = "内容已经改掉了，换成 Kubernetes 部署说明。"
	if err := s.UpdateRAGDocument(ctx, d1); err != nil {
		t.Fatal(err)
	}
	hits, _ = s.SearchRAG(ctx, RAGQuery{ProjectID: &p.ID, Q: "大模型上游"})
	if len(hits) != 0 {
		t.Errorf("改掉的内容不应再被检索到：got=%+v", hits)
	}
	hits, _ = s.SearchRAG(ctx, RAGQuery{ProjectID: &p.ID, Q: "Kubernetes"})
	if len(hits) != 1 || hits[0].Doc.ID != d1.ID {
		t.Errorf("新内容应能被检索到：got=%+v", hits)
	}
	// 删除后索引同步
	if err := s.DeleteRAGDocument(ctx, d1.ID); err != nil {
		t.Fatal(err)
	}
	hits, _ = s.SearchRAG(ctx, RAGQuery{ProjectID: &p.ID, Q: "Kubernetes"})
	if len(hits) != 0 {
		t.Errorf("删除的文档不应再被检索到：got=%+v", hits)
	}
	var n int
	if err := s.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM rag_fts WHERE doc_id = ?", d1.ID).Scan(&n); err != nil || n != 0 {
		t.Errorf("全文索引应随文档删除：n=%d err=%v", n, err)
	}
	docs, err := s.ListRAGDocuments(ctx, &p.ID)
	if err != nil || len(docs) != 0 {
		t.Errorf("项目下应已无文档：got=%+v err=%v", docs, err)
	}
}

// TestAdminStoreHelpers 验证 Phase 5 看板接口所需的存储辅助方法：
// CreateDraft、DispatchDraftPrepared、ImportSpec、TaskInput.SessionID、TaskFilter.ProjectID、
// ProjectTaskCounts、DraftCountsByProject、RAGCountsByProject、ListAllRAGDocuments、SearchRAG ExcludeGlobal。
func TestAdminStoreHelpers(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	p := mustProject(t, s, "辅助测试项目")
	p2 := mustProject(t, s, "另一项目")

	// ImportSpec 直接进入 reviewing
	specPath := filepath.Join(p.Cwd, "specs", "001-exist", "spec.md")
	sp, err := s.ImportSpec(ctx, p.ID, "已有规范", specPath)
	if err != nil {
		t.Fatalf("ImportSpec 失败：%v", err)
	}
	if sp.Status != model.SpecReviewing || sp.SpecDir != "specs/001-exist" || sp.SpecPath != filepath.Clean(specPath) {
		t.Errorf("ImportSpec 结果不对：%+v", sp)
	}

	// CreateDraft 单条新增与 sortOrder 递增
	d1, err := s.CreateDraft(ctx, p.ID, &sp.ID, DraftInput{Title: "第一条", UserPrompt: "做一", Priority: model.TaskHigh})
	if err != nil {
		t.Fatalf("CreateDraft 1 失败：%v", err)
	}
	d2, err := s.CreateDraft(ctx, p.ID, nil, DraftInput{Title: "第二条", UserPrompt: "做二"})
	if err != nil {
		t.Fatalf("CreateDraft 2 失败：%v", err)
	}
	if d1.SortOrder != 0 || d2.SortOrder != 1 {
		t.Errorf("sortOrder 应递增：d1=%d d2=%d", d1.SortOrder, d2.SortOrder)
	}
	dc, err := s.DraftCountsByProject(ctx)
	if err != nil || dc[p.ID] != 2 {
		t.Errorf("DraftCountsByProject = %+v err=%v", dc, err)
	}

	// DispatchDraftPrepared 带上解析后的 AgentID 与 Priority
	a, err := s.CreateAgent(ctx, AgentInput{Kind: model.KindClaudeCode, Name: "cc", ExePath: "/bin/cc"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.DispatchDraftPrepared(ctx, d2.ID, TaskInput{
		Cwd: p.Cwd, Priority: model.TaskLow, AgentID: &a.ID, FullPrompt: "完整二",
	})
	if err != nil {
		t.Fatalf("DispatchDraftPrepared 失败：%v", err)
	}
	if task.AgentID == nil || *task.AgentID != a.ID || task.Priority != model.TaskLow {
		t.Errorf("转正任务应采用 prepared 的 agent 与 priority：%+v", task)
	}
	dc, _ = s.DraftCountsByProject(ctx)
	if dc[p.ID] != 1 {
		t.Errorf("转正后剩余草稿应为 1，got=%d", dc[p.ID])
	}

	// TaskInput.SessionID + TaskFilter.ProjectID + ProjectTaskCounts
	sid := "sess-revise-1"
	t2, err := s.CreateTask(ctx, &TaskInput{
		Cwd: p.Cwd, UserPrompt: "修订", FullPrompt: "full", ProjectID: &p.ID,
		SpecSessionID: &sp.ID, TaskKind: model.TaskKindSpecRevise, SessionID: &sid,
	})
	if err != nil {
		t.Fatal(err)
	}
	if t2.SessionID == nil || *t2.SessionID != sid {
		t.Errorf("TaskInput.SessionID 应落库：%+v", t2.SessionID)
	}
	if _, err := s.CreateTask(ctx, &TaskInput{Cwd: p2.Cwd, UserPrompt: "别的项目", FullPrompt: "f", ProjectID: &p2.ID}); err != nil {
		t.Fatal(err)
	}
	list, total, err := s.ListTasks(ctx, TaskFilter{ProjectID: &p.ID, IncludeOld: true})
	if err != nil || total != 2 || len(list) != 2 {
		t.Fatalf("按 ProjectID 筛选应返回 2 条：total=%d len=%d err=%v", total, len(list), err)
	}
	counts, err := s.ProjectTaskCounts(ctx)
	if err != nil || counts[p.ID].Total != 2 || counts[p.ID].Active != 2 || counts[p2.ID].Total != 1 {
		t.Errorf("ProjectTaskCounts = %+v err=%v", counts, err)
	}
	act, err := s.ActiveTaskCountByProject(ctx, p.ID)
	if err != nil || act != 2 {
		t.Errorf("ActiveTaskCountByProject = %d err=%v", act, err)
	}

	// RAG 计数、全量列举、ExcludeGlobal
	if _, err := s.AddRAGDocument(ctx, RAGInput{ProjectID: &p.ID, Title: "项目指南", FileName: "p.md", RelPath: p.UUID + "/p.md", Content: "项目专用关键字 alphaToken"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddRAGDocument(ctx, RAGInput{ProjectID: nil, Title: "全局指南", FileName: "g.md", RelPath: "global/g.md", Content: "全局关键字 alphaToken"}); err != nil {
		t.Fatal(err)
	}
	allDocs, err := s.ListAllRAGDocuments(ctx)
	if err != nil || len(allDocs) != 2 {
		t.Fatalf("ListAllRAGDocuments 应返回 2 篇：len=%d err=%v", len(allDocs), err)
	}
	rc, err := s.RAGCountsByProject(ctx)
	if err != nil || rc[p.ID] != 1 {
		t.Errorf("RAGCountsByProject = %+v err=%v", rc, err)
	}
	hitsOnly, err := s.SearchRAG(ctx, RAGQuery{ProjectID: &p.ID, Q: "alphaToken", ExcludeGlobal: true})
	if err != nil || len(hitsOnly) != 1 || hitsOnly[0].Doc.ProjectID == nil {
		t.Errorf("ExcludeGlobal=true 不应命中全局文档：%+v err=%v", hitsOnly, err)
	}
}

// TestRAGSearchSnippetHighlight 覆盖 FR-234 片段高亮标记：
// FTS5 路径与 1–2 字符降级路径都用一致的 [命中词] 标记包裹命中词，长文截断带省略号，
// 遇到大小写字节长度变化的 Unicode 字符不越界。
func TestRAGSearchSnippetHighlight(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	p := mustProject(t, s, "高亮项目")

	longPrefix := strings.Repeat("前置上下文说明文字。", 8)
	longSuffix := strings.Repeat("后续补充说明文字。", 8)
	if _, err := s.AddRAGDocument(ctx, RAGInput{
		ProjectID: &p.ID,
		Title:     "短词与长词文档",
		FileName:  "hl.md",
		RelPath:   p.UUID + "/hl.md",
		Content:   longPrefix + "这里使用 Go 语言实现 BlueGreen 灰度回滚机制，" + "带有特殊字符 İstanbul 和 Go 并发。" + longSuffix,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddRAGDocument(ctx, RAGInput{
		ProjectID: &p.ID,
		Title:     "标题含密钥词",
		FileName:  "title-only.md",
		RelPath:   p.UUID + "/title-only.md",
		Content:   "正文里没有这个字，纯粹靠标题匹配。",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. FTS5 长词路径带完整 [BlueGreen]，绝不被 trigram token 截断
	hits, err := s.SearchRAG(ctx, RAGQuery{ProjectID: &p.ID, Q: "BlueGreen"})
	if err != nil || len(hits) != 1 {
		t.Fatalf("FTS5 检索失败：hits=%+v err=%v", hits, err)
	}
	if !strings.Contains(hits[0].Snippet, "[BlueGreen]") {
		t.Errorf("FTS5 片段应包含 [BlueGreen] 标记：%q", hits[0].Snippet)
	}
	// 回归：中文前导词 + 10 字符英文长词（trigram 下曾因 snippet(..., 12) 被腰斩成 [CanaryF]…）
	if _, err := s.AddRAGDocument(ctx, RAGInput{
		ProjectID: &p.ID,
		Title:     "灰度手册",
		FileName:  "canary.md",
		RelPath:   p.UUID + "/canary.md",
		Content:   "生产发布采用 CanaryFlow 分批灰度，出现异常立即切流。",
	}); err != nil {
		t.Fatal(err)
	}
	hits, err = s.SearchRAG(ctx, RAGQuery{ProjectID: &p.ID, Q: "CanaryFlow"})
	if err != nil || len(hits) != 1 {
		t.Fatalf("CanaryFlow 检索失败：hits=%+v err=%v", hits, err)
	}
	if !strings.Contains(hits[0].Snippet, "[CanaryFlow]") {
		t.Errorf("FTS5 片段不应把长词腰斩，应包含完整 [CanaryFlow]：%q", hits[0].Snippet)
	}

	// 2. 降级 2 字符中文路径带 [回滚] 且前后有省略号
	hits, err = s.SearchRAG(ctx, RAGQuery{ProjectID: &p.ID, Q: "回滚"})
	if err != nil || len(hits) != 1 {
		t.Fatalf("中文短词降级检索失败：hits=%+v err=%v", hits, err)
	}
	if !strings.Contains(hits[0].Snippet, "[回滚]") {
		t.Errorf("降级中文短词片段应包含 [回滚] 标记：%q", hits[0].Snippet)
	}
	if !strings.HasPrefix(hits[0].Snippet, "…") || !strings.HasSuffix(hits[0].Snippet, "…") {
		t.Errorf("长正文截断后片段两端应带省略号：%q", hits[0].Snippet)
	}

	// 3. 降级大小写不敏感匹配保留原文大小写（搜 go 应标记原文的 [Go]）
	hits, err = s.SearchRAG(ctx, RAGQuery{ProjectID: &p.ID, Q: "go"})
	if err != nil || len(hits) != 1 {
		t.Fatalf("英文短词降级检索失败：hits=%+v err=%v", hits, err)
	}
	if !strings.Contains(hits[0].Snippet, "[Go]") {
		t.Errorf("降级英文短词片段应保留原文大小写并标记 [Go]：%q", hits[0].Snippet)
	}

	// 4. Unicode 变长大小写字符 İ 后面的短词不应越界或切偏
	got := around("前缀 İstanbul 之后的回滚步骤", "回滚")
	if !strings.Contains(got, "[回滚]") {
		t.Errorf("含 İ 的正文降级片段应准确标记 [回滚]：%q", got)
	}

	// 5. 仅标题命中时，降级片段返回正文开头且不含空 []
	hits, err = s.SearchRAG(ctx, RAGQuery{ProjectID: &p.ID, Q: "密钥"})
	if err != nil || len(hits) != 1 {
		t.Fatalf("仅标题命中检索失败：hits=%+v err=%v", hits, err)
	}
	if strings.Contains(hits[0].Snippet, "[]") || hits[0].Snippet == "" {
		t.Errorf("仅标题命中时应返回正常正文开头而非空标记：%q", hits[0].Snippet)
	}
}
