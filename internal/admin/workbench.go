package admin

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"tgw/internal/crypto"
	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workbench"
)

// workbenchOff 是没有装配侧车托管时的替身：工作台入口、代理与连接票据一律回答「未启用」。
var workbenchOff = workbench.New(workbench.Options{})

// WorkbenchHandler 返回 /workbench/ 的同源入口（界面、/workbench/api/ 与 /workbench/ws/），套上看板守卫：
// 校验 Host；读请求直接放行（静态页面），写请求要求看板会话并拒绝跨站来源。
// 代理接口 /workbench/api/* 的读请求也要求看板会话（contracts/workbench-api.md 第 1 节：校验回环、Host、
// 来源及看板会话）；连接（WebSocket）在升级前另行核对来源与票据。
// 每次请求时取当前装配的托管，所以可以在装配之前登记路由（008 T705）。
func (a *API) WorkbenchHandler() http.Handler {
	return a.guard.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/workbench/api/") &&
			subtle.ConstantTimeCompare([]byte(r.Header.Get("X-TGW-Session")), []byte(a.guard.token)) != 1 {
			writeError(w, http.StatusUnauthorized, "missing_session", "缺少或错误的会话凭证，请刷新看板页面后重试")
			return
		}
		a.workbench().Handler().ServeHTTP(w, r)
	}))
}

// workbenchKeyView 是状态接口里专属对外 Key 的公开信息（只有编号与掩码，没有明文）。
type workbenchKeyView struct {
	ID   int64  `json:"id"`
	Mask string `json:"mask"`
}

// workbenchGroupView 是状态接口里专属 Key 绑定的主模型组。
type workbenchGroupView struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// workbenchStatusResponse 是 GET /api/workbench 的应答（契约第 2 节）：运行状态、组件核对与启用信息。
type workbenchStatusResponse struct {
	State      string               `json:"state"`
	Code       string               `json:"code,omitempty"`
	Message    string               `json:"message,omitempty"`
	Components workbench.Components `json:"components"`
	Enabled    bool                 `json:"enabled"`
	Key        *workbenchKeyView    `json:"key,omitempty"`
	Group      *workbenchGroupView  `json:"group,omitempty"`
}

// getWorkbench 处理 GET /api/workbench：工作台的运行状态、组件核对与启用状态（008 T707、T712）。
// 停用或组件不可用时照常回答真实状态与原因，不伪装成就绪。未启用时 enabled=false，key 与 group 省略。
func (a *API) getWorkbench(w http.ResponseWriter, r *http.Request) {
	out, err := a.workbenchStatus(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// workbenchStatus 汇总当前应当报告的侧车状态与持久化的启用信息。
func (a *API) workbenchStatus(ctx context.Context) (workbenchStatusResponse, error) {
	m := a.workbench()
	st := m.Status()
	out := workbenchStatusResponse{State: string(st.State), Code: st.Code, Message: st.Message, Components: m.Components()}
	if a.Store == nil {
		return out, nil
	}
	ws, err := a.Store.GetWorkbenchState(ctx)
	if err != nil {
		return out, err
	}
	out.Enabled = ws.Enabled
	if !ws.Enabled || ws.KeyID == 0 {
		return out, nil
	}
	out.Key = &workbenchKeyView{ID: ws.KeyID, Mask: ws.KeyMask}
	if ws.GroupID != 0 {
		g, err := a.Store.GetGroup(ctx, ws.GroupID)
		switch {
		case err == nil:
			out.Group = &workbenchGroupView{ID: g.ID, Name: workbenchGroupName(g)}
		case errors.Is(err, store.ErrNotFound):
			out.Group = &workbenchGroupView{ID: ws.GroupID}
		default:
			return out, err
		}
	}
	return out, nil
}

// workbenchGroupName 是模型组的组名：Token 组没有单独的 name 字段，看板以对外模型名作为组的名称
// （与 Groups 页、启用页的选项显示一致；备注只作补充说明）。
func workbenchGroupName(g *model.TokenGroup) string {
	return strings.TrimSpace(g.ModelName)
}

// workbenchModelGroup 是 GET /api/workbench/models 里的一组：授权组与它的对外模型名。
type workbenchModelGroup struct {
	ID     int64    `json:"id"`
	Name   string   `json:"name"`
	Models []string `json:"models"`
}

// getWorkbenchModels 处理 GET /api/workbench/models：工作台专属 Key 所在授权组及其对外模型名（T712）。
// 读的是当前库里的绑定与组，组或模型变化后下次读取即反映；未启用时 groups 为空数组。
func (a *API) getWorkbenchModels(w http.ResponseWriter, r *http.Request) {
	groups := []workbenchModelGroup{}
	if a.Store != nil {
		groups0, err := a.Store.WorkbenchGroups(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		for _, g := range groups0 {
			models := []string{}
			if m := strings.TrimSpace(g.ModelName); m != "" {
				models = append(models, m)
			}
			groups = append(groups, workbenchModelGroup{ID: g.ID, Name: workbenchGroupName(g), Models: models})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": groups})
}

// enableWorkbench 处理 POST /api/workbench/enable：请求 {groupId, confirm:true}（008 T712、契约第 2 节）。
// 校验确认（未确认 400 confirm_required）、组件（缺件或版本摘要不符 409，沿用组件核对的错误码）、
// 模型组存在且非空（404/422）；创建或复用专属对外 Key，把明文加密存进 TGW 库后拉起侧车并等到就绪。
// 首次成功 201 {enabled:true}；已启用或重新启用同一组幂等 200。已绑定专属 Key 时拒绝换组（409 group_conflict）。
func (a *API) enableWorkbench(w http.ResponseWriter, r *http.Request) {
	raw, ok := readWorkbenchBody(w, r)
	if !ok {
		return
	}
	var req struct {
		GroupID int64 `json:"groupId"`
		Confirm bool  `json:"confirm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeError(w, http.StatusBadRequest, workbench.CodeInvalidRequest, "请求体不是合法的 JSON：需要 {groupId, confirm:true}")
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, workbench.CodeConfirmRequired, "启用工作台前须确认费用、项目内容发送与后台运行（confirm: true）")
		return
	}
	if req.GroupID <= 0 {
		writeError(w, http.StatusBadRequest, workbench.CodeInvalidRequest, "需要指定主模型组 groupId")
		return
	}
	ctx := r.Context()
	m := a.workbench()
	// 组件核对（现算，不吃缓存）：缺组件、版本不符、摘要不符按组件核对的错误码回答，缺组件为 409 component_missing。
	if c := m.CheckComponents(); !c.OK {
		writeError(w, http.StatusConflict, c.Code, c.Message)
		return
	}
	if a.Store == nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "存储未装配")
		return
	}
	// 模型组必须存在且非空（至少一个成员、有对外模型名）。
	g, err := a.Store.GetGroup(ctx, req.GroupID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "模型组不存在")
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	if len(g.Members) == 0 || strings.TrimSpace(g.ModelName) == "" {
		writeError(w, http.StatusUnprocessableEntity, workbench.CodeInvalidRequest, "模型组是空的：请先给模型组添加至少一个上游模型")
		return
	}
	plaintext := crypto.NewPlaintext()
	created := false
	// 启用状态的持久化与专属 Key 的创建串行进行（mutate 持有 a.mu），并刷新快照让网关认识新 Key。
	if !a.mutate(w, func(ctx context.Context) error {
		cur, err := a.Store.GetWorkbenchState(ctx)
		if err != nil {
			return err
		}
		activeBound := false
		if cur.KeyID != 0 {
			if k, kerr := a.Store.GetKey(ctx, cur.KeyID); kerr == nil && k.Status == model.KeyActive {
				activeBound = true
			}
		}
		if activeBound && cur.GroupID != req.GroupID {
			return coded(http.StatusConflict, workbench.CodeGroupConflict,
				"工作台专属 Key 已绑定另一个模型组，不能直接换组：请先在对外 Key 页面删除或吊销它，再重新启用")
		}
		if activeBound { // 已绑定同一组：复用专属 Key，重新标记启用（停用后再启用走这里）
			return a.Store.SetWorkbenchEnabled(ctx)
		}
		// 首次启用，或原专属 Key 已删除/吊销：新建专属 Key、绑定所选组，并加密保存明文。
		key, err := a.Store.EnableWorkbench(ctx, store.KeyInput{Name: workbench.KeyName, GroupIDs: []int64{req.GroupID}}, plaintext)
		if err != nil {
			return err
		}
		created = true
		configEvent(ctx, a.Store, a.Clock.Now(), "created", "key", key.ID, key.Name)
		return nil
	}) {
		return
	}
	if created && m.Status().State == workbench.StateReady {
		// 原专属 Key 已被删除/吊销后重建：正在运行的侧车还拿着旧 Key，先停掉再按新 Key 拉起。
		m.Stop()
	}
	if err := m.Start(ctx); err != nil {
		writeWorkbenchError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, map[string]any{"enabled": true})
}

// disableWorkbench 处理 POST /api/workbench/disable：先令状态不可用并回收侧车进程树，再把启用标记置 0；
// 状态目录、专属 Key、绑定的模型组与密文都保留（契约第 2 节、sidecar.md 第 2、5 节）。返回 202 {enabled:false}。
func (a *API) disableWorkbench(w http.ResponseWriter, _ *http.Request) {
	a.workbench().Stop()
	if a.Store != nil {
		a.mu.Lock()
		err := a.Store.SetWorkbenchDisabled(context.Background())
		a.mu.Unlock()
		if err != nil {
			fail(w, err)
			return
		}
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"enabled": false})
}

// retryWorkbench 处理 POST /api/workbench/retry：重新核对组件并拉起侧车；未启用 503 workbench_disabled，
// 失败沿用错误码与状态码映射（缺组件等 503）。成功返回与 GET /api/workbench 相同的状态对象。
func (a *API) retryWorkbench(w http.ResponseWriter, r *http.Request) {
	if a.Store == nil {
		writeWorkbenchError(w, &workbench.Error{Code: workbench.CodeDisabled, Message: "工作台未启用"})
		return
	}
	st, err := a.Store.GetWorkbenchState(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	if !st.Enabled {
		writeWorkbenchError(w, &workbench.Error{Code: workbench.CodeDisabled, Message: "工作台未启用：请先选择模型组并启用"})
		return
	}
	if err := a.workbench().Start(r.Context()); err != nil {
		writeWorkbenchError(w, err)
		return
	}
	out, err := a.workbenchStatus(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// wsTicket 签发工作台连接用的短时单次票据：POST /api/workbench/ws-ticket，请求 {target}。
// 这是受保护的写操作（看板守卫校验会话与来源）；浏览器拿到票据后经 WS 子协议交给代理，代理用掉它再换上侧车令牌。
func (a *API) wsTicket(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Target string `json:"target"`
	}
	// 连接地址连同查询串最长 4096 字节（contracts/workbench-api.md 第 1 节），正文上限留出余量。
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&body); err != nil || body.Target == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "需要连接地址 target")
		return
	}
	id, err := a.workbench().NewTicket(body.Target)
	if err != nil {
		writeWorkbenchError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ticket": id, "expiresInSeconds": 30})
}

// workbenchSettingsBodyLimit 是修改外联设置、固定动作与任务类接口的正文上限：它们只带少量字段或一段指令。
const workbenchSettingsBodyLimit = 64 << 10

// getWorkbenchSettings 处理 GET /api/workbench/settings：侧车的外联开关、每项的外发范围与当前版本
// （contracts/workbench-api.md 第 1 节「设置」）。响应不缓存。
func (a *API) getWorkbenchSettings(w http.ResponseWriter, r *http.Request) {
	body, err := a.workbench().OutboundSettings(r.Context())
	if err != nil {
		writeWorkbenchError(w, err)
		return
	}
	writeRawJSON(w, http.StatusOK, body)
}

// patchWorkbenchSettings 处理 PATCH /api/workbench/settings：按版本修改外联开关，开启须带 confirm，
// 由 TGW 管理的项不能改。侧车的拒绝（400、409、422）原样带回。
func (a *API) patchWorkbenchSettings(w http.ResponseWriter, r *http.Request) {
	raw, ok := readWorkbenchBody(w, r)
	if !ok {
		return
	}
	status, body, err := a.workbench().UpdateOutboundSettings(r.Context(), raw)
	if err != nil {
		writeWorkbenchError(w, err)
		return
	}
	writeRawJSON(w, status, body)
}

// workbenchFeatureAction 处理 POST /api/workbench/features/{feature}/{action}：只分发固定表里的动作，
// 逐项校验能力、动作、开关与白名单正文，禁止自由转发地址。
func (a *API) workbenchFeatureAction(w http.ResponseWriter, r *http.Request) {
	raw, ok := readWorkbenchBody(w, r)
	if !ok {
		return
	}
	status, body, err := a.workbench().FeatureAction(r.Context(), r.PathValue("feature"), r.PathValue("action"), raw)
	if err != nil {
		writeWorkbenchError(w, err)
		return
	}
	writeRawJSON(w, status, body)
}

// workbenchForward 处理任务类接口（T721/T724、契约第 2 节）：接口层只做路径参数与守卫接线，
// 读入受保护写操作的正文（上限 64 KiB）后交给 internal/workbench.Forward 校验并原样转发给侧车。
func (a *API) workbenchForward(w http.ResponseWriter, r *http.Request, sub string) {
	var raw []byte
	if r.Method != http.MethodGet && r.Method != http.MethodDelete {
		var ok bool
		raw, ok = readWorkbenchBody(w, r)
		if !ok {
			return
		}
	}
	status, body, err := a.workbench().Forward(r.Context(), r.Method, sub, raw)
	if err != nil {
		writeWorkbenchError(w, err)
		return
	}
	writeRawJSON(w, status, body)
}

// readWorkbenchBody 读入一个受保护写操作的正文（不超过上限）；失败时已经回答 400。
func readWorkbenchBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, workbenchSettingsBodyLimit+1))
	if err != nil || len(raw) > workbenchSettingsBodyLimit {
		writeError(w, http.StatusBadRequest, "invalid_request", "读取正文失败或正文过大")
		return nil, false
	}
	return raw, true
}

// writeRawJSON 原样写回侧车的 JSON 应答（设置、固定动作与任务类转发用），不缓存。
func writeRawJSON(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// workbench 返回装配的侧车托管；没有装配时用「未启用」的替身。
func (a *API) workbench() *workbench.Manager {
	if a.Workbench != nil {
		return a.Workbench
	}
	return workbenchOff
}

// writeWorkbenchError 把工作台的错误码翻译成状态码：绕过闸门是 403，未启用、缺组件与各种启动失败是 503
// （contracts/workbench-api.md 第 4 节）。
func writeWorkbenchError(w http.ResponseWriter, err error) {
	var e *workbench.Error
	if errors.As(err, &e) {
		switch e.Code {
		case workbench.CodeBypassForbidden, workbench.CodeFeatureDisabled:
			writeError(w, http.StatusForbidden, e.Code, e.Message)
		case workbench.CodeInvalidRequest, workbench.CodeConfirmRequired:
			writeError(w, http.StatusBadRequest, e.Code, e.Message)
		case workbench.CodeNotFound:
			writeError(w, http.StatusNotFound, e.Code, e.Message)
		case workbench.CodeGroupConflict:
			writeError(w, http.StatusConflict, e.Code, e.Message)
		case workbench.CodeNotWired:
			writeError(w, http.StatusNotImplemented, e.Code, e.Message)
		case workbench.CodeDisabled, workbench.CodeComponentMissing, workbench.CodeVersionMismatch,
			workbench.CodeDigestMismatch, workbench.CodeNotReady, workbench.CodeStartFailed,
			workbench.CodeAlreadyRunning, workbench.CodeSidecarExited, workbench.CodeUpstream:
			writeError(w, http.StatusServiceUnavailable, e.Code, e.Message)
		default:
			writeError(w, http.StatusInternalServerError, e.Code, e.Message)
		}
		return
	}
	writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
}
