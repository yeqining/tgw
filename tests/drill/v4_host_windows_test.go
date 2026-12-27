package drill

import (
	"testing"

	"golang.org/x/sys/windows"
)

// 先取进程句柄，避免重启后误认复用同一 PID 的其他进程。
func watchDrillHost(t *testing.T, pid int) func() {
	t.Helper()
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err == windows.ERROR_INVALID_PARAMETER {
		return func() {}
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.CloseHandle(h) })
	return func() {
		t.Helper()
		if state, err := windows.WaitForSingleObject(h, 5000); err != nil || state != windows.WAIT_OBJECT_0 {
			t.Fatalf("旧宿主未退出 pid=%d state=%d err=%v", pid, state, err)
		}
	}
}
