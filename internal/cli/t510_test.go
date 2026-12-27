package cli

// 命令行契约用例（v0.5 工作台版）：--require-file 校验、提交请求映射、待办提示与 JSON 输出约定。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tgw/internal/model"
)

func TestRequireFileValidation(t *testing.T) {
	for _, bad := range [][]string{
		{""},
		{"   "},
		{"/abs/file.txt"},
		{"C:\\abs\\file.txt"},
		{"../up.txt"},
		{"a/../../b.txt"},
		{"a/b.txt", "a/./b.txt"},
		{"A.txt", "a.txt"},
	} {
		if _, err := parseSubmitArgs(append([]string{"任务"}, requireFileArgs(bad)...), nil); err == nil {
			t.Errorf("--require-file %v 应被拒绝（退出码 2）", bad)
		}
	}
	o, err := parseSubmitArgs([]string{"任务", "--require-file", "reports/summary.md", "--require-file", `docs\a.txt`, "--no-spec"}, nil)
	if err != nil {
		t.Fatalf("合法的 --require-file 不应失败：%v", err)
	}
	want := []model.RequiredFile{{Path: "reports/summary.md", Change: model.ChangeEither}, {Path: "docs/a.txt", Change: model.ChangeEither}}
	if len(o.RequiredFiles) != 2 || o.RequiredFiles[0] != want[0] || o.RequiredFiles[1] != want[1] {
		t.Fatalf("必交文件规范化不对：%+v", o.RequiredFiles)
	}
}

func requireFileArgs(files []string) []string {
	args := []string{"--no-spec"}
	for _, f := range files {
		args = append(args, "--require-file", f)
	}
	return args
}

func TestManagedRunPendingLinkAndBudget(t *testing.T) {
	task, err := decodeWbTask([]byte(`{"taskId":"ow-7","sessionId":"__run__ow-7","state":"waiting_review","budget":{"limit":{"requests":2,"tools":4,"checks":3},"used":{"requests":1}},"acceptance":{"state":"pending"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if workbenchLink("http://localhost", task) != "http://localhost/workbench/#/task/ow-7" ||
		budgetText(task.Budget) != "模型 2 / 工具 4 / 检查 3" || task.Usage.Requests != 1 || task.Acceptance.Status != "pending" {
		t.Fatalf("任务待办或预算未对齐：%+v", task)
	}
}

func TestSubmitWorkbenchRequestBody(t *testing.T) {
	var submitBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session":
			fmt.Fprint(w, `{"token":"tok"}`)
		case "/api/projects":
			fmt.Fprint(w, `[]`)
		case "/api/workbench/plans":
			_ = json.NewDecoder(r.Body).Decode(&submitBody)
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"planId":"plan-9","taskId":"ow-9","state":"queued","priority":"medium"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	var out, errs bytes.Buffer
	args := []string{"submit", "写报告", "--url", srv.URL, "--no-spec", "--require-file", "reports/summary.md",
		"--acceptance", "manual", "--criteria", "结论正确", "--title", "报告", "--request-id", "req-fixed", "--budget-model", "2", "--budget-tool", "4", "--json"}
	if code := Run(t.Context(), args, &out, &errs); code != ExitOK {
		t.Fatalf("提交应成功：%d %s", code, errs.String())
	}
	if submitBody == nil {
		t.Fatal("没有收到提交请求")
	}
	if submitBody["kind"] != "instant" || submitBody["instruction"] != "写报告" || submitBody["confirm"] != true ||
		submitBody["requestId"] != "req-fixed" || submitBody["title"] != "报告" || submitBody["noSpec"] != true {
		t.Errorf("提交请求体映射不对：%v", submitBody)
	}
	budget, _ := submitBody["budget"].(map[string]any)
	if len(budget) != 2 || budget["requests"] != float64(2) || budget["tools"] != float64(4) {
		t.Errorf("预算只应提交显式设置的两个维度：%v", budget)
	}
	rf, _ := submitBody["requiredFiles"].([]any)
	if len(rf) != 1 {
		t.Fatalf("提交请求应带必交文件：%v", submitBody)
	}
	item := rf[0].(map[string]any)
	if item["path"] != "reports/summary.md" || item["change"] != "either" {
		t.Errorf("必交文件映射不对：%v", item)
	}
	if _, has := submitBody["policyDigest"]; has {
		t.Errorf("不应再带旧预览摘要：%v", submitBody)
	}
	// --json 时 stdout 只有单个结果对象。
	var one map[string]any
	if err := json.Unmarshal(out.Bytes(), &one); err != nil || one["taskId"] != "ow-9" {
		t.Errorf("stdout 应是单个结果对象：%s", out.String())
	}
}

func TestFollowPendingHintsOncePerEntry(t *testing.T) {
	oldInterval := followPollInterval
	followPollInterval = 15 * time.Millisecond
	defer func() { followPollInterval = oldInterval }()

	for _, jsonMode := range []bool{false, true} {
		t.Run(fmt.Sprintf("json=%v", jsonMode), func(t *testing.T) {
			states := []string{"approval", "approval", "question", "none", "approval", "done"}
			var reads atomic.Int32
			var decisionPosts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/workbench/tasks/ow-7":
					n := int(reads.Add(1)) - 1
					if n >= len(states) {
						n = len(states) - 1
					}
					switch states[n] {
					case "approval":
						fmt.Fprint(w, `{"id":"ow-7","title":"t","state":"waiting_pending","stateSince":1,"waitReason":"approval","pending":[{"inboxItemId":"in-7-1","kind":"approval","summary":"请求执行 project.create reports/a.md"}]}`)
					case "question":
						fmt.Fprint(w, `{"id":"ow-7","title":"t","state":"waiting_pending","stateSince":1,"waitReason":"question","pending":[{"inboxItemId":"in-7-2","kind":"question","summary":"要选哪一种"}]}`)
					case "none":
						fmt.Fprint(w, `{"id":"ow-7","title":"t","state":"running","stateSince":1,"waitReason":"","pending":[]}`)
					default:
						fmt.Fprint(w, `{"id":"ow-7","title":"t","state":"done","stateSince":1,"outputTail":"完成"}`)
					}
				case "/api/workbench/tasks/ow-7/decisions":
					decisionPosts.Add(1)
					w.WriteHeader(http.StatusForbidden)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			args := []string{"show", "ow-7", "--follow", "--url", srv.URL}
			if jsonMode {
				args = append(args, "--json")
			}
			var out, errs bytes.Buffer
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if code := Run(ctx, args, &out, &errs); code != ExitOK {
				t.Fatalf("跟随到完成应退出 0：%d out=%s err=%s", code, out.String(), errs.String())
			}
			if decisionPosts.Load() != 0 {
				t.Fatalf("命令行不得向 decisions 发送任何决定，收到 %d 次", decisionPosts.Load())
			}
			hintText := out.String()
			if jsonMode {
				hintText = errs.String()
				if !json.Valid(out.Bytes()) || strings.Contains(out.String(), "需要人工处理") {
					t.Fatalf("--json 的 stdout 应只有最终 JSON：%s", out.String())
				}
			}
			wantLink := srv.URL + "/workbench/#/task/ow-7"
			if n := strings.Count(hintText, "需要人工处理"); n != 3 {
				t.Errorf("待办提示应出现 3 次（进入、细因改变、离开后再进入），得到 %d：%s", n, hintText)
			}
			if n := strings.Count(hintText, "请在工作台处理："+wantLink); n != 3 {
				t.Errorf("待办提示里的工作台深链应出现 3 次，得到 %d：%s", n, hintText)
			}
			if n := strings.Count(hintText, wantLink); n < 3 {
				t.Errorf("输出应包含工作台任务深链，至少 3 次，得到 %d：%s", n, hintText)
			}
			if !strings.Contains(hintText, "待批准") || !strings.Contains(hintText, "待回答") {
				t.Errorf("提示应写中文细因：%s", hintText)
			}
		})
	}
}

func TestShowPendingHintAndJsonStderr(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/workbench/tasks/ow-8" {
			fmt.Fprint(w, `{"id":"ow-8","title":"t","state":"waiting_pending","stateSince":1,"waitReason":"budget","pending":[{"inboxItemId":"budget","kind":"budget","summary":"预算已用完"}]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	var out, errs bytes.Buffer
	if code := Run(t.Context(), []string{"show", "ow-8", "--url", srv.URL, "--json"}, &out, &errs); code != ExitOK {
		t.Fatalf("show 应退出 0：%d", code)
	}
	if !json.Valid(out.Bytes()) {
		t.Fatalf("stdout 应是 JSON：%s", out.String())
	}
	if !strings.Contains(errs.String(), "待追加预算") || !strings.Contains(errs.String(), srv.URL+"/workbench/#/task/ow-8") {
		t.Errorf("--json 的待办提示应写 stderr：%s", errs.String())
	}
	out.Reset()
	errs.Reset()
	if code := Run(t.Context(), []string{"show", "ow-8", "--url", srv.URL}, &out, &errs); code != ExitOK {
		t.Fatalf("show 应退出 0：%d", code)
	}
	if !strings.Contains(out.String(), "待追加预算") || !strings.Contains(out.String(), srv.URL+"/workbench/#/task/ow-8") {
		t.Errorf("普通 show 的待办提示应在 stdout：%s", out.String())
	}
}

func TestWaitAcceptanceDoesNotExitOnPending(t *testing.T) {
	item := wbTask{ID: "ow-1", State: "waiting_pending", WaitReason: "approval"}
	if done, code := followResultWb(&item, true); done || code != ExitOK {
		t.Errorf("等待验收遇到待办应挂起不退出：done=%v code=%d", done, code)
	}
}

func TestShowWorkbenchDetailIncludesLinksAndRounds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workbench/tasks/ow-5":
			fmt.Fprint(w, `{"id":"ow-5","title":"做点事","state":"running","priority":"high","executor":"openworker","cwd":"/work","sessionId":"sess-5","round":2,"budget":{"model":32,"tool":64,"debug":3},"outputTail":"第一行","acceptance":{"status":"reviewing","round":2,"results":[{"name":"go","summary":"通过","durationMs":120}]},"eventCursor":12}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	var out, errs bytes.Buffer
	if code := Run(t.Context(), []string{"show", "ow-5", "--url", srv.URL}, &out, &errs); code != ExitOK {
		t.Fatalf("show 应退出 0：%d %s", code, errs.String())
	}
	text := out.String()
	for _, want := range []string{
		"任务 ow-5  做点事", "状态：执行中", "优先级：高", "执行器：openworker",
		"验收：待确认（第 2 轮）", "go · 通过（120 ms）", "轮次：第 2 轮", "预算：模型 32 / 工具 64 / 检查 3",
		"事件游标：12", "第一行",
		srv.URL + "/workbench/#/task/ow-5", srv.URL + "/workbench/#/s/sess-5",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("show 输出缺少 %q：\n%s", want, text)
		}
	}
}
