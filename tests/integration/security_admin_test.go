package integration

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/tools/fakeupstream/fakeupstream"
)

// TestDashboardAccessProtection 对应规格 FR-058 与 contracts/dashboard-api.md 第 2 节：
// 会话令牌、来源校验、Host 校验、不发 CORS 头。
func TestDashboardAccessProtection(t *testing.T) {
	e := New(t)
	_, _, key := e.solo("sec")
	body := e.json(map[string]any{"name": "new-key", "groupIds": []int64{groupIDByName(e, "sec")}})
	self := "http://" + strings.TrimPrefix(e.Server.URL, "http://")

	e.wants(e.Raw(http.MethodPost, "/api/keys", "", body, nil), http.StatusUnauthorized, "缺少会话令牌")
	e.wants(e.Raw(http.MethodPost, "/api/keys", "", body, map[string]string{"X-TGW-Session": "wrong"}), http.StatusUnauthorized, "错误的会话令牌")
	e.wants(e.Raw(http.MethodPost, "/api/keys", "", body, map[string]string{"X-TGW-Session": key}), http.StatusUnauthorized, "对外 Key 不能当作会话令牌")
	e.wants(e.Raw(http.MethodPost, "/api/keys", "", body, map[string]string{"X-TGW-Session": e.Token,
		"Sec-Fetch-Site": "cross-site"}), http.StatusForbidden, "跨站请求")
	e.wants(e.Raw(http.MethodPost, "/api/keys", "", body, map[string]string{"X-TGW-Session": e.Token,
		"Origin": "https://evil.example"}), http.StatusForbidden, "跨源的 Origin")
	e.wants(e.Raw(http.MethodPost, "/api/keys", "", body, map[string]string{"X-TGW-Session": e.Token,
		"Origin": self}), http.StatusCreated, "同源的 Origin")

	// Host 必须是 localhost 或 IP 字面量（防 DNS 重绑定）；读操作也生效。
	for _, host := range []string{"evil.example:8787", "tgw.local", "127.0.0.1.evil.example:8787"} {
		e.wants(e.RawHost(host, http.MethodGet, "/api/health", "", nil, nil), http.StatusForbidden, "Host="+host)
		e.wants(e.RawHost(host, http.MethodGet, "/api/overview", "", nil, nil), http.StatusForbidden, "读操作同样校验 Host="+host)
	}
	for _, host := range []string{"127.0.0.1:8787", "localhost:8787", "[::1]:8787", "192.168.1.20:8787"} {
		e.wants(e.RawHost(host, http.MethodGet, "/api/health", "", nil, nil), http.StatusOK, "Host="+host)
	}
	// 任何响应都不带 CORS 头：其他网页无法读取看板接口的响应。
	r := e.Raw(http.MethodGet, "/api/session", "", nil, map[string]string{"Origin": "https://evil.example"})
	for k := range r.Header {
		if strings.HasPrefix(strings.ToLower(k), "access-control-") {
			t.Errorf("不应返回 CORS 响应头：%v", r.Header)
		}
	}
	// 看板页面的静态托管：已构建时返回单页应用的入口页；尚未构建时给出明确的说明页。
	page := e.Raw(http.MethodGet, "/", "", nil, nil)
	switch page.Status {
	case http.StatusOK:
		if !strings.Contains(string(page.Body), "<div id=\"root\"></div>") {
			t.Errorf("已构建时应返回单页应用的入口页：%s", page.Body[:min(len(page.Body), 200)])
		}
	case http.StatusServiceUnavailable:
		if !strings.Contains(string(page.Body), "尚未构建") {
			t.Errorf("看板未构建时应返回说明页：%s", page.Body[:min(len(page.Body), 200)])
		}
	default:
		t.Errorf("看板首页的状态码不对：%d", page.Status)
	}
}

// TestNoCredentialLeak 对应规格 FR-053～FR-056 与成功标准 SC-008、SC-010：
// 上游凭据与对外 Key 的明文不出现在响应、看板接口与落盘的数据里；可用性类错误不带上游信息。
func TestNoCredentialLeak(t *testing.T) {
	e := New(t)
	const upstreamCred = "sk-upstream-SECRET-9f3a7c"
	a := e.FakeUpstream("A", fakeupstream.ProtoOpenAI)
	var created struct {
		ID int64 `json:"id"`
	}
	e.decode(e.API(http.MethodPost, "/api/upstreams", map[string]any{"name": "A", "baseUrl": a.URL(),
		"protocol": "openai", "credential": upstreamCred, "models": []string{modelFake}}), &created)
	dead := e.AddUpstream("dead", e.DeadPort(), model.ProtocolOpenAI, modelFake)
	g := e.AddGroup("leak", Member{Upstream: created.ID, Model: modelFake}, Member{Upstream: dead, Model: modelFake})
	kid, key := e.AddKey("k", g)

	// 上游自己的错误文案（可用性类错误不应把它带给调用方）。
	var gatewayBodies []string
	gatewayBodies = append(gatewayBodies, e.wants(e.Chat(key, "leak", false), http.StatusOK, "正常调用"))
	gatewayBodies = append(gatewayBodies, e.wants(e.Chat(key, "leak", false), http.StatusOK, "又一次正常调用"))

	// 上游自己的错误文案（可用性类错误不应把它带给调用方）。
	a.Set(fakeupstream.ModeStatus500)
	resp, _ := e.Client.Post(a.URL()+"/v1/chat/completions", "application/json", strings.NewReader(`{"model":"x","messages":[]}`))
	vendorErr, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	vendorMsg := vendorErr
	if i := strings.Index(string(vendorErr), `"message":"`); i >= 0 {
		rest := string(vendorErr)[i+len(`"message":"`):]
		vendorMsg = []byte(rest[:strings.Index(rest, `"`)])
	}

	e.until("两个上游都下架", 12, func() bool {
		gatewayBodies = append(gatewayBodies, e.wants(e.Chat(key, "leak", false), http.StatusBadGateway, "失败的调用"))
		return e.Runtime(created.ID).AutoState == model.AutoEjected && e.Runtime(dead).AutoState == model.AutoEjected
	})
	gatewayBodies = append(gatewayBodies, e.wants(e.Chat(key, "leak", false), http.StatusServiceUnavailable, "无可用成员"))
	gatewayBodies = append(gatewayBodies, e.wants(e.Chat(key, "leak", true), http.StatusServiceUnavailable, "无可用成员时的流式请求"))

	// 等冷却结束、上游恢复：第一次调用用掉仅有的 1 次额度，之后被阈值拒绝。
	e.AddThreshold(onKey(kid, "1 次", model.WindowFixed, model.HourMS, 1))
	a.Set(fakeupstream.ModeOK)
	e.Advance(40 * time.Second)
	gatewayBodies = append(gatewayBodies, e.wants(e.Chat(key, "leak", false), http.StatusOK, "额度内的调用"))
	gatewayBodies = append(gatewayBodies, e.wants(e.Chat(key, "leak", false), http.StatusTooManyRequests, "阈值拒绝"))
	gatewayBodies = append(gatewayBodies, e.wants(e.Chat("sk-tgw-wrong", "leak", false), http.StatusUnauthorized, "无效的 Key"))
	gatewayBodies = append(gatewayBodies, e.wants(e.Chat(key, "nope", false), http.StatusNotFound, "模型不存在"))
	gatewayBodies = append(gatewayBodies, e.wants(e.Raw(http.MethodPost, "/v1/chat/completions", key, []byte("bad"), nil), http.StatusBadRequest, "请求体不合法"))

	for i, b := range gatewayBodies {
		if strings.Contains(b, upstreamCred) || strings.Contains(b, key) {
			t.Errorf("第 %d 个响应里出现了凭据明文", i)
		}
		if strings.Contains(b, a.URL()) || strings.Contains(b, "127.0.0.1:") {
			t.Errorf("第 %d 个响应里出现了上游地址：%s", i, b)
		}
		if len(vendorMsg) > 8 && strings.Contains(b, string(vendorMsg)) {
			t.Errorf("第 %d 个响应里出现了上游的错误文案：%s", i, b)
		}
	}

	// 看板接口与调用记录里没有凭据明文。
	var adminBodies []string
	for _, path := range []string{"/api/upstreams", "/api/keys", "/api/calls", "/api/events", "/api/overview",
		"/api/groups", "/api/thresholds", "/api/settings", "/api/session"} {
		adminBodies = append(adminBodies, e.wants(e.API(http.MethodGet, path, nil), http.StatusOK, path))
	}
	for _, c := range e.Calls() {
		d := e.detail(c)
		adminBodies = append(adminBodies, string(e.json(d)))
	}
	for i, b := range adminBodies {
		if strings.Contains(b, upstreamCred) || strings.Contains(b, key) {
			t.Errorf("第 %d 个看板响应或调用记录里出现了凭据明文：%s", i, b[:min(len(b), 200)])
		}
	}

	// 落盘的数据里没有凭据明文：数据库（含预写日志）与主密钥文件。
	files, _ := filepath.Glob(filepath.Join(e.Dir, "*"))
	if len(files) < 2 {
		t.Fatalf("数据目录里应有数据库与主密钥文件：%v", files)
	}
	for _, f := range files {
		raw, err := readFileShared(f)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(upstreamCred)) || bytes.Contains(raw, []byte(key)) {
			t.Errorf("文件 %s 里出现了凭据明文", filepath.Base(f))
		}
	}
}

// readFileShared 读取数据库目录里的文件。SQLite 在读写事务期间会锁住 -shm / -wal 文件的一部分字节
// （Windows 上此时整文件读取会报「另一个程序已锁定文件的一部分」），这些锁只持续几毫秒，所以失败时重试。
func readFileShared(path string) ([]byte, error) {
	var lastErr error
	for try := 0; try < 100; try++ {
		raw, err := os.ReadFile(path)
		if err == nil {
			return raw, nil
		}
		lastErr = err
		time.Sleep(20 * time.Millisecond)
	}
	return nil, lastErr
}

// TestOverviewAndSeries 对应 tasks.md T059：统计口径见 data-model.md 第 7 节。
func TestOverviewAndSeries(t *testing.T) {
	e := New(t)
	a, b, ua, ub, g, key := e.pair("coding-test")
	for i := 0; i < 3; i++ {
		e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "正常调用")
	}
	a.Set(fakeupstream.ModeStatus500)
	// 每次调用选哪个成员是随机的：反复调用直到出现过一次切换（最多 20 次），
	// 否则后面「切换次数」的比较可能因为样本里没有切换而失去意义。
	e.until("一次发生切换的调用", 20, func() bool {
		e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "A 故障后的调用")
		return e.lastDetail().Switched
	})
	b.Set(fakeupstream.ModeStatus500)
	e.until("两个上游都下架", 12, func() bool {
		e.Chat(key, "coding-test", false)
		return e.Runtime(ua).AutoState == model.AutoEjected && e.Runtime(ub).AutoState == model.AutoEjected
	})
	e.Chat(key, "coding-test", false)
	e.Chat("sk-tgw-wrong", "coding-test", false)
	e.Chat(key, "nope", false)
	e.Raw(http.MethodGet, "/v1/models", key, nil, nil)
	e.Raw(http.MethodPost, "/v1/chat/completions", key, []byte(`{"messages":[]}`), nil)
	// 模拟历史数据库里遗留的空 model_name（早期 GET /v1/models 写入），验证会被归一化为 (模型列表) 而不是空白。
	legacyAt := e.Clock.Now()
	if err := e.Store.RecordCall(context.Background(), &model.Call{
		RequestID: model.NewRequestID(), StartedAt: legacyAt, FinishedAt: legacyAt,
		InboundProtocol: model.ProtocolOpenAI, ModelName: "", Outcome: model.OutcomeSuccess, HTTPStatus: http.StatusOK,
	}); err != nil {
		t.Fatalf("写入历史空模型名记录失败：%v", err)
	}
	e.AddThreshold(onKey(keyID(e, key), "再 1 次", model.WindowFixed, model.HourMS, 1))
	e.Chat(key, "coding-test", false)
	e.Chat(key, "coding-test", false)

	// 上游改名后，按上游统计应以最新名称合并展示，而不是裂成两行。
	e.wants(e.API(http.MethodPatch, idPath("/api/upstreams/", ua, ""), map[string]any{"name": "A-重命名"}), http.StatusOK, "重命名上游 A")

	// 期望值直接从调用记录里统计。
	want := map[string]int64{}
	var switched int64
	type upWant struct{ req, ok, fail, inTok, outTok int64 }
	wantUp := map[int64]*upWant{}
	for _, c := range e.Calls() {
		want["requests"]++
		d := e.detail(c)
		if d.Switched {
			switched++
		}
		switch c.Outcome {
		case model.OutcomeSuccess:
			want["success"]++
		case model.OutcomeFailed, model.OutcomeMidstreamFailure:
			want["failed"]++
		case model.OutcomeUnavailable:
			want["unavailable"]++
		case model.OutcomeRejectedAuth, model.OutcomeRejectedModel, model.OutcomeRejectedBadRequest:
			want["rejectedAuth"]++
		case model.OutcomeRejectedThreshold:
			want["rejectedThreshold"]++
		}
		for _, at := range d.Attempts {
			u := wantUp[at.UpstreamID]
			if u == nil {
				u = &upWant{}
				wantUp[at.UpstreamID] = u
			}
			u.req++
			switch at.Outcome {
			case model.AttemptSuccess:
				u.ok++
			case model.AttemptFailure, model.AttemptRateLimited, model.AttemptQuotaExhausted,
				model.AttemptCredentialFail, model.AttemptModelNotFound, model.AttemptMidstreamFailure:
				u.fail++
			}
			if at.InputTokens != nil {
				u.inTok += *at.InputTokens
			}
			if at.OutputTokens != nil {
				u.outTok += *at.OutputTokens
			}
		}
	}
	if switched == 0 {
		t.Fatal("测试前提不成立：应当出现过切换")
	}
	wantTotalFailed := want["failed"] + want["unavailable"]
	if wantTotalFailed == 0 {
		t.Fatal("测试前提不成立：应当出现过失败或无可用成员")
	}
	var ov struct {
		Totals        map[string]int64 `json:"totals"`
		Upstreams     map[string]int   `json:"upstreams"`
		Models        []map[string]any `json:"models"`
		UpstreamStats []struct {
			UpstreamID    int64  `json:"upstreamId"`
			UpstreamName  string `json:"upstreamName"`
			Requests      int64  `json:"requests"`
			Success       int64  `json:"success"`
			Failed        int64  `json:"failed"`
			AvgDurationMS *int64 `json:"avgDurationMs"`
			InputTokens   int64  `json:"inputTokens"`
			OutputTokens  int64  `json:"outputTokens"`
		} `json:"upstreamStats"`
	}
	now := e.Clock.Now()
	e.decode(e.API(http.MethodGet, "/api/overview?from=0&to="+strconv.FormatInt(now, 10), nil), &ov)
	for k, v := range want {
		if ov.Totals[k] != v {
			t.Errorf("总览的 %s 应为 %d，得到 %d", k, v, ov.Totals[k])
		}
	}
	if ov.Totals["switched"] != switched {
		t.Errorf("切换次数应按调用计：%d，得到 %d", switched, ov.Totals["switched"])
	}
	if ov.Upstreams["ejected"] != 2 || ov.Upstreams["serving"] != 0 {
		t.Errorf("上游状态计数不对：%v", ov.Upstreams)
	}
	// 按模型的统计：模型名为 coding-test 的调用可能落在两行里（鉴权失败的调用没有 token group），取合计；
	// 且任何行都不应出现空白 modelName。
	var modelRequests, modelFailed, groupSuccess int64
	for _, c := range e.Calls() {
		if c.ModelName == "coding-test" {
			modelRequests++
			if c.Outcome == model.OutcomeFailed || c.Outcome == model.OutcomeUnavailable || c.Outcome == model.OutcomeMidstreamFailure {
				modelFailed++
			}
			if c.TokenGroupID != nil && *c.TokenGroupID == g && c.Outcome == model.OutcomeSuccess {
				groupSuccess++
			}
		}
	}
	var gotRequests, gotFailed, modelsListReq, unnamedReq int64
	for _, m := range ov.Models {
		name, _ := m["modelName"].(string)
		if strings.TrimSpace(name) == "" {
			t.Errorf("按模型统计不应出现空白名称：%v", m)
		}
		switch name {
		case "coding-test":
			gotRequests += int64(m["requests"].(float64))
			gotFailed += int64(m["failed"].(float64))
		case "(模型列表)":
			modelsListReq += int64(m["requests"].(float64))
		case "(未指定模型)":
			unnamedReq += int64(m["requests"].(float64))
		}
	}
	if gotRequests != modelRequests || gotFailed != modelFailed {
		t.Errorf("按模型的统计不对：requests=%d（想要 %d）failed=%d（想要 %d）：%v",
			gotRequests, modelRequests, gotFailed, modelFailed, ov.Models)
	}
	if modelsListReq != 2 {
		t.Errorf("GET /v1/models 与历史空名称成功记录应归一化为 (模型列表) 合计 2 条，得到 %d：%v", modelsListReq, ov.Models)
	}
	if unnamedReq != 1 {
		t.Errorf("缺少 model 的坏请求应归一化为 (未指定模型) 1 条，得到 %d：%v", unnamedReq, ov.Models)
	}

	// 按上游的统计：与 call_attempts 一致，且改名后的上游 A 显示最新名称。
	if len(ov.UpstreamStats) != len(wantUp) {
		t.Errorf("按上游统计条数不对：得到 %d，想要 %d：%+v", len(ov.UpstreamStats), len(wantUp), ov.UpstreamStats)
	}
	for _, us := range ov.UpstreamStats {
		w := wantUp[us.UpstreamID]
		if w == nil {
			t.Errorf("按上游统计出现意外上游：%+v", us)
			continue
		}
		if us.UpstreamID == ua && us.UpstreamName != "A-重命名" {
			t.Errorf("改名后的上游 A 应展示最新名称 A-重命名，得到 %q", us.UpstreamName)
		}
		if us.Requests != w.req || us.Success != w.ok || us.Failed != w.fail ||
			us.InputTokens != w.inTok || us.OutputTokens != w.outTok {
			t.Errorf("上游 %d 统计不对：got=%+v want=%+v", us.UpstreamID, us, *w)
		}
		if w.ok > 0 && us.AvgDurationMS == nil {
			t.Errorf("上游 %d 有成功请求，avgDurationMs 不应为空", us.UpstreamID)
		}
	}

	// 按时间桶的序列：各桶之和等于总请求数、总成功数与总失败数。
	var series []struct {
		Requests int64 `json:"requests"`
		Success  int64 `json:"success"`
		Failed   int64 `json:"failed"`
	}
	e.decode(e.API(http.MethodGet, "/api/stats/series?from=0&to="+strconv.FormatInt(now, 10)+"&bucket=hour", nil), &series)
	var sum, ok, failSum int64
	for _, p := range series {
		sum += p.Requests
		ok += p.Success
		failSum += p.Failed
	}
	if sum != want["requests"] || ok != want["success"] || failSum != wantTotalFailed || len(series) != 1 {
		t.Errorf("序列的汇总应等于总量：requests=%d（想要 %d）success=%d（想要 %d）failed=%d（想要 %d）buckets=%d",
			sum, want["requests"], ok, want["success"], failSum, wantTotalFailed, len(series))
	}
	// token group 的详情统计。
	var gv struct {
		Stats struct {
			Requests      int64 `json:"requests"`
			Success       int64 `json:"success"`
			Failed        int64 `json:"failed"`
			Switched      int64 `json:"switched"`
			AvgDurationMS int64 `json:"avgDurationMs"`
			P95DurationMS int64 `json:"p95DurationMs"`
		} `json:"stats"`
		KeyCount int `json:"keyCount"`
	}
	e.decode(e.API(http.MethodGet, idPath("/api/groups/", g, ""), nil), &gv)
	if gv.Stats.Requests != modelRequests-1 || gv.Stats.Success != groupSuccess || gv.Stats.Failed != modelFailed ||
		gv.KeyCount != 1 || gv.Stats.P95DurationMS < gv.Stats.AvgDurationMS {
		t.Errorf("token group 的统计不对：%+v（want requests=%d success=%d failed=%d）",
			gv, modelRequests-1, groupSuccess, modelFailed)
	}
}

// TestSettingsHotReload 对应 tasks.md T060：设置保存后立即生效；监听地址需要重启；非法取值被拒绝。
func TestSettingsHotReload(t *testing.T) {
	e := New(t)
	a, b, ua, ub, _, key := e.pair("coding-test")
	a.Set(fakeupstream.ModeStatus500)
	b.Set(fakeupstream.ModeStatus500)

	// 连续失败次数改为 1：第一次失败就下架；尝试上限改为 1：每次调用只试一个成员。
	e.SetHealth(func(h *model.HealthSettings) { h.FailureThreshold = 1; h.MaxAttemptsPerCall = 1 })
	e.wants(e.Chat(key, "coding-test", false), http.StatusBadGateway, "只尝试一个成员")
	// 这一次调用选中的上游，第一次失败就被下架。
	hit := e.lastDetail().Attempts[0].UpstreamID
	if rt := e.Runtime(hit); rt.AutoState != model.AutoEjected || rt.ConsecutiveFailures != 1 {
		t.Errorf("失败次数阈值改为 1 后，第一次失败就应下架：%+v", rt)
	}
	if rt := e.Runtime(ua + ub - hit); rt.AutoState == model.AutoEjected {
		t.Errorf("没有被选中的上游不应下架：%+v", rt)
	}
	for _, c := range e.Calls() {
		if d := e.detail(c); len(d.Attempts) > 1 {
			t.Errorf("尝试上限改为 1 后不应再尝试第二个成员：%+v", d.Attempts)
		}
	}

	var sv struct {
		model.Settings
		RestartRequired bool `json:"restartRequired"`
		Effective       struct {
			Address string `json:"address"`
			Port    int    `json:"port"`
		} `json:"effective"`
	}
	e.decode(e.API(http.MethodGet, "/api/settings", nil), &sv)
	if sv.RestartRequired || sv.Effective.Port != 8787 || sv.Health.FailureThreshold != 1 {
		t.Errorf("设置读取不对：%+v", sv)
	}
	// 修改监听端口：保存成功，但提示需要重启；当前进程仍监听原端口。
	r := e.API(http.MethodPut, "/api/settings", map[string]any{"listen": map[string]any{"address": "127.0.0.1", "port": 9999}})
	e.wants(r, http.StatusOK, "修改监听端口")
	e.decode(r, &sv)
	if !sv.RestartRequired || sv.Effective.Port != 8787 || sv.Listen.Port != 9999 {
		t.Errorf("监听地址变更后应提示重启，生效值保持不变：%+v", sv)
	}
	e.wants(e.API(http.MethodGet, "/api/health", nil), http.StatusOK, "当前进程仍可用")
	// 非法取值被拒绝。
	for name, body := range map[string]map[string]any{
		"失败次数为 0":   {"health": map[string]any{"failureThreshold": 0}},
		"冷却上限小于起始值": {"health": map[string]any{"cooldownBaseMs": 5000, "cooldownMaxMs": 1000}},
		"端口越界":      {"listen": map[string]any{"address": "127.0.0.1", "port": 70000}},
		"时区无效":      {"timezone": "Mars/Olympus"},
	} {
		if r := e.API(http.MethodPut, "/api/settings", body); r.Status != http.StatusUnprocessableEntity {
			t.Errorf("%s：应返回 422，得到 %d %s", name, r.Status, r.Body)
		}
	}
}

// TestRetentionPurge 对应 tasks.md T073：超过保留期的调用记录、事件与扣减记录被清理，
// 仍在阈值窗口内的扣减记录保留。
func TestRetentionPurge(t *testing.T) {
	e := New(t)
	_, _, key := e.solo("ret")
	th := e.AddThreshold(onKey(keyID(e, key), "1 小时 10 次", model.WindowFixed, model.HourMS, 10))
	for i := 0; i < 3; i++ {
		e.wants(e.Chat(key, "ret", false), http.StatusOK, "第一天的调用")
	}
	e.Advance(3 * 24 * time.Hour)
	for i := 0; i < 2; i++ {
		e.wants(e.Chat(key, "ret", false), http.StatusOK, "三天后的调用")
	}
	if got := e.usedOf(th.ID); got != 2 {
		t.Fatalf("测试前提不成立：新窗口的已用量应为 2，得到 %d", got)
	}
	ctx := context.Background()
	n, err := e.Store.PurgeBefore(ctx, e.Clock.Now(), model.DayMS)
	if err != nil || n != 3 {
		t.Errorf("保留期 1 天时应清理 3 条旧调用：n=%d err=%v", n, err)
	}
	if calls := e.Calls(); len(calls) != 2 {
		t.Errorf("应只剩 2 条调用记录，得到 %d", len(calls))
	}
	if got := e.usedOf(th.ID); got != 2 {
		t.Errorf("窗口内的扣减记录不应被清理，已用量应仍为 2，得到 %d", got)
	}
	// 把保留期设得很长：什么都不会被清理。
	if n, _ := e.Store.PurgeBefore(ctx, e.Clock.Now(), 365*model.DayMS); n != 0 {
		t.Errorf("保留期足够长时不应清理，得到 %d", n)
	}
}
