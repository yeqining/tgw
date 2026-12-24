package scheduler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tgw/internal/model"
	"tgw/internal/workerproto"
)

func waitingDecision(t *testing.T, f *managedFixture, id int64, action string) (string, model.ExecutionDecision) {
	t.Helper()
	snap, err := f.sched.ExecutionSnapshot(context.Background(), id)
	if err != nil || snap == nil || len(snap.Pending) != 1 {
		t.Fatalf("待办快照异常 %v %+v", err, snap)
	}
	p := snap.Pending[0]
	return p.InteractionID, model.ExecutionDecision{Action: action, Round: snap.Round, Version: snap.Version, RequestID: "first", ExpectedDigest: p.ExpectedDigest, AcceptedActiveMs: p.ActiveLowerBound}
}

func TestManagedDecisionRejectEquivalent(t *testing.T) {
	const session = "deny-session"
	c := callCreate(1, "out/x.txt", "x")
	first := toolHost(t, &toolTrace{}, session, []toolCall{c})
	tr := &toolTrace{}
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		if fr.Generation == 1 {
			first(h, fr)
			return
		}
		switch fr.Type {
		case workerproto.TypeStart:
			hostReady(t, h)
			sendApproval(t, h, session, c)
		case workerproto.TypeDecision:
			var d workerproto.DecisionBody
			if err := workerproto.DecodeBody(fr, &d); err != nil {
				t.Error(err)
			}
			tr.addDecision(d)
			if d.SDKInteractionID == c.sdkID {
				sendApproval(t, h, session, callCreate(2, "out/X.txt", "x"))
			} else {
				hostEnd(t, h, startOf(t, h), session, workerproto.EndCompleted, 0)
			}
		}
	})
	task := submitWithPolicy(t, f, "拒绝重试", f.workdir(), nil)
	f.waitState("拒绝重试", model.TaskPaused)
	ix, req := waitingDecision(t, f, task.ID, model.DecisionDeny)
	if _, err := f.sched.DecideExecution(context.Background(), task.ID, ix, req); err != nil {
		t.Fatal(err)
	}
	f.waitState("拒绝重试", model.TaskDone)
	if n, _ := tr.counts(); n != 2 || tr.decision(0).Action != "deny" || tr.decision(1).Action != "deny" || bindingAt(t, f, task.ID).UsedTool != 0 {
		t.Fatal("拒绝后的等价操作没有直接拒绝")
	}
}

// SDK 交互号相同，问题或选项已经变化时不能把旧回答发给新问题。
// 原中断消失时清除尚未投递的密文，取消后不能再答复。
func TestManagedDecisionAnswerExpires(t *testing.T) {
	for _, kind := range []string{"question", "options", "gone", "cancel"} {
		t.Run(kind, func(t *testing.T) {
			const session = "answer-expiry"
			ask := func(h *fakeHost, changed bool) {
				q := workerproto.InteractionBody{RequestID: "question", SessionID: session, TurnID: "turn", SDKInteractionID: "sdk-q", Kind: workerproto.InteractionQuestion, Question: "如何生成？", Options: []string{"表格", "列表"}}
				if changed && kind == "question" {
					q.Question = "如何展示？"
				}
				if changed && kind == "options" {
					q.Options[1] = "段落"
				}
				h.say(t, workerproto.TypeInteraction, &q)
			}
			f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
				st := startOf(t, h)
				switch fr.Type {
				case workerproto.TypeStart:
					hostReady(t, h)
					if fr.Generation == 1 {
						hostSession(t, h, st, session)
					} else if kind == "gone" {
						hostEnd(t, h, st, session, workerproto.EndCompleted, 0)
					} else {
						ask(h, true)
					}
				case workerproto.TypeInput:
					ask(h, false)
				case workerproto.TypeDecision:
					var d workerproto.DecisionBody
					if err := workerproto.DecodeBody(fr, &d); err != nil {
						t.Error(err)
					}
					if d.Action != "suspend" || d.Answer != "" {
						t.Error("不能向已变化的中断发送回答")
					}
					hostEnd(t, h, st, session, workerproto.EndInterrupted, 0)
				}
			})
			task := f.submitManaged("答复过期")
			f.waitState("答复过期", model.TaskPaused)
			ctx := context.Background()
			id, req := waitingDecision(t, f, task.ID, model.DecisionAnswer)
			req.Answer = "表格"
			if kind == "cancel" {
				if _, err := f.sched.Cancel(ctx, task.ID); err != nil {
					t.Fatal(err)
				}
				if _, err := f.sched.DecideExecution(ctx, task.ID, id, req); err == nil {
					t.Fatal("已经取消的任务仍接受回答")
				}
				if ix := toolInteraction(t, f, task.ID, "sdk-q"); ix.ExpireReason != model.ExpireCancelled || f.hostCount() != 1 {
					t.Fatal("取消未作废待办")
				}
				return
			}
			if _, err := f.sched.DecideExecution(ctx, task.ID, id, req); err != nil {
				t.Fatal(err)
			}
			f.host(1)
			if kind == "gone" {
				f.waitState("答复过期", model.TaskDone)
			} else {
				f.waitState("答复过期", model.TaskPaused)
			}
			ix := toolInteraction(t, f, task.ID, "sdk-q")
			if ix.AnswerEnc != "" {
				t.Fatal("作废后仍保留密文")
			}
			if kind == "gone" {
				if ix.ExpireReason != model.ExpireGone || ix.Delivered {
					t.Fatal("原中断消失后未作废")
				}
			} else {
				snap, err := f.sched.ExecutionSnapshot(ctx, task.ID)
				if err != nil || len(snap.Pending) != 1 || snap.Version <= req.Version || ix.Decision != model.InteractSuspend {
					t.Fatal("变更后没有重新挂起")
				}
				if (kind == "question" && snap.Pending[0].Question != "如何展示？") || (kind == "options" && snap.Pending[0].Options[1] != "段落") {
					t.Fatal("新待办仍展示旧问题或选项")
				}
			}
		})
	}
}

func TestManagedDecisionOppositeRequests(t *testing.T) {
	ctx := context.Background()
	const session = "sess-race"
	call := callCreate(1, "out/x.txt", "x")
	first := toolHost(t, &toolTrace{}, session, []toolCall{call})
	f := newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
		if startOf(t, h).Mode == workerproto.ModeNew {
			first(h, fr)
			return
		}
		if fr.Type == workerproto.TypeStart {
			hostReady(t, h)
		}
	})
	task := submitWithPolicy(t, f, "相反决定", f.workdir(), nil)
	f.waitState("相反决定", model.TaskPaused)
	ix, req := waitingDecision(t, f, task.ID, model.DecisionApproveOnce)
	ch := make(chan error, 2)
	for _, a := range []string{model.DecisionApproveOnce, model.DecisionDeny} {
		go func(r model.ExecutionDecision, action string) {
			r.Action, r.RequestID = action, action
			_, err := f.sched.DecideExecution(ctx, task.ID, ix, r)
			ch <- err
		}(req, a)
	}
	success := 0
	for range 2 {
		err := <-ch
		if err == nil {
			success++
			continue
		}
		var e *model.ExecutionError
		if !errors.As(err, &e) || e.Code != "version_conflict" {
			t.Fatal(err)
		}
	}
	if success != 1 {
		t.Fatalf("生效 %d 次", success)
	}
	f.host(1)
	if f.hostCount() != 2 {
		t.Fatal("重复启动")
	}
}

// 用真实预扣和写意图构造进程在写入前后丢失回执的现场。第二代重发原调用键。
func TestManagedDecisionReplayKeptWrite(t *testing.T) {
	for _, state := range []string{"before", "after", "conflict"} {
		t.Run(state, func(t *testing.T) {
			const session = "kept"
			ctx := context.Background()
			c := callCreate(1, "out/x.txt", "x")
			var f *managedFixture
			var wd, auth string
			var second workerproto.ToolResultBody
			f = newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
				st := startOf(t, h)
				switch fr.Type {
				case workerproto.TypeStart:
					hostReady(t, h)
					if fr.Generation == 1 {
						hostSession(t, h, st, session)
					}
				case workerproto.TypeInput:
					if fr.Generation == 1 {
						sendApproval(t, h, session, c)
					} else {
						sendToolRequest(t, h, session, c, auth)
					}
				case workerproto.TypeDecision:
					var d workerproto.DecisionBody
					if err := workerproto.DecodeBody(fr, &d); err != nil {
						t.Error(err)
					}
					auth = d.AuthorizationID
					sendToolRequest(t, h, session, c, auth)
				case workerproto.TypeToolResult:
					if fr.Generation == 1 {
						acts := toolActions(t, f, taskIDOfStart(t, h))
						if len(acts) != 1 || acts[0].Status != model.ActionConfirmed {
							t.Errorf("缺少首轮写入回执")
							return
						}
						a := acts[0]
						a.Status, a.AfterDigest = model.ActionRunning, ""
						if err := f.st.SaveWorkerActionTx(ctx, nil, a); err != nil {
							t.Error(err)
						}
						switch state {
						case "before":
							if err := os.Remove(filepath.Join(wd, "out", "x.txt")); err != nil {
								t.Error(err)
							}
						case "conflict":
							writeWorkFile(t, wd, "out/x.txt", "other")
						}
					} else if err := workerproto.DecodeBody(fr, &second); err != nil {
						t.Error(err)
					}
					hostEnd(t, h, st, session, workerproto.EndCompleted, 0)
				}
			})
			wd = f.workdir()
			task := submitWithPolicy(t, f, "写入重放", wd, policyOf(nil, []string{"out"}, []string{"out"}, nil))
			f.waitState("写入重放", model.TaskPaused)
			id, req := waitingDecision(t, f, task.ID, model.DecisionReconcile)
			req.Resolution = model.ResolutionKeep
			if _, err := f.sched.DecideExecution(ctx, task.ID, id, req); err != nil {
				t.Fatal(err)
			}
			f.host(1)
			want, content := model.TaskDone, "x"
			if state == "conflict" {
				want, content = model.TaskPaused, "other"
			}
			f.waitState("写入重放", want)
			acts := toolActions(t, f, task.ID)
			if len(acts) != 1 || countReservations(t, f, task.ID) != 1 || bindingAt(t, f, task.ID).UsedTool != 1 || readWorkFile(t, wd, "out/x.txt") != content {
				t.Fatal("重放重复扣费、更改了外部文件或重复登记")
			}
			if state == "conflict" {
				if second.Result.Code != "conflict" || acts[0].Status != model.ActionFailed {
					t.Fatalf("未返回冲突 %+v", second)
				}
			} else if !second.Result.OK || acts[0].Status != model.ActionConfirmed {
				t.Fatalf("未确认回执 %+v", second)
			}
		})
	}
}

func TestManagedDecisionReconcileModes(t *testing.T) {
	for _, resolution := range []string{model.ResolutionKeep, model.ResolutionReplan} {
		t.Run(resolution, func(t *testing.T) {
			const session = "before"
			var f *managedFixture
			var text string
			f = newManaged(t, func(h *fakeHost, fr workerproto.Frame) {
				st := startOf(t, h)
				switch fr.Type {
				case workerproto.TypeStart:
					hostReady(t, h)
					if st.Mode == workerproto.ModeNew {
						sid := session
						if fr.Generation > 1 {
							sid = "second"
						}
						hostSession(t, h, st, sid)
					}
				case workerproto.TypeInput:
					if fr.Generation == 1 {
						leaveRunningWrite(t, f, taskIDOfStart(t, h), session)
						hostEnd(t, h, st, session, workerproto.EndCompleted, 0)
					} else {
						var input workerproto.InputBody
						if err := workerproto.DecodeBody(fr, &input); err != nil {
							t.Error(err)
						}
						text = input.Text
						sid := session
						if st.Mode == workerproto.ModeNew {
							sid = "second"
						}
						hostEnd(t, h, st, sid, workerproto.EndCompleted, 0)
					}
				}
			})
			wd := f.workdir()
			task := submitWithPolicy(t, f, "现场核对", wd, nil)
			f.waitState("现场核对", model.TaskPaused)
			ix, req := waitingDecision(t, f, task.ID, model.DecisionReconcile)
			req.Resolution = resolution
			if resolution == model.ResolutionReplan {
				req.RemainingGoal = "只写缺少的部分"
			}
			ctx := context.Background()
			writeWorkFile(t, wd, "out/x.txt", "x")
			if _, err := f.sched.DecideExecution(ctx, task.ID, ix, req); err == nil {
				t.Fatal("过期现场不能确认")
			}
			_, fresh := waitingDecision(t, f, task.ID, model.DecisionReconcile)
			req.ExpectedDigest = fresh.ExpectedDigest
			if _, err := f.sched.DecideExecution(ctx, task.ID, ix, req); err != nil {
				t.Fatal(err)
			}
			f.waitState("现场核对", model.TaskDone)
			st := startOf(t, f.host(1))
			b := bindingAt(t, f, task.ID)
			if b.ReplanGoal != "" || b.Attempt != 1 || b.BudgetModel != 32 {
				t.Fatal("错误的续作预算或目标")
			}
			acts := toolActions(t, f, task.ID)
			if len(acts) != 1 || acts[0].Reconciled != resolution {
				t.Fatalf("核对记录错误 %+v", acts)
			}
			if resolution == model.ResolutionReplan {
				if st.Mode != workerproto.ModeNew || st.SessionID != "" || !strings.Contains(text, req.RemainingGoal) || acts[0].Status != model.ActionUnknown {
					t.Fatalf("未重新规划 %+v %s", st, text)
				}
			} else if st.Mode != workerproto.ModeContinue || !strings.Contains(text, "out/x.txt") || acts[0].Status != model.ActionConfirmed {
				t.Fatalf("没有核实进度 %+v %s", st, text)
			}
		})
	}
}
