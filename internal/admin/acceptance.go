package admin

import (
	"context"
	"net/http"
	"strings"

	"tgw/internal/acceptance"
	"tgw/internal/model"
	"tgw/internal/scheduler"
)

func (a *API) acceptanceConfig(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	if _, err := a.getVisibleProject(ctx, id); err != nil {
		fail(w, err)
		return
	}
	if r.Method == http.MethodGet {
		c, err := a.Store.AcceptanceConfig(ctx, id)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, c)
		return
	}
	c, ok := decode[model.AcceptanceConfig](w, r)
	if !ok {
		return
	}
	if len(c.Presets) > 50 {
		fail(w, model.Invalid("每个项目最多 50 项检查预设"))
		return
	}
	if c.Presets == nil {
		c.Presets = []model.CheckPreset{}
	}
	seen := map[string]bool{}
	for _, p := range c.Presets {
		if err := acceptance.Validate(p); err != nil {
			fail(w, model.Invalid("%s", err))
			return
		}
		if seen[p.ID] {
			fail(w, model.Invalid("检查编号重复"))
			return
		}
		seen[p.ID] = true
	}
	if c.DefaultPlan != nil {
		if _, err := scheduler.ResolvePlan(c.DefaultPlan, c); err != nil {
			fail(w, err)
			return
		}
	}
	saved, err := a.Store.PutAcceptanceConfig(ctx, id, c)
	if err != nil {
		fail(w, err)
		return
	}
	a.NotifyProjects()
	writeJSON(w, http.StatusOK, saved)
}

func validateDraftOptions(p *model.AcceptancePlan, deps []int64) error {
	seen := map[int64]bool{}
	for _, id := range deps {
		if id <= 0 || seen[id] {
			return model.Invalid("草稿前置编号无效或重复")
		}
		seen[id] = true
	}
	if p != nil {
		for i, v := range p.Criteria {
			p.Criteria[i] = model.MaskKeyInText(strings.TrimSpace(v))
		}
	}
	return nil
}

// 验收命令只通过调度器递交，保持不提供验收功能的旧嵌入方兼容。
type acceptanceScheduler interface {
	Decide(context.Context, int64, string, model.AcceptanceAction) (*model.Task, error)
}

func (a *API) decideAcceptance(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	req, ok := decode[model.AcceptanceAction](w, r)
	if !ok {
		return
	}
	s, ok := a.Scheduler.(acceptanceScheduler)
	if !ok {
		fail(w, errSchedulerOff())
		return
	}
	t, err := s.Decide(r.Context(), id, r.PathValue("action"), req)
	if err != nil {
		fail(w, err)
		return
	}
	a.NotifyProjects()
	writeJSON(w, http.StatusOK, a.taskView(r.Context(), t))
}
