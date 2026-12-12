//go:build windows

package taskexec

import (
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// configureCmd 在启动前设置 Windows 特有的属性。
// CREATE_NEW_PROCESS_GROUP 让子进程不响应本进程收到的 Ctrl 事件（调度器退出时按自己的节奏终止它）。
func configureCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP,
		HideWindow:    true,
	}
}

// afterStart 把进程挂进一个新的 Job Object。Job 带 KILL_ON_JOB_CLOSE：本进程异常退出时
// 句柄被操作系统关闭，整个 Job 随之被结束——不会留下无人看管的 agent 进程。
//
// 竞态说明：进程在 cmd.Start 返回后才入 Job，理论上它可能在这之前派生子进程。实际上 npm 包装的 .cmd
// 第一件事是解析脚本，不会先派生子进程；窗口极小。Job 句柄不可继承，所以只有这一个进程被显式入 Job，
// 它之后派生的子进程自动在 Job 里（子进程默认继承父进程的 Job）。
func (p *proc) afterStart() error {
	// Go 的 os.Process 不暴露句柄，按 pid 打开一个；入 Job 需要 SET_QUOTA 与 TERMINATE 权限
	const access = windows.PROCESS_SET_QUOTA | windows.PROCESS_TERMINATE | windows.PROCESS_QUERY_LIMITED_INFORMATION
	h, err := windows.OpenProcess(access, false, uint32(p.cmd.Process.Pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return err
	}
	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		windows.CloseHandle(job)
		return err
	}
	p.job = uintptr(job)
	return nil
}

// terminateTree 结束整个 Job。
func (p *proc) terminateTree() {
	if p.job != 0 {
		_ = windows.TerminateJobObject(windows.Handle(p.job), 1)
		return
	}
	// 没入 Job（不应发生）：退回只结束进程本身
	_ = p.cmd.Process.Kill()
}

// release 在进程结束后释放平台资源。
func (p *proc) release() {
	if p.job != 0 {
		windows.CloseHandle(windows.Handle(p.job))
		p.job = 0
	}
}
