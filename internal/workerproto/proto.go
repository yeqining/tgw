// Package workerproto 是受管进程协议 v1 的编解码与校验（specs/006-openworker-execution/contracts/execution.md
// 第 2 节与第 8 节）。这里只有纯逻辑：把一行 UTF-8 JSON 变成带校验结果的帧、按方向核对序号、
// 把长文本拆成有序片段。不启动进程、不读写管道、不碰数据库——那些在 taskexec 与 scheduler 里。
package workerproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"
)

// Version 是协议版本。
const Version = 1

// MaxFrame 是一帧（整行，含封套）的字节上限。超过即拒绝。
const MaxFrame = 1 << 20

// MaxSummary 是 progress.summary 的字节上限；MaxDetail 是 end.detail 的上限。
const (
	MaxSummary = 4096
	MaxDetail  = 2048
)

// Frame 是一个解开的帧。Body 保留原始 JSON（按需再解到具体的结构里）。
type Frame struct {
	RunID      string
	Generation int
	Seq        int
	Type       string
	Body       json.RawMessage
}

// 帧类型。方向见契约第 2 节的表；两端各按自己的状态机决定收发哪些。
const (
	TypeStart        = "start"
	TypeReady        = "ready"
	TypeSession      = "session"
	TypeInput        = "input"
	TypeProgress     = "progress"
	TypeModelReserve = "model.reserve"
	TypeModelPermit  = "model.permit"
	TypeInteraction  = "interaction"
	TypeDecision     = "decision"
	TypeToolRequest  = "tool.request"
	TypeToolResult   = "tool.result"
	TypeAck          = "ack"
	TypeCancel       = "cancel"
	TypeEnd          = "end"
)

// EndStatus 是 end.body.status 的取值。
type EndStatus string

const (
	EndCompleted   EndStatus = "completed"
	EndInterrupted EndStatus = "interrupted"
	EndFailed      EndStatus = "failed"
	EndCancelled   EndStatus = "cancelled"
	EndLimited     EndStatus = "limited"
)

// 错误。调用方用 IsProtocol 区分「协议错误（停止执行并核对）」与其他错误。
var (
	// ErrProtocol 是一切协议错误的外层：格式、封套、序号冲突、未知类型。
	ErrProtocol = errors.New("受管进程协议错误")
	// ErrFrameTooLong 是单帧超过 MaxFrame。
	ErrFrameTooLong = errors.New("帧超过长度上限")
	// ErrEof 是对端关闭了管道。
	ErrEof = errors.New("对端关闭了管道")
)

// protoError 同时属于 ErrProtocol（停止执行并核对）与一个具体的内层错误（如 ErrFrameTooLong），
// 所以 errors.Is 对两者都成立。
type protoError struct {
	msg   string
	inner error
}

func (e *protoError) Error() string {
	if e.inner != nil {
		return e.msg + "：" + e.inner.Error()
	}
	return e.msg
}

func (e *protoError) Is(target error) bool {
	return target == ErrProtocol || (e.inner != nil && errors.Is(e.inner, target))
}

func (e *protoError) Unwrap() error { return e.inner }

func protoErr(format string, args ...any) error {
	return &protoError{msg: fmt.Sprintf(format, args...)}
}

func protoErrWrap(inner error, format string, args ...any) error {
	return &protoError{msg: fmt.Sprintf(format, args...), inner: inner}
}

// IsProtocol 报告 err 是不是协议错误（含帧超长与对端关闭）。
func IsProtocol(err error) bool { return err != nil && errors.Is(err, ErrProtocol) }

type envelope struct {
	V          int             `json:"v"`
	RunID      string          `json:"runId"`
	Generation int             `json:"generation"`
	Seq        int             `json:"seq"`
	Type       string          `json:"type"`
	Body       json.RawMessage `json:"body"`
}

// Decode 把一行解成帧并核对封套（版本、runId、generation、type、body 是对象）。
// 序号由 Tracker 核对——这里只要求是正整数。
//
// 严格之处：拒绝重复的 JSON 键与未知的顶层字段。协议帧由两端自己的程序生成，不存在
// 「多一个字段也无妨」的兼容需要，宽松只会让伪造的帧蒙混过关（契约第 8.1 节）。
func Decode(line []byte, runID string, generation int) (Frame, error) {
	if len(line) > MaxFrame {
		return Frame{}, protoErrWrap(ErrFrameTooLong, "帧 %d 字节，上限 %d", len(line), MaxFrame)
	}
	if !utf8.Valid(line) {
		return Frame{}, protoErr("帧不是合法的 UTF-8")
	}
	var env envelope
	if err := strictUnmarshal(line, &env); err != nil {
		return Frame{}, protoErr("不是合法的协议帧：%v", err)
	}
	if env.V != Version {
		return Frame{}, protoErr("协议版本是 %d，本端是 %d", env.V, Version)
	}
	if env.RunID != runID {
		return Frame{}, protoErr("runId 是 %q，本运行是 %q", env.RunID, runID)
	}
	if env.Generation != generation {
		return Frame{}, protoErr("代次是 %d，本运行是第 %d 代", env.Generation, generation)
	}
	if env.Seq < 1 {
		return Frame{}, protoErr("seq 是 %d，应为正整数", env.Seq)
	}
	if env.Type == "" {
		return Frame{}, protoErr("没有 type")
	}
	if len(env.Body) == 0 || env.Body[0] != '{' {
		return Frame{}, protoErr("%s 帧的 body 不是对象", env.Type)
	}
	return Frame{RunID: env.RunID, Generation: env.Generation, Seq: env.Seq, Type: env.Type, Body: env.Body}, nil
}

// strictUnmarshal 解 JSON，拒绝重复键与未知字段（结构体字段都要有 json 标签）。
func strictUnmarshal(data []byte, v any) error {
	if err := hasDuplicateKeys(data); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("一行里有多于一个 JSON 值")
	}
	return nil
}

// hasDuplicateKeys 沿 JSON 文本走一遍，任何对象里出现同名键就报错。
func hasDuplicateKeys(data []byte) error {
	var walk func(dec *json.Decoder) error
	walk = func(dec *json.Decoder) error {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		delim, ok := tok.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return err
				}
				key, _ := keyTok.(string)
				if seen[key] {
					return fmt.Errorf("对象里有重复的键 %q", key)
				}
				seen[key] = true
				if err := walk(dec); err != nil {
					return err
				}
			}
			_, err = dec.Token() // '}'
			return err
		case '[':
			for dec.More() {
				if err := walk(dec); err != nil {
					return err
				}
			}
			_, err = dec.Token() // ']'
			return err
		}
		return nil
	}
	return walk(json.NewDecoder(bytes.NewReader(data)))
}

// Encode 把帧编成一行（不含换行）。body 是任意可编成 JSON 对象的值。
func Encode(runID string, generation, seq int, typ string, body any) ([]byte, error) {
	if body == nil {
		body = struct{}{}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || raw[0] != '{' {
		return nil, protoErr("%s 帧的 body 不是对象", typ)
	}
	line, err := json.Marshal(envelope{V: Version, RunID: runID, Generation: generation, Seq: seq, Type: typ, Body: raw})
	if err != nil {
		return nil, err
	}
	if len(line) > MaxFrame {
		return nil, protoErrWrap(ErrFrameTooLong, "%s 帧 %d 字节，上限 %d", typ, len(line), MaxFrame)
	}
	return line, nil
}

// DecodeBody 把帧的 body 解到 v，同样拒绝未知字段与重复键。两端解各自认识的帧用。
func DecodeBody(f Frame, v any) error {
	if err := strictUnmarshal(f.Body, v); err != nil {
		return protoErr("%s 帧的 body 不合法：%v", f.Type, err)
	}
	return nil
}

// Tracker 核对一个方向上收到的帧的序号（契约第 2 节「封装与重放」、第 8.1 节）：
//
//   - 期望的下一序号：接受并前进。
//   - 更小的序号：与本端在该序号收到的原始字节相同 → 判为重复帧（dup=true，不产生副作用）；
//     不同 → 冲突，协议错误。
//   - 更大的序号：跳号（缺帧），协议错误。
//
// 保存全部已收帧的原始字节用于判重（一帧至多 1 MiB；一次运行几百帧，内存有界）。
type Tracker struct {
	next  int
	lines map[int][]byte
}

// NewTracker 返回从第 1 帧开始期待的追踪器。
func NewTracker() *Tracker { return &Tracker{next: 1, lines: map[int][]byte{}} }

// Accept 接受一帧的解码结果与它的原始行。返回 dup 为真表示这是已收过的帧（调用方丢弃，
// 不产生副作用）。raw 用于和已收的同一序号帧逐字节比较。
func (t *Tracker) Accept(f Frame, raw []byte) (dup bool, err error) {
	if f.Seq < t.next {
		prev, ok := t.lines[f.Seq]
		if !ok || !bytes.Equal(prev, raw) {
			return false, protoErr("第 %d 帧的序号与已收到的同序号帧内容不同（冲突）", f.Seq)
		}
		return true, nil
	}
	if f.Seq > t.next {
		return false, protoErr("帧序号 %d 与期望的 %d 不符（缺帧）", f.Seq, t.next)
	}
	cp := make([]byte, len(raw))
	copy(cp, raw)
	t.lines[f.Seq] = cp
	t.next++
	return false, nil
}

// Next 是期望的下一个序号。
func (t *Tracker) Next() int { return t.next }

// Through 是已收到的最大连续序号（即 next-1）。写进 ack.body.through。
func (t *Tracker) Through() int { return t.next - 1 }

// Sender 给一个方向上的发送编号并记下已发内容。seq 从 1 起。
type Sender struct {
	runID      string
	generation int
	seq        int
	last       []byte
}

// NewSender 返回一个新发送端。
func NewSender(runID string, generation int) *Sender {
	return &Sender{runID: runID, generation: generation}
}

// Next 编码下一帧并返回它（不含换行）与它的序号。
func (s *Sender) Next(typ string, body any) ([]byte, int, error) {
	line, err := Encode(s.runID, s.generation, s.seq+1, typ, body)
	if err != nil {
		return nil, 0, err
	}
	s.seq++
	s.last = line
	return line, s.seq, nil
}

// Sent 是已发出的最后一帧的序号。
func (s *Sender) Sent() int { return s.seq }

// SplitText 把一段长文本按完整 UTF-8 字符拆成若干段，每段编码后的字节数（含 JSON 引号与转义）
// 不超过 maxBytes。返回的段按序拼接即原文。text 为空时返回一个空段（让调用方仍然发一条 progress）。
//
// 拆的是「进度显示用的文本片段」；动作参数（interaction、tool.request 等）绝不拆——它们必须放进一帧，
// 超过 MaxFrame 由 Encode 拒绝（契约第 2 节首段）。
func SplitText(text string, maxBytes int) []string {
	if maxBytes < 16 {
		maxBytes = 16
	}
	if text == "" {
		return []string{""}
	}
	var out []string
	var cur []rune
	size := 2 // 两个引号
	for _, r := range text {
		n := encodedRuneLen(r)
		if len(cur) > 0 && size+n > maxBytes {
			out = append(out, string(cur))
			cur = cur[:0]
			size = 2
		}
		cur = append(cur, r)
		size += n
	}
	if len(cur) > 0 {
		out = append(out, string(cur))
	}
	return out
}

// encodedRuneLen 是 r 经 json.Marshal 成一个字符串元素后的字节数（不含引号）。
func encodedRuneLen(r rune) int {
	b, _ := json.Marshal(string(r))
	return len(b) - 2
}

// Clip 把字符串截到至多 maxBytes 字节（按完整字符），被截断时以「…」结尾。
// maxBytes 小于省略号本身时只返回省略号的前几个字节也不会是合法 UTF-8，所以下限取省略号的长度。
func Clip(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	const ellipsis = "…"
	limit := maxBytes - len(ellipsis)
	if limit < len(ellipsis) {
		limit = len(ellipsis)
	}
	cut := 0
	for i := range s {
		if i+len(string([]rune(s[i:])[0])) > limit {
			break
		}
		cut = i + len(string([]rune(s[i:])[0]))
	}
	if cut == 0 {
		return ellipsis
	}
	return s[:cut] + ellipsis
}
