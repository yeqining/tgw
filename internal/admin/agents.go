package admin

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"tgw/internal/agent"
	"tgw/internal/crypto"
	"tgw/internal/model"
	"tgw/internal/store"
)

// Scheduler 是任务调度器暴露给接口层的钩子。调度器在启动时把它注入；为 nil 时（调度器未运行）
// 与任务相关的写接口返回 503，停用 agent 只吊销 Key。
// 接口层只通过它递交变更与读取任务，不直接改任务表——任务的状态只由调度器迁移。
type Scheduler interface {
	// 受管执行的待办与权限（006 契约第 12 节）。
	ExecutionSnapshot(context.Context, int64) (*model.ExecutionSnapshot, error)
	ManagedSpecFiles(context.Context, *model.ProjectSpec, *model.WorkerBinding, string) (map[string]string, error)
	DecideExecution(context.Context, int64, string, model.ExecutionDecision) (*model.ExecutionSnapshot, error)
	RestrictExecution(context.Context, int64, model.ExecutionRestrict) (*model.ExecutionSnapshot, error)
	ExecutionEvents(context.Context, int64, int64, int) (*model.ExecutionEventsPage, error)
	ClearExecutionSession(context.Context, int64, model.ExecutionSessionClear) (*model.ExecutionSnapshot, error)
	// PauseAgentFor 终止该 agent 正在执行的全部任务并把它们置为已暂停（保留会话标识）。
	PauseAgentFor(ctx context.Context, agentID int64) error
	// PrepareSubmit 校验一个待受理的任务并组装完整提示词，不写库。
	// 被拒绝时返回 *scheduler.SubmitError（接口层映射为 422，code 与附带数据取自其中）。
	PrepareSubmit(ctx context.Context, in store.TaskInput) (store.TaskInput, error)
	// Submit 受理一个任务（应先经过 PrepareSubmit）。
	Submit(ctx context.Context, in store.TaskInput) (*model.Task, error)
	// Cancel 取消任务：任何非终态都可以，正在执行的终止进程。
	Cancel(ctx context.Context, id int64) (*model.Task, error)
	// Pause 暂停任务；正在执行的终止进程并保留会话。
	Pause(ctx context.Context, id int64) (*model.Task, error)
	// Resume 让已暂停或让路中的任务回到排队。
	Resume(ctx context.Context, id int64) (*model.Task, error)
	// Retry 对失败的任务是手动重试，对等待额度的任务是立即重试。
	Retry(ctx context.Context, id int64) (*model.Task, error)
	// SetPriority 修改优先级，随后让路规则重算。
	SetPriority(ctx context.Context, id int64, p model.TaskPriority) (*model.Task, error)
	// Reconfigure 在调度设置变化后调用：让调度器重新读设置并跑一轮。
	Reconfigure()
	// ActiveRunDirs 返回当前正在执行中的任务运行目录列表，供 .tmp 清理跳过（FR-225）。
	ActiveRunDirs() []string
}

// agentView 是 agent 对象（contracts/dashboard-api.md 2.2）。
type agentView struct {
	ID               int64        `json:"id"`
	Kind             string       `json:"kind"`
	Name             string       `json:"name"`
	SupportsSubagent bool         `json:"supportsSubagent"`
	ExePath          string       `json:"exePath"`
	Version          string       `json:"version"`
	Enabled          bool         `json:"enabled"`
	UnattendedAck    bool         `json:"unattendedAck"`
	CmdTemplate      string       `json:"cmdTemplate"`
	MaxRunMS         *int64       `json:"maxRunMs"`
	MaxConcurrent    *int         `json:"maxConcurrent"`
	BaseURL          string       `json:"baseUrl"`
	Key              *agentKeyRef `json:"key"`
	Main             *tierView    `json:"main"`
	Subagent         *tierView    `json:"subagent"`
	RunningCount     int          `json:"runningCount"`
	CreatedAt        int64        `json:"createdAt"`
	UpdatedAt        int64        `json:"updatedAt"`
	// Managed 只对受管种类（openworker）出现，其余种类省略这个字段。
	Managed *managedView `json:"managed,omitempty"`
}

type agentKeyRef struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Hint   string `json:"hint"`
	Status string `json:"status"`
}

type tierView struct {
	GroupID    int64           `json:"groupId"`
	GroupLabel string          `json:"groupLabel"`
	ModelName  string          `json:"modelName"`
	Usage      store.TierUsage `json:"usage"`
}

// managedView 是受管种类在 agent 视图里的 managed 字段（006 contracts/execution.md 第 5 节）。
// 自检结果不落库：每次读取现算，包换了结果就跟着变。
type managedView struct {
	Version      string   `json:"version"`
	Protocol     int      `json:"protocol"`
	SelfTest     string   `json:"selfTest"`
	Reason       string   `json:"reason"`
	Capabilities []string `json:"capabilities"`
}

// managedDir 是受管引擎所在的目录：API.ManagedDir 优先，否则 tgw.exe 所在的目录。
func (a *API) managedDir() string {
	if a.ManagedDir != "" {
		return a.ManagedDir
	}
	return agent.ManagedDir()
}

// discoverManaged 做一次发现与自检。
func (a *API) discoverManaged(ctx context.Context) agent.Managed {
	return agent.Discover(ctx, a.managedDir())
}

// groupInfo 是 group_invalid 错误里附带的可用 token group（contracts 2.3）。
// token group 没有独立的名称，Label 取它的模型名（全局唯一）。
type groupInfo struct {
	ID        int64  `json:"id"`
	Label     string `json:"label"`
	ModelName string `json:"modelName"`
}

func (a *API) agentView(ctx context.Context, snap *model.Snapshot, p *model.AgentProfile) *agentView {
	v := &agentView{
		ID: p.ID, Kind: string(p.Kind), Name: p.Name, SupportsSubagent: p.SupportsSubagent(),
		ExePath: p.ExePath, Version: p.Version, Enabled: p.Enabled, UnattendedAck: p.UnattendedAck,
		CmdTemplate: p.CmdTemplate, MaxRunMS: p.MaxRunMS, MaxConcurrent: p.MaxConcurrent, BaseURL: p.BaseURL,
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
		Main: &tierView{},
	}
	if p.KeyID != nil {
		if k := snap.Keys[*p.KeyID]; k != nil {
			v.Key = &agentKeyRef{ID: k.ID, Name: k.Name, Hint: k.KeyHint, Status: string(k.Status)}
		}
	}
	tiers, _ := a.Store.TiersOf(ctx, p.ID)
	for _, tr := range tiers {
		tv := a.tierView(ctx, p, tr)
		if tr.Tier == model.TierMain {
			v.Main = tv
		} else {
			v.Subagent = tv
		}
	}
	v.RunningCount, _ = a.Store.RunningCount(ctx, &p.ID)
	if p.Kind == model.KindOpenWorker {
		m := a.discoverManaged(ctx)
		v.Managed = &managedView{Version: m.Version, Protocol: m.Protocol, SelfTest: string(m.SelfTest),
			Reason: m.Reason, Capabilities: m.Capabilities}
	}
	return v
}

func (a *API) tierView(ctx context.Context, p *model.AgentProfile, tr model.AgentTier) *tierView {
	tv := &tierView{GroupID: tr.TokenGroupID}
	if g := a.Snap.Load().Groups[tr.TokenGroupID]; g != nil {
		tv.GroupLabel, tv.ModelName = g.ModelName, g.ModelName
	}
	if p.KeyID != nil {
		tv.Usage, _ = a.Store.TierUsage(ctx, *p.KeyID, tr.TokenGroupID)
	}
	return tv
}

// groupInvalid 构造 group_invalid 错误，附带当前可用的 token group 列表。
func (a *API) groupInvalid(msg string) error {
	snap := a.Snap.Load()
	ids := make([]int64, 0, len(snap.Groups))
	for id := range snap.Groups {
		ids = append(ids, id)
	}
	sortInts(ids)
	list := make([]groupInfo, 0, len(ids))
	for _, id := range ids {
		g := snap.Groups[id]
		list = append(list, groupInfo{ID: g.ID, Label: g.ModelName, ModelName: g.ModelName})
	}
	if len(list) == 0 {
		msg += "（数据库里还没有 token group，请先到 token group 页建一个）"
	}
	return &codedErr{status: http.StatusUnprocessableEntity, code: "group_invalid", msg: msg, extra: map[string]any{"groups": list}}
}

// scanAgents 扫描本机（contracts 2.1）。请求可带 paths 覆盖本次扫描范围；默认用设置里的 scanPaths 加 PATH。
func (a *API) scanAgents(w http.ResponseWriter, r *http.Request) {
	req, ok := decode[struct {
		Paths []string `json:"paths"`
	}](w, r)
	if !ok {
		return
	}
	// 默认范围：PATH + 设置里的 scanPaths + 登记表的候选位置；请求带 paths 时覆盖（只扫给出的目录）
	paths := req.Paths
	if len(paths) == 0 {
		paths = pathList()
		paths = append(paths, a.Snap.Load().Settings.Schedule.ScanPaths...)
		for _, ki := range agent.Kinds() {
			paths = append(paths, ki.Candidates()...)
		}
	}
	found := agent.Scan(r.Context(), agent.ScanOptions{Paths: paths})
	list, _ := a.Store.ListAgents(r.Context())
	registered := []int64{}
	for _, p := range list {
		registered = append(registered, p.ID)
	}
	// 受管引擎与请求里的 paths 无关：只从发行清单的固定位置发现；包里没有它时是 null。
	// 它不在 agent.Kinds() 的登记表里，所以上面的 Scan 不会按名字找到任何同名程序。
	var managed any
	if m := a.discoverManaged(r.Context()); m.Present {
		managed = managedView{Version: m.Version, Protocol: m.Protocol, SelfTest: string(m.SelfTest),
			Reason: m.Reason, Capabilities: m.Capabilities}
	}
	writeJSON(w, http.StatusOK, map[string]any{"found": found, "registered": registered, "managed": managed})
}

// pathList 返回 PATH 里的目录（按顺序）。
func pathList() []string { return filepath.SplitList(os.Getenv("PATH")) }

func (a *API) listAgents(w http.ResponseWriter, r *http.Request) {
	snap := a.Snap.Load()
	list, err := a.Store.ListAgents(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	out := []*agentView{}
	for _, p := range list {
		out = append(out, a.agentView(r.Context(), snap, p))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) getAgent(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	p, err := a.Store.GetAgent(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a.agentView(r.Context(), a.Snap.Load(), p))
}

// agentReq 是登记与修改的请求体。
type agentReq struct {
	Kind          *string `json:"kind"`
	Name          *string `json:"name"`
	ExePath       *string `json:"exePath"`
	Version       *string `json:"version"`
	CmdTemplate   *string `json:"cmdTemplate"`
	MaxRunMS      *int64  `json:"maxRunMs"`
	MaxConcurrent *int    `json:"maxConcurrent"`
}

func (a *API) createAgent(w http.ResponseWriter, r *http.Request) {
	req, ok := decode[agentReq](w, r)
	if !ok {
		return
	}
	if req.Kind == nil || req.Name == nil {
		writeError(w, http.StatusBadRequest, "missing_fields", "登记 agent 需要 kind 与 name")
		return
	}
	// 受管种类的可执行路径由 TGW 从包里取，不必给（带了也被忽略）；其余种类必须给。
	if req.ExePath == nil && model.AgentKind(*req.Kind) != model.KindOpenWorker {
		writeError(w, http.StatusBadRequest, "missing_fields", "登记 agent 需要 kind、name 与 exePath")
		return
	}
	if !model.AgentKind(*req.Kind).Valid() {
		writeError(w, http.StatusBadRequest, "unknown_kind", "未知的 agent 种类")
		return
	}
	in := store.AgentInput{Kind: model.AgentKind(*req.Kind), Name: *req.Name,
		ExePath: deref(req.ExePath), Version: deref(req.Version), CmdTemplate: deref(req.CmdTemplate),
		MaxRunMS: req.MaxRunMS, MaxConcurrent: req.MaxConcurrent}
	if in.Kind == model.KindOpenWorker {
		// 受管种类：路径与版本由 TGW 从包里取，请求体里的值不采信（006 contracts/execution.md 第 5 节）。
		if req.CmdTemplate != nil && *req.CmdTemplate != "" {
			writeError(w, http.StatusUnprocessableEntity, "managed_field_not_allowed", "受管引擎不接受命令模板")
			return
		}
		m := a.discoverManaged(r.Context())
		if m.SelfTest != agent.SelfTestOK {
			writeError(w, http.StatusUnprocessableEntity, "managed_self_test_failed", m.Reason)
			return
		}
		in.ExePath, in.Version, in.CmdTemplate = m.ExePath, m.Version, ""
	}
	var created *model.AgentProfile
	if !a.mutateAs(w, "agent", func(ctx context.Context) error {
		p, err := a.Store.CreateAgent(ctx, in)
		if err != nil {
			return a.translateAgentErr(err)
		}
		created = p
		configEvent(ctx, a.Store, a.Clock.Now(), "created", "agent", p.ID, p.Name)
		return nil
	}) {
		return
	}
	writeJSON(w, http.StatusCreated, a.agentView(r.Context(), a.Snap.Load(), created))
}

func (a *API) patchAgent(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	req, ok := decode[agentReq](w, r)
	if !ok {
		return
	}
	var updated *model.AgentProfile
	if !a.mutateAs(w, "agent", func(ctx context.Context) error {
		cur, err := a.Store.GetAgent(ctx, id)
		if err != nil {
			return err
		}
		// 受管种类由 TGW 按固定的命令行启动，不接受命令模板（002 起 PATCH 本来就不提供改可执行路径）。
		if cur.Kind == model.KindOpenWorker && req.CmdTemplate != nil && *req.CmdTemplate != "" {
			return coded(http.StatusUnprocessableEntity, "managed_field_not_allowed", "受管引擎不接受命令模板：它由 TGW 按固定的命令行启动")
		}
		p, err := a.Store.UpdateAgent(ctx, id, store.AgentInput{Name: derefOr(req.Name, cur.Name),
			CmdTemplate: derefOr(req.CmdTemplate, cur.CmdTemplate), MaxRunMS: derefOrPtr(req.MaxRunMS, cur.MaxRunMS),
			MaxConcurrent: derefOrIntPtr(req.MaxConcurrent, cur.MaxConcurrent)})
		if err != nil {
			return a.translateAgentErr(err)
		}
		updated = p
		configEvent(ctx, a.Store, a.Clock.Now(), "updated", "agent", p.ID, p.Name)
		return nil
	}) {
		return
	}
	writeJSON(w, http.StatusOK, a.agentView(r.Context(), a.Snap.Load(), updated))
}

func derefOr(s *string, def string) string {
	if s == nil {
		return def
	}
	return *s
}

func derefOrPtr(v *int64, def *int64) *int64 {
	if v == nil {
		return def
	}
	return v
}

func derefOrIntPtr(v *int, def *int) *int {
	if v == nil {
		return def
	}
	return v
}

// enableAgent 启用 agent（contracts 2.3）：必须带 ackUnattended 与 mainGroupId。成功时响应含 Key 明文——仅此一次。
func (a *API) enableAgent(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	req, ok := decode[struct {
		AckUnattended  bool   `json:"ackUnattended"`
		MainGroupID    *int64 `json:"mainGroupId"`
		AckManagedRisk bool   `json:"ackManagedRisk"`
	}](w, r)
	if !ok {
		return
	}
	if !req.AckUnattended {
		writeError(w, http.StatusUnprocessableEntity, "unattended_ack_required", "启用 agent 前必须确认无人值守的风险（agent 将跳过它自身的权限确认运行）")
		return
	}
	// 受管种类的两条（006 contracts/execution.md 第 5 节）：先看自检，再要风险确认。
	// 自检不过时把原因给出来，使用者不必先确认一个用不了的引擎。
	if p, err := a.Store.GetAgent(r.Context(), id); err == nil && p.Kind == model.KindOpenWorker {
		if m := a.discoverManaged(r.Context()); m.SelfTest != agent.SelfTestOK {
			writeError(w, http.StatusUnprocessableEntity, "managed_self_test_failed", m.Reason)
			return
		}
		if !req.AckManagedRisk {
			writeError(w, http.StatusUnprocessableEntity, "managed_risk_ack_required",
				"启用受管引擎前必须确认它的风险：引擎能读取任务指定的目录、选中的内容会经网关送往模型、会在授权范围内写文件并消耗额度")
			return
		}
	}
	if req.MainGroupID == nil || !a.groupExists(*req.MainGroupID) {
		fail(w, a.groupInvalid("主配置的 token group 缺省或不存在"))
		return
	}
	var (
		updated *model.AgentProfile
		plain   string
	)
	if !a.mutateAs(w, "agent", func(ctx context.Context) error {
		// 接入地址由 TGW 自己决定（本进程的监听地址），不接受请求体里的值：agent 在本机运行，
		// 把它指向别的网关等于把 Key 交给别人。
		p, plaintext, err := a.Store.EnableAgent(ctx, id, store.EnableAgentInput{AckUnattended: true,
			MainGroupID: *req.MainGroupID, BaseURL: a.GatewayBaseURL()})
		if err != nil {
			return err
		}
		updated, plain = p, plaintext
		configEvent(ctx, a.Store, a.Clock.Now(), "enabled", "agent", p.ID, p.Name)
		return nil
	}) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": updated.ID, "enabled": true, "baseUrl": updated.BaseURL,
		"keyPlaintext": plain, "keyHint": crypto.Hint(plain),
	})
}

// GatewayBaseURL 返回交给 agent 的接入地址：本进程实际监听的地址与端口。启用 agent 时写进它的配置，
// 启动任务调度器时作为 agent 的 BaseURL——两处必须是同一个地址。
// 监听在通配地址上时用回环地址（agent 与 TGW 在同一台机器上运行，与启动时打印的看板地址同一规则）。
func (a *API) GatewayBaseURL() string {
	addr, port, _ := a.Listen()
	if addr == "" || addr == "0.0.0.0" || addr == "::" || addr == "[::]" {
		addr = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(addr, strconv.Itoa(port))
}

// disableAgent 停用 agent：先让调度器暂停它正在执行的任务（FR-104），再吊销 Key。
func (a *API) disableAgent(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	if !a.mutateAs(w, "agent", func(ctx context.Context) error {
		if a.Scheduler != nil {
			if err := a.Scheduler.PauseAgentFor(ctx, id); err != nil {
				return err
			}
		}
		if err := a.Store.DisableAgent(ctx, id); err != nil {
			return err
		}
		configEvent(ctx, a.Store, a.Clock.Now(), "disabled", "agent", id, "")
		return nil
	}) {
		return
	}
	updated, err := a.Store.GetAgent(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a.agentView(r.Context(), a.Snap.Load(), updated))
}

// groupExists 报告某个 token group 是否存在。
func (a *API) groupExists(id int64) bool { return a.Snap.Load().Groups[id] != nil }

// setTier 设置某一档的 token group（contracts 2.4 的两个 PUT）。
func (a *API) setTier(w http.ResponseWriter, r *http.Request, id int64, tier model.AgentTierName, groupID int64) {
	if !a.groupExists(groupID) {
		fail(w, a.groupInvalid("token group 不存在"))
		return
	}
	var updated *model.AgentProfile
	if !a.mutateAs(w, "agent", func(ctx context.Context) error {
		p, err := a.Store.SetTierTx(ctx, nil, id, tier, groupID)
		if err != nil {
			return a.translateAgentErr(err)
		}
		updated = p
		configEvent(ctx, a.Store, a.Clock.Now(), "tier_set", "agent", p.ID, p.Name)
		return nil
	}) {
		return
	}
	writeJSON(w, http.StatusOK, a.agentView(r.Context(), a.Snap.Load(), updated))
}

// translateAgentErr 把存储层的语义错误翻译成接口错误码（contracts 2.4、第 5 节）。
func (a *API) translateAgentErr(err error) error {
	switch {
	case errors.Is(err, store.ErrTierConflict):
		return coded(http.StatusConflict, "group_unchanged", "两档不能相同，请先清除或修改子 agent 配置")
	case errors.Is(err, store.ErrUnchanged):
		return coded(http.StatusConflict, "group_unchanged", "这一档已经使用这个 token group，没有变化")
	case errors.Is(err, store.ErrAgentDisabled):
		return coded(http.StatusConflict, "agent_disabled", "只能对已启用的 agent 操作，请先启用它")
	case errors.Is(err, store.ErrSubagentUnsupported):
		return coded(http.StatusUnprocessableEntity, "subagent_unsupported", "这种 agent 不支持子 agent 配置")
	case errors.Is(err, store.ErrManagedAlreadyRegistered):
		return coded(http.StatusConflict, "managed_already_registered", "已经登记过一个受管引擎：一个 TGW 只带一份，请直接使用已有的那一个")
	case errors.Is(err, store.ErrManagedFieldNotAllowed):
		return coded(http.StatusUnprocessableEntity, "managed_field_not_allowed", "受管引擎不接受命令模板：它由 TGW 按固定的命令行启动")
	}
	return err
}

func (a *API) putSubagent(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	req, ok := decode[struct {
		GroupID *int64 `json:"groupId"`
	}](w, r)
	if !ok {
		return
	}
	if req.GroupID == nil {
		fail(w, a.groupInvalid("请指定子 agent 配置的 token group"))
		return
	}
	a.setTier(w, r, id, model.TierSubagent, *req.GroupID)
}

func (a *API) putMainGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	req, ok := decode[struct {
		GroupID *int64 `json:"groupId"`
	}](w, r)
	if !ok {
		return
	}
	if req.GroupID == nil {
		fail(w, a.groupInvalid("请指定主配置的 token group"))
		return
	}
	a.setTier(w, r, id, model.TierMain, *req.GroupID)
}

func (a *API) deleteSubagent(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	if !a.mutateAs(w, "agent", func(ctx context.Context) error {
		if err := a.Store.DeleteTierTx(ctx, nil, id, model.TierSubagent); err != nil {
			return err
		}
		configEvent(ctx, a.Store, a.Clock.Now(), "subagent_cleared", "agent", id, "")
		return nil
	}) {
		return
	}
	updated, err := a.Store.GetAgent(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a.agentView(r.Context(), a.Snap.Load(), updated))
}

// deleteAgent 删除登记：已启用的需先停用；仍有非终态任务指定它时拒绝（agent_in_use）。
func (a *API) deleteAgent(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	if !a.mutateAs(w, "agent", func(ctx context.Context) error {
		n, err := a.Store.ActiveTasksForAgent(ctx, id)
		if err != nil {
			return err
		}
		if n > 0 {
			return coded(http.StatusConflict, "agent_in_use", "仍有未结束的任务指定了这个 agent，请先取消或等待它们结束")
		}
		if err := a.Store.DeleteAgent(ctx, id); err != nil {
			if errors.Is(err, store.ErrAgentEnabled) {
				return coded(http.StatusConflict, "agent_enabled", "已启用的 agent 不能删除，请先停用")
			}
			return err
		}
		configEvent(ctx, a.Store, a.Clock.Now(), "deleted", "agent", id, "")
		return nil
	}) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
