package scheduler

// 受管执行的用量对账（契约 9.7）：每代收尾时核对这一代的预扣记录与网关调用记录，把结论写进运行记录、
// run_end 事件与轮次用量。三种计数分开：预算看预扣记录，用量只按网关的调用记录累计（FR-504）。

import (
	"context"
	"fmt"
	"strings"

	"tgw/internal/model"
)

// usageReconcile 是一代进程的对账事实。
type usageReconcile struct {
	Reserved     int // 这一代的允许预扣数（worker_reservations 里 run_id 是这一代的）
	Calls        int // 这一代的网关调用数（calls 里 task_run_id 是这一代的）
	Unsent       int // 预扣了、网关没有记录：请求没有发出去，预扣保留、不退款
	Unreserved   int // 网关有记录、没有预扣：闸门漏了，或请求不是经闸门发出的
	Unassociated int // 这个 agent 的 Key 在这一代的时间窗里不属于任何执行的调用：计费关联尚未核实
}

func (r usageReconcile) defect() bool { return r.Unreserved > 0 || r.Unassociated > 0 }

// status 是写进 worker_runs.usage_reconcile 的结论。
func (r usageReconcile) status() string {
	if r.defect() {
		return model.UsageReconcileDefect
	}
	return model.UsageReconcileOK
}

// defectText 把缺陷写成人能看的话（进核对的原因）。
func (r usageReconcile) defectText() string {
	var parts []string
	if r.Unreserved > 0 {
		parts = append(parts, fmt.Sprintf("网关记录了 %d 次模型调用，但这一代只有 %d 条预扣记录，有 %d 次请求没有经过预算闸门",
			r.Calls, r.Reserved, r.Unreserved))
	}
	if r.Unassociated > 0 {
		parts = append(parts, fmt.Sprintf("执行期间这个 agent 的 Key 有 %d 次调用没有归属到任何执行（计费关联尚未核实）", r.Unassociated))
	}
	return strings.Join(parts, "；")
}

// note 是写进 run_end 事件摘要的一句对账结论；没有可说的返回空串。
func (r usageReconcile) note() string {
	switch {
	case r.defect():
		return fmt.Sprintf("对账：预扣 %d、网关调用 %d（%s）", r.Reserved, r.Calls, r.defectText())
	case r.Unsent > 0:
		return fmt.Sprintf("对账：预扣 %d、网关调用 %d，其中 %d 条预扣没有对应的调用（请求没有发出，预扣保留）",
			r.Reserved, r.Calls, r.Unsent)
	}
	return ""
}

// refs 是对账事实写进 run_end 事件 Refs 的形式（JSON 对象）。
func (r usageReconcile) refs() string {
	return fmt.Sprintf(`"reserved":%d,"calls":%d,"unsent":%d,"unreserved":%d,"unassociated":%d,"usage":%q`,
		r.Reserved, r.Calls, r.Unsent, r.Unreserved, r.Unassociated, r.status())
}

// reconcileUsage 核对这一代的预扣记录与网关调用记录（契约 9.7 的五个数）。calls 是这一代已经读出的调用记录；
// from、to 是这一代的起止时刻（worker_runs.started_at 到 reaped_at），用来找关联不明的调用。
func (s *Scheduler) reconcileUsage(ctx context.Context, runID string, keyID *int64, from, to int64, calls []*model.Call) usageReconcile {
	var r usageReconcile
	r.Calls = len(calls)
	res, err := s.store.ListWorkerReservationsTx(ctx, nil, runID)
	if err != nil {
		// 读不到预扣记录时按「都没有预扣」处理：有调用就是缺陷，进核对（先核对，不猜）。
		slogErr("读取预扣记录失败", "run", runID, "err", err)
	} else {
		for _, x := range res {
			if x.Allowed {
				r.Reserved++
			}
		}
	}
	if r.Reserved > r.Calls {
		r.Unsent = r.Reserved - r.Calls
	} else {
		r.Unreserved = r.Calls - r.Reserved
	}
	if keyID != nil {
		n, err := s.store.CountUnassociatedCalls(ctx, *keyID, from, to)
		if err != nil {
			slogErr("统计关联不明的调用失败", "run", runID, "err", err)
		} else {
			r.Unassociated = n
		}
	}
	return r
}
