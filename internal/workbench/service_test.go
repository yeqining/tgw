package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tgw/internal/model"
)

func task(id, state, priority string, opts ...func(*Task)) Task {
	t := Task{ID: id, State: state, Priority: priority}
	for _, o := range opts {
		o(&t)
	}
	return t
}

func at(queuedAt, waitMS, since int64) func(*Task) {
	return func(t *Task) { t.QueuedAt, t.WaitMS, t.Since = queuedAt, waitMS, since }
}

func in(executor, project, cwd string) func(*Task) {
	return func(t *Task) { t.Executor, t.Project, t.Cwd = executor, project, cwd }
}

func blocked(t *Task) { t.QuotaBlocked = true }

func ids(tasks []Task) []string {
	var out []string
	for _, t := range tasks {
		out = append(out, t.ID)
	}
	return out
}

// T706：evaluate 是 002 挑选规则的无状态版本——有效优先级降序、同级先到先执行、低档连续排队超时按中档计，
// 全局、执行器、项目与目录的约束都算上；只有 queued 参与，运行中的任务占位，其余等待中的任务不占位也不被启动；
// 只决定启动谁，从不终止谁。
func TestEvaluateAdmission(t *testing.T) {
	for _, tc := range []struct {
		name   string
		limits Limits
		tasks  []Task
		start  []string
		wait   map[string]string
	}{
		{
			name:   "优先级降序，同级先到先执行",
			limits: Limits{Global: 3},
			tasks: []Task{task("l", TaskQueued, "low", at(1, 0, 1)), task("h", TaskQueued, "high", at(3, 0, 3)),
				task("m", TaskQueued, "medium", at(2, 0, 2)), task("m2", TaskQueued, "medium", at(1, 0, 1))},
			start: []string{"h", "m2", "m"},
			wait:  map[string]string{"l": "no_slot"},
		},
		{
			name:   "同一毫秒进入排队时按编号，结果稳定",
			limits: Limits{Global: 3},
			tasks:  []Task{task("b", TaskQueued, "low", at(5, 0, 5)), task("a", TaskQueued, "low", at(5, 0, 5))},
			start:  []string{"a", "b"},
		},
		{
			name:   "低档连续排队超过一小时按中档计：与中档一起先到先执行",
			limits: Limits{Global: 1, LowMaxWaitMS: 3600000},
			tasks: []Task{task("old-low", TaskQueued, "low", at(1000, 3600001, 1000)), task("mid", TaskQueued, "medium", at(2000, 0, 2000)),
				task("new-low", TaskQueued, "low", at(3000, 3599999, 3000))},
			start: []string{"old-low"},
			wait:  map[string]string{"mid": "no_slot", "new-low": "no_slot"},
		},
		{
			name:   "关闭公平性提升时低档一直是低档",
			limits: Limits{Global: 1},
			tasks:  []Task{task("old-low", TaskQueued, "low", at(1000, 3600001, 1000)), task("mid", TaskQueued, "medium", at(2000, 0, 2000))},
			start:  []string{"mid"},
			wait:   map[string]string{"old-low": "no_slot"},
		},
		{
			name:   "运行中的任务占着执行位：缺省上限是 3",
			limits: Limits{},
			tasks: []Task{task("r1", TaskRunning, "low", at(1, 0, 1)), task("r2", TaskRunning, "low", at(1, 0, 1)),
				task("r3", TaskRunning, "low", at(1, 0, 1)), task("q", TaskQueued, "high", at(9, 0, 9))},
			start: []string{},
			wait:  map[string]string{"q": "no_slot"},
		},
		{
			name:   "等待中的任务不占位，也不被启动；高优先级排队不挤走运行中的任务",
			limits: Limits{Global: 2},
			tasks: []Task{task("r", TaskRunning, "low", at(1, 0, 1)), task("dep", TaskWaitingDep, "high", at(1, 0, 1)),
				task("pend", TaskWaitingPending, "high", at(1, 0, 1)), task("rev", TaskWaitingReview, "high", at(1, 0, 1)),
				task("wq", TaskWaitingQuota, "high", at(1, 0, 1)), task("yl", TaskYielded, "high", at(1, 0, 1)),
				task("p", TaskPaused, "high", at(1, 0, 1)), task("q", TaskQueued, "high", at(2, 0, 2))},
			start: []string{"q"},
		},
		{
			name:   "全局暂停",
			limits: Limits{Global: 3, Paused: true},
			tasks:  []Task{task("a", TaskQueued, "high", at(1, 0, 1)), task("b", TaskQueued, "low", at(2, 0, 2))},
			start:  []string{},
			wait:   map[string]string{"a": "paused", "b": "paused"},
		},
		{
			name:   "执行器上限：没列的执行器只受全局上限约束",
			limits: Limits{Global: 5, Executors: map[string]int{"openworker": 2}},
			tasks: []Task{task("r", TaskRunning, "low", at(0, 0, 0), in("openworker", "", "")),
				task("a", TaskQueued, "high", at(1, 0, 1), in("openworker", "", "")), task("b", TaskQueued, "high", at(2, 0, 2), in("openworker", "", "")),
				task("c", TaskQueued, "low", at(3, 0, 3), in("openworker", "", "")), task("x", TaskQueued, "low", at(4, 0, 4), in("other", "", ""))},
			start: []string{"a", "x"},
			wait:  map[string]string{"b": "executor_limit", "c": "executor_limit"},
		},
		{
			name:   "项目上限：没列的项目不受限",
			limits: Limits{Global: 5, Projects: map[string]int{"p1": 1, "p0": 0}},
			tasks: []Task{task("r", TaskRunning, "low", at(0, 0, 0), in("", "p1", "")),
				task("a", TaskQueued, "high", at(1, 0, 1), in("", "p1", "")), task("b", TaskQueued, "high", at(2, 0, 2), in("", "p1", "")),
				task("c", TaskQueued, "low", at(3, 0, 3), in("", "p1", "")), task("d", TaskQueued, "low", at(4, 0, 4), in("", "p0", "")),
				task("e", TaskQueued, "low", at(5, 0, 5), in("", "p9", "")), task("f", TaskQueued, "low", at(6, 0, 6))},
			start: []string{"d", "e", "f"},
			wait:  map[string]string{"a": "project_limit", "b": "project_limit", "c": "project_limit"},
		},
		{
			name:   "同一目录互斥：先启动的高优先级任务占住目录",
			limits: Limits{Global: 5, WorkdirExclusive: true},
			tasks: []Task{task("r", TaskRunning, "low", at(0, 0, 0), in("", "", `C:\a`)),
				task("a", TaskQueued, "high", at(1, 0, 1), in("", "", `C:\a`)), task("b", TaskQueued, "high", at(2, 0, 2), in("", "", `C:\b`)),
				task("c", TaskQueued, "medium", at(3, 0, 3), in("", "", `C:\b`)), task("d", TaskQueued, "low", at(4, 0, 4))},
			start: []string{"b", "d"},
			wait:  map[string]string{"a": "workdir_busy", "c": "workdir_busy"},
		},
		{
			name:   "不互斥时同一目录可以并行",
			limits: Limits{Global: 5},
			tasks: []Task{task("r", TaskRunning, "low", at(0, 0, 0), in("", "", `C:\a`)),
				task("a", TaskQueued, "high", at(1, 0, 1), in("", "", `C:\a`))},
			start: []string{"a"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := Evaluate(&EvaluateRequest{Version: 7, Now: 10 << 20, Limits: tc.limits, Tasks: tc.tasks})
			if strings.Join(res.Start, ",") != strings.Join(tc.start, ",") {
				t.Errorf("启动顺序不对：想要 %v，实际 %v", tc.start, res.Start)
			}
			if len(res.Waiting) != len(tc.wait) {
				t.Fatalf("等待原因不对：想要 %v，实际 %v", tc.wait, res.Waiting)
			}
			for id, want := range tc.wait {
				if res.Waiting[id] != want {
					t.Errorf("任务 %s 的等待原因想要 %s，实际 %s（全部 %v）", id, want, res.Waiting[id], res.Waiting)
				}
			}
			if res.Version != 7 {
				t.Errorf("版本号应原样带回，实际 %d", res.Version)
			}
			if res.Yield == nil || res.Start == nil {
				t.Error("start 与 yield 应是空数组而不是 null")
			}
			// 再算一次结果相同：纯函数，不依赖上一次的输入。
			again := Evaluate(&EvaluateRequest{Version: 7, Now: 10 << 20, Limits: tc.limits, Tasks: tc.tasks})
			if toJSON(again) != toJSON(res) {
				t.Error("同样的快照两次计算的结果不同")
			}
		})
	}
}

// T706：让路建议沿用 002 的规则——阻塞集合里优先级严格更高的任务存在时才让路，同优先级互不让路；
// 让路对象是其中优先级最高、最早进入等额度的那个；阻塞解除后解除让路；运行中与已暂停的任务不由这里处理。
func TestEvaluateYield(t *testing.T) {
	tasks := []Task{
		task("top", TaskWaitingQuota, "high", at(1, 0, 500), blocked), // 优先级最高，但进入等额度较晚
		task("top2", TaskRunning, "high", at(1, 0, 100), blocked),     // 优先级最高、最早：运行中的任务也算阻塞
		task("mid", TaskQueued, "medium", at(1, 0, 1), blocked),       // 阻塞集合里优先级较低的那个
		task("midq", TaskQueued, "medium", at(2, 0, 2)),
		task("low", TaskQueued, "low", at(3, 0, 3)),
		task("low-wq", TaskWaitingQuota, "low", at(4, 0, 4)),
		task("low-y", TaskYielded, "low", at(5, 0, 5)),
		task("low-p", TaskPaused, "low", at(6, 0, 6)),
		task("low-r", TaskRunning, "low", at(7, 0, 7)),
		task("low-dep", TaskWaitingDep, "low", at(8, 0, 8)),
	}
	got := Evaluate(&EvaluateRequest{Tasks: tasks}).Yield
	want := []Yield{
		{ID: "mid", To: "top2", Action: "yield"},
		{ID: "midq", To: "top2", Action: "yield"},
		{ID: "low", To: "top2", Action: "yield"},
		{ID: "low-wq", To: "top2", Action: "yield"},
		{ID: "low-y", To: "top2", Action: "keep"},
	}
	if toJSON(got) != toJSON(want) {
		t.Fatalf("让路建议不对：\n想要 %s\n实际 %s", toJSON(want), toJSON(got))
	}

	// 中档任务只给严格更高的高档让路：高档阻塞任务都收尾后，中档不再让路，让路中的也解除。
	withoutHigh := []Task{task("mid", TaskQueued, "medium", at(1, 0, 1), blocked), task("midq", TaskQueued, "medium", at(2, 0, 2)),
		task("middy", TaskYielded, "medium", at(3, 0, 3))}
	got = Evaluate(&EvaluateRequest{Tasks: withoutHigh}).Yield
	if toJSON(got) != toJSON([]Yield{{ID: "middy", Action: "release"}}) {
		t.Fatalf("没有更高优先级的阻塞任务时应解除让路，实际 %s", toJSON(got))
	}

	// 中档给高档让路时，让路对象是进入等额度最早的那个，哪怕另一个优先级相同但排队更早。
	twoHigh := []Task{task("h-new", TaskQueued, "high", at(1, 0, 900), blocked), task("h-old", TaskWaitingQuota, "high", at(9, 0, 100), blocked),
		task("m", TaskQueued, "medium", at(1, 0, 1))}
	got = Evaluate(&EvaluateRequest{Tasks: twoHigh}).Yield
	if len(got) != 1 || got[0].To != "h-old" || got[0].Action != "yield" {
		t.Fatalf("让路对象应是最早进入等额度的高档任务，实际 %s", toJSON(got))
	}

	// 不等额度的任务不构成阻塞：低档任务不等额度时，没人需要给它让路。
	noBlock := []Task{task("low", TaskQueued, "low", at(1, 0, 1)), task("m", TaskQueued, "medium", at(2, 0, 2)),
		task("m-y", TaskYielded, "medium", at(3, 0, 3))}
	got = Evaluate(&EvaluateRequest{Tasks: noBlock}).Yield
	if toJSON(got) != toJSON([]Yield{{ID: "m-y", Action: "release"}}) {
		t.Fatalf("没有阻塞集合时只应解除让路，实际 %s", toJSON(got))
	}
}

func TestEvaluateRequestValidation(t *testing.T) {
	ok := EvaluateRequest{Tasks: []Task{task("ow-1", TaskQueued, "low", at(1, 1, 1))}}
	if reason := ok.validate(); reason != nil {
		t.Fatalf("合法的快照被拒绝：%v", reason)
	}
	for _, bad := range []EvaluateRequest{
		{Tasks: []Task{task("", TaskQueued, "low", at(1, 1, 1))}},
		{Tasks: []Task{task("ow-1", TaskQueued, "low", at(1, 1, 1)), task("ow-1", TaskRunning, "low", at(1, 1, 1))}},
		{Tasks: []Task{task("ow-1", "done", "low", at(1, 1, 1))}},
		{Tasks: []Task{task("ow-1", TaskQueued, "urgent", at(1, 1, 1))}},
		{Tasks: []Task{task("ow-1", TaskQueued, "low", at(-1, 1, 1))}},
		{Limits: Limits{Global: -1}, Tasks: []Task{}},
		{Limits: Limits{LowMaxWaitMS: -1}, Tasks: []Task{}},
		{Limits: Limits{Executors: map[string]int{"x": -1}}, Tasks: []Task{}},
		{Limits: Limits{Projects: map[string]int{"x": -2}}, Tasks: []Task{}},
	} {
		if reason := (&bad).validate(); reason == nil || reason.Code != CodeInvalidRequest {
			t.Errorf("%s 应以 invalid_request 拒绝，实际 %v", toJSON(bad), reason)
		}
	}
}

func toJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// internalCall 以侧车的身份调用内部服务；remote 是连接的对端地址。
func internalCall(h http.Handler, method, path, body string, headers map[string]string, remote string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://127.0.0.1:8787"+path, strings.NewReader(body))
	req.RemoteAddr = remote
	if headers == nil {
		headers = map[string]string{}
	}
	if _, ok := headers["Content-Type"]; !ok && body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, req)
	return rw
}

func internalCode(t *testing.T, rw *httptest.ResponseRecorder) string {
	t.Helper()
	var out struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rw.Body.Bytes(), &out); err != nil || out.Error.Code == "" {
		t.Fatalf("状态 %d 的正文不是错误体：%s", rw.Code, rw.Body.String())
	}
	return out.Error.Code
}

// T706：内部服务只认本机回环地址上带本次启动令牌的非浏览器请求；不满足时在读取任何东西之前就拒绝。
// 工作台没有运行时没有有效令牌。
func TestInternalServiceAccess(t *testing.T) {
	m, _ := newProxyServer(t, true)
	caps, _ := sidecarCaps(t, m)
	token, _ := caps["internalToken"].(string)
	if token == "" {
		t.Fatal("假侧车没有报回内部令牌")
	}
	called := 0
	h := m.InternalHandler(Service{Calls: func(context.Context, string) ([]*model.Call, error) {
		called++
		return nil, nil
	}})
	auth := map[string]string{internalTokenHeader: token}
	const loopback, outside = "127.0.0.1:50000", "203.0.113.9:50000"
	const snapshot = `{"version":3,"tasks":[]}`
	const calls = `{"kind":"calls","action":"a1","execution":"ow-1/1"}`

	for _, c := range []struct {
		name, method, path, body, remote string
		headers                          map[string]string
		status                           int
		code                             string
	}{
		{"没有令牌", http.MethodPost, "/internal/workbench/evaluate", snapshot, loopback, nil, http.StatusUnauthorized, CodeUnauthorized},
		{"令牌不对", http.MethodPost, "/internal/workbench/evaluate", snapshot, loopback, map[string]string{internalTokenHeader: "guess"}, http.StatusUnauthorized, CodeUnauthorized},
		{"不是回环地址：令牌对也拒绝", http.MethodPost, "/internal/workbench/evaluate", snapshot, outside, auth, http.StatusForbidden, CodeForbidden},
		{"像浏览器发出的请求：Origin", http.MethodPost, "/internal/workbench/evaluate", snapshot, loopback, map[string]string{internalTokenHeader: token, "Origin": "http://127.0.0.1:8787"}, http.StatusForbidden, CodeForbidden},
		{"像浏览器发出的请求：Sec-Fetch-Site", http.MethodPost, "/internal/workbench/evaluate", snapshot, loopback, map[string]string{internalTokenHeader: token, "Sec-Fetch-Site": "same-origin"}, http.StatusForbidden, CodeForbidden},
		{"像浏览器发出的请求：Sec-Fetch-Mode", http.MethodPost, "/internal/workbench/evidence", calls, loopback, map[string]string{internalTokenHeader: token, "Sec-Fetch-Mode": "cors"}, http.StatusForbidden, CodeForbidden},
		{"不是 POST", http.MethodGet, "/internal/workbench/evaluate", "", loopback, auth, http.StatusMethodNotAllowed, CodeMethodNotAllowed},
		{"不是 JSON", http.MethodPost, "/internal/workbench/evaluate", snapshot, loopback, map[string]string{internalTokenHeader: token, "Content-Type": "text/plain"}, http.StatusBadRequest, CodeInvalidRequest},
		{"正文不是合法的 JSON", http.MethodPost, "/internal/workbench/evaluate", `{bad`, loopback, auth, http.StatusBadRequest, CodeInvalidRequest},
		{"有未知字段", http.MethodPost, "/internal/workbench/evaluate", `{"version":1,"tasks":[],"extra":1}`, loopback, auth, http.StatusBadRequest, CodeInvalidRequest},
		{"正文之后还有内容", http.MethodPost, "/internal/workbench/evaluate", snapshot + `{}`, loopback, auth, http.StatusBadRequest, CodeInvalidRequest},
		{"正文过大", http.MethodPost, "/internal/workbench/evaluate", `{"version":1,"tasks":[` + strings.Repeat(`{},`, 300000) + `{}]}`, loopback, auth, http.StatusBadRequest, CodeInvalidRequest},
		{"快照不合法", http.MethodPost, "/internal/workbench/evaluate", `{"version":1,"tasks":[{"id":"a","state":"done","priority":"low"}]}`, loopback, auth, http.StatusBadRequest, CodeInvalidRequest},
	} {
		rw := internalCall(h, c.method, c.path, c.body, c.headers, c.remote)
		if rw.Code != c.status || internalCode(t, rw) != c.code {
			t.Errorf("%s：应 %d %s，实际 %d：%s", c.name, c.status, c.code, rw.Code, rw.Body.String())
		}
		if rw.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s：内部服务的应答不应被缓存", c.name)
		}
	}
	if called != 0 {
		t.Fatalf("被拒绝的请求不该读到任何东西，实际读了 %d 次", called)
	}

	// 令牌只认本次启动的：工作台停止后，原来的令牌失效。
	m.Stop()
	rw := internalCall(h, http.MethodPost, "/internal/workbench/evaluate", snapshot, auth, loopback)
	if rw.Code != http.StatusUnauthorized || internalCode(t, rw) != CodeUnauthorized {
		t.Fatalf("工作台停止后应 401 unauthorized，实际 %d：%s", rw.Code, rw.Body.String())
	}

	// 内部服务不经工作台代理：/workbench/api/ 只映射到侧车的 /v1/。
	gated, _ := newProxyServer(t, true)
	sidecarHits(t, gated)
	srv := httptest.NewServer(gated.Handler())
	t.Cleanup(srv.Close)
	for _, path := range []string{"/workbench/api/internal/workbench/evaluate", "/workbench/api/../internal/workbench/evaluate"} {
		status, _, body := call(t, srv, http.MethodPost, path, snapshot, map[string]string{internalTokenHeader: token})
		if status == http.StatusOK || strings.Contains(body, `"start"`) || strings.Contains(body, `"calls"`) {
			t.Errorf("经工作台入口 %s 不该访问到内部服务，实际 %d：%s", path, status, body)
		}
	}
}

// T706：两个服务通过校验后给出结果；evidence 只读、按类型返回脱敏结果，还没接通的类型明确说没接通。
func TestInternalServiceResults(t *testing.T) {
	m, _ := newProxyServer(t, true)
	caps, _ := sidecarCaps(t, m)
	token, _ := caps["internalToken"].(string)
	httpStatus := func(v int) *int { return &v }
	var asked []string
	h := m.InternalHandler(Service{Calls: func(_ context.Context, execution string) ([]*model.Call, error) {
		asked = append(asked, execution)
		return []*model.Call{{
			RequestID: "req-1", StartedAt: 1000, FinishedAt: 1500, ModelName: "m", InboundProtocol: model.ProtocolOpenAI,
			Outcome: model.OutcomeFailed, HTTPStatus: 502, ErrorCode: "upstream_error", ErrorHint: strings.Repeat("x", 600),
			KeyName: "workbench-secret-name", InputTokens: nil,
			Attempts: []model.Attempt{{Seq: 1, UpstreamName: "A", UpstreamModel: "am", StartedAt: 1000, FinishedAt: 1200,
				Outcome: model.AttemptRateLimited, HTTPStatus: httpStatus(429)}},
		}}, nil
	}})
	auth := map[string]string{internalTokenHeader: token}

	rw := internalCall(h, http.MethodPost, "/internal/workbench/evaluate",
		`{"version":3,"now":100,"limits":{"global":1},"tasks":[{"id":"ow-1","state":"queued","priority":"low"},{"id":"ow-2","state":"queued","priority":"high"}]}`, auth, "127.0.0.1:50000")
	if rw.Code != http.StatusOK || strings.Contains(rw.Body.String(), `"error"`) || rw.Header().Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatalf("evaluate 应 200，实际 %d：%s", rw.Code, rw.Body.String())
	}
	var ev EvaluateResult
	if err := json.Unmarshal(rw.Body.Bytes(), &ev); err != nil || ev.Version != 3 || strings.Join(ev.Start, ",") != "ow-2" || ev.Waiting["ow-1"] != "no_slot" {
		t.Fatalf("evaluate 的结果不对：%s", rw.Body.String())
	}

	rw = internalCall(h, http.MethodPost, "/internal/workbench/evidence", `{"kind":"calls","action":"a1","execution":"ow-1/2"}`, auth, "127.0.0.1:50000")
	if rw.Code != http.StatusOK {
		t.Fatalf("evidence calls 应 200，实际 %d：%s", rw.Code, rw.Body.String())
	}
	var res EvidenceResult
	if err := json.Unmarshal(rw.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Kind != "calls" || res.Action != "a1" || res.Execution != "ow-1/2" || len(res.Calls) != 1 || strings.Join(asked, ",") != "ow-1/2" {
		t.Fatalf("evidence 的结果不对：%s", rw.Body.String())
	}
	call := res.Calls[0]
	if call.RequestID != "req-1" || call.Outcome != "failed" || len(call.ErrorHint) != 512 || len(call.Attempts) != 1 ||
		call.Attempts[0].Outcome != "rate_limited" || call.Attempts[0].HTTPStatus == nil || *call.Attempts[0].HTTPStatus != 429 {
		t.Errorf("调用证据不对：%+v", call)
	}
	if !res.Quota.Exhausted || res.Quota.Kind != "upstream_quota" || res.Quota.Since != 1000 {
		t.Errorf("额度证据不对：%+v", res.Quota)
	}
	for _, forbidden := range []string{"workbench-secret-name", "keyName", "authorization", strings.Repeat("x", 513)} {
		if strings.Contains(rw.Body.String(), forbidden) {
			t.Errorf("调用证据里不该有 %q", forbidden)
		}
	}

	for _, c := range []struct {
		name, body string
		status     int
		code       string
	}{
		{"旧任务的执行标识不查询", `{"kind":"calls","action":"a1","execution":"123"}`, http.StatusNotFound, CodeNotFound},
		{"缺动作号", `{"kind":"calls","execution":"ow-1"}`, http.StatusBadRequest, CodeInvalidRequest},
		{"动作号过长", `{"kind":"calls","action":"` + strings.Repeat("a", 129) + `","execution":"ow-1"}`, http.StatusBadRequest, CodeInvalidRequest},
		{"未知类型", `{"kind":"files","action":"a1"}`, http.StatusBadRequest, CodeInvalidRequest},
		{"项目资料还没有接通", `{"kind":"project","action":"a1","project":"p1"}`, http.StatusNotImplemented, CodeNotWired},
		{"检查证据还没有接通", `{"kind":"check","action":"a1","project":"p1"}`, http.StatusNotImplemented, CodeNotWired},
	} {
		rw = internalCall(h, http.MethodPost, "/internal/workbench/evidence", c.body, auth, "127.0.0.1:50000")
		if rw.Code != c.status || internalCode(t, rw) != c.code {
			t.Errorf("%s：应 %d %s，实际 %d：%s", c.name, c.status, c.code, rw.Code, rw.Body.String())
		}
	}
	if strings.Join(asked, ",") != "ow-1/2" {
		t.Errorf("被拒绝或没接通的请求不该去读调用记录，实际读了 %q", asked)
	}

	// 读调用记录失败时明确报错，不伪装成「没有调用」。
	failing := m.InternalHandler(Service{Calls: func(context.Context, string) ([]*model.Call, error) {
		return nil, errors.New("数据库不可用")
	}})
	rw = internalCall(failing, http.MethodPost, "/internal/workbench/evidence", `{"kind":"calls","action":"a1","execution":"ow-1/1"}`, auth, "127.0.0.1:50000")
	if rw.Code != http.StatusInternalServerError || internalCode(t, rw) != CodeInternal {
		t.Errorf("读调用记录失败应 500 internal_error，实际 %d：%s", rw.Code, rw.Body.String())
	}
}

// T706：额度证据的判定口径沿用 002——取开始时间最晚的模型调用；失败只有在每次尝试都是限流或配额用完时才算额度问题。
func TestCallsEvidenceQuota(t *testing.T) {
	cases := []struct {
		name      string
		calls     []*model.Call
		exhausted bool
		kind      string
		since     int64
	}{
		{name: "没有调用"},
		{name: "只有非模型调用", calls: []*model.Call{{InboundProtocol: "probe", Outcome: model.OutcomeRejectedThreshold, StartedAt: 5}}},
		{name: "Key 阈值拒绝", calls: []*model.Call{{InboundProtocol: model.ProtocolAnthropic, Outcome: model.OutcomeRejectedThreshold, StartedAt: 5}},
			exhausted: true, kind: "key_threshold", since: 5},
		{name: "暂无可用上游", calls: []*model.Call{{InboundProtocol: model.ProtocolResponses, Outcome: model.OutcomeUnavailable, StartedAt: 6}},
			exhausted: true, kind: "no_upstream", since: 6},
		{name: "每次尝试都是限流或配额用完", calls: []*model.Call{{InboundProtocol: model.ProtocolOpenAI, Outcome: model.OutcomeFailed, StartedAt: 7, Attempts: []model.Attempt{
			{Outcome: model.AttemptRateLimited}, {Outcome: model.AttemptQuotaExhausted}}}}, exhausted: true, kind: "upstream_quota", since: 7},
		{name: "有一次尝试不是额度问题", calls: []*model.Call{{InboundProtocol: model.ProtocolOpenAI, Outcome: model.OutcomeFailed, StartedAt: 7, Attempts: []model.Attempt{
			{Outcome: model.AttemptRateLimited}, {Outcome: "error"}}}}, since: 7},
		{name: "失败但没有尝试明细：无法证明是额度问题", calls: []*model.Call{{InboundProtocol: model.ProtocolOpenAI, Outcome: model.OutcomeFailed, StartedAt: 7}}, since: 7},
		{name: "取开始时间最晚的那条", calls: []*model.Call{
			{InboundProtocol: model.ProtocolOpenAI, Outcome: model.OutcomeRejectedThreshold, StartedAt: 1},
			{InboundProtocol: model.ProtocolAnthropic, Outcome: "ok", StartedAt: 9},
			{InboundProtocol: model.ProtocolOpenAI, Outcome: model.OutcomeRejectedThreshold, StartedAt: 4}}, since: 9},
	}
	for _, c := range cases {
		got := quotaEvidence(c.calls)
		if got.Exhausted != c.exhausted || got.Kind != c.kind || got.Since != c.since {
			t.Errorf("%s：额度证据不对，想要 %+v，实际 %+v", c.name, QuotaEvidence{Exhausted: c.exhausted, Kind: c.kind, Since: c.since}, got)
		}
	}
}
