package scheduler

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"tgw/internal/acceptance"
	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workertools"
)

// ResolvePlan 把提交时选中的预设固定下来，任务和草稿不能携带可执行程序定义。
func ResolvePlan(p *model.AcceptancePlan, c model.AcceptanceConfig) ([]model.CheckPreset, error) {
	if p == nil {
		return nil, model.Invalid("请选择验收方式，或在项目设置中配置默认方案")
	}
	if p.Mode != "auto" && p.Mode != "manual" && p.Mode != "both" {
		return nil, model.Invalid("验收方式无效")
	}
	if len(p.Criteria) > 50 || len(p.CheckIDs) > 20 {
		return nil, model.Invalid("每项任务最多 50 条人工标准和 20 项检查")
	}
	if p.Mode != "auto" && len(p.Criteria) == 0 {
		return nil, model.Invalid("请填写人工验收标准")
	}
	if p.Mode != "manual" && len(p.CheckIDs) == 0 {
		return nil, model.Invalid("请选择自动检查预设")
	}
	if p.Mode == "manual" && len(p.CheckIDs) > 0 || p.Mode == "auto" && len(p.Criteria) > 0 {
		return nil, model.Invalid("所选条件与验收方式不一致")
	}
	for i, s := range p.Criteria {
		s = strings.TrimSpace(s)
		if len(s) == 0 || len(s) > 4096 {
			return nil, model.Invalid("人工标准不能为空或过长")
		}
		p.Criteria[i] = model.MaskKeyInText(s)
	}
	byID := map[string]model.CheckPreset{}
	for _, v := range c.Presets {
		if !v.Disabled {
			byID[v.ID] = v
		}
	}
	checks := []model.CheckPreset{}
	for _, id := range p.CheckIDs {
		check, ok := byID[id]
		if !ok {
			return nil, model.Invalid("所选预设不存在、已停用或重复，请重新选择")
		}
		delete(byID, id)
		checks = append(checks, check)
	}
	return checks, nil
}

func (s *Scheduler) prepareAcceptance(ctx context.Context, in store.TaskInput, proj *model.Project) (store.TaskInput, error) {
	var config model.AcceptanceConfig
	var err error
	if proj != nil {
		config, err = s.store.AcceptanceConfig(ctx, proj.ID)
		if err != nil {
			return in, err
		}
	}
	if in.Acceptance == nil {
		if config.DefaultPlan == nil && !in.RequireAcceptance {
			return in, nil
		}
		in.Acceptance = config.DefaultPlan
		in.AcceptanceSource = "project"
	} else if in.AcceptanceSource == "" {
		in.AcceptanceSource = "task"
	}
	checks, err := ResolvePlan(in.Acceptance, config)
	if err != nil {
		return in, err
	}
	if len(checks) > 0 {
		if proj == nil || !sameDirectory(in.Cwd, proj.Cwd) {
			return in, model.Invalid("自动检查必须在预设所属项目的根目录执行")
		}
	}
	in.Checks = checks
	// 受管任务的正式验收锁定程序与固定文件（契约 11.5）：程序固定成唯一的绝对路径并记摘要，冻结定义里的
	// 程序换成锁定的路径；验收前再核对。既有 agent 的任务不变。
	if in.Execution != nil {
		for i := range in.Checks {
			lock, err := workertools.LockCheck(in.Cwd, in.Checks[i])
			if err != nil {
				return in, model.Invalid("检查预设 %q 无法锁定程序与固定文件：%v", in.Checks[i].ID, err)
			}
			in.Checks[i].Program = lock.Program
			in.CheckLocks = append(in.CheckLocks, *lock)
		}
	}
	if len(in.Acceptance.Criteria) > 0 {
		in.FullPrompt += "\n\n交付验收标准：\n- " + strings.Join(in.Acceptance.Criteria, "\n- ")
	}
	return in, nil
}
func sameDirectory(a, b string) bool {
	x, e := os.Stat(a)
	if e != nil {
		return false
	}
	y, e := os.Stat(b)
	return e == nil && os.SameFile(x, y)
}

type decision struct {
	model.AcceptanceAction
	action, hash, digest string
	delivery             model.Delivery
}

// 确认前在调用 goroutine 读取交付摘要，循环只处理证据版本核对和写入。
func (s *Scheduler) Decide(ctx context.Context, id int64, action string, req model.AcceptanceAction) (*model.Task, error) {
	if req.RequestID == "" || len(req.RequestID) > 128 || len(req.Reason) > 8192 {
		return nil, model.Invalid("请求编号不能为空，编号或说明不能过长")
	}
	req.Reason = model.MaskKeyInText(strings.TrimSpace(req.Reason))
	body, _ := json.Marshal(req)
	d := decision{AcceptanceAction: req, action: action, hash: fmt.Sprintf("%x", sha256.Sum256(append(body, action...)))}
	if action == "approve" || action == "review" || action == "rerun" || action == "redeliver" || action == "rework" {
		if replay, err := s.store.AcceptanceReplay(ctx, id, req.RequestID, d.hash); err != nil {
			return nil, err
		} else if replay {
			return s.store.GetTask(ctx, id)
		}
		t, err := s.store.GetTask(ctx, id)
		if err != nil {
			return nil, err
		}
		if t.State != model.TaskDone {
			return nil, store.ErrAcceptanceConflict
		}
		a, err := s.store.Acceptance(ctx, id)
		if err != nil {
			return nil, err
		}
		if a == nil || a.Version != req.Version {
			return nil, store.ErrAcceptanceConflict
		}
		if a.ExecutionRound != 0 || action == "approve" || action == "review" {
			d.digest, d.delivery, err = s.deliveryFingerprint(ctx, t, a.Delivery, action == "redeliver")
			if err != nil {
				if a.ExecutionRound != 0 {
					return nil, fmt.Errorf("%w，%v", store.ErrAcceptanceConflict, err)
				}
				return nil, model.Invalid("无法核对交付版本，请检查目录后重新交付")
			}
		}
	}
	return s.call(ctx, event{kind: evAcceptance, taskID: id, arg: d})
}

func (s *Scheduler) decide(id int64, d decision) (*model.Task, error) {
	ctx := context.Background()
	t, err := s.store.GetTask(ctx, id)
	if err != nil {
		return nil, err
	}
	replay, err := s.store.AcceptanceReplay(ctx, id, d.RequestID, d.hash)
	if err != nil || replay {
		return t, err
	}
	a, err := s.store.Acceptance(ctx, id)
	if err != nil {
		return nil, err
	}
	if t.State != model.TaskDone || a == nil || a.Version != d.Version {
		return nil, store.ErrAcceptanceConflict
	}
	issue := a.Status == "error" || a.Status == "failed" || a.Status == "rejected"
	switch d.action {
	case "approve", "review":
		if a.Digest == "" || d.digest != a.Digest {
			return nil, fmt.Errorf("%w，文件已变更，请重新交付", store.ErrAcceptanceConflict)
		}
		if d.action == "review" {
			if a.Status != "rejected" {
				return nil, store.ErrAcceptanceConflict
			}
			a.Status = "reviewing"
			a.Reason = "重新复核：" + a.Reason
		} else {
			if a.Status != "reviewing" || a.Plan.Mode == "auto" {
				return nil, store.ErrAcceptanceConflict
			}
			seen := map[int]bool{}
			for _, i := range d.Checked {
				if i < 0 || i >= len(a.Plan.Criteria) || seen[i] {
					return nil, model.Invalid("核对项无效")
				}
				seen[i] = true
			}
			if len(seen) == 0 || len(seen) != len(a.Plan.Criteria) {
				return nil, model.Invalid("请逐条核对所有验收标准")
			}
			if a.Plan.Mode == "both" && !allPassed(a) {
				return nil, store.ErrAcceptanceConflict
			}
			a.Status = "passed"
			a.Reason = "已逐项确认通过"
		}
	case "reject":
		if a.Status != "reviewing" {
			return nil, store.ErrAcceptanceConflict
		}
		if d.Reason == "" {
			return nil, model.Invalid("请填写退回原因")
		}
		a.Status = "rejected"
		a.Reason = d.Reason
	case "rerun":
		if !issue || a.Plan.Mode == "manual" {
			return nil, store.ErrAcceptanceConflict
		}
		if a.Digest == "" {
			return nil, model.Invalid("缺少可复核的交付版本，请重新交付")
		}
		if a.ExecutionRound != 0 && d.digest != a.Digest {
			return nil, fmt.Errorf("%w，文件已变更，请重新交付", store.ErrAcceptanceConflict)
		}
		a.Status = "checking"
		a.Results = []model.CheckResult{}
		a.Reason = "正在重跑检查"
	case "redeliver", "rework":
		if !issue && !(a.Status == "reviewing" && d.action == "redeliver") {
			return nil, store.ErrAcceptanceConflict
		}
		if d.action == "rework" {
			if a.ExecutionRound != 0 && (a.Digest == "" || a.Digest != d.digest) {
				return nil, fmt.Errorf("%w，返工基线已变化，请核对并重新交付", store.ErrAcceptanceConflict)
			}
			a.Status = "pending"
			for _, r := range a.Results {
				if r.Status != "passed" {
					a.Reason += "\n" + r.Name + "：" + r.Summary
				}
			}
			if d.Reason != "" {
				a.Reason += "\n补充说明：" + d.Reason
			}
			a.RunID = ""
		} else {
			a.Status = "checking"
			a.Reason = "重新登记交付版本"
		}
		a.Round++
		a.Results = []model.CheckResult{}
		a.Digest = ""
		if d.action == "redeliver" && a.ExecutionRound != 0 {
			if d.delivery.ExecutionRound != a.ExecutionRound || d.delivery.DeliverySource != "external" || d.digest == "" {
				return nil, store.ErrAcceptanceConflict
			}
			a.Delivery = d.delivery
			a.RunID = ""
			a.Digest = d.digest
		}
	default:
		return nil, model.Invalid("不支持的验收操作")
	}
	if err := s.persistDecision(t, a, d.RequestID, d.hash); err != nil {
		return nil, err
	}
	if a.Status == "checking" {
		s.startChecks(t, a)
	}
	return s.store.GetTask(ctx, id)
}

func allPassed(a *model.Acceptance) bool {
	if len(a.Results) == 0 || len(a.Results) != len(a.Plan.CheckIDs) {
		return false
	}
	for i, r := range a.Results {
		if r.ID != a.Plan.CheckIDs[i] || r.Status != "passed" {
			return false
		}
	}
	return true
}
func (s *Scheduler) persistDecision(t *model.Task, a *model.Acceptance, key, hash string) error {
	ctx := context.Background()
	err := s.store.InTx(ctx, func(tx *sql.Tx) error {
		if a.Status == "pending" && a.ExecutionRound != 0 {
			if err := s.beginManagedReworkTx(ctx, tx, t.ID, a); err != nil {
				return err
			}
		}
		return s.store.SaveAcceptanceTx(ctx, tx, t.ID, a, key, hash)
	})
	if err != nil {
		return err
	}
	if a.Status == "pending" {
		s.recordSpecBaseline(t)
	}
	if a.Status == "passed" {
		ex := finishExtra{}
		if runs, e := s.store.ListRuns(ctx, t.ID); e == nil && len(runs) > 0 {
			ex.tail = runs[len(runs)-1].OutputTail
		}
		ex.tokens.In = t.InputTokens
		ex.tokens.Out = t.OutputTokens
		s.archiveMemory(t, model.TaskDone, "", ex)
	}
	s.notify(t.ID)
	return nil
}

// 检查在独立工作协程中执行。并发上限不占 agent 执行位，结果送回唯一的调度循环。
type checkReport struct {
	task     *model.Task
	evidence model.Acceptance
}

func (s *Scheduler) startChecks(t *model.Task, a *model.Acceptance) {
	if s.shuttingDown {
		return
	}
	report := checkReport{task: t, evidence: *a}
	s.checking[t.ID] = t.Cwd
	s.checkWG.Add(1)
	go func() {
		defer s.checkWG.Done()
		select {
		case s.checkSlots <- struct{}{}:
		case <-s.checkCtx.Done():
			return
		}
		defer func() { <-s.checkSlots }()
		s.collectEvidence(s.checkCtx, t, &report.evidence)
		if s.checkCtx.Err() == nil {
			_ = s.enqueue(event{kind: evEvidence, taskID: t.ID, arg: report})
		}
	}()
}

func (s *Scheduler) collectEvidence(ctx context.Context, t *model.Task, a *model.Acceptance) {
	a.Status = "error"
	digest, _, err := s.deliveryFingerprint(ctx, t, a.Delivery, false)
	if err != nil {
		a.Reason = err.Error()
		return
	}
	if a.Digest != "" && a.Digest != digest {
		a.Reason = "交付内容已变化，请重新交付"
		return
	}
	a.Digest = digest
	if a.Plan.Mode != "manual" {
		checks, err := s.store.AcceptanceChecks(ctx, t.ID)
		if err != nil || len(checks) == 0 || t.ProjectID == nil {
			a.Reason = "无法读取已冻结的检查定义"
			return
		}
		proj, err := s.store.GetProject(ctx, *t.ProjectID)
		if err != nil || !sameDirectory(t.Cwd, proj.Cwd) {
			a.Reason = "项目目录已变更或不可用"
			return
		}
		cfg, err := s.store.AcceptanceConfig(ctx, proj.ID)
		if err != nil {
			a.Reason = "无法核对检查预设"
			return
		}
		if _, err = ResolvePlan(&a.Plan, cfg); err != nil {
			a.Reason = "检查预设已停用或移除"
			return
		}
		// 受管任务：提交时锁定的程序与固定文件必须原样（契约 11.5）。被替换就不运行，记检查异常。
		locks, err := s.store.AcceptanceLocks(ctx, t.ID)
		if err != nil {
			a.Reason = "无法读取检查的锁定记录"
			return
		}
		for _, lock := range locks {
			if reason := workertools.VerifyCheckLock(t.Cwd, lock); reason != "" {
				a.Reason = "检查异常：" + lock.ID + "：" + reason
				return
			}
		}
		a.Results, err = acceptance.Run(ctx, t.Cwd, a.Digest, checks)
		if err != nil {
			a.Reason = err.Error()
			return
		}
		if !allPassed(a) {
			a.Status = "failed"
			a.Reason = "自动检查未通过"
			for _, r := range a.Results {
				if r.Status == "error" {
					a.Status = "error"
					a.Reason = "检查未能正常完成"
					break
				}
			}
			return
		}
		if after, _, err := s.deliveryFingerprint(ctx, t, a.Delivery, false); err != nil || after != a.Digest {
			a.Reason = "交付内容在验收时发生变化，请重新交付"
			return
		}
	}
	if a.Plan.Mode == "auto" {
		a.Status = "passed"
		a.Reason = "全部自动检查通过"
	} else {
		a.Status = "reviewing"
		a.Reason = "请逐条核对并确认"
	}
}

func (s *Scheduler) finishChecks(report checkReport) {
	t := report.task
	delete(s.checking, t.ID)
	if err := s.persistDecision(t, &report.evidence, "", ""); err != nil {
		slogErr("保存验收结果失败", "task", t.ID, "err", err)
	}
}
