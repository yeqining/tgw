package admin

// T510：混合草稿整批调度的摘要漂移（替换同 ID 预设、改前置）与零落库。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"tgw/internal/model"
	"tgw/internal/store"
)

func t510ErrCode(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

// TestDraftDispatchDigestDriftPersistsNothing：同批含旧 agent（前置）与受管（后继，带预授权新建）。
// 替换同 ID 检查预设、或修改前置草稿后，旧摘要整批 409，任务/Dispatch 落库 0 项；重新预览后受理。
func TestDraftDispatchDigestDriftPersistsNothing(t *testing.T) {
	ctx := context.Background()
	a, st, _, _, agentID := newT510API(t)
	agents, err := st.ListAgents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ag *model.AgentProfile
	for _, p := range agents {
		if p.ID == agentID {
			ag = p
		}
	}
	if ag == nil {
		t.Fatal("找不到夹具受管 agent")
	}
	g, err := st.CreateGroup(ctx, store.GroupInput{ModelName: "ow-model"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.EnableAgent(ctx, ag.ID, store.EnableAgentInput{
		AckUnattended: true, MainGroupID: g.ID, BaseURL: "http://127.0.0.1:8787",
	}); err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateAgent(ctx, store.AgentInput{Kind: model.KindClaudeCode, Name: "cc", ExePath: "claude.exe"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.EnableAgent(ctx, other.ID, store.EnableAgentInput{
		AckUnattended: true, MainGroupID: g.ID, BaseURL: "http://127.0.0.1:8787",
	}); err != nil {
		t.Fatal(err)
	}
	wd := t.TempDir()
	proj, err := st.CreateProject(ctx, store.ProjectInput{Name: "混合草稿", Cwd: wd})
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exe, _ = filepath.Abs(exe)
	settled, err := st.PutAcceptanceConfig(ctx, proj.ID, model.AcceptanceConfig{Presets: []model.CheckPreset{{
		ID: "unit", Name: "检查 v1", Program: exe, Args: []string{"-test.run=^TestNothing$"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	plan := &model.AcceptancePlan{Mode: "auto", CheckIDs: []string{"unit"}}
	parent, err := st.CreateDraft(ctx, proj.ID, nil, store.DraftInput{
		UserPrompt: "写基础代码", AgentID: &other.ID, NoSpec: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	child, err := st.CreateDraft(ctx, proj.ID, nil, store.DraftInput{
		UserPrompt: "写报告", AgentID: &ag.ID, NoSpec: true, DependsOn: []int64{parent.ID},
		Execution: &model.ExecutionPolicy{WriteRoots: []string{"."}, CreateRoots: []string{"out"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	key := strconv.FormatInt(child.ID, 10)

	preview := func(draftID int64) (int, map[string]any) {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"projectId": proj.ID, "draftId": draftID, "acceptance": plan, "requireAcceptance": true,
		})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		a.previewTask(rec, httptest.NewRequest(http.MethodPost, "/api/tasks/preview", strings.NewReader(string(body))))
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("预览草稿 #%d 的响应不是 JSON：%s", draftID, rec.Body.String())
		}
		return rec.Code, out
	}
	previewDigest := func(draftID int64) string {
		t.Helper()
		code, out := preview(draftID)
		if code != http.StatusOK || out["source"] != "draft" {
			t.Fatalf("预览草稿 #%d 失败：%d %v", draftID, code, out)
		}
		d, _ := out["policyDigest"].(string)
		if !strings.HasPrefix(d, "sha256:") {
			t.Fatalf("受管草稿预览应带摘要：%v", out)
		}
		return d
	}
	dispatch := func(digests map[string]string) (int, map[string]any) {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"draftIds": []int64{parent.ID, child.ID}, "acceptance": plan, "requireAcceptance": true, "policyDigests": digests,
		})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/projects/"+strconv.FormatInt(proj.ID, 10)+"/drafts/dispatch", strings.NewReader(string(body)))
		req.SetPathValue("id", strconv.FormatInt(proj.ID, 10))
		a.dispatchProjectDrafts(rec, req)
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("调度响应不是 JSON：%s", rec.Body.String())
		}
		return rec.Code, out
	}
	assertNothingPersisted := func(what string) {
		t.Helper()
		tasks, total, err := st.ListTasks(ctx, store.TaskFilter{})
		if err != nil || total != 0 || len(tasks) != 0 {
			t.Fatalf("%s：整批拒绝后应落库 0 项任务，实际 %d（%v）", what, total, err)
		}
		for _, id := range []int64{parent.ID, child.ID} {
			d, err := st.GetDraft(ctx, id)
			if err != nil || d.Status != model.DraftStatusDraft {
				t.Fatalf("%s：草稿 #%d 应仍是待调度：%+v %v", what, id, d, err)
			}
		}
	}

	// 混批预览：前置是旧 agent（无摘要），受管草稿带摘要并引用前置。
	code, out := preview(parent.ID)
	if code != http.StatusOK || out["policyDigest"] != "" {
		t.Fatalf("旧 agent 草稿预览不应有摘要：%d %v", code, out)
	}
	if deps, _ := out["dependsOn"].([]any); len(deps) != 0 && deps != nil {
		t.Fatalf("前置草稿不应有依赖：%v", out["dependsOn"])
	}
	code, out = preview(child.ID)
	if code != http.StatusOK {
		t.Fatalf("受管草稿预览失败：%d %v", code, out)
	}
	if deps, _ := out["dependsOn"].([]any); len(deps) != 1 || deps[0] != float64(parent.ID) {
		t.Fatalf("受管草稿应回显前置：%v", out["dependsOn"])
	}
	oldDigest := previewDigest(child.ID)
	digests := map[string]string{key: oldDigest}

	// 替换同 ID 预设（定义变了、编号没变）：旧摘要失效，整批拒绝且不落库。
	if _, err := st.PutAcceptanceConfig(ctx, proj.ID, model.AcceptanceConfig{
		Version: settled.Version,
		Presets: []model.CheckPreset{{ID: "unit", Name: "检查 v2", Program: exe, Args: []string{"-test.run=^TestNothingElse$"}}},
	}); err != nil {
		t.Fatal(err)
	}
	if code, out = dispatch(digests); code != http.StatusConflict || t510ErrCode(out) != "policy_digest_mismatch" {
		t.Fatalf("替换同 ID 预设后旧摘要应 409 policy_digest_mismatch：%d %v", code, out)
	}
	assertNothingPersisted("替换预设后")

	// 重新预览拿到新摘要；再改前置草稿的描述：前置摘要变化使后继的旧摘要失效，整批拒绝且不落库。
	newDigest := previewDigest(child.ID)
	if newDigest == oldDigest {
		t.Fatal("替换同 ID 预设后摘要应变化")
	}
	digests[key] = newDigest
	cur, err := st.GetDraft(ctx, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateDraft(ctx, parent.ID, cur.Title, "写基础代码（已改）", cur.Priority, cur.AgentID); err != nil {
		t.Fatal(err)
	}
	if code, out = dispatch(digests); code != http.StatusConflict || t510ErrCode(out) != "policy_digest_mismatch" {
		t.Fatalf("改前置后旧摘要应 409 policy_digest_mismatch：%d %v", code, out)
	}
	assertNothingPersisted("改前置后")

	// 重新预览后继后整批受理：两棵草稿都转正，任务落库 2 项。
	digests[key] = previewDigest(child.ID)
	code, out = dispatch(digests)
	if code != http.StatusAccepted {
		t.Fatalf("重新预览后整批应受理 202：%d %v", code, out)
	}
	items, _ := out["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("应转正两条草稿：%v", out)
	}
	if tasks, total, err := st.ListTasks(ctx, store.TaskFilter{}); err != nil || total != 2 || len(tasks) != 2 {
		t.Fatalf("受理后应落库 2 项任务：%d %v", total, err)
	}
}
