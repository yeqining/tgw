package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/tools/fakeupstream/fakeupstream"
)

func TestCacheRoutingRebindAndStats(t *testing.T) {
	e := New(t)
	var failNext atomic.Bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-TGW-Session-ID") != "" {
			t.Error("会话头泄漏")
		}
		if failNext.Swap(false) {
			http.Error(w, "busy", 503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":1,"prompt_tokens_details":{"cached_tokens":60}}}`))
	}))
	defer s.Close()
	u := e.AddUpstream("multi", s.URL, model.ProtocolOpenAI, "a", "b")
	group := e.AddGroup("coding", Member{u, "a", 1}, Member{u, "b", 1})
	_, key := e.AddKey("first", group)
	_, other := e.AddKey("second", group)
	invoke := func(k, session, msg string) *model.Call {
		t.Helper()
		e.Advance(time.Millisecond)
		e.wants(e.Raw("POST", "/v1/chat/completions", k, e.json(map[string]any{"model": "coding", "messages": []map[string]string{{"role": "user", "content": msg}}}), map[string]string{"X-TGW-Session-ID": session}), 200, "调用")
		return e.lastDetail()
	}
	first := invoke(key, "private-value", "one")
	if first.RoutingStrategy != "session" || first.SessionHash == "" || first.SessionSource != "explicit" || first.AffinityHit {
		t.Fatalf("新会话 %+v", first)
	}
	next := invoke(key, "private-value", "two")
	if !next.AffinityHit || next.RoutingReason != "session" || first.Attempts[0].UpstreamModel != next.Attempts[0].UpstreamModel {
		t.Fatalf("未命中原模型 %+v", next)
	}
	raw, _ := json.Marshal(next)
	if strings.Contains(string(raw), "private-value") {
		t.Fatal("泄漏原始会话")
	}
	failNext.Store(true)
	changed := invoke(key, "private-value", "three")
	if !changed.AffinityChanged || !changed.Switched || changed.SwitchReason != "failure" || len(changed.Attempts) != 2 {
		t.Fatalf("切换原因 %+v", changed)
	}
	again := invoke(key, "private-value", "four")
	if !again.AffinityHit || again.Attempts[0].UpstreamModel != changed.Attempts[1].UpstreamModel {
		t.Fatalf("没有重绑 %+v", again)
	}
	if again.CacheReadTokens == nil || *again.CacheReadTokens != 60 || again.Attempts[0].CacheReadTokens == nil || again.CacheWriteTokens != nil {
		t.Fatalf("用量 %+v", again)
	}
	if c := invoke(other, "private-value", "other"); c.AffinityHit || c.SessionHash == first.SessionHash {
		t.Fatal("跨 Key 复用")
	}
	var rows []struct{ Requests, Covered, Hits, Read, CoveredInput, Bound, Reused, Changed, WritesReported int }
	e.decode(e.API("GET", idPath("/api/stats/cache?groupId=", group, ""), nil), &rows)
	var n, h, b, m int
	for _, v := range rows {
		if v.Requests != v.Covered || v.Hits != v.Covered || v.Read != 60*v.Requests || v.CoveredInput != 100*v.Requests || v.WritesReported != 0 {
			t.Fatalf("统计 %+v", v)
		}
		n += v.Requests
		h += v.Reused
		b += v.Bound
		m += v.Changed
	}
	if n != 5 || h != 2 || b != 3 || m != 1 {
		t.Fatalf("汇总 %+v", rows)
	}
	patch := func(strategy string, status int) {
		e.wants(e.API("PATCH", idPath("/api/groups/", group, ""), map[string]any{"routingStrategy": strategy}), status, "修改策略")
	}
	patch("invalid", 422)
	patch("cache", 200)
	long := strings.Repeat("stable ", 4000)
	a := invoke(key, "alpha", long+"one")
	bcall := invoke(key, "beta", long+"two")
	if bcall.RoutingReason != "prefix" || bcall.Attempts[0].UpstreamModel != a.Attempts[0].UpstreamModel {
		t.Fatalf("前缀未命中 %+v", bcall)
	}
	if c := invoke(other, "gamma", long); c.RoutingReason == "prefix" {
		t.Fatal("跨 Key 复用前缀")
	}
	e.Advance(61 * time.Minute)
	if c := invoke(key, "beta", long); c.AffinityHit || c.RoutingReason != "weighted" {
		t.Fatalf("条目未过期 %+v", c)
	}
	patch("primary", 200)
	if c := invoke(key, "beta", "text"); c.RoutingReason != "primary" || c.Attempts[0].UpstreamModel != "a" {
		t.Fatalf("主备 %+v", c)
	}
	patch("random", 200)
	if c := invoke(key, "beta", "text"); c.AffinityHit || c.RoutingReason != "weighted" {
		t.Fatalf("随机 %+v", c)
	}
}

// 使用真实任务和执行表，但不启动调度循环，验证不同会话之间的项目偏好。
func TestCacheProjectPreference(t *testing.T) {
	e := &SchedEnv{Env: New(t), bin: fakeAgentBin(t)}
	ctx := context.Background()
	up := e.FakeUpstream("project", fakeupstream.ProtoOpenAI)
	uid := e.AddUpstream("project", up.URL(), model.ProtocolOpenAI, "a", "b")
	gid := e.AddGroup("work", Member{uid, "a", 1}, Member{uid, "b", 1})
	e.wants(e.API("PATCH", idPath("/api/groups/", gid, ""), map[string]any{"routingStrategy": "cache"}), 200, "开启项目偏好")
	aid := e.AddFakeAgent(gid, FakeAgentOptions{})
	key := e.agentKeyOf(aid)
	_, other := e.AddKey("unrelated", gid)
	makeRun := func(name string) string {
		proj, err := e.Store.CreateProject(ctx, store.ProjectInput{Name: name, Cwd: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		task, err := e.Store.CreateTask(ctx, &store.TaskInput{AgentID: &aid, ProjectID: &proj.ID, Cwd: proj.Cwd, UserPrompt: "work", FullPrompt: "work"})
		if err != nil {
			t.Fatal(err)
		}
		run, err := e.Store.StartRunTx(ctx, nil, task.ID, false, false)
		if err != nil {
			t.Fatal(err)
		}
		return run.RunID
	}
	invoke := func(k, runID, sess string) *model.Call {
		t.Helper()
		e.Advance(time.Millisecond)
		e.wants(e.Raw("POST", "/v1/chat/completions", k, []byte(`{"model":"work","messages":[{"role":"user","content":"task"}]}`), map[string]string{"X-TGW-Task-Run": runID, "X-TGW-Session-ID": sess}), 200, "调度调用")
		return e.lastDetail()
	}
	run1, run2 := makeRun("one"), makeRun("two")
	first := invoke(key, run1, "")
	next := invoke(key, run1, "new-session")
	if first.SessionSource != "task_run" || next.RoutingReason != "project" || first.Attempts[0].UpstreamModel != next.Attempts[0].UpstreamModel {
		t.Fatalf("项目偏好失效 %+v %+v", first, next)
	}
	if c := invoke(key, run2, "another"); c.RoutingReason != "weighted" {
		t.Fatal("跨项目复用")
	}
	if _, err := e.Store.RunProject(ctx, run1, *invoke(other, run1, "external").KeyID); err == nil {
		t.Fatal("其他 Key 可以引用任务项目")
	}
}
