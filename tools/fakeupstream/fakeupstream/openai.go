package fakeupstream

import (
	"net/http"
)

// openaiProtocol 模仿 OpenAI Chat Completions。
type openaiProtocol struct {
	name string
}

// openaiChunk 同时用于非流式的 chat.completion 与流式的 chat.completion.chunk：
// 前者填 Message，后者填 Delta；用量数据段的 Choices 是空数组。
type openaiChunk struct {
	ID      string         `json:"id"`
	Object  string         `json:"object"`
	Created int64          `json:"created"`
	Model   string         `json:"model"`
	Choices []openaiChoice `json:"choices"`
	Usage   *openaiUsage   `json:"usage,omitempty"`
}

type openaiChoice struct {
	Index   int            `json:"index"`
	Delta   *openaiDelta   `json:"delta,omitempty"`
	Message *openaiMessage `json:"message,omitempty"`
	// Logprobs 与 FinishReason 在官方格式里可为 null，所以不用 omitempty。
	Logprobs     any     `json:"logprobs"`
	FinishReason *string `json:"finish_reason"`
}

type openaiDelta struct {
	Role    string `json:"role,omitempty"`
	Content string `json:"content,omitempty"`
}

type openaiMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type openaiUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// openaiErrorEnvelope 是 OpenAI 风格的错误体。
type openaiErrorEnvelope struct {
	Error openaiError `json:"error"`
}

type openaiError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Param   any    `json:"param"`
	Code    any    `json:"code"`
}

func (p openaiProtocol) path() string {
	return "/v1/chat/completions"
}

func (p openaiProtocol) respond(w http.ResponseWriter, body []byte, req inferenceRequest, abortAfterContent int) {
	text := greeting(p.name)
	usage := estimateTokens(body, text)
	base := openaiChunk{
		ID:      randomID("chatcmpl-", 12),
		Created: nowUnix(),
		Model:   req.modelOr(defaultModel),
	}

	stop := "stop"
	if !req.Stream {
		base.Object = "chat.completion"
		base.Choices = []openaiChoice{{
			Index:        0,
			Message:      &openaiMessage{Role: "assistant", Content: text},
			FinishReason: &stop,
		}}
		base.Usage = usage.openAI()
		writeJSON(w, http.StatusOK, base)
		return
	}

	// 流式：若干 delta 数据段，最后一个带 finish_reason: "stop"；
	// 请求带 stream_options.include_usage 时追加一个只含 usage 的数据段；最后是 [DONE]。
	base.Object = "chat.completion.chunk"
	frames := make([]frame, 0, 6)
	for i, chunk := range splitChunks(text) {
		delta := openaiDelta{Content: chunk}
		if i == 0 {
			delta.Role = "assistant"
		}
		c := base
		c.Choices = []openaiChoice{{Index: 0, Delta: &delta}}
		frames = append(frames, frame{content: true, data: mustJSON(c)})
	}
	final := base
	final.Choices = []openaiChoice{{Index: 0, Delta: &openaiDelta{}, FinishReason: &stop}}
	frames = append(frames, frame{data: mustJSON(final)})
	if req.includeUsage() {
		withUsage := base
		withUsage.Choices = []openaiChoice{}
		withUsage.Usage = usage.openAI()
		frames = append(frames, frame{data: mustJSON(withUsage)})
	}
	frames = append(frames, frame{data: "[DONE]"})
	_ = writeFrames(w, frames, abortAfterContent)
}

func (u tokenUsage) openAI() *openaiUsage {
	return &openaiUsage{
		PromptTokens:     u.prompt,
		CompletionTokens: u.completion,
		TotalTokens:      u.prompt + u.completion,
	}
}

func (openaiProtocol) writeError(w http.ResponseWriter, status int, kind errorKind) {
	var e openaiError
	switch kind {
	case errUnauthorized:
		e = openaiError{
			Message: "Incorrect API key provided: sk-fake. You can find your API key at https://platform.openai.com/account/api-keys.",
			Type:    "invalid_request_error",
			Code:    "invalid_api_key",
		}
	case errRateLimited:
		e = openaiError{
			Message: "Rate limit reached for requests. Please try again later.",
			Type:    "rate_limit_error",
			Code:    "rate_limit_exceeded",
		}
	default:
		e = openaiError{
			Message: "The server had an error while processing your request. Sorry about that!",
			Type:    "server_error",
		}
	}
	writeJSON(w, status, openaiErrorEnvelope{Error: e})
}
