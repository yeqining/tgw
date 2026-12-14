package integration

// 任务的查看接口（tasks.md T147；contracts/dashboard-api.md 1.2 到 1.4 节与第 4 节）。
// 全部走真实 HTTP。任务经 POST /api/tasks 受理（与看板、命令行同一条路径），再从接口读回来核对。

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/tools/fakeupstream/fakeupstream"
)

// apiErr 是看板接口的错误体（v0.1 契约第 11 节）。guide 与 candidates 是文本，agents 要看结构。
type apiErr struct {
	Error struct {
		Code       string   `json:"code"`
		Message    string   `json:"message"`
		Guide      string   `json:"guide"`
		Candidates []string `json:"candidates"`
		Agents     []struct {
			ID int64 `json:"id"`
		} `json:"agents"`
	} `json:"error"`
}

func decodeErr(t *testing.T, r Resp) apiErr {
	t.Helper()
	var e apiErr
	if err := json.Unmarshal(r.Body, &e); err != nil {
		t.Fatalf("错误响应不是 JSON（status=%d）：%s", r.Status, r.Body)
	}
	return e
}

// taskJSON 是任务对象里本文件用到的字段（contracts 1.2、1.4 节）。
type taskJSON struct {
	ID         int64                   `json:"id"`
	Title      string                  `json:"title"`
	Cwd        string                  `json:"cwd"`
	Priority   model.TaskPriority      `json:"priority"`
	Effective  model.TaskPriority      `json:"effectivePriority"`
	State      model.TaskState         `json:"state"`
	StateSince int64                   `json:"stateSince"`
	Agent      *struct{ ID int64 }     `json:"agent"`
	SpecPath   *string                 `json:"specPath"`
	NoSpec     bool                    `json:"noSpec"`
	UserPrompt string                  `json:"userPrompt"`
	FullPrompt string                  `json:"fullPrompt"`
	Runs       []model.TaskRun         `json:"runs"`
	Events     []model.TaskEvent       `json:"events"`
	OutputTail string                  `json:"outputTail"`
	CurrentRun *struct{ RunID string } `json:"currentRun"`
	YieldingTo *int64                  `json:"yieldingTo"`
	SessionID  *string                 `json:"sessionId"`
}

type taskList struct {
	Items    []taskJSON `json:"items"`
	Total    int        `json:"total"`
	Page     int        `json:"page"`
	PageSize int        `json:"pageSize"`
}

func listTasks(t *testing.T, e *Env, query string) taskList {
	t.Helper()
	r := e.API(http.MethodGet, "/api/tasks"+query, nil)
	e.wants(r, http.StatusOK, "读任务列表 "+query)
	var l taskList
	e.decode(r, &l)
	return l
}

func getTask(t *testing.T, e *Env, id int64, query string) taskJSON {
	t.Helper()
	r := e.API(http.MethodGet, "/api/tasks/"+itoa(id)+query, nil)
	e.wants(r, http.StatusOK, "读任务详情 "+query)
	var v taskJSON
	e.decode(r, &v)
	return v
}

// ids 取列表里任务的编号。
func ids(l taskList) []int64 {
	out := make([]int64, 0, len(l.Items))
	for _, it := range l.Items {
		out = append(out, it.ID)
	}
	return out
}

func sameInt64s(a, b []int64) bool {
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

// specEnv 建一个带上游、token group 与假 agent 的环境，返回环境、agent 编号与假上游。
func specEnv(t *testing.T, agentScript string) (*SchedEnv, int64, *Fake) {
	t.Helper()
	se := NewSched(t)
	up := se.FakeUpstream("u", fakeupstream.ProtoOpenAI)
	uid := se.AddUpstream("u", up.URL(), model.ProtocolOpenAI, modelFake)
	gid := se.AddGroup(modelFake, Member{Upstream: uid, Model: modelFake})
	agentID := se.AddFakeAgent(gid, FakeAgentOptions{Script: agentScript})
	return se, agentID, up
}

// makeSpec 在工作目录下写一份规格文档，返回工作目录。
func makeSpec(t *testing.T, rel string) string {
	t.Helper()
	cwd := filepath.Join(t.TempDir(), "work")
	full := filepath.Join(cwd, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("# 规格\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return cwd
}

// submitReq 发 POST /api/tasks 并返回响应。
func (se *SchedEnv) submitReq(body map[string]any) Resp {
	return se.API(http.MethodPost, "/api/tasks", body)
}

// postTask 经接口受理一个带规格文档的任务：每个任务各用一个工作目录。extra 里的键覆盖默认值。
func postTask(t *testing.T, se *SchedEnv, prompt string, extra ...map[string]any) taskJSON {
	t.Helper()
	body := map[string]any{"cwd": makeSpec(t, "specs/001-x/spec.md"), "prompt": prompt}
	for _, m := range extra {
		for k, v := range m {
			body[k] = v
		}
	}
	r := se.submitReq(body)
	se.wants(r, http.StatusAccepted, "提交任务 "+prompt)
	var v taskJSON
	se.decode(r, &v)
	return v
}

// TestV2TaskAPISubmitRejected：受理被拒绝的六种情形（contracts 1.1 节）与错误体里附带的数据。
func TestV2TaskAPISubmitRejected(t *testing.T) {
	se, agentID, _ := specEnv(t, script(map[string]any{"exit": 0}))
	bare := se.workdir() // 没有规格文档的目录

	// 没有规格文档且未跳过：spec_missing，附带引导
	r := se.submitReq(map[string]any{"cwd": bare, "prompt": "做点事"})
	se.wants(r, http.StatusUnprocessableEntity, "没有规格文档")
	if e := decodeErr(t, r); e.Error.Code != "spec_missing" || !strings.Contains(e.Error.Guide, "speckit.specify") {
		t.Errorf("应是 spec_missing 并附带引导：%s", r.Body)
	}

	// 多份规格文档且未指定：spec_ambiguous，附带候选（升序）
	multi := se.workdir()
	for _, rel := range []string{"specs/002-b/spec.md", "specs/001-a/spec.md"} {
		full := filepath.Join(multi, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("# 规格\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r = se.submitReq(map[string]any{"cwd": multi, "prompt": "做点事"})
	se.wants(r, http.StatusUnprocessableEntity, "多份规格文档")
	if e := decodeErr(t, r); e.Error.Code != "spec_ambiguous" || len(e.Error.Candidates) != 2 ||
		!strings.Contains(e.Error.Candidates[0], "001-a") || !strings.Contains(e.Error.Candidates[1], "002-b") {
		t.Errorf("应是 spec_ambiguous 并附带升序的候选：%s", r.Body)
	}

	// 指定的 agent 不存在：agent_unavailable，附带可用的 agent
	r = se.submitReq(map[string]any{"cwd": bare, "prompt": "做点事", "noSpec": true, "agentId": 9999})
	se.wants(r, http.StatusUnprocessableEntity, "指定不存在的 agent")
	if e := decodeErr(t, r); e.Error.Code != "agent_unavailable" || len(e.Error.Agents) != 1 || e.Error.Agents[0].ID != agentID {
		t.Errorf("应是 agent_unavailable 并附带可用 agent：%s", r.Body)
	}

	// 工作目录不存在：cwd_invalid
	r = se.submitReq(map[string]any{"cwd": filepath.Join(bare, "nope"), "prompt": "做点事", "noSpec": true})
	se.wants(r, http.StatusUnprocessableEntity, "工作目录不存在")
	if e := decodeErr(t, r); e.Error.Code != "cwd_invalid" {
		t.Errorf("应是 cwd_invalid：%s", r.Body)
	}

	// 任务描述为空：prompt_empty
	r = se.submitReq(map[string]any{"cwd": bare, "prompt": "   \n ", "noSpec": true})
	se.wants(r, http.StatusUnprocessableEntity, "任务描述为空")
	if e := decodeErr(t, r); e.Error.Code != "prompt_empty" {
		t.Errorf("应是 prompt_empty：%s", r.Body)
	}

	// 校验顺序：没有任何 agent 已启用时，即使别处也不满足也先报 no_agent_enabled。
	// 停用走接口（与看板相同），不直接改表。
	se.wants(se.API(http.MethodPost, "/api/agents/"+itoa(agentID)+"/disable", nil), http.StatusOK, "停用 agent")
	r = se.submitReq(map[string]any{"cwd": filepath.Join(bare, "nope"), "prompt": "", "noSpec": true})
	se.wants(r, http.StatusUnprocessableEntity, "没有已启用的 agent")
	if e := decodeErr(t, r); e.Error.Code != "no_agent_enabled" {
		t.Errorf("应是 no_agent_enabled：%s", r.Body)
	}

	// 请求体不是合法 JSON：400 bad_json
	raw := se.Raw(http.MethodPost, "/api/tasks", "", []byte("{not json"), map[string]string{"X-TGW-Session": se.Token})
	if raw.Status != http.StatusBadRequest {
		t.Errorf("非法 JSON 应返回 400，得到 %d %s", raw.Status, raw.Body)
	}
	// 被拒绝的提交一个也没有落库
	if l := listTasks(t, se.Env, "?includeFinished=true"); l.Total != 0 {
		t.Errorf("被拒绝的提交不应留下任务，现有 %d 个", l.Total)
	}
}

// TestV2TaskAPISubmitAccepted：受理成功返回 202 与任务对象，默认值与规范化都体现在对象上（contracts 1.1、1.2 节）。
func TestV2TaskAPISubmitAccepted(t *testing.T) {
	se, agentID, _ := specEnv(t, script(map[string]any{"sleepMs": 800}, map[string]any{"exit": 0}))
	se.SetSchedule(shortIntervals)

	// 可选项都不填：工作目录规范化为绝对路径、优先级默认 medium、用默认 agent、标题取描述第一行
	v := postTask(t, se, "实现 FR-101\n第二行")
	if v.State != model.TaskQueued || v.Priority != model.TaskMedium || v.Effective != model.TaskMedium {
		t.Errorf("受理后应是排队、默认 medium：%s / %s / %s", v.State, v.Priority, v.Effective)
	}
	if v.Title != "实现 FR-101" {
		t.Errorf("标题应取描述第一行，得到 %q", v.Title)
	}
	if !filepath.IsAbs(v.Cwd) {
		t.Errorf("工作目录应是绝对路径，得到 %q", v.Cwd)
	}
	if v.Agent == nil || v.Agent.ID != agentID {
		t.Errorf("应使用默认 agent（第一个已启用的），得到 %+v", v.Agent)
	}
	if v.SpecPath == nil || !strings.Contains(*v.SpecPath, "001-x") {
		t.Errorf("应记录规格文档的路径，得到 %v", v.SpecPath)
	}
	if v.NoSpec {
		t.Error("找到规格文档时不应标记「无规格文档」")
	}

	// 指定优先级、指定 agent、跳过规格文档：没有规格文档路径
	v2 := postTask(t, se, "跳过规格文档的任务", map[string]any{"priority": "high", "agentId": agentID, "noSpec": true, "cwd": se.workdir()})
	if v2.Priority != model.TaskHigh || !v2.NoSpec || v2.SpecPath != nil {
		t.Errorf("跳过规格文档：应标记 noSpec 且没有路径：%+v", v2)
	}

	// 指定规格文档（相对路径按工作目录解析）
	v3 := postTask(t, se, "指定规格文档", map[string]any{"specPath": "specs/001-x/spec.md"})
	if v3.SpecPath == nil || !samePath(*v3.SpecPath, filepath.Join(v3.Cwd, "specs", "001-x", "spec.md")) {
		t.Errorf("指定的规格文档应解析成绝对路径，得到 %v", v3.SpecPath)
	}
	// 指定的文件不存在：spec_missing
	r := se.submitReq(map[string]any{"cwd": se.workdir(), "prompt": "x", "specPath": "specs/nope/spec.md"})
	se.wants(r, http.StatusUnprocessableEntity, "指定的规格文档不存在")
	if e := decodeErr(t, r); e.Error.Code != "spec_missing" {
		t.Errorf("指定的规格文档不存在应是 spec_missing：%s", r.Body)
	}

	// 执行位被第一个任务占着时（假 agent 挂住 800 毫秒），详情里看得到当前这次执行
	running := se.WaitState(v.ID, model.TaskRunning)
	_ = running
	d := getTask(t, se.Env, v.ID, "")
	if d.State != model.TaskRunning || d.CurrentRun == nil || d.CurrentRun.RunID == "" {
		t.Errorf("执行中的任务应带 currentRun：%s / %+v", d.State, d.CurrentRun)
	}
	// 已结束的执行不在列表对象里带执行信息（currentRun 为空）
	se.WaitState(v.ID, model.TaskDone)
	if d = getTask(t, se.Env, v.ID, ""); d.CurrentRun != nil {
		t.Errorf("结束后 currentRun 应为空，得到 %+v", d.CurrentRun)
	}
	se.WaitState(v2.ID, model.TaskDone)
	se.WaitState(v3.ID, model.TaskDone)
}

// TestV2TaskAPIDetail：任务详情（contracts 1.4 节）——执行列表、事件历史、输出末尾、tailLines 上限、掩码。
func TestV2TaskAPIDetail(t *testing.T) {
	// 假 agent 打印 30 行（其中一行是结构上合法的假 Key，测试现场拼出来，不是真实凭据）
	steps := []map[string]any{{"session": "sess-detail"}}
	for i := 1; i <= 30; i++ {
		line := "line-" + itoa(int64(i))
		if i == 7 {
			line += " token=" + fakeKeyPlaintext()
		}
		steps = append(steps, map[string]any{"print": line})
	}
	steps = append(steps, map[string]any{"exit": 0})
	se, _, _ := specEnv(t, script(steps...))
	v := postTask(t, se, "看详情")
	se.WaitState(v.ID, model.TaskDone)

	d := getTask(t, se.Env, v.ID, "")
	if d.UserPrompt != "看详情" || d.State != model.TaskDone {
		t.Errorf("详情应带任务描述：%q / %s", d.UserPrompt, d.State)
	}
	if len(d.Runs) != 1 || d.Runs[0].RunID == "" || d.Runs[0].Seq != 1 || d.Runs[0].FinishedAt == nil ||
		d.Runs[0].EndReason != model.RunSuccess {
		t.Errorf("执行记录不对：%+v", d.Runs)
	}
	// 执行记录里不带输出末尾（输出只在顶层的 outputTail 里，一份）
	for _, run := range d.Runs {
		if run.OutputTail != "" {
			t.Error("执行记录不应再带一份输出")
		}
	}
	// 事件历史：受理 → 执行中 → 已完成
	var states []model.TaskState
	for _, ev := range d.Events {
		states = append(states, ev.ToState)
	}
	if got, want := joinStates(states), "queued>running>done"; got != want {
		t.Errorf("事件历史应为 %s，得到 %s", want, got)
	}
	// 输出末尾：这次执行的输出不超过 200 行，默认全部返回；Key 已掩码（FR-137，SC-109）
	if !containsLine(d.OutputTail, "line-30") || !containsLine(d.OutputTail, "line-1") {
		t.Errorf("输出末尾应含全部行，得到 %q", d.OutputTail)
	}
	if strings.Contains(d.OutputTail, fakeKeyPlaintext()) || !strings.Contains(d.OutputTail, "sk-tgw-…") {
		t.Errorf("输出末尾里的 Key 应已掩码：%q", d.OutputTail)
	}
	// tailLines=5 只取最后 5 行
	if d5 := getTask(t, se.Env, v.ID, "?tailLines=5"); !containsLine(d5.OutputTail, "line-30") || containsLine(d5.OutputTail, "line-25") {
		t.Errorf("tailLines=5 应只取最后 5 行，得到 %q", d5.OutputTail)
	}
	// tailLines 超过上限按 2000 算，不报错
	if dMax := getTask(t, se.Env, v.ID, "?tailLines=99999"); !containsLine(dMax.OutputTail, "line-1") {
		t.Errorf("tailLines 超过上限应按 2000 算，得到 %q", dMax.OutputTail)
	}
	// 不存在的任务：404
	se.wants(se.API(http.MethodGet, "/api/tasks/999999", nil), http.StatusNotFound, "读不存在的任务")
	// id 不是数字：400 bad_id
	se.wants(se.API(http.MethodGet, "/api/tasks/abc", nil), http.StatusBadRequest, "id 不是数字")

	// 完整提示词（FR-130）：由三部分组成——无人值守说明、任务、规格文档的引用
	p := se.API(http.MethodGet, "/api/tasks/"+itoa(v.ID)+"/prompt", nil)
	se.wants(p, http.StatusOK, "读完整提示词")
	var prompt struct {
		ID         int64  `json:"id"`
		FullPrompt string `json:"fullPrompt"`
	}
	se.decode(p, &prompt)
	for _, want := range []string{"【无人值守说明】", "## 任务", "看详情", "## 规格文档", *v.SpecPath} {
		if !strings.Contains(prompt.FullPrompt, want) {
			t.Errorf("完整提示词应含 %q：%q", want, prompt.FullPrompt)
		}
	}
	if strings.Contains(prompt.FullPrompt, "子 agent") {
		t.Errorf("没有配置子 agent 时提示词里不应有子 agent 指示：%q", prompt.FullPrompt)
	}

	// 任务描述里粘贴了 Key：落库前掩码，详情与提示词接口都读不到明文（SC-109）
	kv := postTask(t, se, "用这个 Key："+fakeKeyPlaintext())
	se.WaitState(kv.ID, model.TaskDone)
	kd := getTask(t, se.Env, kv.ID, "")
	if strings.Contains(kd.UserPrompt+kd.FullPrompt+kd.Title, fakeKeyPlaintext()) {
		t.Errorf("任务描述里的 Key 应已掩码：%q / %q", kd.Title, kd.UserPrompt)
	}
	if !strings.Contains(kd.FullPrompt, "sk-tgw-…") {
		t.Errorf("掩码应保留可辨认的形式：%q", kd.FullPrompt)
	}

	// 刚受理、还没被执行的任务没有任何执行记录：runs 与 events 必须是数组而不是 null（contracts 1.4 节）。
	// 看板详情直接读 runs.length，拿到 null 会让整页崩溃。断言针对原始响应体——解码成切片后
	// null 与 [] 都是 nil，区分不出来。全部暂停，保证任务停在排队中。
	se.SetScheduleViaAPI(func(s *model.ScheduleSettings) { s.PauseAll = true })
	fresh := postTask(t, se, "尚未执行的任务")
	raw := se.API(http.MethodGet, "/api/tasks/"+itoa(fresh.ID), nil)
	se.wants(raw, http.StatusOK, "读尚未执行的任务详情")
	if strings.Contains(string(raw.Body), `"runs":null`) || strings.Contains(string(raw.Body), `"events":null`) {
		t.Errorf("没有执行记录时 runs 与 events 应是空数组，而不是 null：%s", raw.Body)
	}
	if !strings.Contains(string(raw.Body), `"runs":[]`) {
		t.Errorf("尚未执行的任务 runs 应为空数组：%s", raw.Body)
	}
}

// fakeKeyPlaintext 拼出一个结构上合法的对外 Key 明文（sk-tgw- 加 40 位十六进制），只用于验证掩码。
// 它不是任何真实凭据：TGW 的 Key 由加密的随机数生成，这串字符不会被签发。
func fakeKeyPlaintext() string {
	return "sk-tgw-" + strings.Repeat("0123456789abcdef", 2) + "01234567"
}

// TestV2TaskAPINoKeyLeak 对应 spec SC-109（tasks.md T147 的最后几条）：全部任务相关的响应里不出现
// 对外 Key 的明文。用的是 agent 的**真实** Key（解密留存的那一把）——它由生产代码签发、形态真实，
// 经环境变量交给 agent 进程，是被打印出来的现实风险所在。任务描述的第一行就放上它，标题也会含它。
// 断言针对每个接口的**原始响应体**，不经过任何解码与字段挑选，免得漏掉某个字段。
func TestV2TaskAPINoKeyLeak(t *testing.T) {
	se, agentID, _ := specEnv(t, script(map[string]any{"exit": 0}))
	key := se.agentKeyOf(agentID)
	if !strings.HasPrefix(key, "sk-tgw-") || len(key) != len("sk-tgw-")+40 {
		t.Fatalf("agent 的 Key 形态不对，测试前提不成立：%q", key)
	}
	v := postTask(t, se, "Key 是 "+key+" 请勿外传\n第二行", map[string]any{"priority": "high"})

	// 各状态下的响应都要干净：排队中（全部暂停）→ 执行中 → 已完成
	se.SetScheduleViaAPI(func(s *model.ScheduleSettings) { s.PauseAll = true })
	se.Drain()
	check := func(what string) {
		t.Helper()
		paths := []string{
			"/api/tasks", "/api/tasks?includeFinished=true", "/api/tasks?state=queued&state=running&state=done",
			"/api/tasks?state=paused", "/api/tasks?q=Key",
			"/api/tasks/" + itoa(v.ID), "/api/tasks/" + itoa(v.ID) + "?tailLines=2000",
			"/api/tasks/" + itoa(v.ID) + "/prompt",
			"/api/tasks/cwds", "/api/agents", "/api/agents/" + itoa(agentID),
			"/api/events", "/api/overview",
		}
		for _, p := range paths {
			r := se.API(http.MethodGet, p, nil)
			if r.Status != http.StatusOK {
				t.Errorf("%s：%s 应返回 200，得到 %d %s", what, p, r.Status, r.Body)
				continue
			}
			if strings.Contains(string(r.Body), key) {
				t.Errorf("%s：%s 的响应里出现了 Key 明文", what, p)
			}
		}
	}
	check("排队中")
	// 对它做一次操作，操作接口的响应体同样是任务对象
	r := se.API(http.MethodPatch, "/api/tasks/"+itoa(v.ID), map[string]any{"priority": "medium"})
	if r.Status != http.StatusAccepted || strings.Contains(string(r.Body), key) {
		t.Errorf("改优先级应返回 202 且响应里没有 Key 明文：status=%d body=%s", r.Status, r.Body)
	}
	check("改优先级后")

	se.SetScheduleViaAPI(func(s *model.ScheduleSettings) { s.PauseAll = false })
	se.WaitState(v.ID, model.TaskDone)
	check("完成后")

	// 库里也没有：直接读 tasks 表的三个文本列
	var title, userPrompt, fullPrompt string
	if err := se.Store.DB().QueryRow("SELECT title, user_prompt, full_prompt FROM tasks WHERE id = ?", v.ID).
		Scan(&title, &userPrompt, &fullPrompt); err != nil {
		t.Fatal(err)
	}
	for col, got := range map[string]string{"title": title, "user_prompt": userPrompt, "full_prompt": fullPrompt} {
		if strings.Contains(got, key) {
			t.Errorf("库里的 %s 留下了 Key 明文：%q", col, got)
		}
	}
	// 掩码保留了可辨认的形式（前缀、省略号、末 4 位），使用者仍能认出这里是哪一把 Key
	if !strings.Contains(userPrompt, "sk-tgw-…"+key[len(key)-4:]) {
		t.Errorf("掩码应保留前缀与末 4 位：%q", userPrompt)
	}
}

// TestV2ScheduleSettings：调度设置经设置接口读写（contracts 第 3 节；tasks.md T150）。
// 保存语义沿用 v0.1：请求体里给了 schedule 就整体替换它，没给就保持不变。
func TestV2ScheduleSettings(t *testing.T) {
	se, _, _ := specEnv(t, script(map[string]any{"exit": 0}))
	get := func() model.ScheduleSettings {
		t.Helper()
		var sv struct {
			Schedule model.ScheduleSettings `json:"schedule"`
		}
		se.decode(se.API(http.MethodGet, "/api/settings", nil), &sv)
		return sv.Schedule
	}
	defaults := model.DefaultScheduleSettings()
	if got := get(); !reflect.DeepEqual(got, defaults) {
		t.Errorf("初始的调度设置应是默认值：\n得到 %+v\n应为 %+v", got, defaults)
	}

	// 整组保存：八个字段全部换成新的值
	se.SetScheduleViaAPI(func(s *model.ScheduleSettings) {
		s.MaxConcurrent = 2
		s.RetryIntervalMS = 120_000
		s.QuotaWaitMaxMS = 600_000
		s.LowMaxWaitMS = 0
		s.WorkdirExclusive = false
		s.PromptTemplate = "自定义模板 {{subagent}}\n"
		s.ScanPaths = []string{"D:/tools/agents"}
		s.PauseAll = true
	})
	got := get()
	// 之后的受理用新模板；暂停开关对调度器生效（任务停在排队中）
	v := postTask(t, se, "新模板的任务")
	se.Drain()
	if st := se.Task(v.ID).State; st != model.TaskQueued {
		t.Errorf("全部暂停时任务不应启动，得到 %s", st)
	}
	if fp := se.Task(v.ID).FullPrompt; !strings.HasPrefix(fp, "自定义模板\n\n## 任务") {
		t.Errorf("新受理的任务应用新模板：%q", fp)
	}

	// 保存后的值，后面几处都拿它当基线
	want := model.ScheduleSettings{MaxConcurrent: 2, RetryIntervalMS: 120_000, QuotaWaitMaxMS: 600_000,
		LowMaxWaitMS: 0, WorkdirExclusive: false, PromptTemplate: "自定义模板 {{subagent}}\n",
		ScanPaths: []string{"D:/tools/agents"}, PauseAll: true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("保存后的调度设置不对：\n得到 %+v\n应为 %+v", got, want)
	}

	// 只改别的设置组、不带 schedule：调度设置保持不变
	se.wants(se.API(http.MethodPut, "/api/settings", map[string]any{"logRetentionDays": 14}), http.StatusOK, "改保留期")
	if got = get(); !reflect.DeepEqual(got, want) {
		t.Errorf("不带 schedule 的保存不应改动调度设置：%+v", got)
	}

	// 整体替换：给了 schedule 就只认请求体里的字段，没给的字段不沿用旧值。
	// 只发一个字段时其余字段被打回零值，模板为空过不了校验——所以是 422，而不是悄悄保留旧模板、
	// 只把并发数改掉。想改一个字段，调用方要像设置页那样把整组发回来。
	r := se.API(http.MethodPut, "/api/settings", map[string]any{"schedule": map[string]any{"maxConcurrent": 5}})
	if e := decodeErr(t, r); r.Status != http.StatusUnprocessableEntity || e.Error.Code != "schedule_invalid" {
		t.Errorf("只发一个字段不构成一份完整的调度设置：应返回 422 schedule_invalid，得到 %d %s", r.Status, r.Body)
	}

	// 校验失败：422 schedule_invalid，消息说明是哪个字段、允许的范围；设置保持原值
	baseline := get()
	for name, bad := range map[string]map[string]any{
		"并发数为 0":     {"maxConcurrent": 0, "retryIntervalMs": 120_000, "quotaWaitMaxMs": 600_000, "promptTemplate": "x"},
		"重试间隔太短":     {"maxConcurrent": 3, "retryIntervalMs": 30_000, "quotaWaitMaxMs": 600_000, "promptTemplate": "x"},
		"等待上限不足两倍":   {"maxConcurrent": 3, "retryIntervalMs": 120_000, "quotaWaitMaxMs": 200_000, "promptTemplate": "x"},
		"提示词模板为空":    {"maxConcurrent": 3, "retryIntervalMs": 120_000, "quotaWaitMaxMs": 600_000, "promptTemplate": "  "},
		"低优先级等待上限为负": {"maxConcurrent": 3, "retryIntervalMs": 120_000, "quotaWaitMaxMs": 600_000, "promptTemplate": "x", "lowMaxWaitMs": -1},
	} {
		r := se.API(http.MethodPut, "/api/settings", map[string]any{"schedule": bad})
		if r.Status != http.StatusUnprocessableEntity {
			t.Errorf("%s：应返回 422，得到 %d %s", name, r.Status, r.Body)
			continue
		}
		if e := decodeErr(t, r); e.Error.Code != "schedule_invalid" || !strings.Contains(e.Error.Message, "schedule.") {
			t.Errorf("%s：应是 schedule_invalid 且消息带字段名：%s", name, r.Body)
		}
	}
	// 类型不对是「设置组格式不对」（v0.1 对坏请求体的统一码），不归 schedule_invalid
	se.wants(se.API(http.MethodPut, "/api/settings", map[string]any{"schedule": map[string]any{"maxConcurrent": "three"}}),
		http.StatusBadRequest, "并发数不是整数")
	if e := decodeErr(t, se.API(http.MethodPut, "/api/settings", map[string]any{"schedule": map[string]any{"maxConcurrent": "three"}})); e.Error.Code != "bad_settings" {
		t.Errorf("类型不对应是 bad_settings：%+v", e)
	}
	if got = get(); !reflect.DeepEqual(got, baseline) {
		t.Errorf("被拒绝的保存不应改动调度设置：\n得到 %+v\n应为 %+v", got, baseline)
	}
}

// TestV2TaskAPIList：列表的筛选、排序、24 小时隐藏与分页（contracts 1.3 节；规格 US4 场景 11）。
// 调度设置一律经 PUT /api/settings 修改（与看板的设置页同一条路径，tasks.md T150）。
func TestV2TaskAPIList(t *testing.T) {
	se, agentID, _ := specEnv(t, script(map[string]any{"exit": 0}))
	se.SetScheduleViaAPI(func(s *model.ScheduleSettings) { s.PauseAll = true })

	// 4 个排队中的任务：high、medium、low、low。每个推进 1 秒，让 queued_at 互不相同（假时钟从同一毫秒起步）
	mk := func(p model.TaskPriority, prompt string) taskJSON {
		v := postTask(t, se, prompt, map[string]any{"priority": p})
		se.Advance(time.Second)
		return v
	}
	high := mk(model.TaskHigh, "high task alpha")
	mid := mk(model.TaskMedium, "medium task")
	low1 := mk(model.TaskLow, "low task one")
	low2 := mk(model.TaskLow, "low task two")
	all := []int64{high.ID, mid.ID, low1.ID, low2.ID}

	// 排序：有效优先级降序，其后 queued_at 升序
	l := listTasks(t, se.Env, "")
	if !sameInt64s(ids(l), all) {
		t.Errorf("排序不对：得到 %v，想要 %v", ids(l), all)
	}
	if l.Total != 4 || len(l.Items) != 4 {
		t.Errorf("应有 4 个任务，total=%d items=%d", l.Total, len(l.Items))
	}
	// 列表里的任务对象带 agent 与有效优先级
	if l.Items[0].Agent == nil || l.Items[0].Agent.ID != agentID || l.Items[0].Effective != model.TaskHigh {
		t.Errorf("列表项应带 agent 与有效优先级：%+v", l.Items[0])
	}

	// 多值筛选：state、priority 可重复
	l = listTasks(t, se.Env, "?priority=low&priority=high")
	if !sameInt64s(ids(l), []int64{high.ID, low1.ID, low2.ID}) {
		t.Errorf("priority 多值筛选不对：%v", ids(l))
	}
	l = listTasks(t, se.Env, "?state=queued&state=running")
	if !sameInt64s(ids(l), all) {
		t.Errorf("state 多值筛选不对：%v", ids(l))
	}
	if l = listTasks(t, se.Env, "?state=paused"); l.Total != 0 {
		t.Errorf("没有已暂停的任务，得到 %d 个", l.Total)
	}
	// agent 筛选
	if l = listTasks(t, se.Env, "?agentId="+itoa(agentID)); l.Total != 4 {
		t.Errorf("按 agent 筛选应有 4 个，得到 %d", l.Total)
	}
	// 不合法的筛选取值被忽略（整个列表照常返回）
	if l = listTasks(t, se.Env, "?state=nonsense&priority=urgent"); l.Total != 4 {
		t.Errorf("不合法的筛选取值应被忽略，得到 %d 个", l.Total)
	}
	// 关键字：对 title 与 cwd 做子串匹配，大小写不敏感
	if l = listTasks(t, se.Env, "?q="+url.QueryEscape("TASK ALPHA")); l.Total != 1 || l.Items[0].ID != high.ID {
		t.Errorf("按标题的关键字筛选不对：total=%d", l.Total)
	}
	if l = listTasks(t, se.Env, "?q="+url.QueryEscape(strings.ToUpper(low1.Cwd))); l.Total != 1 || l.Items[0].ID != low1.ID {
		t.Errorf("按工作目录的关键字筛选不对：total=%d", l.Total)
	}
	if l = listTasks(t, se.Env, "?q="+url.QueryEscape("low task")); l.Total != 2 {
		t.Errorf("关键字应匹配两个低优先级任务，得到 %d", l.Total)
	}
	if l = listTasks(t, se.Env, "?q=nomatch-xyz"); l.Total != 0 {
		t.Errorf("关键字不匹配时不应有结果，得到 %d 个", l.Total)
	}
	// cwd 精确匹配
	if l = listTasks(t, se.Env, "?cwd="+url.QueryEscape(low1.Cwd)); l.Total != 1 || l.Items[0].ID != low1.ID {
		t.Errorf("按工作目录筛选不对：total=%d", l.Total)
	}

	// 分页：每页 3 个，第 1 页 3 个、第 2 页 1 个，total 仍是 4；跨页顺序一致
	p1 := listTasks(t, se.Env, "?pageSize=3&page=1")
	p2 := listTasks(t, se.Env, "?pageSize=3&page=2")
	if len(p1.Items) != 3 || len(p2.Items) != 1 || p1.Total != 4 || p2.Total != 4 ||
		!sameInt64s(append(ids(p1), ids(p2)...), all) {
		t.Errorf("分页不对：p1=%v p2=%v total=%d/%d", ids(p1), ids(p2), p1.Total, p2.Total)
	}
	if p2.Page != 2 || p2.PageSize != 3 {
		t.Errorf("分页信息不对：page=%d pageSize=%d", p2.Page, p2.PageSize)
	}

	// 公平性提升：lowMaxWaitMs 改为 2 秒（经设置接口）。此刻 high 已等 4 秒、mid 3 秒、low1 2 秒、low2 1 秒。
	se.SetScheduleViaAPI(func(s *model.ScheduleSettings) { s.LowMaxWaitMS = 2_000 })
	l = listTasks(t, se.Env, "")
	// 等待「超过」lowMaxWaitMs 才提升：low1 恰好 2 秒不算，low2 才 1 秒
	for _, it := range l.Items {
		want := model.TaskLow
		if it.Priority != model.TaskLow {
			want = it.Priority
		}
		if it.Effective != want {
			t.Errorf("%s 等待不足时不提升：有效优先级 %s，想要 %s", it.Priority, it.Effective, want)
		}
	}
	// 再过 2 秒：low1 等 4 秒、low2 等 3 秒，都超过 2 秒，提升为 medium；排序仍是 high、mid、low1、low2
	// （mid 与提升后的两个 low 同档，按 queued_at 升序）
	se.Advance(2 * time.Second)
	l = listTasks(t, se.Env, "")
	for _, it := range l.Items {
		if it.Priority == model.TaskLow && it.Effective != model.TaskMedium {
			t.Errorf("低优先级等待超过 lowMaxWaitMs 后有效优先级应为 medium：%s -> %s", it.Priority, it.Effective)
		}
	}
	if !sameInt64s(ids(l), all) {
		t.Errorf("提升后的排序不对：%v", ids(l))
	}
	// 关闭公平性提升（lowMaxWaitMs = 0）：有效优先级回到原始值
	se.SetScheduleViaAPI(func(s *model.ScheduleSettings) { s.LowMaxWaitMS = 0 })
	if l = listTasks(t, se.Env, ""); l.Items[2].Effective != model.TaskLow {
		t.Errorf("关闭提升后有效优先级应回到 low：%s", l.Items[2].Effective)
	}
	// 设置接口读回的 schedule 就是保存的值
	var sv struct {
		Schedule model.ScheduleSettings `json:"schedule"`
	}
	se.decode(se.API(http.MethodGet, "/api/settings", nil), &sv)
	if sv.Schedule.PauseAll != true || sv.Schedule.LowMaxWaitMS != 0 {
		t.Errorf("设置接口应读回保存的调度设置：%+v", sv.Schedule)
	}

	// 24 小时隐藏与终态排序。放开暂停但把并发数设为 1：任务按优先级逐个执行，每个完成前推进时钟，
	// 进入终态的时刻（state_since）互不相同。
	se.SetScheduleViaAPI(func(s *model.ScheduleSettings) { s.PauseAll = false; s.MaxConcurrent = 1 })
	for _, v := range []taskJSON{high, mid, low1, low2} {
		se.WaitState(v.ID, model.TaskDone)
		se.Advance(time.Minute)
	}
	if l = listTasks(t, se.Env, ""); l.Total != 4 {
		t.Errorf("刚完成的任务仍在 24 小时内，应显示，得到 %d", l.Total)
	}
	// 终态任务按到达终态的时间降序：low2 最后完成，排最前
	if !sameInt64s(ids(l), []int64{low2.ID, low1.ID, mid.ID, high.ID}) {
		t.Errorf("终态任务应按到达终态的时间降序：%v", ids(l))
	}
	se.Advance(25 * time.Hour)
	if l = listTasks(t, se.Env, ""); l.Total != 0 {
		t.Errorf("超过 24 小时的终态任务默认不显示，得到 %d 个", l.Total)
	}
	if l = listTasks(t, se.Env, "?includeFinished=true"); l.Total != 4 {
		t.Errorf("includeFinished=true 应显示全部，得到 %d 个", l.Total)
	}
	if l = listTasks(t, se.Env, "?includeFinished=1"); l.Total != 4 {
		t.Errorf("includeFinished=1 应等同于 true，得到 %d 个", l.Total)
	}
	// 按状态筛选时不按时间裁剪（与合同 1.3 的出入：看板「已完成」列要看的就是全部已完成的）
	if l = listTasks(t, se.Env, "?state=done"); l.Total != 4 {
		t.Errorf("按状态筛选时不应隐藏 24 小时前的终态任务，得到 %d 个", l.Total)
	}
}

// TestV2TaskAPICwds：最近使用过的工作目录（contracts 第 4 节）。
func TestV2TaskAPICwds(t *testing.T) {
	se, _, _ := specEnv(t, script(map[string]any{"exit": 0}))
	se.SetSchedule(func(s *model.ScheduleSettings) { s.PauseAll = true })

	var want []string
	for i := 0; i < 25; i++ {
		v := postTask(t, se, "任务"+itoa(int64(i)))
		want = append([]string{v.Cwd}, want...) // 最近使用的在前
		se.Advance(time.Second)
	}
	// 同一个目录提交两次：只列一次，按最近一次排
	dup := postTask(t, se, "重复目录", map[string]any{"cwd": want[5]})
	want = append([]string{dup.Cwd}, append(append([]string{}, want[:5]...), want[6:]...)...)

	r := se.API(http.MethodGet, "/api/tasks/cwds", nil)
	se.wants(r, http.StatusOK, "读最近的工作目录")
	var got struct {
		Items []string `json:"items"`
	}
	se.decode(r, &got)
	if len(got.Items) != 20 {
		t.Fatalf("应返回 20 个，得到 %d", len(got.Items))
	}
	if !sameStrings(got.Items, want[:20]) {
		t.Errorf("最近的工作目录不对：\n得到 %v\n想要 %v", got.Items, want[:20])
	}
	// 上面返回 200 本身就说明这个字面量段没有被 GET /api/tasks/{id} 接走——
	// 被接走的话 parseID 会因为 "cwds" 不是数字而返回 400 bad_id。
}

// sameStrings 报告两个字符串切片是否逐项相等。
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
