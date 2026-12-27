package admin

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"tgw/internal/model"
	"tgw/internal/store"
)

// 008 阶段四（T739）：旧调度器（internal/scheduler）已删除，主程序不再装配任何任务调度钩子。
// 保留这个接口与 nil 判空，只为让仍被新规格复用的项目规范、草稿与设置接口继续编译；运行时恒为空，
// 相关写接口返回 503 scheduler_unavailable。工作台任务由 OpenWorker 侧车受理（internal/workbench）。

// Scheduler 是旧调度器曾暴露给接口层的钩子。v0.5 阶段四后恒为 nil。
type Scheduler interface {
	ManagedSpecFiles(context.Context, *model.ProjectSpec, *model.WorkerBinding, string) (map[string]string, error)
	PrepareSubmit(ctx context.Context, in store.TaskInput) (store.TaskInput, error)
	Submit(ctx context.Context, in store.TaskInput) (*model.Task, error)
	Reconfigure()
	ActiveRunDirs() []string
}

// errSchedulerOff 是旧任务调度器未运行时的错误；v0.5 起旧调度器已退役，相关入口一律返回它。
func errSchedulerOff() error {
	return coded(http.StatusServiceUnavailable, "scheduler_unavailable", "旧任务调度器已退役：v0.5 起任务由 OpenWorker 任务工作台受理")
}

// taskErr 把模型层的语义错误映射成接口错误；旧调度器的状态错误随调度器一起删除。
func taskErr(err error) error {
	var ee *model.ExecutionError
	if errors.As(err, &ee) {
		return &codedErr{status: ee.Status, code: ee.Code, msg: ee.Message, extra: ee.Extra}
	}
	return err
}

// isTrue 解析查询参数里的布尔写法（1 / true，不区分大小写）。
func isTrue(v string) bool { return v == "1" || strings.EqualFold(v, "true") || v == "yes" }
