//go:build !windows

package taskexec

import (
	"os/exec"
	"syscall"
)

// configureCmd 在启动前设置类 Unix 平台特有的属性：新进程组，终止时 kill(-pgid) 一次结束整组。
func configureCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// afterStart 在类 Unix 平台没有额外的事。
func (p *proc) afterStart() error { return nil }

// terminateTree 给整个进程组发 SIGKILL。负的 pid 表示进程组。
func (p *proc) terminateTree() {
	if p.cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
}

// release 在进程结束后释放平台资源。
func (p *proc) release() {
	// 检查的标准流接空设备。即使父进程正常退出，也不留后台子进程继续改副本。
	if p.stdout == nil && !p.terminated {
		p.terminateTree()
	}
}
