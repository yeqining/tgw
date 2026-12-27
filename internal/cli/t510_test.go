package cli

// T510 的命令行用例：--require-file 校验、受管提交先预览并回送摘要、待办提示与 JSON 输出约定。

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

func TestSubmitManagedPreviewsAndSendsDigest(t *testing.T) {
	var previewBody, submitBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session":
			fmt.Fprint(w, `{"token":"tok"}`)
		case "/api/projects":
			fmt.Fprint(w, `[]`)
		case "/api/tasks/preview":
			_ = json.NewDecoder(r.Body).Decode(&previewBody)
			fmt.Fprint(w, `{"agentId":3,"source":"api","execution":{"readRoots":["."],"writeRoots":["."],"createRoots":[],"modifyRoots":[],"requiredFiles":[{"path":"reports/summary.md","change":"either"}],"debugCheckIds":[]},"acceptance":{"mode":"manual","criteria":["结论正确"]},"budget":{"model":32,"tool":64,"debug":3},"policyDigest":"sha256:`+strings.Repeat("a", 64)+`","warnings":["未预授权新建：每次写入都要等人批准"],"debugChecks":[]}`)
		case "/api/tasks":
			_ = json.NewDecoder(r.Body).Decode(&submitBody)
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, `{"id":9,"state":"queued","priority":"medium","agent":{"id":3,"name":"ow"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	var out, errs bytes.Buffer
	args := []string{"submit", "写报告", "--url", srv.URL, "--no-spec", "--require-file", "reports/summary.md",
		"--acceptance", "manual", "--criteria", "结论正确", "--json"}
	if code := Run(t.Context(), args, &out, &errs); code != ExitOK {
		t.Fatalf("提交应成功：%d %s", code, errs.String())
	}
	// 预览收到与提交相同的请求体（必交文件映射为 either）。
	if previewBody == nil {
		t.Fatal("受管提交应先调用预览")
	}
	ex, _ := previewBody["execution"].(map[string]any)
	if ex == nil || len(ex["requiredFiles"].([]any)) != 1 {
		t.Fatalf("预览请求应带必交文件：%v", previewBody)
	}
	rf := ex["requiredFiles"].([]any)[0].(map[string]any)
	if rf["path"] != "reports/summary.md" || rf["change"] != "either" {
		t.Errorf("必交文件映射不对：%v", rf)
	}
	if submitBody["policyDigest"] != "sha256:"+strings.Repeat("a", 64) || submitBody["requireAcceptance"] != true {
		t.Errorf("提交应回送预览摘要与 requireAcceptance：%v", submitBody)
	}
	if len(submitBody) == 0 {
		t.Fatal("没有提交请求")
	}
	// 风险提示只写 stderr；stdout 只有单个结果对象。
	if !strings.Contains(errs.String(), "受管执行预览") || !strings.Contains(errs.String(), "等待风险") ||
		!strings.Contains(errs.String(), "模型 32 / 工具 64 / 调试 3") || !strings.Contains(errs.String(), "reports/summary.md（either）") {
		t.Errorf("stderr 缺少受管预览的风险提示：%s", errs.String())
	}
	if strings.Contains(out.String(), "受管执行预览") {
		t.Errorf("--json 的提示不能进 stdout：%s", out.String())
	}
	var one map[string]any
	if err := json.Unmarshal(out.Bytes(), &one); err != nil || one["id"] != float64(9) {
		t.Errorf("stdout 应是单个结果对象：%s", out.String())
	}
}

func TestSubmitNonManagedSkipsDigest(t *testing.T) {
	var submitBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session":
			fmt.Fprint(w, `{"token":"tok"}`)
		case "/api/projects":
			fmt.Fprint(w, `[]`)
		case "/api/tasks/preview":
			fmt.Fprint(w, `{"agentId":2,"source":"api","execution":null,"acceptance":null,"budget":{"model":32,"tool":64,"debug":3},"policyDigest":"","warnings":[],"debugChecks":[]}`)
		case "/api/tasks":
			_ = json.NewDecoder(r.Body).Decode(&submitBody)
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, `{"id":10,"state":"queued","priority":"medium","agent":{"id":2,"name":"claude"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	var out, errs bytes.Buffer
	if code := Run(t.Context(), []string{"submit", "旧任务", "--url", srv.URL, "--no-spec"}, &out, &errs); code != ExitOK {
		t.Fatalf("提交应成功：%d %s", code, errs.String())
	}
	if _, has := submitBody["policyDigest"]; has {
		t.Errorf("非受管任务不应带摘要：%v", submitBody)
	}
	if strings.Contains(errs.String(), "受管执行预览") {
		t.Errorf("非受管任务不应打印受管预览：%s", errs.String())
	}
}

func TestSubmitRequireFileRejectedByServerExit5(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session":
			fmt.Fprint(w, `{"token":"tok"}`)
		case "/api/projects":
			fmt.Fprint(w, `[]`)
		case "/api/tasks/preview":
			w.WriteHeader(http.StatusUnprocessableEntity)
			fmt.Fprint(w, `{"error":{"code":"execution_not_supported","message":"这个 agent 不支持执行策略"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	var out, errs bytes.Buffer
	code := Run(t.Context(), []string{"submit", "任务", "--url", srv.URL, "--no-spec", "--require-file", "a.txt"}, &out, &errs)
	if code != ExitRejected {
		t.Fatalf("服务端拒绝应退出 5，得到 %d：%s", code, errs.String())
	}
}

func TestFollowPendingHintsOncePerEntry(t *testing.T) {
	for _, jsonMode := range []bool{false, true} {
		t.Run(fmt.Sprintf("json=%v", jsonMode), func(t *testing.T) {
			states := []string{"approval", "approval", "question", "none", "approval", "done"}
			var reads atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/tasks/7":
					n := int(reads.Add(1)) - 1
					if n >= len(states) {
						n = len(states) - 1
					}
					switch states[n] {
					case "approval":
						fmt.Fprint(w, `{"id":7,"title":"t","state":"paused","stateSince":1,"execution":{"round":1,"version":2,"waitReason":"approval","pending":[{"interactionId":"in-7-1","kind":"approval","summary":"请求执行 project.create reports/a.md"}]}}`)
					case "question":
						fmt.Fprint(w, `{"id":7,"title":"t","state":"paused","stateSince":1,"execution":{"round":1,"version":3,"waitReason":"question","pending":[{"interactionId":"in-7-2","kind":"question","summary":"要选哪一种"}]}}`)
					case "none":
						fmt.Fprint(w, `{"id":7,"title":"t","state":"running","stateSince":1,"execution":{"round":1,"version":4,"waitReason":"","pending":[]}}`)
					default:
						fmt.Fprint(w, `{"id":7,"title":"t","state":"done","stateSince":1,"outputTail":"完成"}`)
					}
				case "/api/stream":
					w.Header().Set("Content-Type", "text/event-stream")
					w.(http.Flusher).Flush()
					tkr := time.NewTicker(20 * time.Millisecond)
					defer tkr.Stop()
					for {
						select {
						case <-r.Context().Done():
							return
						case <-tkr.C:
							fmt.Fprint(w, "event: tasks.changed\ndata: {\"taskIds\":[7]}\n\n")
							w.(http.Flusher).Flush()
						}
					}
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			args := []string{"show", "7", "--follow", "--url", srv.URL}
			if jsonMode {
				args = append(args, "--json")
			}
			var out, errs bytes.Buffer
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if code := Run(ctx, args, &out, &errs); code != ExitOK {
				t.Fatalf("跟随到完成应退出 0：%d out=%s err=%s", code, out.String(), errs.String())
			}
			hintText := out.String()
			if jsonMode {
				hintText = errs.String()
				if !json.Valid(out.Bytes()) || strings.Contains(out.String(), "需要人工处理") {
					t.Fatalf("--json 的 stdout 应只有最终 JSON：%s", out.String())
				}
			}
			wantLink := srv.URL + "/tasks/7"
			if n := strings.Count(hintText, "需要人工处理"); n != 3 {
				t.Errorf("待办提示应出现 3 次（进入、细因改变、离开后再进入），得到 %d：%s", n, hintText)
			}
			if n := strings.Count(hintText, wantLink); n != 3 {
				t.Errorf("看板链接应出现 3 次（不带 # 与查询串），得到 %d：%s", n, hintText)
			}
			if strings.Contains(hintText, "#/tasks") {
				t.Errorf("链接不能带 #：%s", hintText)
			}
			if !strings.Contains(hintText, "待批准") || !strings.Contains(hintText, "待回答") {
				t.Errorf("提示应写中文细因：%s", hintText)
			}
		})
	}
}

func TestShowPendingHintAndJsonStderr(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tasks/8" {
			fmt.Fprint(w, `{"id":8,"title":"t","state":"paused","stateSince":1,"execution":{"round":1,"version":1,"waitReason":"budget","pending":[{"interactionId":"budget","kind":"budget","summary":"预算已用完"}]}}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	var out, errs bytes.Buffer
	if code := Run(t.Context(), []string{"show", "8", "--url", srv.URL, "--json"}, &out, &errs); code != ExitOK {
		t.Fatalf("show 应退出 0：%d", code)
	}
	if !json.Valid(out.Bytes()) {
		t.Fatalf("stdout 应是 JSON：%s", out.String())
	}
	if !strings.Contains(errs.String(), "待追加预算") || !strings.Contains(errs.String(), srv.URL+"/tasks/8") {
		t.Errorf("--json 的待办提示应写 stderr：%s", errs.String())
	}
	out.Reset()
	errs.Reset()
	if code := Run(t.Context(), []string{"show", "8", "--url", srv.URL}, &out, &errs); code != ExitOK {
		t.Fatalf("show 应退出 0：%d", code)
	}
	if !strings.Contains(out.String(), "待追加预算") || !strings.Contains(out.String(), srv.URL+"/tasks/8") {
		t.Errorf("普通 show 的待办提示应在 stdout：%s", out.String())
	}
}

func TestWaitAcceptanceDoesNotExitOnPending(t *testing.T) {
	item := taskItem{State: "paused", Execution: &executionSnapshot{WaitReason: "approval"}}
	if done, code := followResult(&item, true); done || code != ExitOK {
		t.Errorf("等待验收遇到待办应挂起不退出：done=%v code=%d", done, code)
	}
}
