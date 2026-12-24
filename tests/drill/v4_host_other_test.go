//go:build !windows

package drill

import (
	"syscall"
	"testing"
	"time"
)

func watchDrillHost(t *testing.T, pid int) func() {
	return func() {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if syscall.Kill(pid, 0) == syscall.ESRCH {
				return
			}
		}
		t.Fatalf("旧宿主未退出 pid=%d", pid)
	}
}
