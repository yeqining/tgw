package scheduler

import (
	"errors"
	"strings"
	"testing"

	"tgw/internal/model"
)

// TestManagedLaunchVerificationBlocksHost：启动前校验失败时宿主启动 0 次、不建受管运行记录，
// 任务不会进入 running，失败原因带出校验错误。
func TestManagedLaunchVerificationBlocksHost(t *testing.T) {
	called := make(chan struct{}, 4)
	f := newManagedConfig(t, nil, true, func(_ *managedFixture, o *Options) {
		o.VerifyManaged = func(string) error {
			select {
			case called <- struct{}{}:
			default:
			}
			return errors.New("模拟启动前校验失败")
		}
	})
	task := f.submitManaged("启动前校验失败")
	got := f.waitState("启动前校验失败", model.TaskFailed)
	select {
	case <-called:
	default:
		t.Fatal("启动前校验没有被调用")
	}
	if f.hostCount() != 0 {
		t.Fatalf("启动前校验失败不应启动宿主，实际启动 %d 次", f.hostCount())
	}
	if got.FailureReason == nil || !strings.Contains(*got.FailureReason, "模拟启动前校验失败") {
		t.Fatalf("失败原因应带出启动前校验失败：%v", got.FailureReason)
	}
	// 运行记录只到「启动前失败中止」：没有任何记录拿到过宿主进程号。
	var withPID int
	if err := f.st.DB().QueryRow("SELECT COUNT(*) FROM worker_runs WHERE task_id = ? AND pid > 0", task.ID).Scan(&withPID); err != nil {
		t.Fatal(err)
	}
	if withPID != 0 {
		t.Fatalf("启动前校验失败不应启动进程，得到 %d 条带进程号的运行记录", withPID)
	}
}
