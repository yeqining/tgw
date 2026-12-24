package workertools

import (
	"encoding/json"
	"strings"
	"testing"

	"tgw/internal/model"
)

// 策略规范化的测试（契约第 10.4、10.7 节）。

func TestNormalizePolicyDefaultsAndValidation(t *testing.T) {
	p, err := NormalizePolicy(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !InRoots(p.ReadRoots, "any/file.txt") || !InRoots(p.WriteRoots, "any/file.txt") {
		t.Errorf("缺省时工作根内可读可写：%+v", p)
	}
	if len(p.CreateRoots) != 0 || len(p.ModifyRoots) != 0 || len(p.RequiredFiles) != 0 || len(p.DebugCheckIDs) != 0 {
		t.Errorf("缺省时免批与必交物为空：%+v", p)
	}
	// 显式的空数组关闭对应能力。
	closed, err := NormalizePolicy(&model.ExecutionPolicy{ReadRoots: []string{}, WriteRoots: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if InRoots(closed.ReadRoots, "a.txt") || InRoots(closed.WriteRoots, "a.txt") {
		t.Errorf("显式空数组应关闭对应能力：%+v", closed)
	}
	if d, _ := Classify(closed, "read", "a.txt", ""); d != Hard {
		t.Errorf("读权限为空时读取应硬拒绝，实际 %v", d)
	}
	if d, _ := Classify(closed, "create", "a.txt", model.ChangeCreate); d != Hard {
		t.Errorf("写权限为空时新建应硬拒绝，实际 %v", d)
	}

	// 规范化：排序、去重、大小写不同的同一目录只留一个。
	ok, err := NormalizePolicy(&model.ExecutionPolicy{
		ReadRoots: []string{"src", "docs", "SRC", "."}, WriteRoots: []string{"out"},
		CreateRoots: []string{"out/new", "out/new"}, ModifyRoots: []string{"out/impl"},
		RequiredFiles: []model.RequiredFile{{Path: "out/report.md", Change: "either"}, {Path: "out/new/a.txt", Change: "create"}},
		DebugCheckIDs: []string{"unit", "lint", "unit"},
	})
	if err != nil {
		t.Fatalf("合法策略应通过：%v", err)
	}
	// 调试检查（契约 11.3）：勾选的预设授权内直接执行，没有勾选的硬拒绝。
	if got := strings.Join(ok.DebugCheckIDs, ","); got != "lint,unit" {
		t.Errorf("调试检查编号应排序去重：%v", ok.DebugCheckIDs)
	}
	if d, reason := Classify(ok, "check", "unit", ""); d != Auto {
		t.Errorf("勾选的预设应授权内直接执行，实际 %v（%s）", d, reason)
	}
	if d, _ := Classify(ok, "check", "not-picked", ""); d != Hard {
		t.Errorf("没有勾选的预设应硬拒绝，实际 %v", d)
	}
	if got := strings.Join(ok.ReadRoots, ","); got != ".,docs,src" {
		t.Errorf("目录应排序去重（大小写不同的同一目录只留先出现的那个）：%v", ok.ReadRoots)
	}
	if len(ok.CreateRoots) != 1 || ok.ModifyRoots[0] != "out/impl" {
		t.Errorf("免批目录应去重：%+v", ok)
	}
	if ok.RequiredFiles[0].Path != "out/new/a.txt" || ok.RequiredFiles[1].Path != "out/report.md" {
		t.Errorf("必交物应排序：%+v", ok.RequiredFiles)
	}

	bad := []struct {
		name string
		in   model.ExecutionPolicy
		want string
	}{
		{"免批目录是根", model.ExecutionPolicy{CreateRoots: []string{"."}}, "不能是工作根本身"},
		{"免批目录不在写根内", model.ExecutionPolicy{WriteRoots: []string{"out"}, ModifyRoots: []string{"src"}}, "不在可写范围内"},
		{"目录有父级", model.ExecutionPolicy{ReadRoots: []string{"../etc"}}, "不是合法的相对路径"},
		{"目录是绝对路径", model.ExecutionPolicy{ReadRoots: []string{"/etc"}}, "不是合法的相对路径"},
		{"目录是排除项", model.ExecutionPolicy{ReadRoots: []string{".git"}}, "排除项"},
		{"必交物重复", model.ExecutionPolicy{RequiredFiles: []model.RequiredFile{{Path: "a.txt", Change: "either"}, {Path: "A.TXT", Change: "create"}}}, "重复"},
		{"必交物 change 不对", model.ExecutionPolicy{RequiredFiles: []model.RequiredFile{{Path: "a.txt", Change: "delete"}}}, "change"},
		{"必交物落在 004 排除项", model.ExecutionPolicy{RequiredFiles: []model.RequiredFile{{Path: "out/app.log", Change: "create"}}}, "排除项"},
		{"必交物不在写根", model.ExecutionPolicy{WriteRoots: []string{"out"}, RequiredFiles: []model.RequiredFile{{Path: "src/a.txt", Change: "modify"}}}, "必须同时在可读与可写范围内"},
		{"必交物只读", model.ExecutionPolicy{ReadRoots: []string{}, RequiredFiles: []model.RequiredFile{{Path: "a.txt", Change: "create"}}}, "必须同时在可读与可写范围内"},
		{"调试检查编号为空", model.ExecutionPolicy{DebugCheckIDs: []string{""}}, "debugCheckIds"},
		{"调试检查编号过长", model.ExecutionPolicy{DebugCheckIDs: []string{strings.Repeat("x", 129)}}, "debugCheckIds"},
	}
	for _, c := range bad {
		if _, err := NormalizePolicy(&c.in); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s：应报含「%s」的错，实际 %v", c.name, c.want, err)
		}
	}
}

func TestCanonicalPolicyIsStableAndRoundTrips(t *testing.T) {
	p, err := NormalizePolicy(&model.ExecutionPolicy{
		ReadRoots: []string{"."}, WriteRoots: []string{"."}, CreateRoots: []string{"out"},
		RequiredFiles: []model.RequiredFile{{Path: "out/r.md", Change: "create"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	text, digest := CanonicalJSON(p)
	if !strings.HasPrefix(digest, "sha256:") || len(digest) != 7+64 {
		t.Errorf("摘要形状不对：%q", digest)
	}
	want := `{"v":1,"readRoots":["."],"writeRoots":["."],"createRoots":["out"],"modifyRoots":[],"requiredFiles":[{"path":"out/r.md","change":"create"}],"debugCheckIds":[]}`
	if text != want {
		t.Errorf("规范 JSON 不对：\n got %s\nwant %s", text, want)
	}
	again, digest2 := CanonicalJSON(p)
	if again != text || digest2 != digest {
		t.Errorf("同一策略两次编码应逐字节相同")
	}
	back, err := ParsePolicy(text)
	if err != nil {
		t.Fatalf("冻结的策略应能读回：%v", err)
	}
	if t2, d2 := CanonicalJSON(back); t2 != text || d2 != digest {
		t.Errorf("读回再编码应相同")
	}
	def, err := ParsePolicy("")
	if err != nil {
		t.Fatal(err)
	}
	if !InRoots(def.ReadRoots, "x") || len(def.CreateRoots) != 0 {
		t.Errorf("空文本应按默认策略：%+v", def)
	}
	if _, err := ParsePolicy("{bad"); err == nil {
		t.Error("坏 JSON 应报错")
	}
	// 不同策略摘要不同。
	c2 := p
	c2.CreateRoots = []string{}
	_, d3 := CanonicalJSON(c2)
	if d3 == digest {
		t.Error("不同策略的摘要不应相同")
	}
}

func TestClassifyTable(t *testing.T) {
	p, err := NormalizePolicy(&model.ExecutionPolicy{
		ReadRoots: []string{"docs", "src"}, WriteRoots: []string{"out", "docs"},
		CreateRoots: []string{"out/new"}, ModifyRoots: []string{"docs"},
	})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		kind, target, change string
		want                 Decision
	}{
		{"read", "docs/a.md", "", Auto},
		{"list", "docs", "", Auto},
		{"search", "docs/sub", "", Auto},
		{"read", ".", "", Hard},
		{"list", ".", "", Hard},
		{"read", "docsx/a.md", "", Hard},
		{"read", "other/a.md", "", Hard},
		{"create", "out/new/a.txt", model.ChangeCreate, Auto},
		{"create", "out/new/deep/a.txt", model.ChangeCreate, Auto},
		{"create", "out/other/a.txt", model.ChangeCreate, Human},
		{"create", "outnew/a.txt", model.ChangeCreate, Hard}, // 同名前缀不是同一目录
		{"create", "src/a.txt", model.ChangeCreate, Hard},
		{"patch", "docs/a.md", model.ChangeModify, Auto},
		{"patch", "out/a.md", model.ChangeModify, Hard}, // 写根内但不可读
		{"patch", "src/a.md", model.ChangeModify, Hard},
		{"patch", "docs/sub/a.md", model.ChangeModify, Auto},
	}
	for _, c := range cases {
		if d, _ := Classify(p, c.kind, c.target, c.change); d != c.want {
			t.Errorf("%s %s（%s）：应为 %v，实际 %v", c.kind, c.target, c.change, c.want, d)
		}
	}
	// 写根内可读、但不在免批修改目录 → 等人。
	p2, _ := NormalizePolicy(&model.ExecutionPolicy{ReadRoots: []string{"."}, WriteRoots: []string{"out"}})
	if d, _ := Classify(p2, "patch", "out/a.md", model.ChangeModify); d != Human {
		t.Errorf("未预授权的修改应等人决定，实际 %v", d)
	}
	if d, _ := Classify(p2, "create", "out/a.md", model.ChangeCreate); d != Human {
		t.Errorf("未预授权的新建应等人决定，实际 %v", d)
	}
	if d, _ := Classify(p2, "read", "src/a.md", ""); d != Auto {
		t.Errorf("工作根内可读，实际 %v", d)
	}
}

func TestParseArgsClosedSchemas(t *testing.T) {
	good := []struct {
		alias string
		raw   string
		kind  string
	}{
		{ToolList, `{"path":"."}`, "list"},
		{ToolList, `{"path":"docs","offset":5,"limit":10}`, "list"},
		{ToolSearch, `{"path":"docs","query":"hello"}`, "search"},
		{ToolRead, `{"path":"a.txt"}`, "read"},
		{ToolRead, `{"path":"a.txt","offset":10,"length":100,"version":"` + strings.Repeat("a", 64) + `"}`, "read"},
		{ToolCreate, `{"path":"out/a.txt","content":"你好"}`, "create"},
		{ToolCreate, `{"path":"out/a.txt","content":""}`, "create"},
		{ToolPatch, `{"path":"a.txt","baseDigest":"` + strings.Repeat("b", 64) + `","oldText":"x","newText":""}`, "patch"},
		{ToolCheck, `{"id":"unit"}`, "check"},
	}
	for _, c := range good {
		call, f := ParseArgs(c.alias, []byte(c.raw))
		if f != nil {
			t.Errorf("%s %s 应通过，实际 %v", c.alias, c.raw, f)
			continue
		}
		if call.Kind != c.kind || len(call.Digest) != 64 {
			t.Errorf("%s：解析结果不对 %+v", c.raw, call)
		}
	}
	// 缺省与显式缺省值规范化成同一份参数（摘要相同）。
	a, _ := ParseArgs(ToolList, []byte(`{"path":"docs"}`))
	b, _ := ParseArgs(ToolList, []byte(`{"path":"docs","offset":0,"limit":50}`))
	if string(a.Canon) != string(b.Canon) || a.Digest != b.Digest {
		t.Errorf("缺省与显式缺省应规范化成同一份：%s vs %s", a.Canon, b.Canon)
	}
	c, _ := ParseArgs(ToolList, []byte(`{"offset":0,"limit":50,"path":"docs"}`))
	if c.Digest != a.Digest {
		t.Errorf("键序不同不应改变摘要")
	}
	d, _ := ParseArgs(ToolList, []byte(`{"path":"docs","limit":51}`))
	if d.Digest == a.Digest {
		t.Errorf("limit 不同应有不同摘要")
	}

	digest64 := strings.Repeat("a", 64)
	bad := []struct {
		name, alias, raw, code string
	}{
		{"多余字段", ToolList, `{"path":"docs","extra":1}`, CodeInvalid},
		{"缺少 path", ToolList, `{}`, CodeInvalid},
		{"类型不符", ToolList, `{"path":123}`, CodeInvalid},
		{"offset 为负", ToolList, `{"path":"docs","offset":-1}`, CodeInvalid},
		{"limit 为 0", ToolList, `{"path":"docs","limit":0}`, CodeInvalid},
		{"limit 过大", ToolList, `{"path":"docs","limit":101}`, CodeInvalid},
		{"尾部多余", ToolList, `{"path":"docs"} {}`, CodeInvalid},
		{"不是对象", ToolList, `[]`, CodeInvalid},
		{"非法 UTF-8", ToolList, "{\"path\":\"\xff\"}", CodeInvalid},
		{"query 为空", ToolSearch, `{"path":"docs","query":""}`, CodeInvalid},
		{"query 过长", ToolSearch, `{"path":"docs","query":"` + strings.Repeat("x", 257) + `"}`, CodeInvalid},
		{"续读缺 version", ToolRead, `{"path":"a.txt","offset":5}`, CodeInvalid},
		{"version 形状不对", ToolRead, `{"path":"a.txt","offset":5,"version":"xyz"}`, CodeInvalid},
		{"length 为 0", ToolRead, `{"path":"a.txt","length":0}`, CodeInvalid},
		{"length 太大", ToolRead, `{"path":"a.txt","length":65537}`, CodeInvalid},
		{"缺少 content", ToolCreate, `{"path":"a.txt"}`, CodeInvalid},
		{"content 含 NUL", ToolCreate, `{"path":"a.txt","content":"a\u0000b"}`, CodeUnsupported},
		{"缺少 newText", ToolPatch, `{"path":"a.txt","baseDigest":"` + digest64 + `","oldText":"x"}`, CodeInvalid},
		{"oldText 为空", ToolPatch, `{"path":"a.txt","baseDigest":"` + digest64 + `","oldText":"","newText":"y"}`, CodeInvalid},
		{"baseDigest 形状不对", ToolPatch, `{"path":"a.txt","baseDigest":"abc","oldText":"x","newText":"y"}`, CodeInvalid},
		{"路径有父级", ToolRead, `{"path":"../a.txt"}`, CodeInvalid},
		{"路径有反斜杠", ToolRead, `{"path":"a\\b.txt"}`, CodeInvalid},
		{"路径是绝对路径", ToolRead, `{"path":"/etc/passwd"}`, CodeInvalid},
		{"路径有盘符", ToolRead, `{"path":"C:/a.txt"}`, CodeInvalid},
		{"路径有空段", ToolRead, `{"path":"a//b.txt"}`, CodeInvalid},
		{"路径有点段", ToolRead, `{"path":"a/./b.txt"}`, CodeInvalid},
		{"路径以斜杠结尾", ToolList, `{"path":"docs/"}`, CodeInvalid},
		{"路径是设备名", ToolRead, `{"path":"docs/CON.txt"}`, CodeInvalid},
		{"路径段以点结尾", ToolRead, `{"path":"docs/a."}`, CodeInvalid},
		{"文件工具不接受根", ToolRead, `{"path":"."}`, CodeInvalid},
		{"新建不接受根", ToolCreate, `{"path":".","content":"x"}`, CodeInvalid},
		{"未知工具", "project__delete", `{"path":"a.txt"}`, CodeUnsupported},
		{"检查缺 id", ToolCheck, `{}`, CodeInvalid},
		{"检查多余字段", ToolCheck, `{"id":"unit","path":"x"}`, CodeInvalid},
		{"检查 id 为空", ToolCheck, `{"id":""}`, CodeInvalid},
		{"检查 id 过长", ToolCheck, `{"id":"` + strings.Repeat("x", 129) + `"}`, CodeInvalid},
		{"检查 id 类型不符", ToolCheck, `{"id":7}`, CodeInvalid},
	}
	for _, c := range bad {
		_, f := ParseArgs(c.alias, []byte(c.raw))
		if f == nil {
			t.Errorf("%s：应被拒绝，实际通过", c.name)
			continue
		}
		if f.Code != c.code {
			t.Errorf("%s：错误码应为 %s，实际 %s（%s）", c.name, c.code, f.Code, f.Summary)
		}
	}
	// 参数超过 256 KiB → too_large。
	big, _ := json.Marshal(map[string]string{"path": "a.txt", "content": strings.Repeat("x", MaxArgsBytes)})
	if _, f := ParseArgs(ToolCreate, big); f == nil || f.Code != CodeTooLarge {
		t.Errorf("超过 256 KiB 的参数应是 too_large：%v", f)
	}
}

func TestValidateRelPathAndExclusion(t *testing.T) {
	ok := []struct {
		p      string
		root   bool
		expect string
	}{
		{".", true, "."}, {"docs/a.md", false, "docs/a.md"}, {"文档/说明.md", false, "文档/说明.md"}, {"a.b/c-d_e.txt", false, "a.b/c-d_e.txt"},
	}
	for _, c := range ok {
		if v, why := ValidateRelPath(c.p, c.root); v != c.expect || why != "" {
			t.Errorf("%q 应合法，实际 %q %q", c.p, v, why)
		}
	}
	if _, why := ValidateRelPath(".", false); why == "" {
		t.Error("非列举工具不接受根 .")
	}
	for _, p := range []string{"", " ", "a ", "a/b ", "a/ /b", "a/./b", "a/../b", "../a", "/a", "a/", "a//b", "a\\b", "C:a", "a:b", "a/b:c", "//server/share", "a/CON", "CON", "nul.txt", "a/lpt1.log", "a/b*", "a/b?", "a/\x01"} {
		if _, why := ValidateRelPath(p, false); why == "" {
			t.Errorf("%q 应被拒绝", p)
		}
	}
	excluded := []struct {
		name  string
		isDir bool
	}{
		{".git", false}, {".git", true}, {".TGW", true}, {".tmp", true}, {"node_modules", true}, {".env", false},
		{".env.local", false}, {".npmrc", false}, {".netrc", false}, {"credentials.json", false}, {"id_rsa", false},
		{"id_rsa.pub", false}, {"server.pem", false}, {"private.key", false}, {".tgw-0123.tmp", false},
	}
	for _, c := range excluded {
		if !ExcludedName(c.name, c.isDir) {
			t.Errorf("%q（dir=%v）应是排除项", c.name, c.isDir)
		}
	}
	for _, name := range []string{"main.go", "README.md", "docs", ".gitignore", "keyboard.txt", "env.txt"} {
		if ExcludedName(name, false) {
			t.Errorf("%q 不应被排除", name)
		}
	}
	if !PathExcluded("", "a/.git/config", false, nil) || !PathExcluded("", "out/server.pem", false, nil) {
		t.Error("路径里的排除项应被识别")
	}
	if PathExcluded("", "docs/a.md", false, nil) {
		t.Error("普通路径不应被排除")
	}
	if PathExcluded("", ".", true, nil) {
		t.Error("根自己不算被排除")
	}
	if PathExcluded(`C:\work`, ".", true, []string{`C:\work`}) {
		t.Error("根自己不被绝对路径排除项排除")
	}
	if !PathExcluded(`C:\work`, "data/db.sqlite", false, []string{`c:\work\data`}) {
		t.Error("落在按绝对路径排除的目录里应被识别（大小写不敏感）")
	}
	if PathExcluded(`C:\work`, "database/x", false, []string{`C:\work\data`}) {
		t.Error("同名前缀的兄弟目录不应被排除")
	}
	if !CoversRoot(".", ".") || CoversRoot("docs", ".") || !CoversRoot("docs", "docs/a") || CoversRoot("docs", "docsx/a") || !CoversRoot("Docs", "docs/a.md") {
		t.Error("CoversRoot 的分段匹配不对")
	}
	if IsSubRoot(".", ".") || IsSubRoot("out", "out") || !IsSubRoot("out/new", "out") || !IsSubRoot("out", ".") || IsSubRoot("outer", "out") {
		t.Error("IsSubRoot 不对")
	}
}
