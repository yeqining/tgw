package admin

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"tgw/internal/workbench"
)

// workbenchOff 是没有装配侧车托管时的替身：工作台入口、代理与连接票据一律回答「未启用」。
var workbenchOff = workbench.New(workbench.Options{})

// WorkbenchHandler 返回 /workbench/ 的同源入口（界面、/workbench/api/ 与 /workbench/ws/），套上看板守卫：
// 校验 Host；读请求直接放行，写请求要求看板会话并拒绝跨站来源。连接（WebSocket）在升级前另行核对来源与票据。
// 每次请求时取当前装配的托管，所以可以在装配之前登记路由（008 T705）。
func (a *API) WorkbenchHandler() http.Handler {
	return a.guard.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.workbench().Handler().ServeHTTP(w, r)
	}))
}

// getWorkbench 处理 GET /api/workbench：工作台的运行状态与组件核对，启用页与状态展示读它（008 T707）。
// 停用或组件不可用时照常回答真实状态与原因，不伪装成就绪。启用开关与专属 Key 的信息在 T712 补上。
func (a *API) getWorkbench(w http.ResponseWriter, _ *http.Request) {
	m := a.workbench()
	st := m.Status()
	writeJSON(w, http.StatusOK, struct {
		State      string               `json:"state"`
		Code       string               `json:"code,omitempty"`
		Message    string               `json:"message,omitempty"`
		Components workbench.Components `json:"components"`
	}{State: string(st.State), Code: st.Code, Message: st.Message, Components: m.Components()})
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
		case workbench.CodeBypassForbidden:
			writeError(w, http.StatusForbidden, e.Code, e.Message)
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
