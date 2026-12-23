package integration

// 本文件对应 2026-12-21 的修订「健康判定按模型进行」（规格 FR-013 到 FR-020、FR-025、FR-049，data-model.md 2.10 节）：
// 用真实流量、看板接口与数据库验证按模型的下架、「部分可用」、逐个模型的检测、配额试探与到期的主动推进。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/tools/fakeupstream/fakeupstream"
)

type modelRuntime struct {
	Model          string `json:"model"`
	EffectiveState string `json:"effectiveState"`
	Reason         string `json:"reason"`
	Since          *int64 `json:"since"`
	RecoverAt      *int64 `json:"recoverAt"`
	NextTrialAt    *int64 `json:"nextTrialAt"`
	BackoffUntil   *int64 `json:"backoffUntil"`
	InRecovery     bool   `json:"inRecovery"`
	NeedsManual    bool   `json:"needsManual"`
}

type upstreamRuntime struct {
	EffectiveState string         `json:"effectiveState"`
	Reason         string         `json:"reason"`
	Since          *int64         `json:"since"`
	RecoverAt      *int64         `json:"recoverAt"`
	InRecovery     bool           `json:"inRecovery"`
	NeedsManual    bool           `json:"needsManual"`
	LastErrorHint  string         `json:"lastErrorHint"`
	Models         []modelRuntime `json:"models"`
}

func (rt upstreamRuntime) model(name string) modelRuntime {
	for _, m := range rt.Models {
		if m.Model == name {
			return m
		}
	}
	return modelRuntime{}
}

// runtimeOf 读取上游页接口里某个上游的运行状态（contracts/dashboard-api.md 第 5 节）。
func (e *Env) runtimeOf(id int64) upstreamRuntime {
	e.t.Helper()
	var list []struct {
		ID      int64           `json:"id"`
		Runtime upstreamRuntime `json:"runtime"`
	}
	e.decode(e.API(http.MethodGet, "/api/upstreams", nil), &list)
	for _, u := range list {
		if u.ID == id {
			return u.Runtime
		}
	}
	e.t.Fatalf("上游列表里没有 %d", id)
	return upstreamRuntime{}
}

// eventsOf 读取某个上游的某类事件。事件由健康状态机的后台协程异步落库，先等它交付完。
func (e *Env) eventsOf(id int64, typ string) []model.Event {
	e.t.Helper()
	e.Health.Drain()
	var page struct {
		Items []model.Event `json:"items"`
	}
	e.decode(e.API(http.MethodGet, fmt.Sprintf("/api/events?objectType=upstream&objectId=%d&type=%s&pageSize=200", id, typ), nil), &page)
	return page.Items
}

const chatPong = `{"id":"chatcmpl-x","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"pong"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":1,"total_tokens":6}}`

// TestPerModelProbeCoversEveryModel 对应规格 FR-025 与 User Story 8 场景 1、6：立即检测对每个模型各发一次请求，
// 逐个模型给出结果；模型不存在只下架那一个模型，上游显示「部分可用」，其余模型照常承接调用。
func TestPerModelProbeCoversEveryModel(t *testing.T) {
	e := New(t)
	const okModel, missing = "vendor-ok", "vendor-missing"
	var mu sync.Mutex
	var seen []string
	vendor := e.Custom("vendor", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Model string `json:"model"`
		}
		json.Unmarshal(body, &req)
		mu.Lock()
		seen = append(seen, req.Model)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if req.Model == missing {
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"error":{"message":"model not found","type":"invalid_request_error","code":"model_not_found"}}`)
			return
		}
		io.WriteString(w, chatPong)
	})
	// 模型列表里把不存在的模型放在前面：结果的顺序要跟列表一致。
	uid := e.AddUpstream("vendor", vendor.URL(), model.ProtocolOpenAI, missing, okModel)
	g := e.AddGroup("vendor-all", Member{Upstream: uid, Model: missing, Weight: 1}, Member{Upstream: uid, Model: okModel, Weight: 1})
	_, key := e.AddKey("k", g)

	type result struct {
		Model       string `json:"model"`
		OK          bool   `json:"ok"`
		Status      int    `json:"status"`
		DurationMS  int64  `json:"durationMs"`
		InputTokens *int64 `json:"inputTokens"`
		ErrorHint   string `json:"errorHint"`
	}
	var r struct {
		OK          bool     `json:"ok"`
		Status      int      `json:"status"`
		DurationMS  int64    `json:"durationMs"`
		InputTokens *int64   `json:"inputTokens"`
		ErrorHint   string   `json:"errorHint"`
		Results     []result `json:"results"`
	}
	e.decode(e.API(http.MethodPost, idPath("/api/upstreams/", uid, "/probe"), nil), &r)
	if r.OK || r.Status != http.StatusNotFound || r.ErrorHint == "" || r.DurationMS < 0 {
		t.Errorf("有模型失败时汇总应为失败：%+v", r)
	}
	if len(r.Results) != 2 || r.Results[0].Model != missing || r.Results[1].Model != okModel {
		t.Fatalf("应按模型列表的顺序逐个模型给出结果：%+v", r.Results)
	}
	if bad := r.Results[0]; bad.OK || bad.Status != http.StatusNotFound || bad.ErrorHint == "" {
		t.Errorf("不存在的模型应检测失败并带错误摘要：%+v", bad)
	}
	if good := r.Results[1]; !good.OK || good.Status != http.StatusOK || good.InputTokens == nil || *good.InputTokens == 0 {
		t.Errorf("正常的模型应检测成功并带用量：%+v", good)
	}
	if r.InputTokens == nil || *r.InputTokens != *r.Results[1].InputTokens {
		t.Errorf("汇总的 token 数应是各模型之和：%+v", r)
	}
	// 每个模型各有一条探测记录，模型名写明是哪个模型的探测。
	var probes []string
	for _, c := range e.Calls() {
		if c.IsProbe {
			probes = append(probes, c.ModelName)
		}
	}
	want := []string{"(探测) vendor/" + missing, "(探测) vendor/" + okModel}
	if strings.Join(probes, "|") != strings.Join(want, "|") {
		t.Errorf("每个模型应各有一条探测记录：得到 %v，应为 %v", probes, want)
	}
	// 事件指向具体的模型。
	if evs := e.eventsOf(uid, "probe_finished"); len(evs) != 2 || !strings.Contains(evs[0].Detail, missing) || !strings.Contains(evs[1].Detail, okModel) {
		t.Errorf("每个模型应各有一条探测完成事件，并写明模型：%+v", evs)
	}
	if evs := e.eventsOf(uid, "upstream_ejected"); len(evs) != 1 || !strings.Contains(evs[0].Detail, `"model":"`+missing+`"`) {
		t.Errorf("应有一条针对 missing 模型的下架事件：%+v", evs)
	}
	// 上游是「部分可用」：missing 已下架并需人工处理，ok 照常在架。
	rt := e.runtimeOf(uid)
	if rt.EffectiveState != "partial" || rt.Reason != "" || !rt.NeedsManual || len(rt.Models) != 2 {
		t.Errorf("上游应显示为部分可用：%+v", rt)
	}
	if m := rt.model(missing); m.EffectiveState != "ejected" || m.Reason != "model_not_found" || !m.NeedsManual || m.Since == nil {
		t.Errorf("missing 应是已下架、需人工处理：%+v", m)
	}
	if m := rt.model(okModel); m.EffectiveState != "serving" || m.Reason != "" || m.NeedsManual {
		t.Errorf("ok 应是在架：%+v", m)
	}
	// token group 的两条成员一条在架、一条下架。
	var group struct {
		Members []struct {
			UpstreamModel  string `json:"upstreamModel"`
			EffectiveState string `json:"effectiveState"`
			Reason         string `json:"reason"`
		} `json:"members"`
	}
	e.decode(e.API(http.MethodGet, idPath("/api/groups/", g, ""), nil), &group)
	for _, m := range group.Members {
		wantState, wantReason := "serving", ""
		if m.UpstreamModel == missing {
			wantState, wantReason = "ejected", "model_not_found"
		}
		if m.EffectiveState != wantState || m.Reason != wantReason {
			t.Errorf("成员 %s 的状态不对：%+v", m.UpstreamModel, m)
		}
	}
	// 总览：一个部分可用的上游，其中一个模型需要人工处理。
	var ov struct {
		Upstreams struct {
			Serving     int `json:"serving"`
			Partial     int `json:"partial"`
			Ejected     int `json:"ejected"`
			NeedsManual int `json:"needsManual"`
		} `json:"upstreams"`
	}
	e.decode(e.API(http.MethodGet, "/api/overview", nil), &ov)
	if ov.Upstreams.Serving != 0 || ov.Upstreams.Partial != 1 || ov.Upstreams.Ejected != 0 || ov.Upstreams.NeedsManual != 1 {
		t.Errorf("总览应计为一个部分可用的上游：%+v", ov.Upstreams)
	}
	// 调用照常成功，并且只落在在架的模型上。
	mu.Lock()
	before := len(seen)
	mu.Unlock()
	for i := 0; i < 10; i++ {
		e.wants(e.Chat(key, "vendor-all", false), http.StatusOK, "部分可用的上游仍能承接调用")
	}
	mu.Lock()
	used := append([]string(nil), seen[before:]...)
	mu.Unlock()
	if len(used) != 10 {
		t.Errorf("调用应全部落在 vendor 上，得到 %v", used)
	}
	for _, m := range used {
		if m != okModel {
			t.Errorf("下架的模型不应再被请求：得到 %v", used)
			break
		}
	}
	// 再检测一次：重复的 404 不重复记下架事件。
	e.decode(e.API(http.MethodPost, idPath("/api/upstreams/", uid, "/probe"), nil), &r)
	if evs := e.eventsOf(uid, "upstream_ejected"); len(evs) != 1 {
		t.Errorf("重复的模型不存在不应再记下架事件：%+v", evs)
	}
	if evs := e.eventsOf(uid, "probe_finished"); len(evs) != 4 {
		t.Errorf("每次检测每个模型各记一条探测完成事件，得到 %d 条", len(evs))
	}
}

// quotaVendor 是一个可以在「配额耗尽」与「正常」之间切换的上游：配额耗尽时返回 429，
// 带 retryAfterSec 秒后的重置时间（智谱 1316 的特征）。
func quotaVendor(e *Env, quota *int32, hits *int64, retryAfterSec int) *Fake {
	return e.Custom("plan", func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt64(hits, 1)
		w.Header().Set("Content-Type", "application/json")
		if atomic.LoadInt32(quota) == 1 {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfterSec))
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"error":{"code":"1316","message":"已达到 5 小时使用上限"}}`)
			return
		}
		io.WriteString(w, chatPong)
	})
}

// TestPerModelProbeSuccessRelistsQuotaEjectedModel 对应规格 FR-025（User Story 8 场景 5）与 FR-020：
// 配额耗尽下架的模型，检测成功就立即上架；检测仍返回配额耗尽时保持下架，不重复记事件。
// 重置时间之前没有可用成员时，503 的可重试提示指向下一次试探，而不是两小时后的重置时间。
func TestPerModelProbeSuccessRelistsQuotaEjectedModel(t *testing.T) {
	e := New(t)
	var quota int32 = 1
	var hits int64
	uid := e.AddUpstream("plan", quotaVendor(e, &quota, &hits, 7200).URL(), model.ProtocolOpenAI, modelFake)
	g := e.AddGroup("plan", Member{Upstream: uid, Model: modelFake})
	_, key := e.AddKey("k", g)

	start := e.Clock.Now()
	e.wants(e.Chat(key, "plan", false), http.StatusBadGateway, "配额耗尽")
	rt := e.runtimeOf(uid)
	if m := rt.model(modelFake); rt.EffectiveState != "ejected" || m.Reason != "quota_exhausted" || m.Since == nil || *m.Since != start ||
		m.RecoverAt == nil || *m.RecoverAt-start != 7_200_000 || m.NextTrialAt == nil || *m.NextTrialAt-start != 600_000 {
		t.Errorf("配额耗尽应下架到上游给的重置时间，并记下 10 分钟后的下一次试探：%+v", rt)
	}
	r := e.Chat(key, "plan", false)
	e.wants(r, http.StatusServiceUnavailable, "等待试探期间没有可用成员")
	if got := retryAfter(r); got != "600" {
		t.Errorf("可重试提示应指向 10 分钟后的下一次试探，得到 %q", got)
	}

	// 检测仍返回配额耗尽：保持下架，下架开始时间不变，不重复记事件。
	e.Advance(time.Minute)
	if pr := e.probe(uid); pr.OK || pr.Status != http.StatusTooManyRequests {
		t.Errorf("上游仍配额耗尽时检测应失败：%+v", pr)
	}
	if rt := e.runtimeOf(uid); rt.model(modelFake).Since == nil || *rt.model(modelFake).Since != start {
		t.Errorf("重复的配额耗尽不应改写下架开始时间：%+v", rt)
	}
	if evs := e.eventsOf(uid, "upstream_ejected"); len(evs) != 1 {
		t.Errorf("重复的配额耗尽不应再记下架事件：%+v", evs)
	}
	// 上游恢复后检测成功：立即上架并进入恢复期，不必等到重置时间。
	atomic.StoreInt32(&quota, 0)
	if pr := e.probe(uid); !pr.OK || len(pr.Results) != 1 || !pr.Results[0].OK {
		t.Errorf("上游恢复后检测应成功：%+v", pr)
	}
	if rt := e.runtimeOf(uid); rt.EffectiveState != "serving" || !rt.InRecovery {
		t.Errorf("检测成功应使模型立即上架并进入恢复期：%+v", rt)
	}
	if evs := e.eventsOf(uid, "upstream_relisted"); len(evs) != 1 || evs[0].Reason != "检测成功" ||
		!strings.Contains(evs[0].Detail, `"model":"`+modelFake+`"`) {
		t.Errorf("应记一条「检测成功」的上架事件，并写明模型：%+v", evs)
	}
	e.wants(e.Chat(key, "plan", false), http.StatusOK, "上架后的调用")
}

// TestPerModelQuotaTrialWithRealTraffic 对应规格 FR-020（User Story 2 场景 17）：配额耗尽下架后，每满一个试探间隔
// 放行一次调用作为试探；试探失败保持下架并重新计时，成功则上架并进入恢复期。
func TestPerModelQuotaTrialWithRealTraffic(t *testing.T) {
	e := New(t)
	var quota int32 = 1
	var hits int64
	uid := e.AddUpstream("plan", quotaVendor(e, &quota, &hits, 7200).URL(), model.ProtocolOpenAI, modelFake)
	g := e.AddGroup("plan", Member{Upstream: uid, Model: modelFake})
	_, key := e.AddKey("k", g)

	start := e.Clock.Now()
	e.wants(e.Chat(key, "plan", false), http.StatusBadGateway, "配额耗尽")
	// 未满试探间隔：不分配调用。
	e.Advance(10*time.Minute - time.Second)
	e.wants(e.Chat(key, "plan", false), http.StatusServiceUnavailable, "未满试探间隔")
	if atomic.LoadInt64(&hits) != 1 {
		t.Errorf("未满试探间隔不应请求上游，得到 %d 次", hits)
	}
	// 满一个间隔：放行一次试探。上游仍配额耗尽，保持下架并从这一刻重新计时。
	e.Advance(time.Second)
	trialAt := e.Clock.Now()
	e.wants(e.Chat(key, "plan", false), http.StatusBadGateway, "试探：上游仍配额耗尽")
	if atomic.LoadInt64(&hits) != 2 {
		t.Errorf("满一个试探间隔应放行一次试探，得到 %d 次请求", hits)
	}
	rt := e.runtimeOf(uid)
	if m := rt.model(modelFake); rt.EffectiveState != "ejected" || m.Since == nil || *m.Since != start ||
		m.NextTrialAt == nil || *m.NextTrialAt-trialAt != 600_000 || m.RecoverAt == nil || *m.RecoverAt-trialAt != 7_200_000 {
		t.Errorf("试探失败后应保持下架，开始时间不变，重新计时：%+v", rt)
	}
	if evs := e.eventsOf(uid, "upstream_ejected"); len(evs) != 1 {
		t.Errorf("试探失败不应再记下架事件：%+v", evs)
	}
	// 再满一个间隔，上游已恢复：试探成功，上架并进入恢复期。
	e.Advance(10 * time.Minute)
	atomic.StoreInt32(&quota, 0)
	e.wants(e.Chat(key, "plan", false), http.StatusOK, "试探成功")
	if atomic.LoadInt64(&hits) != 3 {
		t.Errorf("试探应恰好向上游发一次请求，得到 %d 次", hits)
	}
	if rt := e.runtimeOf(uid); rt.EffectiveState != "serving" || !rt.InRecovery {
		t.Errorf("试探成功后应上架并进入恢复期：%+v", rt)
	}
	if evs := e.eventsOf(uid, "upstream_relisted"); len(evs) != 1 || evs[0].Reason != "试探成功" {
		t.Errorf("应记一条「试探成功」的上架事件：%+v", evs)
	}
}

// TestTimeBasedTransitionsWithoutTraffic 对应规格 FR-049：到期的迁移由系统主动推进，不依赖新请求。
// 真实进程里的每秒循环在端到端演练里验证（tests/drill/per_model_test.go 的 TestS2QuotaResetsWithoutTraffic）；
// 这里直接调用同一个方法，并核对看板接口与落盘的结果。
func TestTimeBasedTransitionsWithoutTraffic(t *testing.T) {
	e := New(t)
	a, uid, key := e.solo("tick")
	// 限流退避 20 秒。
	a.Set(fakeupstream.ModeRateLimit, func(c *fakeupstream.Control) { c.RetryAfter = 20 })
	e.wants(e.Chat(key, "tick", false), http.StatusBadGateway, "被限流")
	if rt := e.runtimeOf(uid); rt.model(modelFake).BackoffUntil == nil {
		t.Fatalf("限流后应有退避截止时间：%+v", rt)
	}
	// 配额耗尽，上游给的重置时间是一分钟后（早于试探间隔）。
	var quota int32 = 1
	var hits int64
	up := e.AddUpstream("plan", quotaVendor(e, &quota, &hits, 60).URL(), model.ProtocolOpenAI, modelFake)
	gp := e.AddGroup("plan", Member{Upstream: up, Model: modelFake})
	_, pkey := e.AddKey("pk", gp)
	e.wants(e.Chat(pkey, "plan", false), http.StatusBadGateway, "配额耗尽")
	requests := len(e.Calls())

	// 之后没有任何调用或检测：只靠主动推进。
	e.Advance(time.Minute)
	e.Health.RefreshAll()
	if len(e.Calls()) != requests {
		t.Errorf("主动推进不应产生调用记录")
	}
	if rt := e.runtimeOf(uid); rt.model(modelFake).BackoffUntil != nil {
		t.Errorf("退避结束后应清掉退避标记：%+v", rt)
	}
	if rt := e.runtimeOf(up); rt.EffectiveState != "serving" {
		t.Errorf("配额下架到期后应自动上架：%+v", rt)
	}
	if evs := e.eventsOf(up, "upstream_relisted"); len(evs) != 1 || evs[0].Reason != "窗口已重置" {
		t.Errorf("到期上架应记「窗口已重置」的事件：%+v", evs)
	}
	members, err := e.Store.LoadMemberRuntimes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, mc := range members {
		if mc.AutoState != model.AutoServing || mc.RecoverAt != nil || mc.BackoffUntil != nil {
			t.Errorf("推进后的状态应落盘：%+v", mc)
		}
	}
}

// TestMiniMaxQuotaCodeInMessage：2026-12-23 线上见到的 MiniMax 429 把业务码 (2056) 写在文案末尾，
// 要按配额耗尽下架（规格 FR-021）；模型都不可用时上游显示「下架」（规格 FR-013）。
func TestMiniMaxQuotaCodeInMessage(t *testing.T) {
	e := New(t)
	up := e.Custom("mm", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		io.WriteString(w, `{"error":{"message":"已达到 Token Plan 用量上限：请升级 Token Plan 套餐或购买积分补充用量。 (2056)","type":"rate_limit_error"}}`)
	})
	uid := e.AddUpstream("mm", up.URL(), model.ProtocolOpenAI, modelFake, "second")
	g := e.AddGroup("mm", Member{Upstream: uid, Model: modelFake}, Member{Upstream: uid, Model: "second"})
	_, key := e.AddKey("k", g)
	e.wants(e.Chat(key, "mm", false), http.StatusBadGateway, "配额耗尽")
	c := e.lastDetail()
	if len(c.Attempts) != 2 || c.Attempts[0].Outcome != model.AttemptQuotaExhausted || c.Attempts[1].Outcome != model.AttemptQuotaExhausted {
		t.Fatalf("两个模型都应归为配额耗尽：%+v", c.Attempts)
	}
	rt := e.runtimeOf(uid)
	if rt.EffectiveState != "ejected" {
		t.Fatalf("模型都被配额耗尽下架后上游应显示下架：%+v", rt)
	}
	for _, m := range rt.Models {
		if m.EffectiveState != "ejected" || m.Reason != "quota_exhausted" {
			t.Errorf("模型 %s 应按配额耗尽下架：%+v", m.Model, m)
		}
	}
}
