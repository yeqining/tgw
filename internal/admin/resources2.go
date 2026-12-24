package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"

	"tgw/internal/crypto"
	"tgw/internal/model"
	"tgw/internal/store"
)

// ---------------------------------------------------------------------------
// token group
// ---------------------------------------------------------------------------

type groupReq struct {
	RoutingStrategy string               `json:"routingStrategy"`
	ModelName       *string              `json:"modelName"`
	Note            *string              `json:"note"`
	Members         *[]model.GroupMember `json:"members"`
}

type memberView struct {
	UpstreamID     int64                `json:"upstreamId"`
	UpstreamName   string               `json:"upstreamName"`
	UpstreamModel  string               `json:"upstreamModel"`
	Weight         int64                `json:"weight"`
	EffectiveState model.EffectiveState `json:"effectiveState"`
	Reason         string               `json:"reason"`
}

type groupView struct {
	RoutingStrategy string       `json:"routingStrategy"`
	ID              int64        `json:"id"`
	ModelName       string       `json:"modelName"`
	Note            string       `json:"note"`
	Members         []memberView `json:"members"`
	KeyCount        int          `json:"keyCount"`
	CreatedAt       int64        `json:"createdAt"`
	UpdatedAt       int64        `json:"updatedAt"`
	Stats           *groupStats  `json:"stats,omitempty"`
}

func (a *API) groupView(ctx context.Context, snap *model.Snapshot, g *model.TokenGroup, withStats bool) groupView {
	v := groupView{RoutingStrategy: g.RoutingStrategy, ID: g.ID, ModelName: g.ModelName, Note: g.Note, Members: []memberView{},
		CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt}
	for _, m := range g.Members {
		mv := memberView{UpstreamID: m.UpstreamID, UpstreamModel: m.UpstreamModel, Weight: m.Weight,
			EffectiveState: model.StateServing}
		if u := snap.Upstreams[m.UpstreamID]; u != nil {
			mv.UpstreamName = u.Name
		}
		// 成员的状态按「上游 + 模型」给出：同一上游的两条成员可以一条在架、一条下架（规格 FR-013）。
		if ms := a.Health.MemberStatus(m.UpstreamID, m.UpstreamModel); ms != nil {
			mv.EffectiveState = ms.State
			if mv.EffectiveState == model.StateEjected {
				mv.Reason = string(ms.Reason)
			}
		}
		v.Members = append(v.Members, mv)
	}
	for _, k := range snap.Keys {
		if snap.KeyAllowsGroup(k, g.ID) {
			v.KeyCount++
		}
	}
	if withStats {
		now := a.Clock.Now()
		s := a.groupStats(ctx, g.ID, now-86_400_000, now)
		s.Durations = nil
		v.Stats = &s
	}
	return v
}

func (a *API) listGroups(w http.ResponseWriter, r *http.Request) {
	snap := a.Snap.Load()
	out := []groupView{}
	selectableOnly := r.URL.Query().Get("selectable") == "true"
	for _, g := range sortedGroups(snap) {
		if selectableOnly && !slices.ContainsFunc(g.Members, func(m model.GroupMember) bool {
			ok, _, _ := a.Health.Selectable(m.UpstreamID, m.UpstreamModel)
			return ok
		}) {
			continue
		}
		out = append(out, a.groupView(r.Context(), snap, g, false))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) getGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	snap := a.Snap.Load()
	g := snap.Groups[id]
	if g == nil {
		writeError(w, http.StatusNotFound, "not_found", "token group 不存在")
		return
	}
	writeJSON(w, http.StatusOK, a.groupView(r.Context(), snap, g, true))
}

func (a *API) createGroup(w http.ResponseWriter, r *http.Request) {
	req, ok := decode[groupReq](w, r)
	if !ok {
		return
	}
	if req.ModelName == nil || req.Members == nil {
		writeError(w, http.StatusBadRequest, "missing_fields", "新增 token group 需要 modelName 与 members")
		return
	}
	var created *model.TokenGroup
	if !a.mutate(w, func(ctx context.Context) error {
		g, err := a.Store.CreateGroup(ctx, store.GroupInput{RoutingStrategy: req.RoutingStrategy, ModelName: *req.ModelName, Note: deref(req.Note), Members: *req.Members})
		if err != nil {
			return err
		}
		created = g
		configEvent(ctx, a.Store, a.Clock.Now(), "created", "group", g.ID, g.ModelName)
		return nil
	}) {
		return
	}
	writeJSON(w, http.StatusCreated, a.groupView(r.Context(), a.Snap.Load(), created, true))
}

func (a *API) patchGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	req, ok := decode[groupReq](w, r)
	if !ok {
		return
	}
	var updated *model.TokenGroup
	if !a.mutate(w, func(ctx context.Context) error {
		cur, err := a.Store.GetGroup(ctx, id)
		if err != nil {
			return err
		}
		in := store.GroupInput{RoutingStrategy: req.RoutingStrategy, ModelName: cur.ModelName, Note: cur.Note, Members: cur.Members}
		if req.ModelName != nil {
			in.ModelName = *req.ModelName
		}
		if req.Note != nil {
			in.Note = *req.Note
		}
		if req.Members != nil {
			in.Members = *req.Members
		}
		updated, err = a.Store.UpdateGroup(ctx, id, in)
		if err != nil {
			return err
		}
		configEvent(ctx, a.Store, a.Clock.Now(), "updated", "group", id, updated.ModelName)
		return nil
	}) {
		return
	}
	writeJSON(w, http.StatusOK, a.groupView(r.Context(), a.Snap.Load(), updated, true))
}

func (a *API) groupImpact(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	keys, err := a.Store.KeysUsingGroup(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, impact{Groups: []groupRef{}, Keys: keysImpact(keys)})
}

func (a *API) deleteGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	keys, err := a.Store.KeysUsingGroup(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	if len(keys) > 0 && r.URL.Query().Get("confirm") != "true" {
		writeJSON(w, http.StatusConflict, map[string]any{"error": map[string]string{
			"code": "confirm_required", "message": "这个 token group 仍被对外 Key 使用，确认删除请带 confirm=true"},
			"impact": impact{Groups: []groupRef{}, Keys: keysImpact(keys)}})
		return
	}
	if !a.mutate(w, func(ctx context.Context) error {
		if err := a.Store.DeleteGroup(ctx, id); err != nil {
			return err
		}
		configEvent(ctx, a.Store, a.Clock.Now(), "deleted", "group", id, "")
		return nil
	}) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// ---------------------------------------------------------------------------
// 对外 Key
// ---------------------------------------------------------------------------

// optInt64 区分「没有提交这个字段」与「提交了 null」：后者表示清空过期时间。
type optInt64 struct {
	set   bool
	value *int64
}

func (o *optInt64) UnmarshalJSON(b []byte) error {
	o.set = true
	if string(b) == "null" {
		o.value = nil
		return nil
	}
	return json.Unmarshal(b, &o.value)
}

type keyReq struct {
	Name      *string  `json:"name"`
	ExpiresAt optInt64 `json:"expiresAt"`
	GroupIDs  *[]int64 `json:"groupIds"`
}

type baseRef struct {
	BaseURL string `json:"baseUrl"`
}

type endpoints struct {
	OpenAI    baseRef `json:"openai"`
	Anthropic baseRef `json:"anthropic"`
}

type keyView struct {
	ID         int64           `json:"id"`
	Name       string          `json:"name"`
	KeyHint    string          `json:"keyHint"`
	Status     model.KeyStatus `json:"status"`
	ExpiresAt  *int64          `json:"expiresAt"`
	Groups     []groupRef      `json:"groups"`
	Thresholds []thresholdView `json:"thresholds"`
	LastUsedAt *int64          `json:"lastUsedAt"`
	CreatedAt  int64           `json:"createdAt"`
	Endpoints  endpoints       `json:"endpoints"`
}

// baseHost 返回给调用方看的地址：监听在任意地址上时展示回环地址。
func (a *API) baseHost() string {
	addr, port := "127.0.0.1", 8787
	if a.EffectiveListen != nil {
		addr, port = a.EffectiveListen()
	}
	if addr == "" || addr == "0.0.0.0" || addr == "::" {
		addr = "127.0.0.1"
	}
	return "http://" + addr + ":" + strconv.Itoa(port)
}

func (a *API) keyView(ctx context.Context, snap *model.Snapshot, k *model.IssuedKey) keyView {
	v := keyView{ID: k.ID, Name: k.Name, KeyHint: k.KeyHint, Status: k.Status, ExpiresAt: k.ExpiresAt,
		Groups: []groupRef{}, Thresholds: a.thresholdViews(ctx, snap.ThresholdsFor(model.OwnerIssuedKey, k.ID)),
		LastUsedAt: k.LastUsedAt, CreatedAt: k.CreatedAt,
		Endpoints: endpoints{OpenAI: baseRef{a.baseHost() + "/v1"}, Anthropic: baseRef{a.baseHost()}}}
	for _, gid := range k.GroupIDs {
		if g := snap.Groups[gid]; g != nil {
			v.Groups = append(v.Groups, groupRef{ID: g.ID, ModelName: g.ModelName})
		}
	}
	return v
}

func (a *API) listKeys(w http.ResponseWriter, r *http.Request) {
	snap := a.Snap.Load()
	ids := make([]int64, 0, len(snap.Keys))
	for id := range snap.Keys {
		ids = append(ids, id)
	}
	sortInts(ids)
	out := []keyView{}
	for _, id := range ids {
		out = append(out, a.keyView(r.Context(), snap, snap.Keys[id]))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) getKey(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	snap := a.Snap.Load()
	k := snap.Keys[id]
	if k == nil {
		writeError(w, http.StatusNotFound, "not_found", "Key 不存在")
		return
	}
	writeJSON(w, http.StatusOK, a.keyView(r.Context(), snap, k))
}

func keyInput(req keyReq, cur *model.IssuedKey) (store.KeyInput, error) {
	in := store.KeyInput{}
	if cur != nil {
		in.Name, in.ExpiresAt, in.GroupIDs = cur.Name, cur.ExpiresAt, cur.GroupIDs
	}
	if req.Name != nil {
		in.Name = *req.Name
	}
	if req.ExpiresAt.set {
		in.ExpiresAt = req.ExpiresAt.value
	}
	if req.GroupIDs != nil {
		in.GroupIDs = *req.GroupIDs
	}
	return in, nil
}

// createKey 创建对外 Key。明文只在这次响应里返回一次（规格 FR-055）。
func (a *API) createKey(w http.ResponseWriter, r *http.Request) {
	req, ok := decode[keyReq](w, r)
	if !ok {
		return
	}
	if req.Name == nil || req.GroupIDs == nil {
		writeError(w, http.StatusBadRequest, "missing_fields", "新增对外 Key 需要 name 与 groupIds")
		return
	}
	plaintext := crypto.NewPlaintext()
	var created *model.IssuedKey
	if !a.mutate(w, func(ctx context.Context) error {
		in, _ := keyInput(req, nil)
		k, err := a.Store.CreateKey(ctx, in, plaintext)
		if err != nil {
			return err
		}
		created = k
		configEvent(ctx, a.Store, a.Clock.Now(), "created", "key", k.ID, k.Name)
		return nil
	}) {
		return
	}
	body, _ := json.Marshal(a.keyView(r.Context(), a.Snap.Load(), created))
	var out map[string]any
	json.Unmarshal(body, &out)
	out["key"] = plaintext
	writeJSON(w, http.StatusCreated, out)
}

func (a *API) patchKey(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	req, ok := decode[keyReq](w, r)
	if !ok {
		return
	}
	var updated *model.IssuedKey
	if !a.mutate(w, func(ctx context.Context) error {
		cur, err := a.Store.GetKey(ctx, id)
		if err != nil {
			return err
		}
		in, _ := keyInput(req, cur)
		updated, err = a.Store.UpdateKey(ctx, id, in)
		if err != nil {
			return err
		}
		configEvent(ctx, a.Store, a.Clock.Now(), "updated", "key", id, updated.Name)
		return nil
	}) {
		return
	}
	writeJSON(w, http.StatusOK, a.keyView(r.Context(), a.Snap.Load(), updated))
}

func (a *API) keyStatus(status model.KeyStatus) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := parseID(w, r, "id")
		if !ok {
			return
		}
		var updated *model.IssuedKey
		if !a.mutate(w, func(ctx context.Context) error {
			k, err := a.Store.SetKeyStatus(ctx, id, status)
			if err != nil {
				return err
			}
			updated = k
			configEvent(ctx, a.Store, a.Clock.Now(), string(status), "key", id, k.Name)
			return nil
		}) {
			return
		}
		writeJSON(w, http.StatusOK, a.keyView(r.Context(), a.Snap.Load(), updated))
	}
}

func (a *API) deleteKey(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	if !a.mutate(w, func(ctx context.Context) error {
		if err := a.Store.DeleteKey(ctx, id); err != nil {
			return err
		}
		configEvent(ctx, a.Store, a.Clock.Now(), "deleted", "key", id, "")
		return nil
	}) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// ---------------------------------------------------------------------------
// 阈值
// ---------------------------------------------------------------------------

type thresholdReq struct {
	OwnerType    *model.OwnerType     `json:"ownerType"`
	OwnerID      *int64               `json:"ownerId"`
	Name         *string              `json:"name"`
	Unit         *model.ThresholdUnit `json:"unit"`
	WindowKind   *model.WindowKind    `json:"windowKind"`
	WindowSizeMS *int64               `json:"windowSizeMs"`
	Timezone     *string              `json:"timezone"`
	LimitCount   *int64               `json:"limitCount"`
	Mode         *model.ThresholdMode `json:"mode"`
}

type thresholdView struct {
	*model.Threshold
	OwnerName string               `json:"ownerName"`
	Usage     model.ThresholdUsage `json:"usage"`
}

// thresholdViews 给每条阈值附上所属对象的名称与当前用量。
func (a *API) thresholdViews(ctx context.Context, list []*model.Threshold) []thresholdView {
	snap := a.Snap.Load()
	now := a.Clock.Now()
	out := make([]thresholdView, 0, len(list))
	for _, t := range list {
		name := ""
		switch t.OwnerType {
		case model.OwnerUpstream:
			if u := snap.Upstreams[t.OwnerID]; u != nil {
				name = u.Name
			}
		case model.OwnerIssuedKey:
			if k := snap.Keys[t.OwnerID]; k != nil {
				name = k.Name
			}
		}
		usage, err := a.Engine.Usage(ctx, t, now)
		if err != nil {
			usage = model.ThresholdUsage{Remaining: t.LimitCount}
		}
		out = append(out, thresholdView{Threshold: t, OwnerName: name, Usage: usage})
	}
	return out
}

func (a *API) listThresholds(w http.ResponseWriter, r *http.Request) {
	all, err := a.Store.ListThresholds(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	q := r.URL.Query()
	filtered := []*model.Threshold{}
	for _, t := range all {
		if v := q.Get("ownerType"); v != "" && string(t.OwnerType) != v {
			continue
		}
		if v := q.Get("ownerId"); v != "" && strconv.FormatInt(t.OwnerID, 10) != v {
			continue
		}
		filtered = append(filtered, t)
	}
	writeJSON(w, http.StatusOK, a.thresholdViews(r.Context(), filtered))
}

func thresholdInput(req thresholdReq, cur *model.Threshold, defaultTZ string) (store.ThresholdInput, error) {
	in := store.ThresholdInput{}
	if cur != nil {
		in = store.ThresholdInput{OwnerType: cur.OwnerType, OwnerID: cur.OwnerID, Name: cur.Name, Unit: cur.Unit,
			WindowKind: cur.WindowKind, WindowSizeMS: cur.WindowSizeMS, Timezone: cur.Timezone,
			LimitCount: cur.LimitCount, Mode: cur.Mode}
	}
	if req.OwnerType != nil {
		in.OwnerType = *req.OwnerType
	}
	if req.OwnerID != nil {
		in.OwnerID = *req.OwnerID
	}
	if req.Name != nil {
		in.Name = *req.Name
	}
	if req.Unit != nil {
		in.Unit = *req.Unit
	}
	if req.WindowKind != nil {
		in.WindowKind = *req.WindowKind
	}
	if req.WindowSizeMS != nil {
		in.WindowSizeMS = *req.WindowSizeMS
	}
	if req.Timezone != nil {
		in.Timezone = *req.Timezone
	}
	if in.WindowKind == model.WindowCalendar && in.Timezone == "" {
		in.Timezone = defaultTZ
	}
	if req.LimitCount != nil {
		in.LimitCount = *req.LimitCount
	}
	if req.Mode != nil {
		in.Mode = *req.Mode
	}
	if in.Mode == "" {
		in.Mode = model.ModeEnforce
	}
	return in, nil
}

func (a *API) createThreshold(w http.ResponseWriter, r *http.Request) {
	req, ok := decode[thresholdReq](w, r)
	if !ok {
		return
	}
	if req.OwnerType == nil || req.OwnerID == nil || req.Name == nil || req.WindowKind == nil ||
		req.WindowSizeMS == nil || req.LimitCount == nil {
		writeError(w, http.StatusBadRequest, "missing_fields", "新增阈值需要 ownerType、ownerId、name、windowKind、windowSizeMs、limitCount")
		return
	}
	var created *model.Threshold
	if !a.mutate(w, func(ctx context.Context) error {
		in, _ := thresholdInput(req, nil, a.Snap.Load().Settings.Timezone)
		t, err := a.Store.CreateThreshold(ctx, in)
		if err != nil {
			return err
		}
		created = t
		configEvent(ctx, a.Store, a.Clock.Now(), "created", "threshold", t.ID, t.Name)
		return nil
	}) {
		return
	}
	writeJSON(w, http.StatusCreated, a.thresholdViews(r.Context(), []*model.Threshold{created})[0])
}

func (a *API) patchThreshold(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	req, ok := decode[thresholdReq](w, r)
	if !ok {
		return
	}
	var updated *model.Threshold
	if !a.mutate(w, func(ctx context.Context) error {
		cur, err := a.Store.GetThreshold(ctx, id)
		if err != nil {
			return err
		}
		in, _ := thresholdInput(req, cur, a.Snap.Load().Settings.Timezone)
		updated, err = a.Store.UpdateThreshold(ctx, id, in)
		if err != nil {
			return err
		}
		configEvent(ctx, a.Store, a.Clock.Now(), "updated", "threshold", id, updated.Name)
		return nil
	}) {
		return
	}
	writeJSON(w, http.StatusOK, a.thresholdViews(r.Context(), []*model.Threshold{updated})[0])
}

func (a *API) deleteThreshold(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	if !a.mutate(w, func(ctx context.Context) error {
		cur, err := a.Store.GetThreshold(ctx, id)
		if err != nil {
			return err
		}
		if err := a.Store.DeleteThreshold(ctx, id); err != nil {
			return err
		}
		// 上游若是因为这条阈值而下架的，阈值删除后应解除下架。
		if cur.OwnerType == model.OwnerUpstream {
			a.Health.RelistIfReason(cur.OwnerID, model.ReasonThreshold)
		}
		configEvent(ctx, a.Store, a.Clock.Now(), "deleted", "threshold", id, cur.Name)
		return nil
	}) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func sortInts(ids []int64) {
	for i := 1; i < len(ids); i++ {
		for j := i; j > 0 && ids[j] < ids[j-1]; j-- {
			ids[j], ids[j-1] = ids[j-1], ids[j]
		}
	}
}
