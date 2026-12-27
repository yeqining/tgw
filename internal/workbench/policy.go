package workbench

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// routeGate 判断一个经 /workbench/api/ 转发到侧车 /v1/ 的请求是否放行（contracts/workbench-api.md 第 1 节）。
//
// 默认拒绝，三层：先看是否属于关闭的能力（任何方法都不转发）；读取（GET、HEAD）只放行对话要用的几个路径族；
// 写操作只放行普通对话需要的那几条。关闭的能力是上游的计划与自动化、提供方与凭据、云账户、连接器、远程机器、
// 团队看板、MCP、浏览器自动化、联网搜索、可观测性——计划与任务只能经 /api/workbench/* 由 TGW 校验后提交，
// 模型只能指向本机网关。被拦下的请求返回 403 bypass_forbidden。
// 放行的写请求在到达这里之前已过看板守卫的会话校验。
// 路径按上游路由表逐条核对（coworker/server/app.py 与 coworker/remote/acceptor.py，快照 388767a），
// 核对结果固定在 testdata/allowed_routes.txt，由 TestProxyRouteTableCoversUpstream 比对。
type routeGate struct {
	closed *http.ServeMux // 关闭的能力：任何方法都不转发
	reads  *http.ServeMux // 读取放行的路径族（只对 GET、HEAD 生效）
	writes *http.ServeMux // 放行的写操作
}

var (
	gateHit  = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	gateDeny = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
)

func newRouteGate() *routeGate {
	g := &routeGate{closed: http.NewServeMux(), reads: http.NewServeMux(), writes: http.NewServeMux()}
	// 关闭的能力：路径与其子路径，任何方法都不转发。
	for _, p := range []string{
		"/v1/automations", // 计划：创建、修改、删除、立即运行、finalize 只能经 /api/workbench/plans
		"/v1/providers",   // 提供方与凭据：提供方固定指向网关，不可从界面修改
		"/v1/llamacpp",    // 本地模型的下载与运行
		"/v1/web-search",  // 联网搜索
		"/v1/mcp",         // MCP 服务器
		"/v1/browser",     // 浏览器自动化
		"/v1/connectors",  // 托管连接器
		"/v1/cloud",       // 云账户、OAuth broker、遥测
		"/v1/board",       // 团队看板
		"/v1/teams",
		"/v1/remote", // 远程机器入网
		"/v1/machines",
		"/v1/wallet",
		"/v1/messaging", // 消息通道直通
		"/v1/subscriptions",
		"/v1/channels",
		"/v1/unrouted",
		"/v1/inbox/routing",    // 收件箱路由到外部通道
		"/v1/observability",    // 导出到外部追踪服务
		"/v1/chat/completions", // 侧车自己的模型接口
		"/v1/_debug",
		// 设置里与模型、提供方、权限有关的项：模型由网关的组决定，权限由 TGW 核权。
		"/v1/settings/model-key", "/v1/settings/default-model", "/v1/settings/models", "/v1/settings/model-config",
		"/v1/settings/onboarded", "/v1/settings/experimental-connectors", "/v1/settings/sandbox",
		"/v1/settings/auto-approve", "/v1/settings/auto-approve-reviewer", "/v1/settings/auto-approve-shadow",
		"/v1/settings/auto-approve-shadow-summary",
		"/v1/settings/worktrees", "/v1/settings/scratch-base",
		// 会话里的团队看板。
		"/v1/sessions/{session_id}/board",
	} {
		g.closed.HandleFunc(p, gateDeny)
		g.closed.HandleFunc(p+"/", gateDeny)
	}
	// 读取放行的路径族：会话与消息、收件箱、记忆、偏好设置、角色、技能、最近目录、活动与审计、系统信息。
	for _, p := range []string{
		"/v1/sessions", "/v1/inbox", "/v1/memory", "/v1/settings", "/v1/personas", "/v1/skills",
		"/v1/workspaces", "/v1/agents", "/v1/activity", "/v1/audit", "/v1/system", "/v1/capabilities", "/v1/health",
	} {
		g.reads.HandleFunc(p, gateHit)
		g.reads.HandleFunc(p+"/", gateHit)
	}
	// 放行的写操作：普通对话需要的。
	for _, p := range []string{
		"PATCH /v1/sessions/{session_id}", // 改名、置顶、归档
		"DELETE /v1/sessions/{session_id}",
		"POST /v1/sessions/{session_id}/model-settings", // 思考开关与推理力度
		"POST /v1/sessions/{session_id}/issues/seen",
		"PUT /v1/sessions/{session_id}/turns/{turn_id}/feedback",
		"POST /v1/inbox/{item_id}/resolve", // 只放行拒绝与回答，见 inboxResolution
		"POST /v1/attachments/inspect-pdf", // 上传 PDF 前的本地页数与大小检查
		"POST /v1/memory", "PATCH /v1/memory/{item_id}", "DELETE /v1/memory", "DELETE /v1/memory/{item_id}",
		"PUT /v1/memory/settings",
		"POST /v1/settings/surfaces", "POST /v1/settings/nav-layout", "POST /v1/settings/sessions-peek",
		"POST /v1/settings/context-bar", "POST /v1/settings/hide-reasoning", "POST /v1/settings/pdf",
		"POST /v1/settings/compaction",
	} {
		g.writes.HandleFunc(p, gateHit)
	}
	return g
}

type verdict int

const (
	verdictDeny verdict = iota
	verdictRead
	verdictWrite
)

// verdictOf 报告 method + path（侧车路径，/v1/…）的裁定。路径无效时一律拒绝。
func (g *routeGate) verdictOf(method, p string) verdict {
	if !strings.HasPrefix(p, "/v1/") || strings.ContainsAny(p, "\\\x00") || strings.Contains(p, "//") || dotSegment(p) {
		return verdictDeny
	}
	p = strings.TrimRight(p, "/")
	if p == "/v1" {
		return verdictDeny
	}
	probe := &http.Request{Method: method, URL: &url.URL{Path: p}, Host: "gate"}
	if _, pattern := g.closed.Handler(probe); pattern != "" {
		return verdictDeny
	}
	if method == http.MethodGet || method == http.MethodHead {
		if _, pattern := g.reads.Handler(probe); pattern != "" {
			return verdictRead
		}
		return verdictDeny
	}
	if _, pattern := g.writes.Handler(probe); pattern != "" {
		return verdictWrite
	}
	return verdictDeny
}

// check 报告转发这个请求（r 是改写成侧车路径 /v1/… 的请求）是否被允许。
// 检查收件箱决定时会读请求正文，读完原样放回。
func (g *routeGate) check(r *http.Request) *Error {
	switch g.verdictOf(r.Method, r.URL.Path) {
	case verdictRead:
		return nil
	case verdictWrite:
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/inbox/") && strings.HasSuffix(strings.TrimRight(r.URL.Path, "/"), "/resolve") {
			return inboxResolution(r)
		}
		return nil
	}
	return coded(CodeBypassForbidden, "这条工作台接口不开放：%s %s", r.Method, r.URL.Path)
}

// inboxResolution 只放行收件箱里的拒绝与回答。放行一类的决定（上游的 allow、once、always*、readonly_session、
// this_run、always_task）不开放：普通对话没有项目访问权，写入、检查要先创建任务（规格 FR-703）；
// 「以后都允许」一类的持久授权在任何情况下都不留给以后的运行（规格 FR-711）。
// 没有正文或没有 resolution 时放行：上游按拒绝处理。
func inboxResolution(r *http.Request) *Error {
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil || len(raw) > limit {
		return coded(CodeBypassForbidden, "无法核对收件箱决定的内容")
	}
	var body struct {
		Resolution json.RawMessage `json:"resolution"`
	}
	if len(bytes.TrimSpace(raw)) > 0 && json.Unmarshal(raw, &body) != nil {
		return coded(CodeBypassForbidden, "无法核对收件箱决定的内容")
	}
	if len(body.Resolution) == 0 {
		return nil // 没有正文或没有 resolution：上游按拒绝处理
	}
	var res *string
	if json.Unmarshal(body.Resolution, &res) != nil || res == nil {
		return coded(CodeBypassForbidden, "无法核对收件箱决定的内容")
	}
	value := strings.ToLower(strings.TrimSpace(*res))
	if grantResolution(value) {
		return coded(CodeBypassForbidden, "普通对话不开放放行类的决定：写入与检查请创建任务")
	}
	return nil // 拒绝（deny、superseded）与回答正文
}

// grantResolution 报告一个决定值是否会放行动作。词汇表取自上游：coworker/engine.py 的 ApprovalOutcome、
// server/manager.py 的 approval_outcome。
func grantResolution(res string) bool {
	switch res {
	case "allow", "always", "always_task", "once", "readonly_session", "this_run":
		return true
	}
	return strings.HasPrefix(res, "always_")
}

func dotSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

// allowFrame 报告浏览器经 /workbench/ws/ 发给侧车的一条消息是否放行（contracts/workbench-api.md 第 1 节「会话授权」）。
//
// 普通对话只开放发消息、停止、回答提问、切换模型与拒绝（规格 FR-703）。其余不转发：
// 放行类的批准与各类应答（写入、检查要先创建任务）、目录授予与模式切换（普通对话没有项目访问权）、
// 「仍然允许」、重新触发（请重新发送）。模型由网关的组授权，所以切换模型不会绕过网关。
// 受管理的运行只订阅、不通过帧批准或改模式：按会话的判定在连接入口问侧车（T721，见 allowManagedFrame）。
func allowFrame(opcode byte, payload []byte) *Error {
	if opcode == 0x8 || opcode == 0x9 || opcode == 0xA { // close、ping、pong
		return nil
	}
	if opcode != 0x1 {
		return coded(CodeBypassForbidden, "工作台连接只接受文本消息")
	}
	var m struct {
		Type     string `json:"type"`
		Decision string `json:"decision"`
	}
	if json.Unmarshal(payload, &m) != nil || m.Type == "" {
		return coded(CodeBypassForbidden, "无法识别的工作台消息")
	}
	switch m.Type {
	case "user_message", "interrupt", "question_response", "set_model":
		return nil
	case "approval":
		if strings.EqualFold(strings.TrimSpace(m.Decision), "deny") {
			return nil
		}
		return coded(CodeBypassForbidden, "普通对话不开放放行类的决定：写入与检查请创建任务")
	case "retry":
		return coded(CodeBypassForbidden, "不能在这里重新触发：请重新发送消息")
	case "set_mode":
		return coded(CodeBypassForbidden, "普通对话不能更改执行模式：写入与检查请创建任务")
	case "directory_response", "plan_response", "tool_response", "connector_response", "team_response", "items_response", "allow_anyway":
		return coded(CodeBypassForbidden, "普通对话没有项目访问权：写入与检查请创建任务")
	}
	return coded(CodeBypassForbidden, "这种工作台消息不开放：%s", m.Type)
}

// allowManagedFrame 报告受管任务会话里浏览器发来的消息是否放行（contracts/workbench-api.md 第 1 节「会话授权」、第 3 节「会话受管判定」）：
// 受管任务只订阅，控制帧（ping、pong、close）照常转发；所有数据消息一律不转发——批准（含拒绝）、重试、
// 改模式、切模型、发消息、停止与各类应答都不经连接，决定与控制走 TGW 的任务接口（/api/workbench/tasks/{taskId}/…）。
// 受管判定由 TGW 在升级前询问侧车（GET /internal/tgw/sessions/{session_id}/managed）。
func allowManagedFrame(opcode byte, _ []byte) *Error {
	if opcode == 0x8 || opcode == 0x9 || opcode == 0xA {
		return nil
	}
	return errManagedReadOnly
}
