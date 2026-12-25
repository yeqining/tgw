package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"tgw/internal/model"
	"tgw/internal/scheduler"
	"tgw/internal/store"
	"tgw/internal/workertools"
)

// 本文件是任务的提交与操作接口（tasks.md T126、T149；contracts/dashboard-api.md 第 0、1.1、1.5 节）。
//
// 写操作「受理而非完成」：变更递交调度器后返回 202，响应体是该任务此刻的状态。调度器在同一个进程里，
// 递交后等它处理完再回应（通常在毫秒内），所以响应几乎总是已经反映了这次操作；但调用方不应依赖这一点。
// 递交本身被拒绝（任务不存在、当前状态不允许、校验不通过）时同步返回 4xx，不返回 202。

// errSchedulerOff 是调度器未运行时的错误（命令行子命令启动时不会出现；留作防御）。
func errSchedulerOff() error {
	return coded(http.StatusServiceUnavailable, "scheduler_unavailable", "任务调度器没有运行，无法受理任务")
}

// submitReq 是 POST /api/tasks 的请求体（contracts 1.1 节；v0.3 扩展 projectId 与 attachmentIds）。
type submitReq struct {
	DraftID           *int64                `json:"draftId"`
	Acceptance        *model.AcceptancePlan `json:"acceptance"`
	RequireAcceptance bool                  `json:"requireAcceptance"`
	Cwd               string                `json:"cwd"`
	Prompt            string                `json:"prompt"`
	Priority          model.TaskPriority    `json:"priority"`
	AgentID           *int64                `json:"agentId"`
	SpecPath          string                `json:"specPath"`
	NoSpec            bool                  `json:"noSpec"`
	Title             string                `json:"title"`
	ProjectID         *int64                `json:"projectId"`
	AttachmentIDs     []int64               `json:"attachmentIds"`
	// Execution 与 PolicyDigest 是受管任务（OpenWorker）的执行策略与预览拿到的摘要（006 契约 10.7、10.12）。
	Execution    *model.ExecutionPolicy `json:"execution"`
	PolicyDigest string                 `json:"policyDigest"`
}

// finalAgentManaged 报告一个提交解析出的最终 agent 是不是受管引擎（OpenWorker）。
// 口径与 PrepareSubmit 一致：显式 agentId > 项目默认 agent > 第一个已启用 agent。
func (a *API) finalAgentManaged(ctx context.Context, agentID *int64, projectID *int64) bool {
	var id int64
	switch {
	case agentID != nil && *agentID > 0:
		id = *agentID
	case projectID != nil && *projectID > 0:
		if p, err := a.Store.GetProject(ctx, *projectID); err == nil && p.DefaultAgentID != nil {
			id = *p.DefaultAgentID
		}
	}
	if id == 0 {
		if list, err := a.Store.ListAgents(ctx); err == nil {
			for _, p := range list {
				if p.Enabled {
					id = p.ID
					break
				}
			}
		}
	}
	if id == 0 {
		return false
	}
	prof, err := a.Store.GetAgent(ctx, id)
	return err == nil && prof != nil && prof.Kind == model.KindOpenWorker
}

// createTask 处理 POST /api/tasks：校验 → 组装完整提示词 → 递交调度器 → 202。
func (a *API) createTask(w http.ResponseWriter, r *http.Request) {
	req, ok := decode[submitReq](w, r)
	if !ok {
		return
	}
	if a.Scheduler == nil {
		fail(w, errSchedulerOff())
		return
	}
	if req.DraftID != nil {
		fail(w, model.Invalid("请用项目草稿调度接口转正"))
		return
	}
	ctx := r.Context()
	managed := a.finalAgentManaged(ctx, req.AgentID, req.ProjectID)
	prompt := req.Prompt
	var atts []*model.TaskAttachment
	if !managed && len(req.AttachmentIDs) > 0 {
		// 旧 agent 沿用 003 的附件路径注入；受管任务不把路径写进提示词，资料授权只来自逐项选择。
		seen := map[int64]bool{}
		for _, id := range req.AttachmentIDs {
			if id <= 0 || seen[id] {
				continue
			}
			seen[id] = true
			att, err := a.Store.GetAttachment(ctx, id)
			if err != nil {
				fail(w, err)
				return
			}
			atts = append(atts, att)
		}
		prompt = appendAttachmentsToPrompt(prompt, atts, a.Layout)
	}
	var projID *int64
	if req.ProjectID != nil && *req.ProjectID > 0 {
		projID = req.ProjectID
	}
	var attachmentIDs []int64
	if managed {
		attachmentIDs = req.AttachmentIDs
	}
	task, err := a.SubmitTask(ctx, store.TaskInput{
		Acceptance: req.Acceptance, RequireAcceptance: req.RequireAcceptance, Cwd: req.Cwd, Priority: req.Priority, AgentID: req.AgentID,
		UserPrompt: prompt, NoSpec: req.NoSpec, ProjectID: projID, AttachmentIDs: attachmentIDs,
		Execution: req.Execution, PolicyDigest: req.PolicyDigest,
	}, req.SpecPath)
	if err != nil {
		fail(w, err)
		return
	}
	for _, att := range atts {
		_ = a.Store.AttachToTask(ctx, att.ID, task.ID)
	}
	if projID != nil {
		a.NotifyProjects()
	}
	writeJSON(w, http.StatusAccepted, a.taskView(ctx, task))
}

// previewTask 处理 POST /api/tasks/preview（006 契约 10.12）：只读解析与 POST /api/tasks 相同的请求体，
// 回显解析后的 agent、执行策略、默认预算、策略摘要与提示。不写任何东西——这里调用的 PrepareSubmit 只读库。
func (a *API) previewTask(w http.ResponseWriter, r *http.Request) {
	req, ok := decode[submitReq](w, r)
	if !ok {
		return
	}
	if a.Scheduler == nil {
		fail(w, errSchedulerOff())
		return
	}
	ctx := r.Context()
	var projID *int64
	if req.ProjectID != nil && *req.ProjectID > 0 {
		projID = req.ProjectID
	}
	in := store.TaskInput{
		Acceptance: req.Acceptance, RequireAcceptance: req.RequireAcceptance, Cwd: req.Cwd, Priority: req.Priority, AgentID: req.AgentID,
		UserPrompt: req.Prompt, NoSpec: req.NoSpec, ProjectID: projID, Execution: req.Execution,
		AttachmentIDs: req.AttachmentIDs,
	}
	if strings.TrimSpace(req.SpecPath) != "" {
		p := req.SpecPath
		in.SpecPath = &p
	}
	var prepared store.TaskInput
	var dependsOn []int64
	var err error
	if req.DraftID != nil {
		prepared, dependsOn, err = a.previewDraft(ctx, req)
	} else {
		prepared, err = a.Scheduler.PrepareSubmit(ctx, in)
	}
	if err != nil {
		fail(w, err)
		return
	}
	agentID := int64(0)
	if prepared.AgentID != nil {
		agentID = *prepared.AgentID
	}
	out := map[string]any{
		"agentId": agentID, "source": "api", "acceptance": prepared.Acceptance,
		"execution": nil, "budget": map[string]any{"model": 32, "tool": 64, "debug": 3},
		"policyDigest": "", "warnings": []string{},
	}
	var contextInfo *model.ContextPreview
	if len(prepared.ContextPreview) > 0 {
		var cp model.ContextPreview
		if json.Unmarshal(prepared.ContextPreview, &cp) == nil {
			contextInfo = &cp
		}
	}
	if contextInfo == nil {
		empty := model.EmptyContextPreview()
		contextInfo = &empty
	}
	out["context"] = contextInfo
	if prepared.Execution != nil {
		p := *prepared.Execution
		text, digest := p.CanonicalJSON()
		out["execution"] = json.RawMessage(text)
		if prepared.ContextDigest != "" {
			digest = model.ContextSubmitDigest(digest, prepared.ContextDigest)
		}
		out["policyDigest"] = digest
		warnings := []string{}
		if len(p.CreateRoots) == 0 {
			warnings = append(warnings, "未预授权新建：每次写入都要等人批准")
		}
		if len(p.ModifyRoots) == 0 {
			warnings = append(warnings, "未预授权修改：每次写入都要等人批准")
		}
		if len(p.WriteRoots) == 0 {
			warnings = append(warnings, "可写范围为空：任何写入都会被拒绝")
		}
		if contextInfo.Knowledge.Enabled {
			if contextInfo.Knowledge.Embedding == nil {
				warnings = append(warnings, "未配置嵌入服务：知识库检索只使用本地关键词")
			}
			warnings = append(warnings, "资料查询词可能发送到已配置的嵌入服务，查询词与候选片段可能发送到重排服务；工具结果会经 TGW 发送到推理上游")
		}
		out["warnings"] = warnings
	}
	if req.DraftID != nil {
		out["source"] = "draft"
		out["dependsOn"] = dependsOn
		if prepared.Execution != nil {
			out["policyDigest"] = prepared.PolicyDigest
		}
	}
	// 预授权的调试检查逐项展示（契约 11.2）：提交前必须让提交者看到每一项将运行什么。
	out["debugChecks"] = []map[string]any{}
	if manifest, err := workertools.ParseDebugManifest(prepared.DebugChecks); err == nil && manifest != nil {
		checks := make([]map[string]any, 0, len(manifest.Checks))
		for _, c := range manifest.Checks {
			protected := make([]string, 0, len(c.Protected))
			for _, pp := range c.Protected {
				protected = append(protected, pp.Path)
			}
			timeout := c.TimeoutSec
			if timeout == 0 {
				timeout = workertools.DefaultCheckTimeoutSec
			}
			checks = append(checks, map[string]any{
				"id": c.ID, "name": c.Name, "program": c.Program, "programDigest": c.ProgramDigest,
				"args": nonNilStrings(c.Args), "timeoutSec": timeout, "report": c.Report,
				"definitionDigest": c.DefinitionDigest, "protected": protected, "mutable": nonNilStrings(c.Mutable),
			})
		}
		out["debugChecks"] = checks
		if len(checks) > 0 {
			warnings, _ := out["warnings"].([]string)
			out["warnings"] = append(append([]string{}, warnings...),
				"检查以 TGW 当前用户权限运行；可变路径里的项目代码即使由模型生成也会在检查时执行")
		}
	}
	// 正式验收里带可变路径的预设会在验收时执行项目代码（契约 11.5）：提交前给出同样的风险提示。
	if len(prepared.Checks) > 0 {
		warnings, _ := out["warnings"].([]string)
		warnings = append([]string{}, warnings...)
		for _, c := range prepared.Checks {
			if len(c.MutablePaths) > 0 {
				warnings = append(warnings, fmt.Sprintf("验收检查 %s 的可变路径（%s）里的项目代码会在验收时以 TGW 当前用户权限执行",
					c.ID, strings.Join(c.MutablePaths, "、")))
			}
		}
		out["warnings"] = warnings
	}
	writeJSON(w, http.StatusOK, out)
}

// nonNilStrings 把 nil 切片换成空切片：JSON 里要输出 `[]`，不能是 `null`。
func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// SubmitTask 走「校验 → 递交」两步。specPath 非空时交给校验去解析（相对路径按工作目录）。
// 请求体里的 title 目前不落库：标题取任务描述的第一行（data-model 2.3 节）。
func (a *API) SubmitTask(ctx context.Context, in store.TaskInput, specPath string) (*model.Task, error) {
	if a.Scheduler == nil {
		return nil, errSchedulerOff()
	}
	if strings.TrimSpace(specPath) != "" {
		p := specPath
		in.SpecPath = &p
	}
	prepared, err := a.Scheduler.PrepareSubmit(ctx, in)
	if err != nil {
		return nil, err
	}
	return a.Scheduler.Submit(ctx, prepared)
}

// patchReq 是 PATCH /api/tasks/{id} 的请求体；目前只允许改 priority（contracts 1.5 节）。
type patchReq struct {
	Priority *model.TaskPriority `json:"priority"`
}

// patchTask 处理 PATCH /api/tasks/{id}：修改优先级。
func (a *API) patchTask(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	req, ok := decode[patchReq](w, r)
	if !ok {
		return
	}
	if req.Priority == nil {
		writeError(w, http.StatusBadRequest, "missing_fields", "请指定要修改的 priority")
		return
	}
	if !req.Priority.Valid() {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "优先级只能是 high、medium 或 low")
		return
	}
	a.dispatch(w, r, id, func(ctx context.Context, id int64) (*model.Task, error) {
		return a.Scheduler.SetPriority(ctx, id, *req.Priority)
	})
}

// taskAction 处理 POST /api/tasks/{id}/cancel|pause|resume|retry。
func (a *API) taskAction(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	if a.Scheduler == nil {
		fail(w, errSchedulerOff())
		return
	}
	s := a.Scheduler
	var op func(ctx context.Context, id int64) (*model.Task, error)
	switch r.PathValue("action") {
	case "cancel":
		op = s.Cancel
	case "pause":
		op = s.Pause
	case "resume":
		op = s.Resume
	case "retry":
		op = s.Retry
	default:
		writeError(w, http.StatusNotFound, "not_found", "未知的任务操作")
		return
	}
	a.dispatch(w, r, id, op)
}

// dispatch 递交一个操作并以 202 回应，响应体是任务此刻的状态。
func (a *API) dispatch(w http.ResponseWriter, r *http.Request, id int64,
	op func(ctx context.Context, id int64) (*model.Task, error)) {
	if a.Scheduler == nil {
		fail(w, errSchedulerOff())
		return
	}
	task, err := op(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, a.taskView(r.Context(), task))
}

// failTaskErr 已并入 fail：fail 认得 *scheduler.SubmitError 与 scheduler.ErrInvalidState。
// 单独留一个函数是为了让「任务接口的错误映射」集中在一处、便于对照合同第 5 节。
func taskErr(err error) error {
	var se *scheduler.SubmitError
	var ee *model.ExecutionError
	switch {
	case errors.As(err, &ee):
		return &codedErr{status: ee.Status, code: ee.Code, msg: ee.Message, extra: ee.Extra}
	case errors.As(err, &se):
		status := se.Status
		if status == 0 {
			status = http.StatusUnprocessableEntity
		}
		return &codedErr{status: status, code: se.Code, msg: se.Message, extra: se.Extra}
	case errors.Is(err, scheduler.ErrNotFound):
		return coded(http.StatusNotFound, "not_found", "任务不存在")
	case errors.Is(err, scheduler.ErrInvalidState):
		// 两种有专门错误码的情形（contracts 1.5 节）；其余是 invalid_state
		if se := scheduler.StateErrorOf(err); se != nil {
			switch {
			case se.Action == "取消" && se.State.Terminal():
				return coded(http.StatusConflict, "already_finished", "任务已经结束（"+labelOfState(se.State)+"），不能再取消")
			case se.Action == "重试" && (se.State == model.TaskDone || se.State == model.TaskCancelled):
				return coded(http.StatusConflict, "not_retryable", "已完成或已取消的任务不能重试")
			}
			return coded(http.StatusConflict, "invalid_state",
				"任务当前是「"+labelOfState(se.State)+"」，不能"+se.Action)
		}
		var pd *scheduler.PendingDecisionError
		if errors.As(err, &pd) {
			return coded(http.StatusConflict, "pending_decision_required", pd.Error())
		}
		return coded(http.StatusConflict, "invalid_state", "当前状态不允许这个操作")
	}
	return err
}

// executionDecision 由调度器串行处理决定与收紧权限，共用同一请求号空间。
func (a *API) executionDecision(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	if a.Scheduler == nil {
		fail(w, errSchedulerOff())
		return
	}
	var snap *model.ExecutionSnapshot
	var err error
	if ix := r.PathValue("interactionId"); ix != "" {
		req, ok := decode[model.ExecutionDecision](w, r)
		if !ok {
			return
		}
		snap, err = a.Scheduler.DecideExecution(r.Context(), id, ix, req)
	} else {
		req, ok := decode[model.ExecutionRestrict](w, r)
		if !ok {
			return
		}
		snap, err = a.Scheduler.RestrictExecution(r.Context(), id, req)
	}
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, snap)
}

// executionEvents 处理 GET /api/tasks/{id}/execution/events（T510 契约第 4 节）：
// after 为非负十进制整数（默认 0，排除本号），limit 默认 100、范围 1 至 500；非法参数 422。
func (a *API) executionEvents(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	if a.Scheduler == nil {
		fail(w, errSchedulerOff())
		return
	}
	q := r.URL.Query()
	after := int64(0)
	if raw := q.Get("after"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeError(w, http.StatusUnprocessableEntity, "invalid", "after 必须是非负十进制整数")
			return
		}
		after = v
	}
	limit := 100
	if raw := q.Get("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > 500 {
			writeError(w, http.StatusUnprocessableEntity, "invalid", "limit 必须是 1 至 500 的整数")
			return
		}
		limit = v
	}
	page, err := a.Scheduler.ExecutionEvents(r.Context(), id, after, limit)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// executionSessionClear 处理 DELETE /api/tasks/{id}/execution/session（T510 契约第 5 节）。
func (a *API) executionSessionClear(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	if a.Scheduler == nil {
		fail(w, errSchedulerOff())
		return
	}
	req, ok := decode[model.ExecutionSessionClear](w, r)
	if !ok {
		return
	}
	snap, err := a.Scheduler.ClearExecutionSession(r.Context(), id, req)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, snap)
}

// labelOfState 是任务状态的中文名（错误信息里用；看板上的显示名在前端 labels.ts）。
func labelOfState(st model.TaskState) string {
	switch st {
	case model.TaskQueued:
		return "排队中"
	case model.TaskRunning:
		return "执行中"
	case model.TaskWaitingQuota:
		return "等待额度"
	case model.TaskYielding:
		return "让路中"
	case model.TaskPaused:
		return "已暂停"
	case model.TaskDone:
		return "已完成"
	case model.TaskFailed:
		return "失败"
	case model.TaskCancelled:
		return "已取消"
	}
	return string(st)
}
