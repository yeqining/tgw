package acceptance

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"tgw/internal/model"
)

// 本文件是从已退役的 internal/workertools 迁出的资料附件核对与敏感内容检查（008 T739）。
// 只保留项目附件列表、检索与资料过滤仍需要的最小逻辑：结果码、禁止外发凭据判断与只读快照。

// 资料核对的结果码（与 006 契约一致）。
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

// MaxFileBytes 是资料附件与文本核对读取的字节上限（4 MiB）。
const MaxFileBytes = 4 << 20

var (
	// AWS Access Key ID：AKIA + 16 位大写字母或数字。
	reAWSKey = regexp.MustCompile(`AKIA[0-9A-Z]{16}`)
	// GitHub / Slack 一类的固定前缀令牌。
	reGitHubToken = regexp.MustCompile(`(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}`)
	reSlackToken  = regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{10,}`)
)

// ContainsForbiddenExfil 报告一段文本是否含禁止外发的凭据类内容。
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

func isText(data []byte) bool {
	return !strings.ContainsRune(string(data), 0) && utf8.Valid(data)
}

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

type attachmentFailure struct {
	code    string
	summary string
}

func attachFail(code, summary string) *attachmentFailure {
	return &attachmentFailure{code: code, summary: summary}
}

// loadAttachment 经冻结的缓存根安全读出一个附件文件的全部字节，返回内容和文件身份。
// 只有普通文件、非链接/重解析点、没有额外硬链接、不超过 4 MiB 时才成功。
func loadAttachment(cacheRoot, relPath string) (data []byte, identity string, f *attachmentFailure) {
	rootPath := strings.TrimSpace(cacheRoot)
	if rootPath == "" || !filepath.IsAbs(rootPath) {
		return nil, "", attachFail(CodeDenied, "附件的缓存根不可用")
	}
	if _, _, reparse, err := statIdentity(rootPath); err != nil {
		return nil, "", attachFail(CodeMissing, "附件缓存目录不存在")
	} else if reparse {
		return nil, "", attachFail(CodeDenied, "附件缓存目录是链接或重解析点")
	}
	if reason := safeAttachmentRelPath(relPath); reason != "" {
		return nil, "", attachFail(CodeDenied, reason)
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", attachFail(CodeMissing, "附件缓存目录不存在")
		}
		return nil, "", attachFail(CodeIO, "无法打开附件缓存目录")
	}
	defer root.Close()
	segs := strings.Split(relPath, "/")
	for i := range segs {
		part := strings.Join(segs[:i+1], "/")
		info, err := root.Lstat(part)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", attachFail(CodeMissing, "附件文件不存在")
		}
		if err != nil {
			return nil, "", attachFail(CodeIO, "无法检查附件路径")
		}
		mode := info.Mode()
		if mode&os.ModeSymlink != 0 || mode&os.ModeIrregular != 0 {
			return nil, "", attachFail(CodeDenied, "附件路径是链接或重解析点")
		}
		if i < len(segs)-1 && !info.IsDir() {
			return nil, "", attachFail(CodeDenied, "附件路径的上级不是目录")
		}
		if i == len(segs)-1 && !mode.IsRegular() {
			return nil, "", attachFail(CodeDenied, "附件不是普通文件")
		}
	}
	info, err := root.Lstat(relPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", attachFail(CodeMissing, "附件文件不存在")
		}
		return nil, "", attachFail(CodeIO, "无法检查附件文件")
	}
	if info.Size() > MaxFileBytes {
		return nil, "", attachFail(CodeTooLarge, "附件超过 4 MiB")
	}
	abs := filepath.Join(rootPath, filepath.FromSlash(relPath))
	id, links, reparse, err := statIdentity(abs)
	if err != nil {
		return nil, "", attachFail(CodeIO, "无法读取附件身份")
	}
	if reparse {
		return nil, "", attachFail(CodeDenied, "附件路径是链接或重解析点")
	}
	if links > 1 {
		return nil, "", attachFail(CodeDenied, "附件有多个硬链接，拒绝读取")
	}
	data, err = root.ReadFile(relPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", attachFail(CodeMissing, "附件文件不存在")
		}
		return nil, "", attachFail(CodeIO, "读取附件失败")
	}
	if len(data) > MaxFileBytes {
		return nil, "", attachFail(CodeTooLarge, "附件超过 4 MiB")
	}
	return data, id, nil
}

// SnapshotAttachment 在提交预览或冻结时核对一项附件：文件存在、是普通文本、不含禁止外发内容，
// 返回完整原始字节的 SHA-256 小写十六进制、实际字节数与文件身份。失败时返回结果码与可修正的原因。
func SnapshotAttachment(cacheRoot, relPath string) (version string, size int64, identity, code, reason string) {
	data, id, f := loadAttachment(cacheRoot, relPath)
	if f != nil {
		return "", 0, "", f.code, f.summary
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

// ResolvePlan 校验验收方案并解析它引用的检查预设（从已退役的 scheduler 迁出，供项目默认方案核对）。
func ResolvePlan(p *model.AcceptancePlan, c model.AcceptanceConfig) ([]model.CheckPreset, error) {
	if p == nil {
		return nil, model.Invalid("请选择验收方式，或在项目设置中配置默认方案")
	}
	if p.Mode != "auto" && p.Mode != "manual" && p.Mode != "both" {
		return nil, model.Invalid("验收方式无效")
	}
	if len(p.Criteria) > 50 || len(p.CheckIDs) > 20 {
		return nil, model.Invalid("每项任务最多 50 条人工标准和 20 项检查")
	}
	if p.Mode != "auto" && len(p.Criteria) == 0 {
		return nil, model.Invalid("请填写人工验收标准")
	}
	if p.Mode != "manual" && len(p.CheckIDs) == 0 {
		return nil, model.Invalid("请选择自动检查预设")
	}
	if p.Mode == "manual" && len(p.CheckIDs) > 0 || p.Mode == "auto" && len(p.Criteria) > 0 {
		return nil, model.Invalid("所选条件与验收方式不一致")
	}
	for i, s := range p.Criteria {
		s = strings.TrimSpace(s)
		if len(s) == 0 || len(s) > 4096 {
			return nil, model.Invalid("人工标准不能为空或过长")
		}
		p.Criteria[i] = model.MaskKeyInText(s)
	}
	byID := map[string]model.CheckPreset{}
	for _, v := range c.Presets {
		if !v.Disabled {
			byID[v.ID] = v
		}
	}
	checks := []model.CheckPreset{}
	for _, id := range p.CheckIDs {
		check, ok := byID[id]
		if !ok {
			return nil, model.Invalid("所选预设不存在、已停用或重复，请重新选择")
		}
		delete(byID, id)
		checks = append(checks, check)
	}
	return checks, nil
}
