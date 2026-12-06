package fakeupstream

import (
	"net/http"
)

// anthropicProtocol 模仿 Anthropic Messages。
type anthropicProtocol struct {
	name string
}

// anthropicMessage 是非流式响应的 message 对象，也是流式 message_start 事件里的 message。
type anthropicMessage struct {
	ID           string           `json:"id"`
	Type         string           `json:"type"`
	Role         string           `json:"role"`
	Model        string           `json:"model"`
	Content      []anthropicBlock `json:"content"`
	StopReason   *string          `json:"stop_reason"`
	StopSequence *string          `json:"stop_sequence"`
	Usage        anthropicUsage   `json:"usage"`
}

type anthropicBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// anthropicUsage 的四个字段在官方流式响应里都会出现。
type anthropicUsage struct {
	InputTokens              int `json:"input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	OutputTokens             int `json:"output_tokens"`
}

// anthropicEvent 是流式事件的 data，也是错误响应体（Type 为 "error"）。
// 哪些字段出现取决于 Type，与官方格式一致。
type anthropicEvent struct {
	Type         string            `json:"type"`
	Message      *anthropicMessage `json:"message,omitempty"`
	Index        *int              `json:"index,omitempty"`
	ContentBlock *anthropicBlock   `json:"content_block,omitempty"`
	Delta        any               `json:"delta,omitempty"`
	Usage        *anthropicUsage   `json:"usage,omitempty"`
	Error        *anthropicError   `json:"error,omitempty"`
	RequestID    string            `json:"request_id,omitempty"`
}

// anthropicTextDelta 是 content_block_delta 的 delta。
type anthropicTextDelta struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// anthropicStopDelta 是 message_delta 的 delta；官方格式里 stop_sequence 为 null。
type anthropicStopDelta struct {
	StopReason   string  `json:"stop_reason"`
	StopSequence *string `json:"stop_sequence"`
}

type anthropicError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

func (p anthropicProtocol) path() string {
	return "/v1/messages"
}

func (p anthropicProtocol) respond(w http.ResponseWriter, body []byte, req inferenceRequest, abortAfterContent int) {
	text := greeting(p.name)
	usage := estimateTokens(body, text)
	endTurn := "end_turn"
	msg := anthropicMessage{
		ID:      randomID("msg_", 12),
		Type:    "message",
		Role:    "assistant",
		Model:   req.modelOr(defaultModel),
		Content: []anthropicBlock{},
		Usage:   anthropicUsage{InputTokens: usage.prompt, OutputTokens: 1},
	}
	w.Header().Set("request-id", randomID("req_", 12))

	if !req.Stream {
		msg.Content = []anthropicBlock{{Type: "text", Text: text}}
		msg.StopReason = &endTurn
		msg.Usage.OutputTokens = usage.completion
		writeJSON(w, http.StatusOK, msg)
		return
	}

	// 流式：message_start、content_block_start、ping、若干 content_block_delta、
	// content_block_stop、message_delta、message_stop。用量在 message_start 与 message_delta 里。
	zero := 0
	frames := []frame{
		{event: "message_start", data: mustJSON(anthropicEvent{Type: "message_start", Message: &msg})},
		{event: "content_block_start", data: mustJSON(anthropicEvent{
			Type:         "content_block_start",
			Index:        &zero,
			ContentBlock: &anthropicBlock{Type: "text", Text: ""},
		})},
		{event: "ping", data: mustJSON(anthropicEvent{Type: "ping"})},
	}
	for _, chunk := range splitChunks(text) {
		frames = append(frames, frame{
			event:   "content_block_delta",
			content: true,
			data: mustJSON(anthropicEvent{
				Type:  "content_block_delta",
				Index: &zero,
				Delta: anthropicTextDelta{Type: "text_delta", Text: chunk},
			}),
		})
	}
	finalUsage := anthropicUsage{InputTokens: usage.prompt, OutputTokens: usage.completion}
	frames = append(frames,
		frame{event: "content_block_stop", data: mustJSON(anthropicEvent{Type: "content_block_stop", Index: &zero})},
		frame{event: "message_delta", data: mustJSON(anthropicEvent{
			Type:  "message_delta",
			Delta: anthropicStopDelta{StopReason: endTurn},
			Usage: &finalUsage,
		})},
		frame{event: "message_stop", data: mustJSON(anthropicEvent{Type: "message_stop"})},
	)
	_ = writeFrames(w, frames, abortAfterContent)
}

func (anthropicProtocol) writeError(w http.ResponseWriter, status int, kind errorKind) {
	var e anthropicError
	switch kind {
	case errUnauthorized:
		e = anthropicError{Type: "authentication_error", Message: "invalid x-api-key"}
	case errRateLimited:
		e = anthropicError{Type: "rate_limit_error", Message: "Number of requests has exceeded your rate limit"}
	default:
		e = anthropicError{Type: "api_error", Message: "Internal server error"}
	}
	writeJSON(w, status, anthropicEvent{Type: "error", Error: &e, RequestID: randomID("req_", 12)})
}
