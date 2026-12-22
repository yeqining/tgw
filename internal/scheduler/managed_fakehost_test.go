package scheduler

// 受管执行（OpenWorker）测试用的假宿主：实现 taskexec.PipeProcess。调度器这一侧的协议端点、裁决与收尾事务
// 是生产代码；这里只扮演进程与管道。

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"tgw/internal/taskexec"
	"tgw/internal/workerproto"
)

// fakeHost 是假的受管宿主进程。
//
// 调度器往 h 写的帧由读 goroutine 解开，按到达顺序交给脚本（script 是测试给的回调）；
// 脚本用 h.say 往标准输出写帧、用 h.exit 结束进程。没有脚本的宿主只读不写。
type fakeHost struct {
	outR *io.PipeReader
	outW *io.PipeWriter
	inR  *io.PipeReader
	inW  *io.PipeWriter
	done chan struct{}

	mu      sync.Mutex
	stopped bool
	code    int
	terms   int
	stderr  string
	// seq 是宿主自己发出的帧序号（每个方向从 1 连续递增）；runID 与 gen 是这一代运行的身份
	//（从 TGW 发来的第一帧 start 里读到）。
	seq   int
	runID string
	gen   int
	// sessID / subID 是这一代的会话与提交号（宿主发过 session 帧、收到 start 之后才有）。守约的取消终帧
	// 要带它们：TGW 核对终帧的会话，带了别的会话会被拒（那是在测「终帧被拒」，不是「守约收尾」）。
	sessID string
	subID  string
	// decisionSeen 报告宿主已收到 decision 帧（挂起过程中仍在收尾）。
	decisionSeen bool
	received     []workerproto.Frame
	spec         taskexec.PipeSpec
}

// hostScript 是测试给假宿主的脚本：每次收到 TGW 的一帧就调用一次（按到达顺序，在同一个 goroutine 里）。
type hostScript func(h *fakeHost, f workerproto.Frame)

// obedient 让脚本遵守契约里最基本的约定：收到 cancel 就回终帧并退出（cancel.reason 对应的状态；
// timeout 用 failed）。要测试「宿主不守约」的用例不包它。宿主的帧序号要连续，所以 cancel 的终帧
// 经 h.say 编码。
func obedient(next hostScript) hostScript {
	return func(h *fakeHost, f workerproto.Frame) {
		if f.Type == workerproto.TypeCancel {
			var c workerproto.CancelBody
			status, detail := workerproto.EndCancelled, ""
			if workerproto.DecodeBody(f, &c) == nil && c.Reason == workerproto.CancelTimeout {
				status, detail = workerproto.EndFailed, "超过最长运行时长"
			}
			h.pendingEnd(status, detail)
			return
		}
		if next != nil {
			next(h, f)
		}
	}
}

func newFakeHost(spec taskexec.PipeSpec) *fakeHost {
	or, ow := io.Pipe()
	ir, iw := io.Pipe()
	return &fakeHost{outR: or, outW: ow, inR: ir, inW: iw, done: make(chan struct{})}
}

func (h *fakeHost) Stdout() io.Reader     { return h.outR }
func (h *fakeHost) Stderr() io.Reader     { return strings.NewReader("") }
func (h *fakeHost) Done() <-chan struct{} { return h.done }
func (h *fakeHost) PID() int              { return 4242 }
func (h *fakeHost) StderrTail() string    { return h.stderr }
func (h *fakeHost) StdoutOverflow() bool  { return false }
func (h *fakeHost) Stdin() io.Writer      { return h.inW }

// CloseStdin 关闭标准输入的写端（TGW 这一侧不再写）。真实进程里对端会读到 EOF；这里由 pipeProc 负责，
// 假宿主不需要它。
func (h *fakeHost) CloseStdin() { _ = h.inW.Close() }

// Terminate 相当于进程被杀：记一次，以 -1 结束。可重复调用。
func (h *fakeHost) Terminate() {
	h.mu.Lock()
	h.terms++
	h.mu.Unlock()
	h.exit(-1)
}

// Wait 等进程结束并返回退出码。
func (h *fakeHost) Wait() (int, error) {
	<-h.done
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.code, nil
}

// run 起读 goroutine：逐行读 TGW 发来的帧，交给脚本。
func (h *fakeHost) run(t *testing.T, script hostScript) {
	t.Helper()
	go func() {
		br := bufio.NewReader(h.inR)
		for {
			line, err := br.ReadString('\n')
			if len(line) > 0 {
				raw := []byte(strings.TrimRight(line, "\r\n"))
				// 第一帧是 start：宿主从它读到这次运行的身份（runId 与代次），之后才能按它编码。
				// workerproto.Decode 会核对身份，所以这里只用普通 JSON 解析取这两个字段。
				h.mu.Lock()
				if h.runID == "" {
					var env struct {
						RunID        string `json:"runId"`
						Generation   int    `json:"generation"`
						SubmissionID string `json:"submissionId"`
					}
					if json.Unmarshal(raw, &env) == nil && env.RunID != "" {
						h.runID, h.gen = env.RunID, env.Generation
						h.subID = env.SubmissionID
					}
				}
				h.mu.Unlock()
				if h.runID != "" {
					if f, derr := workerproto.Decode(raw, h.runID, h.gen); derr == nil {
						h.mu.Lock()
						h.received = append(h.received, f)
						h.mu.Unlock()
						if script != nil {
							script(h, f)
						}
					}
				}
			}
			if err != nil {
				return
			}
		}
	}()
}

// say 往标准输出写一帧（宿主 → TGW）。发 session 帧时记下会话：守约的取消终帧要带它。
func (h *fakeHost) say(t *testing.T, typ string, body any) {
	t.Helper()
	if sb, ok := body.(*workerproto.SessionBody); ok && typ == workerproto.TypeSession {
		h.mu.Lock()
		h.sessID = sb.SessionID
		h.mu.Unlock()
	}
	line, err := workerproto.Encode(h.runID, h.gen, h.nextSeq(), typ, body)
	if err != nil {
		t.Errorf("假宿主编码 %s 帧失败：%v", typ, err)
		return
	}
	if _, err := io.WriteString(h.outW, string(line)+"\n"); err != nil {
		return // 管道已关（TGW 那一侧不再读）
	}
}

// sayRaw 往标准输出写一行原文（带换行；用来发送非法帧）。raws 为真时原样写入、不补换行（截断的行）。
func (h *fakeHost) sayRaw(t *testing.T, line string, raw ...bool) {
	t.Helper()
	if len(raw) == 0 || !raw[0] {
		line += "\n"
	}
	if _, err := io.WriteString(h.outW, line); err != nil {
		// TGW 已经不再读（协议错误后终止了进程）：宿主写不出去是正常情形，不是测试失败
		return
	}
}

// closeStdout 只关标准输出、不结束进程（模拟宿主在写帧中途崩溃或管道断开，进程还活着）。
func (h *fakeHost) closeStdout() { _ = h.outW.Close() }

// pendingEnd 让守约的假宿主回应答 cancel：回终帧并以 0 退出。
//
// 终帧带这一代真实的会话与提交号（宿主发过 session 帧、收到 start 之后才有）。TGW 核对终帧的会话，
// 带别的会话会被拒——那样测到的是「终帧被拒」，不是「守约收尾」。还没有会话时（指令发出之前就被取消）
// 用占位值：那时 TGW 不核对会话，裁决看的是停止原因。
func (h *fakeHost) pendingEnd(status workerproto.EndStatus, detail string) {
	h.mu.Lock()
	session, submission := h.sessID, h.subID
	h.mu.Unlock()
	if session == "" {
		session, submission = "sess-cancel", "sub-cancel"
	}
	if submission == "" {
		submission = "sub-cancel"
	}
	h.endWith(status, session, submission, 0, detail)
}

// endWith 回终帧并退出。
func (h *fakeHost) endWith(status workerproto.EndStatus, sessionID, submissionID string, cursor int, detail string) {
	h.seq++
	line, err := workerproto.Encode(h.runID, h.gen, h.seq, workerproto.TypeEnd, &workerproto.EndBody{
		Status: status, SessionID: sessionID, SubmissionID: submissionID, Cursor: cursor, Pending: []string{}, Detail: detail,
	})
	if err != nil {
		return
	}
	if _, err := io.WriteString(h.outW, string(line)+"\n"); err == nil {
		_ = err
	}
	h.exit(0)
}

// exit 以退出码 code 结束进程：关闭标准输出与标准输入的写端，调度器读到 EOF。
func (h *fakeHost) exit(code int) {
	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		return
	}
	h.stopped = true
	h.code = code
	h.mu.Unlock()
	_ = h.outW.Close()
	_ = h.inR.Close()
	close(h.done)
}

func (h *fakeHost) nextSeq() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seq++
	return h.seq
}

// sent 是 TGW 发给宿主的帧（按到达顺序）。
func (h *fakeHost) sent() []workerproto.Frame {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]workerproto.Frame(nil), h.received...)
}

// decisionSeenNow 报告宿主是否已收到 decision 帧。
func (h *fakeHost) decisionSeenNow() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.decisionSeen
}

// terminated 报告 Terminate 是否被调用过。
func (h *fakeHost) terminated() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.terms > 0
}

// hostKey 是假宿主从环境变量里取到的 Key。
func (h *fakeHost) envKey() string {
	for _, kv := range h.spec.Env {
		if strings.HasPrefix(kv, envOWKey+"=") {
			return strings.TrimPrefix(kv, envOWKey+"=")
		}
	}
	return ""
}

var _ taskexec.PipeProcess = (*fakeHost)(nil)

// waitHost 等待条件成立（最多 5 秒），超时终止测试。
func waitHost(t *testing.T, cond func() bool, what string) { waitHostFor(t, cond, what, 5*time.Second) }

// waitHostFor 等待条件成立，上限 d。宿主不守约的用例要等满受管执行的宽限期（10 秒）。
func waitHostFor(t *testing.T, cond func() bool, what string, d time.Duration) {
	t.Helper()
	deadline := time.After(d)
	for !cond() {
		select {
		case <-deadline:
			t.Fatalf("等待「%s」超时", what)
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
}
