package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"tgw/internal/model"
)

// ErrInvalidTransition 报告一次不被允许的状态迁移（data-model.md 3.1 节的迁移表之外，或来源不对）。
var ErrInvalidTransition = errors.New("不允许的状态迁移")

// ErrRunFinished 表示这次执行已经结束过，再次结束被忽略（以第一次为准）。
var ErrRunFinished = errors.New("这次执行已经结束")

// DefaultRetryIntervalMS 是没有读到调度设置时使用的重试间隔。
const DefaultRetryIntervalMS = 1_800_000

// TaskInput 是受理一个任务时的输入。FullPrompt 由接口层用 model.BuildFullPrompt 生成并固定。
type TaskInput struct {
	Acceptance        *model.AcceptancePlan
	RequireAcceptance bool
	AcceptanceSource  string
	Checks            []model.CheckPreset
	Cwd               string
	Priority          model.TaskPriority
	AgentID           *int64
	UserPrompt        string
	FullPrompt        string
	SpecPath          *string
	NoSpec            bool
	// v0.3：任务所属的项目与规范会话（data-model 2.6 节）。都不填时是 v0.2 的普通任务。
	ProjectID     *int64
	SpecSessionID *int64
	TaskKind      model.TaskKind
	// SpecDir 仅由规范接口确定，不能从提示词或普通任务传入。
	SpecDir            string
	SpecPreviousTaskID *int64
	// SessionID 可选的初始会话标识（规范修订 spec_revise 续接原会话时使用，FR-212）。
	SessionID *string
	// Execution 是受管任务（OpenWorker）的执行策略（契约第 5、10.7 节）。由调度器规范化后传入；
	// CreateTask 在受理事务里把它与摘要冻结到 worker_bindings 的第 1 轮行（批量失败不留部分授权）。
	Execution *model.ExecutionPolicy
	// PolicyDigest 是提交方回送预览时拿到的策略摘要（有预授权目录时必须与重算结果一致）。
	PolicyDigest string
	// CheckLocks 是受管任务的正式验收在提交时锁定的检查事实（契约 11.5）；由调度器在提交校验里算出传入，
	// 与冻结的检查定义一起落进 task_acceptance。
	CheckLocks []model.CheckLock
	// DebugChecks 是受理时冻结的调试清单（规范 JSON 文本，契约 11.2）；由调度器校验后传入，
	// CreateTask 在受理事务里写进第 1 轮绑定。
	DebugChecks string
	// T511 资料授权：AttachmentIDs 是显式选择的附件编号；ContextPolicy/ContextDigest 是解析后冻结的
	// 资料授权（规范 JSON 与摘要，空串表示没有资料授权）；ContextBindings 是落盘所需的冻结附件事实。
	// 新字段带 omitempty：没有资料授权时草稿批次摘要与 T510 完全相同。
	AttachmentIDs   []int64                          `json:",omitempty"`
	ContextPolicy   string                           `json:"contextPolicy,omitempty"`
	ContextDigest   string                           `json:"contextDigest,omitempty"`
	ContextEnabled  bool                             `json:"contextEnabled,omitempty"`
	ContextPreview  json.RawMessage                  `json:"-"`
	ContextBindings []model.ContextAttachmentBinding `json:"-"`
	// FromDraft/DraftID 只在受管草稿受理与预览时由接口层填写（JSON 不参与草稿批次摘要）：
	// 草稿可再选本草稿的附件，且从未显式选择的旧草稿要拒绝（T511 第 2.1、2.2 节）。
	FromDraft bool  `json:"-"`
	DraftID   int64 `json:"-"`
}

// CreateTask 受理一个任务（迁移表第一行）：状态 queued，queued_at、state_since、created_at 都取现在，
// 标题取提示词的第一行。full_prompt 已经在接口层生成，这里只固定下来。
func (s *Store) CreateTask(ctx context.Context, in *TaskInput) (*model.Task, error) {
	cwd, err := model.NormalizeCwd(in.Cwd)
	if err != nil {
		return nil, err
	}
	priority := in.Priority
	if priority == "" {
		priority = model.DefaultTaskPriority
	}
	if !priority.Valid() {
		return nil, model.Invalid("优先级只能是 high、medium 或 low")
	}
	if strings.TrimSpace(in.UserPrompt) == "" {
		return nil, model.Invalid("任务描述不能为空")
	}
	if strings.TrimSpace(in.FullPrompt) == "" {
		return nil, model.Invalid("完整提示词不能为空")
	}
	if _, err := os.Stat(cwd); err != nil {
		return nil, model.Invalid("工作目录不存在或不可访问")
	}
	kind := in.TaskKind
	if kind == "" {
		kind = model.TaskKindNormal
	}
	if !kind.Valid() {
		return nil, model.Invalid("任务种类「%s」无效：只支持 normal、spec_gen、spec_revise", kind)
	}
	now := s.Now()
	// 使用者可能在任务描述或模板里粘贴了 Key：落库前掩码（FR-137）。三处文本字段都过一遍——
	// 标题取自任务描述的第一行，full_prompt 由它拼成；在这里掩，库里的任何一列都不会留下明文，
	// 不依赖调用方是否已经掩过（掩过的文本再掩一次不变）。标题要先掩后截：先截会把 Key 截断，
	// 截断的后半截不再被认出是 Key，前缀与一部分明文就留在了标题里。
	var sessionID *string
	if in.SessionID != nil && strings.TrimSpace(*in.SessionID) != "" {
		v := strings.TrimSpace(*in.SessionID)
		sessionID = &v
	}
	task := &model.Task{
		Title:         firstLine(model.MaskKeyInText(in.UserPrompt)),
		Cwd:           cwd,
		Priority:      priority,
		AgentID:       in.AgentID,
		UserPrompt:    model.MaskKeyInText(in.UserPrompt),
		FullPrompt:    model.MaskKeyInText(in.FullPrompt),
		SpecPath:      in.SpecPath,
		NoSpec:        in.NoSpec,
		State:         model.TaskQueued,
		SessionID:     sessionID,
		QueuedAt:      now,
		StateSince:    now,
		ProjectID:     in.ProjectID,
		SpecSessionID: in.SpecSessionID,
		TaskKind:      kind,
		CreatedAt:     now,
	}
	err = s.InTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO tasks (title, cwd, priority, agent_id, user_prompt, full_prompt,
		spec_path, spec_no_spec, state, session_id, queued_at, state_since, created_at, project_id, spec_session_id, task_kind)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			task.Title, task.Cwd, task.Priority, nullInt64(task.AgentID), task.UserPrompt, task.FullPrompt,
			nullStr(task.SpecPath), task.NoSpec, task.State, nullStr(task.SessionID), task.QueuedAt, task.StateSince, task.CreatedAt,
			nullInt64(task.ProjectID), nullInt64(task.SpecSessionID), task.TaskKind)
		if err != nil {
			return mapErr(err)
		}
		task.ID, _ = res.LastInsertId()
		// 迁移表第一行「（新提交）→ queued」也记一条事件：from_state 留空，状态历史有起点
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_events (task_id, at, from_state, to_state, reason, source)
		VALUES (?, ?, '', ?, ?, ?)`, task.ID, now, model.TaskQueued, "受理", model.SourceUser); err != nil {
			return err
		}
		// 受管任务的策略与摘要冻结在受理事务里（契约 10.7）：与任务、事件、验收同一个事务。
		if in.Execution != nil {
			text, digest := in.Execution.CanonicalJSON()
			if err := s.FreezeWorkerPolicyTx(ctx, tx, task.ID, text, digest, cwd); err != nil {
				return err
			}
			if in.ContextPolicy != "" {
				if task.ProjectID == nil {
					// 资料授权只属于项目任务（调度器的提交校验已挡住；这里是受理事务的兜底）。
					return fmt.Errorf("%w：没有项目的任务不能带资料授权", ErrContextConflict)
				}
				if err := s.SetWorkerContextPolicyTx(ctx, tx, task.ID, 1, in.ContextPolicy, in.ContextDigest, false); err != nil {
					return err
				}
				for _, b := range in.ContextBindings {
					if err := s.InsertWorkerContextAttachmentTx(ctx, tx, task.ID, 1, b, 0); err != nil {
						return err
					}
					if err := s.ClaimAttachmentForTaskTx(ctx, tx, b.ID, task.ID, *task.ProjectID, nil); err != nil {
						return err
					}
				}
			}
			if kind == model.TaskKindSpecGen || kind == model.TaskKindSpecRevise {
				if err := s.bindManagedSpecTx(ctx, tx, task, in); err != nil {
					return err
				}
			}
			if in.DebugChecks != "" {
				if err := s.SetWorkerDebugChecksTx(ctx, tx, task.ID, in.DebugChecks); err != nil {
					return err
				}
			}
		}
		return insertAcceptance(ctx, tx, task.ID, now, in)
	})
	if err != nil {
		return nil, err
	}
	return task, nil
}

// firstLine 取提示词的第一行作为标题，最长 80 个字符。
func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	line = strings.TrimSpace(line)
	r := []rune(line)
	if len(r) > 80 {
		r = r[:80]
	}
	return string(r)
}

const taskColumns = `id, title, cwd, priority, agent_id, user_prompt, full_prompt, spec_path, spec_no_spec,
	spec_modified_at, state, session_id, queued_at, state_since, next_retry_at, wait_quota_ms, yield_ms,
	yielding_to, yield_since, yield_pause_done, quota_blocked, resume_state, yield_ms_since_queue,
	auto_retry_count, manual_retry_count, failure_reason, input_tokens, output_tokens, created_at,
	project_id, spec_session_id, task_kind`

func scanTask(sc rowScanner, t *model.Task) error {
	var agentID, specModified, nextRetry, yieldingTo, yieldSince, projectID, specSessionID sql.NullInt64
	var specPath, sessionID, resume, failure sql.NullString
	var noSpec, pauseDone, blocked int64
	if err := sc.Scan(&t.ID, &t.Title, &t.Cwd, &t.Priority, &agentID, &t.UserPrompt, &t.FullPrompt, &specPath, &noSpec,
		&specModified, &t.State, &sessionID, &t.QueuedAt, &t.StateSince, &nextRetry, &t.WaitQuotaMS, &t.YieldMS,
		&yieldingTo, &yieldSince, &pauseDone, &blocked, &resume, &t.YieldMSinceQueue,
		&t.AutoRetryCount, &t.ManualRetryCount, &failure, &t.InputTokens, &t.OutputTokens, &t.CreatedAt,
		&projectID, &specSessionID, &t.TaskKind); err != nil {
		return mapErr(err)
	}
	t.ProjectID = ptrI64(projectID)
	t.SpecSessionID = ptrI64(specSessionID)
	t.AgentID = ptrI64(agentID)
	t.SpecModifiedAt = ptrI64(specModified)
	t.NextRetryAt = ptrI64(nextRetry)
	t.YieldingTo = ptrI64(yieldingTo)
	t.YieldSince = ptrI64(yieldSince)
	t.NoSpec = noSpec != 0
	t.YieldPauseDone = pauseDone != 0
	t.QuotaBlocked = blocked != 0
	t.ResumeState = model.TaskState(resume.String)
	if specPath.Valid {
		v := specPath.String
		t.SpecPath = &v
	}
	if sessionID.Valid {
		v := sessionID.String
		t.SessionID = &v
	}
	if failure.Valid {
		v := failure.String
		t.FailureReason = &v
	}
	return nil
}

// GetTask 返回一个任务。
func (s *Store) GetTask(ctx context.Context, id int64) (*model.Task, error) {
	t := &model.Task{}
	if err := scanTask(s.db.QueryRowContext(ctx, "SELECT "+taskColumns+" FROM tasks WHERE id = ?", id), t); err != nil {
		return nil, err
	}
	return t, nil
}

// GetTaskTx 在调用方的事务里读任务（T510 快照的一致读事务用）。
func (s *Store) GetTaskTx(ctx context.Context, tx *sql.Tx, id int64) (*model.Task, error) {
	t := &model.Task{}
	if err := scanTask(s.queryer(tx).QueryRowContext(ctx, "SELECT "+taskColumns+" FROM tasks WHERE id = ?", id), t); err != nil {
		return nil, err
	}
	return t, nil
}

// nullStr 把可空字符串转成 SQL 参数。
func nullStr(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

func intPtr(v int) *int       { return &v }
func int64Ptr(v int64) *int64 { return &v }
func strPtr(v string) *string { return &v }

// ptrStrNull 把可空的文本列转成指针。
func ptrStrNull(n sql.NullString) *string {
	if !n.Valid {
		return nil
	}
	v := n.String
	return &v
}

// allowedTransitions 是 data-model.md 3.1 节的迁移表：from → 允许到达的 to。
// 「done / cancelled 点重试」被拒绝，所以这两行不出现在表里。
// paused 的入边有四个：running（终止进程）与 queued、waiting_quota、yielding（使用者按住不让它被调度）——
// 合同 1.5 节一直允许四种，迁移表在 2026-12-13 补齐了后三行。
var allowedTransitions = map[model.TaskState][]model.TaskState{
	model.TaskQueued:       {model.TaskRunning, model.TaskYielding, model.TaskPaused, model.TaskCancelled},
	model.TaskRunning:      {model.TaskDone, model.TaskFailed, model.TaskWaitingQuota, model.TaskQueued, model.TaskPaused, model.TaskCancelled, model.TaskYielding},
	model.TaskWaitingQuota: {model.TaskQueued, model.TaskYielding, model.TaskPaused, model.TaskFailed, model.TaskCancelled},
	model.TaskYielding:     {model.TaskQueued, model.TaskWaitingQuota, model.TaskPaused, model.TaskCancelled},
	model.TaskPaused:       {model.TaskQueued, model.TaskCancelled},
	model.TaskFailed:       {model.TaskQueued},
}

// transitionAllowed 报告 from → to 是否在迁移表里，且附带条件满足：
//   - failed → queued 只能由使用者触发（手动重试）；
//   - running → queued（自动重试）要求 auto_retry_count = 0；running → failed（其他失败）要求 auto_retry_count = 1。
//
// running → queued 还有第二种来源：进程重启后的启动恢复（data-model 第 5 节）。它不是重试，不受
// auto_retry_count 约束（FR-126：重启不消耗自动重试机会），也不改计数——调用方用 SourceRestart 标明。
// 其余行自动与使用者都可触发。
func transitionAllowed(cur *model.Task, to model.TaskState, source string) bool {
	from := cur.State
	if from.Terminal() && from != model.TaskFailed {
		return false
	}
	if from == model.TaskFailed && source != model.SourceUser {
		return false
	}
	if from == model.TaskRunning && to == model.TaskQueued && source == model.SourceRestart {
		return true
	}
	if from == model.TaskRunning && (to == model.TaskQueued || to == model.TaskFailed) {
		return cur.AutoRetryCount == map[model.TaskState]int{model.TaskQueued: 0, model.TaskFailed: 1}[to]
	}
	for _, t := range allowedTransitions[from] {
		if t == to {
			return true
		}
	}
	return false
}

// TransitionTx 把任务迁到 to：状态、对应字段、task_events 的插入在同一个事务里完成（data-model.md 第 5 节）。
// 每一行迁移的附带效果见 3.1 节的表，实现在 applyTransition 里。reason 写进事件；source 是 auto 或 user。
// 进入 waiting_quota 时的 next_retry_at 用调度设置里的 retryIntervalMs 计算。
// tx 为 nil 时自己开事务；否则沿用调用方的事务（不提交）。返回更新后的任务。
func (s *Store) TransitionTx(ctx context.Context, tx *sql.Tx, id int64, to model.TaskState, reason, source string) (*model.Task, error) {
	tx, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return nil, err
	}
	task, err := transitionTx(ctx, tx, id, to, reason, source, s.Now(), s.retryIntervalMS(ctx))
	return task, finish(err)
}

func transitionTx(ctx context.Context, tx *sql.Tx, id int64, to model.TaskState, reason, source string, now, retryMS int64) (*model.Task, error) {
	if !to.Valid() {
		return nil, model.Invalid("未知的任务状态：%s", to)
	}
	if source == "" {
		source = model.SourceAuto
	}
	cur := &model.Task{}
	if err := scanTask(tx.QueryRowContext(ctx, "SELECT "+taskColumns+" FROM tasks WHERE id = ?", id), cur); err != nil {
		return nil, err
	}
	if cur.State == to {
		return cur, nil
	}
	if to == model.TaskRunning {
		var blocked bool
		if err := tx.QueryRowContext(ctx, "SELECT "+blockedSQL+" FROM tasks WHERE id=?", id).Scan(&blocked); err != nil {
			return nil, err
		}
		if blocked {
			return nil, ErrInvalidTransition
		}
	}
	if !transitionAllowed(cur, to, source) {
		return nil, fmt.Errorf("%w：%s → %s", ErrInvalidTransition, cur.State, to)
	}
	next := *cur
	applyTransition(cur, &next, to, reason, source, now, retryMS)
	if err := writeTransition(ctx, tx, &next); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO task_events (task_id, at, from_state, to_state, reason, source)
		VALUES (?, ?, ?, ?, ?, ?)`, id, now, cur.State, to, reason, source); err != nil {
		return nil, err
	}
	return &next, nil
}

// retryIntervalMS 读调度设置里的重试间隔；读不到时用默认值。
func (s *Store) retryIntervalMS(ctx context.Context) int64 {
	st, err := s.GetSettings(ctx)
	if err != nil || st.Schedule.RetryIntervalMS <= 0 {
		return DefaultRetryIntervalMS
	}
	return st.Schedule.RetryIntervalMS
}

// applyTransition 按 3.1 节的表修改字段。cur 是迁移前的任务，next 是迁移后的（已复制），now 是迁移时刻。
// retryMS 是调度设置里的 retryIntervalMs，只在进入 waiting_quota 时用到。
// source 用来区分 running → queued 的两种来源：自动重试改 auto_retry_count，进程重启（SourceRestart）不改。
func applyTransition(cur, next *model.Task, to model.TaskState, reason, source string, now, retryMS int64) {
	from := cur.State
	// 离开某个状态：把「现在 − state_since」加到该状态的累计字段上
	switch from {
	case model.TaskWaitingQuota:
		next.WaitQuotaMS += now - cur.StateSince
	case model.TaskYielding:
		d := now - cur.YieldSinceOr(cur.StateSince)
		next.YieldMS += d
		next.YieldMSinceQueue += d
		next.YieldSince = nil
		next.YieldingTo = nil
	}
	next.State = to
	next.StateSince = now
	next.ResumeState = ""

	switch to {
	case model.TaskQueued:
		switch from {
		case model.TaskWaitingQuota:
			// 重试时刻已到 / 使用者点立即重试：next_retry_at 清空
			next.NextRetryAt = nil
		case model.TaskRunning:
			// 其他失败的自动重试：auto_retry_count 0 → 1（第二次失败直接转 failed，不走这里）。
			// 进程重启后的回排队（SourceRestart）不是重试：计数保持不变，next_retry_at 本来就为空
			if source != model.SourceRestart {
				next.AutoRetryCount = 1
			}
		case model.TaskFailed:
			// 使用者点重试：auto_retry_count = 0；manual_retry_count 加 1；queued_at = 现在
			next.AutoRetryCount = 0
			next.ManualRetryCount++
			next.QueuedAt = now
			next.YieldMSinceQueue = 0
			next.FailureReason = nil
		case model.TaskPaused:
			// queued_at 保持不变（不算新的尝试）
		case model.TaskYielding:
			// 让路解除（原本是 queued，next_retry_at 本来就为空）或使用者点继续（原本是 waiting_quota）：一律清空，
			// 立即参与调度
			next.NextRetryAt = nil
		}

	case model.TaskRunning:
		// 被调度器启动：保留 quota_blocked（3.1 节；FR-142 要求阻塞任务在重试运行期间继续阻塞低优先级任务）。
		// 标记只在执行终态清零（见下方 failed / done / cancelled）。旧实现在此清零，使阻塞任务一启动
		// 就让低优先级任务被解除让路，是 T504a 修正的偏差。

	case model.TaskWaitingQuota:
		next.QuotaBlocked = true
		if from == model.TaskYielding {
			// 让路解除回 waiting_quota：next_retry_at 不变（已经抄在 next 里）
			next.NextRetryAt = cur.NextRetryAt
		} else {
			next.NextRetryAt = int64Ptr(now + retryMS)
		}

	case model.TaskYielding:
		// resume_state 记下让路前的状态；next_retry_at 与 quota_blocked 保持
		next.ResumeState = from
		next.YieldSince = int64Ptr(now)

	case model.TaskPaused:
		// 从 waiting_quota（或从 waiting_quota 让路的 yielding）被暂停：已暂停的任务没有「下次重试」，
		// 清空 next_retry_at——留着的话看板显示错误的「下次重试时刻」。继续后回排队、立即参与调度，
		// 与「立即重试」同一语义，所以不必记下它。quota_blocked 保持（它记的是「在阻塞集合里」）。
		next.NextRetryAt = nil

	case model.TaskFailed:
		next.FailureReason = &reason
		next.QuotaBlocked = false
		// 升级标记随本次额度阻塞解除而清零（3.3 节）：下次它再进入 waiting_quota 时重新做「暂停低优先级」。
		// 旧实现从不清零，任务失败后被手动重试就永远不会再触发这一步。
		next.YieldPauseDone = false
		next.NextRetryAt = nil

	case model.TaskDone:
		next.QuotaBlocked = false
		next.YieldPauseDone = false
		next.NextRetryAt = nil

	case model.TaskCancelled:
		next.QuotaBlocked = false
		next.YieldPauseDone = false
		next.NextRetryAt = nil
		next.FailureReason = nil
	}
}

// SetSessionTx 记录 agent 的会话标识，供续接。tx 为 nil 时自己开事务。
func (s *Store) SetSessionTx(ctx context.Context, tx *sql.Tx, id int64, sessionID *string) error {
	tx, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	return finish(setSessionTx(ctx, tx, id, sessionID, s.Now()))
}

func setSessionTx(ctx context.Context, tx *sql.Tx, id int64, sessionID *string, now int64) error {
	_, err := tx.ExecContext(ctx, "UPDATE tasks SET session_id = ? WHERE id = ?", nullStr(sessionID), id)
	return err
}

// SetSpecModifiedTx 记录执行期间发现规格文档被修改的时刻（US5 场景 9）。
func (s *Store) SetSpecModifiedTx(ctx context.Context, tx *sql.Tx, id int64, at int64) error {
	tx, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	return finish(setSpecModifiedTx(ctx, tx, id, at))
}

func setSpecModifiedTx(ctx context.Context, tx *sql.Tx, id int64, at int64) error {
	_, err := tx.ExecContext(ctx, "UPDATE tasks SET spec_modified_at = ? WHERE id = ?", at, id)
	return err
}

// SetNextRetryTx 只更新 next_retry_at（重试间隔被修改后重算已在等待的任务，FR-122）。tx 为 nil 时自己开事务。
func (s *Store) SetNextRetryTx(ctx context.Context, tx *sql.Tx, id int64, at *int64) error {
	tx, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	return finish(setNextRetryTx(ctx, tx, id, at))
}

func setNextRetryTx(ctx context.Context, tx *sql.Tx, id int64, at *int64) error {
	_, err := tx.ExecContext(ctx, "UPDATE tasks SET next_retry_at = ? WHERE id = ?", nullInt64(at), id)
	return err
}

// SetPriorityTx 修改任务的优先级（US3b 场景 14、16）。让路重算由调度器随后执行。
func (s *Store) SetPriorityTx(ctx context.Context, tx *sql.Tx, id int64, p model.TaskPriority) (*model.Task, error) {
	if !p.Valid() {
		return nil, model.Invalid("优先级只能是 high、medium 或 low")
	}
	tx, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE tasks SET priority = ? WHERE id = ?", p, id); err != nil {
		return nil, finish(err)
	}
	task, err := getTaskTx(ctx, tx, id)
	return task, finish(err)
}

func getTaskTx(ctx context.Context, q queryRower, id int64) (*model.Task, error) {
	t := &model.Task{}
	if err := scanTask(q.QueryRowContext(ctx, "SELECT "+taskColumns+" FROM tasks WHERE id = ?", id), t); err != nil {
		return nil, err
	}
	return t, nil
}

// SetYieldingToTx 只更新 yielding_to（让路重算发现阻塞它的任务变了，只用于展示）。
func (s *Store) SetYieldingToTx(ctx context.Context, tx *sql.Tx, id int64, to *int64) error {
	tx, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	return finish(setYieldingToTx(ctx, tx, id, to))
}

func setYieldingToTx(ctx context.Context, tx *sql.Tx, id int64, to *int64) error {
	_, err := tx.ExecContext(ctx, "UPDATE tasks SET yielding_to = ? WHERE id = ?", nullInt64(to), id)
	return err
}

// SetYieldPauseDoneTx 记阻塞任务已执行过「暂停低优先级」这一步（3.3 节，至多一次）。
func (s *Store) SetYieldPauseDoneTx(ctx context.Context, tx *sql.Tx, id int64, done bool) error {
	tx, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	return finish(setYieldPauseDoneTx(ctx, tx, id, done))
}

func setYieldPauseDoneTx(ctx context.Context, tx *sql.Tx, id int64, done bool) error {
	_, err := tx.ExecContext(ctx, "UPDATE tasks SET yield_pause_done = ? WHERE id = ?", done, id)
	return err
}

// ---- 执行（task_runs）----

// StartRunTx 为任务启动一次执行（迁移表 queued → running 那一行）：把任务迁到 running，并新建一条 task_runs。
// 两者在同一个事务里。run_id 是随机 16 字节的十六进制。有 session_id 则本次执行是续接。
// isAutoRetry 取自任务的 auto_retry_count（由调用方读出）；tx 为 nil 时自己开事务。
func (s *Store) StartRunTx(ctx context.Context, tx *sql.Tx, taskID int64, isAutoRetry, resumed bool) (*model.TaskRun, error) {
	tx, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return nil, err
	}
	run, err := startRunTx(ctx, tx, taskID, isAutoRetry, resumed, s.Now())
	return run, finish(err)
}

func startRunTx(ctx context.Context, tx *sql.Tx, taskID int64, isAutoRetry, resumed bool, now int64) (*model.TaskRun, error) {
	cur := &model.Task{}
	if err := scanTask(tx.QueryRowContext(ctx, "SELECT "+taskColumns+" FROM tasks WHERE id = ?", taskID), cur); err != nil {
		return nil, err
	}
	if cur.State != model.TaskQueued {
		return nil, fmt.Errorf("%w：%s → running", ErrInvalidTransition, cur.State)
	}
	isAuto := isAutoRetry || cur.AutoRetryCount > 0
	res := resumed || cur.SessionID != nil
	var seq int
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq), 0) FROM task_runs WHERE task_id = ?", taskID).Scan(&seq); err != nil {
		return nil, err
	}
	run := &model.TaskRun{
		RunID:       newRunID(),
		TaskID:      taskID,
		Seq:         seq + 1,
		IsAutoRetry: isAuto,
		Resumed:     res,
		StartedAt:   now,
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO task_runs (run_id, task_id, seq, is_auto_retry, resumed, started_at)
		VALUES (?, ?, ?, ?, ?, ?)`, run.RunID, taskID, run.Seq, run.IsAutoRetry, run.Resumed, run.StartedAt); err != nil {
		return nil, err
	}
	if _, err := transitionTx(ctx, tx, taskID, model.TaskRunning, "调度器启动执行", model.SourceAuto, now, 0); err != nil {
		return nil, err
	}
	return run, nil
}

// newRunID 生成执行标识：随机 16 字节的十六进制。
func newRunID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// RunFinish 是结束一次执行时要写的字段。
type RunFinish struct {
	EndReason    model.RunEndReason
	ExitCode     *int
	QuotaKind    model.QuotaKind
	InputTokens  *int64
	OutputTokens *int64
	OutputTail   string
}

// FinishRunTx 结束一次执行：写 finished_at、end_reason、退出码、用量与输出末尾。
// 重复调用以第一次为准（finished_at 已有值时返回 ErrRunFinished）。tx 为 nil 时自己开事务。
func (s *Store) FinishRunTx(ctx context.Context, tx *sql.Tx, runID string, f *RunFinish) error {
	tx, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	return finish(finishRunTx(ctx, tx, runID, f, s.Now()))
}

// FinishRun 结束一次执行。
func (s *Store) FinishRun(ctx context.Context, runID string, f *RunFinish) error {
	return s.FinishRunTx(ctx, nil, runID, f)
}

func finishRunTx(ctx context.Context, tx *sql.Tx, runID string, f *RunFinish, now int64) error {
	if !f.EndReason.Valid() {
		return model.Invalid("未知的执行结束原因：%s", f.EndReason)
	}
	var exit any
	if f.ExitCode != nil {
		exit = *f.ExitCode
	}
	var qk any
	if f.QuotaKind != "" {
		if !f.QuotaKind.Valid() {
			return model.Invalid("未知的额度不足细分：%s", f.QuotaKind)
		}
		qk = f.QuotaKind
	}
	res, err := tx.ExecContext(ctx, `UPDATE task_runs SET finished_at = ?, end_reason = ?, exit_code = ?, quota_kind = ?,
		input_tokens = ?, output_tokens = ?, output_tail = ? WHERE run_id = ? AND finished_at IS NULL`,
		now, f.EndReason, exit, qk, nullInt64(f.InputTokens), nullInt64(f.OutputTokens), f.OutputTail, runID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrRunFinished
	}
	return nil
}

// GetRun 返回一次执行。
func (s *Store) GetRun(ctx context.Context, runID string) (*model.TaskRun, error) {
	r := &model.TaskRun{}
	if err := scanRun(s.db.QueryRowContext(ctx, "SELECT "+runColumns+" FROM task_runs WHERE run_id = ?", runID), r); err != nil {
		return nil, err
	}
	return r, nil
}

const runColumns = `run_id, task_id, seq, is_auto_retry, resumed, started_at, finished_at, end_reason, exit_code,
	quota_kind, input_tokens, output_tokens, output_tail`

func scanRun(sc rowScanner, r *model.TaskRun) error {
	var finished, exit, in, out sql.NullInt64
	var endReason, quotaKind sql.NullString
	var isAuto, resumed int64
	if err := sc.Scan(&r.RunID, &r.TaskID, &r.Seq, &isAuto, &resumed, &r.StartedAt, &finished, &endReason, &exit,
		&quotaKind, &in, &out, &r.OutputTail); err != nil {
		return mapErr(err)
	}
	r.IsAutoRetry = isAuto != 0
	r.Resumed = resumed != 0
	r.FinishedAt = ptrI64(finished)
	r.ExitCode = ptrInt(exit)
	r.QuotaKind = model.QuotaKind(quotaKind.String)
	r.InputTokens = ptrI64(in)
	r.OutputTokens = ptrI64(out)
	r.EndReason = model.RunEndReason(endReason.String)
	return nil
}

func ptrInt(n sql.NullInt64) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int64)
	return &v
}

// ListRuns 返回一个任务的全部执行，按 seq 升序。
func (s *Store) ListRuns(ctx context.Context, taskID int64) ([]*model.TaskRun, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+runColumns+" FROM task_runs WHERE task_id = ? ORDER BY seq", taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.TaskRun
	for rows.Next() {
		r := &model.TaskRun{}
		if err := scanRun(rows, r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// OpenRuns 返回尚未结束的执行（重启后据此找出被打断的执行，data-model.md 第 5 节）。
func (s *Store) OpenRuns(ctx context.Context) ([]*model.TaskRun, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+runColumns+" FROM task_runs WHERE finished_at IS NULL ORDER BY started_at")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.TaskRun
	for rows.Next() {
		r := &model.TaskRun{}
		if err := scanRun(rows, r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CallsForRun 返回某次执行发起的调用（按开始时间升序），带每次尝试。调用记录由网关写入 calls.task_run_id。
// 执行结果的判定（data-model.md 第 4 节）要看最后一条模型调用的 outcome，以及它全部 attempt 的 outcome，
// 所以这里把 attempts 一并加载。
func (s *Store) CallsForRun(ctx context.Context, runID string) ([]*model.Call, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+callColumns+" FROM calls c WHERE c.task_run_id = ? ORDER BY c.started_at, c.rowid", runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Call
	for rows.Next() {
		c := &model.Call{}
		if err := scanCall(rows, c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, s.attachAttempts(ctx, out)
}

// TokenSum 是一次执行（或一个任务）的用量汇总。
type TokenSum struct {
	In  int64
	Out int64
}

// RunTokens 把一次执行的调用记录的用量加总。
func (s *Store) RunTokens(ctx context.Context, runID string) (TokenSum, error) {
	var sum TokenSum
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(input_tokens), 0), COALESCE(SUM(output_tokens), 0)
		FROM calls WHERE task_run_id = ?`, runID).Scan(&sum.In, &sum.Out)
	return sum, err
}

// AddTaskTokensTx 把一次执行的用量累加到任务上（input_tokens、output_tokens 按执行汇总，data-model 2.3 节）。
func (s *Store) AddTaskTokensTx(ctx context.Context, tx *sql.Tx, taskID int64, sum TokenSum) error {
	_, err := tx.ExecContext(ctx, "UPDATE tasks SET input_tokens = input_tokens + ?, output_tokens = output_tokens + ? WHERE id = ?",
		sum.In, sum.Out, taskID)
	return err
}

// ---- 事件（task_events）----

// ListTaskEvents 返回一个任务的状态变化历史，按时间升序。
func (s *Store) ListTaskEvents(ctx context.Context, taskID int64) ([]model.TaskEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, task_id, at, from_state, to_state, reason, source
		FROM task_events WHERE task_id = ? ORDER BY at, id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.TaskEvent
	for rows.Next() {
		var e model.TaskEvent
		if err := rows.Scan(&e.ID, &e.TaskID, &e.At, &e.FromState, &e.ToState, &e.Reason, &e.Source); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// DeleteTaskEventsBefore 删除某时刻之前、所属任务已是终态的事件（保留期清理，data-model 第 8 节）。
func (s *Store) DeleteTaskEventsBefore(ctx context.Context, before int64) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM task_events WHERE at < ?
		AND task_id IN (SELECT id FROM tasks WHERE state IN ('done', 'failed', 'cancelled'))`, before)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// AddTaskEventTx 只追加一条事件，不改任务的状态（记录执行期间发生的事实，例如「会话已丢失，重新开始」）。
// from_state 与 to_state 都填任务当前的状态。tx 为 nil 时自己开事务。
func (s *Store) AddTaskEventTx(ctx context.Context, tx *sql.Tx, id int64, reason string) error {
	tx, finish, err := s.beginOrReuse(ctx, tx)
	if err != nil {
		return err
	}
	return finish(addTaskEventTx(ctx, tx, id, reason, s.Now()))
}

func addTaskEventTx(ctx context.Context, tx *sql.Tx, id int64, reason string, now int64) error {
	var state model.TaskState
	if err := tx.QueryRowContext(ctx, "SELECT state FROM tasks WHERE id = ?", id).Scan(&state); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO task_events (task_id, at, from_state, to_state, reason, source)
		VALUES (?, ?, ?, ?, ?, ?)`, id, now, state, state, reason, model.SourceAuto)
	return err
}

// writeTransition 把迁移后的全部可变字段写回。
func writeTransition(ctx context.Context, tx *sql.Tx, t *model.Task) error {
	_, err := tx.ExecContext(ctx, `UPDATE tasks SET state = ?, state_since = ?, next_retry_at = ?, wait_quota_ms = ?,
		yield_ms = ?, yielding_to = ?, yield_since = ?, quota_blocked = ?, resume_state = ?, yield_ms_since_queue = ?,
		auto_retry_count = ?, manual_retry_count = ?, queued_at = ?, failure_reason = ?, yield_pause_done = ?
		WHERE id = ?`,
		t.State, t.StateSince, nullInt64(t.NextRetryAt), t.WaitQuotaMS, t.YieldMS, nullInt64(t.YieldingTo),
		nullInt64(t.YieldSince), t.QuotaBlocked, t.ResumeState, t.YieldMSinceQueue,
		t.AutoRetryCount, t.ManualRetryCount, t.QueuedAt, nullStr(t.FailureReason), t.YieldPauseDone, t.ID)
	return err
}
