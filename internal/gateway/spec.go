package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"tgw/internal/model"
)

// specResponse 只收集非流式正文，不把上游响应头和错误正文带回看板。
type specResponse struct {
	discardWriter
	body bytes.Buffer
}

func (s *specResponse) Write(p []byte) (int, error) { return s.body.Write(p) }

// DraftSpec 只供已校验会话的看板调用。沿用普通推理的选路、上游计量和调用记录，
// 不创建或借用对外 Key，也不转发看板的请求头。
func (h *Handler) DraftSpec(ctx context.Context, groupID int64, input string) (string, int) {
	snap := h.Snap.Load()
	group := snap.Groups[groupID]
	if group == nil {
		return "", http.StatusUnprocessableEntity
	}
	const instruction = "你是需求分析师。根据用户提供的需求、约束和验收条件编写一份中文 Spec Kit 功能规格。若提供草稿，在其基础上按反馈修订，保留未要求改变的约定。只返回完整的 Markdown 正文，不加外层代码围栏。包含标题、目标、范围与非目标、用户场景、编号功能需求、异常边界和可验证的验收标准。把缺失信息标为待确认，不虚构项目事实，不执行任务或输出实现代码。"
	body, _ := json.Marshal(map[string]any{
		"model": group.ModelName, "max_tokens": 4096, "stream": false,
		"messages": []map[string]string{
			{"role": "system", "content": instruction},
			{"role": "user", "content": input},
		},
	})
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://tgw.invalid/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", http.StatusInternalServerError
	}
	r.Header.Set("Content-Type", "application/json")
	call := &model.Call{RequestID: model.NewRequestID(), StartedAt: h.now(), KeyName: "看板 · SPEC 辅助编写",
		TokenGroupID: &group.ID, ModelName: group.ModelName, InboundProtocol: model.ProtocolOpenAI}
	if _, err := h.admit(call, nil); err != nil {
		return "", http.StatusInternalServerError
	}
	var out specResponse
	h.run(&out, r, snap, group, call, model.ProtocolOpenAI, meta{Model: group.ModelName}, body)
	if call.Outcome == model.OutcomeUnavailable {
		return "", http.StatusServiceUnavailable
	}
	var result struct {
		Choices []struct {
			Message      struct{ Content string }
			FinishReason string `json:"finish_reason"`
		}
	}
	if call.Outcome != model.OutcomeSuccess || json.Unmarshal(out.body.Bytes(), &result) != nil || len(result.Choices) == 0 {
		return "", http.StatusBadGateway
	}
	choice := result.Choices[0]
	content := strings.TrimSpace(choice.Message.Content)
	if content == "" || choice.FinishReason == "length" || choice.FinishReason == "content_filter" {
		return "", http.StatusBadGateway
	}
	return content, http.StatusOK
}
