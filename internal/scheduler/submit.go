package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"tgw/internal/model"
	"tgw/internal/store"
)

// 本文件是「受理一个任务」之前的校验与组装（规格 US2、US5；contracts/dashboard-api.md 第 1.1 节）。
// 它在调度器的循环之外被接口层调用，只读数据库，不改任何状态；通过后把结果递交 Submit。
//
// 校验与提示词的组装放在调度器包里而不是接口层：命令行 tgw task submit 与看板走的是同一套规则，
// 而且这些规则值得有不经 HTTP 的单元测试（tasks.md T120、T157）。

// SpecLookup 是 FindSpec 的结论。
type SpecLookup int

const (
	// SpecMissing 表示工作目录下没有规格文档。
	SpecMissing SpecLookup = iota
	// SpecUnique 表示恰好一份。
	SpecUnique
	// SpecAmbiguous 表示有多份，需要使用者指定。
	SpecAmbiguous
)

// SubmitError 是受理被拒绝的原因。Code 是合同里的 error.code（contracts/dashboard-api.md 第 5 节），
// Extra 是随错误附带的数据（例如当前可用的 agent、规格文档的候选）。
type SubmitError struct {
	Code    string
	Message string
	Extra   map[string]any
}

func (e *SubmitError) Error() string { return e.Message }

// submitErr 构造一个带错误码的拒绝原因。
func submitErr(code, format string, args ...any) *SubmitError {
	return &SubmitError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// asSubmitErr 取出 err 里的拒绝原因与附带数据；不是 SubmitError 时返回 nil。
func asSubmitErr(err error) *SubmitError {
	var se *SubmitError
	if errors.As(err, &se) {
		return se
	}
	return nil
}

// FindSpec 在工作目录的 specs/ 下找规格文档（规格 FR-127、US5 场景 1 到 3；data-model 第 6 节：
// `specs/**/spec.md`）。返回「没有」「恰好一份」「多份」三种结论之一；多份时 candidates 是全部候选
// （绝对路径，升序）。只认文件名为 spec.md 的文件，不看内容。
func FindSpec(cwd string) (path string, candidates []string, kind SpecLookup, err error) {
	root := filepath.Join(cwd, "specs")
	if _, statErr := os.Stat(root); statErr != nil {
		if os.IsNotExist(statErr) {
			return "", nil, SpecMissing, nil
		}
		return "", nil, SpecMissing, statErr
	}
	// specs/ 下可能很深（多个特性目录各有自己的 spec.md），逐层找；跳过符号链接指向的目录外的内容
	// 交给 filepath.WalkDir 的默认行为（不跟随目录符号链接）。
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			// 单个目录读不了不影响其余候选：跳过它
			if d != nil && d.IsDir() {
				return nil
			}
			return nil
		}
		if d.IsDir() {
			// 隐藏目录与依赖目录不是规格文档所在的地方
			name := d.Name()
			if p != root && (strings.HasPrefix(name, ".") || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == "spec.md" {
			candidates = append(candidates, p)
		}
		return nil
	})
	if err != nil {
		return "", nil, SpecMissing, err
	}
	switch len(candidates) {
	case 0:
		return "", nil, SpecMissing, nil
	case 1:
		return candidates[0], candidates, SpecUnique, nil
	}
	sort.Strings(candidates)
	return "", candidates, SpecAmbiguous, nil
}

// SpecGuide 是没有规格文档时给使用者的引导（规格 FR-127；contracts/cli.md 第 4.1.1 节）。
// 指引里的斜杠命令是 spec kit 在 agent 里的用法；TGW 不替使用者生成规格文档。
const SpecGuide = `TGW 默认要求先有规格文档：agent 无人值守时，规格文档是它唯一的行为依据。
请先用 spec kit 在工作目录里生成（在你的 agent 里执行）：

  /speckit.specify 你要做的功能
  /speckit.plan
  /speckit.tasks

生成后重新提交。确定不需要规格文档，可以跳过它（命令行加 --no-spec，看板勾选「跳过规格文档」）；
任务会被标记，看板上有醒目提示。`

// PrepareSubmit 校验一个待受理的任务并组装完整提示词。不写库。
//
// 校验顺序与合同一致，先报最前面不满足的那一条：
//
//  1. 没有任何 agent 已启用 → no_agent_enabled
//  2. 指定的 agent 不存在或未启用 → agent_unavailable（附带当前可用的 agent）
//  3. cwd 不存在或不是目录 → cwd_invalid
//  4. prompt 去掉首尾空白后为空 → prompt_empty
//  5. 没有规格文档且未跳过 → spec_missing（附带引导）或 spec_ambiguous（附带候选）
//
// 通过时返回补全后的输入：cwd 规范化为绝对路径、priority 取默认值、agentID 是最终要用的 agent、
// full_prompt 已按模板生成并固定（FR-128 到 FR-130；修改模板只对之后受理的任务生效，FR-129）。
func (s *Scheduler) PrepareSubmit(ctx context.Context, in store.TaskInput) (store.TaskInput, error) {
	out := in
	if out.Priority == "" {
		out.Priority = model.DefaultTaskPriority
	}
	if !out.Priority.Valid() {
		return out, model.Invalid("优先级只能是 high、medium 或 low")
	}
	agents, err := s.store.ListAgents(ctx)
	if err != nil {
		return out, err
	}
	enabled := make([]*model.AgentProfile, 0, len(agents))
	for _, p := range agents {
		if p.Enabled {
			enabled = append(enabled, p)
		}
	}
	if len(enabled) == 0 {
		return out, submitErr("no_agent_enabled", "没有任何 agent 已启用。请先到看板的 agent 页扫描并启用一个 agent")
	}
	var prof *model.AgentProfile
	if out.AgentID != nil {
		for _, p := range enabled {
			if p.ID == *out.AgentID {
				prof = p
				break
			}
		}
		if prof == nil {
			return out, submitErr("agent_unavailable", "指定的 agent（编号 %d）不存在或未启用", *out.AgentID).
				with("agents", agentRefs(enabled))
		}
	} else {
		// 默认 agent：第一个已启用的（data-model 第 3.2 节）
		prof = enabled[0]
		out.AgentID = &prof.ID
	}

	cwd, err := model.NormalizeCwd(out.Cwd)
	if err != nil {
		return out, submitErr("cwd_invalid", "%s", err.Error())
	}
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		return out, submitErr("cwd_invalid", "工作目录「%s」不存在或不是目录", out.Cwd)
	}
	out.Cwd = cwd

	if strings.TrimSpace(out.UserPrompt) == "" {
		return out, submitErr("prompt_empty", "任务描述不能为空")
	}

	if out.NoSpec {
		out.SpecPath = nil
	} else if out.SpecPath != nil && strings.TrimSpace(*out.SpecPath) != "" {
		p, err := resolveSpec(cwd, *out.SpecPath)
		if err != nil {
			return out, err
		}
		out.SpecPath = &p
	} else {
		path, candidates, kind, err := FindSpec(cwd)
		switch {
		case err != nil:
			return out, err
		case kind == SpecMissing:
			return out, submitErr("spec_missing", "工作目录 %s 下没有找到规格文档（specs/*/spec.md）", cwd).
				with("guide", SpecGuide)
		case kind == SpecAmbiguous:
			return out, submitErr("spec_ambiguous", "工作目录 %s 下有多份规格文档，请指定用哪一份", cwd).
				with("candidates", candidates)
		}
		out.SpecPath = &path
	}

	// 模板取此刻设置里的值（FR-129）；子 agent 档是否配置决定 {{subagent}} 怎么展开（data-model 第 9 节）
	tiers, err := s.store.TiersOf(ctx, prof.ID)
	if err != nil {
		return out, err
	}
	hasSub := false
	for _, tr := range tiers {
		if tr.Tier == model.TierSubagent {
			hasSub = true
		}
	}
	settings, err := s.store.GetSettings(ctx)
	if err != nil {
		return out, err
	}
	template := model.ExpandSubagentPlaceholder(settings.Schedule.PromptTemplate, hasSub)
	// 使用者可能在模板或任务描述里粘贴了 Key：落库前掩码（FR-130、FR-137）
	template = model.MaskKeyInText(template)
	specPath := ""
	if out.SpecPath != nil {
		specPath = *out.SpecPath
	}
	out.FullPrompt = model.BuildFullPrompt(template, model.MaskKeyInText(out.UserPrompt), specPath, out.NoSpec)
	return out, nil
}

// resolveSpec 把使用者指定的规格文档路径解析成绝对路径，并确认它是一个存在的文件。
func resolveSpec(cwd, p string) (string, error) {
	p = strings.TrimSpace(p)
	if !filepath.IsAbs(p) {
		p = filepath.Join(cwd, p)
	}
	p = filepath.Clean(p)
	if st, err := os.Stat(p); err != nil || st.IsDir() {
		return "", submitErr("spec_missing", "指定的规格文档「%s」不存在", p)
	}
	return p, nil
}

// with 给拒绝原因附带一份数据。
func (e *SubmitError) with(key string, value any) *SubmitError {
	if e.Extra == nil {
		e.Extra = map[string]any{}
	}
	e.Extra[key] = value
	return e
}

// agentRef 是错误里附带的一个可用 agent。
type agentRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

func agentRefs(profs []*model.AgentProfile) []agentRef {
	out := make([]agentRef, 0, len(profs))
	for _, p := range profs {
		out = append(out, agentRef{ID: p.ID, Name: p.Name, Kind: string(p.Kind)})
	}
	return out
}
