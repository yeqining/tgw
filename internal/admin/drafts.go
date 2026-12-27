package admin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"tgw/internal/acceptance"
	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workspace"
)

// 本文件是项目的草稿任务队列与「开始调度」接口（contracts/dashboard-api.md 第 3 节；tasks.md T216）。

type createDraftReq struct {
	Budget        json.RawMessage        `json:"budget"`
	Execution     *model.ExecutionPolicy `json:"execution"`
	AttachmentIDs *[]int64               `json:"attachmentIds"`
	Acceptance    *model.AcceptancePlan  `json:"acceptance"`
	DependsOn     []int64                `json:"dependsOn"`
	Title         string                 `json:"title"`
	Prompt        string                 `json:"prompt"`
	UserPrompt    string                 `json:"userPrompt"`
	Priority      model.TaskPriority     `json:"priority"`
	AgentID       *int64                 `json:"agentId"`
	SpecSessionID *int64                 `json:"specSessionId"`
	SpecPath      *string                `json:"specPath"`
	NoSpec        bool                   `json:"noSpec"`
}

type patchDraftReq struct {
	Budget        json.RawMessage    `json:"budget"`
	Execution     json.RawMessage    `json:"execution"`
	AttachmentIDs json.RawMessage    `json:"attachmentIds"`
	Acceptance    json.RawMessage    `json:"acceptance"`
	DependsOn     []int64            `json:"dependsOn"`
	Title         *string            `json:"title"`
	Prompt        *string            `json:"prompt"`
	UserPrompt    *string            `json:"userPrompt"`
	Priority      model.TaskPriority `json:"priority"`
	AgentID       optInt64           `json:"agentId"`
}

type reorderDraftsReq struct {
	IDs []int64 `json:"ids"`
}

// dispatchDraftsReq 是旧项目页「开始调度」的请求体；v0.5 起由工作台批量派发承接（只取 draftIds）。
type dispatchDraftsReq struct {
	PolicyDigests     map[string]string     `json:"policyDigests"`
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
	if _, err := a.getVisibleProject(ctx, projectID); err != nil {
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
	proj, err := a.getVisibleProject(ctx, projectID)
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
	if a.workbenchProjectsOnly() {
		// FR-718：v0.5 不提供本机 agent 执行器。
		agentID = nil
	}
	var generation *int64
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
			files, err := a.verifiedSpecFiles(ctx, proj, sp)
			if err != nil {
				fail(w, err)
				return
			}
			if files != nil {
				generation = sp.GenTaskID
			}
		}
	}
	if raw := strings.TrimSpace(string(req.Budget)); raw != "" && raw != "null" && !json.Valid([]byte(raw)) {
		fail(w, model.Invalid("预算格式无效"))
		return
	}
	if err := validateDraftOptions(req.Acceptance, req.DependsOn); err != nil {
		fail(w, err)
		return
	}
	if req.Execution != nil {
		if _, err := acceptance.NormalizePolicy(req.Execution); err != nil {
			fail(w, model.Invalid("%s", err))
			return
		}
	}
	var attachmentIDs []int64
	if req.AttachmentIDs != nil {
		ids, err := normalizeDraftAttachmentIDs(*req.AttachmentIDs)
		if err != nil {
			fail(w, model.Invalid("%s", err))
			return
		}
		attachmentIDs = ids
	}
	d, err := a.Store.CreateDraft(ctx, proj.ID, specSessionID, store.DraftInput{SpecGenTaskID: generation, Execution: req.Execution, AttachmentIDs: attachmentIDs, Acceptance: req.Acceptance, DependsOn: req.DependsOn,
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
	if raw := strings.TrimSpace(string(req.Budget)); raw != "" && raw != "null" {
		if !json.Valid([]byte(raw)) {
			fail(w, model.Invalid("预算格式无效"))
			return
		}
		if err := a.Store.SetDraftBudget(ctx, d.ID, json.RawMessage(raw)); err != nil {
			fail(w, err)
			return
		}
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
	if _, err := a.getVisibleProject(ctx, projectID); err != nil {
		fail(w, err)
		return
	}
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
	if req.Execution != nil {
		cur.Execution = nil
		if err := json.Unmarshal(req.Execution, &cur.Execution); err != nil {
			fail(w, model.Invalid("执行策略格式无效"))
			return
		}
		if cur.Execution != nil {
			if _, err := acceptance.NormalizePolicy(cur.Execution); err != nil {
				fail(w, model.Invalid("%s", err))
				return
			}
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
	if raw := strings.TrimSpace(string(req.Budget)); raw != "" && raw != "null" && !json.Valid([]byte(raw)) {
		fail(w, model.Invalid("预算格式无效"))
		return
	}
	if err := validateDraftOptions(cur.Acceptance, cur.DependsOn); err != nil {
		fail(w, err)
		return
	}
	// T511：省略 attachmentIds 保留原选择；[] 清空选择；null 回到未显式选择。
	attachmentsSet := false
	var attachmentIDs []int64
	if len(req.AttachmentIDs) > 0 {
		raw := strings.TrimSpace(string(req.AttachmentIDs))
		if raw != "null" {
			if err := json.Unmarshal(req.AttachmentIDs, &attachmentIDs); err != nil {
				fail(w, model.Invalid("attachmentIds 必须是正整数数组"))
				return
			}
			ids, err := normalizeDraftAttachmentIDs(attachmentIDs)
			if err != nil {
				fail(w, model.Invalid("%s", err))
				return
			}
			attachmentIDs = ids
		}
		attachmentsSet = true
	}
	var updated *model.TaskDraft
	if attachmentsSet {
		updated, err = a.Store.UpdateDraftWithAttachments(ctx, draftID, title, prompt, priority, agentID, &attachmentIDs, cur)
	} else {
		updated, err = a.Store.UpdateDraft(ctx, draftID, title, prompt, priority, agentID, cur)
	}
	if err != nil {
		fail(w, err)
		return
	}
	if len(req.Budget) > 0 {
		raw := strings.TrimSpace(string(req.Budget))
		if raw != "null" && !json.Valid([]byte(raw)) {
			fail(w, model.Invalid("预算格式无效"))
			return
		}
		if err := a.Store.SetDraftBudget(ctx, draftID, json.RawMessage(raw)); err != nil {
			fail(w, err)
			return
		}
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
	if _, err := a.getVisibleProject(ctx, projectID); err != nil {
		fail(w, err)
		return
	}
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
	if _, err := a.getVisibleProject(ctx, projectID); err != nil {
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

// dispatchProjectDrafts 处理 POST /api/projects/{id}/drafts/dispatch。
// v0.5 起旧调度器已退役（008 T739）：项目空间走工作台批量派发，其余情况返回不可用。
func (a *API) dispatchProjectDrafts(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	if a.workbenchProjectsOnly() {
		a.dispatchProjectDraftsWorkbench(w, r, projectID)
		return
	}
	fail(w, errSchedulerOff())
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

// normalizeDraftAttachmentIDs 校验草稿的资料附件选择：正整数、无重复，返回按编号升序的新数组。
func normalizeDraftAttachmentIDs(ids []int64) ([]int64, error) {
	out := append([]int64{}, ids...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	for i, id := range out {
		if id <= 0 {
			return nil, fmt.Errorf("attachmentIds 只能是正整数")
		}
		if i > 0 && id == out[i-1] {
			return nil, fmt.Errorf("attachmentIds 不能有重复项")
		}
	}
	return out, nil
}
