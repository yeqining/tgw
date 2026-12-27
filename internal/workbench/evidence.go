package workbench

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"tgw/internal/model"
	"tgw/internal/store"
)

// 这里是侧车回调 TGW 的第二个无状态服务 evidence（contracts/workbench-api.md 第 3 节）：侧车按动作号来要某一类证据，
// TGW 只读、只算，返回脱敏的结果。额度判定需要的网关调用记录是 calls；项目资料（project）与冻结检查证据（check）
// 在 T733、T735 接通。检查结果不明时由工作台停在待核对，这里不重跑任何东西。

var executionID = regexp.MustCompile(`^ow-[A-Za-z0-9_.-]{1,120}(/[0-9]{1,9})?$`)

// EvidenceRequest 是侧车来要证据的请求。
type EvidenceRequest struct {
	// Kind 是证据类型：calls、project、check。
	Kind string `json:"kind"`
	// Action 是这次请求对应的动作号：只用于与侧车的动作记录对照，不参与判断。
	Action string `json:"action"`
	// Execution 是执行标识（任务号/轮次），calls 用。
	Execution string `json:"execution"`
	// Project 是旧的项目标识字段（项目 UUID 或数字编号），project 用；新请求优先用 projectId。
	Project string `json:"project"`
	// ProjectID 是项目编号（project 与 check 用）。
	ProjectID *int64 `json:"projectId,omitempty"`
	// TaskID 是任务号（ow- 前缀；project 与 check 用）。
	TaskID string `json:"taskId,omitempty"`
	// Query 是项目资料检索关键字（project 用）。
	Query string `json:"query,omitempty"`
	// Limit 是项目资料检索条数上限（project 用，默认 5，最多 20）。
	Limit int `json:"limit,omitempty"`
	// PresetIDs 是选定的检查预设编号（check 用；省略时取项目默认方案或全部未停用的预设）。
	PresetIDs []string `json:"presetIds,omitempty"`
	// Cwd 是检查目录（check 用；必须是项目记录里的工作目录）。
	Cwd string `json:"cwd,omitempty"`
	// ExpectedDigest 是预期的目录摘要（check 用；与当前摘要不符返回 409 digest_mismatch）。
	ExpectedDigest string `json:"expectedDigest,omitempty"`
	// Rerun 标记这是一次仅重检（check 用）：只记录在结果里，不启动模型，也不改变行为。
	Rerun bool `json:"rerun,omitempty"`
}

// AttemptEvidence 是一次上游尝试的结果。
type AttemptEvidence struct {
	Seq         int64  `json:"seq"`
	Upstream    string `json:"upstream"`
	Model       string `json:"model"`
	StartedAt   int64  `json:"startedAt"`
	FinishedAt  int64  `json:"finishedAt"`
	Outcome     string `json:"outcome"`
	HTTPStatus  *int   `json:"httpStatus"`
	RoutingHint string `json:"routingReason,omitempty"`
}

// CallEvidence 是一条模型调用的计量与结果：没有请求与响应内容，也没有 Key。
type CallEvidence struct {
	RequestID        string            `json:"requestId"`
	StartedAt        int64             `json:"startedAt"`
	FinishedAt       int64             `json:"finishedAt"`
	Model            string            `json:"model"`
	Protocol         string            `json:"protocol"`
	Outcome          string            `json:"outcome"`
	HTTPStatus       int               `json:"httpStatus"`
	ErrorCode        string            `json:"errorCode"`
	ErrorHint        string            `json:"errorHint"`
	InputTokens      *int64            `json:"inputTokens"`
	OutputTokens     *int64            `json:"outputTokens"`
	CacheReadTokens  *int64            `json:"cacheReadTokens"`
	CacheWriteTokens *int64            `json:"cacheWriteTokens"`
	Attempts         []AttemptEvidence `json:"attempts"`
}

// QuotaEvidence 是按最近一条模型调用得出的额度证据，判定口径沿用 002（scheduler/classify.go）。
type QuotaEvidence struct {
	Exhausted bool   `json:"exhausted"`
	Kind      string `json:"kind,omitempty"` // key_threshold、no_upstream、upstream_quota
	Since     int64  `json:"since,omitempty"`
}

// EvidenceResult 是某一类证据的脱敏结果。
type EvidenceResult struct {
	Kind      string         `json:"kind"`
	Action    string         `json:"action,omitempty"`
	Execution string         `json:"execution,omitempty"`
	Calls     []CallEvidence `json:"calls"`
	Quota     QuotaEvidence  `json:"quota"`
}

// evidence 分发一类证据。只读：TGW 不据此改任何任务的状态，也不记得这次请求。
func evidence(ctx context.Context, svc Service, req *EvidenceRequest) (any, *Error) {
	if req.Action == "" || len(req.Action) > 128 {
		return nil, coded(CodeInvalidRequest, "需要动作号 action")
	}
	switch req.Kind {
	case "calls":
		// 旧任务的执行标识不查询：只认本工作台的 ow- 前缀。
		if !executionID.MatchString(req.Execution) {
			return nil, coded(CodeNotFound, "执行标识不是本工作台的：%q", req.Execution)
		}
		if svc.Calls == nil {
			return nil, coded(CodeNotWired, "网关调用记录还没有接通")
		}
		calls, err := svc.Calls(ctx, req.Execution)
		if err != nil {
			return nil, coded(CodeInternal, "读不到网关的调用记录")
		}
		return &EvidenceResult{Kind: "calls", Action: req.Action, Execution: req.Execution,
			Calls: callEvidence(calls), Quota: quotaEvidence(calls)}, nil
	case "check":
		if svc.Check == nil {
			return nil, coded(CodeNotWired, "冻结检查证据还没有接通")
		}
		return checkEvidence(ctx, svc.Check, req)
	case "project":
		if svc.Project == nil {
			return nil, coded(CodeNotWired, "项目资料证据还没有接通")
		}
		return projectEvidence(ctx, svc.Project, req)
	}
	return nil, coded(CodeInvalidRequest, "未知的证据类型：%q", req.Kind)
}

// ProjectService 是项目资料证据（kind:"project"，008 T736）需要的只读依赖，由 cmd/tgw 装配。
// 函数为 nil 时相应来源记入 degraded（或整类回答 501 not_wired）。
type ProjectService struct {
	// Project 按项目编号读项目。
	Project func(ctx context.Context, id int64) (*model.Project, error)
	// ProjectByUUID 按项目 UUID 读项目（兼容旧请求字段 project）。
	ProjectByUUID func(ctx context.Context, uuid string) (*model.Project, error)
	// TaskProject 按任务号查所属项目（请求只给任务执行标识时用，并核对跨项目请求）。
	TaskProject func(ctx context.Context, taskID string) (int64, *Error)
	// MemoryIndex 读项目的 MEMORY.md（workspace.ReadMemoryIndex，已脱敏）。
	MemoryIndex func(ctx context.Context, projectUUID string) (string, error)
	// TaskMemoryList 列出项目已归档的任务记忆文件名（workspace.ListTaskMemoryInfos 的名字）。
	TaskMemoryList func(ctx context.Context, projectUUID string) ([]string, error)
	// TaskMemoryRead 读一份任务记忆正文（workspace.ReadTaskMemory）。
	TaskMemoryRead func(ctx context.Context, projectUUID, name string) (string, error)
	// AcceptanceStatus 读旧任务的验收状态（known=false 表示没有验收记录）。
	AcceptanceStatus func(ctx context.Context, taskID int64) (status string, known bool, err error)
	// SearchRAG 在项目知识库里检索（store.SearchRAG，只查本项目，不含全局库与其他项目）。
	SearchRAG func(ctx context.Context, projectID int64, query string, limit int) ([]*model.RAGSearchHit, error)
}

// ProjectTaskMemory 是一条已归档且通过筛选的任务记忆（只含完成并验收通过的来源）。
type ProjectTaskMemory struct {
	TaskID   int64  `json:"taskId"`
	Name     string `json:"name"`
	State    string `json:"state"`
	Content  string `json:"content"`
	Source   string `json:"source"`   // memory-archive
	Verified bool   `json:"verified"` // 已验收/已归档来源才为真
}

// ProjectMemoryEvidence 是脱敏后的项目记忆：过滤后的长期记忆索引、精简摘要与已验收的归档任务。
type ProjectMemoryEvidence struct {
	Index   string              `json:"index"`
	Summary string              `json:"summary"`
	Tasks   []ProjectTaskMemory `json:"tasks"`
}

// ProjectSnippet 是一条项目知识库检索片段（来源可追到文档，不是已验证结论）。
type ProjectSnippet struct {
	Source   string `json:"source"` // rag
	DocID    int64  `json:"docId"`
	Title    string `json:"title"`
	Snippet  string `json:"snippet"`
	Rank     int    `json:"rank"`
	Verified bool   `json:"verified"` // 知识库文档只是参考资料，不作为已验证结论
}

// ProjectEvidenceResult 是 kind:"project" 的脱敏结果：带来源与降级标记，不含凭据明文，不跨项目。
type ProjectEvidenceResult struct {
	Kind      string                `json:"kind"`
	Action    string                `json:"action"`
	Execution string                `json:"execution,omitempty"`
	ProjectID int64                 `json:"projectId"`
	TaskID    string                `json:"taskId,omitempty"`
	Query     string                `json:"query,omitempty"`
	Memory    ProjectMemoryEvidence `json:"memory"`
	Snippets  []ProjectSnippet      `json:"snippets"`
	Degraded  []string              `json:"degraded"`
}

const (
	maxProjectQueryRunes   = 500
	defaultProjectLimit    = 5
	maxProjectLimit        = 20
	maxProjectMemoryTasks  = 5
	maxProjectIndexRunes   = 4000
	maxProjectTaskRunes    = 4000
	maxProjectSummaryRunes = 2000
	maxProjectSnippetRunes = 1000
)

var (
	// secretsLike 把像凭据的串（sk-...、Bearer 令牌等）在返回前掩码；TGW 对外 Key 另由 model.MaskKeyInText 处理。
	secretKeyRe   = regexp.MustCompile(`sk-[A-Za-z0-9_-]{16,}`)
	bearerTokenRe = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{8,}`)
	// taskMemoryName 匹配归档任务记忆文件名 task-<id>.md。
	taskMemoryName = regexp.MustCompile(`^task-([0-9]{1,18})\.md$`)
	// memoryLink 匹配 MEMORY.md 里追加的历史任务索引行。
	memoryLink = regexp.MustCompile(`\(tasks/task-([0-9]{1,18})\.md\)`)
	// archiveStateLine 匹配归档正文里的「- 状态：<state>」行。
	archiveStateLine = regexp.MustCompile(`(?m)^-\s*状态：\s*([A-Za-z0-9_-]+)\s*$`)
	// archiveTitleLine 匹配归档正文第一行「# 任务 <id>：<title>」。
	archiveTitleLine = regexp.MustCompile(`^#\s*任务\s*[0-9]+\s*[：:]\s*(.+)$`)
)

// redactEvidenceText 对即将返回给侧车的文本做脱敏：先掩掉 TGW 对外 Key，再掩掉形似其它凭据的串。
func redactEvidenceText(s string) string {
	s = model.MaskKeyInText(s)
	s = secretKeyRe.ReplaceAllStringFunc(s, func(key string) string {
		if len(key) < 12 {
			return "…"
		}
		return key[:7] + "…" + key[len(key)-4:]
	})
	s = bearerTokenRe.ReplaceAllString(s, "Bearer …")
	return s
}

// clipRunes 按字符数截断文本。
func clipRunes(s string, max int) string {
	r := []rune(s)
	if max <= 0 || len(r) <= max {
		return s
	}
	return string(r[:max])
}

// projectEvidence 处理 kind:"project"：请求 {kind:"project", action, execution?/taskId?, projectId?, project?,
// query?, limit?}。只读项目记忆与项目知识库，返回脱敏片段、来源与降级标记；不跨项目，不写任何状态。
func projectEvidence(ctx context.Context, svc *ProjectService, req *EvidenceRequest) (*ProjectEvidenceResult, *Error) {
	if svc.Project == nil {
		return nil, coded(CodeNotWired, "项目读取还没有接通")
	}
	query := strings.TrimSpace(req.Query)
	if len([]rune(query)) > maxProjectQueryRunes {
		return nil, coded(CodeInvalidRequest, "query 过长（最多 %d 个字符）", maxProjectQueryRunes)
	}
	limit := req.Limit
	if limit == 0 {
		limit = defaultProjectLimit
	}
	if limit < 1 || limit > maxProjectLimit {
		return nil, coded(CodeInvalidRequest, "limit 需要在 1 到 %d 之间", maxProjectLimit)
	}
	// 任务号（显式 taskId 或从执行标识 ow-<任务号>/<轮次> 推出）。
	taskID := strings.TrimSpace(req.TaskID)
	if taskID != "" && !owTaskID.MatchString(taskID) {
		return nil, coded(CodeNotFound, "任务不存在：任务号需要 ow- 前缀")
	}
	if req.Execution != "" {
		if !executionID.MatchString(req.Execution) {
			return nil, coded(CodeNotFound, "执行标识不是本工作台的：%q", req.Execution)
		}
		if id := taskIDOfExecution(req.Execution); taskID == "" {
			taskID = id
		} else if id != taskID {
			return nil, coded(CodeInvalidRequest, "taskId 与执行标识不一致")
		}
	}
	// 项目：projectId 优先；其次旧的 project 字段（数字编号或 UUID）；再次按任务归属查询。
	var project *model.Project
	if req.ProjectID != nil {
		if *req.ProjectID <= 0 {
			return nil, coded(CodeInvalidRequest, "projectId 无效")
		}
		p, err := svc.Project(ctx, *req.ProjectID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && p == nil) {
			return nil, coded(CodeNotFound, "项目不存在：%d", *req.ProjectID)
		}
		if err != nil {
			return nil, coded(CodeInternal, "读取项目失败")
		}
		project = p
	} else if raw := strings.TrimSpace(req.Project); raw != "" {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
			p, err := svc.Project(ctx, id)
			if errors.Is(err, store.ErrNotFound) || (err == nil && p == nil) {
				return nil, coded(CodeNotFound, "项目不存在：%d", id)
			}
			if err != nil {
				return nil, coded(CodeInternal, "读取项目失败")
			}
			project = p
		} else {
			if svc.ProjectByUUID == nil {
				return nil, coded(CodeNotWired, "按项目标识查找项目还没有接通")
			}
			p, err := svc.ProjectByUUID(ctx, raw)
			if errors.Is(err, store.ErrNotFound) || (err == nil && p == nil) {
				return nil, coded(CodeNotFound, "项目不存在：%s", raw)
			}
			if err != nil {
				return nil, coded(CodeInternal, "读取项目失败")
			}
			project = p
		}
	} else if taskID != "" {
		if svc.TaskProject == nil {
			return nil, coded(CodeNotWired, "按任务查找项目还没有接通：请随请求带 projectId")
		}
		id, reason := svc.TaskProject(ctx, taskID)
		if reason != nil {
			return nil, reason
		}
		p, err := svc.Project(ctx, id)
		if errors.Is(err, store.ErrNotFound) || (err == nil && p == nil) {
			return nil, coded(CodeNotFound, "项目不存在：%d", id)
		}
		if err != nil {
			return nil, coded(CodeInternal, "读取项目失败")
		}
		project = p
	} else {
		return nil, coded(CodeInvalidRequest, "需要项目：projectId、project 或任务执行标识")
	}
	// 同时给出任务与项目时核对归属（不跨项目）；无法核对时明确拒绝。
	if taskID != "" && (req.ProjectID != nil || strings.TrimSpace(req.Project) != "") {
		if svc.TaskProject == nil {
			return nil, coded(CodeNotWired, "核对任务所属项目还没有接通：请不带任务标识，或装配任务归属查询")
		}
		id, reason := svc.TaskProject(ctx, taskID)
		if reason != nil {
			return nil, reason
		}
		if id != project.ID {
			return nil, coded(CodeForbidden, "任务 %s 不属于项目 %s", taskID, project.Name)
		}
	}

	result := &ProjectEvidenceResult{Kind: "project", Action: req.Action, Execution: req.Execution,
		ProjectID: project.ID, TaskID: taskID, Query: query,
		Memory: ProjectMemoryEvidence{Tasks: []ProjectTaskMemory{}}, Snippets: []ProjectSnippet{}, Degraded: []string{}}

	// 项目记忆：只保留完成且通过验收（有验收记录时必须是 passed）的归档任务；其余任务与索引行过滤掉。
	readMemory := svc.MemoryIndex != nil && svc.TaskMemoryList != nil && svc.TaskMemoryRead != nil
	if !readMemory {
		result.Degraded = append(result.Degraded, "memory_unavailable")
	} else {
		index, idxErr := svc.MemoryIndex(ctx, project.UUID)
		names, listErr := svc.TaskMemoryList(ctx, project.UUID)
		if idxErr != nil || listErr != nil {
			result.Degraded = append(result.Degraded, "memory_unavailable")
		} else {
			included := map[int64]bool{}
			tasks := []ProjectTaskMemory{}
			for _, name := range sortTaskMemoryNames(names) {
				m := taskMemoryName.FindStringSubmatch(name)
				if m == nil {
					continue
				}
				id, err := strconv.ParseInt(m[1], 10, 64)
				if err != nil || id <= 0 {
					continue
				}
				content, err := svc.TaskMemoryRead(ctx, project.UUID, name)
				if err != nil {
					continue
				}
				state := ""
				if sm := archiveStateLine.FindStringSubmatch(content); sm != nil {
					state = strings.ToLower(sm[1])
				}
				if state != "done" {
					continue // 失败、取消或状态不明的归档不是已验证结论
				}
				if svc.AcceptanceStatus != nil {
					status, known, err := svc.AcceptanceStatus(ctx, id)
					if err != nil {
						// 读不到验收状态时按未确认处理，并标明降级。
						result.Degraded = appendUnique(result.Degraded, "acceptance_status_unavailable")
						continue
					}
					if known && status != "passed" {
						continue // 有待验收、退回或异常验收记录的任务成果不注入
					}
				}
				if len(tasks) >= maxProjectMemoryTasks {
					continue
				}
				included[id] = true
				tasks = append(tasks, ProjectTaskMemory{TaskID: id, Name: name, State: state,
					Content: clipRunes(redactEvidenceText(content), maxProjectTaskRunes),
					Source:  "memory-archive", Verified: true})
			}
			filtered := filterMemoryIndex(index, included)
			result.Memory.Index = clipRunes(redactEvidenceText(filtered), maxProjectIndexRunes)
			result.Memory.Summary = clipRunes(redactEvidenceText(buildProjectSummary(filtered, tasks)), maxProjectSummaryRunes)
			result.Memory.Tasks = tasks
		}
	}

	// 项目知识库：只查本项目文档（不含全局库与其他项目），来源可追到文档；知识库是参考资料，不作为已验证结论。
	if query != "" {
		if svc.SearchRAG == nil {
			result.Degraded = appendUnique(result.Degraded, "rag_unavailable")
		} else {
			hits, err := svc.SearchRAG(ctx, project.ID, query, limit)
			if err != nil {
				result.Degraded = appendUnique(result.Degraded, "rag_unavailable")
			} else {
				for _, h := range hits {
					if h == nil || h.Doc == nil || h.Doc.ProjectID == nil || *h.Doc.ProjectID != project.ID {
						continue // 不得跨项目（全局库与别项目文档一律不返回）
					}
					result.Snippets = append(result.Snippets, ProjectSnippet{
						Source: "rag", DocID: h.Doc.ID,
						Title:   clipRunes(redactEvidenceText(h.Doc.Title), 200),
						Snippet: clipRunes(redactEvidenceText(h.Snippet), maxProjectSnippetRunes),
						Rank:    h.Rank, Verified: false,
					})
				}
			}
		}
	}
	return result, nil
}

func appendUnique(list []string, item string) []string {
	for _, s := range list {
		if s == item {
			return list
		}
	}
	return append(list, item)
}

// sortTaskMemoryNames 按任务号倒序排列归档文件名（最近的在前；不能按字符串排，task-10 会排在 task-2 前）。
func sortTaskMemoryNames(names []string) []string {
	out := append([]string(nil), names...)
	sort.SliceStable(out, func(i, j int) bool {
		mi, mj := taskMemoryName.FindStringSubmatch(out[i]), taskMemoryName.FindStringSubmatch(out[j])
		if mi == nil || mj == nil {
			return out[i] < out[j]
		}
		a, _ := strconv.ParseInt(mi[1], 10, 64)
		b, _ := strconv.ParseInt(mj[1], 10, 64)
		return a > b
	})
	return out
}

// filterMemoryIndex 从 MEMORY.md 里去掉指向未纳入（未完成或未验收）任务的索引行，保留使用者写的长期记忆。
func filterMemoryIndex(index string, included map[int64]bool) string {
	if strings.TrimSpace(index) == "" {
		return ""
	}
	lines := strings.Split(index, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if m := memoryLink.FindStringSubmatch(line); m != nil {
			id, _ := strconv.ParseInt(m[1], 10, 64)
			if !included[id] {
				continue
			}
		}
		out = append(out, line)
	}
	// 去掉过滤后末尾多出的空行。
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}

// buildProjectSummary 拼出过滤后的精简项目记忆：长期记忆索引 + 已验收归档任务的标题。
func buildProjectSummary(index string, tasks []ProjectTaskMemory) string {
	var b strings.Builder
	if s := strings.TrimSpace(index); s != "" {
		b.WriteString(s)
	}
	if len(tasks) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("已归档并通过验收的任务：")
		for i, t := range tasks {
			if i > 0 {
				b.WriteString("；")
			}
			title := ""
			if tm := archiveTitleLine.FindStringSubmatch(strings.SplitN(t.Content, "\n", 2)[0]); tm != nil {
				title = strings.TrimSpace(tm[1])
			}
			if title == "" {
				title = t.Name
			}
			b.WriteString("任务 " + strconv.FormatInt(t.TaskID, 10) + " " + title)
		}
	}
	return b.String()
}

func callEvidence(calls []*model.Call) []CallEvidence {
	out := make([]CallEvidence, 0, len(calls))
	for _, c := range calls {
		e := CallEvidence{
			RequestID: c.RequestID, StartedAt: c.StartedAt, FinishedAt: c.FinishedAt,
			Model: c.ModelName, Protocol: string(c.InboundProtocol), Outcome: string(c.Outcome),
			HTTPStatus: c.HTTPStatus, ErrorCode: c.ErrorCode, ErrorHint: clip(c.ErrorHint, 512),
			InputTokens: c.InputTokens, OutputTokens: c.OutputTokens,
			CacheReadTokens: c.CacheReadTokens, CacheWriteTokens: c.CacheWriteTokens,
			Attempts: []AttemptEvidence{},
		}
		for _, a := range c.Attempts {
			e.Attempts = append(e.Attempts, AttemptEvidence{
				Seq: a.Seq, Upstream: a.UpstreamName, Model: a.UpstreamModel, StartedAt: a.StartedAt, FinishedAt: a.FinishedAt,
				Outcome: string(a.Outcome), HTTPStatus: a.HTTPStatus, RoutingHint: clip(a.RoutingReason, 128),
			})
		}
		out = append(out, e)
	}
	return out
}

// quotaEvidence 按开始时间最晚的一条模型调用判断额度是否耗尽。模型调用是三个推理端点上的调用
// （/v1/messages、/v1/chat/completions、/v1/responses）。失败只有在每次尝试都是限流或配额用完时才算额度问题——
// 没有尝试的失败无法证明是额度问题。
func quotaEvidence(calls []*model.Call) QuotaEvidence {
	var last *model.Call
	for _, c := range calls {
		switch c.InboundProtocol {
		case model.ProtocolAnthropic, model.ProtocolOpenAI, model.ProtocolResponses:
			if last == nil || c.StartedAt >= last.StartedAt {
				last = c
			}
		}
	}
	if last == nil {
		return QuotaEvidence{}
	}
	q := QuotaEvidence{Since: last.StartedAt}
	switch last.Outcome {
	case model.OutcomeRejectedThreshold:
		q.Exhausted, q.Kind = true, "key_threshold"
	case model.OutcomeUnavailable:
		q.Exhausted, q.Kind = true, "no_upstream"
	case model.OutcomeFailed:
		if allQuotaAttempts(last) {
			q.Exhausted, q.Kind = true, "upstream_quota"
		}
	}
	return q
}

func allQuotaAttempts(c *model.Call) bool {
	if len(c.Attempts) == 0 {
		return false
	}
	for _, a := range c.Attempts {
		if a.Outcome != model.AttemptRateLimited && a.Outcome != model.AttemptQuotaExhausted {
			return false
		}
	}
	return true
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
