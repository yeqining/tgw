package admin

// 008 阶段四（T739）：旧任务、验收决定与 agent 接口的实现已随旧调度器删除，地址整体返回 503。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
	"tgw/internal/store"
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
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC))
	st, err := store.Open(ctx, dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	a := &API{Store: st, Clock: clock, Snap: &model.Holder{}, guard: newGuard(), hub: newHub(), LegacyTasksRetired: true}

	cases := []struct{ method, path string }{
		{http.MethodGet, "/api/tasks"},
		{http.MethodGet, "/api/tasks/7"},
		{http.MethodGet, "/api/tasks/cwds"},
		{http.MethodPost, "/api/tasks"},
		{http.MethodPost, "/api/tasks/7/pause"},
		{http.MethodPost, "/api/tasks/7/acceptance/approve"},
		{http.MethodGet, "/api/agents"},
		{http.MethodPost, "/api/agents/scan"},
		{http.MethodPost, "/api/agents/3/disable"},
	}
	for _, c := range cases {
		req := httptest.NewRequest(c.method, "http://127.0.0.1"+c.path, nil)
		req.Header.Set("X-TGW-Session", a.guard.token)
		rw := httptest.NewRecorder()
		a.Handler().ServeHTTP(rw, req)
		if rw.Code != http.StatusServiceUnavailable || legacyCode(t, rw) != "scheduler_unavailable" {
			t.Errorf("%s %s：应返回 503 scheduler_unavailable，实际 %d %s", c.method, c.path, rw.Code, rw.Body.String())
		}
	}

	// 网关与项目接口不受影响。
	for _, path := range []string{"/api/health", "/api/keys", "/api/groups", "/api/calls", "/api/projects", "/api/settings"} {
		rw := httptest.NewRecorder()
		a.Handler().ServeHTTP(rw, httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+path, nil))
		if rw.Code != http.StatusOK {
			t.Errorf("GET %s：应返回 200，实际 %d %s", path, rw.Code, rw.Body.String())
		}
	}
}
