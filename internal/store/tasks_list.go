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
// 状态、优先级、agent 各有两种写法：单值（State/Priority/AgentID）与多值（States/Priorities/AgentIDs，
// 对应接口上可重复的查询参数）。两者都给时取并集；多值为空数组表示「这一项不筛选」。
type TaskFilter struct {
	State    model.TaskState
	Priority model.TaskPriority
	AgentID  *int64
	// States、Priorities、AgentIDs 是可重复的取值（contracts/dashboard-api.md 第 1.3 节）。
	States     []model.TaskState
	Priorities []model.TaskPriority
	AgentIDs   []int64
	// Cwd 按工作目录精确匹配。
	Cwd string
	// Q 对标题与工作目录做子串匹配（大小写不敏感，按英文ASCII比较）。
	Q string
	// Active 只看非终态的任务。
	Active bool
	// IncludeOld 包含 24 小时前的终态任务。
	IncludeOld bool
	// LowMaxWaitMS 是计算有效优先级用的（低优先级等待超过它按中优先级排序）；0 表示不提升。
	LowMaxWaitMS   int64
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
	if f.State != "" {
		f.States = append(f.States, f.State)
	}
	if f.Priority != "" {
		f.Priorities = append(f.Priorities, f.Priority)
	}
	if f.AgentID != nil {
		f.AgentIDs = append(f.AgentIDs, *f.AgentID)
	}
}

// where 生成筛选条件。now 用来判断终态任务是否已超过保留期。
func (f *TaskFilter) where(now int64) (string, []any) {
	var conds []string
	var args []any
	if len(f.States) > 0 {
		conds = append(conds, "state IN ("+placeholders(len(f.States))+")")
		for _, st := range f.States {
			args = append(args, st)
		}
	}
	if len(f.Priorities) > 0 {
		conds = append(conds, "priority IN ("+placeholders(len(f.Priorities))+")")
		for _, p := range f.Priorities {
			args = append(args, p)
		}
	}
	if len(f.AgentIDs) > 0 {
		conds = append(conds, "agent_id IN ("+placeholders(len(f.AgentIDs))+")")
		for _, id := range f.AgentIDs {
			args = append(args, id)
		}
	}
	if f.Cwd != "" {
		conds = append(conds, "cwd = ?")
		args = append(args, f.Cwd)
	}
	if f.Q != "" {
		// LIKE 的通配符按字面处理：使用者的关键字里可能有 % 或 _
		pat := "%" + escapeLike(strings.ToLower(f.Q)) + "%"
		conds = append(conds, "(LOWER(title) LIKE ? ESCAPE '\\' OR LOWER(cwd) LIKE ? ESCAPE '\\')")
		args = append(args, pat, pat)
	}
	if f.Active {
		conds = append(conds, "state NOT IN ('done', 'failed', 'cancelled')")
	}
	// 默认排除 24 小时前的终态。按状态筛选时不按时间裁剪（使用者明确点了「已完成」这一列，
	// 想看的就是全部已完成的）；只有不带任何状态条件的列表才隐藏它们。
	if !f.IncludeOld && len(f.States) == 0 {
		cutoff := now - TerminalHideAfter.Milliseconds()
		conds = append(conds, "(state NOT IN ('done', 'failed', 'cancelled') OR state_since >= ?)")
		args = append(args, cutoff)
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// escapeLike 转义 LIKE 的通配符与转义符本身。
func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "%", `\%`)
	return strings.ReplaceAll(s, "_", `\_`)
}

// effRankSQL 是「有效优先级」在 SQL 里的表示（data-model.md 3.2 节）：low 且在排队上连续等待
// （不含让路）超过 lowMaxWaitMs 时按 medium 计。lowMaxWaitMs ≤ 0 时就是原始优先级。
// 排序必须在数据库里做：列表是分页的，取回一页之后再排会跨页错位。
func effRankSQL(lowMaxWaitMS int64) string {
	base := "CASE priority WHEN 'high' THEN 3 WHEN 'medium' THEN 2 ELSE 1 END"
	if lowMaxWaitMS <= 0 {
		return base
	}
	return "CASE WHEN priority = 'low' AND (? - queued_at - yield_ms_since_queue) > ? THEN 2 ELSE " + base + " END"
}

// ListTasks 返回任务列表与总数。排序（contracts/dashboard-api.md 第 1.3 节）：非终态在前，
// 按（有效优先级降序，queued_at 升序）；其后终态任务按进入终态的时间倒序。
// 调度器挑选时另用 PickableTasks 现算有效优先级，不依赖这里的排序。
func (s *Store) ListTasks(ctx context.Context, f TaskFilter) ([]*model.Task, int, error) {
	f.normalize()
	where, args := f.where(s.Now())
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM tasks"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	orderArgs := []any{}
	if f.LowMaxWaitMS > 0 {
		orderArgs = append(orderArgs, s.Now(), f.LowMaxWaitMS)
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+taskColumns+" FROM tasks"+where+
		" ORDER BY CASE WHEN state IN ('done', 'failed', 'cancelled') THEN 1 ELSE 0 END, "+
		effRankSQL(f.LowMaxWaitMS)+" DESC, queued_at, state_since DESC, id LIMIT ? OFFSET ?",
		append(append(append([]any{}, args...), orderArgs...), f.PageSize, (f.Page-1)*f.PageSize)...)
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

// RecentCwds 返回最近使用过的工作目录（contracts/dashboard-api.md 第 4 节）：出现过非终态任务、
// 或近 30 天内提交过的任务的 cwd，按最近使用降序，最多 limit 个（接口固定取 20）。
func (s *Store) RecentCwds(ctx context.Context, limit int, now int64) ([]string, error) {
	if limit < 1 {
		limit = 1
	}
	cutoff := now - 30*24*time.Hour.Milliseconds()
	rows, err := s.db.QueryContext(ctx, `SELECT cwd, MAX(created_at) AS last FROM tasks
		WHERE state NOT IN ('done', 'failed', 'cancelled') OR created_at >= ?
		GROUP BY cwd ORDER BY last DESC, cwd LIMIT ?`, cutoff, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var cwd string
		var last int64
		if err := rows.Scan(&cwd, &last); err != nil {
			return nil, err
		}
		out = append(out, cwd)
	}
	return out, rows.Err()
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
