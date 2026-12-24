package protocol

import (
	"encoding/json"
	"strings"

	"tgw/internal/model"
	"tgw/internal/signals"
)

// Usage 是从上游响应里提取的用量。
type Usage struct {
	model.CacheUsage
	ordinary int64
	Input    *int64
	Output   *int64
}

func (u *Usage) set(in, out int64) {
	if u.Input == nil || in > *u.Input {
		v := in
		u.Input = &v
	}
	if u.Output == nil || out > *u.Output {
		v := out
		u.Output = &v
	}
}

// EventClass 是对流式事件的粗分类。
type EventClass int

const (
	// EventOther 是心跳、流开始、只有用量等不属于内容的事件。
	EventOther EventClass = iota
	// EventContent 是携带模型输出内容的事件：从它开始，响应就算「已经向调用方输出」。
	EventContent
	// EventError 是上游在流里报告的错误。
	EventError
)

// Watch 一边透传流式事件、一边做旁路观察：识别内容事件与错误事件，提取用量，
// 并在调用方没有要求用量时去掉因注入 include_usage 而多出的只含用量的数据段（规格 FR-010、research.md D-7）。
type Watch struct {
	proto     model.Protocol
	injected  bool // 是否向上游注入过 stream_options.include_usage
	Usage     Usage
	SawDone   bool
	SawFinish bool
}

// NewWatch 创建观察器。injected 为真表示 TGW 在发往上游的请求里补了 include_usage。
func NewWatch(proto model.Protocol, injected bool) *Watch {
	return &Watch{proto: proto, injected: injected}
}

// Observe 分析一条事件。drop 为真表示这条事件不应转发给调用方。
func (w *Watch) Observe(ev Event) (class EventClass, drop bool, errRes *signals.Result) {
	data := ev.Data
	if w.proto == model.ProtocolAnthropic {
		return w.observeAnthropic(ev, data)
	}
	return w.observeOpenAI(data)
}

func (w *Watch) observeAnthropic(ev Event, data []byte) (EventClass, bool, *signals.Result) {
	if len(data) == 0 || data[0] != '{' {
		return EventOther, false, nil
	}
	var env struct {
		Type  string `json:"type"`
		Error *struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
		Message *struct {
			Usage *wireUsage `json:"usage"`
		} `json:"message"`
		Usage *wireUsage `json:"usage"`
	}
	if json.Unmarshal(data, &env) != nil {
		return EventOther, false, nil
	}
	typ := env.Type
	if typ == "" {
		typ = ev.Type
	}
	if typ == "error" || env.Error != nil {
		hint := ""
		et := ""
		if env.Error != nil {
			hint, et = env.Error.Message, env.Error.Type
		}
		return EventError, false, &signals.Result{Kind: signals.ErrorKind(et, ""), Hint: clip(hint)}
	}
	switch typ {
	case "message_start":
		if env.Message != nil && env.Message.Usage != nil {
			w.Usage.merge(env.Message.Usage, model.ProtocolAnthropic)
		}
	case "message_delta":
		// 输入用量在 message_start 与 message_delta 里都可能出现，而且两处不一定哪处准确：
		// Anthropic 官方在 message_start 给出；有些兼容上游（2026-12-13 在内网的 glm-5.4 上实测）
		// message_start 里是占位的 0，真实的输入用量到 message_delta 才给。
		// 所以这里也取 input，set 取两者中更大的那个，不丢已取到的值。
		if env.Usage != nil {
			w.Usage.merge(env.Usage, model.ProtocolAnthropic)
		}
		w.SawFinish = true
	case "content_block_start", "content_block_delta", "content_block_stop":
		return EventContent, false, nil
	case "message_stop":
		w.SawDone = true
	}
	return EventOther, false, nil
}

func (w *Watch) observeOpenAI(data []byte) (EventClass, bool, *signals.Result) {
	text := string(data)
	if strings.TrimSpace(text) == "[DONE]" {
		w.SawDone = true
		return EventOther, false, nil
	}
	if len(data) == 0 || data[0] != '{' {
		return EventOther, false, nil
	}
	var env struct {
		Error *struct {
			Type    string `json:"type"`
			Code    any    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Choices []json.RawMessage `json:"choices"`
		Usage   *wireUsage        `json:"usage"`
	}
	if json.Unmarshal(data, &env) != nil {
		return EventOther, false, nil
	}
	if env.Error != nil {
		return EventError, false, &signals.Result{Kind: signals.ErrorKind(env.Error.Type, codeString(env.Error.Code)), Hint: clip(env.Error.Message)}
	}
	if env.Usage != nil {
		w.Usage.merge(env.Usage, model.ProtocolOpenAI)
		// 注入 include_usage 后多出的那个数据段只有用量、choices 为空；调用方没要求用量时去掉它。
		if w.injected && len(env.Choices) == 0 {
			return EventOther, true, nil
		}
	}
	if len(env.Choices) > 0 {
		if openAIFinished(env.Choices) {
			w.SawFinish = true
		}
		return EventContent, false, nil
	}
	return EventOther, false, nil
}

// openAIFinished 报告 OpenAI 的一个流式数据段里是否有 choice 带非空的 finish_reason。
//
// 结束只认 finish_reason，「数据段里有 choices」不是结束标志：流在第一段内容之后断开时，最后一个数据段
// 也带 choices（finish_reason 为 null），把它当结束会让不完整的流被判成完整的（contracts/gateway-responses.md 4.4）。
// finish_reason 在数据段还没结束时是 null，有的上游直接省略这个字段，所以用指针区分「没有」与「空串」；
// 只要有任意一个 choice 结束就算结束（n > 1 的流有多个 choice）。choice 不是对象时忽略它，不影响其他字段。
func openAIFinished(choices []json.RawMessage) bool {
	for _, raw := range choices {
		var c struct {
			FinishReason *string `json:"finish_reason"`
		}
		if json.Unmarshal(raw, &c) == nil && c.FinishReason != nil && *c.FinishReason != "" {
			return true
		}
	}
	return false
}

func codeString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return ""
	}
	return ""
}

func clip(s string) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > 200 {
		r = r[:200]
	}
	return string(r)
}

// ExtractUsage 从非流式响应体里提取用量。
func ExtractUsage(proto model.Protocol, body []byte) Usage {
	var u Usage
	var env struct {
		Usage *wireUsage `json:"usage"`
	}
	if json.Unmarshal(body, &env) != nil || env.Usage == nil {
		return u
	}
	u.merge(env.Usage, proto)
	return u
}

// 每个流事件可能只给出部分累计值。读写分开合并，不能逐帧相加。
type wireUsage struct {
	PromptTokens     int64        `json:"prompt_tokens"`
	CompletionTokens int64        `json:"completion_tokens"`
	InputTokens      int64        `json:"input_tokens"`
	OutputTokens     int64        `json:"output_tokens"`
	Creation         *int64       `json:"cache_creation_input_tokens"`
	Read             *int64       `json:"cache_read_input_tokens"`
	Hit              *int64       `json:"prompt_cache_hit_tokens"`
	Miss             *int64       `json:"prompt_cache_miss_tokens"`
	PromptDetails    tokenDetails `json:"prompt_tokens_details"`
	InputDetails     tokenDetails `json:"input_tokens_details"`
}

type tokenDetails struct {
	Cached *int64 `json:"cached_tokens"`
}

func mergeTokens(dst **int64, n *int64) {
	if n != nil && *n >= 0 && (*dst == nil || *n > **dst) {
		*dst = n
	}
}

func value(n *int64) int64 {
	if n == nil {
		return 0
	}
	return *n
}

func (u *Usage) merge(w *wireUsage, p model.Protocol) {
	mergeTokens(&u.CacheWriteTokens, w.Creation)
	if p == model.ProtocolAnthropic {
		mergeTokens(&u.CacheReadTokens, w.Read)
		u.ordinary = max(u.ordinary, w.InputTokens)
		u.set(u.ordinary+value(u.CacheReadTokens)+value(u.CacheWriteTokens), w.OutputTokens)
		return
	}
	read := w.PromptDetails.Cached
	if read == nil {
		read = w.Hit
	}
	if read == nil {
		read = w.InputDetails.Cached
	}
	if read == nil {
		read = w.Read
	}
	mergeTokens(&u.CacheReadTokens, read)
	in, out := w.PromptTokens, w.CompletionTokens
	if p == model.ProtocolResponses {
		in, out = w.InputTokens, w.OutputTokens
	}
	if in == 0 && w.Hit != nil && w.Miss != nil {
		in = *w.Hit + *w.Miss
	}
	u.set(in, out)
}
