package admin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workspace"
)

// 本文件是项目的草稿任务队列与「开始调度」接口（contracts/dashboard-api.md 第 3 节；tasks.md T216）。

type createDraftReq struct {
	Acceptance    *model.AcceptancePlan `json:"acceptance"`
	DependsOn     []int64               `json:"dependsOn"`
	Title         string                `json:"title"`
	Prompt        string                `json:"prompt"`
	UserPrompt    string                `json:"userPrompt"`
	Priority      model.TaskPriority    `json:"priority"`
	AgentID       *int64                `json:"agentId"`
	SpecSessionID *int64                `json:"specSessionId"`
	SpecPath      *string               `json:"specPath"`
	NoSpec        bool                  `json:"noSpec"`
}

type patchDraftReq struct {
	Acceptance json.RawMessage    `json:"acceptance"`
	DependsOn  []int64            `json:"dependsOn"`
	Title      *string            `json:"title"`
	Prompt     *string            `json:"prompt"`
	UserPrompt *string            `json:"userPrompt"`
	Priority   model.TaskPriority `json:"priority"`
	AgentID    optInt64           `json:"agentId"`
}

type reorderDraftsReq struct {
	IDs []int64 `json:"ids"`
}

type dispatchDraftsReq struct {
	Acceptance        *model.AcceptancePlan `json:"acceptance"`
	RequireAcceptance bool                  `json:"requireAcceptance"`
	DraftIDs          []int64               `json:"draftIds"`
}

// listProjectDrafts 处理 GET /api/projects/{id}/drafts。
func (a *API) listProjectDrafts(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	if _, err := a.Store.GetProject(ctx, projectID); err != nil {
		fail(w, err)
		return
	}
	all, err := a.Store.ListDrafts(ctx, projectID)
	if err != nil {
		fail(w, err)
		return
	}
	statusFilter := strings.TrimSpace(r.URL.Query().Get("status"))
	var specFilter *int64
	if raw := strings.TrimSpace(r.URL.Query().Get("specSessionId")); raw != "" {
		if sid, err := strconv.ParseInt(raw, 10, 64); err == nil && sid > 0 {
			specFilter = &sid
		}
	}
	items := make([]*model.TaskDraft, 0, len(all))
	for _, d := range all {
		if statusFilter != "" && string(d.Status) != statusFilter {
			continue
		}
		if specFilter != nil && (d.SpecSessionID == nil || *d.SpecSessionID != *specFilter) {
			continue
		}
		items = append(items, d)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// createProjectDraft 处理 POST /api/projects/{id}/drafts。
func (a *API) createProjectDraft(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	req, ok := decode[createDraftReq](w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	proj, err := a.Store.GetProject(ctx, projectID)
	if err != nil {
		fail(w, err)
		return
	}
	prompt := req.Prompt
	if strings.TrimSpace(prompt) == "" {
		prompt = req.UserPrompt
	}
	priority := req.Priority
	if priority == "" {
		priority = proj.DefaultPriority
	}
	agentID := req.AgentID
	if agentID == nil {
		agentID = proj.DefaultAgentID
	} else if *agentID <= 0 {
		agentID = nil
	}
	specSessionID := req.SpecSessionID
	if specSessionID != nil {
		if *specSessionID <= 0 {
			specSessionID = nil
		} else {
			sp, err := a.Store.GetSpec(ctx, *specSessionID)
			if err != nil {
				writeError(w, http.StatusUnprocessableEntity, "invalid", "指定的规范会话不存在")
				return
			}
			if sp.ProjectID != proj.ID {
				writeError(w, http.StatusUnprocessableEntity, "invalid", "指定的规范会话不属于该项目")
				return
			}
		}
	}
	if err := validateDraftOptions(req.Acceptance, req.DependsOn); err != nil {
		fail(w, err)
		return
	}
	d, err := a.Store.CreateDraft(ctx, proj.ID, specSessionID, store.DraftInput{Acceptance: req.Acceptance, DependsOn: req.DependsOn,
		Title:      req.Title,
		UserPrompt: prompt,
		Priority:   priority,
		AgentID:    agentID,
		SpecPath:   req.SpecPath,
		NoSpec:     req.NoSpec,
	})
	if err != nil {
		fail(w, err)
		return
	}
	a.NotifyProjects()
	writeJSON(w, http.StatusCreated, d)
}

// patchProjectDraft 处理 PATCH /api/projects/{id}/drafts/{draftId}。
func (a *API) patchProjectDraft(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	draftID, ok := parseID(w, r, "draftId")
	if !ok {
		return
	}
	req, ok := decode[patchDraftReq](w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	cur, err := a.Store.GetDraft(ctx, draftID)
	if err != nil {
		fail(w, err)
		return
	}
	if cur.ProjectID != projectID {
		writeError(w, http.StatusNotFound, "not_found", "草稿不存在")
		return
	}
	title := cur.Title
	if req.Title != nil {
		title = *req.Title
	}
	prompt := cur.UserPrompt
	if req.Prompt != nil {
		prompt = *req.Prompt
	} else if req.UserPrompt != nil {
		prompt = *req.UserPrompt
	}
	priority := cur.Priority
	if req.Priority != "" {
		priority = req.Priority
	}
	agentID := cur.AgentID
	if req.AgentID.set {
		if req.AgentID.value == nil || *req.AgentID.value <= 0 {
			agentID = nil
		} else {
			agentID = req.AgentID.value
		}
	}
	if req.Acceptance != nil {
		cur.Acceptance = nil
		if err := json.Unmarshal(req.Acceptance, &cur.Acceptance); err != nil {
			fail(w, model.Invalid("验收格式无效"))
			return
		}
	}
	if req.DependsOn != nil {
		cur.DependsOn = req.DependsOn
	}
	if err := validateDraftOptions(cur.Acceptance, cur.DependsOn); err != nil {
		fail(w, err)
		return
	}
	updated, err := a.Store.UpdateDraft(ctx, draftID, title, prompt, priority, agentID, cur)
	if err != nil {
		fail(w, err)
		return
	}
	a.NotifyProjects()
	writeJSON(w, http.StatusOK, updated)
}

// deleteProjectDraft 处理 DELETE /api/projects/{id}/drafts/{draftId}。
func (a *API) deleteProjectDraft(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	draftID, ok := parseID(w, r, "draftId")
	if !ok {
		return
	}
	ctx := r.Context()
	cur, err := a.Store.GetDraft(ctx, draftID)
	if err != nil {
		fail(w, err)
		return
	}
	if cur.ProjectID != projectID {
		writeError(w, http.StatusNotFound, "not_found", "草稿不存在")
		return
	}
	if err := a.Store.DeleteDraft(ctx, draftID); err != nil {
		fail(w, err)
		return
	}
	a.NotifyProjects()
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// reorderProjectDrafts 处理 POST /api/projects/{id}/drafts/reorder。
func (a *API) reorderProjectDrafts(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	req, ok := decode[reorderDraftsReq](w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if _, err := a.Store.GetProject(ctx, projectID); err != nil {
		fail(w, err)
		return
	}
	if len(req.IDs) == 0 {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "请提供需要排序的草稿编号列表")
		return
	}
	if err := a.Store.ReorderDrafts(ctx, projectID, req.IDs); err != nil {
		fail(w, err)
		return
	}
	drafts, err := a.Store.ListDrafts(ctx, projectID)
	if err != nil {
		fail(w, err)
		return
	}
	if drafts == nil {
		drafts = []*model.TaskDraft{}
	}
	a.NotifyProjects()
	writeJSON(w, http.StatusOK, map[string]any{"items": drafts})
}

// dispatchProjectDrafts 处理 POST /api/projects/{id}/drafts/dispatch（202）。
// 按草稿排序先全部经 PrepareSubmit 预检，通过后再逐条转正入队并唤醒调度器（FR-216）。
func (a *API) dispatchProjectDrafts(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	if a.Scheduler == nil {
		fail(w, errSchedulerOff())
		return
	}
	req, ok := decode[dispatchDraftsReq](w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	proj, err := a.Store.GetProject(ctx, projectID)
	if err != nil {
		fail(w, err)
		return
	}
	var targets []*model.TaskDraft
	if len(req.DraftIDs) == 0 {
		all, err := a.Store.ListDrafts(ctx, proj.ID)
		if err != nil {
			fail(w, err)
			return
		}
		for _, d := range all {
			if d.Status == model.DraftStatusDraft {
				targets = append(targets, d)
			}
		}
	} else {
		seen := map[int64]bool{}
		for _, did := range req.DraftIDs {
			if seen[did] {
				continue
			}
			seen[did] = true
			d, err := a.Store.GetDraft(ctx, did)
			if err != nil {
				fail(w, err)
				return
			}
			if d.ProjectID != proj.ID {
				writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("草稿 %d 不属于该项目", did))
				return
			}
			if d.Status == model.DraftStatusDispatched {
				fail(w, store.ErrDraftDispatched)
				return
			}
			targets = append(targets, d)
		}
	}
	if len(targets) == 0 {
		writeError(w, http.StatusUnprocessableEntity, "no_drafts", "没有可调度的待调度草稿")
		return
	}

	// 阶段 1：逐条通过 PrepareSubmit 校验与组装完整提示词，避免部分转正后失败。
	preparedList := make([]store.TaskInput, len(targets))
	pid := proj.ID
	for i, d := range targets {
		atts, _ := a.Store.ListAttachments(ctx, store.AttachmentFilter{DraftID: &d.ID})
		promptWithAtts := appendAttachmentsToPrompt(d.UserPrompt, atts, a.Layout)
		plan, source := d.Acceptance, "draft"
		if plan == nil && req.Acceptance != nil {
			plan = req.Acceptance
			source = "batch"
		}
		prepared, err := a.Scheduler.PrepareSubmit(ctx, store.TaskInput{Acceptance: plan, AcceptanceSource: source, RequireAcceptance: req.RequireAcceptance,
			Cwd:           proj.Cwd,
			Priority:      d.Priority,
			AgentID:       d.AgentID,
			UserPrompt:    promptWithAtts,
			SpecPath:      d.SpecPath,
			NoSpec:        d.NoSpec,
			ProjectID:     &pid,
			SpecSessionID: d.SpecSessionID,
			TaskKind:      model.TaskKindNormal,
		})
		if err != nil {
			fail(w, err)
			return
		}
		preparedList[i] = prepared
	}

	// 阶段 2：整批转正和依赖关系原子提交后再通知。
	tasks, err := a.Store.DispatchBatch(ctx, targets, preparedList)
	if err != nil {
		fail(w, err)
		return
	}
	views := make([]*taskView, 0, len(tasks))
	for _, task := range tasks {
		a.NotifyTask(task.ID)
		views = append(views, a.taskView(ctx, task))
	}
	a.Scheduler.Reconfigure()
	a.NotifyProjects()
	writeJSON(w, http.StatusAccepted, map[string]any{"items": views})
}

// appendAttachmentsToPrompt 把存在于磁盘上的附件路径附在任务描述末尾，供 agent 读取（FR-232）。
func appendAttachmentsToPrompt(prompt string, atts []*model.TaskAttachment, l *workspace.Layout) string {
	if len(atts) == 0 || l == nil {
		return prompt
	}
	var lines []string
	for _, att := range atts {
		if !workspace.AttachmentExists(l, att.RelPath) {
			continue
		}
		abs, err := workspace.AttachmentAbsPath(l, att.RelPath)
		if err != nil {
			continue
		}
		lines = append(lines, fmt.Sprintf("- %s：%s（%s，%d 字节）", att.FileName, abs, att.MimeType, att.SizeBytes))
	}
	if len(lines) == 0 {
		return prompt
	}
	return strings.TrimRight(prompt, "\n") + "\n\n## 任务附件（位于 .tmp 缓存目录，只读参考）\n\n" + strings.Join(lines, "\n")
}
