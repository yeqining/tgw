package scheduler

// 人工决定（006 契约第 12 节，T507）的调度器用例。

import (
	"context"
	"testing"

	"tgw/internal/model"
	"tgw/internal/workerproto"
)

// TestManagedRestrictStopsRunningGenerationAsPause：收紧权限时在途的这一代按暂停停止（契约 12.6）。
// 宿主收到的 cancel 帧是 paused（宿主的词表里没有 restricted），任务停在已暂停，策略版本加 1。
func TestManagedRestrictStopsRunningGenerationAsPause(t *testing.T) {
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			hostSession(t, h, startOf(t, h), "sess-r")
		case workerproto.TypeInput:
			h.say(t, workerproto.TypeProgress, &workerproto.ProgressBody{Kind: workerproto.ProgressWait, Summary: "等待模型", Cursor: 0})
		}
	})
	ctx := context.Background()
	task := f.submitManaged("在跑")
	h := f.host(0)
	waitHost(t, func() bool {
		for _, fr := range h.sent() {
			if fr.Type == workerproto.TypeInput {
				return true
			}
		}
		return false
	}, "宿主收到指令")
	snap, err := f.sched.ExecutionSnapshot(ctx, task.ID)
	if err != nil || snap == nil {
		t.Fatalf("读快照失败：%v", err)
	}
	if snap.PolicyVersion != 1 {
		t.Fatalf("提交后的策略版本应为 1：%+v", snap)
	}
	out, err := f.sched.RestrictExecution(ctx, task.ID, model.ExecutionRestrict{
		Round: snap.Round, Version: snap.Version, RequestID: "restrict-1",
		Execution: &model.ExecutionPolicy{ReadRoots: []string{"."}, WriteRoots: []string{}, CreateRoots: []string{},
			ModifyRoots: []string{}, RequiredFiles: []model.RequiredFile{}, DebugCheckIDs: []string{}},
	})
	if err != nil {
		t.Fatalf("收紧权限失败：%v", err)
	}
	waitHost(t, func() bool { return f.task(task.ID).State == model.TaskPaused }, "任务暂停")
	var cancel *workerproto.CancelBody
	for _, fr := range h.sent() {
		if fr.Type == workerproto.TypeCancel {
			cancel = &workerproto.CancelBody{}
			if err := workerproto.DecodeBody(fr, cancel); err != nil {
				t.Fatal(err)
			}
		}
	}
	if cancel == nil || cancel.Reason != workerproto.CancelPaused {
		t.Errorf("收紧权限应发出 cancel{paused}：%+v", cancel)
	}
	if out == nil || out.PolicyVersion != 2 {
		t.Errorf("收紧后快照的策略版本应为 2：%+v", out)
	}
	wr, _ := f.st.LatestWorkerRunTx(ctx, nil, task.ID)
	if wr == nil || wr.StopIntent != stopRestrict || wr.SettleState == model.WorkerSettleAborted {
		t.Errorf("运行记录应记下停止意图 %s 并守约收尾：%+v", stopRestrict, wr)
	}
}
