package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workertools"
	"tgw/internal/workspace"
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
	// Status 是接口层应回的 HTTP 状态码；0 表示按惯例的 422（输入不合法）。只有「输入合法但与当前状态
	// 不符」的情形才用别的状态，例如策略摘要过期（409 policy_digest_mismatch）。
	Status int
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
// 带项目时（v0.3，FR-204）先解析项目：未显式给出的 cwd、agentId、priority 取项目配置，
// 再走下面同一套校验（项目目录被删、项目默认 agent 被停用时仍按原有规则拒绝）；
// 并在提示词末尾附加项目记忆摘要与工作区目录指引（FR-230）。不存在的项目被拒绝（project_not_found）。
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
	var proj *model.Project
	if out.ProjectID != nil {
		p, err := s.store.GetProject(ctx, *out.ProjectID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return out, submitErr("project_not_found", "项目（编号 %d）不存在", *out.ProjectID)
			}
			return out, err
		}
		proj = p
		// 未显式给出的才继承：显式值（含显式的空 agent）以使用者为先
		if strings.TrimSpace(out.Cwd) == "" {
			out.Cwd = p.Cwd
		}
		if out.AgentID == nil {
			out.AgentID = p.DefaultAgentID
		}
		if out.Priority == "" {
			out.Priority = p.DefaultPriority
		}
	}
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

	// 受管任务（OpenWorker）的执行策略（契约 10.7）：只有受管 agent 能带 execution，非受管带了一律拒绝；
	// 受管任务不带 execution 时用默认策略（工作根内可读、可写，每次写入都等人批准）。规范化后的策略
	// 放进 out.Execution，受理事务按它冻结策略与摘要。
	if prof.Kind == model.KindOpenWorker || out.Execution != nil {
		if prof.Kind != model.KindOpenWorker {
			return out, submitErr("execution_not_supported", "agent「%s」不是受管执行引擎（OpenWorker），不能指定执行策略", prof.Name)
		}
		if out.TaskKind == model.TaskKindSpecGen || out.TaskKind == model.TaskKindSpecRevise {
			if len(out.AttachmentIDs) > 0 || (out.Execution != nil && out.Execution.AllowKnowledge) {
				return out, submitErr("execution_invalid", "规范生成与修订不使用项目资料：请去掉附件与知识库开关")
			}
			dir, why := workertools.ValidateRelPath(out.SpecDir, false)
			if proj == nil || !sameDirectory(cwd, proj.Cwd) || why != "" || !strings.HasPrefix(dir, "specs/") || strings.Count(dir, "/") != 1 {
				return out, submitErr("execution_invalid", "受管规范只能写入本项目指定的 specs 子目录")
			}
			out.SpecDir = dir
			// 会话由提交事务核对上一任务的归属后继承；不向其他 agent 转交 SDK 会话。
			out.SessionID = nil
			out.DebugChecks = ""
			out.Execution = &model.ExecutionPolicy{WriteRoots: []string{dir}}
			change := model.ChangeCreate
			if out.TaskKind == model.TaskKindSpecRevise {
				change = model.ChangeEither
			}
			for _, name := range []string{"spec.md", "plan.md", "tasks.md"} {
				out.Execution.RequiredFiles = append(out.Execution.RequiredFiles, model.RequiredFile{Path: dir + "/" + name, Change: change})
			}
		}
		policy, err := workertools.NormalizePolicy(out.Execution)
		if err != nil {
			return out, submitErr("execution_invalid", "%s", err.Error())
		}
		out.Execution = &policy
		// 预授权调试检查（契约 11.1、11.2）：校验调试资格并把调试清单冻结进 out.DebugChecks。
		if len(policy.DebugCheckIDs) > 0 {
			manifest, err := s.buildDebugManifest(ctx, out)
			if err != nil {
				return out, err
			}
			raw, err := json.Marshal(manifest)
			if err != nil {
				return out, submitErr("execution_invalid", "调试清单无法冻结：%s", err.Error())
			}
			out.DebugChecks = string(raw)
		}
		// T511：普通受管任务的资料授权（附件逐项授权与项目/全局知识库）。规范任务不支持资料。
		if out.TaskKind != model.TaskKindSpecGen && out.TaskKind != model.TaskKindSpecRevise {
			if err := s.prepareManagedContext(ctx, proj, &out); err != nil {
				return out, err
			}
		} else {
			out.ContextPolicy, out.ContextDigest, out.ContextBindings, out.ContextEnabled = "", "", nil, false
			out.ContextPreview = nil
		}
	}

	// 规范生成/修订任务由 TGW 专用提示词驱动，不要求已有 spec.md，也不套普通开发任务的提示词模板。
	if out.TaskKind == model.TaskKindSpecGen || out.TaskKind == model.TaskKindSpecRevise {
		out.NoSpec = true
		out.SpecPath = nil
		if strings.TrimSpace(out.FullPrompt) == "" {
			out.FullPrompt = out.UserPrompt
		}
		return out, nil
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
	specPath := ""
	if out.SpecPath != nil {
		specPath = *out.SpecPath
	}
	userPrompt := out.UserPrompt
	if proj != nil && strings.TrimSpace(proj.DefaultPrompt) != "" {
		// 项目的默认补充提示词跟在任务描述之后（FR-202）：它是「这个项目都要遵守的要求」，不是任务本身
		userPrompt = strings.TrimSpace(out.UserPrompt) + "\n\n项目补充要求：\n" + strings.TrimSpace(proj.DefaultPrompt)
	}
	out.FullPrompt = BuildPrompt(settings.Schedule.PromptTemplate, userPrompt, specPath, out.NoSpec, hasSub)
	if proj != nil {
		out.FullPrompt += s.projectContext(proj)
	}
	return s.prepareAcceptance(ctx, out, proj)
}

// buildDebugManifest 校验调试资格并冻结调试清单（契约 11.1、11.2）。调试检查只对可信项目开放：预设取自任务
// 所属项目的验收配置；检查要读的固定文件与可变路径必须在策略的可读范围内（不能借检查扩大读权限）。
func (s *Scheduler) buildDebugManifest(ctx context.Context, in store.TaskInput) (*workertools.DebugManifest, error) {
	if in.ProjectID == nil {
		return nil, submitErr("execution_invalid", "调试检查只能在带项目的任务上使用：检查预设属于项目的验收配置")
	}
	config, err := s.store.AcceptanceConfig(ctx, *in.ProjectID)
	if err != nil {
		return nil, err
	}
	manifest, err := workertools.BuildDebugManifest(ctx, in.Cwd, config.Presets, in.Execution.DebugCheckIDs)
	if err != nil {
		return nil, submitErr("execution_invalid", "%s", err.Error())
	}
	for _, spec := range manifest.Checks {
		for _, p := range append(append([]string{}, spec.Mutable...), protectedPathsOf(spec)...) {
			if !workertools.InRoots(in.Execution.ReadRoots, p) {
				return nil, submitErr("execution_invalid", "检查 %q 要读的 %s 不在可读范围内", spec.ID, p)
			}
		}
	}
	return manifest, nil
}

func protectedPathsOf(spec workertools.CheckSpec) []string {
	out := make([]string, 0, len(spec.Protected))
	for _, p := range spec.Protected {
		out = append(out, p.Path)
	}
	return out
}

// 项目工作区环境变量的名字（FR-231）：启动项目任务的进程时注入，提示词的目录指引也引用它们，
// 让 agent 用环境变量取路径而不是把绝对路径写死在命令里。
const (
	// EnvProjectID 是任务所属项目的编号。
	EnvProjectID = "TGW_PROJECT_ID"
	// EnvProjectMemoryDir 是项目的记忆目录（文本会话记忆）。
	EnvProjectMemoryDir = "TGW_PROJECT_MEMORY_DIR"
	// EnvProjectRAGDir 是项目的本地知识库目录（只读参考资料）。
	EnvProjectRAGDir = "TGW_PROJECT_RAG_DIR"
	// EnvProjectTmpDir 是本次任务所属项目在 .tmp 下的目录（大文件与缓存）。
	EnvProjectTmpDir = "TGW_PROJECT_TMP_DIR"
)

// projectDirs 返回一个项目在工作区里的三个专属目录：记忆、知识库、临时。
// uuid 为空时是无项目任务，落在 _unassigned 下。
func projectDirs(l *workspace.Layout, uuid string) (memoryDir, ragDir, tmpDir string) {
	if uuid == "" {
		uuid = workspace.Unassigned
	}
	return filepath.Join(l.MemoryDir, uuid), filepath.Join(l.RAGDir, uuid), filepath.Join(l.CurrentTmpDir(), uuid)
}

// projectContext 生成带项目任务附加的两段上下文（FR-230）：① 精简版项目记忆摘要（上限 2000 字符）；
// ② 项目工作区目录指引（与注入的环境变量指向同一批目录）与知识库文档清单。
// 没有设置工作区布局（兼容模式 / v0.2 行为）时返回空串。
func (s *Scheduler) projectContext(p *model.Project) string {
	l := s.opts.Layout
	if l == nil {
		return ""
	}
	memoryDir, ragDir, tmpDir := projectDirs(l, p.UUID)
	var b strings.Builder
	b.WriteString("\n\n## 项目记忆\n\n")
	if sum := workspace.MemorySummary(l, p.UUID, workspace.DefaultMemorySummaryMax); sum != "" {
		b.WriteString("以下是本项目过往任务的结论摘要，供参考（可能已过时，以当前代码为准）：\n\n")
		b.WriteString(sum)
		b.WriteString("\n\n")
	}
	b.WriteString("本次任务的结论、决定与踩过的坑，请写入项目记忆目录（一个任务一个 Markdown 文件，" +
		"文件名用任务标题；需要长期记住的约定再追加到该目录的 MEMORY.md）。\n")
	b.WriteString("\n## 项目工作区\n\n")
	fmt.Fprintf(&b, "- 项目：%s（编号 %d）\n", p.Name, p.ID)
	fmt.Fprintf(&b, "- `%s=%s`：项目记忆目录，文本会话记忆放这里\n", EnvProjectMemoryDir, memoryDir)
	fmt.Fprintf(&b, "- `%s=%s`：本地知识库，只读参考资料\n", EnvProjectRAGDir, ragDir)
	fmt.Fprintf(&b, "- `%s=%s`：本次任务的临时目录，大图片、缓存与中间大文件放这里（会被清理，不要放要保留的东西）\n",
		EnvProjectTmpDir, tmpDir)
	ctx := context.Background()
	pid := p.ID
	for _, d := range docsOf(s.store.ListRAGDocuments(ctx, &pid)) {
		fmt.Fprintf(&b, "  - 知识库文档：%s（%s）\n", d.Title, d.FileName)
	}
	for _, d := range docsOf(s.store.ListRAGDocuments(ctx, nil)) {
		fmt.Fprintf(&b, "  - 全局知识库文档：%s（%s）\n", d.Title, d.FileName)
	}
	return b.String()
}

// docsOf 取出文档列表；读不到时当作没有（提示词里少一段清单，不影响受理）。
func docsOf(docs []*model.RAGDocument, _ error) []*model.RAGDocument { return docs }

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
