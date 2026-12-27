package scheduler

import (
	"context"
	"testing"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workerproto"
)

// 同一任务已经进入下一代时，旧执行的完成消息不能结束新一代，也不能重复结算。
func TestManagedLateFinishCannotSettleNextGeneration(t *testing.T) {
	ctx := context.Background()
	f := newManaged(t, waitingScript(t))
	task := f.submitManaged("忽略迟到收尾")
	id := task.ID
	waitHost(t, func() bool { return hostSeen(f.host(0), workerproto.TypeInput) }, "第一代收到指令")
	runs, err := f.st.ListRuns(ctx, id)
	if err != nil || len(runs) != 1 || runs[0].FinishedAt != nil {
		t.Fatalf("第一代执行缺失 %v %+v", err, runs)
	}
	first := runs[0] // 保留尚未结束时的旧副本，必须按库中的 run_id 判重。
	if _, err := f.sched.Pause(ctx, id); err != nil {
		t.Fatal(err)
	}
	f.waitState("忽略迟到收尾", model.TaskPaused)
	if _, err := f.sched.Resume(ctx, id); err != nil {
		t.Fatal(err)
	}
	waitHost(t, func() bool { return f.hostCount() == 2 && hostSeen(f.host(1), workerproto.TypeInput) }, "第二代收到指令")
	// 停掉事件循环，保持第二代尚未裁决的现场，串行注入旧消息。
	crashManaged(t, f)
	before, notices := f.task(id), f.notifyCount(id)
	if before.State != model.TaskRunning {
		t.Fatal("第二代未运行")
	}
	f.sched.conclude(task, first, verdict{EndReason: model.RunSuccess}, finishExtra{tokens: store.TokenSum{In: 50, Out: 10}})
	after := f.task(id)
	if after.State != model.TaskRunning || after.InputTokens != before.InputTokens || after.OutputTokens != before.OutputTokens || f.notifyCount(id) != notices {
		t.Fatalf("旧收尾影响新执行：状态 %s 用量 %d/%d 通知增量 %d", after.State, after.InputTokens, after.OutputTokens, f.notifyCount(id)-notices)
	}
	runs, err = f.st.ListRuns(ctx, id)
	if err != nil || len(runs) != 2 || runs[0].EndReason != model.RunPaused || runs[1].FinishedAt != nil {
		t.Fatalf("两代执行记录有误 %v %+v", err, runs)
	}
}
