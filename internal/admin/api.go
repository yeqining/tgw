package admin

import (
	"context"
	"net/http"
	"strconv"
	"sync"

	"tgw/internal/health"
	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/threshold"
	"tgw/internal/workbench"
	"tgw/internal/workspace"
)

// ProbeFunc 执行一次立即检测。
type ProbeFunc func(ctx context.Context, upstreamID int64) (ProbeResult, error)

// ModelProbeResult 是对一个模型的一次探测结果（contracts/dashboard-api.md 第 5 节）。
type ModelProbeResult struct {
	Model        string `json:"model"`
	OK           bool   `json:"ok"`
	Status       int    `json:"status"`
	DurationMS   int64  `json:"durationMs"`
	InputTokens  *int64 `json:"inputTokens"`
	OutputTokens *int64 `json:"outputTokens"`
	ErrorHint    string `json:"errorHint"`
}

// ProbeResult 是一次立即检测的结果（contracts/dashboard-api.md 第 5 节）：对该上游的每个模型各探测一次，
// Results 逐个模型给出；外层字段是汇总，全部成功时 OK 为真。
type ProbeResult struct {
	OK           bool               `json:"ok"`
	Status       int                `json:"status"`
	DurationMS   int64              `json:"durationMs"`
	InputTokens  *int64             `json:"inputTokens"`
	OutputTokens *int64             `json:"outputTokens"`
	ErrorHint    string             `json:"errorHint"`
	Results      []ModelProbeResult `json:"results"`
}

// API 是看板后端接口。
type API struct {
	Store  *store.Store
	Snap   *model.Holder
	Health *health.Manager
	Engine *threshold.Engine
	Clock  model.Clock
	// Probe 执行立即检测；为空时该接口返回 503。
	Probe ProbeFunc
	// DraftSpec 使用所选 Token 组生成规范正文。
	DraftSpec func(context.Context, int64, string) (string, int)
	// FetchModels 按接口地址、协议与凭据读取上游的模型列表（新增上游时使用，凭据来自表单）。
	// 为空时该接口返回 503。
	FetchModels func(ctx context.Context, target ModelsTarget) ([]string, error)
	// EffectiveListen 返回当前进程实际监听的地址与端口（测试里替换它）。
	EffectiveListen func() (string, int)
	// ManagedDir 是受管引擎（发行清单、宿主与 runner）所在的目录。为空时用 tgw.exe 所在的目录——
	// 引擎随包交付、位置固定，不从 PATH 或扫描目录里找（006 contracts/execution.md 第 5 节）。测试里替换它。
	ManagedDir string
	// ListenOverride 是启动参数对监听地址的覆盖（环境变量 TGW_LISTEN）。不为空时以它为准，
	// 设置页里的监听地址不作用于本次运行，看板上会说明。
	ListenOverride *model.ListenSettings
	Version        string
	// Scheduler 是调度器的钩子（停用 agent 前暂停它的任务）；为 nil 时调度器未运行。
	Scheduler Scheduler
	// LegacyTasksRetired 为真时旧任务、验收与 agent 接口整体停用（008 T703、FR-719）：v0.5 起主程序不再
	// 装配旧调度器，不读、不写、不展示旧任务。进程内测试默认为假，仍可注入调度器走旧路径；阶段四删除这些接口。
	LegacyTasksRetired bool
	// Workbench 是 v0.5 任务工作台的侧车托管（internal/workbench，008 T704）。/workbench/ 的界面与代理、
	// 连接票据都经它；为 nil 时这些入口一律回答「工作台未启用」。
	Workbench *workbench.Manager
	// Layout 是 v0.3 的工作区目录布局（.tgw 与 .tmp）；兼容模式或测试未设时为 nil。
	Layout *workspace.Layout
	// RAG 是知识库语义索引与混合检索服务（v0.3 FR-238 到 FR-248）。为 nil 时按需惰性创建；
	// 测试里可以注入使用假嵌入服务的实例。
	RAG *RAGService

	guard *guard
	// ragOnce 保证 ragService 只创建一次 RAGService（包含向量文件的 mmap 句柄，不能重复创建）。
	ragOnce sync.Once
	ragSvc  *RAGService
	hub     *hub
	// mu 串行化写操作，保证「写数据库 → 刷新快照」是原子的，也保护 pendingTgwDir。
	mu            sync.Mutex
	ver           uint64
	pendingTgwDir string
}

// New 创建 API。
func New(st *store.Store, snap *model.Holder, h *health.Manager, th *threshold.Engine, clock model.Clock) *API {
	return &API{Store: st, Snap: snap, Health: h, Engine: th, Clock: clock, guard: newGuard(), hub: newHub()}
}

// Handler 返回 /api 的处理器。
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /api/session", a.session)
	// v0.5（008 T705）：工作台连接用的短时单次票据。/workbench/ 本身由 WorkbenchHandler 单独挂载。
	mux.HandleFunc("GET /api/workbench", a.getWorkbench)
	mux.HandleFunc("POST /api/workbench/ws-ticket", a.wsTicket)
	// v0.5（008 T712）：工作台启用、停用、重试与模型组列表（启用与专属 Key 归 TGW 管理）。
	mux.HandleFunc("GET /api/workbench/models", a.getWorkbenchModels)
	mux.HandleFunc("POST /api/workbench/enable", a.enableWorkbench)
	mux.HandleFunc("POST /api/workbench/disable", a.disableWorkbench)
	mux.HandleFunc("POST /api/workbench/retry", a.retryWorkbench)
	// v0.5（008 T711）：外联开关与授权的固定外联动作（经 TGW 校验后转给侧车）。
	mux.HandleFunc("GET /api/workbench/settings", a.getWorkbenchSettings)
	mux.HandleFunc("PATCH /api/workbench/settings", a.patchWorkbenchSettings)
	mux.HandleFunc("POST /api/workbench/features/{feature}/{action}", a.workbenchFeatureAction)
	// v0.5（008 T721、T724）：计划、任务与草稿派发接口。TGW 只做路径参数与守卫接线，
	// 校验与转发在 internal/workbench.Forward；任务只由侧车保存，不落 TGW 库。
	mux.HandleFunc("GET /api/workbench/plans", func(w http.ResponseWriter, r *http.Request) {
		sub := "plans"
		if q := r.URL.RawQuery; q != "" {
			sub += "?" + q
		}
		a.workbenchForward(w, r, sub)
	})
	mux.HandleFunc("POST /api/workbench/plans", func(w http.ResponseWriter, r *http.Request) {
		a.workbenchForward(w, r, "plans")
	})
	mux.HandleFunc("PATCH /api/workbench/plans/{id}", func(w http.ResponseWriter, r *http.Request) {
		a.workbenchForward(w, r, "plans/"+r.PathValue("id"))
	})
	mux.HandleFunc("DELETE /api/workbench/plans/{id}", func(w http.ResponseWriter, r *http.Request) {
		a.workbenchForward(w, r, "plans/"+r.PathValue("id"))
	})
	mux.HandleFunc("POST /api/workbench/plans/{id}/run", func(w http.ResponseWriter, r *http.Request) {
		a.workbenchForward(w, r, "plans/"+r.PathValue("id")+"/run")
	})
	mux.HandleFunc("GET /api/workbench/tasks", func(w http.ResponseWriter, r *http.Request) {
		sub := "tasks"
		if q := r.URL.RawQuery; q != "" {
			sub += "?" + q
		}
		a.workbenchForward(w, r, sub)
	})
	mux.HandleFunc("GET /api/workbench/tasks/{taskId}", func(w http.ResponseWriter, r *http.Request) {
		a.workbenchForward(w, r, "tasks/"+r.PathValue("taskId"))
	})
	for _, action := range []string{"decisions", "acceptance", "rework", "priority", "pause", "resume", "cancel", "retry"} {
		action := action
		mux.HandleFunc("POST /api/workbench/tasks/{taskId}/"+action, func(w http.ResponseWriter, r *http.Request) {
			a.workbenchForward(w, r, "tasks/"+r.PathValue("taskId")+"/"+action)
		})
	}
	mux.HandleFunc("POST /api/workbench/tasks/{taskId}/budget/append", func(w http.ResponseWriter, r *http.Request) {
		a.workbenchForward(w, r, "tasks/"+r.PathValue("taskId")+"/budget/append")
	})
	// v0.5（T734）：草稿批量派发在 admin 校验并冻结后交给侧车；成功才在一个事务里标记本地草稿。
	mux.HandleFunc("POST /api/workbench/drafts/dispatch", a.workbenchDraftsDispatch)
	mux.HandleFunc("GET /api/stream", a.hub.handleStream)
	mux.HandleFunc("GET /api/overview", a.overview)
	mux.HandleFunc("GET /api/stats/series", a.series)
	mux.HandleFunc("GET /api/stats/cache", a.cacheStats)

	mux.HandleFunc("GET /api/upstreams", a.listUpstreams)
	mux.HandleFunc("POST /api/upstreams", a.createUpstream)
	mux.HandleFunc("GET /api/upstreams/{id}", a.getUpstream)
	mux.HandleFunc("PATCH /api/upstreams/{id}", a.patchUpstream)
	mux.HandleFunc("DELETE /api/upstreams/{id}", a.deleteUpstream)
	mux.HandleFunc("GET /api/upstreams/{id}/delete-impact", a.upstreamImpact)
	mux.HandleFunc("POST /api/upstreams/{id}/pin", a.pin(true))
	mux.HandleFunc("POST /api/upstreams/{id}/unpin", a.pin(false))
	mux.HandleFunc("POST /api/upstreams/{id}/relist", a.relist)
	mux.HandleFunc("POST /api/upstreams/{id}/probe", a.probe)
	mux.HandleFunc("POST /api/upstreams/models", a.upstreamModels)

	mux.HandleFunc("GET /api/groups", a.listGroups)
	mux.HandleFunc("POST /api/groups", a.createGroup)
	mux.HandleFunc("GET /api/groups/{id}", a.getGroup)
	mux.HandleFunc("PATCH /api/groups/{id}", a.patchGroup)
	mux.HandleFunc("DELETE /api/groups/{id}", a.deleteGroup)
	mux.HandleFunc("GET /api/groups/{id}/delete-impact", a.groupImpact)

	mux.HandleFunc("GET /api/keys", a.listKeys)
	mux.HandleFunc("POST /api/keys", a.createKey)
	mux.HandleFunc("GET /api/keys/{id}", a.getKey)
	mux.HandleFunc("PATCH /api/keys/{id}", a.patchKey)
	mux.HandleFunc("DELETE /api/keys/{id}", a.deleteKey)
	mux.HandleFunc("POST /api/keys/{id}/disable", a.keyStatus(model.KeyDisabled))
	mux.HandleFunc("POST /api/keys/{id}/enable", a.keyStatus(model.KeyActive))
	mux.HandleFunc("POST /api/keys/{id}/revoke", a.keyStatus(model.KeyRevoked))

	mux.HandleFunc("GET /api/thresholds", a.listThresholds)
	mux.HandleFunc("POST /api/thresholds", a.createThreshold)
	mux.HandleFunc("PATCH /api/thresholds/{id}", a.patchThreshold)
	mux.HandleFunc("DELETE /api/thresholds/{id}", a.deleteThreshold)

	mux.HandleFunc("GET /api/calls", a.listCalls)
	mux.HandleFunc("GET /api/calls/{id}", a.getCall)
	mux.HandleFunc("GET /api/events", a.listEvents)
	mux.HandleFunc("GET /api/settings", a.getSettings)
	mux.HandleFunc("PUT /api/settings", a.putSettings)

	// 任务（contracts/dashboard-api.md 第 1 节、第 4 节）。cwds 是字面量段，比 {id} 更具体，
	// 所以 GET /api/tasks/cwds 不会被 GET /api/tasks/{id} 接走。
	mux.HandleFunc("GET /api/projects/{id}/acceptance", a.acceptanceConfig)
	mux.HandleFunc("PUT /api/projects/{id}/acceptance", a.acceptanceConfig)
	// v0.5（008 T703、FR-719）：旧任务、验收与 agent 接口挂在 legacy 上。主程序不再装配旧调度器，
	// 这些接口整体停用（LegacyTasksRetired，见 legacyTasks）：不读、不写、不展示旧任务。
	// 进程内测试仍可注入调度器走旧路径；阶段四（T739）连同实现一起删除。
	legacy := http.NewServeMux()
	legacy.HandleFunc("POST /api/tasks/{id}/acceptance/{action}", a.decideAcceptance)
	legacy.HandleFunc("GET /api/tasks", a.listTasks)
	legacy.HandleFunc("POST /api/tasks", a.createTask)
	legacy.HandleFunc("POST /api/tasks/preview", a.previewTask)
	legacy.HandleFunc("POST /api/tasks/{id}/execution/interactions/{interactionId}", a.executionDecision)
	legacy.HandleFunc("POST /api/tasks/{id}/execution/restrict", a.executionDecision)
	legacy.HandleFunc("GET /api/tasks/{id}/execution/events", a.executionEvents)
	legacy.HandleFunc("DELETE /api/tasks/{id}/execution/session", a.executionSessionClear)
	legacy.HandleFunc("GET /api/tasks/cwds", a.listTaskCwds)
	legacy.HandleFunc("POST /api/tasks/spec/draft", a.draftTaskSpec)
	legacy.HandleFunc("POST /api/tasks/spec/save", a.saveTaskSpec)
	legacy.HandleFunc("GET /api/tasks/{id}", a.getTask)
	legacy.HandleFunc("GET /api/tasks/{id}/prompt", a.getTaskPrompt)
	legacy.HandleFunc("PATCH /api/tasks/{id}", a.patchTask)
	legacy.HandleFunc("POST /api/tasks/{id}/{action}", a.taskAction)

	legacy.HandleFunc("POST /api/agents/scan", a.scanAgents)
	legacy.HandleFunc("GET /api/agents", a.listAgents)
	legacy.HandleFunc("POST /api/agents", a.createAgent)
	legacy.HandleFunc("GET /api/agents/{id}", a.getAgent)
	legacy.HandleFunc("PATCH /api/agents/{id}", a.patchAgent)
	legacy.HandleFunc("POST /api/agents/{id}/enable", a.enableAgent)
	legacy.HandleFunc("POST /api/agents/{id}/disable", a.disableAgent)
	legacy.HandleFunc("PUT /api/agents/{id}/subagent", a.putSubagent)
	legacy.HandleFunc("DELETE /api/agents/{id}/subagent", a.deleteSubagent)
	legacy.HandleFunc("PUT /api/agents/{id}/main-group", a.putMainGroup)
	legacy.HandleFunc("DELETE /api/agents/{id}", a.deleteAgent)

	retired := a.legacyTasks(legacy)
	mux.Handle("/api/tasks", retired)
	mux.Handle("/api/tasks/", retired)
	mux.Handle("/api/agents", retired)
	mux.Handle("/api/agents/", retired)

	// v0.3 项目工作区、Spec Kit 闭环与草稿队列（contracts/dashboard-api.md 第 1–3 节）
	mux.HandleFunc("POST /api/projects/inspect", a.inspectProject)
	mux.HandleFunc("GET /api/projects", a.listProjects)
	mux.HandleFunc("POST /api/projects", a.createProject)
	mux.HandleFunc("GET /api/projects/{id}", a.getProject)
	mux.HandleFunc("PATCH /api/projects/{id}", a.patchProject)
	mux.HandleFunc("DELETE /api/projects/{id}", a.deleteProject)

	mux.HandleFunc("GET /api/projects/{id}/specs", a.listProjectSpecs)
	mux.HandleFunc("POST /api/projects/{id}/specs", a.createProjectSpec)
	mux.HandleFunc("GET /api/projects/{id}/specs/{specId}", a.getProjectSpec)
	mux.HandleFunc("POST /api/projects/{id}/specs/{specId}/revise", a.reviseProjectSpec)
	mux.HandleFunc("POST /api/projects/{id}/specs/{specId}/confirm", a.confirmProjectSpec)
	mux.HandleFunc("POST /api/projects/{id}/specs/{specId}/generate-queue", a.generateSpecQueue)

	mux.HandleFunc("GET /api/projects/{id}/drafts", a.listProjectDrafts)
	mux.HandleFunc("POST /api/projects/{id}/drafts", a.createProjectDraft)
	mux.HandleFunc("PATCH /api/projects/{id}/drafts/{draftId}", a.patchProjectDraft)
	mux.HandleFunc("DELETE /api/projects/{id}/drafts/{draftId}", a.deleteProjectDraft)
	mux.HandleFunc("POST /api/projects/{id}/drafts/reorder", a.reorderProjectDrafts)
	mux.HandleFunc("POST /api/projects/{id}/drafts/dispatch", a.dispatchProjectDrafts)

	// v0.3 附件、项目记忆、本地知识库 RAG、系统配置与缓存清理（contracts/dashboard-api.md 第 4–7 节）
	mux.HandleFunc("GET /api/projects/{id}/attachments", a.listProjectAttachments)
	mux.HandleFunc("POST /api/projects/{id}/attachments", a.uploadProjectAttachment)
	mux.HandleFunc("DELETE /api/projects/{id}/attachments/{attId}", a.deleteProjectAttachment)

	mux.HandleFunc("GET /api/projects/{id}/memory", a.getProjectMemory)
	mux.HandleFunc("PUT /api/projects/{id}/memory", a.putProjectMemory)
	mux.HandleFunc("GET /api/projects/{id}/memory/files/{name}", a.getProjectMemoryFile)

	mux.HandleFunc("GET /api/rag/documents", a.listRAGDocuments)
	mux.HandleFunc("POST /api/rag/documents", a.createRAGDocument)
	mux.HandleFunc("GET /api/rag/documents/{docId}", a.getRAGDocument)
	mux.HandleFunc("DELETE /api/rag/documents/{docId}", a.deleteRAGDocument)
	mux.HandleFunc("GET /api/rag/search", a.searchRAG)

	// 知识库嵌入/重排模型配置、连接测试、索引状态与重新索引（contracts/dashboard-api.md 6.1 节）
	mux.HandleFunc("GET /api/rag/models/{kind}", a.getRAGModel)
	mux.HandleFunc("PUT /api/rag/models/{kind}", a.putRAGModel)
	mux.HandleFunc("POST /api/rag/models/{kind}/test", a.testRAGModel)
	mux.HandleFunc("GET /api/rag/index-state", a.getRAGIndexState)
	mux.HandleFunc("POST /api/rag/reindex", a.reindexRAG)

	mux.HandleFunc("GET /api/system/storage", a.getSystemStorage)
	mux.HandleFunc("PUT /api/system/storage", a.putSystemStorage)
	mux.HandleFunc("POST /api/system/cache/clean", a.cleanSystemCache)
	return a.guard.wrap(mux)
}

// legacyTasks 包住旧任务与 agent 的接口。主程序不再装配旧调度器，并把 LegacyTasksRetired 置真（008 T703、FR-719），
// 这些接口整体停用：不读、不写、不展示旧任务，旧记录原样留在库里，不因升级被清空。
func (a *API) legacyTasks(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.LegacyTasksRetired {
			writeError(w, http.StatusServiceUnavailable, "scheduler_unavailable",
				"旧任务系统已停用：v0.5 起任务由 OpenWorker 任务工作台受理")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Start 启动推送中心的后台协程，并校验知识库向量索引（文件损坏时自动重建）。
func (a *API) Start(ctx context.Context) {
	go a.hub.run(ctx)
	if a.RAG != nil {
		a.RAG.Startup(ctx)
	}
}

// ragService 返回知识库语义索引服务；首次调用时按当前目录布局惰性创建。
func (a *API) ragService() *RAGService {
	if a.RAG != nil {
		return a.RAG
	}
	a.ragOnce.Do(func() {
		a.ragSvc = NewRAGService(a.Store, nil, func() string {
			if a.Layout == nil {
				return ""
			}
			return a.Layout.RAGDir
		})
	})
	return a.ragSvc
}

// NotifyRAG 推送知识库变更事件（文档、模型配置、索引状态变化）。
func (a *API) NotifyRAG() {
	a.hub.publish("rag.changed", "{}")
}

// CloseRAG 释放知识库向量文件的内存映射；进程退出与测试清理时调用。
func (a *API) CloseRAG() error {
	if a.RAG != nil {
		return a.RAG.Close()
	}
	if a.ragSvc != nil {
		return a.ragSvc.Close()
	}
	return nil
}

// Reload 从数据库重新加载配置快照，并让健康状态与成员关系保持同步。
func (a *API) Reload(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reload(ctx)
}

func (a *API) reload(ctx context.Context) error {
	a.ver++
	snap, err := a.Store.LoadSnapshot(ctx, a.ver)
	if err != nil {
		return err
	}
	a.Snap.Store(snap)
	a.Health.Sync()
	return nil
}

// NotifyCall 在一条调用记录写入之后调用：统计、调用日志与阈值用量都可能变了，合并后推送一次。
func (a *API) NotifyCall() {
	a.hub.publishLater("calls.changed")
	a.hub.publishLater("thresholds.changed")
}

// NotifyTask 在一个任务的状态、优先级或 token 用量变化之后由调度器调用（在调度器的循环 goroutine 里，
// 不要阻塞）：合并进 tasks.changed，带任务编号（contracts/dashboard-api.md 第 6 节）。
// 任务的变化也会改动总览里的统计，一并标记。
func (a *API) NotifyTask(taskID int64) {
	a.hub.publishTaskChanged(taskID)
}

// NotifyProjects 推送项目工作区变更事件（项目、规范、草稿、记忆、知识库变动时）。
func (a *API) NotifyProjects() {
	a.hub.publish("projects.changed", "{}")
}

// NotifySystem 推送系统目录配置或 .tmp 缓存清理事件。
func (a *API) NotifySystem() {
	a.hub.publish("system.changed", "{}")
}

// activeRunDirs 返回调度器当前正在执行的运行目录，供 .tmp 清理跳过。
func (a *API) activeRunDirs() []string {
	if a.Scheduler == nil {
		return nil
	}
	return a.Scheduler.ActiveRunDirs()
}

// NotifyHealth 把健康状态的变化变成事件记录并推送给看板。
func (a *API) NotifyHealth(changes []health.Change) {
	for _, c := range changes {
		if c.Event != nil {
			if err := a.Store.RecordEvent(context.Background(), c.Event); err == nil {
				a.hub.publishLater("calls.changed") // 事件视图也要刷新
			}
		}
	}
	// 上游级与成员级的变化都按上游通知，同一批里同一个上游只通知一次。
	ids := map[int64]bool{}
	for _, c := range changes {
		if c.Runtime != nil {
			ids[c.Runtime.UpstreamID] = true
		}
		if c.Member != nil {
			ids[c.Member.UpstreamID] = true
		}
	}
	for id := range ids {
		a.hub.publish("runtime.changed", `{"upstreamIds":[`+strconv.FormatInt(id, 10)+`]}`)
	}
	a.hub.publishLater("thresholds.changed")
}

// mutate 串行执行一次写操作：数据库 → 刷新快照 → 推送配置变更。
func (a *API) mutate(w http.ResponseWriter, fn func(ctx context.Context) error) bool {
	return a.mutateAs(w, "", fn)
}

// mutateAs 同 mutate，并给 config.changed 带上对象类型（契约第 6 节：agent 的操作 type = "agent"）。
func (a *API) mutateAs(w http.ResponseWriter, objectType string, fn func(ctx context.Context) error) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	ctx := context.Background()
	if err := fn(ctx); err != nil {
		fail(w, err)
		return false
	}
	if err := a.reload(ctx); err != nil {
		fail(w, err)
		return false
	}
	data := "{}"
	if objectType != "" {
		data = `{"type":"` + objectType + `"}`
	}
	a.hub.publish("config.changed", data)
	return true
}

// configEvent 记录一次人工的配置变更。
func configEvent(ctx context.Context, st *store.Store, now int64, action, objectType string, id int64, name string) {
	st.RecordEvent(ctx, &model.Event{At: now, Type: model.EventConfigChanged, ObjectType: objectType,
		ObjectID: id, ObjectName: name, Reason: action, Source: "user"})
}

func (a *API) session(w http.ResponseWriter, r *http.Request) {
	addr, port, overridden := a.Listen()
	reasons := a.restartReasons(addr, port, overridden)
	writeJSON(w, http.StatusOK, map[string]any{
		"token": a.guard.token, "version": a.Version,
		"listenAddress": addr, "listenPort": port, "listenOverridden": overridden,
		"isLoopback":      model.IsLoopbackAddress(addr),
		"restartRequired": len(reasons) > 0,
		"restartReasons":  reasons,
	})
}

// listen 返回当前进程监听的地址与端口，以及它是否来自启动参数的覆盖。
// 优先级：启动参数（TGW_LISTEN）> 测试注入的 EffectiveListen > 设置页里的监听地址。
func (a *API) Listen() (addr string, port int, overridden bool) {
	if a.ListenOverride != nil {
		return a.ListenOverride.Address, a.ListenOverride.Port, true
	}
	if a.EffectiveListen != nil {
		addr, port = a.EffectiveListen()
		return addr, port, false
	}
	l := a.Snap.Load().Settings.Listen
	return l.Address, l.Port, false
}

func (a *API) restartRequired(addr string, port int, overridden bool) bool {
	return len(a.restartReasons(addr, port, overridden)) > 0
}

// restartReasons 返回需要重启 TGW 才能生效的全部原因（监听地址变更、.tgw 根目录变更）。
func (a *API) restartReasons(addr string, port int, overridden bool) []string {
	reasons := []string{}
	// 启动参数覆盖时，重启也不会换成设置页里的地址，所以不存在「等待重启生效」。
	if !overridden {
		l := a.Snap.Load().Settings.Listen
		if l.Address != addr || l.Port != port {
			reasons = append(reasons, "监听地址已修改，重启后生效")
		}
	}
	if a.getPendingTgwDir() != "" {
		reasons = append(reasons, "数据目录（.tgw）路径已修改，重启后生效")
	}
	return reasons
}

func (a *API) getPendingTgwDir() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pendingTgwDir
}

func (a *API) setPendingTgwDir(dir string) {
	a.mu.Lock()
	a.pendingTgwDir = dir
	a.mu.Unlock()
}
