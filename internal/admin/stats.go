package admin

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"time"

	"tgw/internal/model"
)

// overview 是 GET /api/overview 的响应（contracts/dashboard-api.md 第 4 节）。
type overview struct {
	Range         rangeResp       `json:"range"`
	Totals        totals          `json:"totals"`
	Upstreams     stateCounts     `json:"upstreams"`
	Models        []modelStats    `json:"models"`
	UpstreamStats []upstreamStats `json:"upstreamStats"`
	NeedsManual   []objectRef     `json:"needsManual"`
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
	Partial     int `json:"partial"`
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

// upstreamStats 是按上游聚合的调用情况统计（data-model.md 第 7 节）。
type upstreamStats struct {
	UpstreamID    int64  `json:"upstreamId"`
	UpstreamName  string `json:"upstreamName"`
	Requests      int64  `json:"requests"`
	Success       int64  `json:"success"`
	Failed        int64  `json:"failed"`
	AvgDurationMS *int64 `json:"avgDurationMs"`
	InputTokens   int64  `json:"inputTokens"`
	OutputTokens  int64  `json:"outputTokens"`
}

type objectRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// failedOutcomes 是 calls 表计入「失败」的结果：失败、无可用成员、流中途失败（data-model.md 第 7 节）。
const failedOutcomes = "('failed','unavailable','midstream_failure')"

// attemptFailedOutcomes 是 call_attempts 表计入「上游侧失败」的结果（不含调用方错误与调用方取消）。
const attemptFailedOutcomes = "('failure','rate_limited','quota_exhausted','credential_invalid','model_not_found','midstream_failure')"

func (a *API) overview(w http.ResponseWriter, r *http.Request) {
	from, to := timeRange(r, a.Clock.Now())
	ctx := r.Context()
	ov := overview{
		Range:         rangeResp{From: from, To: to},
		Models:        []modelStats{},
		UpstreamStats: []upstreamStats{},
		NeedsManual:   []objectRef{},
	}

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
		case model.OutcomeFailed, model.OutcomeMidstreamFailure:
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

	// 历史已落库的 GET /v1/models 或缺少 model 的坏请求可能出现空 model_name，按展示名归一化避免表格空白。
	rows, err = a.Store.DB().QueryContext(ctx, `SELECT token_group_id,
		CASE
			WHEN TRIM(model_name) != '' THEN model_name
			WHEN outcome = 'success' AND attempt_count = 0 THEN '(模型列表)'
			ELSE '(未指定模型)'
		END AS display_name,
		COUNT(*),
		COALESCE(SUM(outcome = 'success'), 0),
		COALESCE(SUM(outcome IN `+failedOutcomes+`), 0),
		COALESCE(SUM(switched), 0), COALESCE(SUM(input_tokens), 0), COALESCE(SUM(output_tokens), 0)
		FROM calls WHERE started_at >= ? AND started_at <= ?
		GROUP BY token_group_id, display_name ORDER BY COUNT(*) DESC, display_name ASC`,
		from, to)
	if err != nil {
		fail(w, err)
		return
	}
	for rows.Next() {
		var ms modelStats
		var gid sql.NullInt64
		if err := rows.Scan(&gid, &ms.ModelName, &ms.Requests, &ms.Success, &ms.Failed, &ms.Switched, &ms.InputTokens, &ms.OutputTokens); err != nil {
			rows.Close()
			fail(w, err)
			return
		}
		if gid.Valid {
			ms.GroupID = gid.Int64
		}
		ov.Models = append(ov.Models, ms)
	}
	rows.Close()

	snap := a.Snap.Load()
	uRows, err := a.Store.DB().QueryContext(ctx, `SELECT a.upstream_id,
		COALESCE(MAX(CASE WHEN TRIM(a.upstream_name) != '' THEN a.upstream_name END), ''),
		COUNT(*),
		COALESCE(SUM(a.outcome = 'success'), 0),
		COALESCE(SUM(a.outcome IN `+attemptFailedOutcomes+`), 0),
		AVG(CASE WHEN a.outcome = 'success' AND a.finished_at >= a.started_at THEN a.finished_at - a.started_at END),
		COALESCE(SUM(a.input_tokens), 0),
		COALESCE(SUM(a.output_tokens), 0)
		FROM call_attempts a
		JOIN calls c ON c.request_id = a.request_id
		WHERE c.started_at >= ? AND c.started_at <= ?
		GROUP BY a.upstream_id
		ORDER BY COUNT(*) DESC, a.upstream_id ASC`, from, to)
	if err != nil {
		fail(w, err)
		return
	}
	defer uRows.Close()
	for uRows.Next() {
		var us upstreamStats
		var uid sql.NullInt64
		var avgDur sql.NullFloat64
		if err := uRows.Scan(&uid, &us.UpstreamName, &us.Requests, &us.Success, &us.Failed, &avgDur, &us.InputTokens, &us.OutputTokens); err != nil {
			fail(w, err)
			return
		}
		if uid.Valid {
			us.UpstreamID = uid.Int64
			if u := snap.Upstreams[us.UpstreamID]; u != nil && u.Name != "" {
				us.UpstreamName = u.Name
			}
		}
		if us.UpstreamName == "" {
			us.UpstreamName = "(未知上游)"
		}
		if avgDur.Valid {
			v := int64(math.Round(avgDur.Float64))
			us.AvgDurationMS = &v
		}
		ov.UpstreamStats = append(ov.UpstreamStats, us)
	}

	// 按上游的服务状态计数：在架、部分可用（只有部分模型在架）、下架、人工下架（规格 FR-013、FR-040）。
	for id, st := range a.Health.Statuses() {
		switch st.State {
		case model.StatePinnedOff:
			ov.Upstreams.PinnedOff++
		case model.StatePartial:
			ov.Upstreams.Partial++
		case model.StateEjected:
			ov.Upstreams.Ejected++
		default:
			ov.Upstreams.Serving++
		}
		if st.NeedsManual {
			ov.Upstreams.NeedsManual++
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
		COALESCE(SUM(outcome = 'success'), 0), COALESCE(SUM(outcome IN `+failedOutcomes+`), 0),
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
	a.Store.DB().QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(outcome = 'success'), 0),
		COALESCE(SUM(outcome IN `+failedOutcomes+`), 0), COALESCE(SUM(switched), 0),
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

// cacheStats 只取成功推理的最后一次尝试。没有报告读取量的样本不进入命中率分母。
func (a *API) cacheStats(w http.ResponseWriter, r *http.Request) {
	from, to := timeRange(r, a.Clock.Now())
	args := []any{from, to}
	filter := ""
	if g := r.URL.Query().Get("groupId"); g != "" {
		id, err := strconv.ParseInt(g, 10, 64)
		if err != nil || id < 1 {
			writeError(w, 400, "bad_group", "groupId 无效")
			return
		}
		filter = " AND c.token_group_id=?"
		args = append(args, id)
	}
	rows, err := a.Store.DB().QueryContext(r.Context(), `SELECT a.upstream_id,MAX(a.upstream_name),a.upstream_model,
 COUNT(*),COUNT(c.cache_read_tokens),SUM(CASE WHEN c.cache_read_tokens>0 THEN 1 ELSE 0 END),
 SUM(CASE WHEN c.cache_read_tokens IS NOT NULL THEN COALESCE(c.input_tokens,0) ELSE 0 END),
 COALESCE(SUM(c.cache_read_tokens),0),COALESCE(SUM(c.cache_write_tokens),0),COUNT(c.cache_write_tokens),
 SUM(c.affinity_hit OR c.affinity_changed),SUM(c.affinity_hit),SUM(c.affinity_changed)
 FROM calls c JOIN call_attempts a ON a.request_id=c.request_id AND a.seq=c.attempt_count
 WHERE c.is_probe=0 AND c.token_group_id IS NOT NULL AND c.outcome='success' AND c.started_at BETWEEN ? AND ?`+filter+`
 GROUP BY a.upstream_id,a.upstream_model ORDER BY 4 DESC,1,3`, args...)
	if err != nil {
		fail(w, err)
		return
	}
	defer rows.Close()
	type result struct {
		UpstreamID     int64  `json:"upstreamId"`
		UpstreamName   string `json:"upstreamName"`
		UpstreamModel  string `json:"upstreamModel"`
		Requests       int64  `json:"requests"`
		Covered        int64  `json:"covered"`
		Hits           int64  `json:"hits"`
		CoveredInput   int64  `json:"coveredInput"`
		Read           int64  `json:"read"`
		Written        int64  `json:"written"`
		WritesReported int64  `json:"writesReported"`
		Bound          int64  `json:"bound"`
		Reused         int64  `json:"reused"`
		Changed        int64  `json:"changed"`
	}
	out := []result{}
	for rows.Next() {
		var b result
		if err := rows.Scan(&b.UpstreamID, &b.UpstreamName, &b.UpstreamModel, &b.Requests, &b.Covered, &b.Hits, &b.CoveredInput, &b.Read, &b.Written, &b.WritesReported, &b.Bound, &b.Reused, &b.Changed); err != nil {
			fail(w, err)
			return
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, out)
}
