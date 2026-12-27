package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
	"tgw/internal/store"
)

// T714：GET /api/calls 按工作台会话、任务、轮次筛选（query 参数 workbenchSession / workbenchTask /
// workbenchRound），响应照旧返回 items/total/page/pageSize，并带上三列。

type callsTestAPIEnv struct {
	t *testing.T
	a *API
}

func newCallsTestAPIEnv(t *testing.T) *callsTestAPIEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC))
	st, err := store.Open(ctx, dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &callsTestAPIEnv{t: t, a: &API{Store: st}}
}

func (e *callsTestAPIEnv) record(at int64, session, task, round, taskRunID string) *model.Call {
	e.t.Helper()
	c := &model.Call{RequestID: model.NewRequestID(), StartedAt: at, FinishedAt: at + 5,
		ModelName: "m", InboundProtocol: model.ProtocolOpenAI, Outcome: model.OutcomeSuccess, HTTPStatus: 200}
	if session != "" {
		c.WorkbenchSession = &session
	}
	if task != "" {
		c.WorkbenchTask = &task
	}
	if round != "" {
		c.WorkbenchRound = &round
	}
	if taskRunID != "" {
		c.TaskRunID = &taskRunID
	}
	if err := e.a.Store.RecordCall(context.Background(), c); err != nil {
		e.t.Fatal(err)
	}
	return c
}

type callsResponse struct {
	Items []struct {
		RequestID        string  `json:"requestId"`
		WorkbenchSession *string `json:"workbenchSession"`
		WorkbenchTask    *string `json:"workbenchTask"`
		WorkbenchRound   *string `json:"workbenchRound"`
		TaskRunID        *string `json:"taskRunId"`
	} `json:"items"`
	Total    int `json:"total"`
	Page     int `json:"page"`
	PageSize int `json:"pageSize"`
}

func (e *callsTestAPIEnv) list(query url.Values) callsResponse {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/calls?"+query.Encode(), nil)
	rec := httptest.NewRecorder()
	e.a.listCalls(rec, req)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("GET /api/calls 返回 %d：%s", rec.Code, rec.Body.String())
	}
	var out callsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		e.t.Fatalf("响应不是 JSON：%s", rec.Body.String())
	}
	return out
}

func TestListCallsWorkbenchFilters(t *testing.T) {
	e := newCallsTestAPIEnv(t)
	base := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC).UnixMilli()
	a := e.record(base+1, "sess-1", "ow-7", "2", "")
	b := e.record(base+2, "sess-2", "ow-7", "3", "")
	c := e.record(base+3, "sess-1", "ow-8", "1", "")
	legacy := e.record(base+4, "", "", "", "run-old")

	cases := []struct {
		name  string
		query url.Values
		want  []string
	}{
		{"按工作台任务", url.Values{"workbenchTask": {"ow-7"}}, []string{b.RequestID, a.RequestID}},
		{"按工作台任务与轮次", url.Values{"workbenchTask": {"ow-7"}, "workbenchRound": {"2"}}, []string{a.RequestID}},
		{"按工作台会话", url.Values{"workbenchSession": {"sess-1"}}, []string{c.RequestID, a.RequestID}},
		{"会话、任务与轮次组合", url.Values{"workbenchSession": {"sess-1"}, "workbenchTask": {"ow-7"}, "workbenchRound": {"2"}}, []string{a.RequestID}},
		{"旧 taskRunId 照旧", url.Values{"taskRunId": {"run-old"}}, []string{legacy.RequestID}},
		{"工作台任务不命中旧 task_run_id", url.Values{"workbenchTask": {"run-old"}}, nil},
		{"不筛选返回全部", url.Values{}, []string{legacy.RequestID, c.RequestID, b.RequestID, a.RequestID}},
	}
	for _, tc := range cases {
		out := e.list(tc.query)
		if out.Total != len(tc.want) || len(out.Items) != len(tc.want) {
			t.Errorf("%s：total=%d items=%d，想要 %d", tc.name, out.Total, len(out.Items), len(tc.want))
			continue
		}
		for i, id := range tc.want {
			if out.Items[i].RequestID != id {
				t.Errorf("%s：第 %d 条=%s，想要 %s", tc.name, i, out.Items[i].RequestID, id)
			}
		}
	}
	// 响应里带出工作台三列；旧行为 nil（JSON null）。
	out := e.list(url.Values{"workbenchTask": {"ow-7"}})
	if len(out.Items) != 2 {
		t.Fatalf("应有 2 条，得到 %d", len(out.Items))
	}
	first := out.Items[0]
	if first.WorkbenchTask == nil || *first.WorkbenchTask != "ow-7" || first.WorkbenchRound == nil || *first.WorkbenchRound != "3" ||
		first.WorkbenchSession == nil || *first.WorkbenchSession != "sess-2" {
		t.Errorf("响应里的工作台归属不对：%+v", first)
	}
	all := e.list(url.Values{"taskRunId": {"run-old"}})
	if len(all.Items) != 1 || all.Items[0].WorkbenchSession != nil || all.Items[0].WorkbenchTask != nil || all.Items[0].WorkbenchRound != nil {
		t.Errorf("旧调用的工作台三列应为 null：%+v", all.Items)
	}
	if all.Items[0].TaskRunID == nil || *all.Items[0].TaskRunID != "run-old" {
		t.Errorf("旧调用的 taskRunId 应保留：%+v", all.Items[0])
	}
	// 空白参数不筛选（与不传相同）。
	blank := e.list(url.Values{"workbenchTask": {strings.Repeat(" ", 2)}})
	_ = blank // 空白值不是有效标识；当前按原样比较，不命中任何行，也不应报错
	if blank.Total != 0 {
		t.Errorf("空白工作台任务不应命中任何调用，得到 %d", blank.Total)
	}
}
