package integration

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/internal/scheduler"
	"tgw/tools/fakeupstream/fakeupstream"
)

func TestTaskSpecGroupBackoff(t *testing.T) {
	e := New(t)
	f := e.FakeUpstream("busy", fakeupstream.ProtoOpenAI)
	uid := e.AddUpstream("busy", f.URL(), model.ProtocolOpenAI, modelFake)
	gid := e.AddGroup("busy-group", Member{Upstream: uid, Model: modelFake})
	f.Set(fakeupstream.ModeRateLimit, func(c *fakeupstream.Control) { c.RetryAfter = 120 })
	e.wants(e.API("POST", "/api/tasks/spec/draft", map[string]any{"groupId": gid, "requirement": "报表"}), 502, "限流")
	list := func() bool {
		return strings.Contains(e.wants(e.API("GET", "/api/groups?selectable=true", nil), 200, "生效的组"), "busy-group")
	}
	if list() {
		t.Fatal("不应列出所有成员都在退避的组")
	}
	e.Advance(121 * time.Second)
	if !list() {
		t.Fatal("退避结束后应可再次选择")
	}
}

func TestTaskSpecDraftAndSave(t *testing.T) {
	e := New(t)
	cwd := t.TempDir()
	const draft = "/api/tasks/spec/draft"
	const save = "/api/tasks/spec/save"
	secret := "sk-tgw-" + strings.Repeat("a", 40)
	f := e.Custom("draft", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), "保留兼容") || !strings.Contains(string(b), "旧稿") ||
			!strings.Contains(string(b), modelFake) || strings.Contains(string(b), secret) ||
			strings.Contains(string(b), "private-dir") || r.Header.Get("X-TGW-Session") != "" {
			t.Error("上游请求未按组映射、脱敏或隔离")
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"# 新稿"}}],"usage":{"prompt_tokens":13,"completion_tokens":6}}`)
	})
	uid := e.AddUpstream("draft", f.URL(), model.ProtocolOpenAI, modelFake)
	gid := e.AddGroup("spec-group", Member{Upstream: uid, Model: modelFake})
	if !strings.Contains(e.wants(e.API("GET", "/api/groups?selectable=true", nil), 200, "可用组"), "spec-group") {
		t.Fatal("可用组未列出")
	}
	data := map[string]any{"groupId": gid, "requirement": "导出" + secret, "draft": "旧稿", "feedback": "保留兼容", "cwd": "private-dir"}
	e.wants(e.Raw("POST", draft, "", e.json(data), nil), 401, "起草需要会话")
	e.wants(e.Raw("POST", save, "", e.json(data), nil), 401, "保存需要会话")
	res := e.API("POST", draft, data)
	e.wants(res, 200, "起草")
	var doc struct{ Content string }
	e.decode(res, &doc)
	if doc.Content != "# 新稿" {
		t.Fatalf("正文不符 %q", doc.Content)
	}
	call := e.LastCall()
	if call.Outcome != model.OutcomeSuccess || call.KeyID != nil || call.TokenGroupID == nil || *call.TokenGroupID != gid ||
		call.InputTokens == nil || *call.InputTokens != 13 || !strings.Contains(call.KeyName, "SPEC") {
		t.Fatal("应有独立的看板组调用与用量记录")
	}
	if _, err := os.Stat(filepath.Join(cwd, "specs")); !os.IsNotExist(err) {
		t.Fatal("起草不应写文件")
	}
	e.wants(e.API("POST", draft, map[string]any{"groupId": gid, "requirement": "  "}), 422, "空需求")
	e.wants(e.API("POST", draft, map[string]any{"groupId": gid + 1, "requirement": "导出"}), 422, "无效组")
	e.wants(e.API("POST", "/api/upstreams/"+itoa(uid)+"/pin", nil), 200, "下架")
	if strings.Contains(e.wants(e.API("GET", "/api/groups?selectable=true", nil), 200, "可用组"), "spec-group") ||
		!strings.Contains(e.wants(e.API("GET", "/api/groups", nil), 200, "全部组"), "spec-group") {
		t.Fatal("全部下架的组只应从可用列表排除")
	}
	e.wants(e.API("POST", draft, data), 503, "全部下架")

	input := map[string]any{"cwd": cwd, "title": "../导出", "content": doc.Content + "\n已审阅"}
	res = e.API("POST", save, input)
	e.wants(res, 201, "保存")
	var saved struct{ SpecPath string }
	e.decode(res, &saved)
	path, _, kind, err := scheduler.FindSpec(cwd)
	if err != nil || kind == scheduler.SpecMissing || saved.SpecPath != "specs/001-导出/spec.md" || path != filepath.Join(cwd, saved.SpecPath) {
		t.Fatalf("新规范未被识别 %q %q %v", saved.SpecPath, path, err)
	}
	input["content"] = "另一份"
	e.wants(e.API("POST", save, input), 201, "同名新建")
	actual, err := os.ReadFile(path)
	if err != nil || string(actual) != doc.Content+"\n已审阅" {
		t.Fatal("原规范被覆盖或正文不符")
	}
	input["cwd"] = filepath.Join(cwd, "不存在")
	e.wants(e.API("POST", save, input), 422, "非法目录")
	input["cwd"] = cwd
	input["content"] = " "
	e.wants(e.API("POST", save, input), 422, "空正文")
}

func TestTaskSpecRejectInvalidResponse(t *testing.T) {
	e := New(t)
	f := e.Custom("empty", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"finish_reason":"length","message":{"content":"partial-private-text"}}]}`)
	})
	uid := e.AddUpstream("empty", f.URL(), model.ProtocolOpenAI, modelFake)
	gid := e.AddGroup("empty-group", Member{Upstream: uid, Model: modelFake})
	response := e.API("POST", "/api/tasks/spec/draft", map[string]any{"groupId": gid, "requirement": "导出"})
	if strings.Contains(e.wants(response, 502, "截断响应"), "partial-private-text") {
		t.Error("不应透出残缺正文")
	}
}
