// Package convert 用一层窄接口封装第三方协议转换库（research.md D-4）。
//
// 选型是 CLIProxyAPI 为 SDK 使用者提供的公开入口（MIT，钉死 v8.1.15）。
// TGW 的其余代码只依赖本包，不直接接触该库；升级版本时只需重跑本包的测试。
package convert

import (
	"bytes"
	"context"
	"encoding/json"

	sdk "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
	_ "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator/builtin" // 注册全部内置转换器

	"tgw/internal/model"
)

// format 把 TGW 的协议名映射成转换库的格式名。
//
// 注意转换库的一个行为：方向没有注册转换器时它**不报错**，请求转换只改一下 model 就原样返回
// （2026-12-12 实测）。所以这里漏掉一个映射不会失败，只会静默转错——TestFormatMapping 守住每个取值。
func format(p model.Protocol) sdk.Format {
	switch p {
	case model.ProtocolAnthropic:
		return sdk.FormatClaude
	case model.ProtocolResponses:
		return sdk.FormatOpenAIResponse
	}
	return sdk.FormatOpenAI
}

// Needed 报告入站协议 from 到上游协议 to 是否需要转换。相同协议原样透传。
func Needed(from, to model.Protocol) bool { return from != to }

// Supported 报告这个方向是否有可用的转换器。
func Supported(from, to model.Protocol) bool {
	return sdk.HasRequestTransformerByFormatName(format(from), format(to))
}

// Request 把入站请求体从 from 转换为 to。upstreamModel 是上游的真实模型名，
// 会写进转换后的请求；stream 表示调用方是否要求流式响应。
func Request(from, to model.Protocol, upstreamModel string, body []byte, stream bool) []byte {
	out := sdk.TranslateRequestByFormatName(format(from), format(to), upstreamModel, body, stream)
	if from == model.ProtocolAnthropic && to == model.ProtocolOpenAI {
		// 转换库会丢掉 assistant 消息里的 thinking 块；思考模式的上游要求回传 reasoning_content（见 reasoning.go）。
		out = restoreReasoningContent(body, out)
	}
	if from != to {
		return stableTools(out)
	}
	return out
}

// stableTools 固定跨协议工具定义的对象键顺序，不改变工具数组、消息、数字精度和参数值。
// 同协议请求不经过这里，原生缓存断点照常透传。
func stableTools(body []byte) []byte {
	if !bytes.Contains(body, []byte(`"tools"`)) {
		return body
	}
	var root map[string]json.RawMessage
	if json.Unmarshal(body, &root) != nil || len(root["tools"]) == 0 {
		return body
	}
	var defs []any
	dec := json.NewDecoder(bytes.NewReader(root["tools"]))
	dec.UseNumber()
	if dec.Decode(&defs) != nil || defs == nil {
		return body
	}
	tools, err := json.Marshal(defs)
	if err != nil || bytes.Equal(tools, root["tools"]) {
		return body
	}
	root["tools"] = tools
	out, err := json.Marshal(root)
	if err != nil {
		return body
	}
	return out
}

// 注意参数顺序：请求转换是「入站 → 上游」，响应转换相反，是「上游 → 入站」
// （该库的注册表按 responses[客户端格式][上游格式] 查找响应转换器，执行器里的调用是
// TranslateStream(ctx, 上游格式, 客户端格式, …)）。

// Response 把上游的非流式响应体从 to 转换回入站协议 from。
// originalReq 是调用方发来的原始请求体，translatedReq 是发给上游的请求体，两者都供转换器参考。
func Response(ctx context.Context, from, to model.Protocol, upstreamModel string, originalReq, translatedReq, body []byte) []byte {
	var state any
	return sdk.TranslateNonStreamByFormatName(ctx, format(to), format(from), upstreamModel, originalReq, translatedReq, body, &state)
}

// Stream 把上游的一条流式事件从 to 转换回入站协议 from，返回零到多条输出，每一项可直接写给调用方。
// event 是原始 SSE 数据行（带「data: 」前缀），不是裸 JSON；单条输入可能产出零到多条输出。
// 每条流必须使用一个新的 state（初值为 nil），由转换器在内部持有累积状态，流结束即丢弃。
func Stream(ctx context.Context, from, to model.Protocol, upstreamModel string, originalReq, translatedReq, event []byte, state *any) [][]byte {
	return sdk.TranslateStreamByFormatName(ctx, format(to), format(from), upstreamModel, originalReq, translatedReq, event, state)
}
