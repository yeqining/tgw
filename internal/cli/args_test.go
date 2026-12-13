package cli

// T121：命令行参数解析与全退出码映射的单元测试（contracts/cli.md 第 4、5 节）。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseSubmitArgs(t *testing.T) {
	fakeWd := func() (string, error) { return filepath.Join("D:", "work", "proj"), nil }

	// 默认值：cwd 取当前目录，priority 为 medium，位置参数在选项前面也能解析
	o, err := parseSubmitArgs([]string{"实现登录接口", "--follow", "--json", "--no-spec"}, fakeWd)
	if err != nil {
		t.Fatalf("应解析成功：%v", err)
	}
	if o.Prompt != "实现登录接口" || o.Priority != "medium" || !o.Follow || !o.JSON || !o.NoSpec {
		t.Errorf("解析结果不对：%+v", o)
	}
	if o.Cwd != filepath.Join("D:", "work", "proj") {
		t.Errorf("默认 --cwd 应为当前目录，得到 %q", o.Cwd)
	}

	// --prompt-file 读入任务描述，且支持 --priority high / low
	pf := filepath.Join(t.TempDir(), "prompt.txt")
	if err := os.WriteFile(pf, []byte("  从文件读的任务描述  \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	o, err = parseSubmitArgs([]string{"--prompt-file", pf, "--priority", "high"}, fakeWd)
	if err != nil || o.Prompt != "从文件读的任务描述" || o.Priority != "high" {
		t.Fatalf("--prompt-file 解析失败：%+v err=%v", o, err)
	}

	// 互斥与非法取值都应返回错误（退出码 2）
	badCases := []struct {
		name string
		args []string
		want string
	}{
		{"两者都不给", []string{"--priority", "high"}, "位置参数或 --prompt-file"},
		{"空白位置参数算没给", []string{"   \t\n"}, "位置参数或 --prompt-file"},
		{"两者都给", []string{"直接描述", "--prompt-file", pf}, "位置参数或 --prompt-file"},
		{"提示词文件不存在", []string{"--prompt-file", filepath.Join(t.TempDir(), "nope.txt")}, "读取 --prompt-file"},
		{"非法优先级", []string{"任务", "--priority", "urgent"}, "无效的优先级"},
		{"spec 与 no-spec 互斥", []string{"任务", "--spec", "a.md", "--no-spec"}, "不能同时使用"},
		{"未知选项", []string{"任务", "--unknown-flag"}, "参数错误"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseSubmitArgs(tc.args, fakeWd); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s：期望包含 %q 的错误，得到 %v", tc.name, tc.want, err)
			}
		})
	}
}

func TestDiffNewLines(t *testing.T) {
	// 普通追加
	got := diffNewLines([]string{"a", "b"}, []string{"a", "b", "c", "d"})
	if !slices.Equal(got, []string{"c", "d"}) {
		t.Errorf("普通追加不对：%v", got)
	}
	// 无新增
	if got := diffNewLines([]string{"a", "b"}, []string{"a", "b"}); len(got) != 0 {
		t.Errorf("无新增应为空：%v", got)
	}
	// 环形缓冲滑出（旧前缀被顶掉）
	got = diffNewLines([]string{"1", "2", "3"}, []string{"2", "3", "4", "5"})
	if !slices.Equal(got, []string{"4", "5"}) {
		t.Errorf("环形缓冲滑出应只返回新行 4,5，得到 %v", got)
	}
}

// TestExitCodesAllContracts 逐条验证 contracts/cli.md 第 5 节的每一个退出码：0、1、2、3、4、5、130。
func TestExitCodesAllContracts(t *testing.T) {
	// 启动一个模拟 TGW HTTP 服务，可按路径返回各种状态与 SSE 事件
	var cancelCalled atomic.Int32
	var sessionHeader atomic.Value
	var followState atomic.Value
	followState.Store("running")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/session":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"tok-cli-test"}`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/tasks":
			sessionHeader.Store(r.Header.Get("X-TGW-Session"))
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			p, _ := body["prompt"].(string)
			switch p {
			case "need-spec":
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"error":{"code":"spec_missing","message":"缺少规格文档","guide":"/speckit.specify\n--no-spec"}}`))
			case "multi-spec":
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"error":{"code":"spec_ambiguous","message":"多份规格文档","candidates":["/a/spec.md","/b/spec.md"]}}`))
			case "no-agent":
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"error":{"code":"no_agent_enabled","message":"没有任何 agent 已启用"}}`))
			default:
				w.WriteHeader(http.StatusAccepted)
				_, _ = w.Write([]byte(`{"id":7,"title":"demo","priority":"high","effectivePriority":"high","state":"queued","agent":{"id":1,"name":"claude-code"}}`))
			}

		case r.Method == http.MethodGet && r.URL.Path == "/api/tasks":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"id":7,"title":"demo","priority":"high","effectivePriority":"high","state":"running","agent":{"id":1,"name":"claude-code"},"inputTokens":1200,"outputTokens":300}],"total":1}`))

		case r.Method == http.MethodGet && r.URL.Path == "/api/tasks/7":
			st := followState.Load().(string)
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"id":7,"title":"demo","cwd":"/work","priority":"high","effectivePriority":"high","state":%q,"stateSince":1700000000000,"agent":{"id":1,"name":"claude-code"},"runs":[{"runId":"r1","seq":1}],"events":[{"id":1,"at":1700000000000,"fromState":"running","toState":%q,"reason":"模拟变更","source":"auto"}],"outputTail":"line1\nline2"}`, st, st)

		case r.Method == http.MethodGet && r.URL.Path == "/api/tasks/999":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"任务不存在"}}`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/tasks/999/cancel":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"任务不存在"}}`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/tasks/7/cancel":
			cancelCalled.Add(1)
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"id":7,"state":"cancelled"}`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/tasks/7/retry":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"not_retryable","message":"已完成的任务不能重试"}}`))

		case r.Method == http.MethodGet && r.URL.Path == "/api/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			fl, _ := w.(http.Flusher)
			_, _ = w.Write([]byte(": ok\n\n"))
			if fl != nil {
				fl.Flush()
			}
			// 保持打开直到客户端断开，周期推送一次 tasks.changed
			tkr := time.NewTicker(40 * time.Millisecond)
			defer tkr.Stop()
			for {
				select {
				case <-r.Context().Done():
					return
				case <-tkr.C:
					_, _ = w.Write([]byte("event: tasks.changed\ndata: {\"taskIds\":[7]}\n\n"))
					if fl != nil {
						fl.Flush()
					}
				}
			}

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	runCLI := func(ctx context.Context, args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		code := Run(ctx, args, &out, &errBuf)
		return code, out.String(), errBuf.String()
	}

	// 退出码 0：submit 成功，且自动带了 X-TGW-Session
	code, out, errOut := runCLI(context.Background(), "submit", "好任务", "--priority", "high", "--no-spec", "--url", srv.URL)
	if code != ExitOK || !strings.Contains(out, "任务 #7 已提交") || errOut != "" {
		t.Errorf("submit 成功期望退出码 0，得到 code=%d out=%q err=%q", code, out, errOut)
	}
	if got, _ := sessionHeader.Load().(string); got != "tok-cli-test" {
		t.Errorf("写操作应自动带上 X-TGW-Session=tok-cli-test，得到 %q", got)
	}
	// 第二行的「查看详情」是一个看板页面地址（不是接口地址），路径是 /tasks/<编号>。
	// 看板用的是 BrowserRouter，不是 hash 路由：带 # 的地址会落到首页而不是这个任务。
	if want := srv.URL + "/tasks/7"; !strings.Contains(out, "查看详情："+want) {
		t.Errorf("submit 的第二行应包含可直达该任务的看板链接 %q，得到 %q", want, out)
	}
	if strings.Contains(out, "#/tasks") {
		t.Errorf("看板链接不应使用 hash 路由写法（看板是 BrowserRouter，#/tasks/7 打不开任务详情），得到 %q", out)
	}

	// 退出码 0：list 正常输出中文状态名与 token
	code, out, _ = runCLI(context.Background(), "list", "--url", srv.URL)
	if code != ExitOK || !strings.Contains(out, "执行中") || !strings.Contains(out, "1.5k") {
		t.Errorf("list 期望退出码 0 且含中文状态与 token，得到 code=%d out=%q", code, out)
	}

	// 退出码 0：show --follow 到达 done
	followState.Store("done")
	code, out, _ = runCLI(context.Background(), "show", "7", "--follow", "--url", srv.URL)
	if code != ExitOK || !strings.Contains(out, "line1") {
		t.Errorf("show --follow 到 done 应退出码 0，得到 code=%d out=%q", code, out)
	}

	// 退出码 1：--follow 到达 failed 和 cancelled
	for _, st := range []string{"failed", "cancelled"} {
		followState.Store(st)
		code, _, _ = runCLI(context.Background(), "show", "7", "--follow", "--url", srv.URL)
		if code != ExitTaskFailed {
			t.Errorf("show --follow 到 %s 应退出码 1，得到 %d", st, code)
		}
	}

	// 退出码 2：用法错误、缺少规格文档、多份规格文档
	code, _, _ = runCLI(context.Background(), "submit", "--url", srv.URL)
	if code != ExitUsage {
		t.Errorf("缺少描述应退出码 2，得到 %d", code)
	}
	code, _, errOut = runCLI(context.Background(), "submit", "need-spec", "--url", srv.URL)
	if code != ExitUsage || !strings.Contains(errOut, "/speckit.specify") || !strings.Contains(errOut, "--no-spec") {
		t.Errorf("缺少规格文档应退出码 2 并打印引导，得到 code=%d err=%q", code, errOut)
	}
	code, _, errOut = runCLI(context.Background(), "submit", "multi-spec", "--url", srv.URL)
	if code != ExitUsage || !strings.Contains(errOut, "/a/spec.md") || !strings.Contains(errOut, "--spec") {
		t.Errorf("多份规格文档应退出码 2 并列候选，得到 code=%d err=%q", code, errOut)
	}

	// 退出码 3：无法连接 TGW
	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := "http://" + deadLn.Addr().String()
	deadLn.Close()
	code, _, errOut = runCLI(context.Background(), "list", "--url", deadAddr)
	if code != ExitConnect || !strings.Contains(errOut, "无法连接 TGW") || !strings.Contains(errOut, "请先启动 TGW") {
		t.Errorf("无法连接应退出码 3 并提示先启动，得到 code=%d err=%q", code, errOut)
	}

	// 退出码 4：任务不存在（show / cancel）
	code, _, errOut = runCLI(context.Background(), "show", "999", "--url", srv.URL)
	if code != ExitNotFound || !strings.Contains(errOut, "没有任务 #999") {
		t.Errorf("show 404 应退出码 4，得到 code=%d err=%q", code, errOut)
	}
	code, _, errOut = runCLI(context.Background(), "cancel", "999", "--url", srv.URL)
	if code != ExitNotFound || !strings.Contains(errOut, "没有任务 #999") {
		t.Errorf("cancel 404 应退出码 4，得到 code=%d err=%q", code, errOut)
	}

	// 退出码 5：409（操作被拒绝）与 422（无可用 agent）
	code, _, errOut = runCLI(context.Background(), "retry", "7", "--url", srv.URL)
	if code != ExitRejected || !strings.Contains(errOut, "不能重试") {
		t.Errorf("409 应退出码 5，得到 code=%d err=%q", code, errOut)
	}
	code, _, errOut = runCLI(context.Background(), "submit", "no-agent", "--no-spec", "--url", srv.URL)
	if code != ExitRejected || !strings.Contains(errOut, "没有任何 agent 已启用") {
		t.Errorf("422 no_agent_enabled 应退出码 5，得到 code=%d err=%q", code, errOut)
	}

	// 退出码 130：跟随模式按 Ctrl+C（ctx 取消）→ 断开跟随但不发取消请求
	followState.Store("running")
	cancelCalled.Store(0)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	code, _, _ = runCLI(ctx, "show", "7", "--follow", "--url", srv.URL)
	if code != ExitInterrupted {
		t.Errorf("跟随模式被中断应退出码 130，得到 %d", code)
	}
	if cancelCalled.Load() != 0 {
		t.Errorf("Ctrl+C 断开跟随不应向服务端发取消请求，却收到了 %d 次", cancelCalled.Load())
	}
}
