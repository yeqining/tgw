package cli

// T215（规格 FR-204）：`tgw task submit --project <名称|UUID>`，不传时按当前工作目录（含子目录）
// 自动匹配已登记项目。v0.5 仍读取 /api/projects，提交发往 /api/workbench/plans。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// TestMatchProject 验证按工作目录自动匹配：项目目录是任务目录的祖先时命中，多个命中取路径最长的；
// 不是祖先（兄弟目录、前缀相同但不是祖先）不命中。
func TestMatchProject(t *testing.T) {
	sep := string(filepath.Separator)
	join := filepath.Join
	projects := []projectRef{
		{ID: 1, Name: "仓库", UUID: "u-root", Cwd: join(sep, "code", "repo")},
		{ID: 2, Name: "子模块", UUID: "u-sub", Cwd: join(sep, "code", "repo", "packages", "web")},
		{ID: 3, Name: "邻居", UUID: "u-next", Cwd: join(sep, "code", "repo2")},
	}
	cases := []struct {
		name string
		cwd  string
		want int64 // 0 表示不匹配
	}{
		{"正好是项目目录", join(sep, "code", "repo"), 1},
		{"项目的子目录", join(sep, "code", "repo", "src", "api"), 1},
		{"嵌套项目：取路径最长的", join(sep, "code", "repo", "packages", "web", "src"), 2},
		{"兄弟目录不算", join(sep, "code", "repo2", "x"), 3},
		{"前缀相同但不是祖先", join(sep, "code", "repository"), 0},
		{"父目录不反向匹配", join(sep, "code"), 0},
		{"完全无关", join(sep, "elsewhere"), 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := matchProject(tc.cwd, projects); got != tc.want {
				t.Errorf("cwd=%s 应匹配项目 %d，得到 %d", tc.cwd, tc.want, got)
			}
		})
	}
	// 没有登记任何项目
	if got := matchProject(join(sep, "code", "repo"), nil); got != 0 {
		t.Errorf("没有项目时不应匹配，得到 %d", got)
	}
}

// TestResolveProjectID 验证 --project 的三种写法：名称、UUID、数字编号；找不到时报错并列出可用项目。
func TestResolveProjectID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/projects" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`[{"id":5,"uuid":"abc-123","name":"计费","cwd":"/p/billing"}]`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL)
	ctx := context.Background()
	for in, want := range map[string]int64{"计费": 5, "abc-123": 5, "5": 5} {
		got, err := c.ResolveProjectID(ctx, in)
		if err != nil || got != want {
			t.Errorf("--project %q 应解析为 %d：got=%d err=%v", in, want, got, err)
		}
	}
	_, err := c.ResolveProjectID(ctx, "不存在的")
	if err == nil {
		t.Fatal("找不到项目应报错")
	}
	if !strings.Contains(err.Error(), "不存在的") || !strings.Contains(err.Error(), "计费") {
		t.Errorf("错误消息应包含要找的名字与可用项目：%v", err)
	}
	if _, isAPI := asAPIErr(err); isAPI {
		t.Errorf("这是参数解析阶段的错误，不应伪装成服务端接口错误：%v", err)
	}
}

// TestSubmitProject 验证提交时请求体里的 projectId：显式 --project、自动匹配、都不命中三种情况；
// 以及服务端没有 /api/projects（旧版本）时照常提交为普通任务。
func TestSubmitProject(t *testing.T) {
	var mu sync.Mutex
	var lastBody map[string]any
	projectsJSON := `[{"id":11,"uuid":"u-shop","name":"商城","cwd":"%s"},{"id":12,"uuid":"u-other","name":"别的","cwd":"%s"}]`
	var projects atomicString
	root := filepath.Clean(t.TempDir())
	shop := filepath.Join(root, "shop")
	other := filepath.Join(root, "other")
	projects.Store(fmt.Sprintf(projectsJSON, jsonEscape(shop), jsonEscape(other)))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/session":
			_, _ = w.Write([]byte(`{"token":"t"}`))
		case r.URL.Path == "/api/projects":
			list := projects.Load()
			if list == "" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(list))
		case r.URL.Path == "/api/workbench/plans" && r.Method == http.MethodPost:
			mu.Lock()
			// 先置空再解码：解码到已有内容的 map 上会合并，上一次请求的键会残留
			lastBody = map[string]any{}
			_ = json.NewDecoder(r.Body).Decode(&lastBody)
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"planId":"plan-7","taskId":"ow-7","state":"queued","priority":"medium"}`))
		case r.URL.Path == "/api/tasks":
			t.Errorf("不应再调用旧 /api/tasks")
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	sentProject := func() any {
		mu.Lock()
		defer mu.Unlock()
		return lastBody["projectId"]
	}
	run := func(args ...string) int {
		var out, errBuf bytes.Buffer
		return Run(context.Background(), append([]string{"submit", "--url", srv.URL, "--no-spec"}, args...), &out, &errBuf)
	}

	// 1. 显式 --project 名称：请求带 projectId，且不受 --cwd 影响
	if code := run("做点事", "--project", "商城", "--cwd", other); code != ExitOK {
		t.Fatalf("显式 --project 应提交成功，退出码 %d", code)
	}
	if got := sentProject(); got != float64(11) {
		t.Errorf("请求应带 projectId=11，得到 %v", got)
	}

	// 2. 显式 --project UUID
	if code := run("做点事", "--project", "u-other", "--cwd", other); code != ExitOK {
		t.Fatalf("按 UUID 指定应提交成功，退出码 %d", code)
	}
	if got := sentProject(); got != float64(12) {
		t.Errorf("请求应带 projectId=12，得到 %v", got)
	}

	// 3. 不传 --project：按 --cwd 自动匹配（子目录也算）
	sub := filepath.Join(shop, "src", "deep")
	if code := run("做点事", "--cwd", sub); code != ExitOK {
		t.Fatalf("自动匹配应提交成功，退出码 %d", code)
	}
	if got := sentProject(); got != float64(11) {
		t.Errorf("子目录应自动匹配到所属项目 11，得到 %v", got)
	}

	// 4. 不传 --project、目录不属于任何项目：请求里没有 projectId
	if code := run("做点事", "--cwd", filepath.Join(root, "free")); code != ExitOK {
		t.Fatalf("无项目任务应提交成功，退出码 %d", code)
	}
	if got := sentProject(); got != nil {
		t.Errorf("不属于任何项目时不应带 projectId，得到 %v", got)
	}

	// 5. 服务端没有 /api/projects：照常提交为普通任务，不报错
	projects.Store("")
	if code := run("做点事", "--cwd", shop); code != ExitOK {
		t.Fatalf("服务端不支持项目时应降级为普通任务，退出码 %d", code)
	}
	if got := sentProject(); got != nil {
		t.Errorf("降级时不应带 projectId，得到 %v", got)
	}

	// 6. 显式 --project 但服务端不支持：这是使用者明确的要求，不能静默丢弃，按用法错误退出
	var out, errBuf bytes.Buffer
	code := Run(context.Background(), []string{"submit", "x", "--no-spec", "--project", "商城", "--url", srv.URL}, &out, &errBuf)
	if code != ExitUsage || !strings.Contains(errBuf.String(), "商城") {
		t.Errorf("显式 --project 而服务端不支持时应报错（退出码 2），得到 code=%d err=%q", code, errBuf.String())
	}

	// 7. 显式 --project 找不到
	projects.Store(fmt.Sprintf(projectsJSON, jsonEscape(shop), jsonEscape(other)))
	out, errBuf = bytes.Buffer{}, bytes.Buffer{}
	code = Run(context.Background(), []string{"submit", "x", "--no-spec", "--project", "没有的", "--url", srv.URL}, &out, &errBuf)
	if code != ExitUsage || !strings.Contains(errBuf.String(), "没有的") {
		t.Errorf("--project 找不到应退出码 2 并说明，得到 code=%d err=%q", code, errBuf.String())
	}
}

// TestParseSubmitProjectFlag 验证 --project 的解析与 --help 里的说明。
func TestParseSubmitProjectFlag(t *testing.T) {
	o, err := parseSubmitArgs([]string{"任务", "--project", " 商城 ", "--no-spec"}, func() (string, error) { return os.TempDir(), nil })
	if err != nil {
		t.Fatal(err)
	}
	if o.Project != "商城" {
		t.Errorf("--project 应去掉首尾空白，得到 %q", o.Project)
	}
	if !strings.Contains(submitUsage, "--project") {
		t.Errorf("用法说明应包含 --project")
	}
}

// ---- 测试辅助 ----

type atomicString struct {
	mu sync.Mutex
	v  string
}

func (a *atomicString) Store(s string) { a.mu.Lock(); a.v = s; a.mu.Unlock() }
func (a *atomicString) Load() string   { a.mu.Lock(); defer a.mu.Unlock(); return a.v }

// jsonEscape 把路径里的反斜杠转成 JSON 字符串里合法的写法。
func jsonEscape(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}
