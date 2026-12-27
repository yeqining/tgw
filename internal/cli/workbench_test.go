package cli

// v0.5（008 T724、T742、T743）命令行契约测试：submit/list/show/follow/动作/验收/退出码/幂等/不代批准/旧编号拒绝。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestSubmitIdempotentRetryReusesRequestID(t *testing.T) {
	var mu sync.Mutex
	var ids []string
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session":
			fmt.Fprint(w, `{"token":"tok"}`)
		case "/api/projects":
			fmt.Fprint(w, `[]`)
		case "/api/workbench/plans":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			rid, _ := body["requestId"].(string)
			mu.Lock()
			ids = append(ids, rid)
			calls++
			n := calls
			mu.Unlock()
			if n == 1 {
				// 模拟响应丢失：劫持并直接关闭连接，服务端其实已经受理。
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
						return
					}
				}
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"planId":"plan-1","taskId":"ow-1","state":"queued","priority":"medium"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var out, errs bytes.Buffer
	code := Run(t.Context(), []string{"submit", "任务", "--no-spec", "--url", srv.URL}, &out, &errs)
	if code != ExitOK {
		t.Fatalf("响应丢失后应沿用同一请求号重试成功，得到 %d：%s", code, errs.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ids) != 2 || ids[0] == "" || ids[0] != ids[1] {
		t.Fatalf("重试应沿用同一 requestId，实际发送：%v", ids)
	}
	if !strings.Contains(out.String(), "任务 ow-1 已提交") {
		t.Errorf("输出不对：%s", out.String())
	}
}

func TestSubmitExplicitRequestIDReusedAcrossRuns(t *testing.T) {
	var mu sync.Mutex
	var ids []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session":
			fmt.Fprint(w, `{"token":"t"}`)
		case "/api/projects":
			fmt.Fprint(w, `[]`)
		case "/api/workbench/plans":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			ids = append(ids, fmt.Sprint(body["requestId"]))
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"planId":"plan-1","taskId":"ow-1","state":"queued"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	for i := 0; i < 2; i++ {
		var out, errs bytes.Buffer
		if code := Run(t.Context(), []string{"submit", "同一请求", "--no-spec", "--request-id", "fixed-40", "--url", srv.URL}, &out, &errs); code != ExitOK {
			t.Fatalf("第 %d 次提交失败：%d %s", i+1, code, errs.String())
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ids) != 2 || ids[0] != "fixed-40" || ids[1] != "fixed-40" {
		t.Fatalf("显式 --request-id 应在两次执行中原样发送：%v", ids)
	}
}

func TestSubmitOnceAndCronMapping(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session":
			fmt.Fprint(w, `{"token":"t"}`)
		case "/api/projects":
			fmt.Fprint(w, `[]`)
		case "/api/workbench/plans":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			bodies = append(bodies, body)
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"planId":"plan-1"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	var out, errs bytes.Buffer
	if code := Run(t.Context(), []string{"submit", "明天提醒", "--kind", "once", "--once-at", "2026-12-28T09:00:00+08:00", "--no-spec", "--url", srv.URL}, &out, &errs); code != ExitOK {
		t.Fatalf("一次性计划应成功：%d %s", code, errs.String())
	}
	if !strings.Contains(out.String(), "计划 plan-1 已创建") {
		t.Errorf("计划输出不对：%s", out.String())
	}
	out.Reset()
	if code := Run(t.Context(), []string{"submit", "每天巡检", "--kind", "cron", "--cron", "0 9 * * *", "--tz", "Asia/Shanghai", "--no-spec", "--url", srv.URL}, &out, &errs); code != ExitOK {
		t.Fatalf("周期计划应成功：%d %s", code, errs.String())
	}
	if len(bodies) != 2 {
		t.Fatalf("应收到两条计划请求，实际 %d", len(bodies))
	}
	if bodies[0]["kind"] != "once" || bodies[0]["onceAt"] != "2026-12-28T09:00:00+08:00" || bodies[0]["confirm"] != true {
		t.Errorf("一次性计划请求不对：%v", bodies[0])
	}
	if bodies[1]["kind"] != "cron" || bodies[1]["cron"] != "0 9 * * *" || bodies[1]["tz"] != "Asia/Shanghai" {
		t.Errorf("周期计划请求不对：%v", bodies[1])
	}
}

func TestListWorkbenchMapping(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	var oldHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/projects":
			fmt.Fprint(w, `[{"id":5,"uuid":"u5","name":"商城","cwd":"/p/shop"}]`)
		case "/api/agents":
			t.Errorf("list 不应调用旧 /api/agents")
			http.NotFound(w, r)
		case "/api/tasks":
			oldHits.Add(1)
			http.NotFound(w, r)
		case "/api/workbench/tasks":
			mu.Lock()
			queries = append(queries, r.URL.RawQuery)
			mu.Unlock()
			fmt.Fprint(w, `{"items":[
				{"id":"ow-1","title":"进行中","state":"running","priority":"high","executor":"openworker","acceptance":{"status":"passed"}},
				{"id":"ow-2","title":"已完成","state":"done","priority":"low","acceptance":{"status":"passed"}},
				{"id":"ow-3","title":"让路","state":"yielded","priority":"low"}
			]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	run := func(args ...string) (int, string, string) {
		var out, errs bytes.Buffer
		code := Run(context.Background(), append([]string{"list", "--url", srv.URL}, args...), &out, &errs)
		return code, out.String(), errs.String()
	}
	// 默认只列非终态
	code, out, errs := run()
	if code != ExitOK {
		t.Fatalf("list 应退出 0：%d %s", code, errs)
	}
	if !strings.Contains(out, "ow-1") || !strings.Contains(out, "ow-3") || strings.Contains(out, "ow-2") {
		t.Errorf("默认应只列非终态任务：\n%s", out)
	}
	// --all 包含终态
	code, out, _ = run("--all")
	if code != ExitOK || !strings.Contains(out, "ow-2") {
		t.Errorf("--all 应包含终态任务：%d\n%s", code, out)
	}
	// --state done 只列该状态
	code, out, _ = run("--state", "done")
	if code != ExitOK || !strings.Contains(out, "ow-2") || strings.Contains(out, "ow-1") {
		t.Errorf("--state done 应只列 ow-2：%d\n%s", code, out)
	}
	// 旧 state 别名 yielding 归一为 yielded
	code, out, _ = run("--state", "yielding")
	if code != ExitOK || !strings.Contains(out, "ow-3") {
		t.Errorf("--state yielding 应匹配 yielded：%d\n%s", code, out)
	}
	// 项目、目录、游标、待办筛选映射到查询参数
	code, _, errs = run("--project", "商城", "--cwd", "/p/shop", "--after", "cur-9", "--needs-action")
	if code != ExitOK {
		t.Fatalf("带筛选的 list 应退出 0：%d %s", code, errs)
	}
	mu.Lock()
	lastQ := queries[len(queries)-1]
	mu.Unlock()
	for _, want := range []string{"projectId=5", "after=cur-9", "needsAction=1", "cwd="} {
		if !strings.Contains(lastQ, want) {
			t.Errorf("查询参数缺少 %q：%s", want, lastQ)
		}
	}
	// --json 原样输出
	code, out, _ = run("--json")
	if code != ExitOK || !json.Valid([]byte(out)) || !strings.Contains(out, `"ow-1"`) {
		t.Errorf("--json 应输出服务端原始 JSON：%d %s", code, out)
	}
	// --agent 已退役：用法错误，不发请求
	code, _, errs = run("--agent", "claude-code")
	if code != ExitUsage || !strings.Contains(errs, "已退役") {
		t.Errorf("--agent 应退出 2 并说明退役：%d %s", code, errs)
	}
	if oldHits.Load() != 0 {
		t.Errorf("不应访问旧 /api/tasks：%d", oldHits.Load())
	}
}

func TestOldNumericIDsRetiredExit4ZeroRequests(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	cases := [][]string{
		{"show", "7"},
		{"show", "12345"},
		{"show", "/tasks/7"},
		{"show", "#7"},
		{"show", srv.URL + "/tasks/7"},
		{"show", "#/tasks/7"},
		{"cancel", "7"},
		{"retry", "7"},
		{"pause", "7"},
		{"resume", "7"},
		{"priority", "7", "high"},
		{"rework", "7", "--reason", "原因"},
		{"budget", "7"},
		{"acceptance", "7"},
		{"acceptance", "7", "--confirm"},
	}
	for _, args := range cases {
		var out, errs bytes.Buffer
		full := append(append([]string{}, args...), "--url", srv.URL)
		code := Run(context.Background(), full, &out, &errs)
		if code != ExitNotFound {
			t.Errorf("%v 应以退出码 4 拒绝，得到 %d（stderr=%s）", args, code, errs.String())
		}
		if !strings.Contains(errs.String(), "退役") {
			t.Errorf("%v 应提示已退役：%s", args, errs.String())
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("旧数字编号必须在本地拒绝，不得发任何请求，实际发出 %d 次", hits.Load())
	}

	// 其他非法任务号仍是用法的错误（退出码 2），同样不发请求
	for _, bad := range [][]string{{"show", "abc"}, {"cancel", "ow-"}, {"show", "ow-a/b"}} {
		var out, errs bytes.Buffer
		code := Run(context.Background(), append(append([]string{}, bad...), "--url", srv.URL), &out, &errs)
		if code != ExitUsage {
			t.Errorf("%v 应以退出码 2 拒绝，得到 %d（stderr=%s）", bad, code, errs.String())
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("非法编号也应在本地拒绝，实际发出 %d 次请求", hits.Load())
	}
}

func TestCLINeverApproves(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	// 任何子命令带 --approve / --auto-approve / --yes / --allow 一类选项：用法错误，不发请求
	for _, args := range [][]string{
		{"submit", "任务", "--approve"},
		{"submit", "任务", "--auto-approve"},
		{"submit", "任务", "--yes"},
		{"show", "ow-1", "--approve"},
		{"cancel", "ow-1", "--approve"},
		{"list", "--approve"},
		{"acceptance", "ow-1", "--approve"},
		{"acceptance", "ow-1", "--confirm", "--auto-approve"},
		{"rework", "ow-1", "--reason", "x", "--approve"},
	} {
		var out, errs bytes.Buffer
		code := Run(context.Background(), append(append([]string{}, args...), "--url", srv.URL), &out, &errs)
		if code != ExitUsage {
			t.Errorf("%v 应退出 2，得到 %d（stderr=%s）", args, code, errs.String())
		}
		if !strings.Contains(errs.String(), "不代用户批准") {
			t.Errorf("%v 应给出不代批准的说明：%s", args, errs.String())
		}
	}
	// 批准/决定类子命令：拒绝，不发请求
	for _, sub := range []string{"approve", "allow", "decisions", "decide", "answer"} {
		var out, errs bytes.Buffer
		code := Run(context.Background(), []string{sub, "ow-1", "--url", srv.URL}, &out, &errs)
		if code != ExitRejected {
			t.Errorf("%s 应以退出码 5 拒绝，得到 %d", sub, code)
		}
		if !strings.Contains(errs.String(), "不代用户批准") {
			t.Errorf("%s 应给出不代批准的说明：%s", sub, errs.String())
		}
	}
	// 验收退回必须写原因
	var out, errs bytes.Buffer
	code := Run(context.Background(), []string{"acceptance", "ow-1", "--reject", "--url", srv.URL}, &out, &errs)
	if code != ExitUsage || !strings.Contains(errs.String(), "原因") {
		t.Errorf("退回缺原因应退出 2 并说明：%d %s", code, errs.String())
	}
	if hits.Load() != 0 {
		t.Fatalf("被拒绝的代批准/缺原因命令不得发出任何请求，实际 %d 次", hits.Load())
	}
}

func TestActionMapping(t *testing.T) {
	type rec struct {
		path, body, session string
	}
	var mu sync.Mutex
	var recs []rec
	var detailReads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/session":
			fmt.Fprint(w, `{"token":"tok-act"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/workbench/tasks/ow-1":
			detailReads.Add(1)
			fmt.Fprint(w, `{"id":"ow-1","state":"waiting_review","round":2,"acceptance":{"status":"reviewing","round":2,"version":5}}`)
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/workbench/tasks/ow-1/"):
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			recs = append(recs, rec{path: r.URL.Path, body: string(raw), session: r.Header.Get("X-TGW-Session")})
			mu.Unlock()
			fmt.Fprint(w, `{"id":"ow-1","ok":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	run := func(args ...string) (int, string, string) {
		var out, errs bytes.Buffer
		code := Run(context.Background(), append(append([]string{}, args...), "--url", srv.URL), &out, &errs)
		return code, out.String(), errs.String()
	}
	lastRec := func() rec {
		mu.Lock()
		defer mu.Unlock()
		return recs[len(recs)-1]
	}
	bodyOf := func(r rec) map[string]any {
		var m map[string]any
		_ = json.Unmarshal([]byte(r.body), &m)
		return m
	}

	// cancel / retry / pause / resume
	for _, tc := range []struct {
		action, label string
	}{
		{"cancel", "已取消"}, {"retry", "已提交重试"}, {"pause", "已暂停"}, {"resume", "已继续"},
	} {
		code, out, errs := run(tc.action, "ow-1", "--request-id", "rid-"+tc.action, "--version", "5")
		if code != ExitOK || !strings.Contains(out, "任务 ow-1 "+tc.label) {
			t.Fatalf("%s 应成功：%d %s", tc.action, code, errs)
		}
		r := lastRec()
		if r.path != "/api/workbench/tasks/ow-1/"+tc.action {
			t.Errorf("%s 路径不对：%s", tc.action, r.path)
		}
		if r.session != "tok-act" {
			t.Errorf("%s 应带 X-TGW-Session：%q", tc.action, r.session)
		}
		b := bodyOf(r)
		if b["requestId"] != "rid-"+tc.action || b["version"] != float64(5) {
			t.Errorf("%s 请求体不对：%v", tc.action, b)
		}
	}

	// priority：位置参数与选项两种写法
	if code, out, errs := run("priority", "ow-1", "high", "--request-id", "rid-prio"); code != ExitOK || !strings.Contains(out, "优先级已调整为高") {
		t.Fatalf("priority 应成功：%d %s", code, errs)
	}
	if r := lastRec(); r.path != "/api/workbench/tasks/ow-1/priority" || bodyOf(r)["priority"] != "high" || bodyOf(r)["requestId"] != "rid-prio" {
		t.Errorf("priority 映射不对：%+v %s", r, r.body)
	}
	if code, _, _ := run("priority", "ow-1", "--priority", "low"); code != ExitOK || bodyOf(lastRec())["priority"] != "low" {
		t.Errorf("priority --priority 写法映射不对")
	}
	before := len(recs)
	if code, _, _ := run("priority", "ow-1", "urgent"); code != ExitUsage {
		t.Errorf("非法优先级应退出 2，得到 %d", code)
	}
	if len(recs) != before {
		t.Errorf("非法优先级不应发出请求")
	}

	// rework：缺 --round 时读取当前轮次；必须带原因
	if code, out, errs := run("rework", "ow-1", "--reason", "要改", "--request-id", "rid-rw"); code != ExitOK || !strings.Contains(out, "已退回返工（第 2 轮）") {
		t.Fatalf("rework 应成功：%d %s", code, errs)
	}
	r := lastRec()
	if r.path != "/api/workbench/tasks/ow-1/rework" {
		t.Errorf("rework 路径不对：%s", r.path)
	}
	if b := bodyOf(r); b["round"] != float64(2) || b["reason"] != "要改" || b["requestId"] != "rid-rw" {
		t.Errorf("rework 请求体不对：%v", b)
	}
	before = len(recs)
	if code, _, _ := run("rework", "ow-1", "--reason", "  "); code != ExitUsage {
		t.Errorf("rework 缺原因应退出 2，得到 %d", code)
	}
	if len(recs) != before {
		t.Errorf("rework 缺原因不应发请求")
	}
	// 指定 --round 时不额外读详情
	readsBefore := detailReads.Load()
	if code, _, errs := run("rework", "ow-1", "--reason", "再改", "--round", "3"); code != ExitOK {
		t.Fatalf("带 --round 的 rework 应成功：%d %s", code, errs)
	}
	if detailReads.Load() != readsBefore {
		t.Errorf("指定 --round 时不应再读任务详情")
	}
	if bodyOf(lastRec())["round"] != float64(3) {
		t.Errorf("rework --round 未映射：%v", bodyOf(lastRec()))
	}

	// budget append
	if code, out, errs := run("budget", "ow-1", "--request-id", "rid-bg"); code != ExitOK || !strings.Contains(out, "已追加一轮预算（第 2 轮）") {
		t.Fatalf("budget 应成功：%d %s", code, errs)
	}
	r = lastRec()
	if r.path != "/api/workbench/tasks/ow-1/budget/append" {
		t.Errorf("budget 路径不对：%s", r.path)
	}
	if b := bodyOf(r); b["round"] != float64(2) || b["requestId"] != "rid-bg" {
		t.Errorf("budget 请求体不对：%v", b)
	}
	// --json 原样输出
	code, out, _ := run("cancel", "ow-1", "--json")
	if code != ExitOK || !json.Valid([]byte(out)) || !strings.Contains(out, `"ok":true`) {
		t.Errorf("--json 应输出原始响应：%d %s", code, out)
	}
}

func TestAcceptanceCommands(t *testing.T) {
	var mu sync.Mutex
	var postBodies []map[string]any
	var postPath string
	var postSession string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/session":
			fmt.Fprint(w, `{"token":"tok-acc"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/workbench/tasks/ow-1/acceptance":
			fmt.Fprint(w, `{"taskId":"ow-1","round":2,"version":5,"status":"reviewing","reason":"人工确认","results":[{"name":"go","summary":"通过","durationMs":120}]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/workbench/tasks/ow-1/acceptance":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			postBodies = append(postBodies, body)
			postPath = r.URL.Path
			postSession = r.Header.Get("X-TGW-Session")
			mu.Unlock()
			if body["action"] == "reject" && body["reason"] == "冲突" {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, `{"error":{"code":"version_conflict","message":"验收版本已漂移"}}`)
				return
			}
			fmt.Fprint(w, `{"ok":true,"status":"passed"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/workbench/tasks/ow-2/acceptance":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":{"code":"not_found","message":"没有验收接口"}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/workbench/tasks/ow-2":
			fmt.Fprint(w, `{"id":"ow-2","state":"done","sessionId":"sess-2","acceptance":{"round":1,"version":3,"status":"passed"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	run := func(args ...string) (int, string, string) {
		var out, errs bytes.Buffer
		code := Run(context.Background(), append(append([]string{}, args...), "--url", srv.URL), &out, &errs)
		return code, out.String(), errs.String()
	}
	lastBody := func() map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return postBodies[len(postBodies)-1]
	}

	// 查看验收（GET）
	code, out, errs := run("acceptance", "ow-1")
	if code != ExitOK {
		t.Fatalf("查看验收应退出 0：%d %s", code, errs)
	}
	for _, want := range []string{"待确认", "第 2 轮", "go · 通过（120 ms）", "人工确认", srv.URL + "/workbench/#/task/ow-1"} {
		if !strings.Contains(out, want) {
			t.Errorf("验收输出缺少 %q：\n%s", want, out)
		}
	}
	code, out, _ = run("acceptance", "ow-1", "--json")
	if code != ExitOK || !json.Valid([]byte(out)) || !strings.Contains(out, `"reviewing"`) {
		t.Errorf("acceptance --json 应输出原始 JSON：%d %s", code, out)
	}

	// 仅重检：自动读取当前 round/version
	code, out, errs = run("acceptance", "ow-1", "--rerun", "--request-id", "rid-rerun")
	if code != ExitOK || !strings.Contains(out, "仅重检（第 2 轮）") {
		t.Fatalf("rerun 应成功：%d %s %s", code, out, errs)
	}
	if b := lastBody(); b["round"] != float64(2) || b["action"] != "rerun" || b["version"] != float64(5) || b["requestId"] != "rid-rerun" {
		t.Errorf("rerun 请求体不对：%v", b)
	}
	if _, has := lastBody()["reason"]; has {
		t.Errorf("rerun 不应带原因：%v", lastBody())
	}
	mu.Lock()
	if postPath != "/api/workbench/tasks/ow-1/acceptance" || postSession != "tok-acc" {
		t.Errorf("验收 POST 路径/会话不对：%s %q", postPath, postSession)
	}
	mu.Unlock()

	// 确认通过
	code, out, errs = run("acceptance", "ow-1", "--confirm", "--request-id", "rid-ok")
	if code != ExitOK || !strings.Contains(out, "确认通过") {
		t.Fatalf("confirm 应成功：%d %s %s", code, out, errs)
	}
	if b := lastBody(); b["action"] != "confirm" || b["round"] != float64(2) || b["version"] != float64(5) {
		t.Errorf("confirm 请求体不对：%v", b)
	}

	// 退回必须带原因，原因映射到请求体
	code, _, _ = run("acceptance", "ow-1", "--reject", "--reason", "不对")
	if code != ExitOK || lastBody()["action"] != "reject" || lastBody()["reason"] != "不对" {
		t.Errorf("reject 映射不对：%d %v", code, lastBody())
	}
	before := len(postBodies)
	code, _, errs = run("acceptance", "ow-1", "--reject")
	if code != ExitUsage || !strings.Contains(errs, "原因") {
		t.Errorf("reject 缺原因应退出 2：%d %s", code, errs)
	}
	if len(postBodies) != before {
		t.Errorf("reject 缺原因不应发请求")
	}

	// 显式 --round/--version 时直接提交，不再读验收
	code, out, errs = run("acceptance", "ow-1", "--confirm", "--round", "4", "--version", "9", "--json")
	if code != ExitOK || !json.Valid([]byte(out)) {
		t.Fatalf("带显式 round/version 的验收应成功并输出 JSON：%d %s %s", code, out, errs)
	}
	if b := lastBody(); b["round"] != float64(4) || b["version"] != float64(9) {
		t.Errorf("显式 round/version 未映射：%v（stderr=%s）", b, errs)
	}

	// 409 版本漂移：退出码 5
	code, _, errs = run("acceptance", "ow-1", "--reject", "--reason", "冲突")
	if code != ExitRejected || !strings.Contains(errs, "验收版本已漂移") {
		t.Errorf("验收 409 应退出 5 并带原因：%d %s", code, errs)
	}

	// 动作互斥与非法动作
	if code, _, _ := run("acceptance", "ow-1", "--confirm", "--rerun"); code != ExitUsage {
		t.Errorf("多个动作应退出 2，得到 %d", code)
	}
	if code, _, _ := run("acceptance", "ow-1", "--action", "approve"); code != ExitUsage {
		t.Errorf("非法验收动作应退出 2，得到 %d", code)
	}

	// GET 验收接口不存在（404）时退回任务详情里的验收摘要与深链
	code, out, errs = run("acceptance", "ow-2")
	if code != ExitOK || !strings.Contains(out, "已通过") || !strings.Contains(out, srv.URL+"/workbench/#/task/ow-2") ||
		!strings.Contains(out, srv.URL+"/workbench/#/s/sess-2") {
		t.Errorf("验收回退任务详情不对：%d %s %s", code, out, errs)
	}
}

func TestWorkbenchErrorsAndExitCodes(t *testing.T) {
	mode := atomic.Value{}
	mode.Store("ok")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load().(string) {
		case "disabled":
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"error":{"code":"workbench_disabled","message":"工作台未启用"}}`)
		case "bad-request":
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"code":"invalid_request","message":"请求字段不合法"}}`)
		default:
			switch r.URL.Path {
			case "/api/session":
				fmt.Fprint(w, `{"token":"t"}`)
			case "/api/projects":
				fmt.Fprint(w, `[]`)
			case "/api/workbench/plans":
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":{"code":"invalid_request","message":"请求字段不合法"}}`)
			default:
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"error":{"code":"not_found","message":"任务不存在"}}`)
			}
		}
	}))
	defer srv.Close()
	run := func(args ...string) (int, string) {
		var out, errs bytes.Buffer
		code := Run(context.Background(), append(append([]string{}, args...), "--url", srv.URL), &out, &errs)
		return code, errs.String()
	}

	// 503 workbench_disabled：明确说明工作台未启用（不伪装成空列表），非零退出
	mode.Store("disabled")
	code, errs := run("list")
	if code != ExitRejected || !strings.Contains(errs, "工作台未启用") || !strings.Contains(errs, "工作台未启用") {
		t.Errorf("503 workbench_disabled 应明确报错并退出 5：%d %s", code, errs)
	}
	code, errs = run("submit", "任务", "--no-spec")
	if code != ExitRejected || !strings.Contains(errs, "工作台未启用") {
		t.Errorf("提交遇到 503 应退出 5 并说明：%d %s", code, errs)
	}

	// 400 invalid_request：用法错误（退出码 2）
	mode.Store("ok")
	code, errs = run("submit", "任务", "--no-spec")
	if code != ExitUsage || !strings.Contains(errs, "请求字段不合法") {
		t.Errorf("400 invalid_request 应退出 2：%d %s", code, errs)
	}

	// 404 ow- 任务不存在：退出码 4
	code, errs = run("show", "ow-404")
	if code != ExitNotFound || !strings.Contains(errs, "没有任务 ow-404") {
		t.Errorf("404 应退出 4：%d %s", code, errs)
	}
}
