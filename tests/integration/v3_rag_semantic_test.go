package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"tgw/internal/model"
)

// 本文件验证知识库语义检索完整闭环（FR-238 ~ FR-248、SC-211 ~ SC-214）：
// 使用本地 httptest 假嵌入与假重排服务，通过真实 HTTP 接口覆盖配置加密脱敏、连接测试、
// 父子分块（存小查大）、混合检索、重排提准与失败回退、入库原子性、切换模型作废、
// 全量/单篇重新索引、损坏向量文件自愈以及删除文档/项目连带清理。

// fakeEmbedSrv 是确定性的假嵌入服务（OpenAI 兼容 POST /v1/embeddings）。
// 按同义主题组把不同措辞映射到相近向量方向，便于构造「无共同关键词但语义匹配」的测试。
type fakeEmbedSrv struct {
	srv *httptest.Server

	mu            sync.Mutex
	expectedKey   string
	dim           int
	failMode      string // "" | "auth" | "500"
	calls         int
	lastAuth      string
	lastModel     string
	receivedTexts []string
}

// semanticAxes 定义几组语义轴：同组里的不同词汇共享同一维度，彼此之间不共享字面关键词。
var semanticAxes = [][]string{
	{"回滚", "逆向撤销", "表结构恢复", "降级脚本"},
	{"零停机", "蓝绿切换", "双版本发布", "灰度流量"},
	{"鉴权令牌", "签名校验", "访问控制", "会话凭证"},
	{"连接池", "并发上限", "长连接复用", "超时回收"},
}

func deterministicEmbed(text string, dim int) []float32 {
	vec := make([]float32, dim)
	// 先给每个维度一点微弱且确定的正文指纹，避免全零向量。
	for i, r := range []rune(text) {
		vec[(int(r)+i)%dim] += 0.01
	}
	// 同义主题轴占主导权重。
	for axisIdx, synonyms := range semanticAxes {
		if axisIdx >= dim {
			break
		}
		for _, kw := range synonyms {
			if strings.Contains(text, kw) {
				vec[axisIdx] += 4.0
				break
			}
		}
	}
	var sum float64
	for _, v := range vec {
		sum += float64(v) * float64(v)
	}
	norm := float32(math.Sqrt(sum))
	if norm == 0 {
		vec[0] = 1
		return vec
	}
	for i := range vec {
		vec[i] /= norm
	}
	return vec
}

func startFakeEmbedSrv(t *testing.T, dim int, expectedKey string) *fakeEmbedSrv {
	t.Helper()
	f := &fakeEmbedSrv{dim: dim, expectedKey: expectedKey}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/embeddings") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		f.mu.Lock()
		f.calls++
		f.lastAuth = r.Header.Get("Authorization")
		expKey := f.expectedKey
		failMode := f.failMode
		curDim := f.dim
		f.mu.Unlock()

		if failMode == "auth" || (expKey != "" && r.Header.Get("Authorization") != "Bearer "+expKey) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid api key ` + expKey + `"}}`))
			return
		}
		if failMode == "500" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"upstream embedding down"}}`))
			return
		}
		var req struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.lastModel = req.Model
		f.receivedTexts = append(f.receivedTexts, req.Input...)
		f.mu.Unlock()

		data := make([]map[string]any, 0, len(req.Input))
		for i, txt := range req.Input {
			data = append(data, map[string]any{
				"index":     i,
				"embedding": deterministicEmbed(txt, curDim),
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeEmbedSrv) setFail(mode string) {
	f.mu.Lock()
	f.failMode = mode
	f.mu.Unlock()
}

func (f *fakeEmbedSrv) setDim(d int) {
	f.mu.Lock()
	f.dim = d
	f.mu.Unlock()
}

// fakeRerankSrv 是可控的假重排服务（POST /v1/rerank）。
// 可指定一个 boostNeedle，含该子串的候选文档会获得最高分 0.99，其余得 0.12。
type fakeRerankSrv struct {
	srv *httptest.Server

	mu          sync.Mutex
	expectedKey string
	boostNeedle string
	failMode    string // "" | "500" | "auth"
	calls       int
	lastQuery   string
	lastDocs    []string
}

func startFakeRerankSrv(t *testing.T, expectedKey string) *fakeRerankSrv {
	t.Helper()
	f := &fakeRerankSrv{expectedKey: expectedKey}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/rerank") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		f.mu.Lock()
		f.calls++
		expKey := f.expectedKey
		failMode := f.failMode
		needle := f.boostNeedle
		f.mu.Unlock()

		if failMode == "auth" || (expKey != "" && r.Header.Get("Authorization") != "Bearer "+expKey) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"rerank unauthorized"}}`))
			return
		}
		if failMode == "500" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"rerank service overloaded"}}`))
			return
		}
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
		f.lastQuery = req.Query
		f.lastDocs = append([]string(nil), req.Documents...)
		f.mu.Unlock()

		type item struct {
			Index          int     `json:"index"`
			RelevanceScore float64 `json:"relevance_score"`
		}
		results := make([]item, 0, len(req.Documents))
		for i, doc := range req.Documents {
			score := 0.12 + float64(len(req.Documents)-i)*0.01
			if needle != "" && strings.Contains(doc, needle) {
				score = 0.99
			}
			results = append(results, item{Index: i, RelevanceScore: score})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeRerankSrv) setBoost(needle string) {
	f.mu.Lock()
	f.boostNeedle = needle
	f.mu.Unlock()
}

func (f *fakeRerankSrv) setFail(mode string) {
	f.mu.Lock()
	f.failMode = mode
	f.mu.Unlock()
}

// TestV3SC212ModelConfigSecurityAndUnconfiguredFallback 覆盖 FR-238、FR-244、FR-246、SC-212：
// 1. 未配置嵌入模型时，文档索引状态为 skipped，检索退回纯关键词并保持 v0.3 兼容结构；
// 2. 连接测试返回维度与可读错误且绝不泄露 Key；
// 3. 保存配置后读接口只返回掩码与 keySet，省略 apiKey 更新保持原密钥；写接口受 CSRF 防护。
func TestV3SC212ModelConfigSecurityAndUnconfiguredFallback(t *testing.T) {
	v := newV3Env(t)
	embedSrv := startFakeEmbedSrv(t, 16, "sk-embed-secret-9999")
	rerankSrv := startFakeRerankSrv(t, "sk-rerank-secret-8888")

	// 1. 初始未配置状态
	var embView model.RAGModelConfigView
	v.decode(v.API(http.MethodGet, "/api/rag/models/embedding", nil), &embView)
	if embView.Configured || embView.KeySet {
		t.Fatalf("初始嵌入配置应为未配置：%+v", embView)
	}
	var idxState model.RAGIndexOverview
	v.decode(v.API(http.MethodGet, "/api/rag/index-state", nil), &idxState)
	if idxState.State != "unconfigured" {
		t.Fatalf("未配置时索引状态应为 unconfigured，得到 %+v", idxState)
	}

	// 未配置时写入文档：indexStatus 应为 skipped，检索 mode=keyword 且兼容 items 字段（SC-212）
	rDoc := v.API(http.MethodPost, "/api/rag/documents", map[string]any{
		"title":   "部署手册",
		"content": "标准发布采用 BlueGreen 蓝绿切流并验证健康探针。",
	})
	if rDoc.Status != http.StatusCreated {
		t.Fatalf("未配置嵌入模型写入文档失败：%d %s", rDoc.Status, rDoc.Body)
	}
	var docResp struct {
		ID          int64  `json:"id"`
		IndexStatus string `json:"indexStatus"`
	}
	v.decode(rDoc, &docResp)
	if docResp.IndexStatus != "skipped" {
		t.Errorf("未配置嵌入模型时文档 indexStatus 应为 skipped，得到 %q", docResp.IndexStatus)
	}

	var searchResp struct {
		Query   string `json:"query"`
		Mode    string `json:"mode"`
		Results []struct {
			DocID   int64    `json:"docId"`
			Sources []string `json:"sources"`
			Snippet string   `json:"snippet"`
		} `json:"results"`
		Items []struct {
			Doc struct {
				ID int64 `json:"id"`
			} `json:"doc"`
			Snippet string `json:"snippet"`
		} `json:"items"`
	}
	v.decode(v.API(http.MethodGet, "/api/rag/search?q=BlueGreen", nil), &searchResp)
	if searchResp.Mode != "keyword" || len(searchResp.Results) != 1 || len(searchResp.Items) != 1 || searchResp.Items[0].Doc.ID != docResp.ID {
		t.Fatalf("SC-212 未配置嵌入模型时关键词检索回归异常：%+v", searchResp)
	}

	// 2. 连接测试（FR-244）：先测错误密钥 → 200 ok=false reason=auth 且不泄露密钥明文；再测正确密钥 → 200 ok=true dim=16
	rTestBad := v.API(http.MethodPost, "/api/rag/models/embedding/test", map[string]any{
		"baseUrl": embedSrv.srv.URL + "/v1",
		"model":   "bge-m3",
		"apiKey":  "sk-wrong-key-7777",
	})
	if rTestBad.Status != http.StatusOK {
		t.Fatalf("连接测试失败时 HTTP 状态也应为 200，得到 %d %s", rTestBad.Status, rTestBad.Body)
	}
	if strings.Contains(string(rTestBad.Body), "sk-wrong-key-7777") {
		t.Fatalf("连接测试错误消息泄露了输入 Key 明文：%s", rTestBad.Body)
	}
	var testRes struct {
		OK      bool   `json:"ok"`
		Dim     int    `json:"dim"`
		Reason  string `json:"reason"`
		Message string `json:"message"`
	}
	v.decode(rTestBad, &testRes)
	if testRes.OK || testRes.Reason != "auth" {
		t.Errorf("错误密钥连接测试应返回 ok=false reason=auth，得到 %+v", testRes)
	}

	rTestOK := v.API(http.MethodPost, "/api/rag/models/embedding/test", map[string]any{
		"baseUrl": embedSrv.srv.URL + "/v1",
		"model":   "bge-m3",
		"apiKey":  "sk-embed-secret-9999",
	})
	v.decode(rTestOK, &testRes)
	if !testRes.OK || testRes.Dim != 16 {
		t.Fatalf("正确密钥连接测试应返回 ok=true dim=16，得到 %+v", testRes)
	}

	rRerankTest := v.API(http.MethodPost, "/api/rag/models/rerank/test", map[string]any{
		"baseUrl": rerankSrv.srv.URL + "/v1",
		"model":   "bge-reranker-v2-m3",
		"apiKey":  "sk-rerank-secret-8888",
	})
	v.decode(rRerankTest, &testRes)
	if !testRes.OK {
		t.Fatalf("重排连接测试应返回 ok=true，得到 %+v", testRes)
	}

	// 3. 保存配置并验证脱敏（FR-238、FR-246）
	rPut := v.API(http.MethodPut, "/api/rag/models/embedding", map[string]any{
		"baseUrl": embedSrv.srv.URL + "/v1",
		"model":   "bge-m3",
		"apiKey":  "sk-embed-secret-9999",
	})
	if rPut.Status != http.StatusOK {
		t.Fatalf("保存嵌入配置失败：%d %s", rPut.Status, rPut.Body)
	}
	if strings.Contains(string(rPut.Body), "sk-embed-secret-9999") {
		t.Fatalf("保存响应泄露明文 Key：%s", rPut.Body)
	}
	rGet := v.API(http.MethodGet, "/api/rag/models/embedding", nil)
	if strings.Contains(string(rGet.Body), "sk-embed-secret-9999") {
		t.Fatalf("读接口泄露明文 Key：%s", rGet.Body)
	}
	v.decode(rGet, &embView)
	if !embView.Configured || !embView.KeySet || embView.KeyHint != "…9999" {
		t.Errorf("嵌入配置视图异常：%+v", embView)
	}

	// 省略 apiKey 再保存一次，然后空 apiKey 调 /test 验证原加密密钥仍被复用
	rPutKeep := v.API(http.MethodPut, "/api/rag/models/embedding", map[string]any{
		"baseUrl": embedSrv.srv.URL,
		"model":   "bge-m3",
	})
	if rPutKeep.Status != http.StatusOK {
		t.Fatalf("省略 apiKey 更新失败：%d %s", rPutKeep.Status, rPutKeep.Body)
	}
	v.decode(v.API(http.MethodPost, "/api/rag/models/embedding/test", map[string]any{}), &testRes)
	if !testRes.OK || testRes.Dim != 16 {
		t.Fatalf("复用已保存密钥的连接测试失败：%+v", testRes)
	}

	// 4. 非法模型类型返回 404；写接口缺少 X-TGW-Session 返回 401
	if r404 := v.API(http.MethodGet, "/api/rag/models/unknown", nil); r404.Status != http.StatusNotFound {
		t.Errorf("非法模型类型应返回 404，得到 %d", r404.Status)
	}
	for _, tc := range []struct{ method, path string }{
		{http.MethodPut, "/api/rag/models/embedding"},
		{http.MethodPost, "/api/rag/models/embedding/test"},
		{http.MethodPost, "/api/rag/reindex"},
	} {
		r := v.Raw(tc.method, tc.path, "", []byte(`{}`), nil)
		if r.Status != http.StatusUnauthorized {
			t.Errorf("%s %s 缺少会话令牌应返回 401，得到 %d", tc.method, tc.path, r.Status)
		}
	}
}

// TestV3SC211SC214ParentChildHybridAndRerank 覆盖 FR-239 ~ FR-243、FR-247、FR-248、SC-211、SC-214：
// 1. 写入 1 万字以上长文，验证父块拼接恒等于原文（SC-211）；
// 2. 用无共同关键词的改述查询命中目标文档，返回命中的小块（chunk）与完整父块（parent）（SC-211）；
// 3. 开启重排后作用在子块上、把目标文档提至第 1 位（SC-214）；重排故障时平滑回退并标记 reranked=false；
// 4. 嵌入服务故障时入库/覆盖具备原子性（FR-242），且检索平滑降级为关键词（FR-241）。
func TestV3SC211SC214ParentChildHybridAndRerank(t *testing.T) {
	v := newV3Env(t)
	embedSrv := startFakeEmbedSrv(t, 16, "sk-emb-1")
	rerankSrv := startFakeRerankSrv(t, "sk-rr-1")

	// 配置嵌入模型（暂不配重排）
	if r := v.API(http.MethodPut, "/api/rag/models/embedding", map[string]any{
		"baseUrl": embedSrv.srv.URL + "/v1",
		"model":   "bge-m3",
		"apiKey":  "sk-emb-1",
	}); r.Status != http.StatusOK {
		t.Fatalf("配置嵌入模型失败：%d %s", r.Status, r.Body)
	}

	// 构造 1 万字以上的长文：前 3 段为背景章节，第 4 段（目标段落）专讲「表结构恢复与逆向撤销」
	// 刻意不包含「回滚」二字，后面再跟 3 段其他章节，使总字数 > 10000 字符。
	var longDoc strings.Builder
	fillerPara := func(idx int) string {
		return fmt.Sprintf("## 第 %d 节 工程基线说明\n\n%s\n\n",
			idx, strings.Repeat("这是系统架构与日常研发规范的常规说明文字，用于铺陈上下文与章节背景，不包含特定故障处理步骤。", 40))
	}
	longDoc.WriteString(fillerPara(1))
	longDoc.WriteString(fillerPara(2))
	longDoc.WriteString(fillerPara(3))
	targetAnchor := "【核心恢复步骤】当线上的表结构恢复流程被触发时，必须先停止写入事务，再按顺序执行逆向撤销脚本并核对校验和，最后通知值班人验证索引完整性。"
	longDoc.WriteString("## 第 4 节 异常变更的逆向撤销手册\n\n")
	longDoc.WriteString("前置检查：确认备份快照与事务日志均已就绪。\n")
	longDoc.WriteString(targetAnchor + "\n")
	longDoc.WriteString(strings.Repeat("后续收尾检查清单：核对只读副本延迟、确认应用连接正常恢复。", 12) + "\n\n")
	longDoc.WriteString(fillerPara(5))
	longDoc.WriteString(fillerPara(6))
	longDoc.WriteString(fillerPara(7))
	longText := longDoc.String()
	if len([]rune(longText)) < 10000 {
		t.Fatalf("测试长文应超过 10000 字符，当前仅 %d", len([]rune(longText)))
	}

	// 写入长文（目标文档）与一篇干扰文档（也在同一语义轴上，用于测试重排提准 SC-214）
	rLong := v.API(http.MethodPost, "/api/rag/documents", map[string]any{
		"title":    "数据库维护长篇指南",
		"fileName": "db-guide.md",
		"content":  longText,
	})
	if rLong.Status != http.StatusCreated {
		t.Fatalf("写入长文失败：%d %s", rLong.Status, rLong.Body)
	}
	var docLong struct {
		ID          int64  `json:"id"`
		IndexStatus string `json:"indexStatus"`
		ChunkCount  int    `json:"chunkCount"`
	}
	v.decode(rLong, &docLong)
	if docLong.IndexStatus != "indexed" || docLong.ChunkCount < 20 {
		t.Fatalf("长文入库后应为 indexed 且切出足够多子块：%+v", docLong)
	}

	// SC-211 强不变量：数据库里该文档的全部 parent 块按 seq 拼接必须恒等于原文
	rows, err := v.Store.DB().QueryContext(context.Background(),
		"SELECT content FROM rag_chunks WHERE doc_id = ? AND kind = 'parent' ORDER BY seq ASC", docLong.ID)
	if err != nil {
		t.Fatal(err)
	}
	var joined strings.Builder
	parentCnt := 0
	for rows.Next() {
		var part string
		if err := rows.Scan(&part); err != nil {
			t.Fatal(err)
		}
		joined.WriteString(part)
		parentCnt++
	}
	rows.Close()
	if parentCnt < 5 {
		t.Errorf("1 万字长文应切出多个父块，实际 %d", parentCnt)
	}
	if joined.String() != longText {
		t.Fatalf("SC-211 违背：全部父块按序拼接长度=%d 与原文长度=%d 不一致", len(joined.String()), len(longText))
	}

	// 再写入一篇同主题短文档，含精确词「回滚」（未重排时关键词+语义双命中分数高于纯语义长文）
	rNoise := v.API(http.MethodPost, "/api/rag/documents", map[string]any{
		"title":    "变更记录摘要",
		"fileName": "changelog.md",
		"content":  "上周五提过一次回滚演练的排期通知，具体操作步骤见主手册。",
	})
	if rNoise.Status != http.StatusCreated {
		t.Fatalf("写入干扰文档失败：%d %s", rNoise.Status, rNoise.Body)
	}
	var docNoise struct {
		ID int64 `json:"id"`
	}
	v.decode(rNoise, &docNoise)

	// 检查索引健康状态
	var idxState model.RAGIndexOverview
	v.decode(v.API(http.MethodGet, "/api/rag/index-state", nil), &idxState)
	if idxState.State != "ready" || idxState.Documents != 2 || idxState.Indexed != 2 || !idxState.VectorFile.OK || idxState.VectorFile.Bytes <= 0 {
		t.Fatalf("索引状态应为 ready 且向量文件健康：%+v", idxState)
	}

	// 1. 仅嵌入模型（未配重排）：用「怎么回滚已执行的变更」查询（长文里完全不含「回滚」二字）
	type searchResPayload struct {
		Query            string `json:"query"`
		Mode             string `json:"mode"`
		Reranked         bool   `json:"reranked"`
		RerankConfigured bool   `json:"rerankConfigured"`
		Results          []struct {
			DocID   int64    `json:"docId"`
			Title   string   `json:"title"`
			Score   float64  `json:"score"`
			Sources []string `json:"sources"`
			Chunk   *struct {
				Content   string `json:"content"`
				StartRune int    `json:"startRune"`
				EndRune   int    `json:"endRune"`
			} `json:"chunk"`
			Parent *struct {
				Content   string `json:"content"`
				Seq       int    `json:"seq"`
				StartRune int    `json:"startRune"`
				EndRune   int    `json:"endRune"`
			} `json:"parent"`
		} `json:"results"`
	}

	var resHybrid searchResPayload
	v.decode(v.API(http.MethodGet, "/api/rag/search?q=怎么回滚已执行的变更", nil), &resHybrid)
	if resHybrid.Mode != "hybrid" || resHybrid.Reranked || resHybrid.RerankConfigured {
		t.Fatalf("未配置重排时应返回 mode=hybrid reranked=false：%+v", resHybrid)
	}
	longRankBefore := -1
	for i, item := range resHybrid.Results {
		if item.DocID == docLong.ID {
			longRankBefore = i
			if item.Chunk == nil || item.Parent == nil {
				t.Fatalf("SC-211：语义命中必须同时返回 chunk 与 parent：%+v", item)
			}
			if !strings.Contains(item.Parent.Content, "前置检查：确认备份快照与事务日志均已就绪") ||
				!strings.Contains(item.Parent.Content, "核心恢复步骤") {
				t.Errorf("SC-211：父块应包含完整上下文，实际 parent=%q", item.Parent.Content)
			}
			if len([]rune(item.Parent.Content)) <= len([]rune(item.Chunk.Content)) {
				t.Errorf("SC-211：父块长度（%d）应大于命中的子块（%d）",
					len([]rune(item.Parent.Content)), len([]rune(item.Chunk.Content)))
			}
			break
		}
	}
	if longRankBefore < 0 {
		t.Fatalf("SC-211：无共同关键词的长文未被语义检索命中：%+v", resHybrid.Results)
	}
	// SC-214 的前提：未重排时目标长文并不在第 1 位（干扰文档含精确词「回滚」，关键词与语义双命中的融合分更高）。
	// 没有这条前提，「重排后仍排第 1」只能说明没有变差，证明不了重排提升了准确性。
	if longRankBefore == 0 {
		t.Fatalf("SC-214 前提不成立：未重排时目标长文已在第 1 位，重排无法体现提升：%+v", resHybrid.Results)
	}

	// 2. 配置重排模型，让假重排把含「核心恢复步骤」的子块排到第 1 位（SC-214、FR-247）
	rerankSrv.setBoost("核心恢复步骤")
	if r := v.API(http.MethodPut, "/api/rag/models/rerank", map[string]any{
		"baseUrl": rerankSrv.srv.URL + "/v1",
		"model":   "bge-reranker-v2-m3",
		"apiKey":  "sk-rr-1",
	}); r.Status != http.StatusOK {
		t.Fatalf("配置重排模型失败：%d %s", r.Status, r.Body)
	}

	var resRerank searchResPayload
	v.decode(v.API(http.MethodGet, "/api/rag/search?q=怎么回滚已执行的变更", nil), &resRerank)
	if resRerank.Mode != "hybrid+rerank" || !resRerank.Reranked || !resRerank.RerankConfigured {
		t.Fatalf("配置重排后应返回 mode=hybrid+rerank reranked=true：%+v", resRerank)
	}
	if len(resRerank.Results) == 0 || resRerank.Results[0].DocID != docLong.ID {
		t.Fatalf("SC-214：重排后目标长文应排在第 1 位（重排前=%d），实际：%+v", longRankBefore, resRerank.Results)
	}
	t.Logf("SC-214 重排提升准确性：查询「%s」共 %d 条候选，目标长文重排前排第 %d 位，重排后排第 1 位", resRerank.Query, len(resRerank.Results), longRankBefore+1)
	if resRerank.Results[0].Parent == nil || !strings.Contains(resRerank.Results[0].Parent.Content, "前置检查：确认备份快照") {
		t.Errorf("FR-247：重排后返回给调用方的仍必须是完整父块")
	}
	// 验证重排服务收到的是子块文本（长度应远小于 2000 字的父块）
	rerankSrv.mu.Lock()
	gotDocs := append([]string(nil), rerankSrv.lastDocs...)
	rerankSrv.mu.Unlock()
	for _, d := range gotDocs {
		if len([]rune(d)) > 600 {
			t.Errorf("FR-247：传给重排服务的应是子块而非父块，收到长度=%d", len([]rune(d)))
		}
	}

	// 3. 重排服务不可用时，检索仍成功并返回未重排结果（SC-214、FR-247）
	rerankSrv.setFail("500")
	var resFallback searchResPayload
	rFB := v.API(http.MethodGet, "/api/rag/search?q=怎么回滚已执行的变更", nil)
	if rFB.Status != http.StatusOK {
		t.Fatalf("SC-214：重排不可用时检索绝不能失败，得到 %d %s", rFB.Status, rFB.Body)
	}
	v.decode(rFB, &resFallback)
	if resFallback.Mode != "hybrid" || resFallback.Reranked || !resFallback.RerankConfigured || len(resFallback.Results) == 0 {
		t.Fatalf("SC-214：重排失败应平滑回退到 hybrid 且 reranked=false, rerankConfigured=true：%+v", resFallback)
	}
	rerankSrv.setFail("")

	// 4. 嵌入服务故障时的入库原子性与检索降级（FR-241、FR-242）
	embedSrv.setFail("500")
	// 4a. 新增文档失败 → 返回 502 embedding_failed，库与磁盘不留记录
	rAddFail := v.API(http.MethodPost, "/api/rag/documents", map[string]any{
		"title":    "不应入库的文档",
		"fileName": "should-not-exist.md",
		"content":  "这段内容不应落库也不应留磁盘文件。",
	})
	if rAddFail.Status != http.StatusBadGateway {
		t.Fatalf("FR-242：嵌入失败应返回 502，得到 %d %s", rAddFail.Status, rAddFail.Body)
	}
	if _, err := os.Stat(filepath.Join(v.Layout.RAGDir, "global", "should-not-exist.md")); !os.IsNotExist(err) {
		t.Errorf("FR-242：入库失败后不应留下磁盘文件，err=%v", err)
	}
	// 4b. 同名覆盖更新失败 → 原文档与原磁盘内容完整保留
	rUpdFail := v.API(http.MethodPost, "/api/rag/documents", map[string]any{
		"title":    "变更记录摘要",
		"fileName": "changelog.md",
		"content":  "覆盖失败的新正文不应该留下来。",
	})
	if rUpdFail.Status != http.StatusBadGateway {
		t.Fatalf("FR-242：覆盖更新嵌入失败应返回 502，得到 %d %s", rUpdFail.Status, rUpdFail.Body)
	}
	diskBytes, err := os.ReadFile(filepath.Join(v.Layout.RAGDir, "global", "changelog.md"))
	if err != nil || !strings.Contains(string(diskBytes), "回滚演练") {
		t.Errorf("FR-242：覆盖更新失败后原磁盘文件应回滚保留，got=%q err=%v", string(diskBytes), err)
	}
	// 4c. 检索时嵌入服务不可用 → 自动降级为关键词检索而非报错（FR-241）
	var resKWFallback searchResPayload
	rKW := v.API(http.MethodGet, "/api/rag/search?q=回滚演练", nil)
	if rKW.Status != http.StatusOK {
		t.Fatalf("FR-241：嵌入服务故障时检索应降级为关键词，得到 %d %s", rKW.Status, rKW.Body)
	}
	v.decode(rKW, &resKWFallback)
	if resKWFallback.Mode != "keyword" || len(resKWFallback.Results) != 1 || resKWFallback.Results[0].DocID != docNoise.ID {
		t.Fatalf("FR-241：降级结果不对：%+v", resKWFallback)
	}
	embedSrv.setFail("")
}

// TestV3FR240FR243ModelSwitchReindexSelfHealAndDelete 覆盖 FR-240、FR-243：
// 1. 更换嵌入模型名后旧向量立即作废（vectorsInvalidated=true，indexState=stale）；
// 2. 全量与单篇重新索引恢复 ready；
// 3. 破坏 vectors.bin 后检索自动检测并重建自愈；
// 4. 删除文档与删除项目后不再被语义检索命中。
func TestV3FR240FR243ModelSwitchReindexSelfHealAndDelete(t *testing.T) {
	v := newV3Env(t)
	embedSrv := startFakeEmbedSrv(t, 12, "sk-switch-1")

	if r := v.API(http.MethodPut, "/api/rag/models/embedding", map[string]any{
		"baseUrl": embedSrv.srv.URL + "/v1",
		"model":   "model-v1",
		"apiKey":  "sk-switch-1",
	}); r.Status != http.StatusOK {
		t.Fatalf("配置模型 v1 失败：%d %s", r.Status, r.Body)
	}

	projDir := makeProjectDir(t, false, false, "")
	var proj struct {
		ID int64 `json:"id"`
	}
	v.decode(v.API(http.MethodPost, "/api/projects", map[string]any{
		"name": "向量项目", "cwd": projDir,
	}), &proj)

	var docGlobal, docProj struct {
		ID int64 `json:"id"`
	}
	v.decode(v.API(http.MethodPost, "/api/rag/documents", map[string]any{
		"title":   "全局鉴权手册",
		"content": "所有写请求必须携带会话凭证并完成签名校验。",
	}), &docGlobal)
	v.decode(v.API(http.MethodPost, "/api/rag/documents", map[string]any{
		"projectId": proj.ID,
		"title":     "项目连接池说明",
		"content":   "数据库连接池设置合理的并发上限与超时回收时间。",
	}), &docProj)

	// 1. 更换嵌入模型（且换维度 12 → 24）：旧向量立即作废（FR-243）
	embedSrv.setDim(24)
	rSwitch := v.API(http.MethodPut, "/api/rag/models/embedding", map[string]any{
		"baseUrl": embedSrv.srv.URL + "/v1",
		"model":   "model-v2",
	})
	if rSwitch.Status != http.StatusOK {
		t.Fatalf("切换模型失败：%d %s", rSwitch.Status, rSwitch.Body)
	}
	var swResp struct {
		VectorsInvalidated bool `json:"vectorsInvalidated"`
	}
	v.decode(rSwitch, &swResp)
	if !swResp.VectorsInvalidated {
		t.Errorf("FR-243：更换模型名后应返回 vectorsInvalidated=true")
	}
	var idxState model.RAGIndexOverview
	v.decode(v.API(http.MethodGet, "/api/rag/index-state", nil), &idxState)
	if idxState.State != "stale" {
		t.Fatalf("FR-243：切换模型后索引状态应为 stale，得到 %+v", idxState)
	}

	// 2. 全量重新索引 → 恢复 ready 且维度更新为 24
	rReindex := v.API(http.MethodPost, "/api/rag/reindex", map[string]any{})
	if rReindex.Status != http.StatusOK {
		t.Fatalf("全量重新索引失败：%d %s", rReindex.Status, rReindex.Body)
	}
	var riRes struct {
		Indexed int `json:"indexed"`
		Failed  int `json:"failed"`
	}
	v.decode(rReindex, &riRes)
	if riRes.Indexed != 2 || riRes.Failed != 0 {
		t.Fatalf("全量重索引应成功 2 篇失败 0 篇，得到 %+v", riRes)
	}
	v.decode(v.API(http.MethodGet, "/api/rag/index-state", nil), &idxState)
	if idxState.State != "ready" || idxState.Dim != 24 || !idxState.VectorFile.OK {
		t.Fatalf("全量重索引后状态应为 ready dim=24：%+v", idxState)
	}

	// 单篇重新索引
	rSingle := v.API(http.MethodPost, "/api/rag/reindex", map[string]any{"docId": docGlobal.ID})
	v.decode(rSingle, &riRes)
	if rSingle.Status != http.StatusOK || riRes.Indexed != 1 || riRes.Failed != 0 {
		t.Fatalf("单篇重索引失败：status=%d res=%+v", rSingle.Status, riRes)
	}

	// 3. 破坏 vectors.bin（先关闭映射再截断模拟进程重启前磁盘损坏），随后检索触发自动重建自愈（FR-240）
	if err := v.Admin.CloseRAG(); err != nil {
		t.Fatal(err)
	}
	vecPath := filepath.Join(v.Layout.RAGDir, "vectors.bin")
	if err := os.WriteFile(vecPath, []byte("corrupted"), 0o600); err != nil {
		t.Fatal(err)
	}
	v.decode(v.API(http.MethodGet, "/api/rag/index-state", nil), &idxState)
	if idxState.VectorFile.OK || idxState.State != "stale" {
		t.Fatalf("损坏向量文件后 index-state 应报告 vectorFile.ok=false state=stale：%+v", idxState)
	}
	var healRes struct {
		Mode    string `json:"mode"`
		Results []struct {
			DocID int64 `json:"docId"`
		} `json:"results"`
	}
	v.decode(v.API(http.MethodGet, "/api/rag/search?q=访问控制", nil), &healRes)
	if healRes.Mode != "hybrid" || len(healRes.Results) == 0 || healRes.Results[0].DocID != docGlobal.ID {
		t.Fatalf("FR-240：破坏向量文件后检索应自动重建并命中全局鉴权文档：%+v", healRes)
	}
	v.decode(v.API(http.MethodGet, "/api/rag/index-state", nil), &idxState)
	if idxState.State != "ready" || !idxState.VectorFile.OK {
		t.Fatalf("自愈后 index-state 应恢复 ready：%+v", idxState)
	}

	// 4. 删除文档与删除项目：不再被语义检索命中
	if r := v.API(http.MethodDelete, fmt.Sprintf("/api/rag/documents/%d", docGlobal.ID), nil); r.Status != http.StatusOK {
		t.Fatalf("删除全局文档失败：%d %s", r.Status, r.Body)
	}
	v.decode(v.API(http.MethodGet, "/api/rag/search?q=访问控制", nil), &healRes)
	for _, r := range healRes.Results {
		if r.DocID == docGlobal.ID {
			t.Errorf("已删除的文档不应再出现在语义检索结果中")
		}
	}
	if r := v.API(http.MethodDelete, fmt.Sprintf("/api/projects/%d", proj.ID), nil); r.Status != http.StatusOK {
		t.Fatalf("删除项目失败：%d %s", r.Status, r.Body)
	}
	v.decode(v.API(http.MethodGet, "/api/rag/index-state", nil), &idxState)
	if idxState.Documents != 0 || idxState.Chunks != 0 {
		t.Errorf("全部文档与项目删除后应剩 0 文档 0 分块，得到 %+v", idxState)
	}
}
