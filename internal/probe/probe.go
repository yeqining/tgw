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

// Shoot 对一个上游上的某个模型发一次真实的、输出长度最小的请求，返回状态码、用量与归类。
type Shoot func(ctx context.Context, snap *model.Snapshot, u *model.Upstream, modelName string) (int, protocol.Usage, signals.Result)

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

// probeBlockedHint 是上游的阈值已达到上限、探测没有发出时的说明。
const probeBlockedHint = "阈值已达到上限，未发起探测"

// Run 对一个上游做一次检测：对它模型列表里的每个模型各发一次请求（规格 FR-025）。
//   - 每次探测是一次真实的请求，各记入一条调用记录，标明为探测以及所用的是哪个模型；
//   - 计入被探测上游的阈值，不计入任何对外 Key 的阈值；
//   - 结果交给健康状态机，记在被探测的那个模型上：成功可以让已下架的该模型上架，失败按类别记为它的信号；
//   - 人工下架的成员只更新最近请求结果，状态不变。
//
// 返回值逐个模型给出结果；外层字段是汇总，全部成功时 ok 为真。
func (p *Prober) Run(ctx context.Context, upstreamID int64) (admin.ProbeResult, error) {
	snap := p.Snap.Load()
	u := snap.Upstreams[upstreamID]
	if u == nil {
		return admin.ProbeResult{}, store.ErrNotFound
	}
	start := p.Clock.Now()
	out := admin.ProbeResult{OK: true, Status: http.StatusOK, Results: make([]admin.ModelProbeResult, 0, len(u.Models))}
	var in, outTokens int64
	known := false
	for i, name := range u.Models {
		res, err := p.probeModel(ctx, snap, u, name)
		if err != nil {
			return out, err
		}
		out.Results = append(out.Results, res)
		if res.InputTokens != nil || res.OutputTokens != nil {
			known = true
		}
		if res.InputTokens != nil {
			in += *res.InputTokens
		}
		if res.OutputTokens != nil {
			outTokens += *res.OutputTokens
		}
		if out.OK && !res.OK {
			out.OK, out.Status, out.ErrorHint = false, res.Status, res.ErrorHint
		}
		if res.ErrorHint == probeBlockedHint {
			// 阈值已达到上限：剩下的模型也不会发出，只标明原因，不再各记一条调用记录。
			for _, rest := range u.Models[i+1:] {
				out.Results = append(out.Results, admin.ModelProbeResult{Model: rest, Status: http.StatusTooManyRequests, ErrorHint: probeBlockedHint})
			}
			break
		}
	}
	if out.OK {
		out.Status = http.StatusOK
	}
	out.DurationMS = p.Clock.Now() - start
	if known {
		out.InputTokens, out.OutputTokens = &in, &outTokens
	}
	return out, nil
}

// probeModel 对一个上游上的一个模型探测一次，返回这次探测的结果。
func (p *Prober) probeModel(ctx context.Context, snap *model.Snapshot, u *model.Upstream, name string) (admin.ModelProbeResult, error) {
	res := admin.ModelProbeResult{Model: name}
	now := p.Clock.Now()
	// 探测不属于任何 token group：模型名一栏写明是哪个上游的哪个模型的探测，统计与日志里才不会和真正的模型混在一起。
	call := &model.Call{RequestID: model.NewRequestID(), StartedAt: now, InboundProtocol: u.Protocol,
		ModelName: "(探测) " + u.Name + "/" + name, KeyName: "(probe)", IsProbe: true}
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
		return res, err
	}
	if err := store.StartCallTx(ctx, tx, call); err != nil {
		tx.Rollback()
		return res, err
	}
	dec, err := p.Engine.CheckAndCharge(ctx, tx, call.RequestID, snap.ThresholdsFor(model.OwnerUpstream, u.ID), now)
	if err != nil {
		tx.Rollback()
		return res, err
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	if !dec.Allowed {
		reset := dec.EarliestReset()
		if reset == nil {
			at := now + time.Hour.Milliseconds()
			reset = &at
		}
		p.Health.EjectForThreshold(u.ID, *reset)
		finish(model.OutcomeRejectedThreshold, http.StatusTooManyRequests, "阈值已达到上限", protocol.Usage{})
		res.Status, res.ErrorHint = http.StatusTooManyRequests, probeBlockedHint
		return res, nil
	}

	status, usage, out := p.Shoot(ctx, snap, u, name)
	res.OK = out.Kind == signals.KindSuccess
	res.Status, res.InputTokens, res.OutputTokens, res.ErrorHint = status, usage.Input, usage.Output, out.Hint
	outcome := model.OutcomeFailed
	if res.OK {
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
	call.Attempts = []model.Attempt{{Seq: 1, UpstreamID: u.ID, UpstreamName: u.Name, UpstreamModel: name,
		StartedAt: call.StartedAt, FinishedAt: p.Clock.Now(), Outcome: out.Kind.AttemptOutcome(), HTTPStatus: &status,
		InputTokens: usage.Input, OutputTokens: usage.Output, ErrorHint: out.Hint}}
	finish(outcome, status, out.Hint, usage)
	res.DurationMS = call.FinishedAt - call.StartedAt
	p.Health.RecordProbe(u.ID, name, out)
	p.Store.RecordEvent(ctx, &model.Event{At: p.Clock.Now(), Type: model.EventProbeFinished, ObjectType: "upstream",
		ObjectID: u.ID, ObjectName: u.Name, Reason: out.Kind.String(), Source: "auto",
		Detail: model.ToJSON(map[string]any{"model": name, "status": status, "ok": res.OK})})
	return res, nil
}

// Scheduler 是周期巡检：按间隔对「等待试探」的成员各发起一次探测，即冷却已结束的故障成员与到了试探时刻的配额耗尽成员。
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
		snap := s.snap.Load()
		if !snap.Settings.Probe.Enabled {
			continue
		}
		for id, up := range snap.Upstreams {
			for _, name := range up.Models {
				ok, _, trial := s.health.Selectable(id, name)
				if !ok || !trial {
					continue
				}
				// 只探测等待试探的那一个模型。
				probeCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
				s.prober.probeModel(probeCtx, snap, up, name)
				cancel()
				if ctx.Err() != nil {
					return
				}
			}
		}
	}
}
