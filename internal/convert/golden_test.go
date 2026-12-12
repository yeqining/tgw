package convert

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"tgw/internal/model"
)

// goldenSample 是一份转换样本，文件放在 testdata/<方向>/<种类>-<说明>.json：
//
//   - 方向：openai_to_claude 是 OpenAI 入站、Anthropic 上游；claude_to_openai 相反。
//   - 种类：request 是请求体；response 是上游的非流式响应体；stream 是上游的流式事件序列。
//
// input 是交给转换器的内容，want 是当前依赖版本（v8.1.15）给出的输出。样本的输入是人工编写的、
// 取自两家协议文档的典型报文，覆盖系统提示、多轮工具调用、图片输入、结束原因与用量。
//
// 升级转换库之后用 -update 重新生成 want，再逐个检查 diff：
//
//	go test ./internal/convert -run TestGoldenSamples -update
//
// diff 里出现的每处变化都应当是转换库的有意改动；涉及已知限制的，同步更新 README。
type goldenSample struct {
	Model   string          `json:"model"`             // 上游的真实模型名
	Stream  bool            `json:"stream,omitempty"`  // 请求是否要求流式响应
	Request json.RawMessage `json:"request,omitempty"` // 入站的原始请求；响应与流的转换要参考它
	Input   json.RawMessage `json:"input"`             // 交给转换器的内容
	Want    json.RawMessage `json:"want"`              // 期望的输出
}

var updateGolden = flag.Bool("update", false, "把样本的期望输出更新为当前转换结果")

// createdRe 匹配输出里由转换器现造的时间戳：OpenAI 方向的 created、Responses 方向的 created_at。
var createdRe = regexp.MustCompile(`"(created|created_at)":\d+`)

// normalize 抹平与转换语义无关的差异，样本才能在不同时间、不同进程之间重复比较：
//   - created / created_at：Anthropic 的响应里没有时间戳，转成 OpenAI 或 Responses 格式时转换器填的是当前时间，统一成 0；
//   - JSON 里键的顺序：转换器输出对象时键的顺序在进程之间不稳定，把 data: 后面的 JSON 重新序列化。
func normalize(v any) any {
	switch x := v.(type) {
	case map[string]any:
		if _, present := x["created"]; present {
			x["created"] = float64(0)
		}
		if _, present := x["created_at"]; present {
			x["created_at"] = float64(0)
		}
	case []string:
		for i, s := range x {
			x[i] = canonicalEvent(createdRe.ReplaceAllString(s, `"$1":0`))
		}
	}
	return v
}

// canonicalEvent 把一条流式输出里 data: 后面的 JSON 重新序列化（键按字典序）；
// 不是 JSON 时（例如 data: [DONE]，或没有 data: 的输出）原样返回。
func canonicalEvent(s string) string {
	const marker = "data: "
	i := strings.Index(s, marker)
	if i < 0 {
		return s
	}
	head, tail := s[:i+len(marker)], s[i+len(marker):]
	body := strings.TrimRight(tail, "\r\n")
	var v any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		return s
	}
	canonical, _ := json.Marshal(v)
	return head + string(canonical) + tail[len(body):]
}

// decode 解析转换结果；结果为空或不是 JSON 时报错。
func decode(out []byte) (any, error) {
	if len(out) == 0 {
		return nil, errors.New("转换结果为空")
	}
	var v any
	if err := json.Unmarshal(out, &v); err != nil {
		return nil, err
	}
	return v, nil
}

// convertSample 按样本的种类与方向跑一次转换。
func convertSample(ctx context.Context, name string, s goldenSample, from, to model.Protocol) (any, error) {
	switch {
	case strings.HasPrefix(name, "request-"):
		return decode(Request(from, to, s.Model, s.Input, s.Stream))
	case strings.HasPrefix(name, "response-"):
		translated := Request(from, to, s.Model, s.Request, false)
		return decode(Response(ctx, from, to, s.Model, s.Request, translated, s.Input))
	case strings.HasPrefix(name, "stream-"):
		translated := Request(from, to, s.Model, s.Request, true)
		var lines []string
		if err := json.Unmarshal(s.Input, &lines); err != nil {
			return nil, errors.New("流样本的 input 应是字符串数组")
		}
		// 每条流一个新的 state；单条输入可能产出零到多条输出。
		var state any
		outputs := []string{}
		for _, line := range lines {
			for _, out := range Stream(ctx, from, to, s.Model, s.Request, translated, []byte(line), &state) {
				outputs = append(outputs, string(out))
			}
		}
		return outputs, nil
	}
	return nil, errors.New("认不出的样本种类：" + name)
}

func TestGoldenSamples(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		dir      string
		from, to model.Protocol
	}{
		{dir: "openai_to_claude", from: model.ProtocolOpenAI, to: model.ProtocolAnthropic},
		{dir: "claude_to_openai", from: model.ProtocolAnthropic, to: model.ProtocolOpenAI},
		// Responses 入站（T167）：入站请求整理自 Codex 0.166.0 的真实请求体（脱敏，见 research 第 8 节），
		// 上游输入复用上面两个方向留下的样本。Responses 入站一定经过转换——没有 Responses 协议的上游。
		{dir: "responses_to_openai", from: model.ProtocolResponses, to: model.ProtocolOpenAI},
		{dir: "responses_to_claude", from: model.ProtocolResponses, to: model.ProtocolAnthropic},
	} {
		dir := filepath.Join("testdata", tc.dir)
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasSuffix(name, ".json") {
				continue
			}
			t.Run(tc.dir+"/"+name, func(t *testing.T) {
				path := filepath.Join(dir, name)
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var s goldenSample
				if err := json.Unmarshal(raw, &s); err != nil {
					t.Fatalf("样本不是合法 JSON：%v", err)
				}

				got, err := convertSample(ctx, name, s, tc.from, tc.to)
				if err != nil {
					t.Fatalf("转换失败：%v", err)
				}
				got = normalize(got)

				if *updateGolden {
					s.Want, _ = json.MarshalIndent(got, "", "  ")
					updated, _ := json.MarshalIndent(s, "", "  ")
					if err := os.WriteFile(path, append(updated, '\n'), 0o644); err != nil {
						t.Fatal(err)
					}
					t.Logf("已更新 %s", path)
					return
				}

				var want any
				if err := json.Unmarshal(s.Want, &want); err != nil {
					t.Fatalf("样本的 want 不是合法 JSON：%v", err)
				}
				if !reflect.DeepEqual(plain(got), want) {
					gotJSON, _ := json.MarshalIndent(got, "", "  ")
					t.Errorf("转换结果与样本不一致。\n得到：\n%s\n期望（%s）：\n%s", gotJSON, path, s.Want)
				}
			})
		}
	}
}

// plain 把结果再经过一次 JSON 往返：流样本的结果是 []string，而从文件读回的期望是 []any，
// 直接比较会因为 Go 类型不同而判为不等。
func plain(v any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}
