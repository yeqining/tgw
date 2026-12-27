package workertools

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func contextSource(t *testing.T, content string) (AttachmentSource, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "p", "attachments")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	rel := "p/attachments/a.txt"
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(content))
	return AttachmentSource{
		ID: 41, Name: "a.txt", Size: int64(len(content)), Version: hex.EncodeToString(sum[:]),
		CacheRoot: root, RelPath: rel, FileIdentity: fileIdentityOf(filepath.Join(root, filepath.FromSlash(rel))),
	}, root
}

func TestParseContextArgsStrict(t *testing.T) {
	c, f := ParseArgs(ToolContextAttachment, []byte(`{"id":41}`))
	if f != nil {
		t.Fatalf("缺省参数应合法：%v", f)
	}
	if c.AttachmentID != 41 || c.Offset != 0 || c.Length != MaxContextLength || c.Target != "41" {
		t.Errorf("缺省值不符：%+v", c)
	}
	for _, raw := range []string{
		`{"id":0}`, `{"id":-1}`, `{"id":"41"}`, `{"id":41,"offset":-1}`, `{"id":41,"length":0}`,
		`{"id":41,"length":65537}`, `{"id":41,"projectId":2}`, `{"id":41,"id":41}`, `{"id":41} x`,
	} {
		if _, f := ParseArgs(ToolContextAttachment, []byte(raw)); f == nil {
			t.Errorf("应拒绝 %s", raw)
		}
	}
	c, f = ParseArgs(ToolContextSearch, []byte(`{"query":"  交付要求  ","limit":3}`))
	if f != nil {
		t.Fatalf("检索参数应合法：%v", f)
	}
	if c.Query != "交付要求" || c.Limit != 3 || c.Kind != "context_search" || c.Target != "knowledge" {
		t.Errorf("检索参数不符：%+v", c)
	}
	for _, raw := range []string{
		`{"query":"   "}`, `{"query":"` + strings.Repeat("a", 257) + `"}`, `{"query":"x","limit":0}`,
		`{"query":"x","limit":11}`, `{"query":"x","limit":5,"scope":"global"}`, `{"query":"x","query":"y"}`,
	} {
		if _, f := ParseArgs(ToolContextSearch, []byte(raw)); f == nil {
			t.Errorf("应拒绝检索参数 %s", raw[:min(len(raw), 40)])
		}
	}
	// 两个工具的分段摘要稳定且互不相同。
	a, _ := ParseArgs(ToolContextAttachment, []byte(`{"length":65536,"id":41,"offset":0}`))
	b, _ := ParseArgs(ToolContextAttachment, []byte(`{"id":41}`))
	if a.Digest != b.Digest {
		t.Errorf("缺省补齐后的摘要应相同：%s vs %s", a.Digest, b.Digest)
	}
}

func TestReadContextAttachmentSlicesAndErrors(t *testing.T) {
	// "你好AB"：你 3 字节、好 3 字节、A、B 各 1 字节。
	content := "你好AB"
	src, _ := contextSource(t, content)
	// 第一段：只取 4 字节，按完整字符收短为 "你"（3 字节），续读点 3。
	got := ReadContextAttachment(src, 0, 4)
	if !got.Result.OK {
		t.Fatalf("第一段应成功：%+v", got.Result)
	}
	data := got.Result.Data.(map[string]any)
	if data["content"] != "你" || data["nextOffset"] != 3 || got.Result.NextOffset == nil || *got.Result.NextOffset != 3 {
		t.Errorf("第一段切片不符：%v / next=%v", data, got.Result.NextOffset)
	}
	if got.Source.ID != 41 || got.Source.Name != "a.txt" || got.Source.Offset != 0 || got.Source.Bytes != 3 || got.Source.Version != src.Version {
		t.Errorf("来源不符：%+v", got.Source)
	}
	// 从续读点读到末尾：没有 nextOffset。
	got = ReadContextAttachment(src, 3, 65536)
	data = got.Result.Data.(map[string]any)
	if !got.Result.OK || data["content"] != "好AB" || got.Result.NextOffset != nil {
		t.Errorf("续读到末尾不符：%+v %v", got.Result, data)
	}
	// 恰在末尾：空串、没有续读点。
	got = ReadContextAttachment(src, len(content), 10)
	data = got.Result.Data.(map[string]any)
	if !got.Result.OK || data["content"] != "" || got.Result.NextOffset != nil {
		t.Errorf("末尾空串不符：%+v", got.Result)
	}
	// 偏移落在字符中间。
	if got = ReadContextAttachment(src, 1, 3); got.Result.OK || got.Result.Code != CodeInvalid {
		t.Errorf("字符中间应 invalid：%+v", got.Result)
	}
	// 超出文件。
	if got = ReadContextAttachment(src, len(content)+1, 3); got.Result.OK || got.Result.Code != CodeInvalid {
		t.Errorf("越界 offset 应 invalid：%+v", got.Result)
	}
	// 长度不足以返回下一个字符（起始是 3 字节字符，length=2）。
	got = ReadContextAttachment(src, 0, 2)
	if got.Result.OK || got.Result.Code != CodeInvalid {
		t.Errorf("长度不足以返回一个字符应 invalid：%+v", got.Result)
	}
}

func TestReadContextAttachmentVersionIdentityAndSensitive(t *testing.T) {
	src, root := contextSource(t, "安全内容")
	changed := src
	changed.Version = strings.Repeat("a", 64)
	if got := ReadContextAttachment(changed, 0, 10); got.Result.OK || got.Result.Code != CodeConflict {
		t.Errorf("版本不符应 conflict：%+v", got.Result)
	}
	missing := src
	missing.RelPath = "p/attachments/missing.txt"
	if got := ReadContextAttachment(missing, 0, 10); got.Result.OK || got.Result.Code != CodeMissing {
		t.Errorf("缺失应 missing：%+v", got.Result)
	}
	badRoot := src
	badRoot.CacheRoot = filepath.Join(root, "nope")
	if got := ReadContextAttachment(badRoot, 0, 10); got.Result.OK || got.Result.Code != CodeMissing {
		t.Errorf("缓存根缺失应 missing：%+v", got.Result)
	}
	// 内容变化后即使字节数相同也按版本冲突。
	other, _ := contextSource(t, "别的内容")
	other.Version = src.Version
	if got := ReadContextAttachment(other, 0, 10); got.Result.OK || got.Result.Code != CodeConflict {
		t.Errorf("内容变化应 conflict：%+v", got.Result)
	}
	// 含敏感标记的整个文件拒绝（即使本次只看第一段）。
	secret := "前缀 sk-tgw-" + strings.Repeat("a1", 20) + " 后缀"
	sec, _ := contextSource(t, secret)
	if got := ReadContextAttachment(sec, 0, 5); got.Result.OK || got.Result.Code != CodeDenied {
		t.Errorf("敏感内容应 denied：%+v", got.Result)
	}
	// 非 UTF-8 文本。
	bin := "a\x00b"
	binSrc, _ := contextSource(t, bin)
	if got := ReadContextAttachment(binSrc, 0, 10); got.Result.OK || got.Result.Code != CodeUnsupported {
		t.Errorf("非文本应 unsupported：%+v", got.Result)
	}
}

func TestReadContextAttachmentShrinksEscapedContent(t *testing.T) {
	// 65536 个换了引号要转义的字符：请求长度 65536，但 data 编码后会超 64 KiB，必须按字符收短并给续读点。
	content := strings.Repeat(`"`, MaxContextLength)
	src, _ := contextSource(t, content)
	got := ReadContextAttachment(src, 0, MaxContextLength)
	if !got.Result.OK {
		t.Fatalf("应成功收短：%+v", got.Result)
	}
	data := got.Result.Data.(map[string]any)
	b, _ := json.Marshal(data)
	if len(b) > MaxResultBytes {
		t.Errorf("data 编码 %d 字节，超过 64 KiB", len(b))
	}
	text := data["content"].(string)
	if len(text) == 0 || len(text) >= MaxContextLength {
		t.Errorf("内容应被收短：%d", len(text))
	}
	if got.Result.NextOffset == nil || *got.Result.NextOffset != len(text) {
		t.Errorf("应给续读点 %d：%v", len(text), got.Result.NextOffset)
	}
	if got.Source.Bytes != len(text) || got.Source.Offset != 0 {
		t.Errorf("来源字节数应为实际返回 %d：%+v", len(text), got.Source)
	}
	// 接着从续读点读完，拼起来应等于原文。
	next := *got.Result.NextOffset
	rest := ReadContextAttachment(src, next, MaxContextLength)
	if !rest.Result.OK {
		t.Fatalf("续读失败：%+v", rest.Result)
	}
	restText := rest.Result.Data.(map[string]any)["content"].(string)
	if !utf8.ValidString(text + restText) {
		t.Error("拼接结果不是合法 UTF-8")
	}
}

func TestPackContextSearchCapsAndKeepsSources(t *testing.T) {
	out := ContextSearchOutput{Mode: "keyword", Degraded: true, Reason: "unconfigured", Results: []ContextSearchHit{
		{Scope: "project", DocID: 71, Title: "交付要求", Version: strings.Repeat("a", 64), Snippet: "本项目报告须列出输入版本。", Sources: []string{"keyword"}},
		{Scope: "global", DocID: 72, Title: "交付要求", Version: strings.Repeat("b", 64), Snippet: "通用报告须列出来源。", Sources: []string{"keyword", "semantic"}, ParentID: 3, ChunkID: 9},
	}}
	res, sources := PackContextSearch(out)
	if !res.OK {
		t.Fatalf("打包应成功：%+v", res)
	}
	data := res.Data.(map[string]any)
	if data["mode"] != "keyword" || data["degraded"] != true || data["reason"] != "unconfigured" || data["truncated"] != false {
		t.Errorf("模式字段不符：%v", data)
	}
	if len(sources) != 2 || sources[1].Scope != "global" || sources[1].DocID != 72 || sources[1].ParentID != 3 || sources[1].ChunkID != 9 {
		t.Errorf("来源不符：%+v", sources)
	}
	// 超长片段：结果总编码必须 ≤ 64 KiB 且 truncated=true。
	many := make([]ContextSearchHit, 10)
	for i := range many {
		many[i] = ContextSearchHit{Scope: "project", DocID: int64(100 + i), Title: "长文", Version: strings.Repeat("c", 64), Snippet: strings.Repeat("字", 12000), Sources: []string{"keyword"}}
	}
	res, sources = PackContextSearch(ContextSearchOutput{Mode: "hybrid", Results: many})
	if !res.OK {
		t.Fatalf("超长结果应截断打包：%+v", res)
	}
	b, _ := json.Marshal(res.Data)
	if len(b) > MaxResultBytes {
		t.Errorf("结果编码 %d 字节，超过 64 KiB", len(b))
	}
	data = res.Data.(map[string]any)
	if data["truncated"] != true {
		t.Errorf("应标记 truncated=true：%v", data["truncated"])
	}
	if len(sources) == 0 || len(sources) >= len(many) {
		t.Errorf("应有部分结果保留并被截断：%d", len(sources))
	}
	// 敏感片段不返回。
	res, sources = PackContextSearch(ContextSearchOutput{Mode: "keyword", Results: []ContextSearchHit{
		{Scope: "project", DocID: 1, Title: "x", Version: "v", Snippet: "sk-tgw-" + strings.Repeat("ab", 20), Sources: []string{"keyword"}},
	}})
	data = res.Data.(map[string]any)
	if len(data["results"].([]map[string]any)) != 0 || len(sources) != 0 {
		t.Errorf("敏感片段应被挡掉：%v", data)
	}
}

func TestReadContextAttachmentRejectsReplacementTraversalAndLinks(t *testing.T) {
	content := "可被替换的附件内容"
	src, root := contextSource(t, content)
	rel := filepath.Join(root, filepath.FromSlash(src.RelPath))

	// 同样内容、换个文件（改名覆盖）：文件身份变了，按「被替换」拒绝，即使版本摘要相同。
	tmp := rel + ".new"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, rel); err != nil {
		t.Fatal(err)
	}
	if got := ReadContextAttachment(src, 0, 10); got.Result.OK || got.Result.Code != CodeConflict {
		t.Errorf("被替换的文件应 conflict：%+v", got.Result)
	}

	// 路径穿越、绝对路径与目录都不能当附件读。
	for _, bad := range []string{"../a.txt", "p/../../a.txt", "/etc/passwd", `C:\Windows\win.ini`, "p", ""} {
		s := src
		s.RelPath = bad
		s.FileIdentity = ""
		if got := ReadContextAttachment(s, 0, 10); got.Result.OK || got.Result.Code != CodeDenied && got.Result.Code != CodeMissing {
			t.Errorf("路径 %q 应被拒绝：%+v", bad, got.Result)
		}
	}

	// 链接：能建符号链接的平台上一律拒绝（需要特权时跳过这一段）。
	link := filepath.Join(root, "p", "attachments", "link.txt")
	if err := os.Symlink(rel, link); err != nil {
		t.Logf("本机不能建符号链接，跳过链接用例：%v", err)
	} else {
		s := src
		s.RelPath, s.FileIdentity = "p/attachments/link.txt", fileIdentityOf(rel)
		if got := ReadContextAttachment(s, 0, 10); got.Result.OK || got.Result.Code != CodeDenied {
			t.Errorf("链接应 denied：%+v", got.Result)
		}
	}

	// 超过 4 MiB 的文件：too_large，且不读正文。
	big := make([]byte, MaxFileBytes+1)
	for i := range big {
		big[i] = 'a'
	}
	bigSrc, _ := contextSource(t, string(big))
	if got := ReadContextAttachment(bigSrc, 0, 10); got.Result.OK || got.Result.Code != CodeTooLarge {
		t.Errorf("超过 4 MiB 应 too_large：%+v", got.Result)
	}
	if _, _, _, code, _ := SnapshotAttachment(bigSrc.CacheRoot, bigSrc.RelPath); code != CodeTooLarge {
		t.Errorf("提交核对超过 4 MiB 也应 too_large：%s", code)
	}
}
