// Package gateway 编排一次调用的完整生命周期：
// 鉴权 → 模型范围 → 对外 Key 的阈值 → 选路 → 上游阈值 → 转发 → 记录
// （规格 FR-003、FR-007、FR-023、FR-024、FR-031）。
package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"math/rand"
	"net/http"
	"strings"
	"sync"
	"time"

	"tgw/internal/health"
	"tgw/internal/model"
	"tgw/internal/protocol"
	"tgw/internal/signals"
	"tgw/internal/store"
	"tgw/internal/threshold"
)

// maxRequestBody 是调用方请求体的上限。
const maxRequestBody = 64 << 20

// 工作台执行标识请求头（008 FR-704、T714）：普通对话总是带会话，计划运行再带任务号与轮次。
// 它们只用于调用记录的归属与筛选，不参与鉴权、选路、阈值或执行配置。
const (
	workbenchSessionHeader = "X-TGW-Workbench-Session"
	workbenchTaskHeader    = "X-TGW-Workbench-Task"
	workbenchRoundHeader   = "X-TGW-Workbench-Round"
	maxWorkbenchHeaderLen  = 128
)

// workbenchIdentity 是从请求头读出的工作台调用归属。
type workbenchIdentity struct {
	Session string
	Task    string
	Round   string
}

// workbenchHeaderValue 只保留安全字符（ASCII 字母、数字与 _ . : -），至多 128 个字符。
// 与侧车补丁 0005-tgw-model 的写法一致；服务端再过滤一次，防止异常请求把控制字符或其他内容写进记录。
func workbenchHeaderValue(value string) string {
	var b strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '_' || r == '.' || r == ':' || r == '-' {
			b.WriteRune(r)
			if b.Len() >= maxWorkbenchHeaderLen {
				break
			}
		}
	}
	return b.String()
}

// parseWorkbenchIdentity 从请求头读取工作台调用归属；缺失或全是非法字符时为空串。
func parseWorkbenchIdentity(header http.Header) workbenchIdentity {
	return workbenchIdentity{
		Session: workbenchHeaderValue(header.Get(workbenchSessionHeader)),
		Task:    workbenchHeaderValue(header.Get(workbenchTaskHeader)),
		Round:   workbenchHeaderValue(header.Get(workbenchRoundHeader)),
	}
}

// Handler 处理 /v1 下的网关端点。
type Handler struct {
	Snap      *model.Holder
	Health    *health.Manager
	Threshold *threshold.Engine
	Store     *store.Store
	Clock     model.Clock
	// Client 是发往上游的 HTTP 客户端；测试里可以替换它的 Transport。
	Client *http.Client
	// Notify 在一条调用记录写入之后调用（可为空）：看板据此推送实时变更，刷新统计与日志。
	Notify func()

	randMu sync.Mutex
	rnd    *rand.Rand

	credMu sync.Mutex
	creds  map[int64]credEntry

	routes *routeIndex

	// replayMu 保护 reasoningReplay：已经证实要求回传 reasoning_content 的上游成员（上游 + 上游模型）。
	// 进程内记住就够：重启后再遇到一次 400 会重新学会。
	replayMu        sync.Mutex
	reasoningReplay map[replayKey]bool
}

// replayKey 是「上游 + 上游模型」，与选路排除的单位一致。
type replayKey struct {
	upstreamID int64
	model      string
}

// needsReasoningReplay 报告这个上游成员之前是否以「缺少 reasoning_content」为由拒绝过请求。
func (h *Handler) needsReasoningReplay(upstreamID int64, modelName string) bool {
	h.replayMu.Lock()
	defer h.replayMu.Unlock()
	return h.reasoningReplay[replayKey{upstreamID, modelName}]
}

// markReasoningReplay 记下这个上游成员要求回传 reasoning_content。
func (h *Handler) markReasoningReplay(upstreamID int64, modelName string) {
	h.replayMu.Lock()
	defer h.replayMu.Unlock()
	if h.reasoningReplay == nil {
		h.reasoningReplay = map[replayKey]bool{}
	}
	h.reasoningReplay[replayKey{upstreamID, modelName}] = true
}

type credEntry struct {
	value   string
	version uint64
}

// New 创建 Handler。client 为 nil 时使用默认的上游客户端。
func New(snap *model.Holder, h *health.Manager, th *threshold.Engine, st *store.Store, clock model.Clock, client *http.Client) *Handler {
	if client == nil {
		client = NewUpstreamClient(snap)
	}
	return &Handler{
		Snap: snap, Health: h, Threshold: th, Store: st, Clock: clock, Client: client,
		rnd:   rand.New(rand.NewSource(time.Now().UnixNano())),
		creds: map[int64]credEntry{}, routes: newRouteIndex(),
	}
}

func (h *Handler) now() int64 { return h.Clock.Now() }

// noteCall 通知看板：调用记录（以及随之变化的阈值用量）有变化。规格 FR-049 要求统计的变化在 5 秒内可见。
func (h *Handler) noteCall() {
	if h.Notify != nil {
		h.Notify()
	}
}

// inboundOf 返回一个 /v1 路径对应的入站协议；不是推理端点时返回空串。
func inboundOf(path string) model.Protocol {
	switch path {
	case "/v1/chat/completions":
		return model.ProtocolOpenAI
	case "/v1/messages":
		return model.ProtocolAnthropic
	case "/v1/responses":
		return model.ProtocolResponses
	}
	return ""
}

// ServeHTTP 是 /v1 端点的入口。
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && inboundOf(r.URL.Path) != "":
		h.serve(w, r, inboundOf(r.URL.Path))
	case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
		h.models(w, r)
	case r.URL.Path == "/v1/messages/count_tokens":
		// 首版不提供；Claude Code 把它当作可选能力。
		protocol.WriteError(w, model.ProtocolAnthropic, protocol.ErrNotFound(), model.NewRequestID(), h.now())
	case inboundOf(r.URL.Path) != "":
		// 推理端点只接受 POST；错误体按这个端点的入站协议写（contracts/gateway-responses.md 4.1）。
		protocol.WriteError(w, inboundOf(r.URL.Path), protocol.ErrMethodNotAllowed(), model.NewRequestID(), h.now())
	default:
		protocol.WriteError(w, protocol.ModelsResponseFormat(r.Header), protocol.ErrNotFound(), model.NewRequestID(), h.now())
	}
}

// models 处理 GET /v1/models：只返回这个 Key 可用的 token group 模型名（规格 FR-005）。
func (h *Handler) models(w http.ResponseWriter, r *http.Request) {
	reqID := model.NewRequestID()
	snap := h.Snap.Load()
	call := &model.Call{RequestID: reqID, StartedAt: h.now(), FinishedAt: h.now(),
		ModelName: "(模型列表)", InboundProtocol: protocol.ModelsResponseFormat(r.Header)}
	if wb := parseWorkbenchIdentity(r.Header); wb.Session != "" || wb.Task != "" || wb.Round != "" {
		if wb.Session != "" {
			call.WorkbenchSession = &wb.Session
		}
		if wb.Task != "" {
			call.WorkbenchTask = &wb.Task
		}
		if wb.Round != "" {
			call.WorkbenchRound = &wb.Round
		}
	}
	finish := func(status int) {
		call.HTTPStatus = status
		if err := h.Store.RecordCall(context.Background(), call); err != nil {
			slog.Warn("写入调用记录失败", "err", err)
		}
		h.noteCall()
	}
	key, apiErr := authenticate(snap, r, h.now())
	if apiErr != nil {
		call.Outcome, call.ErrorCode = model.OutcomeRejectedAuth, apiErr.Code()
		finish(apiErr.Status)
		protocol.WriteError(w, call.InboundProtocol, apiErr, reqID, h.now())
		return
	}
	call.KeyID, call.KeyName = &key.ID, key.Name
	names := []string{}
	for _, gid := range key.GroupIDs {
		if g := snap.Groups[gid]; g != nil {
			names = append(names, g.ModelName)
		}
	}
	call.Outcome = model.OutcomeSuccess
	finish(http.StatusOK)
	p := protocol.ModelsResponseFormat(r.Header)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-TGW-Request-Id", reqID)
	w.WriteHeader(http.StatusOK)
	w.Write(protocol.EncodeModels(p, names))
}

// authenticate 按指纹查找对外 Key，并检查状态与过期时间（规格 FR-007）。
func authenticate(snap *model.Snapshot, r *http.Request, now int64) (*model.IssuedKey, *protocol.APIError) {
	raw := protocol.ExtractKey(r.Header)
	if raw == "" {
		return nil, protocol.ErrInvalidKey()
	}
	sum := sha256.Sum256([]byte(raw))
	key := snap.KeyByHash[hex.EncodeToString(sum[:])]
	if key == nil || key.Status != model.KeyActive || (key.ExpiresAt != nil && now >= *key.ExpiresAt) {
		return nil, protocol.ErrInvalidKey()
	}
	return key, nil
}

// meta 是从请求体里读出的、选路需要的最少信息。
type meta struct {
	Model   string
	Stream  bool
	Session string
	Source  string
	// TaskRunID 是请求头 X-TGW-Task-Run 的值（v0.2，data-model.md 2.6 节）：调度器发起的调用所属的任务执行。
	// 三个入站端点读的是同一个请求头；不带时为空（使用者自己用 Key、主动探测）。
	TaskRunID string
	// Workbench 是工作台调用归属（008 FR-704、T714），来自 X-TGW-Workbench-Session/Task/Round。
	Workbench workbenchIdentity
}

// parseMeta 读取 model、stream 与会话标识。TGW 不校验请求体的其他字段，那是上游的事。
// 标识只用于本地选路，调用日志只保存来源和按范围隔离的摘要。
func parseMeta(proto model.Protocol, body []byte, header http.Header) (meta, error) {
	var m struct {
		Model          string            `json:"model"`
		Stream         bool              `json:"stream"`
		User           string            `json:"user"`
		Metadata       map[string]string `json:"metadata"`
		PromptCacheKey string            `json:"prompt_cache_key"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		return meta{}, errBadRequest("请求体不是合法的 JSON")
	}
	mm := meta{Model: strings.TrimSpace(m.Model), Stream: m.Stream, TaskRunID: strings.TrimSpace(header.Get("X-TGW-Task-Run")),
		Workbench: parseWorkbenchIdentity(header)}
	if mm.Model == "" {
		return mm, errBadRequest("请求体缺少 model 字段")
	}
	take := func(source, value string) {
		if v := strings.TrimSpace(value); v != "" && mm.Session == "" {
			mm.Source, mm.Session = source, v
		}
	}
	take("explicit", header.Get("X-TGW-Session-ID"))
	if proto == model.ProtocolResponses {
		take("session-id", header.Get("session-id"))
	}
	take("x-session-id", header.Get("x-session-id"))
	take("session-id", header.Get("session-id"))
	if proto != model.ProtocolResponses {
		uid := m.Metadata["user_id"]
		var id struct {
			Session string `json:"session_id"`
		}
		if json.Unmarshal([]byte(uid), &id) == nil {
			take("metadata", id.Session)
		} else if i := strings.LastIndex(uid, "_session_"); i >= 0 {
			take("metadata", uid[i+9:])
		}
	}
	take("prompt_cache_key", m.PromptCacheKey)
	take("task_run", mm.TaskRunID)
	if proto != model.ProtocolResponses {
		take("user", m.User)
	}
	return mm, nil
}

func errBadRequest(msg string) error { return &badRequestError{msg} }

type badRequestError struct{ msg string }

func (e *badRequestError) Error() string { return e.msg }

// serve 处理一次推理调用。
func (h *Handler) serve(w http.ResponseWriter, r *http.Request, proto model.Protocol) {
	reqID := model.NewRequestID()
	w.Header().Set("X-TGW-Request-Id", reqID)
	snap := h.Snap.Load()
	call := &model.Call{RequestID: reqID, StartedAt: h.now(), InboundProtocol: proto}
	admitted := false

	// reject 结束一次没有转发到上游的调用。已经受理（数据库里有待定记录）的用 FinishCall，
	// 否则用 RecordCall 直接写入最终状态。
	reject := func(outcome model.CallOutcome, apiErr *protocol.APIError) {
		call.Outcome, call.HTTPStatus, call.ErrorCode = outcome, apiErr.Status, apiErr.Code()
		call.ErrorHint = apiErr.Message
		protocol.WriteError(w, proto, apiErr, reqID, h.now())
		call.FinishedAt = h.now()
		var err error
		if admitted {
			err = h.Store.FinishCall(context.Background(), call)
		} else {
			err = h.Store.RecordCall(context.Background(), call)
		}
		if err != nil {
			slog.Warn("写入调用记录失败", "err", err)
		}
		h.noteCall()
	}

	body, err := readLimited(r.Body, maxRequestBody)
	if err != nil {
		reject(model.OutcomeRejectedBadRequest, protocol.ErrBadRequest("无法读取请求体"))
		return
	}
	m, err := parseMeta(proto, body, r.Header)
	if err != nil {
		reject(model.OutcomeRejectedBadRequest, protocol.ErrBadRequest(err.Error()))
		return
	}
	call.ModelName = m.Model
	// 执行标识（沿用 calls.task_run_id 机制，T714）：工作台计划运行记 ow-<任务号>/<轮次>，
	// 普通对话记 s-<会话号>；没有工作台请求头时沿用旧的 X-TGW-Task-Run。
	if m.Workbench.Task != "" {
		exec := m.Workbench.Task
		if !strings.HasPrefix(exec, "ow-") {
			exec = "ow-" + exec
		}
		if m.Workbench.Round != "" {
			exec += "/" + m.Workbench.Round
		}
		call.TaskRunID = &exec
	} else if m.Workbench.Session != "" {
		exec := m.Workbench.Session
		if !strings.HasPrefix(exec, "s-") {
			exec = "s-" + exec
		}
		call.TaskRunID = &exec
	} else if m.TaskRunID != "" {
		call.TaskRunID = &m.TaskRunID
	}
	// 工作台归属只记录，不影响下面的鉴权、授权组、阈值与选路。
	if v := m.Workbench.Session; v != "" {
		call.WorkbenchSession = &v
	}
	if v := m.Workbench.Task; v != "" {
		call.WorkbenchTask = &v
	}
	if v := m.Workbench.Round; v != "" {
		call.WorkbenchRound = &v
	}

	key, apiErr := authenticate(snap, r, h.now())
	if apiErr != nil {
		reject(model.OutcomeRejectedAuth, apiErr)
		return
	}
	call.KeyID, call.KeyName = &key.ID, key.Name
	group := snap.GroupByModel(m.Model)
	if group == nil {
		reject(model.OutcomeRejectedModel, protocol.ErrModelNotFound(m.Model))
		return
	}
	if !snap.KeyAllowsGroup(key, group.ID) {
		reject(model.OutcomeRejectedModel, protocol.ErrModelNotAllowed(m.Model))
		return
	}
	call.TokenGroupID = &group.ID

	// 对外 Key 的阈值：受理记录与扣减在同一个写事务里（research.md D-8）。
	dec, err := h.admit(call, snap.ThresholdsFor(model.OwnerIssuedKey, key.ID))
	if err != nil {
		slog.Error("阈值检查失败", "err", err)
		reject(model.OutcomeFailed, protocol.ErrInternal())
		return
	}
	admitted = true
	if !dec.Allowed {
		names := make([]string, 0, len(dec.Blocked))
		for _, b := range dec.Blocked {
			names = append(names, b.Name)
		}
		reject(model.OutcomeRejectedThreshold, protocol.ErrThreshold(strings.Join(names, "、"), dec.EarliestReset()))
		return
	}
	h.touchKey(key.ID)

	h.run(w, r, snap, group, call, proto, m, body)
}

// admit 写入受理记录并检查对外 Key 的阈值。
func (h *Handler) admit(call *model.Call, keyThresholds []*model.Threshold) (threshold.Decision, error) {
	ctx := context.Background()
	tx, err := h.Store.Begin(ctx)
	if err != nil {
		return threshold.Decision{Allowed: true}, err
	}
	defer tx.Rollback()
	if err := store.StartCallTx(ctx, tx, call); err != nil {
		return threshold.Decision{Allowed: true}, err
	}
	d, err := h.Threshold.CheckAndCharge(ctx, tx, call.RequestID, keyThresholds, h.now())
	if err != nil {
		return d, err
	}
	return d, tx.Commit()
}

// chargeUpstream 在请求即将发往某个上游前检查并扣减该上游的阈值。它只计一次，不论结果（规格 FR-031）。
func (h *Handler) chargeUpstream(requestID string, list []*model.Threshold) (threshold.Decision, error) {
	if len(list) == 0 {
		return threshold.Decision{Allowed: true}, nil
	}
	ctx := context.Background()
	tx, err := h.Store.Begin(ctx)
	if err != nil {
		return threshold.Decision{Allowed: true}, err
	}
	defer tx.Rollback()
	d, err := h.Threshold.CheckAndCharge(ctx, tx, requestID, list, h.now())
	if err != nil {
		return d, err
	}
	return d, tx.Commit()
}

// run 是尝试循环：选路 → 上游阈值 → 转发；失败且调用方尚未收到任何内容时换下一个成员。
func (h *Handler) run(w http.ResponseWriter, r *http.Request, snap *model.Snapshot, group *model.TokenGroup,
	call *model.Call, proto model.Protocol, m meta, body []byte) {
	hdr := snap.Settings.Health
	start := h.Clock.Mono()
	// 排除的单位是成员（上游 + 模型），不是上游：同一个上游可以在组里有多条成员（规格 FR-002），
	// 一条成员失败后，同上游的另一条成员仍然可以承接这次调用。
	exclude := map[string]bool{}
	attempts := []model.Attempt{}
	converted := false
	// 对外 Key 的 tokens 阈值按全部尝试的用量之和记账（FR-061）；known 表示至少一次尝试报告了用量。
	var keyIn, keyOut int64
	keyKnown := false
	plan := h.routePlan(r.Context(), group, call, proto, m, body)

	for {
		cand, ok := h.pick(snap, group, proto, exclude, plan, call)
		if !ok {
			break
		}
		up := snap.Upstreams[cand.UpstreamID]
		if up == nil {
			exclude[cand.Key()] = true
			continue
		}
		dec, err := h.chargeUpstream(call.RequestID, snap.ThresholdsFor(model.OwnerUpstream, up.ID))
		if err != nil {
			slog.Error("上游阈值检查失败", "err", err, "upstream", up.Name)
			break
		}
		if !dec.Allowed {
			// 上游的阈值达到上限：下架到窗口重置，换下一个成员；这不消耗尝试次数。
			reset := dec.EarliestReset()
			if reset == nil {
				at := h.now() + time.Hour.Milliseconds()
				reset = &at
			}
			h.Health.EjectForThreshold(up.ID, *reset)
			call.SwitchReason = "threshold"
			exclude[cand.Key()] = true
			continue
		}

		at := model.Attempt{RoutingReason: call.RoutingReason, Seq: int64(len(attempts) + 1), UpstreamID: up.ID, UpstreamName: up.Name,
			UpstreamModel: cand.UpstreamModel, StartedAt: h.now()}
		out := h.forward(w, r, snap, up, cand.UpstreamModel, proto, m, body, call.RequestID)
		at.FinishedAt = h.now()
		at.ErrorHint = out.res.Hint
		at.Outcome = out.res.Kind.AttemptOutcome()
		if out.midstream {
			at.Outcome = model.AttemptMidstreamFailure
		}
		if out.httpStatus > 0 {
			status := out.httpStatus
			at.HTTPStatus = &status
		}
		at.FirstByteMS = out.firstByteMS
		at.CacheUsage = out.usage.CacheUsage
		at.InputTokens, at.OutputTokens = out.usage.Input, out.usage.Output
		attempts = append(attempts, at)
		converted = converted || out.converted

		// 这次尝试消耗的 token 记入该上游的 tokens 阈值（FR-061）；记账失败不影响调用本身。
		if out.usage.Input != nil || out.usage.Output != nil {
			if out.usage.Input != nil {
				keyIn += *out.usage.Input
				keyKnown = true
			}
			if out.usage.Output != nil {
				keyOut += *out.usage.Output
				keyKnown = true
			}
			if err := h.Threshold.ChargeTokens(context.Background(), call.RequestID,
				snap.ThresholdsFor(model.OwnerUpstream, up.ID), out.usage.Input, out.usage.Output, h.now()); err != nil {
				slog.Warn("记入上游 token 阈值失败", "err", err, "upstream", up.Name)
			}
		}

		// 把结果告诉健康状态机，记在这次调用所用的模型上：成功、失败、限流、配额耗尽都会迁移状态；
		// 调用方错误与断开不改变状态。
		h.Health.Observe(up.ID, cand.UpstreamModel, out.res)

		if out.final {
			call.Attempts, call.Converted = attempts, converted
			call.Switched = len(attempts) > 1
			call.InputTokens, call.OutputTokens = out.usage.Input, out.usage.Output
			call.CacheUsage = at.CacheUsage
			h.chargeKeyTokens(snap, call, keyKnown, keyIn, keyOut)
			call.ErrorHint = out.res.Hint
			switch {
			case out.res.Kind == signals.KindSuccess:
				call.Outcome, call.HTTPStatus = model.OutcomeSuccess, http.StatusOK
				call.ErrorHint = ""
				plan.success(h.routes, call, cand, out.sent, h.now())
			case out.midstream:
				call.Outcome, call.HTTPStatus = model.OutcomeMidstreamFailure, http.StatusOK
				call.ErrorCode = "midstream_failure"
			case out.res.Kind == signals.KindCallerError:
				call.Outcome, call.HTTPStatus = model.OutcomeCallerError, out.httpStatus
				call.ErrorCode = "caller_error"
			default:
				call.Outcome, call.HTTPStatus = model.OutcomeCancelled, 499
				call.ErrorCode = "cancelled"
				call.ErrorHint = ""
			}
			call.FinishedAt = h.now()
			if err := h.Store.FinishCall(context.Background(), call); err != nil {
				slog.Warn("写入调用记录失败", "err", err)
			}
			h.noteCall()
			return
		}

		call.SwitchReason = string(at.Outcome)
		exclude[cand.Key()] = true
		if len(attempts) >= hdr.MaxAttemptsPerCall ||
			h.Clock.Mono()-start >= time.Duration(hdr.TimeBudgetMS)*time.Millisecond {
			break
		}
	}

	// 走到这里说明没有成员能完成这次调用。
	call.Attempts, call.Converted, call.Switched = attempts, converted, false
	h.chargeKeyTokens(snap, call, keyKnown, keyIn, keyOut)
	var apiErr *protocol.APIError
	if len(attempts) > 0 {
		call.Outcome = model.OutcomeFailed
		apiErr = protocol.ErrUpstreamFailed()
		call.ErrorHint = attempts[len(attempts)-1].ErrorHint
	} else {
		call.Outcome = model.OutcomeUnavailable
		apiErr = protocol.ErrNoUpstream(h.earliestRecovery(group))
		call.ErrorHint = apiErr.Message
		// 没有任何成员能提供服务：退还对外 Key 这次的计数（规格 FR-031）。
		if err := h.Threshold.Refund(context.Background(), call.RequestID); err != nil {
			slog.Warn("退还阈值计数失败", "err", err)
		}
	}
	call.HTTPStatus, call.ErrorCode = apiErr.Status, apiErr.Code()
	protocol.WriteError(w, proto, apiErr, call.RequestID, h.now())
	call.FinishedAt = h.now()
	if err := h.Store.FinishCall(context.Background(), call); err != nil {
		slog.Warn("写入调用记录失败", "err", err)
	}
	h.noteCall()
}

// chargeKeyTokens 把本次调用全部尝试的 token 用量之和记入对外 Key 的 tokens 阈值（FR-061）。
// 没有报告过用量（keyKnown 为假）时不记账；记账失败只记日志，不影响调用记录的写入。
func (h *Handler) chargeKeyTokens(snap *model.Snapshot, call *model.Call, known bool, in, out int64) {
	if !known || call.KeyID == nil {
		return
	}
	if err := h.Threshold.ChargeTokens(context.Background(), call.RequestID,
		snap.ThresholdsFor(model.OwnerIssuedKey, *call.KeyID), &in, &out, h.now()); err != nil {
		slog.Warn("记入对外 Key token 阈值失败", "err", err, "key", call.KeyName)
	}
}

// earliestRecovery 返回组内成员中最早的「可能恢复」时刻，用于 503 的可重试提示：限流退避结束、故障冷却结束
// （之后放行试探）、阈值窗口重置，或配额耗尽成员的下一次试探时刻（规格 FR-024）。需人工处理与人工下架的不计。
func (h *Handler) earliestRecovery(group *model.TokenGroup) *int64 {
	var best *int64
	consider := func(at *int64) {
		if at != nil && (best == nil || *at < *best) {
			v := *at
			best = &v
		}
	}
	now := h.now()
	for _, mem := range group.Members {
		ms := h.Health.MemberStatus(mem.UpstreamID, mem.UpstreamModel)
		if ms == nil {
			continue
		}
		if ms.State != model.StateEjected {
			consider(ms.BackoffUntil)
			continue
		}
		switch {
		case ms.NextTrialAt != nil:
			consider(ms.NextTrialAt)
		case ms.Reason == model.ReasonQuota:
			consider(&now) // 进程重启后没有下一次试探时刻，可以立即试探
		case ms.Reason != model.ReasonModelMissing:
			consider(ms.RecoverAt)
		}
	}
	return best
}

// credential 返回上游凭据的明文。解密结果按快照版本缓存，配置一变就失效。
func (h *Handler) credential(snap *model.Snapshot, u *model.Upstream) (string, error) {
	h.credMu.Lock()
	e, ok := h.creds[u.ID]
	h.credMu.Unlock()
	if ok && e.version == snap.Version {
		return e.value, nil
	}
	plain, err := h.Store.UpstreamCredential(context.Background(), u.ID)
	if err != nil {
		return "", err
	}
	h.credMu.Lock()
	h.creds[u.ID] = credEntry{value: plain, version: snap.Version}
	h.credMu.Unlock()
	return plain, nil
}

func (h *Handler) touchKey(id int64) {
	now := h.now()
	go h.Store.TouchKey(context.Background(), id, now)
}

// 不再使用时清除凭据缓存，避免明文长期驻留。
func (h *Handler) dropCredentials() {
	h.credMu.Lock()
	h.creds = map[int64]credEntry{}
	h.credMu.Unlock()
}
