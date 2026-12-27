package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"tgw/internal/store"
)

// echoSentPlanBody 解析测试假侧车对任务类接口的回显，取出转发到侧车的正文对象。
func echoSentPlanBody(t *testing.T, rwBody []byte) map[string]any {
	t.Helper()
	var echo struct {
		Method string `json:"method"`
		URI    string `json:"uri"`
		Body   string `json:"body"`
	}
	if err := json.Unmarshal(rwBody, &echo); err != nil {
		t.Fatalf("假侧车回显无法解析：%s", string(rwBody))
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(echo.Body), &sent); err != nil {
		t.Fatalf("转发正文不是 JSON 对象：%s", echo.Body)
	}
	return sent
}

// T755：创建与修改计划时，TGW 按正文里的 projectId 从项目记录取出 cwd 注入正文，
// 侧车据此把任务绑定到项目目录；没有 projectId 的修改原样转发，清空项目时写 cwd: null。
func TestWorkbenchPlanWriteInjectsProjectCwd(t *testing.T) {
	e := newWorkbenchTestEnv(t)
	attachSpecSidecar(e, nil)
	e.api.LegacyTasksRetired = true
	enableTestWorkbench(t, e)

	projID, cwd := createWBProject(t, e, "目录绑定项目")

	// 1. 创建计划：数字 projectId → 注入项目 cwd。
	rw := e.do(http.MethodPost, "/api/workbench/plans",
		fmt.Sprintf(`{"kind":"instant","instruction":"推送一次git","acceptance":{"mode":"manual"},"projectId":%d,"confirm":true}`, projID), true)
	if rw.Code != http.StatusOK {
		t.Fatalf("创建计划应转发并回显：%d %s", rw.Code, rw.Body.String())
	}
	sent := echoSentPlanBody(t, rw.Body.Bytes())
	if sent["cwd"] != cwd || sent["projectId"] != float64(projID) || sent["confirm"] != true {
		t.Fatalf("创建计划正文应带项目 cwd：%v", sent)
	}

	// 2. 修改计划：字符串 projectId 也注入；已带的旧 cwd 以项目记录为准。
	rw = e.do(http.MethodPatch, "/api/workbench/plans/plan-1",
		fmt.Sprintf(`{"version":1,"projectId":"%d","cwd":"C:\\other"}`, projID), true)
	if rw.Code != http.StatusOK {
		t.Fatalf("修改计划应转发：%d %s", rw.Code, rw.Body.String())
	}
	sent = echoSentPlanBody(t, rw.Body.Bytes())
	if sent["cwd"] != cwd || sent["version"] != float64(1) {
		t.Fatalf("修改计划应以项目 cwd 覆盖：%v", sent)
	}

	// 3. 清空 projectId：写 cwd: null，让侧车清掉目录绑定。
	rw = e.do(http.MethodPatch, "/api/workbench/plans/plan-1", `{"version":2,"projectId":null}`, true)
	if rw.Code != http.StatusOK {
		t.Fatalf("清空项目应转发：%d %s", rw.Code, rw.Body.String())
	}
	sent = echoSentPlanBody(t, rw.Body.Bytes())
	if got, ok := sent["cwd"]; !ok || got != nil {
		t.Fatalf("清空项目应写 cwd: null：%v", sent)
	}

	// 4. 不带 projectId 的修改（标题、开关等）：正文原样转发，不凭空加 cwd。
	rw = e.do(http.MethodPatch, "/api/workbench/plans/plan-1", `{"version":3,"instruction":"改一下"}`, true)
	if rw.Code != http.StatusOK {
		t.Fatalf("普通修改应转发：%d %s", rw.Code, rw.Body.String())
	}
	sent = echoSentPlanBody(t, rw.Body.Bytes())
	if _, ok := sent["cwd"]; ok || sent["instruction"] != "改一下" {
		t.Fatalf("不带 projectId 的修改不应注入 cwd：%v", sent)
	}

	// 5. projectId 指向不可见的旧项目：原样转发，不注入旧项目目录。
	legacy, err := e.st.CreateProject(context.Background(), store.ProjectInput{Name: "旧项目", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	rw = e.do(http.MethodPost, "/api/workbench/plans",
		fmt.Sprintf(`{"kind":"instant","instruction":"旧项目","projectId":%d,"confirm":true}`, legacy.ID), true)
	if rw.Code != http.StatusOK {
		t.Fatalf("旧项目计划应原样转发：%d %s", rw.Code, rw.Body.String())
	}
	sent = echoSentPlanBody(t, rw.Body.Bytes())
	if _, ok := sent["cwd"]; ok {
		t.Fatalf("不可见项目不应注入 cwd：%v", sent)
	}
}
