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
		TaskRunID:        q.Get("taskRunId"),
		WorkbenchSession: q.Get("workbenchSession"),
		WorkbenchTask:    q.Get("workbenchTask"),
		WorkbenchRound:   q.Get("workbenchRound"),
		From:             derefInt(q.Get("from")), To: derefInt(q.Get("to")),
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
	// v0.2：调度设置并入同一个接口（contracts/dashboard-api.md 第 3 节）。合同写明「给了 schedule 就
	// 整体替换它」：所以从零值解出来，不拿旧值垫底——否则请求体里没带的字段会悄悄留在旧值上
	// （encoding/json 解码到已有值的结构体时保留没出现的字段），调用方以为已经换掉了。
	// 上面五个组从 v0.1 起就是在旧值上合并的，这里不改它们的语义。
	if b, ok := raw["schedule"]; ok {
		var schedule model.ScheduleSettings
		if err := json.Unmarshal(b, &schedule); err != nil {
			writeError(w, http.StatusBadRequest, "bad_settings", "设置组「schedule」的格式不对")
			return
		}
		next.Schedule = schedule
	}
	// 调度设置的校验错误单独映射成 schedule_invalid（合同第 3 节：消息要说明是哪个字段、允许的范围）。
	if err := model.ValidateScheduleSettings(&next.Schedule); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "schedule_invalid", err.Error())
		return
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
	if !a.mutateAs(w, "settings", func(ctx context.Context) error {
		if err := a.Store.SetSettings(ctx, next); err != nil {
			return err
		}
		configEvent(ctx, a.Store, a.Clock.Now(), "updated", "settings", 0, "")
		return nil
	}) {
		return
	}
	// 调度设置对之后启动的执行生效，不终止正在运行的（FR-113）：让调度器重新读设置并跑一轮。
	// 调度器每轮都直接从数据库读设置，Reconfigure 只是投递一个唤醒信号、立即返回，不读快照；
	// 放在 mutateAs 之后只是保证「数据库写成功了才通知」。
	if a.Scheduler != nil {
		a.Scheduler.Reconfigure()
	}
	writeJSON(w, http.StatusOK, a.settingsView())
}
