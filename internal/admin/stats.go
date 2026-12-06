package admin

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"net/http"
	"sort"
	"time"

	"tgw/internal/model"
)

// overview 是 GET /api/overview 的响应（contracts/dashboard-api.md 第 4 节）。
type overview struct {
	Range       rangeResp    `json:"range"`
	Totals      totals       `json:"totals"`
	Upstreams   stateCounts  `json:"upstreams"`
	Models      []modelStats `json:"models"`
	NeedsManual []objectRef  `json:"needsManual"`
}

type rangeResp struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

// totals 的口径见 data-model.md 第 7 节：被拒绝与调用方取消的调用计入 requests，不计入成功率。
type totals struct {
	Requests          int64 `json:"requests"`
	Success           int64 `json:"success"`
	Failed            int64 `json:"failed"`
	Unavailable       int64 `json:"unavailable"`
	RejectedAuth      int64 `json:"rejectedAuth"`
	RejectedThreshold int64 `json:"rejectedThreshold"`
	Cancelled         int64 `json:"cancelled"`
	Switched          int64 `json:"switched"`
	InputTokens       int64 `json:"inputTokens"`
	OutputTokens      int64 `json:"outputTokens"`
}

type stateCounts struct {
	Serving     int `json:"serving"`
	Ejected     int `json:"ejected"`
	PinnedOff   int `json:"pinnedOff"`
	NeedsManual int `json:"needsManual"`
}

type modelStats struct {
	GroupID      int64  `json:"groupId"`
	ModelName    string `json:"modelName"`
	Requests     int64  `json:"requests"`
	Success      int64  `json:"success"`
	Failed       int64  `json:"failed"`
	Switched     int64  `json:"switched"`
	InputTokens  int64  `json:"inputTokens"`
	OutputTokens int64  `json:"outputTokens"`
}

type objectRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// servedOutcomes 是计入「已受理」的结果：成功、失败、无可用成员、流中途失败。
const served = "('success','failed','unavailable','midstream_failure')"

func (a *API) overview(w http.ResponseWriter, r *http.Request) {
	from, to := timeRange(r, a.Clock.Now())
	ctx := r.Context()
	ov := overview{Range: rangeResp{From: from, To: to}, Models: []modelStats{}, NeedsManual: []objectRef{}}

	rows, err := a.Store.DB().QueryContext(ctx, `SELECT outcome, COUNT(*), COALESCE(SUM(switched), 0),
		COALESCE(SUM(input_tokens), 0), COALESCE(SUM(output_tokens), 0)
		FROM calls WHERE started_at >= ? AND started_at <= ? GROUP BY outcome`, from, to)
	if err != nil {
		fail(w, err)
		return
	}
	for rows.Next() {
		var outcome string
		var n, switched, in, out int64
		if err := rows.Scan(&outcome, &n, &switched, &in, &out); err != nil {
			rows.Close()
			fail(w, err)
			return
		}
		ov.Totals.Requests += n
		ov.Totals.Switched += switched
		ov.Totals.InputTokens += in
		ov.Totals.OutputTokens += out
		switch model.CallOutcome(outcome) {
		case model.OutcomeSuccess:
			ov.Totals.Success += n
		case model.OutcomeFailed:
			ov.Totals.Failed += n
		case model.OutcomeUnavailable:
			ov.Totals.Unavailable += n
		case model.OutcomeRejectedAuth, model.OutcomeRejectedModel, model.OutcomeRejectedBadRequest:
			ov.Totals.RejectedAuth += n
		case model.OutcomeRejectedThreshold:
			ov.Totals.RejectedThreshold += n
		case model.OutcomeCancelled:
			ov.Totals.Cancelled += n
		}
	}
	rows.Close()

	rows, err = a.Store.DB().QueryContext(ctx, `SELECT token_group_id, model_name, COUNT(*),
		COALESCE(SUM(outcome IN ('success')), 0), COALESCE(SUM(outcome IN `+served+`) AND outcome != 'success', 0),
		COALESCE(SUM(switched), 0), COALESCE(SUM(input_tokens), 0), COALESCE(SUM(output_tokens), 0)
		FROM calls WHERE started_at >= ? AND started_at <= ? GROUP BY token_group_id, model_name ORDER BY COUNT(*) DESC`,
		from, to)
	if err != nil {
		fail(w, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var ms modelStats
		var gid sql.NullInt64
		if err := rows.Scan(&gid, &ms.ModelName, &ms.Requests, &ms.Success, &ms.Failed, &ms.Switched, &ms.InputTokens, &ms.OutputTokens); err != nil {
			fail(w, err)
			return
		}
		if gid.Valid {
			ms.GroupID = gid.Int64
		}
		ov.Models = append(ov.Models, ms)
	}

	snap := a.Snap.Load()
	for id, rt := range a.Health.All() {
		switch {
		case rt.PinnedOff:
			ov.Upstreams.PinnedOff++
		case rt.AutoState == model.AutoEjected:
			ov.Upstreams.Ejected++
		default:
			ov.Upstreams.Serving++
		}
		if rt.NeedsManual {
			name := ""
			if u := snap.Upstreams[id]; u != nil {
				name = u.Name
			}
			ov.NeedsManual = append(ov.NeedsManual, objectRef{ID: id, Name: name})
		}
	}
	writeJSON(w, http.StatusOK, ov)
}

type seriesPoint struct {
	BucketStart int64 `json:"bucketStart"`
	Requests    int64 `json:"requests"`
	Success     int64 `json:"success"`
	Failed      int64 `json:"failed"`
	Switched    int64 `json:"switched"`
}

// series 处理 GET /api/stats/series：按时间桶的调用量。
func (a *API) series(w http.ResponseWriter, r *http.Request) {
	from, to := timeRange(r, a.Clock.Now())
	bucket := int64(3_600_000)
	if r.URL.Query().Get("bucket") == "day" {
		bucket = 86_400_000
	}
	args := []any{bucket, bucket, from, to}
	filter := ""
	if g := r.URL.Query().Get("groupId"); g != "" {
		var gid int64
		if _, err := fmt.Sscan(g, &gid); err != nil {
			writeError(w, http.StatusBadRequest, "bad_group", "groupId 无效")
			return
		}
		filter = " AND token_group_id = ?"
		args = append(args, gid)
	}
	rows, err := a.Store.DB().QueryContext(r.Context(), `SELECT (started_at / ?) * ?, COUNT(*),
		COALESCE(SUM(outcome IN ('success')), 0), COALESCE(SUM(outcome IN `+served+`) AND outcome != 'success', 0),
		COALESCE(SUM(switched), 0) FROM calls WHERE started_at >= ? AND started_at <= ?`+filter+` GROUP BY 1 ORDER BY 1`, args...)
	if err != nil {
		fail(w, err)
		return
	}
	defer rows.Close()
	out := []seriesPoint{}
	for rows.Next() {
		var p seriesPoint
		if err := rows.Scan(&p.BucketStart, &p.Requests, &p.Success, &p.Failed, &p.Switched); err != nil {
			fail(w, err)
			return
		}
		out = append(out, p)
	}
	writeJSON(w, http.StatusOK, out)
}

// groupStats 是 token group 的调用统计。
type groupStats struct {
	Requests      int64   `json:"requests"`
	Success       int64   `json:"success"`
	Failed        int64   `json:"failed"`
	Switched      int64   `json:"switched"`
	AvgDurationMS int64   `json:"avgDurationMs"`
	P95DurationMS int64   `json:"p95DurationMs"`
	InputTokens   int64   `json:"inputTokens"`
	OutputTokens  int64   `json:"outputTokens"`
	Durations     []int64 `json:"-"`
}

func (a *API) groupStats(ctx context.Context, groupID int64, from, to int64) groupStats {
	var gs groupStats
	a.Store.DB().QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(outcome IN ('success')), 0),
		COALESCE(SUM(outcome IN `+served+`) AND outcome != 'success', 0), COALESCE(SUM(switched), 0),
		COALESCE(SUM(input_tokens), 0), COALESCE(SUM(output_tokens), 0)
		FROM calls WHERE token_group_id = ? AND started_at >= ? AND started_at <= ?`, groupID, from, to).
		Scan(&gs.Requests, &gs.Success, &gs.Failed, &gs.Switched, &gs.InputTokens, &gs.OutputTokens)
	rows, err := a.Store.DB().QueryContext(ctx, `SELECT finished_at - started_at FROM calls
		WHERE token_group_id = ? AND outcome = 'success' AND started_at >= ? AND started_at <= ?`, groupID, from, to)
	if err != nil {
		return gs
	}
	defer rows.Close()
	for rows.Next() {
		var d int64
		if rows.Scan(&d) == nil && d >= 0 {
			gs.Durations = append(gs.Durations, d)
		}
	}
	if n := len(gs.Durations); n > 0 {
		var sum int64
		for _, d := range gs.Durations {
			sum += d
		}
		gs.AvgDurationMS = sum / int64(n)
		sort.Slice(gs.Durations, func(i, j int) bool { return gs.Durations[i] < gs.Durations[j] })
		idx := int(math.Ceil(0.95*float64(n))) - 1
		if idx < 0 {
			idx = 0
		}
		gs.P95DurationMS = gs.Durations[idx]
	}
	return gs
}

// timeRange 解析 from、to 查询参数；省略时默认最近 24 小时。
func timeRange(r *http.Request, now int64) (from, to int64) {
	to = now
	if v := r.URL.Query().Get("to"); v != "" {
		if p, err := time.Parse(time.RFC3339, v); err == nil {
			to = p.UnixMilli()
		} else if _, err := fmt.Sscan(v, &to); err != nil {
			to = now
		}
	}
	from = to - 86_400_000
	if v := r.URL.Query().Get("from"); v != "" {
		if p, err := time.Parse(time.RFC3339, v); err == nil {
			from = p.UnixMilli()
		} else if _, err := fmt.Sscan(v, &from); err != nil {
			from = to - 86_400_000
		}
	}
	return from, to
}
