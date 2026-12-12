package store

import (
	"context"
	"strings"
	"time"

	"tgw/internal/model"
)

// TerminalHideAfter 是终态任务在默认列表里保留的时长：超过 24 小时的默认不显示（data-model 第 8 节）。
const TerminalHideAfter = 24 * time.Hour

// TaskFilter 是任务列表的筛选条件。
type TaskFilter struct {
	State    model.TaskState
	Priority model.TaskPriority
	AgentID  *int64
	// Cwd 按工作目录精确匹配。
	Cwd string
	// Active 只看非终态的任务。
	Active bool
	// IncludeOld 包含 24 小时前的终态任务。
	IncludeOld     bool
	Page, PageSize int
}

func (f *TaskFilter) normalize() {
	if f.PageSize < 1 {
		f.PageSize = 50
	}
	if f.PageSize > 500 {
		f.PageSize = 500
	}
	if f.Page < 1 {
		f.Page = 1
	}
}

// where 生成筛选条件。now 用来判断终态任务是否已超过保留期。
func (f *TaskFilter) where(now int64) (string, []any) {
	var conds []string
	var args []any
	if f.State != "" {
		conds = append(conds, "state = ?")
		args = append(args, f.State)
	}
	if f.Priority != "" {
		conds = append(conds, "priority = ?")
		args = append(args, f.Priority)
	}
	if f.AgentID != nil {
		conds = append(conds, "agent_id = ?")
		args = append(args, *f.AgentID)
	}
	if f.Cwd != "" {
		conds = append(conds, "cwd = ?")
		args = append(args, f.Cwd)
	}
	if f.Active {
		conds = append(conds, "state NOT IN ('done', 'failed', 'cancelled')")
	}
	if !f.IncludeOld && f.State == "" {
		// 默认排除 24 小时前的终态；指定了状态时按状态来，不再按时间裁剪
		cutoff := now - TerminalHideAfter.Milliseconds()
		conds = append(conds, "(state NOT IN ('done', 'failed', 'cancelled') OR state_since >= ?)")
		args = append(args, cutoff)
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// ListTasks 返回任务列表与总数。排序：非终态在前，按（优先级降序，queued_at 升序）；其后终态按进入终态的时间倒序。
// 有效优先级依赖 lowMaxWaitMs，由调用方在排序后自行处理挑选；这里只做列表展示用的粗排序。
func (s *Store) ListTasks(ctx context.Context, f TaskFilter) ([]*model.Task, int, error) {
	f.normalize()
	where, args := f.where(s.Now())
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM tasks"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+taskColumns+" FROM tasks"+where+
		` ORDER BY CASE WHEN state IN ('done', 'failed', 'cancelled') THEN 1 ELSE 0 END,
		CASE priority WHEN 'high' THEN 3 WHEN 'medium' THEN 2 ELSE 1 END DESC, queued_at, state_since DESC, id`,
		append(args, f.PageSize, (f.Page-1)*f.PageSize)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*model.Task
	for rows.Next() {
		t := &model.Task{}
		if err := scanTask(rows, t); err != nil {
			return nil, 0, err
		}
		out = append(out, t)
	}
	return out, total, rows.Err()
}

// PickableTasks 返回全部 queued 的任务，按（queued_at 升序）排列，供调度器挑选时现算有效优先级。
func (s *Store) PickableTasks(ctx context.Context) ([]*model.Task, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+taskColumns+
		" FROM tasks WHERE state = 'queued' ORDER BY queued_at, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Task
	for rows.Next() {
		t := &model.Task{}
		if err := scanTask(rows, t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ActiveTasks 返回全部非终态的任务（让路重算的输入）。
func (s *Store) ActiveTasks(ctx context.Context) ([]*model.Task, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+taskColumns+
		" FROM tasks WHERE state NOT IN ('done', 'failed', 'cancelled') ORDER BY queued_at, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Task
	for rows.Next() {
		t := &model.Task{}
		if err := scanTask(rows, t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// TasksInCwd 返回在某个工作目录下非终态的任务（workdirExclusive 时用来判断目录是否被占用）。
func (s *Store) TasksInCwd(ctx context.Context, cwd string) ([]*model.Task, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+taskColumns+
		" FROM tasks WHERE cwd = ? AND state NOT IN ('done', 'failed', 'cancelled') ORDER BY id", cwd)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Task
	for rows.Next() {
		t := &model.Task{}
		if err := scanTask(rows, t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// WaitingQuotaDue 返回 next_retry_at 已到的 waiting_quota 任务。
func (s *Store) WaitingQuotaDue(ctx context.Context, now int64) ([]*model.Task, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+taskColumns+
		" FROM tasks WHERE state = 'waiting_quota' AND next_retry_at <= ? ORDER BY next_retry_at, id", now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Task
	for rows.Next() {
		t := &model.Task{}
		if err := scanTask(rows, t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// QuotaWaitExpired 返回 wait_quota_ms 已达到上限的 waiting_quota 任务。
func (s *Store) QuotaWaitExpired(ctx context.Context, maxMS, now int64) ([]*model.Task, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+taskColumns+
		` FROM tasks WHERE state = 'waiting_quota' AND wait_quota_ms + (MAX(?, state_since) - state_since) >= ? ORDER BY id`, now, maxMS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Task
	for rows.Next() {
		t := &model.Task{}
		if err := scanTask(rows, t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
