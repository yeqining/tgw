// Package probe 实现主动探测：立即检测与周期巡检（规格 FR-025、User Story 8）。
package probe

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"tgw/internal/admin"
	"tgw/internal/health"
	"tgw/internal/model"
	"tgw/internal/protocol"
	"tgw/internal/signals"
	"tgw/internal/store"
	"tgw/internal/threshold"
)

// Shoot 对一个上游发一次真实的、输出长度最小的请求，返回状态码、用量与归类。
type Shoot func(ctx context.Context, snap *model.Snapshot, u *model.Upstream) (int, protocol.Usage, signals.Result)

// Prober 执行立即检测。
type Prober struct {
	Store  *store.Store
	Snap   *model.Holder
	Health *health.Manager
	Engine *threshold.Engine
	Clock  model.Clock
	Shoot  Shoot
	// Notify 在探测的调用记录写入之后调用（可为空），看板据此刷新调用日志与运行状态。
	Notify func()
}

// Run 对一个上游做一次检测：
//   - 探测是一次真实的请求，记入调用记录并标记为探测；
//   - 计入被探测上游的阈值，不计入任何对外 Key 的阈值；
//   - 结果交给健康状态机：成功可以让冷却结束的成员上架，失败记一次失败信号；
//   - 人工下架的成员只更新探测结果，状态不变。
func (p *Prober) Run(ctx context.Context, upstreamID int64) (admin.ProbeResult, error) {
	snap := p.Snap.Load()
	u := snap.Upstreams[upstreamID]
	if u == nil {
		return admin.ProbeResult{}, store.ErrNotFound
	}
	// 探测不属于任何 token group：模型名一栏写明是哪个上游的探测，统计与日志里才不会和真正的模型混在一起。
	now := p.Clock.Now()
	call := &model.Call{RequestID: model.NewRequestID(), StartedAt: now, InboundProtocol: u.Protocol,
		ModelName: "(探测) " + u.Name, KeyName: "(probe)", IsProbe: true}
	finish := func(outcome model.CallOutcome, status int, hint string, usage protocol.Usage) {
		call.FinishedAt = p.Clock.Now()
		call.Outcome, call.HTTPStatus, call.ErrorHint = outcome, status, hint
		call.InputTokens, call.OutputTokens = usage.Input, usage.Output
		call.AttemptCount = len(call.Attempts)
		if err := p.Store.FinishCall(ctx, call); err != nil {
			call.FinishedAt = p.Clock.Now()
			p.Store.RecordCall(ctx, call)
		}
		if p.Notify != nil {
			p.Notify()
		}
	}

	// 受理记录与上游阈值的扣减在同一个写事务里。
	tx, err := p.Store.Begin(ctx)
	if err != nil {
		return admin.ProbeResult{}, err
	}
	if err := store.StartCallTx(ctx, tx, call); err != nil {
		tx.Rollback()
		return admin.ProbeResult{}, err
	}
	dec, err := p.Engine.CheckAndCharge(ctx, tx, call.RequestID, snap.ThresholdsFor(model.OwnerUpstream, u.ID), now)
	if err != nil {
		tx.Rollback()
		return admin.ProbeResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return admin.ProbeResult{}, err
	}
	if !dec.Allowed {
		reset := dec.EarliestReset()
		if reset == nil {
			at := now + time.Hour.Milliseconds()
			reset = &at
		}
		p.Health.EjectForThreshold(u.ID, *reset)
		finish(model.OutcomeRejectedThreshold, http.StatusTooManyRequests, "阈值已达到上限", protocol.Usage{})
		return admin.ProbeResult{OK: false, Status: http.StatusTooManyRequests, ErrorHint: "阈值已达到上限，未发起探测"}, nil
	}

	status, usage, res := p.Shoot(ctx, snap, u)
	ok := res.Kind == signals.KindSuccess
	outcome := model.OutcomeFailed
	if ok {
		outcome = model.OutcomeSuccess
	}
	// 探测消耗的 token 同样计入该上游的 tokens 阈值（FR-031 对次数、FR-061 对流量的处理一致）。
	if usage.Input != nil || usage.Output != nil {
		if err := p.Engine.ChargeTokens(ctx, call.RequestID, snap.ThresholdsFor(model.OwnerUpstream, u.ID),
			usage.Input, usage.Output, p.Clock.Now()); err != nil {
			slog.Warn("记入上游 token 阈值失败", "err", err, "upstream", u.Name)
		}
	}
	// 与真实调用一样留下这次尝试的明细：成员、结果、状态码、耗时与用量。
	call.Attempts = []model.Attempt{{Seq: 1, UpstreamID: u.ID, UpstreamName: u.Name, StartedAt: call.StartedAt,
		FinishedAt: p.Clock.Now(), Outcome: res.Kind.AttemptOutcome(), HTTPStatus: &status,
		InputTokens: usage.Input, OutputTokens: usage.Output}}
	finish(outcome, status, res.Hint, usage)
	p.Health.RecordProbe(u.ID, res)
	p.Store.RecordEvent(ctx, &model.Event{At: p.Clock.Now(), Type: model.EventProbeFinished, ObjectType: "upstream",
		ObjectID: u.ID, ObjectName: u.Name, Reason: res.Kind.String(), Source: "auto",
		Detail: model.ToJSON(map[string]any{"status": status, "ok": ok})})
	return admin.ProbeResult{OK: ok, Status: status, DurationMS: call.FinishedAt - call.StartedAt,
		InputTokens: usage.Input, OutputTokens: usage.Output, ErrorHint: res.Hint}, nil
}

// Scheduler 是周期巡检：按间隔对「冷却已结束、等待试探」的成员各发起一次探测。
// 巡检默认关闭，因为探测会消耗上游额度（规格 FR-025）。
type Scheduler struct {
	prober *Prober
	snap   *model.Holder
	health *health.Manager
	clock  model.Clock

	mu      sync.Mutex
	cancel  context.CancelFunc
	enabled bool
}

// NewScheduler 创建巡检调度器。
func NewScheduler(p *Prober, snap *model.Holder, h *health.Manager, clock model.Clock) *Scheduler {
	return &Scheduler{prober: p, snap: snap, health: h, clock: clock}
}

// Reconfigure 按当前设置启停巡检；设置变更后调用。
func (s *Scheduler) Reconfigure(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.snap.Load().Settings.Probe
	if !st.Enabled {
		if s.cancel != nil {
			s.cancel()
			s.cancel = nil
		}
		return
	}
	if s.cancel != nil {
		return // 已在运行；间隔的变更在下一轮 tick 生效
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	go s.loop(runCtx, time.Duration(st.IntervalMS)*time.Millisecond)
}

// Stop 停止巡检。
func (s *Scheduler) Stop() {
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.mu.Unlock()
}

func (s *Scheduler) loop(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if !s.snap.Load().Settings.Probe.Enabled {
			continue
		}
		for id := range s.snap.Load().Upstreams {
			ok, _, trial := s.health.Selectable(id)
			if !ok || !trial {
				continue
			}
			probeCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			s.prober.Run(probeCtx, id)
			cancel()
			select {
			case <-ctx.Done():
				return
			default:
			}
		}
	}
}
