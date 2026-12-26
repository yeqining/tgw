package admin

// T703（008，FR-719）：主程序不再装配旧调度器时，旧任务与 agent 接口整体停用——不读、不写、不展示旧任务；
// 注入了调度器的进程内测试照常可用；网关与项目接口不受影响。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"tgw/internal/model"
)

func legacyCode(t *testing.T, rw *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rw.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是看板错误体：%v（%s）", err, rw.Body.String())
	}
	return body.Error.Code
}

func TestLegacyTaskRoutesRetiredWithoutScheduler(t *testing.T) {
	ctx := context.Background()
	wired, st, clock, _, agentID := newT510API(t)
	task := t510SubmitManaged(t, wired, agentID)
	retired := &API{Store: st, Clock: clock, Snap: &model.Holder{}, guard: newGuard(), hub: newHub(), LegacyTasksRetired: true}

	cases := []struct{ method, path string }{
		{http.MethodGet, "/api/tasks"},
		{http.MethodGet, fmt.Sprintf("/api/tasks/%d", task.ID)},
		{http.MethodGet, "/api/tasks/cwds"},
		{http.MethodPost, "/api/tasks"},
		{http.MethodPost, fmt.Sprintf("/api/tasks/%d/pause", task.ID)},
		{http.MethodPost, fmt.Sprintf("/api/tasks/%d/acceptance/approve", task.ID)},
		{http.MethodGet, "/api/agents"},
		{http.MethodPost, "/api/agents/scan"},
		{http.MethodPost, fmt.Sprintf("/api/agents/%d/disable", agentID)},
	}
	for _, c := range cases {
		req := httptest.NewRequest(c.method, "http://127.0.0.1"+c.path, nil)
		req.Header.Set("X-TGW-Session", retired.guard.token) // 带上会话凭证，确认拦住它的是停用而不是访问保护
		rw := httptest.NewRecorder()
		retired.Handler().ServeHTTP(rw, req)
		if rw.Code != http.StatusServiceUnavailable || legacyCode(t, rw) != "scheduler_unavailable" {
			t.Errorf("%s %s：停用后应返回 503 scheduler_unavailable，实际 %d %s", c.method, c.path, rw.Code, rw.Body.String())
		}
	}

	// 旧任务原样留在库里：状态没有被改动，也没有新的执行记录与事件。
	after, err := st.GetTask(ctx, task.ID)
	if err != nil || after.State != model.TaskQueued {
		t.Fatalf("旧任务被改动：%+v %v", after, err)
	}
	if runs, _ := st.ListRuns(ctx, task.ID); len(runs) != 0 {
		t.Fatalf("停用后旧任务不应有执行记录，实际 %d 条", len(runs))
	}

	// 网关、Key、项目与调用历史接口不受影响。
	for _, path := range []string{"/api/health", "/api/keys", "/api/groups", "/api/calls", "/api/projects", "/api/settings"} {
		rw := httptest.NewRecorder()
		retired.Handler().ServeHTTP(rw, httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+path, nil))
		if rw.Code != http.StatusOK {
			t.Errorf("GET %s：应返回 200，实际 %d %s", path, rw.Code, rw.Body.String())
		}
	}

	// 注入了调度器（进程内测试）时，同一份接口照常工作。
	rw := httptest.NewRecorder()
	wired.Handler().ServeHTTP(rw, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/tasks", nil))
	if rw.Code != http.StatusOK {
		t.Fatalf("注入调度器后 GET /api/tasks 应返回 200，实际 %d %s", rw.Code, rw.Body.String())
	}
}
