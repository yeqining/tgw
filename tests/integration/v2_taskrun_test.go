package integration

import (
	"context"
	"net/http"
	"testing"

	"tgw/internal/model"
)

// T139 的集成部分：三个入站端点带上 X-TGW-Task-Run 的调用，调用记录的 task_run_id 等于它；
// 不带的为 NULL。parseMeta 对三个端点是同一份代码，所以 Responses 入站自动覆盖。
func TestV2TaskRunHeaderRecorded(t *testing.T) {
	e := New(t)
	up := e.AddUpstream("u", e.FakeUpstream("u", "openai").URL(), model.ProtocolOpenAI, modelFake)
	gid := e.AddGroup(modelFake, Member{Upstream: up, Model: modelFake})
	_, key := e.AddKey("k", gid)

	cases := []struct {
		name  string
		call  func(hdr map[string]string) Resp
		proto model.Protocol
	}{
		{"messages", func(hdr map[string]string) Resp {
			return e.Raw(http.MethodPost, "/v1/messages", key, e.json(map[string]any{
				"model": modelFake, "max_tokens": 16, "stream": false,
				"messages": []map[string]string{{"role": "user", "content": "hi"}}}), hdr)
		}, model.ProtocolAnthropic},
		{"chat/completions", func(hdr map[string]string) Resp {
			return e.Raw(http.MethodPost, "/v1/chat/completions", key, e.json(map[string]any{
				"model": modelFake, "max_tokens": 16, "stream": false,
				"messages": []map[string]string{{"role": "user", "content": "hi"}}}), hdr)
		}, model.ProtocolOpenAI},
		{"responses", func(hdr map[string]string) Resp {
			return e.Raw(http.MethodPost, "/v1/responses", key, e.json(map[string]any{
				"model": modelFake, "stream": false, "input": "hi"}), hdr)
		}, model.ProtocolResponses},
	}
	for i, c := range cases {
		runID := "run-" + c.name
		r := c.call(map[string]string{"X-TGW-Task-Run": runID})
		if r.Status != http.StatusOK {
			t.Fatalf("%s：status=%d body=%s", c.name, r.Status, r.Body)
		}
		// 不带请求头
		if r := c.call(nil); r.Status != http.StatusOK {
			t.Fatalf("%s（不带请求头）：status=%d body=%s", c.name, r.Status, r.Body)
		}
		calls := e.Calls()
		if len(calls) != 2*(i+1) {
			t.Fatalf("%s：调用记录应有 %d 条，得到 %d", c.name, 2*(i+1), len(calls))
		}
		with, without := calls[2*i], calls[2*i+1]
		if with.TaskRunID == nil || *with.TaskRunID != runID {
			t.Errorf("%s：带请求头的调用应记下 task_run_id=%s，得到 %v", c.name, runID, with.TaskRunID)
		}
		if with.InboundProtocol != c.proto {
			t.Errorf("%s：inbound_protocol=%s，想要 %s", c.name, with.InboundProtocol, c.proto)
		}
		if without.TaskRunID != nil {
			t.Errorf("%s：不带请求头的调用 task_run_id 应为 NULL，得到 %q", c.name, *without.TaskRunID)
		}
	}
}

// TestV2TaskRunCallsForRun：CallsForRun 取出一次执行的全部调用记录（含 attempts），供调度器判定。
func TestV2TaskRunCallsForRun(t *testing.T) {
	e := New(t)
	up := e.AddUpstream("u", e.FakeUpstream("u", "openai").URL(), model.ProtocolOpenAI, modelFake)
	gid := e.AddGroup(modelFake, Member{Upstream: up, Model: modelFake})
	_, key := e.AddKey("k", gid)

	for i := 0; i < 3; i++ {
		r := e.Raw(http.MethodPost, "/v1/messages", key, e.json(map[string]any{
			"model": modelFake, "max_tokens": 16, "stream": true,
			"messages": []map[string]string{{"role": "user", "content": "hi"}}}),
			map[string]string{"X-TGW-Task-Run": "run-x"})
		if r.Status != http.StatusOK {
			t.Fatalf("第 %d 次：status=%d body=%s", i, r.Status, r.Body)
		}
	}
	// 一条别的执行的、一条不属于任何执行的
	for _, runID := range []string{"run-y", ""} {
		hdr := map[string]string{}
		if runID != "" {
			hdr["X-TGW-Task-Run"] = runID
		}
		e.Raw(http.MethodPost, "/v1/messages", key, e.json(map[string]any{
			"model": modelFake, "max_tokens": 16, "stream": false,
			"messages": []map[string]string{{"role": "user", "content": "hi"}}}), hdr)
	}
	calls, err := e.Store.CallsForRun(context.Background(), "run-x")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 3 {
		t.Fatalf("run-x 应有 3 条调用记录，得到 %d", len(calls))
	}
	for i, c := range calls {
		if len(c.Attempts) == 0 {
			t.Errorf("第 %d 条调用应带 attempts", i)
		}
		if c.Outcome != model.OutcomeSuccess {
			t.Errorf("第 %d 条调用的结果应为 success，得到 %s", i, c.Outcome)
		}
	}
	if calls, _ := e.Store.CallsForRun(context.Background(), "run-none"); len(calls) != 0 {
		t.Errorf("不存在的执行不应有调用记录，得到 %d 条", len(calls))
	}
}
