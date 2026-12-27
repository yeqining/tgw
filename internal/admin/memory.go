package admin

import (
	"errors"
	"net/http"
	"os"

	"tgw/internal/workspace"
)

// 本文件是项目会话记忆接口（contracts/dashboard-api.md 第 5 节；FR-227 到 FR-229；tasks.md T217）。

type putMemoryReq struct {
	Content string `json:"content"`
}

// getProjectMemory 处理 GET /api/projects/{id}/memory。
func (a *API) getProjectMemory(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	if a.Layout == nil {
		writeError(w, http.StatusServiceUnavailable, "layout_unavailable", "工作区目录尚未初始化")
		return
	}
	ctx := r.Context()
	proj, err := a.getVisibleProject(ctx, projectID)
	if err != nil {
		fail(w, err)
		return
	}
	dir, err := workspace.ProjectMemoryDir(a.Layout, proj.UUID)
	if err != nil {
		fail(w, err)
		return
	}
	content, err := workspace.ReadMemoryIndex(a.Layout, proj.UUID)
	if err != nil {
		fail(w, err)
		return
	}
	files, err := workspace.ListTaskMemoryInfos(a.Layout, proj.UUID)
	if err != nil {
		fail(w, err)
		return
	}
	if files == nil {
		files = []workspace.MemoryFileInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"memoryDir": dir,
		"content":   content,
		"files":     files,
	})
}

// putProjectMemory 处理 PUT /api/projects/{id}/memory（保存 MEMORY.md，服务端自动脱敏）。
func (a *API) putProjectMemory(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	if a.Layout == nil {
		writeError(w, http.StatusServiceUnavailable, "layout_unavailable", "工作区目录尚未初始化")
		return
	}
	req, ok := decode[putMemoryReq](w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	proj, err := a.getVisibleProject(ctx, projectID)
	if err != nil {
		fail(w, err)
		return
	}
	if err := workspace.WriteMemoryIndex(a.Layout, proj.UUID, req.Content); err != nil {
		fail(w, err)
		return
	}
	saved, _ := workspace.ReadMemoryIndex(a.Layout, proj.UUID)
	a.NotifyProjects()
	writeJSON(w, http.StatusOK, map[string]any{"content": saved})
}

// getProjectMemoryFile 处理 GET /api/projects/{id}/memory/files/{name}（仅限 tasks/ 下的 task-*.md）。
func (a *API) getProjectMemoryFile(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	if a.Layout == nil {
		writeError(w, http.StatusServiceUnavailable, "layout_unavailable", "工作区目录尚未初始化")
		return
	}
	name := r.PathValue("name")
	ctx := r.Context()
	proj, err := a.getVisibleProject(ctx, projectID)
	if err != nil {
		fail(w, err)
		return
	}
	content, err := workspace.ReadTaskMemory(a.Layout, proj.UUID, name)
	if err != nil {
		switch {
		case errors.Is(err, workspace.ErrOutsideRoot):
			writeError(w, http.StatusBadRequest, "invalid_path", "只允许读取 tasks/ 下的任务记忆 Markdown 文件")
		case errors.Is(err, os.ErrNotExist):
			writeError(w, http.StatusNotFound, "not_found", "任务记忆文件不存在")
		default:
			fail(w, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name":    name,
		"content": content,
	})
}
