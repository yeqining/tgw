package ragvec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// 本文件实现外部嵌入（OpenAI /v1/embeddings 兼容）与重排（Cohere / Jina / SiliconFlow / vLLM /v1/rerank 兼容）
// HTTP 客户端（FR-238、FR-244、FR-246、FR-247；contracts/dashboard-api.md 6.1 节）。
//
// 安全要求：APIKey 只写入 Authorization 请求头，绝不进入错误字符串或返回结果。

const (
	// DefaultEmbedTimeout 是单批嵌入请求的默认超时。
	DefaultEmbedTimeout = 30 * time.Second
	// DefaultRerankTimeout 是单次重排请求的默认超时（略短，超时后调用方可快速回退，FR-247）。
	DefaultRerankTimeout = 10 * time.Second
	// DefaultEmbedBatchSize 是每批发送给嵌入服务的文本条数上限（兼顾吞吐与各大服务商单批限制）。
	DefaultEmbedBatchSize = 32
	// maxRespBytes 限制外部响应体大小，避免异常上游撑爆内存。
	maxRespBytes = 64 << 20
)

// ErrorReason 是供连接测试与看板展示的归类错误原因（contracts/dashboard-api.md 6.1 节）。
type ErrorReason string

const (
	ReasonAuth        ErrorReason = "auth"
	ReasonNotFound    ErrorReason = "not_found"
	ReasonNetwork     ErrorReason = "network"
	ReasonBadResponse ErrorReason = "bad_response"
)

// ClientError 是带归类原因与脱敏中文消息的外部模型调用错误。
type ClientError struct {
	Reason  ErrorReason
	Status  int
	Message string
	Cause   error
}

func (e *ClientError) Error() string { return e.Message }
func (e *ClientError) Unwrap() error { return e.Cause }

// ReasonOf 从 err 提取归类错误原因；未知错误默认归为 network。
func ReasonOf(err error) ErrorReason {
	var ce *ClientError
	if errors.As(err, &ce) && ce.Reason != "" {
		return ce.Reason
	}
	return ReasonNetwork
}

// Endpoint 描述一个外部嵌入或重排服务的接入点。
type Endpoint struct {
	BaseURL string
	Model   string
	APIKey  string
}

// Client 封装嵌入与重排的 HTTP 调用。
type Client struct {
	HTTP          *http.Client
	EmbedTimeout  time.Duration
	RerankTimeout time.Duration
	EmbedBatch    int
}

// NewClient 创建默认客户端。
func NewClient() *Client {
	return &Client{
		HTTP:          &http.Client{},
		EmbedTimeout:  DefaultEmbedTimeout,
		RerankTimeout: DefaultRerankTimeout,
		EmbedBatch:    DefaultEmbedBatchSize,
	}
}

func (c *Client) httpClient() *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c *Client) embedTimeout() time.Duration {
	if c != nil && c.EmbedTimeout > 0 {
		return c.EmbedTimeout
	}
	return DefaultEmbedTimeout
}

func (c *Client) rerankTimeout() time.Duration {
	if c != nil && c.RerankTimeout > 0 {
		return c.RerankTimeout
	}
	return DefaultRerankTimeout
}

func (c *Client) embedBatch() int {
	if c != nil && c.EmbedBatch > 0 {
		return c.EmbedBatch
	}
	return DefaultEmbedBatchSize
}

// resolveEndpointURL 根据用户输入的 BaseURL 和动作名（embeddings / rerank）拼接最终请求地址。
// 兼容三种常见填法：
//   - https://host/v1              -> https://host/v1/embeddings
//   - https://host                 -> https://host/v1/embeddings
//   - https://host/v1/embeddings   -> 原样使用（已含完整端点后缀时不再重复追加）
//   - https://host/api/v2/rerank   -> 原样使用
func resolveEndpointURL(baseURL, action string) string {
	u := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	suffix := "/" + action
	if strings.HasSuffix(strings.ToLower(u), suffix) {
		return u
	}
	// 如果已经包含版本段（如 /v1、/v2、/openai/v1、/compatible-mode/v1），直接追加 /<action>；
	// 如果没有路径段（纯主机），补上 /v1/<action>。
	schemeIdx := strings.Index(u, "://")
	pathPart := ""
	if schemeIdx >= 0 {
		rest := u[schemeIdx+3:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			pathPart = rest[slash:]
		}
	}
	if pathPart == "" {
		return u + "/v1" + suffix
	}
	return u + suffix
}

type embedRequest struct {
	Model          string   `json:"model"`
	Input          []string `json:"input"`
	EncodingFormat string   `json:"encoding_format,omitempty"`
}

type embedResponse struct {
	Data []struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Embed 批量获取文本的嵌入向量，按输入顺序返回，并校验全部向量非空且维度一致。
func (c *Client) Embed(ctx context.Context, ep Endpoint, inputs []string) (vecs [][]float32, dim int, err error) {
	if len(inputs) == 0 {
		return nil, 0, nil
	}
	url := resolveEndpointURL(ep.BaseURL, "embeddings")
	batchSize := c.embedBatch()
	out := make([][]float32, 0, len(inputs))

	for start := 0; start < len(inputs); start += batchSize {
		end := min(start+batchSize, len(inputs))
		batch, bDim, err := c.embedOnce(ctx, url, ep, inputs[start:end])
		if err != nil {
			return nil, 0, err
		}
		if dim == 0 {
			dim = bDim
		} else if bDim != dim {
			return nil, 0, &ClientError{
				Reason:  ReasonBadResponse,
				Message: fmt.Sprintf("嵌入服务返回了不一致的向量维度（先 %d 后 %d）", dim, bDim),
			}
		}
		out = append(out, batch...)
	}
	return out, dim, nil
}

func (c *Client) embedOnce(ctx context.Context, url string, ep Endpoint, inputs []string) ([][]float32, int, error) {
	reqCtx, cancel := context.WithTimeout(ctx, c.embedTimeout())
	defer cancel()

	bodyBytes, err := json.Marshal(embedRequest{
		Model:          ep.Model,
		Input:          inputs,
		EncodingFormat: "float",
	})
	if err != nil {
		return nil, 0, err
	}
	respBody, err := c.doJSON(reqCtx, url, ep.APIKey, bodyBytes, "嵌入服务")
	if err != nil {
		return nil, 0, err
	}
	var parsed embedResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, 0, &ClientError{
			Reason:  ReasonBadResponse,
			Message: "嵌入服务返回了无法解析的 JSON 响应",
			Cause:   err,
		}
	}
	if len(parsed.Data) != len(inputs) {
		return nil, 0, &ClientError{
			Reason:  ReasonBadResponse,
			Message: fmt.Sprintf("嵌入服务返回的向量条数（%d）与输入条数（%d）不符", len(parsed.Data), len(inputs)),
		}
	}
	ordered := make([][]float32, len(inputs))
	seen := make([]bool, len(inputs))
	dim := 0
	for i, item := range parsed.Data {
		idx := item.Index
		// 某些简化实现不返回 index（全为 0），当全部 index 冲突时回退按数组顺序。
		if idx < 0 || idx >= len(inputs) || seen[idx] {
			idx = i
		}
		if len(item.Embedding) == 0 {
			return nil, 0, &ClientError{
				Reason:  ReasonBadResponse,
				Message: "嵌入服务返回了空向量",
			}
		}
		if dim == 0 {
			dim = len(item.Embedding)
		} else if len(item.Embedding) != dim {
			return nil, 0, &ClientError{
				Reason:  ReasonBadResponse,
				Message: fmt.Sprintf("嵌入服务返回了不一致的向量维度（%d 与 %d）", dim, len(item.Embedding)),
			}
		}
		ordered[idx] = item.Embedding
		seen[idx] = true
	}
	return ordered, dim, nil
}

// RerankScore 是重排服务返回的单条相关性结果。
type RerankScore struct {
	Index int
	Score float64
}

type rerankRequest struct {
	Model     string   `json:"model"`
	Query     string   `json:"query"`
	Documents []string `json:"documents"`
	TopN      int      `json:"top_n,omitempty"`
}

type rerankResponse struct {
	Results []struct {
		Index          int      `json:"index"`
		RelevanceScore *float64 `json:"relevance_score"`
		Score          *float64 `json:"score"`
	} `json:"results"`
	Data []struct {
		Index          int      `json:"index"`
		RelevanceScore *float64 `json:"relevance_score"`
		Score          *float64 `json:"score"`
	} `json:"data"`
}

// Rerank 调用重排服务对候选文本与查询词打分，返回按相关度降序排列的下标与分数。
// 兼容 Cohere / Jina / SiliconFlow / vLLM / BGE-Reranker 的 results[].relevance_score 以及部分实现的 data[].score。
func (c *Client) Rerank(ctx context.Context, ep Endpoint, query string, documents []string, topN int) ([]RerankScore, error) {
	if len(documents) == 0 {
		return nil, nil
	}
	reqCtx, cancel := context.WithTimeout(ctx, c.rerankTimeout())
	defer cancel()

	if topN <= 0 || topN > len(documents) {
		topN = len(documents)
	}
	url := resolveEndpointURL(ep.BaseURL, "rerank")
	bodyBytes, err := json.Marshal(rerankRequest{
		Model:     ep.Model,
		Query:     query,
		Documents: documents,
		TopN:      topN,
	})
	if err != nil {
		return nil, err
	}
	respBody, err := c.doJSON(reqCtx, url, ep.APIKey, bodyBytes, "重排服务")
	if err != nil {
		return nil, err
	}
	var parsed rerankResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, &ClientError{
			Reason:  ReasonBadResponse,
			Message: "重排服务返回了无法解析的 JSON 响应",
			Cause:   err,
		}
	}
	raw := parsed.Results
	if len(raw) == 0 && len(parsed.Data) > 0 {
		raw = parsed.Data
	}
	if len(raw) == 0 {
		return nil, &ClientError{
			Reason:  ReasonBadResponse,
			Message: "重排服务返回的 results 为空",
		}
	}
	out := make([]RerankScore, 0, len(raw))
	seen := make(map[int]bool, len(raw))
	for _, item := range raw {
		if item.Index < 0 || item.Index >= len(documents) || seen[item.Index] {
			continue
		}
		var score float64
		switch {
		case item.RelevanceScore != nil:
			score = *item.RelevanceScore
		case item.Score != nil:
			score = *item.Score
		default:
			return nil, &ClientError{
				Reason:  ReasonBadResponse,
				Message: "重排服务响应缺少 relevance_score 字段",
			}
		}
		seen[item.Index] = true
		out = append(out, RerankScore{Index: item.Index, Score: score})
	}
	if len(out) == 0 {
		return nil, &ClientError{
			Reason:  ReasonBadResponse,
			Message: "重排服务未返回任何有效的文档索引",
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Index < out[j].Index
	})
	if len(out) > topN {
		out = out[:topN]
	}
	return out, nil
}

// TestEmbed 发送一条极短请求验证嵌入服务可用性，返回维度与耗时毫秒数（FR-244）。
func (c *Client) TestEmbed(ctx context.Context, ep Endpoint) (dim int, latencyMs int64, err error) {
	start := time.Now()
	_, dim, err = c.Embed(ctx, ep, []string{"ping"})
	latencyMs = time.Since(start).Milliseconds()
	return dim, latencyMs, err
}

// TestRerank 发送两条极短候选验证重排服务可用性，返回耗时毫秒数（contracts/dashboard-api.md 6.1 节）。
func (c *Client) TestRerank(ctx context.Context, ep Endpoint) (latencyMs int64, err error) {
	start := time.Now()
	_, err = c.Rerank(ctx, ep, "ping", []string{"ping pong", "unrelated"}, 2)
	latencyMs = time.Since(start).Milliseconds()
	return latencyMs, err
}

func (c *Client) doJSON(ctx context.Context, url, apiKey string, payload []byte, serviceLabel string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return nil, &ClientError{
			Reason:  ReasonNetwork,
			Message: fmt.Sprintf("构造%s请求失败", serviceLabel),
			Cause:   err,
		}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if strings.TrimSpace(apiKey) != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		msg := fmt.Sprintf("无法连接%s", serviceLabel)
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			msg = fmt.Sprintf("连接%s超时", serviceLabel)
		}
		return nil, &ClientError{Reason: ReasonNetwork, Message: sanitizeSecret(msg+"："+err.Error(), apiKey), Cause: err}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
	if err != nil {
		return nil, &ClientError{Reason: ReasonNetwork, Message: fmt.Sprintf("读取%s响应失败", serviceLabel), Cause: err}
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return body, nil
	}
	hint := extractErrorHint(body, apiKey)
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		msg := fmt.Sprintf("%s鉴权失败（HTTP %d）：请检查 API Key", serviceLabel, resp.StatusCode)
		if hint != "" {
			msg += "（" + hint + "）"
		}
		return nil, &ClientError{Reason: ReasonAuth, Status: resp.StatusCode, Message: msg}
	case http.StatusNotFound:
		msg := fmt.Sprintf("%s接口或模型不存在（HTTP 404）：请检查服务地址与模型名", serviceLabel)
		if hint != "" {
			msg += "（" + hint + "）"
		}
		return nil, &ClientError{Reason: ReasonNotFound, Status: resp.StatusCode, Message: msg}
	default:
		reason := ReasonBadResponse
		if resp.StatusCode == http.StatusBadRequest && strings.Contains(strings.ToLower(hint), "model") {
			reason = ReasonNotFound
		}
		msg := fmt.Sprintf("%s返回错误（HTTP %d）", serviceLabel, resp.StatusCode)
		if hint != "" {
			msg += "：" + hint
		}
		return nil, &ClientError{Reason: reason, Status: resp.StatusCode, Message: msg}
	}
}

func extractErrorHint(body []byte, apiKey string) string {
	var parsed struct {
		Error any    `json:"error"`
		Msg   string `json:"message"`
		Det   string `json:"detail"`
	}
	hint := ""
	if err := json.Unmarshal(body, &parsed); err == nil {
		switch e := parsed.Error.(type) {
		case string:
			hint = e
		case map[string]any:
			if m, ok := e["message"].(string); ok {
				hint = m
			}
		}
		if hint == "" {
			hint = parsed.Msg
		}
		if hint == "" {
			hint = parsed.Det
		}
	}
	if hint == "" {
		hint = strings.TrimSpace(string(body))
	}
	hint = sanitizeSecret(hint, apiKey)
	hint = strings.ReplaceAll(strings.ReplaceAll(hint, "\r", " "), "\n", " ")
	r := []rune(strings.TrimSpace(hint))
	if len(r) > 160 {
		r = r[:160]
	}
	return string(r)
}

// sanitizeSecret 确保即便上游把调用方的 API Key 回显在错误体里，也绝不会泄露到日志或前端消息中。
func sanitizeSecret(s, apiKey string) string {
	if apiKey == "" {
		return s
	}
	return strings.ReplaceAll(s, apiKey, "[REDACTED]")
}
