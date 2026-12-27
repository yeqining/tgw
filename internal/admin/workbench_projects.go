package admin

// v0.5（008 T733）：项目空间隔离。LegacyTasksRetired 为真（主程序 v0.5）时，
// 项目、规范、草稿、附件、记忆与知识库只展示与操作 space = 'workbench' 的新项目；
// 旧项目与历史任务零导入、零展示。LegacyTasksRetired 为假时保持 v0.3 旧行为。

import (
	"context"
	"errors"
	"net/http"

	"tgw/internal/model"
	"tgw/internal/store"
)

// workbenchProjectsOnly 报告当前是否只允许工作台项目空间。
func (a *API) workbenchProjectsOnly() bool { return a.LegacyTasksRetired }

// listVisibleProjects 列出当前可见的项目。
func (a *API) listVisibleProjects(ctx context.Context) ([]*model.Project, error) {
	if !a.workbenchProjectsOnly() {
		return a.Store.ListProjects(ctx)
	}
	return a.Store.ListProjectsBySpace(ctx, store.ProjectSpaceWorkbench)
}

// getVisibleProject 读取一个当前可见的项目；不可见按不存在处理（404 not_found）。
func (a *API) getVisibleProject(ctx context.Context, id int64) (*model.Project, error) {
	p, err := a.Store.GetProject(ctx, id)
	if err != nil {
		return nil, err
	}
	if !a.workbenchProjectsOnly() {
		return p, nil
	}
	space, err := a.Store.ProjectSpaceOf(ctx, id)
	if err != nil {
		return nil, err
	}
	if space != store.ProjectSpaceWorkbench {
		return nil, store.ErrNotFound
	}
	return p, nil
}

// projectVisible 报告项目是否可见（用于列表过滤）。
func (a *API) projectVisible(ctx context.Context, p *model.Project) bool {
	if p == nil {
		return false
	}
	if !a.workbenchProjectsOnly() {
		return true
	}
	space, err := a.Store.ProjectSpaceOf(ctx, p.ID)
	return err == nil && space == store.ProjectSpaceWorkbench
}

// visibleProjectIDs 返回当前可见项目的编号集合（列表过滤用）。
func (a *API) visibleProjectIDs(ctx context.Context) map[int64]bool {
	out := map[int64]bool{}
	list, err := a.listVisibleProjects(ctx)
	if err == nil {
		for _, p := range list {
			out[p.ID] = true
		}
	}
	return out
}

// requireVisibleProject 在不可见时写出 404 并返回 false。
func (a *API) requireVisibleProject(w http.ResponseWriter, r *http.Request, id int64) (*model.Project, bool) {
	p, err := a.getVisibleProject(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "项目不存在")
			return nil, false
		}
		fail(w, err)
		return nil, false
	}
	return p, true
}
