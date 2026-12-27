package admin

// T511 受管资料工具检索实现（RAGService.ContextSearch）的用例（contracts/t511.md 第 3.2 节）：
// 未配置嵌入、正常混合、重排成功与失败、服务切换、索引不可用、嵌入失败、短查询、无命中、
// 查询与候选的敏感检查、范围限制（乙项目与未选内容一律不进候选与重排）。用本机回环的假嵌入/重排服务。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"tgw/internal/acceptance"
	"tgw/internal/crypto"
	"tgw/internal/model"
	"tgw/internal/store"
)

const (
	searchMarkJia     = "MARK-JIA-CONTENT"
	searchMarkYi      = "MARK-YI-CONTENT"
	searchMarkGlobal  = "MARK-GLOBAL-CONTENT"
	searchMarkSecret  = "MARK-SECRET-CONTENT"
	searchMarkJiaAlt  = "MARK-JIA-OTHER"
	searchSecretValue = "sk-tgw-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

// fakeRAGSrv 同时扮演嵌入与重排服务（路径后缀 /embeddings 与 /rerank），记录收到的文本供范围断言。
type fakeRAGSrv struct {
	srv *httptest.Server

	mu         sync.Mutex
	embedCalls int
	rerankCall int
	embedInput []string
	rerankDocs []string
	embedFail  bool
	rerankFail bool
	boost      string
	dim        int
}

func newFakeRAGSrv(t *testing.T) *fakeRAGSrv {
	t.Helper()
	f := &fakeRAGSrv{dim: 8}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/embeddings"):
			var req struct {
				Model string   `json:"model"`
				Input []string `json:"input"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.mu.Lock()
			f.embedCalls++
			f.embedInput = append(f.embedInput, req.Input...)
			fail, dim := f.embedFail, f.dim
			f.mu.Unlock()
			if fail {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":{"message":"embedding down"}}`))
				return
			}
			data := make([]map[string]any, 0, len(req.Input))
			for i, txt := range req.Input {
				vec := make([]float32, dim)
				// 含「回滚」的文本落在同一方向上（语义近），其余给一个弱且确定的方向。
				vec[0] = 0.1
				if strings.Contains(txt, "回滚") {
					vec[0] = 1
				}
				vec[1+i%dim] += 0.2
				for k, r := range []rune(txt) {
					vec[(int(r)+k)%dim] += 0.001
				}
				data = append(data, map[string]any{"index": i, "embedding": vec})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		case strings.HasSuffix(r.URL.Path, "/rerank"):
			var req struct {
				Model     string   `json:"model"`
				Query     string   `json:"query"`
				Documents []string `json:"documents"`
				TopN      int      `json:"top_n"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.mu.Lock()
			f.rerankCall++
			f.rerankDocs = append([]string(nil), req.Documents...)
			fail, boost := f.rerankFail, f.boost
			f.mu.Unlock()
			if fail {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":{"message":"rerank down"}}`))
				return
			}
			type item struct {
				Index          int     `json:"index"`
				RelevanceScore float64 `json:"relevance_score"`
			}
			out := make([]item, 0, len(req.Documents))
			for i, d := range req.Documents {
				score := 0.5 - float64(i)*0.01
				if boost != "" && strings.Contains(d, boost) {
					score = 0.99
				}
				out = append(out, item{Index: i, RelevanceScore: score})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": out})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeRAGSrv) set(fn func(f *fakeRAGSrv)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeRAGSrv) counts() (embed, rerank int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.embedCalls, f.rerankCall
}

type contextSearchEnv struct {
	t      *testing.T
	store  *store.Store
	rag    *RAGService
	srv    *fakeRAGSrv
	jia    *model.Project
	yi     *model.Project
	docJia *model.RAGDocument
	docYi  *model.RAGDocument
	docGlb *model.RAGDocument
}

// newContextSearchEnv 建一个项目甲、项目乙与一篇全局文档，各自带同标题、同查询词和不同的合成标记。
func newContextSearchEnv(t *testing.T) *contextSearchEnv {
	t.Helper()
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
	e := &contextSearchEnv{t: t, store: st, srv: newFakeRAGSrv(t)}
	ragDir := t.TempDir()
	e.rag = NewRAGService(st, nil, func() string { return ragDir })
	t.Cleanup(func() { _ = e.rag.Close() })
	if e.jia, err = st.CreateProject(ctx, store.ProjectInput{Name: "甲", Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if e.yi, err = st.CreateProject(ctx, store.ProjectInput{Name: "乙", Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	add := func(pid *int64, title, content string) *model.RAGDocument {
		d, err := st.AddRAGDocument(ctx, store.RAGInput{ProjectID: pid, Title: title, FileName: title + ".md", RelPath: title + ".md", Content: content})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	e.docJia = add(&e.jia.ID, "交付要求", "甲项目交付要求：报告须列出输入版本（"+searchMarkJia+"）。"+searchMarkJiaAlt)
	e.docYi = add(&e.yi.ID, "交付要求", "乙项目交付要求：回滚 回滚 回滚 回滚（"+searchMarkYi+"）。")
	e.docGlb = add(nil, "交付要求", "全局交付要求：通用报告须列出来源（"+searchMarkGlobal+"）。")
	return e
}

func (e *contextSearchEnv) configureEmbed() string {
	e.t.Helper()
	if _, _, err := e.store.SaveRAGModelConfig(context.Background(), model.RAGModelEmbedding, model.RAGModelConfigInput{
		BaseURL: e.srv.srv.URL + "/v1", Model: "bge-m3", APIKey: "sk-embed-key",
	}); err != nil {
		e.t.Fatal(err)
	}
	cfg, _, err := e.store.GetRAGModelConfig(context.Background(), model.RAGModelEmbedding)
	if err != nil {
		e.t.Fatal(err)
	}
	return model.ContextServiceFingerprint(cfg.BaseURL, cfg.Model)
}

func (e *contextSearchEnv) configureRerank() string {
	e.t.Helper()
	if _, _, err := e.store.SaveRAGModelConfig(context.Background(), model.RAGModelRerank, model.RAGModelConfigInput{
		BaseURL: e.srv.srv.URL + "/v1", Model: "bge-rerank", APIKey: "sk-rerank-key",
	}); err != nil {
		e.t.Fatal(err)
	}
	cfg, _, err := e.store.GetRAGModelConfig(context.Background(), model.RAGModelRerank)
	if err != nil {
		e.t.Fatal(err)
	}
	return model.ContextServiceFingerprint(cfg.BaseURL, cfg.Model)
}

func (e *contextSearchEnv) reindex() {
	e.t.Helper()
	res, err := e.rag.Reindex(context.Background(), nil)
	if err != nil || res.Failed != 0 {
		e.t.Fatalf("建索引失败：%+v %v", res, err)
	}
}

func (e *contextSearchEnv) search(embedFP, rerankFP, query string, limit int) model.ContextSearchResult {
	e.t.Helper()
	res, err := e.rag.ContextSearch(context.Background(), model.ContextSearchRequest{
		ProjectID: e.jia.ID, ProjectUUID: e.jia.UUID, Query: query, Limit: limit,
		Scopes: model.ContextScopes, EmbeddingFP: embedFP, RerankFP: rerankFP,
	})
	if err != nil {
		e.t.Fatalf("检索不应返回内部错误：%v", err)
	}
	return res
}

func docVersion(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func resultDocIDs(res model.ContextSearchResult) []int64 {
	out := make([]int64, 0, len(res.Results))
	for _, r := range res.Results {
		out = append(out, r.DocID)
	}
	return out
}

func hasDoc(ids []int64, id int64) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

// TestContextSearchUnconfiguredAndShortQuery：没配置嵌入时只走本地关键词（unconfigured），范围只有本项目与全局；
// 之后才新增的嵌入服务不使用（config_changed）；短查询回退到 LIKE 也能命中。
func TestContextSearchUnconfiguredAndShortQuery(t *testing.T) {
	e := newContextSearchEnv(t)
	res := e.search("", "", "交付要求", 5)
	if res.Failure != "" || res.Mode != "keyword" || res.Reranked || !res.Degraded || res.Reason != "unconfigured" {
		t.Fatalf("未配置嵌入应为 keyword + unconfigured：%+v", res)
	}
	ids := resultDocIDs(res)
	if !hasDoc(ids, e.docJia.ID) || !hasDoc(ids, e.docGlb.ID) || hasDoc(ids, e.docYi.ID) {
		t.Fatalf("应命中甲与全局各一份、不含乙：%v", ids)
	}
	wantVersion := map[int64]string{
		e.docJia.ID: docVersion("甲项目交付要求：报告须列出输入版本（" + searchMarkJia + "）。" + searchMarkJiaAlt),
		e.docGlb.ID: docVersion("全局交付要求：通用报告须列出来源（" + searchMarkGlobal + "）。"),
	}
	for _, r := range res.Results {
		if wantVersion[r.DocID] != "" && r.Version != wantVersion[r.DocID] {
			t.Errorf("版本应是命中时完整正文的 SHA-256：%+v", r)
		}
	}
	for _, r := range res.Results {
		if strings.Contains(r.Snippet, searchMarkYi) || (r.Scope != "project" && r.Scope != "global") {
			t.Errorf("范围或内容不对：%+v", r)
		}
	}
	// 短查询（不足 3 个字符，trigram 索引用不上）回退到 LIKE，同样限定本项目与全局。
	short := e.search("", "", "要求", 5)
	if short.Failure != "" || short.Mode != "keyword" || !short.Degraded || short.Reason != "unconfigured" {
		t.Errorf("短查询应回退关键词并保留未配置嵌入的事实：%+v", short)
	}
	if ids := resultDocIDs(short); !hasDoc(ids, e.docJia.ID) || !hasDoc(ids, e.docGlb.ID) || hasDoc(ids, e.docYi.ID) {
		t.Errorf("短查询应命中甲与全局、不含乙：%v", ids)
	}
	// 冻结时未配置、之后才配置嵌入：config_changed，不用新服务。
	fp := e.configureEmbed()
	_ = fp
	after := e.search("", "", "交付要求", 5)
	if after.Mode != "keyword" || !after.Degraded || after.Reason != "config_changed" {
		t.Errorf("新增嵌入服务后应 config_changed：%+v", after)
	}
	if n, _ := e.srv.counts(); n != 0 {
		t.Errorf("keyword 路径不应调用嵌入服务：%d 次", n)
	}
}

// TestContextSearchHybridRerankAndDegrade：正常混合 + 重排成功、重排失败回退、重排配置变更、无命中；
// 乙的文档（语义得分更高）与敏感候选既不返回、也不送给重排。
func TestContextSearchHybridRerankAndDegrade(t *testing.T) {
	e := newContextSearchEnv(t)
	embedFP := e.configureEmbed()
	e.reindex()
	// 索引时嵌入的是全部子块；先清掉记录，只看检索调用实际发出的请求。
	e.srv.set(func(f *fakeRAGSrv) { f.embedInput, f.embedCalls = nil, 0 })
	// 只做混合检索（未配置重排）：mode=hybrid、reranked=false、degraded=false。
	res := e.search(embedFP, "", "回滚", 5)
	if res.Failure != "" || res.Mode != "hybrid" || res.Reranked || res.Degraded || res.Reason != "" {
		t.Fatalf("混合召回成功应为 hybrid 且不降级：%+v", res)
	}
	ids := resultDocIDs(res)
	if hasDoc(ids, e.docYi.ID) || !hasDoc(ids, e.docJia.ID) || !hasDoc(ids, e.docGlb.ID) {
		t.Errorf("混合检索只能返回甲与全局的文档，不能拿乙的候选凑数：%v", ids)
	}
	// 配置重排（在冻结前）：重排成功。
	rerankFP := e.configureRerank()
	e.srv.set(func(f *fakeRAGSrv) { f.boost = searchMarkGlobal })
	res = e.search(embedFP, rerankFP, "回滚", 5)
	if res.Failure != "" || res.Mode != "hybrid+rerank" || !res.Reranked || res.Degraded {
		t.Fatalf("重排成功应为 hybrid+rerank：%+v", res)
	}
	if len(res.Results) != 2 || res.Results[0].Scope != "global" || res.Results[1].Scope != "project" {
		t.Errorf("结果应按重排顺序且只含甲的文档与全局文档：%+v", res.Results)
	}
	// 实际送给重排的候选里没有乙与未授权内容。
	e.srv.mu.Lock()
	docs := append([]string(nil), e.srv.rerankDocs...)
	inputs := append([]string(nil), e.srv.embedInput...)
	e.srv.mu.Unlock()
	if len(docs) == 0 {
		t.Fatal("重排应收到候选")
	}
	for _, d := range docs {
		if strings.Contains(d, searchMarkYi) || strings.Contains(d, "乙项目") {
			t.Errorf("乙项目的候选不应送给重排：%q", d)
		}
	}
	for _, in := range inputs {
		if strings.Contains(in, searchMarkYi) || strings.Contains(in, searchMarkJia) || strings.Contains(in, searchMarkGlobal) {
			t.Errorf("嵌入请求只应带查询词，不应带文档内容：%q", in)
		}
	}
	// 重排失败：沿用重排前顺序，hybrid、reranked=false、degraded=true、reason=rerank_failed。
	e.srv.set(func(f *fakeRAGSrv) { f.rerankFail = true })
	res = e.search(embedFP, rerankFP, "回滚", 5)
	if res.Mode != "hybrid" || res.Reranked || !res.Degraded || res.Reason != "rerank_failed" {
		t.Errorf("重排失败应回退 hybrid + rerank_failed：%+v", res)
	}
	if ids := resultDocIDs(res); !hasDoc(ids, e.docJia.ID) || !hasDoc(ids, e.docGlb.ID) || hasDoc(ids, e.docYi.ID) {
		t.Errorf("重排失败仍应返回范围内的命中：%v", ids)
	}
	e.srv.set(func(f *fakeRAGSrv) { f.rerankFail = false })
	// 冻结之后重排配置被换掉（换了模型）：config_changed，退回关键词且不用新服务。
	if _, _, err := e.store.SaveRAGModelConfig(context.Background(), model.RAGModelRerank, model.RAGModelConfigInput{
		BaseURL: e.srv.srv.URL + "/v1", Model: "bge-rerank-v2", APIKey: "sk-rerank-key",
	}); err != nil {
		t.Fatal(err)
	}
	_, beforeRerank := e.srv.counts()
	res = e.search(embedFP, rerankFP, "回滚", 5)
	if res.Mode != "keyword" || !res.Degraded || res.Reason != "config_changed" {
		t.Errorf("重排配置变化应 config_changed 并退回关键词：%+v", res)
	}
	if _, afterRerank := e.srv.counts(); afterRerank != beforeRerank {
		t.Errorf("配置变化后不应调用旧的重排服务")
	}
	// 冻结时未授权重排、之后新增了重排服务：同样按 config_changed 退回关键词，不用新服务。
	res = e.search(embedFP, "", "回滚", 5)
	if res.Mode != "keyword" || !res.Degraded || res.Reason != "config_changed" {
		t.Errorf("新增重排服务后应 config_changed：%+v", res)
	}
}

// TestContextSearchNoHitsKeepsEmpty：成功但没有命中时 results 为空、保留实际模式；关键词路径没有候选就不声称重排。
func TestContextSearchNoHitsKeepsEmpty(t *testing.T) {
	e := newContextSearchEnv(t)
	res := e.search("", "", "完全不存在的词", 5)
	if res.Failure != "" || res.Mode != "keyword" || res.Reranked || !res.Degraded || res.Reason != "unconfigured" || len(res.Results) != 0 {
		t.Errorf("无命中应是空结果且保留模式与降级事实：%+v", res)
	}
	if len(res.Results) > 0 {
		t.Errorf("不应返回结果：%+v", res.Results)
	}
}

// TestContextSearchFailuresAndSensitive：索引不可用不自动重建（index_unavailable）；嵌入失败（embedding_failed）；
// 含敏感标记的查询不发往嵌入；含敏感标记的候选不送重排也不返回；未知项目与取消分别回 denied / interrupted。
func TestContextSearchFailuresAndSensitive(t *testing.T) {
	e := newContextSearchEnv(t)
	embedFP := e.configureEmbed()
	// 已配置嵌入但还没有建索引：不自动重建、不调用嵌入，keyword + index_unavailable。
	res := e.search(embedFP, "", "交付要求", 5)
	if res.Mode != "keyword" || !res.Degraded || res.Reason != "index_unavailable" || res.Failure != "" {
		t.Fatalf("索引不可用应回退关键词并报 index_unavailable：%+v", res)
	}
	if n, _ := e.srv.counts(); n != 0 {
		t.Errorf("索引不可用时应直接回退关键词：%d %v", n, res)
	}
	e.reindex()
	// 嵌入服务失败：keyword + embedding_failed，关键词仍然命中。
	e.srv.set(func(f *fakeRAGSrv) { f.embedFail = true })
	res = e.search(embedFP, "", "交付要求", 5)
	if res.Mode != "keyword" || !res.Degraded || res.Reason != "embedding_failed" || len(res.Results) == 0 {
		t.Errorf("嵌入失败应回退关键词并报 embedding_failed：%+v", res)
	}
	if hasDoc(resultDocIDs(res), e.docYi.ID) {
		t.Errorf("嵌入失败时也不能越过范围：%v", resultDocIDs(res))
	}
	e.srv.set(func(f *fakeRAGSrv) { f.embedFail = false })
	// 含敏感标记的查询：denied，且不发往嵌入服务。
	before, _ := e.srv.counts()
	res = e.search(embedFP, "", secretQuery(), 5)
	if res.Failure != acceptance.CodeDenied || len(res.Results) != 0 {
		t.Errorf("敏感查询应 denied：%+v", res)
	}
	if n, _ := e.srv.counts(); n != before {
		t.Errorf("敏感查询不应发往嵌入服务")
	}
	// 含敏感标记的文档：作为候选被挡掉（不送重排、不返回），其余文档照常返回。
	secretDoc, err := e.store.AddRAGDocument(context.Background(), store.RAGInput{ProjectID: &e.jia.ID, Title: "含密", FileName: "s.md", RelPath: "s.md", Content: "回滚方案里的凭据 " + searchSecretValue + " " + searchMarkSecret})
	if err != nil {
		t.Fatal(err)
	}
	e.reindex()
	e.srv.set(func(f *fakeRAGSrv) { f.rerankDocs = nil })
	res = e.search(embedFP, "", "回滚", 5)
	if res.Failure != "" || res.Mode != "hybrid" {
		t.Fatalf("敏感候选应只是被挡掉，不应让检索失败：%+v", res)
	}
	ids := resultDocIDs(res)
	if hasDoc(ids, secretDoc.ID) || hasDoc(ids, e.docYi.ID) || !hasDoc(ids, e.docJia.ID) || !hasDoc(ids, e.docGlb.ID) {
		t.Errorf("敏感候选与乙的文档都不应返回：%v", ids)
	}
	e.srv.mu.Lock()
	for _, d := range e.srv.rerankDocs {
		if strings.Contains(d, searchSecretValue) || strings.Contains(d, searchMarkSecret) {
			t.Errorf("含敏感内容的候选不应送给重排：%q", d)
		}
	}
	e.srv.mu.Unlock()
	// 未知项目：denied，不当作零命中。
	other, err := e.rag.ContextSearch(context.Background(), model.ContextSearchRequest{ProjectID: 99999, Query: "交付要求"})
	if err != nil || other.Failure != acceptance.CodeDenied {
		t.Errorf("未知项目应 denied：%+v %v", other, err)
	}
	// 已取消的请求：interrupted。
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	interrupted, err := e.rag.ContextSearch(canceled, model.ContextSearchRequest{ProjectID: e.jia.ID, Query: "交付要求"})
	if err != nil || interrupted.Failure != acceptance.CodeInterrupted {
		t.Errorf("已取消的检索应 interrupted：%+v %v", interrupted, err)
	}
}

func secretQuery() string { return "帮我找 " + searchSecretValue }
