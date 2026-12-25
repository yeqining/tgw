package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"tgw/internal/model"
	"tgw/internal/store"
)

// handle 在循环 goroutine 里处理一个事件。每个分支自己把结果送回 reply（有则必送，且只送一次）。
func (s *Scheduler) handle(ev event) {
	switch ev.kind {
	case evAcceptance:
		task, err := s.decide(ev.taskID, ev.arg.(decision))
		ev.reply <- reply{task: task, err: err}
	case evEvidence:
		s.finishChecks(ev.arg.(checkReport))
	case evSubmit:
		task, err := s.submit(ev.arg.(SubmitInput))
		ev.reply <- reply{task: task, err: err}
	case evCancel, evPause, evResume, evRetry:
		task, err := s.userAction(ev.kind, ev.taskID)
		ev.reply <- reply{task: task, err: err}
	case evSetPriority:
		task, err := s.setPriority(ev.taskID, ev.arg.(model.TaskPriority))
		ev.reply <- reply{task: task, err: err}
	case evPauseAgent:
		ev.reply <- reply{err: s.pauseAgent(ev.arg.(int64))}
	case evSession:
		s.recordSession(ev.taskID, ev.arg.(string))
	case evExited:
		s.finish(ev.taskID)
	case evManagedDone:
		s.finish(ev.taskID)
	case evExecutionDecision:
		in := ev.arg.(executionDecision)
		snap, err := s.decideExecution(ev.taskID, in)
		ev.reply <- reply{snapshot: snap, err: err}
	case evExecutionRestrict:
		snap, err := s.restrictExecution(ev.taskID, ev.arg.(model.ExecutionRestrict))
		ev.reply <- reply{snapshot: snap, err: err}
	case evExecutionClear:
		snap, err := s.clearExecutionSession(ev.taskID, ev.arg.(model.ExecutionSessionClear))
		ev.reply <- reply{snapshot: snap, err: err}
	case evShutdown:
		// 正常关闭：终止全部执行，running 清空后循环退出（见 beginShutdown / maybeFinishShutdown）
		s.beginShutdown()
	case evTick:
		// 不做事：回执由循环在随后那一轮调度跑完后发（见 loop.noteTick / replyTicks）
	}
}

// submit 受理一个任务：写库（状态 queued、记受理事件），记下规格文档基准修改时间，然后通知看板。
func (s *Scheduler) submit(in SubmitInput) (*model.Task, error) {
	ctx := context.Background()
	if in.Execution != nil {
		// 受管任务：策略只能落在受管 agent 上（PrepareSubmit 已查过一次；这里再核对，接口之外的调用方也挡住）。
		if in.AgentID == nil {
			return nil, submitErr("execution_not_supported", "没有指定 agent，不能指定执行策略")
		}
		prof, err := s.store.GetAgent(ctx, *in.AgentID)
		if err != nil {
			return nil, mapTaskErr(err)
		}
		if prof.Kind != model.KindOpenWorker {
			return nil, submitErr("execution_not_supported", "agent「%s」不是受管执行引擎（OpenWorker），不能指定执行策略", prof.Name)
		}
		// 带调试检查的策略必须带着冻结的调试清单（经 PrepareSubmit 校验后才有）。
		if len(in.Execution.DebugCheckIDs) > 0 && strings.TrimSpace(in.DebugChecks) == "" {
			return nil, submitErr("execution_invalid", "策略带了 debugCheckIds，但调试清单没有冻结：请先经提交校验")
		}
		// 带预授权目录或资料授权的策略必须回送预览时的摘要（契约 10.7；t511 第 2.5 节）：
		// 摘要不符说明策略、附件版本、服务范围或归属在预览之后被改过。
		_, digest := in.Execution.CanonicalJSON()
		needDigest := len(in.Execution.CreateRoots) > 0 || len(in.Execution.ModifyRoots) > 0 || in.ContextDigest != ""
		if needDigest {
			expected := model.ContextSubmitDigest(digest, in.ContextDigest)
			if strings.TrimSpace(in.PolicyDigest) == "" {
				reason := "策略带了预授权目录（createRoots / modifyRoots），请先预览并回送 policyDigest"
				if in.ContextDigest != "" && len(in.Execution.CreateRoots) == 0 && len(in.Execution.ModifyRoots) == 0 {
					reason = "任务开启了资料能力（附件或知识库），请先预览并回送 policyDigest"
				}
				return nil, submitErr("policy_digest_required", "%s", reason)
			}
			if in.PolicyDigest != expected {
				se := submitErr("policy_digest_mismatch", "策略摘要与提交内容不符：预览之后策略、附件或服务范围被改过，请重新预览")
				se.Status = 409
				se.with("policyDigest", expected)
				return nil, se
			}
		}
	}
	task, err := s.store.CreateTask(ctx, &in)
	if err != nil {
		if errors.Is(err, store.ErrContextConflict) {
			se := submitErr("policy_digest_mismatch", "附件归属或版本已变化，请重新预览")
			se.Status = 409
			return nil, se
		}
		return nil, err
	}
	s.recordSpecBaseline(task)
	s.notify(task.ID)
	return task, nil
}

// userAction 处理使用者的一次操作。正在执行的任务收到暂停/取消时，只设终止原因并终止进程，
// 状态迁移留给进程退出报告（finish）：迁移与执行记录的结束原因在同一个时点写入。
func (s *Scheduler) userAction(kind eventKind, id int64) (*model.Task, error) {
	ctx := context.Background()
	cur, err := s.store.GetTask(ctx, id)
	if err != nil {
		return nil, mapTaskErr(err)
	}
	rt := s.running[id]

	switch kind {
	case evCancel:
		if cur.State.Terminal() {
			return nil, stateErr(cur, "取消")
		}
		if rt != nil {
			s.requestStop(rt, stopCancel)
			return s.store.GetTask(ctx, id)
		}
		// 取消与作废未消费的许可、解除等待连接、清掉待处理标志在同一事务（T510 数据模型 3.1）。
		var task *model.Task
		err := s.store.InTx(ctx, func(tx *sql.Tx) error {
			t, err := s.store.TransitionTx(ctx, tx, id, model.TaskCancelled, "使用者取消", model.SourceUser)
			if err != nil {
				return err
			}
			task = t
			return s.voidDecisionsOnCancelTx(ctx, tx, id)
		})
		if err != nil {
			return nil, mapTaskErr(err)
		}
		s.notify(id)
		return task, nil

	case evPause:
		// 合同 1.5 节：排队中、等待额度、让路中的任务也可以暂停（没有进程可终止）。
		// 让路中的任务被暂停是使用者压过了让路规则；之后点「继续」时让路规则仍生效的话，
		// 它在随后的一轮调度里再次转为 yielding 并记原因（FR-143）。
		switch cur.State {
		case model.TaskQueued, model.TaskWaitingQuota, model.TaskYielding:
			return s.transition(id, model.TaskPaused, "使用者暂停")
		case model.TaskRunning:
			s.requestStop(rt, stopPause)
			return s.store.GetTask(ctx, id)
		}
		return nil, stateErr(cur, "暂停")

	case evResume:
		switch cur.State {
		case model.TaskPaused:
			// 受管任务有未解除的等待连接时不能跳过待办（FR-510；006 契约第 3 节）。
			// 放回排队的话调度器每轮都会因为等待连接而不启动它，任务会无声地停在排队中。
			if rt, err := s.managedWaitReason(cur); err == nil && rt != "" {
				return nil, &PendingDecisionError{TaskID: id, WaitReason: rt}
			}
			// queued_at 保持不变（不算新的尝试）
			return s.transition(id, model.TaskQueued, "使用者继续")
		case model.TaskYielding:
			// 先放回排队；调度前重新判断让路，仍被阻塞则再次转 yielding 并记原因（FR-143）
			return s.transition(id, model.TaskQueued, "使用者继续")
		}
		return nil, stateErr(cur, "继续")

	case evRetry:
		// 重试接口对两种状态有意义（contracts/dashboard-api.md 第 1.5 节）：
		//   - failed → 手动重试：回到排队，自动重试计数清零，手动重试次数加 1（存储层 applyTransition）；
		//   - waiting_quota → 立即重试：不等重试时刻，立刻回到排队（FR-125），next_retry_at 清空。
		// 其余状态（含 done、cancelled）被拒绝。
		switch cur.State {
		case model.TaskFailed:
			return s.transition(id, model.TaskQueued, "使用者重试")
		case model.TaskWaitingQuota:
			return s.transition(id, model.TaskQueued, "使用者立即重试")
		}
		return nil, stateErr(cur, "重试")
	}
	return nil, ErrInvalidState
}

// setPriority 改优先级。让路重算由随后的一轮调度执行（pass 里的 applyYield）。
func (s *Scheduler) setPriority(id int64, p model.TaskPriority) (*model.Task, error) {
	task, err := s.store.SetPriorityTx(context.Background(), nil, id, p)
	if err != nil {
		return nil, mapTaskErr(err)
	}
	s.notify(task.ID)
	return task, nil
}

// pauseAgent 终止该 agent 正在执行的全部任务并把它们置为已暂停（FR-104）。
// 任务的迁移同样留给进程退出报告，所以这里只设终止原因。
func (s *Scheduler) pauseAgent(agentID int64) error {
	for _, rt := range s.running {
		if rt.task.AgentID == nil || *rt.task.AgentID != agentID {
			continue
		}
		s.requestStop(rt, stopPause)
	}
	return nil
}

// transition 执行一次状态迁移并通知看板。存储层的 ErrInvalidTransition 映射为 ErrInvalidState。
func (s *Scheduler) transition(id int64, to model.TaskState, reason string) (*model.Task, error) {
	task, err := s.store.TransitionTx(context.Background(), nil, id, to, reason, model.SourceUser)
	if err != nil {
		return nil, mapTaskErr(err)
	}
	s.notify(task.ID)
	return task, nil
}

// notify 推送一次任务状态变化。
func (s *Scheduler) notify(taskID int64) {
	if s.opts.Notify != nil {
		s.opts.Notify(taskID)
	}
}

// mapTaskErr 把存储层的错误映射成调度器对外的错误。
func mapTaskErr(err error) error {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, store.ErrInvalidTransition):
		return fmtStateErr(err)
	}
	return err
}

// PendingDecisionError 报告受管任务（OpenWorker）有未处理的待办（等待批准、回答或核对）：
// 普通的「继续」不能跳过待办，要先处理待办（006 契约第 3 节：普通 resume 返回 409；FR-510）。
// 决定接口在 T507 接通，在那之前这些任务停在已暂停。
type PendingDecisionError struct {
	TaskID     int64
	WaitReason string
}

func (e *PendingDecisionError) Error() string {
	return "任务有未处理的待办（等待" + waitReasonText(e.WaitReason) + "），普通的「继续」不能跳过它：先处理待办（任务 #" +
		strconv.FormatInt(e.TaskID, 10) + "）"
}

func (e *PendingDecisionError) Unwrap() error { return ErrInvalidState }

// StateError 是「当前状态不允许这个操作」的结构化形式：接口层据 Action 与 State 区分错误码
// （contracts/dashboard-api.md 第 1.5 节：对终态任务取消是 already_finished，对已完成或已取消的任务
// 重试是 not_retryable，其余是 invalid_state），不必再查一次库。它同时满足 errors.Is(err, ErrInvalidState)。
type StateError struct {
	// Action 是被拒绝的操作（取消、暂停、继续、重试）。
	Action string
	// State 是任务当时的状态。
	State model.TaskState
}

func (e *StateError) Error() string {
	return "当前状态（" + string(e.State) + "）不允许这个操作：" + e.Action
}

// Unwrap 让 errors.Is(err, ErrInvalidState) 成立。
func (e *StateError) Unwrap() error { return ErrInvalidState }

// stateErr 构造「当前状态不允许这个操作」的错误，带上状态与操作。
func stateErr(cur *model.Task, action string) error {
	return &StateError{Action: action, State: cur.State}
}

// fmtStateErr 包装存储层报来的「不允许的迁移」：ErrInvalidTransition 没有 Action 与 State，
// 接口层按 invalid_state 处理。errors.Join 让 errors.Is(err, ErrInvalidState) 成立。
func fmtStateErr(err error) error { return errors.Join(ErrInvalidState, err) }

// StateErrorOf 取出 err 里的结构化状态错误；没有则返回 nil。
func StateErrorOf(err error) *StateError {
	var se *StateError
	if errors.As(err, &se) {
		return se
	}
	return nil
}
