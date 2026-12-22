package taskexec

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"unicode/utf8"
)

// PipeSpec 是启动一个双向管道进程所需的全部信息（受管引擎，006 contracts/execution.md 第 8.6 节）。
//
// 与 Spec 的区别有两处：
//
//   - 标准输入是一根保持打开的管道，由调用方逐帧写入（Spec 的 Stdin 是一次性字符串）。
//   - Env 是**完整白名单**，不继承父进程的环境——受管进程不得拿到无关的凭据、代理或配置目录
//     （plan 第 4 节「凭据和内容」）。
type PipeSpec struct {
	Exe  string
	Args []string
	Cwd  string
	// Env 是完整的环境变量列表（KEY=VALUE）。为 nil 时子进程不带任何环境变量。
	Env []string
	// StderrLimit 是保留的标准错误诊断的字节上限；<= 0 表示不保留（读完即丢）。
	StderrLimit int
}

// StderrLineMax 是标准错误一行的上限（契约第 8.6 节：每行限 4096 字节）。
const StderrLineMax = 4096

// PipeProcess 是一个带双向管道的进程。在 Process 之上增加标准输入的写入端与标准错误的尾部缓冲。
type PipeProcess interface {
	Process
	// Stdin 返回标准输入的写入端。进程退出后写入返回错误；CloseStdin 之后写入返回 os.ErrClosed。
	Stdin() io.Writer
	// CloseStdin 关闭标准输入（对端读到 EOF）。可重复调用。
	CloseStdin()
	// StderrTail 返回到目前为止保留的标准错误诊断（每行至多 StderrLineMax 字节，累计不超过 StderrLimit）。
	StderrTail() string
	// StdoutOverflow 报告标准输出是否因为超过缓冲上限丢过内容（进程写出的不是受限的控制帧）。
	StdoutOverflow() bool
}

// StartPipe 按 spec 启动一个带双向管道的进程。进程树的归属与终止方式和 Start 相同
// （Windows 的 Job Object、类 Unix 的进程组），所以受管引擎派生的 runner 与工具进程一并被收走。
// ctx 只保留参数位置；启动之后的取消由调用方 Terminate。
func StartPipe(_ context.Context, spec PipeSpec) (PipeProcess, error) {
	if spec.Exe == "" {
		return nil, fmt.Errorf("%w：可执行文件为空", ErrStartFailed)
	}
	cmd := exec.Command(spec.Exe, spec.Args...)
	cmd.Dir = spec.Cwd
	cmd.Env = append([]string{}, spec.Env...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("%w：%v", ErrStartFailed, err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("%w：%v", ErrStartFailed, err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdoutPipe.Close()
		return nil, fmt.Errorf("%w：%v", ErrStartFailed, err)
	}
	// 标准输出先整读进内存缓冲（读端泵），再交给调用方逐帧解析。泵一直读到 EOF：
	//
	//   - 子进程写完 end 帧立即退出时，cmd.Wait 不会抢在「最后几行被读走」之前关掉管道
	//     （Go 文档：读完 StdoutPipe 之前不要调 Wait）。
	//   - 调用方提前停止读（取消、协议错误后放弃解析）不会让 cmd.Wait 永远等不到 EOF。
	//   - 缓冲有上限：超过 stdoutLimit 就丢弃后续内容并记下来——受管进程只应写控制帧和受限的进度，
	//     失控的输出不能让 TGW 的内存跟着涨。
	gate := make(chan struct{})
	var readers sync.WaitGroup
	readers.Add(2) // 标准输出、标准错误各一个读端
	p := &pipeProc{stdin: stdin, stdinClosed: make(chan struct{}), stdoutLimit: stdoutLimit}
	p.stdout = newPipeBuffer(stdoutPipe, stdoutLimit, func() { readers.Done() })
	p.stderrReader = stderrPipe
	if spec.StderrLimit > 0 {
		p.tail = newTailBuffer(spec.StderrLimit)
	}
	base, err := startGated(cmd, io.NopCloser(nil), nil, gate)
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	p.proc = base.(*proc)
	go func() {
		p.drainStderr()
		readers.Done()
	}()
	go func() {
		readers.Wait()
		close(gate)
	}()
	return p, nil
}

// stdoutLimit 是标准输出缓冲的存量上限。超过时泵暂停读取（背压）：子进程写满管道缓冲后阻塞在写上，
// 不会把 TGW 的内存撑大。协议帧不能丢（丢了就是缺帧），所以这里不丢弃、只背压——失控的子进程
// 最终被调用方的握手/控制超时或执行时限终止。
const stdoutLimit = 8 << 20

// pipeBuffer 是一个「整读进内存、随时可读」的读取器：泵 goroutine 持续把源读进缓冲，调用方按自己的
// 节奏读。读端返回 io.EOF 当且仅当源已读到 EOF 且缓冲已读空。缓冲存量超过 limit 时泵等待调用方读走。
type pipeBuffer struct {
	mu           sync.Mutex
	cond         *sync.Cond
	buf          bytes.Buffer
	srcErr       error
	done         bool
	backpressure bool
	limit        int
}

func newPipeBuffer(src io.Reader, limit int, onEOF func()) *pipeBuffer {
	b := &pipeBuffer{limit: limit}
	b.cond = sync.NewCond(&b.mu)
	go func() {
		chunk := make([]byte, 64*1024)
		defer func() {
			b.mu.Lock()
			b.done = true
			b.cond.Broadcast()
			b.mu.Unlock()
			onEOF()
		}()
		for {
			b.mu.Lock()
			for b.buf.Len() > b.limit {
				b.backpressure = true
				b.cond.Wait()
			}
			b.mu.Unlock()
			n, err := src.Read(chunk)
			b.mu.Lock()
			if n > 0 {
				b.buf.Write(chunk[:n])
			}
			b.srcErr = err
			b.cond.Broadcast()
			b.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return b
}

func (b *pipeBuffer) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for b.buf.Len() == 0 && !b.done {
		b.cond.Wait()
	}
	if b.buf.Len() > 0 {
		n, _ := b.buf.Read(p)
		b.cond.Broadcast() // 腾出了空间，泵可以继续
		return n, nil
	}
	return 0, b.srcErr
}

// Overflow 报告缓冲是否曾触达上限（背压生效过）：说明子进程写出超过预期体量的输出。
func (b *pipeBuffer) Overflow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.backpressure
}

// pipeProc 在 proc 之上加标准输入的写入端、标准输出的整读缓冲与标准错误的尾部缓冲。
// 进程经 startGated 启动（cmd 的标准输出/标准错误管道由 pipeProc 自己接管），三个读取器在这里改写。
type pipeProc struct {
	*proc
	stdin        io.WriteCloser
	stdinOnce    sync.Once
	stdinClosed  chan struct{}
	stdout       *pipeBuffer
	stdoutLimit  int
	stderrReader io.ReadCloser
	tail         *tailBuffer // nil 表示不保留诊断
}

// Stderr 返回一个空读取器：标准错误由 pipeProc 自己排空并保留尾部，调用方不再读它。
func (p *pipeProc) Stderr() io.Reader { return strings.NewReader("") }

// Stdout 返回标准输出（已整读进缓冲，读到 EOF 即对端关闭且缓冲读空）。
func (p *pipeProc) Stdout() io.Reader { return p.stdout }

// StdoutOverflow 报告标准输出是否因为超过缓冲上限丢过内容。
func (p *pipeProc) StdoutOverflow() bool { return p.stdout.Overflow() }

func (p *pipeProc) Stdin() io.Writer { return p }

// Write 写标准输入。一次写尽量是完整的一行（调用方用 workerproto.Writer 加锁）。
// 进程已退出、管道已关时返回错误，调用方据此停止发送（契约：失联时停止发起新动作）。
// Wait 等进程结束并返回退出码。调用方即使不再读标准输出也可以直接调用：泵会读到 EOF，
// 读端门禁因此总会打开。
func (p *pipeProc) Wait() (int, error) { return p.proc.Wait() }

func (p *pipeProc) Write(b []byte) (int, error) {
	select {
	case <-p.stdinClosed:
		return 0, os.ErrClosed
	default:
	}
	n, err := p.stdin.Write(b)
	if err != nil {
		// 管道断了：记下并关掉，之后的写入直接报错
		p.CloseStdin()
	}
	return n, err
}

func (p *pipeProc) CloseStdin() {
	p.stdinOnce.Do(func() {
		_ = p.stdin.Close()
		close(p.stdinClosed)
	})
}

// drainStderr 持续读标准错误直到 EOF。每行限 StderrLineMax 字节；有尾部缓冲时保留，否则丢弃。
//
// 必须有人一直读它：没人读的话子进程写满管道缓冲就会卡住（契约：磁盘或管道故障不得卡住事件循环）。
// 行的读取用 ReadSlice 循环，超长的行截断后跳到行尾，不因为一行太长而卡死或误判为结束。
func (p *pipeProc) drainStderr() {
	br := bufio.NewReaderSize(p.stderrReader, 16*1024)
	var kept int
	overflow := false
	for {
		var line []byte
		truncated := false
		for {
			chunk, err := br.ReadSlice('\n')
			if !truncated && len(line)+len(chunk) > StderrLineMax {
				line = append(line, chunk[:StderrLineMax-len(line)]...)
				truncated = true
			} else if !truncated {
				line = append(line, chunk...)
			}
			if err == nil {
				break
			}
			if err == bufio.ErrBufferFull {
				continue
			}
			if err == io.EOF {
				if len(line) == 0 {
					p.finishStderr(kept, overflow)
					return
				}
				break // 没有换行的最后一行
			}
			p.finishStderr(kept, overflow)
			return
		}
		if p.tail != nil {
			text := strings.TrimSuffix(string(line), "\n")
			text = strings.TrimSuffix(text, "\r")
			if truncated {
				text = clipLine(text, StderrLineMax) + "…"
			}
			n := p.tail.Add(text)
			kept += n
			if kept > p.tail.Limit() {
				overflow = true
			}
		}
	}
}

// finishStderr 在标准错误读完后记一条溢出标记（有缓冲且确实溢出时）。
func (p *pipeProc) finishStderr(kept int, overflow bool) {
	if p.tail != nil && (overflow || kept > p.tail.Limit()) {
		p.tail.Add("[诊断溢出：后续标准错误已丢弃]")
	}
}

// StderrTail 返回保留的标准错误诊断。
func (p *pipeProc) StderrTail() string {
	if p.tail == nil {
		return ""
	}
	return p.tail.String()
}

// clipLine 把一行截到 max 字节，不切坏 UTF-8 字符。
func clipLine(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// tailBuffer 是标准错误诊断的环形缓冲：只保留最后 limit 字节（按行）。
// 读标准错误的 goroutine 写、循环 goroutine 读，所以加锁。
type tailBuffer struct {
	mu    sync.Mutex
	lines []string
	bytes int
	limit int
}

func newTailBuffer(limit int) *tailBuffer {
	return &tailBuffer{limit: limit}
}

// Add 追加一行，返回新增的字节数。累计超过 limit 时从最旧的行开始丢。
func (b *tailBuffer) Add(line string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lines = append(b.lines, line)
	b.bytes += len(line) + 1
	for b.bytes > b.limit && len(b.lines) > 1 {
		old := b.lines[0]
		b.lines = b.lines[1:]
		b.bytes -= len(old) + 1
	}
	return len(line) + 1
}

func (b *tailBuffer) Limit() int { return b.limit }

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.lines, "\n")
}
