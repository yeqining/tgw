package fakeupstream

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

const (
	// defaultModel 是请求没有带 model 时响应里回填的模型名。
	defaultModel = "fake-model"
	// maxRequestBytes 是读取推理请求体的上限，超出部分忽略。
	maxRequestBytes = 8 << 20
	// midFailContentFrames 是 mid_fail 模式在断开连接前发出的内容数据段数。
	midFailContentFrames = 2
)

// errorKind 是错误响应的类别，各协议按自己的格式渲染。
type errorKind int

const (
	errInternal     errorKind = iota // 服务端故障
	errUnauthorized                  // 凭据无效
	errRateLimited                   // 瞬时限流
)

// protocol 是一种上游协议的响应实现。
type protocol interface {
	// path 是推理端点的路径。
	path() string
	// respond 按请求是否流式写出正常响应。abortAfterContent 大于 0 且请求是流式时，
	// 发出这么多段内容数据后直接断开连接。
	respond(w http.ResponseWriter, body []byte, req inferenceRequest, abortAfterContent int)
	// writeError 按该协议的格式写出错误响应。
	writeError(w http.ResponseWriter, status int, kind errorKind)
}

// inferenceRequest 是从推理请求体里宽松解析出的几个字段。
type inferenceRequest struct {
	Model  string `json:"model"`
	Stream bool   `json:"stream"`
	// StreamOptions 是 OpenAI 的流式选项，Anthropic 请求里没有也不会报错。
	StreamOptions *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
}

// parseInferenceRequest 解析推理请求体。空请求体或不是 JSON 对象时当作非流式请求。
func parseInferenceRequest(body []byte) inferenceRequest {
	var req inferenceRequest
	if len(body) == 0 {
		return req
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return inferenceRequest{}
	}
	return req
}

// includeUsage 报告请求是否要求在流式响应末尾追加用量数据段。
func (req inferenceRequest) includeUsage() bool {
	return req.StreamOptions != nil && req.StreamOptions.IncludeUsage
}

// modelOr 返回请求里的模型名，没有时取 def。
func (req inferenceRequest) modelOr(def string) string {
	if req.Model == "" {
		return def
	}
	return req.Model
}

// frame 是一段 SSE 数据：Anthropic 的事件带 event 行，OpenAI 的只有 data 行。
type frame struct {
	event string
	data  string
	// content 标记这是内容数据段（mid_fail 按它计数）。
	content bool
}

// writeFrames 先发出响应头，再逐段写出并刷出每个数据段，让调用方实时收到。
// abortAfterContent 大于 0 时，写出这么多段内容数据后以 panic(http.ErrAbortHandler)
// 直接断开连接：不发结束事件，也不发 chunked 结束块，调用方读到 unexpected EOF。
func writeFrames(w http.ResponseWriter, frames []frame, abortAfterContent int) error {
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	if err := rc.Flush(); err != nil {
		return err
	}
	content := 0
	for _, f := range frames {
		if f.event != "" {
			if _, err := fmt.Fprintf(w, "event: %s\n", f.event); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", f.data); err != nil {
			return err
		}
		if err := rc.Flush(); err != nil {
			return err
		}
		if f.content {
			content++
			if abortAfterContent > 0 && content >= abortAfterContent {
				panic(http.ErrAbortHandler)
			}
		}
	}
	return nil
}

// writeJSON 写出一个 JSON 响应。
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// mustJSON 把响应对象序列化成一行 JSON；这里的类型都是普通结构体，失败只可能是程序错误。
func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Errorf("fakeupstream: 序列化响应失败：%w", err))
	}
	return string(b)
}

// randomID 生成带前缀的随机标识，如 chatcmpl- 后接 24 位十六进制。
func randomID(prefix string, bytes int) string {
	b := make([]byte, bytes)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// splitChunks 把文本按空白切成若干段，每段带上它前面的空白，拼起来等于原文。
func splitChunks(text string) []string {
	var chunks []string
	for i := 0; i < len(text); {
		j := i
		for j < len(text) && isASCIISpace(text[j]) {
			j++
		}
		k := j
		for k < len(text) && !isASCIISpace(text[k]) {
			k++
		}
		if k > j {
			chunks = append(chunks, text[i:k])
		}
		i = k
	}
	return chunks
}

func isASCIISpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

// tokenUsage 是一次响应的用量估计：按请求体与响应文本的长度粗略折算，只保证为正且自洽。
type tokenUsage struct {
	prompt     int
	completion int
}

func estimateTokens(requestBody []byte, responseText string) tokenUsage {
	prompt := len(requestBody) / 4
	if prompt < 1 {
		prompt = 1
	}
	completion := len(responseText) / 4
	if completion < 1 {
		completion = 1
	}
	return tokenUsage{prompt: prompt, completion: completion}
}

// greeting 是响应文本，带上游名以便区分实际服务的是哪个假上游。
func greeting(name string) string {
	return "hello from " + name
}

// nowUnix 是响应里 created 字段的取值。
func nowUnix() int64 {
	return time.Now().Unix()
}
