package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	"tgw/internal/model"
	"tgw/internal/protocol"
)

// maxModelsBody 是模型列表响应的大小上限：正常的响应只有几十 KB，超出的按异常处理。
const maxModelsBody = 4 << 20

// modelsTimeout 是读取模型列表的总超时。它是一个轻量的 GET，不沿用可能很长的流式响应超时。
const modelsTimeout = 30 * time.Second

// ModelsTarget 是读取模型列表所需的信息：接口地址、协议与凭据明文。
// 凭据只在这次调用里存在，不进日志、不进返回值。
type ModelsTarget struct {
	BaseURL    string
	Protocol   model.Protocol
	Credential string
}

// modelsURL 拼出上游的模型列表端点，拼接规则与推理端点一致（见 upstreamURL）：
// 地址以版本段结尾时只接 /models，否则补 /v1/models。
func modelsURL(base string) string {
	base = strings.TrimRight(base, "/")
	if apiVersionRe.MatchString(pathBase(base)) {
		return base + "/models"
	}
	return base + "/v1/models"
}

// pathBase 返回路径的最后一段。
func pathBase(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

// FetchUpstreamModels 向上游读取模型列表（GET /v1/models，或版本段结尾地址的 /models），
// 返回去重并排序后的模型名。鉴权头与转发推理请求时一致：OpenAI 用 Authorization: Bearer，
// Anthropic 用 x-api-key 与 anthropic-version。失败时返回的错误不含凭据明文，可以直接展示给看板。
func (h *Handler) FetchUpstreamModels(ctx context.Context, t ModelsTarget) ([]string, error) {
	base, err := model.NormalizeBaseURL(t.BaseURL)
	if err != nil {
		return nil, err
	}
	if !t.Protocol.Valid() {
		return nil, model.Invalid("上游协议必须是 openai 或 anthropic")
	}
	if strings.TrimSpace(t.Credential) == "" {
		return nil, model.Invalid("请先填写上游的 API Key")
	}
	ctx, cancel := context.WithTimeout(ctx, modelsTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL(base), nil)
	if err != nil {
		return nil, model.Invalid("接口地址「%s」无效：%v", t.BaseURL, err)
	}
	req.Header = protocol.UpstreamRequestHeaders(http.Header{}, t.Credential, t.Protocol)
	req.Header.Set("Accept", "application/json") // 模型列表不是流式接口

	resp, err := h.Client.Do(req)
	if err != nil {
		return nil, modelsConnectError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, model.Invalid("上游返回了 HTTP %d，没有给出模型列表；请检查接口地址、协议与 API Key", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsBody))
	if err != nil {
		return nil, model.Invalid("读取上游的模型列表失败：%v", err)
	}
	names, err := parseModelsList(body)
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, model.Invalid("上游返回的模型列表是空的")
	}
	return names, nil
}

// modelsConnectError 把网络错误翻译成不含地址以外信息的提示。
// net/url.Error 里带着完整的请求地址，但请求地址来自使用者填写的接口地址，不含凭据。
func modelsConnectError(err error) error {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return model.Invalid("连接上游超时，请检查接口地址与网络")
	}
	return model.Invalid("无法连接上游：%v", err)
}

// modelsList 是 OpenAI 与 Anthropic 两种模型列表共用的形状：都是 {"data":[{"id":...}]}，
// 差别只在每项的附加字段（Anthropic 多 type 与 display_name），这里都忽略。
type modelsList struct {
	Data []struct {
		ID string `json:"id"`
	} `json:"data"`
}

// parseModelsList 解析模型列表，去重后按字母顺序排序。
func parseModelsList(body []byte) ([]string, error) {
	var list modelsList
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, model.Invalid("上游的模型列表不是预期的格式（应为 {\"data\":[{\"id\":...}]}）")
	}
	seen := make(map[string]bool, len(list.Data))
	names := make([]string, 0, len(list.Data))
	for _, item := range list.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		names = append(names, id)
	}
	sort.Strings(names)
	return names, nil
}
