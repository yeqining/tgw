// Package agent 是 agent 种类的登记表、本机扫描与每种 agent 的适配器。
// 新增一种 agent 就是登记表里加一行（种类标识、显示名、版本命令、候选位置、适配器构造函数），
// 为后续的 Gemini CLI 等留出扩展点（规格 FR-101、FR-103；plan.md 第 8 节）。
package agent

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"tgw/internal/model"
)

// Kind 是 agent 的种类标识，与 model.AgentKind 一致（internal/agent 登记表里的名字）。
type Kind = model.AgentKind

// Run 是交给适配器翻译的一次执行：适配器据此产出命令行参数、环境变量与标准输入。
type Run struct {
	// ExePath 是 agent 的可执行文件（扫描或登记时记下的路径）。
	ExePath string
	// Prompt 是完整提示词（受理时固定的 full_prompt）。
	Prompt string
	// SessionID 是要续接的会话标识；为空表示不续接（首次执行）。
	SessionID string
	// BaseURL 是网关地址（http://127.0.0.1:<port>）。
	BaseURL string
	// KeyPlaintext 是对外 Key 的明文，只放进环境变量，不进命令行。
	KeyPlaintext string
	// RunID 是执行标识，随 X-TGW-Task-Run 请求头进入网关。
	RunID string
	// MainModel 是主配置组的模型名（父 agent 用）。
	MainModel string
	// SubagentModel 是子 agent 配置组的模型名；为空表示没有子 agent 配置（不设对应变量）。
	SubagentModel string
	// Cwd 是任务的工作目录。
	Cwd string
	// ConfigDir 是隔离的配置目录（data/agents/<agent名>/config）。
	ConfigDir string
	// CmdTemplate 是使用者给的命令行模板（覆盖适配器的默认翻译）；为空用默认。
	CmdTemplate string
	// ExtraEnv 是调度器追加的环境变量（KEY=VALUE），在适配器默认的变量之后原样透传（v0.3，FR-231）：
	// 项目工作区的 TGW_PROJECT_* 与本次执行的 TEMP/TMP。它只含目录与编号这类非敏感项。
	ExtraEnv []string
}

// Outcome 是 agent 在输出流里报告的结果（plan.md 第 6 节）。
type Outcome int

const (
	// Unknown 表示输出里没有可识别的完成标志（适配器如实报告，不猜）。
	Unknown Outcome = iota
	// Completed 表示 agent 报告完成（Claude Code 的 result/is_error=false；Codex 的 turn.completed）。
	Completed
	// Failed 表示 agent 明确报告失败（is_error=true；turn.failed）。
	Failed
)

// String 返回 Outcome 的名字（写进执行记录与日志）。
func (o Outcome) String() string {
	switch o {
	case Completed:
		return "completed"
	case Failed:
		return "failed"
	}
	return "unknown"
}

// OutputParser 逐行解析 agent 的输出流。执行器每读到一行就喂给它，不等到结束，
// 所以不受输出保留行数的限制。
type OutputParser interface {
	// Feed 喂一行输出（不带换行）。解析失败不报错。
	Feed(line string)
	// SessionID 返回取到的会话标识；取不到为空串，取到后不变。
	SessionID() string
	// Outcome 返回 agent 报告的结果，由最后一个可识别的事件决定。
	Outcome() Outcome
}

// Adapter 把一种 agent 的一次执行翻译成进程参数，并解析它的输出流。
type Adapter interface {
	// Kind 返回种类标识。
	Kind() Kind
	// SupportsSubagent 报告这种 agent 能否配置子 agent 档。
	SupportsSubagent() bool
	// Build 返回命令行参数（不含可执行文件本身）、环境变量列表（KEY=VALUE）与标准输入内容。
	// Key 与执行标识只出现在环境变量里。
	Build(run Run) (args []string, env []string, stdin string)
	// NewOutput 返回一个输出流解析器。
	NewOutput() OutputParser
}

// KindInfo 是登记表里的一行。
type KindInfo struct {
	Kind        Kind
	DisplayName string
	// ExeNames 是候选的可执行文件名（不含扩展名；Windows 上会同时尝试 .cmd/.exe/.bat/.ps1）。
	ExeNames []string
	// VersionArgs 是取版本号的最小调用参数。
	VersionArgs []string
	// Candidates 返回候选安装位置（按平台）。
	Candidates func() []string
	// NewAdapter 返回适配器。
	NewAdapter func() Adapter
}

// registry 是全部登记的种类，顺序即扫描与展示的顺序。
var registry = []KindInfo{
	{
		Kind:        model.KindClaudeCode,
		DisplayName: "Claude Code",
		ExeNames:    []string{"claude"},
		VersionArgs: []string{"--version"},
		Candidates:  claudeCodeCandidates,
		NewAdapter:  func() Adapter { return &ClaudeCode{} },
	},
	{
		Kind:        model.KindCodex,
		DisplayName: "Codex",
		ExeNames:    []string{"codex"},
		VersionArgs: []string{"--version"},
		Candidates:  codexCandidates,
		NewAdapter:  func() Adapter { return &Codex{} },
	},
}

// Kinds 返回全部登记的种类（按登记顺序）。
func Kinds() []KindInfo { return append([]KindInfo(nil), registry...) }

// SupportsSubagent 报告某种 agent 是否支持子 agent 配置。
func SupportsSubagent(k Kind) bool { return k.SupportsSubagent() }

// Lookup 按种类标识找登记项。
func Lookup(k Kind) (KindInfo, bool) {
	for _, ki := range registry {
		if ki.Kind == k {
			return ki, true
		}
	}
	return KindInfo{}, false
}

// NewAdapter 按种类构造适配器。
func NewAdapter(k Kind) (Adapter, bool) {
	ki, ok := Lookup(k)
	if !ok {
		return nil, false
	}
	return ki.NewAdapter(), true
}

// claudeCodeCandidates 是 Claude Code 的常见安装位置（plan.md 第 8 节）。
func claudeCodeCandidates() []string {
	return candidateDirs(
		`%APPDATA%\npm`, // Windows：npm -g
		"~/.local/bin",  // Unix 原生安装器
		"/usr/local/bin",
		"~/.npm-global/bin",
	)
}

// codexCandidates 是 Codex 的常见安装位置。
func codexCandidates() []string {
	return candidateDirs(
		`%APPDATA%\npm`,
		"/usr/local/bin",
		"~/.local/bin",
		"~/.npm-global/bin",
	)
}

// candidateDirs 展开环境变量与 ~，去掉空项，转成绝对路径。
func candidateDirs(dirs ...string) []string {
	out := make([]string, 0, len(dirs))
	for _, d := range dirs {
		d = ExpandPath(d)
		if d == "" {
			continue
		}
		if abs, err := filepath.Abs(d); err == nil {
			d = abs
		}
		out = append(out, d)
	}
	return out
}

// percentVar 匹配 %NAME%（只对像环境变量名的才展开，避免误伤路径里的 %）。
var percentVar = regexp.MustCompile(`%([A-Za-z_][A-Za-z0-9_]*)%`)

// ExpandPath 展开 %VAR%（Windows 写法，os.ExpandEnv 不认）、$VAR/${VAR} 与 ~。
func ExpandPath(p string) string {
	p = percentVar.ReplaceAllStringFunc(p, func(m string) string {
		if v, ok := os.LookupEnv(strings.Trim(m, "%")); ok {
			return v
		}
		return m
	})
	p = os.ExpandEnv(p)
	if strings.HasPrefix(p, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

// Install 是去重后的一个安装：主路径 + 同一安装的其他候选文件。
// Windows 上主路径优先取 .exe（能直接 CreateProcess），其次是 .cmd（要经 cmd.exe）。
type Install struct {
	// ExePath 是启动用的路径。
	ExePath string
	// All 是同一安装的全部候选文件（含 ExePath）。
	All []string
}

// groupInstalls 把一组存在的候选路径按「同一安装」去重，保持原有顺序。
func groupInstalls(existing []string) []Install {
	var out []Install
	for _, p := range existing {
		found := false
		for i := range out {
			if sameInstall(out[i].ExePath, p) {
				out[i].All = append(out[i].All, p)
				// .exe 优先于 .cmd/.ps1/无扩展名：更稳，不需要经 cmd.exe
				if preferExe(p, out[i].ExePath) {
					out[i].ExePath = p
				}
				found = true
				break
			}
		}
		if !found {
			out = append(out, Install{ExePath: p, All: []string{p}})
		}
	}
	return out
}

// preferExe 报告 a 是否应取代 b 成为启动路径。
func preferExe(a, b string) bool {
	return filepath.Ext(a) == ".exe" && filepath.Ext(b) != ".exe"
}
