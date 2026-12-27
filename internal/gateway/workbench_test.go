package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/health"
	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/threshold"
	"tgw/tools/fakeupstream/fakeupstream"
)

// T714：工作台请求头 X-TGW-Workbench-Session / -Task / -Round 的读取、清洗与写入调用记录，
// 以及带这些头的请求仍受鉴权、授权组与阈值约束（不绕过，也不直连厂商）。

const wbTestModel = "fake-model"

type workbenchGatewayEnv struct {
	t        *testing.T
	st       *store.Store
	clock    *model.Fake
	holder   *model.Holder
	health   *health.Manager
	h        *Handler
	fake     *fakeupstream.Upstream
	key      string
	keyID    int64
	groupID  int64
	upstream int64
}

func newWorkbenchGatewayEnv(t *testing.T) *workbenchGatewayEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	masterKey, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC))
	st, err := store.Open(ctx, dir, clock, masterKey)
	if err != nil {
		t.Fatal(err)
	}
	fake, err := fakeupstream.New(fakeupstream.Options{Name: "wb-up", Proto: fakeupstream.ProtoOpenAI})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(fake)
	up, err := st.CreateUpstream(ctx, store.UpstreamInput{
		Name: "wb-up", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI,
		Credential: "sk-wb-up", HasCredential: true, Models: []string{wbTestModel, "other-model"},
	})
	if err != nil {
		t.Fatal(err)
	}
	group, err := st.CreateGroup(ctx, store.GroupInput{
		ModelName: wbTestModel,
		Members:   []model.GroupMember{{UpstreamID: up.ID, UpstreamModel: wbTestModel, Weight: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// 另一个授权组：Key 没有绑定它，用来验证工作台请求头不能绕过组授权。
	if _, err := st.CreateGroup(ctx, store.GroupInput{
		ModelName: "other-model",
		Members:   []model.GroupMember{{UpstreamID: up.ID, UpstreamModel: "other-model", Weight: 1}},
	}); err != nil {
		t.Fatal(err)
	}
	plain := "tgw-workbench-key-for-t714"
	key, err := st.CreateKey(ctx, store.KeyInput{Name: "workbench", GroupIDs: []int64{group.ID}}, plain)
	if err != nil {
		t.Fatal(err)
	}
	holder := &model.Holder{}
	if err := reloadWorkbenchSnapshot(ctx, st, holder); err != nil {
		t.Fatal(err)
	}
	hm := health.New(clock, holder.Load, st)
	hm.Sync()
	engine := threshold.New(st, clock)
	h := New(holder, hm, engine, st, clock, nil)
	t.Cleanup(func() {
		srv.Close()
		hm.Drain()
		hm.Close()
		_ = st.Close()
	})
	return &workbenchGatewayEnv{t: t, st: st, clock: clock, holder: holder, health: hm, h: h, fake: fake,
		key: plain, keyID: key.ID, groupID: group.ID, upstream: up.ID}
}

func reloadWorkbenchSnapshot(ctx context.Context, st *store.Store, holder *model.Holder) error {
	snap, err := st.LoadSnapshot(ctx, 1)
	if err != nil {
		return err
	}
	holder.Store(snap)
	return nil
}

func (e *workbenchGatewayEnv) post(path, body string, headers map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+e.key)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func (e *workbenchGatewayEnv) calls() []*model.Call {
	e.t.Helper()
	calls, err := e.st.AllCalls(context.Background(), store.CallFilter{})
	if err != nil {
		e.t.Fatal(err)
	}
	return calls
}

func wbRequestBody(proto model.Protocol) (string, string) {
	switch proto {
	case model.ProtocolAnthropic:
		return "/v1/messages", `{"model":"` + wbTestModel + `","max_tokens":16,"stream":false,"messages":[{"role":"user","content":"hi"}]}`
	case model.ProtocolOpenAI:
		return "/v1/chat/completions", `{"model":"` + wbTestModel + `","max_tokens":16,"stream":false,"messages":[{"role":"user","content":"hi"}]}`
	default:
		return "/v1/responses", `{"model":"` + wbTestModel + `","stream":false,"input":"hi"}`
	}
}

func TestWorkbenchHeadersRecordedOnAllProtocols(t *testing.T) {
	e := newWorkbenchGatewayEnv(t)
	protos := []struct {
		name  string
		proto model.Protocol
	}{
		{"messages", model.ProtocolAnthropic},
		{"chat/completions", model.ProtocolOpenAI},
		{"responses", model.ProtocolResponses},
	}
	for _, c := range protos {
		path, body := wbRequestBody(c.proto)
		rec := e.post(path, body, map[string]string{
			"X-TGW-Workbench-Session": "sess-wb-1",
			"X-TGW-Workbench-Task":    "ow-7",
			"X-TGW-Workbench-Round":   "2",
			"X-TGW-Task-Run":          "run-legacy",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("%s：status=%d body=%s", c.name, rec.Code, rec.Body.String())
		}
	}
	// 只有旧 X-TGW-Task-Run（没有工作台请求头）：行为与以前一致。
	path, body := wbRequestBody(model.ProtocolOpenAI)
	if rec := e.post(path, body, map[string]string{"X-TGW-Task-Run": "run-legacy"}); rec.Code != http.StatusOK {
		t.Fatalf("旧 task-run 头：status=%d body=%s", rec.Code, rec.Body.String())
	}
	calls := e.calls()
	if len(calls) != len(protos)+1 {
		t.Fatalf("应有 %d 条调用记录，得到 %d", len(protos)+1, len(calls))
	}
	for i, c := range calls[:len(protos)] {
		if c.WorkbenchSession == nil || *c.WorkbenchSession != "sess-wb-1" {
			t.Errorf("%s：workbench_session=%v，想要 sess-wb-1", protos[i].name, c.WorkbenchSession)
		}
		if c.WorkbenchTask == nil || *c.WorkbenchTask != "ow-7" {
			t.Errorf("%s：workbench_task=%v，想要 ow-7", protos[i].name, c.WorkbenchTask)
		}
		if c.WorkbenchRound == nil || *c.WorkbenchRound != "2" {
			t.Errorf("%s：workbench_round=%v，想要 2", protos[i].name, c.WorkbenchRound)
		}
		// 计划运行的执行标识沿用 calls.task_run_id：ow-<任务号>/<轮次>（工作台请求优先于旧头）。
		if c.TaskRunID == nil || *c.TaskRunID != "ow-7/2" {
			t.Errorf("%s：task_run_id=%v，想要 ow-7/2", protos[i].name, c.TaskRunID)
		}
		if c.InboundProtocol != protos[i].proto {
			t.Errorf("%s：inbound_protocol=%s", protos[i].name, c.InboundProtocol)
		}
	}
	legacy := calls[len(protos)]
	if legacy.TaskRunID == nil || *legacy.TaskRunID != "run-legacy" {
		t.Errorf("旧 task-run 头的调用 task_run_id=%v，想要 run-legacy", legacy.TaskRunID)
	}
	if legacy.WorkbenchSession != nil || legacy.WorkbenchTask != nil || legacy.WorkbenchRound != nil {
		t.Errorf("没有工作台请求头时三列应为 NULL：%v %v %v", legacy.WorkbenchSession, legacy.WorkbenchTask, legacy.WorkbenchRound)
	}
	// 内部 calls 证据按执行标识查（cmd/tgw 现接的是 Store.CallsForRun）：ow-7/2 找到同一批调用。
	byExec, err := e.st.CallsForRun(context.Background(), "ow-7/2")
	if err != nil || len(byExec) != len(protos) {
		t.Errorf("CallsForRun(ow-7/2) 应返回 %d 条，得到 %d（%v）", len(protos), len(byExec), err)
	}
}

func TestWorkbenchHeadersOrdinaryChatAndMissing(t *testing.T) {
	e := newWorkbenchGatewayEnv(t)
	path, body := wbRequestBody(model.ProtocolOpenAI)
	// 普通对话：只有会话头。
	if rec := e.post(path, body, map[string]string{"X-TGW-Workbench-Session": "sess-chat"}); rec.Code != http.StatusOK {
		t.Fatalf("普通对话：status=%d body=%s", rec.Code, rec.Body.String())
	}
	// 不带任何请求头（使用者自己用 Key 调用）。
	if rec := e.post(path, body, nil); rec.Code != http.StatusOK {
		t.Fatalf("不带请求头：status=%d body=%s", rec.Code, rec.Body.String())
	}
	calls := e.calls()
	if len(calls) != 2 {
		t.Fatalf("应有 2 条调用记录，得到 %d", len(calls))
	}
	chat := calls[0]
	if chat.WorkbenchSession == nil || *chat.WorkbenchSession != "sess-chat" {
		t.Errorf("普通对话的 workbench_session=%v，想要 sess-chat", chat.WorkbenchSession)
	}
	if chat.WorkbenchTask != nil || chat.WorkbenchRound != nil {
		t.Errorf("普通对话的 workbench_task/round 应为 NULL，得到 %v / %v", chat.WorkbenchTask, chat.WorkbenchRound)
	}
	// 普通对话的执行标识记 s-<会话号>（T714）。
	if chat.TaskRunID == nil || *chat.TaskRunID != "s-sess-chat" {
		t.Errorf("普通对话的 task_run_id=%v，想要 s-sess-chat", chat.TaskRunID)
	}
	plain := calls[1]
	if plain.WorkbenchSession != nil || plain.WorkbenchTask != nil || plain.WorkbenchRound != nil {
		t.Errorf("不带请求头时三列应为 NULL：%v %v %v", plain.WorkbenchSession, plain.WorkbenchTask, plain.WorkbenchRound)
	}
	if plain.TaskRunID != nil {
		t.Errorf("不带请求头时 task_run_id 应为 NULL，得到 %q", *plain.TaskRunID)
	}
	// 读回单条记录（GetCall 用同一套列）。
	got, err := e.st.GetCall(context.Background(), chat.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	if got.WorkbenchSession == nil || *got.WorkbenchSession != "sess-chat" || got.WorkbenchTask != nil {
		t.Errorf("GetCall 读回的工作台归属不对：%+v", got)
	}
}

// TestWorkbenchHeaderSanitization：只保留安全字符（ASCII 字母、数字与 _ . : -），最长 128；
// 控制字符、路径符、非 ASCII 字符被丢弃，不能写进记录。
func TestWorkbenchHeaderSanitization(t *testing.T) {
	body := []byte(`{"model":"m","input":"hi"}`)
	h := http.Header{}
	h["X-Tgw-Workbench-Session"] = []string{"sess 1\r\nX-Injected: yes"}
	h["X-Tgw-Workbench-Task"] = []string{"任务/ow-9"}
	h["X-Tgw-Workbench-Round"] = []string{strings.Repeat("9", 200)}
	m, err := parseMeta(model.ProtocolResponses, body, h)
	if err != nil {
		t.Fatal(err)
	}
	if m.Workbench.Session != "sess1X-Injected:yes" {
		t.Errorf("session 清洗结果=%q，想要 sess1X-Injected:yes", m.Workbench.Session)
	}
	// 「任务/ow-9」里的非安全字符被丢弃，剩下的安全字符保留。
	if m.Workbench.Task != "ow-9" {
		t.Errorf("task 清洗结果=%q，想要 ow-9", m.Workbench.Task)
	}
	if len(m.Workbench.Round) != maxWorkbenchHeaderLen || m.Workbench.Round != strings.Repeat("9", maxWorkbenchHeaderLen) {
		t.Errorf("round 应截到 %d 个字符，得到 %d", maxWorkbenchHeaderLen, len(m.Workbench.Round))
	}
	for _, proto := range []model.Protocol{model.ProtocolAnthropic, model.ProtocolOpenAI, model.ProtocolResponses} {
		h := http.Header{}
		h["X-Tgw-Workbench-Session"] = []string{strings.Repeat("s", 200)}
		m, err := parseMeta(proto, body, h)
		if err != nil {
			t.Fatal(err)
		}
		if len(m.Workbench.Session) != maxWorkbenchHeaderLen {
			t.Errorf("%s：超长 session 应截到 %d，得到 %d", proto, maxWorkbenchHeaderLen, len(m.Workbench.Session))
		}
		if m.Workbench.Task != "" || m.Workbench.Round != "" {
			t.Errorf("%s：缺失的 task/round 应为空", proto)
		}
	}
	// 端到端：带异常字符的请求写入的是清洗后的值。
	e := newWorkbenchGatewayEnv(t)
	path, reqBody := wbRequestBody(model.ProtocolOpenAI)
	rec := e.post(path, reqBody, map[string]string{"X-TGW-Workbench-Session": "sess 1\r\nX-Injected: yes"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	calls := e.calls()
	if len(calls) != 1 || calls[0].WorkbenchSession == nil || *calls[0].WorkbenchSession != "sess1X-Injected:yes" {
		t.Fatalf("清洗后的会话没有写入记录：%+v", calls)
	}
}

// TestWorkbenchHeadersDoNotBypassAuthOrThreshold：请求头只是记录归属，不改变鉴权、授权组与阈值。
func TestWorkbenchHeadersDoNotBypassAuthOrThreshold(t *testing.T) {
	e := newWorkbenchGatewayEnv(t)
	ctx := context.Background()
	path, body := wbRequestBody(model.ProtocolOpenAI)
	wbHeaders := map[string]string{
		"X-TGW-Workbench-Session": "sess-wb-1",
		"X-TGW-Workbench-Task":    "ow-7",
		"X-TGW-Workbench-Round":   "2",
	}
	upstreamRequests := func() int64 { return e.fake.Stats().Requests }

	// 1. 无效 Key：被拒，不直连厂商。用手动构造而不是 post（post 会带上正确 Key）。
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer wrong-key")
	for k, v := range wbHeaders {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("无效 Key 应返回 401，得到 %d：%s", rec.Code, rec.Body.String())
	}
	if upstreamRequests() != 0 {
		t.Fatalf("无效 Key 不应联系上游，假上游收到 %d 次请求", upstreamRequests())
	}

	// 2. 禁用 Key 后，带工作台头的请求也被拒，且不直连厂商。
	if _, err := e.st.SetKeyStatus(ctx, e.keyID, model.KeyDisabled); err != nil {
		t.Fatal(err)
	}
	if err := reloadWorkbenchSnapshot(ctx, e.st, e.holder); err != nil {
		t.Fatal(err)
	}
	rec = e.post(path, body, wbHeaders)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("Key 已禁用：应返回 401，得到 %d：%s", rec.Code, rec.Body.String())
	}
	if upstreamRequests() != 0 {
		t.Fatalf("Key 已禁用：不应联系上游，假上游收到 %d 次请求", upstreamRequests())
	}
	// 恢复活动状态继续后面的用例。
	if _, err := e.st.SetKeyStatus(ctx, e.keyID, model.KeyActive); err != nil {
		t.Fatal(err)
	}
	if err := reloadWorkbenchSnapshot(ctx, e.st, e.holder); err != nil {
		t.Fatal(err)
	}

	// 3. 授权组之外的模型：即使请求头写着 ow-7/2 也被拒，不直连厂商。
	otherPath, otherBody := "/v1/chat/completions", `{"model":"other-model","max_tokens":16,"stream":false,"messages":[{"role":"user","content":"hi"}]}`
	rec = e.post(otherPath, otherBody, wbHeaders)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("组外模型应返回 403，得到 %d：%s", rec.Code, rec.Body.String())
	}
	if upstreamRequests() != 0 {
		t.Fatalf("组外模型不应联系上游，假上游收到 %d 次请求", upstreamRequests())
	}

	// 4. Key 的阈值照样生效：限 1 次，第二次带工作台头也被拒。
	if _, err := e.st.CreateThreshold(ctx, store.ThresholdInput{
		OwnerType: model.OwnerIssuedKey, OwnerID: e.keyID, Name: "wb-limit",
		Unit: model.UnitRequests, WindowKind: model.WindowFixed, WindowSizeMS: model.HourMS,
		LimitCount: 1, Mode: model.ModeEnforce,
	}); err != nil {
		t.Fatal(err)
	}
	if err := reloadWorkbenchSnapshot(ctx, e.st, e.holder); err != nil {
		t.Fatal(err)
	}
	if rec := e.post(path, body, wbHeaders); rec.Code != http.StatusOK {
		t.Fatalf("阈值内第一次调用应成功，得到 %d：%s", rec.Code, rec.Body.String())
	}
	before := upstreamRequests()
	rec = e.post(path, body, wbHeaders)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("超过阈值应返回 429，得到 %d：%s", rec.Code, rec.Body.String())
	}
	if upstreamRequests() != before {
		t.Fatalf("超过阈值不应联系上游，假上游请求数 %d → %d", before, upstreamRequests())
	}
	// 被阈值拒绝的调用也记下工作台归属。
	calls := e.calls()
	last := calls[len(calls)-1]
	if last.Outcome != model.OutcomeRejectedThreshold {
		t.Errorf("最后一条调用结果应为 rejected_threshold，得到 %s", last.Outcome)
	}
	if last.WorkbenchTask == nil || *last.WorkbenchTask != "ow-7" || last.WorkbenchRound == nil || *last.WorkbenchRound != "2" {
		t.Errorf("被拒调用也应记录工作台归属：%v %v", last.WorkbenchTask, last.WorkbenchRound)
	}

	// 5. 吊销 Key（不可逆，放最后）：带工作台头的请求同样被拒，且不直连厂商。
	if _, err := e.st.SetKeyStatus(ctx, e.keyID, model.KeyRevoked); err != nil {
		t.Fatal(err)
	}
	if err := reloadWorkbenchSnapshot(ctx, e.st, e.holder); err != nil {
		t.Fatal(err)
	}
	before = upstreamRequests()
	rec = e.post(path, body, wbHeaders)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("Key 已吊销：应返回 401，得到 %d：%s", rec.Code, rec.Body.String())
	}
	if upstreamRequests() != before {
		t.Fatalf("Key 已吊销：不应联系上游，假上游请求数 %d → %d", before, upstreamRequests())
	}
}

// TestModelsEndpointRecordsWorkbenchSession：GET /v1/models 的调用记录也带会话归属（FR-704 每笔调用可追到会话）。
func TestModelsEndpointRecordsWorkbenchSession(t *testing.T) {
	e := newWorkbenchGatewayEnv(t)
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+e.key)
	req.Header["X-Tgw-Workbench-Session"] = []string{"sess-list"}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	calls := e.calls()
	if len(calls) != 1 || calls[0].WorkbenchSession == nil || *calls[0].WorkbenchSession != "sess-list" {
		t.Fatalf("模型列表调用应记下 workbench_session：%+v", calls)
	}
}
