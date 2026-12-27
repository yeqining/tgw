package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// 外联开关与固定动作（补丁 0008；contracts/workbench-api.md 第 1 节「设置」、第 4 节）。
//
// 侧车默认不发起任何外部网络访问，九项外联逐项在工作台设置里开启。TGW 做两件事：把设置的读取与按版本
// 修改原样转给侧车的 /internal/tgw/settings；把浏览器请求的固定动作（能力 + 动作名）对照一张固定的表，
// 核对对应外联项已开启，只转发白名单字段到侧车内固定的路径。没有自由转发的地址或路径。

// featureActions 是允许经 POST /api/workbench/features/{feature}/{action} 触发的固定动作：
// 键是「能力/动作」，值是侧车内部的固定路径与白名单正文的构造。未列出的动作一律 not_wired。
var featureActions = map[string]struct {
	path  string
	build func(raw []byte) ([]byte, *Error)
}{
	"web_search/search":      {"/internal/tgw/features/web_search/search", buildSearchBody},
	"downloads/install_tool": {"/internal/tgw/features/downloads/install_tool", buildInstallToolBody},
	"cloud_account/sign_in":  {"/internal/tgw/features/cloud_account/sign_in", buildEmptyBody},
}

// outboundSnapshot 是侧车 /internal/tgw/settings 的结构里 TGW 用到的部分。
type outboundSnapshot struct {
	Version  int `json:"version"`
	Features []struct {
		Key     string `json:"key"`
		Title   string `json:"title"`
		Enabled bool   `json:"enabled"`
		Managed bool   `json:"managed"`
	} `json:"features"`
}

// sidecarClient 是 TGW 访问侧车内部接口的客户端：只连本机回环，不读环境里的代理；不设整体超时
// （工具下载可能要几分钟），何时放弃由请求的 context 决定。
var sidecarClient = &http.Client{
	Transport: &http.Transport{
		Proxy:              nil,
		DialContext:        (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		DisableCompression: true,
	},
}

// sidecarInternal 向侧车的内部接口发一个请求并读回应答（最多 4 MiB）。没有就绪、连不上或读不到时返回带码的 Error。
func (m *Manager) sidecarInternal(ctx context.Context, method, path string, body []byte) (int, []byte, *Error) {
	base, token, reason := m.endpoint()
	if reason != nil {
		return 0, nil, reason
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, reader)
	if err != nil {
		return 0, nil, coded(CodeUpstream, "无法向工作台进程发出请求：%v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-OpenWorker-Token", token)
	res, err := sidecarClient.Do(req)
	if err != nil {
		return 0, nil, coded(CodeUpstream, "工作台进程没有响应")
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return 0, nil, coded(CodeUpstream, "读取工作台进程的应答失败")
	}
	return res.StatusCode, raw, nil
}

// OutboundSettings 读侧车的当前外联开关（GET /api/workbench/settings 的实现）。返回侧车的应答正文。
func (m *Manager) OutboundSettings(ctx context.Context) ([]byte, *Error) {
	status, body, err := m.sidecarInternal(ctx, http.MethodGet, "/internal/tgw/settings", nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, coded(CodeUpstream, "工作台进程读取外联设置失败（%d）", status)
	}
	return body, nil
}

// UpdateOutboundSettings 把按版本修改外联开关的请求（PATCH /api/workbench/settings）转给侧车：
// 侧车核对版本、确认与是否由 TGW 管理，拒绝时（400、409、422）的应答原样带回。
func (m *Manager) UpdateOutboundSettings(ctx context.Context, raw []byte) (int, []byte, *Error) {
	status, body, err := m.sidecarInternal(ctx, http.MethodPatch, "/internal/tgw/settings", raw)
	if err != nil {
		return 0, nil, err
	}
	switch status {
	case http.StatusOK, http.StatusBadRequest, http.StatusConflict, http.StatusUnprocessableEntity:
		return status, body, nil
	}
	return 0, nil, coded(CodeUpstream, "工作台进程更新外联设置失败（%d）", status)
}

// FeatureAction 处理 POST /api/workbench/features/{feature}/{action}：能力必须是侧车列出的外联项
// （否则 404 not_found），动作必须在固定表里（否则 501 not_wired），对应外联项必须已开启（否则 403
// feature_disabled），正文只认该动作的白名单字段（否则 400 invalid_request）；通过后 POST 到侧车的固定路径，
// 侧车的状态码与应答原样带回。
func (m *Manager) FeatureAction(ctx context.Context, feature, action string, raw []byte) (int, []byte, *Error) {
	snap, err := m.readOutboundSnapshot(ctx)
	if err != nil {
		return 0, nil, err
	}
	index := -1
	for i, f := range snap.Features {
		if f.Key == feature {
			index = i
			break
		}
	}
	if index < 0 {
		return 0, nil, coded(CodeNotFound, "没有这个工作台能力：%s", feature)
	}
	f := snap.Features[index]
	spec, ok := featureActions[feature+"/"+action]
	if !ok {
		return 0, nil, coded(CodeNotWired, "工作台能力「%s」的动作 %s 还没有接通", f.Title, action)
	}
	if !f.Enabled {
		return 0, nil, coded(CodeFeatureDisabled, "工作台能力「%s」未开启：请先在工作台设置里开启并确认外发范围", f.Title)
	}
	payload, buildErr := spec.build(raw)
	if buildErr != nil {
		return 0, nil, buildErr
	}
	status, body, err := m.sidecarInternal(ctx, http.MethodPost, spec.path, payload)
	if err != nil {
		return 0, nil, err
	}
	if status == http.StatusUnauthorized {
		return 0, nil, coded(CodeUpstream, "工作台进程不接受内部令牌")
	}
	return status, body, nil
}

// readOutboundSnapshot 读并解析侧车的外联开关。
func (m *Manager) readOutboundSnapshot(ctx context.Context) (*outboundSnapshot, *Error) {
	body, err := m.OutboundSettings(ctx)
	if err != nil {
		return nil, err
	}
	var snap outboundSnapshot
	if json.Unmarshal(body, &snap) != nil {
		return nil, coded(CodeUpstream, "工作台进程的外联设置不是合法的 JSON")
	}
	return &snap, nil
}

// decodeStrict 把一个 JSON 正文读进 v：只认结构体里列出的字段，正文之后不能还有内容。
func decodeStrict(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("正文之后还有多余的内容")
	}
	return nil
}

// buildSearchBody 是 web_search/search 的白名单正文：{query, maxResults?}，重新编码后只带这两个字段。
func buildSearchBody(raw []byte) ([]byte, *Error) {
	var in struct {
		Query      string `json:"query"`
		MaxResults *int   `json:"maxResults"`
	}
	if err := decodeStrict(raw, &in); err != nil {
		return nil, coded(CodeInvalidRequest, "需要 {query, maxResults?} 的 JSON 正文")
	}
	query := strings.TrimSpace(in.Query)
	if query == "" || utf8.RuneCountInString(query) > 400 {
		return nil, coded(CodeInvalidRequest, "搜索词 query 需要 1 到 400 个字")
	}
	if in.MaxResults != nil && (*in.MaxResults < 1 || *in.MaxResults > 10) {
		return nil, coded(CodeInvalidRequest, "maxResults 需要在 1 到 10 之间")
	}
	out, err := json.Marshal(struct {
		Query      string `json:"query"`
		MaxResults *int   `json:"maxResults,omitempty"`
	}{query, in.MaxResults})
	if err != nil { // 只有字符串与整数，不会失败
		return nil, coded(CodeInvalidRequest, "无法编码搜索请求")
	}
	return out, nil
}

// buildInstallToolBody 是 downloads/install_tool 的白名单正文：{name}。
func buildInstallToolBody(raw []byte) ([]byte, *Error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeStrict(raw, &in); err != nil {
		return nil, coded(CodeInvalidRequest, "需要 {name} 的 JSON 正文")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 64 {
		return nil, coded(CodeInvalidRequest, "需要工具名 name")
	}
	out, err := json.Marshal(struct {
		Name string `json:"name"`
	}{name})
	if err != nil {
		return nil, coded(CodeInvalidRequest, "无法编码安装请求")
	}
	return out, nil
}

// buildEmptyBody 是不需要正文的动作（cloud_account/sign_in）：只接受空正文或 {}。
func buildEmptyBody(raw []byte) ([]byte, *Error) {
	if len(bytes.TrimSpace(raw)) > 0 {
		var in struct{}
		if err := decodeStrict(raw, &in); err != nil {
			return nil, coded(CodeInvalidRequest, "这个动作不需要正文")
		}
	}
	return []byte("{}"), nil
}
