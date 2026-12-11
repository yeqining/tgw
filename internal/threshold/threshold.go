// Package threshold 是阈值引擎：对一个对象（上游或对外 Key）名下的每条阈值做「检查加扣减」，
// 支持三种窗口语义（规格 FR-026 到 FR-038），并保证并发下不超发（宪章原则 IV）。
package threshold

import (
	"context"
	"database/sql"

	"tgw/internal/model"
	"tgw/internal/store"
)

// Engine 的全部读写都在调用方传入的写事务里完成；检查与扣减因此是一个不可分割的操作。
type Engine struct {
	st    *store.Store
	clock model.Clock
}

// New 创建阈值引擎。
func New(st *store.Store, clock model.Clock) *Engine { return &Engine{st: st, clock: clock} }

// Hit 描述一条达到上限的阈值。
type Hit struct {
	ThresholdID int64
	Name        string
	Mode        model.ThresholdMode
	// ResetAt 是这条阈值的可重试时刻；当前没有进行中的窗口时为空。
	ResetAt *int64
}

// Decision 是一次检查的结论。
type Decision struct {
	// Allowed 为假表示有拦截模式的阈值达到了上限，调用必须被拒绝或成员必须下架。
	Allowed bool
	// Blocked 是达到上限的拦截模式阈值。
	Blocked []Hit
	// WouldBlock 是仅观察模式下达到上限的阈值（规格 FR-037）。
	WouldBlock []Hit
}

// EarliestReset 返回所有命中阈值中最早的可重试时刻；都不可知时返回 nil。
func (d Decision) EarliestReset() *int64 {
	var best *int64
	for _, hits := range [][]Hit{d.Blocked, d.WouldBlock} {
		for _, h := range hits {
			if h.ResetAt == nil {
				continue
			}
			if best == nil || *h.ResetAt < *best {
				at := *h.ResetAt
				best = &at
			}
		}
	}
	return best
}

// CheckAndCharge 对一组阈值做检查加扣减。reqID 非空时会为被放行的调用写入扣减记录；
// 传空串则只检查用量、不扣减（并照常记录「达到上限」与「恢复」的事件）。
func (e *Engine) CheckAndCharge(ctx context.Context, tx *sql.Tx, reqID string, list []*model.Threshold, now int64) (Decision, error) {
	d := Decision{Allowed: true}
	for _, t := range list {
		hit, err := e.checkOne(ctx, tx, t, reqID, now)
		if err != nil {
			return d, err
		}
		if hit == nil {
			continue
		}
		if hit.Mode == model.ModeEnforce {
			d.Allowed = false
			d.Blocked = append(d.Blocked, *hit)
		} else {
			d.WouldBlock = append(d.WouldBlock, *hit)
		}
	}
	return d, nil
}

// checkOne 处理一条阈值：返回达到上限的命中，未达到时返回 nil。
// requests 阈值做「检查加扣减」；tokens 阈值（FR-061）调用前只检查、不扣减，记账在响应完成后的 ChargeTokens。
// 窗口行（threshold_windows）对三种语义都使用：固定与日历窗口存当前窗口的计数，
// 滑动窗口只用它保存「达到上限」与「最近触发」的时刻。
func (e *Engine) checkOne(ctx context.Context, tx *sql.Tx, t *model.Threshold, reqID string, now int64) (*Hit, error) {
	if t.Unit == model.UnitTokens {
		return e.checkTokens(ctx, tx, t, now)
	}
	prev, err := store.LoadWindowTx(ctx, tx, t.ID)
	if err != nil {
		return nil, err
	}
	w := &store.WindowRow{}
	if prev != nil {
		*w = *prev
	}
	var used int64
	var resetAt *int64
	recovered := false // 跨过窗口边界时，上一窗口的「达到上限」自然结束
	switch t.WindowKind {
	case model.WindowSliding:
		since := now - t.WindowSizeMS
		if used, err = store.CountChargesSinceTx(ctx, tx, t.ID, since); err != nil {
			return nil, err
		}
		if used > 0 {
			earliest, ok, err := store.EarliestChargeSinceTx(ctx, tx, t.ID, since)
			if err != nil {
				return nil, err
			}
			if ok {
				at := earliest + t.WindowSizeMS
				resetAt = &at
			}
		}
	case model.WindowFixed:
		// 首次调用起算：没有进行中的窗口，或窗口已结束，就从这次调用开启新窗口（规格 FR-027）。
		if w.End == 0 || now >= w.End {
			recovered = w.EnforcedSince != nil
			w = &store.WindowRow{Start: now, End: now + t.WindowSizeMS}
		}
		used, resetAt = w.Count, &w.End
	case model.WindowCalendar:
		start, end, err := model.CalendarWindow(t.Timezone, t.WindowSizeMS, now)
		if err != nil {
			return nil, err
		}
		// 时钟被回拨到更早的对齐窗口时保留已记录的窗口，不释放额度（规格 FR-038）。
		if w.End == 0 || (w.Start != start && start > w.Start) {
			recovered = w.EnforcedSince != nil
			w = &store.WindowRow{Start: start, End: end}
		}
		used, resetAt = w.Count, &w.End
	}
	if recovered {
		e.recordEvent(ctx, tx, model.EventThresholdRecovered, t, "窗口已重置", 0)
	}
	full := used >= t.LimitCount
	dirty := false
	switch {
	case full && w.EnforcedSince == nil:
		at := now
		w.EnforcedSince, w.LastTriggeredAt = &at, &at
		typ, reason := model.EventThresholdEnforced, "达到上限"
		if t.Mode == model.ModeObserve {
			typ, reason = model.EventThresholdWouldEnf, "本应拒绝"
		}
		e.recordEvent(ctx, tx, typ, t, reason, used)
		dirty = true
	case !full && w.EnforcedSince != nil:
		w.EnforcedSince = nil
		e.recordEvent(ctx, tx, model.EventThresholdRecovered, t, "用量回落到上限以内", used)
		dirty = true
	}
	if full || reqID == "" {
		if dirty {
			if err := store.SaveWindowTx(ctx, tx, t.ID, w); err != nil {
				return nil, err
			}
		}
		if full {
			return &Hit{ThresholdID: t.ID, Name: t.Name, Mode: t.Mode, ResetAt: resetAt}, nil
		}
		return nil, nil
	}
	// 扣减记录对三种语义都写：它是「一次调用只计一次」与「退还计数」的依据（规格 FR-031）。
	err = store.InsertChargeTx(ctx, tx, reqID, t.ID, now, 0)
	if err == nil && t.WindowKind != model.WindowSliding {
		w.Count++
	}
	if err == nil && (dirty || t.WindowKind != model.WindowSliding) {
		err = store.SaveWindowTx(ctx, tx, t.ID, w)
	}
	return nil, err
}

// checkTokens 检查一条 tokens 阈值（FR-061）：调用前只读已用量、判断是否放行，不写扣减。
// token 用量在响应完成后才能确定，所以这是软上限：最后一次放行的调用可能使已用量略超上限。
func (e *Engine) checkTokens(ctx context.Context, tx *sql.Tx, t *model.Threshold, now int64) (*Hit, error) {
	prev, err := store.LoadWindowTx(ctx, tx, t.ID)
	if err != nil {
		return nil, err
	}
	w := &store.WindowRow{}
	if prev != nil {
		*w = *prev
	}
	var used int64
	var resetAt *int64
	switch t.WindowKind {
	case model.WindowSliding:
		since := now - t.WindowSizeMS
		if used, err = store.SumTokensSinceTx(ctx, tx, t.ID, since); err != nil {
			return nil, err
		}
		if used > 0 {
			earliest, ok, err := store.EarliestChargeSinceTx(ctx, tx, t.ID, since)
			if err != nil {
				return nil, err
			}
			if ok {
				at := earliest + t.WindowSizeMS
				resetAt = &at
			}
		}
	case model.WindowFixed, model.WindowCalendar:
		// 没有进行中的窗口时已用量为 0：窗口由第一次记账创建（FR-061），检查不创建。
		if w.End != 0 && now < w.End && (t.WindowKind == model.WindowFixed || now >= w.Start) {
			used = w.Tokens
			resetAt = &w.End
		} else {
			used = 0
		}
	}
	full := used >= t.LimitCount
	dirty := false
	switch {
	case full && w.EnforcedSince == nil:
		at := now
		w.EnforcedSince, w.LastTriggeredAt = &at, &at
		typ, reason := model.EventThresholdEnforced, "达到上限"
		if t.Mode == model.ModeObserve {
			typ, reason = model.EventThresholdWouldEnf, "本应拒绝"
		}
		e.recordEvent(ctx, tx, typ, t, reason, used)
		dirty = true
	case !full && w.EnforcedSince != nil:
		// 上限被调高（FR-036）或窗口已换新时走到这里。
		w.EnforcedSince = nil
		e.recordEvent(ctx, tx, model.EventThresholdRecovered, t, "用量回落到上限以内", used)
		dirty = true
	}
	if dirty {
		if err := store.SaveWindowTx(ctx, tx, t.ID, w); err != nil {
			return nil, err
		}
	}
	if full {
		return &Hit{ThresholdID: t.ID, Name: t.Name, Mode: t.Mode, ResetAt: resetAt}, nil
	}
	return nil, nil
}

// ChargeTokens 把一次调用（或一次尝试）实际消耗的 token 记入一组阈值（FR-061）。
// 只处理计量单位为 tokens 的阈值，其余忽略；input 与 output 都未知时不记账。
// 记账后按最新用量维护「达到上限」与「恢复」事件；reqID 是调用（或所属调用）的请求标识。
func (e *Engine) ChargeTokens(ctx context.Context, reqID string, list []*model.Threshold, input, output *int64, now int64) error {
	var tokens int64
	if input != nil {
		tokens += *input
	}
	if output != nil {
		tokens += *output
	}
	if tokens < 0 {
		tokens = 0
	}
	// 上游没有报告用量时不记账（FR-061）。
	if tokens == 0 {
		return nil
	}
	for _, t := range list {
		if t.Unit != model.UnitTokens {
			continue
		}
		if err := e.chargeTokensOne(ctx, reqID, t, tokens, now); err != nil {
			return err
		}
	}
	return nil
}

// chargeTokensOne 把 tokens 记入一条阈值：滑动窗口写一条带 tokens 的扣减行，
// 固定与日历窗口把用量累加到当前窗口行；跨过上限时记录事件。
func (e *Engine) chargeTokensOne(ctx context.Context, reqID string, t *model.Threshold, tokens, now int64) error {
	tx, err := e.st.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	prev, err := store.LoadWindowTx(ctx, tx, t.ID)
	if err != nil {
		return err
	}
	w := &store.WindowRow{}
	if prev != nil {
		*w = *prev
	}
	recovered := false
	switch t.WindowKind {
	case model.WindowSliding:
		if err := store.InsertChargeTx(ctx, tx, reqID, t.ID, now, tokens); err != nil {
			return err
		}
	case model.WindowFixed:
		if w.End == 0 || now >= w.End {
			recovered = w.EnforcedSince != nil
			w = &store.WindowRow{Start: now, End: now + t.WindowSizeMS}
		}
		w.Tokens += tokens
	case model.WindowCalendar:
		start, end, err := model.CalendarWindow(t.Timezone, t.WindowSizeMS, now)
		if err != nil {
			return err
		}
		// 时钟被回拨到更早的对齐窗口时保留已记录的窗口，不释放额度（规格 FR-038）。
		if w.End == 0 || (w.Start != start && start > w.Start) {
			recovered = w.EnforcedSince != nil
			w = &store.WindowRow{Start: start, End: end}
		}
		w.Tokens += tokens
	}
	if recovered {
		e.recordEvent(ctx, tx, model.EventThresholdRecovered, t, "窗口已重置", w.Tokens)
	}
	var used int64
	if t.WindowKind == model.WindowSliding {
		if used, err = store.SumTokensSinceTx(ctx, tx, t.ID, now-t.WindowSizeMS); err != nil {
			return err
		}
	} else {
		used = w.Tokens
	}
	dirty := false
	switch {
	case used >= t.LimitCount && w.EnforcedSince == nil:
		at := now
		w.EnforcedSince, w.LastTriggeredAt = &at, &at
		typ, reason := model.EventThresholdEnforced, "达到上限"
		if t.Mode == model.ModeObserve {
			typ, reason = model.EventThresholdWouldEnf, "本应拒绝"
		}
		e.recordEvent(ctx, tx, typ, t, reason, used)
		dirty = true
	case used < t.LimitCount && w.EnforcedSince != nil:
		w.EnforcedSince = nil
		e.recordEvent(ctx, tx, model.EventThresholdRecovered, t, "用量回落到上限以内", used)
		dirty = true
	}
	if dirty || t.WindowKind != model.WindowSliding {
		if err := store.SaveWindowTx(ctx, tx, t.ID, w); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// recordEvent 写一条阈值事件。
func (e *Engine) recordEvent(ctx context.Context, tx *sql.Tx, typ model.EventType, t *model.Threshold, reason string, used int64) {
	store.RecordEventTx(ctx, tx, &model.Event{At: e.clock.Now(), Type: typ, ObjectType: string(t.OwnerType),
		ObjectID: t.OwnerID, ObjectName: t.Name, Reason: reason, Source: "auto",
		Detail: model.ToJSON(map[string]int64{"limit": t.LimitCount, "used": used})})
}

// Refund 退还一次调用对它扣减过的所有阈值的计数（规格 FR-031：调用因无成员可用而失败时）。
func (e *Engine) Refund(ctx context.Context, requestID string) error {
	tx, err := e.st.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ids, err := store.ChargedThresholdsTx(ctx, tx, requestID)
	if err != nil {
		return err
	}
	now := e.clock.Now()
	for _, id := range ids {
		t, err := store.ThresholdTx(ctx, tx, id)
		if err != nil {
			if err == store.ErrNotFound {
				continue
			}
			return err
		}
		// tokens 阈值的记账发生在调用结束之后，此时（无成员可用、没有任何尝试）必然没有记账，无需退还。
		if t.Unit == model.UnitTokens {
			continue
		}
		if _, err := store.RefundChargeTx(ctx, tx, requestID, id, now); err != nil {
			return err
		}
		if t.WindowKind == model.WindowSliding {
			continue
		}
		w, err := store.LoadWindowTx(ctx, tx, id)
		if err != nil || w == nil || w.Count == 0 {
			continue
		}
		w.Count--
		if w.Count < t.LimitCount {
			w.EnforcedSince = nil
		}
		if err := store.SaveWindowTx(ctx, tx, id, w); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Usage 返回一条阈值此刻的用量（只读）。used 与 remaining 的含义随阈值的计量单位：
// requests 是次数，tokens 是 token 量（FR-061）。
func (e *Engine) Usage(ctx context.Context, t *model.Threshold, now int64) (model.ThresholdUsage, error) {
	u := model.ThresholdUsage{Remaining: t.LimitCount}
	var used int64
	switch t.WindowKind {
	case model.WindowSliding:
		usedExpr := "COUNT(*)"
		if t.Unit == model.UnitTokens {
			usedExpr = "COALESCE(SUM(tokens), 0)"
		}
		err := e.st.DB().QueryRowContext(ctx, `SELECT `+usedExpr+` FROM call_threshold_charges
			WHERE threshold_id = ? AND charged_at > ? AND refunded_at IS NULL`, t.ID, now-t.WindowSizeMS).Scan(&used)
		if err != nil && err != sql.ErrNoRows {
			return u, err
		}
		var earliest sql.NullInt64
		if err := e.st.DB().QueryRowContext(ctx, `SELECT MIN(charged_at) FROM call_threshold_charges
			WHERE threshold_id = ? AND charged_at > ? AND refunded_at IS NULL`, t.ID, now-t.WindowSizeMS).Scan(&earliest); err == nil && earliest.Valid {
			at := earliest.Int64 + t.WindowSizeMS
			u.ResetAt = &at
		}
	case model.WindowFixed, model.WindowCalendar:
		tx, err := e.st.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return u, err
		}
		w, err := store.LoadWindowTx(ctx, tx, t.ID)
		tx.Rollback()
		if err != nil {
			return u, err
		}
		if w != nil && (t.WindowKind == model.WindowFixed && now < w.End || t.WindowKind == model.WindowCalendar && now < w.End && now >= w.Start) {
			if t.Unit == model.UnitTokens {
				used = w.Tokens
			} else {
				used = w.Count
			}
			u.WindowStart, u.WindowEnd, u.ResetAt = &w.Start, &w.End, &w.End
			u.EnforcedSince, u.LastTriggeredAt = w.EnforcedSince, w.LastTriggeredAt
		}
	}
	u.Used = used
	u.Remaining = t.LimitCount - used
	if u.Remaining < 0 {
		u.Remaining = 0
	}
	return u, nil
}
