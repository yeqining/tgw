package integration

// T134：额度不足的判定、等待与恢复的集成测试，对应 spec SC-102 与 SC-104。
//
// 假 agent 是真实进程，额度不足是真实发生的：它经 agent 的 Key 调用进程内的网关，Key 上的阈值把请求挡下，
// 调用记录是 rejected_threshold，fakeagent 见到非 200 就以 1 退出——与真实 Claude Code 被阈值拒绝时的
// 表现一致（research 第 5 节：退出码 1、is_error=true）。调度器的判定只看它自己的调用记录。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/tools/fakeupstream/fakeupstream"
)

// quotaScript 是 SC-102 用的脚本。顺序有讲究：
//
//	session new → remember → recall → call 2 → exit 0
//
// 会话标识必须在调用网关**之前**就写进输出流：第一次执行会被阈值打断（fakeagent 以 1 退出），之后的步骤
// 都不再执行。标识先报出来，调度器才能把它记在任务上，第二次执行才会带 --resume 续接。
//
// "session":"new" 让假 agent 在这一点上与真实 agent 一致：首次执行生成一个新标识，续接时报回传入的那个。
// 所以「第二次执行是不是同一个会话」不取决于脚本，而取决于调度器有没有真的续接——续接不上时，
// 假 agent 拿到的是一个全新的标识，也就找不到第一次执行留下的会话记录（见下）。
//
// 两次执行用的是同一份脚本，靠 remember 的「会话里已有内容就不动」让它们的表现不同：
// 第一次把暗号记进新会话；第二次是续接，remember 不覆盖，recall 答出的是会话里**原有的**内容。
const quotaSecret = "暗号：石榴"

func quotaScript() string {
	return script(
		map[string]any{"session": "new"},
		map[string]any{"remember": quotaSecret},
		map[string]any{"recall": true},
		map[string]any{"call": 2},
		map[string]any{"exit": 0},
	)
}

// sessionDirOf 返回某个任务的假 agent 存放会话记录的目录（agent.Fake.Build 把它设成 <工作目录>/sessions）。
func sessionDirOf(task *model.Task) string {
	return filepath.Join(task.Cwd, "sessions")
}

// overwriteSession 改写某个会话的记录。用来制造「只有之前的会话才知道的信息」。
//
// 会重试几次：执行中的假 agent 可能正握着这个文件（它 remember 的那一刻）。Windows 上两个写入者同时打开
// 同一个文件，后到的会被拒（sharing violation）；那是瞬时的，等一下再写即可。
func overwriteSession(dir, sessionID, text string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, sessionID)
	var err error
	for i := 0; i < 50; i++ { // 最多约 1 秒
		if err = os.WriteFile(path, []byte(text+"\n"), 0o644); err == nil {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return err
}

// reportedSession 从输出里取出假 agent 报出的会话标识：解析每一行 JSON，取 system/init 事件的 session_id
// （与适配器 claudeCodeOutput 取的是同一个字段）。没有则返回空串。
func reportedSession(output string) string {
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var ev struct {
			Type      string `json:"type"`
			Subtype   string `json:"subtype"`
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal([]byte(line), &ev) == nil && ev.Type == "system" && ev.Subtype == "init" {
			return ev.SessionID
		}
	}
	return ""
}

// TestV2QuotaResumesSameSession：SC-102——任务在执行中额度耗尽，进入「等待额度」；到重试时刻后重新开始执行，
// 并且**续接同一个会话**。
//
// 「续接」的证据不靠执行记录上的 resumed 标志，而是靠假 agent 真的答出了「只有之前的会话才知道的信息」：
// 第二次执行启动前，测试把第一次执行留下的会话记录里的暗号换成另一句。续接上了，假 agent recall 出来的
// 就是新那句；没续接上（新会话），它只会把自己 remember 的那句原样答出来。
func TestV2QuotaResumesSameSession(t *testing.T) {
	se := NewSched(t)
	up := se.FakeUpstream("u", fakeupstream.ProtoOpenAI)
	uid := se.AddUpstream("u", up.URL(), model.ProtocolOpenAI, modelFake)
	gid := se.AddGroup(modelFake, Member{Upstream: uid, Model: modelFake})
	agentID := se.AddFakeAgent(gid, FakeAgentOptions{Script: quotaScript()})
	se.SetSchedule(shortIntervals) // 重试间隔 1 分钟
	// agent 的 Key 上限 1 次：第一次执行里第 1 次调用成功、第 2 次被挡下
	se.AddThreshold(onKey(se.agentKeyID(agentID), "agent 1 次", model.WindowSliding, model.HourMS, 1))

	task := se.Submit("quota-resume", model.TaskHigh, agentID)
	waiting := se.WaitState(task.ID, model.TaskWaitingQuota)

	// 第一次执行：额度不足，会话标识已记在任务上（假 agent 在调用网关之前就报了）
	first := se.lastRun(task.ID)
	if first.EndReason != model.RunQuota || first.QuotaKind != model.QuotaKeyThreshold {
		t.Fatalf("第一次执行应为 quota / key_threshold，得到 %s / %s", first.EndReason, first.QuotaKind)
	}
	if derefStr(waiting.SessionID) == "" {
		t.Fatalf("额度不足被打断前，任务应已记下会话标识，得到 %v", waiting.SessionID)
	}
	sessionID := *waiting.SessionID
	if first.Resumed {
		t.Errorf("第一次执行不是续接")
	}
	if waiting.NextRetryAt == nil {
		t.Fatal("应有下次重试时刻")
	}
	entered := waiting.StateSince
	if want := entered + 60_000; *waiting.NextRetryAt != want {
		t.Errorf("下次重试时刻应为进入等待的时刻 + 1 分钟：%d，得到 %d", want, *waiting.NextRetryAt)
	}

	// 「只有之前的会话才知道的信息」：把会话记录里的暗号换掉。假 agent 自己 remember 的是 quotaSecret，
	// 所以第二次执行若答出 replaced，只可能是读到了第一次执行留下的那份记录。
	replaced := "只有之前的会话才知道：枇杷"
	if err := overwriteSession(sessionDirOf(task), sessionID, replaced); err != nil {
		t.Fatal(err)
	}
	// 额度恢复了：把阈值放开（真实场景里是滑动窗口过期）
	se.removeThresholdsOf(se.agentKeyID(agentID))

	// 到重试时刻之前 1 毫秒：不该重新开始
	se.AdvanceDrain(time.Minute - time.Millisecond)
	if got := se.Task(task.ID).State; got != model.TaskWaitingQuota {
		t.Fatalf("重试时刻未到，任务应仍在等待额度，得到 %s", got)
	}
	// 到了：再过 1 毫秒就是「进入等待的时刻 + 间隔」，调度器这一轮就该把它转回排队并启动
	se.AdvanceDrain(time.Millisecond)
	se.WaitState(task.ID, model.TaskDone)

	runs := se.Runs(task.ID)
	if len(runs) != 2 {
		t.Fatalf("应有两条执行记录，得到 %d", len(runs))
	}
	second := runs[1]
	if second.Seq != 2 || !second.Resumed {
		t.Errorf("第二次执行应是续接（resumed），得到 seq=%d resumed=%v", second.Seq, second.Resumed)
	}
	if second.EndReason != model.RunSuccess {
		t.Fatalf("第二次执行应成功，得到 %s", second.EndReason)
	}
	if second.StartedAt < entered+60_000 {
		t.Errorf("第二次执行应在进入等待的时刻 + 间隔之后开始：进入 %d，开始 %d", entered, second.StartedAt)
	}
	// 输出里出现了 replaced——它不在这份脚本里，只可能来自第一次执行留下的会话记录（假 agent 自己 remember 的
	// 那句因为「已记过不覆盖」没有被写回去，所以这里不应该再出现）
	if !containsLine(second.OutputTail, replaced) {
		t.Errorf("续接同一个会话应答出之前会话里记下的信息 %q，输出末尾：\n%s", replaced, second.OutputTail)
	}
	if containsLine(second.OutputTail, quotaSecret) {
		t.Errorf("第二次执行是续接，会话里已有的内容不应被脚本里的 remember 覆盖，输出末尾：\n%s", second.OutputTail)
	}
	// 会话是同一个：任务上的标识前后一致，第二次执行的输出里报的也是它
	if got := se.Task(task.ID); derefStr(got.SessionID) != sessionID {
		t.Errorf("会话标识应保持不变：原为 %q，得到 %v", sessionID, got.SessionID)
	}
	if got := reportedSession(second.OutputTail); got != sessionID {
		t.Errorf("第二次执行报出的应是同一个会话标识 %s，得到 %q；输出末尾：\n%s", sessionID, got, second.OutputTail)
	}
	// 第一次执行 1 个请求到了上游（第二个被挡），第二次执行 2 个都到了
	if n := up.Requests(); n != 3 {
		t.Errorf("假上游应收到 3 个请求（第一次 1 个、第二次 2 个），得到 %d", n)
	}
	// 状态历史：queued → running → waiting_quota → queued → running → done
	var states []model.TaskState
	for _, e := range se.Events(task.ID) {
		states = append(states, e.ToState)
	}
	if got, want := joinStates(states), "queued>running>waiting_quota>queued>running>done"; got != want {
		t.Errorf("状态历史应为 %s，得到 %s", want, got)
	}
}

// TestV2QuotaClassification：SC-104——三种情况各跑 10 次，判定全部正确。
//
//	额度不足 → 任务转「等待额度」，执行记录 quota / key_threshold
//	代码问题（agent 报告失败）→ 先自动重试一次，第二次仍失败转「失败」，而不是「等待额度」
//	agent 进程崩溃（以 137 退出，没有任何调用记录）→ 同前
func TestV2QuotaClassification(t *testing.T) {
	t.Run("额度不足", func(t *testing.T) {
		se, agentID := classifyEnv(t, script(map[string]any{"call": 2}, map[string]any{"exit": 0}), true)
		for i := 0; i < 10; i++ {
			task := se.Submit(fmt.Sprintf("quota-%d", i), model.TaskMedium, agentID)
			got := se.WaitState(task.ID, model.TaskWaitingQuota)
			r := se.lastRun(task.ID)
			if got.State != model.TaskWaitingQuota {
				t.Fatalf("第 %d 次：额度不足应转等待额度，得到 %s", i, got.State)
			}
			if r.EndReason != model.RunQuota || r.QuotaKind != model.QuotaKeyThreshold {
				t.Errorf("第 %d 次：执行记录应为 quota / key_threshold，得到 %s / %s", i, r.EndReason, r.QuotaKind)
			}
			if got.AutoRetryCount != 0 {
				t.Errorf("第 %d 次：额度不足不应消耗自动重试机会，得到 auto_retry_count=%d", i, got.AutoRetryCount)
			}
			if len(se.Runs(task.ID)) != 1 {
				t.Errorf("第 %d 次：应只有一次执行，得到 %d", i, len(se.Runs(task.ID)))
			}
		}
	})

	for _, tc := range []struct {
		name   string
		script string
	}{
		// agent 明确报告失败（is_error=true）并以 1 退出：代码问题、测试不过
		{"代码问题", script(map[string]any{"report": "failed"}, map[string]any{"exit": 1})},
		// 没有完成标志、以 137 退出（被信号杀死的那种退出码）：进程崩溃
		{"进程崩溃", script(map[string]any{"report": "none"}, map[string]any{"exit": 137})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			se, agentID := classifyEnv(t, tc.script, false)
			for i := 0; i < 10; i++ {
				task := se.Submit(fmt.Sprintf("fail-%d", i), model.TaskMedium, agentID)
				got := se.WaitState(task.ID, model.TaskFailed)
				if got.FailureReason == nil || *got.FailureReason == "" {
					t.Errorf("第 %d 次：转失败应写明原因", i)
				}
				runs := se.Runs(task.ID)
				if len(runs) != 2 {
					t.Fatalf("第 %d 次：应执行两次（自动重试一次），得到 %d；原因 %v", i, len(runs), derefStr(got.FailureReason))
				}
				if !runs[1].IsAutoRetry {
					t.Errorf("第 %d 次：第二次执行应标明是自动重试", i)
				}
				for j, r := range runs {
					if r.EndReason != model.RunAgentFailed {
						t.Errorf("第 %d 次的第 %d 条执行应为 agent_failed，得到 %s", i, j+1, r.EndReason)
					}
					if r.QuotaKind != "" {
						t.Errorf("第 %d 次的第 %d 条执行不应有额度细分，得到 %s", i, j+1, r.QuotaKind)
					}
				}
				// 第二次是续接（脚本没报会话标识，所以 resumed 为假是对的——这里只断言它没被当成额度问题）
				if got.AutoRetryCount != 1 {
					t.Errorf("第 %d 次：自动重试机会应用掉，得到 auto_retry_count=%d", i, got.AutoRetryCount)
				}
				// 关键的否定：全程没有进过等待额度
				for _, e := range se.Events(task.ID) {
					if e.ToState == model.TaskWaitingQuota {
						t.Fatalf("第 %d 次：%s 不应进入等待额度，事件 %s（%s）", i, tc.name, e.ToState, e.Reason)
					}
				}
			}
		})
	}
}

// classifyEnv 搭一个带调度器与一个假 agent 的环境；quotaLimit 为真时给 agent 的 Key 挂「上限 1 次」的阈值。
func classifyEnv(t *testing.T, script string, quotaLimit bool) (*SchedEnv, int64) {
	t.Helper()
	se := NewSched(t)
	up := se.FakeUpstream("u", fakeupstream.ProtoOpenAI)
	uid := se.AddUpstream("u", up.URL(), model.ProtocolOpenAI, modelFake)
	gid := se.AddGroup(modelFake, Member{Upstream: uid, Model: modelFake})
	agentID := se.AddFakeAgent(gid, FakeAgentOptions{Script: script})
	se.SetSchedule(shortIntervals)
	if quotaLimit {
		se.AddThreshold(onKey(se.agentKeyID(agentID), "agent 1 次", model.WindowSliding, model.HourMS, 1))
	}
	return se, agentID
}

// removeThresholdsOf 删掉某个 Key 上的全部阈值（模拟额度恢复）。
func (se *SchedEnv) removeThresholdsOf(keyID int64) {
	se.t.Helper()
	ths := se.thresholds()
	for _, th := range ths {
		if th.OwnerType != model.OwnerIssuedKey || th.OwnerID != keyID {
			continue
		}
		r := se.API(http.MethodDelete, fmt.Sprintf("/api/thresholds/%d", th.ID), nil)
		if r.Status != http.StatusNoContent && r.Status != http.StatusOK {
			se.t.Fatalf("删除阈值 %d 失败：status=%d body=%s", th.ID, r.Status, r.Body)
		}
	}
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func derefInt64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}
