package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tgw/internal/model"
)

func TestSubmitAcceptanceContract(t *testing.T) {
	type body struct {
		Kind      string                `json:"kind"`
		Confirm   bool                  `json:"confirm"`
		RequestID string                `json:"requestId"`
		Plan      *model.AcceptancePlan `json:"acceptance"`
	}
	requests := make(chan body, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session":
			fmt.Fprint(w, `{"token":"test"}`)
		case "/api/projects":
			fmt.Fprint(w, `[]`)
		case "/api/tasks":
			t.Errorf("不应再调用旧接口 /api/tasks")
			http.NotFound(w, r)
		case "/api/workbench/plans":
			var req body
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			requests <- req
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"planId":"plan-1","taskId":"ow-1"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	for _, tc := range []struct {
		args []string
		want *model.AcceptancePlan
	}{
		{nil, nil},
		{[]string{"--acceptance", "manual", "--criteria", "界面,可用", "--criteria", "文案明确"}, &model.AcceptancePlan{Mode: "manual", Criteria: []string{"界面,可用", "文案明确"}}},
		{[]string{"--acceptance", "auto", "--checks", "go, web"}, &model.AcceptancePlan{Mode: "auto", CheckIDs: []string{"go", "web"}}},
		{[]string{"--acceptance=both", "--checks=unit", "--criteria", " 一条\r\n\n另一条 "}, &model.AcceptancePlan{Mode: "both", CheckIDs: []string{"unit"}, Criteria: []string{"一条", "另一条"}}},
	} {
		args := append([]string{"submit", "示例", "--url", srv.URL, "--no-spec"}, tc.args...)
		var buf bytes.Buffer
		if code := Run(t.Context(), args, io.Discard, &buf); code != ExitOK {
			t.Fatalf("提交 %v 失败 %d %s", tc.args, code, buf.String())
		}
		got := <-requests
		if got.Kind != "instant" || !got.Confirm || got.RequestID == "" || !reflect.DeepEqual(got.Plan, tc.want) {
			t.Errorf("提交 %v 得到 %+v，预期 acceptance=%+v", tc.args, got, tc.want)
		}
	}
}

func TestAcceptanceFlagConflicts(t *testing.T) {
	for _, args := range [][]string{
		{"--criteria", "条件"},
		{"--acceptance", "manual", "--criteria", "  "},
		{"--acceptance", "auto", "--checks", "test", "--criteria", "条件"},
		{"--acceptance", "both", "--criteria", "条件"},
		{"--acceptance", "other"},
	} {
		if _, err := parseSubmitArgs(append([]string{"任务"}, args...), nil); err == nil {
			t.Errorf("不应允许 %v", args)
		}
	}
	if _, err := parseShowArgs([]string{"ow-7", "--follow", "--wait-acceptance"}); err == nil {
		t.Error("跟随方式应互斥")
	}
	if _, err := parseShowArgs([]string{"7", "--follow", "--wait-acceptance"}); err == nil {
		t.Error("跟随方式应互斥（旧编号也先报用法冲突）")
	}
}

func TestWaitAcceptanceResult(t *testing.T) {
	for _, tc := range []struct {
		state, status string
		done          bool
		code          int
	}{
		{"done", "passed", true, ExitOK},
		{"done", "checking", false, ExitOK},
		{"done", "reviewing", false, ExitOK},
		{"running", "pending", false, ExitOK},
		{"done", "failed", true, ExitTaskFailed},
		{"done", "error", true, ExitTaskFailed},
		{"done", "rejected", true, ExitTaskFailed},
		{"failed", "pending", true, ExitTaskFailed},
		{"cancelled", "pending", true, ExitTaskFailed},
		{"done", "", true, ExitTaskFailed},
	} {
		item := wbTask{ID: "ow-1", State: tc.state}
		if tc.status != "" {
			item.Acceptance = &wbAcceptance{Status: tc.status}
		}
		if done, code := followResultWb(&item, true); done != tc.done || code != tc.code {
			t.Errorf("等待验收 %s/%s 得到 %v,%d", tc.state, tc.status, done, code)
		}
		if tc.state == "done" {
			if done, code := followResultWb(&item, false); !done || code != ExitOK {
				t.Errorf("原跟随规则在 %s 时应正常结束", tc.status)
			}
		}
	}
}

func TestWaitAcceptanceFollowsReview(t *testing.T) {
	oldInterval := followPollInterval
	followPollInterval = 20 * time.Millisecond
	defer func() { followPollInterval = oldInterval }()

	for _, jsonMode := range []bool{true, false} {
		t.Run(fmt.Sprintf("json=%v", jsonMode), func(t *testing.T) {
			var reads atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/workbench/tasks/ow-42":
					state, acc := "waiting_review", "reviewing"
					if reads.Add(1) > 1 {
						state, acc = "done", "passed"
					}
					fmt.Fprintf(w, `{"id":"ow-42","state":%q,"acceptance":{"round":2,"status":%q}}`, state, acc)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			args := []string{"show", "ow-42", "--url", srv.URL, "--wait-acceptance"}
			if jsonMode {
				args = append(args, "--json")
			}
			var out, errs bytes.Buffer
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if code := Run(ctx, args, &out, &errs); code != ExitOK || reads.Load() < 2 {
				t.Fatalf("验收未等到确认 %d, %s, %s", code, out.String(), errs.String())
			}
			if jsonMode {
				if !json.Valid(out.Bytes()) || !strings.Contains(out.String(), "passed") {
					t.Fatal(out.String())
				}
				if !strings.Contains(errs.String(), "/workbench/#/task/ow-42") {
					t.Errorf("--json 的确认链接应写 stderr：%s", errs.String())
				}
			} else {
				for _, part := range []string{"待确认", srv.URL + "/workbench/#/task/ow-42", "已通过", "第 2 轮"} {
					if !strings.Contains(out.String(), part) {
						t.Errorf("缺少 %q：%s", part, out.String())
					}
				}
			}
		})
	}
}
