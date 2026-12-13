// Package fakeagent 是演练与测试用的假 agent：按脚本行动的命令行程序，模仿 Claude Code 或 Codex
// 的输出格式与退出行为，并通过网关发起真实的模型调用（带 X-TGW-Task-Run 请求头），
// 让调度器的额度判定、自动重试、让路等逻辑能在不依赖真实 agent 的情况下被验证。
//
// 任务说明见 specs/002-task-scheduler/tasks.md 的 T109；完成标志的格式见 plan.md 第 6 节。
package fakeagent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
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
// Call（调用网关）、Exit（结束）、SleepMS（等待）、Print（打印一行）、Session（写会话标识）、
// Remember（往会话里记一段话）、Recall（把会话里记过的话打印出来）、Report（完成标志）。
// UnlessResume 是步骤级的条件：这次执行是续接时整步跳过。
type Step struct {
	// Call 表示用环境变量里的接入地址与 Key 调用网关 N 次。
	Call int `json:"call,omitempty"`
	// Model 指定这次调用用的模型名；为空时取 ANTHROPIC_MODEL；为 "$subagent" 时取 CLAUDE_CODE_SUBAGENT_MODEL
	// （未设置则跳过这步调用，用来按环境变量真实反映子 agent 档是否启用，见 SC-116）。
	Model string `json:"model,omitempty"`
	// Exit 表示以该退出码结束进程。nil 表示这步不退出。
	Exit *int `json:"exit,omitempty"`
	// SleepMS 表示等待的毫秒数。
	SleepMS int `json:"sleepMs,omitempty"`
	// Print 表示向标准输出打印一行（原样）。
	Print string `json:"print,omitempty"`
	// Session 表示把会话标识按 agent 自己的格式写进输出（system/init 或 thread.started）。
	// 值是 "new" 时模仿真实 agent 的行为：这次执行是续接（--resume）就报被续接的那个标识，
	// 否则生成一个新的（每次执行都不同）。这样「两次执行是不是同一个会话」在输出里如实地体现出来。
	Session string `json:"session,omitempty"`
	// Remember 表示把这段话记进「本次执行的会话」——**这个会话还什么都没记过时**才记（已记过就不动）。
	// 真实 agent 的上下文由它自己保存，假 agent 用文件模拟（见 Env.SessionDir）。这次执行若是续接（--resume），
	// 记进被续接的那个会话；否则记进脚本随后报的会话。
	// 「已记过就不动」让同一份脚本在两次执行里表现不同：第一次记下，续接时原样答出——于是 recall 的内容
	// 到底来自哪一次执行，可以被外部改动会话记录来验证（见 tests/integration 的 SC-102）。
	Remember string `json:"remember,omitempty"`
	// Recall 表示把「本次执行的会话」记过的话原样打印出来，一行一条；这个会话什么都没记过时什么都不打印。
	Recall bool `json:"recall,omitempty"`
	// Report 取 done、none 或 failed：done 打印完成标志，none 什么都不打印，failed 打印失败标志。空表示 done。
	Report string `json:"report,omitempty"`
	// UnlessResume 为真时这一步只在**首次执行**里执行；这次执行是续接（--resume）时跳过。
	// 用来让同一份脚本在两次执行里表现不同，模仿真实 agent「续接后不会把做过的事重做一遍」：
	// 例如首次执行把自己挂住等着被重启打断，续接的那次直接做完。
	UnlessResume bool `json:"unlessResume,omitempty"`
	// OnlyResume 与 UnlessResume 相反：只在续接（--resume）时执行，用于模拟规范修订续接原会话修改文件。
	OnlyResume bool `json:"onlyResume,omitempty"`
	// WritePath 非空时把 WriteContent 写入指定文件（以 "$TEMP/" 开头写到环境变量 TEMP 下，否则相对当前工作目录）。
	WritePath    string `json:"writePath,omitempty"`
	WriteContent string `json:"writeContent,omitempty"`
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
	// SubagentModel 是子 agent 的模型名（CLAUDE_CODE_SUBAGENT_MODEL），未配置时为空。
	SubagentModel string
	// Protocol 决定调用哪个端点：anthropic（默认）或 openai。TGW_FAKE_PROTOCOL。
	Protocol string
	// SessionDir 是会话记录的目录（TGW_FAKE_SESSION_DIR）；为空时 remember / recall 什么都不做。
	// 真实 agent 的会话由它自己保存（research 第 4 节：记录在配置目录下、以 session_id 命名的文件里），
	// 假 agent 用这个目录下的 <session_id> 文件模拟同一件事。
	SessionDir string
}

// ReadEnv 从环境变量里读出运行条件。
func ReadEnv(getenv func(string) string) Env {
	e := Env{Protocol: strings.ToLower(getenv("TGW_FAKE_PROTOCOL"))}
	e.SessionDir = getenv("TGW_FAKE_SESSION_DIR")
	// 真实 TGW 走 ClaudeCode 适配器时不设 TGW_FAKE_SESSION_DIR，而是设 CLAUDE_CONFIG_DIR：
	// 与真实 Claude Code 一样把会话记录落在隔离的配置目录下，演练进程重启时会话文件仍在。
	if e.SessionDir == "" {
		if cfg := getenv("CLAUDE_CONFIG_DIR"); cfg != "" {
			e.SessionDir = filepath.Join(cfg, "sessions")
		}
	}
	e.BaseURL = firstNonEmpty(getenv("ANTHROPIC_BASE_URL"), getenv("OPENAI_BASE_URL"), getenv("TGW_BASE_URL"))
	e.Key = firstNonEmpty(getenv("ANTHROPIC_AUTH_TOKEN"), getenv("ANTHROPIC_API_KEY"), getenv("TGW_AGENT_KEY"), getenv("OPENAI_API_KEY"))
	e.Model = getenv("ANTHROPIC_MODEL")
	e.SubagentModel = getenv("CLAUDE_CODE_SUBAGENT_MODEL")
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
	// Resume 是这次执行要续接的会话标识（--resume）；为空表示首次执行。
	Resume string
	// Out 是标准输出，Err 是标准错误；为 nil 时用进程的。
	Out io.Writer
	Err io.Writer
	// Client 是调用网关用的 HTTP 客户端；为 nil 时用不带超时的默认客户端（等待由脚本的 sleep 控制）。
	Client *http.Client
	// Sleep 为 nil 时用 time.Sleep。
	Sleep func(time.Duration)
	// session 是本次执行的会话标识：New 时取 Resume（续接），否则由脚本里第一个 session 步骤定下。
	session string
}

// Options 是 New 的参数。
type Options struct {
	Script Script
	Kind   Kind
	Env    Env
	Resume string
	Out    io.Writer
	Err    io.Writer
	Client *http.Client
}

// New 创建一个执行者。
func New(o Options) *Runner {
	r := &Runner{Script: o.Script, Kind: o.Kind, Env: o.Env, Resume: o.Resume, Out: o.Out, Err: o.Err, Client: o.Client}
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
	r.session = r.Resume
	return r
}

// Run 按脚本执行，返回进程的退出码。脚本走完也没有 Exit 时退出码为 0。
//
// 完成标志：脚本里显式写了 report 的那一步按它打印；整个脚本都没写 report 时，在进程结束前
// 打印默认的完成标志——「退出码 0 且报告完成」是常态。"report":"none" 加 exit 0 用来模拟
// 「退出码 0 却没做成」（Codex 配置错误的那种）。
//
// 会话：这次执行的会话标识是 --resume 传入的（续接时真实 agent 报的仍是同一个标识），否则是脚本里
// 第一个 session 步骤报的。remember / recall 都作用在它上面，所以在 session 步骤之前也能用。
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
		if st.UnlessResume && r.isResume() {
			continue
		}
		if st.OnlyResume && !r.isResume() {
			continue
		}
		callModel := st.Model
		callCount := st.Call
		if callModel == "$subagent" {
			if r.Env.SubagentModel == "" {
				callCount = 0
			} else {
				callModel = r.Env.SubagentModel
			}
		}
		for n := 0; n < callCount; n++ {
			if err := r.callGateway(ctx, callModel); err != nil {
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
		if st.Remember != "" {
			if err := r.remember(st.Remember); err != nil {
				return 1, err
			}
		}
		if st.Recall {
			for _, line := range r.recalled() {
				fmt.Fprintln(r.Out, line)
			}
		}
		if st.Print != "" {
			fmt.Fprintln(r.Out, st.Print)
		}
		if st.WritePath != "" {
			if err := writeStepFile(st.WritePath, st.WriteContent); err != nil {
				fmt.Fprintf(r.Err, "fakeagent: 第 %d 步写文件失败：%v\n", i+1, err)
				return 1, err
			}
		}
		if st.Session != "" {
			if r.session == "" {
				r.session = st.Session
				if st.Session == sessionNew {
					r.session = newSessionID()
				}
			}
			fmt.Fprintln(r.Out, r.sessionLine(r.session))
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

// sessionFile 返回本次会话的记录文件路径；没有会话标识或没给目录时返回空串。
// 「本次会话」在脚本开始前就定了：续接时是被续接的标识，否则由第一个 session 步骤定下（之后不再变）。
func (r *Runner) sessionFile() string {
	if r.Env.SessionDir == "" || r.session == "" {
		return ""
	}
	return filepath.Join(r.Env.SessionDir, r.session)
}

// remember 往本次会话里写下这一行（已有内容时不覆盖）。真实 agent 的上下文由它自己保存，这里用文件模拟：
// 续接（--resume）时 r.session 一开始就是被续接的那个标识，所以「记住的话」跟着会话走。
func (r *Runner) remember(text string) error {
	f := r.sessionFile()
	if f == "" {
		return nil
	}
	if len(r.recalled()) > 0 {
		return nil // 这个会话已经记过东西了：续接时沿用，不覆盖
	}
	if err := os.MkdirAll(r.Env.SessionDir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(f, []byte(text+"\n"), 0o644)
}

// recalled 返回本次会话记过的全部行；没记过（或没有会话）时为空。
func (r *Runner) recalled() []string {
	f := r.sessionFile()
	if f == "" {
		return nil
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// sessionNew 是 session 步骤的 special 值：报一个新生成的会话标识（续接时报被续接的那个）。
const sessionNew = "new"

// isResume 报告这次执行是不是续接（启动时带了 --resume）。会话标识本身可能随后被脚本改掉，所以单独看启动参数。
func (r *Runner) isResume() bool { return r.Resume != "" }

// newSessionID 生成一个会话标识：8 字节随机数的十六进制，形如真实 agent 的标识。
func newSessionID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// 读不到随机数时退回时间戳：仍然每次执行都不同
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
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

// writeStepFile 把脚本里指定的内容写入文件："$TEMP/..." 写到 TEMP 环境变量目录，其余相对当前工作目录。
func writeStepFile(rel, content string) error {
	var target string
	if rest, ok := strings.CutPrefix(rel, "$TEMP/"); ok {
		tmp := os.Getenv("TEMP")
		if tmp == "" {
			tmp = os.TempDir()
		}
		target = filepath.Join(tmp, filepath.FromSlash(rest))
	} else {
		target = filepath.FromSlash(rel)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	return os.WriteFile(target, []byte(content), 0o644)
}
