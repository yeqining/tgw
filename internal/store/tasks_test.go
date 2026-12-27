package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
)

// 测试里常用的状态与优先级别名。
const (
	TaskQueued       = model.TaskQueued
	TaskRunning      = model.TaskRunning
	TaskWaitingQuota = model.TaskWaitingQuota
	TaskYielding     = model.TaskYielding
	TaskPaused       = model.TaskPaused
	TaskDone         = model.TaskDone
	TaskFailed       = model.TaskFailed
	TaskCancelled    = model.TaskCancelled

	TaskHigh   = model.TaskHigh
	TaskMedium = model.TaskMedium
	TaskLow    = model.TaskLow
)

// newTask 建一个刚受理的任务（queued）。
func newTask(t *testing.T, s *Store, priority model.TaskPriority, prompt string) *model.Task {
	t.Helper()
	task, err := s.CreateTask(context.Background(), &TaskInput{
		Cwd: t.TempDir(), Priority: priority, UserPrompt: prompt,
		FullPrompt: "完整提示词\n\n## 任务\n\n" + prompt,
	})
	if err != nil {
		t.Fatalf("创建任务失败：%v", err)
	}
	return task
}

func getTask(t *testing.T, s *Store, id int64) *model.Task {
	t.Helper()
	task, err := s.GetTask(context.Background(), id)
	if err != nil {
		t.Fatalf("读取任务 %d 失败：%v", id, err)
	}
	return task
}

// testKey 是一个结构上合法的对外 Key（sk-tgw- 加 40 位十六进制），只用来验证掩码；不会被签发。
const testKey = "sk-tgw-0123456789abcdef0123456789abcdef01234567"

// TestCreateTaskMasksKeyOnWrite 对应 FR-137：任务描述与完整提示词里的 Key 在**落库前**掩码，
// 标题（取自描述的第一行）也是。直接读库核对，不经过接口层的任何加工。
func TestCreateTaskMasksKeyOnWrite(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()

	for name, prompt := range map[string]string{
		"Key 在第一行":  "用这个 Key：" + testKey + " 跑一下",
		"Key 在第二行":  "跑一下\nKey 是 " + testKey,
		"Key 被标题截断": strings.Repeat("很长的前置说明，", 6) + testKey, // 截到 80 个字符时落在 Key 中间
	} {
		task, err := s.CreateTask(ctx, &TaskInput{Cwd: t.TempDir(), UserPrompt: prompt,
			FullPrompt: "完整提示词（含 " + testKey + "）\n\n## 任务\n\n" + prompt})
		if err != nil {
			t.Fatalf("%s：创建任务失败：%v", name, err)
		}
		var title, userPrompt, fullPrompt string
		if err := s.DB().QueryRowContext(ctx,
			"SELECT title, user_prompt, full_prompt FROM tasks WHERE id = ?", task.ID).
			Scan(&title, &userPrompt, &fullPrompt); err != nil {
			t.Fatal(err)
		}
		for col, got := range map[string]string{"title": title, "user_prompt": userPrompt, "full_prompt": fullPrompt} {
			if strings.Contains(got, testKey) {
				t.Errorf("%s：%s 里留下了 Key 明文：%q", name, col, got)
			}
		}
		// 掩码保留了可辨认的形式：前缀、省略号与末 4 位
		if !strings.Contains(userPrompt, "sk-tgw-…4567") || !strings.Contains(fullPrompt, "sk-tgw-…4567") {
			t.Errorf("%s：掩码应保留前缀与末 4 位：user_prompt=%q", name, userPrompt)
		}
		if runeCount(task.Title) > 80 {
			t.Errorf("%s：标题仍应不超过 80 个字符，得到 %d 个", name, runeCount(task.Title))
		}
	}

	// 没有 Key 的描述原样落库
	plain, err := s.CreateTask(ctx, &TaskInput{Cwd: t.TempDir(), UserPrompt: "普通的任务", FullPrompt: "完整提示词"})
	if err != nil {
		t.Fatal(err)
	}
	if got := getTask(t, s, plain.ID); got.UserPrompt != "普通的任务" || got.Title != "普通的任务" {
		t.Errorf("没有 Key 的任务不应被改动：%q / %q", got.Title, got.UserPrompt)
	}
}

func runeCount(s string) int { return len([]rune(s)) }

// transition 在自开事务里做一次迁移。
func transition(t *testing.T, s *Store, id int64, to model.TaskState, reason string) *model.Task {
	t.Helper()
	task, err := s.TransitionTx(context.Background(), nil, id, to, reason, model.SourceAuto)
	if err != nil {
		t.Fatalf("迁移 %d 到 %s 失败：%v", id, to, err)
	}
	return task
}

func startRun(t *testing.T, s *Store, id int64) *model.TaskRun {
	t.Helper()
	run, err := s.StartRunTx(context.Background(), nil, id, false, false)
	if err != nil {
		t.Fatalf("启动任务 %d 失败：%v", id, err)
	}
	return run
}

func lastEvents(t *testing.T, s *Store, taskID int64, n int) []model.TaskEvent {
	t.Helper()
	evs, err := s.ListTaskEvents(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) < n {
		t.Fatalf("任务 %d 的事件不足 %d 条：%+v", taskID, n, evs)
	}
	return evs[len(evs)-n:]
}

func TestCreateTaskDefaults(t *testing.T) {
	s, _, _ := newTestStore(t)
	task := newTask(t, s, TaskHigh, "把登录页改成深色\n第二行")
	if task.ID == 0 || task.State != TaskQueued {
		t.Fatalf("新任务应是 queued：%+v", task)
	}
	if task.Title != "把登录页改成深色" {
		t.Errorf("标题应取提示词第一行，得到 %q", task.Title)
	}
	if task.QueuedAt == 0 || task.QueuedAt != task.StateSince || task.CreatedAt != task.QueuedAt {
		t.Errorf("queued_at、state_since、created_at 应相同：%+v", task)
	}
	if task.Priority != TaskHigh || task.ManualRetryCount != 0 || task.AutoRetryCount != 0 {
		t.Errorf("默认值不对：%+v", task)
	}
	if _, err := s.CreateTask(context.Background(), &TaskInput{Cwd: t.TempDir(), UserPrompt: "  ", FullPrompt: "f"}); !model.IsValidation(err) {
		t.Errorf("空提示词应是校验错误，得到 %v", err)
	}
	m, err := s.CreateTask(context.Background(), &TaskInput{Cwd: t.TempDir(), UserPrompt: "x", FullPrompt: "f"})
	if err != nil || m.Priority != model.DefaultTaskPriority {
		t.Errorf("未指定优先级应为 medium：%+v err=%v", m, err)
	}
	if _, err := s.CreateTask(context.Background(), &TaskInput{Cwd: t.TempDir(), Priority: "urgent", UserPrompt: "x", FullPrompt: "f"}); !model.IsValidation(err) {
		t.Errorf("非法优先级应是校验错误，得到 %v", err)
	}
	// 不存在的工作目录
	if _, err := s.CreateTask(context.Background(), &TaskInput{Cwd: t.TempDir() + "/nope", UserPrompt: "x", FullPrompt: "f"}); !model.IsValidation(err) {
		t.Errorf("不存在的工作目录应是校验错误，得到 %v", err)
	}
}

// TestQuotaBlockedKeptWhileRetrying 覆盖 FR-142 对标记的要求（T504a 修正的偏差）：
// 阻塞任务被调度器启动时**保留** quota_blocked，到期排队、重试运行、安全失败自动重排、重启恢复期间
// 都保留；只有到达执行终态才清零。旧实现在 queued → running 时把它清零，使阻塞任务一启动
// 就让低优先级任务被解除让路。
func TestQuotaBlockedKeptWhileRetrying(t *testing.T) {
	s, clock, _ := newTestStore(t)
	ctx := context.Background()
	b := newTask(t, s, TaskHigh, "B")
	startRun(t, s, b.ID)
	clock.Advance(time.Millisecond)
	transition(t, s, b.ID, TaskWaitingQuota, "额度不足")

	// 到期排队：保留
	clock.Advance(time.Millisecond)
	if task := transition(t, s, b.ID, TaskQueued, "重试时刻已到"); !task.QuotaBlocked {
		t.Fatalf("到期排队应保留 quota_blocked：%+v", task)
	}
	// 重试运行：保留（旧实现在此清零）
	run := startRun(t, s, b.ID)
	if task := getTask(t, s, b.ID); task.State != TaskRunning || !task.QuotaBlocked {
		t.Fatalf("重试运行期间应保留 quota_blocked：%+v", task)
	}
	// 重试运行中再次因额度不足被打断：仍是阻塞任务
	clock.Advance(time.Millisecond)
	if task := transition(t, s, b.ID, TaskWaitingQuota, "额度不足"); !task.QuotaBlocked {
		t.Fatalf("再次受阻应保留 quota_blocked：%+v", task)
	}
	if err := s.FinishRunTx(ctx, nil, run.RunID, &RunFinish{EndReason: model.RunQuota}); err != nil {
		t.Fatal(err)
	}
	// 立即重试 → 运行 → 安全失败自动重排：保留（下一次仍是阻塞任务的重试）
	clock.Advance(time.Millisecond)
	transition(t, s, b.ID, TaskQueued, "使用者立即重试")
	run = startRun(t, s, b.ID)
	clock.Advance(time.Millisecond)
	if task := transition(t, s, b.ID, TaskQueued, "其他失败，自动重试"); !task.QuotaBlocked || task.AutoRetryCount != 1 {
		t.Fatalf("安全失败自动重排应保留 quota_blocked：%+v", task)
	}
	if err := s.FinishRunTx(ctx, nil, run.RunID, &RunFinish{EndReason: model.RunAgentFailed}); err != nil {
		t.Fatal(err)
	}
	// 进程重启回排队：保留，且不消耗自动重试机会
	run = startRun(t, s, b.ID)
	clock.Advance(time.Millisecond)
	task, err := s.TransitionTx(ctx, nil, b.ID, TaskQueued, "进程重启", model.SourceRestart)
	if err != nil {
		t.Fatalf("重启回排队失败：%v", err)
	}
	if !task.QuotaBlocked || task.AutoRetryCount != 1 {
		t.Fatalf("重启回排队应保留 quota_blocked、不消耗自动重试机会：%+v", task)
	}
	if err := s.FinishRunTx(ctx, nil, run.RunID, &RunFinish{EndReason: model.RunRestart}); err != nil {
		t.Fatal(err)
	}
	// 手动暂停：保留标记（它记的是「在阻塞集合里」），由让路判断按状态把它排除出有效集合
	if task := transition(t, s, b.ID, TaskPaused, "使用者暂停"); !task.QuotaBlocked {
		t.Fatalf("手动暂停应保留 quota_blocked：%+v", task)
	}
	transition(t, s, b.ID, TaskQueued, "使用者继续")
	// 到达执行终态：清零
	startRun(t, s, b.ID)
	clock.Advance(time.Millisecond)
	if task := transition(t, s, b.ID, TaskDone, "agent 报告完成"); task.QuotaBlocked {
		t.Fatalf("到达终态应清零 quota_blocked：%+v", task)
	}
	if task := getTask(t, s, b.ID); task.YieldPauseDone {
		t.Fatalf("到达终态应清零升级标记 yield_pause_done：%+v", task)
	}
}

// TestTaskTransitionsTable 覆盖 data-model.md 3.1 节迁移表的每一行：附带效果与事件记录。
// 时长用假时钟推进，断言精确到毫秒。
func TestTaskTransitionsTable(t *testing.T) {
	s, clock, _ := newTestStore(t)
	ctx := context.Background()
	t0 := s.Now()

	// （新提交）→ queued：queued_at = 现在，full_prompt 固定
	a := newTask(t, s, TaskMedium, "A")
	if a.QueuedAt != t0 {
		t.Errorf("queued_at 应为受理时刻 %d，得到 %d", t0, a.QueuedAt)
	}
	if a.FullPrompt == "" {
		t.Error("full_prompt 应在受理时固定")
	}

	// queued → running：新建一条 task_runs，run_id 为 16 字节十六进制，seq 从 1 起
	run := startRun(t, s, a.ID)
	if len(run.RunID) != 32 || run.Seq != 1 || run.TaskID != a.ID || run.FinishedAt != nil || run.Resumed {
		t.Errorf("执行记录不对：%+v", run)
	}
	a = getTask(t, s, a.ID)
	if a.State != TaskRunning || a.QuotaBlocked {
		t.Errorf("启动后应是 running：%+v", a)
	}
	// 已在 running 再启动 → 拒绝
	if _, err := s.StartRunTx(ctx, nil, a.ID, false, false); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("running 再启动应是 ErrInvalidTransition，得到 %v", err)
	}

	// running → done：end_reason = success
	clock.Advance(7 * time.Millisecond)
	if task := transition(t, s, a.ID, TaskDone, "agent 报告完成"); task.State != TaskDone {
		t.Fatal("应是 done")
	}
	if err := s.FinishRunTx(ctx, nil, run.RunID, &RunFinish{EndReason: model.RunSuccess, ExitCode: intPtr(0)}); err != nil {
		t.Fatal(err)
	}
	r, _ := s.GetRun(ctx, run.RunID)
	if r.EndReason != model.RunSuccess || r.FinishedAt == nil || r.ExitCode == nil || *r.ExitCode != 0 {
		t.Errorf("执行结束不对：%+v", r)
	}
	evs := lastEvents(t, s, a.ID, 3)
	if evs[0].FromState != "" || evs[0].ToState != TaskQueued || evs[0].Source != model.SourceUser ||
		evs[1].FromState != TaskQueued || evs[1].ToState != TaskRunning ||
		evs[2].FromState != TaskRunning || evs[2].ToState != TaskDone {
		t.Errorf("事件不对：%+v", evs)
	}
	if evs[2].Reason != "agent 报告完成" || evs[2].Source != model.SourceAuto || evs[2].At != s.Now() {
		t.Errorf("事件内容不对：%+v", evs[2])
	}
	// 终态不能再迁移，也不能启动
	if _, err := s.TransitionTx(ctx, nil, a.ID, TaskQueued, "x", model.SourceAuto); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("done 再迁移应是 ErrInvalidTransition，得到 %v", err)
	}
	if _, err := s.StartRunTx(ctx, nil, a.ID, false, false); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("done 启动应是 ErrInvalidTransition，得到 %v", err)
	}
}

// TestTransitionQuotaAndRetry 覆盖额度不足、自动重试、手动重试的几行。
func TestTransitionQuotaAndRetry(t *testing.T) {
	s, clock, _ := newTestStore(t)
	ctx := context.Background()
	const interval = 1_800_000

	// queued → running → waiting_quota：quota_blocked = 1；next_retry_at = 现在 + retryIntervalMs
	b := newTask(t, s, TaskMedium, "B")
	startRun(t, s, b.ID)
	clock.Advance(5 * time.Millisecond)
	task := transition(t, s, b.ID, TaskWaitingQuota, "额度不足")
	if task.NextRetryAt == nil || *task.NextRetryAt != s.Now()+interval {
		t.Errorf("next_retry_at 应为现在 + retryIntervalMs，得到 %v", task.NextRetryAt)
	}
	if !task.QuotaBlocked || task.StateSince != s.Now() {
		t.Errorf("进入 waiting_quota 的字段不对：%+v", task)
	}
	// running → waiting_quota 是「执行结束」，task_runs 的结束由调度器另写（FinishRunTx）
	clock.Advance(1234 * time.Millisecond)
	task = transition(t, s, b.ID, TaskQueued, "重试时刻已到")
	if task.WaitQuotaMS != 1234 || task.NextRetryAt != nil {
		t.Errorf("离开 waiting_quota 应累加 1234ms 并清空 next_retry_at，得到 wait=%d next=%v", task.WaitQuotaMS, task.NextRetryAt)
	}
	if !task.QuotaBlocked {
		t.Errorf("回到 queued 时 quota_blocked 应保持 1（仍在阻塞集合里）：%+v", task)
	}
	evs := lastEvents(t, s, b.ID, 1)
	if evs[0].FromState != TaskWaitingQuota || evs[0].ToState != TaskQueued || evs[0].Reason != "重试时刻已到" {
		t.Errorf("事件不对：%+v", evs)
	}
	// 再次启动后再次额度不足 → waiting_quota；再等待超限 → failed
	startRun(t, s, b.ID)
	clock.Advance(100 * time.Millisecond)
	task = transition(t, s, b.ID, TaskWaitingQuota, "额度不足")
	if !task.QuotaBlocked || task.NextRetryAt == nil {
		t.Errorf("被调度器启动过又被打断，quota_blocked 应重新置 1：%+v", task)
	}
	// 升级标记（yield_pause_done）记阻塞任务已执行过「暂停低优先级」：本次额度阻塞期间保留，
	// 到达终态时随 quota_blocked 一起清零（3.3 节「随本次额度阻塞解除时清零」）。
	if err := s.SetYieldPauseDoneTx(ctx, nil, b.ID, true); err != nil {
		t.Fatal(err)
	}
	task = getTask(t, s, b.ID)
	if !task.YieldPauseDone {
		t.Fatalf("前置：应已记下升级标记：%+v", task)
	}
	clock.Advance(100 * time.Millisecond)
	transition(t, s, b.ID, TaskFailed, "额度不足，已等待 12 小时")
	b = getTask(t, s, b.ID)
	if b.State != TaskFailed || b.FailureReason == nil || *b.FailureReason != "额度不足，已等待 12 小时" {
		t.Errorf("等待超限失败不对：%+v", b)
	}
	if b.WaitQuotaMS != 1334 || b.QuotaBlocked || b.NextRetryAt != nil {
		t.Errorf("到达终态时 quota_blocked 清零、next_retry_at 清空，wait 累计 1334：%+v", b)
	}
	if b.YieldPauseDone {
		t.Errorf("到达终态时升级标记应随本次额度阻塞一起清零，下次进入等待额度时重新来：%+v", b)
	}
	if b.YieldMSinceQueue != 0 || b.QueuedAt == 0 {
		t.Errorf("queued_at 保持：%+v", b)
	}

	// failed → queued（手动重试）：auto_retry_count = 0；manual_retry_count + 1；queued_at = 现在
	clock.Advance(9 * time.Millisecond)
	task, err := s.TransitionTx(ctx, nil, b.ID, TaskQueued, "手动重试", model.SourceUser)
	if err != nil {
		t.Fatal(err)
	}
	if task.ManualRetryCount != 1 || task.AutoRetryCount != 0 || task.QueuedAt != s.Now() || task.FailureReason != nil {
		t.Errorf("手动重试的字段不对：%+v", task)
	}
	if task.YieldMSinceQueue != 0 || task.WaitQuotaMS != 1334 {
		t.Errorf("queued_at 重置时 yield_ms_since_queue 清零，历史时长保留：%+v", task)
	}

	// running → queued（自动重试，auto_retry_count 0 → 1）→ running → failed
	c := newTask(t, s, TaskHigh, "C")
	startRun(t, s, c.ID)
	clock.Advance(10 * time.Millisecond)
	task = transition(t, s, c.ID, TaskQueued, "其他失败")
	if task.AutoRetryCount != 1 || task.QueuedAt != c.QueuedAt {
		t.Errorf("自动重试应置 auto_retry_count = 1 且 queued_at 不变：%+v", task)
	}
	run := startRun(t, s, c.ID)
	if !run.IsAutoRetry {
		t.Errorf("自动重试的那次执行 is_auto_retry 应为 1：%+v", run)
	}
	// 第二次失败：调度器按 auto_retry_count = 1 判定，直接迁到 failed
	clock.Advance(10 * time.Millisecond)
	task = transition(t, s, c.ID, TaskFailed, "其他失败")
	if task.State != TaskFailed || task.AutoRetryCount != 1 {
		t.Errorf("第二次失败应转 failed：%+v", task)
	}
	if task.FailureReason == nil || !strings.Contains(*task.FailureReason, "其他失败") {
		t.Errorf("failure_reason 应写原因：%+v", task)
	}
	// 自动重试只对 running → queued 生效；从 failed 出发必须是使用者点重试
	if _, err := s.TransitionTx(ctx, nil, c.ID, TaskQueued, "x", model.SourceAuto); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("failed 的自动迁移应是 ErrInvalidTransition，得到 %v", err)
	}
}

// TestTransitionYieldPauseCancel 覆盖让路（3.3 节涉及的字段）、暂停、取消的几行。
func TestTransitionYieldPauseCancel(t *testing.T) {
	s, clock, _ := newTestStore(t)
	ctx := context.Background()

	// queued → yielding：resume_state = queued；quota_blocked 保持
	a := newTask(t, s, TaskLow, "A")
	clock.Advance(10 * time.Millisecond)
	task, err := s.TransitionTx(ctx, nil, a.ID, TaskYielding, "给高优先级任务让路", model.SourceAuto)
	if err != nil {
		t.Fatal(err)
	}
	if task.ResumeState != TaskQueued || task.YieldSince == nil || *task.YieldSince != s.Now() || task.QuotaBlocked {
		t.Errorf("让路的字段不对：%+v", task)
	}
	// 让路解除回到 queued：累加 yield_ms 与 yield_ms_since_queue；清空 yielding_to、yield_since
	clock.Advance(777 * time.Millisecond)
	task = transition(t, s, a.ID, TaskQueued, "让路解除")
	if task.YieldMS != 777 || task.YieldMSinceQueue != 777 || task.YieldSince != nil || task.YieldingTo != nil {
		t.Errorf("让路解除的字段不对：%+v", task)
	}
	if task.ResumeState != "" {
		t.Errorf("让路解除后 resume_state 应清空：%+v", task)
	}

	// waiting_quota → yielding：resume_state = waiting_quota；next_retry_at、quota_blocked 保持
	b := newTask(t, s, TaskMedium, "B")
	startRun(t, s, b.ID)
	clock.Advance(1 * time.Millisecond)
	transition(t, s, b.ID, TaskWaitingQuota, "额度不足")
	clock.Advance(1 * time.Millisecond)
	task = transition(t, s, b.ID, TaskYielding, "给高优先级任务让路")
	if task.ResumeState != TaskWaitingQuota || task.NextRetryAt == nil || !task.QuotaBlocked {
		t.Errorf("waiting_quota 让路的字段不对：%+v", task)
	}
	next := *task.NextRetryAt
	// yielding → waiting_quota：next_retry_at 不变；让路的 500ms 不进 wait_quota_ms（仍只有进入让路前累加的 1ms）
	clock.Advance(500 * time.Millisecond)
	task = transition(t, s, b.ID, TaskWaitingQuota, "让路解除")
	if task.NextRetryAt == nil || *task.NextRetryAt != next || task.WaitQuotaMS != 1 || task.YieldMS != 500 {
		t.Errorf("让路解除回 waiting_quota 的字段不对：%+v", task)
	}
	// yielding → queued（使用者点继续）：也累加 yield_ms
	clock.Advance(1 * time.Millisecond)
	transition(t, s, b.ID, TaskYielding, "给高优先级任务让路")
	clock.Advance(5 * time.Millisecond)
	task, err = s.TransitionTx(ctx, nil, b.ID, TaskQueued, "使用者点继续", model.SourceUser)
	if err != nil {
		t.Fatal(err)
	}
	if task.YieldMS != 505 || task.NextRetryAt != nil {
		t.Errorf("yielding → queued 应累加 yield_ms、清空 next_retry_at：%+v", task)
	}

	// running → paused：保留 session_id；end_reason = paused
	c := newTask(t, s, TaskMedium, "C")
	startRun(t, s, c.ID)
	if err := s.SetSessionTx(ctx, nil, c.ID, strPtr("sess-1")); err != nil {
		t.Fatal(err)
	}
	clock.Advance(1 * time.Millisecond)
	task, err = s.TransitionTx(ctx, nil, c.ID, TaskPaused, "使用者暂停", model.SourceUser)
	if err != nil {
		t.Fatal(err)
	}
	if task.State != TaskPaused || task.SessionID == nil || *task.SessionID != "sess-1" {
		t.Errorf("暂停应保留 session_id：%+v", task)
	}
	// paused → queued：queued_at 保持不变（不算新的尝试）
	clock.Advance(1 * time.Millisecond)
	task = transition(t, s, c.ID, TaskQueued, "使用者点继续")
	if task.QueuedAt != c.QueuedAt {
		t.Errorf("paused → queued 不应重置 queued_at：%d → %d", c.QueuedAt, task.QueuedAt)
	}
	// 续接：再次启动时 resumed = 1
	run := startRun(t, s, c.ID)
	if !run.Resumed {
		t.Errorf("有 session_id 时再次启动应续接：%+v", run)
	}

	// 取消：queued / waiting_quota / yielding / running / paused → cancelled
	for _, from := range []model.TaskState{TaskQueued, TaskWaitingQuota, TaskYielding, TaskRunning, TaskPaused} {
		x := newTask(t, s, TaskMedium, "X")
		switch from {
		case TaskRunning, TaskWaitingQuota, TaskPaused, TaskYielding:
			startRun(t, s, x.ID)
			if from != TaskRunning {
				transition(t, s, x.ID, from, "准备")
			}
		}
		task, err = s.TransitionTx(ctx, nil, x.ID, TaskCancelled, "使用者取消", model.SourceUser)
		if err != nil {
			t.Fatalf("%s → cancelled 失败：%v", from, err)
		}
		if task.State != TaskCancelled || task.QuotaBlocked || task.FailureReason != nil {
			t.Errorf("从 %s 取消后的字段不对：%+v", from, task)
		}
	}
	// done / cancelled 不能重试
	d := newTask(t, s, TaskMedium, "D")
	startRun(t, s, d.ID)
	transition(t, s, d.ID, TaskDone, "完成")
	if _, err := s.TransitionTx(ctx, nil, d.ID, TaskQueued, "重试", model.SourceUser); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("done 重试应被拒绝，得到 %v", err)
	}
}

// TestTransitionPauseFromNonRunning 覆盖 data-model.md 3.1 节「非执行中的任务被使用者暂停」的三行
// （2026-12-13 补：合同 1.5 节一直允许，迁移表此前漏了）。附带效果各不相同：
//   - queued → paused：没有字段要动；
//   - waiting_quota → paused：累加 wait_quota_ms，next_retry_at 清空，quota_blocked 保持；
//   - yielding → paused：累加 yield_ms，清空 yielding_to、yield_since，quota_blocked 保持。
//
// 三者「继续」后都回排队：queued_at 不变、next_retry_at 为空（立即参与调度，不等重试时刻）。
func TestTransitionPauseFromNonRunning(t *testing.T) {
	s, clock, _ := newTestStore(t)
	ctx := context.Background()

	// queued → paused → queued
	a := newTask(t, s, TaskMedium, "A")
	queuedAt := a.QueuedAt
	clock.Advance(3 * time.Millisecond)
	task, err := s.TransitionTx(ctx, nil, a.ID, TaskPaused, "使用者暂停", model.SourceUser)
	if err != nil {
		t.Fatalf("queued → paused 失败：%v", err)
	}
	if task.State != TaskPaused || task.QueuedAt != queuedAt || task.NextRetryAt != nil || task.QuotaBlocked {
		t.Errorf("queued → paused 的字段不对：%+v", task)
	}
	task = transition(t, s, a.ID, TaskQueued, "使用者点继续")
	if task.QueuedAt != queuedAt || task.NextRetryAt != nil {
		t.Errorf("paused → queued 的字段不对：%+v", task)
	}

	// waiting_quota → paused：进入等待时写的 next_retry_at 要清掉，已暂停的任务没有「下次重试」
	b := newTask(t, s, TaskMedium, "B")
	startRun(t, s, b.ID)
	transition(t, s, b.ID, TaskWaitingQuota, "额度不足")
	if !getTask(t, s, b.ID).QuotaBlocked {
		t.Fatal("前置：进入等待额度后 quota_blocked 应为 1")
	}
	clock.Advance(9 * time.Millisecond)
	task, err = s.TransitionTx(ctx, nil, b.ID, TaskPaused, "使用者暂停", model.SourceUser)
	if err != nil {
		t.Fatalf("waiting_quota → paused 失败：%v", err)
	}
	if task.WaitQuotaMS != 9 || task.NextRetryAt != nil {
		t.Errorf("waiting_quota → paused 应累加 wait_quota_ms、清空 next_retry_at：%+v", task)
	}
	if !task.QuotaBlocked {
		t.Errorf("暂停不改 quota_blocked（它记的是「在阻塞集合里」，继续后让路重算要用）：%+v", task)
	}
	// 暂停期间重试时刻到了也不该被捞出来
	clock.Advance(time.Hour)
	if due, err := s.WaitingQuotaDue(ctx, s.Now()); err != nil || len(due) != 0 {
		t.Errorf("已暂停的任务不应出现在「重试时刻已到」里：%v %v", due, err)
	}
	task = transition(t, s, b.ID, TaskQueued, "使用者点继续")
	if task.NextRetryAt != nil || !task.QuotaBlocked {
		t.Errorf("paused → queued：next_retry_at 为空、quota_blocked 保持：%+v", task)
	}

	// yielding → paused：让路的字段收尾；quota_blocked 保持
	c := newTask(t, s, TaskLow, "C")
	clock.Advance(1 * time.Millisecond)
	task, err = s.TransitionTx(ctx, nil, c.ID, TaskYielding, "给高优先级任务让路", model.SourceAuto)
	if err != nil {
		t.Fatal(err)
	}
	clock.Advance(40 * time.Millisecond)
	task, err = s.TransitionTx(ctx, nil, c.ID, TaskPaused, "使用者暂停", model.SourceUser)
	if err != nil {
		t.Fatalf("yielding → paused 失败：%v", err)
	}
	if task.YieldMS != 40 || task.YieldSince != nil || task.YieldingTo != nil || task.ResumeState != "" {
		t.Errorf("yielding → paused 应累加 yield_ms、清空让路的字段：%+v", task)
	}
	if n := len(lastEvents(t, s, c.ID, 1)); n != 1 {
		t.Errorf("应记一条事件，得到 %d", n)
	}
	transition(t, s, c.ID, TaskQueued, "使用者点继续")

	// 从 waiting_quota 让路的任务带着 next_retry_at：暂停时同样清掉
	d := newTask(t, s, TaskMedium, "D")
	startRun(t, s, d.ID)
	transition(t, s, d.ID, TaskWaitingQuota, "额度不足")
	transition(t, s, d.ID, TaskYielding, "给高优先级任务让路")
	task, err = s.TransitionTx(ctx, nil, d.ID, TaskPaused, "使用者暂停", model.SourceUser)
	if err != nil {
		t.Fatalf("waiting_quota（让路中）→ paused 失败：%v", err)
	}
	if task.NextRetryAt != nil || !task.QuotaBlocked {
		t.Errorf("让路中的任务被暂停：next_retry_at 清空、quota_blocked 保持：%+v", task)
	}
}

// TestTransitionAtomicity：迁移与事件在同一个事务里；事件写不进去时迁移也回滚。
func TestTransitionAtomicity(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	a := newTask(t, s, TaskMedium, "A")
	if _, err := s.DB().ExecContext(ctx, "CREATE TRIGGER reject_event BEFORE INSERT ON task_events BEGIN SELECT RAISE(ABORT, 'no'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TransitionTx(ctx, nil, a.ID, TaskRunning, "x", model.SourceAuto); err == nil {
		t.Error("事件写不进去时迁移应失败")
	}
	if got := getTask(t, s, a.ID); got.State != TaskQueued {
		t.Errorf("失败后状态应保持 queued，得到 %s", got.State)
	}
	// 沿用调用方的事务：调用方回滚则迁移也回滚
	tx, err := s.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.TransitionTx(ctx, tx, a.ID, TaskDone, "x", model.SourceAuto); err == nil {
		t.Error("沿用事务时事件失败应返回错误")
	}
	tx.Rollback()
	if got := getTask(t, s, a.ID); got.State != TaskQueued {
		t.Errorf("回滚后状态应保持 queued，得到 %s", got.State)
	}
	if _, err := s.DB().ExecContext(ctx, "DROP TRIGGER reject_event"); err != nil {
		t.Fatal(err)
	}
	tx, _ = s.Begin(ctx)
	if _, err := s.TransitionTx(ctx, tx, a.ID, TaskRunning, "x", model.SourceAuto); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if got := getTask(t, s, a.ID); got.State != TaskQueued {
		t.Errorf("调用方回滚后状态应保持 queued，得到 %s", got.State)
	}
}

// TestOpenRunsAndCallsForRun：重启恢复读出未结束的执行；按执行标识查调用。
func TestOpenRunsAndCallsForRun(t *testing.T) {
	s, clock, _ := newTestStore(t)
	ctx := context.Background()
	a := newTask(t, s, TaskMedium, "A")
	run := startRun(t, s, a.ID)
	b := newTask(t, s, TaskMedium, "B")
	runB := startRun(t, s, b.ID)
	if err := s.FinishRunTx(ctx, nil, runB.RunID, &RunFinish{EndReason: model.RunSuccess, ExitCode: intPtr(0)}); err != nil {
		t.Fatal(err)
	}
	open, err := s.OpenRuns(ctx)
	if err != nil || len(open) != 1 || open[0].RunID != run.RunID {
		t.Fatalf("应只有一条未结束的执行：%+v err=%v", open, err)
	}
	clock.Advance(3 * time.Millisecond)
	if err := s.FinishRunTx(ctx, nil, run.RunID, &RunFinish{EndReason: model.RunRestart}); err != nil {
		t.Fatal(err)
	}
	r, _ := s.GetRun(ctx, run.RunID)
	if r.EndReason != model.RunRestart || r.FinishedAt == nil || *r.FinishedAt != s.Now() || r.ExitCode != nil {
		t.Errorf("被打断的执行补写不对：%+v", r)
	}
	if open, _ := s.OpenRuns(ctx); len(open) != 0 {
		t.Errorf("不应再有未结束的执行：%+v", open)
	}
	// 调用按执行标识关联
	call := &model.Call{RequestID: "r1", StartedAt: s.Now(), FinishedAt: s.Now(), ModelName: "m", Outcome: model.OutcomeSuccess, TaskRunID: &run.RunID}
	if err := s.RecordCall(ctx, call); err != nil {
		t.Fatal(err)
	}
	other := &model.Call{RequestID: "r2", StartedAt: s.Now(), FinishedAt: s.Now(), ModelName: "m", Outcome: model.OutcomeSuccess, TaskRunID: &runB.RunID}
	if err := s.RecordCall(ctx, other); err != nil {
		t.Fatal(err)
	}
	calls, err := s.CallsForRun(ctx, run.RunID)
	if err != nil || len(calls) != 1 || calls[0].RequestID != "r1" || calls[0].TaskRunID == nil || *calls[0].TaskRunID != run.RunID {
		t.Errorf("CallsForRun 不对：%+v err=%v", calls, err)
	}
	// 用量汇总
	sum, err := s.RunTokens(ctx, run.RunID)
	if err != nil || sum.In != 0 {
		t.Errorf("RunTokens 不对：%+v err=%v", sum, err)
	}
}

// TestListTasks 覆盖列表的筛选、排序与「终态超过 24 小时默认排除」。
func TestListTasks(t *testing.T) {
	s, clock, _ := newTestStore(t)
	ctx := context.Background()
	now := s.Now()
	_ = now
	// 一个 25 小时前结束的终态任务：默认不显示
	old := newTask(t, s, TaskMedium, "old")
	startRun(t, s, old.ID)
	transition(t, s, old.ID, TaskDone, "完成")
	oldID := old.ID
	clock.Advance(25 * time.Hour)
	q1 := newTask(t, s, TaskHigh, "q1")
	q2 := newTask(t, s, TaskLow, "q2")
	r1 := newTask(t, s, TaskMedium, "r1")
	startRun(t, s, r1.ID)
	w1 := newTask(t, s, TaskMedium, "w1")
	startRun(t, s, w1.ID)
	transition(t, s, w1.ID, TaskWaitingQuota, "额度不足")
	d1 := newTask(t, s, TaskMedium, "d1")
	startRun(t, s, d1.ID)
	transition(t, s, d1.ID, TaskDone, "完成")

	list, total, err := s.ListTasks(ctx, TaskFilter{})
	if err != nil || total != 5 || len(list) != 5 {
		t.Fatalf("默认列表应排除 25 小时前的终态：%d/%d err=%v", len(list), total, err)
	}
	for _, task := range list {
		if task.ID == oldID {
			t.Error("25 小时前的终态任务不应出现")
		}
	}
	// 包含旧的
	_, total, _ = s.ListTasks(ctx, TaskFilter{IncludeOld: true})
	if total != 6 {
		t.Errorf("包含旧的应有 6 个，得到 %d", total)
	}
	// 按状态筛选
	_, total, _ = s.ListTasks(ctx, TaskFilter{State: TaskQueued})
	if total != 2 {
		t.Errorf("queued 应有 2 个，得到 %d", total)
	}
	_, total, _ = s.ListTasks(ctx, TaskFilter{State: TaskDone, IncludeOld: true})
	if total != 2 {
		t.Errorf("done 应有 2 个（含旧的），得到 %d", total)
	}
	// 按优先级
	_, total, _ = s.ListTasks(ctx, TaskFilter{Priority: TaskHigh})
	if total != 1 {
		t.Errorf("high 应有 1 个，得到 %d", total)
	}
	// 非终态
	_, total, _ = s.ListTasks(ctx, TaskFilter{Active: true})
	if total != 4 {
		t.Errorf("非终态应有 4 个，得到 %d", total)
	}
	// 排序：非终态在前（按有效优先级降序、queued_at 升序），其后终态按结束时间倒序
	list, _, _ = s.ListTasks(ctx, TaskFilter{})
	var ids []int64
	for _, task := range list {
		ids = append(ids, task.ID)
	}
	want := []int64{q1.ID, r1.ID, w1.ID, q2.ID, d1.ID}
	if !sameInts(ids, want) {
		t.Errorf("排序不对：得到 %v，应为 %v", ids, want)
	}
	// 指定 agent
	_, total, _ = s.ListTasks(ctx, TaskFilter{AgentID: int64Ptr(999)})
	if total != 0 {
		t.Errorf("不存在的 agent 应为 0，得到 %d", total)
	}
}

// TestListTasksMultiFilter 覆盖接口上可重复的筛选参数、关键字、有效优先级排序与分页
// （contracts/dashboard-api.md 第 1.3 节）。
func TestListTasksMultiFilter(t *testing.T) {
	s, clock, _ := newTestStore(t)
	ctx := context.Background()
	// 两个 agent
	a1 := mustAgent(t, s, "a1") // 已经是编号
	a2 := mustAgent(t, s, "a2")
	mk := func(priority model.TaskPriority, agentID int64, cwd, title string) *model.Task {
		t.Helper()
		task, err := s.CreateTask(ctx, &TaskInput{Cwd: cwd, Priority: priority, AgentID: &agentID,
			UserPrompt: title, FullPrompt: "fp " + title})
		if err != nil {
			t.Fatalf("创建任务失败：%v", err)
		}
		return task
	}
	dirA := filepath.Join(t.TempDir(), "Alpha")
	dirB := filepath.Join(t.TempDir(), "beta")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	qHigh := mk(TaskHigh, a1, dirA, "High 任务")
	qLowA := mk(TaskLow, a1, dirA, "low_a")
	qLowB := mk(TaskLow, a2, dirB, "low_b")
	qMid := mk(TaskMedium, a2, dirB, "Mid_100% task")

	ids := func(list []*model.Task) []int64 {
		var out []int64
		for _, task := range list {
			out = append(out, task.ID)
		}
		return out
	}

	// 状态可重复：queued 与 running 之外没有别的，这里 queued 恰好 4 个
	list, total, err := s.ListTasks(ctx, TaskFilter{States: []model.TaskState{TaskQueued, TaskRunning}})
	if err != nil || total != 4 || len(list) != 4 {
		t.Fatalf("state=queued&state=running 应有 4 个：%d/%d err=%v", len(list), total, err)
	}
	// 优先级可重复
	_, total, _ = s.ListTasks(ctx, TaskFilter{Priorities: []model.TaskPriority{TaskHigh, TaskMedium}})
	if total != 2 {
		t.Errorf("priority=high&priority=medium 应有 2 个，得到 %d", total)
	}
	// agent 可重复
	_, total, _ = s.ListTasks(ctx, TaskFilter{AgentIDs: []int64{a1, a2}})
	if total != 4 {
		t.Errorf("两个 agent 合计应有 4 个，得到 %d", total)
	}
	_, total, _ = s.ListTasks(ctx, TaskFilter{AgentIDs: []int64{a1}})
	if total != 2 {
		t.Errorf("agent a1 应有 2 个，得到 %d", total)
	}
	// 关键字：对 title 与 cwd 做子串匹配，大小写不敏感
	_, total, _ = s.ListTasks(ctx, TaskFilter{Q: "high"})
	if total != 1 {
		t.Errorf("q=high 应匹配 1 个标题，得到 %d", total)
	}
	_, total, _ = s.ListTasks(ctx, TaskFilter{Q: "ALPHA"})
	if total != 2 {
		t.Errorf("q=ALPHA 应按工作目录匹配 2 个，得到 %d", total)
	}
	// 关键字里的 % 与 _ 按字面处理，不当通配符
	_, total, _ = s.ListTasks(ctx, TaskFilter{Q: "100%"})
	if total != 1 {
		t.Errorf("q=100%% 里的 %% 应按字面匹配，应有 1 个，得到 %d", total)
	}
	_, total, _ = s.ListTasks(ctx, TaskFilter{Q: "mid_"})
	if total != 1 {
		t.Errorf("q=mid_ 里的 _ 应按字面匹配，应有 1 个，得到 %d", total)
	}
	_, total, _ = s.ListTasks(ctx, TaskFilter{Q: "low__"})
	if total != 0 {
		t.Errorf("q=low__ 不应把 _ 当成通配符，应为 0，得到 %d", total)
	}
	// 多个条件是与的关系
	_, total, _ = s.ListTasks(ctx, TaskFilter{Priorities: []model.TaskPriority{TaskLow}, Cwd: dirA})
	if total != 1 {
		t.Errorf("low 且在 dirA 下应有 1 个，得到 %d", total)
	}

	// 有效优先级排序：lowMaxWaitMs 传 0 时按原始优先级；low 等待超过阈值后按 medium 参与排序
	list, _, _ = s.ListTasks(ctx, TaskFilter{})
	want := []int64{qHigh.ID, qMid.ID, qLowA.ID, qLowB.ID}
	if got := ids(list); !sameInts(got, want) {
		t.Fatalf("不提升时的排序不对：得到 %v，应为 %v", got, want)
	}
	// 推进 2 小时：low 在排队上已等了 2 小时，超过 1 小时的阈值 → 与 medium 同级，按 queued_at 排
	clock.Advance(2 * time.Hour)
	list, _, _ = s.ListTasks(ctx, TaskFilter{LowMaxWaitMS: 60 * 60 * 1000})
	want = []int64{qHigh.ID, qLowA.ID, qLowB.ID, qMid.ID}
	if got := ids(list); !sameInts(got, want) {
		t.Errorf("low 等待超时后应按 medium 与其他中优先级任务一起按 queued_at 排：得到 %v，应为 %v", got, want)
	}
	// 阈值没到时仍是 low
	list, _, _ = s.ListTasks(ctx, TaskFilter{LowMaxWaitMS: 3 * 60 * 60 * 1000})
	want = []int64{qHigh.ID, qMid.ID, qLowA.ID, qLowB.ID}
	if got := ids(list); !sameInts(got, want) {
		t.Errorf("阈值没到时 low 仍在 medium 之后：得到 %v，应为 %v", got, want)
	}

	// 分页：排序在数据库里做，跨页不错位
	page1, total, _ := s.ListTasks(ctx, TaskFilter{LowMaxWaitMS: 60 * 60 * 1000, PageSize: 3, Page: 1})
	page2, _, _ := s.ListTasks(ctx, TaskFilter{LowMaxWaitMS: 60 * 60 * 1000, PageSize: 3, Page: 2})
	if total != 4 || len(page1) != 3 || len(page2) != 1 {
		t.Fatalf("分页不对：total=%d page1=%d page2=%d", total, len(page1), len(page2))
	}
	if got := append(ids(page1), ids(page2)...); !sameInts(got, []int64{qHigh.ID, qLowA.ID, qLowB.ID, qMid.ID}) {
		t.Errorf("分页取回后拼起来应与整体排序一致：得到 %v", got)
	}
}

// ids 取任务列表里各任务的编号（按列表顺序）。
func ids(list []*model.Task) []int64 {
	out := make([]int64, 0, len(list))
	for _, t := range list {
		out = append(out, t.ID)
	}
	return out
}

// TestListTasksTerminalOrder 对应 contracts/dashboard-api.md 第 1.3 节：终态任务按**进入终态的时间**降序，
// 与提交时间无关。提交顺序（A、B、C、D）与完成顺序（B、D、A、C）故意不一致：按完成时间降序是 C、A、D、B，
// 按提交时间排是 A、B、C、D——两种规则给出不同的答案，排错了这里会看出来。
func TestListTasksTerminalOrder(t *testing.T) {
	s, clock, _ := newTestStore(t)
	ctx := context.Background()
	// 依次提交四个任务，每个间隔 1 分钟；A 的优先级最高（有效优先级不该影响终态任务的排序）
	// finish 让任务在「此刻」进入终态 st，再把时钟拨快 1 分钟。到 failed 要先经过一次自动重试
	// （running → failed 要求 auto_retry_count = 1，见 transitionAllowed）。
	finish := func(task *model.Task, st model.TaskState) {
		t.Helper()
		if st == TaskFailed {
			startRun(t, s, task.ID)
			transition(t, s, task.ID, TaskQueued, "x")
		}
		startRun(t, s, task.ID)
		transition(t, s, task.ID, st, "x")
		clock.Advance(time.Minute)
	}
	a := newTask(t, s, TaskHigh, "A")
	clock.Advance(time.Minute)
	b := newTask(t, s, TaskMedium, "B")
	clock.Advance(time.Minute)
	c := newTask(t, s, TaskLow, "C")
	clock.Advance(time.Minute)
	d := newTask(t, s, TaskLow, "D")
	clock.Advance(time.Minute)

	// 完成顺序：B 最先，然后 D、A，C 最后
	finish(b, TaskDone)
	finish(d, TaskFailed)
	finish(a, TaskDone)
	finish(c, TaskCancelled)
	// 期望的顺序：按进入终态的时间降序
	termDesc := []int64{c.ID, a.ID, d.ID, b.ID}

	// 全部是终态：最近到达终态的在前。A 优先级最高，但它是第三个完成的，就排第三
	for _, low := range []int64{0, 60 * 60 * 1000} {
		list, total, err := s.ListTasks(ctx, TaskFilter{IncludeOld: true, LowMaxWaitMS: low})
		if err != nil {
			t.Fatal(err)
		}
		if total != 4 || !sameInts(ids(list), termDesc) {
			t.Errorf("终态任务应按进入终态的时间降序（lowMaxWaitMs=%d）：得到 %v，应为 %v", low, ids(list), termDesc)
		}
	}

	// 非终态与终态混排：非终态在前（按有效优先级降序、queued_at 升序），其后才是终态
	clock.Advance(time.Minute)
	e := newTask(t, s, TaskLow, "E")
	clock.Advance(time.Minute)
	f := newTask(t, s, TaskHigh, "F")
	want := append([]int64{f.ID, e.ID}, termDesc...)
	list, _, _ := s.ListTasks(ctx, TaskFilter{IncludeOld: true})
	if !sameInts(ids(list), want) {
		t.Errorf("非终态在前、终态按完成时间降序：得到 %v，应为 %v", ids(list), want)
	}
	// 分页时排序仍在数据库里做，跨页拼起来与整体一致（每页 2 个）
	var joined []int64
	for page := 1; page <= 3; page++ {
		p, total, _ := s.ListTasks(ctx, TaskFilter{IncludeOld: true, PageSize: 2, Page: page})
		if total != 6 {
			t.Fatalf("total 应为 6，得到 %d", total)
		}
		joined = append(joined, ids(p)...)
	}
	if !sameInts(joined, want) {
		t.Errorf("分页取回后拼起来应与整体排序一致：得到 %v，应为 %v", joined, want)
	}
}

// TestRecentCwds 覆盖「最近使用过的工作目录」（contracts/dashboard-api.md 第 4 节）。
func TestRecentCwds(t *testing.T) {
	s, clock, _ := newTestStore(t)
	ctx := context.Background()
	mk := func(cwd string, state model.TaskState) *model.Task {
		t.Helper()
		task := newTaskIn(t, s, TaskMedium, "p", cwd)
		if state != TaskQueued {
			startRun(t, s, task.ID)
			transition(t, s, task.ID, state, "x")
		}
		return task
	}
	active := filepath.Join(t.TempDir(), "active")
	oldDone := filepath.Join(t.TempDir(), "old-done")
	recentDone := filepath.Join(t.TempDir(), "recent-done")
	gone := filepath.Join(t.TempDir(), "gone")
	for _, d := range []string{active, oldDone, recentDone, gone} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mk(oldDone, TaskDone) // 很久以前完成的：不再返回
	mk(gone, TaskCancelled)
	clock.Advance(40 * 24 * time.Hour)
	mk(recentDone, TaskDone) // 近 30 天完成的
	mk(active, TaskQueued)   // 非终态
	clock.Advance(time.Second)
	// 同一个目录再提交一次：它成为「最近使用」
	mk(active, TaskQueued)

	got, err := s.RecentCwds(ctx, 20, s.Now())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{active, recentDone}
	if !sameStrings(got, want) {
		t.Errorf("应只返回非终态或近 30 天的目录、按最近使用降序：得到 %v，应为 %v", got, want)
	}
	// 上限生效
	if got, _ := s.RecentCwds(ctx, 1, s.Now()); len(got) != 1 || got[0] != active {
		t.Errorf("limit=1 应只返回最近的一个：%v", got)
	}
}

func newTaskIn(t *testing.T, s *Store, priority model.TaskPriority, prompt, cwd string) *model.Task {
	t.Helper()
	task, err := s.CreateTask(context.Background(), &TaskInput{Cwd: cwd, Priority: priority, UserPrompt: prompt, FullPrompt: "fp"})
	if err != nil {
		t.Fatalf("创建任务失败：%v", err)
	}
	return task
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestTransitionCountGuards：running → queued / failed 受 auto_retry_count 约束（FR-144）。
func TestTransitionCountGuards(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	a := newTask(t, s, TaskMedium, "A")
	startRun(t, s, a.ID)
	// count = 0 时不能直接 failed
	if _, err := s.TransitionTx(ctx, nil, a.ID, TaskFailed, "x", model.SourceAuto); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("count = 0 时 running → failed 应被拒绝，得到 %v", err)
	}
	transition(t, s, a.ID, TaskQueued, "其他失败")
	startRun(t, s, a.ID)
	// count = 1 时不能再 queued
	if _, err := s.TransitionTx(ctx, nil, a.ID, TaskQueued, "x", model.SourceAuto); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("count = 1 时 running → queued 应被拒绝，得到 %v", err)
	}
	// 手动重试把 count 清零：失败 → 使用者重试 → 再启动 → 再失败仍可自动重试一次
	transition(t, s, a.ID, TaskFailed, "其他失败")
	if _, err := s.TransitionTx(ctx, nil, a.ID, TaskQueued, "手动重试", model.SourceUser); err != nil {
		t.Fatal(err)
	}
	startRun(t, s, a.ID)
	task := transition(t, s, a.ID, TaskQueued, "其他失败")
	if task.AutoRetryCount != 1 || task.ManualRetryCount != 1 {
		t.Errorf("手动重试后 auto_retry_count 从 0 重新计：%+v", task)
	}
	// 超时也是「其他失败」：同上规则
	startRun(t, s, a.ID)
	if task := transition(t, s, a.ID, TaskFailed, "超过最长运行时长，已终止"); task.FailureReason == nil {
		t.Error("超时失败应写原因")
	}
}

// TestTaskQueries 覆盖调度器要用的几个查询。
func TestTaskQueries(t *testing.T) {
	s, clock, _ := newTestStore(t)
	ctx := context.Background()
	dir := t.TempDir()
	q1, err := s.CreateTask(ctx, &TaskInput{Cwd: dir, UserPrompt: "q1", FullPrompt: "f"})
	if err != nil {
		t.Fatal(err)
	}
	q2, err := s.CreateTask(ctx, &TaskInput{Cwd: dir, UserPrompt: "q2", FullPrompt: "f"})
	if err != nil {
		t.Fatal(err)
	}
	r1 := newTask(t, s, TaskMedium, "r1")
	startRun(t, s, r1.ID)
	w1 := newTask(t, s, TaskMedium, "w1")
	startRun(t, s, w1.ID)
	transition(t, s, w1.ID, TaskWaitingQuota, "额度不足")

	pick, err := s.PickableTasks(ctx)
	if err != nil || len(pick) != 2 || pick[0].ID != q1.ID || pick[1].ID != q2.ID {
		t.Errorf("PickableTasks 应按 queued_at 升序返回 2 个：%+v err=%v", pick, err)
	}
	active, err := s.ActiveTasks(ctx)
	if err != nil || len(active) != 4 {
		t.Errorf("ActiveTasks 应有 4 个：%+v err=%v", active, err)
	}
	incwd, err := s.TasksInCwd(ctx, dir)
	if err != nil || len(incwd) != 2 {
		t.Errorf("TasksInCwd 应有 2 个：%+v err=%v", incwd, err)
	}
	// 工作目录规范化后比较
	if got, _ := s.TasksInCwd(ctx, filepath.Join(dir, ".")); len(got) != 2 {
		t.Errorf("TasksInCwd 应按规范化路径匹配：%+v", got)
	}
	// 到时刻的 waiting_quota
	if due, _ := s.WaitingQuotaDue(ctx, s.Now()); len(due) != 0 {
		t.Errorf("还没到时刻不应有 due：%+v", due)
	}
	clock.Advance(1_800_001 * time.Millisecond)
	if due, _ := s.WaitingQuotaDue(ctx, s.Now()); len(due) != 1 || due[0].ID != w1.ID {
		t.Errorf("到了时刻应有 1 个 due：%+v", due)
	}
	if ex, _ := s.QuotaWaitExpired(ctx, 43_200_000, s.Now()); len(ex) != 0 {
		t.Errorf("等待 30 分钟不应超 12 小时上限：%+v", ex)
	}
	clock.Advance(12 * time.Hour)
	if ex, _ := s.QuotaWaitExpired(ctx, 43_200_000, s.Now()); len(ex) != 1 || ex[0].ID != w1.ID {
		t.Errorf("等待超过 12 小时应超限：%+v", ex)
	}
	// 改优先级
	if _, err := s.SetPriorityTx(ctx, nil, q1.ID, TaskHigh); err != nil {
		t.Fatal(err)
	}
	if got := getTask(t, s, q1.ID); got.Priority != TaskHigh {
		t.Errorf("优先级应改为 high：%s", got.Priority)
	}
	if _, err := s.SetPriorityTx(ctx, nil, q1.ID, "urgent"); !model.IsValidation(err) {
		t.Errorf("非法优先级应是校验错误，得到 %v", err)
	}
	// 执行列表与事件清理
	runs, err := s.ListRuns(ctx, r1.ID)
	if err != nil || len(runs) != 1 {
		t.Errorf("ListRuns 不对：%+v err=%v", runs, err)
	}
	d := newTask(t, s, TaskMedium, "d")
	startRun(t, s, d.ID)
	transition(t, s, d.ID, TaskDone, "完成")
	clock.Advance(time.Hour)
	// 只删终态任务的：d（done）的受理、启动、完成 3 条被删，非终态任务的保留
	if n, err := s.DeleteTaskEventsBefore(ctx, s.Now()); err != nil || n != 3 {
		t.Errorf("终态任务 d 的 3 条事件应被删，得到 %d err=%v", n, err)
	}
	if n, err := s.DeleteTaskEventsBefore(ctx, s.Now()+1); err != nil || n != 0 {
		t.Errorf("再删一次应为 0，得到 %d err=%v", n, err)
	}
	if evs, _ := s.ListTaskEvents(ctx, d.ID); len(evs) != 0 {
		t.Errorf("d 的事件应已清空：%+v", evs)
	}
	if evs, _ := s.ListTaskEvents(ctx, r1.ID); len(evs) != 2 {
		t.Errorf("非终态任务的事件（受理、启动）应保留：%+v", evs)
	}
	// 不存在的任务
	if _, err := s.GetTask(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("不存在的任务应是 ErrNotFound，得到 %v", err)
	}
	if _, err := s.TransitionTx(ctx, nil, 999, TaskRunning, "x", model.SourceAuto); !errors.Is(err, ErrNotFound) {
		t.Errorf("迁移不存在的任务应是 ErrNotFound，得到 %v", err)
	}
	if _, err := s.TransitionTx(ctx, nil, q2.ID, "weird", "x", model.SourceAuto); !model.IsValidation(err) {
		t.Errorf("未知状态应是校验错误，得到 %v", err)
	}
}
