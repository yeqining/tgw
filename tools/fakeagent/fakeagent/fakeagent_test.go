package fakeagent

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseScript(t *testing.T) {
	s, err := ParseScript([]byte(`[{"call":2},{"sleepMs":10,"print":"hi"},{"exit":3}]`))
	if err != nil || len(s) != 3 || s[0].Call != 2 || s[1].SleepMS != 10 || s[1].Print != "hi" ||
		s[2].Exit == nil || *s[2].Exit != 3 {
		t.Fatalf("解析不对：%+v err=%v", s, err)
	}
	// {"steps":[...]} 的写法
	s, err = ParseScript([]byte(`{"steps":[{"report":"none"}]}`))
	if err != nil || len(s) != 1 || s[0].Report != "none" {
		t.Fatalf("steps 写法解析不对：%+v err=%v", s, err)
	}
	if _, err := ParseScript([]byte(``)); err == nil {
		t.Error("空脚本应报错")
	}
	if _, err := ParseScript([]byte(`{"call":1}`)); err == nil {
		t.Error("对象但没有 steps 应报错或得到空脚本")
	}
}

func TestReadEnv(t *testing.T) {
	get := map[string]string{
		"ANTHROPIC_BASE_URL":       "http://127.0.0.1:8787",
		"ANTHROPIC_AUTH_TOKEN":     "sk-tgw-abc",
		"ANTHROPIC_MODEL":          "claude-x",
		"ANTHROPIC_CUSTOM_HEADERS": "X-Other: 1\nX-TGW-Task-Run: run-123",
	}
	e := ReadEnv(func(k string) string { return get[k] })
	if e.BaseURL != "http://127.0.0.1:8787" || e.Key != "sk-tgw-abc" || e.Model != "claude-x" || e.RunID != "run-123" {
		t.Errorf("Claude Code 写法读出不对：%+v", e)
	}
	// Codex 的写法
	get = map[string]string{"TGW_BASE_URL": "http://127.0.0.1:8787", "TGW_AGENT_KEY": "k", "TGW_AGENT_RUN_ID": "r2"}
	e = ReadEnv(func(k string) string { return get[k] })
	if e.RunID != "r2" || e.Key != "k" || e.BaseURL != "http://127.0.0.1:8787" {
		t.Errorf("Codex 写法读出不对：%+v", e)
	}
}

// runTry 执行脚本并返回输出、退出码与错误（不因错误中止测试）。
func runTry(t *testing.T, kind Kind, script string, env Env, srv *httptest.Server) (string, int, error) {
	t.Helper()
	s, err := ParseScript([]byte(script))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if srv != nil {
		env.BaseURL = srv.URL
	}
	r := New(Options{Script: s, Kind: kind, Env: env, Out: &out, Err: &out})
	code, err := r.Run(context.Background())
	return out.String(), code, err
}

// run 执行脚本；出错时中止测试。
func run(t *testing.T, kind Kind, script string, env Env, srv *httptest.Server) (string, int) {
	t.Helper()
	out, code, err := runTry(t, kind, script, env, srv)
	if err != nil {
		t.Fatalf("运行失败：%v\n输出：\n%s", err, out)
	}
	return out, code
}

func TestReportFormats(t *testing.T) {
	// 默认 done：Claude Code 格式
	out, code := run(t, KindClaudeCode, `[{"exit":0}]`, Env{}, nil)
	if code != 0 {
		t.Fatalf("退出码应为 0，得到 %d", code)
	}
	var ev map[string]any
	line := lastJSONLine(t, out)
	if err := json.Unmarshal([]byte(line), &ev); err != nil {
		t.Fatal(err)
	}
	if ev["type"] != "result" || ev["subtype"] != "success" || ev["is_error"] != false {
		t.Errorf("Claude Code 完成标志不对：%s", line)
	}
	// Codex 格式
	out, _ = run(t, KindCodex, `[{"exit":0}]`, Env{}, nil)
	if line := lastJSONLine(t, out); !strings.Contains(line, `"type":"turn.completed"`) {
		t.Errorf("Codex 完成标志不对：%s", line)
	}
	// none：什么都不打印，退出码 0（假成功）
	out, code = run(t, KindClaudeCode, `[{"report":"none"},{"exit":0}]`, Env{}, nil)
	if code != 0 || strings.Contains(out, "result") || strings.TrimSpace(out) != "" {
		t.Errorf("none 不应打印完成标志：q=%s code=%d", out, code)
	}
	// failed
	out, code = run(t, KindClaudeCode, `[{"report":"failed"},{"exit":1}]`, Env{}, nil)
	line = lastJSONLine(t, out)
	_ = json.Unmarshal([]byte(line), &ev)
	if code != 1 || ev["is_error"] != true {
		t.Errorf("failed 标志不对：%s code=%d", line, code)
	}
	out, _ = run(t, KindCodex, `[{"report":"failed"},{"exit":1}]`, Env{}, nil)
	if line := lastJSONLine(t, out); !strings.Contains(line, `"turn.failed"`) {
		t.Errorf("Codex 失败标志不对：%s", line)
	}
	// 显式 report 后，Exit 不再补默认标志
	out, _ = run(t, KindClaudeCode, `[{"report":"none"},{"print":"x"},{"exit":0}]`, Env{}, nil)
	if strings.Contains(out, "result") {
		t.Errorf("显式 none 之后不应再补默认标志：%q", out)
	}
	// session：Claude Code 的 system/init，Codex 的 thread.started
	out, _ = run(t, KindClaudeCode, `[{"session":"sess-1"},{"exit":0}]`, Env{Model: "m"}, nil)
	line = strings.SplitN(out, "\n", 2)[0]
	_ = json.Unmarshal([]byte(line), &ev)
	if ev["type"] != "system" || ev["subtype"] != "init" || ev["session_id"] != "sess-1" {
		t.Errorf("Claude Code 会话事件不对：%s", line)
	}
	out, _ = run(t, KindCodex, `[{"session":"th-1"},{"exit":0}]`, Env{}, nil)
	line = strings.SplitN(out, "\n", 2)[0]
	_ = json.Unmarshal([]byte(line), &ev)
	if ev["type"] != "thread.started" || ev["thread_id"] != "th-1" {
		t.Errorf("Codex 会话事件不对：%s", line)
	}
	// print 与 sleep
	out, _ = run(t, KindClaudeCode, `[{"print":"hello"},{"exit":0}]`, Env{}, nil)
	if !strings.HasPrefix(out, "hello\n") {
		t.Errorf("print 不对：%q", out)
	}
}

func lastJSONLine(t *testing.T, out string) string {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return lines[len(lines)-1]
}

// TestCallGatewayReadsToEOF：调用网关带 X-TGW-Task-Run；响应体分块发送，必须读到 EOF 才算完成。
func TestCallGatewayReadsToEOF(t *testing.T) {
	var gotRun, gotModel, gotAuth string
	var chunks int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRun, gotAuth = r.Header.Get("X-TGW-Task-Run"), r.Header.Get("Authorization")
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotModel = body.Model
		w.Header().Set("Content-Type", "text/event-stream")
		f := w.(http.Flusher)
		for i := 0; i < 3; i++ {
			chunks++
			fmt := `event: content_block_delta`
			_, _ = w.Write([]byte("data: " + fmt + "\n\n"))
			f.Flush()
			time.Sleep(5 * time.Millisecond)
		}
	}))
	defer srv.Close()

	// 用一个通道观察「读完 EOF」发生在全部 3 块发出之后
	done := make(chan int, 1)
	go func() {
		_, code := run(t, KindClaudeCode, `[{"call":2,"model":"sub-model"},{"exit":0}]`, Env{Key: "sk-tgw-x", RunID: "run-9"}, srv)
		done <- code
	}()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("退出码应为 0，得到 %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("超时：没有读到 EOF")
	}
	if gotRun != "run-9" || gotModel != "sub-model" || gotAuth != "Bearer sk-tgw-x" {
		t.Errorf("请求头或模型不对：run=%q model=%q auth=%q", gotRun, gotModel, gotAuth)
	}
	if chunks != 6 {
		t.Errorf("两次调用各应收到 3 块，服务端共发 6 块，得到 %d", chunks)
	}
}

// TestCallGatewayOpenAIProtocol：TGW_FAKE_PROTOCOL=openai 时走 /v1/chat/completions。
func TestCallGatewayOpenAIProtocol(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	_, code := run(t, KindCodex, `[{"call":1},{"exit":0}]`, Env{Key: "k", RunID: "r", Protocol: "openai"}, srv)
	if code != 0 || path != "/v1/chat/completions" {
		t.Errorf("code=%d path=%s", code, path)
	}
}

// TestCallGatewayFailure：网关返回非 200 时退出码 1。
func TestCallGatewayFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"rate"}`))
	}))
	defer srv.Close()
	if _, code, err := runTry(t, KindClaudeCode, `[{"call":1},{"exit":0}]`, Env{Key: "k", RunID: "r"}, srv); code != 1 || err == nil {
		t.Errorf("网关 429 时假 agent 应以 1 退出并报错，得到 code=%d err=%v", code, err)
	}
	// 没有地址或 Key
	if _, code, err := runTry(t, KindClaudeCode, `[{"call":1}]`, Env{}, nil); code != 1 || err == nil {
		t.Errorf("没有接入条件应以 1 退出并报错，得到 code=%d err=%v", code, err)
	}
}

// TestSessionMemory：假 agent 用文件模拟「会话」——记住的话只属于那个会话，带着同一个标识续接才能答出来，
// 换一个标识（或首次执行）答不出来。这是 SC-102「续接同一个会话」在假 agent 上的依据。
func TestSessionMemory(t *testing.T) {
	dir := t.TempDir()
	env := Env{SessionDir: dir}
	script := `[{"session":"sess-A"},{"remember":"暗号：石榴"},{"recall":true},{"exit":0}]`

	// 首次执行：报出会话标识、记住一句话；recall 在它之后，所以这一次就把这句话答出来
	out, code := run(t, KindClaudeCode, script, env, nil)
	if code != 0 || !strings.Contains(out, `"session_id":"sess-A"`) || !strings.Contains(out, "暗号：石榴") {
		t.Fatalf("首次执行应报出会话标识并记住：code=%d\n%s", code, out)
	}
	// 记录以会话标识命名，在给定的目录下
	if _, err := os.Stat(filepath.Join(dir, "sess-A")); err != nil {
		t.Fatalf("会话记录应写在 <目录>/sess-A：%v", err)
	}

	// 带着同一个标识续接：脚本不再写 session，也能答出之前记下的话
	r := New(Options{
		Script: mustScript(t, `[{"recall":true},{"exit":0}]`), Kind: KindClaudeCode, Env: env, Resume: "sess-A",
	})
	var buf bytes.Buffer
	r.Out = &buf
	if code, err := r.Run(context.Background()); code != 0 || err != nil || !strings.Contains(buf.String(), "暗号：石榴") {
		t.Fatalf("续接同一会话应能答出之前记下的话：code=%d err=%v\n%s", code, err, buf.String())
	}

	// 换一个标识续接：那个会话什么都没记过，答不出来
	r = New(Options{
		Script: mustScript(t, `[{"recall":true},{"exit":0}]`), Kind: KindClaudeCode, Env: env, Resume: "sess-B",
	})
	buf.Reset()
	r.Out = &buf
	if code, err := r.Run(context.Background()); code != 0 || err != nil || strings.Contains(buf.String(), "暗号") {
		t.Fatalf("别的会话不应答出这句话：code=%d err=%v\n%s", code, err, buf.String())
	}

	// remember 对已记过的会话不覆盖：同一份脚本在续接时答出的仍是原来那句。
	// 先把记录改掉，再带着同一个标识、用与首次执行相同的脚本跑一遍。
	file := filepath.Join(dir, "sess-A")
	if err := os.WriteFile(file, []byte("外部改过的话\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r = New(Options{Script: mustScript(t, script), Kind: KindClaudeCode, Env: env, Resume: "sess-A"})
	buf.Reset()
	r.Out = &buf
	if code, err := r.Run(context.Background()); code != 0 || err != nil {
		t.Fatalf("续接执行应成功：code=%d err=%v", code, err)
	}
	if out := buf.String(); !strings.Contains(out, "外部改过的话") || strings.Contains(out, "暗号：石榴") {
		t.Fatalf("续接时 remember 不应覆盖已有的会话内容：\n%s", out)
	}
	// 它报出的仍是传入的会话标识（续接的是同一个会话）
	if !strings.Contains(buf.String(), `"session_id":"sess-A"`) {
		t.Errorf("续接执行应报出同一个会话标识：\n%s", buf.String())
	}

	// session 步骤写 "new"：模仿真实 agent——首次执行生成新标识（每次都不同），续接时报被续接的那个。
	// 于是「两次执行是不是同一个会话」在输出里如实体现，续接与否可以被外部观察。
	id := func(resume string) string {
		t.Helper()
		r := New(Options{Script: mustScript(t, `[{"session":"new"},{"exit":0}]`), Kind: KindClaudeCode, Env: env, Resume: resume})
		var b bytes.Buffer
		r.Out = &b
		if code, err := r.Run(context.Background()); code != 0 || err != nil {
			t.Fatalf("执行应成功：code=%d err=%v", code, err)
		}
		var ev struct {
			SessionID string `json:"session_id"`
		}
		line := strings.SplitN(b.String(), "\n", 2)[0]
		if err := json.Unmarshal([]byte(line), &ev); err != nil || ev.SessionID == "" {
			t.Fatalf("应报出会话标识：%s（%v）", line, err)
		}
		return ev.SessionID
	}
	a, b := id(""), id("")
	if a == b {
		t.Errorf("两次首次执行应各自生成不同的会话标识，得到两个 %q", a)
	}
	if got := id("sess-fixed"); got != "sess-fixed" {
		t.Errorf("续接时应报被续接的标识 sess-fixed，得到 %q", got)
	}

	// 没有给会话目录：remember / recall 什么都不做，也不报错
	out, code = run(t, KindClaudeCode, `[{"remember":"x"},{"recall":true},{"exit":0}]`, Env{}, nil)
	if code != 0 || strings.Contains(out, "x\n") {
		t.Errorf("没有会话目录时 remember / recall 应什么都不做：code=%d\n%s", code, out)
	}
}

// TestUnlessResume：unlessResume 的步骤只在首次执行里执行，续接时跳过——同一份脚本在两次执行里表现不同。
func TestUnlessResume(t *testing.T) {
	env := Env{SessionDir: t.TempDir()}
	script := `[{"session":"new"},{"print":"每次都打印"},{"print":"只有首次","unlessResume":true},{"exit":0}]`

	first, code := run(t, KindClaudeCode, script, env, nil)
	if code != 0 || !strings.Contains(first, "每次都打印") || !strings.Contains(first, "只有首次") {
		t.Fatalf("首次执行应两行都打印：code=%d\n%s", code, first)
	}
	// 取首次执行报出的标识，带着它续接
	var ev struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(strings.SplitN(first, "\n", 2)[0]), &ev); err != nil || ev.SessionID == "" {
		t.Fatalf("应报出会话标识：%v", err)
	}
	r := New(Options{Script: mustScript(t, script), Kind: KindClaudeCode, Env: env, Resume: ev.SessionID})
	var buf bytes.Buffer
	r.Out = &buf
	if code, err := r.Run(context.Background()); code != 0 || err != nil {
		t.Fatalf("续接执行应成功：code=%d err=%v", code, err)
	}
	if out := buf.String(); !strings.Contains(out, "每次都打印") || strings.Contains(out, "只有首次") {
		t.Errorf("续接时应跳过 unlessResume 的步骤：\n%s", out)
	}
	// 解析：字段名是 unlessResume
	s := mustScript(t, `[{"sleepMs":5,"unlessResume":true}]`)
	if len(s) != 1 || !s[0].UnlessResume || s[0].SleepMS != 5 {
		t.Errorf("unlessResume 解析不对：%+v", s)
	}
}

func mustScript(t *testing.T, s string) Script {
	t.Helper()
	parsed, err := ParseScript([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func TestSubagentModelPlaceholder(t *testing.T) {
	var models []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		models = append(models, body.Model)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	script := `[{"call":1},{"call":1,"model":"$subagent"},{"exit":0}]`
	// 未设 CLAUDE_CODE_SUBAGENT_MODEL → 只调主模型 1 次
	run(t, KindClaudeCode, script, Env{Key: "sk-k", Model: "main-m"}, srv)
	if len(models) != 1 || models[0] != "main-m" {
		t.Fatalf("未配子 agent 模型时应只调主模型 1 次，得到 %v", models)
	}
	// 设置 CLAUDE_CODE_SUBAGENT_MODEL → 先主模型、再子模型
	models = nil
	e := ReadEnv(func(k string) string {
		switch k {
		case "ANTHROPIC_BASE_URL":
			return srv.URL
		case "ANTHROPIC_AUTH_TOKEN":
			return "sk-k"
		case "ANTHROPIC_MODEL":
			return "main-m"
		case "CLAUDE_CODE_SUBAGENT_MODEL":
			return "sub-m"
		}
		return ""
	})
	run(t, KindClaudeCode, script, e, srv)
	if len(models) != 2 || models[0] != "main-m" || models[1] != "sub-m" {
		t.Fatalf("配了子 agent 模型时应先调 main-m 再调 sub-m，得到 %v", models)
	}
}
