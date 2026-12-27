package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 任务类接口的转发（T721、T724）：路径、方法、查询串与正文原样交给侧车 /internal/tgw/...；
// 创建计划与批量派发要求 confirm:true；非 ow- 的任务号直接 404、不转发；侧车的状态码与错误体原样带回；
// 未启用与组件缺失沿用 503 错误码。

func TestForwardRoutesAndRawBodies(t *testing.T) {
	m := startFeatureManager(t)
	ctx := context.Background()
	cases := []struct {
		name, method, sub, body string
		wantURI                 string
		wantStatus              int
		wantBody                string
	}{
		{"创建计划", "POST", "plans",
			`{"kind":"instant","instruction":"改一个文件","acceptance":"manual","confirm":true}`,
			"/internal/tgw/plans", 200, ""},
		{"改计划", "PATCH", "plans/p-1", `{"version":2,"enabled":false}`, "/internal/tgw/plans/p-1", 200, ""},
		{"删除计划", "DELETE", "plans/p-1", "", "/internal/tgw/plans/p-1", 204, ""},
		{"立即运行", "POST", "plans/p-1/run", `{"requestId":"r1","version":3}`, "/internal/tgw/plans/p-1/run", 200, ""},
		{"计划列表带查询", "GET", "plans?limit=10", "", "/internal/tgw/plans?limit=10", 200, ""},
		{"任务列表带查询", "GET", "tasks?state=queued&projectId=3&after=ow-1&needsAction=1", "",
			"/internal/tgw/tasks?state=queued&projectId=3&after=ow-1&needsAction=1", 200, ""},
		{"任务详情", "GET", "tasks/ow-1", "", "/internal/tgw/tasks/ow-1", 200, ""},
		{"决定", "POST", "tasks/ow-1/decisions", `{"inboxItemId":"i1","version":2,"decision":"approve"}`,
			"/internal/tgw/tasks/ow-1/decisions", 200, ""},
		{"验收", "POST", "tasks/ow-1/acceptance", `{"round":1,"action":"rerun","version":2}`,
			"/internal/tgw/tasks/ow-1/acceptance", 200, ""},
		{"追加预算", "POST", "tasks/ow-1/budget/append", `{"round":1,"requestId":"r2"}`,
			"/internal/tgw/tasks/ow-1/budget/append", 200, ""},
		{"返工", "POST", "tasks/ow-1/rework", `{"round":1,"reason":"缺交付物"}`, "/internal/tgw/tasks/ow-1/rework", 200, ""},
		{"改优先级", "POST", "tasks/ow-1/priority", `{"priority":"high"}`, "/internal/tgw/tasks/ow-1/priority", 200, ""},
		{"暂停", "POST", "tasks/ow-1/pause", `{}`, "/internal/tgw/tasks/ow-1/pause", 200, ""},
		{"继续", "POST", "tasks/ow-1/resume", "", "/internal/tgw/tasks/ow-1/resume", 200, ""},
		{"取消", "POST", "tasks/ow-1/cancel", `{}`, "/internal/tgw/tasks/ow-1/cancel", 200, ""},
		{"重试", "POST", "tasks/ow-1/retry", `{}`, "/internal/tgw/tasks/ow-1/retry", 200, ""},
		{"批量派发草稿", "POST", "drafts/dispatch", `{"draftIds":[1,2],"confirm":true}`,
			"/internal/tgw/drafts/dispatch", 200, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, resp, err := m.Forward(ctx, c.method, c.sub, []byte(c.body))
			if err != nil {
				t.Fatalf("转发失败：%v", err)
			}
			if status != c.wantStatus {
				t.Fatalf("状态码应是 %d，实际 %d（%s）", c.wantStatus, status, resp)
			}
			wantHit := "forward " + c.method + " " + c.wantURI + " " + c.body
			hits := sidecarHits(t, m)
			if len(hits) != 1 || hits[0] != wantHit {
				t.Fatalf("侧车收到的应是 %q，实际 %q", wantHit, hits)
			}
			if c.method == "GET" || c.method == "DELETE" {
				return
			}
			// 应答回显方法、完整地址与原样正文：正文没有落库或重排。
			var echo struct {
				Method string `json:"method"`
				URI    string `json:"uri"`
				Body   string `json:"body"`
			}
			if err := json.Unmarshal(resp, &echo); err != nil || echo.Method != c.method || echo.URI != c.wantURI || echo.Body != c.body {
				t.Fatalf("侧车回显不对：%s", resp)
			}
		})
	}
}

func TestForwardValidationAndErrors(t *testing.T) {
	m := startFeatureManager(t)
	ctx := context.Background()
	// 未确认、缺正文或正文不是 JSON 对象：400，且没有发到侧车。
	for _, c := range []struct {
		name, method, sub, body, code string
	}{
		{"创建计划缺确认", "POST", "plans", `{"kind":"instant","instruction":"x","acceptance":"manual"}`, CodeConfirmRequired},
		{"创建计划确认不是 true", "POST", "plans", `{"kind":"instant","confirm":"yes"}`, CodeConfirmRequired},
		{"创建计划空正文", "POST", "plans", ``, CodeConfirmRequired},
		{"创建计划正文不是 JSON", "POST", "plans", `not json`, CodeInvalidRequest},
		{"创建计划正文是数组", "POST", "plans", `[1,2]`, CodeInvalidRequest},
		{"创建计划正文后有多余内容", "POST", "plans", `{"confirm":true} {}`, CodeInvalidRequest},
		{"批量派发缺确认", "POST", "drafts/dispatch", `{"draftIds":[1]}`, CodeConfirmRequired},
		{"改计划正文不是对象", "PATCH", "plans/p-1", `[]`, CodeInvalidRequest},
		{"决定正文不是对象", "POST", "tasks/ow-1/decisions", `"approve"`, CodeInvalidRequest},
		{"非 ow- 任务号详情", "GET", "tasks/42", ``, CodeNotFound},
		{"旧任务号详情", "GET", "tasks/old-7", ``, CodeNotFound},
		{"非 ow- 任务号动作", "POST", "tasks/42/pause", `{}`, CodeNotFound},
		{"ow- 后为空", "POST", "tasks/ow-/pause", `{}`, CodeNotFound},
		{"未知任务动作", "POST", "tasks/ow-1/approve", `{}`, CodeNotFound},
		{"未知路由", "GET", "plans/p-1", ``, CodeNotFound},
		{"路径段含斜杠编码", "GET", "tasks/ow-1%2F..", ``, CodeNotFound},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := m.Forward(ctx, c.method, c.sub, []byte(c.body))
			var e *Error
			if !errors.As(err, &e) || e.Code != c.code {
				t.Fatalf("应返回 %s，实际 %v", c.code, err)
			}
			if hits := sidecarHits(t, m); len(hits) != 0 {
				t.Fatalf("校验失败不应转发到侧车：%v", hits)
			}
		})
	}
	// 侧车的 4xx 与错误体原样带回：未知任务 404、版本冲突 409。
	status, body, err := m.Forward(ctx, "GET", "tasks/ow-missing", nil)
	if err != nil || status != 404 || !strings.Contains(string(body), `"code":"not_found"`) {
		t.Fatalf("未知任务应原样带回侧车的 404 not_found：status=%d body=%s err=%v", status, body, err)
	}
	status, body, err = m.Forward(ctx, "POST", "tasks/ow-conflict/acceptance", []byte(`{"round":1,"action":"confirm","version":2}`))
	if err != nil || status != 409 || !strings.Contains(string(body), `"code":"version_conflict"`) {
		t.Fatalf("版本冲突应原样带回侧车的 409 version_conflict：status=%d body=%s err=%v", status, body, err)
	}
	sidecarHits(t, m)
}

func TestForwardUnavailableReasons(t *testing.T) {
	ctx := context.Background()
	// 未启动（未启用）：503 workbench_disabled 的映射来源。
	off := New(Options{Version: "0.4.0"})
	if _, _, err := off.Forward(ctx, "GET", "tasks", nil); err == nil || err.Code != CodeDisabled {
		t.Fatalf("未启用应返回 %s，实际 %v", CodeDisabled, err)
	}
	// 组件缺失：启动失败后报告 component_missing；任务转发在转发前就停下。
	pkg, state := newFakePackage(t, "0.4.0")
	m := newTestManager(pkg, state, "")
	t.Cleanup(m.Stop)
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	m.Stop()
	if err := os.Remove(filepath.Join(pkg, ManifestFile)); err != nil {
		t.Fatal(err)
	}
	m.Stop() // 清掉 ready 状态与缓存的包信息，让下一次启动按真实目录核对
	m2 := newTestManager(pkg, state, "")
	t.Cleanup(m2.Stop)
	if err := m2.Start(ctx); err == nil {
		t.Fatal("缺清单位置不应启动成功")
	}
	if _, _, err := m2.Forward(ctx, "GET", "tasks", nil); err == nil || err.Code != CodeComponentMissing {
		t.Fatalf("组件缺失应返回 %s，实际 %v", CodeComponentMissing, err)
	}
}
