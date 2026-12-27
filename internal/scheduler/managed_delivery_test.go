package scheduler

import (
	"context"
	"testing"

	"tgw/internal/model"
	"tgw/internal/workerproto"
)

// 最后一次写入吻合，也不能掩盖两次回执之间出现的外部版本。
func TestManagedBrokenReceiptChain(t *testing.T) {
	f := baselineFile{Path: "out/a", Change: model.ChangeCreate}
	first := &model.WorkerAction{Target: f.Path, Change: model.ChangeCreate, BeforeDigest: "absent", ExpectedDigest: sha256hex("one"), AfterDigest: sha256hex("one")}
	last := &model.WorkerAction{Target: f.Path, Change: model.ChangeModify, BeforeDigest: sha256hex("other"), ExpectedDigest: sha256hex("two"), AfterDigest: sha256hex("two")}
	if a := inspectArtifact(f, []*model.WorkerAction{first, last}, last.AfterDigest); a.Status != "changed" {
		t.Fatalf("回执断链却放行 %+v", a)
	}
}

func TestManagedRequiredDelivery(t *testing.T) {
	const path = "docs/a.md"
	roots := []string{"docs"}
	create := callCreate(1, path, "one")
	patch := callPatch(2, path, sha256hex("one"), "one", "two")
	for _, tc := range []struct {
		name, change string
		exists       bool
		calls        []toolCall
		replace      bool
		want         model.TaskState
		status       string
	}{
		{"只报完成", model.ChangeCreate, false, nil, false, model.TaskFailed, "missing"},
		{"照旧", model.ChangeModify, true, nil, false, model.TaskFailed, "unfulfilled"},
		{"空交付", model.ChangeCreate, false, []toolCall{callCreate(1, path, "")}, false, model.TaskFailed, "unfulfilled"},
		{"新建后修改", model.ChangeCreate, false, []toolCall{create, patch}, false, model.TaskDone, "delivered"},
		{"按基线新建", model.ChangeEither, false, []toolCall{create}, false, model.TaskDone, "delivered"},
		{"按基线修改", model.ChangeEither, true, []toolCall{patch}, false, model.TaskDone, "delivered"},
		{"修改后还原", model.ChangeModify, true, []toolCall{patch, callPatch(3, path, sha256hex("two"), "two", "one")}, false, model.TaskFailed, "unfulfilled"},
		{"修改不能替代新建", model.ChangeCreate, true, []toolCall{patch}, false, model.TaskFailed, "unfulfilled"},
		{"新建不能替代修改", model.ChangeModify, false, []toolCall{create}, false, model.TaskFailed, "unfulfilled"},
		{"无回执外部写入", model.ChangeCreate, false, nil, true, model.TaskPaused, "changed"},
		{"回执后被替换", model.ChangeCreate, false, []toolCall{create}, true, model.TaskPaused, "changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var wd string
			script := toolHost(t, &toolTrace{}, "sess-1", tc.calls)
			f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
				if fr.Generation > 1 {
					// 自动续作沿用前一代游标，宿主再次报告完成但不再写文件。
					start := startOf(t, h)
					switch fr.Type {
					case workerproto.TypeStart:
						hostReady(t, h)
					case workerproto.TypeInput:
						hostEnd(t, h, start, "sess-1", workerproto.EndCompleted, 0)
					}
					return
				}
				if tc.replace && (fr.Type == workerproto.TypeToolResult || len(tc.calls) == 0 && fr.Type == workerproto.TypeInput) {
					writeWorkFile(t, wd, path, "other")
				}
				script(h, fr)
			})
			wd = f.workdir()
			if tc.exists {
				writeWorkFile(t, wd, path, "one")
			}
			p := policyOf(nil, roots, roots, roots)
			p.RequiredFiles = []model.RequiredFile{{Path: path, Change: tc.change}}
			task := submitWithPolicy(t, f, tc.name, wd, p)
			got := f.waitTask(tc.name, func(g *model.Task) bool { return g.State.Terminal() || g.State == model.TaskPaused }, "收尾")
			snap, err := f.sched.ExecutionSnapshot(context.Background(), task.ID)
			if err != nil || snap == nil || len(snap.Artifacts) != 1 {
				t.Fatalf("快照 %+v，错误 %v", snap, err)
			}
			wantRuns := 1
			if tc.want == model.TaskFailed {
				wantRuns = 2
			}
			runs := f.runs(task.ID)
			if got.State != tc.want || len(runs) != wantRuns || snap.Artifacts[0].Status != tc.status || tc.want == model.TaskPaused && snap.WaitReason != model.WaitReconcile {
				for _, e := range workerEventsOf(t, f, task.ID) {
					t.Log(e.Summary)
				}
				t.Fatalf("状态 %s，运行 %d 次，等待 %q，交付 %+v，期望 %s / %d / %s", got.State, len(runs), snap.WaitReason, snap.Artifacts, tc.want, wantRuns, tc.status)
			}
		})
	}
}
