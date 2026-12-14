package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"tgw/internal/agent"
	"tgw/internal/model"
	"tgw/internal/scheduler"
	"tgw/internal/workspace"
	"tgw/tools/fakeupstream/fakeupstream"
)

// v3Env 在 SchedEnv 上挂上默认布局的 workspace.Layout（.tgw 与 .tmp 都在临时基准目录里），
// 调度器与看板接口共享同一个 Layout，接线方式与 cmd/tgw/main.go 一致。
type v3Env struct {
	*SchedEnv
	Base   string
	Layout *workspace.Layout
}

func newV3Env(t *testing.T) *v3Env {
	t.Helper()
	se := NewSched(t)
	base := t.TempDir()
	layout, err := workspace.ResolveWithBase(base, "")
	if err != nil {
		t.Fatalf("ResolveWithBase 失败：%v", err)
	}
	// 用带 Layout 的调度器替换默认调度器
	if err := se.Sched.Close(); err != nil {
		t.Fatalf("关闭旧调度器失败：%v", err)
	}
	se.Admin.Layout = layout
	t.Cleanup(func() { _ = se.Admin.CloseRAG() })
	se.Sched = scheduler.New(scheduler.Options{
		Store:      se.Store,
		Clock:      se.Clock,
		DataDir:    layout.TgwDir,
		Layout:     layout,
		BaseURL:    se.Server.URL,
		AdapterFor: func(model.AgentKind) (agent.Adapter, bool) { return agent.Fake{}, true },
		Notify:     func(id int64) { se.note(id); se.Admin.NotifyTask(id) },
	})
	se.Admin.Scheduler = se.Sched
	se.Sched.Start()
	return &v3Env{SchedEnv: se, Base: base, Layout: layout}
}

func (v *v3Env) addBasicGroup() int64 {
	v.t.Helper()
	up := v.FakeUpstream("v3-up", fakeupstream.ProtoOpenAI)
	uid := v.AddUpstream("v3-up", up.URL(), model.ProtocolOpenAI, modelFake)
	return v.AddGroup(modelFake, Member{Upstream: uid, Model: modelFake})
}

func (v *v3Env) uploadMultipart(path, fieldName, fileName string, content []byte, extraFields map[string]string) Resp {
	v.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, val := range extraFields {
		if err := mw.WriteField(k, val); err != nil {
			v.t.Fatal(err)
		}
	}
	fw, err := mw.CreateFormFile(fieldName, fileName)
	if err != nil {
		v.t.Fatal(err)
	}
	if _, err := fw.Write(content); err != nil {
		v.t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		v.t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, v.Server.URL+path, &buf)
	if err != nil {
		v.t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-TGW-Session", v.Token)
	resp, err := v.Client.Do(req)
	if err != nil {
		v.t.Fatalf("multipart %s 失败：%v", path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return Resp{Status: resp.StatusCode, Body: b, Header: resp.Header}
}

func makeProjectDir(t *testing.T, withAgentsMd, withSpecify bool, existingSpec string) string {
	t.Helper()
	dir := t.TempDir()
	if withAgentsMd {
		if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("# 工程规范\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if withSpecify {
		if err := os.MkdirAll(filepath.Join(dir, ".specify", "memory"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if existingSpec != "" {
		spDir := filepath.Join(dir, "specs", existingSpec)
		if err := os.MkdirAll(spDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(spDir, "spec.md"), []byte("# 已有规格\n\n## 功能需求\n- FR-1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestV3SC201ProjectConcurrencyAndCRUD 覆盖 SC-201、FR-201 到 FR-207：
// 目录探测、项目 CRUD、同项目 maxConcurrent=1 串行、跨项目并行、活跃任务删除保护 409、任务按项目筛选。
func TestV3SC201ProjectConcurrencyAndCRUD(t *testing.T) {
	v := newV3Env(t)
	gid := v.addBasicGroup()
	// 全局并发给足 4，方便检验「同项目串行、跨项目并行」
	v.SetSchedule(func(s *model.ScheduleSettings) {
		s.MaxConcurrent = 4
		s.WorkdirExclusive = false
	})

	slowAgent := v.AddFakeAgent(gid, FakeAgentOptions{
		Name: "slow-cc",
		Script: script(
			map[string]any{"session": "new"},
			map[string]any{"sleepMs": 220},
			map[string]any{"exit": 0},
		),
	})

	dirA := makeProjectDir(t, true, true, "001-base")
	dirB := makeProjectDir(t, false, false, "001-other")

	// 1. 探测本地目录
	r := v.API(http.MethodPost, "/api/projects/inspect", map[string]any{"cwd": dirA})
	if r.Status != http.StatusOK {
		t.Fatalf("inspect 失败：status=%d body=%s", r.Status, r.Body)
	}
	var insp struct {
		Exists      bool  `json:"exists"`
		IsDir       bool  `json:"isDir"`
		HasAgentsMd bool  `json:"hasAgentsMd"`
		HasSpecify  bool  `json:"hasSpecify"`
		Specs       []any `json:"specs"`
	}
	v.decode(r, &insp)
	if !insp.Exists || !insp.IsDir || !insp.HasAgentsMd || !insp.HasSpecify || len(insp.Specs) != 1 {
		t.Fatalf("目录探测结果不对：%+v", insp)
	}

	// 2. 创建项目 A（maxConcurrent=1）和项目 B（maxConcurrent=1）
	rA := v.API(http.MethodPost, "/api/projects", map[string]any{
		"name": "项目A", "cwd": dirA, "defaultAgentId": slowAgent,
		"defaultPriority": "high", "maxConcurrent": 1, "defaultPrompt": "遵守代码规范",
	})
	if rA.Status != http.StatusCreated {
		t.Fatalf("创建项目A失败：status=%d body=%s", rA.Status, rA.Body)
	}
	var projA struct {
		ID   int64  `json:"id"`
		UUID string `json:"uuid"`
	}
	v.decode(rA, &projA)
	if projA.ID <= 0 || projA.UUID == "" {
		t.Fatalf("项目A缺少 ID 或 UUID：%+v", projA)
	}

	rB := v.API(http.MethodPost, "/api/projects", map[string]any{
		"name": "项目B", "cwd": dirB, "defaultAgentId": slowAgent, "maxConcurrent": 1,
	})
	if rB.Status != http.StatusCreated {
		t.Fatalf("创建项目B失败：status=%d body=%s", rB.Status, rB.Body)
	}
	var projB struct {
		ID int64 `json:"id"`
	}
	v.decode(rB, &projB)

	// 观察项目 A 任意时刻同时处于 running 的最大任务数，以及是否出现 A 和 B 同时 running
	var mu sync.Mutex
	maxARunning := 0
	bothRunning := false
	cancelWatch := v.Watch(func(int64) {
		ctx := context.Background()
		counts, err := v.Store.ProjectTaskCounts(ctx)
		if err != nil {
			return
		}
		mu.Lock()
		if counts[projA.ID].Running > maxARunning {
			maxARunning = counts[projA.ID].Running
		}
		if counts[projA.ID].Running >= 1 && counts[projB.ID].Running >= 1 {
			bothRunning = true
		}
		mu.Unlock()
	})
	defer cancelWatch()

	// 3. 给项目 A 提交 3 个任务（省略 cwd/agentId/priority，检验自动继承），给项目 B 提交 1 个任务
	var idsA []int64
	for i := 1; i <= 3; i++ {
		resp := v.API(http.MethodPost, "/api/tasks", map[string]any{
			"projectId": projA.ID,
			"prompt":    fmt.Sprintf("项目A任务%d", i),
		})
		if resp.Status != http.StatusAccepted {
			t.Fatalf("提交项目A任务%d失败：status=%d body=%s", i, resp.Status, resp.Body)
		}
		var tv struct {
			ID          int64  `json:"id"`
			Priority    string `json:"priority"`
			ProjectName string `json:"projectName"`
		}
		v.decode(resp, &tv)
		if tv.Priority != "high" || tv.ProjectName != "项目A" {
			t.Errorf("任务未正确继承项目配置：%+v", tv)
		}
		idsA = append(idsA, tv.ID)
	}
	respB := v.API(http.MethodPost, "/api/tasks", map[string]any{
		"projectId": projB.ID,
		"prompt":    "项目B并行任务",
	})
	if respB.Status != http.StatusAccepted {
		t.Fatalf("提交项目B任务失败：status=%d body=%s", respB.Status, respB.Body)
	}
	var tvB struct {
		ID int64 `json:"id"`
	}
	v.decode(respB, &tvB)

	// 活跃期间尝试删除项目 A → 409 project_has_active_tasks（FR-206）
	delBusy := v.API(http.MethodDelete, fmt.Sprintf("/api/projects/%d", projA.ID), nil)
	if delBusy.Status != http.StatusConflict || !strings.Contains(string(delBusy.Body), "project_has_active_tasks") {
		t.Errorf("有未终态任务时删除项目应返回 409 project_has_active_tasks，得到 status=%d body=%s", delBusy.Status, delBusy.Body)
	}

	// 等全部 4 个任务执行完成
	for _, id := range append(idsA, tvB.ID) {
		v.WaitState(id, model.TaskDone)
	}

	mu.Lock()
	gotMaxA := maxARunning
	gotBoth := bothRunning
	mu.Unlock()
	if gotMaxA > 1 {
		t.Errorf("SC-201 失败：项目A maxConcurrent=1，却同时运行了 %d 个任务", gotMaxA)
	}
	if !gotBoth {
		t.Errorf("SC-201 失败：项目A 与 项目B 应并行运行互不阻塞")
	}

	// 4. 按项目筛选任务列表（FR-207）
	listR := v.API(http.MethodGet, fmt.Sprintf("/api/tasks?projectId=%d&includeFinished=1", projA.ID), nil)
	if listR.Status != http.StatusOK {
		t.Fatalf("按项目查任务失败：status=%d body=%s", listR.Status, listR.Body)
	}
	var listResp struct {
		Total int `json:"total"`
		Items []struct {
			ProjectName string `json:"projectName"`
		} `json:"items"`
	}
	v.decode(listR, &listResp)
	if listResp.Total != 3 || len(listResp.Items) != 3 || listResp.Items[0].ProjectName != "项目A" {
		t.Errorf("按项目筛选结果不对：%+v", listResp)
	}

	// 5. 全部终态后可以正常删除项目 B
	delOK := v.API(http.MethodDelete, fmt.Sprintf("/api/projects/%d?cleanTmp=1", projB.ID), nil)
	if delOK.Status != http.StatusOK {
		t.Errorf("任务全部终态后删除项目应成功，得到 status=%d body=%s", delOK.Status, delOK.Body)
	}
}

// TestV3SC202SpecKitThreeStepLoop 覆盖 SC-202、FR-208 到 FR-216：
// 发起生成规范 → 假 agent 写出 spec.md/tasks.md → reviewing 在线预览 → 未确认前 409 →
// 修订续接原会话 → 确认规范 → 按 Phase 生成草稿队列 → 增改排删 → 一键开始调度全部完成 → 导入已有规范。
func TestV3SC202SpecKitThreeStepLoop(t *testing.T) {
	v := newV3Env(t)
	gid := v.addBasicGroup()

	specContentV1 := "# 功能规格：用户登录\n\n## 功能需求\n- FR-1 支持账号密码登录\n"
	specContentV2 := "# 功能规格：用户登录（修订版）\n\n## 功能需求\n- FR-1 支持账号密码与验证码登录\n"
	planContent := "# 技术计划\n\n新增 auth 模块。\n"
	tasksContent := `# 任务清单

## Phase 1: 后端接口
- [ ] T001 实现登录接口
- [ ] T002 实现登出接口

## Phase 2: 前端页面
- [ ] T003 实现登录表单
`
	specAgent := v.AddFakeAgent(gid, FakeAgentOptions{
		Name: "spec-agent",
		Script: script(
			map[string]any{"session": "sess-spec-001"},
			// 首次生成写三份规范文档
			map[string]any{"unlessResume": true, "writePath": "specs/001-login/spec.md", "writeContent": specContentV1},
			map[string]any{"unlessResume": true, "writePath": "specs/001-login/plan.md", "writeContent": planContent},
			map[string]any{"unlessResume": true, "writePath": "specs/001-login/tasks.md", "writeContent": tasksContent},
			// 修订时续接同一会话，更新 spec.md
			map[string]any{"onlyResume": true, "writePath": "specs/001-login/spec.md", "writeContent": specContentV2},
			map[string]any{"exit": 0},
		),
	})
	devAgent := v.AddFakeAgent(gid, FakeAgentOptions{
		Name:   "dev-agent",
		Script: script(map[string]any{"session": "new"}, map[string]any{"exit": 0}),
	})

	projDir := makeProjectDir(t, true, false, "")
	rProj := v.API(http.MethodPost, "/api/projects", map[string]any{
		"name": "登录工程", "cwd": projDir, "defaultAgentId": devAgent, "maxConcurrent": 1,
	})
	if rProj.Status != http.StatusCreated {
		t.Fatalf("创建项目失败：%d %s", rProj.Status, rProj.Body)
	}
	var proj struct {
		ID int64 `json:"id"`
	}
	v.decode(rProj, &proj)

	// Step 1：发起生成规范（mode=generate）→ 202
	rGen := v.API(http.MethodPost, fmt.Sprintf("/api/projects/%d/specs", proj.ID), map[string]any{
		"mode": "generate", "title": "login", "requirement": "增加用户登录功能", "agentId": specAgent,
	})
	if rGen.Status != http.StatusAccepted {
		t.Fatalf("发起生成规范失败：status=%d body=%s", rGen.Status, rGen.Body)
	}
	var sp struct {
		ID        int64  `json:"id"`
		GenTaskID *int64 `json:"genTaskId"`
		Status    string `json:"status"`
	}
	v.decode(rGen, &sp)
	if sp.ID <= 0 || sp.GenTaskID == nil {
		t.Fatalf("生成规范响应缺少 id/genTaskId：%s", rGen.Body)
	}
	v.WaitState(*sp.GenTaskID, model.TaskDone)

	// Step 2：自动进入 reviewing 且在线预览能看到三份文件
	rDetail := v.API(http.MethodGet, fmt.Sprintf("/api/projects/%d/specs/%d", proj.ID, sp.ID), nil)
	if rDetail.Status != http.StatusOK {
		t.Fatalf("读取规范详情失败：%d %s", rDetail.Status, rDetail.Body)
	}
	var detail struct {
		Status    string  `json:"status"`
		SpecDir   string  `json:"specDir"`
		SessionID *string `json:"sessionId"`
		Files     []struct {
			Name    string `json:"name"`
			Exists  bool   `json:"exists"`
			Content string `json:"content"`
		} `json:"files"`
	}
	v.decode(rDetail, &detail)
	if detail.Status != "reviewing" || detail.SpecDir != "specs/001-login" {
		t.Fatalf("规范应进入 reviewing 且目录为 specs/001-login，得到：%+v", detail)
	}
	if detail.SessionID == nil || *detail.SessionID != "sess-spec-001" {
		t.Errorf("应记录原会话标识供修订续接，得到：%v", detail.SessionID)
	}
	if len(detail.Files) != 3 || !detail.Files[0].Exists || !strings.Contains(detail.Files[0].Content, "用户登录") {
		t.Errorf("规范文件在线预览内容不对：%+v", detail.Files)
	}

	// Step 2b：未确认前调用 generate-queue 必须返回 409 spec_not_confirmed（SC-202）
	rEarly := v.API(http.MethodPost, fmt.Sprintf("/api/projects/%d/specs/%d/generate-queue", proj.ID, sp.ID), nil)
	if rEarly.Status != http.StatusConflict || !strings.Contains(string(rEarly.Body), "spec_not_confirmed") {
		t.Fatalf("未确认规范前生成队列应返回 409 spec_not_confirmed，得到：%d %s", rEarly.Status, rEarly.Body)
	}

	// Step 2c：提交修订意见 → 续接原会话写出修订版 spec.md → 回到 reviewing
	rRev := v.API(http.MethodPost, fmt.Sprintf("/api/projects/%d/specs/%d/revise", proj.ID, sp.ID), map[string]any{
		"feedback": "补充验证码登录", "agentId": specAgent,
	})
	if rRev.Status != http.StatusAccepted {
		t.Fatalf("发起修订失败：%d %s", rRev.Status, rRev.Body)
	}
	var revResp struct {
		GenTaskID *int64 `json:"genTaskId"`
	}
	v.decode(rRev, &revResp)
	v.WaitState(*revResp.GenTaskID, model.TaskDone)

	rDetail2 := v.API(http.MethodGet, fmt.Sprintf("/api/projects/%d/specs/%d", proj.ID, sp.ID), nil)
	v.decode(rDetail2, &detail)
	if detail.Status != "reviewing" || !strings.Contains(detail.Files[0].Content, "修订版") {
		t.Fatalf("修订后应续接原会话改写 spec.md 并回到 reviewing：status=%s content=%q", detail.Status, detail.Files[0].Content)
	}

	// Step 2d：确认规范 → 200 confirmed
	rConf := v.API(http.MethodPost, fmt.Sprintf("/api/projects/%d/specs/%d/confirm", proj.ID, sp.ID), nil)
	if rConf.Status != http.StatusOK {
		t.Fatalf("确认规范失败：%d %s", rConf.Status, rConf.Body)
	}

	// Step 3a：生成草稿队列 → 201 拆出 3 条草稿
	rQ := v.API(http.MethodPost, fmt.Sprintf("/api/projects/%d/specs/%d/generate-queue", proj.ID, sp.ID), nil)
	if rQ.Status != http.StatusCreated {
		t.Fatalf("生成草稿队列失败：%d %s", rQ.Status, rQ.Body)
	}
	var qResp struct {
		Items []struct {
			ID    int64  `json:"id"`
			Title string `json:"title"`
		} `json:"items"`
	}
	v.decode(rQ, &qResp)
	if len(qResp.Items) != 3 {
		t.Fatalf("tasks.md 应拆出 3 条草稿，得到 %d：%s", len(qResp.Items), rQ.Body)
	}

	// Step 3b：草稿队列编辑、重排、新增与删除
	rPatch := v.API(http.MethodPatch, fmt.Sprintf("/api/projects/%d/drafts/%d", proj.ID, qResp.Items[0].ID), map[string]any{
		"title": "T001 登录接口（已改）", "priority": "high",
	})
	if rPatch.Status != http.StatusOK {
		t.Fatalf("编辑草稿失败：%d %s", rPatch.Status, rPatch.Body)
	}
	rReord := v.API(http.MethodPost, fmt.Sprintf("/api/projects/%d/drafts/reorder", proj.ID), map[string]any{
		"ids": []int64{qResp.Items[2].ID, qResp.Items[0].ID, qResp.Items[1].ID},
	})
	if rReord.Status != http.StatusOK {
		t.Fatalf("草稿排序失败：%d %s", rReord.Status, rReord.Body)
	}
	rAdd := v.API(http.MethodPost, fmt.Sprintf("/api/projects/%d/drafts", proj.ID), map[string]any{
		"title": "临时草稿", "prompt": "待删", "noSpec": true,
	})
	if rAdd.Status != http.StatusCreated {
		t.Fatalf("新增草稿失败：%d %s", rAdd.Status, rAdd.Body)
	}
	var extraDraft struct {
		ID int64 `json:"id"`
	}
	v.decode(rAdd, &extraDraft)
	if rDel := v.API(http.MethodDelete, fmt.Sprintf("/api/projects/%d/drafts/%d", proj.ID, extraDraft.ID), nil); rDel.Status != http.StatusOK {
		t.Fatalf("删除草稿失败：%d %s", rDel.Status, rDel.Body)
	}

	// Step 3c：一键开始调度 → 202 返回 3 个正式任务，全部执行完成
	rDisp := v.API(http.MethodPost, fmt.Sprintf("/api/projects/%d/drafts/dispatch", proj.ID), map[string]any{})
	if rDisp.Status != http.StatusAccepted {
		t.Fatalf("开始调度失败：%d %s", rDisp.Status, rDisp.Body)
	}
	var dispResp struct {
		Items []struct {
			ID            int64  `json:"id"`
			SpecSessionID *int64 `json:"specSessionId"`
		} `json:"items"`
	}
	v.decode(rDisp, &dispResp)
	if len(dispResp.Items) != 3 {
		t.Fatalf("应转正 3 条任务，得到 %d", len(dispResp.Items))
	}
	for _, item := range dispResp.Items {
		if item.SpecSessionID == nil || *item.SpecSessionID != sp.ID {
			t.Errorf("转正任务应关联 specSessionId=%d，得到 %v", sp.ID, item.SpecSessionID)
		}
		v.WaitState(item.ID, model.TaskDone)
	}

	// 导入已有规范 + 路径穿越拒绝
	rImp := v.API(http.MethodPost, fmt.Sprintf("/api/projects/%d/specs", proj.ID), map[string]any{
		"mode": "import", "title": "导入测试", "specPath": "specs/001-login/spec.md",
	})
	if rImp.Status != http.StatusCreated {
		t.Errorf("导入已有规范应返回 201，得到 %d %s", rImp.Status, rImp.Body)
	}
	rEsc := v.API(http.MethodPost, fmt.Sprintf("/api/projects/%d/specs", proj.ID), map[string]any{
		"mode": "import", "title": "越界", "specPath": "../../etc/passwd",
	})
	if rEsc.Status != http.StatusUnprocessableEntity {
		t.Errorf("路径穿越导入应被 422 拒绝，得到 %d %s", rEsc.Status, rEsc.Body)
	}
}

// TestV3SC203SC204SC205StorageMigrationAndSafeClean 覆盖 SC-203、SC-204、SC-205、FR-217 到 FR-226：
// 隐藏目录属性、旧 ./data 迁移展示、.tmp 动态切换即时生效、.tgw 切换标记重启、以及跳过运行中目录的安全清理。
func TestV3SC203SC204SC205StorageMigrationAndSafeClean(t *testing.T) {
	// SC-203 + SC-204：独立目录验证旧 ./data 自动迁移且保留原目录 + Windows 隐藏属性
	migBase := t.TempDir()
	legacyDir := filepath.Join(migBase, "data")
	if err := os.MkdirAll(legacyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "tgw.db"), []byte("legacy-db-marker"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "master.key"), []byte("legacy-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	migLayout, err := workspace.ResolveWithBase(migBase, "")
	if err != nil {
		t.Fatalf("ResolveWithBase 迁移失败：%v", err)
	}
	if migLayout.MigratedFrom == "" {
		t.Errorf("SC-204：应记录 migratedFrom")
	}
	if _, err := os.Stat(filepath.Join(migLayout.DBDir, "tgw.db")); err != nil {
		t.Errorf("SC-204：.tgw/db/tgw.db 应已复制：%v", err)
	}
	if _, err := os.Stat(filepath.Join(legacyDir, "tgw.db")); err != nil {
		t.Errorf("SC-204：原 ./data/tgw.db 应完好保留：%v", err)
	}
	if runtime.GOOS == "windows" {
		hid := migLayout.Hidden()
		if !hid["tgw"] || !hid["tmp"] {
			t.Errorf("SC-203：Windows 下 .tgw 与 .tmp 均应带隐藏属性：%+v", hid)
		}
	}

	// SC-205：系统存储接口、路径修改与跳过活跃运行目录的安全清理
	v := newV3Env(t)
	gid := v.addBasicGroup()
	holdAgent := v.AddFakeAgent(gid, FakeAgentOptions{
		Name: "hold-agent",
		Script: script(
			map[string]any{"session": "sess-hold"},
			// 往当前运行的 $TEMP 写一个活跃缓存文件，再睡眠等待清理请求触发
			map[string]any{"writePath": "$TEMP/active-run.bin", "writeContent": "ACTIVE-DATA-DO-NOT-DELETE"},
			map[string]any{"sleepMs": 1500},
			map[string]any{"exit": 0},
		),
	})
	projDir := makeProjectDir(t, false, false, "001-p")
	rP := v.API(http.MethodPost, "/api/projects", map[string]any{
		"name": "缓存项目", "cwd": projDir, "defaultAgentId": holdAgent,
	})
	var proj struct {
		ID   int64  `json:"id"`
		UUID string `json:"uuid"`
	}
	v.decode(rP, &proj)

	// 先在项目 .tmp 下放一个闲置缓存文件 + 上传一个附件
	idleDir := filepath.Join(v.Layout.CurrentTmpDir(), proj.UUID, "runs", "old-idle-run")
	if err := os.MkdirAll(idleDir, 0o700); err != nil {
		t.Fatal(err)
	}
	idleBytes := bytes.Repeat([]byte("I"), 4096)
	if err := os.WriteFile(filepath.Join(idleDir, "old.tmp"), idleBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	rUp := v.uploadMultipart(fmt.Sprintf("/api/projects/%d/attachments", proj.ID), "file", "pic.png", bytes.Repeat([]byte("P"), 2048), nil)
	if rUp.Status != http.StatusCreated {
		t.Fatalf("上传附件失败：%d %s", rUp.Status, rUp.Body)
	}

	// 启动一个执行中的任务，等它在运行目录里把 active-run.bin 写出来
	rTask := v.API(http.MethodPost, "/api/tasks", map[string]any{
		"projectId": proj.ID, "prompt": "长任务占住运行目录",
	})
	var tk struct {
		ID int64 `json:"id"`
	}
	v.decode(rTask, &tk)
	v.WaitState(tk.ID, model.TaskRunning)

	// 等进程写出 active-run.bin（最多 3 秒）
	var activeFile string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		dirs := v.Sched.ActiveRunDirs()
		if len(dirs) > 0 {
			cand := filepath.Join(dirs[0], "active-run.bin")
			if _, err := os.Stat(cand); err == nil {
				activeFile = cand
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	if activeFile == "" {
		t.Fatalf("假 agent 未在活跃运行目录写出 active-run.bin")
	}

	// 查 GET /api/system/storage：应看到项目占用与 activeRuns=1
	rStor := v.API(http.MethodGet, "/api/system/storage", nil)
	if rStor.Status != http.StatusOK {
		t.Fatalf("GET /api/system/storage 失败：%d %s", rStor.Status, rStor.Body)
	}
	var stor struct {
		Dirs     []any `json:"dirs"`
		Projects []struct {
			UUID       string `json:"uuid"`
			SizeBytes  int64  `json:"sizeBytes"`
			ActiveRuns int    `json:"activeRuns"`
		} `json:"projects"`
	}
	v.decode(rStor, &stor)
	if len(stor.Dirs) != 6 || len(stor.Projects) != 1 || stor.Projects[0].ActiveRuns != 1 || stor.Projects[0].SizeBytes < 6144 {
		t.Errorf("存储概况数据不符：%+v", stor)
	}

	// 执行该项目 .tmp 清理 → 应清掉闲置文件(4096)与附件(2048)，跳过运行中目录
	rClean := v.API(http.MethodPost, "/api/system/cache/clean", map[string]any{"projectId": proj.ID})
	if rClean.Status != http.StatusOK {
		t.Fatalf("清理缓存失败：%d %s", rClean.Status, rClean.Body)
	}
	var cleanRes struct {
		FreedBytes    int64 `json:"freedBytes"`
		DeletedFiles  int64 `json:"deletedFiles"`
		SkippedActive int64 `json:"skippedActive"`
	}
	v.decode(rClean, &cleanRes)
	if cleanRes.FreedBytes != 4096+2048 || cleanRes.DeletedFiles != 2 || cleanRes.SkippedActive < 1 {
		t.Errorf("SC-205 清理结果不符：%+v", cleanRes)
	}
	if _, err := os.Stat(activeFile); err != nil {
		t.Errorf("SC-205 失败：运行中任务的缓存文件不应被删除：%v", err)
	}
	// 等运行中任务结束
	v.WaitState(tk.ID, model.TaskDone)

	// 修改路径：.tmp 即时生效，.tgw 写引导文件并置 restartRequired + restartReasons
	newTmp := filepath.Join(t.TempDir(), "moved-tmp")
	newTgw := filepath.Join(t.TempDir(), "moved-tgw")
	rPut := v.API(http.MethodPut, "/api/system/storage", map[string]any{
		"tmpDir": newTmp, "tgwDir": newTgw,
	})
	if rPut.Status != http.StatusOK {
		t.Fatalf("修改路径失败：%d %s", rPut.Status, rPut.Body)
	}
	if v.Layout.CurrentTmpDir() != newTmp {
		t.Errorf(".tmp 路径未立即生效：got=%q want=%q", v.Layout.CurrentTmpDir(), newTmp)
	}
	boot, ok, _ := workspace.ReadBootstrap(v.Base)
	if !ok || boot.TmpRoot != newTmp || boot.DataRoot != newTgw {
		t.Errorf("引导文件未写入自定义路径：ok=%v boot=%+v", ok, boot)
	}
	var sess struct {
		RestartRequired bool     `json:"restartRequired"`
		RestartReasons  []string `json:"restartReasons"`
	}
	v.decode(v.API(http.MethodGet, "/api/session", nil), &sess)
	if !sess.RestartRequired || len(sess.RestartReasons) == 0 {
		t.Errorf("/api/session 应报告 restartRequired=true 与非空 restartReasons：%+v", sess)
	}
}

// TestV3SC206SC207MemoryAttachmentsAndMasking 覆盖 SC-206、SC-207、FR-227 到 FR-232：
// 任务输出带真 Key 明文时归档记忆彻底脱敏、在线编辑 MEMORY.md 脱敏、下个任务自动注入精简记忆与目录路径、
// 附件落 .tmp 并在提示词引用、清理 .tmp 后附件消失而记忆完好。
func TestV3SC206SC207MemoryAttachmentsAndMasking(t *testing.T) {
	v := newV3Env(t)
	gid := v.addBasicGroup()
	secretProbe := "sk-tgw-0123456789abcdef0123456789abcdef01239876"
	ag := v.AddFakeAgent(gid, FakeAgentOptions{
		Name: "mem-agent",
		Script: script(
			map[string]any{"session": "new"},
			map[string]any{"print": "调试输出包含密钥 " + secretProbe + " 请注意"},
			map[string]any{"exit": 0},
		),
	})
	projDir := makeProjectDir(t, false, false, "001-mem")
	rP := v.API(http.MethodPost, "/api/projects", map[string]any{
		"name": "记忆项目", "cwd": projDir, "defaultAgentId": ag,
	})
	var proj struct {
		ID   int64  `json:"id"`
		UUID string `json:"uuid"`
	}
	v.decode(rP, &proj)

	// 上传大文件附件到项目 → 落盘 .tmp/<uuid>/attachments/
	rAtt := v.uploadMultipart(fmt.Sprintf("/api/projects/%d/attachments", proj.ID), "file", "mockup.png", []byte("PNG-RAW-BINARY"), nil)
	if rAtt.Status != http.StatusCreated {
		t.Fatalf("上传附件失败：%d %s", rAtt.Status, rAtt.Body)
	}
	var att struct {
		ID           int64  `json:"id"`
		ExistsOnDisk bool   `json:"existsOnDisk"`
		AbsPath      string `json:"absPath"`
	}
	v.decode(rAtt, &att)
	if !att.ExistsOnDisk || !strings.Contains(filepath.ToSlash(att.AbsPath), proj.UUID+"/attachments/") {
		t.Fatalf("SC-207：附件未落入 .tmp/<uuid>/attachments/：%+v", att)
	}
	// 确认不在 memory/ 下
	if strings.Contains(strings.ToLower(att.AbsPath), strings.ToLower(v.Layout.MemoryDir)) {
		t.Fatalf("SC-207：附件绝不能放进 memory 目录：%s", att.AbsPath)
	}

	// 任务 1：携带附件提交，执行完成后自动归档脱敏记忆
	rT1 := v.API(http.MethodPost, "/api/tasks", map[string]any{
		"projectId": proj.ID, "prompt": "实现页面，参考设计图", "attachmentIds": []int64{att.ID},
	})
	if rT1.Status != http.StatusAccepted {
		t.Fatalf("提交任务1失败：%d %s", rT1.Status, rT1.Body)
	}
	var t1 struct {
		ID int64 `json:"id"`
	}
	v.decode(rT1, &t1)
	v.WaitState(t1.ID, model.TaskDone)

	// 验证任务 1 的完整提示词引用了附件绝对路径（SC-207）
	var p1 struct {
		FullPrompt string `json:"fullPrompt"`
	}
	v.decode(v.API(http.MethodGet, fmt.Sprintf("/api/tasks/%d/prompt", t1.ID), nil), &p1)
	if !strings.Contains(p1.FullPrompt, att.AbsPath) {
		t.Errorf("SC-207：任务提示词应包含附件绝对路径 %q，实际：\n%s", att.AbsPath, p1.FullPrompt)
	}

	// 验证记忆归档脱敏（SC-206）
	rMem := v.API(http.MethodGet, fmt.Sprintf("/api/projects/%d/memory", proj.ID), nil)
	if rMem.Status != http.StatusOK {
		t.Fatalf("读取项目记忆失败：%d %s", rMem.Status, rMem.Body)
	}
	var mem struct {
		MemoryDir string `json:"memoryDir"`
		Content   string `json:"content"`
		Files     []struct {
			Name string `json:"name"`
		} `json:"files"`
	}
	v.decode(rMem, &mem)
	if len(mem.Files) != 1 || mem.Files[0].Name != fmt.Sprintf("task-%d.md", t1.ID) {
		t.Fatalf("应归档 1 份任务记忆，得到：%+v", mem.Files)
	}
	rFile := v.API(http.MethodGet, fmt.Sprintf("/api/projects/%d/memory/files/%s", proj.ID, mem.Files[0].Name), nil)
	if rFile.Status != http.StatusOK {
		t.Fatalf("读任务记忆文件失败：%d %s", rFile.Status, rFile.Body)
	}
	if strings.Contains(string(rFile.Body), secretProbe) {
		t.Fatalf("SC-206 严重缺陷：任务记忆文件泄露了 Key 明文！body=%s", rFile.Body)
	}
	if !strings.Contains(string(rFile.Body), "9876") {
		t.Errorf("任务记忆应保留脱敏后的尾号：%s", rFile.Body)
	}

	// 在线编辑 MEMORY.md（含 Key 明文）→ 保存后自动脱敏
	rPutMem := v.API(http.MethodPut, fmt.Sprintf("/api/projects/%d/memory", proj.ID), map[string]any{
		"content": "# 长期约定\n核心架构采用分层存储；绝不泄露 " + secretProbe + "\n",
	})
	if rPutMem.Status != http.StatusOK || strings.Contains(string(rPutMem.Body), secretProbe) {
		t.Fatalf("保存 MEMORY.md 应脱敏：status=%d body=%s", rPutMem.Status, rPutMem.Body)
	}

	// 记忆文件接口防路径穿越
	if rBad := v.API(http.MethodGet, fmt.Sprintf("/api/projects/%d/memory/files/..secret.md", proj.ID), nil); rBad.Status != http.StatusBadRequest {
		t.Errorf("非法记忆文件名应返回 400，得到 %d", rBad.Status)
	}

	// 任务 2：同一项目下一个任务的 full_prompt 应自动注入精简记忆摘要与工作区目录路径（SC-206）
	rT2 := v.API(http.MethodPost, "/api/tasks", map[string]any{
		"projectId": proj.ID, "prompt": "第二个任务",
	})
	var t2 struct {
		ID int64 `json:"id"`
	}
	v.decode(rT2, &t2)
	var p2 struct {
		FullPrompt string `json:"fullPrompt"`
	}
	v.decode(v.API(http.MethodGet, fmt.Sprintf("/api/tasks/%d/prompt", t2.ID), nil), &p2)
	for _, want := range []string{"核心架构采用分层存储", "TGW_PROJECT_MEMORY_DIR", "TGW_PROJECT_RAG_DIR", "TGW_PROJECT_TMP_DIR", v.Layout.MemoryDir, v.Layout.RAGDir} {
		if !strings.Contains(p2.FullPrompt, want) {
			t.Errorf("SC-206：第二个任务提示词缺少 %q", want)
		}
	}
	v.WaitState(t2.ID, model.TaskDone)

	// 清理该项目 .tmp → 附件磁盘文件被清空，existsOnDisk=false，而 memory/ 内容完好（SC-207）
	if rC := v.API(http.MethodPost, "/api/system/cache/clean", map[string]any{"projectId": proj.ID}); rC.Status != http.StatusOK {
		t.Fatalf("清理项目缓存失败：%d %s", rC.Status, rC.Body)
	}
	var attList struct {
		Items []struct {
			ExistsOnDisk bool `json:"existsOnDisk"`
		} `json:"items"`
	}
	v.decode(v.API(http.MethodGet, fmt.Sprintf("/api/projects/%d/attachments", proj.ID), nil), &attList)
	if len(attList.Items) != 1 || attList.Items[0].ExistsOnDisk {
		t.Errorf("SC-207：清理 .tmp 后附件 existsOnDisk 应为 false：%+v", attList.Items)
	}
	var memAfter struct {
		Content string `json:"content"`
	}
	v.decode(v.API(http.MethodGet, fmt.Sprintf("/api/projects/%d/memory", proj.ID), nil), &memAfter)
	if !strings.Contains(memAfter.Content, "核心架构采用分层存储") {
		t.Errorf("SC-207：清理 .tmp 后记忆目录内容应完好无损：%q", memAfter.Content)
	}
}

// TestV3SC208RAGSearchAndCSRFGuard 覆盖 SC-208、FR-226、FR-233 到 FR-235：
// 项目库 + 全局库（JSON & multipart）写入、中英文长词 FTS5 与 2 字短词 LIKE 检索、
// includeGlobal 过滤、删除后索引与磁盘同步清理、以及无会话令牌写操作 401 防护。
func TestV3SC208RAGSearchAndCSRFGuard(t *testing.T) {
	v := newV3Env(t)
	projDir := makeProjectDir(t, false, false, "")
	rP := v.API(http.MethodPost, "/api/projects", map[string]any{"name": "知识库项目", "cwd": projDir})
	var proj struct {
		ID   int64  `json:"id"`
		UUID string `json:"uuid"`
	}
	v.decode(rP, &proj)

	// 1. JSON 写入项目知识库文档（含真实格式 TGW Key 验证脱敏）
	secret := "sk-tgw-fedcba9876543210fedcba9876543210fedcabcd"
	rDoc1 := v.API(http.MethodPost, "/api/rag/documents", map[string]any{
		"projectId": proj.ID,
		"title":     "部署与灰度手册",
		"fileName":  "deploy.md",
		"content":   "本文说明 BlueGreen 部署架构，严禁在日志打印 " + secret + "，回滚阈值 5%。",
	})
	if rDoc1.Status != http.StatusCreated {
		t.Fatalf("新建项目知识库文档失败：%d %s", rDoc1.Status, rDoc1.Body)
	}
	if strings.Contains(string(rDoc1.Body), secret) {
		t.Fatalf("知识库文档未对 Key 脱敏：%s", rDoc1.Body)
	}
	var doc1 struct {
		ID int64 `json:"id"`
	}
	v.decode(rDoc1, &doc1)

	// 2. multipart 上传全局知识库文档
	rDoc2 := v.uploadMultipart("/api/rag/documents", "file", "security.md",
		[]byte("# 安全红线\n全部外部请求必须走 ZeroTrust 鉴权网关。"),
		map[string]string{"title": "全局安全规范"})
	if rDoc2.Status != http.StatusCreated {
		t.Fatalf("上传全局知识库文档失败：%d %s", rDoc2.Status, rDoc2.Body)
	}
	var doc2 struct {
		ID int64 `json:"id"`
	}
	v.decode(rDoc2, &doc2)

	// 3. 长词 FTS5 检索（英文 & 中文 ≥3 字）
	var hits struct {
		Items []struct {
			Doc struct {
				ID int64 `json:"id"`
			} `json:"doc"`
			Snippet string `json:"snippet"`
		} `json:"items"`
	}
	v.decode(v.API(http.MethodGet, fmt.Sprintf("/api/rag/search?q=BlueGreen&projectId=%d&includeGlobal=1", proj.ID), nil), &hits)
	if len(hits.Items) != 1 || hits.Items[0].Doc.ID != doc1.ID || hits.Items[0].Snippet == "" {
		t.Errorf("英文长词 FTS5 检索失败：%+v", hits)
	}
	v.decode(v.API(http.MethodGet, fmt.Sprintf("/api/rag/search?q=鉴权网关&projectId=%d&includeGlobal=1", proj.ID), nil), &hits)
	if len(hits.Items) != 1 || hits.Items[0].Doc.ID != doc2.ID {
		t.Errorf("中文长词应同时命中全局库：%+v", hits)
	}
	// includeGlobal=0 时不应命中全局文档
	v.decode(v.API(http.MethodGet, fmt.Sprintf("/api/rag/search?q=鉴权网关&projectId=%d&includeGlobal=0", proj.ID), nil), &hits)
	if len(hits.Items) != 0 {
		t.Errorf("includeGlobal=0 不应命中全局文档：%+v", hits)
	}
	// 2 字短词降级 LIKE 检索
	v.decode(v.API(http.MethodGet, fmt.Sprintf("/api/rag/search?q=回滚&projectId=%d", proj.ID), nil), &hits)
	if len(hits.Items) != 1 || hits.Items[0].Doc.ID != doc1.ID {
		t.Errorf("两字短词应降级命中：%+v", hits)
	}

	// 4. 删除项目文档 → FTS5 不再命中且磁盘文件已删除（SC-208）
	diskPath := filepath.Join(v.Layout.RAGDir, proj.UUID, "deploy.md")
	if _, err := os.Stat(diskPath); err != nil {
		t.Fatalf("删除前磁盘文件应存在：%v", err)
	}
	if rDel := v.API(http.MethodDelete, fmt.Sprintf("/api/rag/documents/%d", doc1.ID), nil); rDel.Status != http.StatusOK {
		t.Fatalf("删除知识库文档失败：%d %s", rDel.Status, rDel.Body)
	}
	if _, err := os.Stat(diskPath); !os.IsNotExist(err) {
		t.Errorf("SC-208：删除知识库文档后磁盘文件应被清理，err=%v", err)
	}
	v.decode(v.API(http.MethodGet, fmt.Sprintf("/api/rag/search?q=BlueGreen&projectId=%d", proj.ID), nil), &hits)
	if len(hits.Items) != 0 {
		t.Errorf("SC-208：删除后不应再被检索命中：%+v", hits)
	}

	// 5. 跨站防护（FR-226）：所有新增写接口不带 X-TGW-Session 一律 401
	unauthCases := []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/projects", map[string]any{"name": "x", "cwd": projDir}},
		{http.MethodPut, "/api/system/storage", map[string]any{"tmpDir": t.TempDir()}},
		{http.MethodPost, "/api/system/cache/clean", map[string]any{"all": true}},
		{http.MethodPost, "/api/rag/documents", map[string]any{"title": "t", "content": "c"}},
	}
	for _, tc := range unauthCases {
		b, _ := json.Marshal(tc.body)
		r := v.Raw(tc.method, tc.path, "", b, nil)
		if r.Status != http.StatusUnauthorized {
			t.Errorf("FR-226：%s %s 缺少会话令牌应返回 401，得到 %d", tc.method, tc.path, r.Status)
		}
	}
}

// TestV3AttachmentTaskOwnership 验证上传附件指定 taskId 时必须校验任务归属当前项目，
// 防止跨项目或无项目任务被错挂。
func TestV3AttachmentTaskOwnership(t *testing.T) {
	v := newV3Env(t)
	gid := v.addBasicGroup()
	ag := v.AddFakeAgent(gid, FakeAgentOptions{
		Name:   "own-agent",
		Script: script(map[string]any{"exit": 0}),
	})
	dirA := makeProjectDir(t, false, false, "001-a")
	dirB := makeProjectDir(t, false, false, "001-b")
	dirFree := makeProjectDir(t, false, false, "001-free")

	var projA, projB struct {
		ID int64 `json:"id"`
	}
	v.decode(v.API(http.MethodPost, "/api/projects", map[string]any{"name": "归属A", "cwd": dirA, "defaultAgentId": ag}), &projA)
	v.decode(v.API(http.MethodPost, "/api/projects", map[string]any{"name": "归属B", "cwd": dirB, "defaultAgentId": ag}), &projB)

	var taskA, taskB, taskFree struct {
		ID int64 `json:"id"`
	}
	v.decode(v.API(http.MethodPost, "/api/tasks", map[string]any{"projectId": projA.ID, "prompt": "A任务"}), &taskA)
	v.decode(v.API(http.MethodPost, "/api/tasks", map[string]any{"projectId": projB.ID, "prompt": "B任务"}), &taskB)
	v.decode(v.API(http.MethodPost, "/api/tasks", map[string]any{"cwd": dirFree, "agentId": ag, "noSpec": true, "prompt": "无项目任务"}), &taskFree)
	v.WaitState(taskA.ID, model.TaskDone)
	v.WaitState(taskB.ID, model.TaskDone)
	v.WaitState(taskFree.ID, model.TaskDone)

	// 传项目 B 的任务 → 应返回 422
	rCross := v.uploadMultipart(fmt.Sprintf("/api/projects/%d/attachments", projA.ID), "file", "cross.txt", []byte("x"),
		map[string]string{"taskId": fmt.Sprint(taskB.ID)})
	if rCross.Status != http.StatusUnprocessableEntity {
		t.Errorf("跨项目 taskId 应返回 422，得到 %d %s", rCross.Status, rCross.Body)
	}
	// 传无项目任务 → 应返回 422
	rFree := v.uploadMultipart(fmt.Sprintf("/api/projects/%d/attachments", projA.ID), "file", "free.txt", []byte("x"),
		map[string]string{"taskId": fmt.Sprint(taskFree.ID)})
	if rFree.Status != http.StatusUnprocessableEntity {
		t.Errorf("无项目 taskId 应返回 422，得到 %d %s", rFree.Status, rFree.Body)
	}
	// 传本项目任务 → 应成功 201
	rOK := v.uploadMultipart(fmt.Sprintf("/api/projects/%d/attachments", projA.ID), "file", "ok.txt", []byte("ok"),
		map[string]string{"taskId": fmt.Sprint(taskA.ID)})
	if rOK.Status != http.StatusCreated {
		t.Errorf("本项目 taskId 应返回 201，得到 %d %s", rOK.Status, rOK.Body)
	}
}

// TestV3DraftSpecOwnershipAndMissingAttachment 验证：
// 1) 新建草稿时 specSessionId 必须属于当前项目；
// 2) 草稿绑定的附件若已被清理消失，转正后的提示词不应引用失效的附件路径。
func TestV3DraftSpecOwnershipAndMissingAttachment(t *testing.T) {
	v := newV3Env(t)
	gid := v.addBasicGroup()
	ag := v.AddFakeAgent(gid, FakeAgentOptions{
		Name:   "draft-check-agent",
		Script: script(map[string]any{"exit": 0}),
	})
	dirA := makeProjectDir(t, false, false, "001-a")
	dirB := makeProjectDir(t, false, false, "001-b")

	var projA, projB struct {
		ID int64 `json:"id"`
	}
	v.decode(v.API(http.MethodPost, "/api/projects", map[string]any{"name": "草稿A", "cwd": dirA, "defaultAgentId": ag}), &projA)
	v.decode(v.API(http.MethodPost, "/api/projects", map[string]any{"name": "草稿B", "cwd": dirB, "defaultAgentId": ag}), &projB)

	// 给项目 B 导入一个规范会话
	var specB struct {
		ID int64 `json:"id"`
	}
	rImp := v.API(http.MethodPost, fmt.Sprintf("/api/projects/%d/specs", projB.ID), map[string]any{
		"mode":     "import",
		"title":    "B规范",
		"specPath": filepath.Join(dirB, "specs", "001-b", "spec.md"),
	})
	if rImp.Status != http.StatusCreated {
		t.Fatalf("导入 B 规范失败：%d %s", rImp.Status, rImp.Body)
	}
	v.decode(rImp, &specB)

	// 在项目 A 里用项目 B 的 specSessionId 建草稿 → 应返回 422
	rBad := v.API(http.MethodPost, fmt.Sprintf("/api/projects/%d/drafts", projA.ID), map[string]any{
		"title":         "跨项目草稿",
		"prompt":        "测试内容",
		"specSessionId": specB.ID,
		"noSpec":        true,
	})
	if rBad.Status != http.StatusUnprocessableEntity {
		t.Errorf("跨项目 specSessionId 应返回 422，得到 %d %s", rBad.Status, rBad.Body)
	}

	// 正常建草稿 + 上传附件 + 清理项目缓存删掉附件文件 → 转正任务提示词不应出现已删除附件
	var dr struct {
		ID int64 `json:"id"`
	}
	rDr := v.API(http.MethodPost, fmt.Sprintf("/api/projects/%d/drafts", projA.ID), map[string]any{
		"title":  "带附件草稿",
		"prompt": "实现某项功能",
		"noSpec": true,
	})
	if rDr.Status != http.StatusCreated {
		t.Fatalf("创建草稿失败：%d %s", rDr.Status, rDr.Body)
	}
	v.decode(rDr, &dr)

	rAtt := v.uploadMultipart(fmt.Sprintf("/api/projects/%d/attachments", projA.ID), "file", "gone.png", []byte("PNG"),
		map[string]string{"draftId": fmt.Sprint(dr.ID)})
	if rAtt.Status != http.StatusCreated {
		t.Fatalf("上传草稿附件失败：%d %s", rAtt.Status, rAtt.Body)
	}
	// 清空项目 A 的 .tmp，附件物理文件被删除
	if rCl := v.API(http.MethodPost, "/api/system/cache/clean", map[string]any{"projectId": projA.ID}); rCl.Status != http.StatusOK {
		t.Fatalf("清理缓存失败：%d %s", rCl.Status, rCl.Body)
	}
	// 转正调度
	rDisp := v.API(http.MethodPost, fmt.Sprintf("/api/projects/%d/drafts/dispatch", projA.ID), map[string]any{
		"draftIds": []int64{dr.ID},
	})
	if rDisp.Status != http.StatusAccepted {
		t.Fatalf("转正失败：%d %s", rDisp.Status, rDisp.Body)
	}
	var disp struct {
		Items []struct {
			ID int64 `json:"id"`
		} `json:"items"`
	}
	v.decode(rDisp, &disp)
	v.WaitState(disp.Items[0].ID, model.TaskDone)

	var pr struct {
		FullPrompt string `json:"fullPrompt"`
	}
	v.decode(v.API(http.MethodGet, fmt.Sprintf("/api/tasks/%d/prompt", disp.Items[0].ID), nil), &pr)
	if strings.Contains(pr.FullPrompt, "gone.png") {
		t.Errorf("已被清理的附件不应再注入任务提示词：%s", pr.FullPrompt)
	}
}

// TestV3RAGSameNameOverwrite 验证同作用域上传同名知识库文件时原地覆盖更新，
// 不会留下两条指向同一磁盘文件的重复记录，且删除全局同名文件不影响项目同名文件。
func TestV3RAGSameNameOverwrite(t *testing.T) {
	v := newV3Env(t)
	dir := makeProjectDir(t, false, false, "001-rag")
	var proj struct {
		ID   int64  `json:"id"`
		UUID string `json:"uuid"`
	}
	v.decode(v.API(http.MethodPost, "/api/projects", map[string]any{"name": "同名知识库", "cwd": dir}), &proj)

	// 第一次写入 deploy.md
	r1 := v.API(http.MethodPost, "/api/rag/documents", map[string]any{
		"projectId": proj.ID,
		"title":     "发布手册 v1",
		"fileName":  "deploy.md",
		"content":   "旧版本 OldDeployFlow",
	})
	if r1.Status != http.StatusCreated {
		t.Fatalf("首次写入失败：%d %s", r1.Status, r1.Body)
	}
	var d1 struct {
		ID int64 `json:"id"`
	}
	v.decode(r1, &d1)

	// 同项目再写同名 deploy.md → 应原地更新而非产生重复行
	r2 := v.API(http.MethodPost, "/api/rag/documents", map[string]any{
		"projectId": proj.ID,
		"title":     "发布手册 v2",
		"fileName":  "deploy.md",
		"content":   "新版本 NewDeployFlow",
	})
	if r2.Status != http.StatusCreated {
		t.Fatalf("同名覆盖失败：%d %s", r2.Status, r2.Body)
	}
	var d2 struct {
		ID      int64  `json:"id"`
		Content string `json:"content"`
	}
	v.decode(r2, &d2)
	if d2.ID != d1.ID {
		t.Errorf("同作用域同名文件应更新原记录：got id=%d want=%d", d2.ID, d1.ID)
	}

	var list struct {
		Items []struct {
			ID int64 `json:"id"`
		} `json:"items"`
	}
	v.decode(v.API(http.MethodGet, fmt.Sprintf("/api/rag/documents?projectId=%d", proj.ID), nil), &list)
	if len(list.Items) != 1 {
		t.Errorf("同作用域同名覆盖后应只有 1 条记录，得到 %d", len(list.Items))
	}
	// 旧关键字不应再命中，新关键字应命中
	var hits struct {
		Items []struct {
			Doc struct {
				ID int64 `json:"id"`
			} `json:"doc"`
		} `json:"items"`
	}
	v.decode(v.API(http.MethodGet, fmt.Sprintf("/api/rag/search?q=OldDeployFlow&projectId=%d", proj.ID), nil), &hits)
	if len(hits.Items) != 0 {
		t.Errorf("旧内容不应再被 FTS5 命中：%+v", hits)
	}
	v.decode(v.API(http.MethodGet, fmt.Sprintf("/api/rag/search?q=NewDeployFlow&projectId=%d", proj.ID), nil), &hits)
	if len(hits.Items) != 1 || hits.Items[0].Doc.ID != d1.ID {
		t.Errorf("新内容应被 FTS5 命中：%+v", hits)
	}
}

// TestV3PutStorageAtomicOnTgwFailure 验证同时修改 .tmp 与 .tgw 时，若 .tgw 目录无法创建，
// 不得把已经生效的 .tmp 目录半途改掉。
func TestV3PutStorageAtomicOnTgwFailure(t *testing.T) {
	v := newV3Env(t)
	origTmp := v.Layout.CurrentTmpDir()
	// 制造一个普通文件，把 targetTgw 放在它下面，触发 MkdirAll 失败
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	badTgw := filepath.Join(blocker, "nested-tgw")
	goodTmp := filepath.Join(t.TempDir(), "good-tmp")

	r := v.API(http.MethodPut, "/api/system/storage", map[string]any{
		"tmpDir": goodTmp,
		"tgwDir": badTgw,
	})
	if r.Status != http.StatusUnprocessableEntity {
		t.Fatalf("不可创建的 .tgw 路径应返回 422，得到 %d %s", r.Status, r.Body)
	}
	if v.Layout.CurrentTmpDir() != origTmp {
		t.Errorf(".tgw 创建失败时不应提前改动运行中的 TmpDir：got=%q want=%q", v.Layout.CurrentTmpDir(), origTmp)
	}
}
