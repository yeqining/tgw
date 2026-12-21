package admin

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"tgw/internal/model"
	"tgw/internal/store"
)

// ---------------------------------------------------------------------------
// 上游
// ---------------------------------------------------------------------------

type quotaRuleReq struct {
	ID               int64  `json:"id"`
	Name             string `json:"name"`
	MatchStatus      *int   `json:"matchStatus"`
	MatchBodyKeyword string `json:"matchBodyKeyword"`
	CooldownMS       *int64 `json:"cooldownMs"`
	Enabled          *bool  `json:"enabled"`
}

type upstreamReq struct {
	Name              *string         `json:"name"`
	BaseURL           *string         `json:"baseUrl"`
	Protocol          *model.Protocol `json:"protocol"`
	Credential        *string         `json:"credential"`
	IsSubscription    *bool           `json:"isSubscription"`
	Models            *[]string       `json:"models"`
	ConnectTimeoutMS  *int64          `json:"connectTimeoutMs"`
	ResponseTimeoutMS *int64          `json:"responseTimeoutMs"`
	Note              *string         `json:"note"`
	QuotaRules        *[]quotaRuleReq `json:"quotaRules"`
}

func rulesFromReq(in []quotaRuleReq) []model.QuotaRule {
	out := make([]model.QuotaRule, 0, len(in))
	for _, r := range in {
		q := model.QuotaRule{Name: r.Name, MatchBodyKeyword: r.MatchBodyKeyword,
			MatchStatus: r.MatchStatus, CooldownMS: r.CooldownMS, Enabled: true}
		if r.Enabled != nil {
			q.Enabled = *r.Enabled
		}
		out = append(out, q)
	}
	return out
}

func rulesToReq(in []model.QuotaRule) []quotaRuleReq {
	out := make([]quotaRuleReq, 0, len(in))
	for _, q := range in {
		enabled := q.Enabled
		out = append(out, quotaRuleReq{ID: q.ID, Name: q.Name, MatchStatus: q.MatchStatus,
			MatchBodyKeyword: q.MatchBodyKeyword, CooldownMS: q.CooldownMS, Enabled: &enabled})
	}
	return out
}

func strp(v string) *string { return &v }
func boolp(v bool) *bool    { return &v }
func int64p(v int64) *int64 { return &v }

// toInput 把请求与（修改时的）现有上游合并成存储层的输入。
func (r upstreamReq) toInput(cur *model.Upstream) store.UpstreamInput {
	in := store.UpstreamInput{}
	if cur != nil {
		in.Name, in.BaseURL, in.Protocol = cur.Name, cur.BaseURL, cur.Protocol
		in.IsSubscription, in.Models, in.Note = cur.IsSubscription, cur.Models, cur.Note
		in.ConnectTimeoutMS, in.ResponseTimeoutMS = cur.ConnectTimeoutMS, cur.ResponseTimeoutMS
		in.QuotaRules = cur.QuotaRules
	}
	if r.Name != nil {
		in.Name = *r.Name
	}
	if r.BaseURL != nil {
		in.BaseURL = *r.BaseURL
	}
	if r.Protocol != nil {
		in.Protocol = *r.Protocol
	}
	if r.IsSubscription != nil {
		in.IsSubscription = *r.IsSubscription
	}
	if r.Models != nil {
		in.Models = *r.Models
	}
	// 传 0 表示恢复为「使用全局默认」。
	if r.ConnectTimeoutMS != nil {
		if *r.ConnectTimeoutMS == 0 {
			in.ConnectTimeoutMS = nil
		} else {
			in.ConnectTimeoutMS = r.ConnectTimeoutMS
		}
	}
	if r.ResponseTimeoutMS != nil {
		if *r.ResponseTimeoutMS == 0 {
			in.ResponseTimeoutMS = nil
		} else {
			in.ResponseTimeoutMS = r.ResponseTimeoutMS
		}
	}
	if r.Note != nil {
		in.Note = *r.Note
	}
	if r.QuotaRules != nil {
		in.QuotaRules = rulesFromReq(*r.QuotaRules)
	}
	if r.Credential != nil && *r.Credential != "" {
		in.Credential, in.HasCredential = *r.Credential, true
	}
	return in
}

// runtimeView 是看板看到的运行状态：上游级的汇总，加上逐个模型的状态（contracts/dashboard-api.md 第 5 节）。
type runtimeView struct {
	EffectiveState       model.EffectiveState `json:"effectiveState"`
	Reason               string               `json:"reason"`
	Since                *int64               `json:"since"`
	RecoverAt            *int64               `json:"recoverAt"`
	BackoffUntil         *int64               `json:"backoffUntil"`
	ConsecutiveFailures  int                  `json:"consecutiveFailures"`
	ConsecutiveEjections int                  `json:"consecutiveEjections"`
	InRecovery           bool                 `json:"inRecovery"`
	NeedsManual          bool                 `json:"needsManual"`
	LastRequestAt        *int64               `json:"lastRequestAt"`
	LastRequestOk        *bool                `json:"lastRequestOk"`
	LastRequestOutcome   model.AttemptOutcome `json:"lastRequestOutcome,omitempty"`
	LastErrorHint        string               `json:"lastErrorHint"`
	Models               []memberRuntimeView  `json:"models"`
}

// memberRuntimeView 是看板看到的一个模型（成员）的运行状态。
type memberRuntimeView struct {
	Model                string               `json:"model"`
	EffectiveState       model.EffectiveState `json:"effectiveState"`
	Reason               string               `json:"reason"`
	Since                *int64               `json:"since"`
	RecoverAt            *int64               `json:"recoverAt"`
	NextTrialAt          *int64               `json:"nextTrialAt"`
	BackoffUntil         *int64               `json:"backoffUntil"`
	ConsecutiveFailures  int                  `json:"consecutiveFailures"`
	ConsecutiveEjections int                  `json:"consecutiveEjections"`
	InRecovery           bool                 `json:"inRecovery"`
	NeedsManual          bool                 `json:"needsManual"`
	LastErrorHint        string               `json:"lastErrorHint"`
}

// runtimeView 汇总一个上游的状态：服务状态取自健康状态机（先推进到期的迁移），最近请求结果取自上游级的快照。
func (a *API) runtimeView(id int64) runtimeView {
	st := a.Health.Status(id)
	if st == nil {
		return runtimeView{EffectiveState: model.StateServing, Models: []memberRuntimeView{}}
	}
	v := runtimeView{EffectiveState: st.State, Since: st.Since, RecoverAt: st.RecoverAt, BackoffUntil: st.BackoffUntil,
		ConsecutiveFailures: st.ConsecutiveFailures, ConsecutiveEjections: st.ConsecutiveEjections, InRecovery: st.InRecovery,
		NeedsManual: st.NeedsManual, Models: make([]memberRuntimeView, 0, len(st.Models))}
	if st.State == model.StateEjected {
		v.Reason, v.LastErrorHint = string(st.Reason), st.LastErrorHint
	}
	for _, ms := range st.Models {
		mv := memberRuntimeView{Model: ms.Model, EffectiveState: ms.State, Since: ms.Since, RecoverAt: ms.RecoverAt,
			NextTrialAt: ms.NextTrialAt, BackoffUntil: ms.BackoffUntil, ConsecutiveFailures: ms.ConsecutiveFailures,
			ConsecutiveEjections: ms.ConsecutiveEjections, InRecovery: ms.InRecovery, NeedsManual: ms.NeedsManual,
			LastErrorHint: ms.LastErrorHint}
		if ms.State == model.StateEjected {
			mv.Reason = string(ms.Reason)
		}
		v.Models = append(v.Models, mv)
	}
	if up := a.Health.Get(id); up != nil {
		v.LastRequestAt, v.LastRequestOk, v.LastRequestOutcome = up.LastRequestAt, up.LastRequestOK, up.LastRequestOutcome
	}
	return v
}

type groupRef struct {
	ID        int64  `json:"id"`
	ModelName string `json:"modelName"`
}

type upstreamView struct {
	*model.Upstream
	Runtime    runtimeView     `json:"runtime"`
	Groups     []groupRef      `json:"groups"`
	Thresholds []thresholdView `json:"thresholds"`
}

func (a *API) upstreamView(ctx context.Context, snap *model.Snapshot, u *model.Upstream) upstreamView {
	v := upstreamView{Upstream: u, Runtime: a.runtimeView(u.ID), Groups: []groupRef{}, Thresholds: []thresholdView{}}
	for _, g := range sortedGroups(snap) {
		// 同一个上游可以在一个组里有多条成员（规格 FR-002），所属的组只列一次。
		used := false
		for _, m := range g.Members {
			if m.UpstreamID == u.ID {
				used = true
				break
			}
		}
		if used {
			v.Groups = append(v.Groups, groupRef{ID: g.ID, ModelName: g.ModelName})
		}
	}
	v.Thresholds = a.thresholdViews(ctx, snap.ThresholdsFor(model.OwnerUpstream, u.ID))
	return v
}

func sortedGroups(snap *model.Snapshot) []*model.TokenGroup {
	ids := make([]int64, 0, len(snap.Groups))
	for id := range snap.Groups {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]*model.TokenGroup, 0, len(ids))
	for _, id := range ids {
		out = append(out, snap.Groups[id])
	}
	return out
}

func (a *API) listUpstreams(w http.ResponseWriter, r *http.Request) {
	snap := a.Snap.Load()
	ids := make([]int64, 0, len(snap.Upstreams))
	for id := range snap.Upstreams {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := []upstreamView{}
	for _, id := range ids {
		out = append(out, a.upstreamView(r.Context(), snap, snap.Upstreams[id]))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) getUpstream(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	snap := a.Snap.Load()
	u := snap.Upstreams[id]
	if u == nil {
		writeError(w, http.StatusNotFound, "not_found", "上游不存在")
		return
	}
	writeJSON(w, http.StatusOK, a.upstreamView(r.Context(), snap, u))
}

func (a *API) createUpstream(w http.ResponseWriter, r *http.Request) {
	req, ok := decode[upstreamReq](w, r)
	if !ok {
		return
	}
	if req.Name == nil || req.BaseURL == nil || req.Protocol == nil || req.Credential == nil || req.Models == nil {
		writeError(w, http.StatusBadRequest, "missing_fields", "新增上游需要 name、baseUrl、protocol、credential、models")
		return
	}
	var created *model.Upstream
	if !a.mutate(w, func(ctx context.Context) error {
		u, err := a.Store.CreateUpstream(ctx, req.toInput(nil))
		if err != nil {
			return err
		}
		created = u
		configEvent(ctx, a.Store, a.Clock.Now(), "created", "upstream", u.ID, u.Name)
		return nil
	}) {
		return
	}
	writeJSON(w, http.StatusCreated, a.upstreamView(r.Context(), a.Snap.Load(), created))
}

func (a *API) patchUpstream(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	req, ok := decode[upstreamReq](w, r)
	if !ok {
		return
	}
	var updated *model.Upstream
	if !a.mutate(w, func(ctx context.Context) error {
		cur, err := a.Store.GetUpstream(ctx, id)
		if err != nil {
			return err
		}
		updated, err = a.Store.UpdateUpstream(ctx, id, req.toInput(cur))
		if err != nil {
			return err
		}
		// 修改凭据或模型列表会清除「需人工处理」并重新上架（contracts/dashboard-api.md 第 5 节）。
		if req.Credential != nil || req.Models != nil {
			a.Health.Relist(id, "配置已更新")
		}
		configEvent(ctx, a.Store, a.Clock.Now(), "updated", "upstream", id, updated.Name)
		return nil
	}) {
		return
	}
	writeJSON(w, http.StatusOK, a.upstreamView(r.Context(), a.Snap.Load(), updated))
}

// impact 是删除某个对象前展示的受影响对象。
type impact struct {
	Groups []groupRef  `json:"groups"`
	Keys   []impactKey `json:"keys"`
}

type impactKey struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	KeyHint string `json:"keyHint"`
}

func keysImpact(keys []*model.IssuedKey) []impactKey {
	out := make([]impactKey, 0, len(keys))
	for _, k := range keys {
		out = append(out, impactKey{ID: k.ID, Name: k.Name, KeyHint: k.KeyHint})
	}
	return out
}

func (a *API) loadUpstreamImpact(ctx context.Context, id int64) (impact, error) {
	groups, err := a.Store.GroupsUsingUpstream(ctx, id)
	if err != nil {
		return impact{}, err
	}
	keys, err := a.Store.KeysUsingUpstream(ctx, id)
	if err != nil {
		return impact{}, err
	}
	imp := impact{Groups: []groupRef{}, Keys: keysImpact(keys)}
	for _, g := range groups {
		imp.Groups = append(imp.Groups, groupRef{ID: g.ID, ModelName: g.ModelName})
	}
	return imp, nil
}

func (a *API) upstreamImpact(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	imp, err := a.loadUpstreamImpact(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, imp)
}

func (a *API) deleteUpstream(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	// 删除前先列出受影响的对外 Key 并要求确认（规格 User Story 4 场景 8）。
	imp, err := a.loadUpstreamImpact(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	if (len(imp.Groups) > 0 || len(imp.Keys) > 0) && r.URL.Query().Get("confirm") != "true" {
		writeJSON(w, http.StatusConflict, map[string]any{"error": map[string]string{
			"code": "confirm_required", "message": "这个上游仍被 token group 或对外 Key 使用，确认删除请带 confirm=true"},
			"impact": imp})
		return
	}
	if !a.mutate(w, func(ctx context.Context) error {
		if err := a.Store.DeleteUpstream(ctx, id); err != nil {
			return err
		}
		configEvent(ctx, a.Store, a.Clock.Now(), "deleted", "upstream", id, "")
		return nil
	}) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (a *API) pin(pinned bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := parseID(w, r, "id")
		if !ok {
			return
		}
		if a.Snap.Load().Upstreams[id] == nil {
			writeError(w, http.StatusNotFound, "not_found", "上游不存在")
			return
		}
		a.Health.Pin(id, pinned)
		writeJSON(w, http.StatusOK, a.runtimeView(id))
	}
}

func (a *API) relist(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	if a.Snap.Load().Upstreams[id] == nil {
		writeError(w, http.StatusNotFound, "not_found", "上游不存在")
		return
	}
	a.Health.Relist(id, "人工上架")
	writeJSON(w, http.StatusOK, a.runtimeView(id))
}

func (a *API) probe(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	if a.Probe == nil {
		writeError(w, http.StatusServiceUnavailable, "no_probe", "探测功能不可用")
		return
	}
	if a.Snap.Load().Upstreams[id] == nil {
		writeError(w, http.StatusNotFound, "not_found", "上游不存在")
		return
	}
	res, err := a.Probe(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	a.hub.publish("runtime.changed", `{"upstreamIds":[`+strconv.FormatInt(id, 10)+`]}`)
	writeJSON(w, http.StatusOK, res)
}

// ModelsTarget 是读取上游模型列表所需的信息。凭据只在服务端使用，不记录、不下发。
type ModelsTarget struct {
	BaseURL    string
	Protocol   model.Protocol
	Credential string
}

// modelsReq 是 POST /api/upstreams/models 的请求体（contracts/dashboard-api.md 第 5 节）。
// 新增上游时凭据取表单里填的；编辑已有上游时可以只给 id，由服务端取已保存的凭据。
type modelsReq struct {
	UpstreamID *int64          `json:"upstreamId"`
	BaseURL    *string         `json:"baseUrl"`
	Protocol   *model.Protocol `json:"protocol"`
	Credential *string         `json:"credential"`
}

// upstreamModels 读取上游的模型列表，供「能提供的模型」下拉选择。这是一次只读请求，
// 不写数据库、不改变上游状态，也不记入调用记录。
func (a *API) upstreamModels(w http.ResponseWriter, r *http.Request) {
	req, ok := decode[modelsReq](w, r)
	if !ok {
		return
	}
	if a.FetchModels == nil {
		writeError(w, http.StatusServiceUnavailable, "no_models", "读取模型列表的功能不可用")
		return
	}
	target := ModelsTarget{}
	// 编辑已有上游：接口地址、协议与凭据默认取已保存的值，表单里改过地址或协议时以表单为准。
	if req.UpstreamID != nil && *req.UpstreamID > 0 {
		u, err := a.Store.GetUpstream(r.Context(), *req.UpstreamID)
		if err != nil {
			fail(w, err)
			return
		}
		target.BaseURL, target.Protocol = u.BaseURL, u.Protocol
		// 只有当地址与协议都没改时才沿用已保存的凭据：换了厂商或协议，旧凭据多半已不适用，
		// 而把旧凭据发往新的地址会泄露它。
		if target.BaseURL == strValue(req.BaseURL, target.BaseURL) && target.Protocol == protoValue(req.Protocol, target.Protocol) {
			cred, err := a.Store.UpstreamCredential(r.Context(), u.ID)
			if err != nil {
				fail(w, err)
				return
			}
			target.Credential = cred
		}
	}
	if req.BaseURL != nil {
		target.BaseURL = *req.BaseURL
	}
	if req.Protocol != nil {
		target.Protocol = *req.Protocol
	}
	// 表单里填了凭据时优先用它（新建上游，或编辑时换了 Key）。
	if req.Credential != nil && strings.TrimSpace(*req.Credential) != "" {
		target.Credential = strings.TrimSpace(*req.Credential)
	}
	names, err := a.FetchModels(r.Context(), target)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": names})
}

func strValue(p *string, def string) string {
	if p == nil {
		return def
	}
	return *p
}

func protoValue(p *model.Protocol, def model.Protocol) model.Protocol {
	if p == nil {
		return def
	}
	return *p
}
