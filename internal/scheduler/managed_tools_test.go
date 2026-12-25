package scheduler

// 应用工具在 TGW 一侧的行为（契约第 10 节）：策略决定、二次核对、工具预算、意图与回执、收尾裁决。
// 宿主是假的（managed_fakehost_test.go）；工具引擎是真的（workertools），文件落在测试的工作目录里。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"tgw/internal/model"
	"tgw/internal/workerproto"
	"tgw/internal/workertools"
)

// toolCall 是脚本里的一次应用工具调用：先发审批用的 interaction，收到 approve_once 再发 tool.request。
type toolCall struct {
	sdkID string // SDK 交互号
	turn  string // 回合号
	call  string // 调用号（动作键的一部分）
	req   string // tool.request 的请求号
	tool  string
	args  map[string]any
}

func callRead(n int, path string) toolCall {
	return toolCall{sdkID: fmt.Sprintf("sdk-%d", n), turn: "turn-1", call: fmt.Sprintf("call-%d", n),
		req: fmt.Sprintf("req-%d", n), tool: workertools.ToolRead, args: map[string]any{"path": path}}
}

func callList(n int, path string) toolCall {
	return toolCall{sdkID: fmt.Sprintf("sdk-%d", n), turn: "turn-1", call: fmt.Sprintf("call-%d", n),
		req: fmt.Sprintf("req-%d", n), tool: workertools.ToolList, args: map[string]any{"path": path}}
}

func callCreate(n int, path, content string) toolCall {
	return toolCall{sdkID: fmt.Sprintf("sdk-%d", n), turn: "turn-1", call: fmt.Sprintf("call-%d", n),
		req: fmt.Sprintf("req-%d", n), tool: workertools.ToolCreate, args: map[string]any{"path": path, "content": content}}
}

func callPatch(n int, path, base, old, next string) toolCall {
	return toolCall{sdkID: fmt.Sprintf("sdk-%d", n), turn: "turn-1", call: fmt.Sprintf("call-%d", n),
		req: fmt.Sprintf("req-%d", n), tool: workertools.ToolPatch,
		args: map[string]any{"path": path, "baseDigest": base, "oldText": old, "newText": next}}
}

// toolTrace 收集宿主收到的决定与结果（脚本 goroutine 写，测试线程在任务停下后读）。
type toolTrace struct {
	mu        sync.Mutex
	decisions []workerproto.DecisionBody
	results   []workerproto.ToolResultBody
}

func (tr *toolTrace) addDecision(d workerproto.DecisionBody) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.decisions = append(tr.decisions, d)
}

func (tr *toolTrace) addResult(r workerproto.ToolResultBody) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.results = append(tr.results, r)
}

func (tr *toolTrace) counts() (decisions, results int) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return len(tr.decisions), len(tr.results)
}

func (tr *toolTrace) decision(i int) workerproto.DecisionBody {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if i >= len(tr.decisions) {
		return workerproto.DecisionBody{}
	}
	return tr.decisions[i]
}

func (tr *toolTrace) result(i int) workerproto.ToolResultBody {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if i >= len(tr.results) {
		return workerproto.ToolResultBody{}
	}
	return tr.results[i]
}

// sendApproval 让假宿主发一条应用工具的审批待办。
func sendApproval(t *testing.T, h *fakeHost, session string, c toolCall) {
	t.Helper()
	h.say(t, workerproto.TypeInteraction, &workerproto.InteractionBody{
		RequestID: "ixreq-" + c.req, SessionID: session, TurnID: c.turn, SDKInteractionID: c.sdkID,
		Kind: workerproto.InteractionApproval, Tool: c.tool, Args: c.args,
	})
}

// sendToolRequest 让假宿主按一份授权发 tool.request。
func sendToolRequest(t *testing.T, h *fakeHost, session string, c toolCall, authorization string) {
	t.Helper()
	h.say(t, workerproto.TypeToolRequest, &workerproto.ToolRequestBody{
		RequestID: c.req, SessionID: session, TurnID: c.turn, CallID: c.call, SDKInteractionID: c.sdkID,
		AuthorizationID: authorization, Tool: c.tool, Args: c.args,
	})
}

// toolHost 让假宿主按 calls 逐条发起应用工具调用：每条先发 interaction，收到 approve_once 才发
// tool.request；deny 记下并继续；suspend 按挂起收尾（终帧 interrupted，退出码 0）。全部走完后发
// 终帧 completed 并退出。
func toolHost(t *testing.T, tr *toolTrace, session string, calls []toolCall) hostScript {
	t.Helper()
	return toolHostReady(t, tr, session, calls, hostReady)
}

// toolHostReady 与 toolHost 相同，但 ready 帧由调用方给（发行清单的能力不同时用）。
func toolHostReady(t *testing.T, tr *toolTrace, session string, calls []toolCall, ready func(*testing.T, *fakeHost)) hostScript {
	t.Helper()
	next, ended := 0, false
	advance := func(h *fakeHost) {
		if next >= len(calls) {
			ended = true
			hostEnd(t, h, startOf(t, h), session, workerproto.EndCompleted, 0)
			return
		}
		sendApproval(t, h, session, calls[next])
	}
	return func(h *fakeHost, fr workerproto.Frame) {
		if ended {
			return
		}
		switch fr.Type {
		case workerproto.TypeStart:
			ready(t, h)
			hostSession(t, h, startOf(t, h), session)
		case workerproto.TypeInput:
			advance(h)
		case workerproto.TypeDecision:
			var d workerproto.DecisionBody
			if err := workerproto.DecodeBody(fr, &d); err != nil {
				t.Errorf("decision 帧不合法：%v", err)
				return
			}
			tr.addDecision(d)
			c := calls[next]
			next++
			switch d.Action {
			case workerproto.ActionApproveOnce:
				sendToolRequest(t, h, session, c, d.AuthorizationID)
			case workerproto.ActionSuspend:
				ended = true
				hostEnd(t, h, startOf(t, h), session, workerproto.EndInterrupted, 0)
			default:
				advance(h)
			}
		case workerproto.TypeToolResult:
			var r workerproto.ToolResultBody
			if err := workerproto.DecodeBody(fr, &r); err != nil {
				t.Errorf("tool.result 帧不合法：%v", err)
				return
			}
			tr.addResult(r)
			advance(h)
		}
	}
}

// submitWithPolicy 受理一个带执行策略的受管任务；带预授权目录时回送策略摘要（契约 10.7）。
// in 为 nil 表示不带 execution（走默认策略）。
func submitWithPolicy(t *testing.T, f *managedFixture, prompt, wd string, in *model.ExecutionPolicy) *model.Task {
	t.Helper()
	var policy *model.ExecutionPolicy
	digest := ""
	if in != nil {
		p, err := workertools.NormalizePolicy(in)
		if err != nil {
			t.Fatalf("测试给的策略不合法：%v", err)
		}
		_, digest = p.CanonicalJSON()
		policy = &p
	}
	task, err := f.sched.Submit(context.Background(), SubmitInput{
		Cwd: wd, AgentID: &f.agentID, UserPrompt: prompt, FullPrompt: "full:" + prompt,
		Execution: policy, PolicyDigest: digest,
	})
	if err != nil {
		t.Fatalf("提交 %q 失败：%v", prompt, err)
	}
	f.idsMu.Lock()
	f.ids[prompt] = task.ID
	f.idsMu.Unlock()
	return task
}

// policyOf 组装一项策略（未规范化的目录数组；nil 表示用缺省）。
func policyOf(read, write, create, modify []string) *model.ExecutionPolicy {
	p := &model.ExecutionPolicy{}
	if read != nil {
		p.ReadRoots = read
	}
	if write != nil {
		p.WriteRoots = write
	}
	if create != nil {
		p.CreateRoots = create
	}
	if modify != nil {
		p.ModifyRoots = modify
	}
	return p
}

func sha256hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func writeWorkFile(t *testing.T, wd, rel, content string) {
	t.Helper()
	p := filepath.Join(wd, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readWorkFile(t *testing.T, wd, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(wd, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("读 %s 失败：%v", rel, err)
	}
	return string(b)
}

func toolActions(t *testing.T, f *managedFixture, id int64, statuses ...string) []*model.WorkerAction {
	t.Helper()
	ctx := context.Background()
	wt, err := f.st.WorkerTaskTx(ctx, nil, id)
	if err != nil {
		t.Fatal(err)
	}
	list, err := f.st.ListWorkerActionsTx(ctx, nil, id, wt.ExecutionRound, statuses...)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func toolInteraction(t *testing.T, f *managedFixture, id int64, sdkID string) *model.WorkerInteraction {
	t.Helper()
	ctx := context.Background()
	wt, err := f.st.WorkerTaskTx(ctx, nil, id)
	if err != nil {
		t.Fatal(err)
	}
	ix, err := f.st.GetWorkerInteractionBySDKTx(ctx, nil, id, wt.ExecutionRound, sdkID)
	if err != nil {
		t.Fatal(err)
	}
	if ix == nil {
		t.Fatalf("没有交互号 %s 的待办", sdkID)
	}
	return ix
}

func workerEventsOf(t *testing.T, f *managedFixture, id int64) []*model.WorkerEvent {
	t.Helper()
	evs, err := f.st.ListWorkerEventsTx(context.Background(), nil, id, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func eventKinds(evs []*model.WorkerEvent) string {
	kinds := make([]string, 0, len(evs))
	for _, e := range evs {
		kinds = append(kinds, e.Kind)
	}
	return strings.Join(kinds, ",")
}

// waitDone 等任务进入 done；停在别处（已暂停）时把任务事件与受管执行事件打出来再失败。
func waitDone(t *testing.T, f *managedFixture, prompt string) *model.Task {
	t.Helper()
	got := f.waitTask(prompt, func(g *model.Task) bool { return g.State == model.TaskDone || g.State == model.TaskPaused }, "进入 done")
	if got.State != model.TaskDone {
		t.Fatalf("任务应完成，却停在 %s（%v）\n任务事件：%+v\n受管事件：%+v", got.State, got.FailureReason,
			f.events(got.ID), workerEventsOf(t, f, got.ID))
	}
	return got
}

// taskIDOfStart 从宿主收到的 start 帧里取任务编号（脚本 goroutine 里没有测试线程的变量）。
func taskIDOfStart(t *testing.T, h *fakeHost) int64 {
	t.Helper()
	id, err := strconv.ParseInt(startOf(t, h).TaskID, 10, 64)
	if err != nil {
		t.Errorf("start 帧的任务编号不是数字：%v", err)
	}
	return id
}

// TestManagedToolReadIsAuthorizedAndExecuted：默认策略下读工作根内的文件是授权内的——决定是 approve_once
// 并带一次授权号；TGW 二次核对后执行，回 tool.result；待办、动作、事件与工具预算各留下对应的记录
// （契约 10.2、10.4 到 10.8、10.10）。
func TestManagedToolReadIsAuthorizedAndExecuted(t *testing.T) {
	const prompt, content = "读一份文档", "第一行\n第二行\n"
	tr := &toolTrace{}
	f := newManaged(t, toolHost(t, tr, "sess-read", []toolCall{callRead(1, "docs/a.md")}))
	wd := f.workdir()
	writeWorkFile(t, wd, "docs/a.md", content)
	task := submitWithPolicy(t, f, prompt, wd, nil)
	f.host(0)
	waitDone(t, f, prompt)

	if n, m := tr.counts(); n != 1 || m != 1 {
		t.Fatalf("应收到 1 条决定与 1 条结果，实际 %d 条决定、%d 条结果", n, m)
	}
	d := tr.decision(0)
	if d.Action != workerproto.ActionApproveOnce || d.AuthorizationID != fmt.Sprintf("auth-%d-1", task.ID) ||
		d.ReplyTo == 0 || d.SDKInteractionID != "sdk-1" {
		t.Errorf("策略内的读应被授权并带一次授权号：%+v", d)
	}
	r := tr.result(0)
	if !r.Result.OK || r.Result.Code != workertools.CodeOK || r.Result.Version != sha256hex(content) ||
		r.RequestID != "req-1" || r.CallID != "call-1" || r.ReplyTo == 0 {
		t.Errorf("读工具应成功并回版本：%+v", r)
	}
	if got, _ := r.Result.Data["content"].(string); got != content {
		t.Errorf("读到的内容不对：%q", got)
	}

	ix := toolInteraction(t, f, task.ID, "sdk-1")
	if ix.Decision != model.InteractApproveOnce || !ix.Delivered || !ix.Consumed ||
		ix.AuthorizationID != d.AuthorizationID || ix.Target != "docs/a.md" || ix.ArgsDigest == "" ||
		ix.PolicyVersion != 1 || ix.RootIdentity == "" || ix.RunID == "" || ix.Tool != workertools.ToolRead {
		t.Errorf("待办行不对：%+v", ix)
	}
	acts := toolActions(t, f, task.ID)
	if len(acts) != 1 || acts[0].Status != model.ActionConfirmed || acts[0].Change != "" ||
		acts[0].Tool != workertools.ToolRead || acts[0].Target != "docs/a.md" ||
		acts[0].InteractionID != fmt.Sprintf("in-%d-1", task.ID) || acts[0].AuthorizationID != d.AuthorizationID {
		t.Errorf("动作行不对：%+v", acts)
	}
	b := bindingAt(t, f, task.ID)
	if b.UsedTool != 1 || b.UsedModel != 0 {
		t.Errorf("工具预算应扣一份、模型预算不动：%+v", b)
	}
	if b.BaselineAt == 0 || b.RootIdentity == "" || b.PolicyVersion != 1 {
		t.Errorf("启动之前应冻结基线与工作根身份：%+v", b)
	}
	var bl struct {
		RootIdentity string `json:"rootIdentity"`
		Files        []any  `json:"files"`
	}
	if err := json.Unmarshal([]byte(b.Baseline), &bl); err != nil || bl.RootIdentity != b.RootIdentity {
		t.Errorf("冻结的基线不对：%q（%v）", b.Baseline, err)
	}

	evs := workerEventsOf(t, f, task.ID)
	kinds := eventKinds(evs)
	// 顺序：基线最先；决定之后才有工具事件（中间隔着预留与 tool.request 的 reserve 事件）。
	at := func(kind string) int { return strings.Index(","+kinds+",", ","+kind+",") }
	if at(model.WorkerEventBaseline) != 0 || at(model.WorkerEventDecision) < 0 || at(model.WorkerEventTool) < at(model.WorkerEventDecision) {
		t.Errorf("事件顺序应是基线在前、决定之后是工具：%s", kinds)
	}
	var decision, tool string
	for _, e := range evs {
		switch e.Kind {
		case model.WorkerEventDecision:
			decision = e.Summary
		case model.WorkerEventTool:
			tool, _ = e.Summary, e.Refs
			if !strings.Contains(e.Refs, `"ok":true`) || !strings.Contains(e.Refs, fmt.Sprintf(`"interactionId":"in-%d-1"`, task.ID)) ||
				!strings.Contains(e.Refs, `"code":"ok"`) {
				t.Errorf("工具事件的引用不对：%s", e.Refs)
			}
		}
	}
	if !strings.Contains(decision, "已授权（策略内）：project__read docs/a.md") {
		t.Errorf("决定事件的说明不对：%q", decision)
	}
	if !strings.Contains(tool, "工具成功：project__read docs/a.md") {
		t.Errorf("工具事件的说明不对：%q", tool)
	}
}

// TestManagedToolHardDenyOutsideWritableRoots：可写范围之外的写入是硬拒绝——决定是 deny，不执行，
// 记一条没有执行的动作；回合照常走到终帧（契约 10.4、10.10）。
func TestManagedToolHardDenyOutsideWritableRoots(t *testing.T) {
	const prompt = "写到范围之外"
	tr := &toolTrace{}
	f := newManaged(t, toolHost(t, tr, "sess-deny", []toolCall{
		callCreate(1, "out/x.txt", "x"),
		callCreate(2, "../escape.txt", "y"),
	}))
	wd := f.workdir()
	writeWorkFile(t, wd, "docs/a.md", "a\n")
	task := submitWithPolicy(t, f, prompt, wd, policyOf([]string{"docs"}, []string{"docs"}, nil, nil))
	f.host(0)
	waitDone(t, f, prompt)

	if n, m := tr.counts(); n != 2 || m != 0 {
		t.Fatalf("应收到 2 条拒绝的决定、没有结果，实际 %d 条决定、%d 条结果", n, m)
	}
	for i := 0; i < 2; i++ {
		if d := tr.decision(i); d.Action != workerproto.ActionDeny || d.AuthorizationID != "" {
			t.Errorf("第 %d 条应是硬拒绝且不带授权号：%+v", i+1, d)
		}
	}
	if ix := toolInteraction(t, f, task.ID, "sdk-1"); ix.Decision != model.InteractDeny || ix.Consumed || ix.Target != "out/x.txt" {
		t.Errorf("待办行不对：%+v", ix)
	}
	acts := toolActions(t, f, task.ID, model.ActionDenied)
	if len(acts) != 2 || acts[0].Status != model.ActionDenied || acts[0].ResultCode != workertools.CodeDenied || acts[0].Change != model.ChangeCreate {
		t.Errorf("硬拒绝应各记一条未执行的动作：%+v", acts)
	}
	if _, err := os.Stat(filepath.Join(wd, "out", "x.txt")); !os.IsNotExist(err) {
		t.Errorf("硬拒绝的写入不应落盘：%v", err)
	}
	if b := bindingAt(t, f, task.ID); b.UsedTool != 0 {
		t.Errorf("硬拒绝不占工具预算：%+v", b)
	}
}

// TestManagedToolCreatePreAuthorizedWritesAndReceipts：预授权目录里的新建直接执行（中文路径），
// 回执带写后版本；动作行记写前 absent、预期与实际摘要、脱敏差异（契约 10.4、10.8）。
func TestManagedToolCreatePreAuthorizedWritesAndReceipts(t *testing.T) {
	const prompt, content = "写一份报告", "# 报告\n正文\n"
	tr := &toolTrace{}
	f := newManaged(t, toolHost(t, tr, "sess-create", []toolCall{callCreate(1, "out/新目录/报告.md", content)}))
	wd := f.workdir()
	task := submitWithPolicy(t, f, prompt, wd, policyOf(nil, []string{"out"}, []string{"out"}, nil))
	f.host(0)
	waitDone(t, f, prompt)

	if d := tr.decision(0); d.Action != workerproto.ActionApproveOnce {
		t.Fatalf("预授权的新建应直接授权：%+v", d)
	}
	r := tr.result(0)
	if !r.Result.OK || r.Result.Version != sha256hex(content) || r.Result.Code != workertools.CodeOK {
		t.Fatalf("新建应成功并回写后版本：%+v", r)
	}
	if got := readWorkFile(t, wd, "out/新目录/报告.md"); got != content {
		t.Errorf("落盘的内容不对：%q", got)
	}
	acts := toolActions(t, f, task.ID)
	if len(acts) != 1 {
		t.Fatalf("应有一条动作：%+v", acts)
	}
	a := acts[0]
	if a.Status != model.ActionConfirmed || a.Change != model.ChangeCreate || a.Target != "out/新目录/报告.md" ||
		a.BeforeDigest != "absent" || a.ExpectedDigest != sha256hex(content) || a.AfterDigest != sha256hex(content) ||
		!strings.Contains(a.Diff, `"kind":"create"`) {
		t.Errorf("动作行不对：%+v", a)
	}
	if ix := toolInteraction(t, f, task.ID, "sdk-1"); ix.BeforeDigest != "absent" || ix.AfterDigest != sha256hex(content) || ix.Preview == "" {
		t.Errorf("决定时的预览不对：%+v", ix)
	}
	for _, e := range workerEventsOf(t, f, task.ID) {
		if e.Kind == model.WorkerEventTool && !strings.Contains(e.Summary, "工具成功：project__create out/新目录/报告.md") {
			t.Errorf("工具事件的说明不对：%q", e.Summary)
		}
	}
}

// TestManagedToolPatchPreAuthorizedModifiesAndReceipts：预授权目录里的修改直接执行；回执的版本是替换后
// 整文件的摘要，动作行记写前摘要与脱敏差异（契约 10.8）。
func TestManagedToolPatchPreAuthorizedModifiesAndReceipts(t *testing.T) {
	const prompt, before, after = "改一行", "a\nb\nc\n", "a\nB2\nc\n"
	tr := &toolTrace{}
	f := newManaged(t, toolHost(t, tr, "sess-patch", []toolCall{callPatch(1, "docs/a.md", sha256hex(before), "b", "B2")}))
	wd := f.workdir()
	writeWorkFile(t, wd, "docs/a.md", before)
	task := submitWithPolicy(t, f, prompt, wd, policyOf([]string{"docs"}, []string{"docs"}, nil, []string{"docs"}))
	f.host(0)
	waitDone(t, f, prompt)

	r := tr.result(0)
	if !r.Result.OK || r.Result.Version != sha256hex(after) {
		t.Fatalf("修改应成功并回写后版本：%+v", r)
	}
	if got := readWorkFile(t, wd, "docs/a.md"); got != after {
		t.Errorf("落盘的内容不对：%q", got)
	}
	acts := toolActions(t, f, task.ID)
	if len(acts) != 1 || acts[0].Status != model.ActionConfirmed || acts[0].Change != model.ChangeModify ||
		acts[0].BeforeDigest != sha256hex(before) || acts[0].AfterDigest != sha256hex(after) ||
		!strings.Contains(acts[0].Diff, `"kind":"modify"`) || !strings.Contains(acts[0].Diff, `"added":1`) ||
		!strings.Contains(acts[0].Diff, `"removed":1`) {
		t.Errorf("动作行不对：status=%s change=%s before=%s after=%s expected=%s diff=%s", acts[0].Status, acts[0].Change,
			acts[0].BeforeDigest, acts[0].AfterDigest, acts[0].ExpectedDigest, acts[0].Diff)
	}
}

// TestManagedToolListIsAuthorizedAndPaged：列举工作根是读类，授权内直接执行，结果带回条目（契约 10.3、10.4）。
func TestManagedToolListIsAuthorizedAndPaged(t *testing.T) {
	const prompt = "列目录"
	tr := &toolTrace{}
	f := newManaged(t, toolHost(t, tr, "sess-list", []toolCall{callList(1, ".")}))
	wd := f.workdir()
	writeWorkFile(t, wd, "docs/a.md", "a\n")
	writeWorkFile(t, wd, ".env", "SECRET=1\n")
	task := submitWithPolicy(t, f, prompt, wd, nil)
	f.host(0)
	waitDone(t, f, prompt)

	r := tr.result(0)
	if !r.Result.OK || r.Result.Code != workertools.CodeOK {
		t.Fatalf("列举应成功：%+v", r)
	}
	raw, err := json.Marshal(r.Result.Data)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "docs") || strings.Contains(string(raw), ".env") {
		t.Errorf("列举结果应含 docs、不含敏感文件：%s", raw)
	}
	if acts := toolActions(t, f, task.ID); len(acts) != 1 || acts[0].Status != model.ActionConfirmed || acts[0].Change != "" {
		t.Errorf("读类动作也应有一行回执：%+v", acts)
	}
}

// TestManagedToolWriteWithoutPreAuthSuspends：没有预授权的写入挂起等人决定（契约 10.4）——决定是 suspend、
// 不带授权号，宿主按挂起收尾，任务停在已暂停、细因是待批准；没有动作行，文件不落盘。解除在 T507。
func TestManagedToolWriteWithoutPreAuthSuspends(t *testing.T) {
	const prompt = "没预授权的写入"
	tr := &toolTrace{}
	f := newManaged(t, toolHost(t, tr, "sess-suspend", []toolCall{callCreate(1, "out/x.txt", "x")}))
	wd := f.workdir()
	task := submitWithPolicy(t, f, prompt, wd, nil)
	f.host(0)
	f.waitState(prompt, model.TaskPaused)

	if n, m := tr.counts(); n != 1 || m != 0 {
		t.Fatalf("应收到 1 条挂起的决定、没有结果，实际 %d 条决定、%d 条结果", n, m)
	}
	if d := tr.decision(0); d.Action != workerproto.ActionSuspend || d.AuthorizationID != "" {
		t.Errorf("应是挂起且不带授权号：%+v", d)
	}
	if ix := toolInteraction(t, f, task.ID, "sdk-1"); ix.Decision != model.InteractSuspend || ix.Consumed || ix.AuthorizationID != "" {
		t.Errorf("待办行不对：%+v", ix)
	}
	if b := bindingAt(t, f, task.ID); b.WaitReason != model.WaitApproval || !b.Waiting() {
		t.Errorf("应停在待批准：%+v", b)
	}
	if acts := toolActions(t, f, task.ID); len(acts) != 0 {
		t.Errorf("挂起的调用不应有动作行：%+v", acts)
	}
	if _, err := os.Stat(filepath.Join(wd, "out", "x.txt")); !os.IsNotExist(err) {
		t.Errorf("挂起的写入不应落盘：%v", err)
	}
}

// TestManagedToolBudgetExhaustedStopsRun：工具预算用完之后，调用以 denied 结束、授权作废而不消费；
// 之后的一切模型请求都以预算拒绝，宿主按预算耗尽收尾，任务停在已暂停、细因 budget（契约 10.6）。
func TestManagedToolBudgetExhaustedStopsRun(t *testing.T) {
	const prompt, session = "工具预算用尽", "sess-toolbudget"
	tr := &toolTrace{}
	calls := []toolCall{callRead(1, "docs/a.md"), callRead(2, "docs/a.md")}
	var permits []workerproto.PermitBody
	var f *managedFixture
	next := 0
	advance := func(h *fakeHost) {
		if next >= len(calls) {
			h.say(t, workerproto.TypeModelReserve, &workerproto.ReserveBody{
				RequestID: "reserve-end", OperationID: "attempt-end", SubmissionID: startOf(t, h).SubmissionID,
				Purpose: workerproto.PurposeInference,
			})
			return
		}
		sendApproval(t, h, session, calls[next])
	}
	f = newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), session)
			// 这一轮的工具预算改成 1 份（启动事务刚分配过 64 份，这里是测试直接改库）。
			if _, err := f.st.DB().ExecContext(context.Background(),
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
			c := calls[next]
			next++
			sendToolRequest(t, h, session, c, d.AuthorizationID)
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
				hostEndDetail(t, h, startOf(t, h), session, workerproto.EndLimited, workerproto.DetailBudget, 0)
				return
			}
			advance(h)
		}
	})
	wd := f.workdir()
	writeWorkFile(t, wd, "docs/a.md", "a\n")
	task := submitWithPolicy(t, f, prompt, wd, nil)
	f.host(0)
	f.waitState(prompt, model.TaskPaused)

	if n, m := tr.counts(); n != 2 || m != 2 {
		t.Fatalf("应收到 2 条决定与 2 条结果，实际 %d 条决定、%d 条结果", n, m)
	}
	if r := tr.result(0); !r.Result.OK {
		t.Errorf("第一次调用应在预算内：%+v", r)
	}
	if r := tr.result(1); r.Result.OK || r.Result.Code != workertools.CodeDenied {
		t.Errorf("第二次调用应以 denied 结束：%+v", r)
	}
	if len(permits) != 2 || !permits[0].Allowed || permits[1].Allowed || permits[1].Reason != "tool budget exhausted" {
		t.Errorf("工具预算用完之后模型请求应以预算拒绝：%+v", permits)
	}
	if ix := toolInteraction(t, f, task.ID, "sdk-2"); ix.Consumed || ix.ExpireReason != model.ExpireBudget {
		t.Errorf("预算不足的授权应作废且不消费：%+v", ix)
	}
	if acts := toolActions(t, f, task.ID, model.ActionDenied); len(acts) != 1 || acts[0].CallID != "call-2" || acts[0].ResultCode != workertools.CodeDenied {
		t.Errorf("预算不足应记一条未执行的动作：%+v", acts)
	}
	b := bindingAt(t, f, task.ID)
	if b.UsedTool != 1 || b.WaitReason != model.WaitBudget || !b.Waiting() {
		t.Errorf("应停在等待追加预算，工具预算只用掉一份：%+v", b)
	}
	if f.hasEvent(task.ID, model.TaskPaused, "待核对") {
		t.Errorf("预算耗尽是确定的事实，不应记成待核对：%+v", f.events(task.ID))
	}
}

// TestManagedToolReplayReturnsStoredReceipt：同一个调用键再发一次（新请求号）是重放——不再预扣、不再写，
// 返回已存的回执（契约 10.5）。两次调用之间文件被外部改掉，回执仍是第一次写入时的版本。
func TestManagedToolReplayReturnsStoredReceipt(t *testing.T) {
	const prompt, session, content = "重放回执", "sess-replay", "第一版\n"
	tr := &toolTrace{}
	c := callCreate(1, "out/x.txt", content)
	var wd string
	replayed := false
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), session)
		case workerproto.TypeInput:
			sendApproval(t, h, session, c)
		case workerproto.TypeDecision:
			var d workerproto.DecisionBody
			if err := workerproto.DecodeBody(fr, &d); err != nil {
				t.Errorf("decision 帧不合法：%v", err)
				return
			}
			tr.addDecision(d)
			sendToolRequest(t, h, session, c, d.AuthorizationID)
		case workerproto.TypeToolResult:
			var r workerproto.ToolResultBody
			if err := workerproto.DecodeBody(fr, &r); err != nil {
				t.Errorf("tool.result 帧不合法：%v", err)
				return
			}
			tr.addResult(r)
			if !replayed {
				replayed = true
				// 外部把文件改了；同一个调用键（会话、回合、调用号）用新的请求号再发一次。
				if err := os.WriteFile(filepath.Join(wd, "out", "x.txt"), []byte("被外部改掉\n"), 0o644); err != nil {
					t.Errorf("改文件失败：%v", err)
				}
				c.req = "req-1-replay"
				sendToolRequest(t, h, session, c, tr.decision(0).AuthorizationID)
				return
			}
			hostEnd(t, h, startOf(t, h), session, workerproto.EndCompleted, 0)
		}
	})
	wd = f.workdir()
	task := submitWithPolicy(t, f, prompt, wd, policyOf(nil, []string{"out"}, []string{"out"}, nil))
	f.host(0)
	waitDone(t, f, prompt)

	if n, m := tr.counts(); n != 1 || m != 2 {
		t.Fatalf("应收到 1 条决定与 2 条结果，实际 %d 条决定、%d 条结果", n, m)
	}
	first, second := tr.result(0), tr.result(1)
	if !first.Result.OK || !second.Result.OK || second.Result.Version != sha256hex(content) ||
		!strings.Contains(second.Result.Summary, "重放已存回执") {
		t.Errorf("重放应返回已存的回执：%+v / %+v", first, second)
	}
	if b := bindingAt(t, f, task.ID); b.UsedTool != 1 {
		t.Errorf("重放不预扣：工具预算应只扣一份：%+v", b)
	}
	if acts := toolActions(t, f, task.ID); len(acts) != 1 {
		t.Errorf("重放不新建动作行：%+v", acts)
	}
	if got := readWorkFile(t, wd, "out/x.txt"); got != "被外部改掉\n" {
		t.Errorf("重放不应再写文件：%q", got)
	}
}
