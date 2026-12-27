// Package taskexec 负责启动与终止 agent 进程：把一次执行的可执行文件、参数、工作目录、环境变量
// 变成一个受控的进程，能读它的标准输出、等它结束、按需终止。
//
// 终止必须是「整个进程树」：agent（尤其是 npm 包装出来的 .cmd）会派生子进程，只杀父进程会留下残留。
// Windows 用 Job Object（终止时结束整个 Job，且本进程异常退出时操作系统也会收尾）；
// 类 Unix 用进程组（终止时 kill(-pgid)）。平台实现见 proc_windows.go 与 proc_other.go。
package taskexec

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// Spec 是启动一个进程所需的全部信息。
type Spec struct {
	// Exe 是可执行文件；Args 是参数（不含 Exe 本身）。
	Exe  string
	Args []string
	// Cwd 是工作目录；为空时用当前目录。
	Cwd string
	// Env 是要在本进程环境之上追加或覆盖的环境变量（KEY=VALUE），同名时以这里的为准；
	// 为空时子进程原样继承本进程的环境。
	// 追加由执行器负责：适配器给出的环境变量里只有 Key、模型名这类必须设置的项，没有 PATH 之类的
	// 基础项，调用方若把它当成完整列表传给系统，agent 会因为找不到 node 等依赖而起不来。
	Env []string
	// Stdin 是标准输入的内容；子进程读完（或为空时立刻）读到 EOF。
	Stdin string
}

// Process 是一个已启动的进程。
type Process interface {
	// Stdout 返回标准输出的读取器（逐行读 agent 的输出流）。
	Stdout() io.Reader
	// Stderr 返回标准错误的读取器。
	Stderr() io.Reader
	// Wait 等进程结束，返回退出码。被 Terminate 终止时返回 -1；非 0 退出不算错误。
	Wait() (exitCode int, err error)
	// Terminate 终止整个进程树（包括它派生的子进程）。可重复调用；进程已结束时不做事。
	Terminate()
	// Done 返回一个在进程结束时关闭的通道。
	Done() <-chan struct{}
	// PID 返回进程号（仅用于日志与排查）。
	PID() int
}

// ErrStartFailed 是启动失败时包裹的错误。
var ErrStartFailed = errors.New("启动进程失败")

// Start 按 spec 启动进程。进程启动后不受 ctx 约束，由调用方决定何时 Terminate；
// ctx 只用来在启动阶段取消（实际实现在平台文件里，这里保留参数是为了调用方统一）。
func Start(_ context.Context, spec Spec) (Process, error) {
	if spec.Exe == "" {
		return nil, fmt.Errorf("%w：可执行文件为空", ErrStartFailed)
	}
	cmd := exec.Command(spec.Exe, spec.Args...)
	cmd.Dir = spec.Cwd
	cmd.Env = appendEnv(os.Environ(), spec.Env)
	// 子进程的标准输入接一个空的输入：读一次就 EOF（Codex 不给提示词参数时会去读标准输入）
	cmd.Stdin = strings.NewReader(spec.Stdin)
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("%w：%v", ErrStartFailed, err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		stdoutPipe.Close()
		return nil, fmt.Errorf("%w：%v", ErrStartFailed, err)
	}
	return start(cmd, stdoutPipe, stderrPipe)
}

// RunCheck 执行一次独立检查。Env 是完整白名单，不继承父进程环境。
// 标准流均接空设备，进程产生的文本不会进入任务输出或日志。
func RunCheck(ctx context.Context, spec Spec) (int, error) {
	if err := ctx.Err(); err != nil {
		return -1, err
	}
	cmd := exec.Command(spec.Exe, spec.Args...)
	cmd.Dir = spec.Cwd
	cmd.Env = append([]string{}, spec.Env...)
	p, err := start(cmd, nil, nil)
	if err != nil {
		return -1, err
	}
	select {
	case <-ctx.Done():
		p.Terminate()
		_, _ = p.Wait()
		return -1, ctx.Err()
	case <-p.Done():
		return p.Wait()
	}
}

func start(cmd *exec.Cmd, stdoutPipe, stderrPipe io.ReadCloser) (Process, error) {
	return startGated(cmd, stdoutPipe, stderrPipe, nil)
}

// startGated 与 start 相同，但等待协程要等 gate 关闭（若 gate 非 nil）之后才调 cmd.Wait()。
// 受管进程的管道用它保证「读端读到 EOF 之后才关管道」，见 StartPipe。
func startGated(cmd *exec.Cmd, stdoutPipe, stderrPipe io.ReadCloser, gate <-chan struct{}) (Process, error) {
	configureCmd(cmd)
	if err := cmd.Start(); err != nil {
		if stdoutPipe != nil {
			stdoutPipe.Close()
			stderrPipe.Close()
		}
		return nil, fmt.Errorf("%w：%v", ErrStartFailed, err)
	}
	p := &proc{cmd: cmd, stdout: stdoutPipe, stderr: stderrPipe, done: make(chan struct{}), waitGate: gate}
	if err := p.afterStart(); err != nil {
		p.Terminate()
		// 等待协程尚未启动，直接回收进程，避免等待永远不会关闭的 done。
		p.waitWithGateBypass()
		return nil, fmt.Errorf("%w：%v", ErrStartFailed, err)
	}
	go p.wait()
	return p, nil
}

// waitWithGateBypass 在启动失败时回收进程：此时读端协程还没起，等 gate 会永远等下去。
func (p *proc) waitWithGateBypass() {
	p.waitGate = nil
	p.wait()
}

// appendEnv 把 extra 追加到 base 之后，同名时后者生效（Go 的 exec 只取每个名字最后一次出现的值）。
func appendEnv(base, extra []string) []string {
	env := make([]string, 0, len(base)+len(extra))
	env = append(env, base...)
	return append(env, extra...)
}

// proc 是平台无关的部分；平台相关的收尾放在 afterStart / terminateTree。
type proc struct {
	cmd        *exec.Cmd
	stdout     io.ReadCloser
	stderr     io.ReadCloser
	done       chan struct{}
	mu         sync.Mutex
	terminated bool
	exitCode   int
	waitErr    error
	// job 是 Windows 的 Job Object 句柄（proc_windows.go）；其他平台为 0。
	job uintptr
	// waitGate 非 nil 时，wait() 先等它关闭再调 cmd.Wait()：标准输出与标准错误的读端都读到 EOF 之后
	// 才能让 Wait 关掉父端管道，否则子进程退出前写的最后几行可能丢（见 StartPipe）。
	waitGate <-chan struct{}
}

func (p *proc) Stdout() io.Reader     { return p.stdout }
func (p *proc) Stderr() io.Reader     { return p.stderr }
func (p *proc) Done() <-chan struct{} { return p.done }
func (p *proc) PID() int              { return p.cmd.Process.Pid }

// Terminate 终止整个进程树。可重复调用；进程已结束时不做事。
func (p *proc) Terminate() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.terminated {
		return
	}
	p.terminated = true
	select {
	case <-p.done:
		return // 已结束
	default:
	}
	p.terminateTree()
}

// Wait 等进程结束，返回退出码。被终止时返回 -1。
func (p *proc) Wait() (int, error) {
	<-p.done
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exitCode, p.waitErr
}

// wait 在后台等进程结束并关闭管道、释放平台资源。
func (p *proc) wait() {
	if p.waitGate != nil {
		<-p.waitGate
	}
	err := p.cmd.Wait()
	code := p.cmd.ProcessState.ExitCode()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			err = nil // 非 0 退出不是错误，退出码已给出
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	defer close(p.done)
	defer p.release()
	p.waitErr = err
	if p.terminated {
		p.exitCode = -1
	} else {
		p.exitCode = code
	}
}

// Lines 把一个读取器按行读成通道（适配器消费输出流用）。行很长（工具结果）时也要能读完。
func Lines(r io.Reader) <-chan string {
	out := make(chan string, 64)
	go func() {
		defer close(out)
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
		for sc.Scan() {
			out <- sc.Text()
		}
	}()
	return out
}
