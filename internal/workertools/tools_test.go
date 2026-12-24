package workertools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"tgw/internal/model"
)

// 工具引擎的测试（契约第 10.3、10.5、10.8、10.9 节）。真实文件系统上的临时工作根。

func TestDiffSummaryChangedLines(t *testing.T) {
	for _, tc := range []struct {
		before, after  string
		added, removed int
	}{
		{"原文\na\nb\nc\n", "原文\nA\nb\nC\n", 2, 2},
		{"原文\na\n", "原文\na\n", 0, 0},
		{"原文\na\n", "原文\nb\na\n", 1, 0},
		{"原文\na\na\n", "原文\na\n", 0, 1},
		{"原文\n末行", "原文\n末行\n", 1, 1},
		{"原文\r\n", "原文\n", 1, 1},
		{"原文\n末行", "", 0, 2},
		{"", "原文\n末行", 2, 0},
	} {
		raw := diffSummary("modify", []byte(tc.before), []byte(tc.after), "before", "after")
		var got struct{ Added, Removed int }
		if err := json.Unmarshal([]byte(raw), &got); err != nil || got.Added != tc.added || got.Removed != tc.removed || strings.Contains(raw, "原文") {
			t.Errorf("差异 %q → %q 得到 %s", tc.before, tc.after, raw)
		}
	}
}

func openEngine(t *testing.T, exclude ...string) (*Engine, string) {
	t.Helper()
	dir := t.TempDir()
	e, err := Open(dir, exclude)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e, dir
}

func policyOf(t *testing.T, mutate func(*model.ExecutionPolicy)) model.ExecutionPolicy {
	t.Helper()
	in := DefaultPolicy()
	if mutate != nil {
		mutate(&in)
	}
	p, err := NormalizePolicy(&in)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func put(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func disk(t *testing.T, dir, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("读 %s 失败：%v", rel, err)
	}
	return string(b)
}

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// run 执行一次调用（Prepare + Apply），失败时直接让测试失败。
func run(t *testing.T, e *Engine, p model.ExecutionPolicy, alias, args string) Outcome {
	t.Helper()
	plan, f := e.Prepare(p, alias, []byte(args))
	if f != nil {
		t.Fatalf("%s %s：Prepare 失败 %v", alias, args, f)
	}
	return e.Apply(context.Background(), plan, nil)
}

func TestPrepareWithApprovalBindsReviewedWrite(t *testing.T) {
	e, wd := openEngine(t)
	p := DefaultPolicy()
	raw := []byte(`{"path":"out/x","content":"x"}`)
	v := e.Evaluate(p, ToolCreate, raw)
	ix := model.WorkerInteraction{Tool: ToolCreate, Target: v.Target, ArgsDigest: v.ArgsDigest, BeforeDigest: v.BeforeDigest, AfterDigest: v.AfterDigest,
		Decision: model.InteractApproveOnce, AuthorizationID: "once", Delivered: true}
	if _, f := e.Prepare(p, ToolCreate, raw); f == nil {
		t.Fatal("无许可不能写")
	}
	if _, f := e.PrepareWithApproval(p, ToolCreate, raw, &ix); f != nil {
		t.Fatalf("合法许可被拒绝 %+v", f)
	}
	for _, mutate := range []func(*model.WorkerInteraction){
		func(x *model.WorkerInteraction) { x.Consumed = true }, func(x *model.WorkerInteraction) { x.ExpireReason = model.ExpireRestricted },
		func(x *model.WorkerInteraction) { x.ArgsDigest = "changed" }, func(x *model.WorkerInteraction) { x.AfterDigest = "changed" },
		func(x *model.WorkerInteraction) { x.BeforeDigest = "changed" }, func(x *model.WorkerInteraction) { x.Delivered = false },
	} {
		bad := ix
		mutate(&bad)
		if _, f := e.PrepareWithApproval(p, ToolCreate, raw, &bad); f == nil {
			t.Fatalf("接受了无效授权 %+v", bad)
		}
	}
	limited := p
	limited.WriteRoots = []string{}
	if _, f := e.PrepareWithApproval(limited, ToolCreate, raw, &ix); f == nil || f.Code != CodeDenied {
		t.Fatal("批准越过了撤权")
	}
	put(t, wd, "out/x", "external")
	if _, f := e.PrepareWithApproval(p, ToolCreate, raw, &ix); f == nil || f.Code != CodeConflict || disk(t, wd, "out/x") != "external" {
		t.Fatal("目标变化未冲突")
	}
}

func TestReadSegmentsVersionAndConflicts(t *testing.T) {
	e, dir := openEngine(t)
	p := policyOf(t, nil)
	text := strings.Repeat("汉字", 20000) // 12 万字节，每段最多 64 KiB
	put(t, dir, "docs/中文.txt", text)
	version := sha(text)

	first := run(t, e, p, ToolRead, `{"path":"docs/中文.txt"}`)
	if !first.Result.OK || first.Status != model.ActionConfirmed || first.Result.Version != version {
		t.Fatalf("首段读取不对：%+v", first)
	}
	content := first.Result.Data.(map[string]any)["content"].(string)
	if len(content) > MaxReadBytes || !utf8.ValidString(content) || !strings.HasPrefix(text, content) {
		t.Errorf("首段应是原文件开头的一整段完整字符：%d 字节", len(content))
	}
	if first.Result.NextOffset == nil || *first.Result.NextOffset != len(content) {
		t.Fatalf("nextOffset 应是本段末尾：%+v", first.Result.NextOffset)
	}
	next := *first.Result.NextOffset

	// 续读：带上首段的 version，按 length 取 100 字节（按完整字符截断）。
	second := run(t, e, p, ToolRead, fmt.Sprintf(`{"path":"docs/中文.txt","offset":%d,"length":100,"version":%q}`, next, version))
	c2 := second.Result.Data.(map[string]any)["content"].(string)
	if !second.Result.OK || len(c2) != 99 || !strings.HasPrefix(text[next:], c2) || second.Result.Version != version {
		t.Errorf("续读不对：%+v 长度 %d", second.Result, len(c2))
	}
	// 续读不带 version、version 不是摘要形状、文件在两段之间变了。
	if _, f := e.Prepare(p, ToolRead, []byte(fmt.Sprintf(`{"path":"docs/中文.txt","offset":%d}`, next))); f == nil || f.Code != CodeInvalid {
		t.Errorf("续读不带 version 应是 invalid：%v", f)
	}
	if _, f := e.Prepare(p, ToolRead, []byte(fmt.Sprintf(`{"path":"docs/中文.txt","offset":%d,"version":"xyz"}`, next))); f == nil || f.Code != CodeInvalid {
		t.Errorf("version 形状不对应是 invalid：%v", f)
	}
	put(t, dir, "docs/中文.txt", text+"。")
	if _, f := e.Prepare(p, ToolRead, []byte(fmt.Sprintf(`{"path":"docs/中文.txt","offset":%d,"version":%q}`, next, version))); f == nil || f.Code != CodeConflict {
		t.Errorf("跨段版本变化应是 conflict：%v", f)
	}
	// 到末尾的段没有 nextOffset。
	tail := run(t, e, p, ToolRead, fmt.Sprintf(`{"path":"docs/中文.txt","offset":%d,"length":%d,"version":%q}`, len(text+"。")-3, 100, sha(text+"。")))
	if tail.Result.NextOffset != nil {
		t.Errorf("末尾段不应有 nextOffset：%+v", tail.Result)
	}
	// offset 越界、文件不存在、不是文本、目标不是文件。
	if _, f := e.Prepare(p, ToolRead, []byte(`{"path":"docs/中文.txt","offset":999999}`)); f == nil || f.Code != CodeInvalid {
		t.Errorf("offset 越界应是 invalid：%v", f)
	}
	if _, f := e.Prepare(p, ToolRead, []byte(`{"path":"docs/none.txt"}`)); f == nil || f.Code != CodeMissing {
		t.Errorf("不存在的文件应是 missing：%v", f)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs", "bin.dat"), []byte{0x00, 0x01, 0x02}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, f := e.Prepare(p, ToolRead, []byte(`{"path":"docs/bin.dat"}`)); f == nil || f.Code != CodeUnsupported {
		t.Errorf("含 NUL 的文件应是 unsupported：%v", f)
	}
	if _, f := e.Prepare(p, ToolRead, []byte(`{"path":"docs"}`)); f == nil || f.Code != CodeInvalid {
		t.Errorf("读目录应是 invalid：%v", f)
	}
}

func TestCreateAndPatchWithReceipts(t *testing.T) {
	e, dir := openEngine(t)
	p := policyOf(t, func(p *model.ExecutionPolicy) { p.CreateRoots, p.ModifyRoots = []string{"out"}, []string{"out"} })
	createArgs := `{"path":"out/new/deep/a.txt","content":"第一行\n第二行\n"}`
	v := e.Evaluate(p, ToolCreate, []byte(createArgs))
	if v.Decision != Auto || v.Target != "out/new/deep/a.txt" || v.Change != model.ChangeCreate || v.BeforeDigest != "absent" {
		t.Fatalf("决定不对：%+v", v)
	}
	if v.AfterDigest != sha("第一行\n第二行\n") {
		t.Errorf("拟写摘要应是内容的摘要：%+v", v)
	}
	var preview map[string]any
	if err := json.Unmarshal([]byte(v.Preview), &preview); err != nil || preview["kind"] != "create" || preview["added"] != float64(2) {
		t.Errorf("预览应是脱敏的行数摘要：%s", v.Preview)
	}
	if strings.Contains(v.Preview, "第一行") {
		t.Errorf("预览不应含原文：%s", v.Preview)
	}
	out := run(t, e, p, ToolCreate, createArgs)
	if !out.Result.OK || out.Status != model.ActionConfirmed || out.Result.Version != v.AfterDigest || out.AfterDigest != v.AfterDigest {
		t.Fatalf("新建回执不对：%+v", out)
	}
	if disk(t, dir, "out/new/deep/a.txt") != "第一行\n第二行\n" {
		t.Errorf("写出的内容不对")
	}
	// 已存在：声明的失败 conflict，目标原样。
	if _, f := e.Prepare(p, ToolCreate, []byte(createArgs)); f == nil || f.Code != CodeConflict {
		t.Errorf("重复新建应是 conflict：%v", f)
	}
	if disk(t, dir, "out/new/deep/a.txt") != "第一行\n第二行\n" {
		t.Errorf("被拒的新建不应改动文件")
	}

	// 修改：baseDigest 是 read 返回的 version；oldText 恰好一次。
	base := out.Result.Version
	patchArgs := fmt.Sprintf(`{"path":"out/new/deep/a.txt","baseDigest":%q,"oldText":"第二行","newText":"改过的第二行"}`, base)
	if pv := e.Evaluate(p, ToolPatch, []byte(patchArgs)); pv.Decision != Auto || pv.BeforeDigest != base || pv.AfterDigest == "" {
		t.Fatalf("修改的决定不对：%+v", pv)
	}
	po := run(t, e, p, ToolPatch, patchArgs)
	want := "第一行\n改过的第二行\n"
	if !po.Result.OK || po.Status != model.ActionConfirmed || po.Result.Version != sha(want) || disk(t, dir, "out/new/deep/a.txt") != want {
		t.Fatalf("修改回执不对：%+v 内容 %q", po, disk(t, dir, "out/new/deep/a.txt"))
	}
	if po.Result.Version != po.AfterDigest || po.Diff == "" || strings.Contains(po.Diff, "改过的") {
		t.Errorf("回执里的实际摘要与脱敏差异不对：%+v", po)
	}
	// oldText 不唯一、找不到、baseDigest 过期、没有变化、结果为空。
	for _, c := range []struct{ name, args, code string }{
		{"不唯一", fmt.Sprintf(`{"path":"out/new/deep/a.txt","baseDigest":%q,"oldText":"行","newText":"x"}`, sha(want)), CodeConflict},
		{"找不到", fmt.Sprintf(`{"path":"out/new/deep/a.txt","baseDigest":%q,"oldText":"没有","newText":"x"}`, sha(want)), CodeConflict},
		{"baseDigest 过期", fmt.Sprintf(`{"path":"out/new/deep/a.txt","baseDigest":%q,"oldText":"第一行","newText":"x"}`, base), CodeConflict},
		{"没有变化", fmt.Sprintf(`{"path":"out/new/deep/a.txt","baseDigest":%q,"oldText":"第一行","newText":"第一行"}`, sha(want)), CodeInvalid},
		{"结果为空", fmt.Sprintf(`{"path":"out/new/deep/a.txt","baseDigest":%q,"oldText":%q,"newText":""}`, sha(want), want), CodeInvalid},
		{"目标不存在", fmt.Sprintf(`{"path":"out/none.txt","baseDigest":%q,"oldText":"a","newText":"b"}`, sha(want)), CodeMissing},
	} {
		if _, f := e.Prepare(p, ToolPatch, []byte(c.args)); f == nil || f.Code != c.code {
			t.Errorf("%s：应是 %s，实际 %v", c.name, c.code, f)
		}
	}
	if disk(t, dir, "out/new/deep/a.txt") != want {
		t.Errorf("被拒的修改不应改动文件")
	}
	// 未预授权的写入：决定是「等人」；执行前的核对拒绝（授权不成立）。
	strict := policyOf(t, nil)
	if sv := e.Evaluate(strict, ToolPatch, []byte(patchArgs)); sv.Decision != Human {
		t.Errorf("未预授权的修改应等人决定：%+v", sv)
	}
	if _, f := e.Prepare(strict, ToolPatch, []byte(patchArgs)); f == nil || f.Code != CodeDenied {
		t.Errorf("没有授权的执行应被拒：%v", f)
	}
}

func TestChinesePathsEndToEnd(t *testing.T) {
	e, dir := openEngine(t)
	p := policyOf(t, func(p *model.ExecutionPolicy) { p.CreateRoots = []string{"产出"} })
	out := run(t, e, p, ToolCreate, `{"path":"产出/报告/摘要.md","content":"# 摘要\n甲乙丙\n"}`)
	if !out.Result.OK {
		t.Fatalf("中文路径的新建失败：%+v", out.Result)
	}
	listed := run(t, e, p, ToolList, `{"path":"产出"}`)
	entries := listed.Result.Data.(map[string]any)["entries"].([]entry)
	if len(entries) != 2 || entries[0].Path != "产出/报告" || entries[0].Kind != "dir" || entries[1].Path != "产出/报告/摘要.md" {
		t.Fatalf("中文路径的列举不对：%+v", entries)
	}
	found := run(t, e, p, ToolSearch, `{"path":"产出","query":"乙"}`)
	matches := found.Result.Data.(map[string]any)["matches"].([]entry)
	if len(matches) != 1 || matches[0].Path != "产出/报告/摘要.md" || matches[0].Line != 2 || matches[0].Text != "甲乙丙" {
		t.Fatalf("中文内容的搜索不对：%+v", matches)
	}
	read := run(t, e, p, ToolRead, `{"path":"产出/报告/摘要.md"}`)
	if read.Result.Data.(map[string]any)["content"] != "# 摘要\n甲乙丙\n" {
		t.Errorf("中文内容的读取不对：%+v", read.Result)
	}
	// 修改要另有一份预授权（这条策略只预授权了新建）：决定是「等人」，执行前的核对拒绝。
	patchArgs := fmt.Sprintf(`{"path":"产出/报告/摘要.md","baseDigest":%q,"oldText":"甲乙丙","newText":"丙乙甲"}`, read.Result.Version)
	if pv := e.Evaluate(p, ToolPatch, []byte(patchArgs)); pv.Decision != Human {
		t.Errorf("只预授权新建时修改应等人决定：%+v", pv)
	}
	if _, f := e.Prepare(p, ToolPatch, []byte(patchArgs)); f == nil || f.Code != CodeDenied {
		t.Errorf("没有授权的修改不应执行：%v", f)
	}
	p2 := policyOf(t, func(p *model.ExecutionPolicy) { p.CreateRoots, p.ModifyRoots = []string{"产出"}, []string{"产出"} })
	if po := run(t, e, p2, ToolPatch, patchArgs); !po.Result.OK || disk(t, dir, "产出/报告/摘要.md") != "# 摘要\n丙乙甲\n" {
		t.Errorf("中文路径的修改不对：%+v", po)
	}
}

func TestListSearchPagingLimitsAndExclusions(t *testing.T) {
	e, dir := openEngine(t)
	p := policyOf(t, nil)
	for i := 0; i < 120; i++ {
		word := "alpha"
		if i%3 == 0 {
			word = "beta"
		}
		put(t, dir, fmt.Sprintf("d/f%03d.txt", i), "first\n"+word+" line\nlast")
	}
	put(t, dir, ".git/config", "beta")
	put(t, dir, "node_modules/x/beta.js", "beta")
	put(t, dir, ".env", "beta")
	put(t, dir, "d/server.pem", "beta")
	put(t, dir, "d/.tgw-abcdef01.tmp", "beta")

	// list：120 个文件加目录 d 共 121 项，按路径排序，默认 50 条一页。
	first := run(t, e, p, ToolList, `{"path":"."}`)
	entries := first.Result.Data.(map[string]any)["entries"].([]entry)
	if len(entries) != 50 || entries[0].Path != "d" || entries[0].Kind != "dir" || entries[1].Path != "d/f000.txt" || entries[1].Size == 0 {
		t.Fatalf("首页不对：%+v", entries[:2])
	}
	if first.Result.NextOffset == nil || *first.Result.NextOffset != 50 {
		t.Fatalf("首页应有 nextOffset=50：%+v", first.Result.NextOffset)
	}
	last := run(t, e, p, ToolList, `{"path":".","offset":100}`)
	if len(last.Result.Data.(map[string]any)["entries"].([]entry)) != 21 || last.Result.NextOffset != nil {
		t.Errorf("末页应是 21 项且没有 nextOffset：%+v", last.Result)
	}
	for _, it := range entries {
		if strings.HasPrefix(it.Path, ".git") || strings.Contains(it.Path, "node_modules") || it.Path == ".env" {
			t.Errorf("排除项不应出现在结果里：%s", it.Path)
		}
	}
	all := run(t, e, p, ToolList, `{"path":"d","limit":100}`)
	names := all.Result.Data.(map[string]any)["entries"].([]entry)
	if len(names) != 100 {
		t.Fatalf("limit=100 应有 100 项：%d", len(names))
	}
	for _, it := range names {
		if it.Path == "d/server.pem" || strings.HasSuffix(it.Path, ".tmp") {
			t.Errorf("排除项不应出现：%s", it.Path)
		}
	}
	// offset 超出结果条数：Prepare 通过（目录在），执行时按 invalid 回（不把半截结果当成全部）。
	over := run(t, e, p, ToolList, `{"path":"d","offset":500}`)
	if over.Result.OK || over.Result.Code != CodeInvalid {
		t.Errorf("offset 超出结果条数应是 invalid：%+v", over.Result)
	}
	// search：排除项不参与；按路径与行号排序；长行截到 240 字节。
	put(t, dir, "d/long.txt", "beta "+strings.Repeat("x", 400))
	found := run(t, e, p, ToolSearch, `{"path":"d","query":"beta"}`)
	matches := found.Result.Data.(map[string]any)["matches"].([]entry)
	if len(matches) != 41 || matches[0].Path != "d/f000.txt" || matches[0].Line != 2 || matches[0].Text != "beta line" {
		t.Fatalf("搜索结果不对：%d 条，首条 %+v", len(matches), matches[0])
	}
	lastMatch := matches[len(matches)-1]
	if lastMatch.Path != "d/long.txt" || len(lastMatch.Text) != 240 || !strings.HasPrefix(lastMatch.Text, "beta x") {
		t.Errorf("长行应截到 240 字节：%+v", lastMatch)
	}
	one := run(t, e, p, ToolSearch, `{"path":"d","query":"beta","limit":1}`)
	if len(one.Result.Data.(map[string]any)["matches"].([]entry)) != 1 || one.Result.NextOffset == nil || *one.Result.NextOffset != 1 {
		t.Errorf("limit=1 的分页不对：%+v", one.Result)
	}
	none := run(t, e, p, ToolSearch, `{"path":"d","query":"nothing-here"}`)
	if len(none.Result.Data.(map[string]any)["matches"].([]entry)) != 0 || none.Result.NextOffset != nil {
		t.Errorf("没有匹配时应是空页：%+v", none.Result)
	}
	// 目录不存在、目标不是目录。
	if _, f := e.Prepare(p, ToolList, []byte(`{"path":"none"}`)); f == nil || f.Code != CodeMissing {
		t.Errorf("不存在的目录应是 missing：%v", f)
	}
	if _, f := e.Prepare(p, ToolSearch, []byte(`{"path":"d/f000.txt","query":"a"}`)); f == nil || f.Code != CodeInvalid {
		t.Errorf("对文件做搜索应是 invalid：%v", f)
	}
}
