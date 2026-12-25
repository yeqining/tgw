package workertools

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"
)

// 工具参数的解析与规范化（契约第 10.3 节）：封闭结构、越界检查、规范化 JSON 与摘要。

// 六个工具的模型侧别名与逻辑名（`check` 是 T506a 接通的调试检查，契约第 11.3 节）。
const (
	ToolList   = "project__list"
	ToolSearch = "project__search"
	ToolRead   = "project__read"
	ToolCreate = "project__create"
	ToolPatch  = "project__patch"
	ToolCheck  = "project__check"
)

// Aliases 是注册的全部别名（start.tools 的顺序）。
var Aliases = []string{ToolList, ToolSearch, ToolRead, ToolCreate, ToolPatch, ToolCheck}

// 结果码（plan 第 4 节）：成功是 ok，其余九个是声明的失败。
const (
	CodeOK          = "ok"
	CodeInvalid     = "invalid"
	CodeDenied      = "denied"
	CodeConflict    = "conflict"
	CodeMissing     = "missing"
	CodeUnsupported = "unsupported"
	CodeTooLarge    = "too_large"
	CodeIO          = "io"
	CodeInterrupted = "interrupted"
	CodeCheckFailed = "check_failed"
)

// 界限（契约 10.3、10.11）。
const (
	MaxArgsBytes    = 256 << 10
	MaxFileBytes    = 4 << 20
	MaxReadBytes    = 64 << 10
	MaxResultBytes  = 64 << 10
	MaxDepth        = 16
	MaxScanEntries  = 50000
	DefaultLimit    = 50
	MaxLimit        = 100
	MaxQueryBytes   = 256
	MaxPreviewBytes = 240
)

// Failure 是声明的工具失败：模型看到原因、本轮继续。
type Failure struct {
	Code    string
	Summary string
}

func (f *Failure) Error() string { return f.Code + "：" + f.Summary }

func fail(code, summary string) *Failure { return &Failure{Code: code, Summary: summary} }

// Call 是一次调用的规范化参数。
type Call struct {
	Kind         string // list / search / read / create / patch / check / context_attachment / context_search
	Target       string // 已校验的相对路径（`.` 是根）；check 是检查预设编号；附件是编号；检索是 knowledge
	Change       string // "" / create / modify
	AttachmentID int64  // context_attachment 的附件编号
	Offset       int
	Limit        int
	Length       int
	Query        string
	Version      string
	Content      string
	Base         string // patch：baseDigest
	Old          string
	New          string
	Canon        []byte // 规范化 JSON（键序固定、缺省已补齐）
	Digest       string // Canon 的 SHA-256（十六进制）
}

// changeOf 报告逻辑名对应的变更类型（读类为空串）。
func changeOf(kind string) string {
	switch kind {
	case "create":
		return "create"
	case "patch":
		return "modify"
	default:
		return ""
	}
}

type listArgs struct {
	Path   string `json:"path"`
	Offset *int   `json:"offset"`
	Limit  *int   `json:"limit"`
}

type searchArgs struct {
	Path   string `json:"path"`
	Query  string `json:"query"`
	Offset *int   `json:"offset"`
	Limit  *int   `json:"limit"`
}

type readArgs struct {
	Path    string `json:"path"`
	Offset  *int   `json:"offset"`
	Length  *int   `json:"length"`
	Version string `json:"version"`
}

type createArgs struct {
	Path    string  `json:"path"`
	Content *string `json:"content"`
}

type patchArgs struct {
	Path       string  `json:"path"`
	BaseDigest string  `json:"baseDigest"`
	OldText    string  `json:"oldText"`
	NewText    *string `json:"newText"`
}

type checkArgs struct {
	ID string `json:"id"`
}

// ParseArgs 按工具的封闭结构解析并校验参数（不碰文件系统）。失败时返回 *Failure。
func ParseArgs(alias string, raw []byte) (*Call, *Failure) {
	if len(raw) > MaxArgsBytes {
		return nil, fail(CodeTooLarge, "参数超过 256 KiB")
	}
	if !utf8.Valid(raw) {
		return nil, fail(CodeInvalid, "参数不是合法 UTF-8")
	}
	c := &Call{}
	if alias == ToolContextAttachment || alias == ToolContextSearch {
		if f := parseContextArgs(alias, raw, c); f != nil {
			return nil, f
		}
		c.Canon = c.canonical()
		sum := sha256.Sum256(c.Canon)
		c.Digest = hex.EncodeToString(sum[:])
		return c, nil
	}
	switch alias {
	case ToolList:
		var a listArgs
		if f := decodeStrict(raw, &a); f != nil {
			return nil, f
		}
		c.Kind, c.Target = "list", a.Path
		if f := c.setPage(a.Offset, a.Limit); f != nil {
			return nil, f
		}
	case ToolSearch:
		var a searchArgs
		if f := decodeStrict(raw, &a); f != nil {
			return nil, f
		}
		c.Kind, c.Target, c.Query = "search", a.Path, a.Query
		if a.Query == "" || len(a.Query) > MaxQueryBytes {
			return nil, fail(CodeInvalid, "query 不能为空，且不超过 256 字节")
		}
		if f := c.setPage(a.Offset, a.Limit); f != nil {
			return nil, f
		}
	case ToolRead:
		var a readArgs
		if f := decodeStrict(raw, &a); f != nil {
			return nil, f
		}
		c.Kind, c.Target, c.Version = "read", a.Path, a.Version
		c.Length = MaxReadBytes
		if a.Length != nil {
			if *a.Length < 1 || *a.Length > MaxReadBytes {
				return nil, fail(CodeInvalid, "length 必须在 1 到 65536 之间")
			}
			c.Length = *a.Length
		}
		if a.Offset != nil {
			if *a.Offset < 0 {
				return nil, fail(CodeInvalid, "offset 不能为负")
			}
			c.Offset = *a.Offset
		}
		if c.Offset > 0 {
			if a.Version == "" {
				return nil, fail(CodeInvalid, "从非 0 的位置续读必须带上上一段返回的 version")
			}
			if !isDigest(a.Version) {
				return nil, fail(CodeInvalid, "version 必须是 64 位小写十六进制的文件摘要")
			}
		} else if a.Version != "" && !isDigest(a.Version) {
			return nil, fail(CodeInvalid, "version 必须是 64 位小写十六进制的文件摘要")
		}
	case ToolCreate:
		var a createArgs
		if f := decodeStrict(raw, &a); f != nil {
			return nil, f
		}
		if a.Content == nil {
			return nil, fail(CodeInvalid, "缺少 content")
		}
		c.Kind, c.Target, c.Content = "create", a.Path, *a.Content
	case ToolPatch:
		var a patchArgs
		if f := decodeStrict(raw, &a); f != nil {
			return nil, f
		}
		if a.NewText == nil {
			return nil, fail(CodeInvalid, "缺少 newText")
		}
		if a.OldText == "" {
			return nil, fail(CodeInvalid, "oldText 不能为空")
		}
		if !isDigest(a.BaseDigest) {
			return nil, fail(CodeInvalid, "baseDigest 必须是 64 位小写十六进制的文件摘要")
		}
		c.Kind, c.Target, c.Base, c.Old, c.New = "patch", a.Path, a.BaseDigest, a.OldText, *a.NewText
	case ToolCheck:
		var a checkArgs
		if f := decodeStrict(raw, &a); f != nil {
			return nil, f
		}
		if a.ID == "" || len(a.ID) > 128 || strings.ContainsAny(a.ID, "\x00\r\n") {
			return nil, fail(CodeInvalid, "id 必须是 1 到 128 个字符的检查预设编号")
		}
		c.Kind, c.Target = "check", a.ID
	default:
		return nil, fail(CodeUnsupported, "没有注册这个工具："+alias)
	}
	// 检查预设编号不是路径，不做路径校验。
	if c.Kind != "check" {
		allowRoot := c.Kind == "list" || c.Kind == "search"
		target, reason := ValidateRelPath(c.Target, allowRoot)
		if reason != "" {
			return nil, fail(CodeInvalid, reason)
		}
		c.Target = target
	}
	c.Change = changeOf(c.Kind)
	if f := c.checkText(); f != nil {
		return nil, f
	}
	c.Canon = c.canonical()
	sum := sha256.Sum256(c.Canon)
	c.Digest = hex.EncodeToString(sum[:])
	return c, nil
}

// setPage 校验并补齐分页参数（offset 缺省 0；limit 缺省 50，取 1 到 100）。
func (c *Call) setPage(offset, limit *int) *Failure {
	if offset != nil {
		if *offset < 0 {
			return fail(CodeInvalid, "offset 不能为负")
		}
		c.Offset = *offset
	}
	c.Limit = DefaultLimit
	if limit != nil {
		if *limit < 1 || *limit > MaxLimit {
			return fail(CodeInvalid, "limit 必须在 1 到 100 之间")
		}
		c.Limit = *limit
	}
	return nil
}

// checkText 校验写入内容是普通文本（合法 UTF-8、不含 NUL、不超过单文件上限）。
func (c *Call) checkText() *Failure {
	for _, s := range []string{c.Content, c.Old, c.New} {
		if s == "" {
			continue
		}
		if len(s) > MaxFileBytes {
			return fail(CodeTooLarge, "单文件不超过 4 MiB")
		}
		if !utf8.ValidString(s) || strings.IndexByte(s, 0) >= 0 {
			return fail(CodeUnsupported, "只接受 UTF-8 文本，不含 NUL")
		}
	}
	return nil
}

// canonical 重新编码成键序固定、缺省已补齐的 JSON（同一组参数总是得到同一串字节）。
func (c *Call) canonical() []byte {
	var v any
	switch c.Kind {
	case "list":
		v = struct {
			Path   string `json:"path"`
			Offset int    `json:"offset"`
			Limit  int    `json:"limit"`
		}{c.Target, c.Offset, c.Limit}
	case "search":
		v = struct {
			Path   string `json:"path"`
			Query  string `json:"query"`
			Offset int    `json:"offset"`
			Limit  int    `json:"limit"`
		}{c.Target, c.Query, c.Offset, c.Limit}
	case "read":
		v = struct {
			Path    string `json:"path"`
			Offset  int    `json:"offset"`
			Length  int    `json:"length"`
			Version string `json:"version"`
		}{c.Target, c.Offset, c.Length, c.Version}
	case "create":
		v = struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		}{c.Target, c.Content}
	case "check":
		v = struct {
			ID string `json:"id"`
		}{c.Target}
	case "context_attachment":
		v = struct {
			ID     int64 `json:"id"`
			Offset int   `json:"offset"`
			Length int   `json:"length"`
		}{c.AttachmentID, c.Offset, c.Length}
	case "context_search":
		v = struct {
			Query string `json:"query"`
			Limit int    `json:"limit"`
		}{c.Query, c.Limit}
	default:
		v = struct {
			Path       string `json:"path"`
			BaseDigest string `json:"baseDigest"`
			OldText    string `json:"oldText"`
			NewText    string `json:"newText"`
		}{c.Target, c.Base, c.Old, c.New}
	}
	b, _ := json.Marshal(v)
	return b
}

// decodeStrict 严格解码：多余字段、类型不符、尾部多余内容都拒绝。
func decodeStrict(raw []byte, dst any) *Failure {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fail(CodeInvalid, "参数不符合工具的输入结构")
	}
	if _, err := dec.Token(); err != io.EOF {
		return fail(CodeInvalid, "参数后面还有多余的内容")
	}
	return nil
}

// isDigest 报告 s 是不是 64 位小写十六进制。
func isDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'f') {
			return false
		}
	}
	return true
}
