package drill

// T176：真实 Codex 经 TGW（/v1/responses）打假上游的端到端演练（不消耗真实额度）。
//
// 需要本机装有 Codex CLI（通过 agent.Scan 发现）；若未安装则如实跳过。
// 验证四条完整链路：
//   1. OpenAI Chat Completions 假上游：纯文本 + exec_command 工具调用往返，turn.completed 结束，
//      调用记录 inbound_protocol=responses、converted=true、task_run_id 匹配，记录 sessionId；
//   2. Anthropic Messages 假上游：同上，且假上游收到 Anthropic 协议形状（x-api-key、max_tokens、input_schema）；
//   3. 额度不足 + 续接会话：Key 挂 1 次阈值 → 首轮工具调用消耗额度，次轮被拒绝（429 rejected_threshold）
//      → Codex turn.failed 退出码 1 → 调度器按调用记录判为额度不足（waiting_quota / key_threshold）
//      → 清除阈值后立即重试 → exec resume 续接原会话，假上游收到的消息数比首次多，最终完成；
//   4. 假成功被拦住：测试用 cmdTemplate 覆盖 -c model_providers.tgw.wire_api="chat"
//      → Codex 退出码 0 且无 turn.completed → 调度器判为 agent_failed（最终 failed），不被误判为 done。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"tgw/internal/agent"
	"tgw/internal/model"
)

// codexUpstreamRecord 记录假上游收到的每一次推理请求的形状摘要。
type codexUpstreamRecord struct {
	Path           string
	Model          string
	Stream         bool
	HasAuthBear    bool
	HasAPIKey      bool
	MaxTokens      int
	MsgCount       int
	ToolCount      int
	HasToolResp    bool
	HasInputSch    bool
	HasUnattended  bool
	HasSpecSection bool
}

// codexMockUpstream 是专供 T176 使用的本地假上游（支持 OpenAI 或 Anthropic 协议）：
// 首轮遇到未含工具结果的请求时返回 exec_command 工具调用，次轮返回纯文本回复；
// 记录每一次请求的协议形状与消息条数用于断言。
type codexMockUpstream struct {
	proto string // "openai" 或 "anthropic"

	mu           sync.Mutex
	toolThenText bool
	records      []codexUpstreamRecord
	server       *httptest.Server
}

func newCodexMockUpstream(t *testing.T, proto string) *codexMockUpstream {
	t.Helper()
	m := &codexMockUpstream{proto: proto, toolThenText: true}
	m.server = httptest.NewServer(m)
	t.Cleanup(m.server.Close)
	return m
}

func (m *codexMockUpstream) URL() string { return m.server.URL }

func (m *codexMockUpstream) setToolThenText(v bool) {
	m.mu.Lock()
	m.toolThenText = v
	m.mu.Unlock()
}

func (m *codexMockUpstream) resetRecords() {
	m.mu.Lock()
	m.records = nil
	m.mu.Unlock()
}

func (m *codexMockUpstream) snapshotRecords() []codexUpstreamRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]codexUpstreamRecord, len(m.records))
	copy(out, m.records)
	return out
}

func (m *codexMockUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if m.proto == "openai" {
		m.serveOpenAI(w, r, body)
		return
	}
	m.serveAnthropic(w, r, body)
}

func (m *codexMockUpstream) serveOpenAI(w http.ResponseWriter, r *http.Request, body []byte) {
	if r.URL.Path != "/v1/chat/completions" {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Model    string            `json:"model"`
		Stream   bool              `json:"stream"`
		Messages []json.RawMessage `json:"messages"`
		Tools    []json.RawMessage `json:"tools"`
	}
	_ = json.Unmarshal(body, &req)
	hasToolResp := false
	for _, raw := range req.Messages {
		var msg struct {
			Role string `json:"role"`
		}
		if json.Unmarshal(raw, &msg) == nil && msg.Role == "tool" {
			hasToolResp = true
			break
		}
	}
	rawText := string(body)
	rec := codexUpstreamRecord{
		Path:           r.URL.Path,
		Model:          req.Model,
		Stream:         req.Stream,
		HasAuthBear:    strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "),
		HasAPIKey:      r.Header.Get("x-api-key") != "",
		MsgCount:       len(req.Messages),
		ToolCount:      len(req.Tools),
		HasToolResp:    hasToolResp,
		HasUnattended:  strings.Contains(rawText, "【无人值守说明】"),
		HasSpecSection: strings.Contains(rawText, "## 规格文档"),
	}
	m.mu.Lock()
	doTool := m.toolThenText && !hasToolResp
	m.records = append(m.records, rec)
	seq := len(m.records)
	m.mu.Unlock()

	model := req.Model
	if model == "" {
		model = "mock-openai"
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	send := func(line string) {
		_, _ = fmt.Fprintf(w, "data: %s\n\n", line)
		if flusher != nil {
			flusher.Flush()
		}
	}
	id := fmt.Sprintf("chatcmpl-codex-%d", seq)
	if doTool {
		callID := fmt.Sprintf("call_tgw_%d", seq)
		send(fmt.Sprintf(`{"id":%q,"object":"chat.completion.chunk","created":1700000000,"model":%q,"choices":[{"index":0,"delta":{"role":"assistant","content":null,"tool_calls":[{"index":0,"id":%q,"type":"function","function":{"name":"exec_command","arguments":""}}]},"finish_reason":null}]}`, id, model, callID))
		send(fmt.Sprintf(`{"id":%q,"object":"chat.completion.chunk","created":1700000000,"model":%q,"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"cmd\":\"echo TGW-CODEX-TOOL-OK\"}"}}]},"finish_reason":null}]}`, id, model))
		send(fmt.Sprintf(`{"id":%q,"object":"chat.completion.chunk","created":1700000000,"model":%q,"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`, id, model))
		send(fmt.Sprintf(`{"id":%q,"object":"chat.completion.chunk","created":1700000000,"model":%q,"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":12,"total_tokens":32}}`, id, model))
		send("[DONE]")
		return
	}
	send(fmt.Sprintf(`{"id":%q,"object":"chat.completion.chunk","created":1700000000,"model":%q,"choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`, id, model))
	send(fmt.Sprintf(`{"id":%q,"object":"chat.completion.chunk","created":1700000000,"model":%q,"choices":[{"index":0,"delta":{"content":"CODEX-OPENAI-DONE"},"finish_reason":null}]}`, id, model))
	send(fmt.Sprintf(`{"id":%q,"object":"chat.completion.chunk","created":1700000000,"model":%q,"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`, id, model))
	send(fmt.Sprintf(`{"id":%q,"object":"chat.completion.chunk","created":1700000000,"model":%q,"choices":[],"usage":{"prompt_tokens":30,"completion_tokens":8,"total_tokens":38}}`, id, model))
	send("[DONE]")
}

func (m *codexMockUpstream) serveAnthropic(w http.ResponseWriter, r *http.Request, body []byte) {
	if r.URL.Path != "/v1/messages" {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Model     string            `json:"model"`
		MaxTokens int               `json:"max_tokens"`
		Stream    bool              `json:"stream"`
		Messages  []json.RawMessage `json:"messages"`
		Tools     []struct {
			Name        string          `json:"name"`
			InputSchema json.RawMessage `json:"input_schema"`
		} `json:"tools"`
	}
	_ = json.Unmarshal(body, &req)
	hasToolResp := strings.Contains(string(body), `"tool_result"`)
	hasInputSch := false
	for _, tl := range req.Tools {
		if len(tl.InputSchema) > 0 {
			hasInputSch = true
			break
		}
	}
	rawText := string(body)
	rec := codexUpstreamRecord{
		Path:           r.URL.Path,
		Model:          req.Model,
		Stream:         req.Stream,
		HasAuthBear:    strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "),
		HasAPIKey:      r.Header.Get("x-api-key") != "",
		MaxTokens:      req.MaxTokens,
		MsgCount:       len(req.Messages),
		ToolCount:      len(req.Tools),
		HasToolResp:    hasToolResp,
		HasInputSch:    hasInputSch,
		HasUnattended:  strings.Contains(rawText, "【无人值守说明】"),
		HasSpecSection: strings.Contains(rawText, "## 规格文档"),
	}
	m.mu.Lock()
	doTool := m.toolThenText && !hasToolResp
	m.records = append(m.records, rec)
	seq := len(m.records)
	m.mu.Unlock()

	model := req.Model
	if model == "" {
		model = "mock-anthropic"
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	send := func(ev, data string) {
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev, data)
		if flusher != nil {
			flusher.Flush()
		}
	}
	id := fmt.Sprintf("msg_codex_%d", seq)
	send("message_start", fmt.Sprintf(`{"type":"message_start","message":{"id":%q,"type":"message","role":"assistant","model":%q,"content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":20,"output_tokens":1}}}`, id, model))
	if doTool {
		toolID := fmt.Sprintf("toolu_tgw_%d", seq)
		send("content_block_start", fmt.Sprintf(`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":%q,"name":"exec_command","input":{}}}`, toolID))
		send("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"cmd\":\"echo TGW-CODEX-TOOL-OK\"}"}}`)
		send("content_block_stop", `{"type":"content_block_stop","index":0}`)
		send("message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":12}}`)
		send("message_stop", `{"type":"message_stop"}`)
		return
	}
	send("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
	send("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"CODEX-ANTHROPIC-DONE"}}`)
	send("content_block_stop", `{"type":"content_block_stop","index":0}`)
	send("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":8}}`)
	send("message_stop", `{"type":"message_stop"}`)
}

type drillCallRow struct {
	InboundProtocol string
	Converted       int
	Outcome         string
	TaskRunID       string
	TokenGroupID    int64
	// InputTokens、OutputTokens 是这次调用的用量（calls 表可为空，读出为 0）。
	InputTokens  int64
	OutputTokens int64
}

func queryCallsByRun(t *testing.T, runID string) []drillCallRow {
	t.Helper()
	db := openDrillDB(t)
	rows, err := db.Query(`SELECT inbound_protocol, converted, outcome, task_run_id, COALESCE(token_group_id, 0),
		COALESCE(input_tokens, 0), COALESCE(output_tokens, 0)
		FROM calls WHERE task_run_id = ? ORDER BY started_at, request_id`, runID)
	if err != nil {
		t.Fatalf("查询 run %s 调用记录失败：%v", runID, err)
	}
	defer rows.Close()
	var out []drillCallRow
	for rows.Next() {
		var r drillCallRow
		if err := rows.Scan(&r.InboundProtocol, &r.Converted, &r.Outcome, &r.TaskRunID, &r.TokenGroupID, &r.InputTokens, &r.OutputTokens); err != nil {
			t.Fatalf("扫描 calls 失败：%v", err)
		}
		out = append(out, r)
	}
	return out
}

func createRealCodexAgent(t *testing.T, found agent.Found, name string, mainGroup int64) (agentID, keyID int64) {
	t.Helper()
	var created struct {
		ID int64 `json:"id"`
	}
	r := gw.api(http.MethodPost, "/api/agents", map[string]any{
		"kind":    "codex",
		"name":    name,
		"exePath": found.ExePath,
		"version": found.Version,
	}, &created)
	if r.status != http.StatusCreated || created.ID == 0 {
		t.Fatalf("登记真实 Codex agent 失败：status=%d body=%s", r.status, r.body)
	}
	r = gw.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/enable", created.ID), map[string]any{
		"ackUnattended": true,
		"mainGroupId":   mainGroup,
	}, nil)
	if r.status != http.StatusOK {
		t.Fatalf("启用真实 Codex agent 失败：status=%d body=%s", r.status, r.body)
	}
	var list []struct {
		ID  int64 `json:"id"`
		Key *struct {
			ID int64 `json:"id"`
		} `json:"key"`
	}
	r = gw.api(http.MethodGet, "/api/agents", nil, &list)
	if r.status != http.StatusOK {
		t.Fatalf("查询 agent 列表失败：status=%d body=%s", r.status, r.body)
	}
	for _, a := range list {
		if a.ID == created.ID && a.Key != nil {
			keyID = a.Key.ID
			break
		}
	}
	if keyID == 0 {
		t.Fatalf("未找到 Codex agent #%d 关联的对外 Key", created.ID)
	}
	t.Cleanup(func() {
		_ = gw.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/disable", created.ID), nil, nil)
	})
	return created.ID, keyID
}

func waitCodexState(t *testing.T, id int64, want string, timeout time.Duration) drillTaskView {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last drillTaskView
	for time.Now().Before(deadline) {
		last = getDrillTask(t, id)
		if last.State == want {
			return last
		}
		if (last.State == "done" || last.State == "failed" || last.State == "cancelled") && last.State != want {
			reason := ""
			if last.FailureReason != nil {
				reason = *last.FailureReason
			}
			t.Fatalf("任务 #%d 意外到达终态 %s（期望 %s），failureReason=%q\noutputTail:\n%s", id, last.State, want, reason, last.OutputTail)
		}
		time.Sleep(100 * time.Millisecond)
	}
	reason := ""
	if last.FailureReason != nil {
		reason = *last.FailureReason
	}
	t.Fatalf("等任务 #%d 进入 %s 超时，当前 %s（%s）\noutputTail:\n%s", id, want, last.State, reason, last.OutputTail)
	return last
}

// TestV2DrillCodex 对应 tasks.md T176：真实 Codex CLI 经 TGW /v1/responses 对接本地假上游。
func TestV2DrillCodex(t *testing.T) {
	skipLegacyScheduler(t)
	foundList := agent.Scan(context.Background(), agent.ScanOptions{
		IncludePATH: true,
		OnlyKinds:   []agent.Kind{model.KindCodex},
	})
	if len(foundList) == 0 {
		t.Skip("本机未找到可运行的 Codex CLI，跳过 T176")
	}
	codexFound := foundList[0]
	t.Logf("T176 发现真实 Codex：%s (%s)", codexFound.ExePath, codexFound.Version)

	reset(t)

	// 准备 OpenAI 与 Anthropic 两个自定义假上游，并分别注册为上游 + Token组。
	mockOpenAI := newCodexMockUpstream(t, "openai")
	mockAnthropic := newCodexMockUpstream(t, "anthropic")

	upOpenAI := mustCreate("/api/upstreams", map[string]any{
		"name":       uniqueName("codex-mock-openai"),
		"baseUrl":    mockOpenAI.URL(),
		"protocol":   "openai",
		"credential": "sk-mock-codex-openai",
		"models":     []string{"mock-gpt"},
	})
	grpOpenAI := mustCreate("/api/groups", map[string]any{
		"modelName": uniqueName("codex-grp-openai"),
		"members":   []map[string]any{{"upstreamId": upOpenAI, "upstreamModel": "mock-gpt", "weight": 1}},
	})

	upAnth := mustCreate("/api/upstreams", map[string]any{
		"name":       uniqueName("codex-mock-anthropic"),
		"baseUrl":    mockAnthropic.URL(),
		"protocol":   "anthropic",
		"credential": "sk-mock-codex-anthropic",
		"models":     []string{"mock-claude"},
	})
	grpAnth := mustCreate("/api/groups", map[string]any{
		"modelName": uniqueName("codex-grp-anthropic"),
		"members":   []map[string]any{{"upstreamId": upAnth, "upstreamModel": "mock-claude", "weight": 1}},
	})

	agentID, keyID := createRealCodexAgent(t, codexFound, uniqueName("real-codex"), grpOpenAI)

	t.Run("OpenAIUpstream_ToolAndText", func(t *testing.T) {
		mockOpenAI.resetRecords()
		mockOpenAI.setToolThenText(true)

		cwd := makeSpecWorkdir(t)
		taskID := submitDrillTask(t, cwd, "运行工具并汇报结果", "high", agentID)
		v := waitCodexState(t, taskID, "done", 60*time.Second)

		if len(v.Runs) != 1 || v.Runs[0].EndReason != "success" {
			t.Fatalf("应 1 次执行成功，得到 runs=%+v output=%s", v.Runs, v.OutputTail)
		}
		if v.SessionID == nil || *v.SessionID == "" {
			t.Fatalf("任务应记下非空 sessionId，输出：\n%s", v.OutputTail)
		}
		if !strings.Contains(v.OutputTail, `"turn.completed"`) {
			t.Errorf("输出应包含 turn.completed，实际：\n%s", v.OutputTail)
		}
		if !strings.Contains(v.OutputTail, "TGW-CODEX-TOOL-OK") {
			t.Errorf("输出应包含工具调用执行结果 TGW-CODEX-TOOL-OK，实际：\n%s", v.OutputTail)
		}
		if !strings.Contains(v.OutputTail, "CODEX-OPENAI-DONE") {
			t.Errorf("输出应包含最终纯文本回复 CODEX-OPENAI-DONE，实际：\n%s", v.OutputTail)
		}

		recs := mockOpenAI.snapshotRecords()
		if len(recs) < 2 {
			t.Fatalf("OpenAI 假上游应至少收到 2 次请求（工具调用 + 最终回复），实际 %d 次", len(recs))
		}
		if recs[0].Path != "/v1/chat/completions" || recs[0].Model != "mock-gpt" || !recs[0].Stream || !recs[0].HasAuthBear || recs[0].ToolCount == 0 {
			t.Errorf("首次请求不符合 OpenAI Chat Completions 形状：%+v", recs[0])
		}
		if !recs[0].HasUnattended || !recs[0].HasSpecSection {
			t.Errorf("发给上游的提示词不完整（可能被多行命令行参数截断）：HasUnattended=%v HasSpecSection=%v", recs[0].HasUnattended, recs[0].HasSpecSection)
		}
		if !recs[1].HasToolResp || recs[1].MsgCount <= recs[0].MsgCount {
			t.Errorf("次轮请求应带 tool 结果且消息条数增加：first=%+v second=%+v", recs[0], recs[1])
		}

		calls := queryCallsByRun(t, v.Runs[0].RunID)
		if len(calls) < 2 {
			t.Fatalf("calls 表应记录该 run 至少 2 次调用，实际 %d", len(calls))
		}
		for i, c := range calls {
			if c.InboundProtocol != "responses" || c.Converted != 1 || c.Outcome != "success" || c.TaskRunID != v.Runs[0].RunID {
				t.Errorf("calls[%d] 不符预期：%+v", i, c)
			}
		}
		t.Logf("T176 OpenAI 上游通过：calls=%d msgs=%d->%d sessionId=%s", len(calls), recs[0].MsgCount, recs[1].MsgCount, *v.SessionID)
	})

	t.Run("AnthropicUpstream_ToolAndText", func(t *testing.T) {
		r := gw.api(http.MethodPut, fmt.Sprintf("/api/agents/%d/main-group", agentID), map[string]any{"groupId": grpAnth}, nil)
		if r.status != http.StatusOK {
			t.Fatalf("切换主配置组到 Anthropic 失败：status=%d body=%s", r.status, r.body)
		}
		mockAnthropic.resetRecords()
		mockAnthropic.setToolThenText(true)

		cwd := makeSpecWorkdir(t)
		taskID := submitDrillTask(t, cwd, "通过 Anthropic 上游执行工具并回复", "high", agentID)
		v := waitCodexState(t, taskID, "done", 60*time.Second)

		if len(v.Runs) != 1 || v.Runs[0].EndReason != "success" {
			t.Fatalf("应 1 次执行成功，得到 runs=%+v output=%s", v.Runs, v.OutputTail)
		}
		if v.SessionID == nil || *v.SessionID == "" {
			t.Fatalf("任务应记下非空 sessionId")
		}
		if !strings.Contains(v.OutputTail, `"turn.completed"`) || !strings.Contains(v.OutputTail, "TGW-CODEX-TOOL-OK") || !strings.Contains(v.OutputTail, "CODEX-ANTHROPIC-DONE") {
			t.Errorf("输出缺少关键事件或内容：\n%s", v.OutputTail)
		}

		recs := mockAnthropic.snapshotRecords()
		if len(recs) < 2 {
			t.Fatalf("Anthropic 假上游应至少收到 2 次请求，实际 %d 次", len(recs))
		}
		if recs[0].Path != "/v1/messages" || recs[0].Model != "mock-claude" || !recs[0].Stream || !recs[0].HasAPIKey || recs[0].HasAuthBear || recs[0].MaxTokens <= 0 || !recs[0].HasInputSch {
			t.Errorf("首次请求不符合 Anthropic Messages 形状：%+v", recs[0])
		}
		if !recs[0].HasUnattended || !recs[0].HasSpecSection {
			t.Errorf("发给 Anthropic 上游的提示词不完整：HasUnattended=%v HasSpecSection=%v", recs[0].HasUnattended, recs[0].HasSpecSection)
		}
		if !recs[1].HasToolResp || recs[1].MsgCount <= recs[0].MsgCount {
			t.Errorf("次轮请求应带 tool_result 且消息条数增加：first=%+v second=%+v", recs[0], recs[1])
		}

		calls := queryCallsByRun(t, v.Runs[0].RunID)
		if len(calls) < 2 {
			t.Fatalf("calls 表应记录该 run 至少 2 次调用，实际 %d", len(calls))
		}
		for i, c := range calls {
			if c.InboundProtocol != "responses" || c.Converted != 1 || c.Outcome != "success" || c.TaskRunID != v.Runs[0].RunID {
				t.Errorf("calls[%d] 不符预期：%+v", i, c)
			}
		}
		t.Logf("T176 Anthropic 上游通过：calls=%d msgs=%d->%d sessionId=%s", len(calls), recs[0].MsgCount, recs[1].MsgCount, *v.SessionID)
	})

	t.Run("QuotaExceeded_ThenResumeHasMoreInput", func(t *testing.T) {
		r := gw.api(http.MethodPut, fmt.Sprintf("/api/agents/%d/main-group", agentID), map[string]any{"groupId": grpOpenAI}, nil)
		if r.status != http.StatusOK {
			t.Fatalf("切回 OpenAI 主配置组失败：status=%d body=%s", r.status, r.body)
		}
		mockOpenAI.resetRecords()
		mockOpenAI.setToolThenText(true)

		// 给 Codex 的 Key 挂 1 次阈值：第 1 轮返回工具调用耗尽额度，第 2 轮发回工具结果时被 429 rejected_threshold 拦截。
		addThreshold(t, "issued_key", keyID, uniqueName("codex-quota-1"), "sliding", int64(time.Hour/time.Millisecond), 1)
		t.Cleanup(func() { clearKeyThresholds(t, keyID) })

		cwd := makeSpecWorkdir(t)
		taskID := submitDrillTask(t, cwd, "额度打断后应等待额度并续接", "high", agentID)
		v := waitCodexState(t, taskID, "waiting_quota", 60*time.Second)

		if len(v.Runs) != 1 {
			t.Fatalf("进入 waiting_quota 时应有 1 次执行，实际 %+v", v.Runs)
		}
		run1 := v.Runs[0]
		if run1.EndReason != "quota" || run1.QuotaKind != "key_threshold" {
			t.Errorf("第 1 次执行应判为 quota/key_threshold，得到 endReason=%q quotaKind=%q", run1.EndReason, run1.QuotaKind)
		}
		if run1.ExitCode == nil || *run1.ExitCode != 1 {
			t.Errorf("Codex 被 429 拒绝后应以退出码 1 结束，得到 %v", run1.ExitCode)
		}
		if !strings.Contains(v.OutputTail, `"turn.failed"`) {
			t.Errorf("输出应包含 turn.failed，实际：\n%s", v.OutputTail)
		}
		if v.SessionID == nil || *v.SessionID == "" {
			t.Fatalf("第 1 次执行前已发 thread.started，任务应已保留 sessionId")
		}
		sid1 := *v.SessionID

		calls1 := queryCallsByRun(t, run1.RunID)
		if len(calls1) < 2 || calls1[len(calls1)-1].Outcome != "rejected_threshold" {
			t.Errorf("第 1 次执行最后一条调用应为 rejected_threshold，实际 %+v", calls1)
		}
		recsBeforeResume := mockOpenAI.snapshotRecords()
		if len(recsBeforeResume) != 1 {
			t.Fatalf("第 1 次执行假上游应只收到 1 次请求（第 2 次被阈值挡在网关），实际 %d 次", len(recsBeforeResume))
		}
		firstMsgCount := recsBeforeResume[0].MsgCount

		// 清除阈值并立即重试：调度器用 exec resume <sid1> 续接。
		clearKeyThresholds(t, keyID)
		mockOpenAI.setToolThenText(false) // 续接后直接纯文本回复即可，观察首条请求消息数是否增加
		r = gw.api(http.MethodPost, fmt.Sprintf("/api/tasks/%d/retry", taskID), nil, nil)
		if r.status != http.StatusAccepted {
			t.Fatalf("立即重试失败：status=%d body=%s", r.status, r.body)
		}
		v2 := waitCodexState(t, taskID, "done", 60*time.Second)

		if len(v2.Runs) != 2 || !v2.Runs[1].Resumed || v2.Runs[1].EndReason != "success" {
			t.Fatalf("第 2 次执行应为 resumed=true 且 success，实际 %+v", v2.Runs)
		}
		if v2.SessionID == nil || *v2.SessionID != sid1 {
			t.Errorf("续接后 sessionId 应保持 %q，得到 %v", sid1, v2.SessionID)
		}
		recsAll := mockOpenAI.snapshotRecords()
		if len(recsAll) < 2 {
			t.Fatalf("续接后假上游应至少累计 2 次请求，实际 %d", len(recsAll))
		}
		resumedMsgCount := recsAll[1].MsgCount
		if resumedMsgCount <= firstMsgCount {
			t.Errorf("续接会话发给上游的消息条数应多于首次：%d <= %d", resumedMsgCount, firstMsgCount)
		}
		t.Logf("T176 额度不足 + 续接会话通过：sessionId=%s msgs=%d->%d", sid1, firstMsgCount, resumedMsgCount)
	})

	t.Run("BadConfig_FakeSuccessBlocked", func(t *testing.T) {
		// 仅在测试里用 cmdTemplate 把 wire_api 覆盖为 "chat"（codex-cli 0.166.0 配置错误时退出码 0、无 turn.completed）。
		r := gw.api(http.MethodPatch, fmt.Sprintf("/api/agents/%d", agentID), map[string]any{
			"cmdTemplate": `-c model_providers.tgw.wire_api="chat"`,
		}, nil)
		if r.status != http.StatusOK {
			t.Fatalf("设置测试 cmdTemplate 失败：status=%d body=%s", r.status, r.body)
		}
		t.Cleanup(func() {
			_ = gw.api(http.MethodPatch, fmt.Sprintf("/api/agents/%d", agentID), map[string]any{"cmdTemplate": ""}, nil)
		})

		mockOpenAI.resetRecords()
		cwd := makeSpecWorkdir(t)
		taskID := submitDrillTask(t, cwd, "故意破坏 wire_api 的假成功拦截测试", "high", agentID)
		v := waitCodexState(t, taskID, "failed", 60*time.Second)

		if v.State == "done" {
			t.Fatalf("假成功不应被判为已完成")
		}
		if len(v.Runs) < 1 {
			t.Fatalf("应至少有 1 次执行记录")
		}
		for i, run := range v.Runs {
			if run.EndReason != "agent_failed" {
				t.Errorf("runs[%d] 应判为 agent_failed，得到 %+v", i, run)
			}
			if run.ExitCode == nil {
				t.Errorf("runs[%d] 应记录退出码", i)
			} else if *run.ExitCode != 0 {
				t.Logf("注意：runs[%d] 退出码为 %d（若新版 Codex 改为非 0 退出同样被拦住）", i, *run.ExitCode)
			}
		}
		if v.FailureReason == nil || *v.FailureReason == "" {
			t.Errorf("失败任务应写明 failureReason")
		}
		if got := len(mockOpenAI.snapshotRecords()); got != 0 {
			t.Errorf("配置错误时不应产生任何上游请求，实际 %d", got)
		}
		t.Logf("T176 假成功被拦住（坏 -c 配置）通过：state=%s runs=%d reason=%q", v.State, len(v.Runs), *v.FailureReason)
	})

	t.Run("ExitZeroWithoutTurnCompleted_Blocked", func(t *testing.T) {
		// 传 --help 让真实 Codex 打印帮助并以退出码 0 结束、且不输出 turn.completed，
		// 专门验证调度器在真实进程上拦住「退出码 0 但没有报告完成」的假成功。
		r := gw.api(http.MethodPatch, fmt.Sprintf("/api/agents/%d", agentID), map[string]any{
			"cmdTemplate": "--help",
		}, nil)
		if r.status != http.StatusOK {
			t.Fatalf("设置 --help cmdTemplate 失败：status=%d body=%s", r.status, r.body)
		}
		t.Cleanup(func() {
			_ = gw.api(http.MethodPatch, fmt.Sprintf("/api/agents/%d", agentID), map[string]any{"cmdTemplate": ""}, nil)
		})

		mockOpenAI.resetRecords()
		cwd := makeSpecWorkdir(t)
		taskID := submitDrillTask(t, cwd, "退出码 0 但无 turn.completed 假成功测试", "high", agentID)
		v := waitCodexState(t, taskID, "failed", 60*time.Second)

		if len(v.Runs) < 1 {
			t.Fatalf("应至少有 1 次执行记录")
		}
		for i, run := range v.Runs {
			if run.EndReason != "agent_failed" {
				t.Errorf("runs[%d] 应判为 agent_failed，得到 %+v", i, run)
			}
			if run.ExitCode == nil || *run.ExitCode != 0 {
				t.Errorf("runs[%d] 退出码应为 0（才能验证退出码 0 的假成功拦截），得到 %v", i, run.ExitCode)
			}
		}
		if v.FailureReason == nil || !strings.Contains(*v.FailureReason, "agent 没有报告完成") {
			t.Errorf("failureReason 应包含「agent 没有报告完成」，得到 %v", v.FailureReason)
		}
		if got := len(mockOpenAI.snapshotRecords()); got != 0 {
			t.Errorf("不应产生任何上游请求，实际 %d", got)
		}
		t.Logf("T176 退出码 0 假成功被拦住通过：state=%s runs=%d exitCode=0 reason=%q", v.State, len(v.Runs), *v.FailureReason)
	})
}
