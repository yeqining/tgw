package admin

// v0.5（008 T733）：规范生成与修订由工作台侧车受理。
// LegacyTasksRetired 为真时不再使用旧 Scheduler：通过 internal/workbench.Manager.Forward 向侧车
// POST /internal/tgw/plans 创建 instant 任务（instruction 含目标目录/要求/反馈，projectId，confirm:true，
// requestId 幂等），记录 workbench_task_ref；规范状态用侧车任务详情映射；文件从磁盘读取；确认前复核 mtime；
// 拆草稿沿用 workspace 解析 tasks.md，写入 space=workbench 项目下的草稿。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workspace"
)

// createWorkbenchPlan 通过 Manager.Forward 调侧车创建即时计划/任务（POST /internal/tgw/plans）。
func (a *API) createWorkbenchPlan(ctx context.Context, payload map[string]any) (string, int, []byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", 0, nil, err
	}
	status, body, werr := a.workbench().Forward(ctx, http.MethodPost, "plans", raw)
	if werr != nil {
		return "", status, body, werr
	}
	if status >= 400 {
		return "", status, body, nil
	}
	return parsePlanTaskID(body), status, body, nil
}

// parsePlanTaskID 从创建计划的响应里取出立即生成的任务号（兼容 taskId 与嵌套 task.id）。
func parsePlanTaskID(body []byte) string {
	var out struct {
		TaskID string `json:"taskId"`
		Task   struct {
			ID     string `json:"id"`
			TaskID string `json:"taskId"`
		} `json:"task"`
	}
	if json.Unmarshal(body, &out) != nil {
		return ""
	}
	if out.TaskID != "" {
		return out.TaskID
	}
	if out.Task.ID != "" {
		return out.Task.ID
	}
	return out.Task.TaskID
}

// workbenchSpecAcceptance 是规范生成/修订任务的验收方案：人工确认由 TGW 的规范审阅完成，
// 侧车任务在交付后进入待验收，TGW 刷新时把它映射为 reviewing。
func workbenchSpecAcceptance() map[string]any {
	return map[string]any{"mode": "manual", "criteria": []string{"规范文档 spec.md、plan.md、tasks.md 已生成并可审阅"}}
}

// generateProjectSpecWorkbench 在工作台模式下受理规范生成：建规范会话 → 侧车建即时任务 → 记录任务引用。
func (a *API) generateProjectSpecWorkbench(w http.ResponseWriter, r *http.Request, proj *model.Project, req createSpecReq) {
	if err := model.ValidateSpecRequirement(req.Title, req.Requirement); err != nil {
		fail(w, err)
		return
	}
	ctx := r.Context()
	id := strings.TrimSpace(req.RequestID)
	if len(id) > 128 || (req.RequestID != "" && id == "") {
		writeError(w, http.StatusBadRequest, "invalid_request", "规范生成请求号应为 1 到 128 字节")
		return
	}
	dir := filepath.ToSlash(workspace.NextSpecDirName(proj.Cwd, req.Title))
	sp, err := a.Store.CreateWorkbenchSpec(ctx, store.SpecInput{ProjectID: proj.ID, Title: req.Title, Requirement: req.Requirement}, dir, id)
	if err == store.ErrConflict {
		writeError(w, http.StatusConflict, "conflict", "同一请求号已用于不同的规范内容")
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	meta, err := a.Store.GetSpecWorkbenchMeta(ctx, sp.ID)
	if err != nil {
		fail(w, err)
		return
	}
	if meta.WorkbenchTaskRef != nil || sp.Status != model.SpecGenerating {
		writeJSON(w, http.StatusAccepted, a.buildSpecDetail(ctx, proj, sp))
		return
	}
	hasSpecKit := false
	if info, err := workspace.InspectProjectDir(proj.Cwd); err == nil {
		hasSpecKit = info.HasSpecKit
	}
	prompt := workspace.SpecGenPrompt(sp.SpecDir, req.Requirement, hasSpecKit)

	priority := proj.DefaultPriority
	if priority == "" {
		priority = model.DefaultTaskPriority
	}
	requestID := fmt.Sprintf("tgw-spec-%d-gen-1", sp.ID)
	payload := map[string]any{
		"kind":        "instant",
		"instruction": prompt,
		"priority":    priority,
		"projectId":   proj.ID,
		"cwd":         proj.Cwd,
		"title":       "生成规范：" + strings.TrimSpace(req.Title),
		"acceptance":  workbenchSpecAcceptance(),
		"confirm":     true,
		"requestId":   requestID,
	}
	taskID, status, body, werr := a.createWorkbenchPlan(ctx, payload)
	if werr != nil {
		_ = a.Store.SetSpecFailed(ctx, sp.ID, "提交规范生成任务失败："+werr.Error())
		writeWorkbenchError(w, werr)
		return
	}
	if status >= 400 || taskID == "" {
		reason := "提交规范生成任务失败：" + workbenchResponseSummary(body)
		_ = a.Store.SetSpecFailed(ctx, sp.ID, reason)
		if status >= 400 && len(body) > 0 {
			writeRawJSON(w, status, body)
		} else {
			writeError(w, http.StatusBadGateway, "upstream_unavailable", reason)
		}
		return
	}
	if err := a.Store.SetSpecWorkbenchRef(ctx, sp.ID, taskID); err != nil {
		fail(w, err)
		return
	}
	if latest, err := a.Store.GetSpec(ctx, sp.ID); err == nil {
		sp = latest
	}
	a.NotifyProjects()
	writeJSON(w, http.StatusAccepted, a.buildSpecDetail(ctx, proj, sp))
}

// reviseProjectSpecWorkbench 在工作台模式下受理规范修订：递增版本、侧车建即时任务、记录新任务引用。
func (a *API) reviseProjectSpecWorkbench(w http.ResponseWriter, r *http.Request, proj *model.Project, sp *model.ProjectSpec, req reviseSpecReq) {
	if strings.TrimSpace(req.Feedback) == "" {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "修订意见不能为空")
		return
	}
	if sp.Status.Busy() {
		writeError(w, http.StatusConflict, "spec_busy", "该规范正在生成或修订中，请等待当前任务完成")
		return
	}
	if strings.TrimSpace(sp.SpecDir) == "" {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "该规范还没有生成目录，无法修订")
		return
	}
	ctx := r.Context()
	meta, err := a.Store.GetSpecWorkbenchMeta(ctx, sp.ID)
	if err != nil {
		fail(w, err)
		return
	}
	nextVersion := 1
	if meta != nil && meta.Version > 0 {
		nextVersion = meta.Version + 1
	}
	prompt := workspace.SpecRevisePrompt(sp.SpecDir, req.Feedback)
	priority := proj.DefaultPriority
	if priority == "" {
		priority = model.DefaultTaskPriority
	}
	requestID := fmt.Sprintf("tgw-spec-%d-rev-%d", sp.ID, nextVersion)
	payload := map[string]any{
		"kind":        "instant",
		"instruction": prompt,
		"priority":    priority,
		"projectId":   proj.ID,
		"cwd":         proj.Cwd,
		"title":       "修订规范：" + strings.TrimSpace(sp.Title),
		"acceptance":  workbenchSpecAcceptance(),
		"confirm":     true,
		"requestId":   requestID,
	}
	taskID, status, body, werr := a.createWorkbenchPlan(ctx, payload)
	if werr != nil {
		_ = a.Store.SetSpecFailed(ctx, sp.ID, "提交规范修订任务失败："+werr.Error())
		writeWorkbenchError(w, werr)
		return
	}
	if status >= 400 || taskID == "" {
		reason := "提交规范修订任务失败：" + workbenchResponseSummary(body)
		_ = a.Store.SetSpecFailed(ctx, sp.ID, reason)
		if status >= 400 && len(body) > 0 {
			writeRawJSON(w, status, body)
		} else {
			writeError(w, http.StatusBadGateway, "upstream_unavailable", reason)
		}
		return
	}
	if err := a.Store.StartSpecWorkbench(ctx, sp.ID, true, taskID, nextVersion); err != nil {
		fail(w, err)
		return
	}
	if latest, err := a.Store.GetSpec(ctx, sp.ID); err == nil {
		sp = latest
	}
	a.NotifyProjects()
	writeJSON(w, http.StatusAccepted, a.buildSpecDetail(ctx, proj, sp))
}

func workbenchResponseSummary(body []byte) string {
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &env) == nil {
		if env.Error.Message != "" {
			return env.Error.Message
		}
		if env.Message != "" {
			return env.Message
		}
		if env.Error.Code != "" {
			return env.Error.Code
		}
	}
	s := strings.TrimSpace(string(body))
	if len(s) > 200 {
		s = s[:200]
	}
	if s == "" {
		return "工作台没有返回任务号"
	}
	return s
}

// refreshWorkbenchSpec 用侧车任务详情更新规范状态（generating/revising → reviewing/failed）。
// 侧车暂不可用时保留本地已记录的状态；已确认的规范不再回退。
func (a *API) refreshWorkbenchSpec(ctx context.Context, proj *model.Project, sp *model.ProjectSpec) {
	if sp == nil || sp.Status == model.SpecConfirmed || sp.Status == model.SpecFailed {
		return
	}
	meta, err := a.Store.GetSpecWorkbenchMeta(ctx, sp.ID)
	if err != nil || meta == nil || meta.WorkbenchTaskRef == nil {
		return
	}
	taskID := strings.TrimSpace(*meta.WorkbenchTaskRef)
	if !strings.HasPrefix(taskID, "ow-") {
		return
	}
	status, body, werr := a.workbench().Forward(ctx, http.MethodGet, "tasks/"+taskID, nil)
	if werr != nil {
		return
	}
	if status == http.StatusNotFound {
		_ = a.Store.SetSpecFailed(ctx, sp.ID, "工作台任务不存在："+taskID)
		a.reloadSpec(ctx, sp)
		return
	}
	if status >= 400 {
		return
	}
	var task struct {
		ID            string `json:"id"`
		State         string `json:"state"`
		SessionID     string `json:"sessionId"`
		FailureReason string `json:"failureReason"`
		WaitReason    string `json:"waitReason"`
		Acceptance    *struct {
			Status string `json:"status"`
			State  string `json:"state"`
		} `json:"acceptance"`
	}
	if json.Unmarshal(body, &task) != nil {
		return
	}
	state := strings.ToLower(strings.TrimSpace(task.State))
	switch state {
	case "queued", "running", "waiting_quota", "yielded", "paused", "waiting_dep", "waiting_pending", "":
		// 仍在执行或等待人工：保持 generating/revising。
		if task.SessionID != "" && (sp.SessionID == nil || *sp.SessionID != task.SessionID) {
			_ = a.Store.SetSpecWorkbenchSession(ctx, sp.ID, task.SessionID)
			a.reloadSpec(ctx, sp)
		}
	case "waiting_review", "done", "completed", "success":
		// 交付完成：若侧车验收明确失败则不视为可审阅。
		if task.Acceptance != nil {
			if task.Acceptance.State != "" {
				task.Acceptance.Status = task.Acceptance.State
			}
			switch strings.ToLower(strings.TrimSpace(task.Acceptance.Status)) {
			case "failed", "error", "rejected":
				reason := "工作台验收未通过"
				if task.FailureReason != "" {
					reason = task.FailureReason
				}
				_ = a.Store.SetSpecFailed(ctx, sp.ID, reason)
				a.reloadSpec(ctx, sp)
				return
			}
		}
		a.markSpecReviewingWorkbench(ctx, proj, sp, task.SessionID)
	case "failed", "cancelled":
		reason := strings.TrimSpace(task.FailureReason)
		if reason == "" {
			if state == "cancelled" {
				reason = "工作台规范任务已取消"
			} else {
				reason = "工作台规范任务失败"
			}
		}
		_ = a.Store.SetSpecFailed(ctx, sp.ID, reason)
		a.reloadSpec(ctx, sp)
	}
}

// markSpecReviewingWorkbench 把规范会话切到 reviewing：核对磁盘上的 spec.md 并记录 mtime 指纹。
// 已在 reviewing 时保留第一次记录的 mtime，供确认前复核文件是否被改过。
func (a *API) markSpecReviewingWorkbench(ctx context.Context, proj *model.Project, sp *model.ProjectSpec, sessionID string) {
	dirRel := strings.TrimSpace(sp.SpecDir)
	if dirRel == "" {
		return
	}
	specPath := filepath.Join(proj.Cwd, filepath.FromSlash(dirRel), "spec.md")
	fi, err := os.Stat(specPath)
	if err != nil {
		_ = a.Store.SetSpecFailed(ctx, sp.ID, "工作台任务已结束，但规范目录下没有 spec.md")
		a.reloadSpec(ctx, sp)
		return
	}
	absPath, _ := filepath.Abs(specPath)
	mtime := fi.ModTime().UnixNano()
	if sp.Status == model.SpecReviewing && sp.SpecMtimeNS != nil && *sp.SpecMtimeNS > 0 {
		mtime = *sp.SpecMtimeNS
	}
	if sessionID == "" && sp.SessionID != nil {
		sessionID = *sp.SessionID
	}
	if err := a.Store.SetSpecReviewingWorkbench(ctx, sp.ID, absPath, dirRel, sessionID, mtime); err == nil {
		a.reloadSpec(ctx, sp)
	}
}

func (a *API) reloadSpec(ctx context.Context, sp *model.ProjectSpec) {
	if latest, err := a.Store.GetSpec(ctx, sp.ID); err == nil {
		*sp = *latest
	}
}

// workbenchSpecFileMtime 读取规范 spec.md 的当前 mtime（测试与确认复核共用）。
func workbenchSpecFileMtime(proj *model.Project, sp *model.ProjectSpec) (int64, bool) {
	dirRel := strings.TrimSpace(sp.SpecDir)
	if dirRel == "" {
		return 0, false
	}
	fi, err := os.Stat(filepath.Join(proj.Cwd, filepath.FromSlash(dirRel), "spec.md"))
	if err != nil {
		return 0, false
	}
	return fi.ModTime().UnixNano(), true
}
