package scheduler

// 受管执行的帧循环（serve）：TGW 侧协议端点的实现，契约第 2、8 节。
//
// 这个 goroutine 拥有 managedRun 的协议状态。它读管道、核对序号、按类型处理帧，写受管执行自己的
// 持久状态（worker_events、worker_runs、会话引用），**不迁移任务状态**——任务状态只在
// finishManaged（循环 goroutine）里改。
//
// 结束的方式只有下面几种，每一种都回答了「谁终止进程、留下什么事实」：
//
//	正常        收到 end → 继续读到 EOF（核对「恰好一个终帧」）→ 等进程退出（至多 managedExitGrace）
//	本端停止    stopCh 关闭 → 发 cancel → 等终帧与退出（至多 managedCancelGrace），否则终止
//	超时        握手或关键控制应答超过 30 秒 → 终止整棵进程树，timedOut 置位
//	协议错误    串号、缺帧、截断、非法帧、状态机之外的帧、终帧之后又来一帧 → 终止整棵进程树
//	管道关闭    没有终帧就读到 EOF（宿主崩溃或被外部结束）→ 按协议错误处理
//
// 读行在单独的 goroutine 里（ReadLine 是阻塞的）：超时与停止都不必等它返回。

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"database/sql"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workerproto"
	"tgw/internal/workertools"
)

// serve 跑完一代受管进程，返回时进程已回收、裁决所需的事实都已写进 m。
func (m *managedRun) serve(s *Scheduler, rt *runningTask) {
	m.lines = make(chan managedLine, 16)
	m.serveDone = make(chan struct{})
	go m.readLines()
	defer func() {
		close(m.serveDone)
		m.reap()
		m.flushText(s)
		m.persistRun(s, rt)
	}()

	// start.budget 是这一轮的预算总额：第一代进程看到的是刚分配的 32 / 64 / 3，用户追加过的是追加后的值。
	// 启动事务刚刚分配过预算，这里读不到就退回默认值（只为不让 start 发不出去；预扣时还会再核对余额）。
	budget := defaultWorkerBudget
	if b, err := s.store.GetWorkerBindingTx(s.ctx(), nil, m.taskID, m.round); err == nil && b != nil {
		if total, _ := budgetOf(b); total != (workerproto.Budget{}) {
			budget = total
		}
	}
	if err := m.send(workerproto.TypeStart, &workerproto.StartBody{
		TaskID: strconv.FormatInt(m.taskID, 10), Round: m.round, SubmissionID: m.submissionID,
		Mode: m.mode, SessionID: m.resumeSession(), Cursor: int(m.resumeCursor(s)), Model: m.model, BaseURL: m.baseURL,
		Tools: m.tools, Budget: budget,
	}); err != nil {
		return
	}

	timer := time.NewTimer(managedHandshakeTimeout)
	defer timer.Stop()
	// ticker 每秒把活动毫秒固化进库（契约 9.6）。
	ticker := time.NewTicker(managedActiveTick)
	defer ticker.Stop()
	// waiting 为真表示宿主正在等模型或工具（它发过 progress{kind:"wait"}）：这段时间不计入 30 秒。
	waiting := false
	for {
		select {
		case <-ticker.C:
			m.persistActive(s, rt)
		case <-m.stopCh:
			// 调度器要求停止：发 cancel，给宿主 managedCancelGrace 收尾；裁决只看停止原因。
			m.cancel()
			m.finish(s, rt, managedCancelGrace)
			return
		case <-timer.C:
			if waiting {
				// 等模型或工具本身不计时：计时器到期时正好在等待中，重新挂起
				timer.Reset(managedHandshakeTimeout)
				continue
			}
			m.timedOut = true
			m.protoErr = fmt.Errorf("%w：握手或关键控制应答超过 %d 秒没有到达",
				workerproto.ErrProtocol, int(managedHandshakeTimeout/time.Second))
			m.proc.Terminate()
			return
		case l, ok := <-m.lines:
			if !ok || l.err != nil {
				if ok && !errors.Is(l.err, workerproto.ErrEof) && m.protoErr == nil {
					m.protoErr = l.err
				}
				if m.end == nil && m.protoErr == nil {
					m.protoErr = fmt.Errorf("%w：宿主关闭了管道但没有发送终帧", workerproto.ErrProtocol)
				}
				// 管道关闭：等进程退出后裁决。指令还没发出时没有任何副作用，那是已确认的安全失败。
				return
			}
			done := m.handle(s, rt, l.raw)
			if m.protoErr != nil {
				return // 协议错误：已经终止进程，不再读
			}
			if done {
				m.finish(s, rt, managedExitGrace)
				return
			}
			// 每收到一个非 wait 的帧重新计时 30 秒；wait 期间不计时。
			waiting = m.lastFrameWasWait
			if !waiting {
				timer.Reset(managedHandshakeTimeout)
			}
		}
	}
}

// readLines 把标准输出逐行读出来交给 serve。读到 EOF 或出错时送出带 err 的最后一项并关闭通道。
// serve 结束后（serveDone 关闭）它不会永远阻塞：reap 保证进程已回收，管道随之关闭。
func (m *managedRun) readLines() {
	defer close(m.lines)
	for {
		raw, err := m.out.ReadLine()
		select {
		case m.lines <- managedLine{raw: raw, err: err}:
		case <-m.serveDone:
			return
		}
		if err != nil {
			return
		}
	}
}

// finish 在「这次执行不再需要新帧」之后收尾：读完剩余的帧（核对恰好一个终帧），等进程自己退出；
// 到时还没有退出就终止整棵进程树（graceExpired 置位）。
//
// 全部在 serve goroutine 里做，不与别的 goroutine 共享状态。契约第 8.6 节：end 已收但进程未退出时，
// TGW 至多等 managedExitGrace 再终止。
func (m *managedRun) finish(s *Scheduler, rt *runningTask, grace time.Duration) {
	t := time.NewTimer(grace)
	defer t.Stop()
	// 收尾等待里进程还活着，计时照常固化（契约 9.6）。
	ticker := time.NewTicker(managedActiveTick)
	defer ticker.Stop()
	expired := false
read:
	for {
		select {
		case <-ticker.C:
			m.persistActive(s, rt)
		case l, ok := <-m.lines:
			if !ok {
				break read
			}
			if l.err != nil {
				if !errors.Is(l.err, workerproto.ErrEof) && m.protoErr == nil {
					m.protoErr = l.err
				}
				break read // 管道关了：去等进程退出
			}
			// 终帧之后的帧只用于核对：同序号同字节的重复终帧丢弃，其余一律协议错误（handle 里判）。
			m.handle(s, rt, l.raw)
		case <-t.C:
			expired = true
			break read
		}
	}
	if expired {
		m.graceExpired = true
		m.proc.Terminate()
		// 终止后管道随之关闭；把已经写出的帧读完（读到 EOF 结束）。
		for l := range m.lines {
			if l.err == nil {
				m.handle(s, rt, l.raw)
			}
		}
		return
	}
	// 管道已关闭：等进程自己退出，到时终止。
	for {
		select {
		case <-ticker.C:
			m.persistActive(s, rt)
		case <-m.proc.Done():
			return
		case <-t.C:
			m.graceExpired = true
			m.proc.Terminate()
			return
		}
	}
}

// reap 等进程回收并取退出码。进程还在跑就先终止再等（不会发生：每条结束路径都已 Terminate 或等到 Done）。
func (m *managedRun) reap() {
	select {
	case <-m.proc.Done():
	default:
		m.proc.Terminate()
		<-m.proc.Done()
	}
	code, err := m.proc.Wait()
	if err != nil {
		m.waitErr = err
		return
	}
	m.exitCode = &code
}

// handle 解出并处理一帧。返回 true 表示已经收到终帧。协议错误记录在 m.protoErr 里并终止进程。
func (m *managedRun) handle(s *Scheduler, rt *runningTask, raw []byte) bool {
	f, err := workerproto.Decode(raw, m.runID, m.generation)
	if err == nil {
		var dup bool
		if dup, err = m.tracker.Accept(f, raw); err == nil {
			if dup {
				return false // 同序号同字节的重复帧：丢弃，不产生副作用（契约第 8.1 节）
			}
			if m.end != nil {
				err = fmt.Errorf("%w：终帧之后又收到 %s 帧（seq=%d）", workerproto.ErrProtocol, f.Type, f.Seq)
			} else {
				return m.dispatch(s, rt, f)
			}
		}
	}
	m.fail(err)
	return m.end != nil
}

// fail 记下一个协议错误并终止整棵进程树（第 3 节：停止执行并核对）。
func (m *managedRun) fail(err error) {
	if m.protoErr == nil {
		m.protoErr = err
	}
	m.proc.Terminate()
}

// dispatch 按类型处理一帧。返回 true 表示已收到终帧。收到状态机之外的类型是协议错误。
func (m *managedRun) dispatch(s *Scheduler, rt *runningTask, f workerproto.Frame) bool {
	m.lastFrameWasWait = false
	switch f.Type {
	case workerproto.TypeReady:
		return m.onReady(s, rt, f)
	case workerproto.TypeSession:
		return m.onSession(s, rt, f)
	case workerproto.TypeProgress, workerproto.TypeModelReserve, workerproto.TypeInteraction, workerproto.TypeToolRequest, workerproto.TypeEnd, workerproto.TypeAck:
		if m.state != mstRunning {
			m.fail(fmt.Errorf("%w：状态 %s 收到 %s 帧", workerproto.ErrProtocol, m.state, f.Type))
			return false
		}
		switch f.Type {
		case workerproto.TypeProgress:
			return m.onProgress(s, rt, f)
		case workerproto.TypeModelReserve:
			return m.onReserve(s, f)
		case workerproto.TypeInteraction:
			return m.onInteraction(s, rt, f)
		case workerproto.TypeToolRequest:
			// 工具回包成功不等于收到终帧，仍要处理后续预扣、停止请求和工具调用。
			m.onToolRequest(s, rt, f)
			return false
		case workerproto.TypeAck:
			return m.onAck(f)
		default:
			return m.onEnd(s, rt, f)
		}
	}
	m.fail(fmt.Errorf("%w：收到未知或状态机之外的帧类型 %q", workerproto.ErrProtocol, f.Type))
	return false
}

// onReady 处理握手：核对协议版本与发行清单，然后（续作模式下）直接进入 running 并发出指令。
func (m *managedRun) onReady(s *Scheduler, rt *runningTask, f workerproto.Frame) bool {
	if m.state != mstAwaitReady {
		m.fail(fmt.Errorf("%w：状态 %s 收到 ready 帧", workerproto.ErrProtocol, m.state))
		return false
	}
	var b workerproto.ReadyBody
	if err := workerproto.DecodeBody(f, &b); err != nil {
		m.fail(err)
		return false
	}
	m.ready = &b
	if !m.matchesManifest(&b) {
		// 与发行清单不一致：包里的两个文件不是同一次构建的产物，按 incompatible 进待核对
		m.incompatible = fmt.Sprintf("宿主报告 protocol=%d engineVersion=%s capabilities=%v，与发行清单不符",
			b.Protocol, b.EngineVersion, b.Capabilities)
		m.protoErr = fmt.Errorf("%w：%s", workerproto.ErrProtocol, m.incompatible)
		m.proc.Terminate()
		return false
	}
	s.recordManagedEvent(rt, model.WorkerEventRunStart,
		fmt.Sprintf("宿主就绪：引擎 %s，桥接 %s", b.EngineVersion, b.BridgeVersion),
		fmt.Sprintf(`{"runId":%q,"generation":%d,"engineVersion":%q,"bridgeVersion":%q}`, m.runID, m.generation, b.EngineVersion, b.BridgeVersion))
	switch m.mode {
	case workerproto.ModeNew:
		m.state = mstAwaitSession
		return false
	case workerproto.ModeResume:
		// 恢复原回合：宿主核对 start 里的会话引用后自己接着跑（resume），TGW 不发指令——
		// 契约第 2 节：恢复原回合只投递已决事项。这一代本就在继续上一代的工作，
		// 所以任何失败都是「无法确认上一代做到了哪一步」，要进核对。
		m.state = mstRunning
		m.workStarted = true
		return false
	}
	// 续作：上一回合已结束，宿主核对会话引用后等 TGW 的新指令（新提交号）。
	m.state = mstRunning
	return m.sendInput(s)
}

// onSession 处理新会话：会话引用先落库，再回 ack，然后才发指令（契约第 2 节的新建顺序）。
func (m *managedRun) onSession(s *Scheduler, rt *runningTask, f workerproto.Frame) bool {
	if m.state != mstAwaitSession {
		m.fail(fmt.Errorf("%w：状态 %s 收到 session 帧", workerproto.ErrProtocol, m.state))
		return false
	}
	var b workerproto.SessionBody
	if err := workerproto.DecodeBody(f, &b); err != nil {
		m.fail(err)
		return false
	}
	if b.SubmissionID != m.submissionID {
		m.fail(fmt.Errorf("%w：session 帧的提交号 %q 不是本次启动的 %q", workerproto.ErrProtocol, b.SubmissionID, m.submissionID))
		return false
	}
	m.sessionID, m.cursor = b.SessionID, int64(b.Cursor)
	// SDK 新会话引用落库后再 ack：TGW 可能在任何时刻被杀，只在收尾时才写的话恢复后续接不上。
	if err := s.store.InTx(s.ctx(), func(tx *sql.Tx) error {
		if err := s.recordSessionRefTx(tx, m, true); err != nil {
			return err
		}
		_, err := s.store.AppendWorkerEventTx(s.ctx(), tx, &model.WorkerEvent{
			TaskID: m.taskID, ExecutionRound: m.round, RunID: m.runID, Kind: model.WorkerEventSession,
			Summary: "新会话已建立", Refs: fmt.Sprintf(`{"runId":%q,"sessionId":%q,"cursor":%d}`, m.runID, b.SessionID, b.Cursor),
		})
		return err
	}); err != nil {
		// 写库失败就不能让宿主继续：没有持久化的会话引用，之后无法续接
		m.fail(fmt.Errorf("持久化会话引用失败：%v", err))
		return false
	}
	m.state = mstRunning
	m.ack()
	return m.sendInput(s)
}

// sendInput 发出这次执行的指令。
func (m *managedRun) sendInput(s *Scheduler) bool {
	if err := m.send(workerproto.TypeInput, &workerproto.InputBody{SubmissionID: m.submissionID, Text: m.inputText}); err != nil {
		return false
	}
	m.workStarted = true
	s.markSubmission(m, model.SubmissionSubmitted)
	return false
}

// onProgress 处理进度帧：文本片段合并后落库，其余种类各记一条事件。wait 暂停握手计时。
func (m *managedRun) onProgress(s *Scheduler, rt *runningTask, f workerproto.Frame) bool {
	var b workerproto.ProgressBody
	if err := workerproto.DecodeBody(f, &b); err != nil {
		m.fail(err)
		return false
	}
	if b.Kind == workerproto.ProgressWait {
		m.lastFrameWasWait = true
		return false
	}
	if b.Cursor > 0 {
		m.cursor = int64(b.Cursor)
	}
	if b.Kind == workerproto.ProgressText {
		m.text.WriteString(b.Summary)
		if m.text.Len() >= managedEventLimit {
			m.flushText(s)
		}
	} else {
		m.flushText(s)
		s.recordManagedEvent(rt, model.WorkerEventProgress, clipBytes(model.MaskKeyInText(b.Summary), managedEventLimit),
			fmt.Sprintf(`{"kind":%q,"cursor":%d}`, b.Kind, b.Cursor))
	}
	m.afterProgress()
	return false
}

// afterProgress 是「每收到若干帧回一个 ack」的计数点。
func (m *managedRun) afterProgress() {
	m.unacked++
	if m.unacked >= managedAckEvery {
		m.ack()
	}
}

// onReserve 处理预扣请求：TGW 一侧的预算闸门（契约第 9 节）。
//
// 预扣事务（store.ReserveWorkerBudgetTx）在同一个事务里查重、核对余额、写预扣记录与已用量与事件，
// 之后才回 model.permit。这里只做运行写入前提的核对（契约 9.5 第 2 步）——serve goroutine 持有运行态：
//
//   - 调度器已经要求停止：不再回应新的预扣，也不写预扣记录（契约 9.4）。不回一条「不许可」是有意的：
//     宿主把 allowed:false 一律当作预算不足，那会给一次正在被取消的执行留下「预算拒绝」的假象。
//     回合随 cancel 被引擎丢弃，闸门的等待也随之结束；结果仍是取消。
//   - 提交号不是本次启动带来的：宿主发的请求对不上这次执行。照常回一条不许可（宿主会按预算耗尽
//     收尾），裁决时发现拒绝的原因不是余额不足，转去核对。
//
// 被拒的事实记在 managedRun 上：终帧报告 tgw_budget 时，裁决要拿它核对宿主的说法（见 judgeManaged）。
func (m *managedRun) onReserve(s *Scheduler, f workerproto.Frame) bool {
	var b workerproto.ReserveBody
	if err := workerproto.DecodeBody(f, &b); err != nil {
		m.fail(err)
		return false
	}
	if !m.newRequest(f.Seq, b.RequestID) {
		return false
	}
	permit := workerproto.PermitBody{ReplyTo: f.Seq, RequestID: b.RequestID, OperationID: b.OperationID}
	// kind 是拒绝的细因（denyBudget / denySubmission / denyConflict），进裁决；reason 是给宿主看的原因。
	deny := func(kind denyKind, reason string) bool {
		m.reservesDenied++
		m.lastDenial = kind
		permit.Reason = reason
		_ = m.send(workerproto.TypeModelPermit, &permit)
		return false
	}
	note := func(summary, refs string) {
		if err := s.recordEventTx(m, model.WorkerEventReserve, summary, refs); err != nil {
			slogErr("记录预扣被拒的事件失败", "task", m.taskID, "err", err)
		}
	}
	if reason := m.stopReason(); reason != "" {
		// 运行写入前提不成立：不回应、不写预扣记录、不扣。事件照记，事后能看出来。
		note("预扣没有处理：调度器已要求停止（"+reason+"）",
			fmt.Sprintf(`{"kind":%q,"operationId":%q,"allowed":false,"reason":"stopping"}`, b.Purpose, b.OperationID))
		return false
	}
	if m.budgetStop {
		// 工具预算（或调试检查的调试预算，契约 11.3）已用完（契约 10.6）：之后的模型请求一律以预算不足
		// 拒绝，引擎随即按预算耗尽收尾。
		reason, label, bucket := m.budgetStopReason, "工具", "tool"
		if reason == "" {
			reason = store.ReasonToolBudget
		}
		if reason == store.ReasonDebugBudget {
			label, bucket = "调试", "debug"
		}
		note("预扣不许可："+label+"预算已用完，等待追加",
			fmt.Sprintf(`{"kind":%q,"operationId":%q,"allowed":false,"reason":%q}`, b.Purpose, b.OperationID, bucket+"_budget"))
		return deny(denyBudget, reason)
	}
	if b.SubmissionID != m.submissionID {
		note("预扣不许可：提交号不是本次启动的",
			fmt.Sprintf(`{"kind":%q,"operationId":%q,"allowed":false,"reason":"submission","given":%q,"expected":%q}`,
				b.Purpose, b.OperationID, b.SubmissionID, m.submissionID))
		return deny(denySubmission, "submission mismatch")
	}
	// 模型请求的扣减向量是 (1,0,0)（数据模型第 3 节第 3 条）。参数指纹是用途与提交号：同一个操作号换了
	// 用途或提交号再来是冲突，不是重放。
	res, err := s.store.ReserveWorkerBudgetTx(s.ctx(), nil, store.ReserveInput{
		TaskID: m.taskID, ExecutionRound: m.round, Kind: model.ReserveModel,
		OperationID: b.OperationID, RunID: m.runID, Fingerprint: b.Purpose + "\x00" + b.SubmissionID,
		CostModel: 1,
	})
	if err != nil {
		if errors.Is(err, store.ErrBudgetVersion) {
			// 同一个操作号带着不同的参数又来了：宿主与 TGW 对这一次发送的认识不一致。不许可，
			// 由宿主按「许可不确定」收尾，TGW 转去核对。
			return deny(denyConflict, "operation replayed with different parameters")
		}
		// 写库失败：预扣没有落库就不能放行（FR-518：每次请求发送前持久预扣）。这次运行无法继续可信地
		// 预算，按内部错误终止——不发终帧，由退出报告裁决并进核对。
		m.fail(fmt.Errorf("预扣事务失败（操作 %s）：%w", b.OperationID, err))
		return false
	}
	if !res.Allowed {
		// 余额不足：预扣事务已经写了事件。这里记下细因，终帧报告 tgw_budget 时裁决要用。
		return deny(denyBudget, res.Reason)
	}
	_, permit.Remaining = budgetOf(res.Binding)
	permit.Allowed = true
	_ = m.send(workerproto.TypeModelPermit, &permit)
	return false
}

// onInteraction 处理中断帧。待办先落库、写事件，再按类型决定：应用工具的审批按冻结的策略判定
// （decideTool，契约 10.4）；其余（计划审批、提问、引擎自带工具）一律挂起——回 suspend，宿主 ack 后
// 发 interrupted 终帧并退出。只有挂起的待办进 m.interactions：已决的（批准或拒绝）不是未处理的待办。
func (m *managedRun) onInteraction(s *Scheduler, rt *runningTask, f workerproto.Frame) bool {
	var b workerproto.InteractionBody
	if err := workerproto.DecodeBody(f, &b); err != nil {
		m.fail(err)
		return false
	}
	if !m.newRequest(f.Seq, b.RequestID) {
		return false
	}
	if b.SessionID != m.sessionID {
		m.fail(fmt.Errorf("%w：中断不属于当前会话", workerproto.ErrProtocol))
		return false
	}
	m.seenPending[b.SDKInteractionID] = true
	summary, refs := m.describeInteraction(&b)
	if err := s.recordEventTx(m, model.WorkerEventInteraction, summary, refs); err != nil {
		m.fail(fmt.Errorf("记录待办失败：%v", err))
		return false
	}
	if m.stopReason() != "" {
		// 调度器已经要求停止：不再回决定，由 serve 的停止路径发 cancel
		return false
	}
	if sent, err := m.deliverDecision(s, rt, f.Seq, &b); err != nil {
		m.fail(fmt.Errorf("投递决定失败：%w", err))
		return false
	} else if sent {
		return false
	}
	if b.Kind == workerproto.InteractionApproval && isAppTool(b.Tool) {
		return m.decideTool(s, rt, f, &b)
	}
	if b.Kind == workerproto.InteractionApproval && workertools.IsContextTool(b.Tool) {
		return m.decideContextTool(s, f, &b)
	}
	ix, err := s.persistInteraction(m, &b, nil, workerproto.ActionSuspend)
	if err != nil {
		m.fail(fmt.Errorf("持久化待办与决定失败：%v", err))
		return false
	}
	if err := s.recordEventTx(m, model.WorkerEventDecision, decisionSummary(b.Tool, "", workerproto.ActionSuspend, ""), decisionRefs(ix, workerproto.ActionSuspend)); err != nil {
		m.fail(fmt.Errorf("记录决定失败：%v", err))
		return false
	}
	m.interactions = append(m.interactions, b)
	// 写失败时 send 已经记下协议错误并终止进程；serve 的循环据此结束。
	_ = m.sendDecision(f.Seq, &b, workerproto.ActionSuspend)
	return false
}

// onAck 记下宿主已确认的本端帧序号。
func (m *managedRun) onAck(f workerproto.Frame) bool {
	var b workerproto.AckBody
	if err := workerproto.DecodeBody(f, &b); err != nil {
		m.fail(err)
		return false
	}
	if b.Through > m.sender.Sent() {
		m.fail(fmt.Errorf("%w：ack.through=%d 超过本端已发出的 %d", workerproto.ErrProtocol, b.Through, m.sender.Sent()))
		return false
	}
	m.lastOwnAck = b.Through
	return false
}

// onEnd 处理终帧：核对它与这次执行已知的会话、待办一致。
func (m *managedRun) onEnd(s *Scheduler, rt *runningTask, f workerproto.Frame) bool {
	var b workerproto.EndBody
	if err := workerproto.DecodeBody(f, &b); err != nil {
		m.fail(err)
		return false
	}
	if m.sessionID != "" && b.SessionID != m.sessionID {
		m.fail(fmt.Errorf("%w：终帧的会话 %q 不是本次执行的 %q", workerproto.ErrProtocol, b.SessionID, m.sessionID))
		return false
	}
	m.end = &b
	m.sessionID, m.cursor = b.SessionID, int64(b.Cursor)
	m.pendingKnown = true
	for _, id := range b.Pending {
		if !m.seenPending[id] {
			m.pendingKnown = false
		}
	}
	m.flushText(s)
	// run_end 事件由收尾事务写（settleWorkerTx）：那时才知道裁决结果（concluded / reconcile）。
	return true
}
