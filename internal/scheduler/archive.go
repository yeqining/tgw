package scheduler

import (
	"context"
	"errors"
	"os"
	"strings"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workspace"
)

// 本文件是 v0.3 一次执行结束后的善后（specs/003-project-workspace spec.md）：
//   - FR-227：普通任务到达终态时归档项目记忆（脱敏由 workspace.ArchiveTask 负责，FR-228）；
//   - FR-210：规范生成/修订任务结束后回调规范会话的状态；
//   - FR-231：清掉这次执行的运行目录（只剩空壳时）。
//
// 这些都在收尾事务成功之后做，并且失败只记日志：任务状态已经落库，不能因为写记忆文件失败
// 而让一个已完成的任务看起来没完成。

// afterRun 在收尾事务提交后调用。next 是任务最终进入的状态，reason 是写进事件的说明。
func (s *Scheduler) afterRun(t *model.Task, run *model.TaskRun, next model.TaskState, reason string, ex finishExtra) {
	s.removeRunDir(ex.runDir)
	if next.Terminal() && !ex.pendingAcceptance {
		s.archiveMemory(t, next, reason, ex)
	}
	if t.TaskKind == model.TaskKindSpecGen || t.TaskKind == model.TaskKindSpecRevise {
		// 受管任务的成功回调已在收尾事务内登记，不能再按修改时间猜目录。
		if ex.managed == nil || next != model.TaskDone {
			s.callbackSpec(t, run, next, reason, ex.sessionID)
		}
	}
}

// removeRunDir 删除运行目录：agent 没往里写东西时它就是个空壳，留着只会占目录项。
// 非空时不动——里面的缓存文件交给 .tmp 清理按占用统计与回收（FR-224、FR-225）。
func (s *Scheduler) removeRunDir(dir string) {
	if dir == "" {
		return
	}
	if err := os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		// 目录非空（agent 写过临时文件）是常态，不是错误
		return
	}
}

// archiveMemory 把到达终态的普通任务归档为项目记忆（FR-227）。
// spec_gen / spec_revise 是 TGW 自己发起的内部任务，不是使用者的开发任务，不归档。
// 没有设置工作区布局（兼容模式）时不归档。
func (s *Scheduler) archiveMemory(t *model.Task, next model.TaskState, reason string, ex finishExtra) {
	if s.opts.Layout == nil || t.TaskKind != model.TaskKindNormal {
		return
	}
	uuid := ""
	if t.ProjectID != nil {
		p, err := s.store.GetProject(context.Background(), *t.ProjectID)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				slogErr("读取项目失败，任务记忆落在 _unassigned", "task", t.ID, "err", err)
			}
		} else {
			uuid = p.UUID
		}
	}
	in := workspace.ArchiveInput{
		TaskID:        t.ID,
		Title:         t.Title,
		State:         string(next),
		UserPrompt:    t.UserPrompt,
		SpecPath:      deref(t.SpecPath),
		FailureReason: reason,
		InputTokens:   ex.tokens.In,
		OutputTokens:  ex.tokens.Out,
		OutputTail:    ex.tail,
		FinishedAt:    s.clock.Now(),
	}
	if next == model.TaskDone {
		// 完成不是失败：不把「agent 报告完成」写进记忆的原因行
		in.FailureReason = ""
	}
	if err := workspace.ArchiveTask(s.opts.Layout, uuid, in); err != nil {
		slogErr("归档任务记忆失败", "task", t.ID, "err", err)
	}
}

// callbackSpec 是规范生成/修订任务的回调（FR-210）：
//
//   - done → 找到这次写出的 spec.md，规范会话进入 reviewing，记录规范目录与会话标识；
//   - failed / cancelled → 规范会话标记 failed 并带原因（取消也标记：否则它会永远停在 generating）；
//   - 回排队（还有自动重试机会）→ 什么也不做，等最终结果。
func (s *Scheduler) callbackSpec(t *model.Task, run *model.TaskRun, next model.TaskState, reason, sessionID string) {
	ctx := context.Background()
	done, err := s.store.SpecByGenTask(ctx, t.ID)
	if errors.Is(err, store.ErrNotFound) && t.SpecSessionID != nil {
		// 极快结束的规范任务可能在接口写入 gen_task_id 之前就触发回调：用任务自带的 spec_session_id 兜底
		if sp, spErr := s.store.GetSpec(ctx, *t.SpecSessionID); spErr == nil {
			if p, pErr := s.store.GetProject(ctx, sp.ProjectID); pErr == nil {
				done, err = &store.SpecGenTaskDone{Spec: sp, Project: p}, nil
			}
		}
	}
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			slogErr("读取规范会话失败", "task", t.ID, "err", err)
		}
		return
	}
	switch next {
	case model.TaskDone:
		specPath := locateSpec(done, run)
		if specPath == "" {
			s.setSpecFailed(done.Spec.ID, "任务已结束，但没有在项目的 specs/ 下找到 spec.md")
			return
		}
		sid := sessionID
		if sid == "" {
			sid = deref(t.SessionID)
		}
		if err := s.store.SetSpecGenerated(ctx, done.Spec.ID, specPath, sid, &t.ID); err != nil {
			slogErr("更新规范会话状态失败", "spec", done.Spec.ID, "err", err)
		}
	case model.TaskFailed:
		s.setSpecFailed(done.Spec.ID, "任务失败："+reason)
	case model.TaskCancelled:
		s.setSpecFailed(done.Spec.ID, "任务已取消")
	}
}

func (s *Scheduler) setSpecFailed(specID int64, reason string) {
	reason = model.MaskKeyInText(reason)
	if err := s.store.SetSpecFailed(context.Background(), specID, reason); err != nil {
		slogErr("更新规范会话状态失败", "spec", specID, "err", err)
	}
}

// locateSpec 找到这次执行写出的 spec.md 的绝对路径（FR-210「记录规范目录」）。
//
// 修订任务（规范会话已记录 SpecDir）只认那个目录：修订只改自己目录下的文件（FR-212）。
// 生成任务在项目的全部规范目录里找：优先取本次执行期间被写过（修改时间不早于执行开始）的
// spec.md 里最新的那份；没有这样的文件时取编号最大的目录（规范目录按编号递增命名，新的最大）。
// 都找不到返回空串。
func locateSpec(done *store.SpecGenTaskDone, run *model.TaskRun) string {
	info, err := workspace.InspectProjectDir(done.Project.Cwd)
	if err != nil || len(info.Specs) == 0 {
		return ""
	}
	candidates := info.Specs
	if done.Spec.SpecDir != "" {
		candidates = nil
		for _, f := range info.Specs {
			if strings.EqualFold(f.Dir, done.Spec.SpecDir) {
				candidates = append(candidates, f)
			}
		}
		if len(candidates) == 0 {
			return ""
		}
	}
	var best string
	var bestMT int64
	for _, f := range candidates {
		st, err := os.Stat(f.SpecPath)
		if err != nil || st.ModTime().UnixMilli() < run.StartedAt {
			continue
		}
		if mt := st.ModTime().UnixMilli(); mt > bestMT {
			best, bestMT = f.SpecPath, mt
		}
	}
	if best != "" {
		return best
	}
	return candidates[len(candidates)-1].SpecPath
}
