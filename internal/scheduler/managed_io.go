package scheduler

// 受管执行的小件：帧的发送、ack、请求号查重、会话引用与事件落库。都不迁移任务状态。

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workerproto"
)

func (s *Scheduler) ctx() context.Context { return context.Background() }

// send 给本端的下一帧编号并写出。写失败（对端已退出、管道已关）记为协议错误：宿主失联，执行无法继续。
func (m *managedRun) send(typ string, body any) error {
	line, seq, err := m.sender.Next(typ, body)
	if err != nil {
		m.fail(fmt.Errorf("生成 %s 帧失败：%v", typ, err))
		return err
	}
	if err := m.in.WriteLine(line); err != nil {
		m.fail(fmt.Errorf("%w：写 %s 帧（seq=%d）失败：%v", workerproto.ErrProtocol, typ, seq, err))
		return err
	}
	return nil
}

// ack 告知宿主「到第几帧为止都已持久化」。不对 ack 回 ack（契约第 8.3 节）。
func (m *managedRun) ack() {
	m.unacked = 0
	_ = m.send(workerproto.TypeAck, &workerproto.AckBody{Through: m.tracker.Through()})
}

// sendDecision 回一条决定。
func (m *managedRun) sendDecision(replyTo int, ix *workerproto.InteractionBody, action string) error {
	return m.sendDecisionWith(replyTo, ix, action, "")
}

// sendDecisionWith 回一条决定；approve_once 可以带一次授权号（契约 10.2）。
func (m *managedRun) sendDecisionWith(replyTo int, ix *workerproto.InteractionBody, action, authorizationID string) error {
	return m.send(workerproto.TypeDecision, &workerproto.DecisionBody{
		ReplyTo: replyTo, RequestID: ix.RequestID, SDKInteractionID: ix.SDKInteractionID, Action: action,
		AuthorizationID: authorizationID,
	})
}

// cancel 发出 cancel 帧（只发一次）。reason 是调度器已接受的停止原因。
func (m *managedRun) cancel() {
	if m.cancelSent {
		return
	}
	m.cancelSent = true
	reason := m.stopReason()
	switch reason {
	case "":
		reason = workerproto.CancelCancelled
	case stopRestrict:
		// 策略收紧按暂停处理（契约 12.6）：宿主的 cancel 帧只认第 5 节的词表，没有 restricted。
		reason = workerproto.CancelPaused
	}
	_ = m.send(workerproto.TypeCancel, &workerproto.CancelBody{Reason: reason})
}

// newRequest 给一个请求号（model.reserve / interaction / tool.request 的 requestId）查重。
// 同一运行内 requestId 必须唯一；重复出现的请求号说明对端重用了编号，按协议错误处理。
func (m *managedRun) newRequest(seq int, requestID string) bool {
	if prev, ok := m.seenRequests[requestID]; ok {
		m.fail(fmt.Errorf("%w：请求号 %q 重复出现（第 %d 帧与第 %d 帧）", workerproto.ErrProtocol, requestID, prev, seq))
		return false
	}
	m.seenRequests[requestID] = seq
	return true
}

// resumeSession 与 resumeCursor 给 start 帧填会话引用：续接与续作都带上一代的值。
func (m *managedRun) resumeSession() string { return m.sessionID }
func (m *managedRun) resumeCursor(s *Scheduler) int64 {
	if m.mode == workerproto.ModeNew {
		return 0
	}
	b, err := s.store.GetWorkerBindingTx(s.ctx(), nil, m.taskID, m.round)
	if err != nil || b == nil {
		return 0
	}
	return b.Cursor
}

// matchesManifest 报告 ready 帧的协议、引擎版本与能力是否与发行清单一致（契约第 8.3 节）。
func (m *managedRun) matchesManifest(b *workerproto.ReadyBody) bool {
	if m.manifest == nil {
		return false
	}
	return b.Protocol == m.manifest.Protocol && b.EngineVersion == m.manifest.EngineVersion &&
		sameCaps(b.Capabilities, m.manifest.Capabilities)
}

// sameCaps 报告两组能力是否相同（不计顺序）。
func sameCaps(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x := append([]string(nil), a...)
	y := append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	return strings.Join(x, "\x00") == strings.Join(y, "\x00")
}

// recordSessionRefTx 把会话引用写进绑定与 tasks.session_id（同一个事务，由调用方提交）。
func (s *Scheduler) recordSessionRefTx(tx *sql.Tx, m *managedRun, hasSession bool) error {
	ctx := s.ctx()
	sid := m.sessionID
	if _, err := s.store.UpdateWorkerBindingTx(ctx, tx, m.taskID, m.round, store.WorkerBindingPatch{
		SessionID: &sid, Cursor: &m.cursor, HasSession: &hasSession, SubmissionID: &m.submissionID,
	}); err != nil {
		return err
	}
	return s.store.SetSessionTx(ctx, tx, m.taskID, &sid)
}

// markSubmission 把提交号的状态推进到 st。
func (s *Scheduler) markSubmission(m *managedRun, st string) {
	ctx := s.ctx()
	b, err := s.store.GetWorkerBindingTx(ctx, nil, m.taskID, m.round)
	if err != nil {
		return
	}
	_ = s.store.UpsertWorkerSubmissionTx(ctx, nil, &model.WorkerSubmission{
		ScopeID: m.scopeID, SessionID: bindingSession(b), SubmissionID: m.submissionID,
		TaskID: m.taskID, ExecutionRound: m.round, State: st,
	})
}

// recordManagedEvent 追加一条脱敏事件（独立事务）。
func (s *Scheduler) recordManagedEvent(rt *runningTask, kind, summary, refs string) {
	m := rt.managed
	if err := s.recordEventTx(m, kind, summary, refs); err != nil {
		slogErr("记录受管执行事件失败", "task", m.taskID, "err", err)
	}
}

func (s *Scheduler) recordEventTx(m *managedRun, kind, summary, refs string) error {
	ctx := s.ctx()
	return s.store.InTx(ctx, func(tx *sql.Tx) error {
		_, err := s.store.AppendWorkerEventTx(ctx, tx, &model.WorkerEvent{
			TaskID: m.taskID, ExecutionRound: m.round, RunID: m.runID, Kind: kind,
			Summary: clipBytes(model.MaskKeyInText(summary), managedEventLimit), Refs: refs,
		})
		return err
	})
}

// flushText 把攒下的文本进度写成一条事件（已脱敏、限长）。
func (m *managedRun) flushText(s *Scheduler) {
	text := strings.TrimSpace(m.text.String())
	m.text.Reset()
	if text == "" {
		return
	}
	_ = s.recordEventTx(m, model.WorkerEventProgress, text, fmt.Sprintf(`{"kind":%q,"cursor":%d}`, workerproto.ProgressText, m.cursor))
}

// describeInteraction 把一条待办写成「一句话摘要 + 业务引用」。摘要里只有工具名、问题或安全码，
// 不带工具参数：参数可能含文件正文，不能进事件。
func (m *managedRun) describeInteraction(b *workerproto.InteractionBody) (string, string) {
	refs := fmt.Sprintf(`{"runId":%q,"requestId":%q,"sdkInteractionId":%q,"kind":%q,"turnId":%q}`,
		m.runID, b.RequestID, b.SDKInteractionID, b.Kind, b.TurnID)
	switch b.Kind {
	case workerproto.InteractionApproval:
		return "等待批准：" + b.Tool, refs
	case workerproto.InteractionQuestion:
		return "等待回答：" + b.Question, refs
	default:
		return "安全机制需要确认：" + b.Code, refs
	}
}

// clipBytes 把字符串截到至多 max 字节（不切坏 UTF-8 字符）。
func clipBytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !isRuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }
