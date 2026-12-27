package admin

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workspace"
)

// 本文件是 v0.3 项目接口与本地工程目录探测（contracts/dashboard-api.md 第 1 节；tasks.md T216）。

type inspectReq struct {
	Cwd string `json:"cwd"`
}

type specFileView struct {
	Dir      string `json:"dir"`
	SpecPath string `json:"specPath"`
	HasPlan  bool   `json:"hasPlan"`
	HasTasks bool   `json:"hasTasks"`
}

type inspectResp struct {
	Exists        bool           `json:"exists"`
	IsDir         bool           `json:"isDir"`
	NormalizedCwd string         `json:"normalizedCwd"`
	HasAgentsMd   bool           `json:"hasAgentsMd"`
	AgentsMdPath  string         `json:"agentsMdPath"`
	HasSpecify    bool           `json:"hasSpecify"`
	Specs         []specFileView `json:"specs"`
}

type projectInspectSum struct {
	Exists       bool   `json:"exists"`
	HasAgentsMd  bool   `json:"hasAgentsMd"`
	AgentsMdPath string `json:"agentsMdPath"`
	HasSpecify   bool   `json:"hasSpecify"`
	SpecCount    int    `json:"specCount"`
}

type projectView struct {
	*model.Project
	RunningTasks int               `json:"runningTasks"`
	ActiveTasks  int               `json:"activeTasks"`
	TotalTasks   int               `json:"totalTasks"`
	DraftCount   int               `json:"draftCount"`
	MemoryCount  int               `json:"memoryCount"`
	RAGCount     int               `json:"ragCount"`
	TmpBytes     int64             `json:"tmpBytes"`
	Inspect      projectInspectSum `json:"inspect"`
}

type projectDetailView struct {
	*projectView
	InspectFull inspectResp          `json:"inspectFull"`
	Specs       []*model.ProjectSpec `json:"specs"`
}

func doInspectDir(raw string) (inspectResp, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return inspectResp{}, model.Invalid("工作目录不能为空")
	}
	abs, err := model.NormalizeCwd(raw)
	if err != nil {
		return inspectResp{}, err
	}
	resp := inspectResp{NormalizedCwd: abs, Specs: []specFileView{}}
	st, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return resp, nil
		}
		return resp, nil
	}
	resp.Exists = true
	resp.IsDir = st.IsDir()
	if !st.IsDir() {
		return resp, nil
	}
	info, err := workspace.InspectProjectDir(abs)
	if err != nil {
		return resp, nil
	}
	resp.HasAgentsMd = info.HasAgentsFile
	if info.AgentsFile != "" {
		resp.AgentsMdPath = filepath.Join(abs, info.AgentsFile)
	}
	resp.HasSpecify = info.HasSpecKit
	for _, s := range info.Specs {
		resp.Specs = append(resp.Specs, specFileView{
			Dir: s.Dir, SpecPath: s.SpecPath, HasPlan: s.HasPlan, HasTasks: s.HasTasks,
		})
	}
	return resp, nil
}

func inspectSummary(r inspectResp) projectInspectSum {
	return projectInspectSum{
		Exists:       r.Exists && r.IsDir,
		HasAgentsMd:  r.HasAgentsMd,
		AgentsMdPath: r.AgentsMdPath,
		HasSpecify:   r.HasSpecify,
		SpecCount:    len(r.Specs),
	}
}

// inspectProject 处理 POST /api/projects/inspect。
func (a *API) inspectProject(w http.ResponseWriter, r *http.Request) {
	req, ok := decode[inspectReq](w, r)
	if !ok {
		return
	}
	resp, err := doInspectDir(req.Cwd)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (a *API) buildProjectView(ctx context.Context, p *model.Project,
	taskCounts map[int64]store.ProjectCounts,
	draftCounts map[int64]int,
	ragCounts map[int64]int,
	tmpUsage map[string]int64,
) (*projectView, inspectResp) {
	insp, _ := doInspectDir(p.Cwd)
	tc := taskCounts[p.ID]
	memCount := 0
	if a.Layout != nil {
		if names, err := workspace.ListTaskMemories(a.Layout, p.UUID); err == nil {
			memCount = len(names)
		}
	}
	v := &projectView{
		Project:      p,
		RunningTasks: tc.Running,
		ActiveTasks:  tc.Active,
		TotalTasks:   tc.Total,
		DraftCount:   draftCounts[p.ID],
		MemoryCount:  memCount,
		RAGCount:     ragCounts[p.ID],
		TmpBytes:     tmpUsage[p.UUID],
		Inspect:      inspectSummary(insp),
	}
	return v, insp
}

func (a *API) loadProjectStats(ctx context.Context) (
	map[int64]store.ProjectCounts, map[int64]int, map[int64]int, map[string]int64,
) {
	// 旧任务计数随旧调度器一起停用（008 T703）：退役后不再统计旧任务。
	taskCounts := map[int64]store.ProjectCounts{}
	if !a.LegacyTasksRetired {
		taskCounts, _ = a.Store.ProjectTaskCounts(ctx)
	}
	draftCounts, _ := a.Store.DraftCountsByProject(ctx)
	ragCounts, _ := a.Store.RAGCountsByProject(ctx)
	tmpUsage := map[string]int64{}
	if a.Layout != nil {
		if list, err := workspace.ProjectTmpUsage(a.Layout); err == nil {
			for _, u := range list {
				tmpUsage[u.UUID] = u.Usage.Bytes
			}
		}
	}
	return taskCounts, draftCounts, ragCounts, tmpUsage
}

// listProjects 处理 GET /api/projects。
func (a *API) listProjects(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	projects, err := a.listVisibleProjects(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	tc, dc, rc, tmp := a.loadProjectStats(ctx)
	items := make([]*projectView, 0, len(projects))
	for _, p := range projects {
		v, _ := a.buildProjectView(ctx, p, tc, dc, rc, tmp)
		items = append(items, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

type createProjectReq struct {
	Name            string             `json:"name"`
	Cwd             string             `json:"cwd"`
	Description     string             `json:"description"`
	DefaultAgentID  *int64             `json:"defaultAgentId"`
	DefaultPriority model.TaskPriority `json:"defaultPriority"`
	MaxConcurrent   int                `json:"maxConcurrent"`
	DefaultPrompt   string             `json:"defaultPrompt"`
}

// createProject 处理 POST /api/projects。
func (a *API) createProject(w http.ResponseWriter, r *http.Request) {
	req, ok := decode[createProjectReq](w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if a.workbenchProjectsOnly() {
		req.DefaultAgentID = nil
	}
	if req.DefaultAgentID != nil {
		if *req.DefaultAgentID <= 0 {
			req.DefaultAgentID = nil
		} else if _, err := a.Store.GetAgent(ctx, *req.DefaultAgentID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusUnprocessableEntity, "invalid", "指定的默认 agent 不存在")
				return
			}
			fail(w, err)
			return
		}
	}
	space := store.ProjectSpaceLegacy
	if a.workbenchProjectsOnly() {
		space = store.ProjectSpaceWorkbench
		// v0.5 不提供本机 agent 执行器（FR-718），新项目不绑定旧 agent。
		req.DefaultAgentID = nil
	}
	p, err := a.Store.CreateProject(ctx, store.ProjectInput{
		Name:           req.Name,
		Cwd:            req.Cwd,
		Description:    req.Description,
		DefaultAgentID: req.DefaultAgentID,
		Priority:       req.DefaultPriority,
		MaxConcurrent:  req.MaxConcurrent,
		DefaultPrompt:  req.DefaultPrompt,
		Space:          space,
	})
	if err != nil {
		fail(w, err)
		return
	}
	if a.Layout != nil {
		if err := workspace.InitProjectDirs(a.Layout, p.UUID); err != nil {
			// 初始化工作区目录失败只记告警：目录在后续使用时也会自动按需创建
			_ = err
		}
	}
	configEvent(ctx, a.Store, a.Clock.Now(), "created", "project", p.ID, p.Name)
	a.NotifyProjects()
	tc, dc, rc, tmp := a.loadProjectStats(ctx)
	v, _ := a.buildProjectView(ctx, p, tc, dc, rc, tmp)
	writeJSON(w, http.StatusCreated, v)
}

// getProject 处理 GET /api/projects/{id}。
func (a *API) getProject(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	p, err := a.getVisibleProject(ctx, id)
	if err != nil {
		fail(w, err)
		return
	}
	specs, err := a.Store.ListSpecs(ctx, id)
	if err != nil {
		fail(w, err)
		return
	}
	if specs == nil {
		specs = []*model.ProjectSpec{}
	}
	if a.workbenchProjectsOnly() {
		for _, sp := range specs {
			a.refreshWorkbenchSpec(ctx, p, sp)
		}
	}
	tc, dc, rc, tmp := a.loadProjectStats(ctx)
	v, insp := a.buildProjectView(ctx, p, tc, dc, rc, tmp)
	writeJSON(w, http.StatusOK, &projectDetailView{
		projectView: v,
		InspectFull: insp,
		Specs:       specs,
	})
}

type patchProjectReq struct {
	Name            *string            `json:"name"`
	Cwd             *string            `json:"cwd"`
	Description     *string            `json:"description"`
	DefaultAgentID  optInt64           `json:"defaultAgentId"`
	DefaultPriority model.TaskPriority `json:"defaultPriority"`
	MaxConcurrent   *int               `json:"maxConcurrent"`
	DefaultPrompt   *string            `json:"defaultPrompt"`
}

// patchProject 处理 PATCH /api/projects/{id}。
func (a *API) patchProject(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	req, ok := decode[patchProjectReq](w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if _, err := a.getVisibleProject(ctx, id); err != nil {
		fail(w, err)
		return
	}
	if a.workbenchProjectsOnly() {
		// FR-718：v0.5 不提供本机 agent 执行器，忽略旧 agent 绑定。
		req.DefaultAgentID.set = false
	}
	patch := store.ProjectPatch{
		Name:          req.Name,
		Cwd:           req.Cwd,
		Description:   req.Description,
		Priority:      req.DefaultPriority,
		MaxConcurrent: req.MaxConcurrent,
		DefaultPrompt: req.DefaultPrompt,
	}
	if req.DefaultAgentID.set {
		if req.DefaultAgentID.value == nil || *req.DefaultAgentID.value <= 0 {
			patch.ClearDefaultAgent = true
		} else {
			if _, err := a.Store.GetAgent(ctx, *req.DefaultAgentID.value); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					writeError(w, http.StatusUnprocessableEntity, "invalid", "指定的默认 agent 不存在")
					return
				}
				fail(w, err)
				return
			}
			patch.DefaultAgentID = req.DefaultAgentID.value
		}
	}
	p, err := a.Store.UpdateProject(ctx, id, patch)
	if err != nil {
		fail(w, err)
		return
	}
	configEvent(ctx, a.Store, a.Clock.Now(), "updated", "project", p.ID, p.Name)
	a.NotifyProjects()
	tc, dc, rc, tmp := a.loadProjectStats(ctx)
	v, _ := a.buildProjectView(ctx, p, tc, dc, rc, tmp)
	writeJSON(w, http.StatusOK, v)
}

// deleteProject 处理 DELETE /api/projects/{id}。存在未终态任务时返回 409 project_has_active_tasks（FR-206）。
func (a *API) deleteProject(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	p, err := a.getVisibleProject(ctx, id)
	if err != nil {
		fail(w, err)
		return
	}
	active := 0
	if !a.workbenchProjectsOnly() {
		active, err = a.Store.ActiveTaskCountByProject(ctx, id)
		if err != nil {
			fail(w, err)
			return
		}
	}
	if active > 0 {
		writeError(w, http.StatusConflict, "project_has_active_tasks",
			"该项目还有未结束的任务，请先等待任务完成或取消后再删除项目")
		return
	}
	projSlots, projDim, _ := a.Store.ProjectRAGVectorSlots(ctx, id)
	if err := a.Store.DeleteProject(ctx, id); err != nil {
		fail(w, err)
		return
	}
	if len(projSlots) > 0 && projDim > 0 {
		a.ragService().ZeroSlots(projDim, projSlots)
		a.NotifyRAG()
	}
	if isTrue(r.URL.Query().Get("cleanTmp")) && a.Layout != nil {
		_, _ = workspace.CleanTmp(a.Layout, workspace.CleanOptions{
			ProjectUUIDs: []string{p.UUID},
			SkipDirs:     a.activeRunDirs(),
			SkipFiles:    a.protectedAttachmentPaths(ctx),
		})
		a.NotifySystem()
	}
	configEvent(ctx, a.Store, a.Clock.Now(), "deleted", "project", p.ID, p.Name)
	a.NotifyProjects()
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}
