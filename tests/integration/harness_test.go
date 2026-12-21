// Package integration 是进程内的集成测试：在同一个进程里启动完整的 TGW 与若干假上游，
// 通过真实的 HTTP 往返验证规格里的验收场景（tasks.md T020 起）。
package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tgw/internal/admin"
	"tgw/internal/crypto"
	"tgw/internal/gateway"
	"tgw/internal/health"
	"tgw/internal/model"
	"tgw/internal/probe"
	"tgw/internal/store"
	"tgw/internal/threshold"
	"tgw/tools/fakeupstream/fakeupstream"
	"tgw/web"
)

// modelFake 是假上游与测试共用的上游模型名。
const modelFake = "fake-model"

// Env 是一个完整的测试环境：数据库、健康状态、阈值引擎、网关与看板接口都在进程内，
// 组装方式与 cmd/tgw 的 main 一致。
type Env struct {
	t *testing.T
	// Dir 是数据目录；凭据与数据库都落在这里，用来检查明文有没有落盘。
	Dir    string
	Clock  *model.Fake
	Store  *store.Store
	Snap   *model.Holder
	Health *health.Manager
	Engine *threshold.Engine
	GW     *gateway.Handler
	Admin  *admin.API
	Server *httptest.Server
	Token  string
	Client *http.Client
	// Prober 执行立即检测；巡检调度器（不在 harness 里启动）需要它。
	Prober *probe.Prober
}

// New 启动一个测试环境，并在测试结束时关闭。
func New(t *testing.T) *Env {
	t.Helper()
	ctx, cancelHub := context.WithCancel(context.Background())
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC))
	st, err := store.Open(ctx, dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	holder := &model.Holder{}
	hm := health.New(clock, holder.Load, st)
	engine := threshold.New(st, clock)
	gw := gateway.New(holder, hm, engine, st, clock, nil)
	api := admin.New(st, holder, hm, engine, clock)
	api.DraftSpec = gw.DraftSpec
	api.EffectiveListen = func() (string, int) { return "127.0.0.1", 8787 }
	prober := &probe.Prober{Store: st, Snap: holder, Health: hm, Engine: engine, Clock: clock, Shoot: gw.ProbeUpstream,
		Notify: api.NotifyCall}
	api.Probe = prober.Run
	api.FetchModels = func(ctx context.Context, t admin.ModelsTarget) ([]string, error) {
		return gw.FetchUpstreamModels(ctx, gateway.ModelsTarget{BaseURL: t.BaseURL, Protocol: t.Protocol, Credential: t.Credential})
	}
	if err := api.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	// 与 cmd/tgw 相同的接线：健康状态、调用记录与配置变化都推送到 /api/stream。
	hm.SetNotifier(api.NotifyHealth)
	gw.Notify = api.NotifyCall
	api.Start(ctx)
	mux := http.NewServeMux()
	mux.Handle("/v1/", gw)
	mux.Handle("/api/", api.Handler())
	mux.Handle("/", web.StaticHandler())
	srv := httptest.NewServer(mux)
	t.Cleanup(func() {
		cancelHub()
		srv.Close()
		hm.Drain()
		hm.Close()
		st.Close()
	})
	e := &Env{t: t, Dir: dir, Clock: clock, Store: st, Snap: holder, Health: hm, Engine: engine, GW: gw, Admin: api,
		Server: srv, Client: &http.Client{Timeout: 60 * time.Second}, Prober: prober}
	var sess struct {
		Token string `json:"token"`
	}
	e.decode(e.API(http.MethodGet, "/api/session", nil), &sess)
	e.Token = sess.Token
	return e
}

// Resp 是一次 HTTP 响应。
type Resp struct {
	Status int
	Body   []byte
	Header http.Header
}

func (e *Env) decode(r Resp, v any) {
	e.t.Helper()
	if err := json.Unmarshal(r.Body, v); err != nil {
		e.t.Fatalf("响应不是 JSON（status=%d）：%s", r.Status, r.Body)
	}
}

func (e *Env) json(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// Raw 发起一次任意请求。key 非空时放在 Authorization: Bearer 里。
func (e *Env) Raw(method, path, key string, body []byte, hdr map[string]string) Resp {
	e.t.Helper()
	req, err := http.NewRequest(method, e.Server.URL+path, bytes.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := e.Client.Do(req)
	if err != nil {
		e.t.Fatalf("请求 %s %s 失败：%v", method, path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return Resp{Status: resp.StatusCode, Body: b, Header: resp.Header}
}

// RawHost 与 Raw 相同，但可以指定 Host 头（用来验证对 Host 的校验）。
func (e *Env) RawHost(host, method, path, key string, body []byte, hdr map[string]string) Resp {
	e.t.Helper()
	req, err := http.NewRequest(method, e.Server.URL+path, bytes.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Host = host
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := e.Client.Do(req)
	if err != nil {
		e.t.Fatalf("请求 %s %s（Host=%s）失败：%v", method, path, host, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return Resp{Status: resp.StatusCode, Body: b, Header: resp.Header}
}

// API 调用看板后端接口，自动带上会话令牌。
func (e *Env) API(method, path string, body any) Resp {
	e.t.Helper()
	var b []byte
	if body != nil {
		b = e.json(body)
	}
	return e.Raw(method, path, "", b, map[string]string{"X-TGW-Session": e.Token})
}

// Fake 是一个假上游：既可以是 tools/fakeupstream，也可以是测试自带的处理函数。
type Fake struct {
	Name string
	Up   *fakeupstream.Upstream
	Srv  *httptest.Server
}

func (e *Env) serve(name string, h http.Handler) *Fake {
	e.t.Helper()
	srv := httptest.NewServer(h)
	e.t.Cleanup(srv.Close)
	return &Fake{Name: name, Srv: srv}
}

// FakeUpstream 启动一个 tools/fakeupstream 假上游。
func (e *Env) FakeUpstream(name string, proto fakeupstream.Proto) *Fake {
	e.t.Helper()
	up, err := fakeupstream.New(fakeupstream.Options{Name: name, Proto: proto})
	if err != nil {
		e.t.Fatal(err)
	}
	f := e.serve(name, up)
	f.Up = up
	return f
}

// Custom 启动一个由测试自定义行为的上游。
func (e *Env) Custom(name string, h http.HandlerFunc) *Fake { return e.serve(name, h) }

// DeadPort 返回一个已经关闭的监听地址，用来模拟「连不上」。
func (e *Env) DeadPort() string {
	e.t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		e.t.Fatal(err)
	}
	addr := "http://" + ln.Addr().String()
	ln.Close()
	return addr
}

func (f *Fake) URL() string { return f.Srv.URL }

// Set 设置假上游的行为。
func (f *Fake) Set(mode fakeupstream.Mode, tweak ...func(*fakeupstream.Control)) {
	ctl := fakeupstream.Control{Mode: mode}
	for _, fn := range tweak {
		fn(&ctl)
	}
	if err := f.Up.SetControl(ctl); err != nil {
		panic(err)
	}
}

// Requests 返回假上游收到的推理请求数。
func (f *Fake) Requests() int64 { return int64(f.Up.Stats().Requests) }

// Member 描述 token group 的一个成员。
type Member struct {
	Upstream int64
	Model    string
	Weight   int64
}

func (m Member) json() map[string]any {
	w := m.Weight
	if w == 0 {
		w = 1
	}
	return map[string]any{"upstreamId": m.Upstream, "upstreamModel": m.Model, "weight": w}
}

// AddUpstream 通过看板接口新增一个上游，返回 id。
func (e *Env) AddUpstream(name, baseURL string, proto model.Protocol, models ...string) int64 {
	e.t.Helper()
	r := e.API(http.MethodPost, "/api/upstreams", map[string]any{
		"name": name, "baseUrl": baseURL, "protocol": proto, "credential": "sk-" + name, "models": models})
	if r.Status != http.StatusCreated {
		e.t.Fatalf("新增上游 %s 失败：status=%d body=%s", name, r.Status, r.Body)
	}
	var v struct {
		ID int64 `json:"id"`
	}
	e.decode(r, &v)
	return v.ID
}

// AddGroup 通过看板接口新增一个 token group，返回 id。
func (e *Env) AddGroup(modelName string, members ...Member) int64 {
	e.t.Helper()
	ms := make([]map[string]any, 0, len(members))
	for _, m := range members {
		ms = append(ms, m.json())
	}
	r := e.API(http.MethodPost, "/api/groups", map[string]any{"modelName": modelName, "members": ms})
	if r.Status != http.StatusCreated {
		e.t.Fatalf("新增 token group %s 失败：status=%d body=%s", modelName, r.Status, r.Body)
	}
	var v struct {
		ID int64 `json:"id"`
	}
	e.decode(r, &v)
	return v.ID
}

// AddKey 通过看板接口创建一个对外 Key，返回 id 与明文。
func (e *Env) AddKey(name string, groups ...int64) (int64, string) {
	e.t.Helper()
	r := e.API(http.MethodPost, "/api/keys", map[string]any{"name": name, "groupIds": groups})
	if r.Status != http.StatusCreated {
		e.t.Fatalf("创建 Key %s 失败：status=%d body=%s", name, r.Status, r.Body)
	}
	var v struct {
		ID  int64  `json:"id"`
		Key string `json:"key"`
	}
	e.decode(r, &v)
	return v.ID, v.Key
}

// Chat 以 OpenAI Chat Completions 格式发起一次调用。
func (e *Env) Chat(key, modelName string, stream bool) Resp {
	e.t.Helper()
	return e.Raw(http.MethodPost, "/v1/chat/completions", key,
		e.json(map[string]any{"model": modelName, "max_tokens": 32, "stream": stream,
			"messages": []map[string]string{{"role": "user", "content": "hi"}}}), nil)
}

// Messages 以 Anthropic Messages 格式发起一次调用。
func (e *Env) Messages(key, modelName string, stream bool, hdr map[string]string) Resp {
	e.t.Helper()
	return e.Raw(http.MethodPost, "/v1/messages?beta=true", key,
		e.json(map[string]any{"model": modelName, "max_tokens": 32, "stream": stream,
			"messages": []map[string]string{{"role": "user", "content": "hi"}}}), hdr)
}

// runtimeView 是测试里看一个上游的运行状态用的合并视图。生产代码把状态分成上游级与成员级两层（data-model.md 2.10 节）；
// 这里的上游都只有一个模型 modelFake，所以把这一个模型的成员级状态与上游级的人工下架、最近请求结果并在一起看，
// 断言不必逐条区分两层。上游被整个下架（凭据失效、阈值达到上限）时，状态字段跟随上游级的原因。
type runtimeView struct {
	model.MemberRuntime
	PinnedOff          bool
	LastRequestAt      *int64
	LastRequestOK      *bool
	LastRequestOutcome model.AttemptOutcome
}

// Runtime 返回上游此刻的运行状态（见 runtimeView）。
func (e *Env) Runtime(id int64) *runtimeView {
	v := &runtimeView{}
	if mc := e.Health.Member(id, modelFake); mc != nil {
		v.MemberRuntime = *mc
	}
	if up := e.Health.Get(id); up != nil {
		v.PinnedOff, v.LastRequestAt, v.LastRequestOK, v.LastRequestOutcome =
			up.PinnedOff, up.LastRequestAt, up.LastRequestOK, up.LastRequestOutcome
	}
	if ms := e.Health.MemberStatus(id, modelFake); ms != nil && ms.State == model.StateEjected {
		v.AutoState, v.EjectReason, v.EjectedAt, v.RecoverAt, v.NeedsManual =
			model.AutoEjected, ms.Reason, ms.Since, ms.RecoverAt, ms.NeedsManual
	}
	return v
}

// Calls 返回全部调用记录（按时间先后）。
func (e *Env) Calls() []*model.Call {
	e.t.Helper()
	calls, err := e.Store.AllCalls(context.Background(), store.CallFilter{})
	if err != nil {
		e.t.Fatal(err)
	}
	return calls
}

// LastCall 返回最后一次调用及其尝试记录。
func (e *Env) LastCall() *model.Call {
	e.t.Helper()
	calls := e.Calls()
	if len(calls) == 0 {
		e.t.Fatal("没有任何调用记录")
	}
	last := calls[len(calls)-1]
	call, err := e.Store.GetCall(context.Background(), last.RequestID)
	if err != nil {
		e.t.Fatal(err)
	}
	return call
}

// Advance 推进假时钟。
func (e *Env) Advance(d time.Duration) { e.Clock.Advance(d) }

// wants 断言响应的状态码，并返回响应体文本。
func (e *Env) wants(r Resp, status int, what string) string {
	e.t.Helper()
	if r.Status != status {
		e.t.Errorf("%s：status=%d，想要 %d；响应体：%s", what, r.Status, status, r.Body)
	}
	return string(r.Body)
}

// count 数出 body 里 marker 出现的次数。
func count(body, marker string) int { return strings.Count(body, marker) }
