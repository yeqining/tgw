// Package taskexec 负责启动与终止受控子进程：验收检查的独立进程（RunCheck）与工作台侧车的双向管道进程
// （StartPipe，见 pipe.go）。终止必须是「整个进程树」：Windows 用 Job Object，类 Unix 用进程组，
// 平台实现见 proc_windows.go 与 proc_other.go。
//
// 008 阶段四（T739）：旧任务系统的本机 agent 进程管理（按适配器拼命令行、一次性标准输入、输出按行分帧）
// 已随旧调度器删除；本包只保留 internal/acceptance 与 internal/workbench 仍需要的进程执行部分。
package taskexec

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
)

// Spec 是启动一次独立检查所需的全部信息。
type Spec struct {
	// Exe 是可执行文件；Args 是参数（不含 Exe 本身）。
	Exe  string
	Args []string
	// Cwd 是工作目录；为空时用当前目录。
	Cwd string
	// Env 是完整白名单：检查进程不继承父进程环境，同名时以这里的为准。
	Env []string
}

// Process 是一个已启动的进程（PipeProcess 在它之上增加标准输入写入端与标准错误尾部缓冲）。
type Process interface {
	// Stdout 返回标准输出的读取器。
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
// 侧车管道用它保证「读端读到 EOF 之后才关管道」，见 StartPipe。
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
