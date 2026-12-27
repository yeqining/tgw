package scheduler

// 应用工具的关联失败、代次失效、工作根替换、收尾裁决与提交校验（契约 10.5、10.7、10.8、10.10）。

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/taskexec"
	"tgw/internal/workerproto"
	"tgw/internal/workertools"
)

// hasWorkerEvent 报告有没有一条指定种类、说明里含 substr 的受管执行事件。
func hasWorkerEvent(t *testing.T, f *managedFixture, id int64, kind, substr string) bool {
	t.Helper()
	for _, e := range workerEventsOf(t, f, id) {
		if e.Kind == kind && strings.Contains(e.Summary, substr) {
			return true
		}
	}
	return false
}

// workerEventLines 把受管执行事件排成「种类：说明」的几行（失败时用）。
func workerEventLines(t *testing.T, f *managedFixture, id int64) string {
	t.Helper()
	var b strings.Builder
	for _, e := range workerEventsOf(t, f, id) {
		fmt.Fprintf(&b, "\n  %s：%s", e.Kind, e.Summary)
	}
	return b.String()
}

// wantCorrelationStop 断言一次关联失败的后果：没有 tool.result、进程被终止、任务停在待核对、
// 有一条标明关联失败的 tool 事件（契约 10.5）。
func wantCorrelationStop(t *testing.T, f *managedFixture, prompt string, h *fakeHost, tr *toolTrace, id int64, why string) {
	t.Helper()
	f.waitState(prompt, model.TaskPaused)
	if _, results := tr.counts(); results != 0 {
		t.Errorf("%s：关联失败不应回 tool.result，实际回了 %d 条", why, results)
	}
	if !h.terminated() {
		t.Errorf("%s：关联失败应终止进程树", why)
	}
	if b := bindingAt(t, f, id); b.WaitReason != model.WaitReconcile {
		t.Errorf("%s：应停在待核对：%+v", why, b)
	}
	if !hasWorkerEvent(t, f, id, model.WorkerEventTool, "关联失败") {
		t.Errorf("%s：应有一条写明关联失败的 tool 事件：%+v", why, workerEventLines(t, f, id))
	}
	if acts := toolActions(t, f, id); len(acts) != 0 {
		t.Errorf("%s：关联失败不应留下动作：%+v", why, acts)
	}
}

// TestManagedToolRequestWithoutAuthorizationStopsRun：没有经过审批的 tool.request 不执行（契约 10.5）：
// TGW 不回 tool.result，按协议错误终止进程，任务转待核对。同一个用例保留 T505b 的预算闸门断言
// （model.reserve 得到真实许可，余额扣减一份）。
func TestManagedToolRequestWithoutAuthorizationStopsRun(t *testing.T) {
	const prompt, session = "没有授权的工具请求", "sess-x"
	var permit *workerproto.PermitBody
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), session)
		case workerproto.TypeInput:
			h.say(t, workerproto.TypeModelReserve, &workerproto.ReserveBody{
				RequestID: "reserve-1", OperationID: "op-1", SubmissionID: startOf(t, h).SubmissionID, Purpose: workerproto.PurposeInference,
			})
		case workerproto.TypeModelPermit:
			permit = &workerproto.PermitBody{}
			if err := workerproto.DecodeBody(fr, permit); err != nil {
				t.Errorf("model.permit 帧不合法：%v", err)
				return
			}
			// 没有经过审批（没有 interaction、没有授权号）就请求执行工具
			sendToolRequest(t, h, session, callRead(1, "inputs/a.txt"), "")
		}
	})
	task := f.submitManaged(prompt)
	h := f.host(0)
	f.waitState(prompt, model.TaskPaused)

	if permit == nil {
		t.Fatal("没有收到 model.permit：model.reserve 必须有应答")
	}
	if !permit.Allowed || permit.Reason != "" || permit.RequestID != "reserve-1" || permit.OperationID != "op-1" || permit.ReplyTo == 0 {
		t.Errorf("model.permit 应为许可并回显请求：%+v", permit)
	}
	if permit.Remaining != (workerproto.Budget{Model: 31, Tool: 64, Debug: 3}) {
		t.Errorf("model.permit.remaining 应是扣减之后的余额 31/64/3：%+v", permit.Remaining)
	}
	if st := startOf(t, h); st.Budget != (workerproto.Budget{Model: 32, Tool: 64, Debug: 3}) {
		t.Errorf("start.budget 应是这一轮的预算总额 32/64/3：%+v", st.Budget)
	}
	for _, fr := range h.sent() {
		if fr.Type == workerproto.TypeToolResult {
			t.Errorf("没有授权的工具请求不应得到 tool.result：%+v", fr)
		}
	}
	if !h.terminated() {
		t.Error("没有授权的工具请求应终止进程树")
	}
	if b := bindingAt(t, f, task.ID); b.WaitReason != model.WaitReconcile || b.UsedTool != 0 {
		t.Errorf("应停在待核对且不占工具预算：%+v", b)
	}
	if !hasWorkerEvent(t, f, task.ID, model.WorkerEventTool, "关联失败") {
		t.Errorf("应有一条写明关联失败的 tool 事件：%+v", workerEventLines(t, f, task.ID))
	}
	for _, e := range workerEventsOf(t, f, task.ID) {
		if e.Kind == model.WorkerEventInteraction || e.Kind == model.WorkerEventDecision {
			t.Errorf("没有审批就没有决定：%+v", e)
		}
	}
}

// TestManagedToolCorrelationFailuresStopRun：tool.request 与已登记的授权有任何一处对不上都是关联失败
// （契约 10.5 的表）：参数、授权号、回合、工具、会话、交互号。每一种都不回 tool.result、终止进程、转待核对。
func TestManagedToolCorrelationFailuresStopRun(t *testing.T) {
	cases := []struct {
		name   string
		tamper func(b *workerproto.ToolRequestBody)
	}{
		{"参数与授权不符", func(b *workerproto.ToolRequestBody) { b.Args = map[string]any{"path": "docs/b.md"} }},
		{"授权号不符", func(b *workerproto.ToolRequestBody) { b.AuthorizationID = "auth-x-9" }},
		{"回合不符", func(b *workerproto.ToolRequestBody) { b.TurnID = "turn-9" }},
		{"工具名不符", func(b *workerproto.ToolRequestBody) {
			b.Tool = workertools.ToolList
			b.Args = map[string]any{"path": "docs"}
		}},
		{"会话不符", func(b *workerproto.ToolRequestBody) { b.SessionID = "sess-other" }},
		{"交互号没有登记", func(b *workerproto.ToolRequestBody) { b.SDKInteractionID = "sdk-9" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const prompt, session = "关联失败", "sess-corr"
			tr := &toolTrace{}
			c := callRead(1, "docs/a.md")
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
					b := &workerproto.ToolRequestBody{RequestID: c.req, SessionID: session, TurnID: c.turn, CallID: c.call,
						SDKInteractionID: c.sdkID, AuthorizationID: d.AuthorizationID, Tool: c.tool, Args: c.args}
					tc.tamper(b)
					h.say(t, workerproto.TypeToolRequest, b)
				}
			})
			wd := f.workdir()
			writeWorkFile(t, wd, "docs/a.md", "a\n")
			writeWorkFile(t, wd, "docs/b.md", "b\n")
			task := submitWithPolicy(t, f, prompt, wd, nil)
			h := f.host(0)
			wantCorrelationStop(t, f, prompt, h, tr, task.ID, tc.name)
		})
	}
}

// TestManagedToolConsumedAuthorizationCannotBeReused：一份授权只消费一次（契约 10.5）——第一次调用成功之后，
// 用新的调用号再请求同一个工具（同一份授权）是关联失败，不执行第二次。
func TestManagedToolConsumedAuthorizationCannotBeReused(t *testing.T) {
	const prompt, session = "授权不能复用", "sess-reuse"
	tr := &toolTrace{}
	c := callRead(1, "docs/a.md")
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
			// 同一个调用键的重放是允许的（TestManagedToolReplayReturnsStoredReceipt）；这里是新的调用号。
			second := c
			second.call, second.req = "call-2", "req-2"
			sendToolRequest(t, h, session, second, tr.decision(0).AuthorizationID)
		}
	})
	wd := f.workdir()
	writeWorkFile(t, wd, "docs/a.md", "a\n")
	task := submitWithPolicy(t, f, prompt, wd, nil)
	h := f.host(0)
	f.waitState(prompt, model.TaskPaused)

	if _, results := tr.counts(); results != 1 {
		t.Errorf("应只有第一次调用得到 tool.result，实际 %d 条", results)
	}
	if r := tr.result(0); !r.Result.OK {
		t.Errorf("第一次调用应成功：%+v", r)
	}
	if !h.terminated() {
		t.Error("复用已消费的授权应终止进程")
	}
	if b := bindingAt(t, f, task.ID); b.WaitReason != model.WaitReconcile || b.UsedTool != 1 {
		t.Errorf("应停在待核对，工具预算只扣第一次：%+v", b)
	}
	if !hasWorkerEvent(t, f, task.ID, model.WorkerEventTool, "关联失败") {
		t.Errorf("应有一条写明关联失败的 tool 事件：%+v", workerEventLines(t, f, task.ID))
	}
}

// TestManagedToolAuthorizationFromPreviousGenerationIsRejected：上一代进程拿到的授权在这一代无效
// （契约 10.5：授权来自另一代进程）。第一代得到读工具的授权后崩溃，恢复后续接的第二代拿着那份授权请求执行，
// 是关联失败：终止进程、转待核对。
func TestManagedToolAuthorizationFromPreviousGenerationIsRejected(t *testing.T) {
	const prompt, session = "跨代授权", "sess-gen"
	c := callRead(1, "docs/a.md")
	var auth string
	gen1 := func(h *fakeHost, fr workerproto.Frame) {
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
			auth = d.AuthorizationID // 拿到授权，但还没发 tool.request 就「崩溃」了
		}
	}
	gen2 := func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			// 续接模式（resume）不再发 session 与 input：会话沿用上一代，宿主就绪后自己接着原回合做。
			hostReady(t, h)
			sendToolRequest(t, h, session, c, auth)
		}
	}
	f := newManaged(t, gen1)
	tr := &toolTrace{}
	n := 0
	f.start = func(spec taskexec.PipeSpec) (*fakeHost, hostScript) {
		h := newFakeHost(spec)
		n++
		if n == 1 {
			return h, gen1
		}
		return h, gen2
	}
	wd := f.workdir()
	writeWorkFile(t, wd, "docs/a.md", "a\n")
	task := submitWithPolicy(t, f, prompt, wd, nil)
	waitHost(t, func() bool { return hostSeen(f.host(0), workerproto.TypeDecision) }, "第一代收到决定")
	if auth == "" {
		t.Fatal("第一代没有拿到授权号")
	}
	crashManaged(t, f)
	recoverAfterCrash(t, f)
	h2 := f.host(1)
	waitHost(t, func() bool { return hostSeen(h2, workerproto.TypeStart) }, "第二代收到 start")
	if st := startOf(t, h2); st.Mode != workerproto.ModeResume || st.SessionID != session {
		t.Fatalf("恢复后应是续接模式、沿用会话：%+v", st)
	}
	assertGen2 := func() {
		f.waitState(prompt, model.TaskPaused)
		if !h2.terminated() {
			t.Error("跨代授权应终止进程")
		}
		if b := bindingAt(t, f, task.ID); b.WaitReason != model.WaitReconcile {
			t.Errorf("应停在待核对：%+v", b)
		}
		if !hasWorkerEvent(t, f, task.ID, model.WorkerEventTool, "另一代") {
			t.Errorf("应有一条写明授权来自另一代的 tool 事件：%+v", workerEventLines(t, f, task.ID))
		}
		if _, results := tr.counts(); results != 0 {
			t.Errorf("跨代授权不应得到 tool.result：%+v", tr.results)
		}
	}
	assertGen2()
}

// TestManagedToolRootReplacedStopsRun：工作根在启动之后被换掉（原目录改名、同名位置新建）——身份对不上，
// 不回 tool.result、终止进程、转待核对，事件写明工作根身份已变化（契约 10.7）。
func TestManagedToolRootReplacedStopsRun(t *testing.T) {
	const prompt, session = "工作根被替换", "sess-root"
	var wd string
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), session)
		case workerproto.TypeInput:
			if err := os.Rename(wd, wd+".moved"); err != nil {
				t.Errorf("挪走工作根失败：%v", err)
			}
			if err := os.Mkdir(wd, 0o755); err != nil {
				t.Errorf("新建同名位置失败：%v", err)
			}
			sendApproval(t, h, session, callRead(1, "docs/a.md"))
		}
	})
	wd = f.workdir()
	writeWorkFile(t, wd, "docs/a.md", "a\n")
	task := submitWithPolicy(t, f, prompt, wd, nil)
	h := f.host(0)
	f.waitState(prompt, model.TaskPaused)

	if !h.terminated() {
		t.Error("工作根身份变化应终止进程")
	}
	if b := bindingAt(t, f, task.ID); b.WaitReason != model.WaitReconcile || b.UsedTool != 0 {
		t.Errorf("应停在待核对且不执行工具：%+v", b)
	}
	if !hasWorkerEvent(t, f, task.ID, model.WorkerEventTool, "工作根身份已变化") {
		t.Errorf("事件应写明工作根身份已变化：%+v", workerEventLines(t, f, task.ID))
	}
	for _, e := range workerEventsOf(t, f, task.ID) {
		if e.Kind == model.WorkerEventDecision {
			t.Errorf("身份对不上时不应发出决定：%+v", e)
		}
	}
}

// leaveRunningWrite 模拟「进程在写入与回执之间消失」：直接留下一条 running 的写动作
// （意图已登记、授权已消费、回执没写）。真写的时候文件由进程写到一半，这里不写文件。
func leaveRunningWrite(t *testing.T, f *managedFixture, id int64, session string) {
	t.Helper()
	ctx := context.Background()
	wt, err := f.st.WorkerTaskTx(ctx, nil, id)
	if err != nil {
		t.Errorf("读运行态失败：%v", err)
		return
	}
	round := wt.ExecutionRound
	ixID := fmt.Sprintf("in-%d-1", id)
	auth := fmt.Sprintf("auth-%d-1", id)
	if err := f.st.InTx(ctx, func(tx *sql.Tx) error {
		if err := f.st.InsertWorkerInteractionTx(ctx, tx, &model.WorkerInteraction{
			TaskID: id, ExecutionRound: round, InteractionID: ixID, SDKInteractionID: "sdk-crash",
			SessionID: session, TurnID: "turn-1", RunID: "run-crash", Kind: workerproto.InteractionApproval,
			Tool: workertools.ToolCreate, ArgsDigest: "deadbeef", PolicyVersion: 1, Target: "out/x.txt",
			BeforeDigest: "absent", AfterDigest: sha256hex("x"), Decision: model.InteractApproveOnce,
			AuthorizationID: auth, DecisionAt: f.clock.Now(), Delivered: true, Consumed: true,
		}); err != nil {
			return err
		}
		return f.st.InsertWorkerActionTx(ctx, tx, &model.WorkerAction{
			TaskID: id, ExecutionRound: round, ScopeID: "scope-crash", SessionID: session, TurnID: "turn-1",
			CallID: "call-crash", InteractionID: ixID, AuthorizationID: auth, RunID: "run-crash", Generation: 1,
			Tool: workertools.ToolCreate, ArgsDigest: "deadbeef", PolicyVersion: 1, Target: "out/x.txt",
			Change: model.ChangeCreate, Status: model.ActionRunning, BeforeDigest: "absent",
			ExpectedDigest: sha256hex("x"),
		})
	}); err != nil {
		t.Errorf("留一条 running 的写动作失败：%v", err)
	}
}

// TestManagedToolUnknownWriteLeadsToReconcile：写动作停在 running（进程在写入与回执之间消失）——收尾时改成
// unknown，这一代不记成功，任务停在待核对（契约 10.8 第 5 条、10.10）。
func TestManagedToolUnknownWriteLeadsToReconcile(t *testing.T) {
	const prompt, session = "写入结果不明", "sess-unknown"
	var f *managedFixture
	f = newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), session)
		case workerproto.TypeInput:
			leaveRunningWrite(t, f, taskIDOfStart(t, h), session)
			hostEnd(t, h, startOf(t, h), session, workerproto.EndCompleted, 0)
		}
	})
	wd := f.workdir()
	writeWorkFile(t, wd, "docs/a.md", "a\n")
	task := submitWithPolicy(t, f, prompt, wd, policyOf(nil, []string{"out"}, []string{"out"}, nil))
	f.host(0)
	f.waitState(prompt, model.TaskPaused)

	if f.task(task.ID).State == model.TaskDone {
		t.Error("有结果不明的写入时不能记成功")
	}
	if b := bindingAt(t, f, task.ID); b.WaitReason != model.WaitReconcile {
		t.Errorf("应停在待核对：%+v", b)
	}
	acts := toolActions(t, f, task.ID, model.ActionUnknown)
	if len(acts) != 1 || acts[0].CallID != "call-crash" {
		t.Errorf("running 的写动作收尾时应改成 unknown：%+v", acts)
	}
	if !f.hasEvent(task.ID, model.TaskPaused, "动作结果不明") {
		t.Errorf("任务事件应写明有动作结果不明：%+v", f.events(task.ID))
	}
}

// TestManagedRecoverWithUnknownWriteParksAtReconcile：TGW 在有 running 的写动作时重启（进程已被回收、还没裁决）
// ——恢复时把这条动作改成 unknown，不按重启回排队，任务停在待核对，也不重启宿主（契约 10.8 第 5 条）。
func TestManagedRecoverWithUnknownWriteParksAtReconcile(t *testing.T) {
	const prompt, session = "重启时有写入不明", "sess-recover"
	var f *managedFixture
	f = newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), session)
		case workerproto.TypeInput:
			leaveRunningWrite(t, f, taskIDOfStart(t, h), session)
		}
	})
	wd := f.workdir()
	writeWorkFile(t, wd, "docs/a.md", "a\n")
	task := submitWithPolicy(t, f, prompt, wd, policyOf(nil, []string{"out"}, []string{"out"}, nil))
	waitHost(t, func() bool { return hostSeen(f.host(0), workerproto.TypeInput) }, "宿主收到指令")
	waitHost(t, func() bool { return len(toolActions(t, f, task.ID, model.ActionRunning)) == 1 }, "留下 running 的写动作")
	crashManaged(t, f)
	recoverAfterCrash(t, f)

	if got := f.task(task.ID); got.State != model.TaskPaused {
		t.Fatalf("有写入结果不明时恢复后应停在已暂停，实际 %s", got.State)
	}
	if n := f.hostCount(); n != 1 {
		t.Errorf("不应重启宿主（不能自动重做）：启动了 %d 个", n)
	}
	if b := bindingAt(t, f, task.ID); b.WaitReason != model.WaitReconcile {
		t.Errorf("应停在待核对：%+v", b)
	}
	if acts := toolActions(t, f, task.ID, model.ActionUnknown); len(acts) != 1 || acts[0].CallID != "call-crash" {
		t.Errorf("running 的写动作恢复时应改成 unknown：%+v", acts)
	}
	if !f.hasEvent(task.ID, model.TaskPaused, "工具动作结果不明") {
		t.Errorf("任务事件应写明有工具动作结果不明：%+v", f.events(task.ID))
	}
}

// TestManagedToolFailedWriteBlocksSuccessUntilResolved：失败没有按规则对应的后续成功回执时，引擎报告完成也不
// 算成功（停在待核对）；达到原要求的后续写回执消解前面的失败，完成记成功（契约 11.4）。
func TestManagedToolFailedWriteBlocksSuccessUntilResolved(t *testing.T) {
	const before, content = "别人的内容\n", "要写的内容\n"
	// 未消解：写前摘要不符的修改失败（预期写后摘要算不出来），之后换了摘要再改一次也不消解。
	t.Run("未消解", func(t *testing.T) {
		const prompt = "写失败未消解"
		tr := &toolTrace{}
		f := newManaged(t, toolHost(t, tr, "sess-fail", []toolCall{
			callPatch(1, "docs/a.md", strings.Repeat("0", 64), "b", "B2"),
			callPatch(2, "docs/a.md", sha256hex("a\nb\nc\n"), "b", "B2"),
		}))
		wd := f.workdir()
		writeWorkFile(t, wd, "docs/a.md", "a\nb\nc\n")
		task := submitWithPolicy(t, f, prompt, wd, policyOf([]string{"docs"}, []string{"docs"}, nil, []string{"docs"}))
		f.host(0)
		f.waitState(prompt, model.TaskPaused)

		r := tr.result(0)
		if r.Result.OK || r.Result.Code != workertools.CodeConflict {
			t.Fatalf("写前摘要不符应是声明的失败 conflict：%+v", r)
		}
		if !tr.result(1).Result.OK || readWorkFile(t, wd, "docs/a.md") != "a\nB2\nc\n" {
			t.Fatalf("第二次修改应成功：%+v", tr.result(1))
		}
		acts := toolActions(t, f, task.ID)
		if len(acts) != 2 || acts[0].Status != model.ActionFailed || acts[0].ExpectedDigest != "" || acts[1].Status != model.ActionConfirmed ||
			acts[0].ResolvedBy != "" || acts[1].ResolvedBy != "" {
			t.Fatalf("预期摘要算不出来的失败不能被别的参数的修改消解：%+v", acts)
		}
		if b := bindingAt(t, f, task.ID); b.WaitReason != model.WaitReconcile {
			t.Errorf("应停在待核对：%+v", b)
		}
		if !f.hasEvent(task.ID, model.TaskPaused, "未消解的工具失败") {
			t.Errorf("任务事件应写明有未消解的工具失败：%+v", f.events(task.ID))
		}
	})
	// 消解：新建因为文件已存在而失败（预期写后摘要是已知的），之后改用修改达到同样的内容。
	t.Run("同一目标达成原要求", func(t *testing.T) {
		const prompt = "写失败已消解"
		tr := &toolTrace{}
		f := newManaged(t, toolHost(t, tr, "sess-resolve", []toolCall{
			callCreate(1, "docs/a.md", content),
			callPatch(2, "docs/a.md", sha256hex(before), before, content),
		}))
		wd := f.workdir()
		writeWorkFile(t, wd, "docs/a.md", before)
		task := submitWithPolicy(t, f, prompt, wd, policyOf([]string{"docs"}, []string{"docs"}, []string{"docs"}, []string{"docs"}))
		f.host(0)
		waitDone(t, f, prompt)

		if r := tr.result(0); r.Result.OK || r.Result.Code != workertools.CodeConflict {
			t.Fatalf("已存在的目标应是 conflict：%+v", r)
		}
		if r := tr.result(1); !r.Result.OK || r.Result.Version != sha256hex(content) {
			t.Fatalf("第二次修改应成功并达到原内容：%+v", r)
		}
		if got := readWorkFile(t, wd, "docs/a.md"); got != content {
			t.Errorf("消解后的内容不对：%q", got)
		}
		acts := toolActions(t, f, task.ID)
		if len(acts) != 2 || acts[0].Status != model.ActionFailed || acts[0].ExpectedDigest != sha256hex(content) ||
			acts[1].Status != model.ActionConfirmed || acts[0].ResolvedBy != acts[1].SessionID+"/"+acts[1].TurnID+"/"+acts[1].CallID {
			t.Errorf("失败应保留并由后续成功回执消解：%+v", acts)
		}
	})
	// 写前摘要算不出来：修改因为写前摘要不符失败（预期写后摘要是空的），先把文件改回预期的写前版本，
	// 再用同样的参数重试成功即消解。
	t.Run("写前摘要算不出来时同参数重试成功", func(t *testing.T) {
		const stale, want = "x\nb\nc\n", "a\nb\nc\n"
		prompt := "写前摘要不符后重试"
		tr := &toolTrace{}
		f := newManaged(t, toolHost(t, tr, "sess-write-retry", []toolCall{
			callPatch(1, "docs/a.md", sha256hex(want), "a", "A2"),
			callPatch(2, "docs/a.md", sha256hex(stale), "x", "a"),
			callPatch(3, "docs/a.md", sha256hex(want), "a", "A2"),
		}))
		wd := f.workdir()
		writeWorkFile(t, wd, "docs/a.md", stale)
		task := submitWithPolicy(t, f, prompt, wd, policyOf([]string{"docs"}, []string{"docs"}, nil, []string{"docs"}))
		f.host(0)
		waitDone(t, f, prompt)

		acts := toolActions(t, f, task.ID)
		if len(acts) != 3 || acts[0].Status != model.ActionFailed || acts[0].ExpectedDigest != "" ||
			acts[0].ResolvedBy != acts[2].SessionID+"/"+acts[2].TurnID+"/"+acts[2].CallID || acts[2].Status != model.ActionConfirmed {
			t.Errorf("同参数的后续成功写应消解写前摘要不符的失败：%+v", acts)
		}
		if got := readWorkFile(t, wd, "docs/a.md"); got != "A2\nb\nc\n" {
			t.Errorf("重试后的内容不对：%q", got)
		}
	})
	// 读失败：文件当时不存在，之后建好并用同样的参数读成功即消解。
	t.Run("同参数重试成功", func(t *testing.T) {
		const prompt = "读失败已消解"
		tr := &toolTrace{}
		f := newManaged(t, toolHost(t, tr, "sess-read-resolve", []toolCall{
			callRead(1, "out/a.md"),
			callCreate(2, "out/a.md", content),
			callRead(3, "out/a.md"),
		}))
		wd := f.workdir()
		task := submitWithPolicy(t, f, prompt, wd, policyOf(nil, []string{"out"}, []string{"out"}, nil))
		f.host(0)
		waitDone(t, f, prompt)

		if r := tr.result(0); r.Result.OK || r.Result.Code != workertools.CodeMissing {
			t.Fatalf("读不存在的文件应是 missing：%+v", r)
		}
		acts := toolActions(t, f, task.ID)
		if len(acts) != 3 || acts[0].Status != model.ActionFailed || acts[0].ResolvedBy != acts[2].SessionID+"/"+acts[2].TurnID+"/"+acts[2].CallID ||
			acts[2].Status != model.ActionConfirmed {
			t.Errorf("读失败应由同参数的后续成功读取消解：%+v", acts)
		}
	})
}

// TestSubmitExecutionPolicyIsValidatedAndFrozen：提交时的策略校验与冻结（契约 10.7）——非受管 agent 带
// execution 拒绝；不合法的策略拒绝；带预授权目录必须回送摘要，不符是 409；受理事务按规范 JSON 冻结。
func TestSubmitExecutionPolicyIsValidatedAndFrozen(t *testing.T) {
	ctx := context.Background()
	// 非受管 agent 带 execution。
	ts := newTestSched(t)
	_, err := ts.sched.PrepareSubmit(ctx, store.TaskInput{Cwd: ts.workdir(), AgentID: &ts.agentID, UserPrompt: "x", NoSpec: true,
		Execution: &model.ExecutionPolicy{}})
	if se := asSubmitErr(err); se == nil || se.Code != "execution_not_supported" {
		t.Errorf("非受管 agent 带 execution 应是 execution_not_supported：%v", err)
	}

	f := newManaged(t, waitingScript(t))
	wd := f.workdir()
	bad := []struct {
		name string
		p    *model.ExecutionPolicy
	}{
		{"预授权目录不在可写范围内", policyOf(nil, []string{"docs"}, []string{"out"}, nil)},
		{"预授权目录不能是工作根", policyOf(nil, nil, []string{"."}, nil)},
		{"目录越界", policyOf([]string{"../x"}, nil, nil, nil)},
		{"排除目录", policyOf(nil, []string{".git"}, nil, nil)},
		{"没有项目的调试检查", &model.ExecutionPolicy{DebugCheckIDs: []string{"unit"}}},
		{"必交文件不在可写范围", &model.ExecutionPolicy{WriteRoots: []string{"docs"}, ReadRoots: []string{"docs"},
			RequiredFiles: []model.RequiredFile{{Path: "out/x.txt", Change: model.ChangeEither}}}},
		{"必交文件的变更类型不对", policyOf(nil, []string{"docs"}, nil, nil)},
	}
	bad[len(bad)-1].p.RequiredFiles = []model.RequiredFile{{Path: "docs/x.txt", Change: "append"}}
	for _, tc := range bad {
		_, err := f.sched.PrepareSubmit(ctx, store.TaskInput{Cwd: wd, AgentID: &f.agentID, UserPrompt: "x", NoSpec: true, Execution: tc.p})
		if se := asSubmitErr(err); se == nil || se.Code != "execution_invalid" {
			t.Errorf("%s：应是 execution_invalid，实际 %v", tc.name, err)
		}
	}

	// 带预授权目录的提交必须回送摘要。
	pre, err := workertools.NormalizePolicy(policyOf(nil, []string{"out"}, []string{"out"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	text, digest := pre.CanonicalJSON()
	in := SubmitInput{Cwd: wd, AgentID: &f.agentID, UserPrompt: "预授权", FullPrompt: "full", Execution: &pre}
	if _, err := f.sched.Submit(ctx, in); asSubmitErr(err) == nil || asSubmitErr(err).Code != "policy_digest_required" {
		t.Errorf("带预授权目录不回送摘要是 policy_digest_required：%v", err)
	}
	in.PolicyDigest = "sha256:" + strings.Repeat("0", 64)
	_, err = f.sched.Submit(ctx, in)
	if se := asSubmitErr(err); se == nil || se.Code != "policy_digest_mismatch" || se.Status != 409 {
		t.Errorf("摘要不符应是 409 policy_digest_mismatch：%v", err)
	}
	in.PolicyDigest = digest
	task, err := f.sched.Submit(ctx, in)
	if err != nil {
		t.Fatalf("回送正确摘要应受理：%v", err)
	}
	f.host(0)
	wt, err := f.st.WorkerTaskTx(ctx, nil, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.st.GetWorkerBindingTx(ctx, nil, task.ID, wt.ExecutionRound)
	if err != nil || b == nil {
		t.Fatalf("读冻结的绑定失败：%v", err)
	}
	cwd, _ := model.NormalizeCwd(wd)
	if b.Policy != text || b.PolicyDigest != digest || b.PolicyVersion != 1 || b.WorkRoot != cwd {
		t.Errorf("受理事务应冻结规范化策略与摘要：%+v", b)
	}
	// 决定用的策略与预览拿到的摘要是同一份：重新解析冻结文本得到同一个摘要。
	if p, err := workertools.ParsePolicy(b.Policy); err != nil || func() string { _, d := p.CanonicalJSON(); return d }() != digest {
		t.Errorf("冻结的策略应能解析回同一个摘要：%v", err)
	}
	// 受管任务不带 execution 时冻结默认策略（工作根可读可写、不预授权写入）。
	out, err := f.sched.PrepareSubmit(ctx, store.TaskInput{Cwd: wd, AgentID: &f.agentID, UserPrompt: "默认策略", NoSpec: true})
	if err != nil {
		t.Fatalf("不带 execution 的受管任务应通过校验：%v", err)
	}
	if out.Execution == nil || strings.Join(out.Execution.ReadRoots, ",") != "." || strings.Join(out.Execution.WriteRoots, ",") != "." ||
		len(out.Execution.CreateRoots) != 0 || len(out.Execution.ModifyRoots) != 0 {
		t.Errorf("默认策略应是工作根可读可写、不预授权写入：%+v", out.Execution)
	}
	if _, err := f.sched.Submit(ctx, out); err != nil {
		t.Fatalf("默认策略提交应受理：%v", err)
	}
}
