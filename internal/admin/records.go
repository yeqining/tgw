package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"tgw/internal/model"
	"tgw/internal/store"
)

// ---------------------------------------------------------------------------
// 调用记录与事件
// ---------------------------------------------------------------------------

func optInt64Ptr(v string) *int64 {
	if v == "" {
		return nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

func optBoolPtr(v string) *bool {
	if v == "" {
		return nil
	}
	b := v == "1" || strings.EqualFold(v, "true")
	return &b
}

// listCalls 处理 GET /api/calls（contracts/dashboard-api.md 第 9 节）。
func (a *API) listCalls(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.CallFilter{
		From: derefInt(q.Get("from")), To: derefInt(q.Get("to")),
		KeyID: optInt64Ptr(q.Get("keyId")), GroupID: optInt64Ptr(q.Get("groupId")),
		UpstreamID: optInt64Ptr(q.Get("upstreamId")), Outcome: q.Get("outcome"),
		Switched: optBoolPtr(q.Get("switched")), Probe: optBoolPtr(q.Get("probe")),
	}
	if v := q.Get("page"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			f.Page = p
		}
	}
	if v := q.Get("pageSize"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			f.PageSize = p
		}
	}
	calls, total, err := a.Store.ListCalls(r.Context(), f)
	if err != nil {
		fail(w, err)
		return
	}
	if calls == nil {
		calls = []*model.Call{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": calls, "total": total, "page": f.Page, "pageSize": f.PageSize})
}

func derefInt(v string) int64 {
	if v == "" {
		return 0
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// getCall 返回一次调用的记录、每次尝试与阈值扣减。
func (a *API) getCall(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	call, err := a.Store.GetCall(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	charges, _ := a.Store.ChargesForCall(r.Context(), id)
	call.Charges = charges
	writeJSON(w, http.StatusOK, call)
}

// listEvents 处理 GET /api/events。
func (a *API) listEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.EventFilter{From: derefInt(q.Get("from")), To: derefInt(q.Get("to")),
		Type: q.Get("type"), ObjectType: q.Get("objectType"), ObjectID: optInt64Ptr(q.Get("objectId"))}
	if v := q.Get("page"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			f.Page = p
		}
	}
	if v := q.Get("pageSize"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			f.PageSize = p
		}
	}
	events, total, err := a.Store.ListEvents(r.Context(), f)
	if err != nil {
		fail(w, err)
		return
	}
	if events == nil {
		events = []*model.Event{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": events, "total": total, "page": f.Page, "pageSize": f.PageSize})
}

// ---------------------------------------------------------------------------
// 设置
// ---------------------------------------------------------------------------

type settingsView struct {
	model.Settings
	RestartRequired bool                 `json:"restartRequired"`
	Effective       model.ListenSettings `json:"effective"`
	// ListenOverridden 为真表示监听地址来自启动参数（环境变量 TGW_LISTEN），设置页里的地址本次运行不生效。
	ListenOverridden bool `json:"listenOverridden"`
}

func (a *API) settingsView() settingsView {
	s := a.Snap.Load().Settings
	addr, port, overridden := a.Listen()
	return settingsView{Settings: s, RestartRequired: a.restartRequired(addr, port, overridden),
		Effective:        model.ListenSettings{Address: addr, Port: port},
		ListenOverridden: overridden}
}

func (a *API) getSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, a.settingsView())
}

// putSettings 整组替换提交的设置组（contracts/dashboard-api.md 第 10 节）。
// 除了 listen，其余设置保存后立即生效；listen 需要重启进程。
func (a *API) putSettings(w http.ResponseWriter, r *http.Request) {
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&raw); err != nil {
		writeError(w, http.StatusBadRequest, "bad_json", "请求体不是合法的 JSON")
		return
	}
	next := a.Snap.Load().Settings
	merge := func(key string, v any) bool {
		b, ok := raw[key]
		if !ok {
			return true
		}
		return json.Unmarshal(b, v) == nil
	}
	for _, step := range []struct {
		key string
		v   any
	}{{"listen", &next.Listen}, {"health", &next.Health}, {"probe", &next.Probe},
		{"timezone", &next.Timezone}, {"logRetentionDays", &next.LogRetentionDays}} {
		if !merge(step.key, step.v) {
			writeError(w, http.StatusBadRequest, "bad_settings", "设置组「"+step.key+"」的格式不对")
			return
		}
	}
	if err := next.Validate(); err != nil {
		fail(w, err)
		return
	}
	ths, err := a.Store.ListThresholds(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	// 保留期不得短于任何一条在用阈值的窗口长度（规格 FR-060）。
	if err := model.ValidateRetentionDays(next.LogRetentionDays, ths); err != nil {
		fail(w, err)
		return
	}
	if !a.mutate(w, func(ctx context.Context) error {
		if err := a.Store.SetSettings(ctx, next); err != nil {
			return err
		}
		configEvent(ctx, a.Store, a.Clock.Now(), "updated", "settings", 0, "")
		return nil
	}) {
		return
	}
	writeJSON(w, http.StatusOK, a.settingsView())
}
