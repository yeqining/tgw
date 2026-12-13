package scheduler

// T157（提示词组装单元测试，对应 spec US5 场景 4 到 7、FR-128 到 FR-130、SC-108）
// 与 T161（规格文档在执行期间被修改的记录，对应 spec US5 场景 9）。

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/internal/store"
)

// TestBuildPromptOrderAndDefaultPoints 覆盖 US5 场景 4、5 与 SC-108：
// 最终提示词由三部分按序组成（模板、任务、规格文档路径），默认模板包含全部六个要件；
// 没有子 agent 配置时 {{subagent}} 展开为空、提示词里不出现任何关于子 agent 的指示。
func TestBuildPromptOrderAndDefaultPoints(t *testing.T) {
	specPath := `/work/specs/001-demo/spec.md`
	got := BuildPrompt(model.DefaultPromptTemplate, "实现任务调度器", specPath, false, false)

	// 六个要件（FR-128）
	for _, want := range []string{
		"已经休息",
		"不会再回复",
		"自主决策",
		"严格按照规格文档",
		"不要向我提问",
		"不要等待我的确认",
		"仔细小心",
		"任务非常重要",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("默认提示词缺少要件 %q：\n%s", want, got)
		}
	}

	// 三段按序组成：模板 < ## 任务 < ## 规格文档
	idxTpl := strings.Index(got, "【无人值守说明】")
	idxTask := strings.Index(got, "## 任务")
	idxUser := strings.Index(got, "实现任务调度器")
	idxSpec := strings.Index(got, "## 规格文档")
	idxPath := strings.Index(got, specPath)
	if idxTpl < 0 || idxTask <= idxTpl || idxUser <= idxTask || idxSpec <= idxUser || idxPath <= idxSpec {
		t.Errorf("提示词三段顺序不对（tpl=%d task=%d user=%d spec=%d path=%d）：\n%s",
			idxTpl, idxTask, idxUser, idxSpec, idxPath, got)
	}

	// 没有子 agent 配置时：占位符已展开为空，不出现任何子 agent 字样（US5 场景 5）
	if strings.Contains(got, "{{subagent}}") || strings.Contains(got, "子 agent") {
		t.Errorf("没有子 agent 配置时提示词不应含占位符或子 agent 指示：\n%s", got)
	}
}

// TestBuildPromptSubagentExpansion 覆盖 US5 场景 6、7：
// 配置了子 agent 时展开为两层核心指示（简单机械交给子 agent、父 agent 必须检查结果再继续）；
// 自定义模板不含 {{subagent}} 时原样使用、不强行插入。
func TestBuildPromptSubagentExpansion(t *testing.T) {
	specPath := `/work/specs/001-demo/spec.md`
	withSub := BuildPrompt(model.DefaultPromptTemplate, "批量重构模块", specPath, false, true)
	if strings.Contains(withSub, "{{subagent}}") {
		t.Errorf("{{subagent}} 占位符未展开：\n%s", withSub)
	}
	for _, want := range []string{"【关于子 agent】", "简单、机械的工作", "交给子 agent", "自己检查它的结果再继续", "不检查就不要采信"} {
		if !strings.Contains(withSub, want) {
			t.Errorf("配置子 agent 时缺少指示 %q：\n%s", want, withSub)
		}
	}

	// 自定义模板没有 {{subagent}} 占位符：无论 hasSubagent 为真还是假都原样使用，不强行插入（US5 场景 7）
	custom := "自定义无人值守模板，无占位符。"
	for _, hasSub := range []bool{false, true} {
		got := BuildPrompt(custom, "测试任务", specPath, false, hasSub)
		if !strings.HasPrefix(got, custom) {
			t.Errorf("hasSub=%v 应以自定义模板开头：\n%s", hasSub, got)
		}
		if strings.Contains(got, "子 agent") {
			t.Errorf("模板不含 {{subagent}} 时不应强行插入子 agent 指示（hasSub=%v）：\n%s", hasSub, got)
		}
	}
}

// TestBuildPromptNoSpecAndKeyMask 覆盖 --no-spec（US5 场景 8）与对外 Key 掩码（FR-130、FR-137、US5 场景 10）。
func TestBuildPromptNoSpecAndKeyMask(t *testing.T) {
	secret := "sk-tgw-0123456789abcdef0123456789abcdef01234567"
	got := BuildPrompt(
		"模板带密文 "+secret+" {{subagent}}",
		"描述里也有 "+secret,
		"/ignored/spec.md",
		true,
		false,
	)
	if strings.Contains(got, "## 规格文档") || strings.Contains(got, "/ignored/spec.md") {
		t.Errorf("noSpec=true 时不应包含规格文档段：\n%s", got)
	}
	if strings.Contains(got, secret) {
		t.Errorf("提示词里不应保留完整对外 Key：\n%s", got)
	}
	wantMasked := "sk-tgw-…4567"
	if strings.Count(got, wantMasked) != 2 {
		t.Errorf("模板与描述中的两处 Key 都应被掩码为 %q：\n%s", wantMasked, got)
	}
}

// TestPrepareSubmitSubagentAndTemplateIsolation 端到端验证 PrepareSubmit：
// 未配子 agent 档 vs 配了子 agent 档的占位符展开；以及修改模板后新任务用新模板、已受理任务不变（FR-129）。
func TestPrepareSubmitSubagentAndTemplateIsolation(t *testing.T) {
	ts := newTestSched(t)
	ctx := context.Background()
	cwd := ts.workdir()
	writeSpec(t, cwd, "specs/001-demo/spec.md")

	// 1. 默认 agent 未配子 agent 档：不含子 agent 指示
	in := store.TaskInput{Cwd: cwd, UserPrompt: "任务一"}
	outNoSub, err := ts.sched.PrepareSubmit(ctx, in)
	if err != nil {
		t.Fatalf("PrepareSubmit 失败：%v", err)
	}
	if strings.Contains(outNoSub.FullPrompt, "子 agent") {
		t.Errorf("未配置子 agent 档时不应含子 agent 指示：\n%s", outNoSub.FullPrompt)
	}

	// 2. 给 agent 加上子 agent 档：同一默认模板展开出子 agent 指示
	subGroup, err := ts.st.CreateGroup(ctx, store.GroupInput{ModelName: "sub-model"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ts.st.SetTierTx(ctx, nil, ts.agentID, model.TierSubagent, subGroup.ID); err != nil {
		t.Fatal(err)
	}
	outWithSub, err := ts.sched.PrepareSubmit(ctx, in)
	if err != nil {
		t.Fatalf("PrepareSubmit（有子 agent 档）失败：%v", err)
	}
	if !strings.Contains(outWithSub.FullPrompt, "【关于子 agent】") {
		t.Errorf("配置子 agent 档后应展开子 agent 指示：\n%s", outWithSub.FullPrompt)
	}

	// 3. 受理任务并修改模板：已受理任务不变，新受理任务用新模板
	ts.Start()
	first, err := ts.sched.Submit(ctx, outWithSub)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := ts.st.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.Schedule.PromptTemplate = "新版自定义模板：直接执行。"
	if err := ts.st.SetSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	outSecond, err := ts.sched.PrepareSubmit(ctx, store.TaskInput{Cwd: cwd, UserPrompt: "任务二"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := ts.sched.Submit(ctx, outSecond)
	if err != nil {
		t.Fatal(err)
	}
	if got := ts.task(first.ID).FullPrompt; got != outWithSub.FullPrompt {
		t.Errorf("已受理任务的提示词不应被修改模板影响")
	}
	if got := ts.task(second.ID).FullPrompt; !strings.HasPrefix(got, "新版自定义模板：直接执行。") {
		t.Errorf("修改模板后的新任务应用新模板：\n%s", got)
	}
}

// submitWithSpec 提交一个带规格文档的任务，FullPrompt 保持 "full:"+prompt 便于用假进程驱动。
func submitWithSpec(ts *testSched, prompt, cwd, specPath string) *model.Task {
	ts.t.Helper()
	var sp *string
	if specPath != "" {
		sp = &specPath
	}
	task, err := ts.sched.Submit(context.Background(), SubmitInput{
		Cwd: cwd, Priority: model.TaskMedium, AgentID: &ts.agentID,
		UserPrompt: prompt, FullPrompt: "full:" + prompt,
		SpecPath: sp, NoSpec: specPath == "",
	})
	if err != nil {
		ts.t.Fatalf("提交 %q 失败：%v", prompt, err)
	}
	ts.idsMu.Lock()
	ts.ids[prompt] = task.ID
	ts.idsMu.Unlock()
	return task
}

// TestSpecModifiedDetectedAcrossRuns 覆盖 T161（US5 场景 9）：
//   - 规格文档未修改时，spec_modified_at 为空且无修改事件；
//   - 执行期间修改规格文档后，再次开始新执行（重试/续接）时检测到修改并记录 spec_modified_at 与事件；
//   - 单次执行期间修改规格文档，收尾时同样能记录，且任务正常完成不被打断。
func TestSpecModifiedDetectedAcrossRuns(t *testing.T) {
	t.Run("跨执行修改：二次启动时发现并记录，且任务继续完成", func(t *testing.T) {
		ts := newTestSched(t)
		ts.Start()
		cwd := ts.workdir()
		specPath := writeSpec(t, cwd, "specs/001-a/spec.md")
		if err := ts.setSchedule(shortIntervals); err != nil {
			t.Fatal(err)
		}

		task := submitWithSpec(ts, "spec-mod-retry", cwd, specPath)
		ts.waitState("spec-mod-retry", model.TaskRunning)
		if ts.task(task.ID).SpecModifiedAt != nil {
			t.Fatal("前置：未修改规格文档时 spec_modified_at 应为空")
		}

		// 第一次执行因额度不足中断
		ts.quotaExit("spec-mod-retry")
		ts.waitState("spec-mod-retry", model.TaskWaitingQuota)

		// 等待额度期间修改规格文档（用 Chtimes 确定性改变 ModTime）
		if err := os.WriteFile(specPath, []byte("# spec v2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		newMT := time.Now().Add(5 * time.Minute)
		if err := os.Chtimes(specPath, newMT, newMT); err != nil {
			t.Fatal(err)
		}

		// 到点重试：第二次启动时发现规格文档被修改，记录时刻与事件，但任务照常启动并完成
		ts.advance(time.Minute)
		ts.Drain()
		ts.waitState("spec-mod-retry", model.TaskRunning)
		got := ts.task(task.ID)
		if got.SpecModifiedAt == nil || *got.SpecModifiedAt != ts.clock.Now() {
			t.Fatalf("二次启动时应记下发现修改的时刻 %d，得到 %v", ts.clock.Now(), got.SpecModifiedAt)
		}
		if !ts.hasEvent(task.ID, model.TaskQueued, "规格文档在执行期间被修改") {
			t.Errorf("应记录规格文档被修改的事件，得到 %+v", ts.events(task.ID))
		}
		ts.okExit("spec-mod-retry")
		ts.waitState("spec-mod-retry", model.TaskDone)
		// 没再修改：事件不应重复写入
		modEvents := 0
		for _, ev := range ts.events(task.ID) {
			if strings.Contains(ev.Reason, "规格文档在执行期间被修改") {
				modEvents++
			}
		}
		if modEvents != 1 {
			t.Errorf("只改了一次规格文档，应只有 1 条修改事件，得到 %d", modEvents)
		}
	})

	t.Run("单次执行中修改：收尾时发现并记录；未修改与 noSpec 不误报", func(t *testing.T) {
		ts := newTestSched(t)
		ts.Start()

		// 1. 单次执行期间修改
		cwd1 := ts.workdir()
		spec1 := writeSpec(t, cwd1, "specs/001-b/spec.md")
		t1 := submitWithSpec(ts, "spec-mod-single", cwd1, spec1)
		ts.waitState("spec-mod-single", model.TaskRunning)
		newMT := time.Now().Add(10 * time.Minute)
		if err := os.Chtimes(spec1, newMT, newMT); err != nil {
			t.Fatal(err)
		}
		ts.advance(15 * time.Second)
		ts.okExit("spec-mod-single")
		done1 := ts.waitState("spec-mod-single", model.TaskDone)
		if done1.SpecModifiedAt == nil || *done1.SpecModifiedAt != ts.clock.Now() {
			t.Errorf("单次执行中修改规格文档，完成时应记录修改时刻 %d，得到 %v", ts.clock.Now(), done1.SpecModifiedAt)
		}
		if !ts.hasEvent(t1.ID, model.TaskRunning, "规格文档在执行期间被修改") {
			t.Errorf("应在 running 阶段记下规格文档被修改事件，得到 %+v", ts.events(t1.ID))
		}

		// 2. 未修改：不误报
		cwd2 := ts.workdir()
		spec2 := writeSpec(t, cwd2, "specs/001-c/spec.md")
		t2 := submitWithSpec(ts, "spec-unmodified", cwd2, spec2)
		ts.waitState("spec-unmodified", model.TaskRunning)
		ts.okExit("spec-unmodified")
		done2 := ts.waitState("spec-unmodified", model.TaskDone)
		if done2.SpecModifiedAt != nil {
			t.Errorf("未修改规格文档时 spec_modified_at 应为空，得到 %d", *done2.SpecModifiedAt)
		}
		for _, ev := range ts.events(t2.ID) {
			if strings.Contains(ev.Reason, "规格文档") {
				t.Errorf("未修改时不应记规格文档修改事件：%+v", ev)
			}
		}

		// 3. noSpec：不检查
		t3 := submitWithSpec(ts, "spec-none", ts.workdir(), "")
		ts.waitState("spec-none", model.TaskRunning)
		ts.okExit("spec-none")
		if ts.waitState("spec-none", model.TaskDone).SpecModifiedAt != nil {
			t.Errorf("noSpec 任务 spec_modified_at 应为空（id=%d）", t3.ID)
		}
	})
}
