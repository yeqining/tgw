package drill

// T511 的语义检索演练（续 v4_t511_test.go）：真实 TGW 进程里配置嵌入与重排，受管任务的 context.search
// 经 TGW 的网关访问回环假服务。三个任务分别核对 hybrid+rerank、重排失败回退、受理之后换了嵌入服务。

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
)

func TestV4DrillManagedT511SemanticSearch(t *testing.T) {
	skipLegacyScheduler(t)
	steps := map[int]scriptStep{}
	w := newManagedWorldMarks(t, steps, t511Markers, tgwBin)
	fake := newT511RAGFake(t)
	put := func(kind, name string) {
		t.Helper()
		body := map[string]any{"baseUrl": fake.srv.URL + "/v1", "model": name, "apiKey": "sk-drill-" + kind}
		if r := w.g.api(http.MethodPut, "/api/rag/models/"+kind, body, nil); r.status != http.StatusOK {
			t.Fatalf("保存 %s 配置失败：status=%d body=%s", kind, r.status, r.body)
		}
	}
	put("embedding", "bge-m3")
	put("rerank", "bge-rerank")
	jia := w.createProject(t, "甲")
	yi := w.createProject(t, "乙")
	w.addDoc(t, jia, "回滚方案", "甲的回滚方案 "+t511DocJia+"：先停写。")
	w.addDoc(t, yi, "回滚方案", "回滚 回滚 回滚 回滚 "+t511DocYi+"：乙的候选得分更高。")
	w.addDoc(t, 0, "回滚方案", "全局的回滚方案 "+t511DocGlobal+"：保留现场。")
	var reindex struct {
		Indexed int `json:"indexed"`
		Failed  int `json:"failed"`
	}
	if r := w.g.api(http.MethodPost, "/api/rag/reindex", map[string]any{}, &reindex); r.status != http.StatusOK || reindex.Failed != 0 || reindex.Indexed != 3 {
		t.Fatalf("建索引失败：status=%d body=%s %+v", r.status, r.body, reindex)
	}
	indexed, _ := fake.seen()

	search := scriptStep{Kind: "tool", Calls: []scriptedCall{{ID: "search", Name: "context__search", Args: map[string]any{"query": "回滚"}}}}
	// 最终回答之前，假上游必须已收到甲与全局的实际结果，且结果里带有这一步要求的模式或原因；乙的内容不能出现。
	final := func(fact string) scriptStep {
		return scriptStep{Kind: "text", Text: "检索完成。",
			Require: []string{t511DocJia, t511DocGlobal, fact}, Forbid: []string{t511DocYi}}
	}
	steps[1], steps[2] = search, final("hybrid+rerank")
	steps[3], steps[4] = search, final("rerank_failed")
	steps[5], steps[6] = search, final("config_changed")

	execution := map[string]any{"readRoots": []string{"."}, "writeRoots": []string{"."}, "createRoots": []string{}, "allowKnowledge": true}
	run := func(name string) (int64, model.ContextReceipt) {
		t.Helper()
		id := w.submitContext(t, t.TempDir(), jia, name, execution, []int64{})
		if task, ok := w.waitTaskState(t, id, "done", 60*time.Second); !ok {
			t.Fatalf("%s：任务未完成：%s %v %+v", name, task.State, task.FailureReason, w.up.calls())
		}
		snap := w.snapshot(t, id)
		if snap.Context == nil || len(snap.ContextReceipts) != 1 || len(snap.ContextReceipts[0].Sources) == 0 {
			t.Fatalf("%s：应有一条带来源的检索回执：%+v", name, snap.ContextReceipts)
		}
		return id, snap.ContextReceipts[0]
	}

	// 1. 混合召回并重排成功。
	_, first := run("语义检索")
	if first.Mode != "hybrid+rerank" || !first.Reranked || first.Degraded || first.Reason != "" {
		t.Errorf("重排成功应回 hybrid+rerank：%+v", first)
	}
	scopes := map[string]bool{}
	for _, s := range first.Sources {
		scopes[s.Scope] = true
		if s.Version == "" || s.Availability != model.SourceAvailable {
			t.Errorf("来源应带版本且此刻可用：%+v", s)
		}
		for _, from := range s.Sources {
			if from != "keyword" && from != "semantic" {
				t.Errorf("来源标记只能是 keyword 或 semantic：%+v", s.Sources)
			}
		}
	}
	if !scopes["project"] || !scopes["global"] {
		t.Errorf("应同时命中本项目与全局：%+v", first.Sources)
	}

	// 2. 重排失败：沿用重排前的顺序，如实标明 rerank_failed。
	fake.setRerankOK(false)
	if _, second := run("重排失败"); second.Mode != "hybrid" || second.Reranked || !second.Degraded || second.Reason != "rerank_failed" {
		t.Errorf("重排失败应回 hybrid + rerank_failed：%+v", second)
	}

	// 3. 受理之后换了嵌入服务：回退本地关键词，不用新服务。先把第一次模型请求卡住，等配置改完再放行。
	fake.setRerankOK(true)
	w.up.hold(5)
	id := w.submitContext(t, t.TempDir(), jia, "服务切换", execution, []int64{})
	w.up.waitCalls(t, 5, 40*time.Second)
	put("embedding", "bge-m3-v2")
	w.up.release(5)
	if task, ok := w.waitTaskState(t, id, "done", 60*time.Second); !ok {
		t.Fatalf("服务切换：任务未完成：%s %v %+v", task.State, task.FailureReason, w.up.calls())
	}
	third := w.snapshot(t, id).ContextReceipts[0]
	if third.Mode != "keyword" || third.Reranked || !third.Degraded || third.Reason != "config_changed" || len(third.Sources) == 0 {
		t.Errorf("换了嵌入服务应回关键词 + config_changed：%+v", third)
	}

	// 范围：三次检索送出的查询都只有查询词；送给重排的候选里没有乙的内容；上游请求里没有乙的标记。
	calls := w.up.calls()
	if len(calls) != 6 {
		t.Fatalf("三个任务应各有一次工具调用与一次最终回答，共 6 次请求：%d", len(calls))
	}
	for i, c := range calls {
		if c.Violation != "" {
			t.Errorf("第 %d 次请求没有通过前置核对：%s", i+1, c.Violation)
		}
		if len(c.PromptMarks) != 0 || !hasNone(c.Marks, t511DocYi) {
			t.Errorf("第 %d 次请求的范围不符：提示 %v 工具 %v", i+1, c.PromptMarks, c.Marks)
		}
		if i == len(calls)-1 && !hasAll(c.Marks, t511DocJia, t511DocGlobal) {
			t.Errorf("最后一次请求应带甲与全局的结果：%v", c.Marks)
		}
	}
	embed, docs := fake.seen()
	queries := embed[len(indexed):]
	if len(queries) != 2 {
		t.Errorf("检索时只应发出两次嵌入请求（第三个任务回退关键词）：%d %q", len(queries), queries)
	}
	for _, q := range queries {
		if strings.TrimSpace(q) != "回滚" {
			t.Errorf("嵌入请求只应带查询词：%q", q)
		}
	}
	if len(docs) == 0 {
		t.Fatal("重排应收到候选")
	}
	for _, d := range docs {
		if strings.Contains(d, t511DocYi) || strings.Contains(d, "乙的") {
			t.Errorf("乙项目的候选不应送给重排：%q", d)
		}
	}
	_ = yi
}
