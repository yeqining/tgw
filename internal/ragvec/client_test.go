package ragvec

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestResolveEndpointURL(t *testing.T) {
	cases := []struct {
		base, action, want string
	}{
		{"https://api.openai.com/v1", "embeddings", "https://api.openai.com/v1/embeddings"},
		{"https://api.openai.com/v1/", "embeddings", "https://api.openai.com/v1/embeddings"},
		{"https://api.openai.com", "embeddings", "https://api.openai.com/v1/embeddings"},
		{"https://api.openai.com/v1/embeddings", "embeddings", "https://api.openai.com/v1/embeddings"},
		{"https://api.siliconflow.cn/v1", "rerank", "https://api.siliconflow.cn/v1/rerank"},
		{"https://api.cohere.com/v2/rerank", "rerank", "https://api.cohere.com/v2/rerank"},
		{"http://127.0.0.1:11434", "rerank", "http://127.0.0.1:11434/v1/rerank"},
		{"https://dashscope.aliyuncs.com/compatible-mode/v1", "embeddings", "https://dashscope.aliyuncs.com/compatible-mode/v1/embeddings"},
	}
	for _, tc := range cases {
		if got := resolveEndpointURL(tc.base, tc.action); got != tc.want {
			t.Errorf("resolveEndpointURL(%q, %q) = %q，期望 %q", tc.base, tc.action, got, tc.want)
		}
	}
}

func TestClientEmbedBatchingAndOrdering(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			t.Errorf("路径不对：%s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer secret-embed-key" {
			t.Errorf("Authorization 不对：%q", got)
		}
		calls.Add(1)
		var req embedRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		// 故意乱序返回 index，验证客户端按 index 重排回输入顺序。
		data := make([]map[string]any, 0, len(req.Input))
		for i := len(req.Input) - 1; i >= 0; i-- {
			v := float32(len(req.Input[i]))
			data = append(data, map[string]any{"index": i, "embedding": []float32{v, 1}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()

	c := &Client{HTTP: srv.Client(), EmbedBatch: 2, EmbedTimeout: 5 * time.Second}
	inputs := []string{"a", "bb", "ccc", "dddd", "eeeee"}
	vecs, dim, err := c.Embed(context.Background(), Endpoint{BaseURL: srv.URL, Model: "bge-m3", APIKey: "secret-embed-key"}, inputs)
	if err != nil {
		t.Fatalf("Embed 失败：%v", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("5 条输入每批 2 条应请求 3 次，实际 %d", calls.Load())
	}
	if dim != 2 || len(vecs) != 5 {
		t.Fatalf("维度或条数不对：dim=%d len=%d", dim, len(vecs))
	}
	for i, want := range []float32{1, 2, 3, 4, 5} {
		if vecs[i][0] != want {
			t.Fatalf("第 %d 条向量顺序错位：得到 %v，期望首个分量 %v", i, vecs[i], want)
		}
	}

	gotDim, latency, err := c.TestEmbed(context.Background(), Endpoint{BaseURL: srv.URL + "/v1", Model: "bge-m3", APIKey: "secret-embed-key"})
	if err != nil || gotDim != 2 || latency < 0 {
		t.Fatalf("TestEmbed 失败：dim=%d latency=%d err=%v", gotDim, latency, err)
	}
}

func TestClientRerankFormatsAndOrdering(t *testing.T) {
	// 同时测试 results[].relevance_score 与 data[].score 两种主流响应格式。
	for _, tc := range []struct {
		name string
		body string
	}{
		{
			name: "cohere_siliconflow",
			body: `{"results":[{"index":2,"relevance_score":0.92},{"index":0,"relevance_score":0.31},{"index":1,"relevance_score":0.85}]}`,
		},
		{
			name: "data_score",
			body: `{"data":[{"index":0,"score":0.31},{"index":2,"score":0.92},{"index":1,"score":0.85}]}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/rerank" {
					t.Errorf("路径不对：%s", r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c := NewClient()
			c.HTTP = srv.Client()
			scores, err := c.Rerank(context.Background(), Endpoint{BaseURL: srv.URL + "/v1", Model: "bge-reranker", APIKey: "k"}, "问题", []string{"d0", "d1", "d2"}, 2)
			if err != nil {
				t.Fatalf("Rerank 失败：%v", err)
			}
			if len(scores) != 2 || scores[0].Index != 2 || scores[1].Index != 1 {
				t.Fatalf("重排顺序或截断不对：%+v", scores)
			}
			if _, err := c.TestRerank(context.Background(), Endpoint{BaseURL: srv.URL + "/v1", Model: "bge-reranker", APIKey: "k"}); err != nil {
				t.Fatalf("TestRerank 失败：%v", err)
			}
		})
	}
}

func TestClientErrorClassificationAndSecretRedaction(t *testing.T) {
	const secret = "sk-super-secret-rag-key-987654"
	cases := []struct {
		name       string
		status     int
		body       string
		wantReason ErrorReason
	}{
		{"401_auth", http.StatusUnauthorized, `{"error":{"message":"invalid key ` + secret + `"}}`, ReasonAuth},
		{"404_not_found", http.StatusNotFound, `{"error":"model not found"}`, ReasonNotFound},
		{"400_bad_model", http.StatusBadRequest, `{"error":{"message":"unknown model foo"}}`, ReasonNotFound},
		{"500_bad_resp", http.StatusInternalServerError, `server exploded with ` + secret, ReasonBadResponse},
		{"200_bad_json", http.StatusOK, `not json`, ReasonBadResponse},
		{"200_wrong_count", http.StatusOK, `{"data":[]}`, ReasonBadResponse},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c := NewClient()
			c.HTTP = srv.Client()
			_, _, err := c.Embed(context.Background(), Endpoint{BaseURL: srv.URL, Model: "m", APIKey: secret}, []string{"hi"})
			if err == nil {
				t.Fatal("期望返回错误")
			}
			if ReasonOf(err) != tc.wantReason {
				t.Fatalf("错误归类不对：得到 %q，期望 %q（err=%v）", ReasonOf(err), tc.wantReason, err)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("错误信息绝不能包含 API Key 明文：%q", err.Error())
			}
		})
	}

	// 超时归类为 network。
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(500 * time.Millisecond):
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()
	c := &Client{HTTP: slow.Client(), RerankTimeout: 40 * time.Millisecond}
	_, err := c.Rerank(context.Background(), Endpoint{BaseURL: slow.URL, Model: "r", APIKey: secret}, "q", []string{"a"}, 1)
	if err == nil || ReasonOf(err) != ReasonNetwork {
		t.Fatalf("超时应归类为 network：err=%v reason=%q", err, ReasonOf(err))
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("超时错误不应泄露密钥：%q", err.Error())
	}
	var ce *ClientError
	if !errors.As(err, &ce) {
		t.Fatalf("应返回 *ClientError，得到 %T", err)
	}
}
