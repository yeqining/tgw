// Package fakeagent 是演练与测试用的假 agent：按脚本行动的命令行程序，模仿 Claude Code 或 Codex
// 的输出格式与退出行为，并通过网关发起真实的模型调用（带 X-TGW-Task-Run 请求头），
// 让调度器的额度判定、自动重试、让路等逻辑能在不依赖真实 agent 的情况下被验证。
//
// 任务说明见 specs/002-task-scheduler/tasks.md 的 T109；完成标志的格式见 plan.md 第 6 节。
package fakeagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Kind 是假 agent 模仿的 agent 种类，决定输出流里完成标志的格式。
type Kind string

const (
	KindClaudeCode Kind = "claude-code"
	KindCodex      Kind = "codex"
)

// Valid 报告 k 是否是已知的种类。
func (k Kind) Valid() bool { return k == KindClaudeCode || k == KindCodex }

// Step 是脚本的一步。每一步只做一件事，按下面的顺序判断哪个字段被设置：
// Call（调用网关）、Exit（结束）、SleepMS（等待）、Print（打印一行）、Session（写会话标识）、Report（完成标志）。
type Step struct {
	// Call 表示用环境变量里的接入地址与 Key 调用网关 N 次。
	Call int `json:"call,omitempty"`
	// Model 指定这次调用用的模型名；为空时取 ANTHROPIC_MODEL。用来模拟子 agent 用另一个模型名。
	Model string `json:"model,omitempty"`
	// Exit 表示以该退出码结束进程。nil 表示这步不退出。
	Exit *int `json:"exit,omitempty"`
	// SleepMS 表示等待的毫秒数。
	SleepMS int `json:"sleepMs,omitempty"`
	// Print 表示向标准输出打印一行（原样）。
	Print string `json:"print,omitempty"`
	// Session 表示把这个会话标识按 agent 自己的格式写进输出（system/init 或 thread.started）。
	Session string `json:"session,omitempty"`
	// Report 取 done、none 或 failed：done 打印完成标志，none 什么都不打印，failed 打印失败标志。空表示 done。
	Report string `json:"report,omitempty"`
}

// Script 是一份完整的脚本。
type Script []Step

// ParseScript 解析 JSON 脚本。接受两种写法：一个数组，或 {"steps": [...]}。
func ParseScript(data []byte) (Script, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("脚本为空")
	}
	if trimmed[0] == '[' {
		var s Script
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return nil, fmt.Errorf("脚本不是合法的 JSON 数组：%w", err)
		}
		return s, nil
	}
	var w struct {
		Steps *Script `json:"steps"`
	}
	if err := json.Unmarshal(trimmed, &w); err != nil {
		return nil, fmt.Errorf("脚本不是合法的 JSON：%w", err)
	}
	if w.Steps == nil {
		return nil, errors.New("脚本要么是数组，要么是 {\"steps\": [...]}")
	}
	return *w.Steps, nil
}

// Env 是假 agent 从环境变量里读到的运行条件。
type Env struct {
	// BaseURL 是网关地址（ANTHROPIC_BASE_URL / OPENAI_BASE_URL / TGW_BASE_URL 任一）。
	BaseURL string
	// Key 是对外 Key（ANTHROPIC_AUTH_TOKEN / ANTHROPIC_API_KEY / TGW_AGENT_KEY 任一）。
	Key string
	// RunID 是执行标识，随 X-TGW-Task-Run 请求头进入网关。
	RunID string
	// Model 是父 agent 的模型名（ANTHROPIC_MODEL）。
	Model string
	// Protocol 决定调用哪个端点：anthropic（默认）或 openai。TGW_FAKE_PROTOCOL。
	Protocol string
}

// ReadEnv 从环境变量里读出运行条件。
func ReadEnv(getenv func(string) string) Env {
	e := Env{Protocol: strings.ToLower(getenv("TGW_FAKE_PROTOCOL"))}
	e.BaseURL = firstNonEmpty(getenv("ANTHROPIC_BASE_URL"), getenv("OPENAI_BASE_URL"), getenv("TGW_BASE_URL"))
	e.Key = firstNonEmpty(getenv("ANTHROPIC_AUTH_TOKEN"), getenv("ANTHROPIC_API_KEY"), getenv("TGW_AGENT_KEY"), getenv("OPENAI_API_KEY"))
	e.Model = getenv("ANTHROPIC_MODEL")
	// Claude Code 的写法：ANTHROPIC_CUSTOM_HEADERS="X-TGW-Task-Run: <id>"（可多行、可带其他请求头）
	for _, line := range strings.Split(getenv("ANTHROPIC_CUSTOM_HEADERS"), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		if ok && strings.EqualFold(strings.TrimSpace(k), "X-TGW-Task-Run") {
			e.RunID = strings.TrimSpace(v)
		}
	}
	// Codex 的写法：请求头的值来自一个环境变量
	if e.RunID == "" {
		e.RunID = getenv("TGW_AGENT_RUN_ID")
	}
	return e
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// Runner 执行脚本。
type Runner struct {
	Script Script
	Kind   Kind
	Env    Env
	// Out 是标准输出，Err 是标准错误；为 nil 时用进程的。
	Out io.Writer
	Err io.Writer
	// Client 是调用网关用的 HTTP 客户端；为 nil 时用不带超时的默认客户端（等待由脚本的 sleep 控制）。
	Client *http.Client
	// Sleep 为 nil 时用 time.Sleep。
	Sleep func(time.Duration)
}

// Options 是 New 的参数。
type Options struct {
	Script Script
	Kind   Kind
	Env    Env
	Out    io.Writer
	Err    io.Writer
	Client *http.Client
}

// New 创建一个执行者。
func New(o Options) *Runner {
	r := &Runner{Script: o.Script, Kind: o.Kind, Env: o.Env, Out: o.Out, Err: o.Err, Client: o.Client}
	if r.Kind == "" {
		r.Kind = KindClaudeCode
	}
	if r.Out == nil {
		r.Out = os.Stdout
	}
	if r.Err == nil {
		r.Err = os.Stderr
	}
	if r.Client == nil {
		r.Client = &http.Client{}
	}
	return r
}

// Run 按脚本执行，返回进程的退出码。脚本走完也没有 Exit 时退出码为 0。
//
// 完成标志：脚本里显式写了 report 的那一步按它打印；整个脚本都没写 report 时，在进程结束前
// 打印默认的完成标志——「退出码 0 且报告完成」是常态。"report":"none" 加 exit 0 用来模拟
// 「退出码 0 却没做成」（Codex 配置错误的那种）。
func (r *Runner) Run(ctx context.Context) (int, error) {
	reported := false
	emit := func(report string) {
		if report == "" || report == "none" {
			if report == "none" {
				reported = true
			}
			return
		}
		fmt.Fprintln(r.Out, r.reportLine(report))
		reported = true
	}
	for i, st := range r.Script {
		for n := 0; n < st.Call; n++ {
			if err := r.callGateway(ctx, st.Model); err != nil {
				fmt.Fprintf(r.Err, "fakeagent: 第 %d 步调用网关失败：%v\n", i+1, err)
				return 1, err
			}
		}
		if st.SleepMS > 0 {
			d := time.Duration(st.SleepMS) * time.Millisecond
			if r.Sleep != nil {
				r.Sleep(d)
			} else {
				select {
				case <-time.After(d):
				case <-ctx.Done():
					return 1, ctx.Err()
				}
			}
		}
		if st.Print != "" {
			fmt.Fprintln(r.Out, st.Print)
		}
		if st.Session != "" {
			fmt.Fprintln(r.Out, r.sessionLine(st.Session))
		}
		emit(st.Report)
		if st.Exit != nil {
			if !reported {
				emit("done")
			}
			return *st.Exit, nil
		}
	}
	if !reported {
		emit("done")
	}
	return 0, nil
}

// sessionLine 按 agent 自己的格式写出会话标识事件（适配器从这里取 session_id / thread_id）。
func (r *Runner) sessionLine(id string) string {
	if r.Kind == KindCodex {
		b, _ := json.Marshal(map[string]any{"type": "thread.started", "thread_id": id})
		return string(b)
	}
	b, _ := json.Marshal(map[string]any{
		"type": "system", "subtype": "init", "session_id": id,
		"model": r.Env.Model, "cwd": os.Getenv("PWD"),
	})
	return string(b)
}

// reportLine 按 agent 自己的格式写出完成标志（plan.md 第 6 节）。
func (r *Runner) reportLine(report string) string {
	if r.Kind == KindCodex {
		if report == "failed" {
			return `{"type":"turn.failed","error":{"message":"fake failure"}}`
		}
		return `{"type":"turn.completed","usage":{"input_tokens":0,"output_tokens":0}}`
	}
	isErr := report == "failed"
	sub := "success"
	if isErr {
		sub = "error_during_execution"
	}
	b, _ := json.Marshal(map[string]any{
		"type": "result", "subtype": sub, "is_error": isErr, "result": "fake result",
		"session_id": "", "num_turns": 1, "total_cost_usd": 0,
	})
	return string(b)
}

// callGateway 向网关发一次流式推理请求，并把响应体读到 EOF。读到 EOF 才算这次调用完成。
func (r *Runner) callGateway(ctx context.Context, model string) error {
	if r.Env.BaseURL == "" || r.Env.Key == "" {
		return errors.New("环境里没有网关地址或 Key（ANTHROPIC_BASE_URL / ANTHROPIC_AUTH_TOKEN）")
	}
	if model == "" {
		model = r.Env.Model
	}
	// Anthropic 的 BaseURL 不带 /v1（SDK 自己接）；OpenAI 风格的 BaseURL 可能带 /v1 也可能不带
	base := strings.TrimRight(r.Env.BaseURL, "/")
	base = strings.TrimSuffix(base, "/v1")
	var path, body string
	if r.Env.Protocol == "openai" {
		path = "/v1/chat/completions"
		body = fmt.Sprintf(`{"model":%q,"stream":true,"messages":[{"role":"user","content":"hi"}]}`, model)
	} else {
		path = "/v1/messages"
		body = fmt.Sprintf(`{"model":%q,"stream":true,"max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`, model)
	}
	auth := "Bearer " + r.Env.Key
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", auth)
	if r.Env.RunID != "" {
		req.Header.Set("X-TGW-Task-Run", r.Env.RunID)
	}
	if r.Kind == KindCodex {
		req.Header.Set("x-tgw-fake-agent", "codex")
	}
	resp, err := r.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// 关键：读到 EOF。不模仿「上游不终止响应体」的情形。
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		return fmt.Errorf("读响应体：%w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("网关返回 %d", resp.StatusCode)
	}
	return nil
}
