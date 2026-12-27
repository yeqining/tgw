package scheduler

// T511 受管任务资料工具在 TGW 一侧的行为（contracts/t511.md 第 3、4 节）：四种工具组合、授权内自动允许与
// 硬拒绝、附件读取与回执、检索降级与消解、重放不重复扣费、收紧与撤销竞态、缺能力时停止。
// 宿主是假的（managed_fakehost_test.go）；附件读取与参数校验是真的（workertools），文件落在测试的工作区里。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/taskexec"
	"tgw/internal/workerproto"
	"tgw/internal/workertools"
	"tgw/internal/workspace"
)

const (
	ctxMarkA      = "甲的资料 MARK-JIA"
	ctxMarkB      = "未选中的资料 MARK-WEI-XUAN"
	docMarkJia    = "本项目报告须列出输入版本 MARK-DOC-JIA"
	docMarkGlobal = "通用报告须列出来源 MARK-DOC-GLOBAL"
)

var contextCaps = []string{"application_callbacks", "context_tools"}

// fakeRetriever 是注入调度器的假检索接口：记录请求，按 answer 回结果；gate 非 nil 时停到它关闭或请求被取消。
type fakeRetriever struct {
	mu     sync.Mutex
	calls  []model.ContextSearchRequest
	answer func(req model.ContextSearchRequest) model.ContextSearchResult
	gate   chan struct{}
}

func (r *fakeRetriever) ContextSearch(ctx context.Context, req model.ContextSearchRequest) (model.ContextSearchResult, error) {
	r.mu.Lock()
	r.calls = append(r.calls, req)
	answer, gate := r.answer, r.gate
	r.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return model.ContextSearchResult{Mode: "keyword", Failure: workertools.CodeInterrupted}, nil
		}
	}
	if answer == nil {
		return model.ContextSearchResult{Mode: "keyword", Degraded: true, Reason: "unconfigured", Results: []model.ContextSearchHit{}}, nil
	}
	return answer(req), nil
}

func (r *fakeRetriever) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func (r *fakeRetriever) set(answer func(model.ContextSearchRequest) model.ContextSearchResult, gate chan struct{}) {
	r.mu.Lock()
	r.answer, r.gate = answer, gate
	r.mu.Unlock()
}

func (r *fakeRetriever) request(i int) model.ContextSearchRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	if i >= len(r.calls) {
		return model.ContextSearchRequest{}
	}
	return r.calls[i]
}

// contextFixture 是带工作区布局与假检索的受管夹具；caps 决定发行清单声明的能力。
type contextFixture struct {
	*managedFixture
	layout *workspace.Layout
	proj   *model.Project
	retr   *fakeRetriever
}

func newContextFixture(t *testing.T, caps []string) *contextFixture {
	t.Helper()
	layout := newTestLayout(t)
	retr := &fakeRetriever{}
	f := newManagedConfig(t, nil, true, func(f *managedFixture, o *Options) {
		f.writeManifest(t, map[string]any{"capabilities": caps})
		o.Layout = layout
		o.ContextRetriever = retr
	})
	proj, err := f.st.CreateProject(context.Background(), store.ProjectInput{Name: "甲", Cwd: f.workdir()})
	if err != nil {
		t.Fatal(err)
	}
	return &contextFixture{managedFixture: f, layout: layout, proj: proj, retr: retr}
}

// readyContext 让假宿主按带资料能力的发行清单回 ready 帧。
func readyContext(t *testing.T, h *fakeHost) {
	t.Helper()
	h.say(t, workerproto.TypeReady, &workerproto.ReadyBody{
		Protocol: 1, EngineVersion: "0.1.0-test", BridgeVersion: "0.4.0-test", Capabilities: contextCaps,
	})
}

// addAttachment 往项目里上传一个文本附件并登记（不挂到任务或草稿）。
func (c *contextFixture) addAttachment(t *testing.T, name, content string) *model.TaskAttachment {
	t.Helper()
	rel, size, err := workspace.SaveAttachment(c.layout, c.proj.UUID, name, strings.NewReader(content))
	if err != nil {
		t.Fatalf("写附件失败：%v", err)
	}
	att, err := c.st.AddAttachment(context.Background(), store.AttachmentInput{
		ProjectID: &c.proj.ID, FileName: name, RelPath: rel, MimeType: "text/plain", SizeBytes: size,
	})
	if err != nil {
		t.Fatal(err)
	}
	return att
}

// useHost 换掉之后启动的假宿主脚本（包装成守约：收到 cancel 回终帧退出）。
func (c *contextFixture) useHost(script hostScript) {
	c.useScript(func(spec taskexec.PipeSpec) (*fakeHost, hostScript) {
		return newFakeHost(spec), obedient(script)
	})
}

func (c *contextFixture) useScript(next func(spec taskexec.PipeSpec) (*fakeHost, hostScript)) {
	c.mu.Lock()
	c.start = next
	c.mu.Unlock()
}

// submit 走「校验 → 回送摘要 → 递交」：与看板相同的步骤，不绕过资料授权的解析。
func (c *contextFixture) submit(t *testing.T, prompt string, atts []int64, knowledge bool) *model.Task {
	t.Helper()
	ctx := context.Background()
	prepared, err := c.sched.PrepareSubmit(ctx, store.TaskInput{
		Cwd: c.proj.Cwd, ProjectID: &c.proj.ID, AgentID: &c.agentID, UserPrompt: prompt, NoSpec: true,
		AttachmentIDs: atts, Execution: &model.ExecutionPolicy{AllowKnowledge: knowledge},
	})
	if err != nil {
		t.Fatalf("提交校验 %q 失败：%v", prompt, err)
	}
	_, digest := prepared.Execution.CanonicalJSON()
	prepared.PolicyDigest = model.ContextSubmitDigest(digest, prepared.ContextDigest)
	task, err := c.sched.Submit(ctx, prepared)
	if err != nil {
		t.Fatalf("提交 %q 失败：%v", prompt, err)
	}
	c.idsMu.Lock()
	c.ids[prompt] = task.ID
	c.idsMu.Unlock()
	return task
}

func ctxCall(n int, tool string, args map[string]any) toolCall {
	return toolCall{sdkID: fmt.Sprintf("sdk-%d", n), turn: "turn-1", call: fmt.Sprintf("call-%d", n),
		req: fmt.Sprintf("req-%d", n), tool: tool, args: args}
}

func inputTextOf(t *testing.T, h *fakeHost) string {
	t.Helper()
	for _, f := range h.sent() {
		if f.Type == workerproto.TypeInput {
			var b workerproto.InputBody
			if err := workerproto.DecodeBody(f, &b); err != nil {
				t.Fatalf("input 帧不合法：%v", err)
			}
			return b.Text
		}
	}
	t.Fatal("宿主还没有收到 input 帧")
	return ""
}

func sameStrings(a, b []string) bool {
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

func contextHit(scope string, docID int64, title, content, snippet string, sources ...string) model.ContextSearchHit {
	sum := sha256.Sum256([]byte(content))
	return model.ContextSearchHit{Scope: scope, DocID: docID, Title: title, Version: hex.EncodeToString(sum[:]), Snippet: snippet, Sources: sources}
}

// submitCodeIs 报告提交校验的拒绝是不是指定的 HTTP 状态码与错误码。
func submitCodeIs(err error, status int, code string) bool {
	var se *SubmitError
	if !errors.As(err, &se) {
		return false
	}
	got := se.Status
	if got == 0 {
		got = 422
	}
	return got == status && se.Code == code
}

func appendAlias(base []string, extra ...string) []string {
	out := append([]string{}, base...)
	return append(out, extra...)
}

// TestManagedContextToolSetsFollowAuthorization：start.tools 是六个 project 别名加上按授权追加的资料别名
// （先附件、后检索）；指令里只有编号、脱敏显示名、大小、版本与检索范围，没有正文、没有绝对路径。
func TestManagedContextToolSetsFollowAuthorization(t *testing.T) {
	c := newContextFixture(t, contextCaps)
	a := c.addAttachment(t, "同名.txt", ctxMarkA)
	b := c.addAttachment(t, "同名.txt", ctxMarkB)
	a2 := c.addAttachment(t, "同名.txt", "甲的第二份 MARK-JIA-2")
	attPath := func(att *model.TaskAttachment) string {
		abs, err := workspace.AttachmentAbsPath(c.layout, att.RelPath)
		if err != nil {
			t.Fatal(err)
		}
		return abs
	}
	cases := []struct {
		name      string
		atts      []int64
		knowledge bool
		want      []string
	}{
		{"无资料", []int64{}, false, workertools.Aliases},
		{"仅附件", []int64{a.ID}, false, appendAlias(workertools.Aliases, workertools.ToolContextAttachment)},
		{"仅检索", []int64{}, true, appendAlias(workertools.Aliases, workertools.ToolContextSearch)},
		{"两者兼有", []int64{a2.ID}, true, appendAlias(workertools.Aliases, workertools.ContextAliases...)},
	}
	for i, tc := range cases {
		c.useHost(toolHostReady(t, &toolTrace{}, fmt.Sprintf("sess-%d", i), nil, readyContext))
		task := c.submit(t, tc.name, tc.atts, tc.knowledge)
		waitTaskState(t, c.testSched, task.ID, model.TaskDone)
		h := c.host(i)
		if start := startOf(t, h); !sameStrings(start.Tools, tc.want) {
			t.Errorf("%s：start.tools 应为 %v，实际 %v", tc.name, tc.want, start.Tools)
		}
		text := inputTextOf(t, h)
		if strings.Contains(text, ctxMarkA) || strings.Contains(text, ctxMarkB) || strings.Contains(text, "MARK-JIA-2") ||
			strings.Contains(text, attPath(a)) || strings.Contains(text, attPath(b)) || strings.Contains(text, attPath(a2)) {
			t.Errorf("%s：指令里不应有正文或附件路径：%q", tc.name, text)
		}
		wantID := int64(0)
		if len(tc.atts) > 0 {
			wantID = tc.atts[0]
		}
		hasA := strings.Contains(text, fmt.Sprintf("编号 %d：同名.txt", a.ID))
		hasB := strings.Contains(text, fmt.Sprintf("编号 %d", b.ID))
		hasA2 := strings.Contains(text, fmt.Sprintf("编号 %d：同名.txt", a2.ID))
		hasK := strings.Contains(text, "知识库检索范围：本项目与全局")
		if hasA != (wantID == a.ID) || hasA2 != (wantID == a2.ID) || hasB || hasK != tc.knowledge {
			t.Errorf("%s：指令的资料清单不符（甲 %v 甲2 %v 知识库 %v）：%q", tc.name, hasA, hasA2, hasK, text)
		}
		// 任务对附件的占用：选了的挂到任务上，没选的留在项目里。
		got, err := c.st.GetAttachment(context.Background(), b.ID)
		if err != nil || got.TaskID != nil || got.DraftID != nil {
			t.Errorf("%s：未选中的附件不应被占用：%+v %v", tc.name, got, err)
		}
		snap, err := c.sched.ExecutionSnapshot(context.Background(), task.ID)
		if err != nil || snap == nil || snap.Context == nil {
			t.Fatalf("%s：读快照失败：%v", tc.name, err)
		}
		if len(snap.Context.Attachments) != len(tc.atts) || snap.Context.Knowledge.Enabled != tc.knowledge {
			t.Errorf("%s：快照的资料范围不符：%+v", tc.name, snap.Context)
		}
	}
}

// TestManagedContextAttachmentReadAndDeny：授权内的附件读取自动允许并回片段；未选中的附件与伪造参数硬拒绝，
// 不执行、不扣预算；回执记来源与版本，事件里没有正文；文件被替换后可用性报 changed 且不改写原版本。
func TestManagedContextAttachmentReadAndDeny(t *testing.T) {
	c := newContextFixture(t, contextCaps)
	const content = "第一段内容\n第二段内容\n"
	a := c.addAttachment(t, "资料.txt", content)
	other := c.addAttachment(t, "资料.txt", ctxMarkB)
	calls := []toolCall{
		ctxCall(1, workertools.ToolContextAttachment, map[string]any{"id": a.ID}),
		ctxCall(2, workertools.ToolContextAttachment, map[string]any{"id": other.ID}),
		ctxCall(3, workertools.ToolContextAttachment, map[string]any{"id": a.ID, "projectId": 999}),
		ctxCall(4, workertools.ToolContextAttachment, map[string]any{"id": a.ID, "path": "../secret.txt"}),
	}
	tr := &toolTrace{}
	c.useHost(toolHostReady(t, tr, "sess-att", calls, readyContext))
	task := c.submit(t, "读附件", []int64{a.ID}, false)
	waitDone(t, c.managedFixture, "读附件")

	if n, m := tr.counts(); n != 4 || m != 1 {
		t.Fatalf("应收到 4 条决定与 1 条结果，实际 %d 条决定、%d 条结果", n, m)
	}
	if d := tr.decision(0); d.Action != workerproto.ActionApproveOnce || d.AuthorizationID == "" {
		t.Errorf("授权内的读取应 approve_once：%+v", d)
	}
	for i := 1; i < 4; i++ {
		if d := tr.decision(i); d.Action != workerproto.ActionDeny || d.AuthorizationID != "" {
			t.Errorf("第 %d 条调用应硬拒绝：%+v", i+1, d)
		}
	}
	r := tr.result(0)
	data := r.Result.Data
	sum := sha256.Sum256([]byte(content))
	version := hex.EncodeToString(sum[:])
	if !r.Result.OK || r.Result.Code != workertools.CodeOK || data["content"] != content ||
		data["name"] != "资料.txt" || r.Result.Version != version || data["version"] != version || data["id"] != float64(a.ID) {
		t.Errorf("附件读取结果不符：%+v", r)
	}
	if b := bindingAt(t, c.managedFixture, task.ID); b.UsedTool != 1 {
		t.Errorf("硬拒绝不扣预算，工具预算应扣 1：%+v", b)
	}
	acts := toolActions(t, c.managedFixture, task.ID)
	if len(acts) != 4 {
		t.Fatalf("应有 4 条动作：%+v", acts)
	}
	confirmed, denied := 0, 0
	for _, act := range acts {
		switch act.Status {
		case model.ActionConfirmed:
			confirmed++
			rec := model.ParseContextReceiptStored(act.ContextReceipt)
			if rec == nil || len(rec.Sources) != 1 || rec.Sources[0].ID != a.ID || rec.Sources[0].Bytes != len(content) ||
				rec.PolicyDigest == "" || rec.Version != version || rec.Request == nil || rec.Request.AttachmentID != a.ID {
				t.Errorf("附件回执不符：%+v", rec)
			}
		case model.ActionDenied:
			denied++
			if act.ContextReceipt != "" {
				t.Errorf("硬拒绝不应带资料来源：%q", act.ContextReceipt)
			}
		}
	}
	if confirmed != 1 || denied != 3 {
		t.Errorf("应为 1 条确认、3 条拒绝：%d %d", confirmed, denied)
	}
	for _, e := range workerEventsOf(t, c.managedFixture, task.ID) {
		if strings.Contains(e.Summary+e.Refs, ctxMarkB) || strings.Contains(e.Summary+e.Refs, "第一段内容") || strings.Contains(e.Summary+e.Refs, c.layout.CurrentTmpDir()) {
			t.Errorf("事件里不应有正文或绝对路径：%s %s", e.Summary, e.Refs)
		}
	}
	ctx := context.Background()
	snap, err := c.sched.ExecutionSnapshot(ctx, task.ID)
	if err != nil || snap == nil {
		t.Fatalf("读快照失败：%v", err)
	}
	if len(snap.Context.Attachments) != 1 || snap.Context.Attachments[0].ID != a.ID || snap.Context.Attachments[0].Name != "资料.txt" ||
		snap.Context.Attachments[0].Version != version {
		t.Errorf("快照的资料范围不符：%+v", snap.Context)
	}
	if len(snap.ContextReceipts) != 4 || snap.ContextReceipts[0].Status != model.ActionConfirmed ||
		len(snap.ContextReceipts[0].Sources) != 1 || snap.ContextReceipts[0].Sources[0].Availability != model.SourceAvailable {
		t.Errorf("跨轮回执不符：%+v", snap.ContextReceipts)
	}
	for _, cr := range snap.ContextReceipts[1:] {
		if cr.Status != model.ActionDenied || len(cr.Sources) != 0 {
			t.Errorf("硬拒绝的回执不应带来源：%+v", cr)
		}
	}
	// 文件被替换之后：回执仍指向原来的版本，当前可用性按 changed 报告。
	if err := overwriteAttachment(t, c.layout, c.st, a.ID, "被外部改掉\n"); err != nil {
		t.Fatal(err)
	}
	snap, err = c.sched.ExecutionSnapshot(ctx, task.ID)
	if err != nil || snap == nil {
		t.Fatalf("再读快照失败：%v", err)
	}
	if cr := snap.ContextReceipts[0]; len(cr.Sources) != 1 || cr.Sources[0].Version != version || cr.Sources[0].Availability != model.SourceChanged {
		t.Errorf("来源变化后应报 changed 且保留原版本：%+v", cr)
	}
}

// TestManagedContextSearchRecordsSourcesAndSemanticFailure：检索成功时回来源标识（回执里没有片段）；
// 检索彻底失败是声明的失败，引擎报告完成也不能算成功，停在待核对；同参数后续成功可消解旧失败。
func TestManagedContextSearchRecordsSourcesAndSemanticFailure(t *testing.T) {
	c := newContextFixture(t, contextCaps)
	ctx := context.Background()
	docProject, err := c.st.AddRAGDocument(ctx, store.RAGInput{ProjectID: &c.proj.ID, Title: "交付要求", FileName: "a.md", RelPath: "a.md", Content: "甲文档 " + docMarkJia})
	if err != nil {
		t.Fatal(err)
	}
	docGlobal, err := c.st.AddRAGDocument(ctx, store.RAGInput{Title: "交付要求", FileName: "g.md", RelPath: "g.md", Content: "全局文档 " + docMarkGlobal})
	if err != nil {
		t.Fatal(err)
	}
	hitProject := contextHit("project", docProject.ID, "交付要求", "甲文档 "+docMarkJia, "本项目报告须列出输入版本。", "keyword")
	hitGlobal := contextHit("global", docGlobal.ID, "交付要求", "全局文档 "+docMarkGlobal, "通用报告须列出来源。", "keyword", "semantic")
	c.retr.set(func(req model.ContextSearchRequest) model.ContextSearchResult {
		return model.ContextSearchResult{Mode: "hybrid+rerank", Reranked: true, Results: []model.ContextSearchHit{hitProject, hitGlobal}}
	}, nil)
	tr := &toolTrace{}
	calls := []toolCall{ctxCall(1, workertools.ToolContextSearch, map[string]any{"query": "  交付要求  "})}
	c.useHost(toolHostReady(t, tr, "sess-search", calls, readyContext))
	task := c.submit(t, "检索", []int64{}, true)
	waitDone(t, c.managedFixture, "检索")

	if n, m := tr.counts(); n != 1 || m != 1 {
		t.Fatalf("应收到 1 条决定与 1 条结果，实际 %d 条决定、%d 条结果", n, m)
	}
	r := tr.result(0)
	data := r.Result.Data
	results, _ := data["results"].([]any)
	firstHit, _ := results[0].(map[string]any)
	secondHit, _ := results[1].(map[string]any)
	if !r.Result.OK || data["mode"] != "hybrid+rerank" || data["reranked"] != true || data["degraded"] != false ||
		len(results) != 2 || firstHit["scope"] != "project" || secondHit["scope"] != "global" {
		t.Errorf("检索结果不符：%+v", r.Result)
	}
	if got := c.retr.request(0); got.ProjectID != c.proj.ID || got.Query != "交付要求" || got.Limit != workertools.DefaultSearchLimit || !sameStrings(got.Scopes, model.ContextScopes) {
		t.Errorf("检索请求应由服务端绑定项目与范围并取缺省条数：%+v", got)
	}
	acts := toolActions(t, c.managedFixture, task.ID, model.ActionConfirmed)
	if len(acts) != 1 {
		t.Fatalf("应有 1 条确认动作：%+v", acts)
	}
	rec := model.ParseContextReceiptStored(acts[0].ContextReceipt)
	if rec == nil || rec.Mode != "hybrid+rerank" || !rec.Reranked || rec.Degraded || rec.Reason != "" || len(rec.Sources) != 2 ||
		rec.Sources[0].Scope != "project" || rec.Sources[0].DocID != docProject.ID || rec.Sources[0].Version != hitProject.Version ||
		rec.Sources[1].Scope != "global" || rec.Sources[1].DocID != docGlobal.ID || rec.Sources[1].Version != hitGlobal.Version {
		t.Errorf("检索回执不符：%+v", rec)
	}
	if b := bindingAt(t, c.managedFixture, task.ID); b.UsedTool != 1 {
		t.Errorf("检索应扣一份工具预算：%+v", b)
	}
	snap, err := c.sched.ExecutionSnapshot(context.Background(), task.ID)
	if err != nil || snap == nil || len(snap.ContextReceipts) != 1 {
		t.Fatalf("读快照失败：%v %+v", err, snap)
	}
	if cr := snap.ContextReceipts[0]; cr.Mode != "hybrid+rerank" || !cr.Reranked || len(cr.Sources) != 2 ||
		cr.Sources[0].Availability != model.SourceAvailable || cr.Sources[1].Availability != model.SourceAvailable {
		t.Errorf("跨轮回执或可用性不符：%+v", cr)
	}
	// 源文档删除后：旧回执指向的版本不变，可用性按 missing 报告；另一个范围仍可用。
	if err := c.st.DeleteRAGDocument(ctx, docProject.ID); err != nil {
		t.Fatal(err)
	}
	snap, err = c.sched.ExecutionSnapshot(ctx, task.ID)
	if err != nil || snap == nil || len(snap.ContextReceipts) != 1 {
		t.Fatalf("再读快照失败：%v", err)
	}
	if cr := snap.ContextReceipts[0]; cr.Sources[0].Availability != model.SourceMissing || cr.Sources[0].Version != hitProject.Version ||
		cr.Sources[1].Availability != model.SourceAvailable {
		t.Errorf("删除后可用性应报 missing 且保留原版本：%+v", cr.Sources)
	}

	// 检索彻底失败：声明的失败；引擎随后报告完成也不能成功，停在待核对。
	c.retr.set(func(model.ContextSearchRequest) model.ContextSearchResult {
		return model.ContextSearchResult{Mode: "keyword", Failure: workertools.CodeIO}
	}, nil)
	c.useHost(toolHostReady(t, &toolTrace{}, "sess-fail", calls, readyContext))
	failed := c.submit(t, "检索失败", []int64{}, true)
	waitTaskState(t, c.testSched, failed.ID, model.TaskPaused)
	snap, err = c.sched.ExecutionSnapshot(context.Background(), failed.ID)
	if err != nil || snap == nil || snap.WaitReason != model.WaitReconcile || len(snap.Pending) != 1 {
		t.Fatalf("未消解的检索失败应停在待核对：%v %+v", err, snap)
	}
	failedActs := toolActions(t, c.managedFixture, failed.ID, model.ActionFailed)
	if len(failedActs) != 1 || failedActs[0].ResultCode != workertools.CodeIO {
		t.Errorf("应有一条 io 失败的动作：%+v", failedActs)
	}
	p := snap.Pending[0]
	if _, err := c.sched.DecideExecution(context.Background(), failed.ID, p.InteractionID, model.ExecutionDecision{
		Action: model.DecisionReconcile, Round: snap.Round, Version: snap.Version, RequestID: "replan-1",
		ExpectedDigest: p.ExpectedDigest, Resolution: model.ResolutionReplan, RemainingGoal: "重试检索",
	}); err != nil {
		t.Fatalf("重新规划失败：%v", err)
	}
	c.retr.set(func(model.ContextSearchRequest) model.ContextSearchResult {
		return model.ContextSearchResult{Mode: "keyword", Degraded: true, Reason: "unconfigured", Results: []model.ContextSearchHit{}}
	}, nil)
	c.useHost(toolHostReady(t, &toolTrace{}, "sess-after", nil, readyContext))
	waitTaskState(t, c.testSched, failed.ID, model.TaskDone)
}

// TestManagedContextSearchFailureResolvedByLaterSuccess：同轮同范围、同规范化参数的后续成功检索消解前面的
// 失败（FR-514、t511 第 4.2 节），任务可以正常完成。
func TestManagedContextSearchFailureResolvedByLaterSuccess(t *testing.T) {
	c := newContextFixture(t, contextCaps)
	failOnce := true
	c.retr.set(func(model.ContextSearchRequest) model.ContextSearchResult {
		if failOnce {
			failOnce = false
			return model.ContextSearchResult{Mode: "keyword", Failure: workertools.CodeIO}
		}
		return model.ContextSearchResult{Mode: "keyword", Degraded: true, Reason: "config_changed", Results: []model.ContextSearchHit{}}
	}, nil)
	tr := &toolTrace{}
	calls := []toolCall{
		ctxCall(1, workertools.ToolContextSearch, map[string]any{"query": "交付要求"}),
		ctxCall(2, workertools.ToolContextSearch, map[string]any{"query": "交付要求", "limit": 5}),
	}
	c.useHost(toolHostReady(t, tr, "sess-resolve", calls, readyContext))
	task := c.submit(t, "失败后重试", []int64{}, true)
	waitDone(t, c.managedFixture, "失败后重试")
	if n, m := tr.counts(); n != 2 || m != 2 || tr.result(0).Result.OK || !tr.result(1).Result.OK {
		t.Fatalf("第一次检索应失败、第二次成功：%d/%d %+v", n, m, tr.result(0).Result)
	}
	if c.retr.count() != 2 {
		t.Errorf("两次不同调用各检索一次：%d", c.retr.count())
	}
	failedArch := toolActions(t, c.managedFixture, task.ID, model.ActionFailed)
	confirmed := toolActions(t, c.managedFixture, task.ID, model.ActionConfirmed)
	if len(failedArch) != 1 || len(confirmed) != 1 || failedArch[0].ResolvedBy == "" {
		t.Errorf("失败回执应保留并指向后续成功回执：failed=%+v confirmed=%+v", failedArch, confirmed)
	}
}

// TestManagedContextReplayDoesNotRefetchOrRecharge：同一个调用键（新请求号）是重放——返回本次进程内的原结果，
// 不再检索、不再扣预算、不新建动作；原来源内容变化后原结果不可证，停下核对而不是重发。
func TestManagedContextReplayDoesNotRefetchOrRecharge(t *testing.T) {
	c := newContextFixture(t, contextCaps)
	ctx := context.Background()
	doc, err := c.st.AddRAGDocument(ctx, store.RAGInput{ProjectID: &c.proj.ID, Title: "交付要求", FileName: "a.md", RelPath: "a.md", Content: "甲文档 " + docMarkJia})
	if err != nil {
		t.Fatal(err)
	}
	hit := contextHit("project", doc.ID, "交付要求", "甲文档 "+docMarkJia, "本项目报告须列出输入版本。", "keyword")
	c.retr.set(func(model.ContextSearchRequest) model.ContextSearchResult {
		return model.ContextSearchResult{Mode: "keyword", Results: []model.ContextSearchHit{hit}}
	}, nil)
	tr := &toolTrace{}
	call := ctxCall(1, workertools.ToolContextSearch, map[string]any{"query": "交付要求"})
	replayed := false
	c.useHost(func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			readyContext(t, h)
			hostSession(t, h, startOf(t, h), "sess-replay")
		case workerproto.TypeInput:
			sendApproval(t, h, "sess-replay", call)
		case workerproto.TypeDecision:
			var d workerproto.DecisionBody
			if err := workerproto.DecodeBody(fr, &d); err != nil {
				t.Errorf("decision 帧不合法：%v", err)
				return
			}
			tr.addDecision(d)
			sendToolRequest(t, h, "sess-replay", call, d.AuthorizationID)
		case workerproto.TypeToolResult:
			var r workerproto.ToolResultBody
			if err := workerproto.DecodeBody(fr, &r); err != nil {
				t.Errorf("tool.result 帧不合法：%v", err)
				return
			}
			tr.addResult(r)
			if !replayed {
				replayed = true
				// 即使来源此刻变了（检索接口换了答案），重放也必须回本次进程内的原结果，不能再查一次。
				c.retr.set(func(model.ContextSearchRequest) model.ContextSearchResult {
					return model.ContextSearchResult{Mode: "hybrid", Results: []model.ContextSearchHit{
						contextHit("project", 99, "别的文档", "别的内容", "别的内容", "keyword"),
					}}
				}, nil)
				call.req = "req-1-replay"
				sendToolRequest(t, h, "sess-replay", call, tr.decision(0).AuthorizationID)
				return
			}
			hostEnd(t, h, startOf(t, h), "sess-replay", workerproto.EndCompleted, 0)
		}
	})
	task := c.submit(t, "重放", []int64{}, true)
	waitDone(t, c.managedFixture, "重放")
	if n, m := tr.counts(); n != 1 || m != 2 {
		t.Fatalf("应收到 1 条决定与 2 条结果，实际 %d 条决定、%d 条结果", n, m)
	}
	first, second := tr.result(0), tr.result(1)
	if !first.Result.OK || !second.Result.OK || !strings.Contains(second.Result.Summary, "重放已存回执") {
		t.Errorf("重放应返回原结果：%+v / %+v", first.Result, second.Result)
	}
	d1 := first.Result.Data
	d2 := second.Result.Data
	r1, _ := d1["results"].([]any)
	r2, _ := d2["results"].([]any)
	firstR, _ := r2[0].(map[string]any)
	if len(r1) != 1 || len(r2) != 1 || firstR["docId"] != float64(hit.DocID) || firstR["version"] != hit.Version {
		t.Errorf("重放结果不应换成新的检索结果：%+v / %+v", r1, r2)
	}
	if c.retr.count() != 1 {
		t.Errorf("重放不应再检索：检索了 %d 次", c.retr.count())
	}
	if b := bindingAt(t, c.managedFixture, task.ID); b.UsedTool != 1 {
		t.Errorf("重放不应重复扣预算：%+v", b)
	}
	if acts := toolActions(t, c.managedFixture, task.ID); len(acts) != 1 {
		t.Errorf("重放不应新建动作行：%+v", acts)
	}
}

// TestManagedContextReplaySourceChangedStopsForReconcile：原来源内容变了，进程内的原结果不可证——停下核对，
// 不重发、不补造正文，保留预扣。
func TestManagedContextReplaySourceChangedStopsForReconcile(t *testing.T) {
	c := newContextFixture(t, contextCaps)
	const content = "第一版内容 MARK-ONE"
	a := c.addAttachment(t, "资料.txt", content)
	tr := &toolTrace{}
	call := ctxCall(1, workertools.ToolContextAttachment, map[string]any{"id": a.ID})
	replayed := false
	c.useHost(func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			readyContext(t, h)
			hostSession(t, h, startOf(t, h), "sess-replay2")
		case workerproto.TypeInput:
			sendApproval(t, h, "sess-replay2", call)
		case workerproto.TypeDecision:
			var d workerproto.DecisionBody
			if err := workerproto.DecodeBody(fr, &d); err != nil {
				t.Errorf("decision 帧不合法：%v", err)
				return
			}
			tr.addDecision(d)
			sendToolRequest(t, h, "sess-replay2", call, d.AuthorizationID)
		case workerproto.TypeToolResult:
			var r workerproto.ToolResultBody
			if err := workerproto.DecodeBody(fr, &r); err != nil {
				t.Errorf("tool.result 帧不合法：%v", err)
				return
			}
			tr.addResult(r)
			if !replayed {
				replayed = true
				// 回执写完之后、重放之前把附件替换掉。
				if err := overwriteAttachment(t, c.layout, c.st, a.ID, "第二版内容 MARK-TWO"); err != nil {
					t.Errorf("替换附件失败：%v", err)
					return
				}
				call.req = "req-1-replay"
				sendToolRequest(t, h, "sess-replay2", call, tr.decision(0).AuthorizationID)
			}
		}
	})
	task := c.submit(t, "重放来源变化", []int64{a.ID}, false)
	waitTaskState(t, c.testSched, task.ID, model.TaskPaused)
	if n, m := tr.counts(); n != 1 || m != 1 {
		t.Errorf("来源变化后不应再回结果：决定 %d、结果 %d", n, m)
	}
	snap, err := c.sched.ExecutionSnapshot(context.Background(), task.ID)
	if err != nil || snap == nil || snap.WaitReason != model.WaitReconcile {
		t.Fatalf("应停在待核对：%v %+v", err, snap)
	}
	if b := bindingAt(t, c.managedFixture, task.ID); b.UsedTool != 1 {
		t.Errorf("预扣应保留：%+v", b)
	}
	if snap.Context != nil && len(snap.ContextReceipts) == 1 && len(snap.ContextReceipts[0].Sources) == 1 {
		if src := snap.ContextReceipts[0].Sources[0]; src.Version == "" || src.Availability != model.SourceChanged {
			t.Errorf("回执应保留原版本并报 changed：%+v", src)
		}
	} else {
		t.Errorf("应保留原回执：%+v", snap.ContextReceipts)
	}
}

// TestManagedContextRestrictDuringSearchRevokesResult：检索进行中收紧资料授权——旧进程被停掉，迟到的结果不回给
// 宿主（记为中止），逐项授权撤销、策略版本递增，任务停在待核对且不能 keep；重新规划后不再带资料工具。
func TestManagedContextRestrictDuringSearchRevokesResult(t *testing.T) {
	c := newContextFixture(t, contextCaps)
	a := c.addAttachment(t, "资料.txt", ctxMarkA)
	gate := make(chan struct{})
	c.retr.set(func(req model.ContextSearchRequest) model.ContextSearchResult {
		return model.ContextSearchResult{Mode: "hybrid", Results: []model.ContextSearchHit{
			contextHit("project", 71, "交付要求", "甲文档 "+docMarkJia, docMarkJia, "keyword"),
		}}
	}, gate)
	tr := &toolTrace{}
	c.useHost(toolHostReady(t, tr, "sess-race", []toolCall{ctxCall(1, workertools.ToolContextSearch, map[string]any{"query": "交付要求"})}, readyContext))
	task := c.submit(t, "撤销竞态", []int64{a.ID}, true)
	waitHost(t, func() bool { return c.retr.count() == 1 }, "检索开始")
	ctx := context.Background()
	snap, err := c.sched.ExecutionSnapshot(ctx, task.ID)
	if err != nil || snap == nil {
		t.Fatalf("读快照失败：%v", err)
	}
	none := []int64{}
	out, err := c.sched.RestrictExecution(ctx, task.ID, model.ExecutionRestrict{
		Round: snap.Round, Version: snap.Version, RequestID: "restrict-ctx-1", AttachmentIDs: &none,
		Execution: &model.ExecutionPolicy{AllowKnowledgeSet: true, AllowKnowledge: false},
	})
	if err != nil {
		t.Fatalf("收紧资料授权失败：%v", err)
	}
	close(gate)
	waitTaskState(t, c.testSched, task.ID, model.TaskPaused)
	if n, m := tr.counts(); n != 1 || m != 0 {
		t.Errorf("收紧后不应再把结果回给宿主：决定 %d 条、结果 %d 条", n, m)
	}
	acts := toolActions(t, c.managedFixture, task.ID, model.ActionFailed)
	if len(acts) != 1 || acts[0].ResultCode != workertools.CodeInterrupted {
		t.Fatalf("在途的检索应记为中止：%+v", acts)
	}
	if rec := model.ParseContextReceiptStored(acts[0].ContextReceipt); rec == nil || len(rec.Sources) != 0 {
		t.Errorf("中止的检索回执不应带来源：%+v", rec)
	}
	b := bindingAt(t, c.managedFixture, task.ID)
	if b.PolicyVersion != 2 || !b.ContextReplanRequired {
		t.Errorf("收紧后策略版本应为 2 且只能重新规划：%+v", b)
	}
	rows, err := c.st.GetWorkerContextAttachmentsTx(ctx, nil, task.ID, 1, true)
	if err != nil || len(rows) != 1 || rows[0].RevokedAt == 0 {
		t.Errorf("附件授权应已撤销：%+v %v", rows, err)
	}
	snap, err = c.sched.ExecutionSnapshot(ctx, task.ID)
	if err != nil || snap == nil || snap.WaitReason != model.WaitReconcile || snap.Context == nil || len(snap.Context.Attachments) != 0 || snap.Context.Knowledge.Enabled {
		t.Fatalf("收紧后快照不符：%v %+v", err, snap)
	}
	if out == nil || out.PolicyVersion != 2 {
		t.Errorf("收紧返回的快照策略版本应为 2：%+v", out)
	}
	p := snap.Pending[0]
	req := model.ExecutionDecision{Action: model.DecisionReconcile, Round: snap.Round, Version: snap.Version, RequestID: "keep-1", ExpectedDigest: p.ExpectedDigest}
	req.Resolution = model.ResolutionKeep
	if _, err := c.sched.DecideExecution(ctx, task.ID, p.InteractionID, req); !execErrIs(err, 422, "decision_invalid") {
		t.Errorf("资料授权收紧后不能 keep：%v", err)
	}
	req.RequestID, req.Resolution, req.RemainingGoal = "replan-1", model.ResolutionReplan, "不带资料继续"
	if _, err := c.sched.DecideExecution(ctx, task.ID, p.InteractionID, req); err != nil {
		t.Fatalf("重新规划失败：%v", err)
	}
	waitHost(t, func() bool { return c.hostCount() == 2 && hostSeen(c.host(1), workerproto.TypeInput) }, "重新规划后的新一代启动")
	if start := startOf(t, c.host(1)); !sameStrings(start.Tools, workertools.Aliases) {
		t.Errorf("重新规划后不应再带资料工具：%v", start.Tools)
	}
	if text := inputTextOf(t, c.host(1)); strings.Contains(text, "context.attachment") || strings.Contains(text, "知识库检索范围") {
		t.Errorf("重新规划后的指令不应再列资料：%q", text)
	}
	waitTaskState(t, c.testSched, task.ID, model.TaskDone)
	if b := bindingAt(t, c.managedFixture, task.ID); b.ContextReplanRequired {
		t.Errorf("重新规划后应清掉标记：%+v", b)
	}
	// 收紧的请求号同内容重放是幂等的：不再递增策略版本。
	again, err := c.sched.RestrictExecution(ctx, task.ID, model.ExecutionRestrict{
		Round: snap.Round, Version: snap.Version, RequestID: "restrict-ctx-1", AttachmentIDs: &none,
		Execution: &model.ExecutionPolicy{AllowKnowledgeSet: true, AllowKnowledge: false},
	})
	if err != nil {
		t.Fatalf("同内容重放应收敛：%v", err)
	}
	if again == nil || again.PolicyVersion != 2 {
		t.Errorf("重放不应再次递增策略版本：%+v", again)
	}
}

// TestManagedContextLaunchWithoutCapabilityStops：带资料授权的任务在缺 context_tools 的包上启动时停止并提示修复，
// 不启动宿主，也不降为无资料重跑。
func TestManagedContextLaunchWithoutCapabilityStops(t *testing.T) {
	c := newContextFixture(t, []string{"application_callbacks"})
	ctx := context.Background()
	policy := model.ContextPolicy{ProjectID: c.proj.ID, ProjectUUID: c.proj.UUID, Knowledge: model.ContextKnowledge{Enabled: true}}.Normalize()
	text, digest := policy.CanonicalJSON()
	task, err := c.st.CreateTask(ctx, &store.TaskInput{
		Cwd: c.proj.Cwd, ProjectID: &c.proj.ID, AgentID: &c.agentID, UserPrompt: "缺能力", FullPrompt: "full:缺能力", NoSpec: true,
		Execution: &model.ExecutionPolicy{ReadRoots: []string{"."}, WriteRoots: []string{"."}, CreateRoots: []string{}, ModifyRoots: []string{},
			RequiredFiles: []model.RequiredFile{}, DebugCheckIDs: []string{}},
		ContextPolicy: text, ContextDigest: digest, ContextEnabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	c.sched.Reconfigure()
	waitTaskState(t, c.testSched, task.ID, model.TaskFailed)
	if c.hostCount() != 0 {
		t.Errorf("缺能力时不应启动宿主：启动了 %d 次", c.hostCount())
	}
	got := c.task(task.ID)
	reason := ""
	if got.FailureReason != nil {
		reason = *got.FailureReason
	}
	if !strings.Contains(reason, "context_tools") || !strings.Contains(reason, "不能降为无资料重跑") {
		t.Errorf("失败原因应提示修复发行包：%q", reason)
	}
}

// TestManagedContextSubmitRequiresDigestAndRejectsForeign：开启资料能力的提交必须回送摘要；预览之后附件被替换
// 回 409 policy_digest_mismatch；跨项目猜号与重复编号统一 422；失败不留下任务、附件绑定或授权。
func TestManagedContextSubmitRequiresDigestAndRejectsForeign(t *testing.T) {
	c := newContextFixture(t, contextCaps)
	a := c.addAttachment(t, "资料.txt", ctxMarkA)
	ctx := context.Background()
	in := store.TaskInput{Cwd: c.proj.Cwd, ProjectID: &c.proj.ID, AgentID: &c.agentID, UserPrompt: "摘要", NoSpec: true,
		AttachmentIDs: []int64{a.ID}, Execution: &model.ExecutionPolicy{}}
	prepared, err := c.sched.PrepareSubmit(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if prepared.ContextDigest == "" || len(prepared.ContextBindings) != 1 || prepared.ContextPreview == nil {
		t.Fatalf("校验后应冻结资料授权：%+v", prepared)
	}
	if strings.Contains(string(prepared.ContextPreview), ctxMarkA) || strings.Contains(string(prepared.ContextPreview), c.layout.CurrentTmpDir()) {
		t.Errorf("预览里不应有正文或绝对路径：%s", prepared.ContextPreview)
	}
	if _, err := c.sched.Submit(ctx, prepared); !submitCodeIs(err, 422, "policy_digest_required") {
		t.Fatalf("开启资料能力而缺摘要应 422 policy_digest_required：%v", err)
	}
	_, pd := prepared.Execution.CanonicalJSON()
	digest := model.ContextSubmitDigest(pd, prepared.ContextDigest)

	// 预览之后附件被替换：提交重新校验后摘要对不上，409 要求重新预览。
	if err := overwriteAttachment(t, c.layout, c.st, a.ID, "预览之后被替换\n"); err != nil {
		t.Fatal(err)
	}
	again, err := c.sched.PrepareSubmit(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	again.PolicyDigest = digest
	if _, err := c.sched.Submit(ctx, again); !submitCodeIs(err, 409, "policy_digest_mismatch") {
		t.Fatalf("预览之后附件被替换应 409 policy_digest_mismatch：%v", err)
	}
	// 改回原内容后可以正常受理；同一个附件再给第二个任务 → 归属冲突 409。
	if err := overwriteAttachment(t, c.layout, c.st, a.ID, ctxMarkA); err != nil {
		t.Fatal(err)
	}
	first, err := c.sched.PrepareSubmit(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	_, pd = first.Execution.CanonicalJSON()
	first.PolicyDigest = model.ContextSubmitDigest(pd, first.ContextDigest)
	if _, err := c.sched.Submit(ctx, first); err != nil {
		t.Fatalf("改回原内容后应受理：%v", err)
	}
	_, err = c.sched.PrepareSubmit(ctx, in)
	if !submitCodeIs(err, 409, "policy_digest_mismatch") {
		t.Fatalf("已分配给任务的附件应 409 policy_digest_mismatch：%v", err)
	}
	// 跨项目猜号与重复编号：统一的说法，不暴露别的项目。
	other, err := c.st.CreateProject(ctx, store.ProjectInput{Name: "乙", Cwd: c.workdir()})
	if err != nil {
		t.Fatal(err)
	}
	rel, size, err := workspace.SaveAttachment(c.layout, other.UUID, "乙.txt", strings.NewReader("MARK-YI-SECRET"))
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := c.st.AddAttachment(ctx, store.AttachmentInput{ProjectID: &other.ID, FileName: "乙.txt", RelPath: rel, MimeType: "text/plain", SizeBytes: size})
	if err != nil {
		t.Fatal(err)
	}
	for _, atts := range [][]int64{{foreign.ID}, {a.ID + 1000}, {a.ID, a.ID}} {
		in := store.TaskInput{Cwd: c.proj.Cwd, ProjectID: &c.proj.ID, AgentID: &c.agentID, UserPrompt: "猜号", NoSpec: true,
			AttachmentIDs: atts, Execution: &model.ExecutionPolicy{}}
		_, err := c.sched.PrepareSubmit(ctx, in)
		if !submitCodeIs(err, 422, "execution_invalid") {
			t.Errorf("%v 应 422 execution_invalid：%v", atts, err)
		}
		if err != nil && strings.Contains(err.Error(), "乙") {
			t.Errorf("不应暴露别的项目：%v", err)
		}
	}
	if tasks, _, err := c.st.ListTasks(ctx, store.TaskFilter{}); err != nil || len(tasks) != 1 {
		t.Errorf("失败的提交不应留下任务：%d 条（%v）", len(tasks), err)
	}
	if rows, err := c.st.GetWorkerContextAttachmentsTx(ctx, nil, 999, 1, true); err != nil || len(rows) != 0 {
		t.Errorf("不存在任务的授权查询应为空：%+v %v", rows, err)
	}
}

// overwriteAttachment 模拟外部替换附件文件（改名覆盖，文件身份也变）。
func overwriteAttachment(t *testing.T, l *workspace.Layout, st *store.Store, id int64, content string) error {
	t.Helper()
	att, err := st.GetAttachment(context.Background(), id)
	if err != nil {
		return err
	}
	abs, err := workspace.AttachmentAbsPath(l, att.RelPath)
	if err != nil {
		return err
	}
	tmp := abs + ".new"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, abs)
}

// TestManagedContextToolBudgetDeniedSendsNothing：资料工具每次实际执行扣一份工具预算；预算用完后的调用
// 是声明的拒绝，不读附件、不检索、不消费授权，之后的模型请求以预算拒绝，任务停在等待追加预算。
func TestManagedContextToolBudgetDeniedSendsNothing(t *testing.T) {
	c := newContextFixture(t, contextCaps)
	a := c.addAttachment(t, "资料.txt", "预算之外不该外发的正文 MARK-BUDGET")
	tr := &toolTrace{}
	calls := []toolCall{
		ctxCall(1, workertools.ToolContextSearch, map[string]any{"query": "交付要求"}),
		ctxCall(2, workertools.ToolContextAttachment, map[string]any{"id": a.ID}),
	}
	next := 0
	var permits []workerproto.PermitBody
	advance := func(h *fakeHost) {
		if next >= len(calls) {
			h.say(t, workerproto.TypeModelReserve, &workerproto.ReserveBody{
				RequestID: "reserve-end", OperationID: "attempt-end", SubmissionID: startOf(t, h).SubmissionID,
				Purpose: workerproto.PurposeInference,
			})
			return
		}
		sendApproval(t, h, "sess-ctxbudget", calls[next])
	}
	c.useHost(func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			readyContext(t, h)
			hostSession(t, h, startOf(t, h), "sess-ctxbudget")
			// 这一轮的工具预算改成 1 份（启动事务刚分配过 64 份，这里是测试直接改库）。
			if _, err := c.st.DB().ExecContext(context.Background(),
				`UPDATE worker_bindings SET budget_tool = 1 WHERE task_id = ?`, taskIDOfStart(t, h)); err != nil {
				t.Errorf("改工具预算失败：%v", err)
			}
		case workerproto.TypeInput:
			advance(h)
		case workerproto.TypeDecision:
			var d workerproto.DecisionBody
			if err := workerproto.DecodeBody(fr, &d); err != nil {
				t.Errorf("decision 帧不合法：%v", err)
				return
			}
			tr.addDecision(d)
			sendToolRequest(t, h, "sess-ctxbudget", calls[next], d.AuthorizationID)
			next++
		case workerproto.TypeToolResult:
			var r workerproto.ToolResultBody
			if err := workerproto.DecodeBody(fr, &r); err != nil {
				t.Errorf("tool.result 帧不合法：%v", err)
				return
			}
			tr.addResult(r)
			h.say(t, workerproto.TypeModelReserve, &workerproto.ReserveBody{
				RequestID: fmt.Sprintf("reserve-%d", len(permits)+1), OperationID: fmt.Sprintf("attempt_%d", len(permits)+1),
				SubmissionID: startOf(t, h).SubmissionID, Purpose: workerproto.PurposeInference,
			})
		case workerproto.TypeModelPermit:
			var p workerproto.PermitBody
			if err := workerproto.DecodeBody(fr, &p); err != nil {
				t.Errorf("model.permit 帧不合法：%v", err)
				return
			}
			permits = append(permits, p)
			if !p.Allowed {
				hostEndDetail(t, h, startOf(t, h), "sess-ctxbudget", workerproto.EndLimited, workerproto.DetailBudget, 0)
				return
			}
			advance(h)
		}
	})
	task := c.submit(t, "资料预算", []int64{a.ID}, true)
	waitTaskState(t, c.testSched, task.ID, model.TaskPaused)
	if n, m := tr.counts(); n != 2 || m != 2 {
		t.Fatalf("应收到 2 条决定与 2 条结果，实际 %d 条决定、%d 条结果", n, m)
	}
	if r := tr.result(0); !r.Result.OK {
		t.Errorf("第一次检索应在预算内：%+v", r.Result)
	}
	if r := tr.result(1); r.Result.OK || r.Result.Code != workertools.CodeDenied || strings.Contains(fmt.Sprint(r.Result.Data), "MARK-BUDGET") {
		t.Errorf("预算用完后附件读取应以 denied 结束且不外发正文：%+v", r.Result)
	}
	if c.retr.count() != 1 {
		t.Errorf("预算用完后不应再检索：%d 次", c.retr.count())
	}
	if len(permits) != 2 || !permits[0].Allowed || permits[1].Allowed || permits[1].Reason != "tool budget exhausted" {
		t.Errorf("工具预算用完之后模型请求应以预算拒绝：%+v", permits)
	}
	if ix := toolInteraction(t, c.managedFixture, task.ID, "sdk-2"); ix.Consumed || ix.ExpireReason != model.ExpireBudget {
		t.Errorf("预算不足的授权应作废且不消费：%+v", ix)
	}
	if b := bindingAt(t, c.managedFixture, task.ID); b.UsedTool != 1 || b.WaitReason != model.WaitBudget {
		t.Errorf("应停在等待追加预算，工具预算只用掉一份：%+v", b)
	}
	for _, e := range workerEventsOf(t, c.managedFixture, task.ID) {
		if strings.Contains(e.Summary+e.Refs, "MARK-BUDGET") {
			t.Errorf("事件里不应有正文：%s %s", e.Summary, e.Refs)
		}
	}
}
