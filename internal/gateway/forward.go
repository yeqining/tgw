package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"tgw/internal/convert"
	"tgw/internal/model"
	"tgw/internal/protocol"
	"tgw/internal/signals"
)

var errUpstreamTimeout = errors.New("等待上游响应超时")

const (
	maxErrorBody    = 1 << 20
	maxUpstreamBody = 128 << 20
	// maxPending 限制「首个内容事件之前」缓存的前奏字节数，超过就直接提交。
	maxPending = 1 << 20
)

// outcome 是一次上游尝试的结果。
type outcome struct {
	sent        []byte
	res         signals.Result
	usage       protocol.Usage
	httpStatus  int
	firstByteMS *int64
	converted   bool
	// final 为真表示响应已经写给调用方，不能再切换成员。
	final bool
	// held 为真表示上游以调用方请求错误拒绝，且响应**还没有**写：调用方（forward）先决定要不要去掉
	// stream_options 重发，不重发时由它把错误写给调用方。
	held bool
	// midstream 为真表示流式响应输出到一半后失败。
	midstream bool
	// respHeader 是上游错误响应的原始响应头；held 的错误由 forward 写出时用它做透传过滤。
	respHeader http.Header
}

// watchdog 在等待上游超时后取消请求。
type watchdog struct {
	cancel   context.CancelCauseFunc
	timedOut atomic.Bool
	timer    *time.Timer
}

func (wd *watchdog) arm(d time.Duration) {
	wd.stop()
	wd.timer = time.AfterFunc(d, func() {
		wd.timedOut.Store(true)
		wd.cancel(errUpstreamTimeout)
	})
}

func (wd *watchdog) stop() {
	if wd.timer != nil {
		wd.timer.Stop()
		wd.timer = nil
	}
}

// timeouts 是一次上游请求的超时。流式请求用首字节超时与空闲超时，非流式请求用总时长超时（规格 FR-014）。
type timeouts struct{ connect, firstByte, idle, total time.Duration }

func (h *Handler) timeoutsFor(snap *model.Snapshot, u *model.Upstream) timeouts {
	hd := snap.Settings.Health
	ms := func(v int64) time.Duration { return time.Duration(v) * time.Millisecond }
	t := timeouts{connect: ms(hd.ConnectTimeoutMS), firstByte: ms(hd.StreamFirstByteTimeoutMS),
		idle: ms(hd.StreamIdleTimeoutMS), total: ms(hd.NonStreamTotalTimeoutMS)}
	if u.ConnectTimeoutMS != nil {
		t.connect = ms(*u.ConnectTimeoutMS)
	}
	if u.ResponseTimeoutMS != nil {
		t.firstByte, t.idle, t.total = ms(*u.ResponseTimeoutMS), ms(*u.ResponseTimeoutMS), ms(*u.ResponseTimeoutMS)
	}
	return t
}

// forward 对一个上游做一次尝试。返回的结果里 final 为假时，调用方还没有收到任何内容，可以换成员。
func (h *Handler) forward(w http.ResponseWriter, r *http.Request, snap *model.Snapshot, u *model.Upstream,
	upstreamModel string, inbound model.Protocol, m meta, body []byte, requestID string) outcome {
	t := h.timeoutsFor(snap, u)
	ctx, cancel := context.WithCancelCause(r.Context())
	defer cancel(nil)
	ctx = context.WithValue(ctx, connectTimeoutKey{}, t.connect)
	wd := &watchdog{cancel: cancel}

	cred, err := h.credential(snap, u)
	if err != nil {
		return outcome{res: signals.Result{Kind: signals.KindFailure, Hint: "无法读取上游凭据"}}
	}
	converted := convert.Needed(inbound, u.Protocol)
	sent, injected, err := h.prepareRequest(inbound, u, upstreamModel, m, body)
	if err != nil {
		return outcome{res: signals.Result{Kind: signals.KindFailure, Hint: "无法构造发往上游的请求"}}
	}
	// 第一次尝试可能需要去掉 stream_options 或补 reasoning_content 重发，见 retryable 与 FR-010 补充。
	for try := 0; ; try++ {
		hold := try == 0 && (retryable(injected, converted) || u.Protocol == model.ProtocolOpenAI)
		out := h.exchange(ctx, w, r, wd, snap, u, upstreamModel, inbound, m, body, sent, injected, converted, t, cred, requestID, hold)
		// 有些厂商会在错误文案里回显 Key：把它从摘要里去掉，摘要会出现在看板上。
		out.res.Hint = redactHint(out.res.Hint, cred)
		if !out.held {
			out.sent = sent
			return out
		}
		// 走到这里：上游以调用方请求错误拒绝了这次请求，响应还没有写给调用方（exchange 在等这里的决定）。
		lower := bytes.ToLower(out.res.Body)
		if retryable(injected, converted) && bytes.Contains(lower, []byte("stream_options")) {
			// 对**已经发出去的请求**删键，而不是用入站请求体重新构造：跨协议时入站的形状与发出去的不同
			// （Responses 入站的 input 在转换后已经是 messages），拿入站体重建会丢掉转换结果。
			if sent, err = stripStreamOptions(sent); err == nil {
				injected = false
				continue
			}
		}
		if try == 0 && u.Protocol == model.ProtocolOpenAI && convert.IsReasoningPassbackError(out.res.Body) {
			// 思考模式的 OpenAI 兼容上游要求回传 reasoning_content：补占位重试同一成员，并记住它（FR-010 补充）。
			if patched, changed := convert.FillReasoningContent(sent); changed {
				sent = patched
				h.markReasoningReplay(u.ID, upstreamModel)
				continue
			}
		}
		// 不重发：按原来的方式把错误写给调用方。
		if converted {
			// 跨协议时上游的错误体是另一种协议的格式：改写成入站协议的格式，保留上游的错误文案（规格 FR-012）。
			writeCallerError(w, inbound, out.res.Hint, requestID, h.now())
		} else {
			copyHeaders(w.Header(), protocol.PassthroughResponseHeaders(out.respHeader))
			w.Header().Set("Content-Type", orDefault(out.respHeader.Get("Content-Type"), "application/json"))
			w.WriteHeader(out.httpStatus)
			w.Write(out.res.Body)
		}
		out.held, out.final = false, true
		return out
	}
}

// writeCallerError 把上游因调用方请求返回的错误改写成入站协议的错误体（规格 FR-012）。
func writeCallerError(w http.ResponseWriter, inbound model.Protocol, hint, requestID string, now int64) {
	protocol.WriteError(w, inbound, protocol.ErrBadRequest(orDefault(hint, "上游拒绝了这次请求")), requestID, now)
}

// retryable 报告：上游因调用方请求拒绝时，是否有必要去掉 TGW 注入的 stream_options 再发一次。
//
// 只在跨协议时发生。stream_options 是 TGW 为了统计用量自己加的，调用方并没有要它；跨协议时上游收到的请求
// 整个是 TGW 构造的，因为一个调用方没要的字段而失败，对调用方说不过去，所以去掉它重发
// （contracts/gateway-responses.md 2.3）。同协议直通时不重发：v0.1 契约（gateway-api.md 第 5 节）约定
// 「上游不支持该选项（返回 400）时，TGW 不再重试，用量记为空」，请求体是调用方自己的，400 原样返回。
func retryable(injected, converted bool) bool { return injected && converted }

// stripStreamOptions 从请求体里去掉 stream_options，其余字段原样保留。
func stripStreamOptions(body []byte) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	if m == nil {
		return body, nil
	}
	if _, present := m["stream_options"]; !present {
		return body, nil
	}
	delete(m, "stream_options")
	return json.Marshal(m)
}

// exchange 向上游发请求并处理响应。hold 为真时，上游以调用方请求错误拒绝的响应先不写给调用方
// （outcome.held 置真），由 forward 决定重发还是返回。
func (h *Handler) exchange(ctx context.Context, w http.ResponseWriter, r *http.Request, wd *watchdog,
	snap *model.Snapshot, u *model.Upstream, upstreamModel string, inbound model.Protocol, m meta,
	origBody, sent []byte, injected, converted bool, t timeouts, cred string, requestID string, hold bool) outcome {

	startMono := h.Clock.Mono()
	firstMS := func() *int64 {
		v := (h.Clock.Mono() - startMono).Milliseconds()
		return &v
	}
	url := upstreamURL(u.BaseURL, u.Protocol)
	if !converted && r.URL.RawQuery != "" {
		url += "?" + r.URL.RawQuery // 查询串原样透传，Claude Code 实际使用 ?beta=true
	}
	wd.arm(t.total)
	if m.Stream {
		wd.arm(t.firstByte)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(sent))
	if err != nil {
		wd.stop()
		return outcome{res: signals.Result{Kind: signals.KindFailure, Hint: "上游接口地址无效"}, converted: converted}
	}
	req.Header = protocol.UpstreamRequestHeaders(r.Header, cred, u.Protocol)
	resp, err := h.Client.Do(req)
	fb := firstMS()
	if err != nil {
		wd.stop()
		res := classifyTransport(r, wd, err)
		// 调用方已经断开时没有继续切换的意义：直接结束，不换成员（规格 User Story 1 场景 6）。
		return outcome{res: res, firstByteMS: fb, converted: converted, final: res.Kind == signals.KindCancelled}
	}
	defer resp.Body.Close()
	out := outcome{httpStatus: resp.StatusCode, firstByteMS: fb, converted: converted}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// 错误状态码：读完响应体再分类，此时还没有向调用方写出任何内容（research.md D-6）。
		wd.stop()
		raw, _ := readLimited(resp.Body, maxErrorBody)
		res := signals.ClassifyResponse(resp.StatusCode, resp.Header, raw, rulesOf(u), h.now())
		res.HTTPStatus = resp.StatusCode
		out.res = res
		out.respHeader = resp.Header
		if res.Kind == signals.KindCallerError {
			if hold {
				out.held = true
				return out
			}
			if converted {
				// 跨协议时上游的错误体是另一种协议的格式：改写成入站协议的格式，保留上游的错误文案（规格 FR-012）。
				writeCallerError(w, inbound, res.Hint, requestID, h.now())
			} else {
				copyHeaders(w.Header(), protocol.PassthroughResponseHeaders(resp.Header))
				w.Header().Set("Content-Type", orDefault(resp.Header.Get("Content-Type"), "application/json"))
				w.WriteHeader(resp.StatusCode)
				w.Write(res.Body)
			}
			out.final = true
		}
		return out
	}

	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		out = h.relayStream(ctx, w, r, wd, resp, relayParams{
			inbound: inbound, upProto: u.Protocol, upstreamModel: upstreamModel, groupModel: m.Model, origBody: origBody, sent: sent,
			injected: injected, converted: converted, idle: t.idle,
		})
		out.httpStatus, out.firstByteMS, out.converted = resp.StatusCode, fb, converted
		return out
	}

	// 非流式：从收到响应头起重新按总时长计时。
	wd.arm(t.total)
	raw, err := readLimited(resp.Body, maxUpstreamBody)
	wd.stop()
	if err != nil {
		out.res = classifyTransport(r, wd, err)
		return out
	}
	usage := protocol.ExtractUsage(u.Protocol, raw)
	if converted {
		raw = convert.Response(ctx, inbound, u.Protocol, m.Model, origBody, sent, raw)
		// 转换库不采用传入的模型名：这里把上游回显的模型名换成 token group 的模型名（规格 FR-008）。
		raw = renameModel(raw, upstreamModel, m.Model)
	} else {
		raw = renameModel(raw, upstreamModel, m.Model)
	}
	copyHeaders(w.Header(), protocol.PassthroughResponseHeaders(resp.Header))
	w.Header().Set("Content-Type", orDefault(resp.Header.Get("Content-Type"), "application/json"))
	w.WriteHeader(http.StatusOK)
	w.Write(raw)
	out.res, out.usage, out.final = signals.Success(), usage, true
	return out
}

// relayParams 是流式转发需要的参数。
type relayParams struct {
	inbound, upProto    model.Protocol
	upstreamModel       string
	groupModel          string
	origBody, sent      []byte
	injected, converted bool
	idle                time.Duration
}

// relayStream 逐段转发上游的流式响应，同时做旁路观察（规格 FR-009、FR-010）。
func (h *Handler) relayStream(ctx context.Context, w http.ResponseWriter, r *http.Request, wd *watchdog,
	resp *http.Response, p relayParams) (result outcome) {
	rl := &relay{h: h, w: w, ctx: ctx, respHdr: resp.Header, inbound: p.inbound, upProto: p.upProto,
		model: p.groupModel, upstreamModel: p.upstreamModel, groupModel: p.groupModel,
		origBody: p.origBody, sent: p.sent, convert: p.converted}
	rl.watch = protocol.NewWatch(p.upProto, p.injected)
	// 即使流中断也保存实际报告的缓存量，不推测尚未收到的用量。
	defer func() { result.usage.CacheUsage = rl.watch.Usage.CacheUsage }()
	wd.arm(p.idle)
	body := &idleReader{r: resp.Body, wd: wd, idle: p.idle}
	parser := &protocol.Parser{}
	buf := make([]byte, 32*1024)
	for {
		n, rerr := body.Read(buf)
		for _, ev := range parser.Push(buf[:n]) {
			if done, out := rl.event(ev); done {
				return out
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return rl.broken(r, wd, rerr)
		}
	}
	for _, ev := range parser.Flush() {
		if done, out := rl.event(ev); done {
			return out
		}
	}
	return rl.finish()
}

// relay 保存一条流式转发的状态。
type relay struct {
	h       *Handler
	w       http.ResponseWriter
	ctx     context.Context
	respHdr http.Header
	inbound model.Protocol
	upProto model.Protocol
	model   string
	// upstreamModel 与 groupModel 用于把响应里回显的模型名换成 token group 的模型名。
	upstreamModel, groupModel string
	origBody, sent            []byte
	convert                   bool
	state                     any
	watch                     *protocol.Watch
	// committed 表示已经向调用方写出响应头：从这一刻起不能再切换成员。
	committed bool
	// pending 是首个内容事件之前缓存的前奏字节（入站协议格式）。
	pending []byte
	sawEnd  bool
}

// event 处理一条完整的上游事件。
func (rl *relay) event(ev protocol.Event) (bool, outcome) {
	class, drop, errRes := rl.watch.Observe(ev)
	if errRes != nil {
		return rl.upstreamError(*errRes)
	}
	var out []byte
	switch {
	case rl.convert:
		out = rl.translate(ev)
	case !drop:
		out = ev.Raw
	}
	if !rl.committed {
		if class != protocol.EventContent {
			// 前奏（流开始、心跳等）先不发给调用方：如果紧跟着出现错误事件，仍然可以切换成员。
			if len(rl.pending)+len(out) <= maxPending {
				rl.pending = append(rl.pending, out...)
			} else {
				rl.commit()
			}
			if !rl.committed {
				return false, outcome{}
			}
		} else {
			rl.commit()
		}
	}
	rl.write(out)
	return false, outcome{}
}

// upstreamError 处理上游在流里报告的错误。
func (rl *relay) upstreamError(res signals.Result) (bool, outcome) {
	if rl.committed {
		protocol.WriteStreamError(rl.w, rl.inbound, "上游在响应中途报告了错误")
		return true, outcome{res: res, httpStatus: http.StatusOK, final: true, midstream: true}
	}
	if res.Kind == signals.KindCallerError {
		// 调用方请求引起的错误且尚未输出：按 400 返回，保留上游的错误文案（规格 FR-012）。
		apiErr := protocol.ErrBadRequest(orDefault(res.Hint, "上游拒绝了这次请求"))
		protocol.WriteError(rl.w, rl.inbound, apiErr, model.NewRequestID(), rl.h.now())
		return true, outcome{res: res, httpStatus: http.StatusBadRequest, final: true}
	}
	// 尚未向调用方输出任何内容：交给编排循环切换成员。
	return true, outcome{res: res, httpStatus: http.StatusOK}
}

// commit 向调用方写出响应头，并把缓存的前奏发出去。
func (rl *relay) commit() {
	hdr := rl.w.Header()
	copyHeaders(hdr, protocol.PassthroughResponseHeaders(rl.respHdr))
	hdr.Set("Content-Type", "text/event-stream")
	hdr.Set("Cache-Control", "no-cache")
	hdr.Set("X-Accel-Buffering", "no")
	rl.w.WriteHeader(http.StatusOK)
	rl.committed = true
	pending := rl.pending
	rl.pending = nil
	rl.write(pending)
}

func (rl *relay) write(b []byte) {
	if len(b) == 0 {
		return
	}
	b = renameModel(b, rl.upstreamModel, rl.groupModel)
	rl.w.Write(b)
	if f, ok := rl.w.(http.Flusher); ok {
		f.Flush()
	}
	if bytes.Contains(b, []byte(endMarker(rl.inbound))) {
		rl.sawEnd = true
	}
}

// endMarker 返回入站协议的流结束标记，出现在写给调用方的字节里就说明流正常结束。
// 三种入站协议各看各的：把 [DONE] 或 message_stop 误认成 Responses 的结束，
// 就会在上游的流不完整时漏报（契约 4.4）。
func endMarker(inbound model.Protocol) string {
	switch inbound {
	case model.ProtocolAnthropic:
		return `"message_stop"`
	case model.ProtocolResponses:
		return `"response.completed"`
	}
	return "[DONE]"
}

// finish 在上游的流结束时收尾：补齐入站协议的结束事件，判断流是否完整。
func (rl *relay) finish() outcome {
	if !rl.committed {
		if len(rl.pending) == 0 {
			return outcome{res: signals.Result{Kind: signals.KindFailure, Hint: "上游没有返回任何内容"}}
		}
		rl.commit()
	}
	if !rl.watch.SawFinish && !rl.watch.SawDone {
		// 没有任何结束标志：流不完整。
		protocol.WriteStreamError(rl.w, rl.inbound, "上游的响应不完整")
		return outcome{res: signals.Result{Kind: signals.KindFailure, Hint: "上游的流式响应不完整"},
			httpStatus: http.StatusOK, final: true, midstream: true}
	}
	rl.ensureEnd()
	return outcome{res: signals.Success(), usage: rl.watch.Usage, httpStatus: http.StatusOK, final: true}
}

// ensureEnd 在流缺少入站协议的结束事件时补上。
//
// Responses 入站不补（contracts/gateway-responses.md 4.4）：response.completed 要带完整的输出与用量，
// 上游的流不完整时造不出来，造一个假的等于告诉调用方这次响应正常结束。走到这里说明上游的流
// 已经带了结束标志（finish 先判断过），只是转换器没有产出 completed——这种情况目前没有观察到，
// 真出现了调用方会看到流在最后一个事件之后直接关闭。
func (rl *relay) ensureEnd() {
	if rl.sawEnd || rl.inbound == model.ProtocolResponses {
		return
	}
	if rl.inbound == model.ProtocolAnthropic {
		rl.write(protocol.FormatEvent("message_stop", []byte(`{"type":"message_stop"}`)))
	} else {
		rl.write([]byte("data: [DONE]\n\n"))
		rl.sawEnd = true
	}
}

// broken 处理读取上游流时的错误。
func (rl *relay) broken(r *http.Request, wd *watchdog, err error) outcome {
	if r.Context().Err() != nil {
		// 调用方读到结束事件后立即关闭连接（不等上游返回 EOF，Codex CLI 稳定如此）不是取消：
		// 流内容与用量都已送达，按正常结束处理，避免误判为 cancelled 并丢掉用量与 token 阈值扣减。
		if rl.sawEnd && (rl.watch.SawFinish || rl.watch.SawDone) {
			return outcome{res: signals.Success(), usage: rl.watch.Usage, httpStatus: http.StatusOK, final: true}
		}
		return outcome{res: signals.Cancelled(), httpStatus: http.StatusOK, final: true}
	}
	res := signals.Result{Kind: signals.KindFailure, Hint: "上游中断了连接"}
	if wd.timedOut.Load() {
		res.Hint = "等待上游数据超时"
	}
	if !rl.committed {
		return outcome{res: res, httpStatus: http.StatusOK}
	}
	// 已经输出到一半：不重放、不切换，以协议约定的错误结束（规格 FR-009）。
	protocol.WriteStreamError(rl.w, rl.inbound, "上游连接中断，响应不完整")
	return outcome{res: res, httpStatus: http.StatusOK, final: true, midstream: true}
}

// translate 把一条上游事件转换成入站协议的事件。
func (rl *relay) translate(ev protocol.Event) []byte {
	line := make([]byte, 0, len(ev.Data)+32)
	for i, part := range bytes.Split(ev.Data, []byte("\n")) {
		if i > 0 {
			line = append(line, '\n')
		}
		line = append(line, "data: "...)
		line = append(line, part...)
	}
	outs := convert.Stream(rl.ctx, rl.inbound, rl.upProto, rl.model, rl.origBody, rl.sent, line, &rl.state)
	var b []byte
	for _, o := range outs {
		if rl.inbound == model.ProtocolAnthropic {
			o = patchDeltaUsage(o, rl.watch.Usage)
		}
		b = append(b, normalizeSSE(o)...)
	}
	return b
}

// patchDeltaUsage 把从上游事件里观测到的用量写进转换后的 message_delta 事件。
// 转换库在 OpenAI 上游 → Anthropic 入站的方向上产出的用量恒为 0；上游的用量要到流末尾才知道，
// 所以只能补在 message_delta 里（message_start 里的输入用量仍为 0，这是跨协议转换的已知损失）。
func patchDeltaUsage(item []byte, u protocol.Usage) []byte {
	if (u.Input == nil && u.Output == nil) || !bytes.Contains(item, []byte(`"type":"message_delta"`)) {
		return item
	}
	i := bytes.Index(item, []byte("data:"))
	if i < 0 {
		return item
	}
	var env map[string]json.RawMessage
	if json.Unmarshal(bytes.TrimRight(item[i+len("data:"):], "\r\n"), &env) != nil {
		return item
	}
	usage := map[string]int64{}
	json.Unmarshal(env["usage"], &usage)
	if u.Input != nil {
		usage["input_tokens"] = *u.Input
	}
	if u.Output != nil {
		usage["output_tokens"] = *u.Output
	}
	env["usage"], _ = json.Marshal(usage)
	data, err := json.Marshal(env)
	if err != nil {
		return item
	}
	return append(append(item[:i], "data: "...), data...)
}

// normalizeSSE 把转换库的一条输出规整成以空行结尾的完整 SSE 事件。
func normalizeSSE(item []byte) []byte {
	item = bytes.TrimRight(item, " \r\n")
	if len(item) == 0 {
		return nil
	}
	var b []byte
	if !bytes.HasPrefix(item, []byte("data:")) && !bytes.HasPrefix(item, []byte("event:")) &&
		!bytes.HasPrefix(item, []byte("id:")) && !bytes.HasPrefix(item, []byte(":")) {
		b = append(b, "data: "...)
	}
	b = append(b, item...)
	return append(b, '\n', '\n')
}

type idleReader struct {
	r    io.Reader
	wd   *watchdog
	idle time.Duration
}

// Read 每读到一段数据就重置空闲计时；超过空闲超时还没有新数据，watchdog 会取消请求。
func (ir *idleReader) Read(p []byte) (int, error) {
	n, err := ir.r.Read(p)
	if n > 0 {
		ir.wd.arm(ir.idle)
	}
	return n, err
}

// rewriteBody 把请求体里的模型名换成上游的真实模型名。其他字段原样保留（RawMessage），
// 只是被重新序列化。inject 为真且调用方没有要求用量时，补上 stream_options.include_usage。
func rewriteBody(body []byte, upstreamModel string, stream, inject bool) ([]byte, bool, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, false, err
	}
	if m == nil {
		m = map[string]json.RawMessage{}
	}
	m["model"], _ = json.Marshal(upstreamModel)
	injected := false
	if inject && stream {
		if raw, ok := m["stream_options"]; ok {
			var so map[string]json.RawMessage
			if json.Unmarshal(raw, &so) == nil && so != nil {
				if !bytes.Equal(bytes.TrimSpace(so["include_usage"]), []byte("true")) {
					so["include_usage"] = json.RawMessage("true")
					m["stream_options"], _ = json.Marshal(so)
					injected = true
				}
			}
		} else {
			m["stream_options"] = json.RawMessage(`{"include_usage":true}`)
			injected = true
		}
	}
	out, err := json.Marshal(m)
	return out, injected, err
}

func classifyTransport(r *http.Request, wd *watchdog, err error) signals.Result {
	if r.Context().Err() != nil {
		return signals.Cancelled()
	}
	res := signals.ClassifyError(err, nil)
	if wd.timedOut.Load() {
		res.Hint = "等待上游响应超时"
	}
	return res
}

func rulesOf(u *model.Upstream) []signals.Rule {
	out := make([]signals.Rule, 0, len(u.QuotaRules))
	for _, r := range u.QuotaRules {
		out = append(out, signals.Rule{MatchStatus: r.MatchStatus, MatchBodyKeyword: r.MatchBodyKeyword,
			CooldownMS: r.CooldownMS, Enabled: r.Enabled})
	}
	return out
}

func copyHeaders(dst, src http.Header) {
	for k, v := range src {
		dst[k] = v
	}
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit))
	if err == nil && int64(len(data)) >= limit {
		return data, errors.New("响应或请求体超过大小上限")
	}
	return data, err
}

// discardWriter 吞掉转发过程中写出的响应；探测时使用，探测只关心结果归类与用量。
type discardWriter struct{ header http.Header }

func (d *discardWriter) Header() http.Header {
	if d.header == nil {
		d.header = http.Header{}
	}
	return d.header
}

func (d *discardWriter) Write(b []byte) (int, error) { return len(b), nil }
func (d *discardWriter) WriteHeader(int)             {}

// ProbeUpstream 对一个上游上的某个模型发起一次真实的、输出长度最小的请求（规格 FR-025）。
// 它不经过选路与编排，只复用超时、错误分类与用量提取。返回上游状态码、用量与归类。
// modelName 为空时用上游模型列表里的第一个。
func (h *Handler) ProbeUpstream(ctx context.Context, snap *model.Snapshot, u *model.Upstream, modelName string) (int, protocol.Usage, signals.Result) {
	name := modelName
	if name == "" && len(u.Models) > 0 {
		name = u.Models[0]
	}
	modelJSON, _ := json.Marshal(name)
	body := []byte(`{"model":` + string(modelJSON) + `,"max_tokens":1,"messages":[{"role":"user","content":"ping"}]}`)
	cred, err := h.credential(snap, u)
	if err != nil {
		return 0, protocol.Usage{}, signals.Result{Kind: signals.KindFailure, Hint: "无法读取上游凭据"}
	}
	pctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	t := h.timeoutsFor(snap, u)
	pctx = context.WithValue(pctx, connectTimeoutKey{}, t.connect)
	wd := &watchdog{cancel: cancel}
	r, _ := http.NewRequestWithContext(pctx, http.MethodPost, "http://tgw.invalid/probe", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	out := h.exchange(pctx, &discardWriter{}, r, wd, snap, u, name, u.Protocol, meta{Model: name},
		body, body, false, false, t, cred, "probe", false)
	return out.httpStatus, out.usage, out.res
}

// renameModel 把响应里回显的上游模型名换成 token group 的模型名（规格 FR-008）。
// 只替换与发往上游的模型名完全一致的那个字符串；上游回显别的名称时保持原样。
func renameModel(b []byte, upstreamModel, groupModel string) []byte {
	if upstreamModel == "" || upstreamModel == groupModel {
		return b
	}
	from, to := []byte(`"`+upstreamModel+`"`), []byte(`"`+groupModel+`"`)
	if !bytes.Contains(b, from) {
		return b
	}
	return bytes.ReplaceAll(b, from, to)
}

// redactHint 把可能被上游回显的凭据从错误摘要里去掉。
func redactHint(hint, secret string) string {
	if len(secret) < 4 || !strings.Contains(hint, secret) {
		return hint
	}
	return strings.ReplaceAll(hint, secret, "…")
}

// prepareRequest 供选路核对和实际发送共用，包含已学习的思考字段补全规则。
func (h *Handler) prepareRequest(inbound model.Protocol, u *model.Upstream, upstreamModel string, m meta, body []byte) ([]byte, bool, error) {
	converted := convert.Needed(inbound, u.Protocol)
	injected := false
	var sent []byte
	var err error
	if converted {
		// 入站与上游协议不同：交给转换库（规格 FR-011）。
		sent = convert.Request(inbound, u.Protocol, upstreamModel, body, m.Stream)
		if u.Protocol == model.ProtocolOpenAI && m.Stream {
			// 上游是 OpenAI 协议时，转换后的请求同样补上 include_usage，才能从上游事件里提取用量。
			if withUsage, inj, err := rewriteBody(sent, upstreamModel, true, true); err == nil {
				sent, injected = withUsage, inj
			}
		}
	} else if sent, injected, err = rewriteBody(body, upstreamModel, m.Stream, true); err != nil {
		return nil, false, err
	}
	// 这个上游成员之前以「缺少 reasoning_content」拒绝过请求：之后的请求主动补占位（规格 FR-010 补充）。
	if u.Protocol == model.ProtocolOpenAI && h.needsReasoningReplay(u.ID, upstreamModel) {
		if patched, changed := convert.FillReasoningContent(sent); changed {
			sent = patched
		}
	}

	return sent, injected, nil
}
