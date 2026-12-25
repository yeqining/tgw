package scheduler

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"tgw/internal/model"
	"tgw/internal/workerproto"
	"tgw/internal/workertools"
)

// deliverDecision 只向原会话重发的同一条中断投递已保存的人工决定。
// 返回 false 时仍走正常核权流程，不能把上次的一次性许可套在新参数上。
func (m *managedRun) deliverDecision(s *Scheduler, rt *runningTask, seq int, b *workerproto.InteractionBody) (bool, error) {
	ctx := s.ctx()
	ix, err := s.store.GetWorkerInteractionBySDKTx(ctx, nil, m.taskID, m.round, b.SDKInteractionID)
	if err != nil || ix == nil || ix.ExpireReason != "" || ix.Delivered || ix.Consumed {
		return false, err
	}
	same := ix.SessionID == m.sessionID && b.SessionID == m.sessionID && ix.TurnID == b.TurnID && ix.Kind == b.Kind && ix.Tool == b.Tool
	answer := ""
	switch ix.Decision {
	case model.InteractApproveOnce, model.InteractDeny:
		if isAppTool(b.Tool) {
			v, err := m.evaluateTool(s, rt, b.Tool, b.Args)
			if err != nil {
				return false, err
			}
			same = same && v.ArgsDigest == ix.ArgsDigest && ix.Target == v.Target
			if ix.Decision == model.InteractApproveOnce {
				same = same && ix.PolicyVersion == m.policyVersion && ix.RootIdentity == m.rootIdentity && v.Decision != workertools.Hard && ix.AuthorizationID != ""
			}
		} else if workertools.IsContextTool(b.Tool) {
			// T511：资料工具按当前冻结的资料授权重新核对（只认授权内允许与硬拒绝）。
			raw, err := json.Marshal(b.Args)
			if err != nil {
				return false, err
			}
			c, fail := workertools.ParseArgs(b.Tool, raw)
			ok := fail == nil && c != nil && m.contextAuth != nil && m.contextAuth.allows(c)
			if ok {
				same = same && c.Digest == ix.ArgsDigest && c.Target == ix.Target
			} else {
				same = same && ix.Decision == model.InteractDeny
			}
			if ix.Decision == model.InteractApproveOnce {
				same = same && ok && ix.PolicyVersion == m.policyVersion && ix.RootIdentity == m.rootIdentity && ix.AuthorizationID != ""
			}
		} else {
			same = same && ix.Decision == model.InteractDeny
		}
	case model.InteractAnswer:
		options, err := json.Marshal(b.Options)
		if err != nil {
			return false, err
		}
		same = same && model.MaskKeyInText(b.Question) == ix.Question && string(options) == ix.Options
		if same {
			answer, err = s.store.OpenWorkerAnswer(m.taskID, ix.AnswerEnc)
			if err != nil {
				return false, err
			}
		}
	default:
		return false, nil
	}
	if !same {
		ix.ExpireReason, ix.AuthorizationID, ix.AnswerEnc = model.ExpireArgsChanged, "", ""
		if err := s.store.SaveWorkerInteractionTx(ctx, nil, ix); err != nil {
			return false, err
		}
		return false, s.recordEventTx(m, model.WorkerEventDecision, "原中断已变化，重新核权", decisionRefs(ix, model.ExpireArgsChanged))
	}
	if m.stopReason() != "" {
		return true, nil
	}
	if err := m.send(workerproto.TypeDecision, &workerproto.DecisionBody{
		ReplyTo: seq, RequestID: b.RequestID, SDKInteractionID: b.SDKInteractionID, Action: ix.Decision, AuthorizationID: ix.AuthorizationID, Answer: answer,
	}); err != nil {
		return false, err
	}
	// 同一帧循环在提交投递记录后才处理下一条工具回调。
	ix.Delivered, ix.RunID, ix.AnswerEnc = true, m.runID, ""
	if err := s.store.SaveWorkerInteractionTx(ctx, nil, ix); err != nil {
		return false, err
	}
	return true, s.recordEventTx(m, model.WorkerEventDecision, "已投递人工决定："+ix.Decision, decisionRefs(ix, ix.Decision))
}

// expireUndeliveredTx 回收已经没有原中断可接收的决定，不把答复正文写入事件。
func (s *Scheduler) expireUndeliveredTx(ctx context.Context, tx *sql.Tx, id int64, round int, reason string) error {
	ixs, err := s.store.ListWorkerInteractionsTx(ctx, tx, id, round)
	if err != nil {
		return err
	}
	for _, ix := range ixs {
		if ix.Consumed || ix.ExpireReason != "" || (reason == model.ExpireGone && (ix.Delivered || ix.Decision == model.InteractSuspend)) {
			continue
		}
		if reason == model.ExpireReplan && ix.Delivered && ix.Decision != model.InteractApproveOnce && ix.Decision != model.InteractSuspend {
			continue
		}
		ix.ExpireReason, ix.AuthorizationID, ix.AnswerEnc, ix.Answer = reason, "", "", ""
		if err := s.store.SaveWorkerInteractionTx(ctx, tx, ix); err != nil {
			return err
		}
		if err := s.decisionEventTx(ctx, tx, id, round, fmt.Sprintf("待办已作废：%s（%s）", ix.InteractionID, reason), decisionRefs(ix, reason)); err != nil {
			return err
		}
	}
	return nil
}
