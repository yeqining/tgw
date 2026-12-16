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
		Require bool                  `json:"requireAcceptance"`
		Plan    *model.AcceptancePlan `json:"acceptance"`
	}
	requests := make(chan body, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session":
			fmt.Fprint(w, `{"token":"test"}`)
		case "/api/projects":
			fmt.Fprint(w, `[]`)
		case "/api/tasks":
			var req body
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			requests <- req
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, `{"id":1,"state":"queued"}`)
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
		args := append([]string{"submit", "示例", "--url", srv.URL}, tc.args...)
		var buf bytes.Buffer
		if code := Run(t.Context(), args, io.Discard, &buf); code != ExitOK {
			t.Fatalf("提交 %v 失败 %d %s", tc.args, code, buf.String())
		}
		got := <-requests
		if !got.Require || !reflect.DeepEqual(got.Plan, tc.want) {
			t.Errorf("提交 %v 得到 %+v，预期 %+v", tc.args, got, tc.want)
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
	if _, err := parseShowArgs([]string{"7", "--follow", "--wait-acceptance"}); err == nil {
		t.Error("跟随方式应互斥")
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
		item := taskItem{State: tc.state}
		if tc.status != "" {
			item.Acceptance = &model.Acceptance{Status: tc.status}
		}
		if done, code := followResult(&item, true); done != tc.done || code != tc.code {
			t.Errorf("等待验收 %s/%s 得到 %v,%d", tc.state, tc.status, done, code)
		}
		if tc.state == "done" {
			if done, code := followResult(&item, false); !done || code != ExitOK {
				t.Errorf("原跟随规则在 %s 时应正常结束", tc.status)
			}
		}
	}
}

func TestWaitAcceptanceFollowsReview(t *testing.T) {
	for _, jsonMode := range []bool{true, false} {
		t.Run(fmt.Sprintf("json=%v", jsonMode), func(t *testing.T) {
			var reads atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/tasks/42":
					state := "reviewing"
					if reads.Add(1) > 1 {
						state = "passed"
					}
					fmt.Fprintf(w, `{"id":42,"state":"done","acceptance":{"round":2,"status":%q}}`, state)
				case "/api/stream":
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "event: tasks.changed\ndata: {\"taskIds\":[42]}\n\n")
					w.(http.Flusher).Flush()
					<-r.Context().Done()
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			args := []string{"show", "42", "--url", srv.URL, "--wait-acceptance"}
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
			} else {
				for _, part := range []string{"待确认", srv.URL + "/tasks/42", "已通过", "第 2 轮"} {
					if !strings.Contains(out.String(), part) {
						t.Errorf("缺少 %q：%s", part, out.String())
					}
				}
			}
		})
	}
}
