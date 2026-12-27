package workertools

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"tgw/internal/model"
)

// T511 资料工具（contexts/t511.md 第 3 节）：参数校验、附件安全读取与结果打包。
// 只做纯读取，不写任务状态，也不持有数据库事务。

// 资料工具的模型侧别名与参数界限（t511 第 3 节）。
const (
	ToolContextAttachment = model.ToolContextAttachment
	ToolContextSearch     = model.ToolContextSearch

	MaxContextQueryBytes = 256
	DefaultSearchLimit   = 5
	MaxSearchLimit       = 10
	DefaultContextLength = 65536
	MaxContextLength     = 65536
)

// ContextAliases 是资料工具的别名（start.tools 追加顺序：先附件、后检索）。
var ContextAliases = []string{ToolContextAttachment, ToolContextSearch}

// IsContextTool 报告别名是不是资料工具。
func IsContextTool(alias string) bool {
	return alias == ToolContextAttachment || alias == ToolContextSearch
}

// contextAttachmentArgs 是 context.attachment 的封闭参数结构。
type contextAttachmentArgs struct {
	ID     *int64 `json:"id"`
	Offset *int64 `json:"offset"`
	Length *int64 `json:"length"`
}

// contextSearchArgs 是 context.search 的封闭参数结构。
type contextSearchArgs struct {
	Query string `json:"query"`
	Limit *int64 `json:"limit"`
}

// parseContextArgs 解析两项资料工具的参数（封闭对象、拒绝重复键、额外字段与非法编码）。
func parseContextArgs(alias string, raw []byte, c *Call) *Failure {
	if hasDuplicateJSONKeys(raw) {
		return fail(CodeInvalid, "参数里有重复的键")
	}
	switch alias {
	case ToolContextAttachment:
		var a contextAttachmentArgs
		if f := decodeStrict(raw, &a); f != nil {
			return f
		}
		if a.ID == nil || *a.ID <= 0 {
			return fail(CodeInvalid, "id 必须是正整数")
		}
		c.Kind, c.Target = "context_attachment", strconv.FormatInt(*a.ID, 10)
		c.AttachmentID = *a.ID
		c.Offset = 0
		c.Length = DefaultContextLength
		if a.Offset != nil {
			if *a.Offset < 0 {
				return fail(CodeInvalid, "offset 不能为负")
			}
			c.Offset = int(*a.Offset)
		}
		if a.Length != nil {
			if *a.Length < 1 || *a.Length > MaxContextLength {
				return fail(CodeInvalid, "length 必须在 1 到 65536 之间")
			}
			c.Length = int(*a.Length)
		}
	case ToolContextSearch:
		var a contextSearchArgs
		if f := decodeStrict(raw, &a); f != nil {
			return f
		}
		q := strings.TrimSpace(a.Query)
		if q == "" || len(q) > MaxContextQueryBytes || !utf8.ValidString(q) {
			return fail(CodeInvalid, "query 去首尾空白后不能为空，且不超过 256 字节")
		}
		c.Kind, c.Query = "context_search", q
		c.Target = "knowledge"
		c.Limit = DefaultSearchLimit
		if a.Limit != nil {
			if *a.Limit < 1 || *a.Limit > MaxSearchLimit {
				return fail(CodeInvalid, "limit 必须在 1 到 10 之间")
			}
			c.Limit = int(*a.Limit)
		}
	default:
		return fail(CodeUnsupported, "没有注册这个工具："+alias)
	}
	return nil
}

// hasDuplicateJSONKeys 报告一个 JSON 文本里是否在同一个对象里出现了重复的键。
func hasDuplicateJSONKeys(raw []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var walk func() bool
	walk = func() bool {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{':
				seen := map[string]bool{}
				for dec.More() {
					kt, err := dec.Token()
					if err != nil {
						return false
					}
					key, ok := kt.(string)
					if !ok {
						return false
					}
					if seen[key] {
						return true
					}
					seen[key] = true
					if walk() {
						return true
					}
				}
				_, err = dec.Token()
				return err != nil
			case '[':
				for dec.More() {
					if walk() {
						return true
					}
				}
				_, err = dec.Token()
				return err != nil
			}
		}
		return false
	}
	return walk()
}

// ---- 敏感内容（禁止外发） ----

var (
	// AWS Access Key ID：AKIA + 16 位大写字母或数字。
	reAWSKey = regexp.MustCompile(`AKIA[0-9A-Z]{16}`)
	// GitHub / Slack 一类的固定前缀令牌。
	reGitHubToken = regexp.MustCompile(`(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}`)
	reSlackToken  = regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{10,}`)
)

// ContainsForbiddenExfil 报告一段文本是否含禁止外发的凭据类内容（T511「含禁止外发内容回 denied」）。
// 检查在整份内容上做，切片之前就判定，避免敏感标记跨段泄露。
func ContainsForbiddenExfil(text string) bool {
	if text == "" {
		return false
	}
	if model.MaskKeyInText(text) != text {
		return true
	}
	if strings.Contains(text, "-----BEGIN ") && strings.Contains(text, "PRIVATE KEY-----") {
		return true
	}
	if reAWSKey.MatchString(text) || reGitHubToken.MatchString(text) || reSlackToken.MatchString(text) {
		return true
	}
	return false
}

// ---- 附件读取 ----

// AttachmentSource 是冻结的一项附件授权与文件定位。
type AttachmentSource struct {
	ID           int64
	Name         string
	Size         int64
	Version      string
	CacheRoot    string
	RelPath      string
	FileIdentity string
}

// ContextSlice 是一次附件读取的结果与回执来源。
type ContextSlice struct {
	Result Result
	Source model.ContextSource
	// Failure 非 nil 时是声明的失败（Result 已经填好）。
	Failure *Failure
}

func contextFail(code, summary string) ContextSlice {
	return ContextSlice{Result: Result{OK: false, Code: code, Summary: summary}, Failure: fail(code, summary)}
}

// loadAttachment 经冻结的缓存根安全读出一个附件文件的全部字节，返回内容和文件身份。
// 只有普通文件、非链接/重解析点、没有额外硬链接、不超过 4 MiB 时才成功。
func loadAttachment(cacheRoot, relPath string) (data []byte, identity string, f *Failure) {
	rootPath := strings.TrimSpace(cacheRoot)
	if rootPath == "" || !filepath.IsAbs(rootPath) {
		return nil, "", fail(CodeDenied, "附件的缓存根不可用")
	}
	if _, _, reparse, err := statIdentity(rootPath); err != nil {
		return nil, "", fail(CodeMissing, "附件缓存目录不存在")
	} else if reparse {
		return nil, "", fail(CodeDenied, "附件缓存目录是链接或重解析点")
	}
	if reason := safeAttachmentRelPath(relPath); reason != "" {
		return nil, "", fail(CodeDenied, reason)
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", fail(CodeMissing, "附件缓存目录不存在")
		}
		return nil, "", fail(CodeIO, "无法打开附件缓存目录")
	}
	defer root.Close()
	segs := strings.Split(relPath, "/")
	for i := range segs {
		part := strings.Join(segs[:i+1], "/")
		info, err := root.Lstat(part)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", fail(CodeMissing, "附件文件不存在")
		}
		if err != nil {
			return nil, "", fail(CodeIO, "无法检查附件路径")
		}
		mode := info.Mode()
		if mode&os.ModeSymlink != 0 || mode&os.ModeIrregular != 0 {
			return nil, "", fail(CodeDenied, "附件路径是链接或重解析点")
		}
		if i < len(segs)-1 && !info.IsDir() {
			return nil, "", fail(CodeDenied, "附件路径的上级不是目录")
		}
		if i == len(segs)-1 && !mode.IsRegular() {
			return nil, "", fail(CodeDenied, "附件不是普通文件")
		}
	}
	info, err := root.Lstat(relPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", fail(CodeMissing, "附件文件不存在")
		}
		return nil, "", fail(CodeIO, "无法检查附件文件")
	}
	if info.Size() > MaxFileBytes {
		return nil, "", fail(CodeTooLarge, "附件超过 4 MiB")
	}
	abs := filepath.Join(rootPath, filepath.FromSlash(relPath))
	id, links, reparse, err := statIdentity(abs)
	if err != nil {
		return nil, "", fail(CodeIO, "无法读取附件身份")
	}
	if reparse {
		return nil, "", fail(CodeDenied, "附件路径是链接或重解析点")
	}
	if links > 1 {
		return nil, "", fail(CodeDenied, "附件有多个硬链接，拒绝读取")
	}
	data, err = root.ReadFile(relPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", fail(CodeMissing, "附件文件不存在")
		}
		return nil, "", fail(CodeIO, "读取附件失败")
	}
	if len(data) > MaxFileBytes {
		return nil, "", fail(CodeTooLarge, "附件超过 4 MiB")
	}
	return data, id, nil
}

// SnapshotAttachment 在提交预览或冻结时核对一项附件：文件存在、是普通文本、不含禁止外发内容，
// 返回完整原始字节的 SHA-256 小写十六进制、实际字节数与文件身份。失败时返回结果码与可修正的原因。
func SnapshotAttachment(cacheRoot, relPath string) (version string, size int64, identity, code, reason string) {
	data, id, f := loadAttachment(cacheRoot, relPath)
	if f != nil {
		return "", 0, "", f.Code, f.Summary
	}
	if !isText(data) {
		return "", 0, "", CodeUnsupported, "不是 UTF-8 文本文件"
	}
	if ContainsForbiddenExfil(string(data)) {
		return "", 0, "", CodeDenied, "含禁止外发的敏感内容"
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), int64(len(data)), id, "", ""
}

// ReadContextAttachment 按冻结版本安全读取一项附件的字节片段（t511 第 3.1 节）：
// 经冻结的缓存根打开、逐段核对链接与身份、一次性读完整个文件再核对版本、敏感内容与切片。
func ReadContextAttachment(src AttachmentSource, offset, length int) ContextSlice {
	if length < 1 || length > MaxContextLength || offset < 0 {
		return contextFail(CodeInvalid, "offset 或 length 不合法")
	}
	data, identity, f := loadAttachment(src.CacheRoot, src.RelPath)
	if f != nil {
		return ContextSlice{Result: Result{OK: false, Code: f.Code, Summary: f.Summary}, Failure: f}
	}
	sum := sha256.Sum256(data)
	version := hex.EncodeToString(sum[:])
	if src.Version != "" && version != src.Version {
		return contextFail(CodeConflict, "附件内容已变化，与冻结的版本不一致")
	}
	if src.FileIdentity != "" && src.FileIdentity != identity {
		return contextFail(CodeConflict, "附件文件已被替换，与冻结时的身份不一致")
	}
	if !isText(data) {
		return contextFail(CodeUnsupported, "附件不是 UTF-8 文本")
	}
	if ContainsForbiddenExfil(string(data)) {
		return contextFail(CodeDenied, "附件含禁止外发的敏感内容")
	}
	if offset > len(data) {
		return contextFail(CodeInvalid, "offset 超出附件长度")
	}
	if offset < len(data) && !utf8.RuneStart(data[offset]) {
		return contextFail(CodeInvalid, "offset 落在 UTF-8 字符中间")
	}
	if offset == len(data) {
		// 恰在末尾：返回空串，不带续读点。
		return buildAttachmentSlice(src, offset, nil, version, len(data))
	}
	end := offset + length
	if end > len(data) {
		end = len(data)
	}
	for end < len(data) && end > offset && !utf8.RuneStart(data[end]) {
		end--
	}
	if end == offset {
		return contextFail(CodeInvalid, "length 不足以返回下一个字符")
	}
	return buildAttachmentSlice(src, offset, data[offset:end], version, len(data))
}

// buildAttachmentSlice 装出附件读取的成功结果；按 UTF-8 完整字符收短到 data 编码后不超过 64 KiB。
func buildAttachmentSlice(src AttachmentSource, offset int, chunk []byte, version string, totalLen int) ContextSlice {
	makeData := func(content string, nextOffset int) map[string]any {
		d := map[string]any{
			"id": src.ID, "name": src.Name, "size": totalLen, "version": version,
			"offset": offset, "content": content,
		}
		if nextOffset >= 0 {
			d["nextOffset"] = nextOffset
		}
		return d
	}
	nextOf := func(n int) int {
		if offset+n < totalLen {
			return offset + n
		}
		return -1
	}
	succeed := func(content string) ContextSlice {
		n := nextOf(len(content))
		r := Result{OK: true, Code: CodeOK, Summary: "读取附件片段", Version: version, Data: makeData(content, n)}
		if n >= 0 {
			v := n
			r.NextOffset = &v
		}
		return ContextSlice{Result: r, Source: model.ContextSource{
			ID: src.ID, Name: src.Name, Version: version, Offset: offset, Bytes: len(content),
		}}
	}
	trimmed := string(chunk)
	if b, err := json.Marshal(makeData(trimmed, nextOf(len(trimmed)))); err == nil && len(b) <= MaxResultBytes {
		return succeed(trimmed)
	}
	// 放不下：按完整字符二分找出能放下的最长前缀。
	runes := []rune(trimmed)
	fits := func(n int) bool {
		cand := string(runes[:n])
		b, err := json.Marshal(makeData(cand, nextOf(len(cand))))
		return err == nil && len(b) <= MaxResultBytes
	}
	if !fits(0) {
		return contextFail(CodeTooLarge, "附件结果超过 64 KiB")
	}
	lo, hi := 0, len(runes)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if fits(mid) {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return succeed(string(runes[:lo]))
}

// safeAttachmentRelPath 校验冻结的相对路径：非空、以 / 分段、无空段、无 . 或 ..、不是绝对路径。
func safeAttachmentRelPath(rel string) string {
	if rel == "" {
		return "附件路径为空"
	}
	if strings.ContainsAny(rel, "\\\x00") || strings.HasPrefix(rel, "/") || filepath.IsAbs(rel) {
		return "附件路径不合法"
	}
	if strings.Contains(rel, ":") {
		return "附件路径不合法"
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "附件路径不合法"
		}
	}
	return ""
}

// fileIdentityOf 读一个文件的身份（失败返回空串）。
func fileIdentityOf(abs string) string {
	id, _, _, err := statIdentity(abs)
	if err != nil {
		return ""
	}
	return id
}

// FileIdentity 读一个文件的文件系统身份（卷序列号:文件索引）；不是普通文件或是链接时返回空串。
// 提交预览时冻结到 worker_context_attachments，读取时复核。
func FileIdentity(abs string) string {
	id, links, reparse, err := statIdentity(abs)
	if err != nil || reparse || links != 1 {
		return ""
	}
	return id
}

// AttachmentVersion 读出附件文件此刻的完整字节摘要（用于回执来源的当前可用性核对）；
// 文件缺失、不是普通文件或读不了时返回结果码。不做文本与敏感检查，只比较版本。
func AttachmentVersion(cacheRoot, relPath string) (version string, code string) {
	data, _, f := loadAttachment(cacheRoot, relPath)
	if f != nil {
		return "", f.Code
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), ""
}

// ---- 检索结果打包 ----

// 检索接口的命中与结果用 model 里的中立类型（调度器与检索实现都只依赖 model）。
type (
	ContextSearchHit    = model.ContextSearchHit
	ContextSearchOutput = model.ContextSearchResult
)

// PackContextSearch 把检索结果装成工具结果（data ≤ 64 KiB，超了丢尾部并置 truncated）。
// 返回的 sources 是回执里的来源（不含片段）；在返回前再挡一次敏感内容。
func PackContextSearch(out ContextSearchOutput) (Result, []model.ContextSource) {
	var kept []ContextSearchHit
	var sources []model.ContextSource
	truncated := out.Truncated
	for _, h := range out.Results {
		if h.Scope != "project" && h.Scope != "global" {
			continue
		}
		if ContainsForbiddenExfil(h.Title) || ContainsForbiddenExfil(h.Snippet) {
			continue
		}
		kept = append(kept, h)
	}
	build := func(items []ContextSearchHit, truncate bool) (map[string]any, bool) {
		results := make([]map[string]any, 0, len(items))
		for _, h := range items {
			m := map[string]any{
				"scope": h.Scope, "docId": h.DocID, "title": h.Title, "version": h.Version,
				"snippet": h.Snippet, "sources": nonNilStrings(h.Sources),
			}
			if h.ParentID != 0 {
				m["parentId"] = h.ParentID
			}
			if h.ChunkID != 0 {
				m["chunkId"] = h.ChunkID
			}
			results = append(results, m)
		}
		data := map[string]any{
			"mode": out.Mode, "reranked": out.Reranked, "degraded": out.Degraded,
			"reason": out.Reason, "results": results, "truncated": truncate,
		}
		b, _ := json.Marshal(data)
		return data, len(b) <= MaxResultBytes
	}
	origN := len(kept)
	for {
		truncate := truncated || len(kept) < origN
		data, ok := build(kept, truncate)
		if ok {
			for _, h := range kept {
				sources = append(sources, model.ContextSource{
					Scope: h.Scope, DocID: h.DocID, Title: h.Title, Version: h.Version,
					Sources: append([]string(nil), h.Sources...), ParentID: h.ParentID, ChunkID: h.ChunkID,
				})
			}
			return Result{OK: true, Code: CodeOK, Summary: resultSummarySearch(out, len(kept), truncate), Data: data}, sources
		}
		if len(kept) == 0 {
			return Result{OK: false, Code: CodeTooLarge, Summary: "检索结果超过 64 KiB"}, nil
		}
		// 单条结果仍超出：把最后一条的片段按完整字符二分收短；空片段仍放不下就丢掉最后一条。
		last := kept[len(kept)-1]
		runes := []rune(last.Snippet)
		if len(runes) > 0 {
			fits := func(n int) bool {
				cand := last
				cand.Snippet = string(runes[:n])
				trial := append(append([]ContextSearchHit(nil), kept[:len(kept)-1]...), cand)
				_, ok := build(trial, true)
				return ok
			}
			if fits(0) {
				lo, hi := 0, len(runes)
				for lo < hi {
					mid := (lo + hi + 1) / 2
					if fits(mid) {
						lo = mid
					} else {
						hi = mid - 1
					}
				}
				last.Snippet = string(runes[:lo])
				kept[len(kept)-1] = last
				truncated = true
				continue
			}
		}
		kept = kept[:len(kept)-1]
		truncated = true
	}
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func resultSummarySearch(out ContextSearchOutput, n int, truncated bool) string {
	mode := out.Mode
	if mode == "" {
		mode = "keyword"
	}
	s := "检索完成（" + mode + "，" + strconv.Itoa(n) + " 条"
	if out.Degraded {
		s += "，已降级：" + out.Reason
	}
	if truncated {
		s += "，结果已截断"
	}
	return s + "）"
}

// contextFailureFromOutput 把检索输出里的失败转成声明的失败。
func contextFailureFromOutput(out ContextSearchOutput) *Failure {
	if out.Failure == "" {
		return nil
	}
	switch out.Failure {
	case CodeDenied:
		return fail(CodeDenied, "检索未授权或被拒绝")
	case CodeInterrupted:
		return fail(CodeInterrupted, "执行已中止")
	default:
		return fail(CodeIO, "检索服务不可用")
	}
}

// ContextSearchFailure 由检索执行方使用：把中立输出里的失败转成声明的失败。
func ContextSearchFailure(out ContextSearchOutput) *Failure { return contextFailureFromOutput(out) }

// contextFailureResult 把失败装成工具结果。
func contextFailureResult(f *Failure) Result {
	return Result{OK: false, Code: f.Code, Summary: f.Summary}
}

// ContextFailureResult 把声明的失败装成工具结果（供调度器使用）。
func ContextFailureResult(f *Failure) Result { return contextFailureResult(f) }
