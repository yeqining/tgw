package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"tgw/internal/model"
)

var ErrAcceptanceConflict = errors.New("验收状态或版本已变化，请刷新后重试")

// 只编码由基本值组成的内部记录，不能用于编码任意输入。
func acceptanceJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func (s *Store) AcceptanceConfig(ctx context.Context, id int64) (model.AcceptanceConfig, error) {
	var raw string
	c := model.AcceptanceConfig{Presets: []model.CheckPreset{}}
	err := s.db.QueryRowContext(ctx, "SELECT config FROM project_acceptance WHERE project_id=?", id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	err = json.Unmarshal([]byte(raw), &c)
	return c, err
}

func (s *Store) PutAcceptanceConfig(ctx context.Context, id int64, c model.AcceptanceConfig) (model.AcceptanceConfig, error) {
	prior := c.Version
	c.Version++
	var r sql.Result
	var err error
	if prior == 0 {
		r, err = s.db.ExecContext(ctx, "INSERT INTO project_acceptance(project_id,version,config) VALUES(?,?,?) ON CONFLICT DO NOTHING", id, c.Version, acceptanceJSON(c))
	} else {
		r, err = s.db.ExecContext(ctx, "UPDATE project_acceptance SET version=?,config=? WHERE project_id=? AND version=?", c.Version, acceptanceJSON(c), id, prior)
	}
	if err != nil {
		return c, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return c, ErrAcceptanceConflict
	}
	return c, nil
}

// 预设定义独立于可返回看板的验收快照，防止任务详情泄露程序参数。
func insertAcceptance(ctx context.Context, tx *sql.Tx, id, now int64, in *TaskInput) error {
	if in.Acceptance == nil {
		if in.RequireAcceptance {
			return model.Invalid("请选择验收方式")
		}
		return nil
	}
	a := model.Acceptance{Plan: *in.Acceptance, Source: in.AcceptanceSource, Round: 1, Status: "pending", Version: 1, At: now, Results: []model.CheckResult{}}
	raw := acceptanceJSON(a)
	// locks 是受管任务提交时锁定的检查事实（契约 11.5）；既有 agent 的任务没有，存空数组。
	locks := in.CheckLocks
	if locks == nil {
		locks = []model.CheckLock{}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO task_acceptance(task_id,status,version,snapshot,checks,locks) VALUES(?,?,?,?,?,?)",
		id, a.Status, 1, raw, acceptanceJSON(in.Checks), acceptanceJSON(locks)); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO acceptance_history(task_id,version,snapshot) VALUES(?,?,?)", id, 1, raw)
	return err
}

func (s *Store) Acceptance(ctx context.Context, id int64) (*model.Acceptance, error) {
	return readAcceptance(s.db.QueryRowContext(ctx, "SELECT snapshot FROM task_acceptance WHERE task_id=?", id))
}

func readAcceptance(row rowScanner) (*model.Acceptance, error) {
	var a model.Acceptance
	var raw string
	if err := row.Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return nil, err
	}
	return &a, nil
}
func (s *Store) AcceptanceChecks(ctx context.Context, id int64) ([]model.CheckPreset, error) {
	var raw string
	if err := s.db.QueryRowContext(ctx, "SELECT checks FROM task_acceptance WHERE task_id=?", id).Scan(&raw); err != nil {
		return nil, err
	}
	var checks []model.CheckPreset
	err := json.Unmarshal([]byte(raw), &checks)
	return checks, err
}

// AcceptanceLocks 读任务提交时锁定的检查事实（受管任务才有，契约 11.5）。没有验收记录时报不到行。
func (s *Store) AcceptanceLocks(ctx context.Context, id int64) ([]model.CheckLock, error) {
	var raw string
	if err := s.db.QueryRowContext(ctx, "SELECT locks FROM task_acceptance WHERE task_id=?", id).Scan(&raw); err != nil {
		return nil, err
	}
	if strings.TrimSpace(raw) == "" {
		// 015 之前受理的验收记录、既有 agent 的任务：没有锁定事实。
		return nil, nil
	}
	var locks []model.CheckLock
	err := json.Unmarshal([]byte(raw), &locks)
	return locks, err
}

func (s *Store) AcceptanceHistory(ctx context.Context, id int64) ([]*model.Acceptance, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT snapshot FROM acceptance_history WHERE task_id=? ORDER BY version", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*model.Acceptance{}
	for rows.Next() {
		a, err := readAcceptance(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) AcceptanceReplay(ctx context.Context, id int64, key, hash string) (bool, error) {
	var saved string
	err := s.db.QueryRowContext(ctx, "SELECT request_hash FROM acceptance_history WHERE task_id=? AND request_id=?", id, key).Scan(&saved)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if saved != hash {
		return false, ErrAcceptanceConflict
	}
	return true, nil
}

// 只有调度器能调用。版本比较、证据、解锁时的公平性起点及返工入队共用事务。
func (s *Store) SaveAcceptanceTx(ctx context.Context, tx *sql.Tx, id int64, a *model.Acceptance, key, hash string) error {
	prev := a.Version
	a.Version++
	a.At = s.Now()
	raw := acceptanceJSON(a)
	r, err := tx.ExecContext(ctx, "UPDATE task_acceptance SET version=?,status=?,snapshot=? WHERE task_id=? AND version=?", a.Version, a.Status, raw, id, prev)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return ErrAcceptanceConflict
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO acceptance_history(task_id,version,snapshot,request_id,request_hash) VALUES(?,?,?,NULLIF(?,''),?)", id, a.Version, raw, key, hash)
	if err != nil {
		return err
	}
	if a.Status == "passed" {
		_, err = tx.ExecContext(ctx, `UPDATE tasks SET queued_at=?,yield_ms_since_queue=0 WHERE id IN
 (SELECT task_id FROM task_dependencies WHERE prerequisite=?) AND NOT `+blockedSQL, a.At, id)
	}
	if a.Status == "pending" {
		reason := "验收返工：" + a.Reason
		r, err = tx.ExecContext(ctx, `UPDATE tasks SET state='queued',queued_at=?,state_since=?,auto_retry_count=0,
 yield_ms_since_queue=0, failure_reason=NULL, full_prompt=full_prompt || ? WHERE id=? AND state='done'`, a.At, a.At, "\n\n"+reason, id)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n != 1 {
			return ErrAcceptanceConflict
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO task_events(task_id,at,from_state,to_state,reason,source) VALUES(?,?,'done','queued',?,'user')", id, a.At, reason)
	}
	return err
}

// 在执行成功的收尾事务内登记待检查状态，崩溃时不会把未完成的检查当成通过。
func (s *Store) BeginAcceptanceTx(ctx context.Context, tx *sql.Tx, id int64, runID string, delivery model.Delivery) (*model.Acceptance, error) {
	a, err := readAcceptance(tx.QueryRowContext(ctx, "SELECT snapshot FROM task_acceptance WHERE task_id=?", id))
	if err != nil || a == nil {
		return a, err
	}
	if a.Status != "pending" {
		return nil, ErrAcceptanceConflict
	}
	a.Status = "checking"
	a.RunID = runID
	a.Delivery = delivery
	a.Reason = "正在核对交付版本"
	return a, s.SaveAcceptanceTx(ctx, tx, id, a, "", "")
}

func (s *Store) InterruptChecks(ctx context.Context) error {
	return s.InTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT task_id FROM task_acceptance WHERE status='checking'")
		if err != nil {
			return err
		}
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range ids {
			a, err := readAcceptance(tx.QueryRowContext(ctx, "SELECT snapshot FROM task_acceptance WHERE task_id=?", id))
			if err != nil {
				return err
			}
			a.Status = "error"
			a.Reason = "服务重启，验收中断，请重新核对交付版本"
			if err := s.SaveAcceptanceTx(ctx, tx, id, a, "", ""); err != nil {
				return err
			}
		}
		return nil
	})
}

const blockedSQL = `EXISTS (SELECT 1 FROM task_dependencies dep LEFT JOIN task_acceptance ta ON ta.task_id=dep.prerequisite WHERE dep.task_id=tasks.id AND COALESCE(ta.status,'')<>'passed')`

func (s *Store) BlockedBy(ctx context.Context, id int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT dep.prerequisite FROM task_dependencies dep LEFT JOIN task_acceptance ta ON ta.task_id=dep.prerequisite WHERE dep.task_id=? AND COALESCE(ta.status,'')<>'passed' ORDER BY 1`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func acceptanceFilter(key string) string {
	switch key {
	case "blocked":
		return "state NOT IN ('cancelled','failed','done') AND " + blockedSQL
	case "issues":
		return "id IN (SELECT task_id FROM task_acceptance WHERE status IN ('failed','error','rejected'))"
	case "passed", "reviewing", "checking":
		return "id IN (SELECT task_id FROM task_acceptance WHERE status='" + key + "')"
	}
	return ""
}
