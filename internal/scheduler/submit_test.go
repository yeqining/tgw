package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tgw/internal/model"
	"tgw/internal/store"
)

// 本文件是受理校验的单元测试（tasks.md T120）：spec US2 的场景 1 到 7、9、10 与 FR-127。
// PrepareSubmit 是纯读的操作，所以这些用例都不必启动调度器。

// prepare 走一遍受理校验，返回补全后的输入与拒绝原因（被拒绝时 se 非 nil）。
func (ts *testSched) prepare(in store.TaskInput) (out store.TaskInput, se *SubmitError, err error) {
	ts.t.Helper()
	out, err = ts.sched.PrepareSubmit(context.Background(), in)
	if err != nil {
		se = asSubmitErr(err)
		if se == nil {
			ts.t.Fatalf("PrepareSubmit 返回了不带错误码的错误：%v", err)
		}
	}
	return out, se, nil
}

func (ts *testSched) baseInput() store.TaskInput {
	in := store.TaskInput{Cwd: ts.workdir(), UserPrompt: "实现规格里的 FR-101", NoSpec: true}
	return in
}

// wantReject 断言被拒绝，且错误码正确。
func (ts *testSched) wantReject(in store.TaskInput, code string) *SubmitError {
	ts.t.Helper()
	_, se, err := ts.prepare(in)
	if err != nil {
		ts.t.Fatalf("PrepareSubmit 失败：%v", err)
	}
	if se == nil {
		ts.t.Fatalf("应被拒绝（%s），却通过了", code)
	}
	if se.Code != code {
		ts.t.Fatalf("错误码应为 %s，得到 %s（%s）", code, se.Code, se.Message)
	}
	if se.Message == "" {
		ts.t.Errorf("拒绝原因应有一句给人看的说明")
	}
	return se
}

// writeSpec 在工作目录下写一份规格文档，rel 是相对工作目录的路径。
func writeSpec(t *testing.T, cwd, rel string) string {
	t.Helper()
	p := filepath.Join(cwd, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("# spec\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestSubmitDefaultPriorityAndAgent 覆盖 US2 场景 1（受理后是排队中）、2（不指定优先级为中）、
// 4（不指定 agent 用默认的）与 5（指定的高优先级保留）。
func TestSubmitDefaultPriorityAndAgent(t *testing.T) {
	ts := newTestSched(t)
	in, se, err := ts.prepare(ts.baseInput())
	if err != nil || se != nil {
		t.Fatalf("应通过：%v", err)
	}
	if in.Priority != model.TaskMedium {
		t.Errorf("不指定优先级时应为 medium，得到 %s", in.Priority)
	}
	if in.AgentID == nil || *in.AgentID != ts.agentID {
		t.Errorf("不指定 agent 时应用默认 agent（%d），得到 %v", ts.agentID, in.AgentID)
	}
	if !filepath.IsAbs(in.Cwd) {
		t.Errorf("cwd 应规范化为绝对路径，得到 %q", in.Cwd)
	}
	// 走完整个受理：任务进入排队中（场景 1）
	ts.Start()
	task, err := ts.sched.Submit(context.Background(), in)
	if err != nil {
		t.Fatalf("提交失败：%v", err)
	}
	if task.State != model.TaskQueued {
		t.Errorf("受理后应为 queued，得到 %s", task.State)
	}

	hi := ts.baseInput()
	hi.Priority = model.TaskHigh
	hi.UserPrompt = "高优先级的任务"
	if in, _, err = ts.prepare(hi); err != nil || in.Priority != model.TaskHigh {
		t.Errorf("指定 high 应保留：%v %s", err, in.Priority)
	}
}

// TestSubmitAgentUnavailable 覆盖 US2 场景 5：指定的 agent 不存在或未启用时拒绝，并列出当前可用的 agent。
func TestSubmitAgentUnavailable(t *testing.T) {
	ts := newTestSched(t)
	ctx := context.Background()
	// 再登记一个 agent 但不启用
	off, err := ts.st.CreateAgent(ctx, store.AgentInput{Kind: model.KindCodex, Name: "off", ExePath: "off.exe"})
	if err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]int64{"不存在": 9999, "未启用": off.ID} {
		in := ts.baseInput()
		in.AgentID = &id
		se := ts.wantReject(in, "agent_unavailable")
		agents, _ := se.Extra["agents"].([]agentRef)
		if len(agents) != 1 || agents[0].ID != ts.agentID || agents[0].Name != "fake" {
			t.Errorf("%s：应附带当前可用的 agent（只有 fake），得到 %v", name, se.Extra["agents"])
		}
	}
	// 任务不被创建
	if list, total, _ := ts.st.ListTasks(ctx, store.TaskFilter{IncludeOld: true}); total != 0 || len(list) != 0 {
		t.Errorf("被拒绝时不应创建任务，库里有 %d 个", total)
	}
}

// TestSubmitNoAgentEnabled 覆盖 US2 场景 9：没有任何 agent 已启用时拒绝，并提示先启用。
func TestSubmitNoAgentEnabled(t *testing.T) {
	ts := newTestSched(t)
	if err := ts.st.DisableAgent(context.Background(), ts.agentID); err != nil {
		t.Fatal(err)
	}
	se := ts.wantReject(ts.baseInput(), "no_agent_enabled")
	if !strings.Contains(se.Message, "启用") {
		t.Errorf("应提示先启用 agent：%s", se.Message)
	}
}

// TestSubmitCwdInvalid 覆盖 US2 场景 6：工作目录不存在或不是目录时拒绝。
func TestSubmitCwdInvalid(t *testing.T) {
	ts := newTestSched(t)
	missing := ts.baseInput()
	missing.Cwd = filepath.Join(ts.workdir(), "nope")
	ts.wantReject(missing, "cwd_invalid")

	notDir := ts.baseInput()
	notDir.Cwd = writeSpec(t, ts.workdir(), "afile")
	ts.wantReject(notDir, "cwd_invalid")

	empty := ts.baseInput()
	empty.Cwd = "   "
	ts.wantReject(empty, "cwd_invalid")
}

// TestSubmitPromptEmpty 覆盖合同 1.1：prompt 去掉首尾空白后为空时拒绝。
func TestSubmitPromptEmpty(t *testing.T) {
	ts := newTestSched(t)
	for _, p := range []string{"", "   \n\t"} {
		in := ts.baseInput()
		in.UserPrompt = p
		ts.wantReject(in, "prompt_empty")
	}
}

// TestSubmitSpecRequired 覆盖 US5 场景 1 到 3 与 FR-127：没有规格文档且未跳过 → 拒绝并附引导；
// 恰好一份 → 受理并记下路径；多份且未指定 → 拒绝并列出候选；指定后受理。
func TestSubmitSpecRequired(t *testing.T) {
	ts := newTestSched(t)

	// 场景 1：没有任何规格文档
	in := ts.baseInput()
	in.NoSpec = false
	se := ts.wantReject(in, "spec_missing")
	guide, _ := se.Extra["guide"].(string)
	if !strings.Contains(guide, "/speckit.specify") || !strings.Contains(guide, "--no-spec") {
		t.Errorf("应附带 spec kit 的生成指引与跳过的方法，得到 %q", guide)
	}
	if !strings.Contains(se.Message, "没有找到规格文档") {
		t.Errorf("原因应说明没找到规格文档：%s", se.Message)
	}

	// 跳过：受理，spec_path 为空、标记「无规格文档」，提示词没有第三段
	in.NoSpec = true
	out, _, err := ts.prepare(in)
	if err != nil {
		t.Fatalf("跳过规格文档应受理：%v", err)
	}
	if out.SpecPath != nil || !out.NoSpec {
		t.Errorf("跳过时 SpecPath 应为空、NoSpec 为真：%v %v", out.SpecPath, out.NoSpec)
	}
	if strings.Contains(out.FullPrompt, "## 规格文档") {
		t.Errorf("跳过时提示词不应有规格文档那一段：\n%s", out.FullPrompt)
	}

	// 场景 2：恰好一份
	cwd := ts.workdir()
	want := writeSpec(t, cwd, "specs/001-demo/spec.md")
	in = ts.baseInput()
	in.Cwd, in.NoSpec = cwd, false
	out, _, err = ts.prepare(in)
	if err != nil {
		t.Fatalf("恰好一份时应受理：%v", err)
	}
	if out.SpecPath == nil || *out.SpecPath != want {
		t.Errorf("应记下规格文档的绝对路径 %s，得到 %v", want, out.SpecPath)
	}
	if !strings.Contains(out.FullPrompt, "请严格按照这个规格文档完成任务："+want) {
		t.Errorf("提示词应引用规格文档的路径：\n%s", out.FullPrompt)
	}

	// 场景 3：多份且未指定
	other := writeSpec(t, cwd, "specs/002-other/spec.md")
	in = ts.baseInput()
	in.Cwd, in.NoSpec = cwd, false
	se = ts.wantReject(in, "spec_ambiguous")
	cands, _ := se.Extra["candidates"].([]string)
	if len(cands) != 2 || cands[0] != want || cands[1] != other {
		t.Errorf("应列出全部候选（升序），得到 %v", cands)
	}

	// 场景 3（后半）：指定后受理——相对路径按工作目录解析
	in.SpecPath = new(string)
	*in.SpecPath = "specs/002-other/spec.md"
	out, _, err = ts.prepare(in)
	if err != nil {
		t.Fatalf("指定规格文档后应受理：%v", err)
	}
	if out.SpecPath == nil || *out.SpecPath != other {
		t.Errorf("应用指定的那一份 %s，得到 %v", other, out.SpecPath)
	}

	// 指定的文件不存在
	in.SpecPath = new(string)
	*in.SpecPath = "specs/nope/spec.md"
	ts.wantReject(in, "spec_missing")
}

// TestFindSpec 是规格文档查找的表驱动用例（tasks.md T160 的纯函数部分）。
func TestFindSpec(t *testing.T) {
	build := func(rels ...string) string {
		cwd := t.TempDir()
		for _, r := range rels {
			writeSpec(t, cwd, r)
		}
		return cwd
	}
	cases := []struct {
		name     string
		cwd      string
		kind     SpecLookup
		cands    int
		lastElem string
	}{
		{name: "没有 specs 目录", cwd: t.TempDir(), kind: SpecMissing},
		{name: "specs 目录是空的", cwd: build(), kind: SpecMissing},
		{name: "只有别的文件名不算", cwd: build("specs/001-x/plan.md"), kind: SpecMissing},
		{name: "specs 根目录下的一份", cwd: build("specs/spec.md"), kind: SpecUnique, cands: 1, lastElem: "spec.md"},
		{name: "特性目录下的一份", cwd: build("specs/001-x/spec.md"), kind: SpecUnique, cands: 1},
		{name: "两份", cwd: build("specs/001-x/spec.md", "specs/002-y/spec.md"), kind: SpecAmbiguous, cands: 2},
		{name: "隐藏目录与 node_modules 里的不算", cwd: build("specs/001-x/spec.md", "specs/.git/spec.md", "specs/node_modules/pkg/spec.md"), kind: SpecUnique, cands: 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path, cands, kind, err := FindSpec(c.cwd)
			if err != nil {
				t.Fatal(err)
			}
			if kind != c.kind {
				t.Fatalf("结论应为 %v，得到 %v（候选 %v）", c.kind, kind, cands)
			}
			if len(cands) != c.cands {
				t.Errorf("候选应有 %d 个，得到 %v", c.cands, cands)
			}
			if kind == SpecUnique && path != cands[0] {
				t.Errorf("恰好一份时 path 应等于那个候选：%q vs %q", path, cands[0])
			}
			if kind == SpecAmbiguous && path != "" {
				t.Errorf("多份时不应给出唯一路径：%q", path)
			}
			for _, p := range cands {
				if !filepath.IsAbs(p) {
					t.Errorf("候选应是绝对路径：%q", p)
				}
			}
		})
	}
}

// TestSubmitFullPromptFixed 覆盖合同 1.1 与 FR-129：受理后 full_prompt 已固定，由三段组成；
// 之后修改模板不影响已受理的任务。
func TestSubmitFullPromptFixed(t *testing.T) {
	ts := newTestSched(t)
	ts.Start()
	cwd := ts.workdir()
	writeSpec(t, cwd, "specs/001-a/spec.md")
	in := ts.baseInput()
	in.Cwd, in.NoSpec = cwd, false
	task, err := ts.sched.Submit(context.Background(), mustPrepare(ts, in))
	if err != nil {
		t.Fatal(err)
	}
	fp := ts.task(task.ID).FullPrompt
	for _, want := range []string{"## 任务", "实现规格里的 FR-101", "## 规格文档"} {
		if !strings.Contains(fp, want) {
			t.Errorf("完整提示词应包含 %q：\n%s", want, fp)
		}
	}
	if strings.Index(fp, "## 任务") > strings.Index(fp, "## 规格文档") {
		t.Errorf("任务应在规格文档之前：\n%s", fp)
	}
	// 修改模板：之后受理的任务用新模板，已受理的不变
	settings, err := ts.st.GetSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	settings.Schedule.PromptTemplate = "新模板：自主完成。"
	if err := ts.st.SetSettings(context.Background(), settings); err != nil {
		t.Fatal(err)
	}
	in2 := ts.baseInput()
	in2.UserPrompt = "第二个任务"
	task2, err := ts.sched.Submit(context.Background(), mustPrepare(ts, in2))
	if err != nil {
		t.Fatal(err)
	}
	if fp2 := ts.task(task2.ID).FullPrompt; !strings.HasPrefix(fp2, "新模板：自主完成。") {
		t.Errorf("修改模板后受理的任务应用新模板：\n%s", fp2)
	}
	if got := ts.task(task.ID).FullPrompt; got != fp {
		t.Errorf("已受理的任务的提示词不应改变：\n%s", got)
	}
}

func mustPrepare(ts *testSched, in store.TaskInput) store.TaskInput {
	ts.t.Helper()
	out, err := ts.sched.PrepareSubmit(context.Background(), in)
	if err != nil {
		ts.t.Fatalf("PrepareSubmit 失败：%v", err)
	}
	return out
}
