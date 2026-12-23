package convert

import (
	"bytes"
	"encoding/json"
	"strings"
)

// restoreReasoningContent 把 Anthropic 请求里 assistant 消息的 thinking 文本回填成 OpenAI 请求的
// reasoning_content（规格 FR-011 的补充，2026-12-23）。
//
// 为什么需要：转换库（CLIProxyAPI v8.1.15）的默认路径在「Anthropic 入站 → OpenAI 上游」方向会丢掉
// assistant 消息里的 thinking 块（只有带它认可的签名才保留，而我们转出去的响应本来就没有签名）。
// OpenAI 兼容的思考模型（如智谱 GLM 的思考模式）在下一轮请求里收不到上一条 assistant 消息的
// reasoning_content 时会返回 400「The reasoning_content in the thinking mode must be passed back to the API」。
// 库自身另有兼容路径（ConvertClaudeRequestToOpenAIWithCompat），但只注册给了内部调用，SDK 入口用的是默认路径；
// 这里按库兼容路径的语义在输出上补齐：
//   - 上一条 assistant 消息有 thinking 文本时，作为 reasoning_content 带回；
//   - 有 tool_calls 但拿不到 thinking 文本的 assistant 消息，在思考模式下补一个占位（一个空格）。
//
// inbound 是调用方的 Anthropic 请求，converted 是转换库的输出。无法解析或不涉及时原样返回。
func restoreReasoningContent(inbound, converted []byte) []byte {
	turns := claudeAssistantTurns(inbound)
	if len(turns) == 0 {
		return converted
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(converted, &root); err != nil {
		return converted
	}
	active := reasoningActive(root)
	var msgs []json.RawMessage
	if err := json.Unmarshal(root["messages"], &msgs); err != nil {
		return converted
	}
	changed := false
	for i, raw := range msgs {
		var msg map[string]json.RawMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		if string(msg["role"]) != `"assistant"` {
			continue
		}
		if _, exists := msg["reasoning_content"]; exists {
			continue
		}
		ids := toolCallIDs(msg["tool_calls"])
		turn := takeTurn(turns, ids)
		switch {
		case turn != nil && turn.thinking != "":
			msg["reasoning_content"], _ = json.Marshal(turn.thinking)
		case len(ids) > 0 && active:
			msg["reasoning_content"] = json.RawMessage(`" "`)
		default:
			continue
		}
		if out, err := json.Marshal(msg); err == nil {
			msgs[i] = out
			changed = true
		}
	}
	if !changed {
		return converted
	}
	root["messages"], _ = json.Marshal(msgs)
	out, err := json.Marshal(root)
	if err != nil {
		return converted
	}
	return out
}

// claudeAssistantTurn 是从入站 Anthropic 请求的一条 assistant 消息里取出的回传素材。
type claudeAssistantTurn struct {
	thinking string
	toolIDs  map[string]bool
	used     bool
}

// claudeAssistantTurns 按顺序收集入站请求里 assistant 消息的 thinking 文本与 tool_use 标识。
func claudeAssistantTurns(body []byte) []*claudeAssistantTurn {
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil
	}
	var turns []*claudeAssistantTurn
	for _, m := range req.Messages {
		if m.Role != "assistant" {
			continue
		}
		var parts []struct {
			Type     string `json:"type"`
			Thinking string `json:"thinking"`
			ID       string `json:"id"`
		}
		if err := json.Unmarshal(m.Content, &parts); err != nil {
			// content 是字符串或其它形态：没有 thinking 块可回传。
			continue
		}
		t := &claudeAssistantTurn{toolIDs: map[string]bool{}}
		var texts []string
		for _, p := range parts {
			switch p.Type {
			case "thinking":
				if strings.TrimSpace(p.Thinking) != "" {
					texts = append(texts, p.Thinking)
				}
			case "tool_use":
				if p.ID != "" {
					t.toolIDs[p.ID] = true
				}
			}
		}
		t.thinking = strings.Join(texts, "\n\n")
		turns = append(turns, t)
	}
	return turns
}

// takeTurn 按 tool_call 标识找对应的入站 assistant 消息；找不到时退回到顺序上第一条未用的。
func takeTurn(turns []*claudeAssistantTurn, ids []string) *claudeAssistantTurn {
	for _, t := range turns {
		if t.used {
			continue
		}
		for _, id := range ids {
			if t.toolIDs[id] {
				t.used = true
				return t
			}
		}
	}
	if len(ids) == 0 {
		// 没有 tool_calls 的 assistant 消息：只带上有 thinking 文本的，不补占位。
		for _, t := range turns {
			if !t.used && t.thinking != "" {
				t.used = true
				return t
			}
		}
		return nil
	}
	for _, t := range turns {
		if !t.used {
			t.used = true
			return t
		}
	}
	return nil
}

// toolCallIDs 取转换后 assistant 消息里 tool_calls 的 id。
func toolCallIDs(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var calls []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &calls); err != nil {
		return nil
	}
	var ids []string
	for _, c := range calls {
		if c.ID != "" {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

// reasoningActive 报告转换后的请求是否处于思考模式：转换库会把 Anthropic 的 thinking 配置
// 映射成 reasoning_effort，值不为 none 即视为开启（与库的 isClaudeRequestReasoningActive 一致）。
func reasoningActive(root map[string]json.RawMessage) bool {
	var effort string
	if raw, ok := root["reasoning_effort"]; ok {
		_ = json.Unmarshal(raw, &effort)
	}
	e := strings.ToLower(strings.TrimSpace(effort))
	return e != "" && e != "none" && e != "0" && e != "false"
}

// FillReasoningContent 给 OpenAI Chat Completions 请求体里带 tool_calls、但缺少非空 reasoning_content 的
// assistant 消息补一个空白占位（规格 FR-010 的补充，2026-12-23）。同协议直通时调用方没有回传思考内容，
// 思考模式的 OpenAI 兼容上游（如 deepseek-v4.1）会以 400 拒绝；补占位与转换库 compat 的行为一致。
// 已经带非空 reasoning_content 的消息原样保留，不带 tool_calls 的消息不动。返回是否有改动。
func FillReasoningContent(body []byte) ([]byte, bool) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(body, &root); err != nil {
		return body, false
	}
	var msgs []json.RawMessage
	if err := json.Unmarshal(root["messages"], &msgs); err != nil || len(msgs) == 0 {
		return body, false
	}
	changed := false
	for i, raw := range msgs {
		var msg map[string]json.RawMessage
		if err := json.Unmarshal(raw, &msg); err != nil || string(msg["role"]) != `"assistant"` {
			continue
		}
		if len(toolCallIDs(msg["tool_calls"])) == 0 {
			continue
		}
		if rc, ok := msg["reasoning_content"]; ok {
			var text string
			if json.Unmarshal(rc, &text) == nil && strings.TrimSpace(text) != "" {
				continue
			}
		}
		msg["reasoning_content"] = json.RawMessage(`" "`)
		if out, err := json.Marshal(msg); err == nil {
			msgs[i] = out
			changed = true
		}
	}
	if !changed {
		return body, false
	}
	root["messages"], _ = json.Marshal(msgs)
	out, err := json.Marshal(root)
	if err != nil {
		return body, false
	}
	return out, true
}

// IsReasoningPassbackError 报告上游返回的 400 响应体是不是「思考模式下必须回传 reasoning_content」。
func IsReasoningPassbackError(body []byte) bool {
	lower := bytes.ToLower(body)
	return bytes.Contains(lower, []byte("reasoning_content")) &&
		bytes.Contains(lower, []byte("thinking mode")) &&
		bytes.Contains(lower, []byte("passed back"))
}
