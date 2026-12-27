package workbench

// T735/T736：冻结检查证据（kind:"check"）与项目资料证据（kind:"project"）的用例。
// 假检查程序是 workbench 测试程序自己的副本（TestHelperEvidenceCheckProgram），不依赖真实检查工具；
// 项目资料用真实存储（项目、知识库）与真实工作区记忆目录，核对脱敏、跨项目隔离、未验收过滤、降级与无副作用。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tgw/internal/acceptance"
	"tgw/internal/crypto"
	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workspace"
)

const (
	evidenceTGWKey   = "sk-tgw-0123456789abcdef0123456789abcdef01234567"
	evidenceOtherKey = "sk-live-syntheticcredential1234567890"
	evidenceBearer   = "Bearer syntheticbearertoken1234567890"
)

// TestHelperEvidenceCheckProgram 作为假检查程序运行：测试程序带
// -test.run=^TestHelperEvidenceCheckProgram$ -- <模式> 启动，按模式退出或改文件/打印凭据。
func TestHelperEvidenceCheckProgram(t *testing.T) {
	idx := -1
	for i, a := range os.Args {
		if a == "--" {
			idx = i
			break
		}
	}
	if idx < 0 || idx+1 >= len(os.Args) {
		t.Skip("只在作为假检查程序时运行")
	}
	os.Exit(evidenceCheckScript(os.Args[idx+1:]))
}

func evidenceCheckScript(args []string) int {
	switch args[0] {
	case "ok":
		return 0
	case "failed", "leakfail":
		fmt.Println(evidenceTGWKey, evidenceOtherKey, evidenceBearer)
		fmt.Fprintln(os.Stderr, evidenceOtherKey)
		return 9
	case "leak":
		fmt.Println(evidenceTGWKey, evidenceOtherKey, evidenceBearer)
		fmt.Fprintln(os.Stderr, evidenceTGWKey, evidenceOtherKey)
		return 0
	case "mutate":
		if err := os.WriteFile("input", []byte("changed-by-check"), 0o600); err != nil {
			return 17
		}
		return 0
	}
	return 19
}

func checkProgramArgs(mode string) []string {
	return []string{"-test.run=^TestHelperEvidenceCheckProgram$", "--", mode}
}

// evidenceHarness 装配侧车内部服务，返回带内部令牌的请求辅助函数。
type evidenceHarness struct {
	t     *testing.T
	h     http.Handler
	token string
}

func newEvidenceHarness(t *testing.T, svc Service) *evidenceHarness {
	t.Helper()
	m, _ := newProxyServer(t, true)
	caps, _ := sidecarCaps(t, m)
	token, _ := caps["internalToken"].(string)
	if token == "" {
		t.Fatal("假侧车没有报回内部令牌")
	}
	return &evidenceHarness{t: t, h: m.InternalHandler(svc), token: token}
}

func (e *evidenceHarness) call(body string) (int, []byte) {
	e.t.Helper()
	rw := internalCall(e.h, http.MethodPost, "/internal/workbench/evidence", body,
		map[string]string{internalTokenHeader: e.token}, "127.0.0.1:50000")
	if rw.Header().Get("Cache-Control") != "no-store" {
		e.t.Errorf("内部证据应答不应被缓存")
	}
	return rw.Code, rw.Body.Bytes()
}

func (e *evidenceHarness) callCode(body, code string) (int, []byte) {
	e.t.Helper()
	status, raw := e.call(body)
	var out struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &out)
	if out.Error.Code != code {
		e.t.Fatalf("应返回错误码 %s，实际 %d：%s", code, status, raw)
	}
	return status, raw
}

func TestEvidenceCheck(t *testing.T) {
	ctx := context.Background()
	cwd1, cwd2 := t.TempDir(), t.TempDir()
	for _, dir := range []string{cwd1, cwd2} {
		if err := os.WriteFile(filepath.Join(dir, "input"), []byte("v1"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	preset := func(id, mode string, protected ...string) model.CheckPreset {
		return model.CheckPreset{ID: id, Name: "检查 " + id, Program: exe, Args: checkProgramArgs(mode),
			ProtectedPaths: protected}
	}
	missingProgram := filepath.Join(t.TempDir(), "missing-check-program.exe")
	projects := map[int64]*model.Project{
		1: {ID: 1, UUID: "p-1", Name: "项目甲", Cwd: cwd1},
		2: {ID: 2, UUID: "p-2", Name: "项目乙", Cwd: cwd2},
	}
	configs := map[int64]model.AcceptanceConfig{
		1: {Presets: []model.CheckPreset{
			preset("ok", "ok", "input"),
			preset("fail", "failed", "input"),
			preset("leak", "leak", "input"),
			preset("mutate", "mutate"),
			preset("lockbad", "ok", "input"),
			{ID: "disabled", Name: "已停用", Program: exe, Disabled: true},
			{ID: "broken", Name: "程序缺失", Program: missingProgram},
		}},
		2: {Presets: []model.CheckPreset{preset("ok2", "ok", "input")}},
	}
	tasks := map[string]int64{"ow-1": 1, "ow-2": 2}
	taskProject := func(_ context.Context, taskID string) (int64, *Error) {
		if id, ok := tasks[taskID]; ok {
			return id, nil
		}
		return 0, coded(CodeNotFound, "任务不存在：%s", taskID)
	}
	findByCwd := func(_ context.Context, cwd string) (*model.Project, error) {
		for _, p := range projects {
			if sameWorkdir(cwd, p.Cwd) {
				return p, nil
			}
		}
		return nil, store.ErrNotFound
	}
	svc := Service{Check: &CheckService{
		Project: func(_ context.Context, id int64) (*model.Project, error) {
			if p, ok := projects[id]; ok {
				return p, nil
			}
			return nil, store.ErrNotFound
		},
		ProjectByCwd: findByCwd,
		AcceptanceConfig: func(_ context.Context, id int64) (model.AcceptanceConfig, error) {
			return configs[id], nil
		},
		TaskProject: taskProject,
	}}
	e := newEvidenceHarness(t, svc)
	digest1, err := acceptance.Fingerprint(ctx, cwd1)
	if err != nil {
		t.Fatal(err)
	}

	// 通过、未通过、异常分列：ok/leak 通过（leak 打印了合成凭据，证据里不得出现），fail 未通过，mutate 改交付文件记异常。
	body := fmt.Sprintf(`{"kind":"check","action":"act-1","projectId":1,"presetIds":["ok","fail","leak","mutate"],"expectedDigest":%q,"rerun":true}`, digest1)
	status, raw := e.call(body)
	if status != http.StatusOK {
		t.Fatalf("检查证据应 200，实际 %d：%s", status, raw)
	}
	for _, secret := range []string{evidenceTGWKey, evidenceOtherKey, "syntheticbearertoken", "changed-by-check"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("检查证据泄露了凭据或输出内容：%q", secret)
		}
	}
	if strings.Contains(string(raw), evidenceTGWKey[:20]) {
		t.Errorf("检查证据不应含 TGW Key 明文前缀")
	}
	var res CheckEvidenceResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("检查证据不是合法 JSON：%v（%s）", err, raw)
	}
	if res.Kind != "check" || res.Action != "act-1" || res.ProjectID != 1 || res.TaskID != "" ||
		res.Digest != digest1 || res.ExpectedDigest != digest1 || !res.Rerun || res.ModelCalls != 0 ||
		res.Passed != 2 || res.Failed != 1 || res.Errors != 1 || len(res.Checks) != 4 {
		t.Fatalf("检查证据汇总不对：%+v", res)
	}
	byID := map[string]CheckEvidenceItem{}
	for _, c := range res.Checks {
		byID[c.PresetID] = c
		if len(c.DefinitionDigest) != 64 || c.Lock == nil || len(c.Lock.ProgramDigest) != 64 ||
			c.Lock.Program != filepath.Clean(exe) || len(c.Lock.Protected) != len(boxProtected(c.PresetID)) {
			t.Errorf("预设 %s 的定义摘要或锁定事实不对：%+v", c.PresetID, c)
		}
	}
	if c := byID["ok"]; c.Status != "passed" || c.ExitCode == nil || *c.ExitCode != 0 || c.Summary == "" {
		t.Errorf("ok 应通过：%+v", c)
	}
	if c := byID["fail"]; c.Status != "failed" || c.ExitCode == nil || *c.ExitCode != 9 {
		t.Errorf("fail 应未通过且退出码 9：%+v", c)
	}
	if c := byID["leak"]; c.Status != "passed" {
		t.Errorf("leak（检查通过但打印凭据）应通过且不泄露输出：%+v", c)
	}
	if c := byID["mutate"]; c.Status != "error" || c.Summary == "" {
		t.Errorf("mutate 改交付文件应记检查异常：%+v", c)
	}

	// 重复同一请求：结果一致，原始目录没有被检查改动（无副作用）。
	if err := os.WriteFile(filepath.Join(cwd1, "input"), []byte("v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, _ := acceptance.Fingerprint(ctx, cwd1)
	status2, raw2 := e.call(body)
	var res2 CheckEvidenceResult
	if status2 != http.StatusOK || json.Unmarshal(raw2, &res2) != nil || res2.Digest != before ||
		res2.Passed != res.Passed || res2.Failed != res.Failed || res2.Errors != res.Errors {
		t.Fatalf("重复请求应得到一致结果：%d %s", status2, raw2)
	}
	after, _ := acceptance.Fingerprint(ctx, cwd1)
	if after != before {
		t.Fatal("检查证据执行不应改动原工作目录")
	}

	// 目录摘要漂移：409 digest_mismatch。
	if err := os.WriteFile(filepath.Join(cwd1, "input"), []byte("v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	status, raw = e.callCode(body, CodeDigestMismatch)
	if status != http.StatusConflict || !strings.Contains(string(raw), "digest_mismatch") {
		t.Fatalf("摘要漂移应 409 digest_mismatch，实际 %d：%s", status, raw)
	}
	digest2, _ := acceptance.Fingerprint(ctx, cwd1)
	// expectedDigest 格式不对：400 invalid_request。
	e.callCode(fmt.Sprintf(`{"kind":"check","action":"a","projectId":1,"presetIds":["ok"],"expectedDigest":"xyz"}`), CodeInvalidRequest)

	// 项目只给 cwd：按目录找到项目并运行；cwd 不属于给定项目：403 forbidden（不跨项目）。
	status, raw = e.call(fmt.Sprintf(`{"kind":"check","action":"a","cwd":%q,"presetIds":["ok"]}`, cwd1))
	if status != http.StatusOK || !strings.Contains(string(raw), fmt.Sprintf(`"digest":%q`, digest2)) {
		t.Fatalf("只给 cwd 应按目录找到项目：%d %s", status, raw)
	}
	status, _ = e.callCode(fmt.Sprintf(`{"kind":"check","action":"a","projectId":1,"cwd":%q,"presetIds":["ok"]}`, cwd2), CodeForbidden)
	if status != http.StatusForbidden {
		t.Fatalf("cwd 不属于项目应 403，实际 %d", status)
	}
	// 任务与项目归属：taskId 属于项目 2 但请求 projectId=1 → 403；只给 taskId=ow-2 用项目 2 的预设。
	e.callCode(`{"kind":"check","action":"a","projectId":1,"taskId":"ow-2","presetIds":["ok"]}`, CodeForbidden)
	status, raw = e.call(`{"kind":"check","action":"a","taskId":"ow-2","presetIds":["ok2"]}`)
	var resTask CheckEvidenceResult
	if status != http.StatusOK || json.Unmarshal(raw, &resTask) != nil || resTask.ProjectID != 2 || resTask.TaskID != "ow-2" {
		t.Fatalf("只给 taskId 应按任务归属用项目 2：%d %s", status, raw)
	}
	// 执行标识推任务号：ow-1/3 → 任务 ow-1 → 项目 1。
	status, raw = e.call(fmt.Sprintf(`{"kind":"check","action":"a","execution":"ow-1/3","cwd":%q,"presetIds":["ok"]}`, cwd1))
	var resExec CheckEvidenceResult
	if status != http.StatusOK || json.Unmarshal(raw, &resExec) != nil || resExec.ProjectID != 1 || resExec.TaskID != "ow-1" {
		t.Fatalf("按执行标识应找到任务与项目：%d %s", status, raw)
	}
	e.callCode(`{"kind":"check","action":"a","projectId":1,"taskId":"ow-1","execution":"ow-2/1"}`, CodeInvalidRequest)

	// 不存在与非法输入。
	e.callCode(`{"kind":"check","action":"a","projectId":99,"presetIds":["ok"]}`, CodeNotFound)
	e.callCode(`{"kind":"check","action":"a","taskId":"ow-404","presetIds":["ok"]}`, CodeNotFound)
	e.callCode(`{"kind":"check","action":"a","taskId":"42","projectId":1}`, CodeNotFound)
	e.callCode(`{"kind":"check","action":"a","taskId":"42"}`, CodeNotFound)
	e.callCode(`{"kind":"check","action":"a","execution":"123"}`, CodeNotFound)
	e.callCode(`{"kind":"check","action":"a"}`, CodeInvalidRequest)
	e.callCode(`{"kind":"check","action":"a","projectId":1,"presetIds":["nope"]}`, CodeNotFound)
	e.callCode(`{"kind":"check","action":"a","projectId":1,"presetIds":["disabled"]}`, CodeInvalidRequest)
	e.callCode(`{"kind":"check","action":"a","projectId":1,"presetIds":["ok","ok"]}`, CodeInvalidRequest)
	e.callCode(`{"kind":"check","action":"a","cwd":`+fmt.Sprintf("%q", filepath.Join(t.TempDir(), "nowhere"))+`}`, CodeNotFound)
	// 无法锁定（程序缺失）与预设不合法记为检查异常或无效请求。
	status, raw = e.call(`{"kind":"check","action":"a","projectId":1,"presetIds":["broken"],"cwd":` + fmt.Sprintf("%q", cwd1) + `}`)
	var resBroken CheckEvidenceResult
	if status != http.StatusOK || json.Unmarshal(raw, &resBroken) != nil || resBroken.Errors != 1 ||
		len(resBroken.Checks) != 1 || resBroken.Checks[0].Status != "error" || resBroken.Checks[0].Lock != nil ||
		!strings.Contains(resBroken.Checks[0].Summary, "无法锁定") {
		t.Fatalf("程序缺失应作为检查异常返回：%d %s", status, raw)
	}

	// 没装配任务归属查询：只给 taskId 时明确回答 not_wired。
	noTaskSvc := Service{Check: &CheckService{
		Project: func(_ context.Context, id int64) (*model.Project, error) { return projects[id], nil },
		AcceptanceConfig: func(_ context.Context, id int64) (model.AcceptanceConfig, error) {
			return configs[id], nil
		},
	}}
	ne := newEvidenceHarness(t, noTaskSvc)
	status, _ = ne.callCode(`{"kind":"check","action":"a","taskId":"ow-1"}`, CodeNotWired)
	if status != http.StatusNotImplemented {
		t.Fatalf("任务归属未装配应 501，实际 %d", status)
	}
}

func boxProtected(id string) []string {
	switch id {
	case "ok", "fail", "leak":
		return []string{"input"}
	}
	return nil
}

// TestEvidenceProject：项目资料证据 —— 只读项目记忆与项目知识库；未完成/未验收的任务归档与索引行被过滤；
// 只返回本项目知识库片段（不跨项目、不含全局库）；脱敏后不含合成凭据明文；来源与降级标记齐全；重复请求无副作用。
func TestEvidenceProject(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	master, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 26, 11, 0, 0, 0, time.UTC))
	st, err := store.Open(ctx, dir, clock, master)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	layout := &workspace.Layout{MemoryDir: filepath.Join(dir, "memory")}
	for _, d := range []string{filepath.Join(dir, "c1"), filepath.Join(dir, "c2")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	p1, err := st.CreateProject(ctx, store.ProjectInput{Name: "项目甲", Cwd: filepath.Join(dir, "c1")})
	if err != nil {
		t.Fatal(err)
	}
	p2, err := st.CreateProject(ctx, store.ProjectInput{Name: "项目乙", Cwd: filepath.Join(dir, "c2")})
	if err != nil {
		t.Fatal(err)
	}
	// 项目记忆：长期记忆 + 三个历史任务索引；任务 1 完成无验收记录（按已归档）、2 失败、3 完成但验收未通过（pending）。
	if err := workspace.WriteMemoryIndex(layout, p1.UUID,
		"# 项目记忆\n\n长期结论：保留这条，含凭据 "+evidenceOtherKey+"\n\n## 历史任务\n\n"+
			"- [任务 1](tasks/task-1.md) 已验收任务（done）\n"+
			"- [任务 2](tasks/task-2.md) 失败任务（failed）\n"+
			"- [任务 3](tasks/task-3.md) 未验收任务（done）\n"+
			"- [任务 4](tasks/task-4.md) 退货任务（done）\n"); err != nil {
		t.Fatal(err)
	}
	for _, in := range []workspace.ArchiveInput{
		{TaskID: 1, Title: "已验收任务", State: "done", UserPrompt: "写报告", OutputTail: "结论是可用；泄漏标记 " + evidenceBearer, FinishedAt: 1},
		{TaskID: 2, Title: "失败任务", State: "failed", UserPrompt: "做砸了", OutputTail: "失败结论", FinishedAt: 2},
		{TaskID: 3, Title: "未验收任务", State: "done", UserPrompt: "还没验收", OutputTail: "未确认结论", FinishedAt: 3},
		{TaskID: 4, Title: "退货任务", State: "done", UserPrompt: "被退回", OutputTail: "被退回结论", FinishedAt: 4},
	} {
		if err := workspace.ArchiveTask(layout, p1.UUID, in); err != nil {
			t.Fatal(err)
		}
	}
	// 知识库：本项目、别项目与全局各一篇；含合成凭据标记与同一检索词。
	addDoc := func(pid *int64, title, content string) int64 {
		d, err := st.AddRAGDocument(ctx, store.RAGInput{ProjectID: pid, Title: title, FileName: title + ".md", Content: content})
		if err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	doc1 := addDoc(&p1.ID, "项目规范", "验收流程 说明：资料片段含凭据 "+evidenceOtherKey+" 与 "+evidenceTGWKey+"。")
	addDoc(&p2.ID, "别项目规范", "验收流程 别项目的秘密")
	addDoc(nil, "全局规范", "验收流程 全局库内容")

	acceptanceState := map[int64]string{3: "pending", 4: "rejected"}
	taskProject := func(_ context.Context, taskID string) (int64, *Error) {
		switch taskID {
		case "ow-7":
			return p1.ID, nil
		}
		return 0, coded(CodeNotFound, "任务不存在：%s", taskID)
	}
	svc := Service{Project: &ProjectService{
		Project:       func(_ context.Context, id int64) (*model.Project, error) { return st.GetProject(ctx, id) },
		ProjectByUUID: st.ProjectByUUID,
		TaskProject:   taskProject,
		MemoryIndex:   func(_ context.Context, uuid string) (string, error) { return workspace.ReadMemoryIndex(layout, uuid) },
		TaskMemoryList: func(_ context.Context, uuid string) ([]string, error) {
			infos, err := workspace.ListTaskMemoryInfos(layout, uuid)
			if err != nil {
				return nil, err
			}
			names := make([]string, 0, len(infos))
			for _, info := range infos {
				names = append(names, info.Name)
			}
			return names, nil
		},
		TaskMemoryRead: func(_ context.Context, uuid, name string) (string, error) {
			return workspace.ReadTaskMemory(layout, uuid, name)
		},
		AcceptanceStatus: func(_ context.Context, taskID int64) (string, bool, error) {
			status, ok := acceptanceState[taskID]
			return status, ok, nil
		},
		SearchRAG: func(ctx context.Context, projectID int64, query string, limit int) ([]*model.RAGSearchHit, error) {
			return st.SearchRAG(ctx, store.RAGQuery{ProjectID: &projectID, Q: query, Limit: limit, ExcludeGlobal: true})
		},
	}}
	e := newEvidenceHarness(t, svc)

	// 1. 按 projectId 查项目资料。
	const body = `{"kind":"project","action":"p-1","projectId":` + `%d` + `,"query":"验收流程","limit":5}`
	reqBody := fmt.Sprintf(body, p1.ID)
	status, raw := e.call(reqBody)
	if status != http.StatusOK {
		t.Fatalf("项目资料应 200，实际 %d：%s", status, raw)
	}
	// 合成凭据明文不得出现（TGW Key 已被存储层掩码，其它 sk- 与 Bearer 由证据层掩码）。
	for _, secret := range []string{evidenceTGWKey, evidenceOtherKey, "syntheticbearertoken"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("项目资料泄露了凭据明文：%q", secret)
		}
	}
	var res ProjectEvidenceResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("项目资料不是合法 JSON：%v（%s）", err, raw)
	}
	if res.Kind != "project" || res.Action != "p-1" || res.ProjectID != p1.ID || res.Query != "验收流程" ||
		len(res.Degraded) != 0 || len(res.Snippets) != 1 || len(res.Memory.Tasks) != 1 {
		t.Fatalf("项目资料汇总不对：%+v", res)
	}
	// 记忆：长期记忆保留但已脱敏；只留任务 1 的索引行与归档；任务 2/3/4 的内容与索引不出现。
	if !strings.Contains(res.Memory.Index, "长期结论：保留这条") || !strings.Contains(res.Memory.Index, "tasks/task-1.md") ||
		strings.Contains(res.Memory.Index, "task-2.md") || strings.Contains(res.Memory.Index, "task-3.md") ||
		strings.Contains(res.Memory.Index, "task-4.md") {
		t.Errorf("记忆索引过滤不对：%q", res.Memory.Index)
	}
	task := res.Memory.Tasks[0]
	if task.TaskID != 1 || task.Name != "task-1.md" || task.State != "done" || task.Source != "memory-archive" ||
		!task.Verified || !strings.Contains(task.Content, "结论是可用") {
		t.Errorf("归档任务不对：%+v", task)
	}
	if strings.Contains(task.Content, "失败结论") || strings.Contains(task.Content, "未确认结论") || strings.Contains(string(raw), "失败结论") {
		t.Error("未完成或未验收的任务结论不应出现")
	}
	if !strings.Contains(res.Memory.Summary, "长期结论：保留这条") || !strings.Contains(res.Memory.Summary, "已归档并通过验收的任务") {
		t.Errorf("精简摘要不对：%q", res.Memory.Summary)
	}
	// 知识库：只返回本项目文档，别项目与全局库都不出现；来源与 verified 标记正确。
	snip := res.Snippets[0]
	if snip.Source != "rag" || snip.DocID != doc1 || snip.Title != "项目规范" || snip.Verified ||
		!strings.Contains(snip.Snippet, "验收流程") || strings.Contains(snip.Snippet, "别项目的秘密") ||
		strings.Contains(string(raw), "别项目的秘密") || strings.Contains(string(raw), "全局库内容") {
		t.Errorf("知识库片段不对：%+v（%s）", snip, raw)
	}

	// 2. 按任务执行标识解析项目（ow-7/2 → ow-7 → 项目甲）。
	status, raw = e.call(`{"kind":"project","action":"p-2","execution":"ow-7/2","query":"验收流程"}`)
	var resExec ProjectEvidenceResult
	if status != http.StatusOK || json.Unmarshal(raw, &resExec) != nil || resExec.ProjectID != p1.ID || resExec.TaskID != "ow-7" ||
		len(resExec.Snippets) != 1 || len(resExec.Memory.Tasks) != 1 {
		t.Fatalf("按执行标识应解析到项目甲：%d %s", status, raw)
	}
	// 旧 project 字段（UUID）也能定位。
	status, raw = e.call(fmt.Sprintf(`{"kind":"project","action":"p-3","project":%q}`, p1.UUID))
	if status != http.StatusOK || !strings.Contains(string(raw), fmt.Sprintf(`"projectId":%d`, p1.ID)) {
		t.Fatalf("旧 project 字段（UUID）应定位项目：%d %s", status, raw)
	}

	// 3. 跨项目：任务属于甲却指定乙 → 403；未知项目 / 旧任务号 → 404；缺项目信息或参数越界 → 400。
	e.callCode(fmt.Sprintf(`{"kind":"project","action":"x","projectId":%d,"taskId":"ow-7"}`, p2.ID), CodeForbidden)
	e.callCode(`{"kind":"project","action":"x","projectId":99999}`, CodeNotFound)
	e.callCode(`{"kind":"project","action":"x","taskId":"ow-404"}`, CodeNotFound)
	e.callCode(`{"kind":"project","action":"x","taskId":"42"}`, CodeNotFound)
	e.callCode(`{"kind":"project","action":"x","execution":"123"}`, CodeNotFound)
	e.callCode(`{"kind":"project","action":"x","execution":"ow-7/2","taskId":"ow-8"}`, CodeInvalidRequest)
	e.callCode(`{"kind":"project","action":"x"}`, CodeInvalidRequest)
	e.callCode(fmt.Sprintf(`{"kind":"project","action":"x","projectId":%d,"limit":99}`, p1.ID), CodeInvalidRequest)
	e.callCode(fmt.Sprintf(`{"kind":"project","action":"x","projectId":%d,"limit":-1}`, p1.ID), CodeInvalidRequest)
	e.callCode(fmt.Sprintf(`{"kind":"project","action":"x","projectId":%d,"query":%q}`, p1.ID, strings.Repeat("a", maxProjectQueryRunes+1)), CodeInvalidRequest)

	// 4. 重复同一请求：结果一致，没有新增知识库文档、没有改动项目记忆文件。
	docsBefore, err := st.ListRAGDocuments(ctx, &p1.ID)
	if err != nil {
		t.Fatal(err)
	}
	status2, raw2 := e.call(reqBody)
	var resAgain ProjectEvidenceResult
	if status2 != http.StatusOK || json.Unmarshal(raw2, &resAgain) != nil || resAgain.ProjectID != res.ProjectID ||
		len(resAgain.Memory.Tasks) != 1 || len(resAgain.Snippets) != 1 || resAgain.Snippets[0].DocID != doc1 {
		t.Fatalf("重复请求应得到一致结果：%d %s", status2, raw2)
	}
	docsAfter, err := st.ListRAGDocuments(ctx, &p1.ID)
	if err != nil || len(docsAfter) != len(docsBefore) {
		t.Fatalf("凭证请求不应新增知识库文档：%d → %d（%v）", len(docsBefore), len(docsAfter), err)
	}
	indexAgain, _ := workspace.ReadMemoryIndex(layout, p1.UUID)
	if !strings.Contains(indexAgain, "task-2.md") || !strings.Contains(indexAgain, "task-3.md") {
		t.Fatal("过滤只作用于返回结果，不应改写项目 MEMORY.md")
	}

	// 5. 降级：记忆或知识库未装配/查询失败时明确标记，不伪装成空成功或失败。
	degraded := Service{Project: &ProjectService{
		Project:     func(_ context.Context, id int64) (*model.Project, error) { return st.GetProject(ctx, id) },
		TaskProject: taskProject,
		SearchRAG: func(context.Context, int64, string, int) ([]*model.RAGSearchHit, error) {
			return nil, fmt.Errorf("知识库不可用")
		},
	}}
	de := newEvidenceHarness(t, degraded)
	status, raw = de.call(fmt.Sprintf(`{"kind":"project","action":"d","projectId":%d,"query":"验收流程"}`, p1.ID))
	var resDegraded ProjectEvidenceResult
	if status != http.StatusOK || json.Unmarshal(raw, &resDegraded) != nil || len(resDegraded.Degraded) != 2 ||
		!strings.Contains(string(raw), "memory_unavailable") || !strings.Contains(string(raw), "rag_unavailable") ||
		len(resDegraded.Snippets) != 0 || len(resDegraded.Memory.Tasks) != 0 {
		t.Fatalf("来源不可用应带降级标记：%d %s", status, raw)
	}
	// 没有任务归属查询时，只给执行标识明确回答 not_wired。
	noTask := Service{Project: &ProjectService{
		Project: func(_ context.Context, id int64) (*model.Project, error) { return st.GetProject(ctx, id) },
	}}
	ne := newEvidenceHarness(t, noTask)
	status, _ = ne.callCode(`{"kind":"project","action":"x","execution":"ow-7/2"}`, CodeNotWired)
	if status != http.StatusNotImplemented {
		t.Fatalf("任务归属未装配应 501，实际 %d", status)
	}
}
