package gateway

import (
	"path"
	"regexp"
	"strings"

	"tgw/internal/model"
)

// apiVersionRe 匹配地址末尾的版本段：v1、v4、v1beta、v1beta1 这类。
var apiVersionRe = regexp.MustCompile(`^v[0-9]+(beta[0-9]*|alpha[0-9]*|rc[0-9]*)?$`)

// upstreamURL 拼出上游的推理端点。
//
// 上游的接口地址是 API 根地址，TGW 在后面接上协议端点：
//   - 地址不以版本段结尾（例如 https://api.openai.com、https://api.anthropic.com、
//     https://api.deepseek.com/anthropic）：接 /v1/chat/completions 或 /v1/messages；
//   - 地址已经以版本段结尾（例如 https://open.bigmodel.cn/api/paas/v4、
//     https://dashscope.aliyuncs.com/compatible-mode/v1）：各家把兼容端点放在自己的版本路径下，
//     所以只接 /chat/completions 或 /messages。
//
// 对同一家上游，带不带末尾的 /v1 得到的是同一个地址，使用者不必记网关的拼接规则。
func upstreamURL(base string, proto model.Protocol) string {
	base = strings.TrimRight(base, "/")
	suffix := "/chat/completions"
	if proto == model.ProtocolAnthropic {
		suffix = "/messages"
	}
	if apiVersionRe.MatchString(path.Base(base)) {
		return base + suffix
	}
	return base + "/v1" + suffix
}
