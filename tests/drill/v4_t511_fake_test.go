package drill

// T511 语义检索演练用的假服务（续 v4_t511_test.go）：回环地址上的假嵌入与假重排，同一个地址按路径区分。
// 只记录收到的文本，供用例核对范围；不涉及任何真实资料或凭据。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type t511RAGFake struct {
	srv   *httptest.Server
	mu    sync.Mutex
	embed []string // 每次嵌入请求的输入（建索引时的子块与检索时的查询词都记在这里）
	docs  []string // 最近一次送给重排的候选
	ok    bool     // 重排此刻是否可用
}

func newT511RAGFake(t *testing.T) *t511RAGFake {
	t.Helper()
	f := &t511RAGFake{ok: true}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/embeddings", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.embed = append(f.embed, req.Input...)
		f.mu.Unlock()
		data := make([]map[string]any, 0, len(req.Input))
		for i, text := range req.Input {
			data = append(data, map[string]any{"index": i, "embedding": t511Embed(text)})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	})
	mux.HandleFunc("/v1/rerank", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string   `json:"query"`
			Documents []string `json:"documents"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.docs = append([]string(nil), req.Documents...)
		ok := f.ok
		f.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		type item struct {
			Index          int     `json:"index"`
			RelevanceScore float64 `json:"relevance_score"`
		}
		out := make([]item, 0, len(req.Documents))
		for i, d := range req.Documents {
			score := 0.5 - float64(i)*0.01
			if strings.Contains(d, t511DocGlobal) {
				score = 0.99
			}
			out = append(out, item{Index: i, RelevanceScore: score})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"results": out})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// t511Embed 是确定的假向量：含「回滚」的文本落在同一个方向上，其余给一个弱方向。
func t511Embed(text string) []float32 {
	v := make([]float32, 8)
	v[0] = 0.1
	if strings.Contains(text, "回滚") {
		v[0] = 1
	}
	v[1+len([]rune(text))%6] += 0.2
	return v
}

func (f *t511RAGFake) setRerankOK(ok bool) {
	f.mu.Lock()
	f.ok = ok
	f.mu.Unlock()
}

// seen 返回到此刻为止收到的全部嵌入输入与最近一次的重排候选。
func (f *t511RAGFake) seen() (embed, docs []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.embed...), append([]string(nil), f.docs...)
}
