package admin

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workspace"
)

// 本文件是 Spec Kit 三步闭环接口（contracts/dashboard-api.md 第 2 节；tasks.md T216）：
// 生成或导入规范 → 在线预览与修订 → 确认规范 → 按 tasks.md 生成草稿队列。

// maxSpecPreviewBytes 是单份规范文件在线预览的读取上限（512KB）。
const maxSpecPreviewBytes = 512 << 10

type specFileContent struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Exists  bool   `json:"exists"`
	Content string `json:"content"`
}

type specDetailView struct {
	*model.ProjectSpec
	Files            []specFileContent `json:"files"`
	GenTask          *taskView         `json:"genTask"`
	WorkbenchTaskRef *string           `json:"workbenchTaskRef,omitempty"`
	Version          int               `json:"version,omitempty"`
}

type createSpecReq struct {
	Mode        string `json:"mode"`
	Title       string `json:"title"`
	Requirement string `json:"requirement"`
	AgentID     *int64 `json:"agentId"`
	SpecPath    string `json:"specPath"`
}

type reviseSpecReq struct {
	Feedback string `json:"feedback"`
	AgentID  *int64 `json:"agentId"`
}

// listProjectSpecs 处理 GET /api/projects/{id}/specs。
func (a *API) listProjectSpecs(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	proj, err := a.getVisibleProject(ctx, projectID)
	if err != nil {
		fail(w, err)
		return
	}
	specs, err := a.Store.ListSpecs(ctx, projectID)
	if err != nil {
		fail(w, err)
		return
	}
	if specs == nil {
		specs = []*model.ProjectSpec{}
	}
	if a.workbenchProjectsOnly() {
		for _, sp := range specs {
			a.refreshWorkbenchSpec(ctx, proj, sp)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": specs})
}

// createProjectSpec 处理 POST /api/projects/{id}/specs（generate 202 / import 201）。
func (a *API) createProjectSpec(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	req, ok := decode[createSpecReq](w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	proj, err := a.getVisibleProject(ctx, projectID)
	if err != nil {
		fail(w, err)
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "generate"
	}
	switch mode {
	case "import":
		a.importProjectSpec(w, r, proj, req)
	case "generate":
		a.generateProjectSpec(w, r, proj, req)
	default:
		writeError(w, http.StatusUnprocessableEntity, "invalid", "mode 只支持 generate 或 import")
	}
}

func (a *API) importProjectSpec(w http.ResponseWriter, r *http.Request, proj *model.Project, req createSpecReq) {
	absPath, err := resolveProjectSpecFile(proj.Cwd, req.SpecPath)
	if err != nil {
		fail(w, err)
		return
	}
	sp, err := a.Store.ImportSpec(r.Context(), proj.ID, req.Title, absPath)
	if err != nil {
		fail(w, err)
		return
	}
	a.NotifyProjects()
	writeJSON(w, http.StatusCreated, a.buildSpecDetail(r.Context(), proj, sp))
}

func (a *API) generateProjectSpec(w http.ResponseWriter, r *http.Request, proj *model.Project, req createSpecReq) {
	if a.workbenchProjectsOnly() {
		a.generateProjectSpecWorkbench(w, r, proj, req)
		return
	}
	if a.Scheduler == nil {
		fail(w, errSchedulerOff())
		return
	}
	if err := model.ValidateSpecRequirement(req.Title, req.Requirement); err != nil {
		fail(w, err)
		return
	}
	ctx := r.Context()
	hasSpecKit := false
	if info, err := workspace.InspectProjectDir(proj.Cwd); err == nil {
		hasSpecKit = info.HasSpecKit
	}
	specDir := filepath.ToSlash(workspace.NextSpecDirName(proj.Cwd, req.Title))
	prompt := workspace.SpecGenPrompt(specDir, req.Requirement, hasSpecKit)

	// 先跑 PrepareSubmit 校验 agent 与工作目录：被拒绝时不会留下脏的 generating 规范会话。
	pid := proj.ID
	prepared, err := a.Scheduler.PrepareSubmit(ctx, store.TaskInput{
		Cwd:        proj.Cwd,
		AgentID:    req.AgentID,
		UserPrompt: prompt,
		FullPrompt: prompt,
		NoSpec:     true,
		ProjectID:  &pid,
		TaskKind:   model.TaskKindSpecGen,
		SpecDir:    specDir,
	})
	if err != nil {
		fail(w, err)
		return
	}
	sp, err := a.Store.CreateSpec(ctx, store.SpecInput{
		ProjectID:   proj.ID,
		Title:       req.Title,
		Requirement: req.Requirement,
	})
	if err != nil {
		fail(w, err)
		return
	}
	spID := sp.ID
	prepared.SpecSessionID = &spID
	task, err := a.Scheduler.Submit(ctx, prepared)
	if err != nil {
		_ = a.Store.SetSpecFailed(ctx, sp.ID, "提交规范生成任务失败："+err.Error())
		fail(w, err)
		return
	}
	if prepared.Execution == nil {
		_ = a.Store.BindSpecGenTask(ctx, sp.ID, task.ID)
	}
	if latest, err := a.Store.GetSpec(ctx, sp.ID); err == nil {
		sp = latest
	}
	a.NotifyProjects()
	writeJSON(w, http.StatusAccepted, a.buildSpecDetail(ctx, proj, sp))
}

// getProjectSpec 处理 GET /api/projects/{id}/specs/{specId}。
func (a *API) getProjectSpec(w http.ResponseWriter, r *http.Request) {
	proj, sp, ok := a.loadProjectAndSpec(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, a.buildSpecDetail(r.Context(), proj, sp))
}

// reviseProjectSpec 处理 POST /api/projects/{id}/specs/{specId}/revise（202）。
func (a *API) reviseProjectSpec(w http.ResponseWriter, r *http.Request) {
	proj, sp, ok := a.loadProjectAndSpec(w, r)
	if !ok {
		return
	}
	req, ok := decode[reviseSpecReq](w, r)
	if !ok {
		return
	}
	if a.workbenchProjectsOnly() {
		a.reviseProjectSpecWorkbench(w, r, proj, sp, req)
		return
	}
	if a.Scheduler == nil {
		fail(w, errSchedulerOff())
		return
	}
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
	prompt := workspace.SpecRevisePrompt(sp.SpecDir, req.Feedback)
	pid, spID := proj.ID, sp.ID
	prepared, err := a.Scheduler.PrepareSubmit(ctx, store.TaskInput{
		Cwd:                proj.Cwd,
		AgentID:            req.AgentID,
		UserPrompt:         prompt,
		FullPrompt:         prompt,
		NoSpec:             true,
		ProjectID:          &pid,
		SpecSessionID:      &spID,
		TaskKind:           model.TaskKindSpecRevise,
		SpecDir:            sp.SpecDir,
		SpecPreviousTaskID: sp.GenTaskID,
		SessionID:          sp.SessionID,
	})
	if err != nil {
		fail(w, err)
		return
	}
	sessID := ""
	if prepared.Execution == nil && sp.GenTaskID != nil {
		previous, err := a.Store.GetWorkerBindingTx(ctx, nil, *sp.GenTaskID, 1)
		if err != nil {
			fail(w, err)
			return
		}
		if previous != nil {
			prepared.SessionID = nil
		}
	}
	if prepared.SessionID != nil {
		sessID = *prepared.SessionID
	}
	if prepared.Execution == nil {
		if err := a.Store.SetSpecRevising(ctx, sp.ID, sessID, nil); err != nil {
			fail(w, err)
			return
		}
	}
	task, err := a.Scheduler.Submit(ctx, prepared)
	if err != nil {
		if prepared.Execution == nil {
			_ = a.Store.SetSpecFailed(ctx, sp.ID, "提交规范修订任务失败："+err.Error())
		}
		fail(w, err)
		return
	}
	if prepared.Execution == nil {
		_ = a.Store.BindSpecGenTask(ctx, sp.ID, task.ID)
	}
	if latest, err := a.Store.GetSpec(ctx, sp.ID); err == nil {
		sp = latest
	}
	a.NotifyProjects()
	writeJSON(w, http.StatusAccepted, a.buildSpecDetail(ctx, proj, sp))
}

// verifiedSpecFiles 只对受管规范核对三份交付物。导入与旧 agent 沿用 003 的校验。
func (a *API) verifiedSpecFiles(ctx context.Context, proj *model.Project, sp *model.ProjectSpec) (map[string]string, error) {
	if a.workbenchProjectsOnly() {
		// v0.5：规范生成与修订由侧车任务受理，不再核对旧受管任务的交付绑定。
		return nil, nil
	}
	if sp.GenTaskID == nil {
		return nil, nil
	}
	b, err := a.Store.GetWorkerBindingTx(ctx, nil, *sp.GenTaskID, 1)
	if err != nil || b == nil {
		return nil, err
	}
	if a.Scheduler == nil {
		return nil, errSchedulerOff()
	}
	if sp.Status == model.SpecReviewing || sp.Status == model.SpecConfirmed {
		files, err := a.Scheduler.ManagedSpecFiles(ctx, sp, b, proj.Cwd)
		if err == nil {
			return files, nil
		}
	}
	return nil, coded(http.StatusConflict, "spec_delivery_changed", "规范三文件与受管交付不符，请核对后重新修订")
}

// confirmProjectSpec 处理 POST /api/projects/{id}/specs/{specId}/confirm（200）。
func (a *API) confirmProjectSpec(w http.ResponseWriter, r *http.Request) {
	proj, sp, ok := a.loadProjectAndSpec(w, r)
	if !ok {
		return
	}
	if sp.Status.Busy() {
		writeError(w, http.StatusConflict, "spec_busy", "该规范仍在生成或修订中，完成后才能确认")
		return
	}
	if a.workbenchProjectsOnly() {
		if sp.Status == model.SpecFailed {
			writeError(w, http.StatusConflict, "spec_failed", "规范生成或修订失败，请重新修订后再确认")
			return
		}
	}
	if _, err := a.verifiedSpecFiles(r.Context(), proj, sp); err != nil {
		fail(w, err)
		return
	}
	absPath, err := resolveProjectSpecFile(proj.Cwd, sp.SpecPath)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "spec_missing", "规范文件 spec.md 不存在，无法确认")
		return
	}
	fi, err := os.Stat(absPath)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "spec_missing", "读取规范文件失败，无法确认")
		return
	}
	// v0.5（T733）：确认前复核文件版本/mtime，生成或修订后文件被改过就不允许确认。
	if a.workbenchProjectsOnly() && sp.SpecMtimeNS != nil && *sp.SpecMtimeNS > 0 && fi.ModTime().UnixNano() != *sp.SpecMtimeNS {
		writeError(w, http.StatusConflict, "spec_delivery_changed", "规范文件在生成后已被修改，请先修订并重新核对")
		return
	}
	ctx := r.Context()
	if err := a.Store.ConfirmSpecVersion(ctx, sp, fi.ModTime().UnixNano()); err != nil {
		fail(w, err)
		return
	}
	if latest, err := a.Store.GetSpec(ctx, sp.ID); err == nil {
		sp = latest
	}
	a.NotifyProjects()
	writeJSON(w, http.StatusOK, a.buildSpecDetail(ctx, proj, sp))
}

// generateSpecQueue 处理 POST /api/projects/{id}/specs/{specId}/generate-queue（201；未确认返回 409 spec_not_confirmed）。
func (a *API) generateSpecQueue(w http.ResponseWriter, r *http.Request) {
	proj, sp, ok := a.loadProjectAndSpec(w, r)
	if !ok {
		return
	}
	if sp.Status != model.SpecConfirmed {
		writeError(w, http.StatusConflict, "spec_not_confirmed", "请先审阅并确认规范后，再生成待调度任务队列")
		return
	}
	files, err := a.verifiedSpecFiles(r.Context(), proj, sp)
	if err != nil {
		fail(w, err)
		return
	}
	absPath, err := resolveProjectSpecFile(proj.Cwd, sp.SpecPath)
	if err != nil {
		fail(w, err)
		return
	}
	var items []workspace.DraftItem
	var generation *int64
	if files != nil {
		generation = sp.GenTaskID
		items = workspace.DraftsFromLockedSpec(absPath, files[sp.SpecDir+"/spec.md"], files[sp.SpecDir+"/tasks.md"])
	} else {
		items, err = workspace.DraftsFromSpecDir(filepath.Dir(absPath))
		if err != nil {
			fail(w, model.Invalid("%s", err.Error()))
			return
		}
	}
	inputs := make([]store.DraftInput, 0, len(items))
	for _, it := range items {
		inputs = append(inputs, store.DraftInput{
			Title: it.Title, SpecGenTaskID: generation,
			UserPrompt: it.UserPrompt,
			Priority:   proj.DefaultPriority,
			AgentID:    agentForNewDraft(a.workbenchProjectsOnly(), proj.DefaultAgentID),
			SpecPath:   it.SpecPath,
			NoSpec:     it.NoSpec,
			Phase:      it.Phase,
		})
	}
	drafts, err := a.Store.ReplaceConfirmedDrafts(r.Context(), sp, inputs)
	if err != nil {
		fail(w, err)
		return
	}
	a.NotifyProjects()
	writeJSON(w, http.StatusCreated, map[string]any{"items": drafts})
}

func (a *API) loadProjectAndSpec(w http.ResponseWriter, r *http.Request) (*model.Project, *model.ProjectSpec, bool) {
	projectID, ok := parseID(w, r, "id")
	if !ok {
		return nil, nil, false
	}
	specID, ok := parseID(w, r, "specId")
	if !ok {
		return nil, nil, false
	}
	ctx := r.Context()
	proj, err := a.getVisibleProject(ctx, projectID)
	if err != nil {
		fail(w, err)
		return nil, nil, false
	}
	sp, err := a.Store.GetSpec(ctx, specID)
	if err != nil {
		fail(w, err)
		return nil, nil, false
	}
	if sp.ProjectID != proj.ID {
		writeError(w, http.StatusNotFound, "not_found", "规范会话不存在")
		return nil, nil, false
	}
	if a.workbenchProjectsOnly() {
		a.refreshWorkbenchSpec(ctx, proj, sp)
	}
	return proj, sp, true
}

func (a *API) buildSpecDetail(ctx context.Context, proj *model.Project, sp *model.ProjectSpec) *specDetailView {
	v := &specDetailView{
		ProjectSpec: sp,
		Files:       readSpecFiles(proj.Cwd, sp),
	}
	if meta, err := a.Store.GetSpecWorkbenchMeta(ctx, sp.ID); err == nil && meta != nil {
		v.WorkbenchTaskRef = meta.WorkbenchTaskRef
		v.Version = meta.Version
	}
	if sp.GenTaskID != nil {
		if t, err := a.Store.GetTask(ctx, *sp.GenTaskID); err == nil {
			v.GenTask = a.taskView(ctx, t)
		}
	}
	return v
}

// readSpecFiles 实时读取规范目录下的 spec.md、plan.md、tasks.md（严限在项目 specs/ 内，防路径穿越，FR-211）。
func readSpecFiles(projectCwd string, sp *model.ProjectSpec) []specFileContent {
	names := []string{"spec.md", "plan.md", "tasks.md"}
	out := make([]specFileContent, 0, len(names))
	specDirAbs := safeSpecDir(projectCwd, sp)
	for _, name := range names {
		item := specFileContent{Name: name}
		if specDirAbs != "" {
			p := filepath.Join(specDirAbs, name)
			item.Path = p
			if raw, err := readBoundedFile(p, maxSpecPreviewBytes); err == nil {
				item.Exists = true
				item.Content = raw
			}
		}
		out = append(out, item)
	}
	return out
}

// agentForNewDraft 在 v0.5 工作台模式下不绑定旧本机 agent（FR-718）。
func agentForNewDraft(workbenchOnly bool, agentID *int64) *int64 {
	if workbenchOnly {
		return nil
	}
	return agentID
}

func safeSpecDir(projectCwd string, sp *model.ProjectSpec) string {
	specsRoot := filepath.Join(projectCwd, "specs")
	var candidate string
	if sp.SpecPath != "" {
		candidate = filepath.Dir(sp.SpecPath)
	} else if sp.SpecDir != "" {
		candidate = filepath.Join(projectCwd, filepath.FromSlash(sp.SpecDir))
	} else {
		return ""
	}
	rel, err := filepath.Rel(specsRoot, candidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return ""
	}
	abs, err := workspace.SafeJoin(specsRoot, filepath.ToSlash(rel))
	if err != nil {
		return ""
	}
	return abs
}

// resolveProjectSpecFile 解析并校验一个 spec.md 路径：必须位于项目的 specs/ 子树下且文件真实存在。
func resolveProjectSpecFile(projectCwd, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", model.Invalid("规范文件路径不能为空")
	}
	abs := raw
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(projectCwd, filepath.FromSlash(raw))
	}
	abs = filepath.Clean(abs)
	// 允许传入规范目录（自动补 spec.md）
	if st, err := os.Stat(abs); err == nil && st.IsDir() {
		abs = filepath.Join(abs, "spec.md")
	}
	specsRoot := filepath.Join(projectCwd, "specs")
	rel, err := filepath.Rel(specsRoot, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", model.Invalid("规范文件必须位于项目的 specs/ 目录内")
	}
	safe, err := workspace.SafeJoin(specsRoot, filepath.ToSlash(rel))
	if err != nil {
		return "", model.Invalid("规范文件路径越界")
	}
	if !strings.EqualFold(filepath.Base(safe), "spec.md") {
		return "", model.Invalid("规范文件必须是 spec.md")
	}
	st, err := os.Stat(safe)
	if err != nil || st.IsDir() {
		return "", model.Invalid("规范文件「%s」不存在", safe)
	}
	return safe, nil
}

func readBoundedFile(path string, maxBytes int64) (string, error) {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return "", os.ErrNotExist
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return "", err
	}
	truncated := int64(len(buf)) > maxBytes
	if truncated {
		buf = buf[:maxBytes]
		// 若末尾截断在多字节 UTF-8 字符中间，只回退末尾不完整的那一个字符（最多 3 字节）
		cut := len(buf)
		for i := len(buf) - 1; i >= 0 && i >= len(buf)-utf8.UTFMax; i-- {
			if utf8.RuneStart(buf[i]) {
				if !utf8.FullRune(buf[i:]) {
					cut = i
				}
				break
			}
		}
		buf = buf[:cut]
	}
	text := string(buf)
	if truncated {
		text += "\n\n……（文件超过 512KB，预览已截断）"
	}
	return text, nil
}
