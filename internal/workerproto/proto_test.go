package workerproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"unicode/utf8"
)

func mustEncode(t *testing.T, seq int, typ string, body any) []byte {
	t.Helper()
	line, err := Encode("run-1", 2, seq, typ, body)
	if err != nil {
		t.Fatalf("Encode(%s, seq=%d) 失败：%v", typ, seq, err)
	}
	return line
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	line := mustEncode(t, 1, TypeStart, StartBody{
		TaskID: "41", Round: 1, SubmissionID: "sub-1", Mode: ModeNew, Model: "fake-model",
		BaseURL: "http://127.0.0.1:1/v1", Tools: []string{}, Budget: Budget{Model: 32, Tool: 64, Debug: 3},
	})
	f, err := Decode(line, "run-1", 2)
	if err != nil {
		t.Fatalf("Decode 失败：%v", err)
	}
	if f.Type != TypeStart || f.Seq != 1 || f.Generation != 2 {
		t.Fatalf("解出的帧不对：%+v", f)
	}
	var sb StartBody
	if err := DecodeBody(f, &sb); err != nil {
		t.Fatalf("DecodeBody 失败：%v", err)
	}
	if sb.TaskID != "41" || sb.Round != 1 || sb.SubmissionID != "sub-1" || sb.Mode != ModeNew || sb.Model != "fake-model" {
		t.Errorf("start body 不对：%+v", sb)
	}
	if sb.Tools == nil || len(sb.Tools) != 0 {
		t.Errorf("tools 应为空数组而非 nil：%#v", sb.Tools)
	}
	if err := sb.Validate(); err != nil {
		t.Errorf("Validate 应通过：%v", err)
	}
}

// 封套的每一项都要核对：v、runId、generation、seq、type、body。
func TestDecodeRejectsBadEnvelope(t *testing.T) {
	good := `{"v":1,"runId":"run-1","generation":2,"seq":1,"type":"ack","body":{"through":1}}`
	cases := []struct {
		name string
		line string
		want string
	}{
		{"版本不符", `{"v":2,"runId":"run-1","generation":2,"seq":1,"type":"ack","body":{"through":1}}`, "协议版本"},
		{"runId 不符（旧代次回放）", `{"v":1,"runId":"run-0","generation":2,"seq":1,"type":"ack","body":{"through":1}}`, "runId"},
		{"代次不符", `{"v":1,"runId":"run-1","generation":1,"seq":1,"type":"ack","body":{"through":1}}`, "代次"},
		{"seq 为 0", `{"v":1,"runId":"run-1","generation":2,"seq":0,"type":"ack","body":{"through":1}}`, "seq"},
		{"seq 为负", `{"v":1,"runId":"run-1","generation":2,"seq":-3,"type":"ack","body":{"through":1}}`, "seq"},
		{"缺 type", `{"v":1,"runId":"run-1","generation":2,"seq":1,"body":{"through":1}}`, "type"},
		{"body 不是对象", `{"v":1,"runId":"run-1","generation":2,"seq":1,"type":"ack","body":[1]}`, "body"},
		{"body 缺失", `{"v":1,"runId":"run-1","generation":2,"seq":1,"type":"ack"}`, "body"},
		{"未知顶层字段", `{"v":1,"runId":"run-1","generation":2,"seq":1,"type":"ack","body":{"through":1},"extra":true}`, "extra"},
		{"重复顶层键", `{"v":1,"runId":"run-1","generation":2,"seq":1,"type":"ack","body":{"through":1},"seq":1}`, "重复的键"},
		{"重复 body 键", `{"v":1,"runId":"run-1","generation":2,"seq":1,"type":"ack","body":{"through":1,"through":1}}`, "重复的键"},
		{"不是 JSON", `not json`, "合法的协议帧"},
		{"一行两个值", good + ` {"v":1}`, "合法的协议帧"},
		{"无效 UTF-8", "{\"v\":1,\"runId\":\"\xff\",\"generation\":2,\"seq\":1,\"type\":\"ack\",\"body\":{}}", "UTF-8"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Decode([]byte(c.line), "run-1", 2)
			if err == nil {
				t.Fatalf("应拒绝：%s", c.line)
			}
			if !IsProtocol(err) {
				t.Errorf("应是协议错误：%v", err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("错误信息不含 %q：%v", c.want, err)
			}
		})
	}
	if _, err := Decode([]byte(good), "run-1", 2); err != nil {
		t.Fatalf("对照的好帧应通过：%v", err)
	}
}

// 封套之外的 body 也拒绝未知字段与重复键。
func TestDecodeBodyStrict(t *testing.T) {
	f, err := Decode(mustEncode(t, 1, TypeStart, map[string]any{
		"taskId": "1", "round": 1, "submissionId": "s", "mode": "new", "sessionId": "", "cursor": 0,
		"model": "m", "baseUrl": "u", "tools": []string{}, "budget": map[string]any{"model": 1, "tool": 2, "debug": 3},
		"unknownField": 1,
	}), "run-1", 2)
	if err != nil {
		t.Fatal(err)
	}
	var sb StartBody
	if err := DecodeBody(f, &sb); err == nil {
		t.Fatal("body 里的未知字段应被拒绝")
	}
}

// 序号：连续接受；跳号（缺帧）、回退、同序异内容（冲突）都是协议错误；重复同序同字节丢弃。
func TestTracker(t *testing.T) {
	tr := NewTracker()
	mk := func(seq int, summary string) (Frame, []byte) {
		line := mustEncode(t, seq, TypeProgress, ProgressBody{Kind: ProgressPlan, Summary: summary, Cursor: seq})
		f, err := Decode(line, "run-1", 2)
		if err != nil {
			t.Fatalf("Decode：%v", err)
		}
		return f, line
	}
	accept := func(seq int, summary string) (dup bool) {
		f, line := mk(seq, summary)
		dup, err := tr.Accept(f, line)
		if err != nil {
			t.Fatalf("seq=%d 应被接受：%v", seq, err)
		}
		return dup
	}

	if dup := accept(1, "a"); dup {
		t.Error("第 1 帧不是重复")
	}
	if tr.Next() != 2 || tr.Through() != 1 {
		t.Errorf("收下第 1 帧后 Next=%d Through=%d", tr.Next(), tr.Through())
	}
	// 重复同序同字节：丢弃
	if dup := accept(1, "a"); !dup {
		t.Error("同序同字节应判为重复")
	}
	if tr.Next() != 2 {
		t.Errorf("重复帧不推进序号：Next=%d", tr.Next())
	}
	// 同序异内容：冲突
	if _, err := tr.Accept(mk(1, "b")); err == nil || !strings.Contains(err.Error(), "冲突") {
		t.Errorf("同序异内容应冲突：%v", err)
	}
	// 跳号：缺帧
	if _, err := tr.Accept(mk(3, "c")); err == nil || !strings.Contains(err.Error(), "缺帧") {
		t.Errorf("跳号应报缺帧：%v", err)
	}
	// 正常继续
	accept(2, "d")
	if tr.Through() != 2 {
		t.Errorf("Through=%d", tr.Through())
	}
	// 抢占：先收 3，再回退到 2（已收的不同内容）
	if _, err := tr.Accept(mk(2, "x")); err == nil {
		t.Error("回退且内容不同应冲突")
	}
}

// 行读取：LF 与 CRLF 都容忍；空行跳过由调用方处理；截断与超长是协议错误。
func TestLineReader(t *testing.T) {
	t.Run("逐行读出", func(t *testing.T) {
		lr := NewLineReader(strings.NewReader("{\"a\":1}\n{\"b\":2}\r\n{\"c\":3}\n"))
		for _, want := range []string{`{"a":1}`, `{"b":2}`, `{"c":3}`} {
			got, err := lr.ReadLine()
			if err != nil {
				t.Fatalf("读 %s 失败：%v", want, err)
			}
			if string(got) != want {
				t.Errorf("got %q want %q", got, want)
			}
		}
		if _, err := lr.ReadLine(); !errors.Is(err, ErrEof) {
			t.Errorf("读到末尾应是 ErrEof：%v", err)
		}
	})
	t.Run("截断：有内容但没换行就是 EOF", func(t *testing.T) {
		lr := NewLineReader(strings.NewReader("{\"partial\":true"))
		_, err := lr.ReadLine()
		if err == nil || !IsProtocol(err) || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("截断应为协议错误（ErrUnexpectedEOF）：%v", err)
		}
	})
	t.Run("超长一帧被拒，且隔开后续内容", func(t *testing.T) {
		big := `{"x":"` + strings.Repeat("a", MaxFrame) + `"}`
		lr := NewLineReader(strings.NewReader(big + "\n" + `{"ok":1}` + "\n"))
		_, err := lr.ReadLine()
		if err == nil || !errors.Is(err, ErrFrameTooLong) || !IsProtocol(err) {
			t.Fatalf("超长帧应报 ErrFrameTooLong：%v", err)
		}
		got, err := lr.ReadLine()
		if err != nil || string(got) != `{"ok":1}` {
			t.Errorf("超长帧之后的一行应能正常读出：%q %v", got, err)
		}
	})
	t.Run("恰好上限的一帧可以读", func(t *testing.T) {
		// 总长 = MaxFrame 字节（不含换行）
		prefix := `{"x":"`
		suffix := `"}`
		line := prefix + strings.Repeat("a", MaxFrame-len(prefix)-len(suffix)) + suffix
		if len(line) != MaxFrame {
			t.Fatalf("构造的帧 %d 字节", len(line))
		}
		got, err := NewLineReader(strings.NewReader(line + "\n")).ReadLine()
		if err != nil || len(got) != MaxFrame {
			t.Errorf("上限内的帧应可读：len=%d err=%v", len(got), err)
		}
	})
}

// Encode 拒绝超过上限的帧，且 body 必须是对象。
func TestEncodeLimits(t *testing.T) {
	big := map[string]any{"text": strings.Repeat("a", MaxFrame)}
	if _, err := Encode("run-1", 1, 1, TypeInput, big); !errors.Is(err, ErrFrameTooLong) {
		t.Errorf("超过上限的帧应报 ErrFrameTooLong：%v", err)
	}
	if _, err := Encode("run-1", 1, 1, TypeInput, []int{1, 2}); err == nil {
		t.Error("body 不是对象应被拒绝")
	}
	// 引号与中文按实际编码长度算
	if _, err := Encode("run-1", 1, 1, TypeInput, map[string]any{"text": strings.Repeat("\"", MaxFrame/6)}); err != nil {
		t.Errorf("按转义后长度未超限的应通过：%v", err)
	}
}

// 长文本按完整字符拆分，拼回去等于原文，每段编码后不超过预算。
func TestSplitText(t *testing.T) {
	in := strings.Repeat("甲乙丙a\"b\n", 500) // 含多字节、引号、换行（会被转义）
	parts := SplitText(in, 200)
	if len(parts) < 2 {
		t.Fatalf("应拆成多段：%d", len(parts))
	}
	if strings.Join(parts, "") != in {
		t.Fatal("拼接后与原文不同")
	}
	for i, p := range parts {
		if !json.Valid([]byte("\"" + strings.ReplaceAll(p, "\"", "\\\"") + "\"")) {
			// 用 json.Marshal 实测更准
		}
		b, _ := json.Marshal(p)
		if len(b) > 200 {
			t.Errorf("第 %d 段编码后 %d 字节，超过预算", i, len(b))
		}
	}
	if got := SplitText("", 100); len(got) != 1 || got[0] != "" {
		t.Errorf("空文本应返回一个空段：%#v", got)
	}
}

func TestClip(t *testing.T) {
	if got := Clip("abc", 10); got != "abc" {
		t.Errorf("没超限不改：%q", got)
	}
	got := Clip(strings.Repeat("字", 100), 31)
	if len(got) > 31 || !strings.HasSuffix(got, "…") {
		t.Errorf("截断应按字节且带省略号：%d %q", len(got), got)
	}
	if !utf8.ValidString(got) {
		t.Errorf("截断不能切坏 UTF-8 字符：%q", got)
	}
	if body := strings.TrimSuffix(got, "…"); body != strings.Repeat("字", len(body)/3) || len(body) == 0 {
		t.Errorf("截断应保留尽量多的完整字符：%q", got)
	}
	if got := Clip(strings.Repeat("字", 100), 2); !utf8.ValidString(got) {
		t.Errorf("预算小于一个字符时也不能切坏 UTF-8：%q", got)
	}
}

// 每个 body 的 Validate 都要挡住缺字段与非法枚举。
func TestBodyValidators(t *testing.T) {
	badStart := []StartBody{
		{Mode: "bogus", TaskID: "1", SubmissionID: "s", Model: "m", BaseURL: "u", Round: 1, Tools: []string{}},
		{Mode: ModeNew, TaskID: "", SubmissionID: "s", Model: "m", BaseURL: "u", Round: 1, Tools: []string{}},
		{Mode: ModeNew, TaskID: "1", SubmissionID: "s", Model: "m", BaseURL: "u", Round: 0, Tools: []string{}},
		{Mode: ModeNew, TaskID: "1", SubmissionID: "s", Model: "m", BaseURL: "u", Round: 1, Tools: []string{}, SessionID: "x"},
		{Mode: ModeResume, TaskID: "1", SubmissionID: "s", Model: "m", BaseURL: "u", Round: 1, Tools: []string{}},
		{Mode: ModeNew, TaskID: "1", SubmissionID: "s", Model: "m", BaseURL: "u", Round: 1},
		{Mode: ModeNew, TaskID: "1", SubmissionID: "s", Model: "m", BaseURL: "u", Round: 1, Tools: []string{}, Budget: Budget{Model: -1}},
	}
	for i, b := range badStart {
		if err := b.Validate(); err == nil {
			t.Errorf("非法的 start #%d 应被拒绝：%+v", i, b)
		}
	}
	if err := (StartBody{Mode: ModeResume, TaskID: "1", SubmissionID: "s", Model: "m", BaseURL: "u", Round: 1, Tools: []string{}, SessionID: "sess"}).Validate(); err != nil {
		t.Errorf("合法的 resume start 应通过：%v", err)
	}
	for i, b := range []ReadyBody{{}, {Protocol: 1, EngineVersion: "x"}, {Protocol: 1, EngineVersion: "x", BridgeVersion: "y"}} {
		if err := b.Validate(); err == nil {
			t.Errorf("非法的 ready #%d 应被拒绝", i)
		}
	}
	for i, b := range []ProgressBody{{Kind: "bogus", Summary: "x"}, {Kind: ProgressText, Summary: strings.Repeat("a", MaxSummary+1)}, {Kind: ProgressText, Cursor: -1}} {
		if err := b.Validate(); err == nil {
			t.Errorf("非法的 progress #%d 应被拒绝", i)
		}
	}
	// purpose 不限定为已知的三个值（契约 9.2）：没见过的用途照常预扣。非法的是空的、带大写或符号的、过长的。
	// 引擎的标识符是 snake_case（crate::id 生成 `attempt_<十六进制>`，用途名如 auto_approver）：
	// operationId 带下划线，没见过的用途名也照常接受。
	for i, b := range []ReserveBody{
		{RequestID: "reserve-1", OperationID: "attempt_0123456789abcdef0123456789abcdef", SubmissionID: "sub-1", Purpose: PurposeInference},
		{RequestID: "reserve-2", OperationID: "compaction_0123456789abcdef", SubmissionID: "sub-1", Purpose: PurposeCompaction},
		{RequestID: "reserve-3", OperationID: "attempt_x", SubmissionID: "sub-1", Purpose: PurposeSummary},
		{RequestID: "reserve-4", OperationID: "review_x", SubmissionID: "sub-1", Purpose: "auto_approver"},
		{RequestID: "reserve-5", OperationID: "o", SubmissionID: "sub-1", Purpose: "guardrail"},
		{RequestID: "reserve-6", OperationID: "o", SubmissionID: "sub-1", Purpose: "some-new-purpose-2"},
		{RequestID: "reserve-7", OperationID: "o", SubmissionID: "sub-1", Purpose: strings.Repeat("a", maxPurposeLen)},
	} {
		if err := b.Validate(); err != nil {
			t.Errorf("合法的 reserve #%d 不应被拒绝：%v", i, err)
		}
	}
	for i, b := range []ReserveBody{
		{},
		{RequestID: "r", OperationID: "o", SubmissionID: "s"},
		{RequestID: "r", OperationID: "o", SubmissionID: "s", Purpose: "bogus!"},
		{RequestID: "r", OperationID: "o", SubmissionID: "s", Purpose: "Auto_Approver"},
		{RequestID: "r", OperationID: "o", SubmissionID: "s", Purpose: "a b"},
		{RequestID: "r", OperationID: "o", SubmissionID: "s", Purpose: "自动审批"},
		{RequestID: "r", OperationID: "o", SubmissionID: "s", Purpose: strings.Repeat("a", maxPurposeLen+1)},
		{RequestID: "", OperationID: "o", SubmissionID: "s", Purpose: PurposeInference},
		{RequestID: "r", OperationID: "", SubmissionID: "s", Purpose: PurposeInference},
		{RequestID: "r", OperationID: "o", SubmissionID: "", Purpose: PurposeInference},
	} {
		if err := b.Validate(); err == nil {
			t.Errorf("非法的 reserve #%d 应被拒绝", i)
		}
	}
	if !purposeName(strings.Repeat("a", maxPurposeLen)) || purposeName("") {
		t.Error("purpose 的长度上限应当正好是 maxPurposeLen")
	}
	for i, b := range []PermitBody{{}, {ReplyTo: 1, RequestID: "r"}} {
		if err := b.Validate(); err == nil {
			t.Errorf("非法的 permit #%d 应被拒绝", i)
		}
	}
	for i, b := range []InteractionBody{
		{RequestID: "r", SessionID: "s", TurnID: "t", SDKInteractionID: "i", Kind: "bogus"},
		{RequestID: "r", SessionID: "s", TurnID: "t", SDKInteractionID: "i", Kind: InteractionApproval},
		{RequestID: "r", SessionID: "s", TurnID: "t", SDKInteractionID: "i", Kind: InteractionQuestion, Question: "q"},
		{RequestID: "r", SessionID: "s", TurnID: "t", SDKInteractionID: "i", Kind: InteractionSafety},
	} {
		if err := b.Validate(); err == nil {
			t.Errorf("非法的 interaction #%d 应被拒绝", i)
		}
	}
	for i, b := range []DecisionBody{{}, {ReplyTo: 1, RequestID: "r", SDKInteractionID: "i", Action: ActionAnswer}, {ReplyTo: 1, RequestID: "r", SDKInteractionID: "i", Action: "bogus"}} {
		if err := b.Validate(); err == nil {
			t.Errorf("非法的 decision #%d 应被拒绝", i)
		}
	}
	for i, b := range []ToolRequestBody{{}, {RequestID: "r", SessionID: "s", TurnID: "t", CallID: "c"}} {
		if err := b.Validate(); err == nil {
			t.Errorf("非法的 tool.request #%d 应被拒绝", i)
		}
	}
	for i, b := range []ToolResultBody{{}, {ReplyTo: 1, RequestID: "r", CallID: "c", TurnID: "t", Result: ToolResult{OK: false}}} {
		if err := b.Validate(); err == nil {
			t.Errorf("非法的 tool.result #%d 应被拒绝", i)
		}
	}
	for i, b := range []AckBody{{}, {Through: -1}} {
		if err := b.Validate(); err == nil {
			t.Errorf("非法的 ack #%d 应被拒绝", i)
		}
	}
	for i, b := range []CancelBody{{}, {Reason: "bogus"}} {
		if err := b.Validate(); err == nil {
			t.Errorf("非法的 cancel #%d 应被拒绝", i)
		}
	}
	for i, b := range []EndBody{
		{Status: "bogus", SessionID: "s", Pending: []string{}},
		{Status: EndCompleted, Pending: []string{}},
		{Status: EndInterrupted, SessionID: "s", Pending: []string{}},
		{Status: EndCompleted, SessionID: "s", Pending: []string{"x"}},
		{Status: EndCompleted, SessionID: "s", Pending: []string{}, ProviderError: &ProviderError{Category: "rate_limit"}},
		{Status: EndFailed, SessionID: "s", Pending: []string{}, Detail: strings.Repeat("a", MaxDetail+1)},
	} {
		if err := b.Validate(); err == nil {
			t.Errorf("非法的 end #%d 应被拒绝：%+v", i, b)
		}
	}
	code := 429
	if err := (EndBody{Status: EndFailed, SessionID: "s", Pending: []string{}, ProviderError: &ProviderError{Category: "rate_limit", Retryable: true, HTTPStatus: &code}}).Validate(); err != nil {
		t.Errorf("带 providerError 的 failed 应通过：%v", err)
	}
}

func TestWriterFlushesWholeLines(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	if err := w.WriteLine([]byte(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteLine([]byte(`{"b":2}`)); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "{\"a\":1}\n{\"b\":2}\n" {
		t.Errorf("写出内容：%q", buf.String())
	}
	// 写到已关闭的写入器：返回错误而不是假装成功
	w2 := NewWriter(failWriter{})
	if err := w2.WriteLine([]byte("x")); err == nil {
		t.Error("写失败应返回错误")
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func TestSenderNumbersMonotonically(t *testing.T) {
	s := NewSender("run-1", 3)
	_, seq1, err := s.Next(TypeAck, AckBody{Through: 1})
	if err != nil || seq1 != 1 {
		t.Fatalf("第一帧 seq=%d err=%v", seq1, err)
	}
	_, seq2, _ := s.Next(TypeAck, AckBody{Through: 2})
	if seq2 != 2 || s.Sent() != 2 {
		t.Errorf("第二帧 seq=%d Sent=%d", seq2, s.Sent())
	}
}
