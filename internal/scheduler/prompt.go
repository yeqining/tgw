package scheduler

import (
	"context"
	"database/sql"
	"os"

	"tgw/internal/model"
)

// BuildPrompt 按 data-model.md 第 9 节组装最终发给 agent 的完整提示词（tasks.md T159；spec FR-128 到 FR-130）：
//   - template 里的 {{subagent}} 按 hasSubagent 展开为子 agent 指示或空串（模板里没有占位符时原样保留）；
//   - 对模板与用户任务描述里的对外 Key（sk-tgw-...）做掩码（FR-130、FR-137）；
//   - 按序拼出三段：<模板>、## 任务 <userPrompt>、## 规格文档 <specPath>；noSpec 为真时省略第三段。
//
// 任务受理时调用一次并固定存进 full_prompt；之后修改模板不影响已受理的任务。
func BuildPrompt(template, userPrompt, specPath string, noSpec, hasSubagent bool) string {
	expanded := model.ExpandSubagentPlaceholder(template, hasSubagent)
	return model.BuildFullPrompt(
		model.MaskKeyInText(expanded),
		model.MaskKeyInText(userPrompt),
		specPath,
		noSpec,
	)
}

// recordSpecBaseline 在任务受理时记下规格文档的当前修改时间，作为之后检查是否被修改的基准（US5 场景 9，T161）。
func (s *Scheduler) recordSpecBaseline(t *model.Task) {
	if t == nil || t.NoSpec || t.SpecPath == nil || *t.SpecPath == "" {
		return
	}
	if st, err := os.Stat(*t.SpecPath); err == nil {
		s.specModTime[t.ID] = st.ModTime()
	}
}

// checkSpecModified 比较规格文档当前的修改时间与上次记录的基准（tasks.md T161；US5 场景 9）：
//   - 首次观察到该任务（例如进程重启后）时记录基准，不误报；
//   - 修改时间变化时，在一个事务里写 tasks.spec_modified_at = 现在 并追加不改状态的事件，随后通知看板。
//
// 规格文档被修改或暂时读不到都不会打断任务执行（spec Edge Cases）。
func (s *Scheduler) checkSpecModified(ctx context.Context, t *model.Task) {
	if t == nil || t.NoSpec || t.SpecPath == nil || *t.SpecPath == "" {
		return
	}
	st, err := os.Stat(*t.SpecPath)
	if err != nil {
		return
	}
	mt := st.ModTime()
	prev, seen := s.specModTime[t.ID]
	if !seen {
		s.specModTime[t.ID] = mt
		return
	}
	if mt.Equal(prev) {
		return
	}
	now := s.clock.Now()
	err = s.store.InTx(ctx, func(tx *sql.Tx) error {
		if err := s.store.SetSpecModifiedTx(ctx, tx, t.ID, now); err != nil {
			return err
		}
		return s.store.AddTaskEventTx(ctx, tx, t.ID, "规格文档在执行期间被修改")
	})
	if err != nil {
		slogErr("记录规格文档被修改失败", "task", t.ID, "err", err)
		return
	}
	s.specModTime[t.ID] = mt
	s.notify(t.ID)
}

// forgetSpecBaseline 在任务到达不可重试的终态后清理内存里的修改时间基准。
func (s *Scheduler) forgetSpecBaseline(taskID int64) {
	delete(s.specModTime, taskID)
}
