package cli

// 命令行参数解析与全退出码映射的单元测试（contracts/cli.md 第 4、5 节；v0.5 面向工作台接口）。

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
	if o.Prompt != "实现登录接口" || o.Priority != "medium" || !o.Follow || !o.JSON || !o.NoSpec || o.Kind != "instant" {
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

	// 计划参数：--once-at 自动推断 once；--cron 自动推断 cron；--kind 显式指定
	o, err = parseSubmitArgs([]string{"提醒", "--once-at", "2026-12-27T15:00:00+08:00"}, fakeWd)
	if err != nil || o.Kind != "once" || o.OnceAt != "2026-12-27T15:00:00+08:00" {
		t.Fatalf("--once-at 解析失败：%+v err=%v", o, err)
	}
	o, err = parseSubmitArgs([]string{"巡检", "--kind", "cron", "--cron", "0 9 * * *", "--tz", "Asia/Shanghai"}, fakeWd)
	if err != nil || o.Kind != "cron" || o.Cron != "0 9 * * *" || o.TZ != "Asia/Shanghai" {
		t.Fatalf("--cron 解析失败：%+v err=%v", o, err)
	}
	o, err = parseSubmitArgs([]string{"任务", "--request-id", "  fixed-1  ", "--budget-model", "10", "--budget-tool", "20", "--budget-debug", "3"}, fakeWd)
	if err != nil || o.RequestID != "fixed-1" || o.Budget == nil || o.Budget.Model != 10 || o.Budget.Tool != 20 || o.Budget.Debug != 3 {
		t.Fatalf("请求号与预算解析失败：%+v err=%v", o, err)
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
		{"agent 已退役", []string{"任务", "--agent", "claude-code"}, "--agent"},
		{"once 缺时间", []string{"任务", "--kind", "once"}, "--once-at"},
		{"cron 缺表达式", []string{"任务", "--kind", "cron"}, "--cron"},
		{"非法 kind", []string{"任务", "--kind", "later"}, "无效的 --kind"},
		{"instant 带 cron", []string{"任务", "--cron", "0 9 * * *", "--kind", "instant"}, "instant"},
		{"非法 once-at", []string{"任务", "--once-at", "明天"}, "无效的 --once-at"},
		{"负预算", []string{"任务", "--budget-model", "-1"}, "预算"},
		{"代批准", []string{"任务", "--approve"}, "不代用户批准"},
		{"自动批准", []string{"任务", "--auto-approve"}, "不代用户批准"},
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
	var cancelCalled atomic.Int32
	var decisionCalled atomic.Int32
	var oldRouteCalled atomic.Int32
	var sessionHeader atomic.Value
	var followState atomic.Value
	followState.Store("running")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/tasks") {
			oldRouteCalled.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":"scheduler_unavailable","message":"旧任务接口已退役"}}`))
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/session":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"tok-cli-test"}`))

		case r.Method == http.MethodGet && r.URL.Path == "/api/projects":
			_, _ = w.Write([]byte(`[]`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/workbench/plans":
			sessionHeader.Store(r.Header.Get("X-TGW-Session"))
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			p, _ := body["instruction"].(string)
			switch p {
			case "need-spec":
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"error":{"code":"spec_missing","message":"缺少规格文档","guide":"/speckit.specify\n--no-spec"}}`))
			case "multi-spec":
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"error":{"code":"spec_ambiguous","message":"多份规格文档","candidates":["/a/spec.md","/b/spec.md"]}}`))
			case "conflict":
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"request_conflict","message":"同一请求号的内容不同"}}`))
			default:
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"planId":"plan-7","taskId":"ow-7","state":"queued","priority":"high","sessionId":"sess-7"}`))
			}

		case r.Method == http.MethodGet && r.URL.Path == "/api/workbench/tasks":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"id":"ow-7","title":"demo","priority":"high","state":"running","inputTokens":1200,"outputTokens":300}]}`))

		case r.Method == http.MethodGet && r.URL.Path == "/api/workbench/tasks/ow-7":
			st := followState.Load().(string)
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"id":"ow-7","title":"demo","cwd":"/work","priority":"high","state":%q,"stateSince":1700000000000,"events":[{"id":1,"at":1700000000000,"toState":%q,"reason":"模拟变更"}],"outputTail":"line1\nline2"}`, st, st)

		case r.Method == http.MethodGet && r.URL.Path == "/api/workbench/tasks/ow-999":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"任务不存在"}}`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/workbench/tasks/ow-999/cancel":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"任务不存在"}}`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/workbench/tasks/ow-7/cancel":
			cancelCalled.Add(1)
			_, _ = w.Write([]byte(`{"id":"ow-7","state":"cancelled"}`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/workbench/tasks/ow-7/retry":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"not_retryable","message":"已完成的任务不能重试"}}`))

		case strings.Contains(r.URL.Path, "/decisions"):
			decisionCalled.Add(1)
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"forbidden","message":"命令行不代批准"}}`))

		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"接口不存在"}}`))
		}
	}))
	defer srv.Close()

	runCLI := func(ctx context.Context, args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		code := Run(ctx, args, &out, &errBuf)
		return code, out.String(), errBuf.String()
	}

	// 退出码 0：submit 成功，且自动带了 X-TGW-Session；输出新任务号与工作台深链
	code, out, errOut := runCLI(context.Background(), "submit", "好任务", "--priority", "high", "--no-spec", "--url", srv.URL)
	if code != ExitOK || !strings.Contains(out, "任务 ow-7 已提交") || errOut != "" {
		t.Errorf("submit 成功期望退出码 0，得到 code=%d out=%q err=%q", code, out, errOut)
	}
	if got, _ := sessionHeader.Load().(string); got != "tok-cli-test" {
		t.Errorf("写操作应自动带上 X-TGW-Session=tok-cli-test，得到 %q", got)
	}
	if want := srv.URL + "/workbench/#/task/ow-7"; !strings.Contains(out, "查看详情："+want) {
		t.Errorf("submit 应输出任务扩展面板深链 %q，得到 %q", want, out)
	}
	if want := srv.URL + "/workbench/#/s/sess-7"; !strings.Contains(out, want) {
		t.Errorf("有会话时应输出会话深链 %q，得到 %q", want, out)
	}
	if strings.Contains(out, "/tasks/7") || strings.Contains(out, "#/tasks") {
		t.Errorf("不应再输出旧任务链接：%q", out)
	}

	// 退出码 0：list 正常输出中文状态名与 token
	code, out, errOut = runCLI(context.Background(), "list", "--url", srv.URL)
	if code != ExitOK || !strings.Contains(out, "执行中") || !strings.Contains(out, "1.5k") || !strings.Contains(out, "ow-7") {
		t.Errorf("list 期望退出码 0 且含中文状态、token 与任务号，得到 code=%d out=%q err=%q", code, out, errOut)
	}

	// 退出码 0：show --follow 到达 done
	followState.Store("done")
	code, out, _ = runCLI(context.Background(), "show", "ow-7", "--follow", "--url", srv.URL)
	if code != ExitOK || !strings.Contains(out, "line1") {
		t.Errorf("show --follow 到 done 应退出码 0，得到 code=%d out=%q", code, out)
	}

	// 退出码 1：--follow 到达 failed 和 cancelled
	for _, st := range []string{"failed", "cancelled"} {
		followState.Store(st)
		code, _, _ = runCLI(context.Background(), "show", "ow-7", "--follow", "--url", srv.URL)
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

	// 退出码 4：工作台任务不存在（show / cancel）
	code, _, errOut = runCLI(context.Background(), "show", "ow-999", "--url", srv.URL)
	if code != ExitNotFound || !strings.Contains(errOut, "没有任务 ow-999") {
		t.Errorf("show 404 应退出码 4，得到 code=%d err=%q", code, errOut)
	}
	code, _, errOut = runCLI(context.Background(), "cancel", "ow-999", "--url", srv.URL)
	if code != ExitNotFound || !strings.Contains(errOut, "没有任务 ow-999") {
		t.Errorf("cancel 404 应退出码 4，得到 code=%d err=%q", code, errOut)
	}

	// 退出码 5：409（操作被拒绝）与提交幂等冲突
	code, _, errOut = runCLI(context.Background(), "retry", "ow-7", "--url", srv.URL)
	if code != ExitRejected || !strings.Contains(errOut, "不能重试") {
		t.Errorf("409 应退出码 5，得到 code=%d err=%q", code, errOut)
	}
	code, _, errOut = runCLI(context.Background(), "submit", "conflict", "--no-spec", "--url", srv.URL)
	if code != ExitRejected || !strings.Contains(errOut, "同一请求号") {
		t.Errorf("提交 409 冲突应退出码 5 并说明请求号冲突，得到 code=%d err=%q", code, errOut)
	}

	// 退出码 130：跟随模式按 Ctrl+C（ctx 取消）→ 断开跟随但不发取消请求、不发决定
	followState.Store("running")
	cancelCalled.Store(0)
	decisionCalled.Store(0)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	code, _, _ = runCLI(ctx, "show", "ow-7", "--follow", "--url", srv.URL)
	if code != ExitInterrupted {
		t.Errorf("跟随模式被中断应退出码 130，得到 %d", code)
	}
	if cancelCalled.Load() != 0 || decisionCalled.Load() != 0 {
		t.Errorf("Ctrl+C 断开跟随不应发取消或决定请求，却收到了 cancel=%d decision=%d", cancelCalled.Load(), decisionCalled.Load())
	}
	if oldRouteCalled.Load() != 0 {
		t.Errorf("命令行不应访问旧 /api/tasks 接口，收到 %d 次", oldRouteCalled.Load())
	}
}
