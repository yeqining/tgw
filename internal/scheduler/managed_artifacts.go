package scheduler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"

	"tgw/internal/acceptance"
	"tgw/internal/agent"
	"tgw/internal/model"
	"tgw/internal/workertools"
)

// deliveryFingerprint 在调用方或验收协程里执行。外部重交须显式登记，不能复用上次执行号。
func (s *Scheduler) deliveryFingerprint(ctx context.Context, t *model.Task, d model.Delivery, external bool) (string, model.Delivery, error) {
	if d.ExecutionRound == 0 {
		digest, err := acceptance.Fingerprint(ctx, t.Cwd)
		return digest, d, err
	}
	b, err := s.store.GetWorkerBindingTx(ctx, nil, t.ID, d.ExecutionRound)
	if err != nil || b == nil || b.RootIdentity == "" {
		return "", d, fmt.Errorf("无法核对交付绑定")
	}
	p, err := managedPolicy(b)
	if err != nil || len(d.Artifacts) != len(p.RequiredFiles) {
		return "", d, fmt.Errorf("交付清单与冻结策略不符")
	}
	eng, err := workertools.Open(t.Cwd, s.managedExcludeDirs())
	if err != nil {
		return "", d, fmt.Errorf("无法打开交付工作根")
	}
	defer eng.Close()
	if err := eng.CheckIdentity(b.RootIdentity); err != nil {
		return "", d, err
	}
	files := make([]acceptance.ListEntry, 0, len(d.Artifacts))
	if external {
		d.DeliverySource = "external"
		d.Artifacts = append([]model.ExecutionArtifact(nil), d.Artifacts...)
	}
	for i, rf := range p.RequiredFiles {
		a := &d.Artifacts[i]
		if a.Path != rf.Path || a.Change != rf.Change || a.Status != "delivered" {
			return "", d, fmt.Errorf("必交文件清单不符：%s", rf.Path)
		}
		if external {
			exists, after, err := eng.Baseline(rf.Path)
			if err != nil || !exists || after == emptyTextDigest {
				return "", d, fmt.Errorf("外部交付缺少非空可读文件：%s", rf.Path)
			}
			a.Before, a.After, a.Source = a.After, after, "external"
		}
		files = append(files, acceptance.ListEntry{Path: rf.Path, Digest: a.After})
	}
	digest, err := acceptance.FingerprintWithFiles(ctx, t.Cwd, files)
	if err != nil {
		return "", d, err
	}
	if err := eng.CheckIdentity(b.RootIdentity); err != nil {
		return "", d, err
	}
	return digest, d, nil
}

// 只在终帧、退出和工具裁决均通过后核验必交物。读取磁盘不持有收尾事务。
func (s *Scheduler) verifyManagedDelivery(ctx context.Context, task *model.Task, round int, v managedVerdict) managedVerdict {
	b, err := s.store.GetWorkerBindingTx(ctx, nil, task.ID, round)
	if err != nil || b == nil {
		return reconcile("无法读取本轮交付绑定")
	}
	artifacts, err := s.executionArtifacts(ctx, task, b)
	if err != nil {
		return reconcile(err.Error())
	}
	for _, a := range artifacts {
		switch a.Status {
		case "delivered":
		case "missing", "unfulfilled":
			if v.EndReason == model.RunSuccess {
				v.detail = fmt.Sprintf("必交文件 %s 未满足 %s 要求（%s）", a.Path, a.Change, a.Status)
				v.verdict = verdict{EndReason: model.RunAgentFailed, Failed: true, Outcome: agent.Failed, Reason: v.detail}
			}
		default:
			// 某一文件缺交也不能遮住其他文件上未确认的变更。
			return reconcile("必交文件来源或当前版本无法核实：" + a.Path)
		}
	}
	if v.EndReason == model.RunSuccess {
		v.delivery = model.Delivery{ExecutionRound: round, DeliverySource: "engine", Artifacts: artifacts}
	}
	return v
}

// executionArtifacts 让快照与成功收尾使用相同的基线、写回执和受管文本读取规则。
func (s *Scheduler) executionArtifacts(ctx context.Context, task *model.Task, b *model.WorkerBinding) ([]model.ExecutionArtifact, error) {
	p, err := managedPolicy(b)
	if err != nil {
		return nil, err
	}
	out := make([]model.ExecutionArtifact, 0, len(p.RequiredFiles))
	if len(p.RequiredFiles) == 0 {
		return out, nil
	}
	var base struct {
		RootIdentity string         `json:"rootIdentity"`
		Files        []baselineFile `json:"files"`
	}
	if b.RootIdentity == "" || json.Unmarshal([]byte(b.Baseline), &base) != nil || base.RootIdentity != b.RootIdentity || len(base.Files) != len(p.RequiredFiles) {
		return nil, fmt.Errorf("必交文件基线不完整")
	}
	actions, err := s.store.ListWorkerActionsTx(ctx, nil, task.ID, b.ExecutionRound, model.ActionConfirmed)
	if err != nil {
		return nil, fmt.Errorf("无法读取本轮写回执")
	}
	eng, err := workertools.Open(task.Cwd, s.managedExcludeDirs())
	if err != nil {
		return nil, fmt.Errorf("无法打开交付工作根")
	}
	defer eng.Close()
	if err := eng.CheckIdentity(b.RootIdentity); err != nil {
		return nil, err
	}
	for i, rf := range p.RequiredFiles {
		f := base.Files[i]
		if f.Path != rf.Path || f.Change != rf.Change || f.Existed != (f.Digest != "") {
			return nil, fmt.Errorf("必交文件与冻结基线不符：%s", rf.Path)
		}
		exists, after, err := eng.Baseline(f.Path)
		if err == nil && !exists {
			after = "absent"
		}
		out = append(out, inspectArtifact(f, actions, after))
	}
	return out, eng.CheckIdentity(b.RootIdentity)
}

var emptyTextDigest = fmt.Sprintf("%x", sha256.Sum256(nil))

// after 为空串表示文件无法安全读取，absent 表示路径不存在。
func inspectArtifact(f baselineFile, actions []*model.WorkerAction, after string) model.ExecutionArtifact {
	a := model.ExecutionArtifact{Path: f.Path, Change: f.Change, Before: "absent", After: after, Source: "none", Status: "changed"}
	if f.Existed {
		a.Before = f.Digest
	}
	expected := a.Before
	for _, w := range actions {
		samePath := w.Target == f.Path || runtime.GOOS == "windows" && strings.EqualFold(w.Target, f.Path)
		if !w.WriteAction() || !samePath {
			continue
		}
		a.Source = "engine"
		if w.BeforeDigest != expected || (w.Change == model.ChangeCreate) != (expected == "absent") || w.AfterDigest == "" || w.AfterDigest != w.ExpectedDigest {
			return a
		}
		expected = w.AfterDigest
	}
	if after == "" || after != expected {
		if a.Source == "none" && after != "" {
			a.Source = "external"
		}
		return a
	}
	switch {
	case after == "absent":
		a.Status = "missing"
	case after == emptyTextDigest || after == a.Before || f.Change == model.ChangeCreate && f.Existed || f.Change == model.ChangeModify && !f.Existed:
		a.Status = "unfulfilled"
	default:
		a.Status = "delivered"
	}
	return a
}
